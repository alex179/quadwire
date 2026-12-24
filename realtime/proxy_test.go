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
