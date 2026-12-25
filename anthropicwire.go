package quadwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Anthropic Messages wire codec.

type aImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
	FileID    string `json:"file_id,omitempty"`
}

type aBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	Title        string          `json:"title,omitempty"`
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
	Citations    json.RawMessage `json:"citations,omitempty"`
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
		Effort string          `json:"effort,omitempty"`
	} `json:"output_config,omitempty"`
	MCPServers        json.RawMessage `json:"mcp_servers,omitempty"`
	Container         string          `json:"container,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	ServiceTier       string          `json:"service_tier,omitempty"`
	ContextManagement json.RawMessage `json:"context_management,omitempty"`
	Speed             string          `json:"speed,omitempty"`
	Stream            bool            `json:"stream,omitempty"`
}

// Single-pass parse structs used by parseAnthropic to avoid intermediate json.RawMessage copies.
type aParseToolContent struct {
	text string
	imgs []*ImagePart
}

func (c *aParseToolContent) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &c.text)
	case '[':
		var sub []aParseBlock
		if err := json.Unmarshal(data, &sub); err != nil {
			return err
		}
		var sb strings.Builder
		for _, b := range sub {
			switch b.Type {
			case "text":
				sb.WriteString(b.Text)
			case "image":
				if img := parseAnthropicImageSource(b.Source); img != nil {
					c.imgs = append(c.imgs, img)
				}
			}
		}
		c.text = sb.String()
	}
	return nil
}

type aParseBlock struct {
	Type         string            `json:"type"`
	Text         string            `json:"text,omitempty"`
	Title        string            `json:"title,omitempty"`
	Thinking     string            `json:"thinking,omitempty"`
	Signature    string            `json:"signature,omitempty"`
	Data         string            `json:"data,omitempty"`
	ID           string            `json:"id,omitempty"`
	Name         string            `json:"name,omitempty"`
	Input        json.RawMessage   `json:"input,omitempty"`
	ToolUseID    string            `json:"tool_use_id,omitempty"`
	Content      aParseToolContent `json:"content,omitempty"`
	IsError      bool              `json:"is_error,omitempty"`
	Source       *aImageSource     `json:"source,omitempty"`
	CacheControl json.RawMessage   `json:"cache_control,omitempty"`
}

type aParseTool struct {
	Type         string          `json:"type,omitempty"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	CacheControl json.RawMessage `json:"cache_control,omitempty"`
	Raw          json.RawMessage `json:"-"`
}

func (t *aParseTool) UnmarshalJSON(data []byte) error {
	type alias aParseTool
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*t = aParseTool(a)
	t.Raw = append([]byte(nil), data...)
	return nil
}

type aThinkingOpt struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type aParseContent struct {
	text   string
	blocks []aParseBlock
	isArr  bool
}

func (c *aParseContent) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &c.text)
	case '[':
		c.isArr = true
		return json.Unmarshal(data, &c.blocks)
	}
	return nil
}

type aParseMsg struct {
	Role    string        `json:"role"`
	Content aParseContent `json:"content"`
}

type aParseReq struct {
	Model         string          `json:"model"`
	System        aParseContent   `json:"system,omitempty"`
	Messages      []aParseMsg     `json:"messages"`
	Tools         []aParseTool    `json:"tools,omitempty"`
	ToolChoice    any             `json:"tool_choice,omitempty"`
	Thinking      *aThinkingOpt   `json:"thinking,omitempty"`
	MaxTokens     int             `json:"max_tokens"`
	StopSequences json.RawMessage `json:"stop_sequences,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	TopK          *int            `json:"top_k,omitempty"`
	OutputConfig  *struct {
		Format json.RawMessage `json:"format,omitempty"`
		Effort string          `json:"effort,omitempty"`
	} `json:"output_config,omitempty"`
	MCPServers        json.RawMessage `json:"mcp_servers,omitempty"`
	Container         string          `json:"container,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	ServiceTier       string          `json:"service_tier,omitempty"`
	ContextManagement json.RawMessage `json:"context_management,omitempty"`
	Speed             string          `json:"speed,omitempty"`
	Stream            bool            `json:"stream,omitempty"`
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
	var r aParseReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:       r.Model,
		Stream:      r.Stream,
		MaxTokens:         r.MaxTokens,
		Stop:              r.StopSequences,
		Temperature:       r.Temperature,
		TopP:              r.TopP,
		TopK:              r.TopK,
		MCPServers:        r.MCPServers,
		Container:         r.Container,
		Metadata:          r.Metadata,
		ServiceTier:       r.ServiceTier,
		ContextManagement: r.ContextManagement,
		Speed:             r.Speed,
		ToolChoice:        r.ToolChoice,
	}
	if r.OutputConfig != nil {
		req.OutputFormat = r.OutputConfig.Format
		if r.OutputConfig.Effort != "" {
			req.Reasoning = r.OutputConfig.Effort
		}
	}
	if r.Thinking != nil {
		req.ThinkingBudget = r.Thinking.BudgetTokens
		switch r.Thinking.Type {
		case "enabled":
			tr := true
			req.ThinkingEnabled = &tr
		case "disabled":
			fa := false
			req.ThinkingEnabled = &fa
		}
	}
	if r.System.isArr {
		for _, b := range r.System.blocks {
			if b.Type == "text" {
				req.System = append(req.System, Part{Kind: KText, Text: b.Text, CacheControl: b.CacheControl})
			}
		}
	} else if r.System.text != "" {
		req.System = append(req.System, Part{Kind: KText, Text: r.System.text})
	}
	if len(r.Tools) > 0 {
		req.Tools = make([]Tool, 0, len(r.Tools))
		for _, t := range r.Tools {
			if t.Type != "" && t.Type != "custom" {
				req.Tools = append(req.Tools, Tool{
					Type:         normBuiltinToolType(t.Type),
					Name:         t.Name,
					Vendor:       PAnthropic,
					Raw:          t.Raw,
					CacheControl: t.CacheControl,
				})
			} else {
				req.Tools = append(req.Tools, Tool{
					Type:         "function",
					Name:         t.Name,
					Description:  t.Description,
					Schema:       t.InputSchema,
					Vendor:       PAnthropic,
					Raw:          t.Raw,
					CacheControl: t.CacheControl,
				})
			}
		}
	}
	req.Messages = make([]Message, 0, len(r.Messages))
	for _, m := range r.Messages {
		if !m.Content.isArr {
			if m.Content.text != "" {
				req.Messages = append(req.Messages, Message{Role: m.Role, Parts: []Part{{Kind: KText, Text: m.Content.text}}})
			}
			continue
		}
		msg := Message{Role: m.Role, Parts: make([]Part, 0, len(m.Content.blocks))}
		for _, b := range m.Content.blocks {
			switch b.Type {
			case "text":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: b.Text, CacheControl: b.CacheControl})
			case "image":
				if img := parseAnthropicImageSource(b.Source); img != nil {
					msg.Parts = append(msg.Parts, Part{Kind: KImage, Image: img, CacheControl: b.CacheControl})
				}
			case "document":
				if b.Source != nil && (b.Source.Data != "" || b.Source.URL != "" || b.Source.FileID != "") {
					mime := b.Source.MediaType
					if mime == "" {
						mime = "application/pdf"
					}
					msg.Parts = append(msg.Parts, Part{
						Kind: KMedia,
						Media: &MediaPart{
							MediaType: "document",
							MimeType:  mime,
							Data:      b.Source.Data,
							URL:       b.Source.URL,
							FileID:    b.Source.FileID,
							Filename:  b.Title,
						},
						CacheControl: b.CacheControl,
					})
				}
			case "thinking":
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: b.Thinking, Signature: b.Signature, SignedBy: PAnthropic})
			case "redacted_thinking":
				data := b.Data
				if data == "" {
					data = b.Thinking
				}
				msg.Parts = append(msg.Parts, Part{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, Text: data})
			case "server_tool_use", "web_search_tool_result":
				raw, _ := json.Marshal(b)
				msg.Parts = append(msg.Parts, Part{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, ServerType: b.Type, ServerRaw: raw, Text: b.Text})
			case "tool_use":
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)}})
			case "tool_result":
				msg.Parts = append(msg.Parts, Part{
					Kind:         KToolResult,
					Result:       ToolResult{ID: b.ToolUseID, Content: b.Content.text, IsError: b.IsError},
					CacheControl: b.CacheControl,
				})
				for _, img := range b.Content.imgs {
					msg.Parts = append(msg.Parts, Part{Kind: KImage, Image: img, CacheControl: b.CacheControl})
				}
			}
		}
		req.Messages = append(req.Messages, msg)
	}
	return req, nil
}

func anthropicMsgHasBlocks(parts []Part) bool {
	for _, p := range parts {
		switch p.Kind {
		case KText:
			if p.Text != "" {
				return true
			}
		case KImage:
			if p.Image != nil && (p.Image.Data != "" || p.Image.URL != "") {
				return true
			}
		case KMedia:
			if p.Media != nil {
				if p.Media.MediaType == "audio" || p.Media.MediaType == "video" ||
					p.Media.Data != "" || p.Media.URL != "" || p.Media.FileID != "" {
					return true
				}
			}
		case KToolResult, KThinking, KToolCall:
			return true
		case KServerBlock:
			if p.SealedBy == "" || p.SealedBy == PAnthropic {
				return true
			}
		}
	}
	return false
}

func appendAnthropicTextBlock(buf []byte, text string, cacheControl json.RawMessage, first *bool) []byte {
	if !*first {
		buf = append(buf, ',')
	} else {
		*first = false
	}
	buf = append(buf, `{"type":"text"`...)
	if text != "" {
		buf = append(buf, `,"text":`...)
		buf = appendJSONString(buf, text)
	}
	if cc := bytes.TrimSpace(cacheControl); len(cc) > 0 && json.Valid(cc) {
		buf = append(buf, `,"cache_control":`...)
		buf = append(buf, cc...)
	}
	return append(buf, '}')
}

func buildAnthropic(r *Request) ([]byte, error) {
	wantDisabled := r.ThinkingEnabled != nil && !*r.ThinkingEnabled
	budget := 0
	if !wantDisabled {
		budget = r.ThinkingBudget
		if budget <= 0 {
			budget = effortToBudget(r.Reasoning)
		}
		if budget <= 0 {
			budget = effortToBudget(r.ThinkingLevel)
		}
		if budget <= 0 && r.ThinkingEnabled != nil && *r.ThinkingEnabled {
			budget = 2048
		}
	}
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	if budget > 0 && maxTokens <= budget {
		maxTokens = budget + 1024
	}

	buf := make([]byte, 0, estimateBuildBytes(r))
	buf = append(buf, '{')
	first := true
	buf = appendJSONStringField(buf, "model", r.Model, &first)

	// Collect top-level system text blocks plus system/developer messages.
	hasSys := false
	for _, p := range r.System {
		if p.Kind == KText && p.Text != "" {
			hasSys = true
			break
		}
	}
	if !hasSys {
		for _, m := range r.Messages {
			if m.Role == "system" || m.Role == "developer" {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						hasSys = true
						break
					}
				}
				if hasSys {
					break
				}
			}
		}
	}
	if hasSys {
		buf = appendJSONFieldKey(buf, "system", &first)
		buf = append(buf, '[')
		sysFirst := true
		for _, p := range r.System {
			if p.Kind == KText && p.Text != "" {
				buf = appendAnthropicTextBlock(buf, p.Text, p.CacheControl, &sysFirst)
			}
		}
		for _, m := range r.Messages {
			if m.Role == "system" || m.Role == "developer" {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						buf = appendAnthropicTextBlock(buf, p.Text, p.CacheControl, &sysFirst)
					}
				}
			}
		}
		buf = append(buf, ']')
	}

	buf = appendJSONFieldKey(buf, "messages", &first)
	buf = append(buf, '[')
	prevRole := ""
	msgFirst := true
	msgOpen := false
	blockFirst := true
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			continue
		}
		if !anthropicMsgHasBlocks(m.Parts) {
			continue
		}
		role := m.Role
		if role == "tool" {
			role = "user"
		}
		if msgOpen && role != prevRole {
			buf = append(buf, "]}"...)
			msgOpen = false
		}
		if !msgOpen {
			if !msgFirst {
				buf = append(buf, ',')
			} else {
				msgFirst = false
			}
			buf = append(buf, `{"role":`...)
			buf = appendJSONString(buf, role)
			buf = append(buf, `,"content":[`...)
			prevRole = role
			msgOpen = true
			blockFirst = true
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if p.Text != "" {
					buf = appendAnthropicTextBlock(buf, p.Text, p.CacheControl, &blockFirst)
				}
			case KImage:
				if p.Image == nil {
					continue
				}
				if p.Image.Data == "" && p.Image.URL == "" {
					continue
				}
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				buf = append(buf, `{"type":"image","source":{"type":`...)
				if p.Image.Data != "" {
					mime := p.Image.MimeType
					if mime == "" {
						mime = "image/png"
					}
					buf = append(buf, `"base64","media_type":`...)
					buf = appendJSONString(buf, mime)
					buf = append(buf, `,"data":`...)
					buf = appendJSONString(buf, p.Image.Data)
					buf = append(buf, '}')
				} else {
					buf = append(buf, `"url","url":`...)
					buf = appendJSONString(buf, p.Image.URL)
					buf = append(buf, '}')
				}
				if cc := bytes.TrimSpace(p.CacheControl); len(cc) > 0 && json.Valid(cc) {
					buf = append(buf, `,"cache_control":`...)
					buf = append(buf, cc...)
				}
				buf = append(buf, '}')
			case KMedia:
				if p.Media == nil {
					continue
				}
				if p.Media.MediaType == "audio" || p.Media.MediaType == "video" {
					return nil, fmt.Errorf("quadwire: anthropic protocol does not support %s media", p.Media.MediaType)
				}
				if p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "" {
					continue
				}
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				mime := p.Media.MimeType
				if mime == "" {
					mime = "application/pdf"
				}
				buf = append(buf, `{"type":"document","source":{"type":`...)
				switch {
				case p.Media.Data != "":
					buf = append(buf, `"base64","media_type":`...)
					buf = appendJSONString(buf, mime)
					buf = append(buf, `,"data":`...)
					buf = appendJSONString(buf, p.Media.Data)
					buf = append(buf, '}')
				case p.Media.FileID != "":
					buf = append(buf, `"file","file_id":`...)
					buf = appendJSONString(buf, p.Media.FileID)
					buf = append(buf, '}')
				default:
					buf = append(buf, `"url","url":`...)
					buf = appendJSONString(buf, p.Media.URL)
					buf = append(buf, '}')
				}
				if p.Media.Filename != "" {
					buf = append(buf, `,"title":`...)
					buf = appendJSONString(buf, p.Media.Filename)
				}
				if cc := bytes.TrimSpace(p.CacheControl); len(cc) > 0 && json.Valid(cc) {
					buf = append(buf, `,"cache_control":`...)
					buf = append(buf, cc...)
				}
				buf = append(buf, '}')
			case KToolResult:
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				buf = append(buf, `{"type":"tool_result"`...)
				if p.Result.ID != "" {
					buf = append(buf, `,"tool_use_id":`...)
					buf = appendJSONString(buf, p.Result.ID)
				}
				buf = append(buf, `,"content":`...)
				buf = appendJSONString(buf, p.Result.Content)
				if p.Result.IsError {
					buf = append(buf, `,"is_error":true`...)
				}
				if cc := bytes.TrimSpace(p.CacheControl); len(cc) > 0 && json.Valid(cc) {
					buf = append(buf, `,"cache_control":`...)
					buf = append(buf, cc...)
				}
				buf = append(buf, '}')
			case KThinking:
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				sig := ""
				if p.SignedBy == "" || p.SignedBy == PAnthropic {
					sig = p.Signature
				}
				buf = append(buf, `{"type":"thinking"`...)
				if p.Text != "" {
					buf = append(buf, `,"thinking":`...)
					buf = appendJSONString(buf, p.Text)
				}
				if sig != "" {
					buf = append(buf, `,"signature":`...)
					buf = appendJSONString(buf, sig)
				}
				buf = append(buf, '}')
			case KServerBlock:
				if p.SealedBy != "" && p.SealedBy != PAnthropic {
					continue
				}
				if p.ServerType != "" && len(p.ServerRaw) > 0 && json.Valid(bytes.TrimSpace(p.ServerRaw)) {
					if !blockFirst {
						buf = append(buf, ',')
					} else {
						blockFirst = false
					}
					buf = append(buf, bytes.TrimSpace(p.ServerRaw)...)
					continue
				}
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				buf = append(buf, `{"type":"redacted_thinking"`...)
				if p.Text != "" {
					buf = append(buf, `,"data":`...)
					buf = appendJSONString(buf, p.Text)
				}
				buf = append(buf, '}')
			case KToolCall:
				if !blockFirst {
					buf = append(buf, ',')
				} else {
					blockFirst = false
				}
				buf = append(buf, `{"type":"tool_use"`...)
				if p.Call.ID != "" {
					buf = append(buf, `,"id":`...)
					buf = appendJSONString(buf, p.Call.ID)
				}
				if p.Call.Name != "" {
					buf = append(buf, `,"name":`...)
					buf = appendJSONString(buf, p.Call.Name)
				}
				buf = append(buf, `,"input":`...)
				buf = appendJSONValidObject(buf, p.Call.Arguments)
				buf = append(buf, '}')
			}
		}
	}
	if msgOpen {
		buf = append(buf, "]}"...)
	}
	buf = append(buf, ']')

	if len(r.Tools) > 0 {
		toolsStart := len(buf)
		buf = appendJSONFieldKey(buf, "tools", &first)
		buf = append(buf, '[')
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" || tt == "custom" {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"name":`...)
				buf = appendJSONString(buf, t.Name)
				if t.Description != "" {
					buf = append(buf, `,"description":`...)
					buf = appendJSONString(buf, t.Description)
				}
				if sc := bytes.TrimSpace(t.Schema); len(sc) > 0 && json.Valid(sc) {
					buf = append(buf, `,"input_schema":`...)
					buf = append(buf, sc...)
				}
				if cc := bytes.TrimSpace(t.CacheControl); len(cc) > 0 && json.Valid(cc) {
					buf = append(buf, `,"cache_control":`...)
					buf = append(buf, cc...)
				}
				buf = append(buf, '}')
				continue
			}
			if t.Vendor == PAnthropic && len(t.Raw) > 0 && json.Valid(bytes.TrimSpace(t.Raw)) {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, bytes.TrimSpace(t.Raw)...)
				continue
			}
			if normBuiltinToolType(tt) == "web_search" {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"type":"web_search_20250305","name":"web_search"}`...)
			}
		}
		if emittedTools == 0 {
			buf = buf[:toolsStart]
			if len(buf) == 1 {
				first = true
			}
		} else {
			buf = append(buf, ']')
		}
	}
	if r.ToolChoice != nil {
		var err error
		buf, err = appendJSONMarshalField(buf, "tool_choice", convertToolChoice(r.ToolChoice, PAnthropic), &first)
		if err != nil {
			return nil, err
		}
	}
	if wantDisabled {
		buf = appendJSONFieldKey(buf, "thinking", &first)
		buf = append(buf, `{"type":"disabled"}`...)
	} else if budget > 0 {
		buf = appendJSONFieldKey(buf, "thinking", &first)
		buf = append(buf, `{"type":"enabled","budget_tokens":`...)
		buf = strconv.AppendInt(buf, int64(budget), 10)
		buf = append(buf, '}')
	}
	buf = appendJSONIntValField(buf, "max_tokens", maxTokens, &first)
	buf = appendJSONRawField(buf, "stop_sequences", stopSequencesArray(r.Stop), &first)
	var err error
	buf, err = appendJSONFloatField(buf, "temperature", r.Temperature, &first)
	if err != nil {
		return nil, err
	}
	buf, err = appendJSONFloatField(buf, "top_p", r.TopP, &first)
	if err != nil {
		return nil, err
	}
	buf = appendJSONIntField(buf, "top_k", r.TopK, &first)
	fmtJSON := bytes.TrimSpace(buildAnthropicOutputFormat(r))
	if (len(fmtJSON) > 0 && json.Valid(fmtJSON)) || r.Reasoning != "" {
		buf = appendJSONFieldKey(buf, "output_config", &first)
		buf = append(buf, '{')
		ocFirst := true
		if len(fmtJSON) > 0 && json.Valid(fmtJSON) {
			buf = appendJSONFieldKey(buf, "format", &ocFirst)
			buf = append(buf, fmtJSON...)
		}
		if r.Reasoning != "" {
			buf = appendJSONStringField(buf, "effort", r.Reasoning, &ocFirst)
		}
		buf = append(buf, '}')
	}
	buf = appendJSONRawField(buf, "mcp_servers", r.MCPServers, &first)
	if r.Container != "" {
		buf = appendJSONStringField(buf, "container", r.Container, &first)
	}
	buf = appendJSONRawField(buf, "metadata", r.Metadata, &first)
	if r.ServiceTier != "" {
		buf = appendJSONStringField(buf, "service_tier", r.ServiceTier, &first)
	}
	buf = appendJSONRawField(buf, "context_management", r.ContextManagement, &first)
	if r.Speed != "" {
		buf = appendJSONStringField(buf, "speed", r.Speed, &first)
	}
	if r.Stream {
		buf = appendJSONBoolValField(buf, "stream", true, &first)
	}
	buf = append(buf, '}')
	return buf, nil
}

func anthropicAutoBetas(r *Request) []string {
	if r == nil {
		return nil
	}
	seen := make(map[string]struct{}, 4)
	var out []string
	add := func(b string) {
		b = strings.TrimSpace(b)
		if b == "" {
			return
		}
		if _, ok := seen[b]; ok {
			return
		}
		seen[b] = struct{}{}
		out = append(out, b)
	}
	for _, b := range r.AnthropicBetas {
		add(b)
	}
	for _, p := range r.System {
		if len(p.CacheControl) > 0 {
			add("prompt-caching-2024-07-31")
			if bytes.Contains(p.CacheControl, []byte(`"1h"`)) {
				add("extended-cache-ttl-2025-04-11")
			}
		}
	}
	for _, t := range r.Tools {
		if len(t.CacheControl) > 0 {
			add("prompt-caching-2024-07-31")
			if bytes.Contains(t.CacheControl, []byte(`"1h"`)) {
				add("extended-cache-ttl-2025-04-11")
			}
		}
		if normBuiltinToolType(t.Type) == "code_interpreter" {
			add("code-execution-2025-05-22")
		}
	}
	if len(bytes.TrimSpace(r.MCPServers)) > 0 {
		add("mcp-client-2025-04-04")
	}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			if len(p.CacheControl) > 0 {
				add("prompt-caching-2024-07-31")
				if bytes.Contains(p.CacheControl, []byte(`"1h"`)) {
					add("extended-cache-ttl-2025-04-11")
				}
			}
			if p.Kind == KMedia && p.Media != nil {
				if p.Media.MediaType == "document" || strings.Contains(strings.ToLower(p.Media.MimeType), "pdf") {
					add("pdfs-2024-09-25")
				}
				if p.Media.FileID != "" {
					add("files-api-2025-04-14")
				}
			}
		}
	}
	return out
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
		if ev.ContentBlock != nil {
			switch ev.ContentBlock.Type {
			case "tool_use":
				d.toolAt[ev.Index] = ToolCall{ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}
				d.toolEmitted[ev.Index] = false
			case "server_tool_use", "web_search_tool_result", "web_fetch_tool_result",
				"code_execution_tool_result", "mcp_tool_use", "mcp_tool_result":
				d.ds = append(d.ds, Delta{
					Kind:       KServerBlock,
					SignedBy:   PAnthropic,
					ServerType: ev.ContentBlock.Type,
					ServerRaw:  append([]byte(nil), data...),
				})
			}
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
			case "citations_delta":
				d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PAnthropic, ServerType: "citations", ServerRaw: append([]byte(nil), data...)})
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
