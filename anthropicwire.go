package quadwire

import (
	"encoding/json"
	"strings"
)

// Anthropic Messages wire. The builder writes magpie's buildAnthropic
// write set minus asSent/seal byte-exactness: system blocks, messages with
// text/thinking/tool_use/tool_result/redacted_thinking blocks, tools,
// tool_choice, thinking.budget_tokens, output_config stays passthrough.
// A thinking Part signed by another API carries an empty signature, as
// magpie's chat targets do (observed 2026-12-23).

type aBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

type aMsg struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type aTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type aReq struct {
	Model      string          `json:"model"`
	System     json.RawMessage `json:"system,omitempty"`
	Messages   []aMsg          `json:"messages"`
	Tools      []aTool         `json:"tools,omitempty"`
	ToolChoice any             `json:"tool_choice,omitempty"`
	Thinking   *struct {
		BudgetTokens int `json:"budget_tokens"`
	} `json:"thinking,omitempty"`
	MaxTokens     int             `json:"max_tokens"`
	StopSequences json.RawMessage `json:"stop_sequences,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	TopK          *int            `json:"top_k,omitempty"`
	OutputConfig  *struct {
		Format json.RawMessage `json:"format,omitempty"`
	} `json:"output_config,omitempty"`
	Speed  string `json:"speed,omitempty"`
	Stream bool   `json:"stream,omitempty"`
}

type aUsage struct {
	InputTokens              int `json:"input_tokens,omitempty"`
	OutputTokens             int `json:"output_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
}

func parseAnthropic(body []byte) (*Request, error) {
	var r aReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{Model: r.Model, Stream: r.Stream, MaxTokens: r.MaxTokens}
	req.Stop = r.StopSequences
	req.Temperature = r.Temperature
	req.TopP = r.TopP
	req.TopK = r.TopK
	req.Speed = r.Speed
	if r.OutputConfig != nil {
		req.OutputFormat = r.OutputConfig.Format
	}
	if r.Thinking != nil {
		req.ThinkingBudget = r.Thinking.BudgetTokens
	}
	if len(r.System) > 0 {
		var s string
		if json.Unmarshal(r.System, &s) == nil {
			if s != "" {
				req.System = append(req.System, Part{Kind: KText, Text: s})
			}
		} else {
			var blocks []aBlock
			if json.Unmarshal(r.System, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "text" {
						req.System = append(req.System, Part{Kind: KText, Text: b.Text})
					}
				}
			}
		}
	}
	for _, t := range r.Tools {
		req.Tools = append(req.Tools, Tool{Name: t.Name, Description: t.Description, Schema: t.InputSchema})
	}
	if r.ToolChoice != nil {
		req.ToolChoice = r.ToolChoice
	}
	for _, m := range r.Messages {
		var blocks []aBlock
		if json.Unmarshal(m.Content, &blocks) != nil {
			var s string
			if json.Unmarshal(m.Content, &s) == nil && s != "" {
				req.Messages = append(req.Messages, Message{Role: m.Role, Parts: []Part{{Kind: KText, Text: s}}})
				continue
			}
			continue
		}
		var msg Message
		for _, b := range blocks {
			switch b.Type {
			case "text":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: b.Text})
			case "thinking":
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: b.Thinking, Signature: b.Signature, SignedBy: "anthropic"})
			case "redacted_thinking":
				msg.Parts = append(msg.Parts, Part{Kind: KServerBlock, Sealed: true, SealedBy: "anthropic", Signature: b.Signature, Text: b.Thinking})
			case "tool_use":
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)}})
			case "tool_result":
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: b.ToolUseID, Content: cwContentText(b.Content)}})
			}
		}
		msg.Role = m.Role
		req.Messages = append(req.Messages, msg)
	}
	return req, nil
}

func buildAnthropic(r *Request) ([]byte, error) {
	out := aReq{Model: r.Model, Stream: r.Stream, MaxTokens: r.MaxTokens}
	out.StopSequences = r.Stop
	out.Temperature = r.Temperature
	out.TopP = r.TopP
	out.TopK = r.TopK
	out.Speed = r.Speed
	if len(r.OutputFormat) > 0 {
		out.OutputConfig = &struct {
			Format json.RawMessage `json:"format,omitempty"`
		}{Format: r.OutputFormat}
	}
	if r.ThinkingBudget > 0 {
		out.Thinking = &struct {
			BudgetTokens int `json:"budget_tokens"`
		}{BudgetTokens: r.ThinkingBudget}
	}
	if r.ToolChoice != nil {
		out.ToolChoice = r.ToolChoice
	}
	if len(r.System) > 0 {
		out.System = mustJSON(systemBlocks(r.System))
	}
	for _, t := range r.Tools {
		out.Tools = append(out.Tools, aTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	for _, m := range r.Messages {
		var content any
		if m.Role == "system" {
			out.System = mustJSON(systemBlocks(m.Parts))
			continue
		}
		if m.Role == "tool" {
			var blocks []aBlock
			for _, p := range m.Parts {
				blocks = append(blocks, aBlock{Type: "tool_result", ToolUseID: p.Result.ID, Content: json.RawMessage(`"` + jsonText(p.Result.Content) + `"`)})
			}
			content = blocks
		} else {
			var blocks []aBlock
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					blocks = append(blocks, aBlock{Type: "text", Text: p.Text})
				case KToolResult:
					// the gemini wire carries functionResponse in a user
					// turn; anthropic carries tool_result in a user
					// message too, so it lands in the same blocks
					blocks = append(blocks, aBlock{Type: "tool_result", ToolUseID: p.Result.ID, Content: json.RawMessage(`"` + jsonText(p.Result.Content) + `"`)})
				case KThinking:
					blocks = append(blocks, aBlock{Type: "thinking", Thinking: p.Text, Signature: p.Signature})
				case KServerBlock:
					blocks = append(blocks, aBlock{Type: "redacted_thinking", Thinking: p.Text, Signature: p.Signature})
				case KToolCall:
					var input json.RawMessage
					if p.Call.Arguments == "" {
						input = json.RawMessage("{}")
					} else {
						input = json.RawMessage(p.Call.Arguments)
					}
					blocks = append(blocks, aBlock{Type: "tool_use", ID: p.Call.ID, Name: p.Call.Name, Input: input})
				}
			}
			content = blocks
		}
		out.Messages = append(out.Messages, aMsg{Role: m.Role, Content: mustJSON(content)})
	}
	return json.Marshal(out)
}

func systemBlocks(parts []Part) []aBlock {
	var blocks []aBlock
	for _, p := range parts {
		if p.Kind == KText {
			blocks = append(blocks, aBlock{Type: "text", Text: p.Text})
		}
	}
	return blocks
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// anthropic SSE: event:/data: pairs. message_start, content_block_start,
// content_block_delta (text_delta/thinking_delta/input_json_delta),
// content_block_stop, message_delta (stop_reason+usage), message_stop, error.
func decodeAnthropic(data []byte) ([]Delta, error) {
	var ds []Delta
	event := ""
	toolAt := map[int]ToolCall{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
			continue
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var ev struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *aUsage `json:"usage"`
			Err   *struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(payload), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "content_block_start":
			if ev.ContentBlock.Type == "tool_use" {
				toolAt[ev.Index] = ToolCall{ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}
			}
		case "content_block_delta":
			switch ev.Delta.Type {
			case "text_delta":
				ds = append(ds, Delta{Kind: KText, Text: ev.Delta.Text})
			case "thinking_delta":
				ds = append(ds, Delta{Kind: KThinking, Text: ev.Delta.Thinking})
			case "input_json_delta":
				tc := toolAt[ev.Index]
				ds = append(ds, Delta{Kind: KToolCall, ToolIndex: ev.Index, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: ev.Delta.PartialJSON})
			}
		case "message_delta":
			d := Delta{}
			if ev.Delta.StopReason != "" {
				d.Finish = ev.Delta.StopReason
			}
			if ev.Usage != nil {
				d.Usage = &Usage{Prompt: ev.Usage.InputTokens, Completion: ev.Usage.OutputTokens, CachedRead: ev.Usage.CacheReadInputTokens, CachedWrite: ev.Usage.CacheCreationInputTokens, Protocol: PAnthropic, Counted: true}
			}
			ds = append(ds, d)
		case "message_stop":
			ds = append(ds, Delta{Done: true})
		}
		if event == "error" && ev.Err != nil {
			ds = append(ds, Delta{Kind: KServerBlock, Text: ev.Err.Message, Finish: "error"})
		}
	}
	return ds, nil
}

func encodeAnthropic(ds []Delta) ([]byte, error) {
	var sb strings.Builder
	ev := func(name string, v any) {
		sb.WriteString("event: " + name + "\ndata: ")
		sb.Write(mustJSON(v))
		sb.WriteString("\n\n")
	}
	openText, openThink, openTool := false, false, map[int]bool{}
	started := false
	evStart := func(name string, v any) {
		if !started {
			started = true
			sb.WriteString("event: message_start\ndata: ")
			sb.Write(mustJSON(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 0, "output_tokens": 0}}}))
			sb.WriteString("\n\n")
		}
		_ = name
		_ = v
	}
	for _, d := range ds {
		switch {
		case d.Usage != nil || d.Finish != "":
			if d.Usage != nil {
				ev("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReasonOf(d.Finish)}, "usage": map[string]any{"output_tokens": d.Usage.Completion, "input_tokens": d.Usage.Prompt}})
			} else {
				ev("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReasonOf(d.Finish)}})
			}
		case d.Done:
			ev("message_stop", map[string]any{"type": "message_stop"})
		case d.Kind == KServerBlock && d.Finish == "error":
			ev("error", map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": d.Text}})
		case d.Kind == KThinking:
			evStart("content_block_start", nil)
			if !openThink {
				ev("content_block_start", map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
				openThink = true
			}
			started = true
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "thinking_delta", "thinking": d.Text}})
		case d.Kind == KToolCall:
			evStart("content_block_start", nil)
			if !openTool[d.ToolIndex] {
				ev("content_block_start", map[string]any{"type": "content_block_start", "index": 2 + d.ToolIndex, "content_block": map[string]any{"type": "tool_use", "id": d.ToolID, "name": d.ToolName, "input": map[string]any{}}})
				openTool[d.ToolIndex] = true
			}
			started = true
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 2 + d.ToolIndex, "delta": map[string]any{"type": "input_json_delta", "partial_json": d.ArgsDelta}})
		default: // text
			evStart("content_block_start", nil)
			if !openText {
				ev("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
				openText = true
			}
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": d.Text}})
		}
	}
	return []byte(sb.String()), nil
}

func stopReasonOf(finish string) string {
	switch finish {
	case "tool_use", "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	case "stop_reason":
		return ""
	}
	if finish == "" {
		return "end_turn"
	}
	return "end_turn"
}
