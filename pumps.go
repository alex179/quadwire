package quadwire

import (
	"context"
	"sync"
	"time"
)

// wsSession runs one reader goroutine pushing into an unbuffered channel for
// backpressure and one turn loop on the main side.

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
	for {
		var m socketMsg
		select {
		case m = <-in:
		case <-ctx.Done():
			return
		}
		if m.err != nil {
			return
		}
		s.mu.Lock()
		if s.away {
			s.mu.Unlock()
			return
		}
		s.turning = true
		s.mu.Unlock()

		err := turn(ctx, m)

		s.mu.Lock()
		s.turning = false
		away := s.away
		s.mu.Unlock()
		if err != nil || away {
			return
		}
	}
}

// goingAway closes idle sockets gracefully; an actively turning one closes immediately.
func (s *wsSession) goingAway(closeFn func(graceful bool)) {
	s.mu.Lock()
	s.away = true
	idle := !s.turning
	s.mu.Unlock()
	go closeFn(idle)
}

// codexKept watches a kept connection with a ticker and a non-blocking probe channel.
type codexKept struct {
	probe chan struct{}
}

func newCodexKept() *codexKept { return &codexKept{probe: make(chan struct{}, 1)} }

func (k *codexKept) probed() {
	select {
	case k.probe <- struct{}{}:
	default:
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

// backoff computes exponential retry delay for empty responses.
func backoff(base time.Duration, empties int) time.Duration {
	if empties <= 1 {
		return base
	}
	return base << (empties - 1)
}

func emptyRetries(maxEmpty int) int { return maxEmpty }
