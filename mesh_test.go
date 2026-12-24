package quadwire

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// The mesh: one canonical IR request, stream, and whole reply routed through
// all 16 directed edges (4 sources x 4 targets).

func canonIR() *Request {
	return &Request{
		Model:     "m",
		Reasoning: "medium",
		System:    []Part{{Kind: KText, Text: "sys"}},
		Messages: []Message{
			{Role: "user", Parts: []Part{
				{Kind: KText, Text: "hi"},
				{Kind: KImage, Image: &ImagePart{MimeType: "image/png", Data: "iVBORw0KGgo="}},
			}},
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "t", Signature: "sig1", SignedBy: PAnthropic},
				{Kind: KToolCall, Call: ToolCall{ID: "c1", Name: "get_weather", Arguments: `{"city":"HZ"}`}},
			}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "c1", Name: "get_weather", Content: "31C"}}}},
		},
		Tools:          []Tool{{Name: "get_weather", Description: "w", Schema: json.RawMessage(`{"type":"object"}`)}},
		ToolChoice:     map[string]any{"type": "function", "function": map[string]any{"name": "get_weather"}},
		Stop:           json.RawMessage(`"HALT"`),
		ResponseFormat: json.RawMessage(`{"type":"json_schema","json_schema":{"name":"weather","schema":{"type":"object","properties":{"temp":{"type":"string"}}}}}`),
	}
}

func meshFind(r *Request, kind Kind) *Part {
	for _, m := range r.Messages {
		for i := range m.Parts {
			if m.Parts[i].Kind == kind {
				return &m.Parts[i]
			}
		}
	}
	return nil
}

func protos() []string { return []string{PChat, PAnthropic, PGemini, PResponses} }

func TestMeshAllEdges(t *testing.T) {
	protos := protos()
	pass, fail := 0, 0
	for _, src := range protos {
		for _, dst := range protos {
			ir := canonIR()
			if src == PGemini {
				ir.Messages[1].Parts[0].SignedBy = PGemini
			}
			wire, err := Build(src, ir)
			if err != nil {
				t.Fatalf("%s->%s build src: %v", src, dst, err)
			}
			req, err := Parse(src, wire)
			if err != nil {
				t.Fatalf("%s->%s parse src: %v", src, dst, err)
			}
			wire2, err := Build(dst, req)
			if err != nil {
				t.Fatalf("%s->%s build dst: %v", src, dst, err)
			}
			req2, err := Parse(dst, wire2)
			if err != nil {
				t.Fatalf("%s->%s parse dst: %v", src, dst, err)
			}

			checks := []struct {
				name string
				ok   bool
			}{
				{"system", len(req2.System) > 0 && req2.System[0].Text == "sys"},
				{"text", meshFind(req2, KText) != nil && meshFind(req2, KText).Text == "hi"},
				{"image", func() bool {
					p := meshFind(req2, KImage)
					return p != nil && p.Image != nil && p.Image.Data == "iVBORw0KGgo="
				}()},
				{"call", func() bool {
					p := meshFind(req2, KToolCall)
					return p != nil && p.Call.ID == "c1" && p.Call.Name == "get_weather" && p.Call.Arguments == `{"city":"HZ"}`
				}()},
				{"result", func() bool {
					p := meshFind(req2, KToolResult)
					return p != nil && p.Result.Content == "31C"
				}()},
				{"thinking", func() bool {
					p := meshFind(req2, KThinking)
					return p != nil && p.Text == "t"
				}()},
				{"tool_choice", func() bool {
					intent, name := toolChoiceIntent(req2.ToolChoice)
					return intent == "tool" && name == "get_weather"
				}()},
				{"structured_output", func() bool {
					spec := extractSchemaSpec(req2)
					return spec != nil && spec.Kind == "json_schema" && len(spec.Schema) > 0
				}()},
				{"reasoning", req2.Reasoning != "" || req2.ThinkingBudget > 0 || req2.ThinkingLevel != ""},
			}
			for _, ch := range checks {
				if ch.ok {
					pass++
				} else {
					fail++
					t.Errorf("%s->%s lost %s", src, dst, ch.name)
				}
			}
			// Stop sequences exist on Chat, Anthropic, and Gemini (not OpenAI Responses).
			wantStop := src != PResponses && dst != PResponses
			gotStop := len(req2.Stop) > 0 && strings.Contains(string(req2.Stop), "HALT")
			if wantStop != gotStop {
				fail++
				t.Errorf("%s->%s stop: want %v got %v", src, dst, wantStop, gotStop)
			} else {
				pass++
			}
			// Thinking signatures survive only same-vendor round-trips.
			wantSig := (src == PAnthropic && dst == PAnthropic) || (src == PGemini && dst == PGemini)
			p := meshFind(req2, KThinking)
			gotSig := p != nil && p.Signature == "sig1"
			if wantSig != gotSig {
				fail++
				t.Errorf("%s->%s sig: want %v got %v", src, dst, wantSig, gotSig)
			} else {
				pass++
			}
		}
	}
	t.Logf("request mesh: %d pass, %d fail (176 total checks across 16 edges)", pass, fail)
}

func TestMeshStreamsAllEdges(t *testing.T) {
	canonDeltas := []Delta{
		{Kind: KThinking, Text: "step1"},
		{Kind: KText, Text: "hello"},
		{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "get_weather", ArgsDelta: `{"city":`},
		{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"HZ"}`},
		{Finish: "tool_calls"},
		{Usage: &Usage{Prompt: 15, Completion: 9, CachedRead: 3, Counted: true}},
		{Done: true},
	}

	pass := 0
	for _, src := range protos() {
		srcWire, err := EncodeStream(src, canonDeltas)
		if err != nil {
			t.Fatalf("encode %s: %v", src, err)
		}
		for _, dst := range protos() {
			var dstWire bytes.Buffer
			trUsage, err := TranslateStream(src, dst, bytes.NewReader(srcWire), &dstWire)
			if err != nil {
				t.Fatalf("%s->%s translate stream: %v", src, dst, err)
			}
			if trUsage == nil || trUsage.Prompt != 15 || trUsage.Completion != 9 {
				t.Fatalf("%s->%s translate usage lost: %+v", src, dst, trUsage)
			}
			got, err := DecodeStream(dst, dstWire.Bytes())
			if err != nil {
				t.Fatalf("%s->%s decode dst: %v", src, dst, err)
			}
			var thinkBuf, textBuf, argsBuf strings.Builder
			var toolName string
			var gotUsage *Usage
			for _, d := range got {
				switch d.Kind {
				case KThinking:
					thinkBuf.WriteString(d.Text)
				case KText:
					textBuf.WriteString(d.Text)
				case KToolCall:
					if d.ToolName != "" {
						toolName = d.ToolName
					}
					argsBuf.WriteString(d.ArgsDelta)
				}
				if d.Usage != nil {
					mergeUsage(&gotUsage, d.Usage)
				}
			}
			if thinkBuf.String() != "step1" {
				t.Fatalf("%s->%s stream thinking mismatch: %q\nwire:\n%s", src, dst, thinkBuf.String(), dstWire.String())
			}
			if textBuf.String() != "hello" {
				t.Fatalf("%s->%s stream text mismatch: %q\nwire:\n%s", src, dst, textBuf.String(), dstWire.String())
			}
			if toolName != "get_weather" || argsBuf.String() != `{"city":"HZ"}` {
				t.Fatalf("%s->%s stream tool mismatch: name=%q args=%q\nwire:\n%s", src, dst, toolName, argsBuf.String(), dstWire.String())
			}
			if gotUsage == nil || gotUsage.Prompt != 15 || gotUsage.Completion != 9 {
				t.Fatalf("%s->%s stream decoded usage mismatch: %+v\nwire:\n%s", src, dst, gotUsage, dstWire.String())
			}
			pass++
		}
	}
	t.Logf("stream mesh: %d/16 edges pass", pass)
}

func TestMeshWholeAllEdges(t *testing.T) {
	canon := &Resp{
		Text:     "done",
		Thinking: "plan",
		Calls:    []ToolCall{{ID: "c1", Name: "fn", Arguments: `{"x":1}`}},
		Usage:    Usage{Prompt: 10, Completion: 5, CachedRead: 2, Counted: true},
		Finish:   "stop",
	}
	pass := 0
	for _, src := range protos() {
		b1, err := EncodeWhole(src, canon)
		if err != nil {
			t.Fatalf("encode whole %s: %v", src, err)
		}
		r1, err := DecodeWhole(src, b1)
		if err != nil {
			t.Fatalf("decode whole %s: %v", src, err)
		}
		for _, dst := range protos() {
			b2, err := EncodeWhole(dst, r1)
			if err != nil {
				t.Fatalf("%s->%s encode whole: %v", src, dst, err)
			}
			r2, err := DecodeWhole(dst, b2)
			if err != nil {
				t.Fatalf("%s->%s decode whole: %v", src, dst, err)
			}
			if r2.Text != "done" || r2.Thinking != "plan" || len(r2.Calls) != 1 ||
				r2.Calls[0].ID != "c1" || r2.Calls[0].Name != "fn" || r2.Calls[0].Arguments != `{"x":1}` ||
				r2.Usage.Prompt != 10 || r2.Usage.Completion != 5 || r2.Finish != "stop" {
				t.Fatalf("%s->%s whole mismatch: %+v", src, dst, r2)
			}
			pass++
		}
	}
	t.Logf("whole mesh: %d/16 edges pass", pass)
}

func TestMeshParallelToolStreams(t *testing.T) {
	pass := 0
	for _, src := range protos() {
		deltas := []Delta{
			{Kind: KThinking, Text: "step1"},
			{Kind: KThinking, SignatureDelta: "sig_stream", SignedBy: src},
			{Kind: KText, Text: "hello"},
			{Kind: KToolCall, ToolIndex: 0, ToolID: "c1", ToolName: "get_weather", ArgsDelta: `{"city":`},
			{Kind: KToolCall, ToolIndex: 0, ArgsDelta: `"HZ"}`},
			{Kind: KToolCall, ToolIndex: 1, ToolID: "c2", ToolName: "get_time", ArgsDelta: `{"tz":`},
			{Kind: KToolCall, ToolIndex: 1, ArgsDelta: `"UTC"}`},
			{Finish: "tool_calls"},
			{Usage: &Usage{Prompt: 20, Completion: 15, Reasoning: 12, CachedRead: 4, Counted: true}},
			{Done: true},
		}
		srcWire, err := EncodeStream(src, deltas)
		if err != nil {
			t.Fatalf("encode %s: %v", src, err)
		}
		for _, dst := range protos() {
			var dstWire bytes.Buffer
			trUsage, err := TranslateStream(src, dst, bytes.NewReader(srcWire), &dstWire)
			if err != nil {
				t.Fatalf("%s->%s translate parallel stream: %v", src, dst, err)
			}
			if trUsage == nil || trUsage.Prompt != 20 || trUsage.Completion != 15 {
				t.Fatalf("%s->%s usage mismatch: %+v", src, dst, trUsage)
			}
			got, err := DecodeStream(dst, dstWire.Bytes())
			if err != nil {
				t.Fatalf("%s->%s decode parallel stream: %v", src, dst, err)
			}
			var thinkBuf, textBuf, sigBuf strings.Builder
			type toolAccum struct {
				name string
				args strings.Builder
			}
			tools := map[int]*toolAccum{}
			for _, d := range got {
				switch d.Kind {
				case KThinking:
					thinkBuf.WriteString(d.Text)
					sigBuf.WriteString(d.SignatureDelta)
				case KText:
					textBuf.WriteString(d.Text)
				case KToolCall:
					ta := tools[d.ToolIndex]
					if ta == nil {
						ta = &toolAccum{}
						tools[d.ToolIndex] = ta
					}
					if d.ToolName != "" {
						ta.name = d.ToolName
					}
					ta.args.WriteString(d.ArgsDelta)
				}
			}
			if thinkBuf.String() != "step1" || textBuf.String() != "hello" {
				t.Fatalf("%s->%s text/think mismatch: think=%q text=%q", src, dst, thinkBuf.String(), textBuf.String())
			}
			if len(tools) != 2 {
				t.Fatalf("%s->%s expected 2 distinct parallel tools, got %d\nwire:\n%s", src, dst, len(tools), dstWire.String())
			}
			var foundWeather, foundTime bool
			for _, ta := range tools {
				if ta.name == "get_weather" && ta.args.String() == `{"city":"HZ"}` {
					foundWeather = true
				}
				if ta.name == "get_time" && ta.args.String() == `{"tz":"UTC"}` {
					foundTime = true
				}
			}
			if !foundWeather || !foundTime {
				t.Fatalf("%s->%s parallel tools lost: weather=%v time=%v\nwire:\n%s", src, dst, foundWeather, foundTime, dstWire.String())
			}
			wantSig := (src == PAnthropic && dst == PAnthropic) || (src == PGemini && dst == PGemini)
			gotSig := sigBuf.String() == "sig_stream"
			if wantSig != gotSig {
				t.Fatalf("%s->%s stream signature: want %v got %v (%q)", src, dst, wantSig, gotSig, sigBuf.String())
			}
			pass++
		}
	}
	t.Logf("parallel tool stream mesh: %d/16 edges pass", pass)
}
