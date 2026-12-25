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

type cwTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

type cwReq struct {
	Model         string   `json:"model"`
	Messages      []cwMsg  `json:"messages"`
	Tools         []cwTool `json:"tools,omitempty"`
	ToolChoice    any      `json:"tool_choice,omitempty"`
	Stream        bool     `json:"stream,omitempty"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	MaxTokens           *int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int            `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	Stop                json.RawMessage `json:"stop,omitempty"`
	ResponseFormat      json.RawMessage `json:"response_format,omitempty"`
	ServiceTier         string          `json:"service_tier,omitempty"`
	PromptCacheKey      string          `json:"prompt_cache_key,omitempty"`
	Temperature         *float64           `json:"temperature,omitempty"`
	TopP                *float64           `json:"top_p,omitempty"`
	ParallelToolCalls   *bool              `json:"parallel_tool_calls,omitempty"`
	Seed                *int               `json:"seed,omitempty"`
	PresencePenalty     *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64           `json:"frequency_penalty,omitempty"`
	Logprobs            *bool              `json:"logprobs,omitempty"`
	TopLogprobs         *int               `json:"top_logprobs,omitempty"`
	N                   *int               `json:"n,omitempty"`
	Modalities          []string           `json:"modalities,omitempty"`
	Audio               *AudioOutputConfig `json:"audio,omitempty"`
	Metadata            json.RawMessage    `json:"metadata,omitempty"`
	Prediction          json.RawMessage    `json:"prediction,omitempty"`
	WebSearchOptions    json.RawMessage    `json:"web_search_options,omitempty"`
	LogitBias           json.RawMessage    `json:"logit_bias,omitempty"`
	Store               *bool              `json:"store,omitempty"`
	User                string             `json:"user,omitempty"`
}

// Single-pass parse structs used by parseChat to avoid intermediate json.RawMessage copies.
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
					mp := &MediaPart{MediaType: "document", MimeType: "application/pdf", FileID: p.File.FileID, Filename: p.File.Filename}
					if mime, b64, ok := parseDataURI(p.File.FileData); ok {
						if mime != "" {
							mp.MimeType = mime
						}
						mp.Data = b64
					} else if p.File.FileData != "" {
						mp.URL = p.File.FileData
					}
					if mp.Data != "" || mp.URL != "" || mp.FileID != "" {
						c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
					}
				}
			case "input_audio":
				if p.InputAudio != nil && p.InputAudio.Data != "" {
					fmtName := strings.TrimSpace(p.InputAudio.Format)
					if fmtName == "" {
						fmtName = "wav"
					}
					c.parts = append(c.parts, Part{
						Kind:  KMedia,
						Media: &MediaPart{MediaType: "audio", MimeType: "audio/" + fmtName, Data: p.InputAudio.Data},
					})
				}
			case "video_url":
				if p.VideoURL != nil && p.VideoURL.URL != "" {
					mp := &MediaPart{MediaType: "video", MimeType: "video/mp4", FPS: p.VideoURL.FPS}
					if mime, b64, ok := parseDataURI(p.VideoURL.URL); ok {
						if mime != "" {
							mp.MimeType = mime
						}
						mp.Data = b64
					} else {
						mp.URL = p.VideoURL.URL
					}
					c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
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
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*t = cwParseTool(a)
	t.Raw = append([]byte(nil), data...)
	return nil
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
	MaxTokens           *int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int            `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	EnableThinking      *bool           `json:"enable_thinking,omitempty"`
	ThinkingBudget      int             `json:"thinking_budget,omitempty"`
	ReasoningSplit      *bool           `json:"reasoning_split,omitempty"`
	Thinking            *struct {
		Type string `json:"type"`
	} `json:"thinking,omitempty"`
	EnableSearch        *bool           `json:"enable_search,omitempty"`
	EnableEnhancement   *bool           `json:"enable_enhancement,omitempty"`
	Stop                json.RawMessage `json:"stop,omitempty"`
	ResponseFormat      json.RawMessage `json:"response_format,omitempty"`
	ServiceTier         string          `json:"service_tier,omitempty"`
	PromptCacheKey      string          `json:"prompt_cache_key,omitempty"`
	Temperature         *float64           `json:"temperature,omitempty"`
	TopP                *float64           `json:"top_p,omitempty"`
	ParallelToolCalls   *bool              `json:"parallel_tool_calls,omitempty"`
	Seed                *int               `json:"seed,omitempty"`
	PresencePenalty     *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64           `json:"frequency_penalty,omitempty"`
	Logprobs            *bool              `json:"logprobs,omitempty"`
	TopLogprobs         *int               `json:"top_logprobs,omitempty"`
	N                   *int               `json:"n,omitempty"`
	Modalities          []string           `json:"modalities,omitempty"`
	Audio               *AudioOutputConfig `json:"audio,omitempty"`
	Metadata            json.RawMessage    `json:"metadata,omitempty"`
	Prediction          json.RawMessage    `json:"prediction,omitempty"`
	WebSearchOptions    json.RawMessage    `json:"web_search_options,omitempty"`
	LogitBias           json.RawMessage    `json:"logit_bias,omitempty"`
	Store               *bool              `json:"store,omitempty"`
	User                string             `json:"user,omitempty"`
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

func cwParseContentParts(raw json.RawMessage) []Part {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return nil
		}
		return []Part{{Kind: KText, Text: s}}
	}
	var cparts []cwContentPart
	if json.Unmarshal(raw, &cparts) == nil {
		var out []Part
		for _, p := range cparts {
			switch p.Type {
			case "text", "input_text", "output_text":
				if p.Text != "" {
					out = append(out, Part{Kind: KText, Text: p.Text})
				}
			case "image_url":
				if p.ImageURL != nil && p.ImageURL.URL != "" {
					out = append(out, Part{Kind: KImage, Image: parseImageURL(p.ImageURL.URL, p.ImageURL.Detail)})
				}
			}
		}
		return out
	}
	return nil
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

func appendChatToolMsg(buf []byte, p Part, msgFirst *bool) []byte {
	if !*msgFirst {
		buf = append(buf, ',')
	} else {
		*msgFirst = false
	}
	buf = append(buf, `{"role":"tool","content":`...)
	buf = appendJSONString(buf, p.Result.Content)
	if p.Result.ID != "" {
		buf = append(buf, `,"tool_call_id":`...)
		buf = appendJSONString(buf, p.Result.ID)
	}
	return append(buf, '}')
}

func buildChat(r *Request) ([]byte, error) {
	return buildChatWithDialect(r, r.Dialect)
}

func buildChatWithDialect(r *Request, dialect string) ([]byte, error) {
	resolvedDialect := ResolveDialect(dialect, "", r.Model)
	profile := dialectProfileOf(resolvedDialect)
	reasoning := r.Reasoning
	if reasoning == "" && r.ThinkingLevel != "" {
		reasoning = normThinkingLevel(r.ThinkingLevel)
	}
	if reasoning == "" && r.ThinkingBudget > 0 {
		reasoning = budgetToEffort(r.ThinkingBudget)
	}
	if reasoning == "" && r.ThinkingEnabled != nil && *r.ThinkingEnabled {
		reasoning = "medium"
	}

	buf := make([]byte, 0, estimateBuildBytes(r))
	buf = append(buf, '{')
	first := true
	buf = appendJSONStringField(buf, "model", r.Model, &first)
	buf = appendJSONFieldKey(buf, "messages", &first)
	buf = append(buf, '[')
	msgFirst := true

	if sys := chatJoinText(r.System); sys != "" {
		msgFirst = false
		buf = append(buf, `{"role":"system","content":`...)
		buf = appendJSONString(buf, sys)
		buf = append(buf, '}')
	}

	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if sys := chatJoinText(m.Parts); sys != "" {
				if !msgFirst {
					buf = append(buf, ',')
				} else {
					msgFirst = false
				}
				buf = append(buf, `{"role":`...)
				buf = appendJSONString(buf, m.Role)
				buf = append(buf, `,"content":`...)
				buf = appendJSONString(buf, sys)
				buf = append(buf, '}')
			}
		case "tool":
			for _, p := range m.Parts {
				buf = appendChatToolMsg(buf, p, &msgFirst)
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
				if !msgFirst {
					buf = append(buf, ',')
				} else {
					msgFirst = false
				}
				buf = append(buf, `{"role":`...)
				buf = appendJSONString(buf, m.Role)

				if hasImage || hasMedia {
					buf = append(buf, `,"content":[`...)
					partFirst := true
					for _, p := range m.Parts {
						switch p.Kind {
						case KText:
							if p.Text != "" {
								if !partFirst {
									buf = append(buf, ',')
								} else {
									partFirst = false
								}
								buf = append(buf, `{"type":"text","text":`...)
								buf = appendJSONString(buf, p.Text)
								buf = append(buf, '}')
							}
						case KImage:
							if p.Image == nil {
								continue
							}
							if uri := p.Image.DataURI(); uri != "" {
								if !partFirst {
									buf = append(buf, ',')
								} else {
									partFirst = false
								}
								buf = append(buf, `{"type":"image_url","image_url":{"url":`...)
								buf = appendJSONString(buf, uri)
								if p.Image.Detail != "" {
									buf = append(buf, `,"detail":`...)
									buf = appendJSONString(buf, p.Image.Detail)
								}
								buf = append(buf, "}}"...)
							}
						case KMedia:
							if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
								continue
							}
							if !partFirst {
								buf = append(buf, ',')
							} else {
								partFirst = false
							}
							switch p.Media.MediaType {
							case "audio":
								fmtName := strings.TrimPrefix(strings.ToLower(p.Media.MimeType), "audio/")
								if fmtName == "" || fmtName == strings.ToLower(p.Media.MimeType) {
									fmtName = "wav"
								}
								buf = append(buf, `{"type":"input_audio","input_audio":{"data":`...)
								buf = appendJSONString(buf, p.Media.Data)
								buf = append(buf, `,"format":`...)
								buf = appendJSONString(buf, fmtName)
								buf = append(buf, "}}"...)
							case "video":
								vuri := appendMediaDataURI(p.Media, "video/mp4")
								buf = append(buf, `{"type":"video_url","video_url":{"url":`...)
								buf = appendJSONString(buf, vuri)
								if p.Media.FPS != nil && *p.Media.FPS > 0 {
									buf = append(buf, `,"fps":`...)
									buf = strconv.AppendInt(buf, int64(*p.Media.FPS), 10)
								}
								buf = append(buf, "}}"...)
							default: // document
								buf = append(buf, `{"type":"file","file":{`...)
								fFirst := true
								if fd := appendMediaDataURI(p.Media, "application/pdf"); fd != "" {
									buf = appendJSONStringField(buf, "file_data", fd, &fFirst)
								}
								if p.Media.FileID != "" {
									buf = appendJSONStringField(buf, "file_id", p.Media.FileID, &fFirst)
								}
								if p.Media.Filename != "" {
									buf = appendJSONStringField(buf, "filename", p.Media.Filename, &fFirst)
								}
								buf = append(buf, "}}"...)
							}
						}
					}
					buf = append(buf, ']')
				} else if textParts == 1 {
					buf = append(buf, `,"content":`...)
					buf = appendJSONString(buf, singleText)
				} else if textParts > 1 {
					var sb strings.Builder
					for _, p := range m.Parts {
						if p.Kind == KText && p.Text != "" {
							sb.WriteString(p.Text)
						}
					}
					buf = append(buf, `,"content":`...)
					buf = appendJSONString(buf, sb.String())
				}

				if thinkParts == 1 {
					buf = append(buf, `,"reasoning_content":`...)
					buf = appendJSONString(buf, singleThink)
				} else if thinkParts > 1 {
					var sb strings.Builder
					for _, p := range m.Parts {
						if p.Kind == KThinking && p.Text != "" {
							sb.WriteString(p.Text)
						}
					}
					buf = append(buf, `,"reasoning_content":`...)
					buf = appendJSONString(buf, sb.String())
				}

				if hasCalls {
					buf = append(buf, `,"tool_calls":[`...)
					callFirst := true
					for _, p := range m.Parts {
						if p.Kind != KToolCall {
							continue
						}
						if !callFirst {
							buf = append(buf, ',')
						} else {
							callFirst = false
						}
						buf = append(buf, '{')
						cFirst := true
						if p.Call.ID != "" {
							buf = appendJSONStringField(buf, "id", p.Call.ID, &cFirst)
						}
						buf = appendJSONStringField(buf, "type", "function", &cFirst)
						buf = appendJSONFieldKey(buf, "function", &cFirst)
						buf = append(buf, '{')
						fFirst := true
						if p.Call.Name != "" {
							buf = appendJSONStringField(buf, "name", p.Call.Name, &fFirst)
						}
						if p.Call.Arguments != "" {
							buf = appendJSONStringField(buf, "arguments", p.Call.Arguments, &fFirst)
						}
						buf = append(buf, "}}"...)
					}
					buf = append(buf, ']')
				}
				buf = append(buf, '}')
			}

			if hasResults {
				for _, p := range m.Parts {
					if p.Kind == KToolResult {
						buf = appendChatToolMsg(buf, p, &msgFirst)
					}
				}
			}
		}
	}
	buf = append(buf, ']')

	hasWebSearch := false
	if len(r.Tools) > 0 {
		toolsStart := len(buf)
		buf = appendJSONFieldKey(buf, "tools", &first)
		buf = append(buf, '[')
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"type":"function","function":{"name":`...)
				buf = appendJSONString(buf, t.Name)
				if t.Description != "" {
					buf = append(buf, `,"description":`...)
					buf = appendJSONString(buf, t.Description)
				}
				if sc := bytes.TrimSpace(t.Schema); len(sc) > 0 && json.Valid(sc) {
					buf = append(buf, `,"parameters":`...)
					buf = append(buf, sc...)
				}
				buf = append(buf, "}}"...)
				continue
			}
			nt := normBuiltinToolType(tt)
			if nt == "web_search" {
				hasWebSearch = true
				switch profile.WebSearchMode {
				case "glm_web_search":
					if emittedTools > 0 {
						buf = append(buf, ',')
					}
					emittedTools++
					buf = append(buf, `{"type":"web_search","web_search":{"enable":true}}`...)
				case "kimi_web_search":
					if emittedTools > 0 {
						buf = append(buf, ',')
					}
					emittedTools++
					buf = append(buf, `{"type":"builtin_function","function":{"name":"$web_search"}}`...)
				case "tool_web_search":
					if emittedTools > 0 {
						buf = append(buf, ',')
					}
					emittedTools++
					if t.Vendor == PChat && len(t.Raw) > 0 && json.Valid(bytes.TrimSpace(t.Raw)) {
						buf = append(buf, bytes.TrimSpace(t.Raw)...)
					} else {
						buf = append(buf, `{"type":"web_search"}`...)
					}
				}
				continue
			}
			if t.Vendor == PChat && len(t.Raw) > 0 && json.Valid(bytes.TrimSpace(t.Raw)) {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, bytes.TrimSpace(t.Raw)...)
			}
		}
		if emittedTools == 0 {
			buf = buf[:toolsStart]
			if len(buf) == 1 {
				first = true
			}
		} else {
			buf = append(buf, ']')
		}
	}
	if r.ToolChoice != nil {
		var err error
		buf, err = appendJSONMarshalField(buf, "tool_choice", convertToolChoice(r.ToolChoice, PChat), &first)
		if err != nil {
			return nil, err
		}
	}
	if r.Stream {
		buf = appendJSONBoolValField(buf, "stream", true, &first)
		buf = appendJSONFieldKey(buf, "stream_options", &first)
		buf = append(buf, `{"include_usage":true}`...)
	}
	if r.MaxTokens > 0 {
		if profile.UseMaxTokens {
			buf = appendJSONIntValField(buf, "max_tokens", r.MaxTokens, &first)
		} else {
			buf = appendJSONIntValField(buf, "max_completion_tokens", r.MaxTokens, &first)
		}
	}
	wantDisabled := r.ThinkingEnabled != nil && !*r.ThinkingEnabled
	wantEnabled := (r.ThinkingEnabled != nil && *r.ThinkingEnabled) || reasoning != "" || r.ThinkingBudget > 0
	switch profile.ThinkingMode {
	case "thinking_obj":
		if wantDisabled {
			buf = appendJSONFieldKey(buf, "thinking", &first)
			buf = append(buf, `{"type":"disabled"}`...)
		} else if wantEnabled {
			buf = appendJSONFieldKey(buf, "thinking", &first)
			buf = append(buf, `{"type":"enabled"}`...)
		}
	case "enable_thinking":
		if wantDisabled {
			buf = appendJSONBoolValField(buf, "enable_thinking", false, &first)
		} else if wantEnabled {
			buf = appendJSONBoolValField(buf, "enable_thinking", true, &first)
			if r.ThinkingBudget > 0 {
				buf = appendJSONIntValField(buf, "thinking_budget", r.ThinkingBudget, &first)
			}
		}
	case "reasoning_split":
		if wantDisabled {
			buf = appendJSONBoolValField(buf, "reasoning_split", false, &first)
		} else if wantEnabled {
			buf = appendJSONBoolValField(buf, "reasoning_split", true, &first)
		}
	default: // effort
		if reasoning != "" && !wantDisabled {
			buf = appendJSONStringField(buf, "reasoning_effort", reasoning, &first)
		}
	}
	if hasWebSearch {
		switch profile.WebSearchMode {
		case "enable_search":
			buf = appendJSONBoolValField(buf, "enable_search", true, &first)
		case "enable_enhancement":
			buf = appendJSONBoolValField(buf, "enable_enhancement", true, &first)
		}
	}
	buf = appendJSONRawField(buf, "stop", r.Stop, &first)
	if rf := buildChatResponseFormat(r); len(rf) > 0 {
		buf = appendJSONRawField(buf, "response_format", rf, &first)
	}
	if r.ServiceTier != "" {
		buf = appendJSONStringField(buf, "service_tier", r.ServiceTier, &first)
	}
	if r.CacheKey != "" {
		buf = appendJSONStringField(buf, "prompt_cache_key", r.CacheKey, &first)
	}
	var err error
	tempPtr := r.Temperature
	if tempPtr != nil && profile.ClampTempMax > 0 {
		clamped := *tempPtr
		if clamped < profile.ClampTempMin {
			clamped = profile.ClampTempMin
		}
		if clamped > profile.ClampTempMax {
			clamped = profile.ClampTempMax
		}
		tempPtr = &clamped
	}
	buf, err = appendJSONFloatField(buf, "temperature", tempPtr, &first)
	if err != nil {
		return nil, err
	}
	buf, err = appendJSONFloatField(buf, "top_p", r.TopP, &first)
	if err != nil {
		return nil, err
	}
	buf = appendJSONBoolField(buf, "parallel_tool_calls", r.ParallelToolCalls, &first)
	buf = appendJSONIntField(buf, "seed", r.Seed, &first)
	buf, err = appendJSONFloatField(buf, "presence_penalty", r.PresencePenalty, &first)
	if err != nil {
		return nil, err
	}
	buf, err = appendJSONFloatField(buf, "frequency_penalty", r.FrequencyPenalty, &first)
	if err != nil {
		return nil, err
	}
	buf = appendJSONBoolField(buf, "logprobs", r.Logprobs, &first)
	buf = appendJSONIntField(buf, "top_logprobs", r.TopLogprobs, &first)
	buf = appendJSONIntField(buf, "n", r.N, &first)
	if len(r.Modalities) > 0 {
		buf = appendJSONFieldKey(buf, "modalities", &first)
		buf = append(buf, '[')
		for i, mod := range r.Modalities {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = appendJSONString(buf, mod)
		}
		buf = append(buf, ']')
	}
	if r.AudioOutput != nil && (r.AudioOutput.Voice != "" || r.AudioOutput.Format != "") {
		buf = appendJSONFieldKey(buf, "audio", &first)
		buf = append(buf, '{')
		af := true
		if r.AudioOutput.Voice != "" {
			buf = appendJSONStringField(buf, "voice", r.AudioOutput.Voice, &af)
		}
		if r.AudioOutput.Format != "" {
			buf = appendJSONStringField(buf, "format", r.AudioOutput.Format, &af)
		}
		buf = append(buf, '}')
	}
	buf = appendJSONRawField(buf, "metadata", r.Metadata, &first)
	buf = appendJSONRawField(buf, "prediction", r.Prediction, &first)
	buf = appendJSONRawField(buf, "web_search_options", r.WebSearchOptions, &first)
	buf = appendJSONRawField(buf, "logit_bias", r.LogitBias, &first)
	buf = appendJSONBoolField(buf, "store", r.Store, &first)
	if r.User != "" {
		buf = appendJSONStringField(buf, "user", r.User, &first)
	}
	buf = append(buf, '}')
	return buf, nil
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

type chatStreamDecoder struct {
	ds    []Delta
	chunk cwChunk
}

func newChatStreamDecoder() streamDecoder { return &chatStreamDecoder{} }

func (d *chatStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	if bytes.Equal(data, []byte("[DONE]")) {
		d.ds = append(d.ds[:0], Delta{Done: true})
		return d.ds, nil
	}
	clear(d.chunk.Choices[:cap(d.chunk.Choices)])
	d.chunk = cwChunk{Choices: d.chunk.Choices[:0]}
	if json.Unmarshal(data, &d.chunk) != nil {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if d.chunk.Usage != nil {
		u := parseChatUsage(d.chunk.Usage)
		d.ds = append(d.ds, Delta{Usage: &u})
	}
	for _, ch := range d.chunk.Choices {
		if ch.Delta.Content != nil && *ch.Delta.Content != "" {
			d.ds = append(d.ds, Delta{Kind: KText, Text: *ch.Delta.Content})
		}
		if ch.Delta.ReasoningContent != nil && *ch.Delta.ReasoningContent != "" {
			d.ds = append(d.ds, Delta{Kind: KThinking, Text: *ch.Delta.ReasoningContent})
		} else if ch.Delta.Reasoning != nil && *ch.Delta.Reasoning != "" {
			d.ds = append(d.ds, Delta{Kind: KThinking, Text: *ch.Delta.Reasoning})
		} else if len(ch.Delta.ReasoningDetails) > 0 {
			for _, rd := range ch.Delta.ReasoningDetails {
				if rd.Text != "" {
					d.ds = append(d.ds, Delta{Kind: KThinking, Text: rd.Text})
				}
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			delta := Delta{Kind: KToolCall}
			if tc.Index != nil {
				delta.ToolIndex = *tc.Index
			}
			if tc.ID != "" {
				delta.ToolID = tc.ID
			}
			if tc.Function != nil {
				delta.ToolName = tc.Function.Name
				delta.ArgsDelta = tc.Function.Arguments
			}
			d.ds = append(d.ds, delta)
		}
		if ch.FinishReason != "" {
			d.ds = append(d.ds, Delta{Finish: normFinish(ch.FinishReason)})
		}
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
