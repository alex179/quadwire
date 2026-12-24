package quadwire

import "testing"

// FuzzParseRoundtrip is the open-source gate on the parse surface: an
// external consumer points garbage at Parse first. Any of the four
// protocols must either refuse it or survive a full round trip, and the
// sniffer must never panic on bytes that never passed a parse.
func FuzzParseRoundtrip(f *testing.F) {
	f.Add([]byte(chatToolWire))
	f.Add([]byte(`{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"c1","name":"w","input":{"a":1}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"31C"}]}]}`))
	f.Add([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"text":"t","thought":true},{"functionCall":{"id":"c1","name":"w","args":{"a":1}}}]}],"tools":[{"functionDeclarations":[{"name":"w"}]}],"generationConfig":{"maxOutputTokens":64}}`))
	f.Add([]byte(`{"model":"m","instructions":"sys","input":[{"type":"message","role":"user","content":"hi"},{"type":"function_call","call_id":"c1","name":"w","arguments":"{}"}],"tools":[{"type":"function","name":"w"}]}`))
	f.Add([]byte(""))
	f.Add([]byte("data: [DONE]\n\n"))
	f.Add([]byte(`{"model":`))
	f.Add([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}]}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		for _, proto := range []string{PChat, PAnthropic, PGemini, PResponses} {
			req, err := Parse(proto, data)
			if err != nil {
				continue // refused is a valid answer to garbage
			}
			out, err := Build(proto, req)
			if err != nil {
				t.Fatalf("%s: build after parse: %v", proto, err)
			}
			if _, err := Parse(proto, out); err != nil {
				t.Fatalf("%s: reparse after build: %v", proto, err)
			}
		}
		for _, proto := range []string{PChat, PAnthropic, PGemini, PResponses} {
			_ = Sniff(proto, data) // never panic on bytes
		}
	})
}
