package quadwire

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Google Gemini wire codec.

type gPart struct {
	Text             string       `json:"text,omitempty"`
	Thought          *bool        `json:"thought,omitempty"`
	ThoughtSignature string       `json:"thoughtSignature,omitempty"`
	FunctionCall     *gFC         `json:"functionCall,omitempty"`
	FunctionResponse *gFR         `json:"functionResponse,omitempty"`
	Data             *gInlineData `json:"inlineData,omitempty"`
	FileData         *gFileData   `json:"fileData,omitempty"`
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
	FunctionDeclarations []gDecl `json:"functionDeclarations,omitempty"`
}

type gFuncCallingCfg struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type gToolConfig struct {
	FunctionCallingConfig *gFuncCallingCfg `json:"functionCallingConfig,omitempty"`
}

type gThinkingCfg struct {
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
}

type gGenCfg struct {
	MaxOutputTokens  *int            `json:"maxOutputTokens,omitempty"`
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	TopK             *int            `json:"topK,omitempty"`
	Seed             *int            `json:"seed,omitempty"`
	PresencePenalty  *float64        `json:"presencePenalty,omitempty"`
	FrequencyPenalty *float64        `json:"frequencyPenalty,omitempty"`
	StopSequences    json.RawMessage `json:"stopSequences,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	ServiceTier      string          `json:"serviceTier,omitempty"`
	ThinkingConfig   *gThinkingCfg   `json:"thinkingConfig,omitempty"`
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
	Content      gContent `json:"content"`
	FinishReason string   `json:"finishReason,omitempty"`
}

type gResp struct {
	Candidates    []gCandidate `json:"candidates"`
	UsageMetadata *gUsage      `json:"usageMetadata,omitempty"`
}

func parseGemini(body []byte) (*Request, error) {
	var r gReq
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
			req.Tools = append(req.Tools, Tool{Name: d.Name, Description: d.Description, Schema: d.Parameters})
		}
	}
	req.Messages = make([]Message, 0, len(r.Contents))
	for _, c := range r.Contents {
		role := "user"
		if c.Role == "model" {
			role = "assistant"
		}
		msg := Message{Role: role}
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				args := "{}"
				if len(p.FunctionCall.Args) > 0 {
					args = string(p.FunctionCall.Args)
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Arguments: args}})
			case p.FunctionResponse != nil:
				content := string(p.FunctionResponse.Response)
				var s string
				if json.Unmarshal(p.FunctionResponse.Response, &s) == nil {
					content = s
				} else {
					var obj map[string]json.RawMessage
					if json.Unmarshal(p.FunctionResponse.Response, &obj) == nil && len(obj) == 1 {
						if rawRes, ok := obj["result"]; ok && json.Unmarshal(rawRes, &s) == nil {
							content = s
						}
					}
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: p.FunctionResponse.ID, Name: p.FunctionResponse.Name, Content: content}})
			case p.Data != nil:
				msg.Parts = append(msg.Parts, Part{
					Kind:   KImage,
					Image:  &ImagePart{MimeType: p.Data.MimeType, Data: p.Data.Data},
					Images: []string{p.Data.MimeType, p.Data.Data},
				})
			case p.FileData != nil:
				msg.Parts = append(msg.Parts, Part{
					Kind:   KImage,
					Image:  &ImagePart{URL: p.FileData.FileURI, MimeType: p.FileData.MimeType},
					Images: []string{p.FileData.MimeType, p.FileData.FileURI},
				})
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

func buildGemini(r *Request) ([]byte, error) {
	out := gReq{
		SafetySettings: r.SafetySettings,
		CachedContent:  r.CachedContent,
	}
	callIDToName := map[string]string{}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			if p.Kind == KToolCall && p.Call.ID != "" && p.Call.Name != "" {
				callIDToName[p.Call.ID] = p.Call.Name
			}
		}
	}
	var sysParts []gPart
	for _, p := range r.System {
		if p.Kind == KText && p.Text != "" {
			sysParts = append(sysParts, gPart{Text: p.Text})
		}
	}
	for _, t := range r.Tools {
		if len(out.Tools) == 0 {
			out.Tools = append(out.Tools, gTool{})
		}
		out.Tools[0].FunctionDeclarations = append(out.Tools[0].FunctionDeclarations, gDecl{Name: t.Name, Description: t.Description, Parameters: t.Schema})
	}
	if r.ToolChoice != nil {
		out.ToolConfig = geminiToolConfigOf(r.ToolChoice)
	}
	respMime, respSchema := buildGeminiResponseSchema(r)
	gc := &gGenCfg{
		Temperature:      r.Temperature,
		TopP:             r.TopP,
		TopK:             r.TopK,
		Seed:             r.Seed,
		PresencePenalty:  r.PresencePenalty,
		FrequencyPenalty: r.FrequencyPenalty,
		StopSequences:    stopSequencesArray(r.Stop),
		ResponseMimeType: respMime,
		ResponseSchema:   respSchema,
		ServiceTier:      r.ServiceTier,
	}
	if r.MaxTokens > 0 {
		maxT := r.MaxTokens
		gc.MaxOutputTokens = &maxT
	}
	level := r.ThinkingLevel
	if level == "" && r.Reasoning != "" {
		level = normThinkingLevel(r.Reasoning)
	}
	if r.ThinkingBudget > 0 || level != "" || r.IncludeThoughts {
		tc := &gThinkingCfg{
			ThinkingLevel:   level,
			IncludeThoughts: r.IncludeThoughts,
		}
		if r.ThinkingBudget > 0 {
			budget := r.ThinkingBudget
			tc.ThinkingBudget = &budget
		}
		gc.ThinkingConfig = tc
	}
	if gc.Temperature != nil || gc.TopP != nil || gc.TopK != nil || gc.Seed != nil || gc.PresencePenalty != nil || gc.FrequencyPenalty != nil || len(gc.StopSequences) > 0 || gc.ResponseMimeType != "" || len(gc.ResponseSchema) > 0 || gc.ServiceTier != "" || gc.ThinkingConfig != nil || gc.MaxOutputTokens != nil {
		out.GenerationConfig = gc
	}
	out.Contents = make([]gContent, 0, len(r.Messages))
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			for _, p := range m.Parts {
				if p.Kind == KText && p.Text != "" {
					sysParts = append(sysParts, gPart{Text: p.Text})
				}
			}
			continue
		}
		c := gContent{Role: "user"}
		if m.Role == "assistant" {
			c.Role = "model"
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				c.Parts = append(c.Parts, gPart{Text: p.Text})
			case KImage:
				if p.Image != nil {
					if p.Image.Data != "" {
						mime := p.Image.MimeType
						if mime == "" {
							mime = "image/png"
						}
						c.Parts = append(c.Parts, gPart{Data: &gInlineData{MimeType: mime, Data: p.Image.Data}})
					} else if p.Image.URL != "" {
						c.Parts = append(c.Parts, gPart{FileData: &gFileData{MimeType: p.Image.MimeType, FileURI: p.Image.URL}})
					}
				}
			case KThinking:
				tr := true
				sig := ""
				if p.SignedBy == "" || p.SignedBy == PGemini {
					sig = p.Signature
				}
				c.Parts = append(c.Parts, gPart{Text: p.Text, Thought: &tr, ThoughtSignature: sig})
			case KToolCall:
				c.Parts = append(c.Parts, gPart{FunctionCall: &gFC{ID: p.Call.ID, Name: p.Call.Name, Args: validJSONObject(p.Call.Arguments)}})
			case KToolResult:
				name := p.Result.Name
				if name == "" {
					name = callIDToName[p.Result.ID]
				}
				if name == "" {
					name = "tool"
				}
				c.Parts = append(c.Parts, gPart{FunctionResponse: &gFR{ID: p.Result.ID, Name: name, Response: validJSONObjectOrWrap(p.Result.Content)}})
			}
		}
		if len(c.Parts) > 0 {
			out.Contents = append(out.Contents, c)
		}
	}
	if len(sysParts) > 0 {
		out.SystemInstruction = &gContent{Role: "user", Parts: sysParts}
	}
	return json.Marshal(out)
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
		}
		if cand.FinishReason != "" {
			d.ds = append(d.ds, Delta{Finish: normFinish(cand.FinishReason)})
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
