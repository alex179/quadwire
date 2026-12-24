package quadwire

import (
	"encoding/json"
	"strings"
)

// Responses wire: named events with sequence_number, flat WS create
// dialect, items (message / function_call / function_call_output). The
// terminal state is response.completed carrying the whole response object
// and usage; response.failed is the error terminal.

type rTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type rItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Output    string          `json:"output,omitempty"`
	Summary   *[]string       `json:"summary,omitempty"`
}

type rReq struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	Truncation        string          `json:"truncation,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	Text              *struct {
		Format    json.RawMessage `json:"format,omitempty"`
		Verbosity string          `json:"verbosity,omitempty"`
	} `json:"text,omitempty"`
	Input           json.RawMessage `json:"input"`
	Tools           []rTool         `json:"tools,omitempty"`
	ToolChoice      any             `json:"tool_choice,omitempty"`
	MaxOutputTokens *int            `json:"max_output_tokens,omitempty"`
	Stream          bool            `json:"stream,omitempty"`
}

type rUsage struct {
	InputTokens        int `json:"input_tokens,omitempty"`
	OutputTokens       int `json:"output_tokens,omitempty"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"input_tokens_details,omitempty"`
}

func parseResponses(body []byte) (*Request, error) {
	var r rReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{Model: r.Model, Stream: r.Stream}
	req.ParallelToolCalls = r.ParallelToolCalls
	req.Truncation = r.Truncation
	req.Temperature = r.Temperature
	req.TopP = r.TopP
	req.Metadata = r.Metadata
	if r.Text != nil {
		req.OutputFormat = r.Text.Format
		req.TextVerbosity = r.Text.Verbosity
	}
	if r.Instructions != "" {
		req.System = append(req.System, Part{Kind: KText, Text: r.Instructions})
	}
	if r.MaxOutputTokens != nil {
		req.MaxTokens = *r.MaxOutputTokens
	}
	if r.ToolChoice != nil {
		req.ToolChoice = r.ToolChoice
	}
	for _, t := range r.Tools {
		if t.Type == "function" {
			req.Tools = append(req.Tools, Tool{Name: t.Name, Description: t.Description, Schema: t.Parameters})
		}
	}
	var items []rItem
	var flat string
	if json.Unmarshal(r.Input, &items) != nil {
		if json.Unmarshal(r.Input, &flat) == nil && flat != "" {
			req.Messages = append(req.Messages, Message{Role: "user", Parts: []Part{{Kind: KText, Text: flat}}})
			return req, nil
		}
		return req, nil
	}
	for _, it := range items {
		switch it.Type {
		case "message":
			msg := Message{Role: "user"}
			if it.Role != "" {
				msg.Role = it.Role
			}
			if t := cwContentText(it.Content); t != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: t})
			}
			req.Messages = append(req.Messages, msg)
		case "function_call":
			req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KToolCall, Call: ToolCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments}}}})
		case "function_call_output":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: it.CallID, Content: it.Output}}}})
		case "reasoning":
			// replayed reasoning: kept as thinking, sealed form passthrough
			var sb strings.Builder
			if it.Summary != nil {
				for i, s := range *it.Summary {
					if i > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(s)
				}
			}
			req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KThinking, Text: sb.String(), SignedBy: "responses"}}})
		}
	}
	return req, nil
}

func buildResponses(r *Request) ([]byte, error) {
	out := rReq{Model: r.Model, Instructions: chatJoinText(r.System), Stream: r.Stream}
	out.ParallelToolCalls = r.ParallelToolCalls
	out.Truncation = r.Truncation
	out.Temperature = r.Temperature
	out.TopP = r.TopP
	out.Metadata = r.Metadata
	if len(r.OutputFormat) > 0 || r.TextVerbosity != "" {
		out.Text = &struct {
			Format    json.RawMessage `json:"format,omitempty"`
			Verbosity string          `json:"verbosity,omitempty"`
		}{Format: r.OutputFormat, Verbosity: r.TextVerbosity}
	}
	if r.MaxTokens > 0 {
		out.MaxOutputTokens = &r.MaxTokens
	}
	if r.ToolChoice != nil {
		out.ToolChoice = r.ToolChoice
	}
	for _, t := range r.Tools {
		out.Tools = append(out.Tools, rTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Schema})
	}
	var items []rItem
	for _, m := range r.Messages {
		switch m.Role {
		case "system":
			out.Instructions = chatJoinText(m.Parts)
		case "tool":
			for _, p := range m.Parts {
				items = append(items, rItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
			}
		default:
			var calls []rItem
			var think []string
			for _, p := range m.Parts {
				switch p.Kind {
				case KToolCall:
					calls = append(calls, rItem{Type: "function_call", CallID: p.Call.ID, Name: p.Call.Name, Arguments: p.Call.Arguments})
				case KToolResult:
					items = append(items, rItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
				case KThinking:
					if p.Text != "" {
						think = append(think, p.Text)
					}
				}
			}
			if len(think) > 0 {
				items = append(items, rItem{Type: "reasoning", Summary: &think})
			}
			if t := chatJoinText(m.Parts); t != "" {
				items = append(items, rItem{Type: "message", Role: m.Role, Content: json.RawMessage(rawText(t))})
			}
			items = append(items, calls...)
		}
	}
	out.Input = mustJSON(items)
	return json.Marshal(out)
}

func decodeResponses(data []byte) ([]Delta, error) {
	var ds []Delta
	event := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
			continue
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Item     *rItem `json:"item"`
			Response *struct {
				Usage *rUsage `json:"usage"`
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				ds = append(ds, Delta{Kind: KToolCall, ToolID: ev.Item.CallID, ToolName: ev.Item.Name})
			}
		case "response.output_text.delta":
			ds = append(ds, Delta{Kind: KText, Text: ev.Delta})
		case "response.function_call_arguments.delta":
			ds = append(ds, Delta{Kind: KToolCall, ArgsDelta: ev.Delta})
		case "response.completed":
			if ev.Response != nil && ev.Response.Usage != nil {
				u := ev.Response.Usage
				d := Delta{Finish: "completed"}
				d.Usage = &Usage{Prompt: u.InputTokens, Completion: u.OutputTokens, Protocol: PResponses}
				if u.InputTokensDetails != nil {
					d.Usage.CachedRead = u.InputTokensDetails.CachedTokens
				}
				d.Usage.Counted = true
				ds = append(ds, d)
			}
		case "response.failed":
			msg := ""
			if ev.Response != nil && ev.Response.Error != nil {
				msg = ev.Response.Error.Message
			}
			ds = append(ds, Delta{Kind: KServerBlock, Text: msg, Finish: "failed"})
		}
		_ = event
	}
	return ds, nil
}

func encodeResponses(ds []Delta) ([]byte, error) {
	var sb strings.Builder
	seq := 0
	ev := func(name string, v any) {
		sb.WriteString("event: " + name + "\ndata: ")
		b := mustJSON(v)
		sb.Write(b)
		sb.WriteString("\n\n")
		seq++
	}
	opened := false
	inText := false
	for _, d := range ds {
		switch {
		case d.Usage != nil || d.Finish != "":
			if d.Finish == "failed" {
				ev("response.failed", map[string]any{"type": "response.failed", "response": map[string]any{"error": map[string]any{"message": d.Text}}})
			} else if d.Usage != nil {
				ev("response.completed", map[string]any{"type": "response.completed", "response": map[string]any{"usage": map[string]any{"input_tokens": d.Usage.Prompt, "output_tokens": d.Usage.Completion}}})
			} else {
				ev("response.completed", map[string]any{"type": "response.completed"})
			}
		case d.Kind == KToolCall:
			if d.ToolID != "" && d.ToolName != "" {
				ev("response.output_item.added", map[string]any{"type": "response.output_item.added", "item": map[string]any{"type": "function_call", "call_id": d.ToolID, "name": d.ToolName}})
			}
			if d.ArgsDelta != "" {
				ev("response.function_call_arguments.delta", map[string]any{"type": "response.function_call_arguments.delta", "delta": d.ArgsDelta})
			}
		case d.Done:
			// nothing: completed carries the terminal
		default:
			if !opened {
				ev("response.created", map[string]any{"type": "response.created", "response": map[string]any{"status": "in_progress"}})
				ev("response.output_item.added", map[string]any{"type": "response.output_item.added", "item": map[string]any{"type": "message", "role": "assistant"}})
				ev("response.content_part.added", map[string]any{"type": "response.content_part.added", "part": map[string]any{"type": "output_text"}})
				opened = true
			}
			if d.Kind == KThinking {
				continue
			}
			inText = true
			ev("response.output_text.delta", map[string]any{"type": "response.output_text.delta", "delta": d.Text})
		}
	}
	_ = inText
	return []byte(sb.String()), nil
}

func decodeResponsesWhole(body []byte) (*Resp, error) {
	var obj struct {
		Output []rItem `json:"output"`
		Usage  *rUsage `json:"usage"`
		Status string  `json:"status"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, err
	}
	resp := &Resp{}
	for _, it := range obj.Output {
		switch it.Type {
		case "message":
			resp.Text += cwContentText(it.Content)
		case "function_call":
			resp.Calls = append(resp.Calls, ToolCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments})
		}
	}
	if obj.Usage != nil {
		resp.Usage = Usage{Prompt: obj.Usage.InputTokens, Completion: obj.Usage.OutputTokens, Protocol: PResponses, Counted: true}
		if obj.Usage.InputTokensDetails != nil {
			resp.Usage.CachedRead = obj.Usage.InputTokensDetails.CachedTokens
		}
	}
	resp.Finish = obj.Status
	return resp, nil
}
