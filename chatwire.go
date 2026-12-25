package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Chat Completions wire codec.

type cwToolFunc struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type cwToolCall struct {
	ID       string      `json:"id,omitempty"`
	Type     string      `json:"type,omitempty"`
	Index    *int        `json:"index,omitempty"`
	Function *cwToolFunc `json:"function,omitempty"`
}

type cwImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type cwContentPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *cwImageURL `json:"image_url,omitempty"`
}

type cwMsg struct {
	Role             string              `json:"role"`
	Content          json.RawMessage     `json:"content,omitempty"`
	Refusal          string              `json:"refusal,omitempty"`
	Annotations      json.RawMessage     `json:"annotations,omitempty"`
	Audio            *RespAudio          `json:"audio,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	Reasoning        string              `json:"reasoning,omitempty"`
	ReasoningDetails []cwReasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []cwToolCall        `json:"tool_calls,omitempty"`
	ToolCallID       string              `json:"tool_call_id,omitempty"`
}

type cwFilePart struct {
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type cwInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format,omitempty"`
}

type cwVideoURL struct {
	URL string `json:"url"`
	FPS *int   `json:"fps,omitempty"`
}

type cwParseContentPart struct {
	Type       string        `json:"type"`
	Text       string        `json:"text,omitempty"`
	ImageURL   *cwImageURL   `json:"image_url,omitempty"`
	File       *cwFilePart   `json:"file,omitempty"`
	InputAudio *cwInputAudio `json:"input_audio,omitempty"`
	VideoURL   *cwVideoURL   `json:"video_url,omitempty"`
}

type cwParsedContent struct {
	text  string
	parts []Part
	isArr bool
}

func (c *cwParsedContent) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &c.text)
	case '[':
		c.isArr = true
		var cparts []cwParseContentPart
		if err := json.Unmarshal(data, &cparts); err != nil {
			return err
		}
		c.parts = make([]Part, 0, len(cparts))
		var sb strings.Builder
		for _, p := range cparts {
			switch p.Type {
			case "text", "input_text", "output_text":
				if p.Text != "" {
					sb.WriteString(p.Text)
					c.parts = append(c.parts, Part{Kind: KText, Text: p.Text})
				}
			case "image_url":
				if p.ImageURL != nil && p.ImageURL.URL != "" {
					c.parts = append(c.parts, Part{Kind: KImage, Image: parseImageURL(p.ImageURL.URL, p.ImageURL.Detail)})
				}
			case "file":
				if p.File != nil {
					if mp := parseMediaRef("document", "application/pdf", p.File.FileData, p.File.FileData, p.File.FileID, p.File.Filename, nil); mp != nil {
						c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
					}
				}
			case "input_audio":
				if p.InputAudio != nil && p.InputAudio.Data != "" {
					fmtName := strings.TrimSpace(p.InputAudio.Format)
					if fmtName == "" {
						fmtName = "wav"
					}
					c.parts = append(c.parts, Part{Kind: KMedia, Media: &MediaPart{MediaType: "audio", MimeType: "audio/" + fmtName, Data: p.InputAudio.Data}})
				}
			case "video_url":
				if p.VideoURL != nil && p.VideoURL.URL != "" {
					if mp := parseMediaRef("video", "video/mp4", p.VideoURL.URL, p.VideoURL.URL, "", "", p.VideoURL.FPS); mp != nil {
						c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
					}
				}
			}
		}
		c.text = sb.String()
	}
	return nil
}

type cwReasoningDetail struct {
	Text string `json:"text,omitempty"`
}

type cwParseMsg struct {
	Role             string              `json:"role"`
	Content          cwParsedContent     `json:"content,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	Reasoning        string              `json:"reasoning,omitempty"`
	ReasoningDetails []cwReasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []cwToolCall        `json:"tool_calls,omitempty"`
	ToolCallID       string              `json:"tool_call_id,omitempty"`
}

type cwParseTool struct {
	Type     string `json:"type"`
	Function *struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function,omitempty"`
	Raw json.RawMessage `json:"-"`
}

func (t *cwParseTool) UnmarshalJSON(data []byte) error {
	type alias cwParseTool
	return unmarshalKeepRaw(data, &t.Raw, (*alias)(t))
}

type cwParseReq struct {
	Model         string        `json:"model"`
	Messages      []cwParseMsg  `json:"messages"`
	Tools         []cwParseTool `json:"tools,omitempty"`
	ToolChoice    any           `json:"tool_choice,omitempty"`
	Stream        bool          `json:"stream,omitempty"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	MaxTokens           *int   `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int   `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string `json:"reasoning_effort,omitempty"`
	EnableThinking      *bool  `json:"enable_thinking,omitempty"`
	ThinkingBudget      int    `json:"thinking_budget,omitempty"`
	ReasoningSplit      *bool  `json:"reasoning_split,omitempty"`
	Thinking            *struct {
		Type string `json:"type"`
	} `json:"thinking,omitempty"`
	EnableSearch      *bool              `json:"enable_search,omitempty"`
	EnableEnhancement *bool              `json:"enable_enhancement,omitempty"`
	Stop              json.RawMessage    `json:"stop,omitempty"`
	ResponseFormat    json.RawMessage    `json:"response_format,omitempty"`
	ServiceTier       string             `json:"service_tier,omitempty"`
	PromptCacheKey    string             `json:"prompt_cache_key,omitempty"`
	Temperature       *float64           `json:"temperature,omitempty"`
	TopP              *float64           `json:"top_p,omitempty"`
	ParallelToolCalls *bool              `json:"parallel_tool_calls,omitempty"`
	Seed              *int               `json:"seed,omitempty"`
	PresencePenalty   *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty  *float64           `json:"frequency_penalty,omitempty"`
	Logprobs          *bool              `json:"logprobs,omitempty"`
	TopLogprobs       *int               `json:"top_logprobs,omitempty"`
	N                 *int               `json:"n,omitempty"`
	Modalities        []string           `json:"modalities,omitempty"`
	Audio             *AudioOutputConfig `json:"audio,omitempty"`
	Metadata          json.RawMessage    `json:"metadata,omitempty"`
	Prediction        json.RawMessage    `json:"prediction,omitempty"`
	WebSearchOptions  json.RawMessage    `json:"web_search_options,omitempty"`
	LogitBias         json.RawMessage    `json:"logit_bias,omitempty"`
	Store             *bool              `json:"store,omitempty"`
	User              string             `json:"user,omitempty"`
}

type cwDelta struct {
	Content          *string             `json:"content,omitempty"`
	ReasoningContent *string             `json:"reasoning_content,omitempty"`
	Reasoning        *string             `json:"reasoning,omitempty"`
	ReasoningDetails []cwReasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []cwToolCall        `json:"tool_calls,omitempty"`
}

type cwUsage struct {
	PromptTokens         *int `json:"prompt_tokens,omitempty"`
	CompletionTokens     *int `json:"completion_tokens,omitempty"`
	PromptCacheHitTokens int  `json:"prompt_cache_hit_tokens,omitempty"`
	CachedTokens         int  `json:"cached_tokens,omitempty"`
	PromptTokensDetails  *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	} `json:"completion_tokens_details,omitempty"`
}

type cwChoice struct {
	Index        int             `json:"index"`
	Delta        cwDelta         `json:"delta"`
	Message      *cwMsg          `json:"message,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}

type cwChunk struct {
	ID      string     `json:"id,omitempty"`
	Object  string     `json:"object,omitempty"`
	Model   string     `json:"model,omitempty"`
	Choices []cwChoice `json:"choices"`
	Usage   *cwUsage   `json:"usage,omitempty"`
}

func cwContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var sb strings.Builder
		for _, p := range parts {
			switch p.Type {
			case "text", "input_text", "output_text":
				sb.WriteString(p.Text)
			}
		}
		return sb.String()
	}
	return ""
}

func parseChatUsage(u *cwUsage) Usage {
	out := Usage{Protocol: PChat, Counted: true}
	if u.PromptTokens != nil {
		out.Prompt = *u.PromptTokens
	}
	if u.CompletionTokens != nil {
		out.Completion = *u.CompletionTokens
	}
	if u.PromptTokensDetails != nil {
		out.CachedRead = u.PromptTokensDetails.CachedTokens
	} else if u.PromptCacheHitTokens > 0 {
		out.CachedRead = u.PromptCacheHitTokens
	} else if u.CachedTokens > 0 {
		out.CachedRead = u.CachedTokens
	}
	if u.CompletionTokensDetails != nil {
		out.Reasoning = u.CompletionTokensDetails.ReasoningTokens
	}
	return out
}

func buildChatUsage(u Usage) *cwUsage {
	out := &cwUsage{
		PromptTokens:     &u.Prompt,
		CompletionTokens: &u.Completion,
	}
	if u.CachedRead > 0 {
		out.PromptTokensDetails = &struct {
			CachedTokens int `json:"cached_tokens,omitempty"`
		}{CachedTokens: u.CachedRead}
	}
	if u.Reasoning > 0 {
		out.CompletionTokensDetails = &struct {
			ReasoningTokens int `json:"reasoning_tokens,omitempty"`
		}{ReasoningTokens: u.Reasoning}
	}
	return out
}

func parseChat(body []byte) (*Request, error) {
	var r cwParseReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:             r.Model,
		Reasoning:         r.ReasoningEffort,
		ThinkingBudget:    r.ThinkingBudget,
		Stream:            r.Stream,
		ToolChoice:        r.ToolChoice,
		Stop:              r.Stop,
		ResponseFormat:    r.ResponseFormat,
		ServiceTier:       r.ServiceTier,
		CacheKey:          r.PromptCacheKey,
		Temperature:       r.Temperature,
		TopP:              r.TopP,
		ParallelToolCalls: r.ParallelToolCalls,
		Seed:              r.Seed,
		PresencePenalty:   r.PresencePenalty,
		FrequencyPenalty:  r.FrequencyPenalty,
		Logprobs:          r.Logprobs,
		TopLogprobs:       r.TopLogprobs,
		N:                 r.N,
		Modalities:        r.Modalities,
		AudioOutput:       r.Audio,
		Metadata:          r.Metadata,
		Prediction:        r.Prediction,
		WebSearchOptions:  r.WebSearchOptions,
		LogitBias:         r.LogitBias,
		Store:             r.Store,
		User:              r.User,
	}
	if r.Thinking != nil {
		switch r.Thinking.Type {
		case "enabled":
			tr := true
			req.ThinkingEnabled = &tr
		case "disabled":
			fa := false
			req.ThinkingEnabled = &fa
		}
	} else if r.EnableThinking != nil {
		req.ThinkingEnabled = r.EnableThinking
	} else if r.ReasoningSplit != nil {
		req.ThinkingEnabled = r.ReasoningSplit
	}
	if r.MaxCompletionTokens != nil {
		req.MaxTokens = *r.MaxCompletionTokens
	} else if r.MaxTokens != nil {
		req.MaxTokens = *r.MaxTokens
	}
	if len(r.Tools) > 0 {
		req.Tools = make([]Tool, 0, len(r.Tools))
		for _, t := range r.Tools {
			switch {
			case (t.Type == "" || t.Type == "function") && t.Function != nil:
				req.Tools = append(req.Tools, Tool{
					Type:        "function",
					Name:        t.Function.Name,
					Description: t.Function.Description,
					Schema:      t.Function.Parameters,
					Vendor:      PChat,
					Raw:         t.Raw,
				})
			case t.Type == "builtin_function" && t.Function != nil:
				req.Tools = append(req.Tools, Tool{
					Type:   normBuiltinToolType(t.Function.Name),
					Name:   t.Function.Name,
					Vendor: PChat,
					Raw:    t.Raw,
				})
			case t.Type != "" && t.Type != "function":
				req.Tools = append(req.Tools, Tool{
					Type:   normBuiltinToolType(t.Type),
					Vendor: PChat,
					Raw:    t.Raw,
				})
			}
		}
	}
	if (r.EnableSearch != nil && *r.EnableSearch) || (r.EnableEnhancement != nil && *r.EnableEnhancement) {
		req.Tools = append(req.Tools, Tool{Type: "web_search", Vendor: PChat})
	}
	req.Messages = make([]Message, 0, len(r.Messages))
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if m.Content.text != "" {
				req.System = append(req.System, Part{Kind: KText, Text: m.Content.text})
			}
		case "tool":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: m.ToolCallID, Content: m.Content.text}}}})
		case "assistant":
			msg := Message{Role: "assistant"}
			think := m.ReasoningContent
			if think == "" {
				think = m.Reasoning
			}
			if think == "" && len(m.ReasoningDetails) > 0 {
				var sb strings.Builder
				for _, rd := range m.ReasoningDetails {
					sb.WriteString(rd.Text)
				}
				think = sb.String()
			}
			if think != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: think})
			}
			if m.Content.isArr {
				msg.Parts = append(msg.Parts, m.Content.parts...)
			} else if m.Content.text != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: m.Content.text})
			}
			for _, tc := range m.ToolCalls {
				if tc.Function == nil {
					continue
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments}})
			}
			req.Messages = append(req.Messages, msg)
		default: // user
			var parts []Part
			if m.Content.isArr {
				parts = m.Content.parts
			} else if m.Content.text != "" {
				parts = []Part{{Kind: KText, Text: m.Content.text}}
			}
			req.Messages = append(req.Messages, Message{Role: "user", Parts: parts})
		}
	}
	return req, nil
}

func appendChatToolMsg(j *jb, p Part) {
	j.elemObj()
	j.kvAlways("role", "tool")
	j.kvAlways("content", p.Result.Content)
	j.kv("tool_call_id", p.Result.ID)
	j.b = append(j.b, '}')
}

func buildChat(r *Request) ([]byte, error) { return buildChatWithDialect(r, r.Dialect) }

func buildChatWithDialect(r *Request, dialect string) ([]byte, error) {
	profile := dialectProfileOf(ResolveDialect(dialect, "", r.Model))
	reasoning := resolveReasoning(r)
	if reasoning == "" && r.ThinkingEnabled != nil && *r.ThinkingEnabled {
		reasoning = "medium"
	}

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.kvAlways("model", r.Model)
	j.openArr("messages")

	if sys := chatJoinText(r.System); sys != "" {
		j.elemObj()
		j.kvAlways("role", "system")
		j.kvAlways("content", sys)
		j.b = append(j.b, '}')
	}

	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if sys := chatJoinText(m.Parts); sys != "" {
				j.elemObj()
				j.kvAlways("role", m.Role)
				j.kvAlways("content", sys)
				j.b = append(j.b, '}')
			}
		case "tool":
			for _, p := range m.Parts {
				appendChatToolMsg(&j, p)
			}
		default:
			var hasImage, hasMedia, hasCalls, hasResults bool
			textParts, thinkParts := 0, 0
			singleText, singleThink := "", ""
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					if p.Text != "" {
						textParts++
						singleText = p.Text
					}
				case KImage:
					if p.Image != nil && (p.Image.Data != "" || p.Image.URL != "") {
						hasImage = true
					}
				case KMedia:
					if p.Media != nil && (p.Media.Data != "" || p.Media.URL != "" || p.Media.FileID != "") {
						hasMedia = true
					}
				case KThinking:
					if p.Text != "" {
						thinkParts++
						singleThink = p.Text
					}
				case KToolCall:
					hasCalls = true
				case KToolResult:
					hasResults = true
				}
			}

			if textParts > 0 || hasImage || hasMedia || hasCalls || thinkParts > 0 {
				j.elemObj()
				j.kvAlways("role", m.Role)
				if hasImage || hasMedia {
					j.openArr("content")
					for _, p := range m.Parts {
						switch p.Kind {
						case KText:
							if p.Text != "" {
								j.elemObj()
								j.kvAlways("type", "text")
								j.kvAlways("text", p.Text)
								j.b = append(j.b, '}')
							}
						case KImage:
							if p.Image == nil {
								continue
							}
							if uri := p.Image.DataURI(); uri != "" {
								j.elemObj()
								j.kvAlways("type", "image_url")
								j.openObj("image_url")
								j.kvAlways("url", uri)
								j.kv("detail", p.Image.Detail)
								j.b = append(j.b, "}}"...)
							}
						case KMedia:
							if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
								continue
							}
							j.elem()
							j.b = appendOpenAIMediaPart(j.b, p.Media, false)
						}
					}
					j.b = append(j.b, ']')
				} else if textParts == 1 {
					j.kvAlways("content", singleText)
				} else if textParts > 1 {
					j.kvAlways("content", chatJoinText(m.Parts))
				}

				if thinkParts == 1 {
					j.kvAlways("reasoning_content", singleThink)
				} else if thinkParts > 1 {
					var sb strings.Builder
					for _, p := range m.Parts {
						if p.Kind == KThinking && p.Text != "" {
							sb.WriteString(p.Text)
						}
					}
					j.kvAlways("reasoning_content", sb.String())
				}

				if hasCalls {
					j.openArr("tool_calls")
					for _, p := range m.Parts {
						if p.Kind != KToolCall {
							continue
						}
						j.elemObj()
						j.kv("id", p.Call.ID)
						j.kvAlways("type", "function")
						j.openObj("function")
						j.kv("name", p.Call.Name)
						j.kv("arguments", p.Call.Arguments)
						j.b = append(j.b, "}}"...)
					}
					j.b = append(j.b, ']')
				}
				j.b = append(j.b, '}')
			}
			if hasResults {
				for _, p := range m.Parts {
					if p.Kind == KToolResult {
						appendChatToolMsg(&j, p)
					}
				}
			}
		}
	}
	j.b = append(j.b, ']')

	hasWebSearch := false
	if len(r.Tools) > 0 {
		toolsStart := len(j.b)
		j.openArr("tools")
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" {
				j.elemObj()
				emittedTools++
				j.kvAlways("type", "function")
				j.openObj("function")
				j.kvAlways("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("parameters", t.Schema)
				j.b = append(j.b, "}}"...)
				continue
			}
			if normBuiltinToolType(tt) == "web_search" {
				hasWebSearch = true
				switch profile.WebSearchMode {
				case "glm_web_search":
					j.elem()
					emittedTools++
					j.b = append(j.b, `{"type":"web_search","web_search":{"enable":true}}`...)
				case "kimi_web_search":
					j.elem()
					emittedTools++
					j.b = append(j.b, `{"type":"builtin_function","function":{"name":"$web_search"}}`...)
				case "tool_web_search":
					j.elem()
					emittedTools++
					if raw := bytes.TrimSpace(t.Raw); t.Vendor == PChat && len(raw) > 0 && json.Valid(raw) {
						j.b = append(j.b, raw...)
					} else {
						j.b = append(j.b, `{"type":"web_search"}`...)
					}
				}
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PChat && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedTools++
				j.b = append(j.b, raw...)
			}
		}
		if emittedTools == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
		}
	}
	if r.ToolChoice != nil {
		j.kvMarshal("tool_choice", convertToolChoice(r.ToolChoice, PChat))
	}
	if r.Stream {
		j.kvBool("stream", true)
		j.openObj("stream_options")
		j.kvBool("include_usage", true)
		j.b = append(j.b, '}')
	}
	if r.MaxTokens > 0 {
		k := "max_completion_tokens"
		if profile.UseMaxTokens {
			k = "max_tokens"
		}
		j.kvInt(k, r.MaxTokens)
	}
	wantDisabled := r.ThinkingEnabled != nil && !*r.ThinkingEnabled
	wantEnabled := (r.ThinkingEnabled != nil && *r.ThinkingEnabled) || reasoning != "" || r.ThinkingBudget > 0
	switch profile.ThinkingMode {
	case "thinking_obj":
		if wantDisabled {
			j.openObj("thinking")
			j.kvAlways("type", "disabled")
			j.b = append(j.b, '}')
		} else if wantEnabled {
			j.openObj("thinking")
			j.kvAlways("type", "enabled")
			j.b = append(j.b, '}')
		}
	case "enable_thinking":
		if wantDisabled {
			j.kvBool("enable_thinking", false)
		} else if wantEnabled {
			j.kvBool("enable_thinking", true)
			if r.ThinkingBudget > 0 {
				j.kvInt("thinking_budget", r.ThinkingBudget)
			}
		}
	case "reasoning_split":
		if wantDisabled || wantEnabled {
			j.kvBool("reasoning_split", wantEnabled && !wantDisabled)
		}
	default:
		if reasoning != "" && !wantDisabled {
			j.kv("reasoning_effort", reasoning)
		}
	}
	if hasWebSearch {
		switch profile.WebSearchMode {
		case "enable_search":
			j.kvBool("enable_search", true)
		case "enable_enhancement":
			j.kvBool("enable_enhancement", true)
		}
	}
	j.kvRaw("stop", r.Stop)
	j.kvRaw("response_format", buildChatResponseFormat(r))
	j.kv("service_tier", r.ServiceTier)
	j.kv("prompt_cache_key", r.CacheKey)
	tempPtr := r.Temperature
	if tempPtr != nil && profile.ClampTempMax > 0 {
		clamped := min(max(*tempPtr, profile.ClampTempMin), profile.ClampTempMax)
		tempPtr = &clamped
	}
	j.kvFloatPtr("temperature", tempPtr)
	j.kvFloatPtr("top_p", r.TopP)
	j.kvBoolPtr("parallel_tool_calls", r.ParallelToolCalls)
	j.kvIntPtr("seed", r.Seed)
	j.kvFloatPtr("presence_penalty", r.PresencePenalty)
	j.kvFloatPtr("frequency_penalty", r.FrequencyPenalty)
	j.kvBoolPtr("logprobs", r.Logprobs)
	j.kvIntPtr("top_logprobs", r.TopLogprobs)
	j.kvIntPtr("n", r.N)
	j.kvStrArr("modalities", r.Modalities)
	if r.AudioOutput != nil && (r.AudioOutput.Voice != "" || r.AudioOutput.Format != "") {
		j.openObj("audio")
		j.kv("voice", r.AudioOutput.Voice)
		j.kv("format", r.AudioOutput.Format)
		j.b = append(j.b, '}')
	}
	j.kvRaw("metadata", r.Metadata)
	j.kvRaw("prediction", r.Prediction)
	j.kvRaw("web_search_options", r.WebSearchOptions)
	j.kvRaw("logit_bias", r.LogitBias)
	j.kvBoolPtr("store", r.Store)
	j.kv("user", r.User)
	j.b = append(j.b, '}')
	return j.result()
}

func chatJoinText(parts []Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == KText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func parseChatUsageRaw(val []byte) Usage {
	out := Usage{Protocol: PChat, Counted: true}
	var cachedDetails, cacheHit, cachedTop int
	hasDetails := false
	_ = jsonForEachField(val, func(k, v []byte) bool {
		switch string(k) {
		case "prompt_tokens":
			out.Prompt, _ = jsonParseInt(v)
		case "completion_tokens":
			out.Completion, _ = jsonParseInt(v)
		case "prompt_cache_hit_tokens":
			cacheHit, _ = jsonParseInt(v)
		case "cached_tokens":
			cachedTop, _ = jsonParseInt(v)
		case "prompt_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "cached_tokens" {
					cachedDetails, _ = jsonParseInt(dv)
					hasDetails = true
				}
				return true
			})
		case "completion_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "reasoning_tokens" {
					out.Reasoning, _ = jsonParseInt(dv)
				}
				return true
			})
		}
		return true
	})
	if hasDetails {
		out.CachedRead = cachedDetails
	} else if cacheHit > 0 {
		out.CachedRead = cacheHit
	} else if cachedTop > 0 {
		out.CachedRead = cachedTop
	}
	return out
}

type chatStreamDecoder struct {
	ds []Delta
}

func newChatStreamDecoder() streamDecoder { return &chatStreamDecoder{} }

func (d *chatStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	if bytes.Equal(data, []byte("[DONE]")) {
		d.ds = append(d.ds[:0], Delta{Done: true})
		return d.ds, nil
	}
	var choicesVal, usageVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "choices":
			choicesVal = v
		case "usage":
			if !bytes.Equal(jsonTrimWS(v), []byte("null")) {
				usageVal = v
			}
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if len(usageVal) > 0 {
		u := parseChatUsageRaw(usageVal)
		d.ds = append(d.ds, Delta{Usage: &u})
	}
	if len(choicesVal) > 0 {
		_ = jsonForEachElem(choicesVal, func(chVal []byte) bool {
			var deltaVal, finishRaw []byte
			_ = jsonForEachField(chVal, func(ck, cv []byte) bool {
				switch string(ck) {
				case "delta":
					deltaVal = cv
				case "finish_reason":
					finishRaw, _ = jsonRawString(cv)
				}
				return true
			})
			if len(deltaVal) > 0 {
				var content, reasonContent, reasoning string
				var detailsVal, toolsVal []byte
				_ = jsonForEachField(deltaVal, func(dk, dv []byte) bool {
					switch string(dk) {
					case "content":
						content, _ = jsonDecodeString(dv)
					case "reasoning_content":
						reasonContent, _ = jsonDecodeString(dv)
					case "reasoning":
						reasoning, _ = jsonDecodeString(dv)
					case "reasoning_details":
						detailsVal = dv
					case "tool_calls":
						toolsVal = dv
					}
					return true
				})
				if content != "" {
					d.ds = append(d.ds, Delta{Kind: KText, Text: content})
				}
				if reasonContent != "" {
					d.ds = append(d.ds, Delta{Kind: KThinking, Text: reasonContent})
				} else if reasoning != "" {
					d.ds = append(d.ds, Delta{Kind: KThinking, Text: reasoning})
				} else if len(detailsVal) > 0 {
					_ = jsonForEachElem(detailsVal, func(rv []byte) bool {
						if txt := jsonGetStr(rv, "text"); txt != "" {
							d.ds = append(d.ds, Delta{Kind: KThinking, Text: txt})
						}
						return true
					})
				}
				if len(toolsVal) > 0 {
					_ = jsonForEachElem(toolsVal, func(tv []byte) bool {
						delta := Delta{Kind: KToolCall}
						_ = jsonForEachField(tv, func(tk, tvv []byte) bool {
							switch string(tk) {
							case "index":
								delta.ToolIndex, _ = jsonParseInt(tvv)
							case "id":
								delta.ToolID, _ = jsonDecodeString(tvv)
							case "function":
								_ = jsonForEachField(tvv, func(fk, fv []byte) bool {
									switch string(fk) {
									case "name":
										delta.ToolName, _ = jsonDecodeString(fv)
									case "arguments":
										delta.ArgsDelta, _ = jsonDecodeString(fv)
									}
									return true
								})
							}
							return true
						})
						d.ds = append(d.ds, delta)
						return true
					})
				}
			}
			if len(finishRaw) > 0 {
				d.ds = append(d.ds, Delta{Finish: normFinishBytes(finishRaw)})
			}
			return true
		})
	}
	return d.ds, nil
}

func (d *chatStreamDecoder) Flush() []Delta { return nil }

type chatStreamEncoder struct {
	buf        bytes.Buffer
	emittedAny bool
	sentDone   bool
}

func newChatStreamEncoder() streamEncoder { return &chatStreamEncoder{} }

func (e *chatStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	var numBuf [32]byte

	switch {
	case d.Done:
		if !e.sentDone {
			e.sentDone = true
			e.buf.WriteString("data: [DONE]\n\n")
		}
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		e.emittedAny = true
		e.buf.WriteString(`data: {"error":{"message":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString(`,"type":"server_error"}}` + "\n\n")
	case d.Usage != nil:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Prompt), 10))
		e.buf.WriteString(`,"completion_tokens":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Completion), 10))
		if d.Usage.CachedRead > 0 {
			e.buf.WriteString(`,"prompt_tokens_details":{"cached_tokens":`)
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.CachedRead), 10))
			e.buf.WriteByte('}')
		}
		if d.Usage.Reasoning > 0 {
			e.buf.WriteString(`,"completion_tokens_details":{"reasoning_tokens":`)
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Reasoning), 10))
			e.buf.WriteByte('}')
		}
		e.buf.WriteString("}}\n\n")
	case d.Finish != "":
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":`)
		writeJSONString(&e.buf, chatFinishOf(d.Finish))
		e.buf.WriteString("}]}\n\n")
	case d.Kind == KToolCall:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.ToolIndex), 10))
		if d.ToolID != "" {
			e.buf.WriteString(`,"id":`)
			writeJSONString(&e.buf, d.ToolID)
		}
		e.buf.WriteString(`,"type":"function","function":{`)
		wroteFn := false
		if d.ToolName != "" {
			e.buf.WriteString(`"name":`)
			writeJSONString(&e.buf, d.ToolName)
			wroteFn = true
		}
		if d.ArgsDelta != "" {
			if wroteFn {
				e.buf.WriteByte(',')
			}
			e.buf.WriteString(`"arguments":`)
			writeJSONString(&e.buf, d.ArgsDelta)
		}
		e.buf.WriteString("}}]}}]}\n\n")
	case d.Kind == KThinking:
		if d.Text == "" && d.SignatureDelta != "" {
			return nil, nil
		}
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}}]}\n\n")
	default:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}}]}\n\n")
	}
	return e.buf.Bytes(), nil
}

func (e *chatStreamEncoder) Flush() ([]byte, error) {
	if e.emittedAny && !e.sentDone {
		e.sentDone = true
		return []byte("data: [DONE]\n\n"), nil
	}
	return nil, nil
}
