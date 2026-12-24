package quadwire

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var benchChatBody = []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

var benchSSE = []byte("data: {\"choices\":[{\"delta\":{\"content\":\"pong.\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")

var benchAnthropicSSE = []byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26,\"cache_read_input_tokens\":27}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")

type nopSink struct{}

func (nopSink) Record(Record) {}

func BenchmarkPassthrough(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(benchSSE)
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, FactSink: nopSink{}})
	defer g.Close()
	h := g.Handler()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(benchChatBody))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("[DONE]")) {
			b.Fatalf("unexpected passthrough result: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func BenchmarkTranslate(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":4}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PAnthropic, FactSink: nopSink{}})
	defer g.Close()
	h := g.Handler()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(benchChatBody))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"content":"pong."`)) {
			b.Fatalf("unexpected translate result: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func BenchmarkPassthrough_LargePrompt(b *testing.B) {
	promptText := strings.Repeat("a", 256*1024)
	largeBody := []byte(fmt.Sprintf(`{"model":"gpt-large","stream":true,"messages":[{"role":"user","content":%q}]}`, promptText))
	sse200 := buildBenchChatSSE(200)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse200)
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, FactSink: nopSink{}})
	defer g.Close()
	h := g.Handler()
	b.SetBytes(int64(len(largeBody) + len(sse200)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(largeBody))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status: %d", rec.Code)
		}
	}
}

func BenchmarkParseBuild(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		req, err := Parse(PChat, []byte(chatToolWire))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Build(PAnthropic, req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseBuild_Large(b *testing.B) {
	largeIR := &Request{
		Model:          "m-large",
		Reasoning:      "high",
		System:         []Part{{Kind: KText, Text: strings.Repeat("system instruction ", 30)}},
		Tools:          []Tool{{Name: "search", Description: "web search", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}},
		ToolChoice:     "auto",
		ResponseFormat: json.RawMessage(`{"type":"json_schema","json_schema":{"name":"out","schema":{"type":"object","properties":{"answer":{"type":"string"}}}}}`),
	}
	for i := range 25 {
		largeIR.Messages = append(largeIR.Messages,
			Message{Role: "user", Parts: []Part{
				{Kind: KText, Text: strings.Repeat("user turn context ", 20)},
				{Kind: KImage, Image: &ImagePart{MimeType: "image/png", Data: "iVBORw0KGgo="}},
			}},
			Message{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: strings.Repeat("reasoning step ", 20), Signature: "sig1", SignedBy: PAnthropic},
				{Kind: KToolCall, Call: ToolCall{ID: fmt.Sprintf("c_%d", i), Name: "search", Arguments: `{"q":"quadwire"}`}},
			}},
			Message{Role: "tool", Parts: []Part{
				{Kind: KToolResult, Result: ToolResult{ID: fmt.Sprintf("c_%d", i), Name: "search", Content: strings.Repeat("result ", 20)}},
			}},
		)
	}
	edges := []struct {
		src, dst string
	}{
		{PChat, PAnthropic},
		{PAnthropic, PGemini},
		{PGemini, PResponses},
		{PResponses, PChat},
	}
	for _, e := range edges {
		b.Run(e.src+"->"+e.dst, func(b *testing.B) {
			if e.src == PGemini {
				for i := range largeIR.Messages {
					for j := range largeIR.Messages[i].Parts {
						if largeIR.Messages[i].Parts[j].Kind == KThinking {
							largeIR.Messages[i].Parts[j].SignedBy = PGemini
						}
					}
				}
			}
			wire, err := Build(e.src, largeIR)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				req, err := Parse(e.src, wire)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := Build(e.dst, req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkTranslateStream(b *testing.B) {
	ds := make([]Delta, 0, 210)
	ds = append(ds, Delta{Kind: KThinking, Text: "let me think "})
	for range 200 {
		ds = append(ds, Delta{Kind: KText, Text: "token "})
	}
	ds = append(ds,
		Delta{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "lookup", ArgsDelta: `{"k":`},
		Delta{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"v"}`},
		Delta{Finish: "tool_calls"},
		Delta{Usage: &Usage{Prompt: 100, Completion: 205, CachedRead: 20, Counted: true}},
		Delta{Done: true},
	)

	edges := []struct{ src, dst string }{
		{PAnthropic, PChat},
		{PChat, PAnthropic},
		{PChat, PGemini},
		{PResponses, PAnthropic},
	}
	for _, e := range edges {
		srcWire, err := EncodeStream(e.src, ds)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(e.src+"->"+e.dst, func(b *testing.B) {
			b.SetBytes(int64(len(srcWire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := TranslateStream(e.src, e.dst, bytes.NewReader(srcWire), io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSniff(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = Sniff(PAnthropic, benchAnthropicSSE)
	}
}

func BenchmarkSniffLarge(b *testing.B) {
	payload := buildBenchChatSSE(200)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		u := Sniff(PChat, payload)
		if u == nil || u.Completion != 200 {
			b.Fatalf("unexpected sniff: %+v", u)
		}
	}
}

func BenchmarkSniff_AllProtocols_Large(b *testing.B) {
	ds := make([]Delta, 0, 505)
	for range 500 {
		ds = append(ds, Delta{Kind: KText, Text: "token"})
	}
	ds = append(ds,
		Delta{Finish: "stop"},
		Delta{Usage: &Usage{Prompt: 120, Completion: 500, CachedRead: 40, Counted: true}},
		Delta{Done: true},
	)
	for _, p := range protos() {
		wire, err := EncodeStream(p, ds)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(p, func(b *testing.B) {
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				u := Sniff(p, wire)
				if u == nil || u.Completion != 500 {
					b.Fatalf("%s sniff failed: %+v", p, u)
				}
			}
		})
	}
}

func BenchmarkConcurrencyParallel(b *testing.B) {
	b.Run("keySlotGate", func(b *testing.B) {
		g := newKeySlotGate()
		g.defaultCap = 1024
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			ctx := context.Background()
			for pb.Next() {
				rel, ok := g.acquire(ctx, "k1")
				if !ok {
					b.Fatal("acquire failed")
				}
				rel()
			}
		})
	})

	b.Run("lanes", func(b *testing.B) {
		l := newLanes()
		l.mu.Lock()
		l.m["k1"] = &lane{limit: 1024}
		l.mu.Unlock()
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			ctx := context.Background()
			for pb.Next() {
				rel, ok := l.take(ctx, "k1")
				if !ok {
					b.Fatal("take failed")
				}
				rel()
			}
		})
	})

	b.Run("sessionCap", func(b *testing.B) {
		s := &sessionCap{defaultCap: 1024, caps: map[string]int{}, out: map[string]int{}}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				rel, ok := s.enter("k1", false)
				if !ok {
					b.Fatal("enter failed")
				}
				rel()
			}
		})
	})

	b.Run("rpmWindow", func(b *testing.B) {
		w := newRPM(100000)
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_, _ = w.reserve(benchNow)
			}
		})
	})

	b.Run("fileSinkRecord", func(b *testing.B) {
		fw := newFactWriter(b.TempDir())
		defer fw.Close()
		rec := Record{ID: "r1", Provider: "p", Model: "m", Usage: Usage{Prompt: 10, Completion: 20, Counted: true}}
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				fw.Record(rec)
			}
		})
	})
}

func BenchmarkTranslateStream_1000Tokens(b *testing.B) {
	ds := make([]Delta, 0, 1005)
	ds = append(ds, Delta{Kind: KThinking, Text: "let me think "})
	for range 1000 {
		ds = append(ds, Delta{Kind: KText, Text: "token "})
	}
	ds = append(ds,
		Delta{Finish: "stop"},
		Delta{Usage: &Usage{Prompt: 200, Completion: 1000, CachedRead: 50, Counted: true}},
		Delta{Done: true},
	)
	for _, e := range []struct{ src, dst string }{
		{PAnthropic, PChat},
		{PChat, PAnthropic},
	} {
		srcWire, err := EncodeStream(e.src, ds)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(e.src+"->"+e.dst, func(b *testing.B) {
			b.SetBytes(int64(len(srcWire)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := TranslateStream(e.src, e.dst, bytes.NewReader(srcWire), io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAppendJSONString(b *testing.B) {
	sample := "hello \"world\"\nline two with unicode 🚀 and 中文"
	var dst [256]byte
	b.ReportAllocs()
	for b.Loop() {
		_ = appendJSONString(dst[:0], sample)
	}
}

var benchNow = time.Now()

func buildBenchChatSSE(n int) []byte {
	var sb strings.Builder
	for range n {
		sb.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"token\"}}]}\n\n")
	}
	sb.WriteString(fmt.Sprintf("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":%d}}\n\ndata: [DONE]\n\n", n))
	return []byte(sb.String())
}
