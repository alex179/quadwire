package quadwire

import (
	"bytes"
	"encoding/json"
)

// Anthropic Messages wire codec.

type aBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Data      string          `json:"data,omitempty"`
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

type aThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

type aReq struct {
	Model         string          `json:"model"`
	System        json.RawMessage `json:"system,omitempty"`
	Messages      []aMsg          `json:"messages"`
	Tools         []aTool         `json:"tools,omitempty"`
	ToolChoice    any             `json:"tool_choice,omitempty"`
	Thinking      *aThinking      `json:"thinking,omitempty"`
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

type aStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		ID    string  `json:"id"`
		Usage *aUsage `json:"usage"`
	} `json:"message,omitempty"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block,omitempty"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta,omitempty"`
	Usage *aUsage `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

func parseAnthropicUsage(u *aUsage) Usage {
	return Usage{
		Prompt:      u.InputTokens,
		Completion:  u.OutputTokens,
		CachedRead:  u.CacheReadInputTokens,
		CachedWrite: u.CacheCreationInputTokens,
		Protocol:    PAnthropic,
		Counted:     true,
	}
}

func parseAnthropic(body []byte) (*Request, error) {
	var r aReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:       r.Model,
		Stream:      r.Stream,
		MaxTokens:   r.MaxTokens,
		Stop:        r.StopSequences,
		Temperature: r.Temperature,
		TopP:        r.TopP,
		TopK:        r.TopK,
		Speed:       r.Speed,
		ToolChoice:  r.ToolChoice,
	}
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
	for _, m := range r.Messages {
		var blocks []aBlock
		if json.Unmarshal(m.Content, &blocks) != nil {
			var s string
			if json.Unmarshal(m.Content, &s) == nil && s != "" {
				req.Messages = append(req.Messages, Message{Role: m.Role, Parts: []Part{{Kind: KText, Text: s}}})
			}
			continue
		}
		msg := Message{Role: m.Role}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: b.Text})
			case "thinking":
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: b.Thinking, Signature: b.Signature, SignedBy: PAnthropic})
			case "redacted_thinking":
				data := b.Data
				if data == "" {
					data = b.Thinking
				}
				msg.Parts = append(msg.Parts, Part{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, Text: data})
			case "tool_use":
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)}})
			case "tool_result":
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: b.ToolUseID, Content: cwContentText(b.Content)}})
			}
		}
		req.Messages = append(req.Messages, msg)
	}
	return req, nil
}

func buildAnthropic(r *Request) ([]byte, error) {
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
		if r.ThinkingBudget >= maxTokens {
			maxTokens = r.ThinkingBudget + 1024
		}
	}
	out := aReq{
		Model:         r.Model,
		Stream:        r.Stream,
		MaxTokens:     maxTokens,
		StopSequences: r.Stop,
		Temperature:   r.Temperature,
		TopP:          r.TopP,
		TopK:          r.TopK,
		Speed:         r.Speed,
	}
	if len(r.OutputFormat) > 0 {
		out.OutputConfig = &struct {
			Format json.RawMessage `json:"format,omitempty"`
		}{Format: r.OutputFormat}
	}
	if r.ThinkingBudget > 0 {
		out.Thinking = &aThinking{Type: "enabled", BudgetTokens: r.ThinkingBudget}
	}
	if r.ToolChoice != nil {
		out.ToolChoice = convertToolChoice(r.ToolChoice, PAnthropic)
	}
	sysBlocks := systemBlocks(r.System)
	for _, t := range r.Tools {
		out.Tools = append(out.Tools, aTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}

	type roleBlocks struct {
		role   string
		blocks []aBlock
	}
	var merged []roleBlocks

	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			sysBlocks = append(sysBlocks, systemBlocks(m.Parts)...)
			continue
		}
		role := m.Role
		if role == "tool" {
			role = "user"
		}
		var blocks []aBlock
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if p.Text != "" {
					blocks = append(blocks, aBlock{Type: "text", Text: p.Text})
				}
			case KToolResult:
				blocks = append(blocks, aBlock{Type: "tool_result", ToolUseID: p.Result.ID, Content: marshalJSONString(p.Result.Content)})
			case KThinking:
				sig := ""
				if p.SignedBy == "" || p.SignedBy == PAnthropic {
					sig = p.Signature
				}
				blocks = append(blocks, aBlock{Type: "thinking", Thinking: p.Text, Signature: sig})
			case KServerBlock:
				if p.SealedBy == "" || p.SealedBy == PAnthropic {
					blocks = append(blocks, aBlock{Type: "redacted_thinking", Data: p.Text})
				}
			case KToolCall:
				blocks = append(blocks, aBlock{Type: "tool_use", ID: p.Call.ID, Name: p.Call.Name, Input: validJSONObject(p.Call.Arguments)})
			}
		}
		if len(blocks) == 0 {
			continue
		}
		if n := len(merged); n > 0 && merged[n-1].role == role {
			merged[n-1].blocks = append(merged[n-1].blocks, blocks...)
		} else {
			merged = append(merged, roleBlocks{role: role, blocks: blocks})
		}
	}
	if len(sysBlocks) > 0 {
		out.System = mustJSON(sysBlocks)
	}
	for _, mb := range merged {
		out.Messages = append(out.Messages, aMsg{Role: mb.role, Content: mustJSON(mb.blocks)})
	}
	return json.Marshal(out)
}

func systemBlocks(parts []Part) []aBlock {
	var blocks []aBlock
	for _, p := range parts {
		if p.Kind == KText && p.Text != "" {
			blocks = append(blocks, aBlock{Type: "text", Text: p.Text})
		}
	}
	return blocks
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

type anthropicStreamDecoder struct {
	toolAt      map[int]ToolCall
	toolEmitted map[int]bool
	startUsage  *Usage
	sentUsage   bool
}

func newAnthropicStreamDecoder() streamDecoder {
	return &anthropicStreamDecoder{
		toolAt:      map[int]ToolCall{},
		toolEmitted: map[int]bool{},
	}
}

func (d *anthropicStreamDecoder) Feed(event string, data []byte) ([]Delta, error) {
	var ev aStreamEvent
	if json.Unmarshal(data, &ev) != nil {
		return nil, nil
	}
	var ds []Delta
	switch ev.Type {
	case "message_start":
		if ev.Message != nil && ev.Message.Usage != nil {
			u := parseAnthropicUsage(ev.Message.Usage)
			d.startUsage = &u
		}
	case "content_block_start":
		if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
			d.toolAt[ev.Index] = ToolCall{ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}
			d.toolEmitted[ev.Index] = false
		}
	case "content_block_delta":
		if ev.Delta != nil {
			switch ev.Delta.Type {
			case "text_delta":
				ds = append(ds, Delta{Kind: KText, Text: ev.Delta.Text})
			case "thinking_delta":
				ds = append(ds, Delta{Kind: KThinking, Text: ev.Delta.Thinking})
			case "input_json_delta":
				tc := d.toolAt[ev.Index]
				d.toolEmitted[ev.Index] = true
				ds = append(ds, Delta{Kind: KToolCall, ToolIndex: ev.Index, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: ev.Delta.PartialJSON})
			}
		}
	case "content_block_stop":
		if tc, ok := d.toolAt[ev.Index]; ok {
			if !d.toolEmitted[ev.Index] {
				ds = append(ds, Delta{Kind: KToolCall, ToolIndex: ev.Index, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: "{}"})
			}
			delete(d.toolAt, ev.Index)
			delete(d.toolEmitted, ev.Index)
		}
	case "message_delta":
		delta := Delta{}
		if ev.Delta != nil && ev.Delta.StopReason != "" {
			delta.Finish = normFinish(ev.Delta.StopReason)
		}
		var u *Usage
		if d.startUsage != nil {
			cp := *d.startUsage
			u = &cp
		}
		if ev.Usage != nil {
			eu := parseAnthropicUsage(ev.Usage)
			mergeUsage(&u, &eu)
		}
		if u != nil {
			delta.Usage = u
			d.sentUsage = true
		}
		if delta.Finish != "" || delta.Usage != nil {
			ds = append(ds, delta)
		}
	case "message_stop":
		if d.startUsage != nil && !d.sentUsage {
			cp := *d.startUsage
			ds = append(ds, Delta{Usage: &cp})
			d.sentUsage = true
		}
		ds = append(ds, Delta{Done: true})
	}
	if (event == "error" || ev.Type == "error") && ev.Error != nil {
		ds = append(ds, Delta{Kind: KServerBlock, Text: ev.Error.Message, Finish: "error"})
	}
	return ds, nil
}

func (d *anthropicStreamDecoder) Flush() []Delta { return nil }

type anthropicStreamEncoder struct {
	started       bool
	nextIdx       int
	hasOpen       bool
	openKind      Kind
	openToolIdx   int
	openWireIdx   int
	pendingFinish string
	pendingUsage  *Usage
	finished      bool
	errored       bool
}

func newAnthropicStreamEncoder() streamEncoder { return &anthropicStreamEncoder{} }

func (e *anthropicStreamEncoder) writeEvent(buf *bytes.Buffer, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteString("\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	return nil
}

func (e *anthropicStreamEncoder) ensureStarted(buf *bytes.Buffer) error {
	if e.started {
		return nil
	}
	e.started = true
	msg := struct {
		Type    string `json:"type"`
		Message struct {
			ID         string  `json:"id"`
			Type       string  `json:"type"`
			Role       string  `json:"role"`
			Content    []any   `json:"content"`
			StopReason *string `json:"stop_reason"`
			Usage      aUsage  `json:"usage"`
		} `json:"message"`
	}{Type: "message_start"}
	msg.Message.ID = "msg_1"
	msg.Message.Type = "message"
	msg.Message.Role = "assistant"
	msg.Message.Content = []any{}
	return e.writeEvent(buf, "message_start", msg)
}

func (e *anthropicStreamEncoder) closeOpen(buf *bytes.Buffer) error {
	if !e.hasOpen {
		return nil
	}
	e.hasOpen = false
	return e.writeEvent(buf, "content_block_stop", struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
	}{Type: "content_block_stop", Index: e.openWireIdx})
}

func (e *anthropicStreamEncoder) Encode(d Delta) ([]byte, error) {
	var buf bytes.Buffer
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.closeOpen(&buf); err != nil {
			return nil, err
		}
		e.errored = true
		errObj := struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}{Type: "error"}
		errObj.Error.Type = "invalid_request_error"
		errObj.Error.Message = d.Text
		if err := e.writeEvent(&buf, "error", errObj); err != nil {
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
	case d.Kind == KThinking:
		if err := e.ensureStarted(&buf); err != nil {
			return nil, err
		}
		if !e.hasOpen || e.openKind != KThinking {
			if err := e.closeOpen(&buf); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KThinking
			start := struct {
				Type         string `json:"type"`
				Index        int    `json:"index"`
				ContentBlock struct {
					Type      string `json:"type"`
					Thinking  string `json:"thinking"`
					Signature string `json:"signature"`
				} `json:"content_block"`
			}{Type: "content_block_start", Index: e.openWireIdx}
			start.ContentBlock.Type = "thinking"
			if err := e.writeEvent(&buf, "content_block_start", start); err != nil {
				return nil, err
			}
		}
		delta := struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Delta struct {
				Type     string `json:"type"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		}{Type: "content_block_delta", Index: e.openWireIdx}
		delta.Delta.Type = "thinking_delta"
		delta.Delta.Thinking = d.Text
		if err := e.writeEvent(&buf, "content_block_delta", delta); err != nil {
			return nil, err
		}
	case d.Kind == KToolCall:
		if err := e.ensureStarted(&buf); err != nil {
			return nil, err
		}
		if !e.hasOpen || e.openKind != KToolCall || e.openToolIdx != d.ToolIndex {
			if err := e.closeOpen(&buf); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KToolCall
			e.openToolIdx = d.ToolIndex
			start := struct {
				Type         string `json:"type"`
				Index        int    `json:"index"`
				ContentBlock struct {
					Type  string   `json:"type"`
					ID    string   `json:"id"`
					Name  string   `json:"name"`
					Input struct{} `json:"input"`
				} `json:"content_block"`
			}{Type: "content_block_start", Index: e.openWireIdx}
			start.ContentBlock.Type = "tool_use"
			start.ContentBlock.ID = d.ToolID
			start.ContentBlock.Name = d.ToolName
			if err := e.writeEvent(&buf, "content_block_start", start); err != nil {
				return nil, err
			}
		}
		if d.ArgsDelta != "" {
			delta := struct {
				Type  string `json:"type"`
				Index int    `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}{Type: "content_block_delta", Index: e.openWireIdx}
			delta.Delta.Type = "input_json_delta"
			delta.Delta.PartialJSON = d.ArgsDelta
			if err := e.writeEvent(&buf, "content_block_delta", delta); err != nil {
				return nil, err
			}
		}
	default: // KText
		if err := e.ensureStarted(&buf); err != nil {
			return nil, err
		}
		if !e.hasOpen || e.openKind != KText {
			if err := e.closeOpen(&buf); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KText
			start := struct {
				Type         string `json:"type"`
				Index        int    `json:"index"`
				ContentBlock struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content_block"`
			}{Type: "content_block_start", Index: e.openWireIdx}
			start.ContentBlock.Type = "text"
			if err := e.writeEvent(&buf, "content_block_start", start); err != nil {
				return nil, err
			}
		}
		delta := struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}{Type: "content_block_delta", Index: e.openWireIdx}
		delta.Delta.Type = "text_delta"
		delta.Delta.Text = d.Text
		if err := e.writeEvent(&buf, "content_block_delta", delta); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (e *anthropicStreamEncoder) finishStream(buf *bytes.Buffer) error {
	if e.errored || e.finished {
		return nil
	}
	if !e.started && e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	e.finished = true
	if err := e.ensureStarted(buf); err != nil {
		return err
	}
	if err := e.closeOpen(buf); err != nil {
		return err
	}
	md := struct {
		Type  string `json:"type"`
		Delta struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
		Usage *aUsage `json:"usage,omitempty"`
	}{Type: "message_delta"}
	md.Delta.StopReason = stopReasonOf(e.pendingFinish)
	if e.pendingUsage != nil {
		md.Usage = &aUsage{
			InputTokens:              e.pendingUsage.Prompt,
			OutputTokens:             e.pendingUsage.Completion,
			CacheReadInputTokens:     e.pendingUsage.CachedRead,
			CacheCreationInputTokens: e.pendingUsage.CachedWrite,
		}
	}
	if err := e.writeEvent(buf, "message_delta", md); err != nil {
		return err
	}
	return e.writeEvent(buf, "message_stop", struct {
		Type string `json:"type"`
	}{Type: "message_stop"})
}

func (e *anthropicStreamEncoder) Flush() ([]byte, error) {
	var buf bytes.Buffer
	if err := e.finishStream(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
