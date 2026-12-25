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
			req.TopN = d.Parameters.TopN
			req.ReturnDocuments = d.Parameters.ReturnDocuments
		}
		return req, nil
	case protoRerankBedrock:
		var b struct {
			Queries []struct {
				TextQuery struct {
					Text string `json:"text"`
				} `json:"textQuery"`
			} `json:"queries"`
			Sources []struct {
				InlineDocumentSource struct {
					TextDocument struct {
						Text string `json:"text"`
					} `json:"textDocument"`
				} `json:"inlineDocumentSource"`
			} `json:"sources"`
			RerankingConfiguration *struct {
				BedrockRerankingConfiguration *struct {
					NumberOfResults *int `json:"numberOfResults"`
					ModelConfiguration *struct {
						ModelArn string `json:"modelArn"`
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
			req.Documents = append(req.Documents, s.InlineDocumentSource.TextDocument.Text)
		}
		if b.RerankingConfiguration != nil && b.RerankingConfiguration.BedrockRerankingConfiguration != nil {
			cfg := b.RerankingConfiguration.BedrockRerankingConfiguration
			req.TopN = cfg.NumberOfResults
			if cfg.ModelConfiguration != nil {
				req.Model = cfg.ModelConfiguration.ModelArn
			}
		}
		return req, nil
	default: // protoRerankStd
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
		req := &RerankRequest{
			Model:           s.Model,
			Query:           s.Query,
			TopN:            s.TopN,
			ReturnDocuments: s.ReturnDocuments,
			Documents:       make([]string, 0, len(s.Documents)),
		}
		for _, raw := range s.Documents {
			var str string
			if json.Unmarshal(raw, &str) == nil {
				req.Documents = append(req.Documents, str)
			} else {
				var obj struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(raw, &obj) == nil {
					req.Documents = append(req.Documents, obj.Text)
				}
			}
		}
		return req, nil
	}
}

// BuildRerank encodes a RerankRequest into standard, DashScope, or Bedrock JSON.
func BuildRerank(proto string, r *RerankRequest) ([]byte, error) {
	switch proto {
	case protoRerankDashScope:
		type dIn struct {
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		type dParam struct {
			TopN            *int  `json:"top_n,omitempty"`
			ReturnDocuments *bool `json:"return_documents,omitempty"`
		}
		out := struct {
			Model      string  `json:"model"`
			Input      dIn     `json:"input"`
			Parameters *dParam `json:"parameters,omitempty"`
		}{
			Model: r.Model,
			Input: dIn{Query: r.Query, Documents: r.Documents},
		}
		if r.TopN != nil || r.ReturnDocuments != nil {
			out.Parameters = &dParam{TopN: r.TopN, ReturnDocuments: r.ReturnDocuments}
		}
		return json.Marshal(out)
	case protoRerankBedrock:
		type bQuery struct {
			Type      string `json:"type"`
			TextQuery struct {
				Text string `json:"text"`
			} `json:"textQuery"`
		}
		type bSource struct {
			Type                 string `json:"type"`
			InlineDocumentSource struct {
				Type         string `json:"type"`
				TextDocument struct {
					Text string `json:"text"`
				} `json:"textDocument"`
			} `json:"inlineDocumentSource"`
		}
		srcs := make([]bSource, 0, len(r.Documents))
		for _, doc := range r.Documents {
			var bs bSource
			bs.Type = "INLINE"
			bs.InlineDocumentSource.Type = "TEXT"
			bs.InlineDocumentSource.TextDocument.Text = doc
			srcs = append(srcs, bs)
		}
		var bq bQuery
		bq.Type = "TEXT"
		bq.TextQuery.Text = r.Query
		out := map[string]any{
			"queries": []bQuery{bq},
			"sources": srcs,
		}
		if r.Model != "" || r.TopN != nil {
			brCfg := map[string]any{}
			if r.TopN != nil {
				brCfg["numberOfResults"] = *r.TopN
			}
			if r.Model != "" {
				brCfg["modelConfiguration"] = map[string]any{"modelArn": r.Model}
			}
			out["rerankingConfiguration"] = map[string]any{
				"type":                          "BEDROCK_RERANKING_MODEL",
				"bedrockRerankingConfiguration": brCfg,
			}
		}
		return json.Marshal(out)
	default:
		return json.Marshal(struct {
			Model           string   `json:"model"`
			Query           string   `json:"query"`
			Documents       []string `json:"documents"`
			TopN            *int     `json:"top_n,omitempty"`
			ReturnDocuments *bool    `json:"return_documents,omitempty"`
		}{
			Model:           r.Model,
			Query:           r.Query,
			Documents:       r.Documents,
			TopN:            r.TopN,
			ReturnDocuments: r.ReturnDocuments,
		})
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
					Index          int     `json:"index"`
					RelevanceScore float64 `json:"relevance_score"`
					Document       *struct {
						Text string `json:"text"`
					} `json:"document"`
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
					TextDocument *struct {
						Text string `json:"text"`
					} `json:"textDocument"`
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
			res := RerankResult{Index: r.Index, RelevanceScore: r.RelevanceScore}
			if len(r.Document) > 0 {
				var docStr string
				if json.Unmarshal(r.Document, &docStr) == nil {
					res.Document = docStr
				} else {
					var obj struct {
						Text string `json:"text"`
					}
					if json.Unmarshal(r.Document, &obj) == nil {
						res.Document = obj.Text
					}
				}
			}
			resp.Results = append(resp.Results, res)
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
	switch proto {
	case protoRerankDashScope:
		type dItem struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
			Document       *struct {
				Text string `json:"text"`
			} `json:"document,omitempty"`
		}
		items := make([]dItem, 0, len(resp.Results))
		for _, r := range resp.Results {
			it := dItem{Index: r.Index, RelevanceScore: r.RelevanceScore}
			if r.Document != "" {
				it.Document = &struct {
					Text string `json:"text"`
				}{Text: r.Document}
			}
			items = append(items, it)
		}
		out := map[string]any{
			"output": map[string]any{"results": items},
		}
		if resp.Usage.Counted {
			out["usage"] = map[string]any{"total_tokens": resp.Usage.Prompt}
		}
		return json.Marshal(out)
	case protoRerankBedrock:
		type bItem struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevanceScore"`
		}
		items := make([]bItem, 0, len(resp.Results))
		for _, r := range resp.Results {
			items = append(items, bItem{Index: r.Index, RelevanceScore: r.RelevanceScore})
		}
		return json.Marshal(map[string]any{"results": items})
	default:
		type sItem struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
			Document       *struct {
				Text string `json:"text"`
			} `json:"document,omitempty"`
		}
		items := make([]sItem, 0, len(resp.Results))
		for _, r := range resp.Results {
			it := sItem{Index: r.Index, RelevanceScore: r.RelevanceScore}
			if r.Document != "" {
				it.Document = &struct {
					Text string `json:"text"`
				}{Text: r.Document}
			}
			items = append(items, it)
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
}

func rerankProtoOfCandidate(c *Candidate) string {
	if c == nil {
		return protoRerankStd
	}
	d := ResolveDialect(c.Dialect, c.BaseURL, "")
	switch d {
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
