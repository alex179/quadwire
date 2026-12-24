package quadwire

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

// roundTripper is the chain element magpie composes seven layers of
// (observed in goroutine 70546, outer to inner):
//
//	rpmTransport  rpm.go:292          rolling 60s+1s window
//	drawsApart    upstream_transport.go:143
//	codexSocket   codex_socket.go:261 shun window + socket/HTTP fallback
//	replayable    upstream_transport.go:217  replay a dropped send
//	regionFresh   upstream_transport.go:321 per-region freshness
//	stallGuard    upstream_stall.go:53 -> try:119
//	netproxy      netproxy.go:285 + v4Retry v4fallback.go:159
//
// ending at net/http.Transport.getConn (transport.go:1552) — where the
// observed request was parked waiting on the koranxz conn.

type roundTripper interface {
	RoundTrip(*http.Request) (*http.Response, error)
}

// newChain wires the observed order inside-out: each layer holds the next
// as a field, as magpie's layers do (stallGuard{next}, codexSocket{next},
// rpmTransport{next}).
func newChain(windows map[string]*rpmWindow, base roundTripper, stall, shunTick time.Duration) roundTripper {
	st := &stallGuard{next: base, stall: stall}
	cs := &codexSocket{next: st, shun: map[string]time.Time{}, tick: shunTick, bigMax: 1 << 20}
	return &rpmTransport{next: cs, windows: windows}
}

// ---------------------------------------------------------------------------
// stallGuard (upstream_stall.go)
//
// "bodyStall is how long the sending of a request body may make no
// progress... A vendor that answers the connection's health ping but never
// sends WINDOW_UPDATE leaves the sender in that wait for good" (@imty42:
// net.send 535971ms, goroutine in http2clientStream.awaitFlowControl,
// "499 after 8m56s"). A try whose body stalls is cancelled, its conn
// closed so no request goes on it again, and sent once more on a new
// conn when GetBody is set — else errUploadStalled: the vendor never had
// the whole request, so nothing was done for it and no account is at
// fault. A slow body that still moves a chunk (16KB..1MB, down to ~200
// bytes/s) is not stalled.
// ---------------------------------------------------------------------------

var bodyStall = 90 * time.Second

type errUploadStalled struct{ after time.Duration }

func (e errUploadStalled) Error() string {
	return "request body stalled: nothing more could be sent for " + e.after.String()
}

// progressReader records when the body last produced a byte; the clock
// runs while the transport holds a chunk, not while the body produces one.
type progressReader struct {
	r    io.Reader
	mu   sync.Mutex
	last time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.mu.Lock()
		p.last = time.Now()
		p.mu.Unlock()
	}
	return n, err
}

// Close closes the underlying body when it is a Closer, as r.Body is.
func (p *progressReader) Close() error {
	if c, ok := p.r.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (p *progressReader) idle() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last.IsZero() {
		return 0
	}
	return time.Since(p.last)
}

type stallGuard struct {
	next  roundTripper
	stall time.Duration
}

func (g *stallGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return g.next.RoundTrip(r)
	}
	pr := &progressReader{r: r.Body, last: time.Now()}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	r.Body = pr

	// watchdog: every stall/3, if the body made no progress for stall,
	// cancel the try; the conn goes with it (next attempt dials fresh).
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(g.stall / 3)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if pr.idle() >= g.stall {
					cancel()
					return
				}
			}
		}
	}()

	res, err := g.next.RoundTrip(r)
	if ctx.Err() == nil || err == nil {
		return res, err
	}
	// stalled: once more on a new connection, if the body can be had again
	if r.GetBody == nil {
		return nil, errUploadStalled{after: pr.idle()}
	}
	body, gerr := r.GetBody()
	if gerr != nil {
		return nil, errUploadStalled{after: pr.idle()}
	}
	r.Body = body
	return g.next.RoundTrip(r) // the closed conn fails as closed a few
	// times first; those asks are not counted as the vendor's
}

// ---------------------------------------------------------------------------
// codexSocket (codex_socket.go)
//
// A kept WebSocket to the ChatGPT backend carries turns instead of dialing
// per request. shunCodexSocket hosts it off for a window after a failure;
// SocketFallback answers whether it is shunned. codexMessageTooBig sends a
// whole request over HTTP when a turn would be too big for the socket.
// codexContinues decides a body is a turn on a kept socket.
// ---------------------------------------------------------------------------

type codexSocket struct {
	next   roundTripper
	mu     sync.Mutex
	shun   map[string]time.Time
	tick   time.Duration
	bigMax int
}

func (t *codexSocket) shunned(host string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	until, ok := t.shun[host]
	return ok && time.Now().Before(until)
}

func (t *codexSocket) shunHost(host string, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.shun[host] = time.Now().Add(d)
}

func (t *codexSocket) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Host
	if t.shunned(host) || int(r.ContentLength) > t.bigMax {
		// shunned or too big: the whole request over HTTP (down the chain)
		return t.next.RoundTrip(r)
	}
	// overSocket: the turn rides the kept conn; on a socket failure the
	// host is shunned and the request re-sent whole below.
	res, err := t.next.RoundTrip(r)
	if err != nil {
		t.shunHost(host, t.tick*4)
	}
	return res, err
}

// ---------------------------------------------------------------------------
// rpmTransport (rpm.go): the window gate at the head of the chain. Room is
// waited for here, right before the send, AFTER the concurrency slot.
// ---------------------------------------------------------------------------

type rpmTransport struct {
	next    roundTripper
	windows map[string]*rpmWindow // per key/account of the provider
}

func (t *rpmTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	who := r.Header.Get("X-Magpie-Who") // the candidate's who(): key, account, provider
	w := t.windows[who]
	if w == nil {
		return t.next.RoundTrip(r)
	}
	now := time.Now()
	ok, retryAfter := w.reserve(now)
	if !ok {
		return nil, &rpmRefused{retryAfter: retryAfter}
	}
	res, err := t.next.RoundTrip(r)
	if err != nil && r.Context().Err() != nil {
		w.giveBack(now) // agent gone while waiting/sending: room back
	}
	return res, err
}

type rpmRefused struct{ retryAfter time.Duration }

func (e *rpmRefused) Error() string             { return "rpm: no room in the minute" }
func (e *rpmRefused) RetryAfter() time.Duration { return e.retryAfter }
