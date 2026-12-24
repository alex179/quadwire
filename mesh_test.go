package quadwire

import (
	"encoding/json"
	"testing"
)

// The mesh: one canonical IR request through all 16 directed edges
// (4 protocols as source x 4 as target), checking text, system, tool call,
// tool result, thinking text, and same-vendor thinking signature preservation.

func canonIR() *Request {
	return &Request{
		Model:  "m",
		System: []Part{{Kind: KText, Text: "sys"}},
		Messages: []Message{
			{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}},
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "t", Signature: "sig1", SignedBy: PAnthropic},
				{Kind: KToolCall, Call: ToolCall{ID: "c1", Name: "get_weather", Arguments: `{"city":"HZ"}`}},
			}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "c1", Name: "get_weather", Content: "31C"}}}},
		},
		Tools: []Tool{{Name: "get_weather", Description: "w", Schema: json.RawMessage(`{"type":"object"}`)}},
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
			}
			for _, ch := range checks {
				if ch.ok {
					pass++
				} else {
					fail++
					t.Errorf("%s->%s lost %s", src, dst, ch.name)
				}
			}
			// Thinking signatures survive only same-vendor round-trips (anthropic->anthropic, gemini->gemini).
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
	t.Logf("mesh: %d pass, %d fail (80 feature checks + 16 sig checks)", pass, fail)
}
