package quadwire

import (
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// roundTripper is the transport chain element: rpmTransport -> codexSocket -> stallGuard -> base.

type roundTripper interface {
	RoundTrip(*http.Request) (*http.Response, error)
}

func newChain(windows map[string]*rpmWindow, base roundTripper, stall, shunTick time.Duration) roundTripper {
	chain, _ := newChainWithShun(windows, base, stall, shunTick)
	return chain
}

func newChainWithShun(windows map[string]*rpmWindow, base roundTripper, stall, shunTick time.Duration) (roundTripper, *codexSocket) {
	st := &stallGuard{next: base, stall: stall}
	cs := &codexSocket{next: st, shun: map[string]time.Time{}, tick: shunTick, bigMax: 1 << 20}
	return &rpmTransport{next: cs, windows: windows}, cs
}

// ---------------------------------------------------------------------------
// stallGuard: cancels a request whose upload body stalls without progress
// ---------------------------------------------------------------------------

var bodyStall = 90 * time.Second

type errUploadStalled struct{ after time.Duration }

func (e errUploadStalled) Error() string {
	return "request body stalled: nothing more could be sent for " + e.after.String()
}

type progressReader struct {
	r        io.Reader
	lastNano atomic.Int64
	done     atomic.Bool
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.lastNano.Store(time.Now().UnixNano())
	}
	if err == io.EOF {
		p.done.Store(true)
	}
	return n, err
}

func (p *progressReader) Close() error {
	if c, ok := p.r.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (p *progressReader) idle() time.Duration {
	if p.done.Load() {
		return 0
	}
	last := p.lastNano.Load()
	if last == 0 {
		return 0
	}
	d := time.Since(time.Unix(0, last))
	if d < 0 {
		return 0
	}
	return d
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

type stallGuard struct {
	next  roundTripper
	stall time.Duration
}

func (g *stallGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return g.next.RoundTrip(r)
	}
	origCtx := r.Context()
	pr := &progressReader{r: r.Body}
	pr.lastNano.Store(time.Now().UnixNano())
	ctx, cancel := context.WithCancel(origCtx)
	attemptReq := r.WithContext(ctx)
	attemptReq.Body = pr

	var stalled atomic.Bool
	var timerMu sync.Mutex
	var finished bool
	var timer *time.Timer
	var checkStall func()
	checkStall = func() {
		timerMu.Lock()
		defer timerMu.Unlock()
		if finished {
			return
		}
		idle := pr.idle()
		if idle >= g.stall {
			stalled.Store(true)
			cancel()
			return
		}
		rem := g.stall - idle
		if rem <= 0 {
			rem = time.Millisecond
		}
		timer.Reset(rem)
	}
	timer = time.AfterFunc(g.stall, checkStall)
	defer func() {
		timerMu.Lock()
		finished = true
		timer.Stop()
		timerMu.Unlock()
	}()

	res, err := g.next.RoundTrip(attemptReq)
	if err == nil {
		if res != nil && res.Body != nil {
			res.Body = &cancelOnCloseBody{ReadCloser: res.Body, cancel: cancel}
		} else {
			cancel()
		}
		return res, nil
	}
	cancel()
	if !stalled.Load() {
		return res, err
	}
	// Stalled while uploading: resend once on a fresh non-cancelled context.
	if r.GetBody == nil {
		return nil, errUploadStalled{after: pr.idle()}
	}
	body, gerr := r.GetBody()
	if gerr != nil {
		return nil, errUploadStalled{after: pr.idle()}
	}
	retryReq := r.Clone(origCtx)
	retryReq.Body = body
	return g.next.RoundTrip(retryReq)
}

// ---------------------------------------------------------------------------
// codexSocket: temporary host shun window on transport failure
// ---------------------------------------------------------------------------

type codexSocket struct {
	next   roundTripper
	mu     sync.Mutex
	shun   map[string]time.Time
	tick   time.Duration
	bigMax int
}

func (t *codexSocket) shunned(host string) bool {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	until, ok := t.shun[host]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(t.shun, host)
		return false
	}
	return true
}

func (t *codexSocket) shunHost(host string, d time.Duration) {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for h, until := range t.shun {
		if !now.Before(until) {
			delete(t.shun, h)
		}
	}
	t.shun[host] = now.Add(d)
}

func (t *codexSocket) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Host
	if t.shunned(host) || int(r.ContentLength) > t.bigMax {
		return t.next.RoundTrip(r)
	}
	res, err := t.next.RoundTrip(r)
	if err != nil {
		t.shunHost(host, t.tick*4)
	}
	return res, err
}

// ---------------------------------------------------------------------------
// rpmTransport: per-provider rolling RPM gate
// ---------------------------------------------------------------------------

type rpmTransport struct {
	next    roundTripper
	windows map[string]*rpmWindow
	jitter  atomic.Uint64
}

func (t *rpmTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	who := r.Header.Get("X-Quadwire-Who")
	w := t.windows[who]
	if w == nil && who != "" {
		w = t.windows[""]
	}
	if w == nil {
		return t.next.RoundTrip(r)
	}

	waitStart := time.Now()
	var reservedAt time.Time
	for {
		now := time.Now()
		ok, retryAfter := w.reserve(now)
		if ok {
			reservedAt = now
			break
		}
		if retryAfter > w.longest || time.Since(waitStart)+retryAfter > w.longest {
			return nil, &rpmRefused{retryAfter: retryAfter}
		}
		if retryAfter <= 0 {
			retryAfter = time.Millisecond
		}
		spread := time.Duration(t.jitter.Add(1)%16) * time.Millisecond
		if retryAfter+spread <= w.longest && time.Since(waitStart)+retryAfter+spread <= w.longest {
			retryAfter += spread
		}
		timer := time.NewTimer(retryAfter)
		select {
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return nil, r.Context().Err()
		}
	}

	res, err := t.next.RoundTrip(r)
	if err != nil && r.Context().Err() != nil {
		w.giveBack(reservedAt)
	}
	return res, err
}

type rpmRefused struct{ retryAfter time.Duration }

func (e *rpmRefused) Error() string             { return "rpm: no room in the minute" }
func (e *rpmRefused) RetryAfter() time.Duration { return e.retryAfter }
