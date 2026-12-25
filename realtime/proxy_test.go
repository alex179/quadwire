package realtime

import (
	"context"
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

type memSink struct {
	mu   sync.Mutex
	rows []qw.Record
}

func (s *memSink) Record(r qw.Record) {
	s.mu.Lock()
	s.rows = append(s.rows, r)
	s.mu.Unlock()
}

func (s *memSink) list() []qw.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]qw.Record, len(s.rows))
	copy(out, s.rows)
	return out
}

func TestRealtimePassthroughUsageAndAuth(t *testing.T) {
	var gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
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
		_ = c.Write(ctx, websocket.MessageText, msg)
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"response.done","response":{"usage":{"input_tokens":12,"output_tokens":7,"input_tokens_details":{"cached_tokens":3}}}}`))
		_, _, _ = c.Read(ctx)
	}))
	defer up.Close()

	sink := &memSink{}
	px := NewProxy(Options{
		BaseURL:        up.URL,
		UpstreamProto:  qw.PResponses,
		UpstreamAPIKey: "secret-up-key",
		FactSink:       sink,
		OriginPatterns: []string{"*"},
	})
	gw := httptest.NewServer(px)
	defer gw.Close()

	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/realtime?model=gpt-realtime"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer caller-secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create"}`)); err != nil {
		t.Fatal(err)
	}
	_, f1, err := c.Read(ctx)
	if err != nil || string(f1) != `{"type":"response.create"}` {
		t.Fatalf("unexpected frame 1: %q err=%v", f1, err)
	}
	_, f2, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(f2), `"response.done"`) {
		t.Fatalf("unexpected frame 2: %q err=%v", f2, err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "done")

	if gotAuth != "Bearer secret-up-key" {
		t.Fatalf("upstream auth leaked or mismatched: %q", gotAuth)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(sink.list()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	rows := sink.list()
	if len(rows) != 1 || rows[0].Usage.Prompt != 12 || rows[0].Usage.Completion != 7 || rows[0].Usage.CachedRead != 3 {
		t.Fatalf("usage record wrong: %+v", rows)
	}
}

func TestRealtimeCrossProtocolOpenAIToGemini(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gem-key" {
			http.Error(w, "missing gem key", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		_, fSetup, err := c.Read(ctx)
		if err != nil {
			return
		}
		var su struct {
			Setup struct {
				Model string `json:"model"`
			} `json:"setup"`
		}
		if json.Unmarshal(fSetup, &su) != nil || !strings.HasPrefix(su.Setup.Model, "models/") {
			t.Errorf("expected Gemini setup frame, got %s", fSetup)
			return
		}
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
		_, _, _ = c.Read(ctx) // clientContent text
		_, _, _ = c.Read(ctx) // turnComplete
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"serverContent":{"modelTurn":{"parts":[{"text":"hi from gemini"}]},"turnComplete":true},"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4}}`))
		_, _, _ = c.Read(ctx)
	}))
	defer up.Close()

	px := NewProxy(Options{
		BaseURL:        up.URL,
		UpstreamProto:  qw.PGemini,
		UpstreamAPIKey: "gem-key",
		OriginPatterns: []string{"*"},
	})
	gw := httptest.NewServer(px)
	defer gw.Close()

	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/realtime?model=gemini-2.5-flash"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(websocket.StatusNormalClosure, "done")

	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.update","session":{"instructions":"be concise"}}`))
	_, fUpdated, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(fUpdated), `"session.updated"`) {
		t.Fatalf("expected session.updated, got %q err=%v", fUpdated, err)
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create"}`))

	_, fDelta, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(fDelta), `"hi from gemini"`) {
		t.Fatalf("expected response.text.delta, got %q err=%v", fDelta, err)
	}
	_, fDone, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(fDone), `"response.done"`) {
		t.Fatalf("expected response.done, got %q err=%v", fDone, err)
	}
}

func TestRealtimeMaxSessions(t *testing.T) {
	gate := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusNormalClosure, "")
		<-gate
	}))
	defer up.Close()
	defer close(gate)

	px := NewProxy(Options{
		BaseURL:        up.URL,
		UpstreamProto:  qw.PResponses,
		MaxSessions:    1,
		OriginPatterns: []string{"*"},
	})
	gw := httptest.NewServer(px)
	defer gw.Close()

	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/realtime"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c1, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer k1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close(websocket.StatusNormalClosure, "")

	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer k1"}},
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on second concurrent session, err=%v resp=%v", err, resp)
	}
}

func TestRealtimeToolsVoiceInterruptAndPCMResampling(t *testing.T) {
	// PCM16 24kHz -> 16kHz -> 24kHz resampling shape check
	in := make([]byte, 480*2) // 20ms @ 24kHz = 480 samples
	for i := range 480 {
		v := uint16(int16(i * 10))
		in[i*2] = byte(v)
		in[i*2+1] = byte(v >> 8)
	}
	down := ResamplePCM16(in, 24000, 16000)
	if len(down) != 320*2 {
		t.Fatalf("downsampled bytes=%d, want 640", len(down))
	}
	up := ResamplePCM16(down, 16000, 24000)
	if len(up) != 480*2 {
		t.Fatalf("upsampled bytes=%d, want 960", len(up))
	}

	tr := newTranslator(qw.PResponses, qw.PGemini, "gemini-2.5-flash")
	setupFrames := tr.ClientToUpstream([]byte(`{"type":"session.update","session":{"instructions":"sys","voice":"Puck","modalities":["audio","text"],"tools":[{"type":"function","name":"get_weather","description":"weather","parameters":{"type":"object"}}]}}`))
	if len(setupFrames) != 1 || !strings.Contains(string(setupFrames[0]), `"functionDeclarations"`) || !strings.Contains(string(setupFrames[0]), `"Puck"`) {
		t.Fatalf("unexpected setup translation: %s", setupFrames)
	}

	b6424 := ResamplePCM16Base64("", 24000, 16000)
	_ = b6424
	appendFrames := tr.ClientToUpstream([]byte(`{"type":"input_audio_buffer.append","audio":"` + func() string {
		// 4 bytes = 2 samples -> downsamples to 1 or 2 samples
		return "AAAAAA=="
	}() + `"}`))
	if len(appendFrames) != 1 || !strings.Contains(string(appendFrames[0]), `audio/pcm;rate=16000`) {
		t.Fatalf("unexpected audio append translation: %s", appendFrames)
	}

	if cancelFrames := tr.ClientToUpstream([]byte(`{"type":"response.cancel"}`)); len(cancelFrames) != 1 || !strings.Contains(string(cancelFrames[0]), `"activityEnd"`) {
		t.Fatalf("unexpected cancel translation: %s", cancelFrames)
	}

	upFrames := tr.UpstreamToClient([]byte(`{"serverContent":{"interrupted":true},"toolCall":{"functionCalls":[{"id":"c1","name":"get_weather","args":{"city":"BJ"}}]}}`))
	joined := ""
	for _, f := range upFrames {
		joined += string(f) + "\n"
	}
	if !strings.Contains(joined, `"input_audio_buffer.speech_started"`) || !strings.Contains(joined, `"response.cancelled"`) || !strings.Contains(joined, `"function_call"`) {
		t.Fatalf("unexpected upstream interrupt/tool translation: %s", joined)
	}
}

func TestRealtimeAzureAuthAndDeploymentURL(t *testing.T) {
	var gotURI, gotKey, gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.URL.RequestURI()
		gotKey = r.Header.Get("api-key")
		gotAuth = r.Header.Get("Authorization")
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusNormalClosure, "")
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.created"}`))
		_, _, _ = c.Read(r.Context())
	}))
	defer up.Close()

	px := NewProxy(Options{
		BaseURL:         up.URL,
		UpstreamProto:   qw.PResponses,
		UpstreamDialect: qw.DialectAzure,
		UpstreamAPIKey:  "az-ws-secret",
		APIVersion:      "2024-10-01-preview",
		OriginPatterns:  []string{"*"},
	})
	gw := httptest.NewServer(px)
	defer gw.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(gw.URL, "http")+"/v1/realtime?model=gpt-4o-realtime", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(msg), `"session.created"`) {
		t.Fatalf("azure session failed: %q err=%v", msg, err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")

	if !strings.HasPrefix(gotURI, "/openai/realtime?") || !strings.Contains(gotURI, "api-version=2024-10-01-preview") || !strings.Contains(gotURI, "deployment=gpt-4o-realtime") {
		t.Fatalf("azure WS URI mismatch: %q", gotURI)
	}
	if gotKey != "az-ws-secret" || gotAuth != "" {
		t.Fatalf("azure WS auth mismatch: api-key=%q auth=%q", gotKey, gotAuth)
	}
}

func TestRealtimeClearTruncateAndImageFrame(t *testing.T) {
	tr := newTranslator(qw.PResponses, qw.PGemini, "gemini-2.5-flash")
	if out := tr.ClientToUpstream([]byte(`{"type":"input_audio_buffer.clear"}`)); len(out) != 1 || !strings.Contains(string(out[0]), "activityEnd") {
		t.Fatalf("clear mismatch: %s", out)
	}
	if out := tr.ClientToUpstream([]byte(`{"type":"conversation.item.truncate"}`)); len(out) != 1 || !strings.Contains(string(out[0]), "activityEnd") {
		t.Fatalf("truncate mismatch: %s", out)
	}
	imgFrames := tr.ClientToUpstream([]byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/4AAQ"},{"type":"input_text","text":"look"}]}}`))
	if len(imgFrames) != 2 || !strings.Contains(string(imgFrames[0]), `"mediaChunks"`) || !strings.Contains(string(imgFrames[1]), `"look"`) {
		t.Fatalf("image+text item mismatch: %s", imgFrames)
	}
}

func TestWebRTCProxySessionsAndSDP(t *testing.T) {
	var gotPath, gotCT, gotAuth, gotSDP string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotCT = r.Header.Get("Content-Type")
		gotAuth = r.Header.Get("Authorization")
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		gotSDP = string(b)
		w.Header().Set("Content-Type", "application/sdp")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\n"))
	}))
	defer up.Close()

	rtc := NewWebRTCProxy(Options{
		BaseURL:        up.URL,
		UpstreamAPIKey: "rtc-up-secret",
	})
	gw := httptest.NewServer(rtc)
	defer gw.Close()

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/realtime/calls?model=gpt-realtime", strings.NewReader("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\n"))
	req.Header.Set("Content-Type", "application/sdp")
	req.Header.Set("Authorization", "Bearer caller-secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("webrtc calls status=%d", res.StatusCode)
	}
	if gotPath != "/v1/realtime/calls?model=gpt-realtime" || gotCT != "application/sdp" || gotAuth != "Bearer rtc-up-secret" || !strings.Contains(gotSDP, "v=0") {
		t.Fatalf("webrtc proxy mismatch: path=%q ct=%q auth=%q sdp=%q", gotPath, gotCT, gotAuth, gotSDP)
	}
}
