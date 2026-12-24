package quadwire

import (
	"bytes"
	"encoding/json"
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
	Delta        cwDelta `json:"delta"`
	Message      *cwMsg  `json:"message,omitempty"`
	FinishReason string  `json:"finish_reason,omitempty"`
}

type cwChunk struct {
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
		Model:          r.Model,
		Reasoning:      r.ReasoningEffort,
		Stream:         r.Stream,
		ToolChoice:     r.ToolChoice,
		Stop:           r.Stop,
		ResponseFormat: r.ResponseFormat,
		ServiceTier:    r.ServiceTier,
		CacheKey:       r.PromptCacheKey,
		Temperature:    r.Temperature,
		TopP:           r.TopP,
	}
	if r.MaxCompletionTokens != nil {
		req.MaxTokens = *r.MaxCompletionTokens
	} else if r.MaxTokens != nil {
		req.MaxTokens = *r.MaxTokens
	}
	for _, t := range r.Tools {
		req.Tools = append(req.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: t.Function.Parameters})
	}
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
			if t := cwContentText(m.Content); t != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: t})
			}
			for _, tc := range m.ToolCalls {
				if tc.Function == nil {
					continue
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments}})
			}
			req.Messages = append(req.Messages, msg)
		default: // user
			msg := Message{Role: "user"}
			if t := cwContentText(m.Content); t != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: t})
			}
			req.Messages = append(req.Messages, msg)
		}
	}
	return req, nil
}

func buildChat(r *Request) ([]byte, error) {
	out := cwReq{
		Model:           r.Model,
		Stream:          r.Stream,
		ReasoningEffort: r.Reasoning,
		Stop:            r.Stop,
		ResponseFormat:  r.ResponseFormat,
		ServiceTier:     r.ServiceTier,
		PromptCacheKey:  r.CacheKey,
		Temperature:     r.Temperature,
		TopP:            r.TopP,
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
	for _, t := range r.Tools {
		var ct cwTool
		ct.Type = "function"
		ct.Function.Name, ct.Function.Description, ct.Function.Parameters = t.Name, t.Description, t.Schema
		out.Tools = append(out.Tools, ct)
	}
	if sys := chatJoinText(r.System); sys != "" {
		out.Messages = append(out.Messages, cwMsg{Role: "system", Content: marshalJSONString(sys)})
	}
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if sys := chatJoinText(m.Parts); sys != "" {
				out.Messages = append(out.Messages, cwMsg{Role: m.Role, Content: marshalJSONString(sys)})
			}
		case "tool":
			for _, p := range m.Parts {
				out.Messages = append(out.Messages, cwMsg{Role: "tool", ToolCallID: p.Result.ID, Content: marshalJSONString(p.Result.Content)})
			}
		default:
			var contentBuf, thinkBuf strings.Builder
			var calls []cwToolCall
			var results []cwMsg
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					contentBuf.WriteString(p.Text)
				case KThinking:
					thinkBuf.WriteString(p.Text)
				case KToolCall:
					calls = append(calls, cwToolCall{
						ID:       p.Call.ID,
						Type:     "function",
						Function: &cwToolFunc{Name: p.Call.Name, Arguments: p.Call.Arguments},
					})
				case KToolResult:
					results = append(results, cwMsg{Role: "tool", ToolCallID: p.Result.ID, Content: marshalJSONString(p.Result.Content)})
				}
			}
			content := contentBuf.String()
			thinking := thinkBuf.String()
			if content != "" || len(calls) > 0 || thinking != "" {
				msg := cwMsg{
					Role:             m.Role,
					ReasoningContent: thinking,
					ToolCalls:        calls,
				}
				if content != "" {
					msg.Content = marshalJSONString(content)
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

type chatStreamDecoder struct{}

func newChatStreamDecoder() streamDecoder { return &chatStreamDecoder{} }

func (d *chatStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	if bytes.Equal(data, []byte("[DONE]")) {
		return []Delta{{Done: true}}, nil
	}
	var c cwChunk
	if json.Unmarshal(data, &c) != nil {
		return nil, nil
	}
	var ds []Delta
	if c.Usage != nil {
		u := parseChatUsage(c.Usage)
		ds = append(ds, Delta{Usage: &u})
	}
	for _, ch := range c.Choices {
		if ch.Delta.Content != nil {
			ds = append(ds, Delta{Kind: KText, Text: *ch.Delta.Content})
		}
		if ch.Delta.ReasoningContent != nil {
			ds = append(ds, Delta{Kind: KThinking, Text: *ch.Delta.ReasoningContent})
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
			ds = append(ds, delta)
		}
		if ch.FinishReason != "" {
			ds = append(ds, Delta{Finish: normFinish(ch.FinishReason)})
		}
	}
	return ds, nil
}

func (d *chatStreamDecoder) Flush() []Delta { return nil }

type chatStreamEncoder struct {
	emittedAny bool
	sentDone   bool
}

func newChatStreamEncoder() streamEncoder { return &chatStreamEncoder{} }

func (e *chatStreamEncoder) Encode(d Delta) ([]byte, error) {
	var buf bytes.Buffer
	writeChunk := func(ch cwChunk) error {
		b, err := json.Marshal(ch)
		if err != nil {
			return err
		}
		e.emittedAny = true
		buf.WriteString("data: ")
		buf.Write(b)
		buf.WriteString("\n\n")
		return nil
	}

	switch {
	case d.Done:
		if !e.sentDone {
			e.sentDone = true
			buf.WriteString("data: [DONE]\n\n")
		}
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		b, err := json.Marshal(struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}{
			Error: struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			}{Message: d.Text, Type: "server_error"},
		})
		if err != nil {
			return nil, err
		}
		e.emittedAny = true
		buf.WriteString("data: ")
		buf.Write(b)
		buf.WriteString("\n\n")
	case d.Usage != nil:
		ch := cwChunk{
			Choices: []cwChoice{},
			Usage:   buildChatUsage(*d.Usage),
		}
		if err := writeChunk(ch); err != nil {
			return nil, err
		}
	case d.Finish != "":
		ch := cwChunk{
			Choices: []cwChoice{{FinishReason: chatFinishOf(d.Finish)}},
		}
		if err := writeChunk(ch); err != nil {
			return nil, err
		}
	case d.Kind == KToolCall:
		idx := d.ToolIndex
		tc := cwToolCall{
			Index:    &idx,
			ID:       d.ToolID,
			Type:     "function",
			Function: &cwToolFunc{Name: d.ToolName, Arguments: d.ArgsDelta},
		}
		ch := cwChunk{Choices: []cwChoice{{Delta: cwDelta{ToolCalls: []cwToolCall{tc}}}}}
		if err := writeChunk(ch); err != nil {
			return nil, err
		}
	default:
		var delta cwDelta
		if d.Kind == KThinking {
			t := d.Text
			delta.ReasoningContent = &t
		} else {
			t := d.Text
			delta.Content = &t
		}
		if err := writeChunk(cwChunk{Choices: []cwChoice{{Delta: delta}}}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (e *chatStreamEncoder) Flush() ([]byte, error) {
	if e.emittedAny && !e.sentDone {
		e.sentDone = true
		return []byte("data: [DONE]\n\n"), nil
	}
	return nil, nil
}
