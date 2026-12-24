package quadwire

import (
	"encoding/json"
	"strings"
)

// Gemini wire. camelCase on the wire, snake in magpie's internals, and
// this reference keeps the camel form on both sides: contents/parts with
// text+thought+thoughtSignature, functionCall/functionResponse,
// functionDeclarations, generationConfig. The stream has no events and no
// [DONE]: the terminal state is the chunk carrying finishReason and
// usageMetadata, and the encoder synthesizes chunks because the upstream
// (a chat provider) has none (magpie geminiEncoder).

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

type gGenCfg struct {
	MaxOutputTokens  *int            `json:"maxOutputTokens,omitempty"`
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	StopSequences    json.RawMessage `json:"stopSequences,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	ServiceTier      string          `json:"serviceTier,omitempty"`
	ThinkingConfig   *struct {
		ThinkingBudget *int   `json:"thinkingBudget,omitempty"`
		ThinkingLevel  string `json:"thinkingLevel,omitempty"`
	} `json:"thinkingConfig,omitempty"`
}

type gReq struct {
	Contents          []gContent `json:"contents"`
	SystemInstruction *gContent  `json:"systemInstruction,omitempty"`
	Tools             []gTool    `json:"tools,omitempty"`
	GenerationConfig  *gGenCfg   `json:"generationConfig,omitempty"`
	IncludeThoughts   bool       `json:"includeThoughts,omitempty"`
}

type gUsage struct {
	PromptTokenCount        int `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
}

type gResp struct {
	Candidates []struct {
		Content      gContent `json:"content"`
		FinishReason string   `json:"finishReason,omitempty"`
	} `json:"candidates"`
	UsageMetadata *gUsage `json:"usageMetadata,omitempty"`
}

func parseGemini(body []byte) (*Request, error) {
	var r gReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{Model: ""}
	if r.SystemInstruction != nil {
		for _, p := range r.SystemInstruction.Parts {
			if p.Text != "" {
				req.System = append(req.System, Part{Kind: KText, Text: p.Text})
			}
		}
	}
	if r.GenerationConfig != nil && r.GenerationConfig.MaxOutputTokens != nil {
		req.MaxTokens = *r.GenerationConfig.MaxOutputTokens
	}
	req.IncludeThoughts = r.IncludeThoughts
	if r.GenerationConfig != nil {
		g := r.GenerationConfig
		if g.Temperature != nil {
			req.Temperature = g.Temperature
		}
		if g.TopP != nil {
			req.TopP = g.TopP
		}
		req.Stop = g.StopSequences
		req.ResponseMimeType = g.ResponseMimeType
		req.ResponseSchema = g.ResponseSchema
		req.ServiceTier = g.ServiceTier
		if g.ThinkingConfig != nil {
			if g.ThinkingConfig.ThinkingBudget != nil {
				req.ThinkingBudget = *g.ThinkingConfig.ThinkingBudget
			}
			req.ThinkingLevel = g.ThinkingConfig.ThinkingLevel
		}
	}
	for _, t := range r.Tools {
		for _, d := range t.FunctionDeclarations {
			req.Tools = append(req.Tools, Tool{Name: d.Name, Description: d.Description, Schema: d.Parameters})
		}
	}
	for _, c := range r.Contents {
		var msg Message
		msg.Role = "user"
		if c.Role == "model" {
			msg.Role = "assistant"
		}
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				args := "{}"
				if len(p.FunctionCall.Args) > 0 {
					args = string(p.FunctionCall.Args)
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Arguments: args}})
			case p.FunctionResponse != nil:
				// response is an object or a value on the wire; a JSON
				// string unwraps to itself
				content := string(p.FunctionResponse.Response)
				var s string
				if json.Unmarshal(p.FunctionResponse.Response, &s) == nil {
					content = s
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: p.FunctionResponse.ID, Content: content}})
			case p.Data != nil:
				msg.Parts = append(msg.Parts, Part{Kind: KImage, Images: []string{p.Data.MimeType}})
			case p.Thought != nil && *p.Thought:
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: p.Text, Thought: true, Signature: p.ThoughtSignature, SignedBy: "gemini"})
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
	if len(r.System) > 0 {
		var parts []gPart
		for _, p := range r.System {
			parts = append(parts, gPart{Text: p.Text})
		}
		out.SystemInstruction = &gContent{Role: "user", Parts: parts}
	}
	if len(r.Tools) > 0 {
		var t gTool
		for _, tool := range r.Tools {
			t.FunctionDeclarations = append(t.FunctionDeclarations, gDecl{Name: tool.Name, Description: tool.Description, Parameters: tool.Schema})
		}
		out.Tools = append(out.Tools, t)
	}
	gc := &gGenCfg{}
	if r.MaxTokens > 0 {
		gc.MaxOutputTokens = &r.MaxTokens
	}
	gc.Temperature = r.Temperature
	gc.TopP = r.TopP
	gc.StopSequences = r.Stop
	gc.ResponseMimeType = r.ResponseMimeType
	gc.ResponseSchema = r.ResponseSchema
	gc.ServiceTier = r.ServiceTier
	if r.ThinkingBudget > 0 || r.ThinkingLevel != "" {
		tc := &struct {
			ThinkingBudget *int   `json:"thinkingBudget,omitempty"`
			ThinkingLevel  string `json:"thinkingLevel,omitempty"`
		}{}
		if r.ThinkingBudget > 0 {
			tc.ThinkingBudget = &r.ThinkingBudget
		}
		tc.ThinkingLevel = r.ThinkingLevel
		gc.ThinkingConfig = tc
	}
	out.IncludeThoughts = r.IncludeThoughts
	if gc.Temperature != nil || gc.TopP != nil || len(gc.StopSequences) > 0 || gc.ResponseMimeType != "" || len(gc.ResponseSchema) > 0 || gc.ServiceTier != "" || gc.ThinkingConfig != nil || gc.MaxOutputTokens != nil {
		out.GenerationConfig = gc
	}
	for _, m := range r.Messages {
		var c gContent
		c.Role = "user"
		if m.Role == "assistant" {
			c.Role = "model"
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				c.Parts = append(c.Parts, gPart{Text: p.Text})
			case KThinking:
				// a thinking Part is a thought part on the wire; the IR's
				// Thought flag is the parse side's record, not this one's
				tr := true
				c.Parts = append(c.Parts, gPart{Text: p.Text, Thought: &tr, ThoughtSignature: p.Signature})
			case KToolCall:
				args := json.RawMessage("{}")
				if p.Call.Arguments != "" {
					args = json.RawMessage(p.Call.Arguments)
				}
				c.Parts = append(c.Parts, gPart{FunctionCall: &gFC{ID: p.Call.ID, Name: p.Call.Name, Args: args}})
			case KToolResult:
				c.Parts = append(c.Parts, gPart{FunctionResponse: &gFR{ID: p.Result.ID, Name: "", Response: json.RawMessage(rawText(p.Result.Content))}})
			}
		}
		out.Contents = append(out.Contents, c)
	}
	return json.Marshal(out)
}

func mustString(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func decodeGemini(data []byte) ([]Delta, error) {
	var ds []Delta
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var c gResp
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &c) != nil {
			continue
		}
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
				ds = append(ds, Delta{Finish: "stop"})
			}
		}
		if c.UsageMetadata != nil {
			u := c.UsageMetadata
			ds = append(ds, Delta{Usage: &Usage{Prompt: u.PromptTokenCount, Completion: u.CandidatesTokenCount, Reasoning: u.ThoughtsTokenCount, CachedRead: u.CachedContentTokenCount, Protocol: PGemini, Counted: true}})
		}
	}
	return ds, nil
}

func encodeGemini(ds []Delta) ([]byte, error) {
	var sb strings.Builder
	chunk := func(parts []gPart, finish string, usage *gUsage) {
		c := gResp{}
		c.Candidates = append(c.Candidates, struct {
			Content      gContent `json:"content"`
			FinishReason string   `json:"finishReason,omitempty"`
		}{Content: gContent{Role: "model", Parts: parts}, FinishReason: finish})
		if usage != nil {
			c.UsageMetadata = usage
		}
		sb.WriteString("data: ")
		sb.Write(mustJSON(c))
		sb.WriteString("\n\n")
	}
	fin := ""
	for _, d := range ds {
		switch {
		case d.Usage != nil:
			// magpie's terminal chunk carries finishReason and
			// usageMetadata together (observed 2026-12-23)
			chunk(nil, fin, &gUsage{PromptTokenCount: d.Usage.Prompt, CandidatesTokenCount: d.Usage.Completion, ThoughtsTokenCount: d.Usage.Reasoning, CachedContentTokenCount: d.Usage.CachedRead})
		case d.Finish != "":
			fin = "STOP"
			chunk([]gPart{{}}, fin, nil)
		case d.Kind == KToolCall:
			args := json.RawMessage("{}")
			if d.ArgsDelta != "" {
				args = json.RawMessage(d.ArgsDelta)
			}
			chunk([]gPart{{FunctionCall: &gFC{ID: d.ToolID, Name: d.ToolName, Args: args}}}, "", nil)
		case d.Kind == KThinking:
			tr := true
			chunk([]gPart{{Text: d.Text, Thought: &tr}}, "", nil)
		default:
			chunk([]gPart{{Text: d.Text}}, "", nil)
		}
	}
	return []byte(sb.String()), nil
}
