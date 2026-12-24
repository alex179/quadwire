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
	Role             string          `json:"role"`
	Content          json.RawMessage `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []cwToolCall    `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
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
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls,omitempty"`
	Seed                *int            `json:"seed,omitempty"`
	PresencePenalty     *float64        `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64        `json:"frequency_penalty,omitempty"`
	User                string          `json:"user,omitempty"`
}

// Single-pass parse structs used by parseChat to avoid intermediate json.RawMessage copies.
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
		var cparts []cwContentPart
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
			}
		}
		c.text = sb.String()
	}
	return nil
}

type cwParseMsg struct {
	Role             string          `json:"role"`
	Content          cwParsedContent `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []cwToolCall    `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
}

type cwParseReq struct {
	Model         string       `json:"model"`
	Messages      []cwParseMsg `json:"messages"`
	Tools         []cwTool     `json:"tools,omitempty"`
	ToolChoice    any          `json:"tool_choice,omitempty"`
	Stream        bool         `json:"stream,omitempty"`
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
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls,omitempty"`
	Seed                *int            `json:"seed,omitempty"`
	PresencePenalty     *float64        `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float64        `json:"frequency_penalty,omitempty"`
	User                string          `json:"user,omitempty"`
}

type cwDelta struct {
	Content          *string      `json:"content,omitempty"`
	ReasoningContent *string      `json:"reasoning_content,omitempty"`
	ToolCalls        []cwToolCall `json:"tool_calls,omitempty"`
}

type cwUsage struct {
	PromptTokens        *int `json:"prompt_tokens,omitempty"`
	CompletionTokens    *int `json:"completion_tokens,omitempty"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	} `json:"completion_tokens_details,omitempty"`
}

type cwChoice struct {
	Index        int     `json:"index"`
	Delta        cwDelta `json:"delta"`
	Message      *cwMsg  `json:"message,omitempty"`
	FinishReason string  `json:"finish_reason,omitempty"`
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
		User:              r.User,
	}
	if r.MaxCompletionTokens != nil {
		req.MaxTokens = *r.MaxCompletionTokens
	} else if r.MaxTokens != nil {
		req.MaxTokens = *r.MaxTokens
	}
	if len(r.Tools) > 0 {
		req.Tools = make([]Tool, 0, len(r.Tools))
		for _, t := range r.Tools {
			req.Tools = append(req.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: t.Function.Parameters})
		}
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
			if m.ReasoningContent != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: m.ReasoningContent})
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
	reasoning := r.Reasoning
	if reasoning == "" && r.ThinkingLevel != "" {
		reasoning = normThinkingLevel(r.ThinkingLevel)
	}
	if reasoning == "" && r.ThinkingBudget > 0 {
		reasoning = budgetToEffort(r.ThinkingBudget)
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
			var hasImage, hasCalls, hasResults bool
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

			if textParts > 0 || hasImage || hasCalls || thinkParts > 0 {
				if !msgFirst {
					buf = append(buf, ',')
				} else {
					msgFirst = false
				}
				buf = append(buf, `{"role":`...)
				buf = appendJSONString(buf, m.Role)

				if hasImage {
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

	if len(r.Tools) > 0 {
		buf = appendJSONFieldKey(buf, "tools", &first)
		buf = append(buf, '[')
		for i, t := range r.Tools {
			if i > 0 {
				buf = append(buf, ',')
			}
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
		}
		buf = append(buf, ']')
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
		buf = appendJSONIntValField(buf, "max_completion_tokens", r.MaxTokens, &first)
	}
	if reasoning != "" {
		buf = appendJSONStringField(buf, "reasoning_effort", reasoning, &first)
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
	buf, err = appendJSONFloatField(buf, "temperature", r.Temperature, &first)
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
