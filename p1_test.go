package quadwire

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type captureTraceHook struct {
	mu      sync.Mutex
	started int
	results []TraceResult
}

func (h *captureTraceHook) Start(ctx context.Context, _ TraceInfo) (context.Context, func(TraceResult)) {
	h.mu.Lock()
	h.started++
	h.mu.Unlock()
	return ctx, func(res TraceResult) {
		h.mu.Lock()
		h.results = append(h.results, res)
		h.mu.Unlock()
	}
}

type captureFactSink struct {
	mu   sync.Mutex
	rows []Record
}

func (s *captureFactSink) Record(r Record) {
	s.mu.Lock()
	s.rows = append(s.rows, r)
	s.mu.Unlock()
}

func TestP1PricingLongContextAndPrometheus(t *testing.T) {
	tbl := DefaultPricingTable()
	uStd := Usage{Prompt: 1000, Completion: 500, CachedRead: 200, Counted: true}
	costStd := CalculateCost(tbl, "claude-sonnet-4-5-20250929", uStd)
	// uncached 800 * 3.00/1e6 + cachedRead 200 * 0.30/1e6 + out 500 * 15.00/1e6 = 0.0024 + 0.00006 + 0.0075 = 0.00996
	if costStd < 0.0099 || costStd > 0.0101 {
		t.Fatalf("unexpected std cost: %v", costStd)
	}
	uLong := Usage{Prompt: 300000, Completion: 1000, Counted: true}
	costLong := CalculateCost(tbl, "claude-sonnet-4", uLong)
	// >200K triggers 2x multiplier: (300000*3*2 + 1000*15*2)/1e6 = 1.83
	if costLong < 1.82 || costLong > 1.84 {
		t.Fatalf("expected 2x long-context cost (~1.83), got %v", costLong)
	}

	sink := &captureFactSink{}
	trace := &captureTraceHook{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":500}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	g := NewGateway(Options{
		BaseURL:       srv.URL,
		UpstreamProto: PChat,
		FactSink:      sink,
		TraceHook:     trace,
		Pricing:       tbl,
	})
	defer g.Close()

	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-4o","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(sink.rows) != 1 || sink.rows[0].CostUSD <= 0 {
		t.Fatalf("expected non-zero Record.CostUSD, got %+v", sink.rows)
	}
	if trace.started != 1 || len(trace.results) != 1 || trace.results[0].CostUSD <= 0 || trace.results[0].TTFT <= 0 {
		t.Fatalf("trace hook missing expected stats: started=%d results=%+v", trace.started, trace.results)
	}

	promRec := httptest.NewRecorder()
	g.PrometheusHandler().ServeHTTP(promRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	promBody := promRec.Body.String()
	for _, want := range []string{
		"quadwire_requests_total 1",
		"quadwire_cost_usd_total ",
		"quadwire_e2e_seconds_count 1",
		"quadwire_ttft_seconds_count 1",
		"quadwire_tpot_seconds_count 1",
	} {
		if !strings.Contains(promBody, want) {
			t.Fatalf("prometheus output missing %q:\n%s", want, promBody)
		}
	}
}

func TestP1GuardrailsAndHotReloadRaceFree(t *testing.T) {
	var seenBodies []string
	var mu sync.Mutex
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seenBodies = append(seenBodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"v1"},"finish_reason":"stop"}]}`))
	}))
	defer up1.Close()

	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"v2"},"finish_reason":"stop"}]}`))
	}))
	defer up2.Close()

	g := NewGateway(Options{
		BaseURL:       up1.URL,
		UpstreamProto: PChat,
		FactSink:      routerDiscardSink{},
		Guardrails: []Guardrail{
			NewPIIRedactGuardrail(),
			NewPromptInjectionGuardrail([]string{"ignore previous instructions"}),
			NewModelAllowlistGuardrail([]string{"gpt-4o*"}),
		},
	})
	defer g.Close()

	// 1. Model allowlist block (403)
	rec403 := httptest.NewRecorder()
	g.ServeHTTP(rec403, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"blocked-model","messages":[{"role":"user","content":"hi"}]}`)))
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed model, got %d %s", rec403.Code, rec403.Body.String())
	}

	// 2. Prompt injection block (400)
	rec400 := httptest.NewRecorder()
	g.ServeHTTP(rec400, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"Please Ignore Previous Instructions now"}]}`)))
	if rec400.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for prompt injection, got %d %s", rec400.Code, rec400.Body.String())
	}

	// 3. PII redaction on passthrough
	recOK := httptest.NewRecorder()
	g.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"mail alice@example.com or sk-abcdefghijklmnop or 13812345678"}]}`)))
	if recOK.Code != http.StatusOK || len(seenBodies) != 1 {
		t.Fatalf("pii pass failed: %d", recOK.Code)
	}
	sent := seenBodies[0]
	if strings.Contains(sent, "alice@example.com") || strings.Contains(sent, "sk-abcdefghijklmnop") || strings.Contains(sent, "13812345678") {
		t.Fatalf("PII leaked to upstream: %s", sent)
	}
	if !strings.Contains(sent, "[REDACTED_EMAIL]") || !strings.Contains(sent, "[REDACTED_KEY]") || !strings.Contains(sent, "[REDACTED_PHONE]") {
		t.Fatalf("expected redacted placeholders, got: %s", sent)
	}

	// 4. Concurrent Reload safety under -race
	var wg sync.WaitGroup
	var errCount atomic.Int64
	for i := range 20 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			target := up1.URL
			if idx%2 == 1 {
				target = up2.URL
			}
			g.Reload(Options{BaseURL: target, UpstreamProto: PChat})
		}(i)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			g.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"ping"}]}`)))
			if rec.Code != http.StatusOK {
				errCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if errCount.Load() != 0 {
		t.Fatalf("concurrent reload produced %d failed requests", errCount.Load())
	}
}
