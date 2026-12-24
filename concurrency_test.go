package quadwire

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// lanes: cap 2, third waits; release wakes it; cancelled waiter leaves unsent
// ---------------------------------------------------------------------------

func TestLanesQueueAndRelease(t *testing.T) {
	l := newLanes()
	l.mu.Lock()
	l.m["k"] = &lane{limit: 2}
	l.mu.Unlock()

	r1, ok1 := l.take(context.Background(), "k")
	r2, ok2 := l.take(context.Background(), "k")
	if !ok1 || !ok2 {
		t.Fatal("first two takers should hold slots")
	}
	got := make(chan bool, 1)
	go func() {
		r3, ok := l.take(context.Background(), "k")
		if ok {
			r3()
		}
		got <- ok
	}()
	select {
	case <-got:
		t.Fatal("third should wait, not be granted")
	case <-time.After(30 * time.Millisecond):
	}
	r1()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("third should acquire after release")
		}
	case <-time.After(time.Second):
		t.Fatal("release did not wake the queued taker")
	}
	r2()
}

func TestLanesAgentGoneLeavesQueue(t *testing.T) {
	l := newLanes()
	l.mu.Lock()
	l.m["k"] = &lane{limit: 1}
	l.mu.Unlock()
	rel, _ := l.take(context.Background(), "k")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		_, ok := l.take(ctx, "k")
		done <- ok
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("cancelled waiter should leave, unsent")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not wake the waiter")
	}
	rel()
}

func TestLanesUncounted(t *testing.T) {
	l := newLanes()
	rel, ok := l.take(context.Background(), "new")
	if !ok || rel == nil {
		t.Fatal("limit 0 lane never waits")
	}
	rel()
}

// ---------------------------------------------------------------------------
// keySlots: FIFO wake order; NoQueue refuses at once; defaultCap wake & cancel
// ---------------------------------------------------------------------------

func TestKeySlotsFIFO(t *testing.T) {
	g := newKeySlotGate()
	g.setCap("a", "", 1, false)
	rel, ok := g.acquire(context.Background(), "a")
	if !ok {
		t.Fatal("first acquires")
	}
	order := make(chan string, 2)
	for _, name := range []string{"w1", "w2"} {
		go func(n string) {
			r, ok := g.acquire(context.Background(), "a")
			if ok {
				order <- n
				r()
			}
		}(name)
		time.Sleep(15 * time.Millisecond)
	}
	rel()
	if first := <-order; first != "w1" {
		t.Fatalf("FIFO broken: %s woke first", first)
	}
	if second := <-order; second != "w2" {
		t.Fatalf("FIFO broken: %s woke second", second)
	}
}

func TestKeySlotsNoQueue(t *testing.T) {
	g := newKeySlotGate()
	g.setCap("a", "", 1, true)
	rel, _ := g.acquire(context.Background(), "a")
	_, ok := g.acquire(context.Background(), "a")
	if ok {
		t.Fatal("NoQueue full key should refuse at once")
	}
	rel()
}

func TestKeySlotsDefaultCapWakeAndCancelRace(t *testing.T) {
	g := newKeySlotGate()
	g.defaultCap = 1

	rel, ok := g.acquire(context.Background(), "k1")
	if !ok {
		t.Fatal("first should acquire under defaultCap")
	}
	woke := make(chan bool, 1)
	go func() {
		r, ok := g.acquire(context.Background(), "k1")
		if ok {
			r()
		}
		woke <- ok
	}()
	time.Sleep(15 * time.Millisecond)
	rel()
	select {
	case ok := <-woke:
		if !ok {
			t.Fatal("waiter under defaultCap failed to acquire")
		}
	case <-time.After(time.Second):
		t.Fatal("deadlock: wake did not honor defaultCap")
	}

	// Cancelled waiter must never leak a slot.
	rel2, _ := g.acquire(context.Background(), "k1")
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan bool, 1)
	go func() {
		_, ok := g.acquire(ctx, "k1")
		cancelled <- ok
	}()
	time.Sleep(15 * time.Millisecond)
	cancel()
	if <-cancelled {
		t.Fatal("expected cancelled waiter to fail")
	}
	rel2()

	rel3, ok := g.acquire(context.Background(), "k1")
	if !ok {
		t.Fatal("slot leaked after cancel")
	}
	rel3()
}

// ---------------------------------------------------------------------------
// sessionCap: enforces MaxSessions for both regular and socket requests
// ---------------------------------------------------------------------------

func TestSessionCapNoSocketBypass(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer up.Close()

	s := &sessionCap{defaultCap: 1, caps: map[string]int{}, out: map[string]int{}}
	rel, ok := s.enter("k", false)
	if !ok {
		t.Fatal("first enter should pass")
	}
	if _, ok2 := s.enter("k", true); ok2 {
		t.Fatal("socket=true must not bypass sessionCap")
	}
	rel()
	if _, ok3 := s.enter("k", true); !ok3 {
		t.Fatal("session should be available after release")
	}
}

// ---------------------------------------------------------------------------
// rpm: ring buffer trims at 60s+slack; exact giveBack; gateway RPM transport
// ---------------------------------------------------------------------------

func TestRPMWindow(t *testing.T) {
	w := newRPM(2)
	t0 := time.Now()
	if ok, _ := w.reserve(t0); !ok {
		t.Fatal("first in window")
	}
	if ok, _ := w.reserve(t0.Add(500 * time.Millisecond)); !ok {
		t.Fatal("second in window")
	}
	ok, after := w.reserve(t0.Add(time.Second))
	if ok {
		t.Fatal("third should be refused")
	}
	if after < 59*time.Second || after > 62*time.Second {
		t.Fatalf("retry after should open the minute: %s", after)
	}
	if ok, _ := w.reserve(t0.Add(61*time.Second + 500*time.Millisecond)); !ok {
		t.Fatal("stale window should trim")
	}
}

func TestRPMTransportAndExactGiveBack(t *testing.T) {
	w := newRPM(2)
	t1 := time.Now()
	t2 := t1.Add(10 * time.Millisecond)
	w.reserve(t1)
	w.reserve(t2)
	w.giveBack(t1) // must remove t1, keeping t2
	if w.count != 1 || !w.ring[w.head].Equal(t2) {
		t.Fatalf("giveBack removed wrong entry: count=%d head=%v", w.count, w.ring[w.head])
	}

	// Gateway RPM enforcement via X-Quadwire-Who
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer up.Close()
	g := NewGateway(Options{
		BaseURL:    up.URL,
		FactSink:   nopSink{},
		RPMWindows: map[string]int{"acct1": 1},
	})
	defer g.Close()

	req1, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	req1.Header.Set("X-Quadwire-Who", "acct1")
	rec1 := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first RPM request failed: %d", rec1.Code)
	}

	// Second request immediately should wait until ctx deadline and fail with 502/429 (context cancelled)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	req2.Header.Set("X-Quadwire-Who", "acct1")
	rec2 := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec2, req2)
	if rec2.Code == http.StatusOK {
		t.Fatal("second RPM request should have been blocked by RPM window")
	}
}

// ---------------------------------------------------------------------------
// stallGuard: parked body send cancelled at stall; GetBody resends with live ctx;
//             slow TTFT after body EOF is NOT killed
// ---------------------------------------------------------------------------

type parkedRT struct {
	mu          sync.Mutex
	calls       int
	retryCtxErr error
}

func (p *parkedRT) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	if n == 1 {
		select {
		case <-time.After(5 * time.Second):
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	p.mu.Lock()
	p.retryCtxErr = r.Context().Err()
	p.mu.Unlock()
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestStallGuardResendOnce(t *testing.T) {
	p := &parkedRT{}
	g := &stallGuard{next: p, stall: 60 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", strings.NewReader("{}"))
	res, err := g.RoundTrip(r)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("resend should succeed: res=%v err=%v", res, err)
	}
	if p.calls != 2 {
		t.Fatalf("expected one parked try + one resend, got %d", p.calls)
	}
	if p.retryCtxErr != nil {
		t.Fatalf("retry request received cancelled context: %v", p.retryCtxErr)
	}
}

func TestStallGuardSlowTTFTAfterBodyEOF(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_, _ = io.ReadAll(r.Body) // upload finishes (hits EOF)
		select {
		case <-time.After(90 * time.Millisecond): // > stall (40ms)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	g := &stallGuard{next: rt, stall: 40 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", strings.NewReader("{}"))
	res, err := g.RoundTrip(r)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("slow TTFT after body EOF was falsely killed: res=%v err=%v", res, err)
	}
}

func TestStallGuardNoGetBody(t *testing.T) {
	p := &parkedRT{}
	g := &stallGuard{next: p, stall: 60 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", strings.NewReader("{}"))
	r.GetBody = nil
	_, err := g.RoundTrip(r)
	var stalled errUploadStalled
	if !errors.As(err, &stalled) {
		t.Fatalf("expected errUploadStalled, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// wsSession: order preserved; goingAway graceful when idle, immediate when turning
// ---------------------------------------------------------------------------

func TestWSSessionOrder(t *testing.T) {
	s := &wsSession{}
	frames := [][]byte{[]byte("a"), []byte("b")}
	idx := 0
	seen := make(chan string, 2)
	turned := 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.serve(ctx,
			func(ctx context.Context) ([]byte, error) {
				if idx >= len(frames) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				b := frames[idx]
				idx++
				return b, nil
			},
			func(ctx context.Context, m socketMsg) error {
				seen <- string(m.data)
				turned++
				if turned == 2 {
					cancel()
				}
				return nil
			})
		close(done)
	}()
	for range 2 {
		select {
		case <-seen:
		case <-time.After(time.Second):
			t.Fatal("missing frame")
		}
	}
	<-done
}

func TestWSSessionGoingAway(t *testing.T) {
	s := &wsSession{}
	graceful := make(chan bool, 2)
	s.goingAway(func(g bool) { graceful <- g })
	select {
	case g := <-graceful:
		if !g {
			t.Fatal("idle socket should close gracefully")
		}
	case <-time.After(time.Second):
		t.Fatal("idle close did not fire")
	}

	s2 := &wsSession{}
	s2.mu.Lock()
	s2.turning = true
	s2.mu.Unlock()
	s2.goingAway(func(g bool) { graceful <- g })
	select {
	case g := <-graceful:
		if g {
			t.Fatal("turning socket should close immediately (graceful=false)")
		}
	case <-time.After(time.Second):
		t.Fatal("immediate close did not fire")
	}
}

// ---------------------------------------------------------------------------
// codexKept.watch & backoff
// ---------------------------------------------------------------------------

func TestCodexKeptWatchProbe(t *testing.T) {
	k := newCodexKept()
	k.probed()
	why := make(chan string, 1)
	probeSeen := make(chan bool, 1)
	go k.watch(context.Background(), time.Hour,
		func(ctx context.Context, probe bool) string {
			probeSeen <- probe
			return "dead"
		},
		func(w string) { why <- w })
	select {
	case w := <-why:
		if w != "dead" {
			t.Fatalf("die with %q", w)
		}
	case <-time.After(time.Second):
		t.Fatal("watch did not die")
	}
	if !<-probeSeen {
		t.Fatal("probe chan should mark the check as probe")
	}
}

func TestBackoff(t *testing.T) {
	if backoff(100*time.Millisecond, 1) != 100*time.Millisecond {
		t.Fatal("empties 1 is base")
	}
	if backoff(100*time.Millisecond, 3) != 400*time.Millisecond {
		t.Fatal("empties 3 is base<<2")
	}
}

// ---------------------------------------------------------------------------
// factWriter: coalesced affinity, NDJSON batched calls, inner-ring log, Close
// ---------------------------------------------------------------------------

func TestFactWriterRhythms(t *testing.T) {
	dir := t.TempDir()
	fw := newFactWriter(dir)
	fw.stick("c1", "primary")
	fw.stick("c1", "secondary")
	fw.stick("c2", "openai")
	fw.flushAffinity()
	b, err := os.ReadFile(dir + "/affinity.json")
	if err != nil {
		t.Fatal(err)
	}
	var sticks map[string]string
	_ = json.Unmarshal(b, &sticks)
	if sticks["c1"] != "secondary" || sticks["c2"] != "openai" {
		t.Fatalf("coalesced sticks wrong: %s", b)
	}

	fw.Record(Record{ID: "r1", Model: "m"})
	fw.Record(Record{ID: "r2", Model: "m"})
	fw.flushCalls()
	fw.Record(Record{ID: "r3", Model: "m"})
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(fw.callsPathF)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var rows []callRow
	for sc.Scan() {
		var row callRow
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatalf("invalid NDJSON line %q: %v", sc.Text(), err)
		}
		rows = append(rows, row)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 NDJSON rows across flushes, got %d", len(rows))
	}

	fw2 := newFactWriter(dir)
	fw2.logLine([]byte("one"))
	fw2.logLine([]byte("two"))
	_ = fw2.Close()
	b, err = os.ReadFile(fw2.logPathF)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "one\ntwo\n" {
		t.Fatalf("log ring wrong: %q", b)
	}
}

// ---------------------------------------------------------------------------
// passthrough & gateway routing/streaming/error tests
// ---------------------------------------------------------------------------

func TestPassthroughCopy(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: a\n\ndata: b\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	defer fw.Close()
	g := &Gateway{base: up.URL, rt: rtAdapter{http.DefaultTransport}, facts: fw}
	var buf strings.Builder
	res, err := g.attempt(context.Background(), writerFn{&buf},
		attempt{provider: "primary", model: "m", proto: PChat}, []byte("{}"))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("attempt: %v %v", res, err)
	}
	if buf.String() != "data: a\n\ndata: b\n\ndata: [DONE]\n\n" {
		t.Fatalf("copy wrong: %q", buf.String())
	}
	fw.callsMu.Lock()
	n := len(fw.callsQ)
	fw.callsMu.Unlock()
	if n != 1 {
		t.Fatalf("collector should take one row, got %d", n)
	}
}

func TestGatewayRoutingAndIncrementalStreaming(t *testing.T) {
	// 1. Verify upstream paths per UpstreamProto and 4xx no-retry
	for _, tc := range []struct {
		proto    string
		wantPath string
	}{
		{PAnthropic, "/v1/messages"},
		{PResponses, "/v1/responses"},
		{PGemini, "/v1beta/models/m:generateContent"},
	} {
		var gotPath string
		var hits atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			gotPath = r.URL.Path
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad"}`))
		}))
		g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: tc.proto, FactSink: nopSink{}})
		req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		_ = g.Close()
		up.Close()

		if gotPath != tc.wantPath {
			t.Fatalf("proto %s routed to %q, want %q", tc.proto, gotPath, tc.wantPath)
		}
		if hits.Load() != 1 {
			t.Fatalf("4xx should not retry, got %d hits", hits.Load())
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad") {
			t.Fatalf("4xx not forwarded: %d %s", rec.Code, rec.Body.String())
		}
	}

	// 2. Verify true incremental streaming (first chunk arrives before upstream closes)
	gate := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n")
		_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"first\"}}\n\n")
		fl.Flush()
		<-gate
		_, _ = fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		fl.Flush()
	}))
	defer up.Close()

	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PAnthropic, FactSink: nopSink{}})
	defer g.Close()
	gw := httptest.NewServer(g)
	defer gw.Close()

	resp, err := http.Post(gw.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	firstLine := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.Contains(line, "first") {
				firstLine <- line
				return
			}
		}
	}()

	select {
	case line := <-firstLine:
		if !strings.Contains(line, "first") {
			t.Fatalf("unexpected first line: %s", line)
		}
	case <-time.After(time.Second):
		close(gate)
		t.Fatal("streaming buffered until EOF instead of flushing incrementally")
	}
	close(gate)
	_, _ = io.ReadAll(resp.Body)
}

type writerFn struct{ w io.Writer }

func (f writerFn) Write(p []byte) (int, error) { return f.w.Write(p) }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUpstreamAPIKeyDoesNotLeakClientAuth(t *testing.T) {
	for _, proto := range []string{PAnthropic, PChat} {
		var gotHdr http.Header
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHdr = r.Header.Clone()
			w.Header().Set("Content-Type", "application/json")
			if proto == PAnthropic {
				_, _ = w.Write([]byte(`{"id":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
			} else {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
			}
		}))
		g := NewGateway(Options{
			BaseURL:        up.URL,
			UpstreamProto:  proto,
			UpstreamAPIKey: "real-secret",
			FactSink:       nopSink{},
		})
		req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer client-secret")
		req.Header.Set("x-api-key", "client-anth")
		req.Header.Set("x-goog-api-key", "client-gem")
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("X-Quadwire-Who", "tenant-1")

		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		_ = g.Close()
		up.Close()

		if proto == PAnthropic {
			if gotHdr.Get("x-api-key") != "real-secret" || gotHdr.Get("Authorization") != "" || gotHdr.Get("x-goog-api-key") != "" {
				t.Fatalf("anthropic auth headers leaked: %v", gotHdr)
			}
		} else {
			if gotHdr.Get("Authorization") != "Bearer real-secret" || gotHdr.Get("x-api-key") != "" || gotHdr.Get("x-goog-api-key") != "" {
				t.Fatalf("chat auth headers leaked: %v", gotHdr)
			}
		}
		if gotHdr.Get("anthropic-version") != "2023-06-01" || gotHdr.Get("X-Quadwire-Who") != "tenant-1" {
			t.Fatalf("metadata headers dropped: %v", gotHdr)
		}
	}
}

type failOnSecondWrite struct{ writes int }

func (w *failOnSecondWrite) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= 2 {
		return 0, errors.New("broken pipe")
	}
	return len(p), nil
}

type countingReader struct{ reads int }

func (r *countingReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads > 10 {
		return 0, io.EOF
	}
	copy(p, "data: chunk\n\n")
	return 13, nil
}

func TestClientDisconnectStopsPassthroughDrain(t *testing.T) {
	w := &failOnSecondWrite{}
	r := &countingReader{}
	copyWithFlush(w, r)
	if r.reads != 2 {
		t.Fatalf("expected copyWithFlush to stop on second write error, got %d reads", r.reads)
	}
}

func TestNoRetryAfterUpstream200DecodeError(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{not-valid-json`))
	}))
	defer up.Close()

	g := NewGateway(Options{BaseURL: up.URL, UpstreamProto: PAnthropic, FactSink: nopSink{}})
	defer g.Close()

	req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if hits.Load() != 1 {
		t.Fatalf("expected 1 attempt after HTTP 200 decode error, got %d", hits.Load())
	}
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on upstream decode error, got %d", rec.Code)
	}
}

func TestKeySlotGateQueueNoSliceLeak(t *testing.T) {
	g := newKeySlotGate()
	g.defaultCap = 1

	rel0, ok := g.acquire(context.Background(), "k")
	if !ok {
		t.Fatal("initial acquire failed")
	}

	const total = 128
	releases := make(chan func(), total)
	var wg sync.WaitGroup
	for range total {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, ok := g.acquire(context.Background(), "k")
			if ok {
				releases <- rel
			}
		}()
	}

	for {
		g.mu.Lock()
		n := len(g.waiters["k"])
		g.mu.Unlock()
		if n == total {
			break
		}
		time.Sleep(time.Millisecond)
	}

	rel0()
	sawShrunk := false
	for range total {
		rel := <-releases
		g.mu.Lock()
		q := g.waiters["k"]
		if len(q) > 0 && len(q) < 16 && cap(q) <= 64 {
			sawShrunk = true
		}
		g.mu.Unlock()
		rel()
	}
	wg.Wait()
	if !sawShrunk {
		t.Fatal("waiter queue never shrank backing array below 64 while draining")
	}
	g.mu.Lock()
	_, exists := g.waiters["k"]
	g.mu.Unlock()
	if exists {
		t.Fatal("waiters map entry not deleted after drain")
	}
}

func TestRPMRefusedReachable(t *testing.T) {
	w := &rpmWindow{
		ring:    make([]time.Time, 1),
		limit:   1,
		slack:   time.Second,
		longest: 200 * time.Millisecond,
	}
	rt := &rpmTransport{
		next: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}),
		windows: map[string]*rpmWindow{"k": w},
	}
	req1, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", nil)
	req1.Header.Set("X-Quadwire-Who", "k")
	if _, err := rt.RoundTrip(req1); err != nil {
		t.Fatalf("first request failed: %v", err)
	}

	req2, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", nil)
	req2.Header.Set("X-Quadwire-Who", "k")
	_, err := rt.RoundTrip(req2)
	var rr *rpmRefused
	if !errors.As(err, &rr) {
		t.Fatalf("expected *rpmRefused, got %v", err)
	}
}

func TestStallGuardSlowStreamNotCanceled(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := range 5 {
			_, _ = fmt.Fprintf(w, "data: chunk-%d\n\n", i)
			fl.Flush()
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		fl.Flush()
	}))
	defer up.Close()

	sg := &stallGuard{next: rtAdapter{http.DefaultTransport}, stall: 5 * time.Second}
	req, err := http.NewRequest(http.MethodPost, up.URL+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	res, err := sg.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip failed: %v", err)
	}
	raw, err := io.ReadAll(res.Body)
	closeErr := res.Body.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("reading slow stream failed: readErr=%v closeErr=%v", err, closeErr)
	}
	got := string(raw)
	for i := range 5 {
		want := fmt.Sprintf("data: chunk-%d", i)
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in stream body: %q", want, got)
		}
	}
	if !strings.Contains(got, "data: [DONE]") {
		t.Fatalf("missing [DONE] in stream body: %q", got)
	}
}
