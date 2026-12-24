package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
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
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL json.RawMessage `json:"image_url,omitempty"`
	Detail   string          `json:"detail,omitempty"`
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
	Input              json.RawMessage `json:"input"`
	Tools              []rTool         `json:"tools,omitempty"`
	ToolChoice         any             `json:"tool_choice,omitempty"`
	MaxOutputTokens    *int            `json:"max_output_tokens,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Store              *bool           `json:"store,omitempty"`
	User               string          `json:"user,omitempty"`
	Stream             bool            `json:"stream,omitempty"`
}

// Single-pass output structs used by buildResponses to avoid double JSON encoding.
type rOutContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type rOutItem struct {
	Type      string         `json:"type"`
	Role      string         `json:"role,omitempty"`
	Content   any            `json:"content,omitempty"`
	CallID    string         `json:"call_id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Arguments string         `json:"arguments,omitempty"`
	Output    string         `json:"output,omitempty"`
	Summary   []rSummaryPart `json:"summary,omitempty"`
}

type rOutReq struct {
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
	Input              []rOutItem `json:"input"`
	Tools              []rTool    `json:"tools,omitempty"`
	ToolChoice         any        `json:"tool_choice,omitempty"`
	MaxOutputTokens    *int       `json:"max_output_tokens,omitempty"`
	PreviousResponseID string     `json:"previous_response_id,omitempty"`
	Store              *bool      `json:"store,omitempty"`
	User               string     `json:"user,omitempty"`
	Stream             bool       `json:"stream,omitempty"`
}

type rUsageDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type rOutUsageDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

type rUsage struct {
	InputTokens         int               `json:"input_tokens,omitempty"`
	OutputTokens        int               `json:"output_tokens,omitempty"`
	InputTokensDetails  *rUsageDetails    `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *rOutUsageDetails `json:"output_tokens_details,omitempty"`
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
	if u.OutputTokensDetails != nil {
		out.Reasoning = u.OutputTokensDetails.ReasoningTokens
	}
	return out
}

func parseResponsesContentParts(raw json.RawMessage) []Part {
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
	var parts []rContentPart
	if json.Unmarshal(raw, &parts) == nil {
		var out []Part
		for _, p := range parts {
			switch p.Type {
			case "input_text", "output_text", "text":
				if p.Text != "" {
					out = append(out, Part{Kind: KText, Text: p.Text})
				}
			case "input_image":
				var imgURL string
				if json.Unmarshal(p.ImageURL, &imgURL) != nil {
					var obj struct {
						URL string `json:"url"`
					}
					if json.Unmarshal(p.ImageURL, &obj) == nil {
						imgURL = obj.URL
					}
				}
				if imgURL != "" {
					out = append(out, Part{Kind: KImage, Image: parseImageURL(imgURL, p.Detail)})
				}
			}
		}
		return out
	}
	return nil
}

func parseResponses(body []byte) (*Request, error) {
	var r rReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:              r.Model,
		Stream:             r.Stream,
		ParallelToolCalls:  r.ParallelToolCalls,
		Truncation:         r.Truncation,
		Temperature:        r.Temperature,
		TopP:               r.TopP,
		Metadata:           r.Metadata,
		ToolChoice:         r.ToolChoice,
		PreviousResponseID: r.PreviousResponseID,
		Store:              r.Store,
		User:               r.User,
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
	if len(r.Tools) > 0 {
		req.Tools = make([]Tool, 0, len(r.Tools))
		for _, t := range r.Tools {
			if t.Type == "function" {
				req.Tools = append(req.Tools, Tool{Name: t.Name, Description: t.Description, Schema: t.Parameters})
			}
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
	req.Messages = make([]Message, 0, len(items))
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
			msg := Message{Role: role, Parts: parseResponsesContentParts(it.Content)}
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
	out := rOutReq{
		Model:              r.Model,
		Stream:             r.Stream,
		ParallelToolCalls:  r.ParallelToolCalls,
		Truncation:         r.Truncation,
		Temperature:        r.Temperature,
		TopP:               r.TopP,
		Metadata:           r.Metadata,
		PreviousResponseID: r.PreviousResponseID,
		Store:              r.Store,
		User:               r.User,
	}
	effort := r.Reasoning
	if effort == "" && r.ThinkingLevel != "" {
		effort = normThinkingLevel(r.ThinkingLevel)
	}
	if effort == "" && r.ThinkingBudget > 0 {
		effort = budgetToEffort(r.ThinkingBudget)
	}
	if effort != "" || r.ReasoningSummary != "" {
		out.Reasoning = &rReasoningCfg{Effort: effort, Summary: r.ReasoningSummary}
	}
	fmtJSON := buildResponsesTextFormat(r)
	if len(fmtJSON) > 0 || r.TextVerbosity != "" {
		out.Text = &struct {
			Format    json.RawMessage `json:"format,omitempty"`
			Verbosity string          `json:"verbosity,omitempty"`
		}{Format: fmtJSON, Verbosity: r.TextVerbosity}
	}
	if r.MaxTokens > 0 {
		maxT := r.MaxTokens
		out.MaxOutputTokens = &maxT
	}
	if r.ToolChoice != nil {
		out.ToolChoice = convertToolChoice(r.ToolChoice, PResponses)
	}
	if len(r.Tools) > 0 {
		out.Tools = make([]rTool, 0, len(r.Tools))
		for _, t := range r.Tools {
			out.Tools = append(out.Tools, rTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Schema})
		}
	}
	items := make([]rOutItem, 0, len(r.Messages))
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
				items = append(items, rOutItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
			}
		default:
			var calls []rOutItem
			var think []rSummaryPart
			var cparts []rOutContentPart
			var hasImage bool
			var textBuf strings.Builder
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					textBuf.WriteString(p.Text)
					if p.Text != "" {
						cparts = append(cparts, rOutContentPart{Type: "input_text", Text: p.Text})
					}
				case KImage:
					if p.Image != nil {
						if uri := p.Image.DataURI(); uri != "" {
							hasImage = true
							cparts = append(cparts, rOutContentPart{
								Type:     "input_image",
								ImageURL: uri,
								Detail:   p.Image.Detail,
							})
						}
					}
				case KToolCall:
					calls = append(calls, rOutItem{Type: "function_call", CallID: p.Call.ID, Name: p.Call.Name, Arguments: p.Call.Arguments})
				case KToolResult:
					items = append(items, rOutItem{Type: "function_call_output", CallID: p.Result.ID, Output: p.Result.Content})
				case KThinking:
					if p.Text != "" {
						think = append(think, rSummaryPart{Type: "summary_text", Text: p.Text})
					}
				}
			}
			if len(think) > 0 {
				items = append(items, rOutItem{Type: "reasoning", Summary: think})
			}
			if hasImage {
				items = append(items, rOutItem{Type: "message", Role: m.Role, Content: cparts})
			} else if textBuf.Len() > 0 {
				items = append(items, rOutItem{Type: "message", Role: m.Role, Content: textBuf.String()})
			}
			items = append(items, calls...)
		}
	}
	out.Instructions = instBuf.String()
	out.Input = items
	return json.Marshal(out)
}

type responsesStreamDecoder struct {
	ds     []Delta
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
	d.ds = d.ds[:0]
	switch ev.Type {
	case "response.output_item.added":
		if ev.Item != nil && ev.Item.Type == "function_call" {
			d.toolAt[ev.OutputIndex] = ToolCall{ID: ev.Item.CallID, Name: ev.Item.Name}
			d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: ev.OutputIndex, ToolID: ev.Item.CallID, ToolName: ev.Item.Name})
		}
	case "response.output_text.delta":
		d.ds = append(d.ds, Delta{Kind: KText, Text: ev.Delta})
	case "response.reasoning_summary_text.delta":
		d.ds = append(d.ds, Delta{Kind: KThinking, Text: ev.Delta})
	case "response.function_call_arguments.delta":
		tc := d.toolAt[ev.OutputIndex]
		d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: ev.OutputIndex, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: ev.Delta})
	case "response.completed":
		delta := Delta{Finish: "stop"}
		if ev.Response != nil && ev.Response.Usage != nil {
			u := parseResponsesUsage(ev.Response.Usage)
			delta.Usage = &u
		}
		d.ds = append(d.ds, delta, Delta{Done: true})
	case "response.incomplete":
		delta := Delta{Finish: "length"}
		if ev.Response != nil && ev.Response.Usage != nil {
			u := parseResponsesUsage(ev.Response.Usage)
			delta.Usage = &u
		}
		d.ds = append(d.ds, delta, Delta{Done: true})
	case "response.failed":
		msg := ""
		if ev.Response != nil && ev.Response.Error != nil {
			msg = ev.Response.Error.Message
		}
		d.ds = append(d.ds, Delta{Kind: KServerBlock, Text: msg, Finish: "error"})
	}
	return d.ds, nil
}

func (d *responsesStreamDecoder) Flush() []Delta { return nil }

type rActiveKind int

const (
	rActiveNone rActiveKind = iota
	rActiveText
	rActiveThink
)

type rOpenTool struct {
	outIdx int
	id     string
	name   string
	args   strings.Builder
}

type responsesStreamEncoder struct {
	buf            bytes.Buffer
	seq            int
	created        bool
	nextOutIdx     int
	active         rActiveKind
	activeOutIdx   int
	itemBuf        strings.Builder
	openTools      map[int]*rOpenTool
	openToolOrder  []int
	completedItems []rItem
	pendingFinish  string
	pendingUsage   *Usage
	finished       bool
	errored        bool
}

func newResponsesStreamEncoder() streamEncoder { return &responsesStreamEncoder{} }

func (e *responsesStreamEncoder) writeEvent(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	e.buf.WriteString("event: ")
	e.buf.WriteString(name)
	e.buf.WriteString("\ndata: ")
	e.buf.Write(b)
	e.buf.WriteString("\n\n")
	e.seq++
	return nil
}

func (e *responsesStreamEncoder) ensureCreated() error {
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
	return e.writeEvent("response.created", ev)
}

func (e *responsesStreamEncoder) closeActiveTextOrThink() error {
	switch e.active {
	case rActiveNone:
		return nil
	case rActiveText:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{
			Type:    "message",
			Role:    "assistant",
			Content: mustJSON([]rContentPart{{Type: "output_text", Text: txt}}),
		}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.output_text.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			ContentIndex   int    `json:"content_index"`
			Text           string `json:"text"`
		}{Type: "response.output_text.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Text: txt}); err != nil {
			return err
		}
		if err := e.writeEvent("response.content_part.done", struct {
			Type           string       `json:"type"`
			SequenceNumber int          `json:"sequence_number"`
			OutputIndex    int          `json:"output_index"`
			ContentIndex   int          `json:"content_index"`
			Part           rContentPart `json:"part"`
		}{Type: "response.content_part.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Part: rContentPart{Type: "output_text", Text: txt}}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Item: item})
	case rActiveThink:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{
			Type:    "reasoning",
			Summary: []rSummaryPart{{Type: "summary_text", Text: txt}},
		}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.reasoning_summary_text.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			SummaryIndex   int    `json:"summary_index"`
			Text           string `json:"text"`
		}{Type: "response.reasoning_summary_text.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Text: txt}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: e.activeOutIdx, Item: item})
	}
	return nil
}

func (e *responsesStreamEncoder) closeOpenTools() error {
	if len(e.openToolOrder) == 0 {
		return nil
	}
	for _, toolIdx := range e.openToolOrder {
		ot := e.openTools[toolIdx]
		if ot == nil {
			continue
		}
		args := ot.args.String()
		if args == "" {
			args = "{}"
		}
		item := rItem{
			Type:      "function_call",
			CallID:    ot.id,
			Name:      ot.name,
			Arguments: args,
		}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.function_call_arguments.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Arguments      string `json:"arguments"`
		}{Type: "response.function_call_arguments.done", SequenceNumber: e.seq, OutputIndex: ot.outIdx, Arguments: args}); err != nil {
			return err
		}
		if err := e.writeEvent("response.output_item.done", struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
			OutputIndex    int    `json:"output_index"`
			Item           rItem  `json:"item"`
		}{Type: "response.output_item.done", SequenceNumber: e.seq, OutputIndex: ot.outIdx, Item: item}); err != nil {
			return err
		}
	}
	clear(e.openTools)
	e.openToolOrder = e.openToolOrder[:0]
	return nil
}

func (e *responsesStreamEncoder) closeActive() error {
	if err := e.closeActiveTextOrThink(); err != nil {
		return err
	}
	return e.closeOpenTools()
}

func (e *responsesStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if err := e.closeActive(); err != nil {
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
		if err := e.writeEvent("response.failed", ev); err != nil {
			return nil, err
		}
	case d.Done:
		if err := e.finishStream(); err != nil {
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
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if err := e.closeActiveTextOrThink(); err != nil {
			return nil, err
		}
		if e.openTools == nil {
			e.openTools = make(map[int]*rOpenTool)
		}
		ot := e.openTools[d.ToolIndex]
		if ot == nil {
			ot = &rOpenTool{
				outIdx: e.nextOutIdx,
				id:     d.ToolID,
				name:   d.ToolName,
			}
			e.nextOutIdx++
			e.openTools[d.ToolIndex] = ot
			e.openToolOrder = append(e.openToolOrder, d.ToolIndex)
			ev := struct {
				Type           string `json:"type"`
				SequenceNumber int    `json:"sequence_number"`
				OutputIndex    int    `json:"output_index"`
				Item           rItem  `json:"item"`
			}{
				Type:           "response.output_item.added",
				SequenceNumber: e.seq,
				OutputIndex:    ot.outIdx,
				Item:           rItem{Type: "function_call", CallID: d.ToolID, Name: d.ToolName},
			}
			if err := e.writeEvent("response.output_item.added", ev); err != nil {
				return nil, err
			}
		} else {
			if d.ToolID != "" {
				ot.id = d.ToolID
			}
			if d.ToolName != "" {
				ot.name = d.ToolName
			}
		}
		if d.ArgsDelta != "" {
			ot.args.WriteString(d.ArgsDelta)
			var numBuf [32]byte
			e.buf.WriteString("event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"sequence_number\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.seq), 10))
			e.buf.WriteString(",\"output_index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(ot.outIdx), 10))
			e.buf.WriteString(",\"delta\":")
			writeJSONString(&e.buf, d.ArgsDelta)
			e.buf.WriteString("}\n\n")
			e.seq++
		}
	case d.Kind == KThinking:
		if d.Text == "" && d.SignatureDelta != "" {
			return nil, nil
		}
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if e.active != rActiveThink {
			if err := e.closeActive(); err != nil {
				return nil, err
			}
			e.active = rActiveThink
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent("response.output_item.added", struct {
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
		var numBuf [32]byte
		e.buf.WriteString("event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"sequence_number\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.seq), 10))
		e.buf.WriteString(",\"output_index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.activeOutIdx), 10))
		e.buf.WriteString(",\"summary_index\":0,\"delta\":")
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}\n\n")
		e.seq++
	default: // KText
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if e.active != rActiveText {
			if err := e.closeActive(); err != nil {
				return nil, err
			}
			e.active = rActiveText
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent("response.output_item.added", struct {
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
			if err := e.writeEvent("response.content_part.added", struct {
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
		var numBuf [32]byte
		e.buf.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.seq), 10))
		e.buf.WriteString(",\"output_index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.activeOutIdx), 10))
		e.buf.WriteString(",\"content_index\":0,\"delta\":")
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}\n\n")
		e.seq++
	}
	return e.buf.Bytes(), nil
}

func (e *responsesStreamEncoder) finishStream() error {
	if e.errored || e.finished {
		return nil
	}
	if !e.created && e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	e.finished = true
	if err := e.ensureCreated(); err != nil {
		return err
	}
	if err := e.closeActive(); err != nil {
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
			Output []rItem `json:"output,omitempty"`
			Usage  *rUsage `json:"usage,omitempty"`
		} `json:"response"`
	}{Type: evName, SequenceNumber: e.seq}
	ev.Response.ID = "resp_1"
	ev.Response.Object = "response"
	ev.Response.Status = status
	ev.Response.Output = e.completedItems
	if e.pendingUsage != nil {
		u := &rUsage{
			InputTokens:  e.pendingUsage.Prompt,
			OutputTokens: e.pendingUsage.Completion,
		}
		if e.pendingUsage.CachedRead > 0 {
			u.InputTokensDetails = &rUsageDetails{CachedTokens: e.pendingUsage.CachedRead}
		}
		if e.pendingUsage.Reasoning > 0 {
			u.OutputTokensDetails = &rOutUsageDetails{ReasoningTokens: e.pendingUsage.Reasoning}
		}
		ev.Response.Usage = u
	}
	return e.writeEvent(evName, ev)
}

func (e *responsesStreamEncoder) Flush() ([]byte, error) {
	e.buf.Reset()
	if err := e.finishStream(); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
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
