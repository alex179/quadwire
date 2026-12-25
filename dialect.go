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

func dialectProfileOf(dialect string) DialectProfile {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case DialectDeepSeek:
		return DialectProfile{
			Name:          DialectDeepSeek,
			UseMaxTokens:  true,
			ThinkingMode:  "thinking_obj",
			WebSearchMode: "none",
		}
	case DialectQwen:
		return DialectProfile{
			Name:          DialectQwen,
			UseMaxTokens:  true,
			ThinkingMode:  "enable_thinking",
			WebSearchMode: "enable_search",
		}
	case DialectDoubao:
		return DialectProfile{
			Name:          DialectDoubao,
			UseMaxTokens:  true,
			ThinkingMode:  "thinking_obj",
			WebSearchMode: "tool_web_search",
		}
	case DialectMiniMax:
		return DialectProfile{
			Name:          DialectMiniMax,
			UseMaxTokens:  true,
			ThinkingMode:  "reasoning_split",
			WebSearchMode: "none",
			ClampTempMin:  0.01,
			ClampTempMax:  1.0,
		}
	case DialectGLM:
		return DialectProfile{
			Name:          DialectGLM,
			UseMaxTokens:  true,
			ThinkingMode:  "thinking_obj",
			WebSearchMode: "glm_web_search",
		}
	case DialectKimi:
		return DialectProfile{
			Name:          DialectKimi,
			UseMaxTokens:  true,
			ThinkingMode:  "thinking_obj",
			WebSearchMode: "kimi_web_search",
		}
	case DialectHunyuan:
		return DialectProfile{
			Name:          DialectHunyuan,
			UseMaxTokens:  true,
			ThinkingMode:  "effort",
			WebSearchMode: "enable_enhancement",
		}
	case DialectStepFun:
		return DialectProfile{
			Name:          DialectStepFun,
			UseMaxTokens:  true,
			ThinkingMode:  "effort",
			WebSearchMode: "tool_web_search",
		}
	case DialectAzure:
		return DialectProfile{
			Name:          DialectAzure,
			UseMaxTokens:  false,
			ThinkingMode:  "effort",
			WebSearchMode: "tool_web_search",
		}
	case DialectBedrock:
		return DialectProfile{
			Name:          DialectBedrock,
			UseMaxTokens:  true,
			ThinkingMode:  "effort",
			WebSearchMode: "none",
		}
	case DialectVertex:
		return DialectProfile{
			Name:          DialectVertex,
			UseMaxTokens:  false,
			ThinkingMode:  "effort",
			WebSearchMode: "tool_web_search",
		}
	default:
		return DialectProfile{
			Name:          DialectOpenAI,
			UseMaxTokens:  false,
			ThinkingMode:  "effort",
			WebSearchMode: "tool_web_search",
		}
	}
}

// InferDialect detects a vendor dialect from the upstream baseURL and model name.
func InferDialect(baseURL, model string) string {
	lowURL := strings.ToLower(baseURL)
	if u, err := url.Parse(lowURL); err == nil {
		hostPath := u.Host + u.Path
		switch {
		case strings.Contains(hostPath, "deepseek"):
			return DialectDeepSeek
		case strings.Contains(hostPath, "dashscope") || strings.Contains(hostPath, "qianwen") || strings.Contains(hostPath, "aliyuncs"):
			return DialectQwen
		case strings.Contains(hostPath, "volces") || strings.Contains(hostPath, "volcengine") || strings.Contains(hostPath, "ark."):
			return DialectDoubao
		case strings.Contains(hostPath, "minimax") || strings.Contains(hostPath, "minimaxi"):
			return DialectMiniMax
		case strings.Contains(hostPath, "bigmodel") || strings.Contains(hostPath, "zhipu") || strings.Contains(hostPath, "z.ai"):
			return DialectGLM
		case strings.Contains(hostPath, "moonshot"):
			return DialectKimi
		case strings.Contains(hostPath, "hunyuan") || strings.Contains(hostPath, "lkeap"):
			return DialectHunyuan
		case strings.Contains(hostPath, "stepfun"):
			return DialectStepFun
		case strings.Contains(hostPath, ".openai.azure.com") || strings.Contains(hostPath, ".cognitiveservices.azure.com"):
			return DialectAzure
		case strings.Contains(hostPath, "bedrock-runtime.") || strings.Contains(hostPath, ".bedrock."):
			return DialectBedrock
		case strings.Contains(hostPath, "aiplatform.googleapis.com"):
			return DialectVertex
		case strings.Contains(hostPath, "anthropic"):
			return DialectAnthropic
		case strings.Contains(hostPath, "generativelanguage.googleapis"):
			return DialectGemini
		}
	}

	lowModel := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(lowModel, "deepseek"):
		return DialectDeepSeek
	case strings.HasPrefix(lowModel, "qwen"):
		return DialectQwen
	case strings.HasPrefix(lowModel, "doubao") || strings.HasPrefix(lowModel, "ep-"):
		return DialectDoubao
	case strings.HasPrefix(lowModel, "minimax") || strings.HasPrefix(lowModel, "abab"):
		return DialectMiniMax
	case strings.HasPrefix(lowModel, "glm") || strings.HasPrefix(lowModel, "chatglm"):
		return DialectGLM
	case strings.HasPrefix(lowModel, "kimi") || strings.HasPrefix(lowModel, "moonshot"):
		return DialectKimi
	case strings.HasPrefix(lowModel, "hunyuan"):
		return DialectHunyuan
	case strings.HasPrefix(lowModel, "step-"):
		return DialectStepFun
	case strings.HasPrefix(lowModel, "claude"):
		return DialectAnthropic
	case strings.HasPrefix(lowModel, "gemini"):
		return DialectGemini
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
