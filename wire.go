package quadwire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// The dispatch table: one signature per stage, four protocols behind it.

var errProto = errors.New("quadwire: unknown protocol")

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
	}
	return nil, errProto
}

// Build writes an IR request onto a wire protocol.
func Build(proto string, r *Request) ([]byte, error) {
	switch proto {
	case PChat:
		return buildChat(r)
	case PAnthropic:
		return buildAnthropic(r)
	case PGemini:
		return buildGemini(r)
	case PResponses:
		return buildResponses(r)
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
	}
	return nil, errProto
}

// DecodeStream turns a wire stream body into IR deltas.
func DecodeStream(proto string, data []byte) ([]Delta, error) {
	dec, err := newStreamDecoder(proto)
	if err != nil {
		return nil, err
	}
	sc := newSSEScanner(bytes.NewReader(data))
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
	sc := newSSEScanner(src)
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
		if ch.Message != nil {
			resp.Text = cwContentText(ch.Message.Content)
			resp.Thinking = ch.Message.ReasoningContent
			for _, tc := range ch.Message.ToolCalls {
				if tc.Function != nil {
					resp.Calls = append(resp.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
				}
			}
		}
		return resp, nil
	case PAnthropic:
		var a struct {
			Content    []aBlock `json:"content"`
			Usage      aUsage   `json:"usage"`
			StopReason string   `json:"stop_reason"`
		}
		if err := json.Unmarshal(body, &a); err != nil {
			return nil, err
		}
		resp := &Resp{Finish: normFinish(a.StopReason)}
		var textBuf, thinkBuf strings.Builder
		for _, b := range a.Content {
			switch b.Type {
			case "text":
				textBuf.WriteString(b.Text)
			case "thinking":
				thinkBuf.WriteString(b.Thinking)
			case "tool_use":
				resp.Calls = append(resp.Calls, ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)})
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
		ch := cwChunk{Choices: []cwChoice{{Message: &msg, FinishReason: chatFinishOf(resp.Finish)}}}
		if resp.Usage.Counted {
			ch.Usage = buildChatUsage(resp.Usage)
		}
		return json.Marshal(ch)
	case PAnthropic:
		blocks := make([]aBlock, 0, 2+len(resp.Calls))
		if resp.Thinking != "" {
			blocks = append(blocks, aBlock{Type: "thinking", Thinking: resp.Thinking})
		}
		if resp.Text != "" {
			blocks = append(blocks, aBlock{Type: "text", Text: resp.Text})
		}
		for _, c := range resp.Calls {
			blocks = append(blocks, aBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: validJSONObject(c.Arguments)})
		}
		out := struct {
			ID         string   `json:"id"`
			Type       string   `json:"type"`
			Role       string   `json:"role"`
			Content    []aBlock `json:"content"`
			StopReason string   `json:"stop_reason"`
			Usage      aUsage   `json:"usage"`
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
		g := gResp{Candidates: []gCandidate{{Content: gContent{Role: "model", Parts: parts}, FinishReason: geminiFinishOf(resp.Finish)}}}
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
	done      bool
}

func newSSEScanner(r io.Reader) *sseScanner {
	return &sseScanner{br: bufio.NewReaderSize(r, 32*1024)}
}

func (s *sseScanner) Next() (event string, data []byte, ok bool, err error) {
	if s.done {
		return "", nil, false, nil
	}
	for {
		line, rerr := s.br.ReadBytes('\n')
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 {
			if s.dataBuf.Len() > 0 {
				ev := s.eventName
				payload := append([]byte(nil), s.dataBuf.Bytes()...)
				s.eventName = ""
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
					s.eventName = string(val)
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
				payload := append([]byte(nil), s.dataBuf.Bytes()...)
				s.eventName = ""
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

// usageSniffer inspects copied wire bytes line by line without buffering the
// entire stream in memory and unmarshals only frames carrying usage fields.
type usageSniffer struct {
	proto        string
	lineBuf      []byte
	lineOverflow bool
	eventName    string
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
	return total, nil
}

func (s *usageSniffer) processLine(line []byte) {
	line = bytes.TrimRight(line, "\r")
	if len(line) == 0 {
		if s.dataBuf.Len() > 0 {
			s.processEvent(s.eventName, s.dataBuf.Bytes())
			s.eventName = ""
			s.dataBuf.Reset()
		} else {
			s.eventName = ""
		}
		return
	}
	if line[0] == ':' {
		return
	}
	if bytes.HasPrefix(line, []byte("event:")) {
		s.sawSSE = true
		v := line[6:]
		if len(v) > 0 && v[0] == ' ' {
			v = v[1:]
		}
		s.eventName = string(v)
		return
	}
	if bytes.HasPrefix(line, []byte("data:")) {
		s.sawSSE = true
		v := line[5:]
		if len(v) > 0 && v[0] == ' ' {
			v = v[1:]
		}
		if s.dataBuf.Len() > 0 {
			if s.dataBuf.Len()+1+len(v) <= maxSniffLineBytes {
				s.dataBuf.WriteByte('\n')
				s.dataBuf.Write(v)
			}
		} else if len(v) <= maxSniffLineBytes {
			s.dataBuf.Write(v)
		}
		return
	}
	if !s.sawSSE && s.nonSSEBuf.Len()+len(line) <= maxSniffLineBytes {
		s.nonSSEBuf.Write(line)
	}
}

func (s *usageSniffer) processEvent(_ string, payload []byte) {
	if bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	switch s.proto {
	case PChat:
		if !bytes.Contains(payload, []byte(`"usage"`)) {
			return
		}
		var c cwChunk
		if json.Unmarshal(payload, &c) == nil && c.Usage != nil {
			u := parseChatUsage(c.Usage)
			mergeUsage(&s.usage, &u)
		}
	case PAnthropic:
		if !bytes.Contains(payload, []byte(`"usage"`)) {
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
		if !bytes.Contains(payload, []byte(`"usageMetadata"`)) {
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
		if !bytes.Contains(payload, []byte(`"usage"`)) {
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
	if s.dataBuf.Len() > 0 {
		s.processEvent(s.eventName, s.dataBuf.Bytes())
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
	case PChat, PAnthropic, PGemini, PResponses:
	default:
		return nil
	}
	sn := newUsageSniffer(proto)
	_, _ = sn.Write(b)
	return sn.Finish()
}

// ---------------------------------------------------------------------------
// Shared JSON & Protocol Normalization Helpers
// ---------------------------------------------------------------------------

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

func validJSONObject(s string) json.RawMessage {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage("{}")
}

func validJSONObjectOrWrap(s string) json.RawMessage {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, _ := json.Marshal(struct {
		Result string `json:"result"`
	}{Result: s})
	return b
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
	var intent, toolName string
	switch v := tc.(type) {
	case string:
		switch v {
		case "auto":
			intent = "auto"
		case "none":
			intent = "none"
		case "required":
			intent = "any"
		default:
			return tc
		}
	case map[string]any:
		t, _ := v["type"].(string)
		switch t {
		case "auto":
			intent = "auto"
		case "none":
			intent = "none"
		case "any", "required":
			intent = "any"
		case "tool":
			intent = "tool"
			toolName, _ = v["name"].(string)
		case "function":
			intent = "tool"
			if name, ok := v["name"].(string); ok && name != "" {
				toolName = name
			} else if fn, ok := v["function"].(map[string]any); ok {
				toolName, _ = fn["name"].(string)
			}
		default:
			return tc
		}
	default:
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
