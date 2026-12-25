package quadwire

import (
	"context"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// VirtualKey defines per-tenant/per-key access policies, rate caps, and USD
// budget limits enforced by the gateway before routing upstream.
type VirtualKey struct {
	Key           string
	Tenant        string
	AllowedModels []string
	MaxRPM        int
	MaxTPM        int
	BudgetUSD     float64
	Disabled      bool
}

// KeyStore authenticates caller virtual keys and tracks cumulative spend.
type KeyStore interface {
	Lookup(ctx context.Context, rawKey string) (*VirtualKey, bool)
	AddSpend(ctx context.Context, rawKey string, costUSD float64)
	SpendUSD(ctx context.Context, rawKey string) float64
}

type memKeyEntry struct {
	vk          VirtualKey
	spendMicros atomic.Int64
}

// MemoryKeyStore is a concurrency-safe in-memory KeyStore implementation.
type MemoryKeyStore struct {
	mu      sync.RWMutex
	entries map[string]*memKeyEntry
}

// NewMemoryKeyStore initializes an empty MemoryKeyStore.
func NewMemoryKeyStore() *MemoryKeyStore {
	return &MemoryKeyStore{entries: make(map[string]*memKeyEntry)}
}

// AddKey inserts or updates a VirtualKey policy.
func (s *MemoryKeyStore) AddKey(vk VirtualKey) {
	if s == nil || vk.Key == "" {
		return
	}
	cp := vk
	if len(vk.AllowedModels) > 0 {
		cp.AllowedModels = append([]string(nil), vk.AllowedModels...)
	}
	s.mu.Lock()
	if cur, ok := s.entries[vk.Key]; ok {
		cur.vk = cp
	} else {
		s.entries[vk.Key] = &memKeyEntry{vk: cp}
	}
	s.mu.Unlock()
}

// RevokeKey marks a virtual key disabled.
func (s *MemoryKeyStore) RevokeKey(rawKey string) {
	s.mu.Lock()
	if e, ok := s.entries[rawKey]; ok {
		e.vk.Disabled = true
	}
	s.mu.Unlock()
}

func (s *MemoryKeyStore) Lookup(_ context.Context, rawKey string) (*VirtualKey, bool) {
	if s == nil || rawKey == "" {
		return nil, false
	}
	s.mu.RLock()
	e, ok := s.entries[rawKey]
	if !ok {
		s.mu.RUnlock()
		return nil, false
	}
	cp := e.vk
	if len(e.vk.AllowedModels) > 0 {
		cp.AllowedModels = append([]string(nil), e.vk.AllowedModels...)
	}
	s.mu.RUnlock()
	return &cp, true
}

func (s *MemoryKeyStore) AddSpend(_ context.Context, rawKey string, costUSD float64) {
	if s == nil || rawKey == "" || costUSD <= 0 {
		return
	}
	micros := int64(math.Round(costUSD * 1e6))
	if micros <= 0 {
		return
	}
	s.mu.RLock()
	e, ok := s.entries[rawKey]
	s.mu.RUnlock()
	if ok {
		e.spendMicros.Add(micros)
	}
}

func (s *MemoryKeyStore) SpendUSD(_ context.Context, rawKey string) float64 {
	if s == nil || rawKey == "" {
		return 0
	}
	s.mu.RLock()
	e, ok := s.entries[rawKey]
	s.mu.RUnlock()
	if !ok {
		return 0
	}
	return float64(e.spendMicros.Load()) / 1e6
}

func (vk *VirtualKey) allowsModel(model string) bool {
	if vk == nil || len(vk.AllowedModels) == 0 || model == "" {
		return true
	}
	for _, pat := range vk.AllowedModels {
		if matchModelPattern(pat, model) {
			return true
		}
	}
	return false
}

func extractCallerToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
		return auth
	}
	if k := strings.TrimSpace(r.Header.Get("x-api-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		return k
	}
	return strings.TrimSpace(r.Header.Get("api-key"))
}
