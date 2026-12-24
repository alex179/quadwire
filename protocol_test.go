package quadwire

import (
	"encoding/json"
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

// chat -> chat: the tool round-trip survives the IR.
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

// chat -> anthropic: tool_calls become tool_use, tool message becomes user tool_result.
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
	if req2.Messages[2].Role != "user" || req2.Messages[2].Parts[0].Kind != KToolResult || req2.Messages[2].Parts[0].Result.Content != "31C" {
		t.Fatalf("tool_result lost: %+v", req2.Messages[2])
	}
}

// anthropic -> chat: thinking block becomes reasoning_content, tool_use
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

// gemini -> chat: functionCall becomes tool_calls, thought part becomes reasoning_content.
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
		t.Fatalf("gemini->chat lost: %q %+v", think, call)
	}
	if req2.Messages[2].Parts[0].Result.Content != `{"v":"31C"}` {
		t.Fatalf("functionResponse lost: %+v", req2.Messages[2].Parts[0])
	}
}

// responses -> chat: input items become messages, function_call_output becomes a tool message.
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
	for _, want := range []string{"message_start", "content_block_start", "content_block_stop", "thinking_delta", "text_delta", "input_json_delta", "message_delta", "message_stop"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in:\n%s", want, s)
		}
	}
}

// stream: gemini's terminal state is the chunk with finishReason and usageMetadata.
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
	anth := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":4,\"cache_read_input_tokens\":27}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":26}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	u = Sniff(PAnthropic, []byte(anth))
	if u == nil || u.Prompt != 4 || u.Completion != 26 || u.CachedRead != 27 {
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
		_, _ = w.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":4}}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":26}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	defer fw.Close()
	g := &Gateway{base: up.URL, rt: rtAdapter{http.DefaultTransport}, facts: fw}
	var buf strings.Builder
	res, err := g.attempt(t.Context(), writerFn{&buf},
		attempt{provider: "primary", model: "m", proto: PAnthropic, ClientProto: PChat},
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
		_, _ = w.Write([]byte(body))
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	defer fw.Close()
	g := &Gateway{base: up.URL, rt: rtAdapter{http.DefaultTransport}, facts: fw}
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

// scalar surfaces: round-trip per protocol.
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
	in := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.7,"topP":0.9,"stopSequences":["s"],"responseMimeType":"application/json","responseSchema":{"type":"object"},"serviceTier":"priority","thinkingConfig":{"thinkingBudget":1024,"thinkingLevel":"high","includeThoughts":true}}}`)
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

// ---------------------------------------------------------------------------
// Regression tests for protocol fixes
// ---------------------------------------------------------------------------

func TestChatSystemAndMaxTokensAndToolStream(t *testing.T) {
	in := []byte(`{"model":"m","tool_choice":"required","messages":[{"role":"developer","content":"be terse"},{"role":"user","content":"hi"}]}`)
	req, err := Parse(PChat, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.System) != 1 || req.System[0].Text != "be terse" {
		t.Fatalf("developer role lost: %+v", req.System)
	}
	if req.ToolChoice != "required" {
		t.Fatalf("tool_choice lost: %v", req.ToolChoice)
	}
	out, err := Build(PChat, req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"max_completion_tokens":0`) {
		t.Fatalf("max_completion_tokens:0 leaked: %s", out)
	}
	if !strings.Contains(string(out), `"role":"system"`) || !strings.Contains(string(out), "be terse") {
		t.Fatalf("system dropped from buildChat: %s", out)
	}

	sse, err := EncodeStream(PChat, []Delta{
		{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "fn", ArgsDelta: `{"a":1}`},
		{Finish: "tool_calls"},
		{Done: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(sse), "data: ") {
		t.Fatalf("chat tool_call SSE missing data: prefix: %s", sse)
	}
	ds, err := DecodeStream(PChat, sse)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) == 0 || ds[0].Kind != KToolCall || ds[0].ToolID != "c1" || ds[0].ArgsDelta != `{"a":1}` {
		t.Fatalf("chat tool_call SSE did not round-trip: %+v", ds)
	}
}

func TestAnthropicProtocolFixes(t *testing.T) {
	req := &Request{
		Model:          "claude",
		ThinkingBudget: 2048,
		ToolChoice:     "required",
		System:         []Part{{Kind: KText, Text: "sys1"}},
		Messages: []Message{
			{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}},
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "thought", Signature: "gem_sig", SignedBy: PGemini},
				{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, Text: "opaque_data"},
				{Kind: KToolCall, Call: ToolCall{ID: "c1", Name: "f1", Arguments: `{}`}},
				{Kind: KToolCall, Call: ToolCall{ID: "c2", Name: "f2", Arguments: `{}`}},
			}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "c1", Content: "r1"}}}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "c2", Content: "r2"}}}},
		},
	}
	b, err := Build(PAnthropic, req)
	if err != nil {
		t.Fatal(err)
	}
	var parsed aReq
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Thinking == nil || parsed.Thinking.Type != "enabled" || parsed.Thinking.BudgetTokens != 2048 {
		t.Fatalf("thinking missing type=enabled: %+v", parsed.Thinking)
	}
	if parsed.MaxTokens <= 0 {
		t.Fatalf("max_tokens must be positive, got %d", parsed.MaxTokens)
	}
	if strings.Contains(string(b), "gem_sig") {
		t.Fatalf("cross-vendor signature leaked to anthropic: %s", b)
	}
	if !strings.Contains(string(b), `"data":"opaque_data"`) {
		t.Fatalf("redacted_thinking missing data field: %s", b)
	}
	if len(parsed.Messages) != 3 || parsed.Messages[2].Role != "user" {
		t.Fatalf("consecutive tool messages should merge into one user message: %+v", parsed.Messages)
	}

	// Stream decode: message_start usage + zero-arg tool_use
	anthStream := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":3}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"ping\",\"input\":{}}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":7}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	ds, err := DecodeStream(PAnthropic, []byte(anthStream))
	if err != nil {
		t.Fatal(err)
	}
	var gotTool bool
	var gotUsage *Usage
	for _, d := range ds {
		if d.Kind == KToolCall && d.ToolID == "t1" && d.ArgsDelta == "{}" {
			gotTool = true
		}
		if d.Usage != nil {
			gotUsage = d.Usage
		}
	}
	if !gotTool {
		t.Fatalf("zero-arg tool_use dropped: %+v", ds)
	}
	if gotUsage == nil || gotUsage.Prompt != 10 || gotUsage.CachedRead != 3 || gotUsage.Completion != 7 {
		t.Fatalf("message_start usage lost: %+v", gotUsage)
	}

	// Stream encode: error delta reachable + single message_delta + content_block_stop
	errSSE, err := EncodeStream(PAnthropic, []Delta{{Kind: KServerBlock, Finish: "error", Text: "bad req"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(errSSE), "event: error") {
		t.Fatalf("error delta unreachable in encodeAnthropic: %s", errSSE)
	}
	normSSE, err := EncodeStream(PAnthropic, []Delta{
		{Kind: KThinking, Text: "a"},
		{Kind: KText, Text: "b"},
		{Finish: "stop"},
		{Usage: &Usage{Prompt: 5, Completion: 6}},
		{Done: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(normSSE), `"type":"message_delta"`) != 1 {
		t.Fatalf("expected single message_delta: %s", normSSE)
	}
	if strings.Count(string(normSSE), `"type":"content_block_stop"`) != 2 {
		t.Fatalf("expected 2 content_block_stop events: %s", normSSE)
	}
}

func TestGeminiProtocolFixes(t *testing.T) {
	req := &Request{
		IncludeThoughts: true,
		ThinkingBudget:  512,
		Messages: []Message{
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "t", Signature: "anth_sig", SignedBy: PAnthropic},
				{Kind: KToolCall, Call: ToolCall{ID: "call_1", Name: "get_weather", Arguments: `{"city":"HZ"}`}},
			}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "call_1", Content: "31C"}}}},
		},
	}
	b, err := Build(PGemini, req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "anth_sig") {
		t.Fatalf("anthropic signature leaked to gemini: %s", b)
	}
	var parsed gReq
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.GenerationConfig == nil || parsed.GenerationConfig.ThinkingConfig == nil || !parsed.GenerationConfig.ThinkingConfig.IncludeThoughts {
		t.Fatalf("includeThoughts not under thinkingConfig: %s", b)
	}
	fr := parsed.Contents[1].Parts[0].FunctionResponse
	if fr == nil || fr.Name != "get_weather" {
		t.Fatalf("functionResponse.name not resolved: %+v", fr)
	}
	if !strings.HasPrefix(string(fr.Response), "{") {
		t.Fatalf("functionResponse.response must be JSON object: %s", fr.Response)
	}

	// Stream encode buffers partial tool call arguments into valid JSON
	gemSSE, err := EncodeStream(PGemini, []Delta{
		{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "fn", ArgsDelta: `{"k":`},
		{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"v"}`},
		{Finish: "length"},
		{Usage: &Usage{Prompt: 1, Completion: 2}},
		{Done: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gemSSE), `"args":{"k":"v"}`) {
		t.Fatalf("chunked tool call not buffered cleanly: %s", gemSSE)
	}
	if !strings.Contains(string(gemSSE), `"finishReason":"MAX_TOKENS"`) {
		t.Fatalf("expected MAX_TOKENS finishReason: %s", gemSSE)
	}
	if strings.Count(string(gemSSE), `"finishReason"`) != 1 {
		t.Fatalf("expected single terminal finishReason chunk: %s", gemSSE)
	}
}

func TestResponsesProtocolFixes(t *testing.T) {
	// Parse input_text / output_text
	in := []byte(`{"model":"m","input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"world"}]}]}`)
	req, err := Parse(PResponses, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 2 || req.Messages[0].Parts[0].Text != "hello" || req.Messages[1].Parts[0].Text != "world" {
		t.Fatalf("input_text/output_text parse failed: %+v", req.Messages)
	}

	// Literal text starting with '[' or '{' stays a valid JSON string
	built, err := Build(PResponses, &Request{
		Model: "m",
		Messages: []Message{
			{Role: "user", Parts: []Part{{Kind: KText, Text: `[not json`}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(built) {
		t.Fatalf("buildResponses emitted invalid JSON: %s", built)
	}

	// EncodeWhole + DecodeWhole roundtrip
	whole, err := EncodeWhole(PResponses, &Resp{
		Thinking: "step 1",
		Text:     "done",
		Calls:    []ToolCall{{ID: "c1", Name: "f", Arguments: `{"x":1}`}},
		Usage:    Usage{Prompt: 12, Completion: 8, CachedRead: 4, Counted: true},
		Finish:   "stop",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(whole) {
		t.Fatalf("EncodeWhole(PResponses) produced invalid JSON: %s", whole)
	}
	dec, err := DecodeWhole(PResponses, whole)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Text != "done" || dec.Thinking != "step 1" || len(dec.Calls) != 1 || dec.Usage.CachedRead != 4 {
		t.Fatalf("DecodeWhole(PResponses) mismatch: %+v", dec)
	}

	// Stream encode sequence_number + response.created before tool calls + .done events
	rSSE, err := EncodeStream(PResponses, []Delta{
		{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "f", ArgsDelta: `{"a":1}`},
		{Finish: "stop"},
		{Done: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"response.created", `"sequence_number":0`, "response.function_call_arguments.done", "response.output_item.done", "response.completed"} {
		if !strings.Contains(string(rSSE), want) {
			t.Fatalf("missing %s in responses stream:\n%s", want, rSSE)
		}
	}
}

func TestSSENoSpace(t *testing.T) {
	if ds, _ := DecodeStream(PChat, []byte("data:{\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata:[DONE]\n\n")); len(ds) != 2 || ds[0].Text != "hi" || !ds[1].Done {
		t.Fatalf("chat no-space SSE failed: %+v", ds)
	}
	if ds, _ := DecodeStream(PAnthropic, []byte("event:content_block_delta\ndata:{\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n")); len(ds) != 1 || ds[0].Text != "hi" {
		t.Fatalf("anthropic no-space SSE failed: %+v", ds)
	}
	if ds, _ := DecodeStream(PGemini, []byte("data:{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\n\n")); len(ds) != 1 || ds[0].Text != "hi" {
		t.Fatalf("gemini no-space SSE failed: %+v", ds)
	}
	if ds, _ := DecodeStream(PResponses, []byte("event:response.output_text.delta\ndata:{\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")); len(ds) != 1 || ds[0].Text != "hi" {
		t.Fatalf("responses no-space SSE failed: %+v", ds)
	}
}
