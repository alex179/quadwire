package quadwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Chat Completions wire codec.

type cwToolFunc struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type cwToolCall struct {
	ID       string      `json:"id,omitempty"`
	Type     string      `json:"type,omitempty"`
	Index    *int        `json:"index,omitempty"`
	Function *cwToolFunc `json:"function,omitempty"`
}

type cwImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type cwContentPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *cwImageURL `json:"image_url,omitempty"`
}

type cwMsg struct {
	Role             string              `json:"role"`
	Content          json.RawMessage     `json:"content,omitempty"`
	Refusal          string              `json:"refusal,omitempty"`
	Annotations      json.RawMessage     `json:"annotations,omitempty"`
	Audio            *RespAudio          `json:"audio,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	Reasoning        string              `json:"reasoning,omitempty"`
	ReasoningDetails []cwReasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []cwToolCall        `json:"tool_calls,omitempty"`
	ToolCallID       string              `json:"tool_call_id,omitempty"`
}

type cwFilePart struct {
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type cwInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format,omitempty"`
}

type cwVideoURL struct {
	URL string `json:"url"`
	FPS *int   `json:"fps,omitempty"`
}

type cwReasoningDetail struct {
	Text string `json:"text,omitempty"`
}

type cwDelta struct {
	Content          *string             `json:"content,omitempty"`
	ReasoningContent *string             `json:"reasoning_content,omitempty"`
	Reasoning        *string             `json:"reasoning,omitempty"`
	ReasoningDetails []cwReasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []cwToolCall        `json:"tool_calls,omitempty"`
}

type cwUsage struct {
	PromptTokens         *int `json:"prompt_tokens,omitempty"`
	CompletionTokens     *int `json:"completion_tokens,omitempty"`
	PromptCacheHitTokens int  `json:"prompt_cache_hit_tokens,omitempty"`
	CachedTokens         int  `json:"cached_tokens,omitempty"`
	PromptTokensDetails  *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	} `json:"completion_tokens_details,omitempty"`
}

type cwChoice struct {
	Index        int             `json:"index"`
	Delta        cwDelta         `json:"delta"`
	Message      *cwMsg          `json:"message,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}

type cwChunk struct {
	ID      string     `json:"id,omitempty"`
	Object  string     `json:"object,omitempty"`
	Model   string     `json:"model,omitempty"`
	Choices []cwChoice `json:"choices"`
	Usage   *cwUsage   `json:"usage,omitempty"`
}

func parseChatContentCur(c *jsonCur) (text string, parts []Part, isArr bool) {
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
			var ptype, ptext, pimgURL, pimgDetail, pfData, pfID, pfName, paData, paFmt, pvURL string
			var pvFPS *int
			for pk, pmore := c.key(&ef); pmore; pk, pmore = c.key(&ef) {
				switch string(pk) {
				case "type":
					ptype = c.s()
				case "text":
					ptext = c.s()
				case "image_url":
					if !c.consumeNull() {
						imf, ime, imok := c.enterObj()
						if imok && !ime {
							for ik, imore := c.key(&imf); imore; ik, imore = c.key(&imf) {
								switch string(ik) {
								case "url":
									pimgURL = c.s()
								case "detail":
									pimgDetail = c.s()
								default:
									c.skip()
								}
							}
						}
					}
				case "file":
					if !c.consumeNull() {
						ff, fe, fok := c.enterObj()
						if fok && !fe {
							for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
								switch string(fk) {
								case "file_data":
									pfData = c.s()
								case "file_id":
									pfID = c.s()
								case "filename":
									pfName = c.s()
								default:
									c.skip()
								}
							}
						}
					}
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
						vf, ve, vok := c.enterObj()
						if vok && !ve {
							for vk, vmore := c.key(&vf); vmore; vk, vmore = c.key(&vf) {
								switch string(vk) {
								case "url":
									pvURL = c.s()
								case "fps":
									pvFPS = c.readIntPtr()
								default:
									c.skip()
								}
							}
						}
					}
				default:
					c.skip()
				}
			}
			switch ptype {
			case "text", "input_text", "output_text":
				if ptext != "" {
					sb.WriteString(ptext)
					parts = append(parts, Part{Kind: KText, Text: ptext})
				}
			case "image_url":
				if pimgURL != "" {
					parts = append(parts, Part{Kind: KImage, Image: parseImageURL(pimgURL, pimgDetail)})
				}
			case "file":
				if mp := parseMediaRef("document", "application/pdf", pfData, pfData, pfID, pfName, nil); mp != nil {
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
			case "video_url":
				if pvURL != "" {
					if mp := parseMediaRef("video", "video/mp4", pvURL, pvURL, "", "", pvFPS); mp != nil {
						parts = append(parts, Part{Kind: KMedia, Media: mp})
					}
				}
			}
		}
		return sb.String(), parts, true
	}
	c.err = true
	return "", nil, false
}

func parseChat(body []byte) (*Request, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	req := &Request{}
	var thinkingObjType string
	var enableThinking, reasoningSplit *bool
	var enableSearch, enableEnhancement bool
	var maxTok, maxCompTok *int
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "model":
				req.Model = c.s()
			case "reasoning_effort":
				req.Reasoning = c.s()
			case "thinking_budget":
				req.ThinkingBudget, _ = c.readInt()
			case "stream":
				req.Stream, _ = c.readBool()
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
			case "stop":
				req.Stop = c.raw()
			case "response_format":
				req.ResponseFormat = c.raw()
			case "service_tier":
				req.ServiceTier = c.s()
			case "prompt_cache_key":
				req.CacheKey = c.s()
			case "temperature":
				req.Temperature = c.readFloatPtr()
			case "top_p":
				req.TopP = c.readFloatPtr()
			case "parallel_tool_calls":
				req.ParallelToolCalls = c.readBoolPtr()
			case "seed":
				req.Seed = c.readIntPtr()
			case "presence_penalty":
				req.PresencePenalty = c.readFloatPtr()
			case "frequency_penalty":
				req.FrequencyPenalty = c.readFloatPtr()
			case "logprobs":
				req.Logprobs = c.readBoolPtr()
			case "top_logprobs":
				req.TopLogprobs = c.readIntPtr()
			case "n":
				req.N = c.readIntPtr()
			case "modalities":
				req.Modalities = c.strArr()
			case "audio":
				if !c.consumeNull() {
					af, ae, aok := c.enterObj()
					ao := &AudioOutputConfig{}
					if aok && !ae {
						for ak, amore := c.key(&af); amore; ak, amore = c.key(&af) {
							switch string(ak) {
							case "voice":
								ao.Voice = c.s()
							case "format":
								ao.Format = c.s()
							default:
								c.skip()
							}
						}
					}
					req.AudioOutput = ao
				}
			case "metadata":
				req.Metadata = c.raw()
			case "prediction":
				req.Prediction = c.raw()
			case "web_search_options":
				req.WebSearchOptions = c.raw()
			case "logit_bias":
				req.LogitBias = c.raw()
			case "store":
				req.Store = c.readBoolPtr()
			case "user":
				req.User = c.s()
			case "thinking":
				if !c.consumeNull() {
					tf, te, tok := c.enterObj()
					if tok && !te {
						for tk, tmore := c.key(&tf); tmore; tk, tmore = c.key(&tf) {
							if string(tk) == "type" {
								thinkingObjType = c.s()
							} else {
								c.skip()
							}
						}
					}
				}
			case "enable_thinking":
				enableThinking = c.readBoolPtr()
			case "reasoning_split":
				reasoningSplit = c.readBoolPtr()
			case "max_completion_tokens":
				maxCompTok = c.readIntPtr()
			case "max_tokens":
				maxTok = c.readIntPtr()
			case "enable_search":
				enableSearch, _ = c.readBool()
			case "enable_enhancement":
				enableEnhancement, _ = c.readBool()
			case "tools":
				parseChatTools(&c, req)
			case "messages":
				parseChatMessages(&c, req)
			default:
				c.skip()
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	switch thinkingObjType {
	case "enabled":
		tr := true
		req.ThinkingEnabled = &tr
	case "disabled":
		fa := false
		req.ThinkingEnabled = &fa
	default:
		if enableThinking != nil {
			req.ThinkingEnabled = enableThinking
		} else if reasoningSplit != nil {
			req.ThinkingEnabled = reasoningSplit
		}
	}
	if maxCompTok != nil {
		req.MaxTokens = *maxCompTok
	} else if maxTok != nil {
		req.MaxTokens = *maxTok
	}
	if enableSearch || enableEnhancement {
		req.Tools = append(req.Tools, Tool{Type: "web_search", Vendor: PChat})
	}
	return req, nil
}

func parseChatTools(c *jsonCur, req *Request) {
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
		c.skipWS()
		evStart := c.i
		ef, ee, eok := c.enterObj()
		if !eok {
			return
		}
		var tt, fnName, fnDesc string
		var fnParams json.RawMessage
		hasFn := false
		if !ee {
			for tk, tmore := c.key(&ef); tmore; tk, tmore = c.key(&ef) {
				switch string(tk) {
				case "type":
					tt = c.s()
				case "function":
					if !c.consumeNull() {
						hasFn = true
						ff, fe, fok := c.enterObj()
						if fok && !fe {
							for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
								switch string(fk) {
								case "name":
									fnName = c.s()
								case "description":
									fnDesc = c.s()
								case "parameters":
									fnParams = c.raw()
								default:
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
		if c.err {
			return
		}
		raw := append([]byte(nil), c.b[evStart:c.i]...)
		switch {
		case (tt == "" || tt == "function") && hasFn:
			req.Tools = append(req.Tools, Tool{Type: "function", Name: fnName, Description: fnDesc, Schema: fnParams, Vendor: PChat, Raw: raw})
		case tt == "builtin_function" && hasFn:
			req.Tools = append(req.Tools, Tool{Type: normBuiltinToolType(fnName), Name: fnName, Vendor: PChat, Raw: raw})
		case tt != "" && tt != "function":
			req.Tools = append(req.Tools, Tool{Type: normBuiltinToolType(tt), Vendor: PChat, Raw: raw})
		}
	}
}

func parseChatMessages(c *jsonCur, req *Request) {
	if c.consumeNull() {
		return
	}
	mf, me, mok := c.enterArr()
	if !mok || me {
		return
	}
	if len(req.Messages) == 0 && len(c.b) > 4096 {
		req.Messages = make([]Message, 0, len(c.b)/512+8)
	}
	for c.elem(&mf) {
		if c.consumeNull() {
			continue
		}
		ef, ee, eok := c.enterObj()
		if !eok {
			return
		}
		if ee {
			req.Messages = append(req.Messages, Message{Role: "user"})
			continue
		}
		var role, tcID, rContent, rPlain, rDetails, cText string
		var cParts []Part
		var cIsArr bool
		var toolCalls []ToolCall
		for mk, mmore := c.key(&ef); mmore; mk, mmore = c.key(&ef) {
			switch string(mk) {
			case "role":
				role = c.s()
			case "tool_call_id":
				tcID = c.s()
			case "reasoning_content":
				rContent = c.s()
			case "reasoning":
				rPlain = c.s()
			case "reasoning_details":
				if !c.consumeNull() {
					rf, re, rok := c.enterArr()
					if rok && !re {
						var sb strings.Builder
						for c.elem(&rf) {
							if c.consumeNull() {
								continue
							}
							df, de, dok := c.enterObj()
							if dok && !de {
								for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
									if string(dk) == "text" {
										sb.WriteString(c.s())
									} else {
										c.skip()
									}
								}
							}
						}
						rDetails = sb.String()
					}
				}
			case "tool_calls":
				if !c.consumeNull() {
					tf, te, tok := c.enterArr()
					if tok && !te {
						for c.elem(&tf) {
							if c.consumeNull() {
								continue
							}
							cf, ce, cok := c.enterObj()
							if !cok || ce {
								continue
							}
							var id, fnName, fnArgs string
							hasFn := false
							for tk, tmore := c.key(&cf); tmore; tk, tmore = c.key(&cf) {
								switch string(tk) {
								case "id":
									id = c.s()
								case "function":
									if !c.consumeNull() {
										hasFn = true
										ff, fe, fok := c.enterObj()
										if fok && !fe {
											for fk, fmore := c.key(&ff); fmore; fk, fmore = c.key(&ff) {
												switch string(fk) {
												case "name":
													fnName = c.s()
												case "arguments":
													fnArgs = c.s()
												default:
													c.skip()
												}
											}
										}
									}
								default:
									c.skip()
								}
							}
							if hasFn {
								toolCalls = append(toolCalls, ToolCall{ID: id, Name: fnName, Arguments: fnArgs})
							}
						}
					}
				}
			case "content":
				cText, cParts, cIsArr = parseChatContentCur(c)
			default:
				c.skip()
			}
		}
		if c.err {
			return
		}
		switch role {
		case "system", "developer":
			if cText != "" {
				req.System = append(req.System, Part{Kind: KText, Text: cText})
			}
		case "tool":
			req.Messages = append(req.Messages, Message{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: tcID, Content: cText}}}})
		case "assistant":
			msg := Message{Role: "assistant"}
			think := rContent
			if think == "" {
				think = rPlain
			}
			if think == "" {
				think = rDetails
			}
			if think != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: think})
			}
			if cIsArr {
				msg.Parts = append(msg.Parts, cParts...)
			} else if cText != "" {
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: cText})
			}
			for _, tc := range toolCalls {
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: tc})
			}
			req.Messages = append(req.Messages, msg)
		default:
			var parts []Part
			if cIsArr {
				parts = cParts
			} else if cText != "" {
				parts = []Part{{Kind: KText, Text: cText}}
			}
			req.Messages = append(req.Messages, Message{Role: "user", Parts: parts})
		}
	}
}

func appendChatToolMsg(j *jb, p Part) {
	j.elemObj()
	j.kvAlways("role", "tool")
	j.kvAlways("content", p.Result.Content)
	j.kv("tool_call_id", p.Result.ID)
	j.b = append(j.b, '}')
}

func buildChat(r *Request) ([]byte, error) { return buildChatWithDialect(r, r.Dialect) }

func buildChatWithDialect(r *Request, dialect string) ([]byte, error) {
	profile := dialectProfileOf(ResolveDialect(dialect, "", r.Model))
	reasoning := resolveReasoning(r)
	if reasoning == "" && r.ThinkingEnabled != nil && *r.ThinkingEnabled {
		reasoning = "medium"
	}

	j := newJB(estimateBuildBytes(r))
	j.b = append(j.b, '{')
	j.kvAlways("model", r.Model)
	j.openArr("messages")

	if sys := chatJoinText(r.System); sys != "" {
		j.elemObj()
		j.kvAlways("role", "system")
		j.kvAlways("content", sys)
		j.b = append(j.b, '}')
	}

	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if sys := chatJoinText(m.Parts); sys != "" {
				j.elemObj()
				j.kvAlways("role", m.Role)
				j.kvAlways("content", sys)
				j.b = append(j.b, '}')
			}
		case "tool":
			for _, p := range m.Parts {
				appendChatToolMsg(&j, p)
			}
		default:
			var hasImage, hasMedia, hasCalls, hasResults bool
			textParts, thinkParts := 0, 0
			singleText, singleThink := "", ""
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
						thinkParts++
						singleThink = p.Text
					}
				case KToolCall:
					hasCalls = true
				case KToolResult:
					hasResults = true
				}
			}

			if textParts > 0 || hasImage || hasMedia || hasCalls || thinkParts > 0 {
				j.elemObj()
				j.kvAlways("role", m.Role)
				if hasImage || hasMedia {
					j.openArr("content")
					for _, p := range m.Parts {
						switch p.Kind {
						case KText:
							if p.Text != "" {
								j.elemObj()
								j.kvAlways("type", "text")
								j.kvAlways("text", p.Text)
								j.b = append(j.b, '}')
							}
						case KImage:
							if p.Image == nil {
								continue
							}
							if uri := p.Image.DataURI(); uri != "" {
								j.elemObj()
								j.kvAlways("type", "image_url")
								j.openObj("image_url")
								j.kvAlways("url", uri)
								j.kv("detail", p.Image.Detail)
								j.b = append(j.b, "}}"...)
							}
						case KMedia:
							if p.Media == nil || (p.Media.Data == "" && p.Media.URL == "" && p.Media.FileID == "") {
								continue
							}
							j.elem()
							j.b = appendOpenAIMediaPart(j.b, p.Media, false)
						}
					}
					j.b = append(j.b, ']')
				} else if textParts == 1 {
					j.kvAlways("content", singleText)
				} else if textParts > 1 {
					j.kvAlways("content", chatJoinText(m.Parts))
				}

				if thinkParts == 1 {
					j.kvAlways("reasoning_content", singleThink)
				} else if thinkParts > 1 {
					var sb strings.Builder
					for _, p := range m.Parts {
						if p.Kind == KThinking && p.Text != "" {
							sb.WriteString(p.Text)
						}
					}
					j.kvAlways("reasoning_content", sb.String())
				}

				if hasCalls {
					j.openArr("tool_calls")
					for _, p := range m.Parts {
						if p.Kind != KToolCall {
							continue
						}
						j.elemObj()
						j.kv("id", p.Call.ID)
						j.kvAlways("type", "function")
						j.openObj("function")
						j.kv("name", p.Call.Name)
						j.kv("arguments", p.Call.Arguments)
						j.b = append(j.b, "}}"...)
					}
					j.b = append(j.b, ']')
				}
				j.b = append(j.b, '}')
			}
			if hasResults {
				for _, p := range m.Parts {
					if p.Kind == KToolResult {
						appendChatToolMsg(&j, p)
					}
				}
			}
		}
	}
	j.b = append(j.b, ']')

	hasWebSearch := false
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
				j.openObj("function")
				j.kvAlways("name", t.Name)
				j.kv("description", t.Description)
				j.kvRaw("parameters", t.Schema)
				j.b = append(j.b, "}}"...)
				continue
			}
			if normBuiltinToolType(tt) == "web_search" {
				hasWebSearch = true
				switch profile.WebSearchMode {
				case "glm_web_search":
					j.elem()
					emittedTools++
					j.b = append(j.b, `{"type":"web_search","web_search":{"enable":true}}`...)
				case "kimi_web_search":
					j.elem()
					emittedTools++
					j.b = append(j.b, `{"type":"builtin_function","function":{"name":"$web_search"}}`...)
				case "tool_web_search":
					j.elem()
					emittedTools++
					if raw := bytes.TrimSpace(t.Raw); t.Vendor == PChat && len(raw) > 0 && json.Valid(raw) {
						j.b = append(j.b, raw...)
					} else {
						j.b = append(j.b, `{"type":"web_search"}`...)
					}
				}
				continue
			}
			if raw := bytes.TrimSpace(t.Raw); t.Vendor == PChat && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				emittedTools++
				j.b = append(j.b, raw...)
			}
		}
		if emittedTools == 0 {
			j.b = j.b[:toolsStart]
		} else {
			j.b = append(j.b, ']')
		}
	}
	if r.ToolChoice != nil {
		j.kvMarshal("tool_choice", convertToolChoice(r.ToolChoice, PChat))
	}
	if r.Stream {
		j.kvBool("stream", true)
		j.openObj("stream_options")
		j.kvBool("include_usage", true)
		j.b = append(j.b, '}')
	}
	if r.MaxTokens > 0 {
		k := "max_completion_tokens"
		if profile.UseMaxTokens {
			k = "max_tokens"
		}
		j.kvInt(k, r.MaxTokens)
	}
	wantDisabled := r.ThinkingEnabled != nil && !*r.ThinkingEnabled
	wantEnabled := (r.ThinkingEnabled != nil && *r.ThinkingEnabled) || reasoning != "" || r.ThinkingBudget > 0
	switch profile.ThinkingMode {
	case "thinking_obj":
		if wantDisabled {
			j.openObj("thinking")
			j.kvAlways("type", "disabled")
			j.b = append(j.b, '}')
		} else if wantEnabled {
			j.openObj("thinking")
			j.kvAlways("type", "enabled")
			j.b = append(j.b, '}')
		}
	case "enable_thinking":
		if wantDisabled {
			j.kvBool("enable_thinking", false)
		} else if wantEnabled {
			j.kvBool("enable_thinking", true)
			if r.ThinkingBudget > 0 {
				j.kvInt("thinking_budget", r.ThinkingBudget)
			}
		}
	case "reasoning_split":
		if wantDisabled || wantEnabled {
			j.kvBool("reasoning_split", wantEnabled && !wantDisabled)
		}
	default:
		if reasoning != "" && !wantDisabled {
			j.kv("reasoning_effort", reasoning)
		}
	}
	if hasWebSearch {
		switch profile.WebSearchMode {
		case "enable_search":
			j.kvBool("enable_search", true)
		case "enable_enhancement":
			j.kvBool("enable_enhancement", true)
		}
	}
	j.kvRaw("stop", r.Stop)
	j.kvRaw("response_format", buildChatResponseFormat(r))
	j.kv("service_tier", r.ServiceTier)
	j.kv("prompt_cache_key", r.CacheKey)
	tempPtr := r.Temperature
	if tempPtr != nil && profile.ClampTempMax > 0 {
		clamped := min(max(*tempPtr, profile.ClampTempMin), profile.ClampTempMax)
		tempPtr = &clamped
	}
	j.kvFloatPtr("temperature", tempPtr)
	j.kvFloatPtr("top_p", r.TopP)
	j.kvBoolPtr("parallel_tool_calls", r.ParallelToolCalls)
	j.kvIntPtr("seed", r.Seed)
	j.kvFloatPtr("presence_penalty", r.PresencePenalty)
	j.kvFloatPtr("frequency_penalty", r.FrequencyPenalty)
	j.kvBoolPtr("logprobs", r.Logprobs)
	j.kvIntPtr("top_logprobs", r.TopLogprobs)
	j.kvIntPtr("n", r.N)
	j.kvStrArr("modalities", r.Modalities)
	if r.AudioOutput != nil && (r.AudioOutput.Voice != "" || r.AudioOutput.Format != "") {
		j.openObj("audio")
		j.kv("voice", r.AudioOutput.Voice)
		j.kv("format", r.AudioOutput.Format)
		j.b = append(j.b, '}')
	}
	j.kvRaw("metadata", r.Metadata)
	j.kvRaw("prediction", r.Prediction)
	j.kvRaw("web_search_options", r.WebSearchOptions)
	j.kvRaw("logit_bias", r.LogitBias)
	j.kvBoolPtr("store", r.Store)
	j.kv("user", r.User)
	j.b = append(j.b, '}')
	return j.result()
}

func chatJoinText(parts []Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == KText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func parseChatUsageRaw(val []byte) Usage {
	out := Usage{Protocol: PChat, Counted: true}
	var cachedDetails, cacheHit, cachedTop int
	hasDetails := false
	_ = jsonForEachField(val, func(k, v []byte) bool {
		switch string(k) {
		case "prompt_tokens":
			out.Prompt, _ = jsonParseInt(v)
		case "completion_tokens":
			out.Completion, _ = jsonParseInt(v)
		case "prompt_cache_hit_tokens":
			cacheHit, _ = jsonParseInt(v)
		case "cached_tokens":
			cachedTop, _ = jsonParseInt(v)
		case "prompt_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "cached_tokens" {
					cachedDetails, _ = jsonParseInt(dv)
					hasDetails = true
				}
				return true
			})
		case "completion_tokens_details":
			_ = jsonForEachField(v, func(dk, dv []byte) bool {
				if string(dk) == "reasoning_tokens" {
					out.Reasoning, _ = jsonParseInt(dv)
				}
				return true
			})
		}
		return true
	})
	if hasDetails {
		out.CachedRead = cachedDetails
	} else if cacheHit > 0 {
		out.CachedRead = cacheHit
	} else if cachedTop > 0 {
		out.CachedRead = cachedTop
	}
	return out
}

type chatStreamDecoder struct {
	ds      []Delta
	rawMode bool
}

func newChatStreamDecoder() streamDecoder { return &chatStreamDecoder{} }

func (d *chatStreamDecoder) setRawMode(v bool) { d.rawMode = v }

func (d *chatStreamDecoder) Feed(_ string, data []byte) ([]Delta, error) {
	if bytes.Equal(data, []byte("[DONE]")) {
		d.ds = append(d.ds[:0], Delta{Done: true})
		return d.ds, nil
	}
	var choicesVal, usageVal []byte
	ok := jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "choices":
			choicesVal = v
		case "usage":
			usageVal = jsonNullTrim(v)
		}
		return true
	})
	if !ok {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if len(usageVal) > 0 {
		u := parseChatUsageRaw(usageVal)
		d.ds = append(d.ds, Delta{Usage: &u})
	}
	if len(choicesVal) > 0 {
		_ = jsonForEachElem(choicesVal, func(chVal []byte) bool {
			var deltaVal, finishRaw []byte
			_ = jsonForEachField(chVal, func(ck, cv []byte) bool {
				switch string(ck) {
				case "delta":
					deltaVal = cv
				case "finish_reason":
					finishRaw, _ = jsonRawString(cv)
				}
				return true
			})
			if len(deltaVal) > 0 {
				var content, reasonContent, reasoning string
				var contentRaw, reasonContentRaw, reasoningRaw []byte
				var detailsVal, toolsVal []byte
				_ = jsonForEachField(deltaVal, func(dk, dv []byte) bool {
					switch string(dk) {
					case "content":
						if d.rawMode {
							if lit, ne := jsonScanStringLiteral(dv); ne {
								contentRaw = lit
							}
						} else {
							content, _ = jsonDecodeString(dv)
						}
					case "reasoning_content":
						if d.rawMode {
							if lit, ne := jsonScanStringLiteral(dv); ne {
								reasonContentRaw = lit
							}
						} else {
							reasonContent, _ = jsonDecodeString(dv)
						}
					case "reasoning":
						if d.rawMode {
							if lit, ne := jsonScanStringLiteral(dv); ne {
								reasoningRaw = lit
							}
						} else {
							reasoning, _ = jsonDecodeString(dv)
						}
					case "reasoning_details":
						detailsVal = dv
					case "tool_calls":
						toolsVal = dv
					}
					return true
				})
				if len(contentRaw) > 0 || content != "" {
					d.ds = append(d.ds, Delta{Kind: KText, Text: content, rawJSON: contentRaw})
				}
				if len(reasonContentRaw) > 0 || reasonContent != "" {
					d.ds = append(d.ds, Delta{Kind: KThinking, Text: reasonContent, rawJSON: reasonContentRaw})
				} else if len(reasoningRaw) > 0 || reasoning != "" {
					d.ds = append(d.ds, Delta{Kind: KThinking, Text: reasoning, rawJSON: reasoningRaw})
				} else if len(detailsVal) > 0 {
					_ = jsonForEachElem(detailsVal, func(rv []byte) bool {
						if raw := jsonGetRaw(rv, "text"); len(raw) > 0 {
							if d.rawMode {
								if lit, ne := jsonScanStringLiteral(raw); ne {
									d.ds = append(d.ds, Delta{Kind: KThinking, rawJSON: lit})
								}
							} else if txt, tok := jsonDecodeString(raw); tok && txt != "" {
								d.ds = append(d.ds, Delta{Kind: KThinking, Text: txt})
							}
						}
						return true
					})
				}
				if len(toolsVal) > 0 {
					_ = jsonForEachElem(toolsVal, func(tv []byte) bool {
						delta := Delta{Kind: KToolCall}
						_ = jsonForEachField(tv, func(tk, tvv []byte) bool {
							switch string(tk) {
							case "index":
								delta.ToolIndex, _ = jsonParseInt(tvv)
							case "id":
								delta.ToolID, _ = jsonDecodeString(tvv)
							case "function":
								_ = jsonForEachField(tvv, func(fk, fv []byte) bool {
									switch string(fk) {
									case "name":
										delta.ToolName, _ = jsonDecodeString(fv)
									case "arguments":
										if d.rawMode {
											delta.rawJSON, _ = jsonScanStringLiteral(fv)
										} else {
											delta.ArgsDelta, _ = jsonDecodeString(fv)
										}
									}
									return true
								})
							}
							return true
						})
						d.ds = append(d.ds, delta)
						return true
					})
				}
			}
			if len(finishRaw) > 0 {
				d.ds = append(d.ds, Delta{Finish: normFinishBytes(finishRaw)})
			}
			return true
		})
	}
	return d.ds, nil
}

func (d *chatStreamDecoder) Flush() []Delta { return nil }

type chatStreamEncoder struct {
	buf        bytes.Buffer
	emittedAny bool
	sentDone   bool
}

func newChatStreamEncoder() streamEncoder { return &chatStreamEncoder{} }

func (e *chatStreamEncoder) Encode(d Delta) ([]byte, error) {
	e.buf.Reset()
	var numBuf [32]byte

	switch {
	case d.Done:
		if !e.sentDone {
			e.sentDone = true
			e.buf.WriteString("data: [DONE]\n\n")
		}
	case d.Kind == KServerBlock && (d.Finish == "error" || d.Finish == "failed"):
		e.emittedAny = true
		e.buf.WriteString(`data: {"error":{"message":`)
		writeJSONString(&e.buf, d.Text)
		e.buf.WriteString(`,"type":"server_error"}}` + "\n\n")
	case d.Usage != nil:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Prompt), 10))
		e.buf.WriteString(`,"completion_tokens":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Completion), 10))
		if d.Usage.CachedRead > 0 {
			e.buf.WriteString(`,"prompt_tokens_details":{"cached_tokens":`)
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.CachedRead), 10))
			e.buf.WriteByte('}')
		}
		if d.Usage.Reasoning > 0 {
			e.buf.WriteString(`,"completion_tokens_details":{"reasoning_tokens":`)
			e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.Usage.Reasoning), 10))
			e.buf.WriteByte('}')
		}
		e.buf.WriteString("}}\n\n")
	case d.Finish != "":
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":`)
		writeJSONString(&e.buf, chatFinishOf(d.Finish))
		e.buf.WriteString("}]}\n\n")
	case d.Kind == KToolCall:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":`)
		e.buf.Write(strconv.AppendInt(numBuf[:0], int64(d.ToolIndex), 10))
		if d.ToolID != "" {
			e.buf.WriteString(`,"id":`)
			writeJSONString(&e.buf, d.ToolID)
		}
		e.buf.WriteString(`,"type":"function","function":{`)
		wroteFn := false
		if d.ToolName != "" {
			e.buf.WriteString(`"name":`)
			writeJSONString(&e.buf, d.ToolName)
			wroteFn = true
		}
		if d.ArgsDelta != "" || len(d.rawJSON) > 2 {
			if wroteFn {
				e.buf.WriteByte(',')
			}
			e.buf.WriteString(`"arguments":`)
			writeDeltaJSONString(&e.buf, d.rawJSON, d.ArgsDelta)
		}
		e.buf.WriteString("}}]}}]}\n\n")
	case d.Kind == KThinking:
		if d.Text == "" && len(d.rawJSON) <= 2 && d.SignatureDelta != "" {
			return nil, nil
		}
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":`)
		writeDeltaJSONString(&e.buf, d.rawJSON, d.Text)
		e.buf.WriteString("}}]}\n\n")
	default:
		e.emittedAny = true
		e.buf.WriteString(`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":`)
		writeDeltaJSONString(&e.buf, d.rawJSON, d.Text)
		e.buf.WriteString("}}]}\n\n")
	}
	return e.buf.Bytes(), nil
}

func (e *chatStreamEncoder) Flush() ([]byte, error) {
	if e.emittedAny && !e.sentDone {
		e.sentDone = true
		return []byte("data: [DONE]\n\n"), nil
	}
	return nil, nil
}
