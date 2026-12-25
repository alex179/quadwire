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

func hmacSHA256Into(dst *[32]byte, key, data []byte) {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	mac.Sum(dst[:0])
}

func signAWSv4(req *http.Request, payload []byte, auth BedrockAuth, now time.Time) {
	if auth.AccessKeyID == "" || auth.SecretAccessKey == "" {
		return
	}
	region, service := auth.Region, auth.Service
	if region == "" {
		region = "us-east-1"
	}
	if service == "" {
		service = "bedrock"
	}
	now = now.UTC()
	var tsBuf [16]byte
	amzBytes := now.AppendFormat(tsBuf[:0], "20060102T150405Z")
	amzDate := string(amzBytes)
	dateStamp := amzDate[:8]
	pSum := sha256.Sum256(payload)
	var pHexBuf [64]byte
	hex.Encode(pHexBuf[:], pSum[:])
	payloadHash := string(pHexBuf[:])

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if auth.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", auth.SessionToken)
	}
	host := req.Host
	if host == "" && req.URL != nil {
		host = req.URL.Host
	}
	host = strings.TrimSpace(host)

	canonicalURI, canonicalQuery := "/", ""
	if req.URL != nil {
		if ep := req.URL.EscapedPath(); ep != "" {
			canonicalURI = ep
		}
		if req.URL.RawQuery != "" {
			q := req.URL.Query()
			keys := make([]string, 0, len(q))
			for k := range q {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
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

	signedHeadersStr := "host;x-amz-content-sha256;x-amz-date"
	if auth.SessionToken != "" {
		signedHeadersStr = "host;x-amz-content-sha256;x-amz-date;x-amz-security-token"
	}

	var canonBuf [512]byte
	canon := canonBuf[:0]
	canon = append(canon, req.Method...)
	canon = append(canon, '\n')
	canon = append(canon, canonicalURI...)
	canon = append(canon, '\n')
	canon = append(canon, canonicalQuery...)
	canon = append(canon, '\n')
	canon = append(canon, "host:"...)
	canon = append(canon, host...)
	canon = append(canon, "\nx-amz-content-sha256:"...)
	canon = append(canon, pHexBuf[:]...)
	canon = append(canon, "\nx-amz-date:"...)
	canon = append(canon, amzBytes...)
	canon = append(canon, '\n')
	if auth.SessionToken != "" {
		canon = append(canon, "x-amz-security-token:"...)
		canon = append(canon, auth.SessionToken...)
		canon = append(canon, '\n')
	}
	canon = append(canon, '\n')
	canon = append(canon, signedHeadersStr...)
	canon = append(canon, '\n')
	canon = append(canon, pHexBuf[:]...)

	canonSum := sha256.Sum256(canon)
	var canonHex [64]byte
	hex.Encode(canonHex[:], canonSum[:])

	var stsBuf [256]byte
	sts := stsBuf[:0]
	sts = append(sts, "AWS4-HMAC-SHA256\n"...)
	sts = append(sts, amzBytes...)
	sts = append(sts, '\n')
	sts = append(sts, amzBytes[:8]...)
	sts = append(sts, '/')
	sts = append(sts, region...)
	sts = append(sts, '/')
	sts = append(sts, service...)
	sts = append(sts, "/aws4_request\n"...)
	sts = append(sts, canonHex[:]...)

	var keyBuf [64]byte
	initKey := append(keyBuf[:0], "AWS4"...)
	initKey = append(initKey, auth.SecretAccessKey...)
	var k1, k2 [32]byte
	hmacSHA256Into(&k1, initKey, amzBytes[:8])
	hmacSHA256Into(&k2, k1[:], []byte(region))
	hmacSHA256Into(&k1, k2[:], []byte(service))
	hmacSHA256Into(&k2, k1[:], []byte("aws4_request"))
	hmacSHA256Into(&k1, k2[:], sts)
	var sigHex [64]byte
	hex.Encode(sigHex[:], k1[:])

	var hdrBuf [256]byte
	hdr := hdrBuf[:0]
	hdr = append(hdr, "AWS4-HMAC-SHA256 Credential="...)
	hdr = append(hdr, auth.AccessKeyID...)
	hdr = append(hdr, '/')
	hdr = append(hdr, dateStamp...)
	hdr = append(hdr, '/')
	hdr = append(hdr, region...)
	hdr = append(hdr, '/')
	hdr = append(hdr, service...)
	hdr = append(hdr, "/aws4_request, SignedHeaders="...)
	hdr = append(hdr, signedHeadersStr...)
	hdr = append(hdr, ", Signature="...)
	hdr = append(hdr, sigHex[:]...)
	req.Header.Set("Authorization", string(hdr))
}

func appendEventStreamHeader(b []byte, name, val string) []byte {
	b = append(b, byte(len(name)))
	b = append(b, name...)
	b = append(b, 7)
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
	out := make([]byte, 0, totalLen)
	var pre, crcBuf [8]byte
	binary.BigEndian.PutUint32(pre[0:4], totalLen)
	binary.BigEndian.PutUint32(pre[4:8], uint32(len(hdrs)))
	out = append(out, pre[:]...)
	binary.BigEndian.PutUint32(crcBuf[:4], crc32.ChecksumIEEE(out[:8]))
	out = append(out, crcBuf[:4]...)
	out = append(out, hdrs...)
	out = append(out, payload...)
	binary.BigEndian.PutUint32(crcBuf[:4], crc32.ChecksumIEEE(out))
	return append(out, crcBuf[:4]...)
}

func readEventStreamFrameInto(r io.Reader, scratch []byte) (eventType string, payload, nextScratch []byte, err error) {
	var prelude [12]byte
	if _, err = io.ReadFull(r, prelude[:]); err != nil {
		return "", nil, scratch, err
	}
	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	if crc32.ChecksumIEEE(prelude[:8]) != binary.BigEndian.Uint32(prelude[8:12]) {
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
	if crc32.Update(crc32.ChecksumIEEE(prelude[:]), crc32.IEEETable, scratch[:len(scratch)-4]) != binary.BigEndian.Uint32(scratch[len(scratch)-4:]) {
		return "", nil, scratch, errors.New("quadwire: bedrock eventstream message CRC mismatch")
	}

	hdrBytes := scratch[:headersLen]
	payload = scratch[headersLen : len(scratch)-4]
	for off := 0; off < len(hdrBytes); {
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
		case 7:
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

type brSource struct {
	Bytes string `json:"bytes,omitempty"`
}

type brMedia struct {
	Format string   `json:"format,omitempty"`
	Name   string   `json:"name,omitempty"`
	Source brSource `json:"source"`
}

type brReasoningText struct {
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
}

type brToolUse struct {
	ToolUseID string          `json:"toolUseId,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}

type brToolResultItem struct {
	Text string          `json:"text,omitempty"`
	JSON json.RawMessage `json:"json,omitempty"`
}

type brToolResult struct {
	ToolUseID string             `json:"toolUseId,omitempty"`
	Status    string             `json:"status,omitempty"`
	Content   []brToolResultItem `json:"content,omitempty"`
}

type brReasoningContent struct {
	ReasoningText *brReasoningText `json:"reasoningText,omitempty"`
}

type brBlock struct {
	Text             string              `json:"text,omitempty"`
	Image            *brMedia            `json:"image,omitempty"`
	Document         *brMedia            `json:"document,omitempty"`
	ToolUse          *brToolUse          `json:"toolUse,omitempty"`
	ToolResult       *brToolResult       `json:"toolResult,omitempty"`
	ReasoningContent *brReasoningContent `json:"reasoningContent,omitempty"`
	CachePoint       json.RawMessage     `json:"cachePoint,omitempty"`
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

type brToolEntry struct {
	ToolSpec   *brToolSpec     `json:"toolSpec,omitempty"`
	CachePoint json.RawMessage `json:"cachePoint,omitempty"`
}

type brInferenceCfg struct {
	MaxTokens     *int     `json:"maxTokens,omitempty"`
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"topP,omitempty"`
	StopSequences []string `json:"stopSequences,omitempty"`
}

type brToolConfig struct {
	Tools      []brToolEntry `json:"tools,omitempty"`
	ToolChoice any           `json:"toolChoice,omitempty"`
}

type brUsage struct {
	InputTokens           int `json:"inputTokens,omitempty"`
	OutputTokens          int `json:"outputTokens,omitempty"`
	CacheReadInputTokens  int `json:"cacheReadInputTokens,omitempty"`
	CacheWriteInputTokens int `json:"cacheWriteInputTokens,omitempty"`
}

type brReq struct {
	ModelID          string          `json:"modelId,omitempty"`
	Messages         []brMsg         `json:"messages"`
	System           []brSysBlock    `json:"system,omitempty"`
	InferenceConfig  *brInferenceCfg `json:"inferenceConfig,omitempty"`
	ToolConfig       *brToolConfig   `json:"toolConfig,omitempty"`
	GuardrailConfig  json.RawMessage `json:"guardrailConfig,omitempty"`
	AdditionalFields json.RawMessage `json:"additionalModelRequestFields,omitempty"`
}

func parseBedrock(body []byte) (*Request, error) {
	var r brReq
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	req := &Request{Model: r.ModelID, GuardrailConfig: r.GuardrailConfig}
	if r.InferenceConfig != nil {
		if r.InferenceConfig.MaxTokens != nil {
			req.MaxTokens = *r.InferenceConfig.MaxTokens
		}
		req.Temperature, req.TopP = r.InferenceConfig.Temperature, r.InferenceConfig.TopP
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
				req.Tools = append(req.Tools, Tool{Type: "function", Name: t.ToolSpec.Name, Description: t.ToolSpec.Description, Schema: t.ToolSpec.InputSchema.JSON, Vendor: PBedrock})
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
				fn := b.Image.Format
				if fn == "" {
					fn = "png"
				}
				msg.Parts = append(msg.Parts, Part{Kind: KImage, Image: &ImagePart{MimeType: "image/" + fn, Data: b.Image.Source.Bytes}})
			case b.Document != nil && b.Document.Source.Bytes != "":
				fn := b.Document.Format
				if fn == "" {
					fn = "pdf"
				}
				msg.Parts = append(msg.Parts, Part{Kind: KMedia, Media: &MediaPart{MediaType: "document", MimeType: "application/" + fn, Data: b.Document.Source.Bytes, Filename: b.Document.Name}})
			case b.ReasoningContent != nil && b.ReasoningContent.ReasoningText != nil:
				msg.Parts = append(msg.Parts, Part{Kind: KThinking, Text: b.ReasoningContent.ReasoningText.Text, Signature: b.ReasoningContent.ReasoningText.Signature, SignedBy: PBedrock})
			case b.ToolUse != nil:
				args := "{}"
				if len(b.ToolUse.Input) > 0 {
					args = string(b.ToolUse.Input)
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolCall, Call: ToolCall{ID: b.ToolUse.ToolUseID, Name: b.ToolUse.Name, Arguments: args}})
			case b.ToolResult != nil:
				var sb strings.Builder
				for _, c := range b.ToolResult.Content {
					if c.Text != "" {
						sb.WriteString(c.Text)
					} else if len(c.JSON) > 0 {
						sb.Write(c.JSON)
					}
				}
				msg.Parts = append(msg.Parts, Part{Kind: KToolResult, Result: ToolResult{ID: b.ToolResult.ToolUseID, Content: sb.String(), IsError: strings.EqualFold(b.ToolResult.Status, "error")}})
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
	if tm, ok := m["tool"].(map[string]any); ok {
		if n, _ := tm["name"].(string); n != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": n}}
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
	cpDefault := json.RawMessage(`{"type":"default"}`)
	for _, p := range r.System {
		if p.Kind == KText && p.Text != "" {
			out.System = append(out.System, brSysBlock{Text: p.Text})
			if len(bytes.TrimSpace(p.CacheControl)) > 0 {
				out.System = append(out.System, brSysBlock{CachePoint: cpDefault})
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
					fn := strings.TrimPrefix(strings.ToLower(p.Image.MimeType), "image/")
					if fn == "" {
						fn = "png"
					} else if fn == "jpg" {
						fn = "jpeg"
					}
					blocks = append(blocks, brBlock{Image: &brMedia{Format: fn, Source: brSource{Bytes: p.Image.Data}}})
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
					blocks = append(blocks, brBlock{ReasoningContent: &brReasoningContent{ReasoningText: &brReasoningText{Text: p.Text, Signature: sig}}})
				}
			case KToolCall:
				blocks = append(blocks, brBlock{ToolUse: &brToolUse{ToolUseID: p.Call.ID, Name: p.Call.Name, Input: validJSONObject(p.Call.Arguments)}})
			case KToolResult:
				st := ""
				if p.Result.IsError {
					st = "error"
				}
				blocks = append(blocks, brBlock{ToolResult: &brToolResult{ToolUseID: p.Result.ID, Status: st, Content: []brToolResultItem{{Text: p.Result.Content}}}})
			}
			if len(bytes.TrimSpace(p.CacheControl)) > 0 {
				blocks = append(blocks, brBlock{CachePoint: cpDefault})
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
		out.InferenceConfig = &brInferenceCfg{Temperature: r.Temperature, TopP: r.TopP, StopSequences: stopSeqs}
		if r.MaxTokens > 0 {
			mt := r.MaxTokens
			out.InferenceConfig.MaxTokens = &mt
		}
	}

	var brTools []brToolEntry
	for _, t := range r.Tools {
		if t.Type == "" || t.Type == "function" {
			sc := bytes.TrimSpace(t.Schema)
			if len(sc) == 0 || !json.Valid(sc) {
				sc = []byte(`{"type":"object","properties":{}}`)
			}
			spec := &brToolSpec{Name: t.Name, Description: t.Description}
			spec.InputSchema.JSON = sc
			brTools = append(brTools, brToolEntry{ToolSpec: spec})
			if len(bytes.TrimSpace(t.CacheControl)) > 0 {
				brTools = append(brTools, brToolEntry{CachePoint: cpDefault})
			}
		}
	}
	if len(brTools) > 0 {
		out.ToolConfig = &brToolConfig{Tools: brTools, ToolChoice: buildBedrockToolChoice(r.ToolChoice)}
	}
	out.GuardrailConfig = r.GuardrailConfig
	budget := r.ThinkingBudget
	if budget <= 0 && r.Reasoning != "" {
		budget = effortToBudget(r.Reasoning)
	}
	if budget > 0 {
		out.AdditionalFields = mustJSON(map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": budget}})
	}
	return json.Marshal(out)
}

type brResp struct {
	Output *struct {
		Message *brMsg `json:"message,omitempty"`
	} `json:"output,omitempty"`
	StopReason string   `json:"stopReason,omitempty"`
	Usage      *brUsage `json:"usage,omitempty"`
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
		resp.Text, resp.Thinking = textBuf.String(), thinkBuf.String()
	}
	if r.Usage != nil {
		resp.Usage = Usage{Prompt: r.Usage.InputTokens, Completion: r.Usage.OutputTokens, CachedRead: r.Usage.CacheReadInputTokens, CachedWrite: r.Usage.CacheWriteInputTokens, Protocol: PBedrock, Counted: true}
	}
	return resp, nil
}

func encodeBedrockWhole(resp *Resp) ([]byte, error) {
	var blocks []brBlock
	if resp.Thinking != "" {
		blocks = append(blocks, brBlock{ReasoningContent: &brReasoningContent{ReasoningText: &brReasoningText{Text: resp.Thinking}}})
	}
	if resp.Text != "" {
		blocks = append(blocks, brBlock{Text: resp.Text})
	}
	for _, c := range resp.Calls {
		blocks = append(blocks, brBlock{ToolUse: &brToolUse{ToolUseID: c.ID, Name: c.Name, Input: validJSONObject(c.Arguments)}})
	}
	out := brResp{
		StopReason: stopReasonOf(resp.Finish),
		Output: &struct {
			Message *brMsg `json:"message,omitempty"`
		}{Message: &brMsg{Role: "assistant", Content: blocks}},
	}
	if out.StopReason != "tool_use" && out.StopReason != "max_tokens" {
		out.StopReason = "end_turn"
	}
	if resp.Usage.Counted {
		out.Usage = &brUsage{InputTokens: resp.Usage.Prompt, OutputTokens: resp.Usage.Completion, CacheReadInputTokens: resp.Usage.CachedRead, CacheWriteInputTokens: resp.Usage.CachedWrite}
	}
	return json.Marshal(out)
}

type bedrockStreamDecoder struct {
	ds      []Delta
	toolAt  map[int]ToolCall
	rawMode bool
}

func newBedrockStreamDecoder() streamDecoder {
	return &bedrockStreamDecoder{toolAt: map[int]ToolCall{}}
}

func (d *bedrockStreamDecoder) setRawMode(v bool) { d.rawMode = v }

func (d *bedrockStreamDecoder) Feed(event string, data []byte) ([]Delta, error) {
	var blockIdx int
	var startVal, deltaVal, usageVal, stopReasonRaw []byte
	if !jsonForEachField(data, func(k, v []byte) bool {
		switch string(k) {
		case "contentBlockIndex":
			blockIdx, _ = jsonParseInt(v)
		case "start":
			startVal = jsonNullTrim(v)
		case "delta":
			deltaVal = jsonNullTrim(v)
		case "stopReason":
			stopReasonRaw, _ = jsonRawString(v)
		case "usage":
			usageVal = jsonNullTrim(v)
		}
		return true
	}) {
		return nil, nil
	}
	d.ds = d.ds[:0]
	if tu := jsonGetRaw(startVal, "toolUse"); len(tu) > 0 {
		d.toolAt[blockIdx] = ToolCall{ID: jsonGetStr(tu, "toolUseId"), Name: jsonGetStr(tu, "name")}
	}
	if len(deltaVal) > 0 {
		var txt, toolInput, rText, rSig string
		var txtRaw, toolRaw, rTextRaw []byte
		hasToolUse, hasReason := false, false
		_ = jsonForEachField(deltaVal, func(dk, dv []byte) bool {
			switch string(dk) {
			case "text":
				if d.rawMode {
					if lit, ne := jsonScanStringLiteral(dv); ne {
						txtRaw = lit
					}
				} else {
					txt, _ = jsonDecodeString(dv)
				}
			case "toolUse":
				if dv = jsonNullTrim(dv); len(dv) > 0 {
					hasToolUse = true
					if in := jsonGetRaw(dv, "input"); len(in) > 0 {
						if d.rawMode {
							toolRaw, _ = jsonScanStringLiteral(in)
						} else {
							toolInput, _ = jsonDecodeString(in)
						}
					}
				}
			case "reasoningContent":
				if dv = jsonNullTrim(dv); len(dv) > 0 {
					hasReason = true
					_ = jsonForEachField(dv, func(rk, rv []byte) bool {
						switch string(rk) {
						case "text":
							if d.rawMode {
								if lit, ne := jsonScanStringLiteral(rv); ne {
									rTextRaw = lit
								}
							} else {
								rText, _ = jsonDecodeString(rv)
							}
						case "signature":
							rSig, _ = jsonDecodeString(rv)
						}
						return true
					})
				}
			}
			return true
		})
		if len(txtRaw) > 0 || txt != "" {
			d.ds = append(d.ds, Delta{Kind: KText, Text: txt, rawJSON: txtRaw})
		}
		if hasReason && (len(rTextRaw) > 0 || rText != "" || rSig != "") {
			d.ds = append(d.ds, Delta{Kind: KThinking, Text: rText, SignatureDelta: rSig, SignedBy: PBedrock, rawJSON: rTextRaw})
		}
		if hasToolUse {
			tc := d.toolAt[blockIdx]
			d.ds = append(d.ds, Delta{Kind: KToolCall, ToolIndex: blockIdx, ToolID: tc.ID, ToolName: tc.Name, ArgsDelta: toolInput, rawJSON: toolRaw})
		}
	}
	if len(stopReasonRaw) > 0 || event == "messageStop" {
		d.ds = append(d.ds, Delta{Finish: normFinishBytes(stopReasonRaw)})
	}
	if len(usageVal) > 0 {
		u := Usage{Protocol: PBedrock, Counted: true}
		_ = jsonForEachField(usageVal, func(uk, uv []byte) bool {
			switch string(uk) {
			case "inputTokens":
				u.Prompt, _ = jsonParseInt(uv)
			case "outputTokens":
				u.Completion, _ = jsonParseInt(uv)
			case "cacheReadInputTokens":
				u.CachedRead, _ = jsonParseInt(uv)
			case "cacheWriteInputTokens":
				u.CachedWrite, _ = jsonParseInt(uv)
			}
			return true
		})
		d.ds = append(d.ds, Delta{Usage: &u, Done: true})
	}
	return d.ds, nil
}

func (d *bedrockStreamDecoder) Flush() []Delta { return nil }

type bedrockStreamEncoder struct {
	started, hasOpen, finished bool
	openKind                   Kind
	openToolIdx, nextBlock     int
	finish                     string
	usage                      *Usage
	scratch                    []byte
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
	b := append(e.scratch[:0], `{"contentBlockIndex":`...)
	b = strconv.AppendInt(b, int64(e.nextBlock-1), 10)
	b = append(b, '}')
	e.scratch = b[:0]
	return encodeEventStreamFrame("contentBlockStop", b)
}

func (e *bedrockStreamEncoder) Encode(d Delta) ([]byte, error) {
	var out []byte
	switch {
	case d.Done:
		return e.Flush()
	case d.Usage != nil || d.Finish != "":
		if d.Finish != "" {
			e.finish = d.Finish
		}
		mergeUsage(&e.usage, d.Usage)
	case d.Kind == KToolCall:
		out = append(out, e.ensureStarted()...)
		if !e.hasOpen || e.openKind != KToolCall || e.openToolIdx != d.ToolIndex {
			out = append(out, e.closeBlock()...)
			idx := e.nextBlock
			e.nextBlock++
			e.hasOpen, e.openKind, e.openToolIdx = true, KToolCall, d.ToolIndex
			b := append(e.scratch[:0], `{"contentBlockIndex":`...)
			b = strconv.AppendInt(b, int64(idx), 10)
			b = append(b, `,"start":{"toolUse":{"toolUseId":`...)
			b = appendJSONString(b, d.ToolID)
			b = append(b, `,"name":`...)
			b = appendJSONString(b, d.ToolName)
			b = append(b, "}}}"...)
			e.scratch = b[:0]
			out = append(out, encodeEventStreamFrame("contentBlockStart", b)...)
		}
		if d.ArgsDelta != "" || len(d.rawJSON) > 2 {
			b := append(e.scratch[:0], `{"contentBlockIndex":`...)
			b = strconv.AppendInt(b, int64(e.nextBlock-1), 10)
			b = append(b, `,"delta":{"toolUse":{"input":`...)
			b = appendDeltaJSONString(b, d.rawJSON, d.ArgsDelta)
			b = append(b, "}}}"...)
			e.scratch = b[:0]
			out = append(out, encodeEventStreamFrame("contentBlockDelta", b)...)
		}
	case d.Kind == KThinking:
		if d.Text == "" && len(d.rawJSON) <= 2 && d.SignatureDelta == "" {
			return nil, nil
		}
		out = append(out, e.ensureStarted()...)
		if !e.hasOpen || e.openKind != KThinking {
			out = append(out, e.closeBlock()...)
			e.nextBlock++
			e.hasOpen, e.openKind = true, KThinking
		}
		b := append(e.scratch[:0], `{"contentBlockIndex":`...)
		b = strconv.AppendInt(b, int64(e.nextBlock-1), 10)
		b = append(b, `,"delta":{"reasoningContent":{`...)
		wrote := false
		if len(d.rawJSON) > 2 || d.Text != "" {
			b = append(b, `"text":`...)
			b = appendDeltaJSONString(b, d.rawJSON, d.Text)
			wrote = true
		}
		if d.SignatureDelta != "" && (d.SignedBy == "" || d.SignedBy == PBedrock) {
			if wrote {
				b = append(b, ',')
			}
			b = append(b, `"signature":`...)
			b = appendJSONString(b, d.SignatureDelta)
		}
		b = append(b, "}}}"...)
		e.scratch = b[:0]
		out = append(out, encodeEventStreamFrame("contentBlockDelta", b)...)
	default:
		out = append(out, e.ensureStarted()...)
		if !e.hasOpen || e.openKind != KText {
			out = append(out, e.closeBlock()...)
			e.nextBlock++
			e.hasOpen, e.openKind = true, KText
		}
		b := append(e.scratch[:0], `{"contentBlockIndex":`...)
		b = strconv.AppendInt(b, int64(e.nextBlock-1), 10)
		b = append(b, `,"delta":{"text":`...)
		b = appendDeltaJSONString(b, d.rawJSON, d.Text)
		b = append(b, "}}"...)
		e.scratch = b[:0]
		out = append(out, encodeEventStreamFrame("contentBlockDelta", b)...)
	}
	return out, nil
}

func (e *bedrockStreamEncoder) Flush() ([]byte, error) {
	if e.finished || (!e.started && e.finish == "" && e.usage == nil) {
		return nil, nil
	}
	e.finished = true
	var out []byte
	out = append(out, e.ensureStarted()...)
	out = append(out, e.closeBlock()...)
	sr := stopReasonOf(e.finish)
	if sr != "tool_use" && sr != "max_tokens" {
		sr = "end_turn"
	}
	out = append(out, encodeEventStreamFrame("messageStop", append(append([]byte(`{"stopReason":"`), sr...), `"}`...))...)
	if e.usage != nil {
		b := append(e.scratch[:0], `{"usage":{"inputTokens":`...)
		b = strconv.AppendInt(b, int64(e.usage.Prompt), 10)
		b = append(b, `,"outputTokens":`...)
		b = strconv.AppendInt(b, int64(e.usage.Completion), 10)
		b = append(b, `,"cacheReadInputTokens":`...)
		b = strconv.AppendInt(b, int64(e.usage.CachedRead), 10)
		b = append(b, `,"cacheWriteInputTokens":`...)
		b = strconv.AppendInt(b, int64(e.usage.CachedWrite), 10)
		b = append(b, "}}"...)
		e.scratch = b[:0]
		out = append(out, encodeEventStreamFrame("metadata", b)...)
	}
	return out, nil
}
