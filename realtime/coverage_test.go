package realtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	qw "github.com/alex179/quadwire"
	"github.com/coder/websocket"
)

type captureFactSink struct {
	mu   sync.Mutex
	rows []qw.Record
}

func (s *captureFactSink) Record(r qw.Record) {
	s.mu.Lock()
	s.rows = append(s.rows, r)
	s.mu.Unlock()
}

func (s *captureFactSink) Close() error { return nil }

func makePCM16(samples []int16) []byte {
	b := make([]byte, len(samples)*2)
	for i, v := range samples {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(v))
	}
	return b
}

func TestCoverage_PCMResamplingEdgeCases(t *testing.T) {
	raw := makePCM16([]int16{1000, -1000, 32767, -32768, 500, -500})
	if got := ResamplePCM16(raw, 0, 16000); !bytes.Equal(got, raw) {
		t.Fatalf("invalid rate should return input")
	}
	if got := ResamplePCM16(raw, 24000, 24000); !bytes.Equal(got, raw) {
		t.Fatalf("equal rate should return input")
	}
	if got := ResamplePCM16([]byte{1, 2}, 24000, 16000); len(got) != 2 {
		t.Fatalf("short buffer should return input")
	}
	if out := ResamplePCM16(raw, 24000, 16000); len(out) == 0 {
		t.Fatalf("downsample failed")
	}
	if out := ResamplePCM16(raw, 16000, 24000); len(out) <= len(raw) {
		t.Fatalf("upsample failed")
	}

	b64 := base64.StdEncoding.EncodeToString(raw)
	if ResamplePCM16Base64("", 24000, 16000) != "" {
		t.Fatalf("empty base64")
	}
	if ResamplePCM16Base64("not-base64!", 24000, 16000) != "not-base64!" {
		t.Fatalf("invalid base64 should pass through")
	}
	if ResamplePCM16Base64(b64, 16000, 24000) == b64 {
		t.Fatalf("expected resampled base64")
	}
}

func TestCoverage_TranslatorAllDirectionsAndFallbacks(t *testing.T) {
	pcm := makePCM16([]int16{100, 200, 300, 400, 500, 600})
	audioB64 := base64.StdEncoding.EncodeToString(pcm)

	// 1. Same-protocol passthrough
	trPass := newTranslator(qw.PResponses, qw.PResponses, "gpt-realtime")
	in := []byte(`{"type":"ping"}`)
	if got := trPass.ClientToUpstream(in); len(got) != 1 || !bytes.Equal(got[0], in) {
		t.Fatalf("passthrough client->upstream failed")
	}
	if got := trPass.UpstreamToClient(in); len(got) != 1 || !bytes.Equal(got[0], in) {
		t.Fatalf("passthrough upstream->client failed")
	}

	// 2. OpenAI Client <-> Gemini Upstream
	tr := newTranslator(qw.PResponses, qw.PGemini, "gemini-2.5-flash")
	sessUpdate := []byte(`{"type":"session.update","session":{"model":"gemini-2.5-flash","instructions":"be brief","modalities":["audio","text"],"voice":"Puck","tools":[{"type":"function","name":"get_weather","description":"weather","parameters":{"type":"object"}},{"type":"builtin","name":"skip"}]}}`)
	if outs := tr.ClientToUpstream(sessUpdate); len(outs) != 1 || !bytes.Contains(outs[0], []byte("systemInstruction")) {
		t.Fatalf("session.update translation failed: %v", outs)
	}
	for _, tc := range []string{
		`{"type":"input_audio_buffer.append","audio":"` + audioB64 + `"}`,
		`{"type":"input_audio_buffer.append","audio":""}`,
		`{"type":"input_audio_buffer.append","other":"\u0061","audio":"` + audioB64 + `"}`,
		`{"type":"input_audio_buffer.commit"}`,
		`{"type":"input_audio_buffer.clear"}`,
		`{"type":"conversation.item.create","item":{"type":"function_call_output","call_id":"c1","output":"{\"ok\":1}"}}`,
		`{"type":"conversation.item.create","item":{"type":"function_call_output","call_id":"c2","output":"plain text"}}`,
		`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"data:image/png;base64,YQ=="}]}}`,
		`{"type":"conversation.item.create"}`,
		`{"type":"unknown.event"}`,
		`{bad`,
	} {
		_ = tr.ClientToUpstream([]byte(tc))
	}

	for _, tc := range []string{
		`{"setupComplete":{}}`,
		`{"serverContent":{"modelTurn":{"parts":[{"text":"hi"},{"inlineData":{"mimeType":"audio/pcm;rate=24000","data":"YQ=="}}]}}}`,
		`{"serverContent":{"modelTurn":{"parts":[{"text":"escaped \u0041 line"}]}}}`,
		`{"serverContent":{"interrupted":true,"turnComplete":true},"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`,
		`{"toolCall":{"functionCalls":[{"id":"fc1","name":"get_weather","args":{"city":"HZ"}}]}}`,
		`{bad`,
	} {
		_ = tr.UpstreamToClient([]byte(tc))
	}

	// 3. Gemini Client <-> OpenAI Upstream
	trRev := newTranslator(qw.PGemini, qw.PResponses, "gpt-realtime")
	gemSetup := []byte(`{"setup":{"systemInstruction":{"parts":[{"text":"sys"}]},"tools":[{"functionDeclarations":[{"name":"fn","description":"d","parameters":{"type":"object"}}]}],"generationConfig":{"responseModalities":["AUDIO"],"speechConfig":{"voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Alloy"}}}}}}`)
	if outs := trRev.ClientToUpstream(gemSetup); len(outs) != 1 || !bytes.Contains(outs[0], []byte("session.update")) {
		t.Fatalf("gemini setup->openAI failed: %s", outs)
	}
	for _, tc := range []string{
		`{"realtimeInput":{"mediaChunks":[{"mimeType":"audio/pcm;rate=16000","data":"` + audioB64 + `"},{"mimeType":"audio/pcm;rate=24000","data":"` + audioB64 + `"}]}}`,
		`{"toolResponse":{"functionResponses":[{"id":"call1","response":{"ok":true}}]}}`,
		`{"clientContent":{"turns":[{"role":"user","parts":[{"text":"hello"}]}],"turnComplete":true}}`,
		`{bad`,
	} {
		_ = trRev.ClientToUpstream([]byte(tc))
	}

	for _, tc := range []string{
		`{"type":"session.created"}`,
		`{"type":"response.text.delta","delta":"hello"}`,
		`{"type":"response.text.delta","delta":"esc\n\"\\"}`,
		`{"type":"response.text.delta","delta":"\u0041 fallback"}`,
		`{"type":"response.audio.delta","delta":"` + audioB64 + `"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"fn","arguments":"{\"x\":1}"}}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c2","name":"fn","arguments":"not-json"}}`,
		`{"type":"response.cancelled"}`,
		`{"type":"response.done"}`,
		`{bad`,
	} {
		_ = trRev.UpstreamToClient([]byte(tc))
	}

	// 4. sniffRealtimeUsage
	if u := sniffRealtimeUsage(qw.PGemini, []byte(`{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`)); u == nil || u.Prompt != 3 || u.Completion != 4 {
		t.Fatalf("gemini usage sniff failed: %+v", u)
	}
	if u := sniffRealtimeUsage(qw.PGemini, []byte(`{"serverContent":{}}`)); u != nil {
		t.Fatalf("expected nil gemini usage")
	}
	if u := sniffRealtimeUsage(qw.PResponses, []byte(`{"type":"response.done","response":{"usage":{"input_tokens":8,"output_tokens":2,"input_tokens_details":{"cached_tokens":3}}}}`)); u == nil || u.CachedRead != 3 {
		t.Fatalf("openai usage sniff failed: %+v", u)
	}
	if u := sniffRealtimeUsage(qw.PResponses, []byte(`{"type":"response.text.delta"}`)); u != nil {
		t.Fatalf("expected nil openai usage")
	}
}

func TestCoverage_WebRTCAndWSProxyURLsAndHandlers(t *testing.T) {
	// URL construction checks
	if hasVerSuffix("https://api.example.com") || !hasVerSuffix("https://api.example.com/v1") {
		t.Fatalf("hasVerSuffix mismatch")
	}
	rReq := httptest.NewRequest("GET", "/v1/realtime?model=gpt-realtime", nil)
	if clientWSProto(rReq) != qw.PResponses {
		t.Fatalf("expected PResponses")
	}
	gReq := httptest.NewRequest("GET", "/v1beta/models/gemini:BidiGenerateContent", nil)
	if clientWSProto(gReq) != qw.PGemini {
		t.Fatalf("expected PGemini")
	}

	for _, u := range []string{
		upstreamWSURL("https://eastus.openai.azure.com", qw.PResponses, qw.PResponses, qw.DialectAzure, "", "gpt-rt", "/v1/realtime", "model=gpt-rt"),
		upstreamWSURL("http://localhost:8080/v1", qw.PResponses, qw.PResponses, "", "", "m", "/v1/realtime", "k=v"),
		upstreamWSURL("https://generativelanguage.googleapis.com", qw.PResponses, qw.PGemini, "", "", "gemini-2.5", "/v1/realtime", ""),
		upstreamWSURL("https://generativelanguage.googleapis.com/v1beta", qw.PGemini, qw.PGemini, "", "", "gemini-2.5", "/v1beta/models/gemini:BidiGenerateContent", ""),
	} {
		if !strings.HasPrefix(u, "ws") {
			t.Fatalf("expected ws URL: %s", u)
		}
	}

	// WebRTCProxy targetURL + ServeHTTP
	upRTC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Up", "ok")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"rtc_1"}`))
	}))
	defer upRTC.Close()

	rtcOpenAI := NewWebRTCProxy(Options{
		BaseURL:         upRTC.URL,
		UpstreamAPIKey:  "sk-rtc",
		UpstreamHeaders: http.Header{"X-Custom": {"v"}},
		MaxSessions:     1,
	})
	if u := rtcOpenAI.targetURL(httptest.NewRequest("POST", "/v1/realtime/sessions?model=m", nil)); !strings.Contains(u, "/v1/realtime/sessions") {
		t.Fatalf("rtc targetURL mismatch: %s", u)
	}
	rtcVer := NewWebRTCProxy(Options{BaseURL: upRTC.URL + "/v1"})
	if u := rtcVer.targetURL(httptest.NewRequest("POST", "/v1/realtime/calls", nil)); !strings.Contains(u, "/realtime/calls") {
		t.Fatalf("rtc versioned targetURL mismatch: %s", u)
	}
	rtcAzure := NewWebRTCProxy(Options{BaseURL: upRTC.URL, UpstreamDialect: qw.DialectAzure, UpstreamAPIKey: "az-k"})
	if u := rtcAzure.targetURL(httptest.NewRequest("POST", "/v1/realtime/sessions", nil)); !strings.Contains(u, "/openai/realtimeapi/sessions") {
		t.Fatalf("rtc azure sessions targetURL mismatch: %s", u)
	}
	if u := rtcAzure.targetURL(httptest.NewRequest("POST", "/v1/realtime/calls", nil)); !strings.Contains(u, "/openai/realtimeapi/calls") {
		t.Fatalf("rtc azure calls targetURL mismatch: %s", u)
	}

	// 405 Method Not Allowed
	w405 := httptest.NewRecorder()
	rtcOpenAI.ServeHTTP(w405, httptest.NewRequest("GET", "/v1/realtime/sessions", nil))
	if w405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w405.Code)
	}
	// 201 OK via Azure WebRTC
	wAz := httptest.NewRecorder()
	reqAz := httptest.NewRequest("POST", "/v1/realtime/sessions", strings.NewReader("v=0"))
	reqAz.Header.Set("Content-Type", "application/sdp")
	rtcAzure.ServeHTTP(wAz, reqAz)
	if wAz.Code != http.StatusCreated || wAz.Header().Get("X-Up") != "ok" {
		t.Fatalf("azure webrtc ServeHTTP failed: %d", wAz.Code)
	}
	// Passthrough header (no UpstreamAPIKey) + 429 session cap
	rtcPass := NewWebRTCProxy(Options{BaseURL: upRTC.URL, MaxSessions: 1})
	rel, ok := rtcPass.px.acquireSession("tok")
	if !ok {
		t.Fatalf("acquire failed")
	}
	w429 := httptest.NewRecorder()
	reqCap := httptest.NewRequest("POST", "/v1/realtime/sessions", strings.NewReader("{}"))
	reqCap.Header.Set("Authorization", "tok")
	rtcPass.ServeHTTP(w429, reqCap)
	rel()
	if w429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", w429.Code)
	}
	// Upstream dial error -> 502
	rtcBad := NewWebRTCProxy(Options{BaseURL: "http://127.0.0.1:1", HTTPClient: &http.Client{Timeout: 50 * time.Millisecond}})
	w502 := httptest.NewRecorder()
	reqBad := httptest.NewRequest("POST", "/v1/realtime/sessions", strings.NewReader("{}"))
	reqBad.Header.Set("x-api-key", "fwd-k")
	rtcBad.ServeHTTP(w502, reqBad)
	if w502.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", w502.Code)
	}

	// End-to-end WebSocket Proxy (Gemini upstream with OpenAI client + FactSink + usage sniffing)
	upWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		_, msg, err := c.Read(ctx)
		if err != nil {
			return
		}
		if bytes.Contains(msg, []byte("turnComplete")) || len(msg) > 0 {
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"serverContent":{"modelTurn":{"parts":[{"text":"hi"}]},"turnComplete":true},"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8}}`))
		}
		time.Sleep(30 * time.Millisecond)
	}))
	defer upWS.Close()

	sink := &captureFactSink{}
	px := NewProxy(Options{
		BaseURL:         upWS.URL,
		UpstreamProto:   qw.PGemini,
		UpstreamAPIKey:  "gem-k",
		UpstreamHeaders: http.Header{"X-Extra": {"1"}},
		MaxSessions:     2,
		FactSink:        sink,
		Pricing:         qw.DefaultPricingTable(),
		OriginPatterns:  []string{"*"},
	})
	gwWS := httptest.NewServer(px)
	defer gwWS.Close()

	// Bad upstream WS -> 502
	pxBad := NewProxy(Options{BaseURL: "http://127.0.0.1:1", DialTimeout: 50 * time.Millisecond})
	wWSBad := httptest.NewRecorder()
	reqWSBad := httptest.NewRequest("GET", "/v1/realtime", nil)
	reqWSBad.Header.Set("x-goog-api-key", "gk")
	pxBad.ServeHTTP(wWSBad, reqWSBad)
	if wWSBad.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on WS dial fail, got %d", wWSBad.Code)
	}
	// Session limit -> 429
	pxCap := NewProxy(Options{BaseURL: upWS.URL, MaxSessions: 1})
	relWS, _ := pxCap.acquireSession("k")
	wWSCap := httptest.NewRecorder()
	rWSCap := httptest.NewRequest("GET", "/v1/realtime", nil)
	rWSCap.Header.Set("x-api-key", "k")
	pxCap.ServeHTTP(wWSCap, rWSCap)
	relWS()
	if wWSCap.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on WS session limit, got %d", wWSCap.Code)
	}

	// Dial live through px (OpenAI client -> Gemini upstream)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(gwWS.URL, "http") + "/v1/realtime?model=gemini-2.5-flash"
	clientConn, resp, err := websocket.Dial(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	_ = clientConn.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create"}`))
	var gotDelta, gotDone bool
	for range 3 {
		_, b, rerr := clientConn.Read(ctx)
		if rerr != nil {
			break
		}
		if bytes.Contains(b, []byte("response.text.delta")) {
			gotDelta = true
		}
		if bytes.Contains(b, []byte("response.done")) {
			gotDone = true
			break
		}
	}
	_ = clientConn.Close(websocket.StatusNormalClosure, "")
	if !gotDelta || !gotDone {
		t.Fatalf("expected delta+done from translated WS proxy: delta=%v done=%v", gotDelta, gotDone)
	}
	// Wait briefly for ServeHTTP goroutine to finish recording fact
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		sink.mu.Lock()
		n := len(sink.rows)
		sink.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sink.mu.Lock()
	if len(sink.rows) == 0 || sink.rows[0].Usage.Prompt != 12 {
		t.Fatalf("expected recorded WS fact with prompt=12, got %+v", sink.rows)
	}
	sink.mu.Unlock()
	_ = json.Valid

	// Extra fast-path & edge coverage for >=90%: rtSkipVal, rtAppendJSONStr, rtDecodeStr, rtFastGeminiModelTurnToOpenAI, Proxy defaults
	tr := newTranslator(qw.PResponses, qw.PGemini, "gemini-2.5-flash")
	trRev := newTranslator(qw.PGemini, qw.PResponses, "gpt-realtime")
	audioB64 := base64.StdEncoding.EncodeToString(makePCM16([]int16{100, 200, 300, 400}))
	_ = NewProxy(Options{BaseURL: "://invalid-url", UpstreamProto: qw.PChat})
	if hasVerSuffix("noslash") {
		t.Fatalf("hasVerSuffix(noslash)")
	}
	// rtAppendJSONStr all escape chars (\n \r \t \b \f \" \\ \x01) via response.text.delta
	deltaEsc := "{\"type\":\"response.text.delta\",\"delta\":\"a\\nb\\rc\\td\\be\\ff\\\"g\\\\h\\u0001\"}"
	outsEsc := trRev.UpstreamToClient([]byte(deltaEsc))
	if len(outsEsc) != 1 || !bytes.Contains(outsEsc[0], []byte(`\u0001`)) {
		t.Fatalf("rtAppendJSONStr escapes failed: %s", outsEsc)
	}
	// rtTopTwoStr + rtSkipVal object/array/string/scalar + truncated syntax fallbacks
	for _, tc := range []string{
		`{"extra_obj":{"nested":[1,true,"str\"esc",{"k":2}]},"extra_num":42,"type":"response.text.delta","delta":"ok"}`,
		`{"type":"input_audio_buffer.append","meta":{"a":[1,2]},"audio":"` + audioB64 + `"}`,
		`{"type":"response.text.delta","delta":"x" trailing`,
		`{"type":"response.text.delta","bad_unterm:"x"`,
		`{"type":"response.text.delta","arr":[1,2`,
		`{"type":"response.text.delta","obj":{"a":"unterm`,
		`{"type":"response.text.delta","delta":"\b\f\n\r\t\"\\\/ok"}`,
		`{"type":"response.text.delta","delta":"\q"}`,
		`{"type":"response.text.delta","delta":"unterm`,
		`{"\u0074ype":"response.text.delta","delta":"escKey"}`,
		`{"type":123,"delta":"numType"}`,
	} {
		_ = trRev.UpstreamToClient([]byte(tc))
		_ = tr.ClientToUpstream([]byte(tc))
	}
	// rtFastGeminiModelTurnToOpenAI unknown keys inside serverContent/modelTurn/parts/inlineData + malformed shapes
	for _, tc := range []string{
		`{"extra":1,"serverContent":{"role":"model","modelTurn":{"extra":true,"parts":[{"thought":true,"text":"t","inlineData":{"mimeType":"audio/pcm;rate=24000","data":"YQ==","extra":1}}]}}}`,
		`{"serverContent":{"modelTurn":{"parts":[{"inlineData":{"data":"unterm`,
		`{"serverContent":{"modelTurn":{"parts":[{`,
		`{"serverContent":{"modelTurn":{"parts":123}}}`,
		`{"serverContent":{"modelTurn":123}}`,
		`{"serverContent":123}`,
		`{"serverContent":{"modelTurn":{"parts":[{"text":"bad\q"}]}}}`,
		`{"serverContent":{"modelTurn":{"parts":[{"text":"\u0041"}]}}}`,
		`{"serverContent":{"modelTurn":{"parts":[{"inlineData":123}]}}}`,
	} {
		_ = tr.UpstreamToClient([]byte(tc))
	}
}
