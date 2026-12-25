package quadwire

import (
	"encoding/json"
	"net/url"
	"strings"
)

// EmbedRequest is the canonical IR for embedding requests across OpenAI-family
// endpoints (/v1/embeddings, /api/v3/embeddings) and Google Gemini (:embedContent).
type EmbedRequest struct {
	Model          string
	Inputs         []string
	InputTokens    [][]int
	Dimensions     *int
	EncodingFormat string
	TaskType       string
	Title          string
	User           string
}

// EmbedVector represents one vector entry in an embedding response.
type EmbedVector struct {
	Index     int
	Embedding json.RawMessage
}

// EmbedResp is the canonical IR for an embedding response.
type EmbedResp struct {
	Model string
	Data  []EmbedVector
	Usage Usage
}

func isEmbedPath(p string) bool {
	return strings.HasSuffix(p, "/embeddings") ||
		strings.HasSuffix(p, ":embedContent") ||
		strings.HasSuffix(p, ":batchEmbedContents")
}

func protoOfEmbedPath(p string) string {
	if strings.HasSuffix(p, ":embedContent") || strings.HasSuffix(p, ":batchEmbedContents") {
		return PGemini
	}
	if strings.HasSuffix(p, "/embeddings") {
		return PChat
	}
	return ""
}

// ParseEmbed decodes an embedding request from OpenAI-compatible JSON or Gemini
// embedContent / batchEmbedContents JSON.
func ParseEmbed(proto string, body []byte) (*EmbedRequest, error) {
	switch proto {
	case PGemini:
		type gContentItem struct {
			Model                string `json:"model"`
			TaskType             string `json:"taskType"`
			Title                string `json:"title"`
			OutputDimensionality *int   `json:"outputDimensionality"`
			Content              *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		}
		var g struct {
			gContentItem
			Requests []gContentItem `json:"requests"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		joinParts := func(it gContentItem) string {
			if it.Content == nil {
				return ""
			}
			var sb strings.Builder
			for _, p := range it.Content.Parts {
				sb.WriteString(p.Text)
			}
			return sb.String()
		}
		req := &EmbedRequest{Model: strings.TrimPrefix(g.Model, "models/"), Dimensions: g.OutputDimensionality, TaskType: g.TaskType, Title: g.Title}
		if len(g.Requests) > 0 {
			req.Inputs = make([]string, 0, len(g.Requests))
			for _, sub := range g.Requests {
				if req.Model == "" && sub.Model != "" {
					req.Model = strings.TrimPrefix(sub.Model, "models/")
				}
				if req.Dimensions == nil {
					req.Dimensions = sub.OutputDimensionality
				}
				if req.TaskType == "" {
					req.TaskType = sub.TaskType
				}
				if req.Title == "" {
					req.Title = sub.Title
				}
				req.Inputs = append(req.Inputs, joinParts(sub))
			}
			return req, nil
		}
		if g.Content != nil {
			req.Inputs = []string{joinParts(g.gContentItem)}
		}
		return req, nil
	case PChat, PResponses, PAnthropic, "":
		var c struct {
			Model          string          `json:"model"`
			Input          json.RawMessage `json:"input"`
			Dimensions     *int            `json:"dimensions"`
			EncodingFormat string          `json:"encoding_format"`
			User           string          `json:"user"`
		}
		if err := json.Unmarshal(body, &c); err != nil {
			return nil, err
		}
		req := &EmbedRequest{Model: c.Model, Dimensions: c.Dimensions, EncodingFormat: c.EncodingFormat, User: c.User}
		switch firstNonSpace(c.Input) {
		case '"':
			var s string
			if err := json.Unmarshal(c.Input, &s); err != nil {
				return nil, err
			}
			req.Inputs = []string{s}
		case '[':
			var arr []string
			var tokBatch [][]int
			var tokSingle []int
			switch {
			case json.Unmarshal(c.Input, &arr) == nil:
				req.Inputs = arr
			case json.Unmarshal(c.Input, &tokBatch) == nil:
				req.InputTokens = tokBatch
			case json.Unmarshal(c.Input, &tokSingle) == nil:
				req.InputTokens = [][]int{tokSingle}
			default:
				req.Inputs = []string{string(c.Input)}
			}
		}
		return req, nil
	}
	return nil, errProto
}

// BuildEmbed encodes an EmbedRequest onto OpenAI-family JSON or Gemini JSON.
func BuildEmbed(proto string, r *EmbedRequest) ([]byte, error) {
	switch proto {
	case PGemini:
		model := strings.TrimPrefix(r.Model, "models/")
		if model != "" {
			model = "models/" + model
		}
		mkItem := func(text string) map[string]any {
			m := map[string]any{"content": map[string]any{"parts": []gPart{{Text: text}}}}
			if model != "" {
				m["model"] = model
			}
			if r.TaskType != "" {
				m["taskType"] = r.TaskType
			}
			if r.Title != "" {
				m["title"] = r.Title
			}
			if r.Dimensions != nil {
				m["outputDimensionality"] = r.Dimensions
			}
			return m
		}
		if len(r.Inputs) > 1 {
			reqs := make([]map[string]any, 0, len(r.Inputs))
			for _, in := range r.Inputs {
				reqs = append(reqs, mkItem(in))
			}
			return json.Marshal(map[string]any{"requests": reqs})
		}
		txt := ""
		if len(r.Inputs) == 1 {
			txt = r.Inputs[0]
		}
		return json.Marshal(mkItem(txt))
	case PChat, PResponses, PAnthropic, "":
		var inputVal any = ""
		switch {
		case len(r.InputTokens) == 1:
			inputVal = r.InputTokens[0]
		case len(r.InputTokens) > 1:
			inputVal = r.InputTokens
		case len(r.Inputs) == 1:
			inputVal = r.Inputs[0]
		case len(r.Inputs) > 1:
			inputVal = r.Inputs
		}
		out := map[string]any{"model": r.Model, "input": inputVal}
		if r.Dimensions != nil {
			out["dimensions"] = r.Dimensions
		}
		if r.EncodingFormat != "" {
			out["encoding_format"] = r.EncodingFormat
		}
		if r.User != "" {
			out["user"] = r.User
		}
		return json.Marshal(out)
	}
	return nil, errProto
}

// DecodeEmbedResp parses an OpenAI-family or Gemini embedding response.
func DecodeEmbedResp(proto string, body []byte) (*EmbedResp, error) {
	switch proto {
	case PGemini:
		type gVal struct {
			Values json.RawMessage `json:"values"`
		}
		var g struct {
			Embedding  *gVal  `json:"embedding"`
			Embeddings []gVal `json:"embeddings"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		resp := &EmbedResp{Usage: Usage{Protocol: PGemini}}
		if g.Embedding != nil {
			resp.Data = []EmbedVector{{Index: 0, Embedding: g.Embedding.Values}}
		}
		for i, e := range g.Embeddings {
			resp.Data = append(resp.Data, EmbedVector{Index: i, Embedding: e.Values})
		}
		return resp, nil
	case PChat, PResponses, PAnthropic, "":
		var c struct {
			Model string `json:"model"`
			Data  []struct {
				Index     int             `json:"index"`
				Embedding json.RawMessage `json:"embedding"`
			} `json:"data"`
			Usage *struct {
				PromptTokens int `json:"prompt_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(body, &c); err != nil {
			return nil, err
		}
		resp := &EmbedResp{Model: c.Model, Data: make([]EmbedVector, 0, len(c.Data))}
		for _, d := range c.Data {
			resp.Data = append(resp.Data, EmbedVector{Index: d.Index, Embedding: d.Embedding})
		}
		if c.Usage != nil {
			pt := c.Usage.PromptTokens
			if pt == 0 {
				pt = c.Usage.TotalTokens
			}
			resp.Usage = Usage{Prompt: pt, Protocol: PChat, Counted: true}
		}
		return resp, nil
	}
	return nil, errProto
}

// EncodeEmbedResp formats an EmbedResp onto OpenAI-family or Gemini JSON.
func EncodeEmbedResp(proto string, resp *EmbedResp) ([]byte, error) {
	switch proto {
	case PGemini:
		if len(resp.Data) > 1 {
			list := make([]map[string]any, 0, len(resp.Data))
			for _, v := range resp.Data {
				list = append(list, map[string]any{"values": v.Embedding})
			}
			return json.Marshal(map[string]any{"embeddings": list})
		}
		var vals json.RawMessage
		if len(resp.Data) == 1 {
			vals = resp.Data[0].Embedding
		}
		return json.Marshal(map[string]any{"embedding": map[string]any{"values": vals}})
	case PChat, PResponses, PAnthropic, "":
		list := make([]map[string]any, 0, len(resp.Data))
		for _, v := range resp.Data {
			list = append(list, map[string]any{"object": "embedding", "index": v.Index, "embedding": v.Embedding})
		}
		out := map[string]any{
			"object": "list",
			"data":   list,
			"usage":  map[string]int{"prompt_tokens": resp.Usage.Prompt, "total_tokens": resp.Usage.Prompt},
		}
		if resp.Model != "" {
			out["model"] = resp.Model
		}
		return json.Marshal(out)
	}
	return nil, errProto
}

func embedUpstreamURLForCandidate(c *Candidate, proto, clientPath, rawQuery, model string, batch bool) string {
	var base, dialect, apiVer string
	if c != nil {
		base, dialect, apiVer = c.BaseURL, c.Dialect, c.APIVersion
	}
	trimmedBase := strings.TrimRight(base, "/")
	if ResolveDialect(dialect, trimmedBase, model) == DialectAzure && proto != PGemini {
		ver := azureAPIVersion(apiVer, rawQuery)
		dep := model
		if dep == "" {
			dep = "embedding"
		}
		if strings.Contains(trimmedBase, "/openai/deployments/") {
			return trimmedBase + "/embeddings?api-version=" + url.QueryEscape(ver)
		}
		return trimmedBase + "/openai/deployments/" + url.PathEscape(dep) + "/embeddings?api-version=" + url.QueryEscape(ver)
	}
	return embedUpstreamURL(trimmedBase, proto, clientPath, rawQuery, model, batch)
}

func embedUpstreamURL(base, proto, clientPath, rawQuery, model string, batch bool) string {
	trimmedBase := strings.TrimRight(base, "/")
	if proto != PGemini {
		return joinUpstreamPath(trimmedBase, "/v1/embeddings", rawQuery)
	}
	if protoOfEmbedPath(clientPath) == PGemini {
		return joinUpstreamPath(trimmedBase, clientPath, rawQuery)
	}
	if model == "" {
		model = "text-embedding-004"
	}
	action := ":embedContent"
	if batch {
		action = ":batchEmbedContents"
	}
	if hasVersionSuffix(trimmedBase) {
		return trimmedBase + "/models/" + url.PathEscape(model) + action
	}
	return trimmedBase + "/v1beta/models/" + url.PathEscape(model) + action
}
