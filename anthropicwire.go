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
	return unmarshalKeepRaw(data, &t.Raw, (*alias)(t))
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
		Model:             r.Model,
		Stream:            r.Stream,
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

func appendAnthropicTextBlock(j *jb, text string, cacheControl json.RawMessage) {
	j.elemObj()
	j.kvAlways("type", "text")
	j.kv("text", text)
	j.kvCC(cacheControl)
	j.b = append(j.b, '}')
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

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.kvAlways("model", r.Model)

	hasSys := chatJoinText(r.System) != ""
	if !hasSys {
		for _, m := range r.Messages {
			if (m.Role == "system" || m.Role == "developer") && chatJoinText(m.Parts) != "" {
				hasSys = true
				break
			}
		}
	}
	if hasSys {
		j.openArr("system")
		for _, p := range r.System {
			if p.Kind == KText && p.Text != "" {
				appendAnthropicTextBlock(&j, p.Text, p.CacheControl)
			}
		}
		for _, m := range r.Messages {
			if m.Role == "system" || m.Role == "developer" {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						appendAnthropicTextBlock(&j, p.Text, p.CacheControl)
					}
				}
			}
		}
		j.b = append(j.b, ']')
	}

	j.openArr("messages")
	prevRole := ""
	msgOpen := false
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" || !anthropicMsgHasBlocks(m.Parts) {
			continue
		}
		role := m.Role
		if role == "tool" {
			role = "user"
		}
		if msgOpen && role != prevRole {
			j.b = append(j.b, "]}"...)
			msgOpen = false
		}
		if !msgOpen {
			j.elemObj()
			j.kvAlways("role", role)
			j.openArr("content")
			prevRole = role
			msgOpen = true
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if p.Text != "" {
					appendAnthropicTextBlock(&j, p.Text, p.CacheControl)
				}
			case KImage:
				if p.Image == nil || (p.Image.Data == "" && p.Image.URL == "") {
					continue
				}
				j.elemObj()
				j.kvAlways("type", "image")
				j.openObj("source")
				if p.Image.Data != "" {
					mime := p.Image.MimeType
					if mime == "" {
						mime = "image/png"
					}
					j.kvAlways("type", "base64")
					j.kvAlways("media_type", mime)
					j.kvAlways("data", p.Image.Data)
				} else {
					j.kvAlways("type", "url")
					j.kvAlways("url", p.Image.URL)
				}
				j.b = append(j.b, '}')
				j.kvCC(p.CacheControl)
				j.b = append(j.b, '}')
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
				mime := p.Media.MimeType
				if mime == "" {
					mime = "application/pdf"
				}
				j.elemObj()
				j.kvAlways("type", "document")
				j.openObj("source")
				switch {
				case p.Media.Data != "":
					j.kvAlways("type", "base64")
					j.kvAlways("media_type", mime)
					j.kvAlways("data", p.Media.Data)
				case p.Media.FileID != "":
					j.kvAlways("type", "file")
					j.kvAlways("file_id", p.Media.FileID)
				default:
					j.kvAlways("type", "url")
					j.kvAlways("url", p.Media.URL)
				}
				j.b = append(j.b, '}')
				j.kv("title", p.Media.Filename)
				j.kvCC(p.CacheControl)
				j.b = append(j.b, '}')
			case KToolResult:
				j.elemObj()
				j.kvAlways("type", "tool_result")
				j.kv("tool_use_id", p.Result.ID)
				j.kvAlways("content", p.Result.Content)
				if p.Result.IsError {
					j.kvBool("is_error", true)
				}
				j.kvCC(p.CacheControl)
				j.b = append(j.b, '}')
			case KThinking:
				j.elemObj()
				j.kvAlways("type", "thinking")
				j.kv("thinking", p.Text)
				if p.SignedBy == "" || p.SignedBy == PAnthropic {
					j.kv("signature", p.Signature)
				}
				j.b = append(j.b, '}')
			case KServerBlock:
				if p.SealedBy != "" && p.SealedBy != PAnthropic {
					continue
				}
				if raw := bytes.TrimSpace(p.ServerRaw); p.ServerType != "" && len(raw) > 0 && json.Valid(raw) {
					j.elem()
					j.b = append(j.b, raw...)
					continue
				}
				j.elemObj()
				j.kvAlways("type", "redacted_thinking")
				j.kv("data", p.Text)
				j.b = append(j.b, '}')
			case KToolCall:
				j.elemObj()
				j.kvAlways("type", "tool_use")
				j.kv("id", p.Call.ID)
				j.kv("name", p.Call.Name)
				j.kvValidObj("input", p.Call.Arguments)
				j.b = append(j.b, '}')
			}
		}
	}
	if msgOpen {
		j.b = append(j.b, "]}"...)
	}
	j.b = append(j.b, ']')

	if len(r.Tools) > 0 {
		toolsStart := len(j.b)
		j.openArr("tools")
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" || tt == "custom" {
				j.elemObj()
				emittedTools++
				j.kvAlways("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("input_schema", t.Schema)
				j.kvCC(t.CacheControl)
				j.b = append(j.b, '}')
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PAnthropic && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedTools++
				j.b = append(j.b, raw...)
				continue
			}
			if normBuiltinToolType(tt) == "web_search" {
				j.elem()
				emittedTools++
				j.b = append(j.b, `{"type":"web_search_20250305","name":"web_search"}`...)
			}
		}
		if emittedTools == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
		}
	}
	if r.ToolChoice != nil {
		j.kvMarshal("tool_choice", convertToolChoice(r.ToolChoice, PAnthropic))
	}
	if wantDisabled {
		j.openObj("thinking")
		j.kvAlways("type", "disabled")
		j.b = append(j.b, '}')
	} else if budget > 0 {
		j.openObj("thinking")
		j.kvAlways("type", "enabled")
		j.kvInt("budget_tokens", budget)
		j.b = append(j.b, '}')
	}
	j.kvInt("max_tokens", maxTokens)
	j.kvRaw("stop_sequences", stopSequencesArray(r.Stop))
	j.kvFloatPtr("temperature", r.Temperature)
	j.kvFloatPtr("top_p", r.TopP)
	j.kvIntPtr("top_k", r.TopK)
	fmtJSON := bytes.TrimSpace(buildAnthropicOutputFormat(r))
	if (len(fmtJSON) > 0 && json.Valid(fmtJSON)) || r.Reasoning != "" {
		j.openObj("output_config")
		j.kvRaw("format", fmtJSON)
		j.kv("effort", r.Reasoning)
		j.b = append(j.b, '}')
	}
	j.kvRaw("mcp_servers", r.MCPServers)
	j.kv("container", r.Container)
	j.kvRaw("metadata", r.Metadata)
	j.kv("service_tier", r.ServiceTier)
	j.kvRaw("context_management", r.ContextManagement)
	j.kv("speed", r.Speed)
	if r.Stream {
		j.kvBool("stream", true)
	}
	j.b = append(j.b, '}')
	return j.result()
}

func anthropicAutoBetas(r *Request) []string {
	if r == nil {
		return nil
	}
	seen := make(map[string]struct{}, 4)
	var out []string
	add := func(b string) {
		b = strings.TrimSpace(b)
		if b != "" {
			if _, ok := seen[b]; !ok {
				seen[b] = struct{}{}
				out = append(out, b)
			}
		}
	}
	addCC := func(cc json.RawMessage) {
		if len(cc) > 0 {
			add("prompt-caching-2024-07-31")
			if bytes.Contains(cc, []byte(`"1h"`)) {
				add("extended-cache-ttl-2025-04-11")
			}
		}
	}
	for _, b := range r.AnthropicBetas {
		add(b)
	}
	for _, p := range r.System {
		addCC(p.CacheControl)
	}
	for _, t := range r.Tools {
		addCC(t.CacheControl)
		if normBuiltinToolType(t.Type) == "code_interpreter" {
			add("code-execution-2025-05-22")
		}
	}
	if len(bytes.TrimSpace(r.MCPServers)) > 0 {
		add("mcp-client-2025-04-04")
	}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			addCC(p.CacheControl)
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

func parseAnthropicUsageRaw(val []byte) Usage {
	out := Usage{Protocol: PAnthropic, Counted: true}
	_ = jsonForEachField(val, func(k, v []byte) bool {
		switch string(k) {
		case "input_tokens":
			out.Prompt, _ = jsonParseInt(v)
		case "output_tokens":
			out.Completion, _ = jsonParseInt(v)
		case "cache_read_input_tokens":
			out.CachedRead, _ = jsonParseInt(v)
		case "cache_creation_input_tokens":
			out.CachedWrite, _ = jsonParseInt(v)
		}
		return true
	})
	return out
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
	var idx int
	var evTypeRaw, msgVal, cbVal, deltaVal, usageVal, errVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "type":
			evTypeRaw, _ = jsonRawString(v)
		case "index":
			idx, _ = jsonParseInt(v)
		case "message":
			msgVal = v
		case "content_block":
			cbVal = v
		case "delta":
			deltaVal = v
		case "usage":
			if !bytes.Equal(jsonTrimWS(v), []byte("null")) {
				usageVal = v
			}
		case "error":
			if !bytes.Equal(jsonTrimWS(v), []byte("null")) {
				errVal = v
			}
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	switch string(evTypeRaw) {
	case "message_start":
		if uv := jsonGetRaw(msgVal, "usage"); len(uv) > 0 {
			u := parseAnthropicUsageRaw(uv)
			d.startUsage = &u
		}
	case "content_block_start":
		if len(cbVal) > 0 {
			var cbTypeRaw []byte
			var cbID, cbName string
			_ = jsonForEachField(cbVal, func(ck, cv []byte) bool {
				switch string(ck) {
				case "type":
					cbTypeRaw, _ = jsonRawString(cv)
				case "id":
					cbID, _ = jsonDecodeString(cv)
				case "name":
					cbName, _ = jsonDecodeString(cv)
				}
				return true
			})
			switch string(cbTypeRaw) {
			case "tool_use":
				d.toolAt[idx] = ToolCall{ID: cbID, Name: cbName}
				d.toolEmitted[idx] = false
			case "server_tool_use", "web_search_tool_result", "web_fetch_tool_result",
				"code_execution_tool_result", "mcp_tool_use", "mcp_tool_result":
				d.ds = append(d.ds, Delta{
					Kind:       KServerBlock,
					SignedBy:   PAnthropic,
					ServerType: string(cbTypeRaw),
					ServerRaw:  append([]byte(nil), data...),
				})
			}
		}
	case "content_block_delta":
		if len(deltaVal) > 0 {
			var dTypeRaw []byte
			var dText, dThink, dSig, dPartJSON string
			_ = jsonForEachField(deltaVal, func(dk, dv []byte) bool {
				switch string(dk) {
				case "type":
					dTypeRaw, _ = jsonRawString(dv)
				case "text":
					dText, _ = jsonDecodeString(dv)
				case "thinking":
					dThink, _ = jsonDecodeString(dv)
				case "signature":
					dSig, _ = jsonDecodeString(dv)
				case "partial_json":
					dPartJSON, _ = jsonDecodeString(dv)
				}
				return true
			})
			switch string(dTypeRaw) {
			case "text_delta":
				d.ds = append(d.ds, Delta{Kind: KText, Text: dText})
			case "thinking_delta":
				d.ds = append(d.ds, Delta{Kind: KThinking, Text: dThink})
			case "signature_delta":
				d.ds = append(d.ds, Delta{Kind: KThinking, SignatureDelta: dSig, SignedBy: PAnthropic})
			case "citations_delta":
				d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PAnthropic, ServerType: "citations", ServerRaw: append([]byte(nil), data...)})
			case "input_json_delta":
				tc := d.toolAt[idx]
				d.toolEmitted[idx] = true
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: idx, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: dPartJSON})
			}
		}
	case "content_block_stop":
		if tc, ok := d.toolAt[idx]; ok {
			if !d.toolEmitted[idx] {
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: idx, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: "{}"})
			}
			delete(d.toolAt, idx)
			delete(d.toolEmitted, idx)
		}
	case "message_delta":
		delta := Delta{}
		if sr := jsonGetRawStr(deltaVal, "stop_reason"); len(sr) > 0 {
			delta.Finish = normFinishBytes(sr)
		}
		var u *Usage
		if d.startUsage != nil {
			cp := *d.startUsage
			u = &cp
		}
		if len(usageVal) > 0 {
			eu := parseAnthropicUsageRaw(usageVal)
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
	if (event == "error" || string(evTypeRaw) == "error") && len(errVal) > 0 {
		d.ds = append(d.ds, Delta{Kind: KServerBlock, Text: jsonGetStr(errVal, "message"), Finish: "error"})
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

func (e *anthropicStreamEncoder) startBlock(kind Kind, bodyStart string, writeIDName bool, id, name string) {
	if e.closeOpen(); true {
		e.openWireIdx = e.nextIdx
		e.nextIdx++
		e.hasOpen = true
		e.openKind = kind
	}
	var numBuf [32]byte
	e.buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.openWireIdx), 10))
	e.buf.WriteString(",\"content_block\":")
	e.buf.WriteString(bodyStart)
	if writeIDName {
		writeJSONString(&e.buf, id)
		e.buf.WriteString(",\"name\":")
		writeJSONString(&e.buf, name)
		e.buf.WriteString(",\"input\":{}}")
	}
	e.buf.WriteString("}\n\n")
}

func (e *anthropicStreamEncoder) writeBlockDelta(idx int, prefix, val string) {
	var numBuf [32]byte
	e.buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(idx), 10))
	e.buf.WriteString(",\"delta\":")
	e.buf.WriteString(prefix)
	writeJSONString(&e.buf, val)
	e.buf.WriteString("}}\n\n")
}

func (e *anthropicStreamEncoder) writeBlockStop(idx int) {
	var numBuf [32]byte
	e.buf.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(idx), 10))
	e.buf.WriteString("}\n\n")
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
			e.writeBlockDelta(wireIdx, `{"type":"input_json_delta","partial_json":`, pt.args.String())
		}
		e.writeBlockStop(wireIdx)
	}
	clear(e.bufferedTools)
	e.bufferedTools = e.bufferedTools[:0]
}

func (e *anthropicStreamEncoder) closeOpen() error {
	if e.hasOpen {
		e.hasOpen = false
		e.writeBlockStop(e.openWireIdx)
	}
	e.flushBufferedTools()
	return nil
}

func (e *anthropicStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		_ = e.closeOpen()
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
		_ = e.ensureStarted()
		if !e.hasOpen || e.openKind != KThinking {
			e.startBlock(KThinking, `{"type":"thinking","thinking":"","signature":""}`, false, "", "")
		}
		if d.Text != "" {
			e.writeBlockDelta(e.openWireIdx, `{"type":"thinking_delta","thinking":`, d.Text)
		}
		if allowSig {
			e.writeBlockDelta(e.openWireIdx, `{"type":"signature_delta","signature":`, d.SignatureDelta)
		}
	case d.Kind == KToolCall:
		_ = e.ensureStarted()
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
			e.openToolIdx = d.ToolIndex
			e.startBlock(KToolCall, `{"type":"tool_use","id":`, true, d.ToolID, d.ToolName)
		}
		if d.ArgsDelta != "" {
			e.writeBlockDelta(e.openWireIdx, `{"type":"input_json_delta","partial_json":`, d.ArgsDelta)
		}
	default: // KText
		_ = e.ensureStarted()
		if !e.hasOpen || e.openKind != KText {
			e.startBlock(KText, `{"type":"text","text":""}`, false, "", "")
		}
		e.writeBlockDelta(e.openWireIdx, `{"type":"text_delta","text":`, d.Text)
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
