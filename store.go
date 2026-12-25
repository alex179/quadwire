package quadwire

import (
	"context"
	"sync"
	"time"
)

// RateLimitStore abstracts per-key RPM/TPM rate limiting and session concurrency
// so callers can plug in distributed backends (e.g. Redis) for multi-replica
// deployments while defaulting to zero-dependency local memory.
type RateLimitStore interface {
	AllowRPM(ctx context.Context, key string, limit int, window time.Duration) (allowed bool, retryAfter time.Duration, err error)
	AllowTPM(ctx context.Context, key string, estTokens, limit int, window time.Duration) (allowed bool, retryAfter time.Duration, err error)
	AddTPM(ctx context.Context, key string, tokens int, window time.Duration) error
	AcquireSession(ctx context.Context, key string, cap int) (release func(), allowed bool, err error)
}

// MemoryRateLimitStore is a concurrency-safe in-memory RateLimitStore using
// rolling minute windows and per-key session counters.
type MemoryRateLimitStore struct {
	mu       sync.RWMutex
	rpms     map[string]*rpmWindow
	tpms     map[string]*tpmWindow
	sessions map[string]int
}

// NewMemoryRateLimitStore creates a MemoryRateLimitStore instance.
func NewMemoryRateLimitStore() *MemoryRateLimitStore {
	return &MemoryRateLimitStore{
		rpms:     make(map[string]*rpmWindow),
		tpms:     make(map[string]*tpmWindow),
		sessions: make(map[string]int),
	}
}

func (s *MemoryRateLimitStore) AllowRPM(_ context.Context, key string, limit int, _ time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	s.mu.RLock()
	w := s.rpms[key]
	s.mu.RUnlock()
	if w == nil || w.limit != limit {
		s.mu.Lock()
		w = s.rpms[key]
		if w == nil || w.limit != limit {
			w = newRPM(limit)
			s.rpms[key] = w
		}
		s.mu.Unlock()
	}
	ok, retry := w.reserve(time.Now())
	return ok, retry, nil
}

func (s *MemoryRateLimitStore) AllowTPM(_ context.Context, key string, estTokens, limit int, _ time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	s.mu.RLock()
	w := s.tpms[key]
	s.mu.RUnlock()
	if w == nil || w.limit != limit {
		s.mu.Lock()
		w = s.tpms[key]
		if w == nil || w.limit != limit {
			w = newTPM(limit)
			s.tpms[key] = w
		}
		s.mu.Unlock()
	}
	ok, retry := w.allow(time.Now(), estTokens)
	return ok, retry, nil
}

func (s *MemoryRateLimitStore) AddTPM(_ context.Context, key string, tokens int, _ time.Duration) error {
	if tokens <= 0 {
		return nil
	}
	s.mu.RLock()
	w := s.tpms[key]
	s.mu.RUnlock()
	if w != nil {
		w.add(time.Now(), tokens)
	}
	return nil
}

func (s *MemoryRateLimitStore) AcquireSession(_ context.Context, key string, cap int) (func(), bool, error) {
	if cap <= 0 {
		return func() {}, true, nil
	}
	s.mu.Lock()
	if s.sessions[key] >= cap {
		s.mu.Unlock()
		return nil, false, nil
	}
	s.sessions[key]++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.sessions[key]--
		if s.sessions[key] <= 0 {
			delete(s.sessions, key)
		}
		s.mu.Unlock()
	}, true, nil
}
