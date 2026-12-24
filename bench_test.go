package quadwire

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The bench surface: end-to-end passthrough, end-to-end translate,
// protocol round trip, and usage sniffing.

var benchChatBody = []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

var benchSSE = []byte("data: {\"choices\":[{\"delta\":{\"content\":\"pong.\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")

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

func BenchmarkSniff(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = Sniff(PAnthropic, benchAnthropicSSE)
	}
}

func BenchmarkSniffLarge(b *testing.B) {
	var sb strings.Builder
	for range 200 {
		sb.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"token\"}}]}\n\n")
	}
	sb.WriteString("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":200}}\n\ndata: [DONE]\n\n")
	payload := []byte(sb.String())
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		u := Sniff(PChat, payload)
		if u == nil || u.Completion != 200 {
			b.Fatalf("unexpected sniff: %+v", u)
		}
	}
}

var benchAnthropicSSE = []byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26,\"cache_read_input_tokens\":27}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")

type nopSink struct{}

func (nopSink) Record(Record) {}
