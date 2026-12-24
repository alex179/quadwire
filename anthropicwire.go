package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Anthropic Messages wire codec.

type aImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

type aBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	Thinking     string          `json:"thinking,omitempty"`
	Signature    string          `json:"signature,omitempty"`
	Data         string          `json:"data,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      json.RawMessage `json:"content,omitempty"`
	IsError      bool            `json:"is_error,omitempty"`
	Source       *aImageSource   `json:"source,omitempty"`
	CacheControl json.RawMessage `json:"cache_control,omitempty"`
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

// Single-pass output structs used by buildAnthropic to avoid double JSON encoding.
type aOutBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	Thinking     string          `json:"thinking,omitempty"`
	Signature    string          `json:"signature,omitempty"`
	Data         string          `json:"data,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      any             `json:"content,omitempty"`
	IsError      bool            `json:"is_error,omitempty"`
	Source       *aImageSource   `json:"source,omitempty"`
	CacheControl json.RawMessage `json:"cache_control,omitempty"`
}

type aOutMsg struct {
	Role    string      `json:"role"`
	Content []aOutBlock `json:"content"`
}

type aOutReq struct {
	Model         string          `json:"model"`
	System        []aOutBlock     `json:"system,omitempty"`
	Messages      []aOutMsg       `json:"messages"`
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
		Signature   string `json:"signature"`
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

func parseAnthropicImageSource(src *aImageSource) *ImagePart {
	if src == nil {
		return nil
	}
	switch src.Type {
	case "base64":
		return &ImagePart{MimeType: src.MediaType, Data: src.Data}
	case "url":
		return &ImagePart{URL: src.URL, MimeType: src.MediaType}
	}
	return nil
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
						req.System = append(req.System, Part{Kind: KText, Text: b.Text, CacheControl: b.CacheControl})
					}
				}
			}
		}
	}
	if len(r.Tools) > 0 {
		req.Tools = make([]Tool, 0, len(r.Tools))
		for _, t := range r.Tools {
			req.Tools = append(req.Tools, Tool{Name: t.Name, Description: t.Description, Schema: t.InputSchema})
		}
	}
	req.Messages = make([]Message, 0, len(r.Messages))
	for _, m := range r.Messages {
		var blocks []aBlock
		if json.Unmarshal(m.Content, &blocks) != nil {
			var s string
			if json.Unmarshal(m.Content, &s) == nil && s != "" {
				req.Messages = append(req.Messages, Message{Role: m.Role, Parts: []Part{{Kind: KText, Text: s}}})
			}
			continue
		}
		msg := Message{Role: m.Role, Parts: make([]Part, 0, len(blocks))}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: b.Text, CacheControl: b.CacheControl})
			case "image":
				if img := parseAnthropicImageSource(b.Source); img != nil {
					msg.Parts = append(msg.Parts, Part{Kind: KImage, Image: img, CacheControl: b.CacheControl})
				}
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
				var sub []aBlock
				if json.Unmarshal(b.Content, &sub) == nil {
					var textBuf strings.Builder
					var imgs []*ImagePart
					for _, sb := range sub {
						switch sb.Type {
						case "text":
							textBuf.WriteString(sb.Text)
						case "image":
							if img := parseAnthropicImageSource(sb.Source); img != nil {
								imgs = append(imgs, img)
							}
						}
					}
					msg.Parts = append(msg.Parts, Part{
						Kind:         KToolResult,
						Result:       ToolResult{ID: b.ToolUseID, Content: textBuf.String(), IsError: b.IsError},
						CacheControl: b.CacheControl,
					})
					for _, img := range imgs {
						msg.Parts = append(msg.Parts, Part{Kind: KImage, Image: img, CacheControl: b.CacheControl})
					}
				} else {
					msg.Parts = append(msg.Parts, Part{
						Kind:         KToolResult,
						Result:       ToolResult{ID: b.ToolUseID, Content: cwContentText(b.Content), IsError: b.IsError},
						CacheControl: b.CacheControl,
					})
				}
			}
		}
		req.Messages = append(req.Messages, msg)
	}
	return req, nil
}

func buildAnthropic(r *Request) ([]byte, error) {
	budget := r.ThinkingBudget
	if budget <= 0 {
		budget = effortToBudget(r.Reasoning)
	}
	if budget <= 0 {
		budget = effortToBudget(r.ThinkingLevel)
	}
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	if budget > 0 && maxTokens <= budget {
		maxTokens = budget + 1024
	}
	out := aOutReq{
		Model:         r.Model,
		Stream:        r.Stream,
		MaxTokens:     maxTokens,
		StopSequences: stopSequencesArray(r.Stop),
		Temperature:   r.Temperature,
		TopP:          r.TopP,
		TopK:          r.TopK,
		Speed:         r.Speed,
	}
	if fmtJSON := buildAnthropicOutputFormat(r); len(fmtJSON) > 0 {
		out.OutputConfig = &struct {
			Format json.RawMessage `json:"format,omitempty"`
		}{Format: fmtJSON}
	}
	if budget > 0 {
		out.Thinking = &aThinking{Type: "enabled", BudgetTokens: budget}
	}
	if r.ToolChoice != nil {
		out.ToolChoice = convertToolChoice(r.ToolChoice, PAnthropic)
	}
	sysBlocks := systemOutBlocks(r.System)
	if len(r.Tools) > 0 {
		out.Tools = make([]aTool, 0, len(r.Tools))
		for _, t := range r.Tools {
			out.Tools = append(out.Tools, aTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
		}
	}

	type roleBlocks struct {
		role   string
		blocks []aOutBlock
	}
	merged := make([]roleBlocks, 0, len(r.Messages))

	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			sysBlocks = append(sysBlocks, systemOutBlocks(m.Parts)...)
			continue
		}
		role := m.Role
		if role == "tool" {
			role = "user"
		}
		blocks := make([]aOutBlock, 0, len(m.Parts))
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if p.Text != "" {
					blocks = append(blocks, aOutBlock{Type: "text", Text: p.Text, CacheControl: p.CacheControl})
				}
			case KImage:
				if p.Image != nil {
					if p.Image.Data != "" {
						mime := p.Image.MimeType
						if mime == "" {
							mime = "image/png"
						}
						blocks = append(blocks, aOutBlock{
							Type:         "image",
							Source:       &aImageSource{Type: "base64", MediaType: mime, Data: p.Image.Data},
							CacheControl: p.CacheControl,
						})
					} else if p.Image.URL != "" {
						blocks = append(blocks, aOutBlock{
							Type:         "image",
							Source:       &aImageSource{Type: "url", URL: p.Image.URL},
							CacheControl: p.CacheControl,
						})
					}
				}
			case KToolResult:
				blocks = append(blocks, aOutBlock{
					Type:         "tool_result",
					ToolUseID:    p.Result.ID,
					Content:      rawOrString(p.Result.Content),
					IsError:      p.Result.IsError,
					CacheControl: p.CacheControl,
				})
			case KThinking:
				sig := ""
				if p.SignedBy == "" || p.SignedBy == PAnthropic {
					sig = p.Signature
				}
				blocks = append(blocks, aOutBlock{Type: "thinking", Thinking: p.Text, Signature: sig})
			case KServerBlock:
				if p.SealedBy == "" || p.SealedBy == PAnthropic {
					blocks = append(blocks, aOutBlock{Type: "redacted_thinking", Data: p.Text})
				}
			case KToolCall:
				blocks = append(blocks, aOutBlock{Type: "tool_use", ID: p.Call.ID, Name: p.Call.Name, Input: validJSONObject(p.Call.Arguments)})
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
		out.System = sysBlocks
	}
	out.Messages = make([]aOutMsg, 0, len(merged))
	for _, mb := range merged {
		out.Messages = append(out.Messages, aOutMsg{Role: mb.role, Content: mb.blocks})
	}
	return json.Marshal(out)
}

func systemOutBlocks(parts []Part) []aOutBlock {
	var blocks []aOutBlock
	for _, p := range parts {
		if p.Kind == KText && p.Text != "" {
			blocks = append(blocks, aOutBlock{Type: "text", Text: p.Text, CacheControl: p.CacheControl})
		}
	}
	return blocks
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

type anthropicStreamDecoder struct {
	ds          []Delta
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
	d.ds = d.ds[:0]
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
				d.ds = append(d.ds, Delta{Kind: KText, Text: ev.Delta.Text})
			case "thinking_delta":
				d.ds = append(d.ds, Delta{Kind: KThinking, Text: ev.Delta.Thinking})
			case "signature_delta":
				d.ds = append(d.ds, Delta{Kind: KThinking, SignatureDelta: ev.Delta.Signature, SignedBy: PAnthropic})
			case "input_json_delta":
				tc := d.toolAt[ev.Index]
				d.toolEmitted[ev.Index] = true
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: ev.Index, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: ev.Delta.PartialJSON})
			}
		}
	case "content_block_stop":
		if tc, ok := d.toolAt[ev.Index]; ok {
			if !d.toolEmitted[ev.Index] {
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: ev.Index, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: "{}"})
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
			d.ds = append(d.ds, delta)
		}
	case "message_stop":
		if d.startUsage != nil && !d.sentUsage {
			cp := *d.startUsage
			d.ds = append(d.ds, Delta{Usage: &cp})
			d.sentUsage = true
		}
		d.ds = append(d.ds, Delta{Done: true})
	}
	if (event == "error" || ev.Type == "error") && ev.Error != nil {
		d.ds = append(d.ds, Delta{Kind: KServerBlock, Text: ev.Error.Message, Finish: "error"})
	}
	return d.ds, nil
}

func (d *anthropicStreamDecoder) Flush() []Delta { return nil }

type anthPendingTool struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

type anthropicStreamEncoder struct {
	buf           bytes.Buffer
	started       bool
	nextIdx       int
	hasOpen       bool
	openKind      Kind
	openToolIdx   int
	openWireIdx   int
	bufferedTools []*anthPendingTool
	pendingFinish string
	pendingUsage  *Usage
	finished      bool
	errored       bool
}

func newAnthropicStreamEncoder() streamEncoder { return &anthropicStreamEncoder{} }

func (e *anthropicStreamEncoder) writeEvent(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	e.buf.WriteString("event: ")
	e.buf.WriteString(name)
	e.buf.WriteString("\ndata: ")
	e.buf.Write(b)
	e.buf.WriteString("\n\n")
	return nil
}

func (e *anthropicStreamEncoder) ensureStarted() error {
	if e.started {
		return nil
	}
	e.started = true
	e.buf.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"stop_reason\":null,\"usage\":{}}}\n\n")
	return nil
}

func (e *anthropicStreamEncoder) flushBufferedTools() {
	if len(e.bufferedTools) == 0 {
		return
	}
	var numBuf [32]byte
	for _, pt := range e.bufferedTools {
		wireIdx := e.nextIdx
		e.nextIdx++
		e.buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(wireIdx), 10))
		e.buf.WriteString(",\"content_block\":{\"type\":\"tool_use\",\"id\":")
		writeJSONString(&e.buf, pt.id)
		e.buf.WriteString(",\"name\":")
		writeJSONString(&e.buf, pt.name)
		e.buf.WriteString(",\"input\":{}}}\n\n")
		if pt.args.Len() > 0 {
			e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(wireIdx), 10))
			e.buf.WriteString(",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":")
			writeJSONString(&e.buf, pt.args.String())
			e.buf.WriteString("}}\n\n")
		}
		e.buf.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(wireIdx), 10))
		e.buf.WriteString("}\n\n")
	}
	clear(e.bufferedTools)
	e.bufferedTools = e.bufferedTools[:0]
}

func (e *anthropicStreamEncoder) closeOpen() error {
	if e.hasOpen {
		e.hasOpen = false
		var numBuf [32]byte
		e.buf.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
		e.buf.WriteString("}\n\n")
	}
	e.flushBufferedTools()
	return nil
}

func (e *anthropicStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	var numBuf [32]byte
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.closeOpen(); err != nil {
			return nil, err
		}
		e.errored = true
		e.buf.WriteString("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":")
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}}\n\n")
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
	case d.Kind == KThinking:
		allowSig := d.SignatureDelta != "" && (d.SignedBy == "" || d.SignedBy == PAnthropic)
		if d.Text == "" && !allowSig {
			return nil, nil
		}
		if err := e.ensureStarted(); err != nil {
			return nil, err
		}
		if !e.hasOpen || e.openKind != KThinking {
			if err := e.closeOpen(); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KThinking
			e.buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\",\"signature\":\"\"}}\n\n")
		}
		if d.Text != "" {
			e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":")
			writeJSONString(&e.buf, d.Text)
			e.buf.WriteString("}}\n\n")
		}
		if allowSig {
			e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"delta\":{\"type\":\"signature_delta\",\"signature\":")
			writeJSONString(&e.buf, d.SignatureDelta)
			e.buf.WriteString("}}\n\n")
		}
	case d.Kind == KToolCall:
		if err := e.ensureStarted(); err != nil {
			return nil, err
		}
		if e.hasOpen && e.openKind == KToolCall && e.openToolIdx != d.ToolIndex {
			var pt *anthPendingTool
			for _, cand := range e.bufferedTools {
				if cand.index == d.ToolIndex {
					pt = cand
					break
				}
			}
			if pt == nil {
				pt = &anthPendingTool{index: d.ToolIndex, id: d.ToolID, name: d.ToolName}
				e.bufferedTools = append(e.bufferedTools, pt)
			} else {
				if d.ToolID != "" {
					pt.id = d.ToolID
				}
				if d.ToolName != "" {
					pt.name = d.ToolName
				}
			}
			if d.ArgsDelta != "" {
				pt.args.WriteString(d.ArgsDelta)
			}
			return nil, nil
		}
		if !e.hasOpen || e.openKind != KToolCall {
			if err := e.closeOpen(); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KToolCall
			e.openToolIdx = d.ToolIndex
			e.buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"content_block\":{\"type\":\"tool_use\",\"id\":")
			writeJSONString(&e.buf, d.ToolID)
			e.buf.WriteString(",\"name\":")
			writeJSONString(&e.buf, d.ToolName)
			e.buf.WriteString(",\"input\":{}}}\n\n")
		}
		if d.ArgsDelta != "" {
			e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":")
			writeJSONString(&e.buf, d.ArgsDelta)
			e.buf.WriteString("}}\n\n")
		}
	default: // KText
		if err := e.ensureStarted(); err != nil {
			return nil, err
		}
		if !e.hasOpen || e.openKind != KText {
			if err := e.closeOpen(); err != nil {
				return nil, err
			}
			e.openWireIdx = e.nextIdx
			e.nextIdx++
			e.hasOpen = true
			e.openKind = KText
			e.buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
			e.buf.WriteString(",\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		}
		e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
		e.buf.WriteString(",\"delta\":{\"type\":\"text_delta\",\"text\":")
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}}\n\n")
	}
	return e.buf.Bytes(), nil
}

func (e *anthropicStreamEncoder) finishStream() error {
	if e.errored || e.finished {
		return nil
	}
	if !e.started && e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	e.finished = true
	if err := e.ensureStarted(); err != nil {
		return err
	}
	if err := e.closeOpen(); err != nil {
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
	if err := e.writeEvent("message_delta", md); err != nil {
		return err
	}
	return e.writeEvent("message_stop", struct {
		Type string `json:"type"`
	}{Type: "message_stop"})
}

func (e *anthropicStreamEncoder) Flush() ([]byte, error) {
	e.buf.Reset()
	if err := e.finishStream(); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}
