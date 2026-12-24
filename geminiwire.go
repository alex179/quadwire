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

type gThinkingCfg struct {
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
}

type gGenCfg struct {
	MaxOutputTokens  *int            `json:"maxOutputTokens,omitempty"`
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	StopSequences    json.RawMessage `json:"stopSequences,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	ServiceTier      string          `json:"serviceTier,omitempty"`
	ThinkingConfig   *gThinkingCfg   `json:"thinkingConfig,omitempty"`
}

type gReq struct {
	Contents          []gContent `json:"contents"`
	SystemInstruction *gContent  `json:"systemInstruction,omitempty"`
	Tools             []gTool    `json:"tools,omitempty"`
	GenerationConfig  *gGenCfg   `json:"generationConfig,omitempty"`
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
	req := &Request{}
	if r.SystemInstruction != nil {
		for _, p := range r.SystemInstruction.Parts {
			if p.Text != "" {
				req.System = append(req.System, Part{Kind: KText, Text: p.Text})
			}
		}
	}
	if r.GenerationConfig != nil {
		g := r.GenerationConfig
		if g.MaxOutputTokens != nil {
			req.MaxTokens = *g.MaxOutputTokens
		}
		req.Temperature = g.Temperature
		req.TopP = g.TopP
		req.Stop = g.StopSequences
		req.ResponseMimeType = g.ResponseMimeType
		req.ResponseSchema = g.ResponseSchema
		req.ServiceTier = g.ServiceTier
		if g.ThinkingConfig != nil {
			if g.ThinkingConfig.ThinkingBudget != nil {
				req.ThinkingBudget = *g.ThinkingConfig.ThinkingBudget
			}
			req.ThinkingLevel = g.ThinkingConfig.ThinkingLevel
			req.IncludeThoughts = g.ThinkingConfig.IncludeThoughts
		}
	}
	for _, t := range r.Tools {
		for _, d := range t.FunctionDeclarations {
			req.Tools = append(req.Tools, Tool{Name: d.Name, Description: d.Description, Schema: d.Parameters})
		}
	}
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
				msg.Parts = append(msg.Parts, Part{Kind: KImage, Images: []string{p.Data.MimeType, p.Data.Data}})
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
	out := gReq{}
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
	gc := &gGenCfg{
		Temperature:      r.Temperature,
		TopP:             r.TopP,
		StopSequences:    r.Stop,
		ResponseMimeType: r.ResponseMimeType,
		ResponseSchema:   r.ResponseSchema,
		ServiceTier:      r.ServiceTier,
	}
	if r.MaxTokens > 0 {
		maxT := r.MaxTokens
		gc.MaxOutputTokens = &maxT
	}
	if r.ThinkingBudget > 0 || r.ThinkingLevel != "" || r.IncludeThoughts {
		tc := &gThinkingCfg{
			ThinkingLevel:   r.ThinkingLevel,
			IncludeThoughts: r.IncludeThoughts,
		}
		if r.ThinkingBudget > 0 {
			budget := r.ThinkingBudget
			tc.ThinkingBudget = &budget
		}
		gc.ThinkingConfig = tc
	}
	if gc.Temperature != nil || gc.TopP != nil || len(gc.StopSequences) > 0 || gc.ResponseMimeType != "" || len(gc.ResponseSchema) > 0 || gc.ServiceTier != "" || gc.ThinkingConfig != nil || gc.MaxOutputTokens != nil {
		out.GenerationConfig = gc
	}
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

type geminiStreamDecoder struct{}

func newGeminiStreamDecoder() streamDecoder { return &geminiStreamDecoder{} }

func (d *geminiStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var c gResp
	if json.Unmarshal(data, &c) != nil {
		return nil, nil
	}
	var ds []Delta
	for _, cand := range c.Candidates {
		for _, p := range cand.Content.Parts {
			switch {
			case p.FunctionCall != nil:
				args := "{}"
				if len(p.FunctionCall.Args) > 0 {
					args = string(p.FunctionCall.Args)
				}
				ds = append(ds, Delta{Kind: KToolCall, ToolID: p.FunctionCall.ID, ToolName: p.FunctionCall.Name, ArgsDelta: args})
			case p.Thought != nil && *p.Thought:
				ds = append(ds, Delta{Kind: KThinking, Text: p.Text})
			case p.Text != "":
				ds = append(ds, Delta{Kind: KText, Text: p.Text})
			}
		}
		if cand.FinishReason != "" {
			ds = append(ds, Delta{Finish: normFinish(cand.FinishReason)})
		}
	}
	if c.UsageMetadata != nil {
		u := c.UsageMetadata
		ds = append(ds, Delta{Usage: &Usage{
			Prompt:     u.PromptTokenCount,
			Completion: u.CandidatesTokenCount,
			Reasoning:  u.ThoughtsTokenCount,
			CachedRead: u.CachedContentTokenCount,
			Protocol:   PGemini,
			Counted:    true,
		}})
	}
	return ds, nil
}

func (d *geminiStreamDecoder) Flush() []Delta { return nil }

type geminiPendingTool struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

type geminiStreamEncoder struct {
	pendingTools  []*geminiPendingTool
	pendingFinish string
	pendingUsage  *Usage
	finished      bool
}

func newGeminiStreamEncoder() streamEncoder { return &geminiStreamEncoder{} }

func (e *geminiStreamEncoder) appendChunk(buf *bytes.Buffer, parts []gPart, finish string, usage *gUsage) error {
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
	buf.WriteString("data: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	return nil
}

func (e *geminiStreamEncoder) flushTools(buf *bytes.Buffer) error {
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
	return e.appendChunk(buf, parts, "", nil)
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
	var buf bytes.Buffer
	switch {
	case d.Done:
		if err := e.finishStream(&buf); err != nil {
			return nil, err
		}
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.flushTools(&buf); err != nil {
			return nil, err
		}
		e.pendingFinish = d.Finish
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
		if err := e.flushTools(&buf); err != nil {
			return nil, err
		}
		tr := true
		if err := e.appendChunk(&buf, []gPart{{Text: d.Text, Thought: &tr}}, "", nil); err != nil {
			return nil, err
		}
	default: // KText
		if err := e.flushTools(&buf); err != nil {
			return nil, err
		}
		if err := e.appendChunk(&buf, []gPart{{Text: d.Text}}, "", nil); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (e *geminiStreamEncoder) finishStream(buf *bytes.Buffer) error {
	if e.finished {
		return nil
	}
	e.finished = true
	if err := e.flushTools(buf); err != nil {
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
	return e.appendChunk(buf, []gPart{}, fin, usage)
}

func (e *geminiStreamEncoder) Flush() ([]byte, error) {
	var buf bytes.Buffer
	if err := e.finishStream(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
