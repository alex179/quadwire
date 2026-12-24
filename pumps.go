package quadwire

import (
	"context"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// wsSession (responses_ws.go:235-288)
//
// serve() is one reader goroutine pushing into an UNBUFFERED chan, and one
// turn loop on the main side. The unbuffered chan is the backpressure: a
// frame arriving while a turn is in flight blocks the reader, so a client
// cannot outrun the gateway's own asks of the upstream. queued accumulates
// frames the loop took but has not turned yet. goingAway: idle sockets get
// a graceful Close(StatusGoingAway, "magpie is restarting"); a turning one
// is closed now.
// ---------------------------------------------------------------------------

type socketMsg struct {
	data []byte
	err  error
}

type wsSession struct {
	turning bool
	mu      sync.Mutex
	away    bool
}

// serve runs the session: read until err or ctx, hand frames to turn.
func (s *wsSession) serve(ctx context.Context, read func(ctx context.Context) ([]byte, error), turn func(context.Context, socketMsg) error) {
	in := make(chan socketMsg) // unbuffered: the reader blocks mid-turn
	go func() {
		for {
			data, err := read(ctx)
			select {
			case in <- socketMsg{data, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var queued []socketMsg
	for {
		var m socketMsg
		if len(queued) > 0 {
			m, queued = queued[0], queued[1:]
		} else {
			select {
			case m = <-in:
			case <-ctx.Done():
				return
			}
		}
		if m.err != nil {
			return
		}
		s.mu.Lock()
		s.turning = true
		s.mu.Unlock()
		err := turn(ctx, m)
		s.mu.Lock()
		s.turning = err == nil && !s.away
		s.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// goingAway closes idle sockets gracefully; a turning one is closed now.
func (s *wsSession) goingAway(close func(graceful bool)) {
	s.mu.Lock()
	s.away = true
	idle := !s.turning
	s.mu.Unlock()
	if idle {
		go close(true) // Close waits for the client's reply
	}
}

// ---------------------------------------------------------------------------
// codexKept.watch (codex_socket_alive.go:200)
//
// One watch goroutine per kept connection: a ticker (bounds.tick) plus a
// non-blocking probe chan (probed() sends only when empty, so a turn that
// just used the conn pings it now). check returns why the conn is dead;
// die kills it. The ticker and the probe share one select, so a probe
// never waits for the tick.
// ---------------------------------------------------------------------------

type codexKept struct {
	probe chan struct{}
}

func newCodexKept() *codexKept { return &codexKept{probe: make(chan struct{}, 1)} }

func (k *codexKept) probed() {
	select {
	case k.probe <- struct{}{}:
	default: // already a probe queued: the tick will cover it
	}
}

func (k *codexKept) watch(ctx context.Context, tick time.Duration, check func(ctx context.Context, probe bool) string, die func(why string)) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		probe := false
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-k.probe:
			probe = true
		}
		if why := check(ctx, probe); why != "" {
			die(why)
			return
		}
	}
}

// ---------------------------------------------------------------------------
// retryPause backoff (continuation.go:846-868)
//
// A reloop (a failed try inside a stream) pauses retryPause; an empty
// reply (Gemini ending with only its reasoning, #667) retries with
// retryPause << (empties-1): exponential, and the client keeps whatever
// reasoning it already has. enc.keepalive() fires before each pause so the
// client's socket is not idle-held during it.
// ---------------------------------------------------------------------------

func backoff(base time.Duration, empties int) time.Duration {
	if empties <= 1 {
		return base
	}
	return base << (empties - 1)
}

// emptyRetries is how many empty retries one stream may take (continuation.go).
func emptyRetries(maxEmpty int) int { return maxEmpty }
