package quadwire

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type spyRateLimitStore struct {
	inner     *MemoryRateLimitStore
	tpmAllows atomic.Int64
	tpmAdds   atomic.Int64
}

func (s *spyRateLimitStore) AllowRPM(ctx context.Context, key string, limit int, w time.Duration) (bool, time.Duration, error) {
	return s.inner.AllowRPM(ctx, key, limit, w)
}

func (s *spyRateLimitStore) AllowTPM(ctx context.Context, key string, est, limit int, w time.Duration) (bool, time.Duration, error) {
	s.tpmAllows.Add(1)
	return s.inner.AllowTPM(ctx, key, est, limit, w)
}

func (s *spyRateLimitStore) AddTPM(ctx context.Context, key string, tokens int, w time.Duration) error {
	s.tpmAdds.Add(1)
	return s.inner.AddTPM(ctx, key, tokens, w)
}

func (s *spyRateLimitStore) AcquireSession(ctx context.Context, key string, cap int) (func(), bool, error) {
	return s.inner.AcquireSession(ctx, key, cap)
}

type mockSemanticCache struct {
	mu    sync.Mutex
	items map[string]*CachedResponse
	hits  int
}

func (m *mockSemanticCache) Lookup(_ context.Context, model, text string) (*CachedResponse, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.items[model+"|"+strings.ToLower(strings.TrimSpace(text))]; ok {
		m.hits++
		return c, true
	}
	return nil, false
}

func (m *mockSemanticCache) Store(_ context.Context, model, text string, entry *CachedResponse) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = make(map[string]*CachedResponse)
	}
	m.items[model+"|"+strings.ToLower(strings.TrimSpace(text))] = entry
}

func TestP2ExactAndSemanticCacheAndDistributedStore(t *testing.T) {
	var upstreamHits atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"deterministic answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4}}`))
	}))
	defer up.Close()

	spyStore := &spyRateLimitStore{inner: NewMemoryRateLimitStore()}
	exactCache := NewMemoryCache(16)
	semCache := &mockSemanticCache{}

	g := NewGateway(Options{
		BaseURL:        up.URL,
		UpstreamProto:  PChat,
		FactSink:       routerDiscardSink{},
		TPMWindows:     map[string]int{"": 100000},
		RateLimitStore: spyStore,
		Cache:          exactCache,
		SemanticCache:  semCache,
		CacheTTL:       time.Minute,
	})
	defer g.Close()

	// 1. First request misses cache and hits upstream
	body := `{"model":"gpt-4o","temperature":0,"messages":[{"role":"user","content":"Hello Cache"}]}`
	rec1 := httptest.NewRecorder()
	g.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-Quadwire-Cache") != "MISS" {
		t.Fatalf("first call expected MISS, got code=%d hdr=%q", rec1.Code, rec1.Header().Get("X-Quadwire-Cache"))
	}

	// 2. Identical request hits exact cache (no upstream hit)
	rec2 := httptest.NewRecorder()
	g.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-Quadwire-Cache") != "HIT" {
		t.Fatalf("second call expected exact HIT, got code=%d hdr=%q", rec2.Code, rec2.Header().Get("X-Quadwire-Cache"))
	}

	// 3. Different spacing hits semantic cache (no upstream hit)
	bodySem := `{"model":"gpt-4o","temperature":0,"messages":[{"role":"user","content":"  hello cache  "}]}`
	rec3 := httptest.NewRecorder()
	g.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(bodySem)))
	if rec3.Code != http.StatusOK || rec3.Header().Get("X-Quadwire-Cache") != "HIT" {
		t.Fatalf("third call expected semantic HIT, got code=%d hdr=%q", rec3.Code, rec3.Header().Get("X-Quadwire-Cache"))
	}

	if upstreamHits.Load() != 1 || g.Stats().CacheHitsTotal != 2 || semCache.hits != 1 {
		t.Fatalf("unexpected cache counts: upstream=%d stats=%+v semHits=%d", upstreamHits.Load(), g.Stats(), semCache.hits)
	}
	if spyStore.tpmAllows.Load() != 1 || spyStore.tpmAdds.Load() != 1 {
		t.Fatalf("expected RateLimitStore calls allows=1 adds=1, got allows=%d adds=%d", spyStore.tpmAllows.Load(), spyStore.tpmAdds.Load())
	}
}

func TestP2VirtualKeyAuthAllowlistAndBudget(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100000,"completion_tokens":100000}}`))
	}))
	defer up.Close()

	ks := NewMemoryKeyStore()
	ks.AddKey(VirtualKey{
		Key:           "vk_tenant_a",
		Tenant:        "acme",
		AllowedModels: []string{"gpt-4o*"},
		BudgetUSD:     0.50,
	})
	ks.AddKey(VirtualKey{
		Key:      "vk_disabled",
		Disabled: true,
	})

	g := NewGateway(Options{
		BaseURL:       up.URL,
		UpstreamProto: PChat,
		FactSink:      routerDiscardSink{},
		KeyStore:      ks,
		Pricing:       DefaultPricingTable(),
	})
	defer g.Close()

	send := func(tok, model string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}

	if r := send("", "gpt-4o"); r.Code != http.StatusUnauthorized {
		t.Fatalf("missing token want 401, got %d", r.Code)
	}
	if r := send("vk_disabled", "gpt-4o"); r.Code != http.StatusUnauthorized {
		t.Fatalf("disabled key want 401, got %d", r.Code)
	}
	if r := send("vk_tenant_a", "claude-opus-4"); r.Code != http.StatusForbidden {
		t.Fatalf("disallowed model want 403, got %d", r.Code)
	}

	// gpt-4o 100k in ($0.25) + 100k out ($1.00) = $1.25 > $0.50 budget after first request
	if r := send("vk_tenant_a", "gpt-4o"); r.Code != http.StatusOK {
		t.Fatalf("first valid call want 200, got %d %s", r.Code, r.Body.String())
	}
	if spend := ks.SpendUSD(context.Background(), "vk_tenant_a"); spend < 1.24 || spend > 1.26 {
		t.Fatalf("unexpected tracked spend: %v", spend)
	}
	if r := send("vk_tenant_a", "gpt-4o"); r.Code != http.StatusPaymentRequired {
		t.Fatalf("budget exceeded want 402, got %d %s", r.Code, r.Body.String())
	}
}

func TestP2MediaJobsCrossVendorTranslation(t *testing.T) {
	// DashScope Wanx <-> Doubao Ark Seedance <-> Gemini Veo
	wanxReq := []byte(`{"model":"wanx2.1-t2v-turbo","input":{"prompt":"a cat surfing"},"parameters":{"size":"1280*720","duration":5}}`)
	ir, err := ParseMediaJob(DialectQwen, wanxReq)
	if err != nil || ir.Kind != "video" || ir.DurationSec != 5 || ir.Prompt != "a cat surfing" {
		t.Fatalf("wanx parse failed: %+v err=%v", ir, err)
	}
	arkOut, err := BuildMediaJob(DialectDoubao, ir)
	if err != nil || !strings.Contains(string(arkOut), `"content"`) || !strings.Contains(string(arkOut), `"duration":5`) {
		t.Fatalf("ark build failed: %s err=%v", arkOut, err)
	}
	veoOut, err := BuildMediaJob(DialectGemini, ir)
	if err != nil || !strings.Contains(string(veoOut), `"instances"`) || !strings.Contains(string(veoOut), `"durationSeconds":5`) {
		t.Fatalf("veo build failed: %s err=%v", veoOut, err)
	}

	stGem, err := DecodeMediaJobStatus(DialectGemini, []byte(`{"name":"op_1","done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"https://cdn.example.com/v.mp4"}}]}}}`))
	if err != nil || stGem.Status != "succeeded" || len(stGem.OutputURLs) != 1 {
		t.Fatalf("gemini media job status wrong: %+v err=%v", stGem, err)
	}
	stQwen, err := DecodeMediaJobStatus(DialectQwen, []byte(`{"output":{"task_id":"t1","task_status":"SUCCEEDED","video_url":"https://qwen.example.com/v.mp4"}}`))
	if err != nil || stQwen.Status != "succeeded" || len(stQwen.OutputURLs) != 1 {
		t.Fatalf("qwen media job status wrong: %+v err=%v", stQwen, err)
	}
}
