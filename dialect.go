package quadwire

import (
	"net/url"
	"strings"
)

// Vendor dialect constants control provider-specific request fields and
// constraints while keeping the canonical IR protocol-agnostic.
const (
	DialectAuto      = ""
	DialectOpenAI    = "openai"
	DialectAnthropic = "anthropic"
	DialectGemini    = "gemini"
	DialectDeepSeek  = "deepseek"
	DialectQwen      = "qwen"
	DialectDoubao    = "doubao"
	DialectMiniMax   = "minimax"
	DialectGLM       = "glm"
	DialectKimi      = "kimi"
	DialectHunyuan   = "hunyuan"
	DialectStepFun   = "stepfun"
	DialectAzure     = "azure"
	DialectBedrock   = "bedrock"
	DialectVertex    = "vertex"
)

// DialectProfile describes wire-level differences for a resolved upstream dialect.
type DialectProfile struct {
	Name          string
	UseMaxTokens  bool    // emit max_tokens instead of max_completion_tokens
	ThinkingMode  string  // "effort" | "thinking_obj" | "enable_thinking" | "reasoning_split"
	WebSearchMode string  // "none" | "enable_search" | "tool_web_search" | "glm_web_search" | "kimi_web_search" | "enable_enhancement"
	ClampTempMin  float64 // >0 clamps *Temperature to [ClampTempMin, ClampTempMax]
	ClampTempMax  float64
}

var dialectProfiles = map[string]DialectProfile{
	DialectDeepSeek: {Name: DialectDeepSeek, UseMaxTokens: true, ThinkingMode: "thinking_obj", WebSearchMode: "none"},
	DialectQwen:     {Name: DialectQwen, UseMaxTokens: true, ThinkingMode: "enable_thinking", WebSearchMode: "enable_search"},
	DialectDoubao:   {Name: DialectDoubao, UseMaxTokens: true, ThinkingMode: "thinking_obj", WebSearchMode: "tool_web_search"},
	DialectMiniMax:  {Name: DialectMiniMax, UseMaxTokens: true, ThinkingMode: "reasoning_split", WebSearchMode: "none", ClampTempMin: 0.01, ClampTempMax: 1.0},
	DialectGLM:      {Name: DialectGLM, UseMaxTokens: true, ThinkingMode: "thinking_obj", WebSearchMode: "glm_web_search"},
	DialectKimi:     {Name: DialectKimi, UseMaxTokens: true, ThinkingMode: "thinking_obj", WebSearchMode: "kimi_web_search"},
	DialectHunyuan:  {Name: DialectHunyuan, UseMaxTokens: true, ThinkingMode: "effort", WebSearchMode: "enable_enhancement"},
	DialectStepFun:  {Name: DialectStepFun, UseMaxTokens: true, ThinkingMode: "effort", WebSearchMode: "tool_web_search"},
	DialectAzure:    {Name: DialectAzure, ThinkingMode: "effort", WebSearchMode: "tool_web_search"},
	DialectBedrock:  {Name: DialectBedrock, UseMaxTokens: true, ThinkingMode: "effort", WebSearchMode: "none"},
	DialectVertex:   {Name: DialectVertex, ThinkingMode: "effort", WebSearchMode: "tool_web_search"},
}

func dialectProfileOf(dialect string) DialectProfile {
	if p, ok := dialectProfiles[strings.ToLower(strings.TrimSpace(dialect))]; ok {
		return p
	}
	return DialectProfile{Name: DialectOpenAI, ThinkingMode: "effort", WebSearchMode: "tool_web_search"}
}

type dialectRule struct {
	dialect string
	keys    []string
}

var (
	urlDialectRules = []dialectRule{
		{DialectDeepSeek, []string{"deepseek"}},
		{DialectQwen, []string{"dashscope", "qianwen", "aliyuncs"}},
		{DialectDoubao, []string{"volces", "volcengine", "ark."}},
		{DialectMiniMax, []string{"minimax", "minimaxi"}},
		{DialectGLM, []string{"bigmodel", "zhipu", "z.ai"}},
		{DialectKimi, []string{"moonshot"}},
		{DialectHunyuan, []string{"hunyuan", "lkeap"}},
		{DialectStepFun, []string{"stepfun"}},
		{DialectAzure, []string{".openai.azure.com", ".cognitiveservices.azure.com"}},
		{DialectBedrock, []string{"bedrock-runtime.", ".bedrock."}},
		{DialectVertex, []string{"aiplatform.googleapis.com"}},
		{DialectAnthropic, []string{"anthropic"}},
		{DialectGemini, []string{"generativelanguage.googleapis"}},
	}
	modelDialectRules = []dialectRule{
		{DialectDeepSeek, []string{"deepseek"}},
		{DialectQwen, []string{"qwen"}},
		{DialectDoubao, []string{"doubao", "ep-"}},
		{DialectMiniMax, []string{"minimax", "abab"}},
		{DialectGLM, []string{"glm", "chatglm"}},
		{DialectKimi, []string{"kimi", "moonshot"}},
		{DialectHunyuan, []string{"hunyuan"}},
		{DialectStepFun, []string{"step-"}},
		{DialectAnthropic, []string{"claude"}},
		{DialectGemini, []string{"gemini"}},
	}
)

// InferDialect detects a vendor dialect from the upstream baseURL and model name.
func InferDialect(baseURL, model string) string {
	if u, err := url.Parse(strings.ToLower(baseURL)); err == nil {
		hostPath := u.Host + u.Path
		for _, r := range urlDialectRules {
			for _, k := range r.keys {
				if strings.Contains(hostPath, k) {
					return r.dialect
				}
			}
		}
	}
	lowModel := strings.ToLower(strings.TrimSpace(model))
	for _, r := range modelDialectRules {
		for _, k := range r.keys {
			if strings.HasPrefix(lowModel, k) {
				return r.dialect
			}
		}
	}
	return DialectOpenAI
}

// ResolveDialect returns explicit if non-empty, or infers from baseURL and model.
func ResolveDialect(explicit, baseURL, model string) string {
	if s := strings.ToLower(strings.TrimSpace(explicit)); s != "" {
		return s
	}
	return InferDialect(baseURL, model)
}
