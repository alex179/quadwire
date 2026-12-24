package quadwire

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The bench surface: the three hot paths a caller feels — a passthrough
// request end to end, a protocol round trip, and the sniffer.

var benchChatBody = []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

var benchSSE = []byte("data: {\"choices\":[{\"delta\":{\"content\":\"pong.\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")

func BenchmarkPassthrough(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write(benchSSE)
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, FactSink: nopSink{}})
	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(benchChatBody)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rec := httptest.NewRecorder()
		g.Handler().ServeHTTP(rec, req)
	}
}

func BenchmarkTranslate(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer up.Close()
	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PAnthropic, FactSink: nopSink{}})
	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(benchChatBody)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rec := httptest.NewRecorder()
		g.Handler().ServeHTTP(rec, req)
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

var benchAnthropicSSE = []byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26,\"cache_read_input_tokens\":27}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")

type nopSink struct{}

func (nopSink) Record(Record) {}
