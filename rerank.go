package quadwire

import (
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

func parseRerankTextElem(c *jsonCur) string {
	if c.consumeNull() {
		return ""
	}
	switch c.peek() {
	case '"':
		return c.s()
	case '{':
		return parseRerankTextObj(c)
	}
	c.skip()
	return ""
}

func parseRerankTextObj(c *jsonCur) string {
	if c.consumeNull() {
		return ""
	}
	ef, ee, eok := c.enterObj()
	if !eok || ee {
		return ""
	}
	var out string
	for k, more := c.key(&ef); more; k, more = c.key(&ef) {
		if string(k) == "text" {
			out = c.s()
		} else {
			c.skip()
		}
	}
	return out
}

// ParseRerank decodes a rerank request from standard Cohere/Jina, DashScope,
// or Bedrock rerank JSON.
func ParseRerank(proto string, body []byte) (*RerankRequest, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	req := &RerankRequest{}
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch proto {
			case protoRerankDashScope:
				switch string(k) {
				case "model":
					req.Model = c.s()
				case "input":
					if !c.consumeNull() {
						inf, ine, inok := c.enterObj()
						if inok && !ine {
							for ik, imore := c.key(&inf); imore; ik, imore = c.key(&inf) {
								switch string(ik) {
								case "query":
									req.Query = c.s()
								case "documents":
									req.Documents = c.strArr()
								default:
									c.skip()
								}
							}
						}
					}
				case "parameters":
					if !c.consumeNull() {
						pf, pe, pok := c.enterObj()
						if pok && !pe {
							for pk, pmore := c.key(&pf); pmore; pk, pmore = c.key(&pf) {
								switch string(pk) {
								case "top_n":
									req.TopN = c.readIntPtr()
								case "return_documents":
									req.ReturnDocuments = c.readBoolPtr()
								default:
									c.skip()
								}
							}
						}
					}
				default:
					c.skip()
				}
			case protoRerankBedrock:
				switch string(k) {
				case "queries":
					if !c.consumeNull() {
						qf, qe, qok := c.enterArr()
						if qok && !qe {
							idx := 0
							for c.elem(&qf) {
								if c.consumeNull() || idx > 0 {
									if idx > 0 {
										c.skip()
									}
									idx++
									continue
								}
								ef, ee, eok := c.enterObj()
								if eok && !ee {
									for qk, qmore := c.key(&ef); qmore; qk, qmore = c.key(&ef) {
										if string(qk) == "textQuery" {
											req.Query = parseRerankTextObj(&c)
										} else {
											c.skip()
										}
									}
								}
								idx++
							}
						}
					}
				case "sources":
					if !c.consumeNull() {
						sf, se, sok := c.enterArr()
						if sok && !se {
							for c.elem(&sf) {
								if c.consumeNull() {
									continue
								}
								ef, ee, eok := c.enterObj()
								var doc string
								if eok && !ee {
									for sk, smore := c.key(&ef); smore; sk, smore = c.key(&ef) {
										if string(sk) == "inlineDocumentSource" && !c.consumeNull() {
											inf, ine, inok := c.enterObj()
											if inok && !ine {
												for ik, imore := c.key(&inf); imore; ik, imore = c.key(&inf) {
													if string(ik) == "textDocument" {
														doc = parseRerankTextObj(&c)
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
								req.Documents = append(req.Documents, doc)
							}
						}
					}
				case "rerankingConfiguration":
					if !c.consumeNull() {
						cf, ce, cok := c.enterObj()
						if cok && !ce {
							for ck, cmore := c.key(&cf); cmore; ck, cmore = c.key(&cf) {
								if string(ck) == "bedrockRerankingConfiguration" && !c.consumeNull() {
									bf, be, bok := c.enterObj()
									if bok && !be {
										for bk, bmore := c.key(&bf); bmore; bk, bmore = c.key(&bf) {
											switch string(bk) {
											case "numberOfResults":
												req.TopN = c.readIntPtr()
											case "modelConfiguration":
												if !c.consumeNull() {
													mf, me, mok := c.enterObj()
													if mok && !me {
														for mk, mmore := c.key(&mf); mmore; mk, mmore = c.key(&mf) {
															if string(mk) == "modelArn" {
																req.Model = c.s()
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
									}
								} else {
									c.skip()
								}
							}
						}
					}
				default:
					c.skip()
				}
			default:
				switch string(k) {
				case "model":
					req.Model = c.s()
				case "query":
					req.Query = c.s()
				case "top_n":
					req.TopN = c.readIntPtr()
				case "return_documents":
					req.ReturnDocuments = c.readBoolPtr()
				case "documents":
					if !c.consumeNull() {
						df, de, dok := c.enterArr()
						if dok && !de {
							for c.elem(&df) {
								txt := parseRerankTextElem(&c)
								req.Documents = append(req.Documents, txt)
							}
						}
					}
				default:
					c.skip()
				}
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	return req, nil
}

// BuildRerank encodes a RerankRequest into standard, DashScope, or Bedrock JSON.
func BuildRerank(proto string, r *RerankRequest) ([]byte, error) {
	capHint := 128 + len(r.Model) + len(r.Query) + len(r.Documents)*64
	j := newJB(capHint)
	j.b = append(j.b, '{')
	switch proto {
	case protoRerankDashScope:
		j.kvAlways("model", r.Model)
		j.openObj("input")
		j.kvAlways("query", r.Query)
		j.openArr("documents")
		for i, d := range r.Documents {
			if i > 0 {
				j.b = append(j.b, ',')
			}
			j.b = appendJSONString(j.b, d)
		}
		j.b = append(j.b, ']', '}')
		if r.TopN != nil || r.ReturnDocuments != nil {
			j.openObj("parameters")
			j.kvIntPtr("top_n", r.TopN)
			j.kvBoolPtr("return_documents", r.ReturnDocuments)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}')
		return j.b, nil
	case protoRerankBedrock:
		j.openArr("queries")
		j.elemObj()
		j.kvAlways("type", "TEXT")
		j.openObj("textQuery")
		j.kvAlways("text", r.Query)
		j.b = append(j.b, '}', '}', ']')
		j.openArr("sources")
		for _, doc := range r.Documents {
			j.elemObj()
			j.kvAlways("type", "INLINE")
			j.openObj("inlineDocumentSource")
			j.kvAlways("type", "TEXT")
			j.openObj("textDocument")
			j.kvAlways("text", doc)
			j.b = append(j.b, '}', '}', '}')
		}
		j.b = append(j.b, ']')
		if r.Model != "" || r.TopN != nil {
			j.openObj("rerankingConfiguration")
			j.kvAlways("type", "BEDROCK_RERANKING_MODEL")
			j.openObj("bedrockRerankingConfiguration")
			j.kvIntPtr("numberOfResults", r.TopN)
			if r.Model != "" {
				j.openObj("modelConfiguration")
				j.kvAlways("modelArn", r.Model)
				j.b = append(j.b, '}')
			}
			j.b = append(j.b, '}', '}')
		}
		j.b = append(j.b, '}')
		return j.b, nil
	default:
		j.kvAlways("model", r.Model)
		j.kvAlways("query", r.Query)
		j.openArr("documents")
		for i, d := range r.Documents {
			if i > 0 {
				j.b = append(j.b, ',')
			}
			j.b = appendJSONString(j.b, d)
		}
		j.b = append(j.b, ']')
		j.kvIntPtr("top_n", r.TopN)
		j.kvBoolPtr("return_documents", r.ReturnDocuments)
		j.b = append(j.b, '}')
		return j.b, nil
	}
}

func parseRerankResultsArr(c *jsonCur, isBedrock bool, out *[]RerankResult) {
	if c.consumeNull() {
		return
	}
	rf, re, rok := c.enterArr()
	if !rok || re {
		return
	}
	scoreKey := "relevance_score"
	if isBedrock {
		scoreKey = "relevanceScore"
	}
	for c.elem(&rf) {
		if c.consumeNull() {
			continue
		}
		ef, ee, eok := c.enterObj()
		if !eok {
			return
		}
		var res RerankResult
		if !ee {
			for k, more := c.key(&ef); more; k, more = c.key(&ef) {
				switch string(k) {
				case "index":
					res.Index, _ = c.readInt()
				case scoreKey:
					if f, ok := c.readFloat(); ok {
						res.RelevanceScore = f
					}
				case "document":
					if isBedrock {
						if !c.consumeNull() {
							df, de, dok := c.enterObj()
							if dok && !de {
								for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
									if string(dk) == "textDocument" {
										res.Document = parseRerankTextObj(c)
									} else {
										c.skip()
									}
								}
							}
						}
					} else {
						res.Document = parseRerankTextElem(c)
					}
				default:
					c.skip()
				}
			}
		}
		*out = append(*out, res)
	}
}

// DecodeRerankResp parses a rerank response from standard, DashScope, or Bedrock JSON.
func DecodeRerankResp(proto string, body []byte) (*RerankResp, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	resp := &RerankResp{}
	var hasUsage, hasMetaTokens bool
	var usageTotal, usagePrompt, metaInputTokens int
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch proto {
			case protoRerankDashScope:
				switch string(k) {
				case "request_id":
					resp.ID = c.s()
				case "output":
					if !c.consumeNull() {
						of, oe, ook := c.enterObj()
						if ook && !oe {
							for ok2, omore := c.key(&of); omore; ok2, omore = c.key(&of) {
								if string(ok2) == "results" {
									parseRerankResultsArr(&c, false, &resp.Results)
								} else {
									c.skip()
								}
							}
						}
					}
				case "usage":
					if !c.consumeNull() {
						hasUsage = true
						uf, ue, uok := c.enterObj()
						if uok && !ue {
							for uk, umore := c.key(&uf); umore; uk, umore = c.key(&uf) {
								if string(uk) == "total_tokens" {
									usageTotal, _ = c.readInt()
								} else {
									c.skip()
								}
							}
						}
					}
				default:
					c.skip()
				}
			case protoRerankBedrock:
				if string(k) == "results" {
					parseRerankResultsArr(&c, true, &resp.Results)
				} else {
					c.skip()
				}
			default:
				switch string(k) {
				case "id":
					resp.ID = c.s()
				case "model":
					resp.Model = c.s()
				case "results":
					parseRerankResultsArr(&c, false, &resp.Results)
				case "usage":
					if !c.consumeNull() {
						hasUsage = true
						uf, ue, uok := c.enterObj()
						if uok && !ue {
							for uk, umore := c.key(&uf); umore; uk, umore = c.key(&uf) {
								switch string(uk) {
								case "prompt_tokens":
									usagePrompt, _ = c.readInt()
								case "total_tokens":
									usageTotal, _ = c.readInt()
								default:
									c.skip()
								}
							}
						}
					}
				case "meta":
					if !c.consumeNull() {
						mf, me, mok := c.enterObj()
						if mok && !me {
							for mk, mmore := c.key(&mf); mmore; mk, mmore = c.key(&mf) {
								if string(mk) == "tokens" && !c.consumeNull() {
									hasMetaTokens = true
									tf, te, tok := c.enterObj()
									if tok && !te {
										for tk, tmore := c.key(&tf); tmore; tk, tmore = c.key(&tf) {
											if string(tk) == "input_tokens" {
												metaInputTokens, _ = c.readInt()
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
					}
				default:
					c.skip()
				}
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	if proto == protoRerankDashScope {
		if hasUsage {
			resp.Usage = Usage{Prompt: usageTotal, Protocol: PChat, Counted: true}
		}
	} else if proto != protoRerankBedrock {
		if hasUsage {
			pt := usagePrompt
			if pt == 0 {
				pt = usageTotal
			}
			resp.Usage = Usage{Prompt: pt, Protocol: PChat, Counted: true}
		} else if hasMetaTokens {
			resp.Usage = Usage{Prompt: metaInputTokens, Protocol: PChat, Counted: true}
		}
	}
	return resp, nil
}

// EncodeRerankResp formats a RerankResp into standard, DashScope, or Bedrock JSON.
func EncodeRerankResp(proto string, resp *RerankResp) ([]byte, error) {
	j := newJB(128 + len(resp.Results)*80)
	j.b = append(j.b, '{')
	if proto == protoRerankBedrock {
		j.openArr("results")
		for _, r := range resp.Results {
			j.elemObj()
			j.kvInt("index", r.Index)
			j.kvFloat("relevanceScore", r.RelevanceScore)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, ']', '}')
		return j.result()
	}
	appendResults := func() {
		j.openArr("results")
		for _, r := range resp.Results {
			j.elemObj()
			j.kvInt("index", r.Index)
			j.kvFloat("relevance_score", r.RelevanceScore)
			if r.Document != "" {
				j.openObj("document")
				j.kvAlways("text", r.Document)
				j.b = append(j.b, '}')
			}
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, ']')
	}
	if proto == protoRerankDashScope {
		j.openObj("output")
		appendResults()
		j.b = append(j.b, '}')
		if resp.Usage.Counted {
			j.openObj("usage")
			j.kvInt("total_tokens", resp.Usage.Prompt)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}')
		return j.result()
	}
	appendResults()
	j.kv("model", resp.Model)
	if resp.Usage.Counted {
		j.openObj("usage")
		j.kvInt("prompt_tokens", resp.Usage.Prompt)
		j.kvInt("total_tokens", resp.Usage.Prompt)
		j.b = append(j.b, '}')
	}
	j.b = append(j.b, '}')
	return j.result()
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
