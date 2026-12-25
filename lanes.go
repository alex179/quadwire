package quadwire

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------------------
// lanes: per-provider/account FIFO concurrency gate
// ---------------------------------------------------------------------------

type lane struct {
	limit   int
	out     int
	ended   time.Time
	waiters []chan struct{}
}

type lanes struct {
	mu    sync.Mutex
	m     map[string]*lane
	ended map[string]time.Time
}

func newLanes() *lanes {
	return &lanes{m: map[string]*lane{}, ended: map[string]time.Time{}}
}

// take acquires a slot on who (key, account, or provider). A lane with limit 0
// never waits (uncounted).
func (l *lanes) take(ctx context.Context, who string) (func(), bool) {
	l.mu.Lock()
	ln := l.m[who]
	if ln == nil {
		ln = &lane{}
		l.m[who] = ln
	}
	if ln.limit == 0 {
		l.mu.Unlock()
		return func() {}, true
	}

	release := func() {
		l.mu.Lock()
		ln.out--
		now := time.Now()
		ln.ended = now
		l.ended[who] = now
		l.wakeLocked(ln)
		l.mu.Unlock()
	}

	if ln.out < ln.limit {
		ln.out++
		l.mu.Unlock()
		return release, true
	}

	wake := make(chan struct{})
	ln.waiters = append(ln.waiters, wake)
	l.mu.Unlock()

	select {
	case <-wake:
		return release, true
	case <-ctx.Done():
		l.mu.Lock()
		idx := slices.Index(ln.waiters, wake)
		if idx >= 0 {
			ln.waiters = slices.Delete(ln.waiters, idx, idx+1)
		} else {
			// Releaser already popped wake and incremented ln.out.
			ln.out--
			l.wakeLocked(ln)
		}
		l.mu.Unlock()
		return nil, false
	}
}

func popWaiter(q []chan struct{}) (chan struct{}, []chan struct{}) {
	w := q[0]
	q[0] = nil
	q = q[1:]
	if len(q) == 0 {
		return w, nil
	}
	if cap(q) > 64 && len(q)*4 < cap(q) {
		shrunk := make([]chan struct{}, len(q))
		copy(shrunk, q)
		q = shrunk
	}
	return w, q
}

func (l *lanes) wakeLocked(ln *lane) {
	if len(ln.waiters) > 0 && ln.out < ln.limit {
		var w chan struct{}
		w, ln.waiters = popWaiter(ln.waiters)
		ln.out++
		close(w)
	}
}

// ---------------------------------------------------------------------------
// keySlotGate: per-gateway-key FIFO concurrency gate
// ---------------------------------------------------------------------------

type keySlotGate struct {
	defaultCap int
	mu         sync.Mutex
	caps       map[string]int
	noQueue    map[string]bool
	waiters    map[string][]chan struct{}
	out        map[string]int
}

func newKeySlotGate() *keySlotGate {
	return &keySlotGate{
		caps:    map[string]int{},
		noQueue: map[string]bool{},
		waiters: map[string][]chan struct{}{},
		out:     map[string]int{},
	}
}

func (g *keySlotGate) capFor(key string) int {
	if c := g.caps[key]; c > 0 {
		return c
	}
	return g.defaultCap
}

func (g *keySlotGate) setDefaultCap(c int) {
	g.mu.Lock()
	g.defaultCap = c
	g.mu.Unlock()
}

func (g *keySlotGate) setCap(key, issuer string, cap int, noQueue bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cap > 0 {
		g.caps[key] = cap
	}
	g.noQueue[key] = noQueue
	_ = issuer
}

func (g *keySlotGate) acquire(ctx context.Context, key string) (func(), bool) {
	g.mu.Lock()
	cap := g.capFor(key)
	if cap == 0 {
		g.mu.Unlock()
		return func() {}, true
	}

	release := func() {
		g.mu.Lock()
		g.out[key]--
		g.wake(key)
		if g.out[key] == 0 && len(g.waiters[key]) == 0 {
			delete(g.out, key)
			delete(g.waiters, key)
		}
		g.mu.Unlock()
	}

	if g.out[key] < cap {
		g.out[key]++
		g.mu.Unlock()
		return release, true
	}
	if g.noQueue[key] {
		g.mu.Unlock()
		return nil, false
	}
	wake := make(chan struct{})
	g.waiters[key] = append(g.waiters[key], wake)
	g.mu.Unlock()

	select {
	case <-wake:
		return release, true
	case <-ctx.Done():
		g.mu.Lock()
		q := g.waiters[key]
		idx := slices.Index(q, wake)
		if idx >= 0 {
			q = slices.Delete(q, idx, idx+1)
			if len(q) == 0 {
				delete(g.waiters, key)
			} else {
				g.waiters[key] = q
			}
		} else {
			// wake() already popped this waiter and incremented g.out[key].
			g.out[key]--
			g.wake(key)
			if g.out[key] == 0 && len(g.waiters[key]) == 0 {
				delete(g.out, key)
				delete(g.waiters, key)
			}
		}
		g.mu.Unlock()
		return nil, false
	}
}

func (g *keySlotGate) wake(key string) {
	if q := g.waiters[key]; len(q) > 0 && g.out[key] < g.capFor(key) {
		g.out[key]++
		var w chan struct{}
		w, q = popWaiter(q)
		if len(q) == 0 {
			delete(g.waiters, key)
		} else {
			g.waiters[key] = q
		}
		close(w)
	}
}

// ---------------------------------------------------------------------------
// sessionCap: per-key active conversation cap
// ---------------------------------------------------------------------------

type sessionCap struct {
	defaultCap int
	mu         sync.Mutex
	caps       map[string]int
	out        map[string]int
	realtime   atomic.Int64
}

func (s *sessionCap) setDefaultCap(c int) {
	s.mu.Lock()
	s.defaultCap = c
	s.mu.Unlock()
}

func (s *sessionCap) enter(key string, socket bool) (func(), bool) {
	s.mu.Lock()
	cap := s.caps[key]
	if cap == 0 {
		cap = s.defaultCap
	}
	if cap == 0 {
		s.mu.Unlock()
		return func() {}, true
	}
	if s.out[key] >= cap {
		s.mu.Unlock()
		return nil, false
	}
	if socket {
		s.realtime.Add(1)
	}
	s.out[key]++
	s.mu.Unlock()
	return func() {
		if socket {
			s.realtime.Add(-1)
		}
		s.mu.Lock()
		s.out[key]--
		if s.out[key] <= 0 {
			delete(s.out, key)
		}
		s.mu.Unlock()
	}, true
}

// ---------------------------------------------------------------------------
// rpmWindow: rolling 60s+1s rate limit window backed by a fixed ring buffer
// ---------------------------------------------------------------------------

type rpmWindow struct {
	mu      sync.Mutex
	ring    []time.Time
	head    int
	count   int
	limit   int
	slack   time.Duration
	longest time.Duration
}

func newRPM(limit int) *rpmWindow {
	if limit < 0 {
		limit = 0
	}
	initCap := limit
	if initCap > 256 {
		initCap = 256
	}
	return &rpmWindow{
		ring:    make([]time.Time, initCap),
		limit:   limit,
		slack:   time.Second,
		longest: 2 * time.Minute,
	}
}

func (w *rpmWindow) growLocked() {
	cur := len(w.ring)
	newLen := cur * 2
	if newLen < 64 {
		newLen = 64
	}
	if newLen > w.limit {
		newLen = w.limit
	}
	if newLen <= cur {
		return
	}
	next := make([]time.Time, newLen)
	if w.count > 0 && cur > 0 {
		first := cur - w.head
		if first >= w.count {
			copy(next, w.ring[w.head:w.head+w.count])
		} else {
			copy(next, w.ring[w.head:])
			copy(next[first:], w.ring[:w.count-first])
		}
	}
	w.ring = next
	w.head = 0
}

// reserve reports room now, or when the window opens.
func (w *rpmWindow) reserve(now time.Time) (ok bool, retryAfter time.Duration) {
	if w.limit <= 0 {
		return true, 0
	}
	span := time.Minute + w.slack
	w.mu.Lock()
	defer w.mu.Unlock()

	for w.count > 0 && now.Sub(w.ring[w.head]) >= span {
		w.ring[w.head] = time.Time{}
		w.head = (w.head + 1) % len(w.ring)
		w.count--
	}
	if w.count < w.limit {
		if w.count == len(w.ring) {
			w.growLocked()
		}
		tail := (w.head + w.count) % len(w.ring)
		w.ring[tail] = now
		w.count++
		return true, 0
	}
	open := w.ring[w.head].Add(span)
	return false, open.Sub(now)
}

func (w *rpmWindow) giveBack(now time.Time) {
	if w.limit <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := w.count - 1; i >= 0; i-- {
		idx := (w.head + i) % len(w.ring)
		if w.ring[idx].Equal(now) {
			for j := i; j < w.count-1; j++ {
				cur := (w.head + j) % len(w.ring)
				nxt := (w.head + j + 1) % len(w.ring)
				w.ring[cur] = w.ring[nxt]
			}
			last := (w.head + w.count - 1) % len(w.ring)
			w.ring[last] = time.Time{}
			w.count--
			return
		}
	}
}

// ---------------------------------------------------------------------------
// tpmWindow: rolling 60s+1s token-per-minute window
// ---------------------------------------------------------------------------

type tpmEntry struct {
	at     time.Time
	tokens int
}

type tpmWindow struct {
	mu      sync.Mutex
	entries []tpmEntry
	sum     int
	limit   int
	slack   time.Duration
}

func newTPM(limit int) *tpmWindow {
	if limit < 0 {
		limit = 0
	}
	return &tpmWindow{
		limit: limit,
		slack: time.Second,
	}
}

func (w *tpmWindow) pruneLocked(now time.Time) {
	span := time.Minute + w.slack
	cut := 0
	for cut < len(w.entries) && now.Sub(w.entries[cut].at) >= span {
		w.sum -= w.entries[cut].tokens
		cut++
	}
	if cut > 0 {
		copy(w.entries, w.entries[cut:])
		w.entries = w.entries[:len(w.entries)-cut]
		if len(w.entries) == 0 {
			w.sum = 0
		}
	}
}

func (w *tpmWindow) allow(now time.Time, est int) (bool, time.Duration) {
	if w.limit <= 0 {
		return true, 0
	}
	if est < 0 {
		est = 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(now)
	if w.sum == 0 || w.sum+est <= w.limit {
		return true, 0
	}
	open := w.entries[0].at.Add(time.Minute + w.slack)
	wait := open.Sub(now)
	if wait <= 0 {
		wait = time.Millisecond
	}
	return false, wait
}

func (w *tpmWindow) add(now time.Time, tokens int) {
	if w.limit <= 0 || tokens <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(now)
	if n := len(w.entries); n > 0 {
		last := &w.entries[n-1]
		if dt := now.Sub(last.at); dt >= 0 && dt < time.Millisecond {
			last.tokens += tokens
			w.sum += tokens
			return
		}
	}
	w.entries = append(w.entries, tpmEntry{at: now, tokens: tokens})
	w.sum += tokens
}

type tpmRefused struct{ retryAfter time.Duration }

func (e *tpmRefused) Error() string             { return "tpm: token budget exhausted for the minute" }
func (e *tpmRefused) RetryAfter() time.Duration { return e.retryAfter }
