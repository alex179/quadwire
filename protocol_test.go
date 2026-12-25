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
	var parsed struct {
		MaxTokens int `json:"max_tokens"`
		Thinking  *struct {
			Type         string `json:"type"`
			BudgetTokens int    `json:"budget_tokens"`
		} `json:"thinking"`
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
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
	var parsed struct {
		Contents []struct {
			Parts []struct {
				FunctionResponse *gFR `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig *struct {
			ThinkingConfig *struct {
				IncludeThoughts bool `json:"includeThoughts"`
			} `json:"thinkingConfig"`
		} `json:"generationConfig"`
	}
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

func TestMultimodalImagesAllProtocols(t *testing.T) {
	// URL image round-trip across Chat, Anthropic, Gemini, Responses
	urlReq := &Request{
		Model: "m",
		Messages: []Message{{
			Role: "user",
			Parts: []Part{
				{Kind: KText, Text: "describe"},
				{Kind: KImage, Image: &ImagePart{URL: "https://example.com/cat.png", MimeType: "image/png", Detail: "high"}},
			},
		}},
	}
	for _, p := range protos() {
		wire, err := Build(p, urlReq)
		if err != nil {
			t.Fatalf("build URL image %s: %v", p, err)
		}
		parsed, err := Parse(p, wire)
		if err != nil {
			t.Fatalf("parse URL image %s: %v", p, err)
		}
		img := meshFind(parsed, KImage)
		if img == nil || img.Image == nil || img.Image.URL != "https://example.com/cat.png" {
			t.Fatalf("%s URL image lost: %+v (wire: %s)", p, img, wire)
		}
	}

	// Base64 image round-trip across all 4 protocols
	b64Req := &Request{
		Model: "m",
		Messages: []Message{{
			Role: "user",
			Parts: []Part{
				{Kind: KText, Text: "what is this"},
				{Kind: KImage, Image: &ImagePart{MimeType: "image/jpeg", Data: "/9j/4AAQ"}},
			},
		}},
	}
	for _, p := range protos() {
		wire, err := Build(p, b64Req)
		if err != nil {
			t.Fatalf("build base64 image %s: %v", p, err)
		}
		parsed, err := Parse(p, wire)
		if err != nil {
			t.Fatalf("parse base64 image %s: %v", p, err)
		}
		img := meshFind(parsed, KImage)
		if img == nil || img.Image == nil || img.Image.Data != "/9j/4AAQ" || img.Image.MimeType != "image/jpeg" {
			t.Fatalf("%s base64 image lost: %+v (wire: %s)", p, img, wire)
		}
	}
}

func TestStructuredOutputCrossProtocol(t *testing.T) {
	// json_schema from Chat translates into Anthropic, Gemini, and Responses
	chatSchema := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"person","strict":true,"schema":{"type":"object","properties":{"name":{"type":"string"}}}}}}`)
	req, err := Parse(PChat, chatSchema)
	if err != nil {
		t.Fatal(err)
	}
	for _, dst := range protos() {
		wire, err := Build(dst, req)
		if err != nil {
			t.Fatalf("build schema %s: %v", dst, err)
		}
		req2, err := Parse(dst, wire)
		if err != nil {
			t.Fatalf("parse schema %s: %v", dst, err)
		}
		spec := extractSchemaSpec(req2)
		if spec == nil || spec.Kind != "json_schema" || !strings.Contains(string(spec.Schema), `"person"`) && !strings.Contains(string(spec.Schema), `"properties"`) {
			t.Fatalf("%s lost structured schema: %+v (wire: %s)", dst, spec, wire)
		}
	}

	// json_object from Chat translates to Gemini application/json
	chatObj := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`)
	reqObj, _ := Parse(PChat, chatObj)
	gemWire, _ := Build(PGemini, reqObj)
	gemParsed, _ := Parse(PGemini, gemWire)
	if gemParsed.ResponseMimeType != "application/json" {
		t.Fatalf("gemini json_object mime lost: %s", gemWire)
	}
}

func TestToolChoiceAllProtocols(t *testing.T) {
	cases := []any{
		"auto",
		"none",
		"required",
		map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}},
	}
	for _, tc := range cases {
		wantIntent, wantName := toolChoiceIntent(tc)
		req := &Request{
			Model:      "m",
			Messages:   []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
			Tools:      []Tool{{Name: "lookup", Schema: json.RawMessage(`{"type":"object"}`)}},
			ToolChoice: tc,
		}
		for _, p := range protos() {
			wire, err := Build(p, req)
			if err != nil {
				t.Fatalf("%s build tool_choice: %v", p, err)
			}
			parsed, err := Parse(p, wire)
			if err != nil {
				t.Fatalf("%s parse tool_choice: %v", p, err)
			}
			gotIntent, gotName := toolChoiceIntent(parsed.ToolChoice)
			if gotIntent != wantIntent || gotName != wantName {
				t.Fatalf("%s tool_choice mismatch: got (%q,%q) want (%q,%q)\nwire: %s", p, gotIntent, gotName, wantIntent, wantName, wire)
			}
		}
	}
}

func TestStopReasoningAndToolError(t *testing.T) {
	// String stop normalized to array for Anthropic & Gemini
	req := &Request{
		Model:     "m",
		Reasoning: "high",
		Stop:      json.RawMessage(`"END"`),
		Messages:  []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	}
	anthWire, _ := Build(PAnthropic, req)
	anthParsed, _ := Parse(PAnthropic, anthWire)
	if string(anthParsed.Stop) != `["END"]` || anthParsed.ThinkingBudget != 16384 || anthParsed.MaxTokens <= 16384 {
		t.Fatalf("anthropic stop/budget mismatch: stop=%s budget=%d max=%d", anthParsed.Stop, anthParsed.ThinkingBudget, anthParsed.MaxTokens)
	}
	gemWire, _ := Build(PGemini, req)
	gemParsed, _ := Parse(PGemini, gemWire)
	if string(gemParsed.Stop) != `["END"]` || gemParsed.ThinkingLevel != "high" {
		t.Fatalf("gemini stop/thinkingLevel mismatch: stop=%s level=%q", gemParsed.Stop, gemParsed.ThinkingLevel)
	}

	// ToolResult.IsError & CacheControl round-trip on Anthropic
	errReq := &Request{
		Model:  "claude",
		System: []Part{{Kind: KText, Text: "sys", CacheControl: json.RawMessage(`{"type":"ephemeral"}`)}},
		Messages: []Message{
			{Role: "user", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "t1", Content: "boom", IsError: true}}}},
		},
	}
	b, _ := Build(PAnthropic, errReq)
	p, _ := Parse(PAnthropic, b)
	if len(p.System) != 1 || string(p.System[0].CacheControl) != `{"type":"ephemeral"}` {
		t.Fatalf("cache_control lost: %+v", p.System)
	}
	if !p.Messages[0].Parts[0].Result.IsError {
		t.Fatalf("is_error lost: %+v", p.Messages[0].Parts[0].Result)
	}
}

func TestChatGeminiSamplingAndNativeFields(t *testing.T) {
	seed := 42
	pp := 0.25
	fp := 0.5
	req := &Request{
		Model:            "m",
		Seed:             &seed,
		PresencePenalty:  &pp,
		FrequencyPenalty: &fp,
		User:             "u1",
		Messages:         []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	}
	chatWire, err := Build(PChat, req)
	if err != nil {
		t.Fatal(err)
	}
	reqChat, err := Parse(PChat, chatWire)
	if err != nil {
		t.Fatal(err)
	}
	if reqChat.Seed == nil || *reqChat.Seed != 42 || reqChat.PresencePenalty == nil || *reqChat.PresencePenalty != 0.25 || reqChat.User != "u1" {
		t.Fatalf("chat sampling/user lost: %+v", reqChat)
	}

	gemWire, err := Build(PGemini, reqChat)
	if err != nil {
		t.Fatal(err)
	}
	reqGem, err := Parse(PGemini, gemWire)
	if err != nil {
		t.Fatal(err)
	}
	if reqGem.Seed == nil || *reqGem.Seed != 42 || reqGem.FrequencyPenalty == nil || *reqGem.FrequencyPenalty != 0.5 {
		t.Fatalf("gemini sampling lost: %+v", reqGem)
	}

	// Gemini safetySettings + cachedContent round-trip
	gemNative := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"cachedContent":"cachedContents/c1","safetySettings":[{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_NONE"}]}`)
	gn, err := Parse(PGemini, gemNative)
	if err != nil {
		t.Fatal(err)
	}
	gnOut, _ := Build(PGemini, gn)
	if !strings.Contains(string(gnOut), "cachedContents/c1") || !strings.Contains(string(gnOut), "HARM_CATEGORY_HATE_SPEECH") {
		t.Fatalf("gemini native fields lost: %s", gnOut)
	}

	// Responses previous_response_id, store, reasoning_tokens, and completed.output
	storeFalse := false
	rWire, _ := Build(PResponses, &Request{
		Model:              "m",
		PreviousResponseID: "resp_prev",
		Store:              &storeFalse,
		User:               "u2",
		Messages:           []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	rParsed, _ := Parse(PResponses, rWire)
	if rParsed.PreviousResponseID != "resp_prev" || rParsed.Store == nil || *rParsed.Store || rParsed.User != "u2" {
		t.Fatalf("responses native fields lost: %+v", rParsed)
	}
	rStream, err := EncodeStream(PResponses, []Delta{
		{Kind: KText, Text: "hi"},
		{Finish: "stop"},
		{Usage: &Usage{Prompt: 5, Completion: 9, Reasoning: 4, Counted: true}},
		{Done: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rStream), `"reasoning_tokens":4`) || !strings.Contains(string(rStream), `"output":[`) {
		t.Fatalf("responses completed output or reasoning_tokens missing: %s", rStream)
	}
	sniffU := Sniff(PResponses, rStream)
	if sniffU == nil || sniffU.Reasoning != 4 {
		t.Fatalf("responses sniff reasoning_tokens lost: %+v", sniffU)
	}
}

func TestProtoNativeGatewayErrors(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	g := NewGateway(Options{BaseURL: up.URL, MaxBodyBytes: 16, FactSink: nopSink{}})
	defer g.Close()

	// Anthropic 413 -> {"type":"error","error":{"type":...}}
	reqAnth, _ := http.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"too long payload"}]}`))
	recAnth := httptest.NewRecorder()
	g.ServeHTTP(recAnth, reqAnth)
	if recAnth.Code != http.StatusRequestEntityTooLarge || !strings.Contains(recAnth.Body.String(), `"type":"error"`) {
		t.Fatalf("anthropic error format wrong: %d %s", recAnth.Code, recAnth.Body.String())
	}

	// Gemini 413 -> {"error":{"code":413,"status":"INVALID_ARGUMENT"}}
	reqGem, _ := http.NewRequest(http.MethodPost, "/v1beta/models/gemini:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"too long payload"}]}]}`))
	recGem := httptest.NewRecorder()
	g.ServeHTTP(recGem, reqGem)
	if recGem.Code != http.StatusRequestEntityTooLarge || !strings.Contains(recGem.Body.String(), `"status":"INVALID_ARGUMENT"`) {
		t.Fatalf("gemini error format wrong: %d %s", recGem.Code, recGem.Body.String())
	}
}

func TestAppendJSONStringEdgeCases(t *testing.T) {
	samples := []string{
		"",
		"simple ascii",
		"quotes \"here\" and \\backslash\\",
		"ctrl \x00 \x01 \b \f \n \r \t \x1f",
		"unicode 中文 🚀 café",
		"line sep \u2028 para sep \u2029",
		string([]byte{0xff, 0xfe, 'a'}),
	}
	for _, s := range samples {
		got := appendJSONString(nil, s)
		if !json.Valid(got) {
			t.Fatalf("appendJSONString produced invalid JSON for %q: %s", s, got)
		}
		var decoded string
		if err := json.Unmarshal(got, &decoded); err != nil {
			t.Fatalf("unmarshal failed for %q (%s): %v", s, got, err)
		}
		wantBytes, _ := json.Marshal(s)
		var wantDecoded string
		_ = json.Unmarshal(wantBytes, &wantDecoded)
		if decoded != wantDecoded {
			t.Fatalf("decoded mismatch for %q: got %q want %q", s, decoded, wantDecoded)
		}
	}
}

func TestInterleavedParallelToolCalls(t *testing.T) {
	deltas := []Delta{
		{Kind: KToolCall, ToolIndex: 0, ToolID: "call_0", ToolName: "weather", ArgsDelta: `{"city":`},
		{Kind: KToolCall, ToolIndex: 1, ToolID: "call_1", ToolName: "stock", ArgsDelta: `{"sym":`},
		{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"NYC"}`},
		{Kind: KToolCall, ToolIndex: 1, ArgsDelta: `"NVDA"}`},
		{Finish: "tool_calls"},
		{Done: true},
	}
	for _, p := range protos() {
		raw, err := EncodeStream(p, deltas)
		if err != nil {
			t.Fatalf("encode %s: %v", p, err)
		}
		gotDeltas, err := DecodeStream(p, raw)
		if err != nil {
			t.Fatalf("decode %s: %v", p, err)
		}
		byIdx := map[int]*ToolCall{}
		for _, d := range gotDeltas {
			if d.Kind != KToolCall {
				continue
			}
			tc := byIdx[d.ToolIndex]
			if tc == nil {
				tc = &ToolCall{}
				byIdx[d.ToolIndex] = tc
			}
			if d.ToolID != "" {
				tc.ID = d.ToolID
			}
			if d.ToolName != "" {
				tc.Name = d.ToolName
			}
			tc.Arguments += d.ArgsDelta
		}
		if len(byIdx) != 2 {
			t.Fatalf("%s expected 2 distinct tool calls, got %d (%+v)\nwire:\n%s", p, len(byIdx), byIdx, raw)
		}
		byID := map[string]ToolCall{}
		for _, tc := range byIdx {
			byID[tc.ID] = *tc
		}
		if byID["call_0"].Name != "weather" || byID["call_0"].Arguments != `{"city":"NYC"}` {
			t.Fatalf("%s call_0 corrupted: %+v\nwire:\n%s", p, byID["call_0"], raw)
		}
		if byID["call_1"].Name != "stock" || byID["call_1"].Arguments != `{"sym":"NVDA"}` {
			t.Fatalf("%s call_1 corrupted: %+v\nwire:\n%s", p, byID["call_1"], raw)
		}
	}
}

func TestAnthropicToolResultWithImage(t *testing.T) {
	wire := []byte(`{
		"model":"claude-sonnet",
		"max_tokens":1024,
		"messages":[{
			"role":"user",
			"content":[{
				"type":"tool_result",
				"tool_use_id":"toolu_1",
				"is_error":true,
				"content":[
					{"type":"text","text":"screen: "},
					{"type":"text","text":"ok"},
					{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw=="}}
				]
			}]
		}]
	}`)
	req, err := Parse(PAnthropic, wire)
	if err != nil {
		t.Fatal(err)
	}
	resPart := meshFind(req, KToolResult)
	if resPart == nil || resPart.Result.ID != "toolu_1" || !resPart.Result.IsError || resPart.Result.Content != "screen: ok" {
		t.Fatalf("tool_result parsed incorrectly: %+v", resPart)
	}
	imgPart := meshFind(req, KImage)
	if imgPart == nil || imgPart.Image == nil || imgPart.Image.MimeType != "image/png" || imgPart.Image.Data != "iVBORw==" {
		t.Fatalf("tool_result image lost: %+v", imgPart)
	}
}

func TestPeekModelTailAndMiddle(t *testing.T) {
	pad := strings.Repeat("x", 8192)
	// Top-level model after 4KB messages (tail fast path)
	tailBody := []byte(`{"messages":[{"role":"user","content":"` + pad + `","nested":{"model":"wrong"}}],"model":"tail-m"}`)
	if got := peekModel(tailBody); got != "tail-m" {
		t.Fatalf("tail peekModel = %q, want tail-m", got)
	}
	// Top-level model in the middle (outside both 4KB head and tail windows)
	midBody := []byte(`{"messages":[{"role":"user","content":"` + pad + `"}],"model":"mid-m","tools":[{"type":"function","function":{"name":"f","description":"` + pad + `"}}]}`)
	if got := peekModel(midBody); got != "mid-m" {
		t.Fatalf("middle peekModel = %q, want mid-m", got)
	}
	// Nested model only must not leak as top-level model
	nestedOnly := []byte(`{"messages":[{"role":"user","content":"` + pad + `","extra":{"model":"fake"}}],"tools":[{"name":"t","description":"` + pad + `"}]}`)
	if got := peekModel(nestedOnly); got != "" {
		t.Fatalf("nested-only peekModel = %q, want empty", got)
	}
	// Long escaped string at tail spanning before 4KB tail boundary
	escTail := []byte(`{"model":"esc-mid","messages":[{"role":"user","content":"` + strings.Repeat(`\"`+pad, 2) + `"}]}`)
	if got := peekModel(escTail); got != "esc-mid" {
		t.Fatalf("escaped-tail peekModel = %q, want esc-mid", got)
	}
}

func TestUnwrapSingleResultJSON(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{`{"result":"ok"}`, "ok", true},
		{` { "result" : "a\"b\nc" } `, "a\"b\nc", true},
		{`{"result":""}`, "", true},
		{`{"result":"a","extra":1}`, "", false},
		{`{"other":"ok"}`, "", false},
		{`{"result":123}`, "", false},
		{`{}`, "", false},
		{`{"result":"\x"}`, "", false},
		{`{"result":"unterminated`, "", false},
	}
	for _, tc := range cases {
		got, ok := unwrapSingleResultJSON([]byte(tc.in))
		if ok != tc.wantOK || got != tc.want {
			t.Fatalf("unwrapSingleResultJSON(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestDirectBuildEdgeCases(t *testing.T) {
	req := &Request{
		Model:  "edge-model",
		Stream: true,
		System: []Part{{Kind: KText, Text: "sys \"quote\" \\slash\n\t<> & 中文", CacheControl: json.RawMessage(`{"type":"ephemeral"}`)}},
		Tools: []Tool{{
			Name:        "fn_1",
			Description: "desc \"line1\"\nline2",
			Schema:      json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		}},
		Messages: []Message{
			{Role: "user", Parts: []Part{
				{Kind: KText, Text: "look at this <tag> & 中文 🚀"},
				{Kind: KImage, Image: &ImagePart{MimeType: "image/png", Data: "iVBORw=="}, CacheControl: json.RawMessage(`{"type":"ephemeral"}`)},
				{Kind: KImage, Image: &ImagePart{URL: "https://example.com/a.png", MimeType: "image/png", Detail: "high"}},
			}},
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "pondering \"deeply\"", Signature: "sig_1", SignedBy: PAnthropic},
				{Kind: KToolCall, Call: ToolCall{ID: "call_ok", Name: "fn_1", Arguments: `{"q":"hi"}`}},
				{Kind: KToolCall, Call: ToolCall{ID: "call_bad", Name: "fn_1", Arguments: `not-json`}},
			}},
			{Role: "tool", Parts: []Part{
				{Kind: KToolResult, Result: ToolResult{ID: "call_ok", Name: "fn_1", Content: "", IsError: true}},
				{Kind: KToolResult, Result: ToolResult{ID: "call_bad", Name: "fn_1", Content: "err \"msg\"\nline2"}},
			}},
		},
	}

	for _, p := range protos() {
		wire, err := Build(p, req)
		if err != nil {
			t.Fatalf("Build(%s) failed: %v", p, err)
		}
		if !json.Valid(wire) {
			t.Fatalf("Build(%s) produced invalid JSON:\n%s", p, wire)
		}
		parsed, err := Parse(p, wire)
		if err != nil {
			t.Fatalf("Parse(%s, Build) failed: %v\nwire:\n%s", p, err, wire)
		}
		if p != PGemini && parsed.Model != "edge-model" {
			t.Fatalf("%s model mismatch: %q", p, parsed.Model)
		}
		if img := meshFind(parsed, KImage); img == nil || img.Image == nil || img.Image.Data != "iVBORw==" {
			t.Fatalf("%s base64 image lost in edge roundtrip", p)
		}
	}

	// Empty messages and empty-role messages must emit valid JSON arrays.
	for _, edgeReq := range []*Request{
		{Model: "m"},
		{Model: "m", Messages: []Message{
			{Role: "", Parts: []Part{{Kind: KText, Text: "a"}}},
			{Role: "user", Parts: []Part{{Kind: KText, Text: "b"}}},
		}},
	} {
		for _, p := range protos() {
			wire, err := Build(p, edgeReq)
			if err != nil || !json.Valid(wire) {
				t.Fatalf("Build edge %s invalid: err=%v json=%s", p, err, wire)
			}
			if _, err := Parse(p, wire); err != nil {
				t.Fatalf("Parse edge %s failed: %v", p, err)
			}
		}
	}
}
