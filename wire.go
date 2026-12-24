package quadwire

import (
	"encoding/json"
	"errors"
)

// The dispatch table: one signature per stage, four protocols behind it.
// magpie splits the same four ways (parse* / build* / render* / encoder*),
// with the quirk layer inside each; here each stage is one function per
// wire.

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

// DecodeStream turns a wire stream body into IR deltas.
func DecodeStream(proto string, data []byte) ([]Delta, error) {
	switch proto {
	case PChat:
		return decodeChat(data)
	case PAnthropic:
		return decodeAnthropic(data)
	case PGemini:
		return decodeGemini(data)
	case PResponses:
		return decodeResponses(data)
	}
	return nil, errProto
}

// EncodeStream turns IR deltas into a wire stream body.
func EncodeStream(proto string, ds []Delta) ([]byte, error) {
	switch proto {
	case PChat:
		return encodeChat(ds)
	case PAnthropic:
		return encodeAnthropic(ds)
	case PGemini:
		return encodeGemini(ds)
	case PResponses:
		return encodeResponses(ds)
	}
	return nil, errProto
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
		if len(c.Choices) == 0 {
			return resp, nil
		}
		ch := c.Choices[0]
		resp.Finish = ch.FinishReason
		if ch.Message != nil {
			resp.Text = cwContentText(ch.Message.Content)
			resp.Thinking = ch.Message.ReasoningContent
			for _, tc := range ch.Message.ToolCalls {
				if tc.Function != nil {
					resp.Calls = append(resp.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
				}
			}
		}
		if c.Usage != nil {
			resp.Usage = Usage{Protocol: PChat}
			if c.Usage.PromptTokens != nil {
				resp.Usage.Prompt = *c.Usage.PromptTokens
			}
			if c.Usage.CompletionTokens != nil {
				resp.Usage.Completion = *c.Usage.CompletionTokens
			}
			if c.Usage.PromptTokensDetails != nil {
				resp.Usage.CachedRead = c.Usage.PromptTokensDetails.CachedTokens
			}
			resp.Usage.Counted = true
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
		resp := &Resp{Finish: a.StopReason}
		for _, b := range a.Content {
			switch b.Type {
			case "text":
				resp.Text += b.Text
			case "thinking":
				resp.Thinking += b.Thinking
			case "tool_use":
				resp.Calls = append(resp.Calls, ToolCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)})
			}
		}
		resp.Usage = Usage{Prompt: a.Usage.InputTokens, Completion: a.Usage.OutputTokens, CachedRead: a.Usage.CacheReadInputTokens, CachedWrite: a.Usage.CacheCreationInputTokens, Protocol: PAnthropic, Counted: true}
		return resp, nil
	case PGemini:
		var g gResp
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		resp := &Resp{}
		for _, cand := range g.Candidates {
			resp.Finish = cand.FinishReason
			for _, p := range cand.Content.Parts {
				switch {
				case p.FunctionCall != nil:
					args := "{}"
					if len(p.FunctionCall.Args) > 0 {
						args = string(p.FunctionCall.Args)
					}
					resp.Calls = append(resp.Calls, ToolCall{ID: p.FunctionCall.ID, Name: p.FunctionCall.Name, Arguments: args})
				case p.Thought != nil && *p.Thought:
					resp.Thinking += p.Text
				case p.Text != "":
					resp.Text += p.Text
				}
			}
		}
		if g.UsageMetadata != nil {
			resp.Usage = Usage{Prompt: g.UsageMetadata.PromptTokenCount, Completion: g.UsageMetadata.CandidatesTokenCount, Reasoning: g.UsageMetadata.ThoughtsTokenCount, CachedRead: g.UsageMetadata.CachedContentTokenCount, Protocol: PGemini, Counted: true}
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
			msg.Content = json.RawMessage(`"` + jsonText(resp.Text) + `"`)
		}
		for _, c := range resp.Calls {
			msg.ToolCalls = append(msg.ToolCalls, cwToolCall{ID: c.ID, Type: "function", Function: &struct {
				Name      string `json:"name,omitempty"`
				Arguments string `json:"arguments,omitempty"`
			}{Name: c.Name, Arguments: c.Arguments}})
		}
		ch := cwChunk{Choices: []struct {
			Delta        cwDelta `json:"delta"`
			Message      *cwMsg  `json:"message,omitempty"`
			FinishReason string  `json:"finish_reason,omitempty"`
		}{{Message: &msg, FinishReason: resp.Finish}}}
		if resp.Usage.Counted {
			ch.Usage = &cwUsage{PromptTokens: &resp.Usage.Prompt, CompletionTokens: &resp.Usage.Completion}
		}
		return json.Marshal(ch)
	case PAnthropic:
		var blocks []aBlock
		if resp.Thinking != "" {
			blocks = append(blocks, aBlock{Type: "thinking", Thinking: resp.Thinking})
		}
		if resp.Text != "" {
			blocks = append(blocks, aBlock{Type: "text", Text: resp.Text})
		}
		for _, c := range resp.Calls {
			in := json.RawMessage("{}")
			if c.Arguments != "" {
				in = json.RawMessage(c.Arguments)
			}
			blocks = append(blocks, aBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: in})
		}
		return json.Marshal(map[string]any{
			"content":     blocks,
			"stop_reason": stopReasonOf(resp.Finish),
			"usage":       map[string]any{"input_tokens": resp.Usage.Prompt, "output_tokens": resp.Usage.Completion, "cache_read_input_tokens": resp.Usage.CachedRead},
		})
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
			args := json.RawMessage("{}")
			if c.Arguments != "" {
				args = json.RawMessage(c.Arguments)
			}
			parts = append(parts, gPart{FunctionCall: &gFC{ID: c.ID, Name: c.Name, Args: args}})
		}
		g := gResp{Candidates: []struct {
			Content      gContent `json:"content"`
			FinishReason string   `json:"finishReason,omitempty"`
		}{{Content: gContent{Role: "model", Parts: parts}, FinishReason: "STOP"}}}
		if resp.Usage.Counted {
			g.UsageMetadata = &gUsage{PromptTokenCount: resp.Usage.Prompt, CandidatesTokenCount: resp.Usage.Completion, ThoughtsTokenCount: resp.Usage.Reasoning, CachedContentTokenCount: resp.Usage.CachedRead}
		}
		return json.Marshal(g)
	case PResponses:
		var items []rItem
		if resp.Text != "" {
			items = append(items, rItem{Type: "message", Role: "assistant", Content: json.RawMessage(mustString(resp.Text))})
		}
		for _, c := range resp.Calls {
			items = append(items, rItem{Type: "function_call", CallID: c.ID, Name: c.Name, Arguments: c.Arguments})
		}
		return json.Marshal(map[string]any{
			"output": items,
			"status": "completed",
			"usage":  map[string]any{"input_tokens": resp.Usage.Prompt, "output_tokens": resp.Usage.Completion},
		})
	}
	return nil, errProto
}

// rawText puts a string or an object/array into json.RawMessage without
// double-quoting: mustString's unquoted inner bytes were invalid JSON on
// the wire (the mesh caught it on chat→gemini).
func rawText(s string) json.RawMessage {
	if len(s) > 0 && (s[0] == '{' || s[0] == '[') {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return b
}

// Sniff is the passthrough collector: usage out of bytes that never passed
// a parse. magpie's usageSniffer does this per protocol on the copied
// stream; here the stream is already in hand, so it decodes and keeps the
// last Usage frame — same evidence, one place to read it.
func Sniff(proto string, b []byte) *Usage {
	ds, err := DecodeStream(proto, b)
	if err != nil {
		return nil
	}
	var u *Usage
	for _, d := range ds {
		if d.Usage != nil {
			u = d.Usage
		}
	}
	return u
}
