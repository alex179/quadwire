package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// OpenAI Responses wire codec.

type rSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rContentPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ImageURL   json.RawMessage `json:"image_url,omitempty"`
	Detail     string          `json:"detail,omitempty"`
	FileData   string          `json:"file_data,omitempty"`
	FileURL    string          `json:"file_url,omitempty"`
	FileID     string          `json:"file_id,omitempty"`
	Filename   string          `json:"filename,omitempty"`
	InputAudio *cwInputAudio   `json:"input_audio,omitempty"`
	VideoURL   json.RawMessage `json:"video_url,omitempty"`
}

type rItem struct {
	Type             string          `json:"type"`
	Role             string          `json:"role,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	CallID           string          `json:"call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Arguments        string          `json:"arguments,omitempty"`
	Output           string          `json:"output,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	Summary          []rSummaryPart  `json:"summary,omitempty"`
}

type rReasoningCfg struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type rUsageDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type rOutUsageDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

type rUsage struct {
	InputTokens         int               `json:"input_tokens,omitempty"`
	OutputTokens        int               `json:"output_tokens,omitempty"`
	InputTokensDetails  *rUsageDetails    `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *rOutUsageDetails `json:"output_tokens_details,omitempty"`
}

func parseResponsesContentCur(c *jsonCur) (text string, parts []Part, isArr bool) {
	if c.consumeNull() {
		return "", nil, false
	}
	switch c.peek() {
	case '"':
		return c.s(), nil, false
	case '[':
		pf, pe, pok := c.enterArr()
		if !pok || pe {
			return "", nil, pok
		}
		var sb strings.Builder
		for c.elem(&pf) {
			if c.consumeNull() {
				continue
			}
			ef, ee, eok := c.enterObj()
			if !eok || ee {
				continue
			}
			var ptype, ptext, pdetail, pfData, pfURL, pfID, pfName, paData, paFmt, imgURL, vURL string
			var vFPS *int
			for pk, pmore := c.key(&ef); pmore; pk, pmore = c.key(&ef) {
				switch string(pk) {
				case "type":
					ptype = c.s()
				case "text":
					ptext = c.s()
				case "detail":
					pdetail = c.s()
				case "image_url":
					if !c.consumeNull() {
						switch c.peek() {
						case '"':
							imgURL = c.s()
						case '{':
							imf, ime, imok := c.enterObj()
							if imok && !ime {
								for ik, imore := c.key(&imf); imore; ik, imore = c.key(&imf) {
									if string(ik) == "url" {
										imgURL = c.s()
									} else {
										c.skip()
									}
								}
							}
						default:
							c.skip()
						}
					}
				case "file_data":
					pfData = c.s()
				case "file_url":
					pfURL = c.s()
				case "file_id":
					pfID = c.s()
				case "filename":
					pfName = c.s()
				case "input_audio":
					if !c.consumeNull() {
						af, ae, aok := c.enterObj()
						if aok && !ae {
							for ak, amore := c.key(&af); amore; ak, amore = c.key(&af) {
								switch string(ak) {
								case "data":
									paData = c.s()
								case "format":
									paFmt = c.s()
								default:
									c.skip()
								}
							}
						}
					}
				case "video_url":
					if !c.consumeNull() {
						switch c.peek() {
						case '"':
							vURL = c.s()
						case '{':
							vf, ve, vok := c.enterObj()
							if vok && !ve {
								for vk, vmore := c.key(&vf); vmore; vk, vmore = c.key(&vf) {
									switch string(vk) {
									case "url":
										vURL = c.s()
									case "fps":
										vFPS = c.readIntPtr()
									default:
										c.skip()
									}
								}
							}
						default:
							c.skip()
						}
					}
				default:
					c.skip()
				}
			}
			switch ptype {
			case "input_text", "output_text", "text":
				if ptext != "" {
					sb.WriteString(ptext)
					parts = append(parts, Part{Kind: KText, Text: ptext})
				}
			case "input_image":
				if imgURL != "" {
					parts = append(parts, Part{Kind: KImage, Image: parseImageURL(imgURL, pdetail)})
				}
			case "input_file":
				if mp := parseMediaRef("document", "application/pdf", pfData, pfURL, pfID, pfName, nil); mp != nil {
					parts = append(parts, Part{Kind: KMedia, Media: mp})
				}
			case "input_audio":
				if paData != "" {
					fmtName := strings.TrimSpace(paFmt)
					if fmtName == "" {
						fmtName = "wav"
					}
					parts = append(parts, Part{Kind: KMedia, Media: &MediaPart{MediaType: "audio", MimeType: "audio/" + fmtName, Data: paData}})
				}
			case "video_url", "input_video":
				if mp := parseMediaRef("video", "video/mp4", vURL, vURL, "", "", vFPS); mp != nil {
					parts = append(parts, Part{Kind: KMedia, Media: mp})
				}
			}
		}
		return sb.String(), parts, true
	}
	c.err = true
	return "", nil, false
}

func parseResponses(body []byte) (*Request, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	req := &Request{}
	var instructions string
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "model":
				req.Model = c.s()
			case "instructions":
				instructions = c.s()
			case "parallel_tool_calls":
				req.ParallelToolCalls = c.readBoolPtr()
			case "truncation":
				req.Truncation = c.s()
			case "temperature":
				req.Temperature = c.readFloatPtr()
			case "top_p":
				req.TopP = c.readFloatPtr()
			case "metadata":
				req.Metadata = c.raw()
			case "reasoning":
				if !c.consumeNull() {
					rf, re, rok := c.enterObj()
					if rok && !re {
						for rk, rmore := c.key(&rf); rmore; rk, rmore = c.key(&rf) {
							switch string(rk) {
							case "effort":
								req.Reasoning = c.s()
							case "summary":
								req.ReasoningSummary = c.s()
							default:
								c.skip()
							}
						}
					}
				}
			case "text":
				if !c.consumeNull() {
					tf, te, tok := c.enterObj()
					if tok && !te {
						for tk, tmore := c.key(&tf); tmore; tk, tmore = c.key(&tf) {
							switch string(tk) {
							case "format":
								req.OutputFormat = c.raw()
							case "verbosity":
								req.TextVerbosity = c.s()
							default:
								c.skip()
							}
						}
					}
				}
			case "tools":
				parseResponsesTools(&c, req)
			case "tool_choice":
				if !c.consumeNull() {
					if c.peek() == '"' {
						req.ToolChoice = c.s()
					} else if t := c.valSlice(); len(t) > 0 {
						var tc any
						if json.Unmarshal(t, &tc) == nil {
							req.ToolChoice = tc
						}
					}
				}
			case "max_output_tokens":
				if mt, ok2 := c.readInt(); ok2 {
					req.MaxTokens = mt
				}
			case "previous_response_id":
				req.PreviousResponseID = c.s()
			case "store":
				req.Store = c.readBoolPtr()
			case "background":
				req.Background = c.readBoolPtr()
			case "conversation":
				if !c.consumeNull() {
					switch c.peek() {
					case '"':
						req.Conversation = c.s()
					case '{':
						cf, ce, cok := c.enterObj()
						if cok && !ce {
							for ck, cmore := c.key(&cf); cmore; ck, cmore = c.key(&cf) {
								if string(ck) == "id" {
									req.Conversation = c.s()
								} else {
									c.skip()
								}
							}
						}
					default:
						c.skip()
					}
				}
			case "include":
				req.Include = c.strArr()
			case "max_tool_calls":
				req.MaxToolCalls = c.readIntPtr()
			case "prompt":
				req.PromptTemplate = c.raw()
			case "service_tier":
				req.ServiceTier = c.s()
			case "prompt_cache_key":
				req.CacheKey = c.s()
			case "top_logprobs":
				req.TopLogprobs = c.readIntPtr()
			case "user":
				req.User = c.s()
			case "stream":
				req.Stream, _ = c.readBool()
			case "input":
				parseResponsesInput(&c, req)
			default:
				c.skip()
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	if instructions != "" {
		req.System = append([]Part{{Kind: KText, Text: instructions}}, req.System...)
	}
	return req, nil
}

func parseResponsesTools(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	tf, te, tok := c.enterArr()
	if !tok || te {
		return
	}
	for c.elem(&tf) {
		if c.consumeNull() {
			continue
		}
		c.skipWS()
		evStart := c.i
		ef, ee, eok := c.enterObj()
		if !eok {
			return
		}
		var tt, name, desc string
		var params json.RawMessage
		if !ee {
			for tk, tmore := c.key(&ef); tmore; tk, tmore = c.key(&ef) {
				switch string(tk) {
				case "type":
					tt = c.s()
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
		if c.err {
			return
		}
		raw := append([]byte(nil), c.b[evStart:c.i]...)
		if tt == "function" {
			req.Tools = append(req.Tools, Tool{Type: "function", Name: name, Description: desc, Schema: params, Vendor: PResponses, Raw: raw})
		} else if tt != "" {
			req.Tools = append(req.Tools, Tool{Type: normBuiltinToolType(tt), Name: name, Vendor: PResponses, Raw: raw})
		}
	}
}

func parseResponsesInput(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	switch c.peek() {
	case '"':
		if s := c.s(); s != "" {
			req.Messages = append(req.Messages, Message{Role: "user", Parts: []Part{{Kind: KText, Text: s}}})
		}
	case '[':
		inf, ine, inok := c.enterArr()
		if !inok || ine {
			return
		}
		if len(req.Messages) == 0 && len(c.b) > 4096 {
			req.Messages = make([]Message, 0, len(c.b)/512+8)
		}
		for c.elem(&inf) {
			if c.consumeNull() {
				continue
			}
			ef, ee, eok := c.enterObj()
			if !eok || ee {
				continue
			}
			var itType, role, callID, name, args, output, encContent, cText, sumText string
			var cParts []Part
			var cIsArr bool
			for ik, imore := c.key(&ef); imore; ik, imore = c.key(&ef) {
				switch string(ik) {
				case "type":
					itType = c.s()
				case "role":
					role = c.s()
				case "call_id":
					callID = c.s()
				case "name":
					name = c.s()
				case "arguments":
					args = c.s()
				case "output":
					output = c.s()
				case "encrypted_content":
					encContent = c.s()
				case "summary":
					if !c.consumeNull() {
						sf, se, sok := c.enterArr()
						if sok && !se {
							var sb strings.Builder
							firstSum := true
							for c.elem(&sf) {
								if c.consumeNull() {
									continue
								}
								spf, spe, spok := c.enterObj()
								var sTxt string
								if spok && !spe {
									for sk, smore := c.key(&spf); smore; sk, smore = c.key(&spf) {
										if string(sk) == "text" {
											sTxt = c.s()
										} else {
											c.skip()
										}
									}
								}
								if !firstSum {
									sb.WriteByte('\n')
								}
								firstSum = false
								sb.WriteString(sTxt)
							}
							sumText = sb.String()
						}
					}
				case "content":
					cText, cParts, cIsArr = parseResponsesContentCur(c)
				default:
					c.skip()
				}
			}
			if c.err {
				return
			}
			switch itType {
			case "message":
				if role == "" {
					role = "user"
				}
				if role == "system" || role == "developer" {
					if cText != "" {
						req.System = append(req.System, Part{Kind: KText, Text: cText})
					}
					continue
				}
				var parts []Part
				if cIsArr {
					parts = cParts
				} else if cText != "" {
					parts = []Part{{Kind: KText, Text: cText}}
				}
				req.Messages = append(req.Messages, Message{Role: role, Parts: parts})
			case "function_call":
				req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KToolCall, Call: ToolCall{ID: callID, Name: name, Arguments: args}}}})
			case "function_call_output":
				req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: callID, Content: output}}}})
			case "reasoning":
				req.Messages = append(req.Messages, Message{Role: "assistant", Parts: []Part{{Kind: KThinking, Text: sumText, EncryptedContent: encContent, SignedBy: PResponses}}})
			}
		}
	default:
		c.err = true
	}
}

func appendResponsesCallOutput(j *jb, p Part) {
	j.elemObj()
	j.kvAlways("type", "function_call_output")
	j.kv("call_id", p.Result.ID)
	j.kv("output", p.Result.Content)
	j.b = append(j.b, '}')
}

func buildResponses(r *Request) ([]byte, error) { return buildResponsesWithDialect(r, r.Dialect) }

func buildResponsesWithDialect(r *Request, dialect string) ([]byte, error) {
	resolvedDialect := ResolveDialect(dialect, "", r.Model)
	var instBuf strings.Builder
	if s := chatJoinText(r.System); s != "" {
		instBuf.WriteString(s)
	}
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			if s := chatJoinText(m.Parts); s != "" {
				if instBuf.Len() > 0 {
					instBuf.WriteByte('\n')
				}
				instBuf.WriteString(s)
			}
		}
	}

	effort := resolveReasoning(r)

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.kvAlways("model", r.Model)
	j.kv("instructions", instBuf.String())
	j.kvBoolPtr("parallel_tool_calls", r.ParallelToolCalls)
	j.kv("truncation", r.Truncation)
	j.kvFloatPtr("temperature", r.Temperature)
	j.kvFloatPtr("top_p", r.TopP)
	j.kvRaw("metadata", r.Metadata)
	if effort != "" || r.ReasoningSummary != "" {
		j.openObj("reasoning")
		j.kv("effort", effort)
		j.kv("summary", r.ReasoningSummary)
		j.b = append(j.b, '}')
	}
	if fmtJSON := buildResponsesTextFormat(r); len(fmtJSON) > 0 || r.TextVerbosity != "" {
		j.openObj("text")
		j.kvRaw("format", fmtJSON)
		j.kv("verbosity", r.TextVerbosity)
		j.b = append(j.b, '}')
	}

	j.openArr("input")
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			continue
		case "tool":
			for _, p := range m.Parts {
				appendResponsesCallOutput(&j, p)
			}
		default:
			var hasImage, hasMedia, hasThink, hasCalls bool
			textParts := 0
			singleText := ""
			for _, p := range m.Parts {
				switch p.Kind {
				case KText:
					if p.Text != "" {
						textParts++
						singleText = p.Text
					}
				case KImage:
					if p.Image != nil && (p.Image.Data != "" || p.Image.URL != "") {
						hasImage = true
					}
				case KMedia:
					if p.Media != nil && (p.Media.Data != "" || p.Media.URL != "" || p.Media.FileID != "") {
						hasMedia = true
					}
				case KThinking:
					if p.Text != "" {
						hasThink = true
					}
				case KToolCall:
					hasCalls = true
				case KToolResult:
					appendResponsesCallOutput(&j, p)
				}
			}
			if hasThink {
				j.elemObj()
				j.kvAlways("type", "reasoning")
				j.openArr("summary")
				for _, p := range m.Parts {
					if p.Kind == KThinking && p.Text != "" {
						j.elemObj()
						j.kvAlways("type", "summary_text")
						j.kvAlways("text", p.Text)
						j.b = append(j.b, '}')
					}
				}
				j.b = append(j.b, "]}"...)
			}
			if hasImage || hasMedia {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.openArr("content")
				for _, p := range m.Parts {
					switch p.Kind {
					case KText:
						if p.Text != "" {
							j.elemObj()
							j.kvAlways("type", "input_text")
							j.kvAlways("text", p.Text)
							j.b = append(j.b, '}')
						}
					case KImage:
						if p.Image == nil {
							continue
						}
						if uri := p.Image.DataURI(); uri != "" {
							j.elemObj()
							j.kvAlways("type", "input_image")
							j.kvAlways("image_url", uri)
							j.kv("detail", p.Image.Detail)
							j.b = append(j.b, '}')
						}
					case KMedia:
						if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
							continue
						}
						j.elem()
						j.b = appendOpenAIMediaPart(j.b, p.Media, true)
					}
				}
				j.b = append(j.b, "]}"...)
			} else if textParts == 1 {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.kvAlways("content", singleText)
				j.b = append(j.b, '}')
			} else if textParts > 1 {
				j.elemObj()
				j.kvAlways("type", "message")
				j.kvAlways("role", m.Role)
				j.kvAlways("content", chatJoinText(m.Parts))
				j.b = append(j.b, '}')
			}
			if hasCalls {
				for _, p := range m.Parts {
					if p.Kind != KToolCall {
						continue
					}
					j.elemObj()
					j.kvAlways("type", "function_call")
					j.kv("call_id", p.Call.ID)
					j.kv("name", p.Call.Name)
					j.kv("arguments", p.Call.Arguments)
					j.b = append(j.b, '}')
				}
			}
		}
	}
	j.b = append(j.b, ']')

	if len(r.Tools) > 0 {
		toolsStart := len(j.b)
		j.openArr("tools")
		emittedTools := 0
		for _, t := range r.Tools {
			tt := t.Type
			if tt == "" || tt == "function" {
				j.elemObj()
				emittedTools++
				j.kvAlways("type", "function")
				j.kv("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("parameters", t.Schema)
				j.b = append(j.b, '}')
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PResponses && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedTools++
				j.b = append(j.b, raw...)
				continue
			}
			switch normBuiltinToolType(tt) {
			case "web_search":
				j.elemObj()
				emittedTools++
				if resolvedDialect == DialectDoubao {
					j.kvAlways("type", "web_search")
				} else {
					j.kvAlways("type", "web_search_preview")
				}
				j.b = append(j.b, '}')
			case "code_interpreter", "file_search", "shell", "apply_patch", "image_generation", "computer", "mcp":
				j.elemObj()
				emittedTools++
				emitTyp := normBuiltinToolType(tt)
				if emitTyp == "computer" {
					emitTyp = "computer_use_preview"
				}
				j.kvAlways("type", emitTyp)
				j.b = append(j.b, '}')
			}
		}
		if emittedTools == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
		}
	}
	if resolvedDialect == DialectDoubao && r.ThinkingEnabled != nil {
		j.openObj("thinking")
		if *r.ThinkingEnabled {
			j.kvAlways("type", "enabled")
		} else {
			j.kvAlways("type", "disabled")
		}
		j.b = append(j.b, '}')
	}
	if r.ToolChoice != nil {
		j.kvMarshal("tool_choice", convertToolChoice(r.ToolChoice, PResponses))
	}
	if r.MaxTokens > 0 {
		j.kvInt("max_output_tokens", r.MaxTokens)
	}
	j.kv("previous_response_id", r.PreviousResponseID)
	j.kvBoolPtr("store", r.Store)
	j.kvBoolPtr("background", r.Background)
	j.kv("conversation", r.Conversation)
	j.kvStrArr("include", r.Include)
	j.kvIntPtr("max_tool_calls", r.MaxToolCalls)
	j.kvRaw("prompt", r.PromptTemplate)
	j.kv("service_tier", r.ServiceTier)
	j.kv("prompt_cache_key", r.CacheKey)
	j.kvIntPtr("top_logprobs", r.TopLogprobs)
	j.kv("user", r.User)
	if r.Stream {
		j.kvBool("stream", true)
	}
	j.b = append(j.b, '}')
	return j.result()
}

func parseResponsesUsageRaw(val []byte) Usage {
	out := Usage{Protocol: PResponses, Counted: true}
	_ = jsonForEachField(val, func(k, v []byte) bool {
		switch string(k) {
		case "input_tokens":
			out.Prompt, _ = jsonParseInt(v)
		case "output_tokens":
			out.Completion, _ = jsonParseInt(v)
		case "input_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "cached_tokens" {
					out.CachedRead, _ = jsonParseInt(dv)
				}
				return true
			})
		case "output_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "reasoning_tokens" {
					out.Reasoning, _ = jsonParseInt(dv)
				}
				return true
			})
		}
		return true
	})
	return out
}

type responsesStreamDecoder struct {
	ds      []Delta
	toolAt  map[int]ToolCall
	rawMode bool
}

func newResponsesStreamDecoder() streamDecoder {
	return &responsesStreamDecoder{toolAt: map[int]ToolCall{}}
}

func (d *responsesStreamDecoder) setRawMode(v bool) { d.rawMode = v }

func (d *responsesStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	var deltaStr string
	var deltaRaw []byte
	var outIdx int
	var evTypeRaw, itemVal, respVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "type":
			evTypeRaw, _ = jsonRawString(v)
		case "output_index":
			outIdx, _ = jsonParseInt(v)
		case "delta":
			if d.rawMode {
				deltaRaw, _ = jsonScanStringLiteral(v)
			} else {
				deltaStr, _ = jsonDecodeString(v)
			}
		case "item":
			itemVal = jsonNullTrim(v)
		case "response":
			respVal = jsonNullTrim(v)
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	switch string(evTypeRaw) {
	case "response.output_item.added":
		if len(itemVal) > 0 {
			var itTypeRaw []byte
			var callID, name string
			_ = jsonForEachField(itemVal, func(ik, iv []byte) bool {
				switch string(ik) {
				case "type":
					itTypeRaw, _ = jsonRawString(iv)
				case "call_id":
					callID, _ = jsonDecodeString(iv)
				case "name":
					name, _ = jsonDecodeString(iv)
				}
				return true
			})
			if string(itTypeRaw) == "function_call" {
				d.toolAt[outIdx] = ToolCall{ID: callID, Name: name}
				d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: outIdx, ToolID: callID, ToolName: name})
			}
		}
	case "response.output_text.delta", "response.refusal.delta":
		d.ds = append(d.ds, Delta{Kind: KText, Text: deltaStr, rawJSON: deltaRaw})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		d.ds = append(d.ds, Delta{Kind: KThinking, Text: deltaStr, rawJSON: deltaRaw})
	case "response.output_text.annotation.added":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: "annotation", ServerRaw: append([]byte(nil), data...)})
	case "response.web_search_call.completed", "response.code_interpreter_call.completed",
		"response.mcp_call.completed", "response.image_generation_call.completed":
		d.ds = append(d.ds, Delta{Kind: KServerBlock, SignedBy: PResponses, ServerType: string(evTypeRaw), ServerRaw: append([]byte(nil), data...)})
	case "response.function_call_arguments.delta":
		tc := d.toolAt[outIdx]
		d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: outIdx, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: deltaStr, rawJSON: deltaRaw})
	case "response.completed", "response.incomplete":
		finish := "stop"
		if string(evTypeRaw) == "response.incomplete" {
			finish = "length"
		}
		delta := Delta{Finish: finish}
		if uv := jsonGetRaw(respVal, "usage"); len(uv) > 0 {
			u := parseResponsesUsageRaw(uv)
			delta.Usage = &u
		}
		d.ds = append(d.ds, delta, Delta{Done: true})
	case "response.failed":
		msg := ""
		if ev := jsonGetRaw(respVal, "error"); len(ev) > 0 {
			msg = jsonGetStr(ev, "message")
		}
		d.ds = append(d.ds, Delta{Kind: KServerBlock, Text: msg, Finish: "error"})
	}
	return d.ds, nil
}

func (d *responsesStreamDecoder) Flush() []Delta { return nil }

type rActiveKind int

const (
	rActiveNone rActiveKind = iota
	rActiveText
	rActiveThink
)

type rOpenTool struct {
	outIdx int
	id     string
	name   string
	args   strings.Builder
}

type responsesStreamEncoder struct {
	buf            bytes.Buffer
	scratch        []byte
	seq            int
	created        bool
	nextOutIdx     int
	active         rActiveKind
	activeOutIdx   int
	itemBuf        strings.Builder
	openTools      map[int]*rOpenTool
	openToolOrder  []int
	completedItems []rItem
	pendingFinish  string
	pendingUsage   *Usage
	finished       bool
	errored        bool
}

func newResponsesStreamEncoder() streamEncoder { return &responsesStreamEncoder{} }

func (e *responsesStreamEncoder) writeEvent(name string, fields map[string]any) error {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["type"] = name
	fields["sequence_number"] = e.seq
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	e.buf.WriteString("event: ")
	e.buf.WriteString(name)
	e.buf.WriteString("\ndata: ")
	e.buf.Write(b)
	e.buf.WriteString("\n\n")
	e.seq++
	return nil
}

func (e *responsesStreamEncoder) writeDeltaSSE(evName, extraKey string, outIdx int, rawJSON []byte, delta string) {
	var numBuf [32]byte
	e.buf.WriteString("event: ")
	e.buf.WriteString(evName)
	e.buf.WriteString("\ndata: {\"type\":\"")
	e.buf.WriteString(evName)
	e.buf.WriteString("\",\"sequence_number\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(e.seq), 10))
	e.buf.WriteString(",\"output_index\":")
	e.buf.Write(strconv.AppendInt(numBuf[:0], int64(outIdx), 10))
	if extraKey != "" {
		e.buf.WriteString(",\"")
		e.buf.WriteString(extraKey)
		e.buf.WriteString("\":0")
	}
	e.buf.WriteString(",\"delta\":")
	writeDeltaJSONString(&e.buf, rawJSON, delta)
	e.buf.WriteString("}\n\n")
	e.seq++
}

func (e *responsesStreamEncoder) ensureCreated() error {
	if e.created {
		return nil
	}
	e.created = true
	return e.writeEvent("response.created", map[string]any{
		"response": map[string]any{"id": "resp_1", "object": "response", "status": "in_progress"},
	})
}

func (e *responsesStreamEncoder) closeActiveTextOrThink() error {
	switch e.active {
	case rActiveNone:
		return nil
	case rActiveText:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{Type: "message", Role: "assistant", Content: mustJSON([]rContentPart{{Type: "output_text", Text: txt}})}
		e.completedItems = append(e.completedItems, item)
		part := rContentPart{Type: "output_text", Text: txt}
		if err := e.writeEvent("response.output_text.done", map[string]any{"output_index": e.activeOutIdx, "content_index": 0, "text": txt}); err != nil {
			return err
		}
		if err := e.writeEvent("response.content_part.done", map[string]any{"output_index": e.activeOutIdx, "content_index": 0, "part": part}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", map[string]any{"output_index": e.activeOutIdx, "item": item})
	case rActiveThink:
		txt := e.itemBuf.String()
		e.itemBuf.Reset()
		e.active = rActiveNone
		item := rItem{Type: "reasoning", Summary: []rSummaryPart{{Type: "summary_text", Text: txt}}}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.reasoning_summary_text.done", map[string]any{"output_index": e.activeOutIdx, "summary_index": 0, "text": txt}); err != nil {
			return err
		}
		return e.writeEvent("response.output_item.done", map[string]any{"output_index": e.activeOutIdx, "item": item})
	}
	return nil
}

func (e *responsesStreamEncoder) closeOpenTools() error {
	if len(e.openToolOrder) == 0 {
		return nil
	}
	for _, toolIdx := range e.openToolOrder {
		ot := e.openTools[toolIdx]
		if ot == nil {
			continue
		}
		args := ot.args.String()
		if args == "" {
			args = "{}"
		}
		item := rItem{Type: "function_call", CallID: ot.id, Name: ot.name, Arguments: args}
		e.completedItems = append(e.completedItems, item)
		if err := e.writeEvent("response.function_call_arguments.done", map[string]any{"output_index": ot.outIdx, "arguments": args}); err != nil {
			return err
		}
		if err := e.writeEvent("response.output_item.done", map[string]any{"output_index": ot.outIdx, "item": item}); err != nil {
			return err
		}
	}
	clear(e.openTools)
	e.openToolOrder = e.openToolOrder[:0]
	return nil
}

func (e *responsesStreamEncoder) closeActive() error {
	if err := e.closeActiveTextOrThink(); err != nil {
		return err
	}
	return e.closeOpenTools()
}

func (e *responsesStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	switch {
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if err := e.closeActive(); err != nil {
			return nil, err
		}
		e.errored = true
		if err := e.writeEvent("response.failed", map[string]any{
			"response": map[string]any{"status": "failed", "error": map[string]string{"message": d.Text}},
		}); err != nil {
			return nil, err
		}
	case d.Done:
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
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if err := e.closeActiveTextOrThink(); err != nil {
			return nil, err
		}
		if e.openTools == nil {
			e.openTools = make(map[int]*rOpenTool)
		}
		ot := e.openTools[d.ToolIndex]
		if ot == nil {
			ot = &rOpenTool{outIdx: e.nextOutIdx, id: d.ToolID, name: d.ToolName}
			e.nextOutIdx++
			e.openTools[d.ToolIndex] = ot
			e.openToolOrder = append(e.openToolOrder, d.ToolIndex)
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": ot.outIdx,
				"item":         rItem{Type: "function_call", CallID: d.ToolID, Name: d.ToolName},
			}); err != nil {
				return nil, err
			}
		} else {
			if d.ToolID != "" {
				ot.id = d.ToolID
			}
			if d.ToolName != "" {
				ot.name = d.ToolName
			}
		}
		if d.ArgsDelta != "" || len(d.rawJSON) > 2 {
			appendRawJSONContent(&ot.args, &e.scratch, d.rawJSON, d.ArgsDelta)
			e.writeDeltaSSE("response.function_call_arguments.delta", "", ot.outIdx, d.rawJSON, d.ArgsDelta)
		}
	case d.Kind == KThinking:
		if d.Text == "" && len(d.rawJSON) <= 2 && d.SignatureDelta != "" {
			return nil, nil
		}
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if e.active != rActiveThink {
			if err := e.closeActive(); err != nil {
				return nil, err
			}
			e.active = rActiveThink
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": e.activeOutIdx,
				"item":         rItem{Type: "reasoning"},
			}); err != nil {
				return nil, err
			}
		}
		appendRawJSONContent(&e.itemBuf, &e.scratch, d.rawJSON, d.Text)
		e.writeDeltaSSE("response.reasoning_summary_text.delta", "summary_index", e.activeOutIdx, d.rawJSON, d.Text)
	default: // KText
		if err := e.ensureCreated(); err != nil {
			return nil, err
		}
		if e.active != rActiveText {
			if err := e.closeActive(); err != nil {
				return nil, err
			}
			e.active = rActiveText
			e.activeOutIdx = e.nextOutIdx
			e.nextOutIdx++
			if err := e.writeEvent("response.output_item.added", map[string]any{
				"output_index": e.activeOutIdx,
				"item":         rItem{Type: "message", Role: "assistant"},
			}); err != nil {
				return nil, err
			}
			if err := e.writeEvent("response.content_part.added", map[string]any{
				"output_index":  e.activeOutIdx,
				"content_index": 0,
				"part":          rContentPart{Type: "output_text"},
			}); err != nil {
				return nil, err
			}
		}
		appendRawJSONContent(&e.itemBuf, &e.scratch, d.rawJSON, d.Text)
		e.writeDeltaSSE("response.output_text.delta", "content_index", e.activeOutIdx, d.rawJSON, d.Text)
	}
	return e.buf.Bytes(), nil
}

func (e *responsesStreamEncoder) finishStream() error {
	if e.errored || e.finished {
		return nil
	}
	if !e.created && e.pendingFinish == "" && e.pendingUsage == nil {
		return nil
	}
	e.finished = true
	if err := e.ensureCreated(); err != nil {
		return err
	}
	if err := e.closeActive(); err != nil {
		return err
	}
	status := responsesStatusOf(e.pendingFinish)
	evName := "response.completed"
	if status == "incomplete" {
		evName = "response.incomplete"
	}
	respObj := map[string]any{"id": "resp_1", "object": "response", "status": status}
	if len(e.completedItems) > 0 {
		respObj["output"] = e.completedItems
	}
	if e.pendingUsage != nil {
		u := &rUsage{InputTokens: e.pendingUsage.Prompt, OutputTokens: e.pendingUsage.Completion}
		if e.pendingUsage.CachedRead > 0 {
			u.InputTokensDetails = &rUsageDetails{CachedTokens: e.pendingUsage.CachedRead}
		}
		if e.pendingUsage.Reasoning > 0 {
			u.OutputTokensDetails = &rOutUsageDetails{ReasoningTokens: e.pendingUsage.Reasoning}
		}
		respObj["usage"] = u
	}
	return e.writeEvent(evName, map[string]any{"response": respObj})
}

func (e *responsesStreamEncoder) Flush() ([]byte, error) {
	e.buf.Reset()
	if err := e.finishStream(); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}

func decodeResponsesWhole(body []byte) (*Resp, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	resp := &Resp{}
	var textBuf, thinkBuf strings.Builder
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "status":
				resp.Finish = normFinish(c.s())
			case "usage":
				if !c.consumeNull() {
					uf, ue, uok := c.enterObj()
					u := Usage{Protocol: PResponses, Counted: true}
					if uok && !ue {
						for uk, umore := c.key(&uf); umore; uk, umore = c.key(&uf) {
							switch string(uk) {
							case "input_tokens":
								if n, ok2 := c.readInt(); ok2 {
									u.Prompt = n
								}
							case "output_tokens":
								if n, ok2 := c.readInt(); ok2 {
									u.Completion = n
								}
							case "input_tokens_details":
								if !c.consumeNull() {
									df, de, dok := c.enterObj()
									if dok && !de {
										for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
											if string(dk) == "cached_tokens" {
												if n, ok2 := c.readInt(); ok2 {
													u.CachedRead = n
												}
											} else {
												c.skip()
											}
										}
									}
								}
							case "output_tokens_details":
								if !c.consumeNull() {
									df, de, dok := c.enterObj()
									if dok && !de {
										for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
											if string(dk) == "reasoning_tokens" {
												if n, ok2 := c.readInt(); ok2 {
													u.Reasoning = n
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
					resp.Usage = u
				}
			case "output":
				if !c.consumeNull() {
					of, oe, ook := c.enterArr()
					if ook && !oe {
						for c.elem(&of) {
							if c.consumeNull() {
								continue
							}
							c.skipWS()
							ovStart := c.i
							ef, ee, eok := c.enterObj()
							if !eok || ee {
								continue
							}
							var itType, callID, name, args string
							for ik, imore := c.key(&ef); imore; ik, imore = c.key(&ef) {
								switch string(ik) {
								case "type":
									itType = c.s()
								case "call_id":
									callID = c.s()
								case "name":
									name = c.s()
								case "arguments":
									args = c.s()
								case "content":
									if !c.consumeNull() {
										switch c.peek() {
										case '"':
											textBuf.WriteString(c.s())
										case '[':
											pf, pe, pok := c.enterArr()
											if pok && !pe {
												for c.elem(&pf) {
													if c.consumeNull() {
														continue
													}
													ptf, pte, ptok := c.enterObj()
													if !ptok || pte {
														continue
													}
													var ptype, ptext, prefusal string
													var pann []byte
													for pk, pmore := c.key(&ptf); pmore; pk, pmore = c.key(&ptf) {
														switch string(pk) {
														case "type":
															ptype = c.s()
														case "text":
															ptext = c.s()
														case "refusal":
															prefusal = c.s()
														case "annotations":
															pann = c.raw()
														default:
															c.skip()
														}
													}
													switch ptype {
													case "text", "input_text", "output_text":
														textBuf.WriteString(ptext)
													case "refusal":
														if prefusal != "" {
															resp.Refusal += prefusal
														} else {
															resp.Refusal += ptext
														}
													}
													if len(pann) > 0 && string(pann) != "[]" {
														resp.Annotations = pann
													}
												}
											}
										default:
											c.skip()
										}
									}
								case "summary":
									if !c.consumeNull() {
										sf, se, sok := c.enterArr()
										if sok && !se {
											for c.elem(&sf) {
												if c.consumeNull() {
													continue
												}
												spf, spe, spok := c.enterObj()
												if spok && !spe {
													for sk, smore := c.key(&spf); smore; sk, smore = c.key(&spf) {
														if string(sk) == "text" {
															st := c.s()
															if thinkBuf.Len() > 0 && st != "" {
																thinkBuf.WriteByte('\n')
															}
															thinkBuf.WriteString(st)
														} else {
															c.skip()
														}
													}
												}
											}
										}
									}
								default:
									c.skip()
								}
							}
							if c.err {
								break
							}
							switch itType {
							case "function_call":
								resp.Calls = append(resp.Calls, ToolCall{ID: callID, Name: name, Arguments: args})
							case "web_search_call", "code_interpreter_call", "mcp_call", "image_generation_call":
								raw := append([]byte(nil), c.b[ovStart:c.i]...)
								resp.ServerBlocks = append(resp.ServerBlocks, Part{
									Kind:       KServerBlock,
									Sealed:     true,
									SealedBy:   PResponses,
									ServerType: itType,
									ServerRaw:  raw,
								})
							}
						}
					}
				}
			default:
				c.skip()
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	resp.Text = textBuf.String()
	resp.Thinking = thinkBuf.String()
	return resp, nil
}
