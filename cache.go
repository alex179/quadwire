package quadwire

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"time"
)

// CachedResponse holds a serialized wire response body and metadata stored by
// ResponseCache or SemanticCache.
type CachedResponse struct {
	Body        []byte
	ContentType string
	StatusCode  int
	Usage       Usage
	CreatedAt   time.Time
}

// ResponseCache stores and retrieves deterministic responses keyed by request
// digest.
type ResponseCache interface {
	Get(ctx context.Context, key string) (*CachedResponse, bool)
	Set(ctx context.Context, key string, entry *CachedResponse, ttl time.Duration)
}

// SemanticCache looks up and stores responses indexed by embedding or semantic
// similarity over prompt text.
type SemanticCache interface {
	Lookup(ctx context.Context, model, promptText string) (*CachedResponse, bool)
	Store(ctx context.Context, model, promptText string, entry *CachedResponse)
}

type lruCacheNode struct {
	key     string
	entry   CachedResponse
	expires time.Time
}

// MemoryCache is a concurrency-safe in-memory LRU ResponseCache with TTL expiry.
type MemoryCache struct {
	mu      sync.Mutex
	maxSize int
	items   map[string]*list.Element
	order   *list.List
}

// NewMemoryCache returns an in-memory LRU cache bounded to maxEntries items
// (default 1024 if <= 0).
func NewMemoryCache(maxEntries int) *MemoryCache {
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &MemoryCache{
		maxSize: maxEntries,
		items:   make(map[string]*list.Element, maxEntries),
		order:   list.New(),
	}
}

func (c *MemoryCache) Get(_ context.Context, key string) (*CachedResponse, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	node := el.Value.(*lruCacheNode)
	if !node.expires.IsZero() && now.After(node.expires) {
		c.order.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	cp := node.entry
	cp.Body = append([]byte(nil), node.entry.Body...)
	return &cp, true
}

func (c *MemoryCache) Set(_ context.Context, key string, entry *CachedResponse, ttl time.Duration) {
	if c == nil || key == "" || entry == nil {
		return
	}
	now := time.Now()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	cp := *entry
	cp.Body = append([]byte(nil), entry.Body...)
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		node := el.Value.(*lruCacheNode)
		node.entry = cp
		node.expires = exp
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(&lruCacheNode{key: key, entry: cp, expires: exp})
	c.items[key] = el
	for c.order.Len() > c.maxSize {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.items, back.Value.(*lruCacheNode).key)
	}
}

func exactCacheKey(clientProto, model string, body []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, clientProto)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, model)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(body)
	var sum [sha256.Size]byte
	var hexBuf [sha256.Size * 2]byte
	hex.Encode(hexBuf[:], h.Sum(sum[:0]))
	return string(hexBuf[:])
}

func isDeterministicCacheable(req *Request) bool {
	if req == nil || req.Stream {
		return false
	}
	if req.CacheKey != "" {
		return true
	}
	return req.Temperature != nil && *req.Temperature == 0
}

func extractPromptText(req *Request) string {
	if req == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range req.System {
		if p.Text != "" {
			sb.WriteString(p.Text)
			sb.WriteByte('\n')
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Text != "" {
				sb.WriteString(p.Text)
				sb.WriteByte('\n')
			}
		}
	}
	return strings.TrimSpace(sb.String())
}
