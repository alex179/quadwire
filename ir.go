package quadwire

import "encoding/json"

// The IR: four wire protocols, one middle. magpie's ir.go:51 Part /
// ir.go:218 Request / ir.go:692 Usage are the full form (ten Kind, TTL
// family, SignedBy/SealedBy, wire-evidence bools); this is the same shape
// with the quirk layer left out, which is the point: parse into the IR,
// render out of it, and a protocol is a parse + a build + a stream + a
// terminal rule.

// Kind is an IR part kind.
type Kind int

// The part kinds: the IR vocabulary every protocol parses into and
// renders out of.
const (
	KText Kind = iota
	KThinking
	KToolCall
	KToolResult
	KImage
	KServerBlock
)

// ToolCall is a call the assistant made: id, name, raw-JSON arguments.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON
}

// ToolResult is a tool answer: the call id and its content.
type ToolResult struct {
	ID      string
	Content string
}

// Part is one piece of a message: text, thought, tool call, tool
// result, image or an opaque sealed block. Signature/SignedBy record who
// signed a thinking Part; Sealed/SealedBy an opaque replay.
type Part struct {
	Kind      Kind
	Text      string
	Thought   bool
	Signature string
	SignedBy  string // which API signed a thinking Part
	Sealed    bool   // redacted_thinking / server tool: opaque, replayed as-is
	SealedBy  string
	Call      ToolCall
	Result    ToolResult
	Images    []string
}

// Message is one turn: a role and its parts.
type Message struct {
	Role  string // user | assistant | system | tool
	Parts []Part
}

// Tool is a callable declaration: name, description, raw-JSON schema.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Request is the IR: a parsed request from any protocol.
type Request struct {
	Model             string
	Reasoning         string // reasoning_effort / thinking level
	ThinkingBudget    int
	System            []Part
	Messages          []Message
	Tools             []Tool
	ToolChoice        any
	Stop              json.RawMessage
	ResponseFormat    json.RawMessage
	OutputFormat      json.RawMessage
	Metadata          json.RawMessage
	ResponseSchema    json.RawMessage
	ServiceTier       string
	CacheKey          string
	Speed             string
	Truncation        string
	TextVerbosity     string
	ReasoningSummary  string
	ThinkingLevel     string
	ResponseMimeType  string
	IncludeThoughts   bool
	Temperature       *float64
	TopP              *float64
	TopK              *int
	ParallelToolCalls *bool
	Stream            bool
	MaxTokens         int
}

// Delta is one stream step: a decoded wire frame reduced to what the IR
// keeps, so any decoder can feed any encoder.
// Delta is one stream step: a decoded wire frame reduced to what the
// IR keeps, so any decoder can feed any encoder.
type Delta struct {
	Kind      Kind
	Text      string
	ToolIndex int
	ToolID    string
	ToolName  string
	ArgsDelta string
	Finish    string
	Usage     *Usage
	Done      bool
}

// Usage is the union of the four protocols' usage fields with the
// wire-evidence bools magpie's ir.go:692 carries: usage out of a stream
// is evidence, not arithmetic.
type Usage struct {
	Prompt      int
	Completion  int
	CachedRead  int
	CachedWrite int
	Reasoning   int
	Protocol    string // source wire, magpie ir.go:692 wire-evidence
	Served      string
	Counted     bool
}

// Resp is a whole (non-stream) reply in IR terms.
type Resp struct {
	Text     string
	Thinking string
	Calls    []ToolCall
	Usage    Usage
	Finish   string
}

// The four wire protocols.
const (
	PChat      = "chat"
	PAnthropic = "anthropic"
	PGemini    = "gemini"
	PResponses = "responses"
)

// ProtoOfPath names the protocol a request path speaks.
func ProtoOfPath(p string) string {
	switch {
	case p == "/v1/chat/completions":
		return PChat
	case p == "/v1/messages":
		return PAnthropic
	case p == "/v1/responses":
		return PResponses
	case len(p) > 16 && p[:8] == "/v1beta/" && (endsWith(p, ":generateContent") || endsWith(p, ":streamGenerateContent")):
		return PGemini
	}
	return ""
}

func endsWith(s, suf string) bool {
	return len(s) >= len(suf) && s[len(s)-len(suf):] == suf
}
