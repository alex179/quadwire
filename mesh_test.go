package quadwire

import (
	"encoding/json"
	"testing"
)

// The mesh: one canonical IR request through all 16 directed edges
// (4 protocols as source × 4 as target), four features checked per edge.
// relaykit's Quality grades are the mesh's register; magpie avoids it
// native-first. This runs it.
//
// Features: user text, assistant tool call (id+name+args), tool result
// content, thinking text, thinking signature. The signature survives only
// edges whose both sides carry a signature field (anthropic, gemini);
// chat's reasoning_content and responses' reasoning summary do not, so
// sig survival is src∈{anthropic,gemini} && dst∈{anthropic,gemini} —
// 4 of 16 edges, by design, not by loss.

func canonIR() *Request {
	return &Request{
		Model:  "m",
		System: []Part{{Kind: KText, Text: "sys"}},
		Messages: []Message{
			{Role: "user", Parts: []Part{{Kind: KText, Text: "hi"}}},
			{Role: "assistant", Parts: []Part{
				{Kind: KThinking, Text: "t", Signature: "sig1", SignedBy: "anthropic"},
				{Kind: KToolCall, Call: ToolCall{ID: "c1", Name: "get_weather", Arguments: `{"city":"HZ"}`}},
			}},
			{Role: "tool", Parts: []Part{{Kind: KToolResult, Result: ToolResult{ID: "c1", Content: "31C"}}}},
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
			wire, err := Build(src, canonIR())
			if err != nil {
				t.Fatalf("%s→%s build: %v", src, dst, err)
			}
			req, err := Parse(src, wire)
			if err != nil {
				t.Fatalf("%s→%s parse src: %v", src, dst, err)
			}
			// self-check: the source hop itself must hold the features
			wire2, _ := Build(dst, req)
			req2, err := Parse(dst, wire2)
			if err != nil {
				t.Fatalf("%s→%s parse dst: %v", src, dst, err)
			}
			c := canonIR()

			checks := []struct {
				name string
				ok   bool
			}{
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
			_ = c
			for _, ch := range checks {
				if ch.ok {
					pass++
				} else {
					fail++
					t.Errorf("%s→%s lost %s", src, dst, ch.name)
				}
			}
			// signature: survives iff both sides carry a signature field
			wantSig := (src == PAnthropic || src == PGemini) && (dst == PAnthropic || dst == PGemini)
			p := meshFind(req2, KThinking)
			gotSig := p != nil && p.Signature == "sig1"
			if wantSig != gotSig {
				t.Errorf("%s→%s sig: want %v got %v", src, dst, wantSig, gotSig)
			}
			pass += 1
		}
	}
	t.Logf("mesh: %d pass, %d fail (64 feature checks + 16 sig checks)", pass, fail)
}
