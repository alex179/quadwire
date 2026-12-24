package quadwire

import (
	"bytes"
	"encoding/json"
	"strings"
)

// OpenAI Responses wire codec.

type rTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type rSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Output    string          `json:"output,omitempty"`
	Summary   []rSummaryPart  `json:"summary,omitempty"`
}

type rReasoningCfg struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type rReq struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	Truncation        string          `json:"truncation,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	Reasoning         *rReasoningCfg  `json:"reasoning,omitempty"`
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

type rUsageDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type rUsage struct {
	InputTokens        int            `json:"input_tokens,omitempty"`
	OutputTokens       int            `json:"output_tokens,omitempty"`
	InputTokensDetails *rUsageDetails `json:"input_tokens_details,omitempty"`
}

type rStreamEvent struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number,omitempty"`
	OutputIndex    int    `json:"output_index,omitempty"`
	Delta          string `json:"delta,omitempty"`
	Item           *rItem `json:"item,omitempty"`
	Response       *struct {
		Status string  `json:"status,omitempty"`
		Usage  *rUsage `json:"usage,omitempty"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	} `json:"response,omitempty"`
}

func parseResponsesUsage(u *rUsage) Usage {
	out := Usage{
		Prompt:     u.InputTokens,
		Completion: u.OutputTokens,
		Protocol:   PResponses,
		Counted:    true,
	}
	if u.InputTokensDetails != nil {
		out.CachedRead = u.InputTokensDetails.CachedTokens
	}
	return out
}

func parseResponses(body []byte) (*Request, error) {
	var r rReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:             r.Model,
		Stream:            r.Stream,
		ParallelToolCalls: r.ParallelToolCalls,
		Truncation:        r.Truncation,
		Temperature:       r.Temperature,
		TopP:              r.TopP,
		Metadata:          r.Metadata,
		ToolChoice:        r.ToolChoice,
	}
	if r.Reasoning != nil {
		req.Reasoning = r.Reasoning.Effort
		req.ReasoningSummary = r.Reasoning.Summary
	}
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
		}
		return req, nil
	}
	for _, it := range items {
		switch it.Type {
		case "message":
			role := "user"
			if it.Role != "" {
				role = it.Role
			}
			if role == "system" || role == "developer" {
				if t := cwContentText(it.Content); t != "" {
					req.System = append(req.System, Part{Kind: KText, Text: t})
				}
				continue
			}
			msg := Message{Role: role}
			if t := cwContentText(it.Content); t != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: t})
			}
			req.Messages = append(req.Messages, msg)
		case "function_call":
			req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KToolCall, Call: ToolCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments}}}})
		case "function_call_output":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: it.CallID, Content: it.Output}}}})
		case "reasoning":
			var sb strings.Builder
			for i, sp := range it.Summary {
				if i > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(sp.Text)
			}
			req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KThinking, Text: sb.String(), SignedBy: PResponses}}})
		}
	}
	return req, nil
}

func buildResponses(r *Request) ([]byte, error) {
	var instBuf strings.Builder
	if s := chatJoinText(r.System); s != "" {
		instBuf.WriteString(s)
	}
	out := rReq{
		Model:             r.Model,
		Stream:            r.Stream,
		ParallelToolCalls: r.ParallelToolCalls,
		Truncation:        r.Truncation,
		Temperature:       r.Temperature,
		TopP:              r.TopP,
		Metadata:          r.Metadata,
	}
	if r.Reasoning != "" || r.ReasoningSummary != "" {
		out.Reasoning = &rReasoningCfg{Effort: r.Reasoning, Summary: r.ReasoningSummary}
	}
	if len(r.OutputFormat) > 0 || r.TextVerbosity != "" {
		out.Text = &struct {
			Format    json.RawMessage `json:"format,omitempty"`
			Verbosity string          `json:"verbosity,omitempty"`
		}{Format: r.OutputFormat, Verbosity: r.TextVerbosity}
	}
	if r.MaxTokens > 0 {
		maxT := r.MaxTokens
		out.MaxOutputTokens = &maxT
	}
	if r.ToolChoice != nil {
		out.ToolChoice = convertToolChoice(r.ToolChoice, PResponses)
	}
	for _, t := range r.Tools {
		out.Tools = append(out.Tools, rTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Schema})
	}
	items := []rItem{}
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if s := chatJoinText(m.Parts); s != "" {
				if instBuf.Len() > 0 {
					instBuf.WriteByte('\n')
				}
				instBuf.WriteString(s)
			}
		case "tool":
			for _, p := range m.Parts {
				items = append(items, rItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
			}
		default:
			var calls []rItem
			var think []rSummaryPart
			var textBuf strings.Builder
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					textBuf.WriteString(p.Text)
				case KToolCall:
					calls = append(calls, rItem{Type: "function_call", CallID: p.Call.ID, Name: p.Call.Name, Arguments: p.Call.Arguments})
				case KToolResult:
					items = append(items, rItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
				case KThinking:
					if p.Text != "" {
						think = append(think, rSummaryPart{Type: "summary_text", Text: p.Text})
					}
				}
			}
			if len(think) > 0 {
				items = append(items, rItem{Type: "reasoning", Summary: think})
			}
			if textBuf.Len() > 0 {
				items = append(items, rItem{Type: "message", Role: m.Role, Content: marshalJSONString(textBuf.String())})
			}
			items = append(items, calls...)
		}
	}
	out.Instructions = instBuf.String()
	out.Input = mustJSON(items)
	return json.Marshal(out)
}

type responsesStreamDecoder struct {
	toolAt map[int]ToolCall
}

func newResponsesStreamDecoder() streamDecoder {
	return &responsesStreamDecoder{toolAt: map[int]ToolCall{}}
}

func (d *responsesStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var ev rStreamEvent
	if json.Unmarshal(data, &ev) != nil {
		return nil, nil
	}
	var ds []Delta
	switch ev.Type {
	case "response.output_item.added":
		if ev.Item != nil && ev.Item.Type == "function_call" {
			d.toolAt[ev.OutputIndex] = ToolCall{ID: ev.Item.CallID, Name: ev.Item.Name}
			ds = append(ds, Delta{Kind: KToolCall, ToolIndex: ev.OutputIndex, ToolID: ev.Item.CallID, ToolName: ev.Item.Name})
		}
	case "response.output_text.delta":
		ds = append(ds, Delta{Kind: KText, Text: ev.Delta})
	case "response.reasoning_summary_text.delta":
		ds = append(ds, Delta{Kind: KThinking, Text: ev.Delta})
	case "response.function_call_arguments.delta":
		tc := d.toolAt[ev.OutputIndex]
		ds = append(ds, Delta{Kind: KToolCall, ToolIndex: ev.OutputIndex, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: ev.Delta})
	case "response.completed":
		delta := Delta{Finish: "stop"}
		if ev.Response != nil && ev.Response.Usage != nil {
			u := parseResponsesUsage(ev.Response.Usage)
			delta.Usage = &u
		}
		ds = append(ds, delta, Delta{Done: true})
	case "response.incomplete":
		delta := Delta{Finish: "length"}
		if ev.Response != nil && ev.Response.Usage != nil {
			u := parseResponsesUsage(ev.Response.Usage)
			delta.Usage = &u
		}
		ds = append(ds, delta, Delta{Done: true})
	case "response.failed":
		msg := ""
		if ev.Response != nil && ev.Response.Error != nil {
			msg = ev.Response.Error.Message
		}
		ds = append(ds, Delta{Kind: KServerBlock, Text: msg, Finish: "error"})
	}
	return ds, nil
}

func (d *responsesStreamDecoder) Flush() []Delta { return nil }

type rActiveKind int

const (
	rActiveNone rActiveKind = iota
	rActiveText
	rActiveThink
	rActiveTool
)

type responsesStreamEncoder struct {
	seq           int
	created       bool
	nextOutIdx    int
	active        rActiveKind
	activeOutIdx  int
	activeToolIdx int
	activeToolID  string
	activeToolNm  string
	itemBuf       strings.Builder
	pendingFinish string
	pendingUsage  *Usage
	finished      bool
	errored       bool
}

func newResponsesStreamEncoder() streamEncoder { return &responsesStreamEncoder{} }

func (e *responsesStreamEncoder) writeEvent(buf *bytes.Buffer, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteString("\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	e.seq++
	return nil
}

func (e *responsesStreamEncoder) ensureCreated(buf *bytes.Buffer) error {
	if e.created {
		return nil
	}
	e.created = true
	ev := struct {
		Type           string `json:"type"`
		SequenceNumber int    `json:"sequence_number"`
		Response       struct {
			ID     string `json:"id"`
			Object string `json:"object"`
			Status string `json:"status"`
		} `json:"response"`
	}{Type: "response.created", SequenceNumber: e.seq}
	ev.Response.ID = "resp_1"
	ev.Response.Object = "response"
	ev.Response.Status = "in_progress"
	return e.writeEvent(buf, "response.created", ev)
}

func (e *responsesStreamEncoder) closeActive(buf *bytes.Buffer) error {
	switch e.active {
	case rActiveNone:
		return nil
	case rActiveText:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		if err := e.writeEvent(buf, "response.output_text.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			ContentIndex   int    `json:"content_index"`
			Text           string `json:"text"`
		}{Type: "response.output_text.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Text: txt}); err != nil {
			return err
		}
		if err := e.writeEvent(buf, "response.content_part.done", struct {
			Type           string       `json:"type"`
			SequenceNumber int          `json:"sequence_number"`
			OutputIndex    int          `json:"output_index"`
			ContentIndex   int          `json:"content_index"`
			Part           rContentPart `json:"part"`
		}{Type: "response.content_part.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Part: rContentPart{Type: "output_text", Text: txt}}); err != nil {
			return err
		}
		return e.writeEvent(buf, "response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Item: rItem{
			Type:    "message",
			Role:    "assistant",
			Content: mustJSON([]rContentPart{{Type: "output_text", Text: txt}}),
		}})
	case rActiveThink:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		if err := e.writeEvent(buf, "response.reasoning_summary_text.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			SummaryIndex   int    `json:"summary_index"`
			Text           string `json:"text"`
		}{Type: "response.reasoning_summary_text.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Text: txt}); err != nil {
			return err
		}
		return e.writeEvent(buf, "response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Item: rItem{
			Type:    "reasoning",
			Summary: []rSummaryPart{{Type: "summary_text", Text: txt}},
		}})
	case rActiveTool:
		args := e.itemBuf.String()
		if args == "" {
			args = "{}"
		}
		e.itemBuf.Reset()
		e.active = rActiveNone
		if err := e.writeEvent(buf, "response.function_call_arguments.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Arguments      string `json:"arguments"`
		}{Type: "response.function_call_arguments.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Arguments: args}); err != nil {
			return err
		}
		return e.writeEvent(buf, "response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Item: rItem{
			Type:      "function_call",
			CallID:    e.activeToolID,
			Name:      e.activeToolNm,
			Arguments: args,
		}})
	}
	return nil
}

func (e *responsesStreamEncoder) Encode(d Delta) ([]byte, error) {
	var buf bytes.Buffer
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.ensureCreated(&buf); err != nil {
			return nil, err
		}
		if err := e.closeActive(&buf); err != nil {
			return nil, err
		}
		e.errored = true
		ev := struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			Response       struct {
				Status string `json:"status"`
				Error  struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
		}{Type: "response.failed", SequenceNumber: e.seq}
		ev.Response.Status = "failed"
		ev.Response.Error.Message = d.Text
		if err := e.writeEvent(&buf, "response.failed", ev); err != nil {
			return nil, err
		}
	case d.Done:
		if err := e.finishStream(&buf); err != nil {
			return nil, err
		}
	case d.Usage != nil || d.Finish != "":
		if d.Finish != "" {
			e.pendingFinish = d.Finish
		}
		if d.Usage != nil {
			mergeUsage(&e.pendingUsage, d.Usage)
		}
	case d.Kind == KToolCall:
		if err := e.ensureCreated(&buf); err != nil {
			return nil, err
		}
		if e.active != rActiveTool || e.activeToolIdx != d.ToolIndex {
			if err := e.closeActive(&buf); err != nil {
				return nil, err
			}
			e.active = rActiveTool
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			e.activeToolIdx = d.ToolIndex
			e.activeToolID = d.ToolID
			e.activeToolNm = d.ToolName
			ev := struct {
				Type           string `json:"type"`
				SequenceNumber int    `json:"sequence_number"`
				OutputIndex    int    `json:"output_index"`
				Item           rItem  `json:"item"`
			}{
				Type:           "response.output_item.added",
				SequenceNumber: e.seq,
				OutputIndex:    e.activeOutIdx,
				Item:           rItem{Type: "function_call", CallID: d.ToolID, Name: d.ToolName},
			}
			if err := e.writeEvent(&buf, "response.output_item.added", ev); err != nil {
				return nil, err
			}
		} else {
			if d.ToolID != "" {
				e.activeToolID = d.ToolID
			}
			if d.ToolName != "" {
				e.activeToolNm = d.ToolName
			}
		}
		if d.ArgsDelta != "" {
			e.itemBuf.WriteString(d.ArgsDelta)
			ev := struct {
				Type           string `json:"type"`
				SequenceNumber int    `json:"sequence_number"`
				OutputIndex    int    `json:"output_index"`
				Delta          string `json:"delta"`
			}{
				Type:           "response.function_call_arguments.delta",
				SequenceNumber: e.seq,
				OutputIndex:    e.activeOutIdx,
				Delta:          d.ArgsDelta,
			}
			if err := e.writeEvent(&buf, "response.function_call_arguments.delta", ev); err != nil {
				return nil, err
			}
		}
	case d.Kind == KThinking:
		if err := e.ensureCreated(&buf); err != nil {
			return nil, err
		}
		if e.active != rActiveThink {
			if err := e.closeActive(&buf); err != nil {
				return nil, err
			}
			e.active = rActiveThink
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent(&buf, "response.output_item.added", struct {
				Type           string `json:"type"`
				SequenceNumber int    `json:"sequence_number"`
				OutputIndex    int    `json:"output_index"`
				Item           rItem  `json:"item"`
			}{
				Type:           "response.output_item.added",
				SequenceNumber: e.seq,
				OutputIndex:    e.activeOutIdx,
				Item:           rItem{Type: "reasoning"},
			}); err != nil {
				return nil, err
			}
		}
		e.itemBuf.WriteString(d.Text)
		if err := e.writeEvent(&buf, "response.reasoning_summary_text.delta", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			SummaryIndex   int    `json:"summary_index"`
			Delta          string `json:"delta"`
		}{
			Type:           "response.reasoning_summary_text.delta",
			SequenceNumber: e.seq,
			OutputIndex:    e.activeOutIdx,
			Delta:          d.Text,
		}); err != nil {
			return nil, err
		}
	default: // KText
		if err := e.ensureCreated(&buf); err != nil {
			return nil, err
		}
		if e.active != rActiveText {
			if err := e.closeActive(&buf); err != nil {
				return nil, err
			}
			e.active = rActiveText
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent(&buf, "response.output_item.added", struct {
				Type           string `json:"type"`
				SequenceNumber int    `json:"sequence_number"`
				OutputIndex    int    `json:"output_index"`
				Item           rItem  `json:"item"`
			}{
				Type:           "response.output_item.added",
				SequenceNumber: e.seq,
				OutputIndex:    e.activeOutIdx,
				Item:           rItem{Type: "message", Role: "assistant"},
			}); err != nil {
				return nil, err
			}
			if err := e.writeEvent(&buf, "response.content_part.added", struct {
				Type           string       `json:"type"`
				SequenceNumber int          `json:"sequence_number"`
				OutputIndex    int          `json:"output_index"`
				ContentIndex   int          `json:"content_index"`
				Part           rContentPart `json:"part"`
			}{
				Type:           "response.content_part.added",
				SequenceNumber: e.seq,
				OutputIndex:    e.activeOutIdx,
				Part:           rContentPart{Type: "output_text"},
			}); err != nil {
				return nil, err
			}
		}
		e.itemBuf.WriteString(d.Text)
		if err := e.writeEvent(&buf, "response.output_text.delta", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			ContentIndex   int    `json:"content_index"`
			Delta          string `json:"delta"`
		}{
			Type:           "response.output_text.delta",
			SequenceNumber: e.seq,
			OutputIndex:    e.activeOutIdx,
			Delta:          d.Text,
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (e *responsesStreamEncoder) finishStream(buf *bytes.Buffer) error {
	if e.errored || e.finished {
		return nil
	}
	if !e.created && e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	e.finished = true
	if err := e.ensureCreated(buf); err != nil {
		return err
	}
	if err := e.closeActive(buf); err != nil {
		return err
	}
	status := responsesStatusOf(e.pendingFinish)
	evName := "response.completed"
	if status == "incomplete" {
		evName = "response.incomplete"
	}
	ev := struct {
		Type           string `json:"type"`
		SequenceNumber int    `json:"sequence_number"`
		Response       struct {
			ID     string  `json:"id"`
			Object string  `json:"object"`
			Status string  `json:"status"`
			Usage  *rUsage `json:"usage,omitempty"`
		} `json:"response"`
	}{Type: evName, SequenceNumber: e.seq}
	ev.Response.ID = "resp_1"
	ev.Response.Object = "response"
	ev.Response.Status = status
	if e.pendingUsage != nil {
		u := &rUsage{
			InputTokens:  e.pendingUsage.Prompt,
			OutputTokens: e.pendingUsage.Completion,
		}
		if e.pendingUsage.CachedRead > 0 {
			u.InputTokensDetails = &rUsageDetails{CachedTokens: e.pendingUsage.CachedRead}
		}
		ev.Response.Usage = u
	}
	return e.writeEvent(buf, evName, ev)
}

func (e *responsesStreamEncoder) Flush() ([]byte, error) {
	var buf bytes.Buffer
	if err := e.finishStream(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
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
	resp := &Resp{Finish: normFinish(obj.Status)}
	var textBuf, thinkBuf strings.Builder
	for _, it := range obj.Output {
		switch it.Type {
		case "message":
			textBuf.WriteString(cwContentText(it.Content))
		case "reasoning":
			for _, sp := range it.Summary {
				if thinkBuf.Len() > 0 && sp.Text != "" {
					thinkBuf.WriteByte('\n')
				}
				thinkBuf.WriteString(sp.Text)
			}
		case "function_call":
			resp.Calls = append(resp.Calls, ToolCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments})
		}
	}
	resp.Text = textBuf.String()
	resp.Thinking = thinkBuf.String()
	if obj.Usage != nil {
		resp.Usage = parseResponsesUsage(obj.Usage)
	}
	return resp, nil
}
