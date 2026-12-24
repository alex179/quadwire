package quadwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type contextTier struct {
	name        string
	tokens      int
	targetBytes int
}

var modelContextTiers = []contextTier{
	{name: "32K", tokens: 32_000, targetBytes: 128 * 1024},
	{name: "128K", tokens: 128_000, targetBytes: 512 * 1024},
	{name: "200K", tokens: 200_000, targetBytes: 800 * 1024},
	{name: "1M", tokens: 1_000_000, targetBytes: 4 * 1024 * 1024},
	{name: "2M", tokens: 2_000_000, targetBytes: 8 * 1024 * 1024},
}

func buildContextRequest(targetBytes int, modelFirst bool) []byte {
	userBlock := strings.Repeat("Analyze module dependency graph and latency profile for gateway pipeline. ", 28) // ~2 KB
	thinkBlock := strings.Repeat("Evaluating protocol schema compatibility and zero-copy streaming bounds. ", 14)   // ~1 KB
	toolResBlock := strings.Repeat("{\"status\":\"ok\",\"latency_ms\":4,\"bytes\":32768},", 20)                  // ~1 KB

	msgs := make([]cwMsg, 0, targetBytes/4096+4)
	msgs = append(msgs, cwMsg{Role: "system", Content: marshalJSONString("You are a precise systems performance analyzer.")})

	curBytes := 256
	turn := 0
	for curBytes < targetBytes {
		callID := fmt.Sprintf("call_%d", turn)
		msgs = append(msgs,
			cwMsg{Role: "user", Content: marshalJSONString(userBlock)},
			cwMsg{
				Role:             "assistant",
				ReasoningContent: thinkBlock,
				ToolCalls: []cwToolCall{{
					ID:   callID,
					Type: "function",
					Function: &cwToolFunc{
						Name:      "inspect_trace",
						Arguments: fmt.Sprintf(`{"span":"span_%d","window":"5m"}`, turn),
					},
				}},
			},
			cwMsg{Role: "tool", ToolCallID: callID, Content: marshalJSONString(toolResBlock)},
		)
		curBytes += len(userBlock) + len(thinkBlock) + len(toolResBlock) + 220
		turn++
	}

	toolsJSON := json.RawMessage(`[{"type":"function","function":{"name":"inspect_trace","description":"Inspect trace span","parameters":{"type":"object","properties":{"span":{"type":"string"},"window":{"type":"string"}}}}}]`)
	msgsJSON, _ := json.Marshal(msgs)

	var buf bytes.Buffer
	buf.Grow(len(msgsJSON) + 512)
	buf.WriteByte('{')
	if modelFirst {
		buf.WriteString(`"model":"claude-sonnet-4-6","stream":true,"messages":`)
		buf.Write(msgsJSON)
		buf.WriteString(`,"tools":`)
		buf.Write(toolsJSON)
	} else {
		buf.WriteString(`"messages":`)
		buf.Write(msgsJSON)
		buf.WriteString(`,"tools":`)
		buf.Write(toolsJSON)
		buf.WriteString(`,"stream":true,"model":"claude-sonnet-4-6"`)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

func measureMemAndTime(fn func()) (time.Duration, uint64, int64) {
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	t0 := time.Now()
	fn()
	dur := time.Since(t0)
	runtime.ReadMemStats(&m1)
	totalAlloc := m1.TotalAlloc - m0.TotalAlloc
	heapDelta := int64(m1.HeapAlloc) - int64(m0.HeapAlloc)
	return dur, totalAlloc, heapDelta
}

func TestContextScaleMatrix(t *testing.T) {
	sse64 := buildBenchChatSSE(64)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse64)
	}))
	defer up.Close()

	gw := NewGateway(Options{BaseURL: up.URL, FactSink: nopSink{}})
	defer gw.Close()
	h := gw.Handler()

	t.Log("=== 1. Context Window Scale Matrix (Input Prompt: 32K -> 2M tokens) ===")
	for _, tier := range modelContextTiers {
		bodyFirst := buildContextRequest(tier.targetBytes, true)
		bodyLast := buildContextRequest(tier.targetBytes, false)
		sizeMB := float64(len(bodyFirst)) / (1024 * 1024)

		// peekModel best vs worst case
		tFirst0 := time.Now()
		m1 := peekModel(bodyFirst)
		dFirst := time.Since(tFirst0)
		tLast0 := time.Now()
		m2 := peekModel(bodyLast)
		dLast := time.Since(tLast0)
		if m1 != "claude-sonnet-4-6" || m2 != "claude-sonnet-4-6" {
			t.Fatalf("peekModel failed: %q / %q", m1, m2)
		}

		// Passthrough E2E
		passDur, passAlloc, _ := measureMemAndTime(func() {
			req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(bodyLast))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("passthrough %s failed: %d", tier.name, rec.Code)
			}
		})
		passMBps := sizeMB / passDur.Seconds()
		passAmp := float64(passAlloc) / float64(len(bodyLast))

		t.Logf("[%s | %.2f MiB] peekFirst=%s peekLast=%s | passthrough: %s (%.1f MB/s, alloc=%.2f MiB, %.2fx)",
			tier.name, sizeMB, dFirst, dLast, passDur.Round(time.Microsecond), passMBps, float64(passAlloc)/(1024*1024), passAmp)

		// Cross-protocol Parse+Build across 4 edges
		baseIR, err := Parse(PChat, bodyFirst)
		if err != nil {
			t.Fatalf("parse base %s: %v", tier.name, err)
		}
		edgeInputs := map[string][]byte{
			PChat: bodyFirst,
		}
		for _, p := range []string{PAnthropic, PGemini, PResponses} {
			w, berr := Build(p, baseIR)
			if berr != nil {
				t.Fatalf("prep %s %s: %v", tier.name, p, berr)
			}
			edgeInputs[p] = w
		}
		baseIR = nil

		for _, edge := range []struct{ src, dst string }{
			{PChat, PAnthropic},
			{PAnthropic, PGemini},
			{PGemini, PResponses},
			{PResponses, PChat},
		} {
			inWire := edgeInputs[edge.src]
			dur, alloc, _ := measureMemAndTime(func() {
				ir, perr := Parse(edge.src, inWire)
				if perr != nil {
					t.Fatalf("%s %s->%s parse: %v", tier.name, edge.src, edge.dst, perr)
				}
				out, berr := Build(edge.dst, ir)
				if berr != nil || len(out) == 0 {
					t.Fatalf("%s %s->%s build: %v", tier.name, edge.src, edge.dst, berr)
				}
			})
			inMB := float64(len(inWire)) / (1024 * 1024)
			t.Logf("  %s %s->%s (%.2f MiB): %s (%.1f MB/s, alloc=%.2f MiB, %.2fx)",
				tier.name, edge.src, edge.dst, inMB, dur.Round(time.Microsecond), inMB/dur.Seconds(), float64(alloc)/(1024*1024), float64(alloc)/float64(len(inWire)))
		}
		edgeInputs = nil
		bodyFirst = nil
		bodyLast = nil
		runtime.GC()
	}

	t.Log("=== 2. Long Output Stream Tiers (4K / 16K / 64K tokens) ===")
	for _, outTokens := range []int{4000, 16000, 64000} {
		// Chat -> Anthropic (O(1) streaming)
		durA, allocA, _ := measureMemAndTime(func() {
			u, serr := TranslateStream(PChat, PAnthropic, &sseChunkGenReader{total: outTokens}, io.Discard)
			if serr != nil || u == nil || u.Completion != outTokens {
				t.Fatalf("stream chat->anthropic %d failed: %+v %v", outTokens, u, serr)
			}
		})
		runtime.GC()
		var mBefore, mAfter runtime.MemStats
		runtime.ReadMemStats(&mBefore)
		_, _ = TranslateStream(PChat, PAnthropic, &sseChunkGenReader{total: outTokens}, io.Discard)
		runtime.GC()
		runtime.ReadMemStats(&mAfter)
		var retainedA uint64
		if mAfter.HeapAlloc > mBefore.HeapAlloc {
			retainedA = mAfter.HeapAlloc - mBefore.HeapAlloc
		}

		// Chat -> Responses (retains completedItems for response.completed.output)
		durR, allocR, _ := measureMemAndTime(func() {
			u, serr := TranslateStream(PChat, PResponses, &sseChunkGenReader{total: outTokens}, io.Discard)
			if serr != nil || u == nil || u.Completion != outTokens {
				t.Fatalf("stream chat->responses %d failed: %+v %v", outTokens, u, serr)
			}
		})

		// usageSniffer on Chat
		durS, allocS, _ := measureMemAndTime(func() {
			sn := newUsageSniffer(PChat)
			if _, cerr := io.Copy(sn, &sseChunkGenReader{total: outTokens}); cerr != nil {
				t.Fatal(cerr)
			}
			su := sn.Finish()
			if su == nil || su.Completion != outTokens {
				t.Fatalf("sniffer %d failed: %+v", outTokens, su)
			}
		})

		t.Logf("[%d tokens] chat->anthropic: %s (%.0f tok/s, alloc=%.2f MiB, retained=%d KB) | chat->responses: %s (%.0f tok/s, alloc=%.2f MiB) | sniffer: %s (%.0f tok/s, alloc=%.2f MiB)",
			outTokens,
			durA.Round(time.Millisecond), float64(outTokens)/durA.Seconds(), float64(allocA)/(1024*1024), retainedA/1024,
			durR.Round(time.Millisecond), float64(outTokens)/durR.Seconds(), float64(allocR)/(1024*1024),
			durS.Round(time.Millisecond), float64(outTokens)/durS.Seconds(), float64(allocS)/(1024*1024))
	}

	t.Log("=== 3. Concurrent Large-Context Load (200K x 8 & 1M x 4) ===")
	upAnth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer upAnth.Close()

	runConc := func(label string, targetBytes, workers, perWorker int, proto string, targetURL string) {
		payload := buildContextRequest(targetBytes, false)
		g := NewGateway(Options{BaseURL: targetURL, UpstreamProto: proto, KeyConcurrency: workers, MaxSessions: workers * 2, FactSink: nopSink{}})
		defer g.Close()
		handler := g.Handler()
		lats := make([]time.Duration, workers*perWorker)
		var errs atomic.Int64
		var wg sync.WaitGroup
		runtime.GC()
		var mPeakBefore, mPeakAfter runtime.MemStats
		runtime.ReadMemStats(&mPeakBefore)
		t0 := time.Now()
		for w := range workers {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				for i := range perWorker {
					st := time.Now()
					req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
					req.Header.Set("Authorization", fmt.Sprintf("k-%d", wid))
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						errs.Add(1)
					}
					lats[wid*perWorker+i] = time.Since(st)
				}
			}(w)
		}
		wg.Wait()
		elapsed := time.Since(t0)
		runtime.ReadMemStats(&mPeakAfter)
		if errs.Load() != 0 {
			t.Fatalf("%s had %d errors", label, errs.Load())
		}
		slices.Sort(lats)
		p50 := lats[len(lats)/2]
		maxL := lats[len(lats)-1]
		t.Logf("[%s] %d reqs in %s (%.1f req/s) p50=%s max=%s totalAlloc=%.1f MiB heapInuse=%.1f MiB",
			label, workers*perWorker, elapsed.Round(time.Millisecond), float64(workers*perWorker)/elapsed.Seconds(),
			p50.Round(time.Millisecond), maxL.Round(time.Millisecond),
			float64(mPeakAfter.TotalAlloc-mPeakBefore.TotalAlloc)/(1024*1024),
			float64(mPeakAfter.HeapInuse)/(1024*1024))
	}

	runConc("200K passthrough (4x2)", 800*1024, 4, 2, PChat, up.URL)
	runConc("200K translate (4x2)", 800*1024, 4, 2, PAnthropic, upAnth.URL)
	runConc("1M passthrough (2x2)", 4*1024*1024, 2, 2, PChat, up.URL)
	runConc("1M translate (2x2)", 4*1024*1024, 2, 2, PAnthropic, upAnth.URL)
}

func BenchmarkContext_PeekModel(b *testing.B) {
	cases := []struct {
		name  string
		bytes int
		first bool
	}{
		{"128K_First", 512 * 1024, true},
		{"128K_Last", 512 * 1024, false},
		{"1M_First", 4 * 1024 * 1024, true},
		{"1M_Last", 4 * 1024 * 1024, false},
		{"2M_Last", 8 * 1024 * 1024, false},
	}
	for _, tc := range cases {
		body := buildContextRequest(tc.bytes, tc.first)
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if m := peekModel(body); m != "claude-sonnet-4-6" {
					b.Fatalf("bad model: %q", m)
				}
			}
		})
	}
}

func BenchmarkContext_ParseBuild(b *testing.B) {
	for _, tier := range modelContextTiers {
		body := buildContextRequest(tier.targetBytes, true)
		for _, dst := range []string{PAnthropic, PResponses} {
			b.Run(tier.name+"/chat->"+dst, func(b *testing.B) {
				b.SetBytes(int64(len(body)))
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					req, err := Parse(PChat, body)
					if err != nil {
						b.Fatal(err)
					}
					if _, err := Build(dst, req); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkContext_ParseBuild_AllEdges(b *testing.B) {
	edges := []struct{ src, dst string }{
		{PChat, PAnthropic},
		{PAnthropic, PGemini},
		{PGemini, PResponses},
		{PResponses, PChat},
	}
	for _, tier := range modelContextTiers[3:] { // 1M, 2M
		baseBody := buildContextRequest(tier.targetBytes, true)
		baseIR, err := Parse(PChat, baseBody)
		if err != nil {
			b.Fatal(err)
		}
		inputs := map[string][]byte{PChat: baseBody}
		for _, p := range []string{PAnthropic, PGemini, PResponses} {
			w, err := Build(p, baseIR)
			if err != nil {
				b.Fatal(err)
			}
			inputs[p] = w
		}
		for _, edge := range edges {
			inWire := inputs[edge.src]
			b.Run(tier.name+"/"+edge.src+"->"+edge.dst, func(b *testing.B) {
				b.SetBytes(int64(len(inWire)))
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					req, err := Parse(edge.src, inWire)
					if err != nil {
						b.Fatal(err)
					}
					if _, err := Build(edge.dst, req); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkContext_Passthrough(b *testing.B) {
	sse64 := buildBenchChatSSE(64)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse64)
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, FactSink: nopSink{}})
	defer g.Close()
	h := g.Handler()

	for _, tier := range modelContextTiers[:4] { // 32K, 128K, 200K, 1M
		body := buildContextRequest(tier.targetBytes, false)
		b.Run(tier.name, func(b *testing.B) {
			b.SetBytes(int64(len(body) + len(sse64)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("status %d", rec.Code)
				}
			}
		})
	}
}

func BenchmarkContext_LongOutput(b *testing.B) {
	for _, tokens := range []int{4000, 16000, 64000} {
		wire := buildBenchChatSSE(tokens)
		b.Run(fmt.Sprintf("%d_tok/chat->anthropic", tokens), func(b *testing.B) {
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := TranslateStream(PChat, PAnthropic, bytes.NewReader(wire), io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("%d_tok/chat->responses", tokens), func(b *testing.B) {
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := TranslateStream(PChat, PResponses, bytes.NewReader(wire), io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("%d_tok/sniff", tokens), func(b *testing.B) {
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if u := Sniff(PChat, wire); u == nil || u.Completion != tokens {
					b.Fatalf("sniff failed: %+v", u)
				}
			}
		})
	}
}
