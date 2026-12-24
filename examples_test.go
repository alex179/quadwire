package quadwire

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
)

// A gateway over a chat upstream: passthrough, the client's bytes land
// whole and the fact sink takes one row.
func ExampleGateway() {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong.\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()

	rows := make(chan Record, 8)
	g := NewGateway(Options{
		BaseURL:  up.URL,
		FactSink: sinkFunc(func(rec Record) { rows <- rec }),
	})
	defer g.Close()
	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)

	fmt.Println(strings.Contains(rec.Body.String(), "[DONE]"), len(rows))
	// Output: true 1
}

// A chat client over an anthropic upstream: translated both ways, the
// client's wire comes back out.
func ExampleGateway_translate() {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w,
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":4}}}\n\n"+
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\n"+
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":26}}\n\n"+
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer up.Close()

	var sink Record
	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PAnthropic, FactSink: sinkFunc(func(r Record) { sink = r })})
	defer g.Close()
	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)

	fmt.Println(strings.Contains(rec.Body.String(), `"content":"pong."`), sink.Usage.Prompt, sink.Usage.Completion)
	// Output: true 4 26
}

// The protocol surface: chat wire in, anthropic wire out.
func ExampleBuild() {
	req, _ := Parse(PChat, []byte(chatToolWire))
	out, _ := Build(PAnthropic, req)
	fmt.Println(strings.Contains(string(out), "tool_use"), strings.Contains(string(out), "get_weather"))
	// Output: true true
}

// The sniffer: usage out of bytes that never passed a parse.
func ExampleSniff() {
	u := Sniff(PAnthropic, []byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26,\"cache_read_input_tokens\":27}}\n\n"))
	fmt.Println(u.Prompt, u.Completion, u.CachedRead, u.Protocol)
	// Output: 4 26 27 anthropic
}

type sinkFunc func(Record)

func (f sinkFunc) Record(rec Record) { f(rec) }
