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
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*t = rParseTool(a)
	t.Raw = append([]byte(nil), data...)
	return nil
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

type rReq struct {
	Model              string          `json:"model"`
	Instructions       string          `json:"instructions,omitempty"`
	ParallelToolCalls  *bool           `json:"parallel_tool_calls,omitempty"`
	Truncation         string          `json:"truncation,omitempty"`
	Temperature        *float64        `json:"temperature,omitempty"`
	TopP               *float64        `json:"top_p,omitempty"`
	Metadata           json.RawMessage `json:"metadata,omitempty"`
	Reasoning          *rReasoningCfg  `json:"reasoning,omitempty"`
	Text               *struct {
		Format    json.RawMessage `json:"format,omitempty"`
		Verbosity string          `json:"verbosity,omitempty"`
	} `json:"text,omitempty"`
	Input              json.RawMessage `json:"input"`
	Tools              []rTool         `json:"tools,omitempty"`
	ToolChoice         any             `json:"tool_choice,omitempty"`
	MaxOutputTokens    *int            `json:"max_output_tokens,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Store              *bool           `json:"store,omitempty"`
	Background         *bool           `json:"background,omitempty"`
	Conversation       string          `json:"conversation,omitempty"`
	Include            []string        `json:"include,omitempty"`
	MaxToolCalls       *int            `json:"max_tool_calls,omitempty"`
	Prompt             json.RawMessage `json:"prompt,omitempty"`
	ServiceTier        string          `json:"service_tier,omitempty"`
	PromptCacheKey     string          `json:"prompt_cache_key,omitempty"`
	TopLogprobs        *int            `json:"top_logprobs,omitempty"`
	User               string          `json:"user,omitempty"`
	Stream             bool            `json:"stream,omitempty"`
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
				mp := &MediaPart{MediaType: "document", MimeType: "application/pdf", FileID: p.FileID, Filename: p.Filename}
				if mime, b64, ok := parseDataURI(p.FileData); ok {
					if mime != "" {
						mp.MimeType = mime
					}
					mp.Data = b64
				} else if p.FileURL != "" {
					mp.URL = p.FileURL
				}
				if mp.Data != "" || mp.URL != "" || mp.FileID != "" {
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
				if vu.URL != "" {
					mp := &MediaPart{MediaType: "video", MimeType: "video/mp4", FPS: vu.FPS}
					if mime, b64, ok := parseDataURI(vu.URL); ok {
						if mime != "" {
							mp.MimeType = mime
						}
						mp.Data = b64
					} else {
						mp.URL = vu.URL
					}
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
	Model              string          `json:"model"`
	Instructions       string          `json:"instructions,omitempty"`
	ParallelToolCalls  *bool           `json:"parallel_tool_calls,omitempty"`
	Truncation         string          `json:"truncation,omitempty"`
	Temperature        *float64        `json:"temperature,omitempty"`
	TopP               *float64        `json:"top_p,omitempty"`
	Metadata           json.RawMessage `json:"metadata,omitempty"`
	Reasoning          *rReasoningCfg  `json:"reasoning,omitempty"`
	Text               *struct {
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

func appendResponsesCallOutput(buf []byte, p Part, itemFirst *bool) []byte {
	if !*itemFirst {
		buf = append(buf, ',')
	} else {
		*itemFirst = false
	}
	buf = append(buf, `{"type":"function_call_output"`...)
	if p.Result.ID != "" {
		buf = append(buf, `,"call_id":`...)
		buf = appendJSONString(buf, p.Result.ID)
	}
	if p.Result.Content != "" {
		buf = append(buf, `,"output":`...)
		buf = appendJSONString(buf, p.Result.Content)
	}
	return append(buf, '}')
}

func buildResponses(r *Request) ([]byte, error) {
	return buildResponsesWithDialect(r, r.Dialect)
}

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

	effort := r.Reasoning
	if effort == "" && r.ThinkingLevel != "" {
		effort = normThinkingLevel(r.ThinkingLevel)
	}
	if effort == "" && r.ThinkingBudget > 0 {
		effort = budgetToEffort(r.ThinkingBudget)
	}

	buf := make([]byte, 0, estimateBuildBytes(r))
	buf = append(buf, '{')
	first := true
	buf = appendJSONStringField(buf, "model", r.Model, &first)
	if instBuf.Len() > 0 {
		buf = appendJSONStringField(buf, "instructions", instBuf.String(), &first)
	}
	buf = appendJSONBoolField(buf, "parallel_tool_calls", r.ParallelToolCalls, &first)
	if r.Truncation != "" {
		buf = appendJSONStringField(buf, "truncation", r.Truncation, &first)
	}
	var err error
	buf, err = appendJSONFloatField(buf, "temperature", r.Temperature, &first)
	if err != nil {
		return nil, err
	}
	buf, err = appendJSONFloatField(buf, "top_p", r.TopP, &first)
	if err != nil {
		return nil, err
	}
	buf = appendJSONRawField(buf, "metadata", r.Metadata, &first)
	if effort != "" || r.ReasoningSummary != "" {
		buf = appendJSONFieldKey(buf, "reasoning", &first)
		buf = append(buf, '{')
		rFirst := true
		if effort != "" {
			buf = appendJSONStringField(buf, "effort", effort, &rFirst)
		}
		if r.ReasoningSummary != "" {
			buf = appendJSONStringField(buf, "summary", r.ReasoningSummary, &rFirst)
		}
		buf = append(buf, '}')
	}
	if fmtJSON := buildResponsesTextFormat(r); len(fmtJSON) > 0 || r.TextVerbosity != "" {
		buf = appendJSONFieldKey(buf, "text", &first)
		buf = append(buf, '{')
		tFirst := true
		buf = appendJSONRawField(buf, "format", fmtJSON, &tFirst)
		if r.TextVerbosity != "" {
			buf = appendJSONStringField(buf, "verbosity", r.TextVerbosity, &tFirst)
		}
		buf = append(buf, '}')
	}

	buf = appendJSONFieldKey(buf, "input", &first)
	buf = append(buf, '[')
	itemFirst := true
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			continue
		case "tool":
			for _, p := range m.Parts {
				buf = appendResponsesCallOutput(buf, p, &itemFirst)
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
					buf = appendResponsesCallOutput(buf, p, &itemFirst)
				}
			}
			if hasThink {
				if !itemFirst {
					buf = append(buf, ',')
				} else {
					itemFirst = false
				}
				buf = append(buf, `{"type":"reasoning","summary":[`...)
				sFirst := true
				for _, p := range m.Parts {
					if p.Kind == KThinking && p.Text != "" {
						if !sFirst {
							buf = append(buf, ',')
						} else {
							sFirst = false
						}
						buf = append(buf, `{"type":"summary_text","text":`...)
						buf = appendJSONString(buf, p.Text)
						buf = append(buf, '}')
					}
				}
				buf = append(buf, "]}"...)
			}
			if hasImage || hasMedia {
				if !itemFirst {
					buf = append(buf, ',')
				} else {
					itemFirst = false
				}
				buf = append(buf, `{"type":"message","role":`...)
				buf = appendJSONString(buf, m.Role)
				buf = append(buf, `,"content":[`...)
				cpFirst := true
				for _, p := range m.Parts {
					switch p.Kind {
					case KText:
						if p.Text != "" {
							if !cpFirst {
								buf = append(buf, ',')
							} else {
								cpFirst = false
							}
							buf = append(buf, `{"type":"input_text","text":`...)
							buf = appendJSONString(buf, p.Text)
							buf = append(buf, '}')
						}
					case KImage:
						if p.Image == nil {
							continue
						}
						if uri := p.Image.DataURI(); uri != "" {
							if !cpFirst {
								buf = append(buf, ',')
							} else {
								cpFirst = false
							}
							buf = append(buf, `{"type":"input_image","image_url":`...)
							buf = appendJSONString(buf, uri)
							if p.Image.Detail != "" {
								buf = append(buf, `,"detail":`...)
								buf = appendJSONString(buf, p.Image.Detail)
							}
							buf = append(buf, '}')
						}
					case KMedia:
						if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
							continue
						}
						if !cpFirst {
							buf = append(buf, ',')
						} else {
							cpFirst = false
						}
						switch p.Media.MediaType {
						case "audio":
							fmtName := strings.TrimPrefix(strings.ToLower(p.Media.MimeType), "audio/")
							if fmtName == "" || fmtName == strings.ToLower(p.Media.MimeType) {
								fmtName = "wav"
							}
							buf = append(buf, `{"type":"input_audio","input_audio":{"data":`...)
							buf = appendJSONString(buf, p.Media.Data)
							buf = append(buf, `,"format":`...)
							buf = appendJSONString(buf, fmtName)
							buf = append(buf, "}}"...)
						case "video":
							vuri := appendMediaDataURI(p.Media, "video/mp4")
							buf = append(buf, `{"type":"video_url","video_url":{"url":`...)
							buf = appendJSONString(buf, vuri)
							if p.Media.FPS != nil && *p.Media.FPS > 0 {
								buf = append(buf, `,"fps":`...)
								buf = strconv.AppendInt(buf, int64(*p.Media.FPS), 10)
							}
							buf = append(buf, "}}"...)
						default: // document
							buf = append(buf, `{"type":"input_file"`...)
							if p.Media.Data != "" {
								buf = append(buf, `,"file_data":`...)
								buf = appendJSONString(buf, appendMediaDataURI(p.Media, "application/pdf"))
							}
							if p.Media.URL != "" {
								buf = append(buf, `,"file_url":`...)
								buf = appendJSONString(buf, p.Media.URL)
							}
							if p.Media.FileID != "" {
								buf = append(buf, `,"file_id":`...)
								buf = appendJSONString(buf, p.Media.FileID)
							}
							if p.Media.Filename != "" {
								buf = append(buf, `,"filename":`...)
								buf = appendJSONString(buf, p.Media.Filename)
							}
							buf = append(buf, '}')
						}
					}
				}
				buf = append(buf, "]}"...)
			} else if textParts == 1 {
				if !itemFirst {
					buf = append(buf, ',')
				} else {
					itemFirst = false
				}
				buf = append(buf, `{"type":"message","role":`...)
				buf = appendJSONString(buf, m.Role)
				buf = append(buf, `,"content":`...)
				buf = appendJSONString(buf, singleText)
				buf = append(buf, '}')
			} else if textParts > 1 {
				var sb strings.Builder
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						sb.WriteString(p.Text)
					}
				}
				if !itemFirst {
					buf = append(buf, ',')
				} else {
					itemFirst = false
				}
				buf = append(buf, `{"type":"message","role":`...)
				buf = appendJSONString(buf, m.Role)
				buf = append(buf, `,"content":`...)
				buf = appendJSONString(buf, sb.String())
				buf = append(buf, '}')
			}
			if hasCalls {
				for _, p := range m.Parts {
					if p.Kind != KToolCall {
						continue
					}
					if !itemFirst {
						buf = append(buf, ',')
					} else {
						itemFirst = false
					}
					buf = append(buf, `{"type":"function_call"`...)
					if p.Call.ID != "" {
						buf = append(buf, `,"call_id":`...)
						buf = appendJSONString(buf, p.Call.ID)
					}
					if p.Call.Name != "" {
						buf = append(buf, `,"name":`...)
						buf = appendJSONString(buf, p.Call.Name)
					}
					if p.Call.Arguments != "" {
						buf = append(buf, `,"arguments":`...)
						buf = appendJSONString(buf, p.Call.Arguments)
					}
					buf = append(buf, '}')
				}
			}
		}
	}
	buf = append(buf, ']')

	if len(r.Tools) > 0 {
		toolsStart := len(buf)
		buf = appendJSONFieldKey(buf, "tools", &first)
		buf = append(buf, '[')
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"type":"function"`...)
				if t.Name != "" {
					buf = append(buf, `,"name":`...)
					buf = appendJSONString(buf, t.Name)
				}
				if t.Description != "" {
					buf = append(buf, `,"description":`...)
					buf = appendJSONString(buf, t.Description)
				}
				if sc := bytes.TrimSpace(t.Schema); len(sc) > 0 && json.Valid(sc) {
					buf = append(buf, `,"parameters":`...)
					buf = append(buf, sc...)
				}
				buf = append(buf, '}')
				continue
			}
			if t.Vendor == PResponses && len(t.Raw) > 0 && json.Valid(bytes.TrimSpace(t.Raw)) {
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, bytes.TrimSpace(t.Raw)...)
				continue
			}
			switch normBuiltinToolType(tt) {
			case "web_search":
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				if resolvedDialect == DialectDoubao {
					buf = append(buf, `{"type":"web_search"}`...)
				} else {
					buf = append(buf, `{"type":"web_search_preview"}`...)
				}
			case "code_interpreter":
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"type":"code_interpreter"}`...)
			case "file_search":
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				buf = append(buf, `{"type":"file_search"}`...)
			case "shell", "apply_patch", "image_generation", "computer", "mcp":
				if emittedTools > 0 {
					buf = append(buf, ',')
				}
				emittedTools++
				emitTyp := normBuiltinToolType(tt)
				if emitTyp == "computer" {
					emitTyp = "computer_use_preview"
				}
				buf = append(buf, `{"type":`...)
				buf = appendJSONString(buf, emitTyp)
				buf = append(buf, '}')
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
	if resolvedDialect == DialectDoubao && r.ThinkingEnabled != nil {
		buf = appendJSONFieldKey(buf, "thinking", &first)
		if *r.ThinkingEnabled {
			buf = append(buf, `{"type":"enabled"}`...)
		} else {
			buf = append(buf, `{"type":"disabled"}`...)
		}
	}
	if r.ToolChoice != nil {
		buf, err = appendJSONMarshalField(buf, "tool_choice", convertToolChoice(r.ToolChoice, PResponses), &first)
		if err != nil {
			return nil, err
		}
	}
	if r.MaxTokens > 0 {
		buf = appendJSONIntValField(buf, "max_output_tokens", r.MaxTokens, &first)
	}
	if r.PreviousResponseID != "" {
		buf = appendJSONStringField(buf, "previous_response_id", r.PreviousResponseID, &first)
	}
	buf = appendJSONBoolField(buf, "store", r.Store, &first)
	buf = appendJSONBoolField(buf, "background", r.Background, &first)
	if r.Conversation != "" {
		buf = appendJSONStringField(buf, "conversation", r.Conversation, &first)
	}
	if len(r.Include) > 0 {
		buf = appendJSONFieldKey(buf, "include", &first)
		buf = append(buf, '[')
		for i, inc := range r.Include {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = appendJSONString(buf, inc)
		}
		buf = append(buf, ']')
	}
	buf = appendJSONIntField(buf, "max_tool_calls", r.MaxToolCalls, &first)
	buf = appendJSONRawField(buf, "prompt", r.PromptTemplate, &first)
	if r.ServiceTier != "" {
		buf = appendJSONStringField(buf, "service_tier", r.ServiceTier, &first)
	}
	if r.CacheKey != "" {
		buf = appendJSONStringField(buf, "prompt_cache_key", r.CacheKey, &first)
	}
	buf = appendJSONIntField(buf, "top_logprobs", r.TopLogprobs, &first)
	if r.User != "" {
		buf = appendJSONStringField(buf, "user", r.User, &first)
	}
	if r.Stream {
		buf = appendJSONBoolValField(buf, "stream", true, &first)
	}
	buf = append(buf, '}')
	return buf, nil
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
	case "response.refusal.delta":
		d.ds = append(d.ds, Delta{Kind: KText, Text: ev.Delta})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		d.ds = append(d.ds, Delta{Kind: KThinking, Text: ev.Delta})
	case "response.output_text.annotation.added":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: "annotation", ServerRaw: append([]byte(nil), data...)})
	case "response.web_search_call.completed", "response.code_interpreter_call.completed",
		"response.mcp_call.completed", "response.image_generation_call.completed":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: ev.Type, ServerRaw: append([]byte(nil), data...)})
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
