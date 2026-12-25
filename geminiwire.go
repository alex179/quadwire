package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Google Gemini wire codec.

type gVideoMeta struct {
	FPS         *int   `json:"fps,omitempty"`
	StartOffset string `json:"startOffset,omitempty"`
	EndOffset   string `json:"endOffset,omitempty"`
}

type gPart struct {
	Text                string          `json:"text,omitempty"`
	Thought             *bool           `json:"thought,omitempty"`
	ThoughtSignature    string          `json:"thoughtSignature,omitempty"`
	FunctionCall        *gFC            `json:"functionCall,omitempty"`
	FunctionResponse    *gFR            `json:"functionResponse,omitempty"`
	Data                *gInlineData    `json:"inlineData,omitempty"`
	FileData            *gFileData      `json:"fileData,omitempty"`
	VideoMetadata       *gVideoMeta     `json:"videoMetadata,omitempty"`
	ExecutableCode      json.RawMessage `json:"executableCode,omitempty"`
	CodeExecutionResult json.RawMessage `json:"codeExecutionResult,omitempty"`
}

type gFC struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type gFR struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response,omitempty"`
}

type gInlineData struct {
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

type gFileData struct {
	MimeType string `json:"mimeType,omitempty"`
	FileURI  string `json:"fileUri,omitempty"`
}

type gContent struct {
	Role  string  `json:"role,omitempty"`
	Parts []gPart `json:"parts,omitempty"`
}

type gDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type gTool struct {
	FunctionDeclarations []gDecl         `json:"functionDeclarations,omitempty"`
	GoogleSearch         json.RawMessage `json:"googleSearch,omitempty"`
	GoogleMaps           json.RawMessage `json:"googleMaps,omitempty"`
	CodeExecution        json.RawMessage `json:"codeExecution,omitempty"`
	URLContext           json.RawMessage `json:"urlContext,omitempty"`
	ComputerUse          json.RawMessage `json:"computerUse,omitempty"`
}

type gFuncCallingCfg struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type gToolConfig struct {
	FunctionCallingConfig *gFuncCallingCfg `json:"functionCallingConfig,omitempty"`
	RetrievalConfig       json.RawMessage  `json:"retrievalConfig,omitempty"`
}

type gThinkingCfg struct {
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
}

type gGenCfg struct {
	MaxOutputTokens    *int            `json:"maxOutputTokens,omitempty"`
	Temperature        *float64        `json:"temperature,omitempty"`
	TopP               *float64        `json:"topP,omitempty"`
	TopK               *int            `json:"topK,omitempty"`
	Seed               *int            `json:"seed,omitempty"`
	PresencePenalty    *float64        `json:"presencePenalty,omitempty"`
	FrequencyPenalty   *float64        `json:"frequencyPenalty,omitempty"`
	StopSequences      json.RawMessage `json:"stopSequences,omitempty"`
	ResponseMimeType   string          `json:"responseMimeType,omitempty"`
	ResponseSchema     json.RawMessage `json:"responseSchema,omitempty"`
	ServiceTier        string          `json:"serviceTier,omitempty"`
	MediaResolution    string          `json:"mediaResolution,omitempty"`
	ResponseModalities []string        `json:"responseModalities,omitempty"`
	SpeechConfig       json.RawMessage `json:"speechConfig,omitempty"`
	ThinkingConfig     *gThinkingCfg   `json:"thinkingConfig,omitempty"`
}

type gReq struct {
	Contents          []gContent      `json:"contents"`
	SystemInstruction *gContent       `json:"systemInstruction,omitempty"`
	Tools             []gTool         `json:"tools,omitempty"`
	ToolConfig        *gToolConfig    `json:"toolConfig,omitempty"`
	GenerationConfig  *gGenCfg        `json:"generationConfig,omitempty"`
	SafetySettings    json.RawMessage `json:"safetySettings,omitempty"`
	CachedContent     string          `json:"cachedContent,omitempty"`
}

type gUsage struct {
	PromptTokenCount        int `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
}

type gCandidate struct {
	Content           gContent        `json:"content"`
	FinishReason      string          `json:"finishReason,omitempty"`
	GroundingMetadata json.RawMessage `json:"groundingMetadata,omitempty"`
}

type gResp struct {
	Candidates    []gCandidate `json:"candidates"`
	UsageMetadata *gUsage      `json:"usageMetadata,omitempty"`
}

// Single-pass parse structs used by parseGemini to avoid intermediate raw allocations.
type gParsedFRResponse struct {
	text string
}

func (r *gParsedFRResponse) UnmarshalJSON(data []byte) error {
	switch firstNonSpace(data) {
	case '"':
		return json.Unmarshal(data, &r.text)
	case '{':
		if s, ok := unwrapSingleResultJSON(data); ok {
			r.text = s
		} else {
			r.text = string(data)
		}
	default:
		r.text = string(data)
	}
	return nil
}

type gParseFR struct {
	ID       string            `json:"id,omitempty"`
	Name     string            `json:"name"`
	Response gParsedFRResponse `json:"response,omitempty"`
}

type gParsePart struct {
	Text             string       `json:"text,omitempty"`
	Thought          *bool        `json:"thought,omitempty"`
	ThoughtSignature string       `json:"thoughtSignature,omitempty"`
	FunctionCall     *gFC         `json:"functionCall,omitempty"`
	FunctionResponse *gParseFR    `json:"functionResponse,omitempty"`
	Data             *gInlineData `json:"inlineData,omitempty"`
	FileData         *gFileData   `json:"fileData,omitempty"`
	VideoMetadata    *gVideoMeta  `json:"videoMetadata,omitempty"`
}

type gParseContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []gParsePart `json:"parts,omitempty"`
}

type gParseReq struct {
	Contents          []gParseContent `json:"contents"`
	SystemInstruction *gParseContent  `json:"systemInstruction,omitempty"`
	Tools             []gTool         `json:"tools,omitempty"`
	ToolConfig        *gToolConfig    `json:"toolConfig,omitempty"`
	GenerationConfig  *gGenCfg        `json:"generationConfig,omitempty"`
	SafetySettings    json.RawMessage `json:"safetySettings,omitempty"`
	CachedContent     string          `json:"cachedContent,omitempty"`
}

func parseGemini(body []byte) (*Request, error) {
	var r gParseReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		SafetySettings: r.SafetySettings,
		CachedContent:  r.CachedContent,
	}
	if r.SystemInstruction != nil {
		for _, p := range r.SystemInstruction.Parts {
			if p.Text != "" {
				req.System = append(req.System, Part{Kind: KText, Text: p.Text})
			}
		}
	}
	if r.ToolConfig != nil {
		req.ToolChoice = toolChoiceFromGemini(r.ToolConfig)
		req.RetrievalConfig = r.ToolConfig.RetrievalConfig
	}
	if r.GenerationConfig != nil {
		g := r.GenerationConfig
		if g.MaxOutputTokens != nil {
			req.MaxTokens = *g.MaxOutputTokens
		}
		req.Temperature = g.Temperature
		req.TopP = g.TopP
		req.TopK = g.TopK
		req.Seed = g.Seed
		req.PresencePenalty = g.PresencePenalty
		req.FrequencyPenalty = g.FrequencyPenalty
		req.Stop = g.StopSequences
		req.ResponseMimeType = g.ResponseMimeType
		req.ResponseSchema = g.ResponseSchema
		req.ServiceTier = g.ServiceTier
		req.MediaResolution = g.MediaResolution
		req.Modalities = g.ResponseModalities
		req.SpeechConfig = g.SpeechConfig
		if g.ThinkingConfig != nil {
			if g.ThinkingConfig.ThinkingBudget != nil {
				req.ThinkingBudget = *g.ThinkingConfig.ThinkingBudget
			}
			req.ThinkingLevel = g.ThinkingConfig.ThinkingLevel
			if req.Reasoning == "" && g.ThinkingConfig.ThinkingLevel != "" {
				req.Reasoning = normThinkingLevel(g.ThinkingConfig.ThinkingLevel)
			}
			req.IncludeThoughts = g.ThinkingConfig.IncludeThoughts
		}
	}
	for _, t := range r.Tools {
		for _, d := range t.FunctionDeclarations {
			req.Tools = append(req.Tools, Tool{Type: "function", Name: d.Name, Description: d.Description, Schema: d.Parameters, Vendor: PGemini})
		}
		if len(t.GoogleSearch) > 0 {
			req.Tools = append(req.Tools, Tool{Type: "web_search", Vendor: PGemini, Raw: mustJSON(map[string]json.RawMessage{"googleSearch": t.GoogleSearch})})
		}
		if len(t.GoogleMaps) > 0 {
			req.Tools = append(req.Tools, Tool{Type: "google_maps", Vendor: PGemini, Raw: mustJSON(map[string]json.RawMessage{"googleMaps": t.GoogleMaps})})
		}
		if len(t.CodeExecution) > 0 {
			req.Tools = append(req.Tools, Tool{Type: "code_interpreter", Vendor: PGemini, Raw: mustJSON(map[string]json.RawMessage{"codeExecution": t.CodeExecution})})
		}
		if len(t.URLContext) > 0 {
			req.Tools = append(req.Tools, Tool{Type: "url_context", Vendor: PGemini, Raw: mustJSON(map[string]json.RawMessage{"urlContext": t.URLContext})})
		}
		if len(t.ComputerUse) > 0 {
			req.Tools = append(req.Tools, Tool{Type: "computer", Vendor: PGemini, Raw: mustJSON(map[string]json.RawMessage{"computerUse": t.ComputerUse})})
		}
	}
	req.Messages = make([]Message, 0, len(r.Contents))
	for _, c := range r.Contents {
		role := "user"
		if c.Role == "model" {
			role = "assistant"
		}
		msg := Message{Role: role, Parts: make([]Part, 0, len(c.Parts))}
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				args := "{}"
				if len(p.FunctionCall.Args) > 0 {
					args = string(p.FunctionCall.Args)
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Arguments: args}})
			case p.FunctionResponse != nil:
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: p.FunctionResponse.ID, Name: p.FunctionResponse.Name, Content: p.FunctionResponse.Response.text}})
			case p.Data != nil:
				if p.Data.MimeType == "" || strings.HasPrefix(strings.ToLower(p.Data.MimeType), "image/") {
					msg.Parts = append(msg.Parts, Part{
						Kind:   KImage,
						Image:  &ImagePart{MimeType: p.Data.MimeType, Data: p.Data.Data},
						Images: []string{p.Data.MimeType, p.Data.Data},
					})
				} else {
					var fps *int
					if p.Data.MimeType != "" && strings.HasPrefix(strings.ToLower(p.Data.MimeType), "video/") && p.VideoMetadata != nil {
						fps = p.VideoMetadata.FPS
					}
					msg.Parts = append(msg.Parts, Part{
						Kind:  KMedia,
						Media: &MediaPart{MediaType: inferMediaTypeFromMime(p.Data.MimeType), MimeType: p.Data.MimeType, Data: p.Data.Data, FPS: fps},
					})
				}
			case p.FileData != nil:
				if p.FileData.MimeType == "" || strings.HasPrefix(strings.ToLower(p.FileData.MimeType), "image/") {
					msg.Parts = append(msg.Parts, Part{
						Kind:   KImage,
						Image:  &ImagePart{URL: p.FileData.FileURI, MimeType: p.FileData.MimeType},
						Images: []string{p.FileData.MimeType, p.FileData.FileURI},
					})
				} else {
					var fps *int
					if p.VideoMetadata != nil {
						fps = p.VideoMetadata.FPS
					}
					msg.Parts = append(msg.Parts, Part{
						Kind:  KMedia,
						Media: &MediaPart{MediaType: inferMediaTypeFromMime(p.FileData.MimeType), MimeType: p.FileData.MimeType, URL: p.FileData.FileURI, FPS: fps},
					})
				}
			case p.Thought != nil && *p.Thought:
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: p.Text, Thought: true, Signature: p.ThoughtSignature, SignedBy: PGemini})
			case p.Text != "":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: p.Text})
			}
		}
		if len(msg.Parts) > 0 {
			req.Messages = append(req.Messages, msg)
		}
	}
	return req, nil
}

func geminiMsgHasParts(parts []Part) bool {
	for _, p := range parts {
		switch p.Kind {
		case KText, KThinking, KToolCall, KToolResult:
			return true
		case KImage:
			if p.Image != nil && (p.Image.Data != "" || p.Image.URL != "") {
				return true
			}
		case KMedia:
			if p.Media != nil && (p.Media.Data != "" || p.Media.URL != "" || p.Media.FileID != "") {
				return true
			}
		case KServerBlock:
			if (p.SealedBy == "" || p.SealedBy == PGemini) && (p.ServerType == "executable_code" || p.ServerType == "code_execution_result") && len(p.ServerRaw) > 0 {
				return true
			}
		}
	}
	return false
}

func buildGemini(r *Request) ([]byte, error) {
	var callIDToName map[string]string
	resolveCallName := func(id string) string {
		if id == "" {
			return "tool"
		}
		if callIDToName == nil {
			callIDToName = make(map[string]string)
			for _, m := range r.Messages {
				for _, p := range m.Parts {
					if p.Kind == KToolCall && p.Call.ID != "" && p.Call.Name != "" {
						callIDToName[p.Call.ID] = p.Call.Name
					}
				}
			}
		}
		if name := callIDToName[id]; name != "" {
			return name
		}
		return "tool"
	}

	buf := make([]byte, 0, estimateBuildBytes(r))
	buf = append(buf, '{')
	first := true

	buf = appendJSONFieldKey(buf, "contents", &first)
	buf = append(buf, '[')
	cFirst := true
	hasSys := false
	for _, p := range r.System {
		if p.Kind == KText && p.Text != "" {
			hasSys = true
			break
		}
	}
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			if !hasSys {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						hasSys = true
						break
					}
				}
			}
			continue
		}
		if !geminiMsgHasParts(m.Parts) {
			continue
		}
		if !cFirst {
			buf = append(buf, ',')
		} else {
			cFirst = false
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		buf = append(buf, `{"role":`...)
		buf = appendJSONString(buf, role)
		buf = append(buf, `,"parts":[`...)
		pFirst := true
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				if p.Text != "" {
					buf = append(buf, `{"text":`...)
					buf = appendJSONString(buf, p.Text)
					buf = append(buf, '}')
				} else {
					buf = append(buf, "{}"...)
				}
			case KImage:
				if p.Image == nil || (p.Image.Data == "" && p.Image.URL == "") {
					continue
				}
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				if p.Image.Data != "" {
					mime := p.Image.MimeType
					if mime == "" {
						mime = "image/png"
					}
					buf = append(buf, `{"inlineData":{"mimeType":`...)
					buf = appendJSONString(buf, mime)
					buf = append(buf, `,"data":`...)
					buf = appendJSONString(buf, p.Image.Data)
					buf = append(buf, "}}"...)
				} else {
					buf = append(buf, `{"fileData":{`...)
					fFirst := true
					if p.Image.MimeType != "" {
						buf = appendJSONStringField(buf, "mimeType", p.Image.MimeType, &fFirst)
					}
					buf = appendJSONStringField(buf, "fileUri", p.Image.URL, &fFirst)
					buf = append(buf, "}}"...)
				}
			case KMedia:
				if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
					continue
				}
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				mime := p.Media.MimeType
				if mime == "" {
					switch p.Media.MediaType {
					case "audio":
						mime = "audio/wav"
					case "video":
						mime = "video/mp4"
					default:
						mime = "application/pdf"
					}
				}
				if p.Media.Data != "" {
					buf = append(buf, `{"inlineData":{"mimeType":`...)
					buf = appendJSONString(buf, mime)
					buf = append(buf, `,"data":`...)
					buf = appendJSONString(buf, p.Media.Data)
					buf = append(buf, '}')
					if p.Media.FPS != nil && *p.Media.FPS > 0 {
						buf = append(buf, `,"videoMetadata":{"fps":`...)
						buf = strconv.AppendInt(buf, int64(*p.Media.FPS), 10)
						buf = append(buf, '}')
					}
					buf = append(buf, '}')
				} else {
					uri := p.Media.URL
					if uri == "" {
						uri = p.Media.FileID
					}
					buf = append(buf, `{"fileData":{"mimeType":`...)
					buf = appendJSONString(buf, mime)
					buf = append(buf, `,"fileUri":`...)
					buf = appendJSONString(buf, uri)
					buf = append(buf, '}')
					if p.Media.FPS != nil && *p.Media.FPS > 0 {
						buf = append(buf, `,"videoMetadata":{"fps":`...)
						buf = strconv.AppendInt(buf, int64(*p.Media.FPS), 10)
						buf = append(buf, '}')
					}
					buf = append(buf, '}')
				}
			case KThinking:
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				sig := ""
				if p.SignedBy == "" || p.SignedBy == PGemini {
					sig = p.Signature
				}
				buf = append(buf, `{"thought":true`...)
				if p.Text != "" {
					buf = append(buf, `,"text":`...)
					buf = appendJSONString(buf, p.Text)
				}
				if sig != "" {
					buf = append(buf, `,"thoughtSignature":`...)
					buf = appendJSONString(buf, sig)
				}
				buf = append(buf, '}')
			case KToolCall:
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				buf = append(buf, `{"functionCall":{`...)
				fcFirst := true
				if p.Call.ID != "" {
					buf = appendJSONStringField(buf, "id", p.Call.ID, &fcFirst)
				}
				buf = appendJSONStringField(buf, "name", p.Call.Name, &fcFirst)
				buf = appendJSONFieldKey(buf, "args", &fcFirst)
				buf = appendJSONValidObject(buf, p.Call.Arguments)
				buf = append(buf, "}}"...)
			case KToolResult:
				if !pFirst {
					buf = append(buf, ',')
				} else {
					pFirst = false
				}
				name := p.Result.Name
				if name == "" {
					name = resolveCallName(p.Result.ID)
				}
				buf = append(buf, `{"functionResponse":{`...)
				frFirst := true
				if p.Result.ID != "" {
					buf = appendJSONStringField(buf, "id", p.Result.ID, &frFirst)
				}
				buf = appendJSONStringField(buf, "name", name, &frFirst)
				buf = appendJSONFieldKey(buf, "response", &frFirst)
				buf = appendJSONValidObjectOrWrap(buf, p.Result.Content)
				buf = append(buf, "}}"...)
			case KServerBlock:
				if (p.SealedBy == "" || p.SealedBy == PGemini) && len(bytes.TrimSpace(p.ServerRaw)) > 0 {
					raw := bytes.TrimSpace(p.ServerRaw)
					switch p.ServerType {
					case "executable_code":
						if !pFirst {
							buf = append(buf, ',')
						} else {
							pFirst = false
						}
						buf = append(buf, `{"executableCode":`...)
						buf = append(buf, raw...)
						buf = append(buf, '}')
					case "code_execution_result":
						if !pFirst {
							buf = append(buf, ',')
						} else {
							pFirst = false
						}
						buf = append(buf, `{"codeExecutionResult":`...)
						buf = append(buf, raw...)
						buf = append(buf, '}')
					}
				}
			}
		}
		buf = append(buf, "]}"...)
	}
	buf = append(buf, ']')

	if hasSys {
		buf = appendJSONFieldKey(buf, "systemInstruction", &first)
		buf = append(buf, `{"role":"user","parts":[`...)
		sFirst := true
		for _, p := range r.System {
			if p.Kind == KText && p.Text != "" {
				if !sFirst {
					buf = append(buf, ',')
				} else {
					sFirst = false
				}
				buf = append(buf, `{"text":`...)
				buf = appendJSONString(buf, p.Text)
				buf = append(buf, '}')
			}
		}
		for _, m := range r.Messages {
			if m.Role == "system" || m.Role == "developer" {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						if !sFirst {
							buf = append(buf, ',')
						} else {
							sFirst = false
						}
						buf = append(buf, `{"text":`...)
						buf = appendJSONString(buf, p.Text)
						buf = append(buf, '}')
					}
				}
			}
		}
		buf = append(buf, "]}"...)
	}

	if len(r.Tools) > 0 {
		toolsStart := len(buf)
		buf = appendJSONFieldKey(buf, "tools", &first)
		buf = append(buf, '[')
		emittedGroups := 0
		funcCount := 0
		for _, t := range r.Tools {
			if t.Type == "" || t.Type == "function" {
				if funcCount == 0 {
					if emittedGroups > 0 {
						buf = append(buf, ',')
					}
					emittedGroups++
					buf = append(buf, `{"functionDeclarations":[`...)
				} else {
					buf = append(buf, ',')
				}
				funcCount++
				buf = append(buf, `{"name":`...)
				buf = appendJSONString(buf, t.Name)
				if t.Description != "" {
					buf = append(buf, `,"description":`...)
					buf = appendJSONString(buf, t.Description)
				}
				if sc := bytes.TrimSpace(t.Schema); len(sc) > 0 && json.Valid(sc) {
					buf = append(buf, `,"parameters":`...)
					buf = append(buf, sc...)
				}
				buf = append(buf, '}')
			}
		}
		if funcCount > 0 {
			buf = append(buf, "]}"...)
		}
		for _, t := range r.Tools {
			if t.Type == "" || t.Type == "function" {
				continue
			}
			if t.Vendor == PGemini && len(t.Raw) > 0 && json.Valid(bytes.TrimSpace(t.Raw)) {
				if emittedGroups > 0 {
					buf = append(buf, ',')
				}
				emittedGroups++
				buf = append(buf, bytes.TrimSpace(t.Raw)...)
				continue
			}
			switch normBuiltinToolType(t.Type) {
			case "web_search":
				if emittedGroups > 0 {
					buf = append(buf, ',')
				}
				emittedGroups++
				buf = append(buf, `{"googleSearch":{}}`...)
			case "code_interpreter":
				if emittedGroups > 0 {
					buf = append(buf, ',')
				}
				emittedGroups++
				buf = append(buf, `{"codeExecution":{}}`...)
			case "url_context":
				if emittedGroups > 0 {
					buf = append(buf, ',')
				}
				emittedGroups++
				buf = append(buf, `{"urlContext":{}}`...)
			case "google_maps":
				if emittedGroups > 0 {
					buf = append(buf, ',')
				}
				emittedGroups++
				buf = append(buf, `{"googleMaps":{}}`...)
			}
		}
		if emittedGroups == 0 {
			buf = buf[:toolsStart]
			if len(buf) == 1 {
				first = true
			}
		} else {
			buf = append(buf, ']')
		}
	}

	if r.ToolChoice != nil || len(bytes.TrimSpace(r.RetrievalConfig)) > 0 {
		var tc *gToolConfig
		if r.ToolChoice != nil {
			tc = geminiToolConfigOf(r.ToolChoice)
		}
		if tc == nil && len(bytes.TrimSpace(r.RetrievalConfig)) > 0 {
			tc = &gToolConfig{}
		}
		if tc != nil {
			if len(bytes.TrimSpace(r.RetrievalConfig)) > 0 && json.Valid(bytes.TrimSpace(r.RetrievalConfig)) {
				tc.RetrievalConfig = bytes.TrimSpace(r.RetrievalConfig)
			}
			var err error
			buf, err = appendJSONMarshalField(buf, "toolConfig", tc, &first)
			if err != nil {
				return nil, err
			}
		}
	}

	respMime, respSchema := buildGeminiResponseSchema(r)
	stopArr := stopSequencesArray(r.Stop)
	level := r.ThinkingLevel
	if level == "" && r.Reasoning != "" {
		level = normThinkingLevel(r.Reasoning)
	}
	hasThinkingCfg := r.ThinkingBudget > 0 || level != "" || r.IncludeThoughts
	hasGenCfg := r.Temperature != nil || r.TopP != nil || r.TopK != nil || r.Seed != nil ||
		r.PresencePenalty != nil || r.FrequencyPenalty != nil || len(stopArr) > 0 ||
		respMime != "" || len(respSchema) > 0 || r.ServiceTier != "" ||
		r.MediaResolution != "" || len(r.Modalities) > 0 || len(bytes.TrimSpace(r.SpeechConfig)) > 0 ||
		hasThinkingCfg || r.MaxTokens > 0

	if hasGenCfg {
		buf = appendJSONFieldKey(buf, "generationConfig", &first)
		buf = append(buf, '{')
		gFirst := true
		if r.MaxTokens > 0 {
			buf = appendJSONIntValField(buf, "maxOutputTokens", r.MaxTokens, &gFirst)
		}
		var err error
		buf, err = appendJSONFloatField(buf, "temperature", r.Temperature, &gFirst)
		if err != nil {
			return nil, err
		}
		buf, err = appendJSONFloatField(buf, "topP", r.TopP, &gFirst)
		if err != nil {
			return nil, err
		}
		buf = appendJSONIntField(buf, "topK", r.TopK, &gFirst)
		buf = appendJSONIntField(buf, "seed", r.Seed, &gFirst)
		buf, err = appendJSONFloatField(buf, "presencePenalty", r.PresencePenalty, &gFirst)
		if err != nil {
			return nil, err
		}
		buf, err = appendJSONFloatField(buf, "frequencyPenalty", r.FrequencyPenalty, &gFirst)
		if err != nil {
			return nil, err
		}
		buf = appendJSONRawField(buf, "stopSequences", stopArr, &gFirst)
		if respMime != "" {
			buf = appendJSONStringField(buf, "responseMimeType", respMime, &gFirst)
		}
		buf = appendJSONRawField(buf, "responseSchema", respSchema, &gFirst)
		if r.ServiceTier != "" {
			buf = appendJSONStringField(buf, "serviceTier", r.ServiceTier, &gFirst)
		}
		if r.MediaResolution != "" {
			buf = appendJSONStringField(buf, "mediaResolution", r.MediaResolution, &gFirst)
		}
		if len(r.Modalities) > 0 {
			buf = appendJSONFieldKey(buf, "responseModalities", &gFirst)
			buf = append(buf, '[')
			for i, m := range r.Modalities {
				if i > 0 {
					buf = append(buf, ',')
				}
				buf = appendJSONString(buf, strings.ToUpper(strings.TrimSpace(m)))
			}
			buf = append(buf, ']')
		}
		buf = appendJSONRawField(buf, "speechConfig", r.SpeechConfig, &gFirst)
		if hasThinkingCfg {
			buf = appendJSONFieldKey(buf, "thinkingConfig", &gFirst)
			buf = append(buf, '{')
			tcFirst := true
			if r.ThinkingBudget > 0 {
				buf = appendJSONIntValField(buf, "thinkingBudget", r.ThinkingBudget, &tcFirst)
			}
			if level != "" {
				buf = appendJSONStringField(buf, "thinkingLevel", level, &tcFirst)
			}
			if r.IncludeThoughts {
				buf = appendJSONBoolValField(buf, "includeThoughts", true, &tcFirst)
			}
			buf = append(buf, '}')
		}
		buf = append(buf, '}')
	}

	buf = appendJSONRawField(buf, "safetySettings", r.SafetySettings, &first)
	if r.CachedContent != "" {
		buf = appendJSONStringField(buf, "cachedContent", r.CachedContent, &first)
	}
	buf = append(buf, '}')
	return buf, nil
}

type geminiStreamDecoder struct {
	ds          []Delta
	nextToolIdx int
}

func newGeminiStreamDecoder() streamDecoder { return &geminiStreamDecoder{} }

func (d *geminiStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var c gResp
	if json.Unmarshal(data, &c) != nil {
		return nil, nil
	}
	d.ds = d.ds[:0]
	for _, cand := range c.Candidates {
		for _, p := range cand.Content.Parts {
			switch {
			case p.FunctionCall != nil:
				args := "{}"
				if len(p.FunctionCall.Args) > 0 {
					args = string(p.FunctionCall.Args)
				}
				d.ds = append(d.ds, Delta{
					Kind:      KToolCall,
					ToolIndex: d.nextToolIdx,
					ToolID:    p.FunctionCall.ID,
					ToolName:  p.FunctionCall.Name,
					ArgsDelta: args,
				})
				d.nextToolIdx++
			case p.Thought != nil && *p.Thought:
				d.ds = append(d.ds, Delta{
					Kind:           KThinking,
					Text:           p.Text,
					SignatureDelta: p.ThoughtSignature,
					SignedBy:       PGemini,
				})
			case p.Text != "":
				d.ds = append(d.ds, Delta{Kind: KText, Text: p.Text})
			}
			if len(p.ExecutableCode) > 0 {
				d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PGemini, ServerType: "executable_code", ServerRaw: p.ExecutableCode})
			}
			if len(p.CodeExecutionResult) > 0 {
				d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PGemini, ServerType: "code_execution_result", ServerRaw: p.CodeExecutionResult})
			}
		}
		if cand.FinishReason != "" {
			d.ds = append(d.ds, Delta{Finish: normFinish(cand.FinishReason)})
		}
		if len(cand.GroundingMetadata) > 0 {
			d.ds = append(d.ds, Delta{
				Kind:       KServerBlock,
				SignedBy:   PGemini,
				ServerType: "grounding",
				ServerRaw:  cand.GroundingMetadata,
			})
		}
	}
	if c.UsageMetadata != nil {
		u := c.UsageMetadata
		d.ds = append(d.ds, Delta{Usage: &Usage{
			Prompt:     u.PromptTokenCount,
			Completion: u.CandidatesTokenCount,
			Reasoning:  u.ThoughtsTokenCount,
			CachedRead: u.CachedContentTokenCount,
			Protocol:   PGemini,
			Counted:    true,
		}})
	}
	return d.ds, nil
}

func (d *geminiStreamDecoder) Flush() []Delta { return nil }

type geminiPendingTool struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

type geminiStreamEncoder struct {
	buf           bytes.Buffer
	pendingTools  []*geminiPendingTool
	pendingFinish string
	pendingUsage  *Usage
	finished      bool
}

func newGeminiStreamEncoder() streamEncoder { return &geminiStreamEncoder{} }

func (e *geminiStreamEncoder) appendChunk(parts []gPart, finish string, usage *gUsage) error {
	c := gResp{
		Candidates: []gCandidate{{
			Content:      gContent{Role: "model", Parts: parts},
			FinishReason: finish,
		}},
		UsageMetadata: usage,
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	e.buf.WriteString("data: ")
	e.buf.Write(b)
	e.buf.WriteString("\n\n")
	return nil
}

func (e *geminiStreamEncoder) flushTools() error {
	if len(e.pendingTools) == 0 {
		return nil
	}
	parts := make([]gPart, 0, len(e.pendingTools))
	for _, pt := range e.pendingTools {
		parts = append(parts, gPart{
			FunctionCall: &gFC{
				ID:   pt.id,
				Name: pt.name,
				Args: validJSONObject(pt.args.String()),
			},
		})
	}
	e.pendingTools = nil
	return e.appendChunk(parts, "", nil)
}

func (e *geminiStreamEncoder) toolFor(idx int) *geminiPendingTool {
	for _, pt := range e.pendingTools {
		if pt.index == idx {
			return pt
		}
	}
	pt := &geminiPendingTool{index: idx}
	e.pendingTools = append(e.pendingTools, pt)
	return pt
}

func (e *geminiStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	switch {
	case d.Done:
		if err := e.finishStream(); err != nil {
			return nil, err
		}
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.flushTools(); err != nil {
			return nil, err
		}
		e.pendingFinish = d.Finish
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
		pt := e.toolFor(d.ToolIndex)
		if d.ToolID != "" {
			pt.id = d.ToolID
		}
		if d.ToolName != "" {
			pt.name = d.ToolName
		}
		if d.ArgsDelta != "" {
			pt.args.WriteString(d.ArgsDelta)
		}
	case d.Kind == KThinking:
		sig := ""
		if d.SignedBy == "" || d.SignedBy == PGemini {
			sig = d.SignatureDelta
		}
		if d.Text == "" && sig == "" {
			return nil, nil
		}
		if err := e.flushTools(); err != nil {
			return nil, err
		}
		e.buf.WriteString(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString(`,"thought":true`)
		if sig != "" {
			e.buf.WriteString(`,"thoughtSignature":`)
			writeJSONString(&e.buf, sig)
		}
		e.buf.WriteString("}]}}]}\n\n")
	default: // KText
		if err := e.flushTools(); err != nil {
			return nil, err
		}
		e.buf.WriteString(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString("}]}}]}\n\n")
	}
	return e.buf.Bytes(), nil
}

func (e *geminiStreamEncoder) finishStream() error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err := e.flushTools(); err != nil {
		return err
	}
	if e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	var usage *gUsage
	if e.pendingUsage != nil {
		usage = &gUsage{
			PromptTokenCount:        e.pendingUsage.Prompt,
			CandidatesTokenCount:    e.pendingUsage.Completion,
			ThoughtsTokenCount:      e.pendingUsage.Reasoning,
			CachedContentTokenCount: e.pendingUsage.CachedRead,
		}
	}
	fin := ""
	if e.pendingFinish != "" {
		fin = geminiFinishOf(e.pendingFinish)
	}
	return e.appendChunk([]gPart{}, fin, usage)
}

func (e *geminiStreamEncoder) Flush() ([]byte, error) {
	e.buf.Reset()
	if err := e.finishStream(); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}
