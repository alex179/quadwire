package quadwire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// The dispatch table: one signature per stage, four protocols behind it.

var errProto = errors.New("quadwire: unknown protocol")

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

type streamEncoder interface {
	Encode(d Delta) ([]byte, error)
	Flush() ([]byte, error)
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

// DecodeStream turns a wire stream body into IR deltas.
func DecodeStream(proto string, data []byte) ([]Delta, error) {
	dec, err := newStreamDecoder(proto)
	if err != nil {
		return nil, err
	}
	if proto == PBedrock {
		br := bytes.NewReader(data)
		var ds []Delta
		var scratch []byte
		for {
			ev, payload, nextScratch, ferr := readEventStreamFrameInto(br, scratch)
			scratch = nextScratch
			if ferr != nil {
				if errors.Is(ferr, io.EOF) {
					break
				}
				return ds, ferr
			}
			chunk, cerr := dec.Feed(ev, payload)
			if cerr != nil {
				return ds, cerr
			}
			ds = append(ds, chunk...)
		}
		ds = append(ds, dec.Flush()...)
		return ds, nil
	}
	sc := newSSEScanner(bytes.NewReader(data))
	defer sc.Close()
	var ds []Delta
	for {
		ev, payload, ok, serr := sc.Next()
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
	ds = append(ds, dec.Flush()...)
	return ds, nil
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
		if len(b) > 0 {
			out.Write(b)
		}
	}
	tail, ferr := enc.Flush()
	if ferr != nil {
		return nil, ferr
	}
	if len(tail) > 0 {
		out.Write(tail)
	}
	return out.Bytes(), nil
}

// TranslateStream incrementally decodes SSE events from src in srcProto,
// encodes each IR delta into dstProto, and flushes each frame to dst.
func TranslateStream(srcProto, dstProto string, src io.Reader, dst io.Writer) (*Usage, error) {
	dec, err := newStreamDecoder(srcProto)
	if err != nil {
		return nil, err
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
	if srcProto == PBedrock {
		var scratch []byte
		for {
			ev, payload, nextScratch, ferr := readEventStreamFrameInto(src, scratch)
			scratch = nextScratch
			if ferr != nil {
				if errors.Is(ferr, io.EOF) {
					break
				}
				return usage, ferr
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
	} else {
		sc := newSSEScanner(src)
		defer sc.Close()
		for {
			ev, payload, ok, serr := sc.Next()
			if serr != nil {
				return usage, serr
			}
			if !ok {
				break
			}
			ds, ferr := dec.Feed(ev, payload)
			if ferr != nil {
				return usage, ferr
			}
			for _, d := range ds {
				if err := emit(d); err != nil {
					return usage, err
				}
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
		var c cwChunk
		if err := json.Unmarshal(body, &c); err != nil {
			return nil, err
		}
		resp := &Resp{}
		if c.Usage != nil {
			resp.Usage = parseChatUsage(c.Usage)
		}
		if len(c.Choices) == 0 {
			return resp, nil
		}
		ch := c.Choices[0]
		resp.Finish = normFinish(ch.FinishReason)
		resp.Logprobs = ch.Logprobs
		if ch.Message != nil {
			resp.Text = cwContentText(ch.Message.Content)
			resp.Refusal = ch.Message.Refusal
			resp.Annotations = ch.Message.Annotations
			resp.Audio = ch.Message.Audio
			resp.Thinking = ch.Message.ReasoningContent
			if resp.Thinking == "" {
				resp.Thinking = ch.Message.Reasoning
			}
			if resp.Thinking == "" && len(ch.Message.ReasoningDetails) > 0 {
				var sb strings.Builder
				for _, rd := range ch.Message.ReasoningDetails {
					sb.WriteString(rd.Text)
				}
				resp.Thinking = sb.String()
			}
			for _, tc := range ch.Message.ToolCalls {
				if tc.Function != nil {
					resp.Calls = append(resp.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
				}
			}
		}
		if len(c.Choices) > 1 {
			resp.Choices = make([]RespChoice, 0, len(c.Choices))
			for _, choice := range c.Choices {
				rc := RespChoice{Index: choice.Index, Finish: normFinish(choice.FinishReason)}
				if choice.Message != nil {
					rc.Text = cwContentText(choice.Message.Content)
					rc.Refusal = choice.Message.Refusal
					rc.Thinking = choice.Message.ReasoningContent
					for _, tc := range choice.Message.ToolCalls {
						if tc.Function != nil {
							rc.Calls = append(rc.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
						}
					}
				}
				resp.Choices = append(resp.Choices, rc)
			}
		}
		return resp, nil
	case PAnthropic:
		var a struct {
			Content    []json.RawMessage `json:"content"`
			Usage      aUsage            `json:"usage"`
			StopReason string            `json:"stop_reason"`
		}
		if err := json.Unmarshal(body, &a); err != nil {
			return nil, err
		}
		resp := &Resp{Finish: normFinish(a.StopReason)}
		var textBuf, thinkBuf strings.Builder
		for _, rawB := range a.Content {
			var b aBlock
			if json.Unmarshal(rawB, &b) != nil {
				continue
			}
			switch b.Type {
			case "text":
				textBuf.WriteString(b.Text)
				if len(bytes.TrimSpace(b.Citations)) > 0 && string(bytes.TrimSpace(b.Citations)) != "null" {
					resp.ServerBlocks = append(resp.ServerBlocks, Part{
						Kind:       KServerBlock,
						Sealed:     true,
						SealedBy:   PAnthropic,
						ServerType: "citations",
						ServerRaw:  bytes.TrimSpace(b.Citations),
					})
				}
			case "thinking":
				thinkBuf.WriteString(b.Thinking)
			case "tool_use":
				resp.Calls = append(resp.Calls, ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)})
			case "server_tool_use", "web_search_tool_result":
				resp.ServerBlocks = append(resp.ServerBlocks, Part{
					Kind:       KServerBlock,
					Sealed:     true,
					SealedBy:   PAnthropic,
					ServerType: b.Type,
					ServerRaw:  rawB,
					Text:       b.Text,
				})
			}
		}
		resp.Text = textBuf.String()
		resp.Thinking = thinkBuf.String()
		resp.Usage = Usage{
			Prompt:      a.Usage.InputTokens,
			Completion:  a.Usage.OutputTokens,
			CachedRead:  a.Usage.CacheReadInputTokens,
			CachedWrite: a.Usage.CacheCreationInputTokens,
			Protocol:    PAnthropic,
			Counted:     true,
		}
		return resp, nil
	case PGemini:
		var g gResp
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		resp := &Resp{}
		var textBuf, thinkBuf strings.Builder
		for _, cand := range g.Candidates {
			if cand.FinishReason != "" {
				resp.Finish = normFinish(cand.FinishReason)
			}
			if len(cand.GroundingMetadata) > 0 {
				resp.ServerBlocks = append(resp.ServerBlocks, Part{
					Kind:       KServerBlock,
					Sealed:     true,
					SealedBy:   PGemini,
					ServerType: "grounding",
					ServerRaw:  cand.GroundingMetadata,
				})
			}
			for _, p := range cand.Content.Parts {
				switch {
				case p.FunctionCall != nil:
					args := "{}"
					if len(p.FunctionCall.Args) > 0 {
						args = string(p.FunctionCall.Args)
					}
					resp.Calls = append(resp.Calls, ToolCall{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Arguments: args})
				case p.Thought != nil && *p.Thought:
					thinkBuf.WriteString(p.Text)
				case p.Text != "":
					textBuf.WriteString(p.Text)
				}
				if len(p.ExecutableCode) > 0 {
					resp.ServerBlocks = append(resp.ServerBlocks, Part{
						Kind:       KServerBlock,
						Sealed:     true,
						SealedBy:   PGemini,
						ServerType: "executable_code",
						ServerRaw:  p.ExecutableCode,
					})
				}
				if len(p.CodeExecutionResult) > 0 {
					resp.ServerBlocks = append(resp.ServerBlocks, Part{
						Kind:       KServerBlock,
						Sealed:     true,
						SealedBy:   PGemini,
						ServerType: "code_execution_result",
						ServerRaw:  p.CodeExecutionResult,
					})
				}
			}
		}
		resp.Text = textBuf.String()
		resp.Thinking = thinkBuf.String()
		if g.UsageMetadata != nil {
			resp.Usage = Usage{
				Prompt:     g.UsageMetadata.PromptTokenCount,
				Completion: g.UsageMetadata.CandidatesTokenCount,
				Reasoning:  g.UsageMetadata.ThoughtsTokenCount,
				CachedRead: g.UsageMetadata.CachedContentTokenCount,
				Protocol:   PGemini,
				Counted:    true,
			}
		}
		return resp, nil
	case PResponses:
		return decodeResponsesWhole(body)
	case PBedrock:
		return decodeBedrockWhole(body)
	}
	return nil, errProto
}

// EncodeWhole writes a Resp onto a wire protocol.
func EncodeWhole(proto string, resp *Resp) ([]byte, error) {
	switch proto {
	case PChat:
		msg := cwMsg{Role: "assistant", ReasoningContent: resp.Thinking}
		if resp.Text != "" {
			msg.Content = marshalJSONString(resp.Text)
		}
		for _, c := range resp.Calls {
			msg.ToolCalls = append(msg.ToolCalls, cwToolCall{ID: c.ID, Type: "function", Function: &cwToolFunc{Name: c.Name, Arguments: c.Arguments}})
		}
		ch := cwChunk{
			ID:      "chatcmpl_1",
			Object:  "chat.completion",
			Choices: []cwChoice{{Index: 0, Message: &msg, FinishReason: chatFinishOf(resp.Finish)}},
		}
		if resp.Usage.Counted {
			ch.Usage = buildChatUsage(resp.Usage)
		}
		return json.Marshal(ch)
	case PAnthropic:
		blocks := make([]any, 0, 2+len(resp.Calls)+len(resp.ServerBlocks))
		if resp.Thinking != "" {
			blocks = append(blocks, aBlock{Type: "thinking", Thinking: resp.Thinking})
		}
		if resp.Text != "" {
			blocks = append(blocks, aBlock{Type: "text", Text: resp.Text})
		}
		for _, sb := range resp.ServerBlocks {
			if sb.SealedBy == PAnthropic && len(sb.ServerRaw) > 0 && json.Valid(bytes.TrimSpace(sb.ServerRaw)) {
				blocks = append(blocks, json.RawMessage(bytes.TrimSpace(sb.ServerRaw)))
			} else if sb.Text != "" {
				blocks = append(blocks, aBlock{Type: "text", Text: sb.Text})
			}
		}
		for _, c := range resp.Calls {
			blocks = append(blocks, aBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: validJSONObject(c.Arguments)})
		}
		out := struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Role       string `json:"role"`
			Content    []any  `json:"content"`
			StopReason string `json:"stop_reason"`
			Usage      aUsage `json:"usage"`
		}{
			ID:         "msg_1",
			Type:       "message",
			Role:       "assistant",
			Content:    blocks,
			StopReason: stopReasonOf(resp.Finish),
			Usage: aUsage{
				InputTokens:              resp.Usage.Prompt,
				OutputTokens:             resp.Usage.Completion,
				CacheReadInputTokens:     resp.Usage.CachedRead,
				CacheCreationInputTokens: resp.Usage.CachedWrite,
			},
		}
		return json.Marshal(out)
	case PGemini:
		var parts []gPart
		if resp.Thinking != "" {
			tr := true
			parts = append(parts, gPart{Text: resp.Thinking, Thought: &tr})
		}
		if resp.Text != "" {
			parts = append(parts, gPart{Text: resp.Text})
		}
		for _, c := range resp.Calls {
			parts = append(parts, gPart{FunctionCall: &gFC{ID: c.ID, Name: c.Name, Args: validJSONObject(c.Arguments)}})
		}
		var grounding json.RawMessage
		for _, sb := range resp.ServerBlocks {
			if sb.SealedBy == PGemini && len(sb.ServerRaw) > 0 {
				switch sb.ServerType {
				case "executable_code":
					parts = append(parts, gPart{ExecutableCode: sb.ServerRaw})
				case "code_execution_result":
					parts = append(parts, gPart{CodeExecutionResult: sb.ServerRaw})
				case "grounding":
					grounding = sb.ServerRaw
				}
			}
		}
		g := gResp{Candidates: []gCandidate{{Content: gContent{Role: "model", Parts: parts}, FinishReason: geminiFinishOf(resp.Finish), GroundingMetadata: grounding}}}
		if resp.Usage.Counted {
			g.UsageMetadata = &gUsage{
				PromptTokenCount:        resp.Usage.Prompt,
				CandidatesTokenCount:    resp.Usage.Completion,
				ThoughtsTokenCount:      resp.Usage.Reasoning,
				CachedContentTokenCount: resp.Usage.CachedRead,
			}
		}
		return json.Marshal(g)
	case PResponses:
		var items []rItem
		if resp.Thinking != "" {
			items = append(items, rItem{
				Type:    "reasoning",
				Summary: []rSummaryPart{{Type: "summary_text", Text: resp.Thinking}},
			})
		}
		if resp.Text != "" {
			items = append(items, rItem{
				Type:    "message",
				Role:    "assistant",
				Content: mustJSON([]rContentPart{{Type: "output_text", Text: resp.Text}}),
			})
		}
		for _, c := range resp.Calls {
			items = append(items, rItem{Type: "function_call", CallID: c.ID, Name: c.Name, Arguments: c.Arguments})
		}
		u := rUsage{InputTokens: resp.Usage.Prompt, OutputTokens: resp.Usage.Completion}
		if resp.Usage.CachedRead > 0 {
			u.InputTokensDetails = &rUsageDetails{CachedTokens: resp.Usage.CachedRead}
		}
		if resp.Usage.Reasoning > 0 {
			u.OutputTokensDetails = &rOutUsageDetails{ReasoningTokens: resp.Usage.Reasoning}
		}
		out := struct {
			ID     string  `json:"id"`
			Object string  `json:"object"`
			Output []rItem `json:"output"`
			Status string  `json:"status"`
			Usage  rUsage  `json:"usage"`
		}{
			ID:     "resp_1",
			Object: "response",
			Output: items,
			Status: responsesStatusOf(resp.Finish),
			Usage:  u,
		}
		return json.Marshal(out)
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
		line = bytes.TrimRight(line, "\r\n")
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
			if colon := bytes.IndexByte(line, ':'); colon >= 0 {
				field := line[:colon]
				val := line[colon+1:]
				if len(val) > 0 && val[0] == ' ' {
					val = val[1:]
				}
				switch string(field) {
				case "event":
					if bytes.Equal(val, kwError) {
						s.eventName = "error"
					} else {
						s.eventName = ""
					}
				case "data":
					if s.dataBuf.Len() > 0 {
						s.dataBuf.WriteByte('\n')
					}
					s.dataBuf.Write(val)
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
		var c cwChunk
		if json.Unmarshal(payload, &c) == nil && c.Usage != nil {
			u := parseChatUsage(c.Usage)
			mergeUsage(&s.usage, &u)
		}
	case PAnthropic:
		if !bytes.Contains(payload, kwUsage) {
			return
		}
		var ev aStreamEvent
		if json.Unmarshal(payload, &ev) != nil {
			return
		}
		if ev.Type == "message_start" && ev.Message != nil && ev.Message.Usage != nil {
			u := parseAnthropicUsage(ev.Message.Usage)
			mergeUsage(&s.usage, &u)
		}
		if ev.Usage != nil {
			u := parseAnthropicUsage(ev.Usage)
			mergeUsage(&s.usage, &u)
		}
	case PGemini:
		if !bytes.Contains(payload, kwUsageMetadata) {
			return
		}
		var g gResp
		if json.Unmarshal(payload, &g) == nil && g.UsageMetadata != nil {
			u := Usage{
				Prompt:     g.UsageMetadata.PromptTokenCount,
				Completion: g.UsageMetadata.CandidatesTokenCount,
				Reasoning:  g.UsageMetadata.ThoughtsTokenCount,
				CachedRead: g.UsageMetadata.CachedContentTokenCount,
				Protocol:   PGemini,
				Counted:    true,
			}
			mergeUsage(&s.usage, &u)
		}
	case PResponses:
		if !bytes.Contains(payload, kwUsage) {
			return
		}
		var ev rStreamEvent
		if json.Unmarshal(payload, &ev) == nil && ev.Response != nil && ev.Response.Usage != nil {
			u := parseResponsesUsage(ev.Response.Usage)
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
	if len(r.ResponseFormat) > 0 {
		var rf struct {
			Type       string `json:"type"`
			JSONSchema *struct {
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
				Strict *bool           `json:"strict"`
			} `json:"json_schema"`
		}
		if json.Unmarshal(r.ResponseFormat, &rf) == nil {
			switch rf.Type {
			case "json_object":
				return &schemaSpec{Kind: "json_object"}
			case "json_schema":
				if rf.JSONSchema != nil {
					return &schemaSpec{
						Kind:   "json_schema",
						Name:   rf.JSONSchema.Name,
						Schema: rf.JSONSchema.Schema,
						Strict: rf.JSONSchema.Strict,
					}
				}
				return &schemaSpec{Kind: "json_schema"}
			}
		}
	}
	if len(r.OutputFormat) > 0 {
		var of struct {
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
		if json.Unmarshal(r.OutputFormat, &of) == nil {
			switch of.Type {
			case "json_object":
				return &schemaSpec{Kind: "json_object"}
			case "json_schema":
				if of.JSONSchema != nil {
					return &schemaSpec{
						Kind:   "json_schema",
						Name:   of.JSONSchema.Name,
						Schema: of.JSONSchema.Schema,
						Strict: of.JSONSchema.Strict,
					}
				}
				return &schemaSpec{
					Kind:   "json_schema",
					Name:   of.Name,
					Schema: of.Schema,
					Strict: of.Strict,
				}
			}
		}
	}
	if r.ResponseMimeType == "application/json" || len(r.ResponseSchema) > 0 {
		if len(r.ResponseSchema) > 0 {
			return &schemaSpec{
				Kind:   "json_schema",
				Name:   "response",
				Schema: r.ResponseSchema,
			}
		}
		return &schemaSpec{Kind: "json_object"}
	}
	return nil
}

func buildChatResponseFormat(r *Request) json.RawMessage {
	if len(r.ResponseFormat) > 0 {
		return r.ResponseFormat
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
	b, _ := json.Marshal(struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"schema"`
			Strict *bool           `json:"strict,omitempty"`
		} `json:"json_schema"`
	}{
		Type: "json_schema",
		JSONSchema: struct {
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"schema"`
			Strict *bool           `json:"strict,omitempty"`
		}{Name: name, Schema: schema, Strict: spec.Strict},
	})
	return b
}

func buildAnthropicOutputFormat(r *Request) json.RawMessage {
	if len(r.OutputFormat) > 0 {
		return r.OutputFormat
	}
	spec := extractSchemaSpec(r)
	if spec == nil {
		return nil
	}
	if spec.Kind == "json_object" {
		return json.RawMessage(`{"type":"json_object"}`)
	}
	schema := spec.Schema
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	b, _ := json.Marshal(struct {
		Type   string          `json:"type"`
		Schema json.RawMessage `json:"schema"`
	}{
		Type:   "json_schema",
		Schema: schema,
	})
	return b
}

func buildResponsesTextFormat(r *Request) json.RawMessage {
	if len(r.OutputFormat) > 0 {
		var of struct {
			Type   string          `json:"type"`
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"schema"`
		}
		if json.Unmarshal(r.OutputFormat, &of) == nil && of.Type == "json_schema" && of.Name == "" && len(of.Schema) > 0 {
			b, _ := json.Marshal(struct {
				Type   string          `json:"type"`
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
			}{
				Type:   "json_schema",
				Name:   "response",
				Schema: of.Schema,
			})
			return b
		}
		return r.OutputFormat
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
	b, _ := json.Marshal(struct {
		Type   string          `json:"type"`
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"schema"`
		Strict *bool           `json:"strict,omitempty"`
	}{
		Type:   "json_schema",
		Name:   name,
		Schema: schema,
		Strict: spec.Strict,
	})
	return b
}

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
		b, _ := json.Marshal([]string{s})
		return b
	}
	return raw
}

func geminiToolConfigOf(tc any) *gToolConfig {
	if tc == nil {
		return nil
	}
	intent, name := toolChoiceIntent(tc)
	switch intent {
	case "auto":
		return &gToolConfig{FunctionCallingConfig: &gFuncCallingCfg{Mode: "AUTO"}}
	case "none":
		return &gToolConfig{FunctionCallingConfig: &gFuncCallingCfg{Mode: "NONE"}}
	case "any":
		return &gToolConfig{FunctionCallingConfig: &gFuncCallingCfg{Mode: "ANY"}}
	case "tool":
		cfg := &gFuncCallingCfg{Mode: "ANY"}
		if name != "" {
			cfg.AllowedFunctionNames = []string{name}
		}
		return &gToolConfig{FunctionCallingConfig: cfg}
	}
	return nil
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
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": fc.AllowedFunctionNames[0]},
			}
		}
		return "required"
	}
	return nil
}

func toolChoiceIntent(tc any) (intent, toolName string) {
	switch v := tc.(type) {
	case string:
		switch v {
		case "auto":
			return "auto", ""
		case "none":
			return "none", ""
		case "required":
			return "any", ""
		}
	case map[string]any:
		t, _ := v["type"].(string)
		switch t {
		case "auto":
			return "auto", ""
		case "none":
			return "none", ""
		case "any", "required":
			return "any", ""
		case "tool":
			name, _ := v["name"].(string)
			return "tool", name
		case "function":
			if name, ok := v["name"].(string); ok && name != "" {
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
	if src.Prompt > 0 {
		(*dst).Prompt = src.Prompt
	}
	if src.Completion > 0 {
		(*dst).Completion = src.Completion
	}
	if src.CachedRead > 0 {
		(*dst).CachedRead = src.CachedRead
	}
	if src.CachedWrite > 0 {
		(*dst).CachedWrite = src.CachedWrite
	}
	if src.Reasoning > 0 {
		(*dst).Reasoning = src.Reasoning
	}
	if src.Protocol != "" {
		(*dst).Protocol = src.Protocol
	}
	if src.Served != "" {
		(*dst).Served = src.Served
	}
	if src.Counted {
		(*dst).Counted = true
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

func validJSONObject(s string) json.RawMessage {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage("{}")
}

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

func estimateBuildBytes(r *Request) int {
	total := len(r.Model) + len(r.User) + len(r.CacheKey) + len(r.ServiceTier) +
		len(r.Stop) + len(r.ResponseFormat) + len(r.OutputFormat) +
		len(r.ResponseSchema) + len(r.Metadata) + len(r.SafetySettings)
	for _, t := range r.Tools {
		total += len(t.Name) + len(t.Description) + len(t.Schema) + 64
	}
	for _, p := range r.System {
		total += len(p.Text) + len(p.CacheControl) + 48
	}
	for _, m := range r.Messages {
		total += 48
		for _, p := range m.Parts {
			total += len(p.Text) + len(p.Signature) +
				len(p.Call.ID) + len(p.Call.Name) + len(p.Call.Arguments) +
				len(p.Result.ID) + len(p.Result.Name) + len(p.Result.Content) +
				len(p.CacheControl) + 64
			if p.Image != nil {
				total += len(p.Image.URL) + len(p.Image.Data) + len(p.Image.MimeType) + 64
			}
			if p.Media != nil {
				total += len(p.Media.Data) + len(p.Media.URL) + len(p.Media.FileID) + len(p.Media.Filename) + len(p.Media.MimeType) + 96
			}
			total += len(p.ServerRaw)
		}
	}
	for _, t := range r.Tools {
		total += len(t.Raw) + len(t.CacheControl)
	}
	return total + total>>3 + total>>4 + 256
}

func normBuiltinToolType(raw string) string {
	switch {
	case raw == "web_search" || raw == "web_search_preview" || raw == "$web_search" ||
		strings.HasPrefix(raw, "web_search_") || raw == "googleSearch" || raw == "google_search":
		return "web_search"
	case raw == "code_interpreter" || raw == "codeExecution" || raw == "code_execution":
		return "code_interpreter"
	case raw == "urlContext" || raw == "url_context" || raw == "web_fetch":
		if raw == "web_fetch" {
			return "web_fetch"
		}
		return "url_context"
	case raw == "googleMaps" || raw == "google_maps":
		return "google_maps"
	case raw == "file_search" || raw == "mcp" || raw == "shell" || raw == "apply_patch" || raw == "image_generation":
		return raw
	case strings.HasPrefix(raw, "web_fetch"):
		return "web_fetch"
	case strings.HasPrefix(raw, "bash"):
		return "bash"
	case strings.HasPrefix(raw, "text_editor") || strings.HasPrefix(raw, "str_replace"):
		return "text_editor"
	case strings.HasPrefix(raw, "computer"):
		return "computer"
	default:
		return raw
	}
}

func appendJSONFieldKey(b []byte, key string, first *bool) []byte {
	if !*first {
		b = append(b, ',')
	} else {
		*first = false
	}
	b = appendJSONString(b, key)
	return append(b, ':')
}

func appendJSONStringField(b []byte, key, val string, first *bool) []byte {
	b = appendJSONFieldKey(b, key, first)
	return appendJSONString(b, val)
}

func appendJSONIntField(b []byte, key string, v *int, first *bool) []byte {
	if v == nil {
		return b
	}
	b = appendJSONFieldKey(b, key, first)
	return strconv.AppendInt(b, int64(*v), 10)
}

func appendJSONIntValField(b []byte, key string, v int, first *bool) []byte {
	b = appendJSONFieldKey(b, key, first)
	return strconv.AppendInt(b, int64(v), 10)
}

func appendJSONFloatField(b []byte, key string, v *float64, first *bool) ([]byte, error) {
	if v == nil {
		return b, nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil, errors.New("json: unsupported value: NaN or Inf")
	}
	b = appendJSONFieldKey(b, key, first)
	return strconv.AppendFloat(b, *v, 'g', -1, 64), nil
}

func appendJSONBoolField(b []byte, key string, v *bool, first *bool) []byte {
	if v == nil {
		return b
	}
	return appendJSONBoolValField(b, key, *v, first)
}

func appendJSONBoolValField(b []byte, key string, v bool, first *bool) []byte {
	b = appendJSONFieldKey(b, key, first)
	return strconv.AppendBool(b, v)
}

func appendJSONRawField(b []byte, key string, raw json.RawMessage, first *bool) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return b
	}
	b = appendJSONFieldKey(b, key, first)
	return append(b, trimmed...)
}

func appendJSONMarshalField(b []byte, key string, v any, first *bool) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return b, err
	}
	b = appendJSONFieldKey(b, key, first)
	return append(b, raw...), nil
}

func appendJSONValidObject(b []byte, s string) []byte {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && json.Valid([]byte(trimmed)) {
		return append(b, trimmed...)
	}
	return append(b, "{}"...)
}

func appendJSONValidObjectOrWrap(b []byte, s string) []byte {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && json.Valid([]byte(trimmed)) {
		return append(b, trimmed...)
	}
	b = append(b, `{"result":`...)
	b = appendJSONString(b, s)
	return append(b, '}')
}

// unwrapSingleResultJSON extracts the string value of a single-key
// {"result":"..."} JSON object without allocating a map.
func unwrapSingleResultJSON(data []byte) (string, bool) {
	start := 0
	end := len(data) - 1
	for start <= end && isJSONSpace(data[start]) {
		start++
	}
	for end > start && isJSONSpace(data[end]) {
		end--
	}
	if end-start < 12 || data[start] != '{' || data[end] != '}' {
		return "", false
	}
	p := start + 1
	for p < end && isJSONSpace(data[p]) {
		p++
	}
	const key = `"result"`
	if p+len(key) > end || string(data[p:p+len(key)]) != key {
		return "", false
	}
	p += len(key)
	for p < end && isJSONSpace(data[p]) {
		p++
	}
	if p >= end || data[p] != ':' {
		return "", false
	}
	p++
	for p < end && isJSONSpace(data[p]) {
		p++
	}
	if p >= end || data[p] != '"' {
		return "", false
	}
	quoteStart := p
	p++
	strStart := p
	hasEsc := false
	for p < end && data[p] != '"' {
		if data[p] < 0x20 {
			return "", false
		}
		if data[p] == '\\' {
			hasEsc = true
			p += 2
			continue
		}
		p++
	}
	if p >= end || data[p] != '"' {
		return "", false
	}
	strEnd := p
	p++
	for p < end && isJSONSpace(data[p]) {
		p++
	}
	if p != end {
		return "", false
	}
	if !hasEsc {
		return string(data[strStart:strEnd]), true
	}
	var s string
	if json.Unmarshal(data[quoteStart:strEnd+1], &s) != nil {
		return "", false
	}
	return s, true
}

func normFinish(raw string) string {
	switch raw {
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
	return raw
}

func chatFinishOf(f string) string {
	switch f {
	case "", "stop", "end_turn", "STOP", "completed":
		return "stop"
	case "length", "max_tokens", "MAX_TOKENS", "incomplete":
		return "length"
	case "tool_calls", "tool_use":
		return "tool_calls"
	case "content_filter", "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "refusal":
		return "content_filter"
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
	switch f {
	case "length", "max_tokens", "MAX_TOKENS", "incomplete":
		return "incomplete"
	case "error", "failed":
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
	switch targetProto {
	case PChat:
		switch intent {
		case "auto":
			return "auto"
		case "none":
			return "none"
		case "any":
			return "required"
		case "tool":
			if toolName != "" {
				return map[string]any{"type": "function", "function": map[string]any{"name": toolName}}
			}
		}
	case PResponses:
		switch intent {
		case "auto":
			return "auto"
		case "none":
			return "none"
		case "any":
			return "required"
		case "tool":
			if toolName != "" {
				return map[string]any{"type": "function", "name": toolName}
			}
		}
	case PAnthropic:
		switch intent {
		case "auto":
			return map[string]any{"type": "auto"}
		case "none":
			return map[string]any{"type": "none"}
		case "any":
			return map[string]any{"type": "any"}
		case "tool":
			if toolName != "" {
				return map[string]any{"type": "tool", "name": toolName}
			}
		}
	}
	return tc
}
