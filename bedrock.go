package quadwire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// BedrockAuth holds AWS IAM credentials and region for SigV4 signing against
// Amazon Bedrock Runtime endpoints.
type BedrockAuth struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Region          string
	Service         string // defaults to "bedrock"
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

// signAWSv4 signs req in place using AWS Signature Version 4 (HMAC-SHA256).
func signAWSv4(req *http.Request, payload []byte, auth BedrockAuth, now time.Time) {
	if auth.AccessKeyID == "" || auth.SecretAccessKey == "" {
		return
	}
	region := auth.Region
	if region == "" {
		region = "us-east-1"
	}
	service := auth.Service
	if service == "" {
		service = "bedrock"
	}
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(payload)

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if auth.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", auth.SessionToken)
	}
	host := req.Host
	if host == "" && req.URL != nil {
		host = req.URL.Host
	}

	canonicalURI := "/"
	canonicalQuery := ""
	if req.URL != nil {
		if req.URL.EscapedPath() != "" {
			canonicalURI = req.URL.EscapedPath()
		}
		if req.URL.RawQuery != "" {
			q := req.URL.Query()
			keys := make([]string, 0, len(q))
			for k := range q {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var parts []string
			for _, k := range keys {
				vals := append([]string(nil), q[k]...)
				sort.Strings(vals)
				for _, v := range vals {
					parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
				}
			}
			canonicalQuery = strings.Join(parts, "&")
		}
	}

	signedHeaderMap := map[string]string{
		"host":                 strings.TrimSpace(host),
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if auth.SessionToken != "" {
		signedHeaderMap["x-amz-security-token"] = auth.SessionToken
	}
	headerKeys := make([]string, 0, len(signedHeaderMap))
	for k := range signedHeaderMap {
		headerKeys = append(headerKeys, k)
	}
	sort.Strings(headerKeys)

	var canonHdrs strings.Builder
	for _, k := range headerKeys {
		canonHdrs.WriteString(k)
		canonHdrs.WriteByte(':')
		canonHdrs.WriteString(signedHeaderMap[k])
		canonHdrs.WriteByte('\n')
	}
	signedHeadersStr := strings.Join(headerKeys, ";")

	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonHdrs.String(),
		signedHeadersStr,
		payloadHash,
	}, "\n")

	scope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))

	kDate := hmacSHA256([]byte("AWS4"+auth.SecretAccessKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	req.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential="+auth.AccessKeyID+"/"+scope+
			", SignedHeaders="+signedHeadersStr+
			", Signature="+signature)
}

// ---------------------------------------------------------------------------
// AWS Binary EventStream codec (application/vnd.amazon.eventstream)
// ---------------------------------------------------------------------------

type eventStreamFrame struct {
	Headers map[string]string
	Payload []byte
}

func appendEventStreamHeader(b []byte, name, val string) []byte {
	b = append(b, byte(len(name)))
	b = append(b, name...)
	b = append(b, 7) // string value type
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(val)))
	b = append(b, l[:]...)
	return append(b, val...)
}

func encodeEventStreamFrame(eventType string, payload []byte) []byte {
	var hdrs []byte
	hdrs = appendEventStreamHeader(hdrs, ":message-type", "event")
	hdrs = appendEventStreamHeader(hdrs, ":content-type", "application/json")
	if eventType != "" {
		hdrs = appendEventStreamHeader(hdrs, ":event-type", eventType)
	}
	totalLen := uint32(12 + len(hdrs) + len(payload) + 4)
	headersLen := uint32(len(hdrs))

	out := make([]byte, 0, totalLen)
	var pre [8]byte
	binary.BigEndian.PutUint32(pre[0:4], totalLen)
	binary.BigEndian.PutUint32(pre[4:8], headersLen)
	out = append(out, pre[:]...)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(out[:8]))
	out = append(out, crcBuf[:]...)
	out = append(out, hdrs...)
	out = append(out, payload...)
	binary.BigEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(out))
	out = append(out, crcBuf[:]...)
	return out
}

func readEventStreamFrameInto(r io.Reader, scratch []byte) (eventType string, payload []byte, nextScratch []byte, err error) {
	var prelude [12]byte
	if _, err = io.ReadFull(r, prelude[:]); err != nil {
		return "", nil, scratch, err
	}
	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	preludeCRC := binary.BigEndian.Uint32(prelude[8:12])
	if crc32.ChecksumIEEE(prelude[:8]) != preludeCRC {
		return "", nil, scratch, errors.New("quadwire: bedrock eventstream prelude CRC mismatch")
	}
	if totalLen < 16 || totalLen > 16<<20 || headersLen > totalLen-16 {
		return "", nil, scratch, errors.New("quadwire: bedrock eventstream invalid frame length")
	}
	need := int(totalLen) - 12
	if cap(scratch) < need {
		scratch = make([]byte, need)
	} else {
		scratch = scratch[:need]
	}
	if _, err = io.ReadFull(r, scratch); err != nil {
		return "", nil, scratch, err
	}
	msgCRC := binary.BigEndian.Uint32(scratch[len(scratch)-4:])
	h := crc32.NewIEEE()
	_, _ = h.Write(prelude[:])
	_, _ = h.Write(scratch[:len(scratch)-4])
	if h.Sum32() != msgCRC {
		return "", nil, scratch, errors.New("quadwire: bedrock eventstream message CRC mismatch")
	}

	hdrBytes := scratch[:headersLen]
	payload = scratch[headersLen : len(scratch)-4]
	off := 0
	for off < len(hdrBytes) {
		nlen := int(hdrBytes[off])
		off++
		if off+nlen >= len(hdrBytes) {
			break
		}
		nameBytes := hdrBytes[off : off+nlen]
		off += nlen
		vtype := hdrBytes[off]
		off++
		switch vtype {
		case 7: // string
			if off+2 > len(hdrBytes) {
				off = len(hdrBytes)
				break
			}
			vlen := int(binary.BigEndian.Uint16(hdrBytes[off : off+2]))
			off += 2
			if off+vlen > len(hdrBytes) {
				off = len(hdrBytes)
				break
			}
			if string(nameBytes) == ":event-type" {
				val := hdrBytes[off : off+vlen]
				switch string(val) {
				case "contentBlockDelta":
					eventType = "contentBlockDelta"
				case "messageStart":
					eventType = "messageStart"
				case "messageStop":
					eventType = "messageStop"
				case "metadata":
					eventType = "metadata"
				case "contentBlockStart":
					eventType = "contentBlockStart"
				case "contentBlockStop":
					eventType = "contentBlockStop"
				default:
					eventType = string(val)
				}
			}
			off += vlen
		case 0, 1:
		case 2:
			off++
		case 3:
			off += 2
		case 4:
			off += 4
		case 5, 8:
			off += 8
		case 9:
			off += 16
		case 6:
			if off+2 <= len(hdrBytes) {
				off += 2 + int(binary.BigEndian.Uint16(hdrBytes[off:off+2]))
			} else {
				off = len(hdrBytes)
			}
		default:
			off = len(hdrBytes)
		}
	}
	return eventType, payload, scratch, nil
}

func readEventStreamFrame(r io.Reader) (*eventStreamFrame, error) {
	var prelude [12]byte
	if _, err := io.ReadFull(r, prelude[:]); err != nil {
		return nil, err
	}
	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	preludeCRC := binary.BigEndian.Uint32(prelude[8:12])
	if crc32.ChecksumIEEE(prelude[:8]) != preludeCRC {
		return nil, errors.New("quadwire: bedrock eventstream prelude CRC mismatch")
	}
	if totalLen < 16 || totalLen > 16<<20 || headersLen > totalLen-16 {
		return nil, errors.New("quadwire: bedrock eventstream invalid frame length")
	}
	rest := make([]byte, int(totalLen)-12)
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	msgCRC := binary.BigEndian.Uint32(rest[len(rest)-4:])
	h := crc32.NewIEEE()
	_, _ = h.Write(prelude[:])
	_, _ = h.Write(rest[:len(rest)-4])
	if h.Sum32() != msgCRC {
		return nil, errors.New("quadwire: bedrock eventstream message CRC mismatch")
	}

	hdrBytes := rest[:headersLen]
	payload := rest[headersLen : len(rest)-4]
	hdrs := make(map[string]string, 4)
	off := 0
	for off < len(hdrBytes) {
		nlen := int(hdrBytes[off])
		off++
		if off+nlen >= len(hdrBytes) {
			break
		}
		name := string(hdrBytes[off : off+nlen])
		off += nlen
		vtype := hdrBytes[off]
		off++
		switch vtype {
		case 7: // string
			if off+2 > len(hdrBytes) {
				off = len(hdrBytes)
				break
			}
			vlen := int(binary.BigEndian.Uint16(hdrBytes[off : off+2]))
			off += 2
			if off+vlen > len(hdrBytes) {
				off = len(hdrBytes)
				break
			}
			hdrs[name] = string(hdrBytes[off : off+vlen])
			off += vlen
		case 0, 1: // bool true/false
		case 2:
			off++
		case 3:
			off += 2
		case 4:
			off += 4
		case 5, 8:
			off += 8
		case 9:
			off += 16
		case 6: // bytes
			if off+2 <= len(hdrBytes) {
				off += 2 + int(binary.BigEndian.Uint16(hdrBytes[off:off+2]))
			} else {
				off = len(hdrBytes)
			}
		default:
			off = len(hdrBytes)
		}
	}
	return &eventStreamFrame{Headers: hdrs, Payload: payload}, nil
}

// ---------------------------------------------------------------------------
// Bedrock Converse wire codec (Parse / Build / DecodeWhole / EncodeWhole / Stream)
// ---------------------------------------------------------------------------

type brSource struct {
	Bytes string `json:"bytes,omitempty"`
}

type brMedia struct {
	Format string   `json:"format,omitempty"`
	Name   string   `json:"name,omitempty"`
	Source brSource `json:"source"`
}

type brToolUse struct {
	ToolUseID string          `json:"toolUseId,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}

type brToolResultContent struct {
	Text string          `json:"text,omitempty"`
	JSON json.RawMessage `json:"json,omitempty"`
}

type brToolResult struct {
	ToolUseID string                `json:"toolUseId,omitempty"`
	Content   []brToolResultContent `json:"content,omitempty"`
	Status    string                `json:"status,omitempty"`
}

type brReasoningBlock struct {
	ReasoningText *struct {
		Text      string `json:"text,omitempty"`
		Signature string `json:"signature,omitempty"`
	} `json:"reasoningText,omitempty"`
}

type brBlock struct {
	Text             string            `json:"text,omitempty"`
	Image            *brMedia          `json:"image,omitempty"`
	Document         *brMedia          `json:"document,omitempty"`
	ToolUse          *brToolUse        `json:"toolUse,omitempty"`
	ToolResult       *brToolResult     `json:"toolResult,omitempty"`
	ReasoningContent *brReasoningBlock `json:"reasoningContent,omitempty"`
	CachePoint       json.RawMessage   `json:"cachePoint,omitempty"`
}

type brMsg struct {
	Role    string    `json:"role"`
	Content []brBlock `json:"content"`
}

type brSysBlock struct {
	Text       string          `json:"text,omitempty"`
	CachePoint json.RawMessage `json:"cachePoint,omitempty"`
}

type brToolSpec struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema struct {
		JSON json.RawMessage `json:"json"`
	} `json:"inputSchema"`
}

type brTool struct {
	ToolSpec   *brToolSpec     `json:"toolSpec,omitempty"`
	CachePoint json.RawMessage `json:"cachePoint,omitempty"`
}

type brInferenceCfg struct {
	MaxTokens     *int     `json:"maxTokens,omitempty"`
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"topP,omitempty"`
	StopSequences []string `json:"stopSequences,omitempty"`
}

type brReq struct {
	ModelID          string          `json:"modelId,omitempty"`
	Messages         []brMsg         `json:"messages"`
	System           []brSysBlock    `json:"system,omitempty"`
	InferenceConfig  *brInferenceCfg `json:"inferenceConfig,omitempty"`
	ToolConfig       *struct {
		Tools      []brTool `json:"tools,omitempty"`
		ToolChoice any      `json:"toolChoice,omitempty"`
	} `json:"toolConfig,omitempty"`
	GuardrailConfig json.RawMessage `json:"guardrailConfig,omitempty"`
	AdditionalFields json.RawMessage `json:"additionalModelRequestFields,omitempty"`
}

func parseBedrock(body []byte) (*Request, error) {
	var r brReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{
		Model:           r.ModelID,
		GuardrailConfig: r.GuardrailConfig,
	}
	if r.InferenceConfig != nil {
		if r.InferenceConfig.MaxTokens != nil {
			req.MaxTokens = *r.InferenceConfig.MaxTokens
		}
		req.Temperature = r.InferenceConfig.Temperature
		req.TopP = r.InferenceConfig.TopP
		if len(r.InferenceConfig.StopSequences) > 0 {
			req.Stop, _ = json.Marshal(r.InferenceConfig.StopSequences)
		}
	}
	for _, sb := range r.System {
		if sb.Text != "" {
			req.System = append(req.System, Part{Kind: KText, Text: sb.Text, CacheControl: sb.CachePoint})
		}
	}
	if r.ToolConfig != nil {
		for _, t := range r.ToolConfig.Tools {
			if t.ToolSpec != nil {
				req.Tools = append(req.Tools, Tool{
					Type:        "function",
					Name:        t.ToolSpec.Name,
					Description: t.ToolSpec.Description,
					Schema:      t.ToolSpec.InputSchema.JSON,
					Vendor:      PBedrock,
				})
			}
		}
		req.ToolChoice = parseBedrockToolChoice(r.ToolConfig.ToolChoice)
	}
	for _, m := range r.Messages {
		msg := Message{Role: m.Role, Parts: make([]Part, 0, len(m.Content))}
		for _, b := range m.Content {
			switch {
			case b.Text != "":
				msg.Parts = append(msg.Parts, Part{Kind: KText, Text: b.Text})
			case b.Image != nil && b.Image.Source.Bytes != "":
				fmtName := b.Image.Format
				if fmtName == "" {
					fmtName = "png"
				}
				msg.Parts = append(msg.Parts, Part{
					Kind:  KImage,
					Image: &ImagePart{MimeType: "image/" + fmtName, Data: b.Image.Source.Bytes},
				})
			case b.Document != nil && b.Document.Source.Bytes != "":
				fmtName := b.Document.Format
				if fmtName == "" {
					fmtName = "pdf"
				}
				msg.Parts = append(msg.Parts, Part{
					Kind: KMedia,
					Media: &MediaPart{
						MediaType: "document",
						MimeType:  "application/" + fmtName,
						Data:      b.Document.Source.Bytes,
						Filename:  b.Document.Name,
					},
				})
			case b.ReasoningContent != nil && b.ReasoningContent.ReasoningText != nil:
				msg.Parts = append(msg.Parts, Part{
					Kind:      KThinking,
					Text:      b.ReasoningContent.ReasoningText.Text,
					Signature: b.ReasoningContent.ReasoningText.Signature,
					SignedBy:  PBedrock,
				})
			case b.ToolUse != nil:
				args := "{}"
				if len(b.ToolUse.Input) > 0 {
					args = string(b.ToolUse.Input)
				}
				msg.Parts = append(msg.Parts, Part{
					Kind: KToolCall,
					Call: ToolCall{ID: b.ToolUse.ToolUseID, Name: b.ToolUse.Name, Arguments: args},
				})
			case b.ToolResult != nil:
				var sb strings.Builder
				for _, c := range b.ToolResult.Content {
					if c.Text != "" {
						sb.WriteString(c.Text)
					} else if len(c.JSON) > 0 {
						sb.Write(c.JSON)
					}
				}
				msg.Parts = append(msg.Parts, Part{
					Kind: KToolResult,
					Result: ToolResult{
						ID:      b.ToolResult.ToolUseID,
						Content: sb.String(),
						IsError: strings.EqualFold(b.ToolResult.Status, "error"),
					},
				})
			}
		}
		if len(msg.Parts) > 0 {
			req.Messages = append(req.Messages, msg)
		}
	}
	return req, nil
}

func parseBedrockToolChoice(raw any) any {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := m["auto"]; ok {
		return "auto"
	}
	if _, ok := m["any"]; ok {
		return "required"
	}
	if toolMap, ok := m["tool"].(map[string]any); ok {
		if name, _ := toolMap["name"].(string); name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return nil
}

func buildBedrockToolChoice(tc any) any {
	switch v := tc.(type) {
	case string:
		switch strings.ToLower(v) {
		case "auto", "":
			return map[string]any{"auto": struct{}{}}
		case "any", "required":
			return map[string]any{"any": struct{}{}}
		case "none":
			return nil
		default:
			return map[string]any{"tool": map[string]any{"name": v}}
		}
	case map[string]any:
		if fn, ok := v["function"].(map[string]any); ok {
			if n, _ := fn["name"].(string); n != "" {
				return map[string]any{"tool": map[string]any{"name": n}}
			}
		}
		if n, _ := v["name"].(string); n != "" {
			return map[string]any{"tool": map[string]any{"name": n}}
		}
		if t, _ := v["type"].(string); t != "" {
			return buildBedrockToolChoice(t)
		}
	}
	return nil
}

func buildBedrock(r *Request) ([]byte, error) {
	var out brReq
	for _, p := range r.System {
		if p.Kind == KText && p.Text != "" {
			out.System = append(out.System, brSysBlock{Text: p.Text})
			if len(bytes.TrimSpace(p.CacheControl)) > 0 {
				out.System = append(out.System, brSysBlock{CachePoint: json.RawMessage(`{"type":"default"}`)})
			}
		}
	}
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			for _, p := range m.Parts {
				if p.Kind == KText && p.Text != "" {
					out.System = append(out.System, brSysBlock{Text: p.Text})
				}
			}
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "assistant"
		}
		var blocks []brBlock
		for _, p := range m.Parts {
			switch p.Kind {
			case KText:
				if p.Text != "" {
					blocks = append(blocks, brBlock{Text: p.Text})
				}
			case KImage:
				if p.Image != nil && p.Image.Data != "" {
					fmtName := strings.TrimPrefix(strings.ToLower(p.Image.MimeType), "image/")
					if fmtName == "" || fmtName == "jpg" {
						if fmtName == "" {
							fmtName = "png"
						} else {
							fmtName = "jpeg"
						}
					}
					blocks = append(blocks, brBlock{Image: &brMedia{Format: fmtName, Source: brSource{Bytes: p.Image.Data}}})
				}
			case KMedia:
				if p.Media != nil && p.Media.Data != "" && (p.Media.MediaType == "document" || strings.Contains(strings.ToLower(p.Media.MimeType), "pdf")) {
					name := p.Media.Filename
					if name == "" {
						name = "document"
					}
					blocks = append(blocks, brBlock{Document: &brMedia{Format: "pdf", Name: name, Source: brSource{Bytes: p.Media.Data}}})
				}
			case KThinking:
				if p.Text != "" {
					sig := ""
					if p.SignedBy == "" || p.SignedBy == PBedrock {
						sig = p.Signature
					}
					blocks = append(blocks, brBlock{
						ReasoningContent: &brReasoningBlock{
							ReasoningText: &struct {
								Text      string `json:"text,omitempty"`
								Signature string `json:"signature,omitempty"`
							}{Text: p.Text, Signature: sig},
						},
					})
				}
			case KToolCall:
				blocks = append(blocks, brBlock{
					ToolUse: &brToolUse{
						ToolUseID: p.Call.ID,
						Name:      p.Call.Name,
						Input:     validJSONObject(p.Call.Arguments),
					},
				})
			case KToolResult:
				st := ""
				if p.Result.IsError {
					st = "error"
				}
				blocks = append(blocks, brBlock{
					ToolResult: &brToolResult{
						ToolUseID: p.Result.ID,
						Status:    st,
						Content:   []brToolResultContent{{Text: p.Result.Content}},
					},
				})
			}
			if len(bytes.TrimSpace(p.CacheControl)) > 0 {
				blocks = append(blocks, brBlock{CachePoint: json.RawMessage(`{"type":"default"}`)})
			}
		}
		if len(blocks) > 0 {
			if n := len(out.Messages); n > 0 && out.Messages[n-1].Role == role {
				out.Messages[n-1].Content = append(out.Messages[n-1].Content, blocks...)
			} else {
				out.Messages = append(out.Messages, brMsg{Role: role, Content: blocks})
			}
		}
	}

	var stopSeqs []string
	if len(r.Stop) > 0 {
		var single string
		if json.Unmarshal(r.Stop, &single) == nil && single != "" {
			stopSeqs = []string{single}
		} else {
			_ = json.Unmarshal(r.Stop, &stopSeqs)
		}
	}
	if r.MaxTokens > 0 || r.Temperature != nil || r.TopP != nil || len(stopSeqs) > 0 {
		inf := &brInferenceCfg{
			Temperature:   r.Temperature,
			TopP:          r.TopP,
			StopSequences: stopSeqs,
		}
		if r.MaxTokens > 0 {
			mt := r.MaxTokens
			inf.MaxTokens = &mt
		}
		out.InferenceConfig = inf
	}

	var brTools []brTool
	for _, t := range r.Tools {
		if t.Type == "" || t.Type == "function" {
			var bt brTool
			bt.ToolSpec = &brToolSpec{Name: t.Name, Description: t.Description}
			sc := bytes.TrimSpace(t.Schema)
			if len(sc) == 0 || !json.Valid(sc) {
				sc = []byte(`{"type":"object","properties":{}}`)
			}
			bt.ToolSpec.InputSchema.JSON = sc
			brTools = append(brTools, bt)
			if len(bytes.TrimSpace(t.CacheControl)) > 0 {
				brTools = append(brTools, brTool{CachePoint: json.RawMessage(`{"type":"default"}`)})
			}
		}
	}
	if len(brTools) > 0 {
		out.ToolConfig = &struct {
			Tools      []brTool `json:"tools,omitempty"`
			ToolChoice any      `json:"toolChoice,omitempty"`
		}{Tools: brTools}
		if r.ToolChoice != nil {
			out.ToolConfig.ToolChoice = buildBedrockToolChoice(r.ToolChoice)
		}
	}
	out.GuardrailConfig = r.GuardrailConfig

	budget := r.ThinkingBudget
	if budget <= 0 && r.Reasoning != "" {
		budget = effortToBudget(r.Reasoning)
	}
	if budget > 0 {
		out.AdditionalFields = mustJSON(map[string]any{
			"thinking": map[string]any{"type": "enabled", "budget_tokens": budget},
		})
	}
	return json.Marshal(out)
}

type brResp struct {
	Output *struct {
		Message *brMsg `json:"message,omitempty"`
	} `json:"output,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
	Usage      *struct {
		InputTokens           int `json:"inputTokens,omitempty"`
		OutputTokens          int `json:"outputTokens,omitempty"`
		CacheReadInputTokens  int `json:"cacheReadInputTokens,omitempty"`
		CacheWriteInputTokens int `json:"cacheWriteInputTokens,omitempty"`
	} `json:"usage,omitempty"`
}

func decodeBedrockWhole(body []byte) (*Resp, error) {
	var r brResp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	resp := &Resp{Finish: normFinish(r.StopReason)}
	if r.Output != nil && r.Output.Message != nil {
		var textBuf, thinkBuf strings.Builder
		for _, b := range r.Output.Message.Content {
			if b.Text != "" {
				textBuf.WriteString(b.Text)
			}
			if b.ReasoningContent != nil && b.ReasoningContent.ReasoningText != nil {
				thinkBuf.WriteString(b.ReasoningContent.ReasoningText.Text)
			}
			if b.ToolUse != nil {
				args := "{}"
				if len(b.ToolUse.Input) > 0 {
					args = string(b.ToolUse.Input)
				}
				resp.Calls = append(resp.Calls, ToolCall{ID: b.ToolUse.ToolUseID, Name: b.ToolUse.Name, Arguments: args})
			}
		}
		resp.Text = textBuf.String()
		resp.Thinking = thinkBuf.String()
	}
	if r.Usage != nil {
		resp.Usage = Usage{
			Prompt:      r.Usage.InputTokens,
			Completion:  r.Usage.OutputTokens,
			CachedRead:  r.Usage.CacheReadInputTokens,
			CachedWrite: r.Usage.CacheWriteInputTokens,
			Protocol:    PBedrock,
			Counted:     true,
		}
	}
	return resp, nil
}

func bedrockStopOf(f string) string {
	switch f {
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

func encodeBedrockWhole(resp *Resp) ([]byte, error) {
	var blocks []brBlock
	if resp.Thinking != "" {
		blocks = append(blocks, brBlock{
			ReasoningContent: &brReasoningBlock{
				ReasoningText: &struct {
					Text      string `json:"text,omitempty"`
					Signature string `json:"signature,omitempty"`
				}{Text: resp.Thinking},
			},
		})
	}
	if resp.Text != "" {
		blocks = append(blocks, brBlock{Text: resp.Text})
	}
	for _, c := range resp.Calls {
		blocks = append(blocks, brBlock{
			ToolUse: &brToolUse{ToolUseID: c.ID, Name: c.Name, Input: validJSONObject(c.Arguments)},
		})
	}
	out := brResp{
		StopReason: bedrockStopOf(resp.Finish),
		Output: &struct {
			Message *brMsg `json:"message,omitempty"`
		}{Message: &brMsg{Role: "assistant", Content: blocks}},
	}
	if resp.Usage.Counted {
		out.Usage = &struct {
			InputTokens           int `json:"inputTokens,omitempty"`
			OutputTokens          int `json:"outputTokens,omitempty"`
			CacheReadInputTokens  int `json:"cacheReadInputTokens,omitempty"`
			CacheWriteInputTokens int `json:"cacheWriteInputTokens,omitempty"`
		}{
			InputTokens:           resp.Usage.Prompt,
			OutputTokens:          resp.Usage.Completion,
			CacheReadInputTokens:  resp.Usage.CachedRead,
			CacheWriteInputTokens: resp.Usage.CachedWrite,
		}
	}
	return json.Marshal(out)
}

type bedrockStreamDecoder struct {
	ds     []Delta
	toolAt map[int]ToolCall
}

func newBedrockStreamDecoder() streamDecoder {
	return &bedrockStreamDecoder{toolAt: map[int]ToolCall{}}
}

func (d *bedrockStreamDecoder) Feed(event string, data []byte) ([]Delta, error) {
	d.ds = d.ds[:0]
	var ev struct {
		ContentBlockIndex int `json:"contentBlockIndex"`
		Start             *struct {
			ToolUse *struct {
				ToolUseID string `json:"toolUseId"`
				Name      string `json:"name"`
			} `json:"toolUse"`
		} `json:"start"`
		Delta *struct {
			Text    string `json:"text"`
			ToolUse *struct {
				Input string `json:"input"`
			} `json:"toolUse"`
			ReasoningContent *struct {
				Text      string `json:"text"`
				Signature string `json:"signature"`
			} `json:"reasoningContent"`
		} `json:"delta"`
		StopReason string `json:"stopReason"`
		Usage      *struct {
			InputTokens           int `json:"inputTokens"`
			OutputTokens          int `json:"outputTokens"`
			CacheReadInputTokens  int `json:"cacheReadInputTokens"`
			CacheWriteInputTokens int `json:"cacheWriteInputTokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return nil, nil
	}
	if ev.Start != nil && ev.Start.ToolUse != nil {
		d.toolAt[ev.ContentBlockIndex] = ToolCall{ID: ev.Start.ToolUse.ToolUseID, Name: ev.Start.ToolUse.Name}
	}
	if ev.Delta != nil {
		if ev.Delta.Text != "" {
			d.ds = append(d.ds, Delta{Kind: KText, Text: ev.Delta.Text})
		}
		if ev.Delta.ReasoningContent != nil && (ev.Delta.ReasoningContent.Text != "" || ev.Delta.ReasoningContent.Signature != "") {
			d.ds = append(d.ds, Delta{
				Kind:           KThinking,
				Text:           ev.Delta.ReasoningContent.Text,
				SignatureDelta: ev.Delta.ReasoningContent.Signature,
				SignedBy:       PBedrock,
			})
		}
		if ev.Delta.ToolUse != nil {
			tc := d.toolAt[ev.ContentBlockIndex]
			d.ds = append(d.ds, Delta{
				Kind:      KToolCall,
				ToolIndex: ev.ContentBlockIndex,
				ToolID:    tc.ID,
				ToolName:  tc.Name,
				ArgsDelta: ev.Delta.ToolUse.Input,
			})
		}
	}
	if ev.StopReason != "" || event == "messageStop" {
		d.ds = append(d.ds, Delta{Finish: normFinish(ev.StopReason)})
	}
	if ev.Usage != nil {
		d.ds = append(d.ds, Delta{Usage: &Usage{
			Prompt:      ev.Usage.InputTokens,
			Completion:  ev.Usage.OutputTokens,
			CachedRead:  ev.Usage.CacheReadInputTokens,
			CachedWrite: ev.Usage.CacheWriteInputTokens,
			Protocol:    PBedrock,
			Counted:     true,
		}, Done: true})
	}
	return d.ds, nil
}

func (d *bedrockStreamDecoder) Flush() []Delta { return nil }

type bedrockStreamEncoder struct {
	started     bool
	openKind    Kind
	openToolIdx int
	nextBlock   int
	hasOpen     bool
	finish      string
	usage       *Usage
	finished    bool
}

func newBedrockStreamEncoder() streamEncoder { return &bedrockStreamEncoder{} }

func (e *bedrockStreamEncoder) ensureStarted() []byte {
	if e.started {
		return nil
	}
	e.started = true
	return encodeEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`))
}

func (e *bedrockStreamEncoder) closeBlock() []byte {
	if !e.hasOpen {
		return nil
	}
	e.hasOpen = false
	idx := e.nextBlock - 1
	return encodeEventStreamFrame("contentBlockStop", []byte(`{"contentBlockIndex":`+strconv.Itoa(idx)+`}`))
}

func (e *bedrockStreamEncoder) Encode(d Delta) ([]byte, error) {
	var out bytes.Buffer
	switch {
	case d.Done:
		return nil, nil
	case d.Usage != nil:
		e.usage = d.Usage
		return nil, nil
	case d.Finish != "":
		e.finish = d.Finish
		return nil, nil
	case d.Kind == KThinking:
		out.Write(e.ensureStarted())
		if !e.hasOpen || e.openKind != KThinking {
			out.Write(e.closeBlock())
			e.nextBlock++
			e.hasOpen = true
			e.openKind = KThinking
		}
		idx := e.nextBlock - 1
		b, _ := json.Marshal(map[string]any{
			"contentBlockIndex": idx,
			"delta": map[string]any{
				"reasoningContent": map[string]any{"text": d.Text},
			},
		})
		out.Write(encodeEventStreamFrame("contentBlockDelta", b))
	case d.Kind == KToolCall:
		out.Write(e.ensureStarted())
		if !e.hasOpen || e.openKind != KToolCall || e.openToolIdx != d.ToolIndex {
			out.Write(e.closeBlock())
			idx := e.nextBlock
			e.nextBlock++
			e.hasOpen = true
			e.openKind = KToolCall
			e.openToolIdx = d.ToolIndex
			startBytes, _ := json.Marshal(map[string]any{
				"contentBlockIndex": idx,
				"start": map[string]any{
					"toolUse": map[string]any{
						"toolUseId": d.ToolID,
						"name":      d.ToolName,
					},
				},
			})
			out.Write(encodeEventStreamFrame("contentBlockStart", startBytes))
		}
		if d.ArgsDelta != "" {
			idx := e.nextBlock - 1
			deltaBytes, _ := json.Marshal(map[string]any{
				"contentBlockIndex": idx,
				"delta": map[string]any{
					"toolUse": map[string]any{"input": d.ArgsDelta},
				},
			})
			out.Write(encodeEventStreamFrame("contentBlockDelta", deltaBytes))
		}
	default: // KText
		if d.Text == "" {
			return nil, nil
		}
		out.Write(e.ensureStarted())
		if !e.hasOpen || e.openKind != KText {
			out.Write(e.closeBlock())
			e.nextBlock++
			e.hasOpen = true
			e.openKind = KText
		}
		idx := e.nextBlock - 1
		b, _ := json.Marshal(map[string]any{
			"contentBlockIndex": idx,
			"delta":             map[string]any{"text": d.Text},
		})
		out.Write(encodeEventStreamFrame("contentBlockDelta", b))
	}
	return out.Bytes(), nil
}

func (e *bedrockStreamEncoder) Flush() ([]byte, error) {
	if e.finished {
		return nil, nil
	}
	e.finished = true
	var out bytes.Buffer
	out.Write(e.ensureStarted())
	out.Write(e.closeBlock())
	stopBytes, _ := json.Marshal(map[string]any{"stopReason": bedrockStopOf(e.finish)})
	out.Write(encodeEventStreamFrame("messageStop", stopBytes))
	if e.usage != nil {
		metaBytes, _ := json.Marshal(map[string]any{
			"usage": map[string]any{
				"inputTokens":           e.usage.Prompt,
				"outputTokens":          e.usage.Completion,
				"cacheReadInputTokens":  e.usage.CachedRead,
				"cacheWriteInputTokens": e.usage.CachedWrite,
			},
		})
		out.Write(encodeEventStreamFrame("metadata", metaBytes))
	}
	return out.Bytes(), nil
}
