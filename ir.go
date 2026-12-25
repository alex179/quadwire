package quadwire

import (
	"encoding/json"
	"strings"
)

// The IR: four wire protocols, one middle representation. Every protocol
// parses into the IR and renders out of it; each protocol is a parse, a
// build, a stream decoder/encoder, and a whole-reply decoder/encoder.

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
	KMedia
	KServerBlock
)

// MediaPart represents non-image multimodal content: document/PDF, audio, or video.
type MediaPart struct {
	MediaType string // "document" | "audio" | "video"
	MimeType  string // e.g. application/pdf, audio/wav, video/mp4
	Data      string // base64 inline data
	URL       string // remote URL or fileUri
	FileID    string // provider-uploaded file_id
	Filename  string // optional title/filename
	FPS       *int   // optional video frame rate (Doubao/Qwen)
}

// ImagePart represents an inline base64 image or remote image URL.
type ImagePart struct {
	URL      string // https://... or data:<mime>;base64,...
	MimeType string // e.g. image/png, image/jpeg
	Data     string // raw base64 payload when inline
	Detail   string // optional: auto | low | high
}

// DataURI formats an inline ImagePart as a data URI or returns URL directly.
func (img *ImagePart) DataURI() string {
	if img == nil {
		return ""
	}
	if img.Data != "" {
		mime := img.MimeType
		if mime == "" {
			mime = "image/png"
		}
		return "data:" + mime + ";base64," + img.Data
	}
	return img.URL
}

func parseImageURL(u, detail string) *ImagePart {
	if strings.HasPrefix(u, "data:") {
		if comma := strings.IndexByte(u, ','); comma > 5 {
			meta := u[5:comma]
			if strings.HasSuffix(meta, ";base64") {
				mime := strings.TrimSuffix(meta, ";base64")
				if mime == "" {
					mime = "image/png"
				}
				return &ImagePart{
					URL:      u,
					MimeType: mime,
					Data:     u[comma+1:],
					Detail:   detail,
				}
			}
		}
	}
	return &ImagePart{URL: u, Detail: detail}
}

// ToolCall is a call the assistant made: id, name, raw-JSON arguments.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // raw JSON
}

// ToolResult is a tool answer: the call id, optional function name, error flag, and content.
type ToolResult struct {
	ID      string
	Name    string
	Content string
	IsError bool
}

// Part is one piece of a message: text, thought, tool call, tool
// result, image, or an opaque sealed block. Signature/SignedBy record who
// signed a thinking Part; Sealed/SealedBy record an opaque replay block.
type Part struct {
	Kind             Kind
	Text             string
	Thought          bool
	Signature        string
	SignedBy         string // which API signed a thinking Part
	Sealed           bool   // redacted_thinking / server tool: opaque, replayed as-is
	SealedBy         string
	EncryptedContent string          // Responses API encrypted reasoning content
	ServerType       string          // builtin server tool/citation kind (e.g. "web_search", "server_tool_use")
	ServerRaw        json.RawMessage // raw server block JSON for lossless same-vendor replay
	Call             ToolCall
	Result           ToolResult
	Image            *ImagePart
	Media            *MediaPart
	Images           []string
	CacheControl     json.RawMessage
}

// Message is one turn: a role and its parts.
type Message struct {
	Role  string // user | assistant | system | tool
	Parts []Part
}

// Tool is a callable declaration or vendor built-in tool.
type Tool struct {
	Type         string // "" or "function" for custom functions; "web_search", "code_interpreter", etc.
	Name         string
	Description  string
	Schema       json.RawMessage
	Vendor       string          // source protocol (PChat, PAnthropic, PGemini, PResponses)
	Raw          json.RawMessage // raw vendor declaration for lossless same-vendor replay
	CacheControl json.RawMessage
}

// AudioOutputConfig configures audio synthesis output (voice and container format).
type AudioOutputConfig struct {
	Voice  string `json:"voice,omitempty"`
	Format string `json:"format,omitempty"`
}

// Request is the IR: a parsed request from any protocol.
type Request struct {
	Model              string
	Dialect            string // target vendor dialect (e.g. deepseek, qwen, doubao, minimax)
	Reasoning          string // reasoning_effort / thinking level
	ThinkingEnabled    *bool  // explicit on/off toggle (e.g. DeepSeek/Qwen/Doubao thinking)
	ThinkingBudget     int
	System             []Part
	Messages           []Message
	Tools              []Tool
	ToolChoice         any
	Stop               json.RawMessage
	ResponseFormat     json.RawMessage
	OutputFormat       json.RawMessage
	Metadata           json.RawMessage
	ResponseSchema     json.RawMessage
	ServiceTier        string
	CacheKey           string
	Speed              string
	Truncation         string
	TextVerbosity      string
	ReasoningSummary   string
	ThinkingLevel      string
	ResponseMimeType   string
	IncludeThoughts    bool
	Temperature        *float64
	TopP               *float64
	TopK               *int
	ParallelToolCalls  *bool
	Seed               *int
	PresencePenalty    *float64
	FrequencyPenalty   *float64
	Logprobs           *bool
	TopLogprobs        *int
	N                  *int
	Modalities         []string
	AudioOutput        *AudioOutputConfig
	AnthropicBetas     []string
	Background         *bool
	Conversation       string
	Include            []string
	MaxToolCalls       *int
	PromptTemplate     json.RawMessage
	MCPServers         json.RawMessage
	Container          string
	ContextManagement  json.RawMessage
	MediaResolution    string
	SpeechConfig       json.RawMessage
	RetrievalConfig    json.RawMessage
	Prediction         json.RawMessage
	WebSearchOptions   json.RawMessage
	LogitBias          json.RawMessage
	GuardrailConfig    json.RawMessage
	User               string
	PreviousResponseID string
	Store              *bool
	SafetySettings     json.RawMessage
	CachedContent      string
	Stream             bool
	MaxTokens          int
}

// Delta is one stream step: a decoded wire frame reduced to what the IR
// keeps, so any decoder can feed any encoder.
type Delta struct {
	Kind           Kind
	Text           string
	SignatureDelta string
	SignedBy       string
	ServerType     string
	ServerRaw      json.RawMessage
	ToolIndex      int
	ToolID         string
	ToolName       string
	ArgsDelta      string
	Finish         string
	Usage          *Usage
	Done           bool
	rawJSON        []byte // quoted JSON string slice fast path in TranslateStream
}

// Usage is the union of the four protocols' usage fields with the
// wire-evidence fields indicating source protocol and whether usage was
// counted from the wire.
type Usage struct {
	Prompt      int
	Completion  int
	CachedRead  int
	CachedWrite int
	Reasoning   int
	Protocol    string
	Served      string
	Counted     bool
}

// RespChoice represents one choice when n > 1 is requested on Chat.
type RespChoice struct {
	Index    int
	Text     string
	Thinking string
	Refusal  string
	Finish   string
	Calls    []ToolCall
}

// RespAudio represents synthesized audio returned on Chat message.audio.
type RespAudio struct {
	ID         string `json:"id,omitempty"`
	Data       string `json:"data,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"`
}

// Resp is a whole (non-stream) reply in IR terms.
type Resp struct {
	Text         string
	Thinking     string
	Refusal      string
	Calls        []ToolCall
	Choices      []RespChoice
	ServerBlocks []Part
	Annotations  json.RawMessage
	Audio        *RespAudio
	Logprobs     json.RawMessage
	Usage        Usage
	Finish       string
}

// The five wire protocols.
const (
	PChat      = "chat"
	PAnthropic = "anthropic"
	PGemini    = "gemini"
	PResponses = "responses"
	PBedrock   = "bedrock"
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
	case (strings.HasPrefix(p, "/v1beta/") || strings.HasPrefix(p, "/v1/")) &&
		(strings.HasSuffix(p, ":generateContent") || strings.HasSuffix(p, ":streamGenerateContent")):
		return PGemini
	case strings.Contains(p, "/model/") && (strings.HasSuffix(p, "/converse") || strings.HasSuffix(p, "/converse-stream")):
		return PBedrock
	}
	return ""
}

func modelFromBedrockPath(p string) string {
	idx := strings.Index(p, "/model/")
	if idx < 0 {
		return ""
	}
	rest := p[idx+len("/model/"):]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return rest[:slash]
	}
	return rest
}

func isGeminiStreamPath(p string) bool {
	return strings.HasSuffix(p, ":streamGenerateContent")
}

func modelFromGeminiPath(p string) string {
	idx := strings.Index(p, "/models/")
	if idx < 0 {
		return ""
	}
	rest := p[idx+len("/models/"):]
	if colon := strings.IndexByte(rest, ':'); colon >= 0 {
		return rest[:colon]
	}
	return rest
}
