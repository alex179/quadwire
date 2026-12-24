package quadwire

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------------------
// lanes: provider MaxConcurrency (concurrency.go)
//
// "How many requests may be out at the vendor at once on each of its keys
// or accounts... One more waits in a queue of no bound, in the order it
// came... A request whose agent goes away while it waits leaves the queue
// and is never sent."
//
// freed is closed and made afresh on every release: a waiter looks at it,
// then scans other lanes for room (waitMate) unless the group says
// WaitFull. ended is when a turn last gave its slot back — usage is
// recounted after it (cap_near.go).
// ---------------------------------------------------------------------------

type lane struct {
	limit int
	out   int
	ended time.Time
}

type lanes struct {
	mu    sync.Mutex
	m     map[string]*lane
	freed chan struct{}
	ended map[string]time.Time
}

func newLanes() *lanes {
	return &lanes{m: map[string]*lane{}, freed: make(chan struct{}), ended: map[string]time.Time{}}
}

// take acquires a slot on who (the key, the account, else the provider).
// A lane with limit 0 never waits (uncounted). The returned release closes
// freed; calling it twice is the caller's bug, as in magpie the slot is
// held until the handler returns — a stream's to its end.
func (l *lanes) take(ctx context.Context, who string) (func(), bool) {
	l.mu.Lock()
	ln := l.m[who]
	if ln == nil {
		ln = &lane{}
		l.m[who] = ln
	}
	if ln.limit == 0 {
		l.mu.Unlock()
		return func() {}, true // uncounted: no slot, never waits
	}
	if ln.out < ln.limit {
		ln.out++
		l.mu.Unlock()
		return func() {
			l.mu.Lock()
			ln.out--
			l.ended[who] = time.Now()
			close(l.freed)
			l.freed = make(chan struct{})
			l.mu.Unlock()
		}, true
	}
	l.mu.Unlock()
	// queue of no bound, in the order it came; waitMate scans for a lane
	// with room (a full member yields to its mates unless Group.WaitFull).
	// freed is snapshotted under the lock: the releaser closes and remakes
	// it, so reading the field unlocked races the write (go test -race).
	for {
		l.mu.Lock()
		freed := l.freed
		l.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, false // agent gone: leaves the queue, never sent
		}
		l.mu.Lock()
		if ln.out < ln.limit {
			ln.out++
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				ln.out--
				l.ended[who] = time.Now()
				close(l.freed)
				l.freed = make(chan struct{})
				l.mu.Unlock()
			}, true
		}
		if mate, ok := l.mate(); ok {
			l.mu.Unlock()
			return mate, true
		}
		l.mu.Unlock()
	}
}

// mate is another lane with room; magpie prefers the same provider's.
func (l *lanes) mate() (func(), bool) {
	for who, ln := range l.m {
		if ln.limit > 0 && ln.out < ln.limit {
			ln.out++
			return func() {
				l.mu.Lock()
				l.m[who].out--
				l.ended[who] = time.Now()
				close(l.freed)
				l.freed = make(chan struct{})
				l.mu.Unlock()
			}, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// keySlots: gateway key MaxConcurrency (key_slots.go)
//
// "How many of its requests may be in flight at once. One more waits in
// the key's queue, in the order it came, with no bound... A slot is held
// until the handler returns: a stream's to its end. A key issued under
// another waits for a slot of its own, then one of its issuer's."
//
// eager routes wait before their handler begins; lazy routes (serve's
// tries) wait inside the try (keySlot) so a streaming agent is kept alive
// while it waits (keepQueued). NoQueue refuses at once with a 429 +
// Retry-After in the request's own API shape.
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
	return &keySlotGate{caps: map[string]int{}, noQueue: map[string]bool{}, waiters: map[string][]chan struct{}{}, out: map[string]int{}}
}

// setCap records a key's MaxConcurrency; a key under another is chained:
// acquire takes its own gate's slot then its issuer's, so issued keys hold
// no more at once than the issuer does.
func (g *keySlotGate) setCap(key, issuer string, cap int, noQueue bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cap > 0 {
		g.caps[key] = cap
	}
	g.noQueue[key] = noQueue
	_ = issuer // chain order is the caller's composition (issue.go)
}

func (g *keySlotGate) acquire(ctx context.Context, key string) (func(), bool) {
	g.mu.Lock()
	cap := g.caps[key]
	if cap == 0 {
		cap = g.defaultCap
	}
	if cap == 0 {
		g.mu.Unlock()
		return func() {}, true
	}
	if g.out[key] < cap {
		g.out[key]++
		g.mu.Unlock()
		return func() {
			g.mu.Lock()
			g.out[key]--
			g.wake(key)
			g.mu.Unlock()
		}, true
	}
	if g.noQueue[key] {
		g.mu.Unlock()
		return nil, false // 429 in its API's shape, Retry-After, whole reply
	}
	wake := make(chan struct{})
	g.waiters[key] = append(g.waiters[key], wake)
	g.mu.Unlock()
	select {
	case <-wake:
		return func() {
			g.mu.Lock()
			g.out[key]--
			g.wake(key)
			g.mu.Unlock()
		}, true
	case <-ctx.Done():
		g.mu.Lock()
		g.waiters[key] = slices.DeleteFunc(g.waiters[key], func(c chan struct{}) bool { return c == wake })
		g.mu.Unlock()
		return nil, false // agent gone while waiting: nothing is sent
	}
}

func (g *keySlotGate) wake(key string) {
	if q := g.waiters[key]; len(q) > 0 && g.out[key] < g.caps[key] {
		g.out[key]++
		g.waiters[key] = q[1:]
		close(q[0])
	}
}

// ---------------------------------------------------------------------------
// keySessions: MaxSessions on conversation routes (session_cap.go)
//
// "One of a conversation active on the key goes on, one that would open
// one more past its limit is refused with a 429 that names the limit,
// before any provider is asked." A realtime socket is a conversation of
// its own, held while it lasts (realtimeSessionN).
// ---------------------------------------------------------------------------

type sessionCap struct {
	defaultCap int
	mu         sync.Mutex
	caps       map[string]int
	out        map[string]int
	realtime   atomic.Int64
}

func (s *sessionCap) enter(key string, socket bool) (func(), bool) {
	s.mu.Lock()
	cap := s.caps[key]
	if cap == 0 {
		cap = s.defaultCap
	}
	if cap == 0 {
		// no cap on this key: nothing is counted or waited
		s.mu.Unlock()
		return func() {}, true
	}
	if s.out[key] >= cap && !socket {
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
		s.mu.Unlock()
	}, true
}

// ---------------------------------------------------------------------------
// rpm: provider MaxRPM, rolling window (rpm.go)
//
// "Room is there when fewer than the limit fall in the last minute, and
// else the next goes a minute after the limit-th from the end." rpmSlack
// (1s) is added to the window: the vendor counts on ARRIVAL, and the
// first on a connection arrives a dial+TLS later than the next — without
// slack the vendor could see one more than the limit in its own minute.
// A try waits for room AFTER it has its concurrency slot, right before it
// is sent, so the minute counts when it really goes. A waiter past
// rpmLongest (2min) is turned away with a 429 whose Retry-After is when it
// could go. Nothing waits while holding the mutex.
// ---------------------------------------------------------------------------

type rpmWindow struct {
	mu      sync.Mutex
	times   []time.Time // only grow, so the list stays in order
	limit   int
	slack   time.Duration
	longest time.Duration
}

func newRPM(limit int) *rpmWindow {
	return &rpmWindow{limit: limit, slack: time.Second, longest: 2 * time.Minute}
}

// reserve reports room now, or when the window opens. A taken-back entry
// (its agent gone) only leaves more room, so removal is by identity.
func (w *rpmWindow) reserve(now time.Time) (ok bool, retryAfter time.Duration) {
	span := time.Minute + w.slack
	w.mu.Lock()
	defer w.mu.Unlock()
	cut := 0
	for cut < len(w.times) && now.Sub(w.times[cut]) >= span {
		cut++
	}
	w.times = w.times[cut:]
	if len(w.times) < w.limit {
		w.times = append(w.times, now)
		return true, 0
	}
	open := w.times[0].Add(span)
	if open.Sub(now) > w.longest {
		return false, open.Sub(now) // 429 + Retry-After
	}
	return false, open.Sub(now)
}

func (w *rpmWindow) giveBack(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.times) > 0 {
		w.times = w.times[:len(w.times)-1]
	}
}
