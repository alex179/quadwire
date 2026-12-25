package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// OpenAI Responses wire codec.

type rSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rContentPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ImageURL   json.RawMessage `json:"image_url,omitempty"`
	Detail     string          `json:"detail,omitempty"`
	FileData   string          `json:"file_data,omitempty"`
	FileURL    string          `json:"file_url,omitempty"`
	FileID     string          `json:"file_id,omitempty"`
	Filename   string          `json:"filename,omitempty"`
	InputAudio *cwInputAudio   `json:"input_audio,omitempty"`
	VideoURL   json.RawMessage `json:"video_url,omitempty"`
}

type rParseTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Raw         json.RawMessage `json:"-"`
}

func (t *rParseTool) UnmarshalJSON(data []byte) error {
	type alias rParseTool
	return unmarshalKeepRaw(data, &t.Raw, (*alias)(t))
}

type rItem struct {
	Type             string          `json:"type"`
	Role             string          `json:"role,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	CallID           string          `json:"call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Arguments        string          `json:"arguments,omitempty"`
	Output           string          `json:"output,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	Summary          []rSummaryPart  `json:"summary,omitempty"`
}

type rReasoningCfg struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// Single-pass parse structs used by parseResponses to avoid intermediate json.RawMessage copies.
type rParseContent struct {
	text  string
	parts []Part
	isArr bool
}

func (c *rParseContent) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &c.text)
	case '[':
		c.isArr = true
		var parts []rContentPart
		if err := json.Unmarshal(data, &parts); err != nil {
			return err
		}
		c.parts = make([]Part, 0, len(parts))
		var sb strings.Builder
		for _, p := range parts {
			switch p.Type {
			case "input_text", "output_text", "text":
				if p.Text != "" {
					sb.WriteString(p.Text)
					c.parts = append(c.parts, Part{Kind: KText, Text: p.Text})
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
					c.parts = append(c.parts, Part{Kind: KImage, Image: parseImageURL(imgURL, p.Detail)})
				}
			case "input_file":
				if mp := parseMediaRef("document", "application/pdf", p.FileData, p.FileURL, p.FileID, p.Filename, nil); mp != nil {
					c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
				}
			case "input_audio":
				if p.InputAudio != nil && p.InputAudio.Data != "" {
					fmtName := strings.TrimSpace(p.InputAudio.Format)
					if fmtName == "" {
						fmtName = "wav"
					}
					c.parts = append(c.parts, Part{Kind: KMedia, Media: &MediaPart{MediaType: "audio", MimeType: "audio/" + fmtName, Data: p.InputAudio.Data}})
				}
			case "video_url", "input_video":
				var vu cwVideoURL
				if json.Unmarshal(p.VideoURL, &vu) != nil {
					_ = json.Unmarshal(p.VideoURL, &vu.URL)
				}
				if mp := parseMediaRef("video", "video/mp4", vu.URL, vu.URL, "", "", vu.FPS); mp != nil {
					c.parts = append(c.parts, Part{Kind: KMedia, Media: mp})
				}
			}
		}
		c.text = sb.String()
	}
	return nil
}

type rParseItem struct {
	Type             string         `json:"type"`
	Role             string         `json:"role,omitempty"`
	Content          rParseContent  `json:"content,omitempty"`
	CallID           string         `json:"call_id,omitempty"`
	Name             string         `json:"name,omitempty"`
	Arguments        string         `json:"arguments,omitempty"`
	Output           string         `json:"output,omitempty"`
	EncryptedContent string         `json:"encrypted_content,omitempty"`
	Summary          []rSummaryPart `json:"summary,omitempty"`
}

type rParseInput struct {
	text  string
	items []rParseItem
	isArr bool
}

func (in *rParseInput) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &in.text)
	case '[':
		in.isArr = true
		return json.Unmarshal(data, &in.items)
	}
	return nil
}

type rConversation string

func (c *rConversation) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, (*string)(c))
	case '{':
		var obj struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		*c = rConversation(obj.ID)
	}
	return nil
}

type rParseReq struct {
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
	Input              rParseInput     `json:"input"`
	Tools              []rParseTool    `json:"tools,omitempty"`
	ToolChoice         any             `json:"tool_choice,omitempty"`
	MaxOutputTokens    *int            `json:"max_output_tokens,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Store              *bool           `json:"store,omitempty"`
	Background         *bool           `json:"background,omitempty"`
	Conversation       rConversation   `json:"conversation,omitempty"`
	Include            []string        `json:"include,omitempty"`
	MaxToolCalls       *int            `json:"max_tool_calls,omitempty"`
	Prompt             json.RawMessage `json:"prompt,omitempty"`
	ServiceTier        string          `json:"service_tier,omitempty"`
	PromptCacheKey     string          `json:"prompt_cache_key,omitempty"`
	TopLogprobs        *int            `json:"top_logprobs,omitempty"`
	User               string          `json:"user,omitempty"`
	Stream             bool            `json:"stream,omitempty"`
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

func parseResponses(body []byte) (*Request, error) {
	var r rParseReq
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
		Background:         r.Background,
		Conversation:       string(r.Conversation),
		Include:            r.Include,
		MaxToolCalls:       r.MaxToolCalls,
		PromptTemplate:     r.Prompt,
		ServiceTier:        r.ServiceTier,
		CacheKey:           r.PromptCacheKey,
		TopLogprobs:        r.TopLogprobs,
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
				req.Tools = append(req.Tools, Tool{Type: "function", Name: t.Name, Description: t.Description, Schema: t.Parameters, Vendor: PResponses, Raw: t.Raw})
			} else if t.Type != "" {
				req.Tools = append(req.Tools, Tool{Type: normBuiltinToolType(t.Type), Name: t.Name, Vendor: PResponses, Raw: t.Raw})
			}
		}
	}
	if !r.Input.isArr {
		if r.Input.text != "" {
			req.Messages = append(req.Messages, Message{Role: "user", Parts: []Part{{Kind: KText, Text: r.Input.text}}})
		}
		return req, nil
	}
	req.Messages = make([]Message, 0, len(r.Input.items))
	for _, it := range r.Input.items {
		switch it.Type {
		case "message":
			role := "user"
			if it.Role != "" {
				role = it.Role
			}
			if role == "system" || role == "developer" {
				if it.Content.text != "" {
					req.System = append(req.System, Part{Kind: KText, Text: it.Content.text})
				}
				continue
			}
			var parts []Part
			if it.Content.isArr {
				parts = it.Content.parts
			} else if it.Content.text != "" {
				parts = []Part{{Kind: KText, Text: it.Content.text}}
			}
			req.Messages = append(req.Messages, Message{Role: role, Parts: parts})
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
			req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KThinking, Text: sb.String(), EncryptedContent: it.EncryptedContent, SignedBy: PResponses}}})
		}
	}
	return req, nil
}

func appendResponsesCallOutput(j *jb, p Part) {
	j.elemObj()
	j.kvAlways("type", "function_call_output")
	j.kv("call_id", p.Result.ID)
	j.kv("output", p.Result.Content)
	j.b = append(j.b, '}')
}

func buildResponses(r *Request) ([]byte, error) { return buildResponsesWithDialect(r, r.Dialect) }

func buildResponsesWithDialect(r *Request, dialect string) ([]byte, error) {
	resolvedDialect := ResolveDialect(dialect, "", r.Model)
	var instBuf strings.Builder
	if s := chatJoinText(r.System); s != "" {
		instBuf.WriteString(s)
	}
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			if s := chatJoinText(m.Parts); s != "" {
				if instBuf.Len() > 0 {
					instBuf.WriteByte('\n')
				}
				instBuf.WriteString(s)
			}
		}
	}

	effort := resolveReasoning(r)

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.kvAlways("model", r.Model)
	j.kv("instructions", instBuf.String())
	j.kvBoolPtr("parallel_tool_calls", r.ParallelToolCalls)
	j.kv("truncation", r.Truncation)
	j.kvFloatPtr("temperature", r.Temperature)
	j.kvFloatPtr("top_p", r.TopP)
	j.kvRaw("metadata", r.Metadata)
	if effort != "" || r.ReasoningSummary != "" {
		j.openObj("reasoning")
		j.kv("effort", effort)
		j.kv("summary", r.ReasoningSummary)
		j.b = append(j.b, '}')
	}
	if fmtJSON := buildResponsesTextFormat(r); len(fmtJSON) > 0 || r.TextVerbosity != "" {
		j.openObj("text")
		j.kvRaw("format", fmtJSON)
		j.kv("verbosity", r.TextVerbosity)
		j.b = append(j.b, '}')
	}

	j.openArr("input")
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			continue
		case "tool":
			for _, p := range m.Parts {
				appendResponsesCallOutput(&j, p)
			}
		default:
			var hasImage, hasMedia, hasThink, hasCalls bool
			textParts := 0
			singleText := ""
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					if p.Text != "" {
						textParts++
						singleText = p.Text
					}
				case KImage:
					if p.Image != nil && (p.Image.Data != "" || p.Image.URL != "") {
						hasImage = true
					}
				case KMedia:
					if p.Media != nil && (p.Media.Data != "" || p.Media.URL != "" || p.Media.FileID != "") {
						hasMedia = true
					}
				case KThinking:
					if p.Text != "" {
						hasThink = true
					}
				case KToolCall:
					hasCalls = true
				case KToolResult:
					appendResponsesCallOutput(&j, p)
				}
			}
			if hasThink {
				j.elemObj()
				j.kvAlways("type", "reasoning")
				j.openArr("summary")
				for _, p := range m.Parts {
					if p.Kind == KThinking && p.Text != "" {
						j.elemObj()
						j.kvAlways("type", "summary_text")
						j.kvAlways("text", p.Text)
						j.b = append(j.b, '}')
					}
				}
				j.b = append(j.b, "]}"...)
			}
			if hasImage || hasMedia {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.openArr("content")
				for _, p := range m.Parts {
					switch p.Kind {
					case KText:
						if p.Text != "" {
							j.elemObj()
							j.kvAlways("type", "input_text")
							j.kvAlways("text", p.Text)
							j.b = append(j.b, '}')
						}
					case KImage:
						if p.Image == nil {
							continue
						}
						if uri := p.Image.DataURI(); uri != "" {
							j.elemObj()
							j.kvAlways("type", "input_image")
							j.kvAlways("image_url", uri)
							j.kv("detail", p.Image.Detail)
							j.b = append(j.b, '}')
						}
					case KMedia:
						if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
							continue
						}
						j.elem()
						j.b = appendOpenAIMediaPart(j.b, p.Media, true)
					}
				}
				j.b = append(j.b, "]}"...)
			} else if textParts == 1 {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.kvAlways("content", singleText)
				j.b = append(j.b, '}')
			} else if textParts > 1 {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.kvAlways("content", chatJoinText(m.Parts))
				j.b = append(j.b, '}')
			}
			if hasCalls {
				for _, p := range m.Parts {
					if p.Kind != KToolCall {
						continue
					}
					j.elemObj()
					j.kvAlways("type", "function_call")
					j.kv("call_id", p.Call.ID)
					j.kv("name", p.Call.Name)
					j.kv("arguments", p.Call.Arguments)
					j.b = append(j.b, '}')
				}
			}
		}
	}
	j.b = append(j.b, ']')

	if len(r.Tools) > 0 {
		toolsStart := len(j.b)
		j.openArr("tools")
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" {
				j.elemObj()
				emittedTools++
				j.kvAlways("type", "function")
				j.kv("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("parameters", t.Schema)
				j.b = append(j.b, '}')
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PResponses && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedTools++
				j.b = append(j.b, raw...)
				continue
			}
			switch normBuiltinToolType(tt) {
			case "web_search":
				j.elemObj()
				emittedTools++
				if resolvedDialect == DialectDoubao {
					j.kvAlways("type", "web_search")
				} else {
					j.kvAlways("type", "web_search_preview")
				}
				j.b = append(j.b, '}')
			case "code_interpreter", "file_search", "shell", "apply_patch", "image_generation", "computer", "mcp":
				j.elemObj()
				emittedTools++
				emitTyp := normBuiltinToolType(tt)
				if emitTyp == "computer" {
					emitTyp = "computer_use_preview"
				}
				j.kvAlways("type", emitTyp)
				j.b = append(j.b, '}')
			}
		}
		if emittedTools == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
		}
	}
	if resolvedDialect == DialectDoubao && r.ThinkingEnabled != nil {
		j.openObj("thinking")
		if *r.ThinkingEnabled {
			j.kvAlways("type", "enabled")
		} else {
			j.kvAlways("type", "disabled")
		}
		j.b = append(j.b, '}')
	}
	if r.ToolChoice != nil {
		j.kvMarshal("tool_choice", convertToolChoice(r.ToolChoice, PResponses))
	}
	if r.MaxTokens > 0 {
		j.kvInt("max_output_tokens", r.MaxTokens)
	}
	j.kv("previous_response_id", r.PreviousResponseID)
	j.kvBoolPtr("store", r.Store)
	j.kvBoolPtr("background", r.Background)
	j.kv("conversation", r.Conversation)
	j.kvStrArr("include", r.Include)
	j.kvIntPtr("max_tool_calls", r.MaxToolCalls)
	j.kvRaw("prompt", r.PromptTemplate)
	j.kv("service_tier", r.ServiceTier)
	j.kv("prompt_cache_key", r.CacheKey)
	j.kvIntPtr("top_logprobs", r.TopLogprobs)
	j.kv("user", r.User)
	if r.Stream {
		j.kvBool("stream", true)
	}
	j.b = append(j.b, '}')
	return j.result()
}

func parseResponsesUsageRaw(val []byte) Usage {
	out := Usage{Protocol: PResponses, Counted: true}
	_ = jsonForEachField(val, func(k, v []byte) bool {
		switch string(k) {
		case "input_tokens":
			out.Prompt, _ = jsonParseInt(v)
		case "output_tokens":
			out.Completion, _ = jsonParseInt(v)
		case "input_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "cached_tokens" {
					out.CachedRead, _ = jsonParseInt(dv)
				}
				return true
			})
		case "output_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "reasoning_tokens" {
					out.Reasoning, _ = jsonParseInt(dv)
				}
				return true
			})
		}
		return true
	})
	return out
}

type responsesStreamDecoder struct {
	ds     []Delta
	toolAt map[int]ToolCall
}

func newResponsesStreamDecoder() streamDecoder {
	return &responsesStreamDecoder{toolAt: map[int]ToolCall{}}
}

func (d *responsesStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var deltaStr string
	var outIdx int
	var evTypeRaw, itemVal, respVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "type":
			evTypeRaw, _ = jsonRawString(v)
		case "output_index":
			outIdx, _ = jsonParseInt(v)
		case "delta":
			deltaStr, _ = jsonDecodeString(v)
		case "item":
			if !bytes.Equal(jsonTrimWS(v), []byte("null")) {
				itemVal = v
			}
		case "response":
			if !bytes.Equal(jsonTrimWS(v), []byte("null")) {
				respVal = v
			}
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	switch string(evTypeRaw) {
	case "response.output_item.added":
		if len(itemVal) > 0 {
			var itTypeRaw []byte
			var callID, name string
			_ = jsonForEachField(itemVal, func(ik, iv []byte) bool {
				switch string(ik) {
				case "type":
					itTypeRaw, _ = jsonRawString(iv)
				case "call_id":
					callID, _ = jsonDecodeString(iv)
				case "name":
					name, _ = jsonDecodeString(iv)
				}
				return true
			})
			if string(itTypeRaw) == "function_call" {
				d.toolAt[outIdx] = ToolCall{ID: callID, Name: name}
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: outIdx, ToolID: callID, ToolName: name})
			}
		}
	case "response.output_text.delta", "response.refusal.delta":
		d.ds = append(d.ds, Delta{Kind: KText, Text: deltaStr})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		d.ds = append(d.ds, Delta{Kind: KThinking, Text: deltaStr})
	case "response.output_text.annotation.added":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: "annotation", ServerRaw: append([]byte(nil), data...)})
	case "response.web_search_call.completed", "response.code_interpreter_call.completed",
		"response.mcp_call.completed", "response.image_generation_call.completed":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: string(evTypeRaw), ServerRaw: append([]byte(nil), data...)})
	case "response.function_call_arguments.delta":
		tc := d.toolAt[outIdx]
		d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: outIdx, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: deltaStr})
	case "response.completed", "response.incomplete":
		finish := "stop"
		if string(evTypeRaw) == "response.incomplete" {
			finish = "length"
		}
		delta := Delta{Finish: finish}
		if uv := jsonGetRaw(respVal, "usage"); len(uv) > 0 {
			u := parseResponsesUsageRaw(uv)
			delta.Usage = &u
		}
		d.ds = append(d.ds, delta, Delta{Done: true})
	case "response.failed":
		msg := ""
		if ev := jsonGetRaw(respVal, "error"); len(ev) > 0 {
			msg = jsonGetStr(ev, "message")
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

func (e *responsesStreamEncoder) writeEvent(name string, fields map[string]any) error {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["type"] = name
	fields["sequence_number"] = e.seq
	b, err := json.Marshal(fields)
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

func (e *responsesStreamEncoder) writeDeltaSSE(evName, extraKey string, outIdx int, delta string) {
	var numBuf [32]byte
	e.buf.WriteString("event: ")
	e.buf.WriteString(evName)
	e.buf.WriteString("\ndata: {\"type\":\"")
	e.buf.WriteString(evName)
	e.buf.WriteString("\",\"sequence_number\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.seq), 10))
	e.buf.WriteString(",\"output_index\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(outIdx), 10))
	if extraKey != "" {
		e.buf.WriteString(",\"")
		e.buf.WriteString(extraKey)
		e.buf.WriteString("\":0")
	}
	e.buf.WriteString(",\"delta\":")
	writeJSONString(&e.buf, delta)
	e.buf.WriteString("}\n\n")
	e.seq++
}

func (e *responsesStreamEncoder) ensureCreated() error {
	if e.created {
		return nil
	}
	e.created = true
	return e.writeEvent("response.created", map[string]any{
		"response": map[string]any{"id": "resp_1", "object": "response", "status": "in_progress"},
	})
}

func (e *responsesStreamEncoder) closeActiveTextOrThink() error {
	switch e.active {
	case rActiveNone:
		return nil
	case rActiveText:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{Type: "message", Role: "assistant", Content: mustJSON([]rContentPart{{Type: "output_text", Text: txt}})}
		e.completedItems = append(e.completedItems, item)
		part := rContentPart{Type: "output_text", Text: txt}
		if err := e.writeEvent("response.output_text.done", map[string]any{"output_index": e.activeOutIdx, "content_index": 0, "text": txt}); err != nil {
			return err
		}
		if err := e.writeEvent("response.content_part.done", map[string]any{"output_index": e.activeOutIdx, "content_index": 0, "part": part}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", map[string]any{"output_index": e.activeOutIdx, "item": item})
	case rActiveThink:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{Type: "reasoning", Summary: []rSummaryPart{{Type: "summary_text", Text: txt}}}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.reasoning_summary_text.done", map[string]any{"output_index": e.activeOutIdx, "summary_index": 0, "text": txt}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", map[string]any{"output_index": e.activeOutIdx, "item": item})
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
		item := rItem{Type: "function_call", CallID: ot.id, Name: ot.name, Arguments: args}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.function_call_arguments.done", map[string]any{"output_index": ot.outIdx, "arguments": args}); err != nil {
			return err
		}
		if err := e.writeEvent("response.output_item.done", map[string]any{"output_index": ot.outIdx, "item": item}); err != nil {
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
		if err := e.writeEvent("response.failed", map[string]any{
			"response": map[string]any{"status": "failed", "error": map[string]string{"message": d.Text}},
		}); err != nil {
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
			ot = &rOpenTool{outIdx: e.nextOutIdx, id: d.ToolID, name: d.ToolName}
			e.nextOutIdx++
			e.openTools[d.ToolIndex] = ot
			e.openToolOrder = append(e.openToolOrder, d.ToolIndex)
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": ot.outIdx,
				"item":         rItem{Type: "function_call", CallID: d.ToolID, Name: d.ToolName},
			}); err != nil {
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
			e.writeDeltaSSE("response.function_call_arguments.delta", "", ot.outIdx, d.ArgsDelta)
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
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": e.activeOutIdx,
				"item":         rItem{Type: "reasoning"},
			}); err != nil {
				return nil, err
			}
		}
		e.itemBuf.WriteString(d.Text)
		e.writeDeltaSSE("response.reasoning_summary_text.delta", "summary_index", e.activeOutIdx, d.Text)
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
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": e.activeOutIdx,
				"item":         rItem{Type: "message", Role: "assistant"},
			}); err != nil {
				return nil, err
			}
			if err := e.writeEvent("response.content_part.added", map[string]any{
				"output_index":  e.activeOutIdx,
				"content_index": 0,
				"part":          rContentPart{Type: "output_text"},
			}); err != nil {
				return nil, err
			}
		}
		e.itemBuf.WriteString(d.Text)
		e.writeDeltaSSE("response.output_text.delta", "content_index", e.activeOutIdx, d.Text)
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
	respObj := map[string]any{"id": "resp_1", "object": "response", "status": status}
	if len(e.completedItems) > 0 {
		respObj["output"] = e.completedItems
	}
	if e.pendingUsage != nil {
		u := &rUsage{InputTokens: e.pendingUsage.Prompt, OutputTokens: e.pendingUsage.Completion}
		if e.pendingUsage.CachedRead > 0 {
			u.InputTokensDetails = &rUsageDetails{CachedTokens: e.pendingUsage.CachedRead}
		}
		if e.pendingUsage.Reasoning > 0 {
			u.OutputTokensDetails = &rOutUsageDetails{ReasoningTokens: e.pendingUsage.Reasoning}
		}
		respObj["usage"] = u
	}
	return e.writeEvent(evName, map[string]any{"response": respObj})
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
			var parts []struct {
				Type        string          `json:"type"`
				Refusal     string          `json:"refusal,omitempty"`
				Text        string          `json:"text,omitempty"`
				Annotations json.RawMessage `json:"annotations,omitempty"`
			}
			if json.Unmarshal(it.Content, &parts) == nil {
				for _, p := range parts {
					if p.Type == "refusal" {
						if p.Refusal != "" {
							resp.Refusal += p.Refusal
						} else {
							resp.Refusal += p.Text
						}
					}
					if len(p.Annotations) > 0 && string(p.Annotations) != "[]" {
						resp.Annotations = p.Annotations
					}
				}
			}
		case "reasoning":
			for _, sp := range it.Summary {
				if thinkBuf.Len() > 0 && sp.Text != "" {
					thinkBuf.WriteByte('\n')
				}
				thinkBuf.WriteString(sp.Text)
			}
		case "function_call":
			resp.Calls = append(resp.Calls, ToolCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments})
		case "web_search_call", "code_interpreter_call", "mcp_call", "image_generation_call":
			raw, _ := json.Marshal(it)
			resp.ServerBlocks = append(resp.ServerBlocks, Part{
				Kind:       KServerBlock,
				Sealed:     true,
				SealedBy:   PResponses,
				ServerType: it.Type,
				ServerRaw:  raw,
			})
		}
	}
	resp.Text = textBuf.String()
	resp.Thinking = thinkBuf.String()
	if obj.Usage != nil {
		resp.Usage = parseResponsesUsage(obj.Usage)
	}
	return resp, nil
}
