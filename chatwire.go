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

// Single-pass output structs used by buildChat to avoid double JSON encoding.
type cwOutMsg struct {
	Role             string       `json:"role"`
	Content          any          `json:"content,omitempty"`
	ReasoningContent string       `json:"reasoning_content,omitempty"`
	ToolCalls        []cwToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
}

type cwOutReq struct {
	Model         string     `json:"model"`
	Messages      []cwOutMsg `json:"messages"`
	Tools         []cwTool   `json:"tools,omitempty"`
	ToolChoice    any        `json:"tool_choice,omitempty"`
	Stream        bool       `json:"stream,omitempty"`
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
	var r cwReq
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
			if t := cwContentText(m.Content); t != "" {
				req.System = append(req.System, Part{Kind: KText, Text: t})
			}
		case "tool":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: m.ToolCallID, Content: cwContentText(m.Content)}}}})
		case "assistant":
			msg := Message{Role: "assistant"}
			if m.ReasoningContent != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: m.ReasoningContent})
			}
			msg.Parts = append(msg.Parts, cwParseContentParts(m.Content)...)
			for _, tc := range m.ToolCalls {
				if tc.Function == nil {
					continue
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments}})
			}
			req.Messages = append(req.Messages, msg)
		default: // user
			msg := Message{Role: "user", Parts: cwParseContentParts(m.Content)}
			req.Messages = append(req.Messages, msg)
		}
	}
	return req, nil
}

func buildChat(r *Request) ([]byte, error) {
	reasoning := r.Reasoning
	if reasoning == "" && r.ThinkingLevel != "" {
		reasoning = normThinkingLevel(r.ThinkingLevel)
	}
	if reasoning == "" && r.ThinkingBudget > 0 {
		reasoning = budgetToEffort(r.ThinkingBudget)
	}
	out := cwOutReq{
		Model:             r.Model,
		Stream:            r.Stream,
		ReasoningEffort:   reasoning,
		Stop:              r.Stop,
		ResponseFormat:    buildChatResponseFormat(r),
		ServiceTier:       r.ServiceTier,
		PromptCacheKey:    r.CacheKey,
		Temperature:       r.Temperature,
		TopP:              r.TopP,
		ParallelToolCalls: r.ParallelToolCalls,
		Seed:              r.Seed,
		PresencePenalty:   r.PresencePenalty,
		FrequencyPenalty:  r.FrequencyPenalty,
		User:              r.User,
		Messages:          make([]cwOutMsg, 0, len(r.Messages)+1),
	}
	if r.MaxTokens > 0 {
		maxT := r.MaxTokens
		out.MaxCompletionTokens = &maxT
	}
	if r.Stream {
		out.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true}
	}
	if r.ToolChoice != nil {
		out.ToolChoice = convertToolChoice(r.ToolChoice, PChat)
	}
	if len(r.Tools) > 0 {
		out.Tools = make([]cwTool, 0, len(r.Tools))
		for _, t := range r.Tools {
			var ct cwTool
			ct.Type = "function"
			ct.Function.Name, ct.Function.Description, ct.Function.Parameters = t.Name, t.Description, t.Schema
			out.Tools = append(out.Tools, ct)
		}
	}
	if sys := chatJoinText(r.System); sys != "" {
		out.Messages = append(out.Messages, cwOutMsg{Role: "system", Content: sys})
	}
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if sys := chatJoinText(m.Parts); sys != "" {
				out.Messages = append(out.Messages, cwOutMsg{Role: m.Role, Content: sys})
			}
		case "tool":
			for _, p := range m.Parts {
				out.Messages = append(out.Messages, cwOutMsg{Role: "tool", ToolCallID: p.Result.ID, Content: rawOrString(p.Result.Content)})
			}
		default:
			var contentBuf, thinkBuf strings.Builder
			var cparts []cwContentPart
			var hasImage bool
			var calls []cwToolCall
			var results []cwOutMsg
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					contentBuf.WriteString(p.Text)
					if p.Text != "" {
						cparts = append(cparts, cwContentPart{Type: "text", Text: p.Text})
					}
				case KImage:
					if p.Image != nil {
						if uri := p.Image.DataURI(); uri != "" {
							hasImage = true
							cparts = append(cparts, cwContentPart{
								Type:     "image_url",
								ImageURL: &cwImageURL{URL: uri, Detail: p.Image.Detail},
							})
						}
					}
				case KThinking:
					thinkBuf.WriteString(p.Text)
				case KToolCall:
					calls = append(calls, cwToolCall{
						ID:       p.Call.ID,
						Type:     "function",
						Function: &cwToolFunc{Name: p.Call.Name, Arguments: p.Call.Arguments},
					})
				case KToolResult:
					results = append(results, cwOutMsg{Role: "tool", ToolCallID: p.Result.ID, Content: rawOrString(p.Result.Content)})
				}
			}
			content := contentBuf.String()
			thinking := thinkBuf.String()
			if content != "" || hasImage || len(calls) > 0 || thinking != "" {
				msg := cwOutMsg{
					Role:             m.Role,
					ReasoningContent: thinking,
					ToolCalls:        calls,
				}
				if hasImage {
					msg.Content = cparts
				} else if content != "" {
					msg.Content = content
				}
				out.Messages = append(out.Messages, msg)
			}
			out.Messages = append(out.Messages, results...)
		}
	}
	return json.Marshal(out)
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
	ds []Delta
}

func newChatStreamDecoder() streamDecoder { return &chatStreamDecoder{} }

func (d *chatStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	if bytes.Equal(data, []byte("[DONE]")) {
		d.ds = append(d.ds[:0], Delta{Done: true})
		return d.ds, nil
	}
	var c cwChunk
	if json.Unmarshal(data, &c) != nil {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if c.Usage != nil {
		u := parseChatUsage(c.Usage)
		d.ds = append(d.ds, Delta{Usage: &u})
	}
	for _, ch := range c.Choices {
		if ch.Delta.Content != nil {
			d.ds = append(d.ds, Delta{Kind: KText, Text: *ch.Delta.Content})
		}
		if ch.Delta.ReasoningContent != nil {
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
