package quadwire

import (
	"encoding/json"
	"net/http"
	"strings"
)

// RerankRequest is the canonical IR across OpenAI/Cohere/Jina (/v1/rerank),
// Alibaba DashScope native rerank, and AWS Bedrock Rerank.
type RerankRequest struct {
	Model           string
	Query           string
	Documents       []string
	TopN            *int
	ReturnDocuments *bool
}

// RerankResult represents one ranked candidate document.
type RerankResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
	Document       string  `json:"document,omitempty"`
}

// RerankResp is the canonical IR for a rerank response.
type RerankResp struct {
	ID      string
	Model   string
	Results []RerankResult
	Usage   Usage
}

const (
	protoRerankStd       = "rerank_std"
	protoRerankDashScope = "rerank_dashscope"
	protoRerankBedrock   = "rerank_bedrock"
)

func isRerankPath(p string) bool {
	return strings.HasSuffix(p, "/rerank") || strings.HasSuffix(p, "/text-rerank")
}

func protoOfRerankPath(p string) string {
	switch {
	case strings.HasSuffix(p, "/text-rerank"):
		return protoRerankDashScope
	case strings.HasSuffix(p, "/rerank") && strings.Contains(p, "/rerankers/"):
		return protoRerankBedrock
	case strings.HasSuffix(p, "/rerank"):
		return protoRerankStd
	}
	return ""
}

func isCountTokensPath(p string) bool {
	return strings.HasSuffix(p, "/messages/count_tokens") || strings.HasSuffix(p, ":countTokens")
}

type rerankTextWrap struct {
	Text string `json:"text"`
}

func extractRerankText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var obj rerankTextWrap
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Text, true
	}
	return "", false
}

// ParseRerank decodes a rerank request from standard Cohere/Jina, DashScope,
// or Bedrock rerank JSON.
func ParseRerank(proto string, body []byte) (*RerankRequest, error) {
	switch proto {
	case protoRerankDashScope:
		var d struct {
			Model string `json:"model"`
			Input struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
			} `json:"input"`
			Parameters *struct {
				TopN            *int  `json:"top_n"`
				ReturnDocuments *bool `json:"return_documents"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(body, &d); err != nil {
			return nil, err
		}
		req := &RerankRequest{Model: d.Model, Query: d.Input.Query, Documents: d.Input.Documents}
		if d.Parameters != nil {
			req.TopN, req.ReturnDocuments = d.Parameters.TopN, d.Parameters.ReturnDocuments
		}
		return req, nil
	case protoRerankBedrock:
		var b struct {
			Queries []struct {
				TextQuery rerankTextWrap `json:"textQuery"`
			} `json:"queries"`
			Sources []struct {
				Inline struct {
					TextDoc rerankTextWrap `json:"textDocument"`
				} `json:"inlineDocumentSource"`
			} `json:"sources"`
			Cfg *struct {
				Bedrock *struct {
					Num   *int `json:"numberOfResults"`
					Model *struct {
						ARN string `json:"modelArn"`
					} `json:"modelConfiguration"`
				} `json:"bedrockRerankingConfiguration"`
			} `json:"rerankingConfiguration"`
		}
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, err
		}
		req := &RerankRequest{}
		if len(b.Queries) > 0 {
			req.Query = b.Queries[0].TextQuery.Text
		}
		for _, s := range b.Sources {
			req.Documents = append(req.Documents, s.Inline.TextDoc.Text)
		}
		if b.Cfg != nil && b.Cfg.Bedrock != nil {
			req.TopN = b.Cfg.Bedrock.Num
			if b.Cfg.Bedrock.Model != nil {
				req.Model = b.Cfg.Bedrock.Model.ARN
			}
		}
		return req, nil
	default:
		var s struct {
			Model           string            `json:"model"`
			Query           string            `json:"query"`
			Documents       []json.RawMessage `json:"documents"`
			TopN            *int              `json:"top_n"`
			ReturnDocuments *bool             `json:"return_documents"`
		}
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, err
		}
		req := &RerankRequest{Model: s.Model, Query: s.Query, TopN: s.TopN, ReturnDocuments: s.ReturnDocuments, Documents: make([]string, 0, len(s.Documents))}
		for _, raw := range s.Documents {
			if txt, ok := extractRerankText(raw); ok {
				req.Documents = append(req.Documents, txt)
			}
		}
		return req, nil
	}
}

// BuildRerank encodes a RerankRequest into standard, DashScope, or Bedrock JSON.
func BuildRerank(proto string, r *RerankRequest) ([]byte, error) {
	switch proto {
	case protoRerankDashScope:
		out := map[string]any{"model": r.Model, "input": map[string]any{"query": r.Query, "documents": r.Documents}}
		params := map[string]any{}
		if r.TopN != nil {
			params["top_n"] = r.TopN
		}
		if r.ReturnDocuments != nil {
			params["return_documents"] = r.ReturnDocuments
		}
		if len(params) > 0 {
			out["parameters"] = params
		}
		return json.Marshal(out)
	case protoRerankBedrock:
		srcs := make([]map[string]any, 0, len(r.Documents))
		for _, doc := range r.Documents {
			srcs = append(srcs, map[string]any{"type": "INLINE", "inlineDocumentSource": map[string]any{"type": "TEXT", "textDocument": rerankTextWrap{doc}}})
		}
		out := map[string]any{"queries": []map[string]any{{"type": "TEXT", "textQuery": rerankTextWrap{r.Query}}}, "sources": srcs}
		if r.Model != "" || r.TopN != nil {
			brCfg := map[string]any{}
			if r.TopN != nil {
				brCfg["numberOfResults"] = *r.TopN
			}
			if r.Model != "" {
				brCfg["modelConfiguration"] = map[string]any{"modelArn": r.Model}
			}
			out["rerankingConfiguration"] = map[string]any{"type": "BEDROCK_RERANKING_MODEL", "bedrockRerankingConfiguration": brCfg}
		}
		return json.Marshal(out)
	default:
		out := map[string]any{"model": r.Model, "query": r.Query, "documents": r.Documents}
		if r.TopN != nil {
			out["top_n"] = r.TopN
		}
		if r.ReturnDocuments != nil {
			out["return_documents"] = r.ReturnDocuments
		}
		return json.Marshal(out)
	}
}

// DecodeRerankResp parses a rerank response from standard, DashScope, or Bedrock JSON.
func DecodeRerankResp(proto string, body []byte) (*RerankResp, error) {
	switch proto {
	case protoRerankDashScope:
		var d struct {
			RequestID string `json:"request_id"`
			Output    struct {
				Results []struct {
					Index          int             `json:"index"`
					RelevanceScore float64         `json:"relevance_score"`
					Document       *rerankTextWrap `json:"document"`
				} `json:"results"`
			} `json:"output"`
			Usage *struct {
				TotalTokens int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(body, &d); err != nil {
			return nil, err
		}
		resp := &RerankResp{ID: d.RequestID}
		for _, r := range d.Output.Results {
			res := RerankResult{Index: r.Index, RelevanceScore: r.RelevanceScore}
			if r.Document != nil {
				res.Document = r.Document.Text
			}
			resp.Results = append(resp.Results, res)
		}
		if d.Usage != nil {
			resp.Usage = Usage{Prompt: d.Usage.TotalTokens, Protocol: PChat, Counted: true}
		}
		return resp, nil
	case protoRerankBedrock:
		var b struct {
			Results []struct {
				Index          int     `json:"index"`
				RelevanceScore float64 `json:"relevanceScore"`
				Document       *struct {
					TextDocument *rerankTextWrap `json:"textDocument"`
				} `json:"document"`
			} `json:"results"`
		}
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, err
		}
		resp := &RerankResp{}
		for _, r := range b.Results {
			res := RerankResult{Index: r.Index, RelevanceScore: r.RelevanceScore}
			if r.Document != nil && r.Document.TextDocument != nil {
				res.Document = r.Document.TextDocument.Text
			}
			resp.Results = append(resp.Results, res)
		}
		return resp, nil
	default:
		var s struct {
			ID      string `json:"id"`
			Model   string `json:"model"`
			Results []struct {
				Index          int             `json:"index"`
				RelevanceScore float64         `json:"relevance_score"`
				Document       json.RawMessage `json:"document"`
			} `json:"results"`
			Meta *struct {
				Tokens *struct {
					InputTokens int `json:"input_tokens"`
				} `json:"tokens"`
			} `json:"meta"`
			Usage *struct {
				PromptTokens int `json:"prompt_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, err
		}
		resp := &RerankResp{ID: s.ID, Model: s.Model}
		for _, r := range s.Results {
			doc, _ := extractRerankText(r.Document)
			resp.Results = append(resp.Results, RerankResult{Index: r.Index, RelevanceScore: r.RelevanceScore, Document: doc})
		}
		if s.Usage != nil {
			pt := s.Usage.PromptTokens
			if pt == 0 {
				pt = s.Usage.TotalTokens
			}
			resp.Usage = Usage{Prompt: pt, Protocol: PChat, Counted: true}
		} else if s.Meta != nil && s.Meta.Tokens != nil {
			resp.Usage = Usage{Prompt: s.Meta.Tokens.InputTokens, Protocol: PChat, Counted: true}
		}
		return resp, nil
	}
}

// EncodeRerankResp formats a RerankResp into standard, DashScope, or Bedrock JSON.
func EncodeRerankResp(proto string, resp *RerankResp) ([]byte, error) {
	if proto == protoRerankBedrock {
		items := make([]map[string]any, 0, len(resp.Results))
		for _, r := range resp.Results {
			items = append(items, map[string]any{"index": r.Index, "relevanceScore": r.RelevanceScore})
		}
		return json.Marshal(map[string]any{"results": items})
	}
	items := make([]map[string]any, 0, len(resp.Results))
	for _, r := range resp.Results {
		it := map[string]any{"index": r.Index, "relevance_score": r.RelevanceScore}
		if r.Document != "" {
			it["document"] = map[string]string{"text": r.Document}
		}
		items = append(items, it)
	}
	if proto == protoRerankDashScope {
		out := map[string]any{"output": map[string]any{"results": items}}
		if resp.Usage.Counted {
			out["usage"] = map[string]any{"total_tokens": resp.Usage.Prompt}
		}
		return json.Marshal(out)
	}
	out := map[string]any{"results": items}
	if resp.Model != "" {
		out["model"] = resp.Model
	}
	if resp.Usage.Counted {
		out["usage"] = map[string]any{"prompt_tokens": resp.Usage.Prompt, "total_tokens": resp.Usage.Prompt}
	}
	return json.Marshal(out)
}

func rerankProtoOfCandidate(c *Candidate) string {
	if c == nil {
		return protoRerankStd
	}
	switch ResolveDialect(c.Dialect, c.BaseURL, "") {
	case DialectQwen:
		if strings.Contains(c.BaseURL, "compatible-mode") {
			return protoRerankStd
		}
		return protoRerankDashScope
	case DialectBedrock:
		return protoRerankBedrock
	default:
		return protoRerankStd
	}
}

func rerankUpstreamURL(c *Candidate, proto, clientPath, rawQuery string) string {
	base := ""
	if c != nil {
		base = strings.TrimRight(c.BaseURL, "/")
	}
	switch proto {
	case protoRerankDashScope:
		if strings.HasSuffix(base, "/text-rerank") {
			return base
		}
		return base + "/api/v1/services/rerank/text-rerank/text-rerank"
	case protoRerankBedrock:
		return base + "/rerank"
	default:
		if strings.HasSuffix(clientPath, "/rerank") {
			return joinUpstreamPath(base, clientPath, rawQuery)
		}
		return joinUpstreamPath(base, "/v1/rerank", rawQuery)
	}
}

func isGatewayJSONRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	p := r.URL.Path
	if ProtoOfPath(p) == "" && !isEmbedPath(p) && !isRerankPath(p) && !isCountTokensPath(p) {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return ct == "" || strings.Contains(ct, "application/json")
}
