// Package consumer is the open-source gate: an external module that sees
// quadwire only through its public surface. If an exported field hides an
// unexported type, or the API is not enough to run a gateway, this file
// fails to compile or fails here.
package consumer_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	quadwire "github.com/alex179/quadwire"
)

type captureSink struct{ rows []quadwire.Record }

func (c *captureSink) Record(rec quadwire.Record) { c.rows = append(c.rows, rec) }

type countingRT struct {
	inner http.RoundTripper
	n     int
}

func (c *countingRT) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n++
	return c.inner.RoundTrip(r)
}

func TestConsumerGateway(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"pong.\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"))
	}))
	defer up.Close()

	sink := &captureSink{}
	rt := &countingRT{inner: http.DefaultTransport}
	g := quadwire.NewGateway(quadwire.Options{
		BaseURL:        up.URL,
		RT:             rt,
		FactSink:       sink,
		KeyConcurrency: 4,
		RPMWindows:     map[string]int{"up": 60},
	})
	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)

	if !strings.Contains(rec.Body.String(), "[DONE]") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	if rt.n != 1 {
		t.Fatalf("transport saw %d requests", rt.n)
	}
	if len(sink.rows) != 1 || sink.rows[0].Usage.Prompt != 4 {
		t.Fatalf("sink: %+v", sink.rows)
	}
}

func TestConsumerProtocolSurface(t *testing.T) {
	req, err := quadwire.Parse(quadwire.PChat, []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Model = "m2"
	out, err := quadwire.Build(quadwire.PAnthropic, req)
	if err != nil {
		t.Fatal(err)
	}
	back, err := quadwire.Parse(quadwire.PAnthropic, out)
	if err != nil {
		t.Fatal(err)
	}
	if back.Model != "m2" || !back.Stream {
		t.Fatalf("roundtrip: %+v", back)
	}
	u := quadwire.Sniff(quadwire.PResponses, []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":9,\"output_tokens\":3}}}\n\n"))
	if u == nil || u.Prompt != 9 || u.Protocol != quadwire.PResponses {
		t.Fatalf("sniff: %+v", u)
	}
	if quadwire.ProtoOfPath("/v1/messages") != quadwire.PAnthropic {
		t.Fatal("proto of path")
	}
}
