package quadwire

import (
	"encoding/json"
	"net/http"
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

func isChatOrEmbedJSONRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if ProtoOfPath(r.URL.Path) == "" && !isEmbedPath(r.URL.Path) {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return ct == "" || strings.Contains(ct, "application/json")
}

// ParseEmbed decodes an embedding request from OpenAI-compatible JSON or Gemini
// embedContent / batchEmbedContents JSON.
func ParseEmbed(proto string, body []byte) (*EmbedRequest, error) {
	switch proto {
	case PGemini:
		var g struct {
			Model                string `json:"model"`
			TaskType             string `json:"taskType"`
			Title                string `json:"title"`
			OutputDimensionality *int   `json:"outputDimensionality"`
			Content              *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			Requests []struct {
				Model                string `json:"model"`
				TaskType             string `json:"taskType"`
				Title                string `json:"title"`
				OutputDimensionality *int   `json:"outputDimensionality"`
				Content              struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"requests"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		req := &EmbedRequest{
			Model:      strings.TrimPrefix(g.Model, "models/"),
			Dimensions: g.OutputDimensionality,
			TaskType:   g.TaskType,
			Title:      g.Title,
		}
		if len(g.Requests) > 0 {
			req.Inputs = make([]string, 0, len(g.Requests))
			for _, sub := range g.Requests {
				if req.Model == "" && sub.Model != "" {
					req.Model = strings.TrimPrefix(sub.Model, "models/")
				}
				if req.Dimensions == nil && sub.OutputDimensionality != nil {
					req.Dimensions = sub.OutputDimensionality
				}
				if req.TaskType == "" && sub.TaskType != "" {
					req.TaskType = sub.TaskType
				}
				if req.Title == "" && sub.Title != "" {
					req.Title = sub.Title
				}
				var sb strings.Builder
				for _, p := range sub.Content.Parts {
					sb.WriteString(p.Text)
				}
				req.Inputs = append(req.Inputs, sb.String())
			}
			return req, nil
		}
		if g.Content != nil {
			var sb strings.Builder
			for _, p := range g.Content.Parts {
				sb.WriteString(p.Text)
			}
			req.Inputs = []string{sb.String()}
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
		req := &EmbedRequest{
			Model:          c.Model,
			Dimensions:     c.Dimensions,
			EncodingFormat: c.EncodingFormat,
			User:           c.User,
		}
		switch firstNonSpace(c.Input) {
		case '"':
			var s string
			if err := json.Unmarshal(c.Input, &s); err != nil {
				return nil, err
			}
			req.Inputs = []string{s}
		case '[':
			var arr []string
			if err := json.Unmarshal(c.Input, &arr); err == nil {
				req.Inputs = arr
			} else {
				var tokBatch [][]int
				if err := json.Unmarshal(c.Input, &tokBatch); err == nil {
					req.InputTokens = tokBatch
				} else {
					var tokSingle []int
					if err := json.Unmarshal(c.Input, &tokSingle); err == nil {
						req.InputTokens = [][]int{tokSingle}
					} else {
						req.Inputs = []string{string(c.Input)}
					}
				}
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
		if len(r.Inputs) > 1 {
			type gSub struct {
				Model   string `json:"model,omitempty"`
				Content struct {
					Parts []gPart `json:"parts"`
				} `json:"content"`
				TaskType             string `json:"taskType,omitempty"`
				Title                string `json:"title,omitempty"`
				OutputDimensionality *int   `json:"outputDimensionality,omitempty"`
			}
			reqs := make([]gSub, 0, len(r.Inputs))
			for _, in := range r.Inputs {
				sub := gSub{Model: model, TaskType: r.TaskType, Title: r.Title, OutputDimensionality: r.Dimensions}
				sub.Content.Parts = []gPart{{Text: in}}
				reqs = append(reqs, sub)
			}
			return json.Marshal(struct {
				Requests []gSub `json:"requests"`
			}{Requests: reqs})
		}
		txt := ""
		if len(r.Inputs) == 1 {
			txt = r.Inputs[0]
		}
		out := struct {
			Model   string `json:"model,omitempty"`
			Content struct {
				Parts []gPart `json:"parts"`
			} `json:"content"`
			TaskType             string `json:"taskType,omitempty"`
			Title                string `json:"title,omitempty"`
			OutputDimensionality *int   `json:"outputDimensionality,omitempty"`
		}{Model: model, TaskType: r.TaskType, Title: r.Title, OutputDimensionality: r.Dimensions}
		out.Content.Parts = []gPart{{Text: txt}}
		return json.Marshal(out)
	case PChat, PResponses, PAnthropic, "":
		var inputVal any
		if len(r.InputTokens) > 0 {
			if len(r.InputTokens) == 1 {
				inputVal = r.InputTokens[0]
			} else {
				inputVal = r.InputTokens
			}
		} else if len(r.Inputs) == 1 {
			inputVal = r.Inputs[0]
		} else if len(r.Inputs) > 1 {
			inputVal = r.Inputs
		} else {
			inputVal = ""
		}
		return json.Marshal(struct {
			Model          string `json:"model"`
			Input          any    `json:"input"`
			Dimensions     *int   `json:"dimensions,omitempty"`
			EncodingFormat string `json:"encoding_format,omitempty"`
			User           string `json:"user,omitempty"`
		}{
			Model:          r.Model,
			Input:          inputVal,
			Dimensions:     r.Dimensions,
			EncodingFormat: r.EncodingFormat,
			User:           r.User,
		})
	}
	return nil, errProto
}

// DecodeEmbedResp parses an OpenAI-family or Gemini embedding response.
func DecodeEmbedResp(proto string, body []byte) (*EmbedResp, error) {
	switch proto {
	case PGemini:
		var g struct {
			Embedding *struct {
				Values json.RawMessage `json:"values"`
			} `json:"embedding"`
			Embeddings []struct {
				Values json.RawMessage `json:"values"`
			} `json:"embeddings"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		resp := &EmbedResp{Usage: Usage{Protocol: PGemini}}
		if g.Embedding != nil {
			resp.Data = []EmbedVector{{Index: 0, Embedding: g.Embedding.Values}}
		} else if len(g.Embeddings) > 0 {
			resp.Data = make([]EmbedVector, 0, len(g.Embeddings))
			for i, e := range g.Embeddings {
				resp.Data = append(resp.Data, EmbedVector{Index: i, Embedding: e.Values})
			}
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
		resp := &EmbedResp{Model: c.Model}
		resp.Data = make([]EmbedVector, 0, len(c.Data))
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
			type gVec struct {
				Values json.RawMessage `json:"values"`
			}
			list := make([]gVec, 0, len(resp.Data))
			for _, v := range resp.Data {
				list = append(list, gVec{Values: v.Embedding})
			}
			return json.Marshal(struct {
				Embeddings []gVec `json:"embeddings"`
			}{Embeddings: list})
		}
		var vals json.RawMessage
		if len(resp.Data) == 1 {
			vals = resp.Data[0].Embedding
		}
		return json.Marshal(struct {
			Embedding struct {
				Values json.RawMessage `json:"values"`
			} `json:"embedding"`
		}{Embedding: struct {
			Values json.RawMessage `json:"values"`
		}{Values: vals}})
	case PChat, PResponses, PAnthropic, "":
		type oaiVec struct {
			Object    string          `json:"object"`
			Index     int             `json:"index"`
			Embedding json.RawMessage `json:"embedding"`
		}
		list := make([]oaiVec, 0, len(resp.Data))
		for _, v := range resp.Data {
			list = append(list, oaiVec{Object: "embedding", Index: v.Index, Embedding: v.Embedding})
		}
		out := struct {
			Object string   `json:"object"`
			Data   []oaiVec `json:"data"`
			Model  string   `json:"model,omitempty"`
			Usage  struct {
				PromptTokens int `json:"prompt_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}{
			Object: "list",
			Data:   list,
			Model:  resp.Model,
		}
		out.Usage.PromptTokens = resp.Usage.Prompt
		out.Usage.TotalTokens = resp.Usage.Prompt
		return json.Marshal(out)
	}
	return nil, errProto
}

func embedUpstreamURLForCandidate(c *Candidate, proto, clientPath, rawQuery, model string, batch bool) string {
	base := ""
	dialect := ""
	apiVer := ""
	if c != nil {
		base = c.BaseURL
		dialect = c.Dialect
		apiVer = c.APIVersion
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
	if proto == PGemini {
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
	return joinUpstreamPath(trimmedBase, "/v1/embeddings", rawQuery)
}
