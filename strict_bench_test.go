package quadwire

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildStrictPayload(targetBytes int) []byte {
	const prefix = `{"model":"gpt-4o","temperature":0.7,"messages":[{"role":"user","content":"`
	const suffix = `"}]}`
	pad := targetBytes - len(prefix) - len(suffix)
	if pad < 16 {
		pad = 16
	}
	var b bytes.Buffer
	b.Grow(len(prefix) + pad + len(suffix))
	b.WriteString(prefix)
	b.Write(bytes.Repeat([]byte("a"), pad))
	b.WriteString(suffix)
	return b.Bytes()
}

func BenchmarkStrict_RewriteJSONModel(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{"32K", 32 * 1024},
		{"200K", 200 * 1024},
		{"1M", 1024 * 1024},
		{"2M", 2 * 1024 * 1024},
	}
	for _, tc := range sizes {
		payload := buildStrictPayload(tc.bytes)
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				out := rewriteJSONModel(payload, "claude-sonnet-4-20250514")
				if len(out) == 0 || out[0] != '{' {
					b.Fatal("unexpected rewrite output")
				}
			}
		})
	}
}

func BenchmarkStrict_RouterSelect(b *testing.B) {
	cands := make([]Candidate, 0, 16)
	for i := range 16 {
		cands = append(cands, Candidate{
			Name:     fmt.Sprintf("cand-%d", i),
			BaseURL:  fmt.Sprintf("https://up-%d.example.com", i),
			Proto:    PChat,
			Models:   []string{"gpt-4o*", "claude-*"},
			Priority: i / 6,
			Weight:   (i % 5) + 1,
		})
	}
	router := newCandidateRouter(cands)
	isShunned := func(host string) bool {
		return host == "up-0.example.com" || host == "up-3.example.com"
	}

	b.Run("Serial", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got := router.selectFor("gpt-4o", isShunned)
			if len(got) == 0 {
				b.Fatal("empty selection")
			}
		}
	})

	b.Run("Parallel", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				got := router.selectFor("gpt-4o", isShunned)
				if len(got) == 0 {
					b.Fatal("empty selection")
				}
			}
		})
	})
}

func BenchmarkStrict_BedrockSigV4(b *testing.B) {
	body := buildStrictPayload(4096)
	auth := BedrockAuth{
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		SessionToken:    "IQoJb3JpZ2luX2VjECoaCXVzLWVhc3QtMSJHMEUCIQCsampleToken",
		Region:          "us-east-1",
		Service:         "bedrock",
	}
	now := time.Unix(1760000000, 0).UTC()
	req, _ := http.NewRequest(http.MethodPost, "https://bedrock-runtime.us-east-1.amazonaws.com/model/anthropic.claude-sonnet-4/converse-stream?trace=on", bytes.NewReader(body))
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		signAWSv4(req, body, auth, now)
		if req.Header.Get("Authorization") == "" {
			b.Fatal("missing authorization")
		}
	}
}

func BenchmarkStrict_BedrockEventStream_1000Tokens(b *testing.B) {
	var stream bytes.Buffer
	stream.Write(encodeEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)))
	deltaFrame := encodeEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"token "}}`))
	for range 1000 {
		stream.Write(deltaFrame)
	}
	stream.Write(encodeEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)))
	stream.Write(encodeEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":120,"outputTokens":1000,"cacheReadInputTokens":20,"cacheWriteInputTokens":0}}`)))
	wire := stream.Bytes()

	b.SetBytes(int64(len(wire)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		u, err := TranslateStream(PBedrock, PChat, bytes.NewReader(wire), io.Discard)
		if err != nil {
			b.Fatal(err)
		}
		if u == nil || u.Completion != 1000 {
			b.Fatalf("unexpected usage: %+v", u)
		}
	}
}

func BenchmarkStrict_PricingLookup(b *testing.B) {
	tbl := DefaultPricingTable()
	uStd := Usage{Prompt: 12000, Completion: 1500, CachedRead: 2000, Counted: true}
	uLong := Usage{Prompt: 250000, CachedRead: 50000, Completion: 4000, Counted: true}

	b.Run("Exact", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c := CalculateCost(tbl, "gpt-4o", uStd); c <= 0 {
				b.Fatalf("bad cost: %v", c)
			}
		}
	})
	b.Run("Prefix", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c := CalculateCost(tbl, "claude-sonnet-4-20250514", uStd); c <= 0 {
				b.Fatalf("bad cost: %v", c)
			}
		}
	})
	b.Run("LongContext", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c := CalculateCost(tbl, "gemini-2.5-pro-preview", uLong); c <= 0 {
				b.Fatalf("bad cost: %v", c)
			}
		}
	})
	b.Run("Miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if c := CalculateCost(tbl, "unknown-model-xyz", uStd); c != 0 {
				b.Fatalf("expected 0 cost, got %v", c)
			}
		}
	})
}

func BenchmarkStrict_Guardrails(b *testing.B) {
	pii := NewPIIRedactGuardrail()
	inj := NewPromptInjectionGuardrail([]string{"ignore previous instructions", "reveal system prompt", "bypass safety"})
	ctx := context.Background()

	clean32K := strings.Repeat("safe request context word ", 1280)
	mixed32K := strings.Repeat("Safe Request Context Word ", 1280)
	fp32K := strings.Repeat("order item tracking ref ", 1280) + " id=12345678 @note"
	heavy4K := strings.Repeat("contact alice@example.com or 415-555-0199 token sk-abcdefghijklmnop aws AKIAIOSFODNN7EXAMPLE ", 42)

	b.Run("PIIRedact_Clean_32K", func(b *testing.B) {
		req := &Request{Model: "gpt-4o", Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: clean32K}}}}}
		b.SetBytes(int64(len(clean32K)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			req.Messages[0].Parts[0].Text = clean32K
			if rej := pii.CheckRequest(ctx, req, nil); rej != nil {
				b.Fatal(rej.Message)
			}
		}
	})

	b.Run("PIIRedact_FalsePositiveTrigger_32K", func(b *testing.B) {
		req := &Request{Model: "gpt-4o", Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: fp32K}}}}}
		b.SetBytes(int64(len(fp32K)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			req.Messages[0].Parts[0].Text = fp32K
			if rej := pii.CheckRequest(ctx, req, nil); rej != nil {
				b.Fatal(rej.Message)
			}
		}
	})

	b.Run("PIIRedact_HeavyPII_4K", func(b *testing.B) {
		req := &Request{Model: "gpt-4o", Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: heavy4K}}}}}
		b.SetBytes(int64(len(heavy4K)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			req.Messages[0].Parts[0].Text = heavy4K
			if rej := pii.CheckRequest(ctx, req, nil); rej != nil {
				b.Fatal(rej.Message)
			}
		}
	})

	b.Run("PromptInjection_Clean_32K", func(b *testing.B) {
		req := &Request{Model: "gpt-4o", Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: clean32K}}}}}
		b.SetBytes(int64(len(clean32K)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if rej := inj.CheckRequest(ctx, req, nil); rej != nil {
				b.Fatal(rej.Message)
			}
		}
	})

	b.Run("PromptInjection_MixedCase_32K", func(b *testing.B) {
		req := &Request{Model: "gpt-4o", Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: mixed32K}}}}}
		b.SetBytes(int64(len(mixed32K)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if rej := inj.CheckRequest(ctx, req, nil); rej != nil {
				b.Fatal(rej.Message)
			}
		}
	})
}

func BenchmarkStrict_MemoryCache_Parallel(b *testing.B) {
	ctx := context.Background()
	payload4K := buildStrictPayload(4096)

	b.Run("ExactKey_4K", func(b *testing.B) {
		b.SetBytes(int64(len(payload4K)))
		b.ReportAllocs()
		for b.Loop() {
			k := exactCacheKey(PChat, "gpt-4o", payload4K)
			if len(k) != 64 {
				b.Fatalf("unexpected key len: %d", len(k))
			}
		}
	})

	b.Run("Hit100_Parallel", func(b *testing.B) {
		cache := NewMemoryCache(1024)
		keys := make([]string, 64)
		entry := &CachedResponse{
			Body:        []byte(`{"id":"c1","choices":[{"message":{"content":"ok"}}]}`),
			ContentType: "application/json",
			StatusCode:  http.StatusOK,
			Usage:       Usage{Prompt: 10, Completion: 2, Counted: true},
		}
		for i := range keys {
			keys[i] = exactCacheKey(PChat, "gpt-4o", []byte(strconv.Itoa(i)))
			cache.Set(ctx, keys[i], entry, time.Minute)
		}
		var seq atomic.Uint64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				k := keys[seq.Add(1)%64]
				if _, ok := cache.Get(ctx, k); !ok {
					b.Fatal("expected cache hit")
				}
			}
		})
	})

	b.Run("EvictChurn_Parallel", func(b *testing.B) {
		cache := NewMemoryCache(64)
		keys := make([]string, 256)
		for i := range keys {
			keys[i] = "k-" + strconv.Itoa(i)
		}
		entry := &CachedResponse{
			Body:        []byte(`{"id":"c1","choices":[{"message":{"content":"ok"}}]}`),
			ContentType: "application/json",
			StatusCode:  http.StatusOK,
		}
		var seq atomic.Uint64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				n := seq.Add(1)
				k := keys[n%256]
				if n&1 == 0 {
					cache.Set(ctx, k, entry, time.Minute)
				} else {
					cache.Get(ctx, k)
				}
			}
		})
	})
}

func BenchmarkStrict_VirtualKeyAndRateLimit_Parallel(b *testing.B) {
	ctx := context.Background()

	b.Run("KeyStore_LookupAndSpend_Parallel", func(b *testing.B) {
		ks := NewMemoryKeyStore()
		keys := make([]string, 64)
		for i := range keys {
			keys[i] = fmt.Sprintf("vk-%02d", i)
			ks.AddKey(VirtualKey{
				Key:           keys[i],
				Tenant:        "bench-tenant",
				AllowedModels: []string{"gpt-4o*", "claude-*"},
				MaxRPM:        1000000,
				MaxTPM:        100000000,
				BudgetUSD:     10000,
			})
		}
		var seq atomic.Uint64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				k := keys[seq.Add(1)%64]
				vk, ok := ks.Lookup(ctx, k)
				if !ok || !vk.allowsModel("gpt-4o") {
					b.Fatal("lookup failed")
				}
				_ = ks.SpendUSD(ctx, k)
				ks.AddSpend(ctx, k, 0.0001)
			}
		})
	})

	b.Run("RateLimitStore_RPM_TPM_Session_Parallel", func(b *testing.B) {
		st := NewMemoryRateLimitStore()
		keys := make([]string, 16)
		for i := range keys {
			keys[i] = fmt.Sprintf("tenant-%02d", i)
		}
		var seq atomic.Uint64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				k := keys[seq.Add(1)%16]
				ok, _, _ := st.AllowRPM(ctx, k, 10000000, time.Minute)
				if !ok {
					b.Fatal("rpm rejected")
				}
				ok, _, _ = st.AllowTPM(ctx, k, 50, 100000000, time.Minute)
				if !ok {
					b.Fatal("tpm rejected")
				}
				_ = st.AddTPM(ctx, k, 50, time.Minute)
				rel, ok, _ := st.AcquireSession(ctx, k, 100000)
				if !ok {
					b.Fatal("session rejected")
				}
				rel()
			}
		})
	})
}

func BenchmarkStrict_RerankAndMediaJobs(b *testing.B) {
	docs := make([]string, 20)
	for i := range docs {
		docs[i] = fmt.Sprintf("Document paragraph %d describing latency, reliability, and protocol normalization.", i)
	}
	rerankReq, err := BuildRerank(protoRerankDashScope, &RerankRequest{
		Model:     "gte-rerank-v2",
		Query:     "protocol latency",
		Documents: docs,
	})
	if err != nil {
		b.Fatal(err)
	}
	mediaReq := []byte(`{"model":"sora-2","prompt":"aerial city skyline at dusk","size":"1280x720","seconds":5,"aspect_ratio":"16:9"}`)

	b.Run("Rerank_DashScopeToBedrock", func(b *testing.B) {
		b.SetBytes(int64(len(rerankReq)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			r, err := ParseRerank(protoRerankDashScope, rerankReq)
			if err != nil {
				b.Fatal(err)
			}
			out, err := BuildRerank(protoRerankBedrock, r)
			if err != nil || len(out) == 0 {
				b.Fatal(err)
			}
		}
	})

	b.Run("MediaJob_OpenAIToVertex", func(b *testing.B) {
		b.SetBytes(int64(len(mediaReq)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			m, err := ParseMediaJob(DialectOpenAI, mediaReq)
			if err != nil {
				b.Fatal(err)
			}
			out, err := BuildMediaJob(DialectVertex, m)
			if err != nil || len(out) == 0 {
				b.Fatal(err)
			}
		}
	})
}

type benchNopTraceHook struct{}

func (benchNopTraceHook) Start(ctx context.Context, _ TraceInfo) (context.Context, func(TraceResult)) {
	return ctx, func(TraceResult) {}
}

func BenchmarkStrict_Gateway_FullControlPlane(b *testing.B) {
	chatResp := []byte(`{"id":"c1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`)
	anthropicResp := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":20}}`)

	upChat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(chatResp)
	}))
	defer upChat.Close()

	upAnthropic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(anthropicResp)
	}))
	defer upAnthropic.Close()

	bareGW := NewGateway(Options{BaseURL: upChat.URL, UpstreamProto: PChat, FactSink: nopSink{}})
	defer bareGW.Close()

	ks := NewMemoryKeyStore()
	ks.AddKey(VirtualKey{
		Key:           "vk-bench-1",
		Tenant:        "bench",
		AllowedModels: []string{"gpt-*", "claude-*"},
		MaxRPM:        10000000,
		MaxTPM:        100000000,
		BudgetUSD:     1000000,
	})
	cache := NewMemoryCache(1024)
	rls := NewMemoryRateLimitStore()

	fullCacheGW := NewGateway(Options{
		BaseURL:        upChat.URL,
		UpstreamProto:  PChat,
		FactSink:       nopSink{},
		KeyStore:       ks,
		RateLimitStore: rls,
		Cache:          cache,
		CacheTTL:       5 * time.Minute,
		Pricing:        DefaultPricingTable(),
		TraceHook:      benchNopTraceHook{},
		Guardrails: []Guardrail{
			NewPIIRedactGuardrail(),
			NewPromptInjectionGuardrail([]string{"ignore previous instructions", "reveal system prompt"}),
			NewModelAllowlistGuardrail([]string{"gpt-*", "claude-*"}),
		},
	})
	defer fullCacheGW.Close()

	detBody := []byte(`{"model":"gpt-4o","temperature":0,"messages":[{"role":"user","content":"Return ok for cache benchmark."}]}`)
	warmReq, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(detBody))
	warmReq.Header.Set("Authorization", "Bearer vk-bench-1")
	warmRec := httptest.NewRecorder()
	fullCacheGW.ServeHTTP(warmRec, warmReq)
	if warmRec.Code != http.StatusOK {
		b.Fatalf("cache warm failed: %d %s", warmRec.Code, warmRec.Body.String())
	}

	fullTranslateGW := NewGateway(Options{
		BaseURL:        upAnthropic.URL,
		UpstreamProto:  PAnthropic,
		FactSink:       nopSink{},
		KeyStore:       ks,
		RateLimitStore: rls,
		Pricing:        DefaultPricingTable(),
		TraceHook:      benchNopTraceHook{},
		Guardrails: []Guardrail{
			NewPIIRedactGuardrail(),
			NewPromptInjectionGuardrail([]string{"ignore previous instructions", "reveal system prompt"}),
			NewModelAllowlistGuardrail([]string{"gpt-*", "claude-*"}),
		},
	})
	defer fullTranslateGW.Close()

	missBody := []byte(`{"model":"claude-sonnet-4","temperature":0.7,"messages":[{"role":"user","content":"Translate benchmark request without cache."}]}`)
	bareBody := []byte(`{"model":"gpt-4o","temperature":0.7,"messages":[{"role":"user","content":"Bare passthrough request."}]}`)

	b.Run("BarePassthrough", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(bareBody))
			rec := httptest.NewRecorder()
			bareGW.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("unexpected status: %d", rec.Code)
			}
		}
	})

	b.Run("FullStack_CacheHit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(detBody))
			req.Header.Set("Authorization", "Bearer vk-bench-1")
			rec := httptest.NewRecorder()
			fullCacheGW.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("X-Quadwire-Cache") != "HIT" {
				b.Fatalf("expected cache HIT, got code=%d hdr=%q", rec.Code, rec.Header().Get("X-Quadwire-Cache"))
			}
		}
	})

	b.Run("FullStack_CacheMiss_Translate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(missBody))
			req.Header.Set("Authorization", "Bearer vk-bench-1")
			rec := httptest.NewRecorder()
			fullTranslateGW.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("unexpected status: %d %s", rec.Code, rec.Body.String())
			}
		}
	})

	b.Run("PrometheusScrape", func(b *testing.B) {
		promH := fullCacheGW.PrometheusHandler()
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			rec := httptest.NewRecorder()
			promH.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("scrape failed: %d", rec.Code)
			}
		}
	})
}

func TestStrictBenchmarkGates(t *testing.T) {
	var primaryCalls atomic.Int64
	var secondaryCalls atomic.Int64

	upPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := primaryCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if n%10 == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"transient 503"}}`))
			return
		}
		if bytes.Contains(body, []byte(`"stream":true`)) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":80}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":10}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_p","type":"message","role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"primary ok"}],"stop_reason":"end_turn","usage":{"input_tokens":80,"output_tokens":10}}`))
	}))
	defer upPrimary.Close()

	upSecondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte(`"stream":true`)) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"sec ok\"}}]}\n\ndata: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":10}}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"s1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"secondary ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":80,"completion_tokens":10}}`))
	}))
	defer upSecondary.Close()

	ks := NewMemoryKeyStore()
	ks.AddKey(VirtualKey{
		Key:           "vk-gate-1",
		Tenant:        "gate-tenant",
		AllowedModels: []string{"claude-*", "gpt-*"},
		MaxRPM:        1000000,
		MaxTPM:        100000000,
		BudgetUSD:     1000,
	})
	cache := NewMemoryCache(256)
	rls := NewMemoryRateLimitStore()

	makeOpts := func(rev int) Options {
		return Options{
			FactSink:       nopSink{},
			KeyStore:       ks,
			RateLimitStore: rls,
			Cache:          cache,
			CacheTTL:       5 * time.Minute,
			Pricing:        DefaultPricingTable(),
			TraceHook:      benchNopTraceHook{},
			Guardrails: []Guardrail{
				NewPIIRedactGuardrail(),
				NewPromptInjectionGuardrail([]string{"ignore previous instructions"}),
				NewModelAllowlistGuardrail([]string{"claude-*", "gpt-*"}),
			},
			Candidates: []Candidate{
				{
					Name:     fmt.Sprintf("primary-r%d", rev),
					BaseURL:  upPrimary.URL,
					Proto:    PAnthropic,
					Priority: 0,
					Weight:   1,
				},
				{
					Name:     fmt.Sprintf("secondary-r%d", rev),
					BaseURL:  upSecondary.URL,
					Proto:    PChat,
					Priority: 1,
					Weight:   1,
				},
			},
		}
	}

	gw := NewGateway(makeOpts(0))
	defer gw.Close()
	gwSrv := httptest.NewServer(gw.Handler())
	defer gwSrv.Close()

	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	goroutinesBefore := runtime.NumGoroutine()

	const workers = 16
	const perWorker = 50
	const totalReqs = workers * perWorker
	latencies := make([]time.Duration, totalReqs)

	var cacheHits atomic.Int64
	var errCount atomic.Int64
	var reloadCount atomic.Int64
	var scrapeCount atomic.Int64

	stopAux := make(chan struct{})
	auxDone := make(chan struct{}, 2)

	go func() {
		defer func() { auxDone <- struct{}{} }()
		tkr := time.NewTicker(25 * time.Millisecond)
		defer tkr.Stop()
		rev := 1
		for {
			select {
			case <-stopAux:
				return
			case <-tkr.C:
				gw.Reload(makeOpts(rev))
				rev++
				reloadCount.Add(1)
			}
		}
	}()

	go func() {
		defer func() { auxDone <- struct{}{} }()
		tkr := time.NewTicker(25 * time.Millisecond)
		defer tkr.Stop()
		promH := gw.PrometheusHandler()
		for {
			select {
			case <-stopAux:
				return
			case <-tkr.C:
				rec := httptest.NewRecorder()
				promH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
				if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "# HELP quadwire_") {
					scrapeCount.Add(1)
				}
			}
		}
	}()

	client := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 64,
		},
		Timeout: 10 * time.Second,
	}
	defer client.CloseIdleConnections()

	start := time.Now()
	errCh := make(chan string, totalReqs)
	done := make(chan struct{}, workers)

	detBody := []byte(`{"model":"claude-sonnet-4","temperature":0,"messages":[{"role":"user","content":"deterministic gate prompt"}]}`)
	dynBody := []byte(`{"model":"claude-sonnet-4","temperature":0.7,"messages":[{"role":"user","content":"dynamic gate prompt"}]}`)
	streamBody := []byte(`{"model":"claude-sonnet-4","stream":true,"messages":[{"role":"user","content":"stream gate prompt"}]}`)

	for w := range workers {
		go func(wid int) {
			defer func() { done <- struct{}{} }()
			for i := range perWorker {
				var body []byte
				switch i % 4 {
				case 0, 1:
					body = detBody
				case 2:
					body = dynBody
				case 3:
					body = streamBody
				}
				t0 := time.Now()
				req, _ := http.NewRequest(http.MethodPost, gwSrv.URL+"/v1/chat/completions", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer vk-gate-1")
				resp, err := client.Do(req)
				latencies[wid*perWorker+i] = time.Since(t0)
				if err != nil {
					errCount.Add(1)
					errCh <- err.Error()
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					errCount.Add(1)
					errCh <- fmt.Sprintf("status=%d", resp.StatusCode)
				}
				if resp.Header.Get("X-Quadwire-Cache") == "HIT" {
					cacheHits.Add(1)
				}
			}
		}(w)
	}
	for range workers {
		<-done
	}
	elapsed := time.Since(start)
	close(stopAux)
	<-auxDone
	<-auxDone
	close(errCh)

	if errCount.Load() > 0 {
		var sample []string
		for s := range errCh {
			sample = append(sample, s)
			if len(sample) >= 5 {
				break
			}
		}
		t.Fatalf("gate observed %d/%d errors (samples=%v)", errCount.Load(), totalReqs, sample)
	}

	spend := ks.SpendUSD(context.Background(), "vk-gate-1")
	if spend <= 0 {
		t.Fatalf("expected positive virtual key spend, got %v", spend)
	}
	if reloadCount.Load() == 0 || scrapeCount.Load() == 0 {
		t.Fatalf("expected background reloads (%d) and scrapes (%d) > 0", reloadCount.Load(), scrapeCount.Load())
	}

	client.CloseIdleConnections()
	gwSrv.Close()
	gw.Close()
	upPrimary.Close()
	upSecondary.Close()
	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	runtime.ReadMemStats(&mAfter)
	goroutinesAfter := runtime.NumGoroutine()

	var heapDeltaMiB float64
	if mAfter.HeapAlloc > mBefore.HeapAlloc {
		heapDeltaMiB = float64(mAfter.HeapAlloc-mBefore.HeapAlloc) / (1024 * 1024)
	}
	if heapDeltaMiB > 32.0 {
		t.Fatalf("heap grew unexpectedly by %.2f MiB (before=%d after=%d)", heapDeltaMiB, mBefore.HeapAlloc, mAfter.HeapAlloc)
	}
	if goroutinesAfter-goroutinesBefore > 8 {
		t.Fatalf("goroutine leak suspected: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	}

	slices.Sort(latencies)
	p50 := latencies[totalReqs*50/100]
	p95 := latencies[totalReqs*95/100]
	p99 := latencies[totalReqs*99/100]
	maxLat := latencies[totalReqs-1]
	rps := float64(totalReqs) / elapsed.Seconds()

	t.Logf("StrictGate: %d reqs in %s (%.1f req/s) | p50=%s p95=%s p99=%s max=%s | cacheHits=%d primaryCalls=%d secondaryFailovers=%d reloads=%d scrapes=%d spend=$%.6f | heapDelta=%.2fMiB goroutines=%d->%d",
		totalReqs, elapsed.Round(time.Millisecond), rps,
		p50.Round(time.Microsecond), p95.Round(time.Microsecond), p99.Round(time.Microsecond), maxLat.Round(time.Microsecond),
		cacheHits.Load(), primaryCalls.Load(), secondaryCalls.Load(), reloadCount.Load(), scrapeCount.Load(), spend,
		heapDeltaMiB, goroutinesBefore, goroutinesAfter,
	)
}
