package quadwire

import (
	"encoding/json"
	"strings"
)

// Chat Completions wire. The whitelist this builder writes is magpie's
// buildChat write set minus the quirk layer: roles (user/assistant/system/
// tool), tools+tool_choice+tool_calls, stream+include_usage, reasoning
// (reasoning_content), max_tokens|max_completion_tokens. logprobs, n,
// seed, logit_bias, penalties, user, audio ride passthrough only, as in
// magpie's builder.

type cwToolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Index    *int   `json:"index,omitempty"`
	Function *struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function,omitempty"`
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
}

type cwChunk struct {
	Choices []struct {
		Delta        cwDelta `json:"delta"`
		Message      *cwMsg  `json:"message,omitempty"`
		FinishReason string  `json:"finish_reason,omitempty"`
	} `json:"choices"`
	Usage *cwUsage `json:"usage,omitempty"`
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
			if p.Type == "text" {
				sb.WriteString(p.Text)
			}
		}
		return sb.String()
	}
	return ""
}

func parseChat(body []byte) (*Request, error) {
	var r cwReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{Model: r.Model, Reasoning: r.ReasoningEffort, Stream: r.Stream}
	if r.MaxCompletionTokens != nil {
		req.MaxTokens = *r.MaxCompletionTokens
	} else if r.MaxTokens != nil {
		req.MaxTokens = *r.MaxTokens
	}
	req.Stop = r.Stop
	req.ResponseFormat = r.ResponseFormat
	req.ServiceTier = r.ServiceTier
	req.CacheKey = r.PromptCacheKey
	req.Temperature = r.Temperature
	req.TopP = r.TopP
	for _, t := range r.Tools {
		req.Tools = append(req.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: t.Function.Parameters})
	}
	for _, m := range r.Messages {
		switch m.Role {
		case "system":
			if t := cwContentText(m.Content); t != "" {
				req.System = append(req.System, Part{Kind: KText, Text: t})
			}
		case "tool":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: m.ToolCallID, Content: cwContentText(m.Content)}}}})
		case "assistant":
			var msg Message
			msg.Role = "assistant"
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
			var msg Message
			msg.Role = "user"
			if t := cwContentText(m.Content); t != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: t})
			}
			req.Messages = append(req.Messages, msg)
		}
	}
	return req, nil
}

func buildChat(r *Request) ([]byte, error) {
	out := cwReq{Model: r.Model, Stream: r.Stream, ReasoningEffort: r.Reasoning, MaxCompletionTokens: &r.MaxTokens}
	if r.Stream {
		out.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true}
	}
	if r.ToolChoice != nil {
		out.ToolChoice = r.ToolChoice
	}
	out.Stop = r.Stop
	out.ResponseFormat = r.ResponseFormat
	out.ServiceTier = r.ServiceTier
	out.PromptCacheKey = r.CacheKey
	out.Temperature = r.Temperature
	out.TopP = r.TopP
	for _, t := range r.Tools {
		var ct cwTool
		ct.Type = "function"
		ct.Function.Name, ct.Function.Description, ct.Function.Parameters = t.Name, t.Description, t.Schema
		out.Tools = append(out.Tools, ct)
	}
	for _, m := range r.Messages {
		switch m.Role {
		case "system":
			out.Messages = append(out.Messages, cwMsg{Role: "system", Content: json.RawMessage(`"` + jsonText(chatJoinText(m.Parts)) + `"`)})
		case "tool":
			for _, p := range m.Parts {
				out.Messages = append(out.Messages, cwMsg{Role: "tool", ToolCallID: p.Result.ID, Content: json.RawMessage(`"` + jsonText(p.Result.Content) + `"`)})
			}
		default:
			var msg cwMsg
			msg.Role = m.Role
			var content string
			var thinking string
			var calls []cwToolCall
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					content += p.Text
				case KThinking:
					thinking += p.Text
				case KToolCall:
					calls = append(calls, cwToolCall{ID: p.Call.ID, Type: "function", Function: &struct {
						Name      string `json:"name,omitempty"`
						Arguments string `json:"arguments,omitempty"`
					}{Name: p.Call.Name, Arguments: p.Call.Arguments}})
				}
			}
			msg.ReasoningContent = thinking
			msg.ToolCalls = calls
			// a tool_result part on a user message (Anthropic and Gemini
			// put tool results there) leaves as its own tool message; an
			// empty shell around them does not land
			var results []cwMsg
			for _, p := range m.Parts {
				if p.Kind == KToolResult {
					results = append(results, cwMsg{Role: "tool", ToolCallID: p.Result.ID, Content: json.RawMessage(`"` + jsonText(p.Result.Content) + `"`)})
				}
			}
			// an empty shell does not land — unless it carries thinking
			if content != "" || len(calls) > 0 || thinking != "" {
				msg.Content = json.RawMessage(`"` + jsonText(content) + `"`)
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

func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// chat deltas: content, reasoning_content, tool_calls by index, finish,
// usage on the last frame.
func decodeChat(data []byte) ([]Delta, error) {
	var ds []Delta
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		if strings.TrimPrefix(line, "data: ") == "[DONE]" {
			ds = append(ds, Delta{Done: true})
			continue
		}
		var c cwChunk
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &c) != nil {
			continue
		}
		if c.Usage != nil {
			u := &Usage{Protocol: PChat}
			if c.Usage.PromptTokens != nil {
				u.Prompt = *c.Usage.PromptTokens
			}
			if c.Usage.CompletionTokens != nil {
				u.Completion = *c.Usage.CompletionTokens
			}
			if c.Usage.PromptTokensDetails != nil {
				u.CachedRead = c.Usage.PromptTokensDetails.CachedTokens
			}
			u.Counted = true
			ds = append(ds, Delta{Usage: u})
		}
		for _, ch := range c.Choices {
			if ch.Delta.Content != nil {
				ds = append(ds, Delta{Kind: KText, Text: *ch.Delta.Content})
			}
			if ch.Delta.ReasoningContent != nil {
				ds = append(ds, Delta{Kind: KThinking, Text: *ch.Delta.ReasoningContent})
			}
			for _, tc := range ch.Delta.ToolCalls {
				d := Delta{Kind: KToolCall, ToolIndex: 0}
				if tc.Index != nil {
					d.ToolIndex = *tc.Index
				}
				if tc.ID != "" {
					d.ToolID = tc.ID
				}
				if tc.Function != nil {
					d.ToolName = tc.Function.Name
					d.ArgsDelta = tc.Function.Arguments
				}
				ds = append(ds, d)
			}
			if ch.FinishReason != "" {
				ds = append(ds, Delta{Finish: ch.FinishReason})
			}
		}
	}
	return ds, nil
}

func encodeChat(ds []Delta) ([]byte, error) {
	var sb strings.Builder
	for _, d := range ds {
		switch {
		case d.Usage != nil:
			sb.WriteString(`data: {"choices":[],"usage":{"prompt_tokens":` + itoa(d.Usage.Prompt) + `,"completion_tokens":` + itoa(d.Usage.Completion) + `}}` + "\n\n")
		case d.Done:
			sb.WriteString("data: [DONE]\n\n")
		case d.Finish != "":
			sb.WriteString(`data: {"choices":[{"delta":{},"finish_reason":"` + d.Finish + `"}]}` + "\n\n")
		case d.Kind == KToolCall:
			tc := cwToolCall{Index: &d.ToolIndex, Type: "function"}
			if d.ToolID != "" {
				tc.ID = d.ToolID
			}
			tc.Function = &struct {
				Name      string `json:"name,omitempty"`
				Arguments string `json:"arguments,omitempty"`
			}{Name: d.ToolName, Arguments: d.ArgsDelta}
			b, _ := json.Marshal(cwChunk{Choices: []struct {
				Delta        cwDelta `json:"delta"`
				Message      *cwMsg  `json:"message,omitempty"`
				FinishReason string  `json:"finish_reason,omitempty"`
			}{{Delta: cwDelta{ToolCalls: []cwToolCall{tc}}}}})
			sb.Write(b)
			sb.WriteString("\n\n")
		default:
			key := "content"
			if d.Kind == KThinking {
				key = "reasoning_content"
			}
			sb.WriteString(`data: {"choices":[{"delta":{"` + key + `":"` + jsonText(d.Text) + `"}}]}` + "\n\n")
		}
	}
	return []byte(sb.String()), nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
