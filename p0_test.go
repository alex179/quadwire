package quadwire

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBedrockSigV4EventStreamAndConverse(t *testing.T) {
	// 1. AWS SigV4 canonical signature check
	req := httptest.NewRequest(http.MethodPost, "https://bedrock-runtime.us-east-1.amazonaws.com/model/anthropic.claude-3-5/converse?foo=bar", strings.NewReader(`{"hello":"world"}`))
	req.Host = "bedrock-runtime.us-east-1.amazonaws.com"
	signAWSv4(req, []byte(`{"hello":"world"}`), BedrockAuth{
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		SessionToken:    "tok123",
		Region:          "us-east-1",
	}, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	authHdr := req.Header.Get("Authorization")
	if !strings.HasPrefix(authHdr, "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20261225/us-east-1/bedrock/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date;x-amz-security-token, Signature=") {
		t.Fatalf("unexpected SigV4 header: %q", authHdr)
	}

	// 2. Binary EventStream framing + CRC verification + Bedrock <-> Chat streaming translation
	var streamBuf bytes.Buffer
	streamBuf.Write(encodeEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)))
	streamBuf.Write(encodeEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"plan..."}}}`)))
	streamBuf.Write(encodeEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":1,"delta":{"text":"hi bedrock"}}`)))
	streamBuf.Write(encodeEventStreamFrame("contentBlockStart", []byte(`{"contentBlockIndex":2,"start":{"toolUse":{"toolUseId":"tu_1","name":"lookup"}}}`)))
	streamBuf.Write(encodeEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":2,"delta":{"toolUse":{"input":"{\"q\":\"go\"}"}}}`)))
	streamBuf.Write(encodeEventStreamFrame("messageStop", []byte(`{"stopReason":"tool_use"}`)))
	streamBuf.Write(encodeEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":15,"outputTokens":8,"cacheReadInputTokens":4}}`)))

	var sseOut bytes.Buffer
	u, err := TranslateStream(PBedrock, PChat, &streamBuf, &sseOut)
	if err != nil {
		t.Fatalf("Bedrock->Chat stream failed: %v", err)
	}
	if u == nil || !u.Counted || u.Prompt != 15 || u.Completion != 8 || u.CachedRead != 4 {
		t.Fatalf("unexpected bedrock usage: %+v", u)
	}
	outStr := sseOut.String()
	if !strings.Contains(outStr, "plan...") || !strings.Contains(outStr, "hi bedrock") || !strings.Contains(outStr, `"lookup"`) || !strings.Contains(outStr, `"tool_calls"`) {
		t.Fatalf("translated SSE missing bedrock content: %s", outStr)
	}

	// 3. Full Gateway HTTP Bedrock Converse whole + stream end-to-end
	brSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
			t.Fatalf("missing AWS4 signature header on gateway->bedrock call")
		}
		if strings.HasSuffix(r.URL.Path, "/converse-stream") {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"streamed"}}`)))
			_, _ = w.Write(encodeEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)))
			_, _ = w.Write(encodeEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":5,"outputTokens":2}}`)))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":{"message":{"role":"assistant","content":[{"text":"whole bedrock"}]}},"stopReason":"end_turn","usage":{"inputTokens":9,"outputTokens":4}}`))
	}))
	defer brSrv.Close()

	g := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{{
			Name:    "aws-bedrock",
			BaseURL: brSrv.URL,
			Proto:   PBedrock,
			Dialect: DialectBedrock,
			Bedrock: &BedrockAuth{AccessKeyID: "AKID", SecretAccessKey: "SECRET", Region: "us-west-2"},
		}},
	})
	defer g.Close()

	recWhole := httptest.NewRecorder()
	g.ServeHTTP(recWhole, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"anthropic.claude-3-5","messages":[{"role":"user","content":"hi"}]}`)))
	if recWhole.Code != http.StatusOK || !strings.Contains(recWhole.Body.String(), "whole bedrock") {
		t.Fatalf("bedrock whole failed: %d %s", recWhole.Code, recWhole.Body.String())
	}

	recStream := httptest.NewRecorder()
	g.ServeHTTP(recStream, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"anthropic.claude-3-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	if recStream.Code != http.StatusOK || !strings.Contains(recStream.Body.String(), "streamed") {
		t.Fatalf("bedrock stream failed: %d %s", recStream.Code, recStream.Body.String())
	}
}

func TestVertexOAuth2TokenExchangeAndRegionalRouting(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := x509.MarshalPKCS1PrivateKey(priv)
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}))

	var tokenHits int
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenHits++
		_ = r.ParseForm()
		if r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || r.FormValue("assertion") == "" {
			t.Fatalf("unexpected token exchange form: %+v", r.Form)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"vertex-tok-abc","expires_in":3600}`))
	}))
	defer tokSrv.Close()

	var gotPaths []string
	var gotBodies []string
	var gotAuth string
	vSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		gotBodies = append(gotBodies, string(b))
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "publishers/anthropic") {
			_, _ = w.Write([]byte(`{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"vertex-claude"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"vertex-gemini"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`))
	}))
	defer vSrv.Close()

	credsJSON, _ := json.Marshal(map[string]string{
		"client_email": "sa@proj.iam.gserviceaccount.com",
		"private_key":  pemStr,
		"token_uri":    tokSrv.URL,
	})

	g := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{{
			Name:    "vertex-claude",
			BaseURL: vSrv.URL,
			Proto:   PAnthropic,
			Dialect: DialectVertex,
			Vertex: &VertexAuth{
				ProjectID:       "my-gcp-proj",
				Location:        "us-east5",
				CredentialsJSON: credsJSON,
			},
		}},
	})
	defer g.Close()

	for range 2 {
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-3-5-sonnet-v2@20241022","messages":[{"role":"user","content":"hi"}]}`)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "vertex-claude") {
			t.Fatalf("vertex claude failed: %d %s", rec.Code, rec.Body.String())
		}
	}
	if tokenHits != 1 {
		t.Fatalf("expected cached vertex token (1 hit), got %d", tokenHits)
	}
	if gotAuth != "Bearer vertex-tok-abc" {
		t.Fatalf("missing vertex bearer token: %q", gotAuth)
	}
	if gotPaths[0] != "/v1/projects/my-gcp-proj/locations/us-east5/publishers/anthropic/models/claude-3-5-sonnet-v2@20241022:rawPredict" {
		t.Fatalf("vertex regional path wrong: %q", gotPaths[0])
	}
	if !strings.Contains(gotBodies[0], `"vertex-2023-10-16"`) || strings.Contains(gotBodies[0], `"model":`) {
		t.Fatalf("vertex anthropic payload wrong: %s", gotBodies[0])
	}
}

func TestRerankCountTokensAndEmbedFailover(t *testing.T) {
	// 1. Rerank cross-protocol translation + failover
	var r1Hits int
	upFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r1Hits++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upFail.Close()

	var gotDashPath, gotDashBody string
	upDash := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotDashPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotDashBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"request_id":"ds_1","output":{"results":[{"index":1,"relevance_score":0.95,"document":{"text":"doc B"}}]},"usage":{"total_tokens":18}}`))
	}))
	defer upDash.Close()

	gRerank := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{
			{Name: "p1", BaseURL: upFail.URL, Proto: PChat, Priority: 1},
			{Name: "qwen-rerank", BaseURL: upDash.URL, Proto: PChat, Dialect: DialectQwen, Priority: 2},
		},
	})
	defer gRerank.Close()

	recR := httptest.NewRecorder()
	gRerank.ServeHTTP(recR, httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"gte-rerank","query":"hello","documents":["doc A","doc B"],"top_n":1}`)))
	if recR.Code != http.StatusOK || !strings.Contains(recR.Body.String(), `"relevance_score":0.95`) {
		t.Fatalf("rerank failover failed: %d %s", recR.Code, recR.Body.String())
	}
	if r1Hits != 1 || gotDashPath != "/api/v1/services/rerank/text-rerank/text-rerank" || !strings.Contains(gotDashBody, `"input"`) {
		t.Fatalf("dashscope rerank mismatch: hits=%d path=%q body=%s", r1Hits, gotDashPath, gotDashBody)
	}
	if gRerank.Stats().FailoversTotal != 1 {
		t.Fatalf("expected FailoversTotal=1, got %+v", gRerank.Stats())
	}

	// 2. CountTokens Anthropic -> Gemini
	gemCT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ":countTokens") {
			t.Fatalf("unexpected countTokens path: %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"totalTokens":42}`))
	}))
	defer gemCT.Close()
	gCT := NewGateway(Options{BaseURL: gemCT.URL, UpstreamProto: PGemini, FactSink: routerDiscardSink{}})
	defer gCT.Close()

	recCT := httptest.NewRecorder()
	gCT.ServeHTTP(recCT, httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"count me"}]}`)))
	if recCT.Code != http.StatusOK || !strings.Contains(recCT.Body.String(), `"input_tokens":42`) {
		t.Fatalf("count_tokens failed: %d %s", recCT.Code, recCT.Body.String())
	}

	// 3. Embed failover on 503
	emb1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer emb1.Close()
	emb2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.5]}],"usage":{"prompt_tokens":3,"total_tokens":3}}`))
	}))
	defer emb2.Close()
	gEmb := NewGateway(Options{
		FactSink: routerDiscardSink{},
		Candidates: []Candidate{
			{Name: "e1", BaseURL: emb1.URL, Proto: PChat, Priority: 1},
			{Name: "e2", BaseURL: emb2.URL, Proto: PChat, Priority: 2},
		},
	})
	defer gEmb.Close()
	recE := httptest.NewRecorder()
	gEmb.ServeHTTP(recE, httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":"abc"}`)))
	if recE.Code != http.StatusOK || gEmb.Stats().FailoversTotal != 1 {
		t.Fatalf("embed failover failed: code=%d stats=%+v", recE.Code, gEmb.Stats())
	}
}

func TestP0ExtendedProtocolFields(t *testing.T) {
	// Responses 2025-2026 fields + built-in shell/apply_patch/mcp + encrypted_content
	inResp := []byte(`{"model":"gpt-5.2","background":true,"conversation":{"id":"conv_9"},"include":["reasoning.encrypted_content"],"max_tool_calls":4,"service_tier":"priority","prompt_cache_key":"ck1","top_logprobs":2,"tools":[{"type":"shell"},{"type":"apply_patch"},{"type":"mcp","server_label":"git"}],"input":[{"type":"reasoning","encrypted_content":"enc_blob","summary":[{"type":"summary_text","text":"thought"}]},{"type":"message","role":"user","content":"go"}]}`)
	req, err := Parse(PResponses, inResp)
	if err != nil {
		t.Fatal(err)
	}
	if req.Background == nil || !*req.Background || req.Conversation != "conv_9" || len(req.Include) != 1 || req.MaxToolCalls == nil || *req.MaxToolCalls != 4 || req.CacheKey != "ck1" {
		t.Fatalf("responses extended fields lost: %+v", req)
	}
	builtResp, err := Build(PResponses, req)
	if err != nil {
		t.Fatal(err)
	}
	sBuilt := string(builtResp)
	for _, want := range []string{`"background":true`, `"conversation":"conv_9"`, `"max_tool_calls":4`, `"type":"shell"`, `"type":"apply_patch"`, `"server_label":"git"`} {
		if !strings.Contains(sBuilt, want) {
			t.Fatalf("built responses missing %s: %s", want, sBuilt)
		}
	}

	// Anthropic effort + mcp_servers + container + extended 1h cache + auto betas
	inAnth := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"mcp_servers":[{"type":"url","url":"https://mcp.example.com"}],"container":"ctr_1","context_management":{"edits":[]},"output_config":{"effort":"high"},"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
	aReq, err := Parse(PAnthropic, inAnth)
	if err != nil {
		t.Fatal(err)
	}
	betas := anthropicAutoBetas(aReq)
	betaJoined := strings.Join(betas, ",")
	if !strings.Contains(betaJoined, "extended-cache-ttl-2025-04-11") || !strings.Contains(betaJoined, "mcp-client-2025-04-04") {
		t.Fatalf("anthropic auto betas incomplete: %+v", betas)
	}
	builtAnth, err := Build(PAnthropic, aReq)
	if err != nil || !strings.Contains(string(builtAnth), `"effort":"high"`) || !strings.Contains(string(builtAnth), `"container":"ctr_1"`) {
		t.Fatalf("built anthropic missing v0.5 fields: err=%v body=%s", err, builtAnth)
	}

	// Gemini googleMaps + videoMetadata FPS + mediaResolution
	fps := 4
	gemReq := &Request{
		Model:           "gemini-2.5-pro",
		MediaResolution: "MEDIA_RESOLUTION_LOW",
		Modalities:      []string{"text", "audio"},
		Tools:           []Tool{{Type: "google_maps"}},
		Messages: []Message{{
			Role:  "user",
			Parts: []Part{{Kind: KMedia, Media: &MediaPart{MediaType: "video", MimeType: "video/mp4", URL: "https://example.com/v.mp4", FPS: &fps}}},
		}},
	}
	builtGem, err := Build(PGemini, gemReq)
	if err != nil {
		t.Fatal(err)
	}
	sg := string(builtGem)
	if !strings.Contains(sg, `"googleMaps":{}`) || !strings.Contains(sg, `"fps":4`) || !strings.Contains(sg, `"MEDIA_RESOLUTION_LOW"`) {
		t.Fatalf("built gemini missing v0.5 fields: %s", sg)
	}
}
