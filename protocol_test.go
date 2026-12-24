package quadwire

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const chatToolWire = `{"model":"m","messages":[` +
	`{"role":"user","content":"hi"},` +
	`{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"HZ\"}"}}]},` +
	`{"role":"tool","tool_call_id":"call_1","content":"31C"}],` +
	`"tools":[{"type":"function","function":{"name":"get_weather","description":"w","parameters":{"type":"object"}}}]}`

// chat → chat: the tool round-trip survives the IR.
func TestChatToolRoundtrip(t *testing.T) {
	req, err := Parse(PChat, []byte(chatToolWire))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Build(PChat, req)
	if err != nil {
		t.Fatal(err)
	}
	req2, err := Parse(PChat, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(req2.Messages) != 3 {
		t.Fatalf("messages: %d", len(req2.Messages))
	}
	var call ToolCall
	for _, p := range req2.Messages[1].Parts {
		if p.Kind == KToolCall {
			call = p.Call
		}
	}
	if call.ID != "call_1" || call.Name != "get_weather" || call.Arguments != `{"city":"HZ"}` {
		t.Fatalf("tool call lost: %+v", call)
	}
	if req2.Messages[2].Parts[0].Result.Content != "31C" {
		t.Fatalf("tool result lost: %+v", req2.Messages[2].Parts[0])
	}
	if len(req2.Tools) != 1 || req2.Tools[0].Name != "get_weather" {
		t.Fatalf("tools lost: %+v", req2.Tools)
	}
}

// chat → anthropic: tool_calls become tool_use, tool message becomes
// tool_result.
func TestChatToAnthropic(t *testing.T) {
	req, _ := Parse(PChat, []byte(chatToolWire))
	out, _ := Build(PAnthropic, req)
	req2, err := Parse(PAnthropic, out)
	if err != nil {
		t.Fatal(err)
	}
	var call ToolCall
	for _, p := range req2.Messages[1].Parts {
		if p.Kind == KToolCall {
			call = p.Call
		}
	}
	if call.ID != "call_1" || call.Arguments != `{"city":"HZ"}` {
		t.Fatalf("tool_use lost: %+v", call)
	}
	if req2.Messages[2].Role != "tool" || req2.Messages[2].Parts[0].Result.Content != "31C" {
		t.Fatalf("tool_result lost: %+v", req2.Messages[2])
	}
}

// anthropic → chat: thinking block becomes reasoning_content, tool_use
// becomes tool_calls, tool_result becomes a tool message.
func TestAnthropicToChat(t *testing.T) {
	in := []byte(`{"model":"m","max_tokens":64,"messages":[` +
		`{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"call_1","name":"get_weather","input":{"city":"HZ"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"31C"}]}]}`)
	req, _ := Parse(PAnthropic, in)
	out, _ := Build(PChat, req)
	req2, _ := Parse(PChat, out)
	var think string
	var call ToolCall
	for _, p := range req2.Messages[1].Parts {
		if p.Kind == KThinking {
			think = p.Text
		}
		if p.Kind == KToolCall {
			call = p.Call
		}
	}
	if think != "t" || call.ID != "call_1" {
		t.Fatalf("thinking/tool lost: %q %+v", think, call)
	}
	if req2.Messages[2].Parts[0].Result.Content != "31C" {
		t.Fatalf("tool message lost")
	}
}

// gemini → chat: functionCall becomes tool_calls, thought part becomes
// reasoning_content.
func TestGeminiToChat(t *testing.T) {
	in := []byte(`{"contents":[` +
		`{"role":"user","parts":[{"text":"hi"}]},` +
		`{"role":"model","parts":[{"text":"t","thought":true},{"functionCall":{"id":"call_1","name":"get_weather","args":{"city":"HZ"}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"get_weather","response":{"v":"31C"}}}]}]}`)
	req, _ := Parse(PGemini, in)
	out, _ := Build(PChat, req)
	req2, _ := Parse(PChat, out)
	var think string
	var call ToolCall
	for _, p := range req2.Messages[1].Parts {
		if p.Kind == KThinking {
			think = p.Text
		}
		if p.Kind == KToolCall {
			call = p.Call
		}
	}
	if think != "t" || call.ID != "call_1" || call.Arguments != `{"city":"HZ"}` {
		t.Fatalf("gemini→chat lost: %q %+v", think, call)
	}
	if req2.Messages[2].Parts[0].Result.Content != `{"v":"31C"}` {
		t.Fatalf("functionResponse lost: %+v", req2.Messages[2].Parts[0])
	}
}

// responses → chat: input items become messages, function_call_output
// becomes a tool message.
func TestResponsesToChat(t *testing.T) {
	in := []byte(`{"model":"m","instructions":"be brief","input":[` +
		`{"type":"message","role":"user","content":"hi"},` +
		`{"type":"function_call_output","call_id":"call_1","output":"31C"}]}`)
	req, _ := Parse(PResponses, in)
	if len(req.System) != 1 || req.System[0].Text != "be brief" {
		t.Fatalf("instructions lost")
	}
	out, _ := Build(PChat, req)
	req2, _ := Parse(PChat, out)
	if req2.Messages[1].Parts[0].Result.Content != "31C" {
		t.Fatalf("function_call_output lost")
	}
}

// stream: chat deltas onto the anthropic wire.
func TestStreamChatToAnthropic(t *testing.T) {
	ds := []Delta{
		{Kind: KThinking, Text: "t"},
		{Kind: KText, Text: "pong."},
		{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "w", ArgsDelta: `{"city":`},
		{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"HZ"}`},
		{Finish: "tool_use"},
		{Usage: &Usage{Prompt: 4, Completion: 26}},
		{Done: true},
	}
	out, err := EncodeStream(PAnthropic, ds)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"message_start", "content_block_start", "thinking_delta", "text_delta", "input_json_delta", "message_delta", "message_stop"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in:\n%s", want, s)
		}
	}
}

// stream: gemini's terminal state is the chunk with finishReason and
// usageMetadata, no events, no [DONE].
func TestStreamGeminiTerminal(t *testing.T) {
	ds := []Delta{{Kind: KText, Text: "pong."}, {Finish: "stop"}, {Usage: &Usage{Prompt: 31, Completion: 3, Reasoning: 41}}}
	out, err := EncodeStream(PGemini, ds)
	if err != nil {
		t.Fatal(err)
	}
	last := string(out[strings.LastIndex(string(out), "data: "):])
	if !strings.Contains(last, "STOP") || !strings.Contains(last, "usageMetadata") {
		t.Fatalf("terminal chunk wrong: %s", last)
	}
}

// sniff: usage out of bytes per protocol.
func TestSniffPerProtocol(t *testing.T) {
	chat := "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":39,\"completion_tokens\":41,\"prompt_tokens_details\":{\"cached_tokens\":12}}}\n\ndata: [DONE]\n\n"
	u := Sniff(PChat, []byte(chat))
	if u == nil || u.Prompt != 39 || u.CachedRead != 12 {
		t.Fatalf("chat sniff: %+v", u)
	}
	anth := "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26,\"cache_read_input_tokens\":27}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	u = Sniff(PAnthropic, []byte(anth))
	if u == nil || u.Prompt != 4 || u.CachedRead != 27 {
		t.Fatalf("anthropic sniff: %+v", u)
	}
	gem := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"x\"}]}}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":31,\"candidatesTokenCount\":3,\"thoughtsTokenCount\":41}}\n\n"
	u = Sniff(PGemini, []byte(gem))
	if u == nil || u.Prompt != 31 || u.Reasoning != 41 {
		t.Fatalf("gemini sniff: %+v", u)
	}
	resp := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":5512,\"output_tokens\":33,\"input_tokens_details\":{\"cached_tokens\":5376}}}}\n\n"
	u = Sniff(PResponses, []byte(resp))
	if u == nil || u.Prompt != 5512 || u.CachedRead != 5376 {
		t.Fatalf("responses sniff: %+v", u)
	}
}

// end to end: a chat client, an anthropic upstream, translated both ways.
func TestTranslateEndToEnd(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":26}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	g := &Gateway{base: up.URL, rt: http.DefaultTransport, facts: fw}
	var buf strings.Builder
	res, err := g.attempt(t.Context(), writerFn{&buf},
		attempt{provider: "koranxz", model: "m", proto: PAnthropic, ClientProto: PChat},
		[]byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("attempt: %v %v", res, err)
	}
	s := buf.String()
	if !strings.Contains(s, `"content":"pong."`) {
		t.Fatalf("client wire lost text: %s", s)
	}
	if !strings.Contains(s, "[DONE]") || !strings.Contains(s, `"prompt_tokens":4`) {
		t.Fatalf("client wire lost terminal/usage: %s", s)
	}
	fw.callsMu.Lock()
	n := len(fw.callsQ)
	fw.callsMu.Unlock()
	if n != 1 {
		t.Fatalf("collector rows: %d", n)
	}
}

// passthrough: same protocol both sides, bytes land whole.
func TestPassthroughSameProto(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":1}}\n\ndata: [DONE]\n\n"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(body))
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	g := &Gateway{base: up.URL, rt: http.DefaultTransport, facts: fw}
	var buf strings.Builder
	_, err := g.attempt(t.Context(), writerFn{&buf},
		attempt{provider: "k", model: "m", proto: PChat, ClientProto: PChat},
		[]byte(`{"model":"m","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != body {
		t.Fatalf("passthrough bytes wrong: %q", buf.String())
	}
}

// scalar surfaces: the gap table closed field by field.
func TestChatScalars(t *testing.T) {
	in := []byte(`{"model":"m","stop":"STOP","response_format":{"type":"json_schema","json_schema":{"name":"x"}},"service_tier":"flex","prompt_cache_key":"k1","temperature":0.7,"top_p":0.9,"messages":[{"role":"user","content":"hi"}]}`)
	req, _ := Parse(PChat, in)
	if req.ServiceTier != "flex" || req.CacheKey != "k1" || req.Temperature == nil || *req.Temperature != 0.7 {
		t.Fatalf("chat scalars lost: %+v", req)
	}
	out, _ := Build(PChat, req)
	req2, _ := Parse(PChat, out)
	if string(req2.Stop) != `"STOP"` || req2.ServiceTier != "flex" || req2.TopP == nil || *req2.TopP != 0.9 {
		t.Fatalf("chat scalar roundtrip: %s", out)
	}
	if !strings.Contains(string(out), "response_format") || !strings.Contains(string(out), "prompt_cache_key") {
		t.Fatalf("chat build dropped fields: %s", out)
	}
}

func TestAnthropicScalars(t *testing.T) {
	in := []byte(`{"model":"m","max_tokens":64,"stop_sequences":["a"],"temperature":0.5,"top_k":32,"speed":"fast","output_config":{"format":{"type":"json_schema"}},"messages":[{"role":"user","content":"hi"}]}`)
	req, _ := Parse(PAnthropic, in)
	if req.Speed != "fast" || req.TopK == nil || *req.TopK != 32 || string(req.OutputFormat) == "" {
		t.Fatalf("anthropic scalars lost: %+v", req)
	}
	out, _ := Build(PAnthropic, req)
	req2, _ := Parse(PAnthropic, out)
	if string(req2.Stop) != `["a"]` || req2.Speed != "fast" || string(req2.OutputFormat) == "" {
		t.Fatalf("anthropic roundtrip: %s", out)
	}
}

func TestGeminiConfig(t *testing.T) {
	in := []byte(`{"includeThoughts":true,"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.7,"topP":0.9,"stopSequences":["s"],"responseMimeType":"application/json","responseSchema":{"type":"object"},"serviceTier":"priority","thinkingConfig":{"thinkingBudget":1024,"thinkingLevel":"high"}}}`)
	req, _ := Parse(PGemini, in)
	if !req.IncludeThoughts || req.ThinkingBudget != 1024 || req.ThinkingLevel != "high" || req.ResponseMimeType != "application/json" {
		t.Fatalf("gemini config lost: %+v", req)
	}
	out, _ := Build(PGemini, req)
	req2, _ := Parse(PGemini, out)
	if req2.ThinkingLevel != "high" || !req2.IncludeThoughts || req2.ServiceTier != "priority" || string(req2.Stop) != `["s"]` {
		t.Fatalf("gemini roundtrip: %s", out)
	}
}

func TestResponsesScalars(t *testing.T) {
	in := []byte(`{"model":"m","input":"hi","parallel_tool_calls":false,"truncation":"auto","temperature":0.2,"top_p":0.8,"metadata":{"k":"v"},"text":{"format":{"type":"text"},"verbosity":"low"}}`)
	req, _ := Parse(PResponses, in)
	if req.ParallelToolCalls == nil || *req.ParallelToolCalls || req.Truncation != "auto" || req.TextVerbosity != "low" || string(req.Metadata) == "" {
		t.Fatalf("responses scalars lost: %+v", req)
	}
	out, _ := Build(PResponses, req)
	req2, _ := Parse(PResponses, out)
	if req2.Truncation != "auto" || req2.TextVerbosity != "low" || req2.ParallelToolCalls == nil || string(req2.Metadata) == "" {
		t.Fatalf("responses roundtrip: %s", out)
	}
}
