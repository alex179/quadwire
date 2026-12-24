package quadwire

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDialectInferenceAndVersionedRouting(t *testing.T) {
	cases := []struct {
		base, model, want string
	}{
		{"https://api.deepseek.com/v1", "deepseek-flash", DialectDeepSeek},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3-max", DialectQwen},
		{"https://ark.cn-beijing.volces.com/api/v3", "doubao-seed-2.0", DialectDoubao},
		{"https://api.minimaxi.com/v1", "MiniMax-M2.5", DialectMiniMax},
		{"https://open.bigmodel.cn/api/paas/v4", "glm-5", DialectGLM},
		{"https://api.moonshot.cn/v1", "kimi-k2.5", DialectKimi},
		{"https://api.hunyuan.cloud.tencent.com/v1", "hunyuan-turbos", DialectHunyuan},
		{"https://api.stepfun.com/v1", "step-3", DialectStepFun},
		{"https://custom-proxy.example.com/v1", "deepseek-v4-pro", DialectDeepSeek},
		{"https://custom-proxy.example.com/v1", "qwen3-32b", DialectQwen},
		{"https://custom-proxy.example.com/v1", "doubao-pro", DialectDoubao},
		{"https://custom-proxy.example.com/v1", "minimax-m4", DialectMiniMax},
		{"https://custom-proxy.example.com/v1", "gpt-5", DialectOpenAI},
	}
	for _, tc := range cases {
		if got := InferDialect(tc.base, tc.model); got != tc.want {
			t.Fatalf("InferDialect(%q, %q) = %q, want %q", tc.base, tc.model, got, tc.want)
		}
	}

	urlCases := []struct {
		base, proto, path, query, want string
	}{
		{"https://api.openai.com", PChat, "", "", "https://api.openai.com/v1/chat/completions"},
		{"https://api.deepseek.com/v1", PChat, "", "", "https://api.deepseek.com/v1/chat/completions"},
		{"https://api.deepseek.com/v1", PResponses, "", "", "https://api.deepseek.com/v1/responses"},
		{"https://api.deepseek.com/anthropic", PAnthropic, "", "", "https://api.deepseek.com/anthropic/v1/messages"},
		{"https://ark.cn-beijing.volces.com/api/v3", PChat, "", "", "https://ark.cn-beijing.volces.com/api/v3/chat/completions"},
		{"https://ark.cn-beijing.volces.com/api/v3", PResponses, "", "", "https://ark.cn-beijing.volces.com/api/v3/responses"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", PChat, "", "", "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions"},
		{"https://open.bigmodel.cn/api/paas/v4", PChat, "", "", "https://open.bigmodel.cn/api/paas/v4/chat/completions"},
	}
	for _, tc := range urlCases {
		if got := upstreamURL(tc.base, tc.proto, tc.path, tc.query, "m", false); got != tc.want {
			t.Fatalf("upstreamURL(%q, %q) = %q, want %q", tc.base, tc.proto, got, tc.want)
		}
	}
}

func TestDialectVendorWireFormats(t *testing.T) {
	enabled := true
	disabled := false
	zeroTemp := 0.0
	highTemp := 1.8

	// DeepSeek: max_tokens, thinking object, prompt_cache_hit_tokens
	dsWire, err := BuildWithDialect(PChat, DialectDeepSeek, &Request{
		Model:           "deepseek-v4-pro",
		MaxTokens:       1024,
		ThinkingEnabled: &enabled,
		Messages:        []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dsWire), `"max_tokens":1024`) || !strings.Contains(string(dsWire), `"thinking":{"type":"enabled"}`) {
		t.Fatalf("deepseek wire mismatch: %s", dsWire)
	}
	dsResp, err := DecodeWhole(PChat, []byte(`{"choices":[{"message":{"content":"ok","reasoning_content":"step"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":64}}`))
	if err != nil || dsResp.Usage.CachedRead != 64 || dsResp.Thinking != "step" {
		t.Fatalf("deepseek whole decode failed: %+v err=%v", dsResp, err)
	}
	dsSniff := Sniff(PChat, []byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":10,\"prompt_cache_hit_tokens\":32}}\n\ndata: [DONE]\n\n"))
	if dsSniff == nil || dsSniff.CachedRead != 32 {
		t.Fatalf("deepseek sniff cache hit failed: %+v", dsSniff)
	}

	// Qwen: enable_thinking, thinking_budget, enable_search, max_tokens
	qwWire, err := BuildWithDialect(PChat, DialectQwen, &Request{
		Model:           "qwen3.8-max",
		MaxTokens:       2048,
		ThinkingEnabled: &enabled,
		ThinkingBudget:  4096,
		Tools:           []Tool{{Type: "web_search"}},
		Messages:        []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "search news"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"max_tokens":2048`, `"enable_thinking":true`, `"thinking_budget":4096`, `"enable_search":true`} {
		if !strings.Contains(string(qwWire), want) {
			t.Fatalf("qwen wire missing %s: %s", want, qwWire)
		}
	}

	// Doubao: chat & responses web_search + thinking
	dbChat, err := BuildWithDialect(PChat, DialectDoubao, &Request{
		Model:           "doubao-seed",
		MaxTokens:       512,
		ThinkingEnabled: &disabled,
		Messages:        []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	if err != nil || !strings.Contains(string(dbChat), `"thinking":{"type":"disabled"}`) {
		t.Fatalf("doubao chat wire wrong: err=%v wire=%s", err, dbChat)
	}
	dbResp, err := BuildWithDialect(PResponses, DialectDoubao, &Request{
		Model:           "doubao-seed",
		ThinkingEnabled: &enabled,
		Tools:           []Tool{{Type: "web_search"}},
		Messages:        []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	if err != nil || !strings.Contains(string(dbResp), `"type":"web_search"`) || !strings.Contains(string(dbResp), `"thinking":{"type":"enabled"}`) {
		t.Fatalf("doubao responses wire wrong: err=%v wire=%s", err, dbResp)
	}

	// MiniMax: clamp temperature (0.01..1.0), reasoning_split, reasoning_details decode
	mmLow, err := BuildWithDialect(PChat, DialectMiniMax, &Request{
		Model:           "MiniMax-M2.5",
		MaxTokens:       512,
		Temperature:     &zeroTemp,
		ThinkingEnabled: &enabled,
		Messages:        []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	if err != nil || !strings.Contains(string(mmLow), `"temperature":0.01`) || !strings.Contains(string(mmLow), `"reasoning_split":true`) {
		t.Fatalf("minimax clamp/split wrong: err=%v wire=%s", err, mmLow)
	}
	mmHigh, err := BuildWithDialect(PChat, DialectMiniMax, &Request{
		Model:       "MiniMax-M2.5",
		Temperature: &highTemp,
		Messages:    []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
	})
	if err != nil || !strings.Contains(string(mmHigh), `"temperature":1`) {
		t.Fatalf("minimax upper clamp wrong: err=%v wire=%s", err, mmHigh)
	}
	mmStream, err := DecodeStream(PChat, []byte("data: {\"choices\":[{\"delta\":{\"reasoning_details\":[{\"text\":\"mm-think\"}]}}]}\n\ndata: [DONE]\n\n"))
	if err != nil || len(mmStream) == 0 || mmStream[0].Kind != KThinking || mmStream[0].Text != "mm-think" {
		t.Fatalf("minimax stream reasoning_details failed: %+v err=%v", mmStream, err)
	}

	// GLM, Kimi, Hunyuan web search dialects
	for _, tc := range []struct {
		dialect, want string
	}{
		{DialectGLM, `"web_search":{"enable":true}`},
		{DialectKimi, `"$web_search"`},
		{DialectHunyuan, `"enable_enhancement":true`},
	} {
		w, err := BuildWithDialect(PChat, tc.dialect, &Request{
			Model:    "m",
			Tools:    []Tool{{Type: "web_search"}},
			Messages: []Message{{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}}},
		})
		if err != nil || !json.Valid(w) || !strings.Contains(string(w), tc.want) {
			t.Fatalf("%s web_search mismatch: want %s got %s (err=%v)", tc.dialect, tc.want, w, err)
		}
	}
}
