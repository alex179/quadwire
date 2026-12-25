package quadwire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"
)

// The dispatch table: one signature per stage, four protocols behind it.

var (
	errProto       = errors.New("quadwire: unknown protocol")
	errInvalidJSON = errors.New("quadwire: invalid JSON request")
)

var sseReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 32*1024)
	},
}

// Parse reads a wire request in any of the four protocols into the IR.
func Parse(proto string, body []byte) (*Request, error) {
	switch proto {
	case PChat:
		return parseChat(body)
	case PAnthropic:
		return parseAnthropic(body)
	case PGemini:
		return parseGemini(body)
	case PResponses:
		return parseResponses(body)
	case PBedrock:
		return parseBedrock(body)
	}
	return nil, errProto
}

// Build writes an IR request onto a wire protocol.
func Build(proto string, r *Request) ([]byte, error) {
	return BuildWithDialect(proto, r.Dialect, r)
}

// BuildWithDialect writes an IR request onto a wire protocol using an explicit
// vendor dialect (or r.Dialect if dialect is empty).
func BuildWithDialect(proto, dialect string, r *Request) ([]byte, error) {
	if dialect == "" {
		dialect = r.Dialect
	}
	switch proto {
	case PChat:
		return buildChatWithDialect(r, dialect)
	case PAnthropic:
		return buildAnthropic(r)
	case PGemini:
		return buildGemini(r)
	case PResponses:
		return buildResponsesWithDialect(r, dialect)
	case PBedrock:
		return buildBedrock(r)
	}
	return nil, errProto
}

type streamDecoder interface {
	Feed(event string, data []byte) ([]Delta, error)
	Flush() []Delta
}

type rawModeDecoder interface {
	setRawMode(bool)
}

type streamEncoder interface {
	Encode(d Delta) ([]byte, error)
	Flush() ([]byte, error)
}

func writeDeltaJSONString(buf *bytes.Buffer, rawJSON []byte, s string) {
	if len(rawJSON) >= 2 {
		buf.Write(rawJSON)
		return
	}
	writeJSONString(buf, s)
}

func appendDeltaJSONString(dst, rawJSON []byte, s string) []byte {
	if len(rawJSON) >= 2 {
		return append(dst, rawJSON...)
	}
	return appendJSONString(dst, s)
}

func appendRawJSONContent(sb *strings.Builder, scratch *[]byte, rawJSON []byte, fallback string) {
	if len(rawJSON) < 2 {
		sb.WriteString(fallback)
		return
	}
	inner := rawJSON[1 : len(rawJSON)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		sb.Write(inner)
		return
	}
	dec, ok := jsonDecodeStringInto((*scratch)[:0], rawJSON)
	*scratch = dec[:0]
	if ok {
		sb.Write(dec)
		return
	}
	sb.WriteString(fallback)
}

func newStreamDecoder(proto string) (streamDecoder, error) {
	switch proto {
	case PChat:
		return newChatStreamDecoder(), nil
	case PAnthropic:
		return newAnthropicStreamDecoder(), nil
	case PGemini:
		return newGeminiStreamDecoder(), nil
	case PResponses:
		return newResponsesStreamDecoder(), nil
	case PBedrock:
		return newBedrockStreamDecoder(), nil
	}
	return nil, errProto
}

func newStreamEncoder(proto string) (streamEncoder, error) {
	switch proto {
	case PChat:
		return newChatStreamEncoder(), nil
	case PAnthropic:
		return newAnthropicStreamEncoder(), nil
	case PGemini:
		return newGeminiStreamEncoder(), nil
	case PResponses:
		return newResponsesStreamEncoder(), nil
	case PBedrock:
		return newBedrockStreamEncoder(), nil
	}
	return nil, errProto
}

type streamFrameReader struct {
	proto   string
	src     io.Reader
	sc      *sseScanner
	scratch []byte
}

func newStreamFrameReader(proto string, src io.Reader) streamFrameReader {
	if proto == PBedrock {
		return streamFrameReader{proto: proto, src: src}
	}
	return streamFrameReader{proto: proto, sc: newSSEScanner(src)}
}

func (r *streamFrameReader) close() {
	if r.sc != nil {
		r.sc.Close()
	}
}

func (r *streamFrameReader) next() (ev string, payload []byte, ok bool, err error) {
	if r.proto == PBedrock {
		ev, payload, r.scratch, err = readEventStreamFrameInto(r.src, r.scratch)
		if errors.Is(err, io.EOF) {
			return "", nil, false, nil
		}
		return ev, payload, err == nil, err
	}
	return r.sc.Next()
}

// DecodeStream turns a wire stream body into IR deltas.
func DecodeStream(proto string, data []byte) ([]Delta, error) {
	dec, err := newStreamDecoder(proto)
	if err != nil {
		return nil, err
	}
	fr := newStreamFrameReader(proto, bytes.NewReader(data))
	defer fr.close()
	var ds []Delta
	for {
		ev, payload, ok, serr := fr.next()
		if serr != nil {
			return ds, serr
		}
		if !ok {
			break
		}
		chunk, ferr := dec.Feed(ev, payload)
		if ferr != nil {
			return ds, ferr
		}
		ds = append(ds, chunk...)
	}
	return append(ds, dec.Flush()...), nil
}

// EncodeStream turns IR deltas into a wire stream body.
func EncodeStream(proto string, ds []Delta) ([]byte, error) {
	enc, err := newStreamEncoder(proto)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	for _, d := range ds {
		b, eerr := enc.Encode(d)
		if eerr != nil {
			return nil, eerr
		}
		out.Write(b)
	}
	tail, ferr := enc.Flush()
	if ferr != nil {
		return nil, ferr
	}
	out.Write(tail)
	return out.Bytes(), nil
}

// TranslateStream incrementally decodes SSE events from src in srcProto,
// encodes each IR delta into dstProto, and flushes each frame to dst.
func TranslateStream(srcProto, dstProto string, src io.Reader, dst io.Writer) (*Usage, error) {
	dec, err := newStreamDecoder(srcProto)
	if err != nil {
		return nil, err
	}
	if rm, ok := dec.(rawModeDecoder); ok {
		rm.setRawMode(true)
	}
	enc, err := newStreamEncoder(dstProto)
	if err != nil {
		return nil, err
	}
	fl, _ := dst.(http.Flusher)
	var usage *Usage
	emit := func(d Delta) error {
		if d.Usage != nil {
			mergeUsage(&usage, d.Usage)
		}
		b, eerr := enc.Encode(d)
		if eerr != nil {
			return eerr
		}
		if len(b) > 0 {
			if _, werr := dst.Write(b); werr != nil {
				return werr
			}
			if fl != nil {
				fl.Flush()
			}
		}
		return nil
	}
	fr := newStreamFrameReader(srcProto, src)
	defer fr.close()
	for {
		ev, payload, ok, serr := fr.next()
		if serr != nil {
			return usage, serr
		}
		if !ok {
			break
		}
		ds, derr := dec.Feed(ev, payload)
		if derr != nil {
			return usage, derr
		}
		for _, d := range ds {
			if err := emit(d); err != nil {
				return usage, err
			}
		}
	}
	for _, d := range dec.Flush() {
		if err := emit(d); err != nil {
			return usage, err
		}
	}
	tail, ferr := enc.Flush()
	if ferr != nil {
		return usage, ferr
	}
	if len(tail) > 0 {
		if _, werr := dst.Write(tail); werr != nil {
			return usage, werr
		}
		if fl != nil {
			fl.Flush()
		}
	}
	return usage, nil
}

// DecodeWhole reads a whole wire reply into a Resp.
func DecodeWhole(proto string, body []byte) (*Resp, error) {
	switch proto {
	case PChat:
		return decodeChatWhole(body)
	case PAnthropic:
		return decodeAnthropicWhole(body)
	case PGemini:
		return decodeGeminiWhole(body)
	case PResponses:
		return decodeResponsesWhole(body)
	case PBedrock:
		return decodeBedrockWhole(body)
	}
	return nil, errProto
}

func readChatMsgContentText(c *jsonCur) string {
	if c.consumeNull() {
		return ""
	}
	switch c.peek() {
	case '"':
		return c.s()
	case '[':
		pf, pe, pok := c.enterArr()
		if !pok || pe {
			return ""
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
			var ptype, ptext string
			for pk, pmore := c.key(&ef); pmore; pk, pmore = c.key(&ef) {
				switch string(pk) {
				case "type":
					ptype = c.s()
				case "text":
					ptext = c.s()
				default:
					c.skip()
				}
			}
			switch ptype {
			case "text", "input_text", "output_text":
				sb.WriteString(ptext)
			}
		}
		return sb.String()
	}
	c.skip()
	return ""
}

func parseChatUsageCur(c *jsonCur) Usage {
	out := Usage{Protocol: PChat, Counted: true}
	if c.consumeNull() {
		return Usage{}
	}
	uf, ue, uok := c.enterObj()
	if !uok || ue {
		return out
	}
	var cacheHit, cachedTok, promptDetailsCached int
	var hasPromptDetails bool
	for k, more := c.key(&uf); more; k, more = c.key(&uf) {
		switch string(k) {
		case "prompt_tokens":
			if n, ok := c.readInt(); ok {
				out.Prompt = n
			}
		case "completion_tokens":
			if n, ok := c.readInt(); ok {
				out.Completion = n
			}
		case "prompt_cache_hit_tokens":
			if n, ok := c.readInt(); ok {
				cacheHit = n
			}
		case "cached_tokens":
			if n, ok := c.readInt(); ok {
				cachedTok = n
			}
		case "prompt_tokens_details":
			if !c.consumeNull() {
				hasPromptDetails = true
				df, de, dok := c.enterObj()
				if dok && !de {
					for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
						if string(dk) == "cached_tokens" {
							if n, ok := c.readInt(); ok {
								promptDetailsCached = n
							}
						} else {
							c.skip()
						}
					}
				}
			}
		case "completion_tokens_details":
			if !c.consumeNull() {
				df, de, dok := c.enterObj()
				if dok && !de {
					for dk, dmore := c.key(&df); dmore; dk, dmore = c.key(&df) {
						if string(dk) == "reasoning_tokens" {
							if n, ok := c.readInt(); ok {
								out.Reasoning = n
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
	if hasPromptDetails {
		out.CachedRead = promptDetailsCached
	} else if cacheHit > 0 {
		out.CachedRead = cacheHit
	} else if cachedTok > 0 {
		out.CachedRead = cachedTok
	}
	return out
}

func decodeChatWhole(body []byte) (*Resp, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	resp := &Resp{}
	type chatWholeChoice struct {
		index        int
		finishReason string
		logprobs     json.RawMessage
		hasMsg       bool
		text         string
		refusal      string
		annotations  json.RawMessage
		audio        *RespAudio
		rContent     string
		rPlain       string
		rDetails     string
		calls        []ToolCall
	}
	var choices []chatWholeChoice
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "usage":
				if !c.consumeNull() {
					resp.Usage = parseChatUsageCur(&c)
				}
			case "choices":
				if !c.consumeNull() {
					cf, ce, cok := c.enterArr()
					if cok && !ce {
						for c.elem(&cf) {
							if c.consumeNull() {
								choices = append(choices, chatWholeChoice{})
								continue
							}
							ef, ee, eok := c.enterObj()
							if !eok {
								break
							}
							var ch chatWholeChoice
							if !ee {
								for ck, cmore := c.key(&ef); cmore; ck, cmore = c.key(&ef) {
									switch string(ck) {
									case "index":
										ch.index, _ = c.readInt()
									case "finish_reason":
										ch.finishReason = c.s()
									case "logprobs":
										ch.logprobs = c.raw()
									case "message":
										if !c.consumeNull() {
											ch.hasMsg = true
											mf, me, mok := c.enterObj()
											if mok && !me {
												for mk, mmore := c.key(&mf); mmore; mk, mmore = c.key(&mf) {
													switch string(mk) {
													case "content":
														ch.text = readChatMsgContentText(&c)
													case "refusal":
														ch.refusal = c.s()
													case "annotations":
														ch.annotations = c.raw()
													case "audio":
														if !c.consumeNull() {
															if av := c.valSlice(); len(av) > 0 {
																var ra RespAudio
																if json.Unmarshal(av, &ra) == nil {
																	ch.audio = &ra
																}
															}
														}
													case "reasoning_content":
														ch.rContent = c.s()
													case "reasoning":
														ch.rPlain = c.s()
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
																ch.rDetails = sb.String()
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
																	tcf, tce, tcok := c.enterObj()
																	if !tcok || tce {
																		continue
																	}
																	var id, fnName, fnArgs string
																	hasFn := false
																	for tk, tmore := c.key(&tcf); tmore; tk, tmore = c.key(&tcf) {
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
																		ch.calls = append(ch.calls, ToolCall{ID: id, Name: fnName, Arguments: fnArgs})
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
									default:
										c.skip()
									}
								}
							}
							choices = append(choices, ch)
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
	if len(choices) == 0 {
		return resp, nil
	}
	ch := choices[0]
	resp.Finish, resp.Logprobs = normFinish(ch.finishReason), ch.logprobs
	if ch.hasMsg {
		resp.Text = ch.text
		resp.Refusal, resp.Annotations, resp.Audio = ch.refusal, ch.annotations, ch.audio
		resp.Thinking = ch.rContent
		if resp.Thinking == "" {
			resp.Thinking = ch.rPlain
		}
		if resp.Thinking == "" {
			resp.Thinking = ch.rDetails
		}
		resp.Calls = ch.calls
	}
	if len(choices) > 1 {
		resp.Choices = make([]RespChoice, 0, len(choices))
		for _, choice := range choices {
			rc := RespChoice{Index: choice.index, Finish: normFinish(choice.finishReason)}
			if choice.hasMsg {
				rc.Text, rc.Refusal, rc.Thinking, rc.Calls = choice.text, choice.refusal, choice.rContent, choice.calls
			}
			resp.Choices = append(resp.Choices, rc)
		}
	}
	return resp, nil
}

func decodeAnthropicWhole(body []byte) (*Resp, error) {
	c := jsonCur{b: body}
	f, empty, ok := c.enterObj()
	if !ok {
		return nil, errInvalidJSON
	}
	resp := &Resp{}
	var textBuf, thinkBuf strings.Builder
	usage := Usage{Protocol: PAnthropic, Counted: true}
	if !empty {
		for k, more := c.key(&f); more; k, more = c.key(&f) {
			switch string(k) {
			case "stop_reason":
				resp.Finish = normFinish(c.s())
			case "usage":
				if !c.consumeNull() {
					uf, ue, uok := c.enterObj()
					if uok && !ue {
						for uk, umore := c.key(&uf); umore; uk, umore = c.key(&uf) {
							switch string(uk) {
							case "input_tokens":
								if n, ok2 := c.readInt(); ok2 {
									usage.Prompt = n
								}
							case "output_tokens":
								if n, ok2 := c.readInt(); ok2 {
									usage.Completion = n
								}
							case "cache_read_input_tokens":
								if n, ok2 := c.readInt(); ok2 {
									usage.CachedRead = n
								}
							case "cache_creation_input_tokens":
								if n, ok2 := c.readInt(); ok2 {
									usage.CachedWrite = n
								}
							default:
								c.skip()
							}
						}
					}
				}
			case "content":
				if !c.consumeNull() {
					cf, ce, cok := c.enterArr()
					if cok && !ce {
						for c.elem(&cf) {
							if c.consumeNull() {
								continue
							}
							c.skipWS()
							bvStart := c.i
							bf, be, bok := c.enterObj()
							if !bok || be {
								continue
							}
							var btype, btext, bthinking, bid, bname string
							var binput, bcit []byte
							for bk, bmore := c.key(&bf); bmore; bk, bmore = c.key(&bf) {
								switch string(bk) {
								case "type":
									btype = c.s()
								case "text":
									btext = c.s()
								case "thinking":
									bthinking = c.s()
								case "id":
									bid = c.s()
								case "name":
									bname = c.s()
								case "input":
									if !c.consumeNull() {
										binput = c.valSlice()
									}
								case "citations":
									bcit = c.raw()
								default:
									c.skip()
								}
							}
							if c.err {
								break
							}
							switch btype {
							case "text":
								textBuf.WriteString(btext)
								if len(bcit) > 0 {
									resp.ServerBlocks = append(resp.ServerBlocks, Part{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, ServerType: "citations", ServerRaw: bcit})
								}
							case "thinking":
								thinkBuf.WriteString(bthinking)
							case "tool_use":
								resp.Calls = append(resp.Calls, ToolCall{ID: bid, Name: bname, Arguments: string(binput)})
							case "server_tool_use", "web_search_tool_result":
								raw := append([]byte(nil), c.b[bvStart:c.i]...)
								resp.ServerBlocks = append(resp.ServerBlocks, Part{Kind: KServerBlock, Sealed: true, SealedBy: PAnthropic, ServerType: btype, ServerRaw: raw, Text: btext})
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
	resp.Usage = usage
	resp.Text, resp.Thinking = textBuf.String(), thinkBuf.String()
	return resp, nil
}

func decodeGeminiWhole(body []byte) (*Resp, error) {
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
			case "usageMetadata":
				if !c.consumeNull() {
					uf, ue, uok := c.enterObj()
					u := Usage{Protocol: PGemini, Counted: true}
					if uok && !ue {
						for uk, umore := c.key(&uf); umore; uk, umore = c.key(&uf) {
							switch string(uk) {
							case "promptTokenCount":
								if n, ok2 := c.readInt(); ok2 {
									u.Prompt = n
								}
							case "candidatesTokenCount":
								if n, ok2 := c.readInt(); ok2 {
									u.Completion = n
								}
							case "thoughtsTokenCount":
								if n, ok2 := c.readInt(); ok2 {
									u.Reasoning = n
								}
							case "cachedContentTokenCount":
								if n, ok2 := c.readInt(); ok2 {
									u.CachedRead = n
								}
							default:
								c.skip()
							}
						}
					}
					resp.Usage = u
				}
			case "candidates":
				if !c.consumeNull() {
					cf, ce, cok := c.enterArr()
					if cok && !ce {
						for c.elem(&cf) {
							if c.consumeNull() {
								continue
							}
							ef, ee, eok := c.enterObj()
							if !eok || ee {
								continue
							}
							for ck, cmore := c.key(&ef); cmore; ck, cmore = c.key(&ef) {
								switch string(ck) {
								case "finishReason":
									if fr := c.s(); fr != "" {
										resp.Finish = normFinish(fr)
									}
								case "groundingMetadata":
									if gm := c.raw(); len(gm) > 0 {
										resp.ServerBlocks = append(resp.ServerBlocks, Part{Kind: KServerBlock, Sealed: true, SealedBy: PGemini, ServerType: "grounding", ServerRaw: gm})
									}
								case "content":
									if !c.consumeNull() {
										mf, me, mok := c.enterObj()
										if mok && !me {
											for mk, mmore := c.key(&mf); mmore; mk, mmore = c.key(&mf) {
												if string(mk) == "parts" {
													if c.consumeNull() {
														continue
													}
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
															var pText, fcID, fcName string
															var pThought, hasFC bool
															var fcArgs, execCode, codeRes []byte
															for pk, pmore := c.key(&ptf); pmore; pk, pmore = c.key(&ptf) {
																switch string(pk) {
																case "text":
																	pText = c.s()
																case "thought":
																	pThought, _ = c.readBool()
																case "functionCall":
																	if !c.consumeNull() {
																		hasFC = true
																		fcf, fce, fcok := c.enterObj()
																		if fcok && !fce {
																			for fk, fmore := c.key(&fcf); fmore; fk, fmore = c.key(&fcf) {
																				switch string(fk) {
																				case "id":
																					fcID = c.s()
																				case "name":
																					fcName = c.s()
																				case "args":
																					if !c.consumeNull() {
																						fcArgs = c.valSlice()
																					}
																				default:
																					c.skip()
																				}
																			}
																		}
																	}
																case "executableCode":
																	execCode = c.raw()
																case "codeExecutionResult":
																	codeRes = c.raw()
																default:
																	c.skip()
																}
															}
															if c.err {
																break
															}
															switch {
															case hasFC:
																args := "{}"
																if len(fcArgs) > 0 {
																	args = string(fcArgs)
																}
																resp.Calls = append(resp.Calls, ToolCall{ID: fcID, Name: fcName, Arguments: args})
															case pThought:
																thinkBuf.WriteString(pText)
															case pText != "":
																textBuf.WriteString(pText)
															}
															if len(execCode) > 0 {
																resp.ServerBlocks = append(resp.ServerBlocks, Part{Kind: KServerBlock, Sealed: true, SealedBy: PGemini, ServerType: "executable_code", ServerRaw: execCode})
															}
															if len(codeRes) > 0 {
																resp.ServerBlocks = append(resp.ServerBlocks, Part{Kind: KServerBlock, Sealed: true, SealedBy: PGemini, ServerType: "code_execution_result", ServerRaw: codeRes})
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
				}
			default:
				c.skip()
			}
		}
	}
	if !c.eof() {
		return nil, errInvalidJSON
	}
	resp.Text, resp.Thinking = textBuf.String(), thinkBuf.String()
	return resp, nil
}

// EncodeWhole writes a Resp onto a wire protocol.
func EncodeWhole(proto string, resp *Resp) ([]byte, error) {
	switch proto {
	case PChat:
		j := newJB(256 + len(resp.Text) + len(resp.Thinking) + len(resp.Calls)*128)
		j.b = append(j.b, `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"delta":{},"message":{"role":"assistant"`...)
		j.kv("reasoning_content", resp.Thinking)
		j.kv("content", resp.Text)
		if len(resp.Calls) > 0 {
			j.openArr("tool_calls")
			for _, tc := range resp.Calls {
				j.elemObj()
				j.kv("id", tc.ID)
				j.kvAlways("type", "function")
				j.openObj("function")
				j.kvAlways("name", tc.Name)
				j.kv("arguments", tc.Arguments)
				j.b = append(j.b, '}', '}')
			}
			j.b = append(j.b, ']')
		}
		j.b = append(j.b, '}')
		j.kv("finish_reason", chatFinishOf(resp.Finish))
		j.b = append(j.b, '}', ']')
		if resp.Usage.Counted {
			j.openObj("usage")
			j.kvInt("prompt_tokens", resp.Usage.Prompt)
			j.kvInt("completion_tokens", resp.Usage.Completion)
			if resp.Usage.CachedRead > 0 {
				j.openObj("prompt_tokens_details")
				j.kvInt("cached_tokens", resp.Usage.CachedRead)
				j.b = append(j.b, '}')
			}
			if resp.Usage.Reasoning > 0 {
				j.openObj("completion_tokens_details")
				j.kvInt("reasoning_tokens", resp.Usage.Reasoning)
				j.b = append(j.b, '}')
			}
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}')
		return j.b, nil
	case PAnthropic:
		j := newJB(256 + len(resp.Text) + len(resp.Thinking) + len(resp.Calls)*128)
		j.b = append(j.b, `{"id":"msg_1","type":"message","role":"assistant","content":[`...)
		if resp.Thinking != "" {
			j.elemObj()
			j.kvAlways("type", "thinking")
			j.kv("thinking", resp.Thinking)
			j.b = append(j.b, '}')
		}
		if resp.Text != "" {
			j.elemObj()
			j.kvAlways("type", "text")
			j.kv("text", resp.Text)
			j.b = append(j.b, '}')
		}
		for _, sb := range resp.ServerBlocks {
			if raw := bytes.TrimSpace(sb.ServerRaw); sb.SealedBy == PAnthropic && len(raw) > 0 && json.Valid(raw) {
				j.elem()
				j.b = append(j.b, raw...)
			} else if sb.Text != "" {
				j.elemObj()
				j.kvAlways("type", "text")
				j.kv("text", sb.Text)
				j.b = append(j.b, '}')
			}
		}
		for _, tc := range resp.Calls {
			j.elemObj()
			j.kvAlways("type", "tool_use")
			j.kv("id", tc.ID)
			j.kv("name", tc.Name)
			j.kvValidObj("input", tc.Arguments)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, ']')
		j.kv("stop_reason", stopReasonOf(resp.Finish))
		j.openObj("usage")
		if resp.Usage.Prompt != 0 {
			j.kvInt("input_tokens", resp.Usage.Prompt)
		}
		if resp.Usage.Completion != 0 {
			j.kvInt("output_tokens", resp.Usage.Completion)
		}
		if resp.Usage.CachedRead != 0 {
			j.kvInt("cache_read_input_tokens", resp.Usage.CachedRead)
		}
		if resp.Usage.CachedWrite != 0 {
			j.kvInt("cache_creation_input_tokens", resp.Usage.CachedWrite)
		}
		j.b = append(j.b, '}', '}')
		return j.b, nil
	case PGemini:
		j := newJB(256 + len(resp.Text) + len(resp.Thinking) + len(resp.Calls)*128)
		j.b = append(j.b, `{"candidates":[{"content":{"role":"model","parts":[`...)
		if resp.Thinking != "" {
			j.elemObj()
			j.kv("text", resp.Thinking)
			j.kvBool("thought", true)
			j.b = append(j.b, '}')
		}
		if resp.Text != "" {
			j.elemObj()
			j.kv("text", resp.Text)
			j.b = append(j.b, '}')
		}
		for _, tc := range resp.Calls {
			j.elemObj()
			j.openObj("functionCall")
			j.kv("id", tc.ID)
			j.kvAlways("name", tc.Name)
			j.kvValidObj("args", tc.Arguments)
			j.b = append(j.b, '}', '}')
		}
		var grounding json.RawMessage
		for _, sb := range resp.ServerBlocks {
			if sb.SealedBy == PGemini && len(sb.ServerRaw) > 0 {
				switch sb.ServerType {
				case "executable_code":
					if t := bytes.TrimSpace(sb.ServerRaw); json.Valid(t) {
						j.elemObj()
						j.key("executableCode")
						j.b = append(j.b, t...)
						j.b = append(j.b, '}')
					}
				case "code_execution_result":
					if t := bytes.TrimSpace(sb.ServerRaw); json.Valid(t) {
						j.elemObj()
						j.key("codeExecutionResult")
						j.b = append(j.b, t...)
						j.b = append(j.b, '}')
					}
				case "grounding":
					grounding = sb.ServerRaw
				}
			}
		}
		j.b = append(j.b, ']', '}')
		j.kv("finishReason", geminiFinishOf(resp.Finish))
		j.kvRaw("groundingMetadata", grounding)
		j.b = append(j.b, '}', ']')
		if resp.Usage.Counted {
			j.openObj("usageMetadata")
			if resp.Usage.Prompt != 0 {
				j.kvInt("promptTokenCount", resp.Usage.Prompt)
			}
			if resp.Usage.Completion != 0 {
				j.kvInt("candidatesTokenCount", resp.Usage.Completion)
			}
			if resp.Usage.Reasoning != 0 {
				j.kvInt("thoughtsTokenCount", resp.Usage.Reasoning)
			}
			if resp.Usage.CachedRead != 0 {
				j.kvInt("cachedContentTokenCount", resp.Usage.CachedRead)
			}
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}')
		return j.b, nil
	case PResponses:
		j := newJB(256 + len(resp.Text) + len(resp.Thinking) + len(resp.Calls)*128)
		j.b = append(j.b, `{"id":"resp_1","object":"response","output":[`...)
		if resp.Thinking != "" {
			j.elemObj()
			j.kvAlways("type", "reasoning")
			j.openArr("summary")
			j.elemObj()
			j.kvAlways("type", "summary_text")
			j.kv("text", resp.Thinking)
			j.b = append(j.b, '}', ']', '}')
		}
		if resp.Text != "" {
			j.elemObj()
			j.kvAlways("type", "message")
			j.kvAlways("role", "assistant")
			j.openArr("content")
			j.elemObj()
			j.kvAlways("type", "output_text")
			j.kv("text", resp.Text)
			j.b = append(j.b, '}', ']', '}')
		}
		for _, tc := range resp.Calls {
			j.elemObj()
			j.kvAlways("type", "function_call")
			j.kv("call_id", tc.ID)
			j.kv("name", tc.Name)
			j.kv("arguments", tc.Arguments)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, ']')
		j.kv("status", responsesStatusOf(resp.Finish))
		j.openObj("usage")
		if resp.Usage.Prompt != 0 {
			j.kvInt("input_tokens", resp.Usage.Prompt)
		}
		if resp.Usage.Completion != 0 {
			j.kvInt("output_tokens", resp.Usage.Completion)
		}
		if resp.Usage.CachedRead > 0 {
			j.openObj("input_tokens_details")
			j.kvInt("cached_tokens", resp.Usage.CachedRead)
			j.b = append(j.b, '}')
		}
		if resp.Usage.Reasoning > 0 {
			j.openObj("output_tokens_details")
			j.kvInt("reasoning_tokens", resp.Usage.Reasoning)
			j.b = append(j.b, '}')
		}
		j.b = append(j.b, '}', '}')
		return j.b, nil
	case PBedrock:
		return encodeBedrockWhole(resp)
	}
	return nil, errProto
}

// ---------------------------------------------------------------------------
// SSE Scanner & Zero-Buffer Usage Sniffer
// ---------------------------------------------------------------------------

type sseScanner struct {
	br        *bufio.Reader
	eventName string
	dataBuf   bytes.Buffer
	longLine  bytes.Buffer
	done      bool
}

func newSSEScanner(r io.Reader) *sseScanner {
	br := sseReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	return &sseScanner{br: br}
}

func (s *sseScanner) Close() {
	if s.br != nil {
		s.br.Reset(nil)
		sseReaderPool.Put(s.br)
		s.br = nil
	}
}

func (s *sseScanner) readLine() ([]byte, error) {
	frag, err := s.br.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return frag, err
	}
	s.longLine.Reset()
	s.longLine.Write(frag)
	for err == bufio.ErrBufferFull {
		frag, err = s.br.ReadSlice('\n')
		s.longLine.Write(frag)
	}
	return s.longLine.Bytes(), err
}

func (s *sseScanner) Next() (event string, data []byte, ok bool, err error) {
	if s.done || s.br == nil {
		return "", nil, false, nil
	}
	for {
		line, rerr := s.readLine()
		for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			if s.dataBuf.Len() > 0 {
				ev := s.eventName
				s.eventName = ""
				payload := s.dataBuf.Bytes()
				s.dataBuf.Reset()
				if rerr != nil {
					s.done = true
				}
				return ev, payload, true, nil
			}
			s.eventName = ""
		} else if line[0] != ':' {
			if len(line) >= 5 && string(line[:5]) == "data:" {
				val := line[5:]
				if len(val) > 0 && val[0] == ' ' {
					val = val[1:]
				}
				if s.dataBuf.Len() > 0 {
					s.dataBuf.WriteByte('\n')
				}
				s.dataBuf.Write(val)
			} else if len(line) >= 6 && string(line[:6]) == "event:" {
				val := line[6:]
				if len(val) > 0 && val[0] == ' ' {
					val = val[1:]
				}
				if bytes.Equal(val, kwError) {
					s.eventName = "error"
				} else {
					s.eventName = ""
				}
			}
		}
		if rerr != nil {
			s.done = true
			if s.dataBuf.Len() > 0 {
				ev := s.eventName
				s.eventName = ""
				payload := s.dataBuf.Bytes()
				s.dataBuf.Reset()
				if rerr == io.EOF {
					rerr = nil
				}
				return ev, payload, true, rerr
			}
			if rerr == io.EOF {
				return "", nil, false, nil
			}
			return "", nil, false, rerr
		}
	}
}

const maxSniffLineBytes = 4 << 20

var (
	kwUsage         = []byte(`"usage"`)
	kwUsageMetadata = []byte(`"usageMetadata"`)
	kwError         = []byte("error")
)

// usageSniffer inspects copied wire bytes line by line without buffering the
// entire stream in memory and unmarshals only frames carrying usage fields.
type usageSniffer struct {
	proto        string
	lineBuf      []byte
	lineOverflow bool
	singleLine   []byte
	dataBuf      bytes.Buffer
	nonSSEBuf    bytes.Buffer
	sawSSE       bool
	usage        *Usage
}

func newUsageSniffer(proto string) *usageSniffer {
	return &usageSniffer{proto: proto}
}

func (s *usageSniffer) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		nl := bytes.IndexByte(p, '\n')
		if nl < 0 {
			if !s.lineOverflow {
				if len(s.lineBuf)+len(p) > maxSniffLineBytes {
					s.lineBuf = s.lineBuf[:0]
					s.lineOverflow = true
				} else {
					s.lineBuf = append(s.lineBuf, p...)
				}
			}
			break
		}
		seg := p[:nl]
		p = p[nl+1:]
		if s.lineOverflow {
			s.lineOverflow = false
			continue
		}
		if len(s.lineBuf) > 0 {
			if len(s.lineBuf)+len(seg) <= maxSniffLineBytes {
				s.lineBuf = append(s.lineBuf, seg...)
				s.processLine(s.lineBuf)
			}
			s.lineBuf = s.lineBuf[:0]
		} else {
			s.processLine(seg)
		}
	}
	// If singleLine points into caller's p and the blank line hasn't arrived yet,
	// materialize it before Write returns.
	if s.singleLine != nil {
		if len(s.singleLine) <= maxSniffLineBytes {
			s.dataBuf.Write(s.singleLine)
		}
		s.singleLine = nil
	}
	return total, nil
}

func (s *usageSniffer) processLine(line []byte) {
	line = bytes.TrimRight(line, "\r")
	if len(line) == 0 {
		if s.singleLine != nil {
			s.processPayload(s.singleLine)
			s.singleLine = nil
		} else if s.dataBuf.Len() > 0 {
			s.processPayload(s.dataBuf.Bytes())
			s.dataBuf.Reset()
		}
		return
	}
	if line[0] == ':' {
		return
	}
	if bytes.HasPrefix(line, []byte("event:")) {
		s.sawSSE = true
		return
	}
	if bytes.HasPrefix(line, []byte("data:")) {
		s.sawSSE = true
		v := line[5:]
		if len(v) > 0 && v[0] == ' ' {
			v = v[1:]
		}
		if s.dataBuf.Len() == 0 && s.singleLine == nil {
			s.singleLine = v
			return
		}
		if s.singleLine != nil {
			if len(s.singleLine) <= maxSniffLineBytes {
				s.dataBuf.Write(s.singleLine)
			}
			s.singleLine = nil
		}
		if s.dataBuf.Len()+1+len(v) <= maxSniffLineBytes {
			s.dataBuf.WriteByte('\n')
			s.dataBuf.Write(v)
		}
		return
	}
	if !s.sawSSE && s.nonSSEBuf.Len()+len(line) <= maxSniffLineBytes {
		s.nonSSEBuf.Write(line)
	}
}

func (s *usageSniffer) processPayload(payload []byte) {
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	switch s.proto {
	case PChat:
		if !bytes.Contains(payload, kwUsage) {
			return
		}
		if v := jsonGetRaw(payload, "usage"); len(v) > 0 {
			u := parseChatUsageRaw(v)
			mergeUsage(&s.usage, &u)
		}
	case PAnthropic:
		if !bytes.Contains(payload, kwUsage) {
			return
		}
		var evTypeRaw, msgVal, usageVal []byte
		if !jsonForEachField(payload, func(k, v []byte) bool {
			switch string(k) {
			case "type":
				evTypeRaw, _ = jsonRawString(v)
			case "message":
				msgVal = v
			case "usage":
				usageVal = jsonNullTrim(v)
			}
			return true
		}) {
			return
		}
		if string(evTypeRaw) == "message_start" {
			if uv := jsonGetRaw(msgVal, "usage"); len(uv) > 0 {
				u := parseAnthropicUsageRaw(uv)
				mergeUsage(&s.usage, &u)
			}
		}
		if len(usageVal) > 0 {
			u := parseAnthropicUsageRaw(usageVal)
			mergeUsage(&s.usage, &u)
		}
	case PGemini:
		if !bytes.Contains(payload, kwUsageMetadata) {
			return
		}
		if v := jsonGetRaw(payload, "usageMetadata"); len(v) > 0 {
			u := parseGeminiUsageRaw(v)
			mergeUsage(&s.usage, &u)
		}
	case PResponses:
		if !bytes.Contains(payload, kwUsage) {
			return
		}
		if rv := jsonGetRaw(jsonGetRaw(payload, "response"), "usage"); len(rv) > 0 {
			u := parseResponsesUsageRaw(rv)
			mergeUsage(&s.usage, &u)
		}
	}
}

func (s *usageSniffer) Finish() *Usage {
	if len(s.lineBuf) > 0 && !s.lineOverflow {
		s.processLine(s.lineBuf)
		s.lineBuf = nil
	}
	if s.singleLine != nil {
		s.processPayload(s.singleLine)
		s.singleLine = nil
	}
	if s.dataBuf.Len() > 0 {
		s.processPayload(s.dataBuf.Bytes())
		s.dataBuf.Reset()
	}
	if s.usage == nil && !s.sawSSE && s.nonSSEBuf.Len() > 0 {
		if resp, err := DecodeWhole(s.proto, s.nonSSEBuf.Bytes()); err == nil && resp.Usage.Counted {
			u := resp.Usage
			s.usage = &u
		}
	}
	return s.usage
}

// Sniff extracts usage from raw wire stream bytes without parsing the full request.
func Sniff(proto string, b []byte) *Usage {
	switch proto {
	case PChat, PAnthropic, PGemini, PResponses, PBedrock:
	default:
		return nil
	}
	sn := newUsageSniffer(proto)
	_, _ = sn.Write(b)
	return sn.Finish()
}

// peekModel reads the top-level "model" string field without full JSON unmarshaling.
// It checks a 4 KiB head window, then a 4 KiB tail window (in case large messages
// precede top-level fields), before falling back to a full depth-tracked scan.
func peekModel(body []byte) string {
	n := len(body)
	i := 0
	for i < n && isJSONSpace(body[i]) {
		i++
	}
	if i >= n || body[i] != '{' {
		return ""
	}
	const fastWindow = 4096
	headEnd := min(n, i+fastWindow)
	if m, done := peekModelForward(body, i, headEnd); done {
		return m
	}
	if n-i > fastWindow {
		if m, ok := peekModelTail(body, i, max(i, n-fastWindow)); ok {
			return m
		}
	}
	m, _ := peekModelForward(body, i, n)
	return m
}

func peekModelForward(body []byte, start, limit int) (string, bool) {
	depth := 0
	i := start
	for i < limit {
		switch body[i] {
		case '{', '[':
			depth++
			i++
		case '}', ']':
			depth--
			i++
			if depth <= 0 {
				return "", true
			}
		case '"':
			if depth == 1 && i+8 < len(body) && string(body[i:i+7]) == `"model"` {
				j := i + 7
				for j < len(body) && isJSONSpace(body[j]) {
					j++
				}
				if j < len(body) && body[j] == ':' {
					j++
					for j < len(body) && isJSONSpace(body[j]) {
						j++
					}
					if j < len(body) && body[j] == '"' {
						startVal := j + 1
						k := startVal
						hasEsc := false
						for k < len(body) && body[k] != '"' {
							if body[k] == '\\' {
								hasEsc = true
								k += 2
								continue
							}
							k++
						}
						if k < len(body) && !hasEsc {
							return string(body[startVal:k]), true
						}
						if hasEsc && k < len(body) {
							var s string
							if json.Unmarshal(body[j:k+1], &s) == nil {
								return s, true
							}
						}
					}
				}
			}
			i++
			for i < limit && body[i] != '"' {
				if body[i] == '\\' {
					i += 2
					continue
				}
				i++
			}
			if i >= limit {
				return "", false
			}
			i++
		default:
			i++
		}
	}
	return "", false
}

func isUnescapedQuote(b []byte, idx int) bool {
	if idx < 0 || b[idx] != '"' {
		return false
	}
	bs := 0
	for p := idx - 1; p >= 0 && b[p] == '\\'; p-- {
		bs++
	}
	return bs%2 == 0
}

func peekModelTail(body []byte, rootStart, windowStart int) (string, bool) {
	end := len(body) - 1
	for end > rootStart && isJSONSpace(body[end]) {
		end--
	}
	if end <= rootStart || body[end] != '}' {
		return "", false
	}
	depth := 1
	pos := end - 1
	for pos > windowStart {
		c := body[pos]
		switch c {
		case '}', ']':
			depth++
			pos--
		case '{', '[':
			depth--
			if depth <= 0 {
				return "", pos == rootStart
			}
			pos--
		case '"':
			if !isUnescapedQuote(body, pos) {
				pos--
				continue
			}
			valEnd := pos
			q := pos - 1
			for q >= windowStart && !isUnescapedQuote(body, q) {
				q--
			}
			if q < windowStart {
				return "", false
			}
			valStart := q
			if depth == 1 {
				k := valStart - 1
				for k > windowStart && isJSONSpace(body[k]) {
					k--
				}
				if k > windowStart && body[k] == ':' {
					k--
					for k > windowStart && isJSONSpace(body[k]) {
						k--
					}
					if k-6 >= windowStart && string(body[k-6:k+1]) == `"model"` && isUnescapedQuote(body, k-6) {
						p := k - 7
						for p >= rootStart && isJSONSpace(body[p]) {
							p--
						}
						if p >= rootStart && (body[p] == ',' || body[p] == '{') {
							if bytes.IndexByte(body[valStart+1:valEnd], '\\') < 0 {
								return string(body[valStart+1 : valEnd]), true
							}
							var s string
							if json.Unmarshal(body[valStart:valEnd+1], &s) == nil {
								return s, true
							}
						}
					}
				}
			}
			pos = valStart - 1
		default:
			pos--
		}
	}
	return "", false
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// ---------------------------------------------------------------------------
// Shared JSON & Protocol Normalization Helpers
// ---------------------------------------------------------------------------

type schemaSpec struct {
	Kind   string // "json_object" | "json_schema"
	Name   string
	Schema json.RawMessage
	Strict *bool
}

func extractSchemaSpec(r *Request) *schemaSpec {
	for _, raw := range []json.RawMessage{r.ResponseFormat, r.OutputFormat} {
		if len(raw) == 0 {
			continue
		}
		var obj struct {
			Type       string          `json:"type"`
			Name       string          `json:"name"`
			Schema     json.RawMessage `json:"schema"`
			Strict     *bool           `json:"strict"`
			JSONSchema *struct {
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
				Strict *bool           `json:"strict"`
			} `json:"json_schema"`
		}
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		switch obj.Type {
		case "json_object":
			return &schemaSpec{Kind: "json_object"}
		case "json_schema":
			if obj.JSONSchema != nil {
				return &schemaSpec{Kind: "json_schema", Name: obj.JSONSchema.Name, Schema: obj.JSONSchema.Schema, Strict: obj.JSONSchema.Strict}
			}
			return &schemaSpec{Kind: "json_schema", Name: obj.Name, Schema: obj.Schema, Strict: obj.Strict}
		}
	}
	if r.ResponseMimeType == "application/json" || len(r.ResponseSchema) > 0 {
		if len(r.ResponseSchema) > 0 {
			return &schemaSpec{Kind: "json_schema", Name: "response", Schema: r.ResponseSchema}
		}
		return &schemaSpec{Kind: "json_object"}
	}
	return nil
}

func buildSchemaEnvelope(r *Request, proto string) json.RawMessage {
	switch proto {
	case PChat:
		if len(r.ResponseFormat) > 0 {
			return r.ResponseFormat
		}
	case PAnthropic:
		if len(r.OutputFormat) > 0 {
			return r.OutputFormat
		}
	case PResponses:
		if len(r.OutputFormat) > 0 {
			var of struct {
				Type   string          `json:"type"`
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
			}
			if json.Unmarshal(r.OutputFormat, &of) == nil && of.Type == "json_schema" && of.Name == "" && len(of.Schema) > 0 {
				return mustJSON(map[string]any{"type": "json_schema", "name": "response", "schema": of.Schema})
			}
			return r.OutputFormat
		}
	}
	spec := extractSchemaSpec(r)
	if spec == nil {
		return nil
	}
	if spec.Kind == "json_object" {
		return json.RawMessage(`{"type":"json_object"}`)
	}
	name := spec.Name
	if name == "" {
		name = "response"
	}
	schema := spec.Schema
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	switch proto {
	case PChat:
		inner := map[string]any{"name": name, "schema": schema}
		if spec.Strict != nil {
			inner["strict"] = spec.Strict
		}
		return mustJSON(map[string]any{"type": "json_schema", "json_schema": inner})
	case PAnthropic:
		return mustJSON(map[string]any{"type": "json_schema", "schema": schema})
	default:
		out := map[string]any{"type": "json_schema", "name": name, "schema": schema}
		if spec.Strict != nil {
			out["strict"] = spec.Strict
		}
		return mustJSON(out)
	}
}

func buildChatResponseFormat(r *Request) json.RawMessage { return buildSchemaEnvelope(r, PChat) }
func buildAnthropicOutputFormat(r *Request) json.RawMessage {
	return buildSchemaEnvelope(r, PAnthropic)
}
func buildResponsesTextFormat(r *Request) json.RawMessage { return buildSchemaEnvelope(r, PResponses) }

func buildGeminiResponseSchema(r *Request) (string, json.RawMessage) {
	if r.ResponseMimeType != "" || len(r.ResponseSchema) > 0 {
		return r.ResponseMimeType, r.ResponseSchema
	}
	spec := extractSchemaSpec(r)
	if spec == nil {
		return "", nil
	}
	if spec.Kind == "json_object" {
		return "application/json", nil
	}
	return "application/json", spec.Schema
}

func effortToBudget(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low", "minimal":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh", "max":
		return 32768
	}
	return 0
}

func budgetToEffort(budget int) string {
	switch {
	case budget <= 0:
		return ""
	case budget <= 2048:
		return "low"
	case budget <= 10000:
		return "medium"
	default:
		return "high"
	}
}

func normThinkingLevel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low", "minimal":
		return "low"
	case "medium":
		return "medium"
	case "high", "xhigh", "max":
		return "high"
	}
	return ""
}

func stopSequencesArray(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return mustJSON([]string{s})
	}
	return raw
}

func geminiToolConfigOf(tc any) *gToolConfig {
	intent, name := toolChoiceIntent(tc)
	mode := map[string]string{"auto": "AUTO", "none": "NONE", "any": "ANY", "tool": "ANY"}[intent]
	if mode == "" {
		return nil
	}
	cfg := &gFuncCallingCfg{Mode: mode}
	if intent == "tool" && name != "" {
		cfg.AllowedFunctionNames = []string{name}
	}
	return &gToolConfig{FunctionCallingConfig: cfg}
}

func toolChoiceFromGemini(cfg *gToolConfig) any {
	if cfg == nil || cfg.FunctionCallingConfig == nil {
		return nil
	}
	fc := cfg.FunctionCallingConfig
	switch strings.ToUpper(fc.Mode) {
	case "AUTO":
		return "auto"
	case "NONE":
		return "none"
	case "ANY":
		if len(fc.AllowedFunctionNames) == 1 {
			return map[string]any{"type": "function", "function": map[string]any{"name": fc.AllowedFunctionNames[0]}}
		}
		return "required"
	}
	return nil
}

func toolChoiceIntent(tc any) (string, string) {
	switch v := tc.(type) {
	case string:
		if v == "auto" || v == "none" {
			return v, ""
		}
		if v == "required" {
			return "any", ""
		}
	case map[string]any:
		t, _ := v["type"].(string)
		switch t {
		case "auto", "none":
			return t, ""
		case "any", "required":
			return "any", ""
		case "tool":
			name, _ := v["name"].(string)
			return "tool", name
		case "function":
			if name, _ := v["name"].(string); name != "" {
				return "tool", name
			}
			if fn, ok := v["function"].(map[string]any); ok {
				name, _ := fn["name"].(string)
				return "tool", name
			}
		}
	}
	return "", ""
}

func mergeUsage(dst **Usage, src *Usage) {
	if src == nil {
		return
	}
	if *dst == nil {
		cp := *src
		*dst = &cp
		return
	}
	d := *dst
	if src.Prompt > 0 {
		d.Prompt = src.Prompt
	}
	if src.Completion > 0 {
		d.Completion = src.Completion
	}
	if src.CachedRead > 0 {
		d.CachedRead = src.CachedRead
	}
	if src.CachedWrite > 0 {
		d.CachedWrite = src.CachedWrite
	}
	if src.Reasoning > 0 {
		d.Reasoning = src.Reasoning
	}
	if src.Protocol != "" {
		d.Protocol = src.Protocol
	}
	if src.Served != "" {
		d.Served = src.Served
	}
	if src.Counted {
		d.Counted = true
	}
}

func marshalJSONString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

const hexDigits = "0123456789abcdef"

func appendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '"', '\\':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, '\\', 'u', '2', '0', '2', hexDigits[r&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	dst = append(dst, '"')
	return dst
}

func writeJSONString(buf *bytes.Buffer, s string) {
	var stack [256]byte
	if len(s)*2+2 <= len(stack) {
		buf.Write(appendJSONString(stack[:0], s))
		return
	}
	tmp := make([]byte, 0, len(s)+16)
	buf.Write(appendJSONString(tmp, s))
}

func validJSONObject(s string) json.RawMessage { return json.RawMessage(appendValidObjBytes(nil, s)) }

func parseDataURI(u string) (mime, data string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	comma := strings.IndexByte(u, ',')
	if comma <= 5 {
		return "", "", false
	}
	meta := u[5:comma]
	if !strings.HasSuffix(meta, ";base64") {
		return "", "", false
	}
	return strings.TrimSuffix(meta, ";base64"), u[comma+1:], true
}

func inferMediaTypeFromMime(mime string) string {
	low := strings.ToLower(mime)
	switch {
	case strings.HasPrefix(low, "audio/"):
		return "audio"
	case strings.HasPrefix(low, "video/"):
		return "video"
	default:
		return "document"
	}
}

func appendMediaDataURI(m *MediaPart, defaultMime string) string {
	if m == nil {
		return ""
	}
	if m.Data != "" {
		mime := m.MimeType
		if mime == "" {
			mime = defaultMime
		}
		return "data:" + mime + ";base64," + m.Data
	}
	return m.URL
}

func firstNonSpace(b []byte) byte {
	for _, c := range b {
		if !isJSONSpace(c) {
			return c
		}
	}
	return 0
}

func resolveReasoning(r *Request) string {
	if r.Reasoning != "" {
		return r.Reasoning
	}
	if r.ThinkingLevel != "" {
		return normThinkingLevel(r.ThinkingLevel)
	}
	if r.ThinkingBudget > 0 {
		return budgetToEffort(r.ThinkingBudget)
	}
	return ""
}

func estimateBuildBytes(r *Request) int {
	total := len(r.Model) + len(r.User) + len(r.CacheKey) + len(r.ServiceTier) +
		len(r.Stop) + len(r.ResponseFormat) + len(r.OutputFormat) +
		len(r.ResponseSchema) + len(r.Metadata) + len(r.SafetySettings)
	for _, t := range r.Tools {
		total += len(t.Name) + len(t.Description) + len(t.Schema) + len(t.Raw) + len(t.CacheControl) + 64
	}
	for _, p := range r.System {
		total += len(p.Text) + len(p.CacheControl) + 48
	}
	for _, m := range r.Messages {
		total += 48
		for _, p := range m.Parts {
			total += len(p.Text) + len(p.Signature) + len(p.Call.ID) + len(p.Call.Name) + len(p.Call.Arguments) +
				len(p.Result.ID) + len(p.Result.Name) + len(p.Result.Content) + len(p.CacheControl) + len(p.ServerRaw) + 64
			if p.Image != nil {
				total += len(p.Image.URL) + len(p.Image.Data) + len(p.Image.MimeType) + 64
			}
			if p.Media != nil {
				total += len(p.Media.Data) + len(p.Media.URL) + len(p.Media.FileID) + len(p.Media.Filename) + len(p.Media.MimeType) + 96
			}
		}
	}
	return total + total>>3 + total>>4 + 256
}

func normBuiltinToolType(raw string) string {
	switch raw {
	case "web_search", "web_search_preview", "$web_search", "googleSearch", "google_search":
		return "web_search"
	case "code_interpreter", "codeExecution", "code_execution":
		return "code_interpreter"
	case "urlContext", "url_context":
		return "url_context"
	case "googleMaps", "google_maps":
		return "google_maps"
	case "file_search", "mcp", "shell", "apply_patch", "image_generation", "web_fetch":
		return raw
	}
	switch {
	case strings.HasPrefix(raw, "web_search_"):
		return "web_search"
	case strings.HasPrefix(raw, "web_fetch"):
		return "web_fetch"
	case strings.HasPrefix(raw, "bash"):
		return "bash"
	case strings.HasPrefix(raw, "text_editor") || strings.HasPrefix(raw, "str_replace"):
		return "text_editor"
	case strings.HasPrefix(raw, "computer"):
		return "computer"
	}
	return raw
}

func appendValidObjBytes(b []byte, s string) []byte {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && json.Valid([]byte(trimmed)) {
		return append(b, trimmed...)
	}
	return append(b, "{}"...)
}

// unwrapSingleResultJSON extracts the string value of a single-key
// {"result":"..."} JSON object without allocating a map.
func unwrapSingleResultJSON(data []byte) (string, bool) {
	i, end := jsonSkipWS(data, 0), len(data)
	for end > i && isJSONSpace(data[end-1]) {
		end--
	}
	if end-i < 12 || data[i] != '{' || data[end-1] != '}' {
		return "", false
	}
	i = jsonSkipWS(data, i+1)
	if i+8 > end-1 || string(data[i:i+8]) != `"result"` {
		return "", false
	}
	i = jsonSkipWS(data, i+8)
	if i >= end-1 || data[i] != ':' {
		return "", false
	}
	i = jsonSkipWS(data, i+1)
	raw, hasEsc, next, ok := jsonScanString(data[:end-1], i)
	if !ok || jsonSkipWS(data[:end-1], next) != end-1 {
		return "", false
	}
	if !hasEsc {
		return string(raw), true
	}
	return jsonDecodeString(data[i:next])
}

func normFinishBytes(raw []byte) string {
	switch string(raw) {
	case "":
		return ""
	case "stop", "end_turn", "STOP", "completed":
		return "stop"
	case "length", "max_tokens", "MAX_TOKENS", "incomplete":
		return "length"
	case "tool_calls", "tool_use":
		return "tool_calls"
	case "content_filter", "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "refusal":
		return "content_filter"
	case "error", "failed":
		return "error"
	}
	return string(raw)
}

func normFinish(raw string) string { return normFinishBytes([]byte(raw)) }

func chatFinishOf(f string) string {
	switch normFinish(f) {
	case "length", "tool_calls", "content_filter":
		return normFinish(f)
	}
	return "stop"
}

func stopReasonOf(finish string) string {
	switch finish {
	case "tool_use", "tool_calls":
		return "tool_use"
	case "length", "max_tokens", "MAX_TOKENS", "incomplete":
		return "max_tokens"
	case "content_filter", "SAFETY", "refusal":
		return "refusal"
	case "stop_sequence":
		return "stop_sequence"
	case "stop_reason":
		return ""
	}
	return "end_turn"
}

func geminiFinishOf(f string) string {
	switch f {
	case "length", "max_tokens", "MAX_TOKENS", "incomplete":
		return "MAX_TOKENS"
	case "content_filter", "SAFETY", "refusal":
		return "SAFETY"
	case "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return f
	}
	return "STOP"
}

func responsesStatusOf(f string) string {
	switch normFinish(f) {
	case "length":
		return "incomplete"
	case "error":
		return "failed"
	}
	return "completed"
}

func convertToolChoice(tc any, targetProto string) any {
	if tc == nil {
		return nil
	}
	intent, toolName := toolChoiceIntent(tc)
	if intent == "" {
		return tc
	}
	if targetProto == PAnthropic {
		if intent == "tool" {
			if toolName != "" {
				return map[string]any{"type": "tool", "name": toolName}
			}
			return tc
		}
		return map[string]any{"type": intent}
	}
	switch intent {
	case "auto", "none":
		return intent
	case "any":
		return "required"
	case "tool":
		if toolName == "" {
			return tc
		}
		if targetProto == PResponses {
			return map[string]any{"type": "function", "name": toolName}
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": toolName}}
	}
	return tc
}
