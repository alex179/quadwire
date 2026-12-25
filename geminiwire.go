package quadwire

import (
	"bytes"
	"encoding/json"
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

func parseGemini(body []byte) (*Request, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	req := &Request{}
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "safetySettings":
				req.SafetySettings = c.raw()
			case "cachedContent":
				req.CachedContent = c.s()
			case "systemInstruction":
				parseGeminiSysInstr(&c, req)
			case "toolConfig":
				parseGeminiToolConfig(&c, req)
			case "generationConfig":
				parseGeminiGenConfig(&c, req)
			case "tools":
				parseGeminiTools(&c, req)
			case "contents":
				parseGeminiContents(&c, req)
			default:
				c.skip()
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	return req, nil
}

func parseGeminiSysInstr(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	f, empty, ok := c.enterObj()
	if !ok || empty {
		return
	}
	for k, more := c.key(&f); more; k, more = c.key(&f) {
		if string(k) == "parts" {
			if c.consumeNull() {
				continue
			}
			pf, pe, pok := c.enterArr()
			if !pok || pe {
				continue
			}
			for c.elem(&pf) {
				if c.consumeNull() {
					continue
				}
				ef, ee, eok := c.enterObj()
				if !eok || ee {
					continue
				}
				for ek, emore := c.key(&ef); emore; ek, emore = c.key(&ef) {
					if string(ek) == "text" {
						if txt := c.s(); txt != "" {
							req.System = append(req.System, Part{Kind: KText, Text: txt})
						}
					} else {
						c.skip()
					}
				}
			}
		} else {
			c.skip()
		}
	}
}

func parseGeminiToolConfig(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	f, empty, ok := c.enterObj()
	if !ok || empty {
		return
	}
	var cfg gToolConfig
	for k, more := c.key(&f); more; k, more = c.key(&f) {
		switch string(k) {
		case "retrievalConfig":
			req.RetrievalConfig = c.raw()
		case "functionCallingConfig":
			if c.consumeNull() {
				continue
			}
			ff, fe, fok := c.enterObj()
			if !fok || fe {
				continue
			}
			fcc := &gFuncCallingCfg{}
			for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
				switch string(fk) {
				case "mode":
					fcc.Mode = c.s()
				case "allowedFunctionNames":
					fcc.AllowedFunctionNames = c.strArr()
				default:
					c.skip()
				}
			}
			cfg.FunctionCallingConfig = fcc
		default:
			c.skip()
		}
	}
	req.ToolChoice = toolChoiceFromGemini(&cfg)
}

func parseGeminiGenConfig(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	f, empty, ok := c.enterObj()
	if !ok || empty {
		return
	}
	for k, more := c.key(&f); more; k, more = c.key(&f) {
		switch string(k) {
		case "maxOutputTokens":
			if mt, ok2 := c.readInt(); ok2 {
				req.MaxTokens = mt
			}
		case "temperature":
			req.Temperature = c.readFloatPtr()
		case "topP":
			req.TopP = c.readFloatPtr()
		case "topK":
			req.TopK = c.readIntPtr()
		case "seed":
			req.Seed = c.readIntPtr()
		case "presencePenalty":
			req.PresencePenalty = c.readFloatPtr()
		case "frequencyPenalty":
			req.FrequencyPenalty = c.readFloatPtr()
		case "stopSequences":
			req.Stop = c.raw()
		case "responseMimeType":
			req.ResponseMimeType = c.s()
		case "responseSchema":
			req.ResponseSchema = c.raw()
		case "serviceTier":
			req.ServiceTier = c.s()
		case "mediaResolution":
			req.MediaResolution = c.s()
		case "responseModalities":
			req.Modalities = c.strArr()
		case "speechConfig":
			req.SpeechConfig = c.raw()
		case "thinkingConfig":
			parseGeminiThinkingConfig(c, req)
		default:
			c.skip()
		}
	}
}

func parseGeminiThinkingConfig(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	f, empty, ok := c.enterObj()
	if !ok || empty {
		return
	}
	for k, more := c.key(&f); more; k, more = c.key(&f) {
		switch string(k) {
		case "thinkingBudget":
			req.ThinkingBudget, _ = c.readInt()
		case "thinkingLevel":
			req.ThinkingLevel = c.s()
			if req.Reasoning == "" && req.ThinkingLevel != "" {
				req.Reasoning = normThinkingLevel(req.ThinkingLevel)
			}
		case "includeThoughts":
			req.IncludeThoughts, _ = c.readBool()
		default:
			c.skip()
		}
	}
}

func parseGeminiTools(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	af, ae, aok := c.enterArr()
	if !aok || ae {
		return
	}
	for c.elem(&af) {
		if c.consumeNull() {
			continue
		}
		ef, ee, eok := c.enterObj()
		if !eok || ee {
			continue
		}
		for tk, tmore := c.key(&ef); tmore; tk, tmore = c.key(&ef) {
			if c.consumeNull() {
				continue
			}
			switch string(tk) {
			case "functionDeclarations":
				df, de, dok := c.enterArr()
				if !dok || de {
					continue
				}
				for c.elem(&df) {
					if c.consumeNull() {
						continue
					}
					var name, desc string
					var params json.RawMessage
					ff, fe, fok := c.enterObj()
					if fok && !fe {
						for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
							switch string(fk) {
							case "name":
								name = c.s()
							case "description":
								desc = c.s()
							case "parameters":
								params = c.raw()
							default:
								c.skip()
							}
						}
					}
					req.Tools = append(req.Tools, Tool{Type: "function", Name: name, Description: desc, Schema: params, Vendor: PGemini})
				}
			case "googleSearch":
				if tvv := c.valSlice(); len(tvv) > 0 {
					req.Tools = append(req.Tools, Tool{Type: "web_search", Vendor: PGemini, Raw: append(append([]byte(`{"googleSearch":`), tvv...), '}')})
				}
			case "googleMaps":
				if tvv := c.valSlice(); len(tvv) > 0 {
					req.Tools = append(req.Tools, Tool{Type: "google_maps", Vendor: PGemini, Raw: append(append([]byte(`{"googleMaps":`), tvv...), '}')})
				}
			case "codeExecution":
				if tvv := c.valSlice(); len(tvv) > 0 {
					req.Tools = append(req.Tools, Tool{Type: "code_interpreter", Vendor: PGemini, Raw: append(append([]byte(`{"codeExecution":`), tvv...), '}')})
				}
			case "urlContext":
				if tvv := c.valSlice(); len(tvv) > 0 {
					req.Tools = append(req.Tools, Tool{Type: "url_context", Vendor: PGemini, Raw: append(append([]byte(`{"urlContext":`), tvv...), '}')})
				}
			case "computerUse":
				if tvv := c.valSlice(); len(tvv) > 0 {
					req.Tools = append(req.Tools, Tool{Type: "computer", Vendor: PGemini, Raw: append(append([]byte(`{"computerUse":`), tvv...), '}')})
				}
			default:
				c.skip()
			}
		}
	}
}

func parseGeminiContents(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	cf, ce, cok := c.enterArr()
	if !cok || ce {
		return
	}
	if len(req.Messages) == 0 && len(c.b) > 4096 {
		req.Messages = make([]Message, 0, len(c.b)/512+8)
	}
	for c.elem(&cf) {
		if c.consumeNull() {
			continue
		}
		mf, me, mok := c.enterObj()
		if !mok || me {
			continue
		}
		var role string
		var parts []Part
		for ck, cmore := c.key(&mf); cmore; ck, cmore = c.key(&mf) {
			switch string(ck) {
			case "role":
				role = c.s()
			case "parts":
				if c.consumeNull() {
					continue
				}
				pf, pe, pok := c.enterArr()
				if !pok || pe {
					continue
				}
				for c.elem(&pf) {
					if c.consumeNull() {
						continue
					}
					if p, has := parseGeminiPart(c); has {
						parts = append(parts, p)
					}
				}
			default:
				c.skip()
			}
		}
		if len(parts) > 0 {
			msgRole := "user"
			if role == "model" {
				msgRole = "assistant"
			}
			req.Messages = append(req.Messages, Message{Role: msgRole, Parts: parts})
		}
	}
}

func parseGeminiPart(c *jsonCur) (Part, bool) {
	f, empty, ok := c.enterObj()
	if !ok || empty {
		return Part{}, false
	}
	var pText, pSig, fcID, fcName, frID, frName, frText, inMime, inData, fMime, fURI string
	var pThought, hasFC, hasFR, hasIn, hasFile bool
	var fcArgs []byte
	var vidFPS *int
	for pk, pmore := c.key(&f); pmore; pk, pmore = c.key(&f) {
		switch string(pk) {
		case "text":
			pText = c.s()
		case "thought":
			pThought, _ = c.readBool()
		case "thoughtSignature":
			pSig = c.s()
		case "functionCall":
			if c.consumeNull() {
				continue
			}
			hasFC = true
			ff, fe, fok := c.enterObj()
			if fok && !fe {
				for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
					switch string(fk) {
					case "id":
						fcID = c.s()
					case "name":
						fcName = c.s()
					case "args":
						if !c.consumeNull() {
							fcArgs = c.valSlice()
						}
					default:
						c.skip()
					}
				}
			}
		case "functionResponse":
			if c.consumeNull() {
				continue
			}
			hasFR = true
			ff, fe, fok := c.enterObj()
			if fok && !fe {
				for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
					switch string(fk) {
					case "id":
						frID = c.s()
					case "name":
						frName = c.s()
					case "response":
						if !c.consumeNull() {
							if c.peek() == '"' {
								frText = c.s()
							} else if fv := c.valSlice(); len(fv) > 0 {
								if fv[0] == '{' {
									if s, sok := unwrapSingleResultJSON(fv); sok {
										frText = s
									} else {
										frText = string(fv)
									}
								} else {
									frText = string(fv)
								}
							}
						}
					default:
						c.skip()
					}
				}
			}
		case "inlineData":
			if c.consumeNull() {
				continue
			}
			hasIn = true
			ff, fe, fok := c.enterObj()
			if fok && !fe {
				for ik, imore := c.key(&ff); imore; ik, imore = c.key(&ff) {
					switch string(ik) {
					case "mimeType":
						inMime = c.s()
					case "data":
						inData = c.s()
					default:
						c.skip()
					}
				}
			}
		case "fileData":
			if c.consumeNull() {
				continue
			}
			hasFile = true
			ff, fe, fok := c.enterObj()
			if fok && !fe {
				for ik, imore := c.key(&ff); imore; ik, imore = c.key(&ff) {
					switch string(ik) {
					case "mimeType":
						fMime = c.s()
					case "fileUri":
						fURI = c.s()
					default:
						c.skip()
					}
				}
			}
		case "videoMetadata":
			if !c.consumeNull() {
				vf, ve, vok := c.enterObj()
				if vok && !ve {
					for vk, vmore := c.key(&vf); vmore; vk, vmore = c.key(&vf) {
						if string(vk) == "fps" {
							vidFPS = c.readIntPtr()
						} else {
							c.skip()
						}
					}
				}
			}
		default:
			c.skip()
		}
	}
	switch {
	case hasFC:
		args := "{}"
		if len(fcArgs) > 0 {
			args = string(fcArgs)
		}
		return Part{Kind: KToolCall, Call: ToolCall{ID: fcID, Name: fcName, Arguments: args}}, true
	case hasFR:
		return Part{Kind: KToolResult, Result: ToolResult{ID: frID, Name: frName, Content: frText}}, true
	case hasIn:
		if inMime == "" || strings.HasPrefix(strings.ToLower(inMime), "image/") {
			return Part{Kind: KImage, Image: &ImagePart{MimeType: inMime, Data: inData}, Images: []string{inMime, inData}}, true
		}
		var fps *int
		if strings.HasPrefix(strings.ToLower(inMime), "video/") {
			fps = vidFPS
		}
		return Part{Kind: KMedia, Media: &MediaPart{MediaType: inferMediaTypeFromMime(inMime), MimeType: inMime, Data: inData, FPS: fps}}, true
	case hasFile:
		if fMime == "" || strings.HasPrefix(strings.ToLower(fMime), "image/") {
			return Part{Kind: KImage, Image: &ImagePart{URL: fURI, MimeType: fMime}, Images: []string{fMime, fURI}}, true
		}
		return Part{Kind: KMedia, Media: &MediaPart{MediaType: inferMediaTypeFromMime(fMime), MimeType: fMime, URL: fURI, FPS: vidFPS}}, true
	case pThought:
		return Part{Kind: KThinking, Text: pText, Thought: true, Signature: pSig, SignedBy: PGemini}, true
	case pText != "":
		return Part{Kind: KText, Text: pText}, true
	}
	return Part{}, false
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

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.openArr("contents")
	hasSys := chatJoinText(r.System) != ""
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			if !hasSys && chatJoinText(m.Parts) != "" {
				hasSys = true
			}
			continue
		}
		if !geminiMsgHasParts(m.Parts) {
			continue
		}
		j.elemObj()
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		j.kvAlways("role", role)
		j.openArr("parts")
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				j.elemObj()
				j.kv("text", p.Text)
				j.b = append(j.b, '}')
			case KImage:
				if p.Image == nil || (p.Image.Data == "" && p.Image.URL == "") {
					continue
				}
				j.elemObj()
				if p.Image.Data != "" {
					mime := p.Image.MimeType
					if mime == "" {
						mime = "image/png"
					}
					j.openObj("inlineData")
					j.kvAlways("mimeType", mime)
					j.kvAlways("data", p.Image.Data)
				} else {
					j.openObj("fileData")
					j.kv("mimeType", p.Image.MimeType)
					j.kvAlways("fileUri", p.Image.URL)
				}
				j.b = append(j.b, "}}"...)
			case KMedia:
				if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
					continue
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
				j.elemObj()
				if p.Media.Data != "" {
					j.openObj("inlineData")
					j.kvAlways("mimeType", mime)
					j.kvAlways("data", p.Media.Data)
				} else {
					uri := p.Media.URL
					if uri == "" {
						uri = p.Media.FileID
					}
					j.openObj("fileData")
					j.kvAlways("mimeType", mime)
					j.kvAlways("fileUri", uri)
				}
				j.b = append(j.b, '}')
				if p.Media.FPS != nil && *p.Media.FPS > 0 {
					j.openObj("videoMetadata")
					j.kvInt("fps", *p.Media.FPS)
					j.b = append(j.b, '}')
				}
				j.b = append(j.b, '}')
			case KThinking:
				j.elemObj()
				j.kvBool("thought", true)
				j.kv("text", p.Text)
				if p.SignedBy == "" || p.SignedBy == PGemini {
					j.kv("thoughtSignature", p.Signature)
				}
				j.b = append(j.b, '}')
			case KToolCall:
				j.elemObj()
				j.openObj("functionCall")
				j.kv("id", p.Call.ID)
				j.kvAlways("name", p.Call.Name)
				j.kvValidObj("args", p.Call.Arguments)
				j.b = append(j.b, "}}"...)
			case KToolResult:
				j.elemObj()
				name := p.Result.Name
				if name == "" {
					name = resolveCallName(p.Result.ID)
				}
				j.openObj("functionResponse")
				j.kv("id", p.Result.ID)
				j.kvAlways("name", name)
				j.key("response")
				if t := strings.TrimSpace(p.Result.Content); len(t) >= 2 && t[0] == '{' && t[len(t)-1] == '}' && json.Valid([]byte(t)) {
					j.b = append(j.b, t...)
				} else {
					j.b = append(j.b, '{')
					j.kvAlways("result", p.Result.Content)
					j.b = append(j.b, '}')
				}
				j.b = append(j.b, "}}"...)
			case KServerBlock:
				if (p.SealedBy == "" || p.SealedBy == PGemini) && len(bytes.TrimSpace(p.ServerRaw)) > 0 {
					raw := bytes.TrimSpace(p.ServerRaw)
					if p.ServerType == "executable_code" {
						j.elemObj()
						j.key("executableCode")
						j.b = append(j.b, raw...)
						j.b = append(j.b, '}')
					} else if p.ServerType == "code_execution_result" {
						j.elemObj()
						j.key("codeExecutionResult")
						j.b = append(j.b, raw...)
						j.b = append(j.b, '}')
					}
				}
			}
		}
		j.b = append(j.b, "]}"...)
	}
	j.b = append(j.b, ']')

	if hasSys {
		j.openObj("systemInstruction")
		j.kvAlways("role", "user")
		j.openArr("parts")
		for _, p := range r.System {
			if p.Kind == KText && p.Text != "" {
				j.elemObj()
				j.kvAlways("text", p.Text)
				j.b = append(j.b, '}')
			}
		}
		for _, m := range r.Messages {
			if m.Role == "system" || m.Role == "developer" {
				for _, p := range m.Parts {
					if p.Kind == KText && p.Text != "" {
						j.elemObj()
						j.kvAlways("text", p.Text)
						j.b = append(j.b, '}')
					}
				}
			}
		}
		j.b = append(j.b, "]}"...)
	}

	if len(r.Tools) > 0 {
		toolsStart := len(j.b)
		j.openArr("tools")
		emittedGroups := 0
		funcCount := 0
		for _, t := range r.Tools {
			if t.Type == "" || t.Type == "function" {
				if funcCount == 0 {
					j.elemObj()
					emittedGroups++
					j.openArr("functionDeclarations")
				}
				funcCount++
				j.elemObj()
				j.kvAlways("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("parameters", t.Schema)
				j.b = append(j.b, '}')
			}
		}
		if funcCount > 0 {
			j.b = append(j.b, "]}"...)
		}
		for _, t := range r.Tools {
			if t.Type == "" || t.Type == "function" {
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PGemini && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedGroups++
				j.b = append(j.b, raw...)
				continue
			}
			var tag string
			switch normBuiltinToolType(t.Type) {
			case "web_search":
				tag = `{"googleSearch":{}}`
			case "code_interpreter":
				tag = `{"codeExecution":{}}`
			case "url_context":
				tag = `{"urlContext":{}}`
			case "google_maps":
				tag = `{"googleMaps":{}}`
			}
			if tag != "" {
				j.elem()
				emittedGroups++
				j.b = append(j.b, tag...)
			}
		}
		if emittedGroups == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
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
			if rc := bytes.TrimSpace(r.RetrievalConfig); len(rc) > 0 && json.Valid(rc) {
				tc.RetrievalConfig = rc
			}
			j.kvMarshal("toolConfig", tc)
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
		j.openObj("generationConfig")
		if r.MaxTokens > 0 {
			j.kvInt("maxOutputTokens", r.MaxTokens)
		}
		j.kvFloatPtr("temperature", r.Temperature)
		j.kvFloatPtr("topP", r.TopP)
		j.kvIntPtr("topK", r.TopK)
		j.kvIntPtr("seed", r.Seed)
		j.kvFloatPtr("presencePenalty", r.PresencePenalty)
		j.kvFloatPtr("frequencyPenalty", r.FrequencyPenalty)
		j.kvRaw("stopSequences", stopArr)
		j.kv("responseMimeType", respMime)
		j.kvRaw("responseSchema", respSchema)
		j.kv("serviceTier", r.ServiceTier)
		j.kv("mediaResolution", r.MediaResolution)
		if len(r.Modalities) > 0 {
			j.openArr("responseModalities")
			for i, m := range r.Modalities {
				if i > 0 {
					j.b = append(j.b, ',')
				}
				j.b = appendJSONString(j.b, strings.ToUpper(strings.TrimSpace(m)))
			}
			j.b = append(j.b, ']')
		}
		j.kvRaw("speechConfig", r.SpeechConfig)
		if hasThinkingCfg {
			j.openObj("thinkingConfig")
			if r.ThinkingBudget > 0 {
				j.kvInt("thinkingBudget", r.ThinkingBudget)
			}
			j.kv("thinkingLevel", level)
			if r.IncludeThoughts {
				j.kvBool("includeThoughts", true)
			}
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}')
	}

	j.kvRaw("safetySettings", r.SafetySettings)
	j.kv("cachedContent", r.CachedContent)
	j.b = append(j.b, '}')
	return j.result()
}

type geminiStreamDecoder struct {
	ds          []Delta
	nextToolIdx int
	rawMode     bool
}

func newGeminiStreamDecoder() streamDecoder { return &geminiStreamDecoder{} }

func (d *geminiStreamDecoder) setRawMode(v bool) { d.rawMode = v }

func (d *geminiStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var candsVal, usageVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "candidates":
			candsVal = v
		case "usageMetadata":
			usageVal = jsonNullTrim(v)
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if len(candsVal) > 0 {
		_ = jsonForEachElem(candsVal, func(candVal []byte) bool {
			var partsVal, groundingVal, finishRaw []byte
			_ = jsonForEachField(candVal, func(ck, cv []byte) bool {
				switch string(ck) {
				case "content":
					partsVal = jsonGetRaw(cv, "parts")
				case "finishReason":
					finishRaw, _ = jsonRawString(cv)
				case "groundingMetadata":
					groundingVal = jsonNullTrim(cv)
				}
				return true
			})
			if len(partsVal) > 0 {
				_ = jsonForEachElem(partsVal, func(pVal []byte) bool {
					var txt, sig string
					var txtRaw []byte
					var isThought, hasFC bool
					var fcID, fcName string
					var fcArgs, execCode, execRes []byte
					_ = jsonForEachField(pVal, func(pk, pv []byte) bool {
						switch string(pk) {
						case "text":
							if d.rawMode {
								txtRaw, _ = jsonScanStringLiteral(pv)
							} else {
								txt, _ = jsonDecodeString(pv)
							}
						case "thought":
							isThought, _ = jsonParseBool(pv)
						case "thoughtSignature":
							sig, _ = jsonDecodeString(pv)
						case "functionCall":
							if pv = jsonNullTrim(pv); len(pv) > 0 {
								hasFC = true
								_ = jsonForEachField(pv, func(fk, fv []byte) bool {
									switch string(fk) {
									case "id":
										fcID, _ = jsonDecodeString(fv)
									case "name":
										fcName, _ = jsonDecodeString(fv)
									case "args":
										fcArgs = jsonNullTrim(fv)
									}
									return true
								})
							}
						case "executableCode":
							execCode = jsonNullTrim(pv)
						case "codeExecutionResult":
							execRes = jsonNullTrim(pv)
						}
						return true
					})
					switch {
					case hasFC:
						args := "{}"
						if len(fcArgs) > 0 {
							args = string(fcArgs)
						}
						d.ds = append(d.ds, Delta{
							Kind:      KToolCall,
							ToolIndex: d.nextToolIdx,
							ToolID:    fcID,
							ToolName:  fcName,
							ArgsDelta: args,
						})
						d.nextToolIdx++
					case isThought:
						d.ds = append(d.ds, Delta{
							Kind:           KThinking,
							Text:           txt,
							SignatureDelta: sig,
							SignedBy:       PGemini,
							rawJSON:        txtRaw,
						})
					case len(txtRaw) > 2 || txt != "":
						d.ds = append(d.ds, Delta{Kind: KText, Text: txt, rawJSON: txtRaw})
					}
					if len(execCode) > 0 {
						d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PGemini, ServerType: "executable_code", ServerRaw: append([]byte(nil), execCode...)})
					}
					if len(execRes) > 0 {
						d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PGemini, ServerType: "code_execution_result", ServerRaw: append([]byte(nil), execRes...)})
					}
					return true
				})
			}
			if len(finishRaw) > 0 {
				d.ds = append(d.ds, Delta{Finish: normFinishBytes(finishRaw)})
			}
			if len(groundingVal) > 0 {
				d.ds = append(d.ds, Delta{
					Kind:       KServerBlock,
					SignedBy:   PGemini,
					ServerType: "grounding",
					ServerRaw:  append([]byte(nil), groundingVal...),
				})
			}
			return true
		})
	}
	if len(usageVal) > 0 {
		u := parseGeminiUsageRaw(usageVal)
		d.ds = append(d.ds, Delta{Usage: &u})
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
	scratch       []byte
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
		if d.ArgsDelta != "" || len(d.rawJSON) > 2 {
			appendRawJSONContent(&pt.args, &e.scratch, d.rawJSON, d.ArgsDelta)
		}
	case d.Kind == KThinking:
		sig := ""
		if d.SignedBy == "" || d.SignedBy == PGemini {
			sig = d.SignatureDelta
		}
		if d.Text == "" && len(d.rawJSON) <= 2 && sig == "" {
			return nil, nil
		}
		if err := e.flushTools(); err != nil {
			return nil, err
		}
		e.buf.WriteString(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":`)
		writeDeltaJSONString(&e.buf, d.rawJSON, d.Text)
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
		writeDeltaJSONString(&e.buf, d.rawJSON, d.Text)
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
