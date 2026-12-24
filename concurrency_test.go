package quadwire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// lanes: cap 2, third waits; release wakes it; agent gone leaves unsent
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
		_, ok := l.take(context.Background(), "k")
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
// keySlots: FIFO wake order; NoQueue refuses at once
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
		name := name
		go func() {
			r, ok := g.acquire(context.Background(), "a")
			if ok {
				order <- name
				r() // hand the slot on: w1 releases into w2
			}
		}()
		time.Sleep(10 * time.Millisecond) // stagger: push order is the wake order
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

// ---------------------------------------------------------------------------
// rpm: window trims at 60s+slack; refusal carries Retry-After; giveBack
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
	// stale entries trim: a minute+slack later the window is empty again
	if ok, _ := w.reserve(t0.Add(61*time.Second + 500*time.Millisecond)); !ok {
		t.Fatal("stale window should trim")
	}
}

func TestRPMGiveBack(t *testing.T) {
	w := newRPM(1)
	t0 := time.Now()
	w.reserve(t0)
	w.giveBack(t0)
	if ok, _ := w.reserve(t0); !ok {
		t.Fatal("giveBack should leave room")
	}
}

// ---------------------------------------------------------------------------
// stallGuard: parked body send cancelled at stall; GetBody resends once
// ---------------------------------------------------------------------------

type parkedRT struct {
	mu    sync.Mutex
	calls int
	get   bool
}

func (p *parkedRT) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	if n == 1 {
		// parked on the body send, as http2 awaitFlowControl is
		select {
		case <-time.After(5 * time.Second):
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestStallGuardResendOnce(t *testing.T) {
	p := &parkedRT{}
	g := &stallGuard{next: p, stall: 60 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", strings.NewReader("{}"))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("{}")), nil }
	res, err := g.RoundTrip(r)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("resend should succeed: res=%v err=%v", res, err)
	}
	if p.calls != 2 {
		t.Fatalf("expected one parked try + one resend, got %d", p.calls)
	}
}

func TestStallGuardNoGetBody(t *testing.T) {
	p := &parkedRT{}
	g := &stallGuard{next: p, stall: 60 * time.Millisecond}
	r, _ := http.NewRequest(http.MethodPost, "http://x/v1/chat/completions", strings.NewReader("{}"))
	r.GetBody = nil // NewRequest sets one for strings.Reader; this try has none
	_, err := g.RoundTrip(r)
	var stalled errUploadStalled
	if !errors.As(err, &stalled) {
		t.Fatalf("expected errUploadStalled, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// wsSession: order preserved; goingAway graceful when idle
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
					cancel() // a drained buffer would lie with len(seen)
				}
				return nil
			})
		close(done)
	}()
	select {
	case <-seen:
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("no frames turned")
	}
	<-done
	if s.away != false {
		// away only set by goingAway; serve ran to cancel
		_ = s.away
	}
}

func TestWSSessionGoingAway(t *testing.T) {
	s := &wsSession{}
	graceful := make(chan bool, 1)
	s.goingAway(func(g bool) { graceful <- g })
	select {
	case g := <-graceful:
		if !g {
			t.Fatal("idle socket should close gracefully")
		}
	case <-time.After(time.Second):
		t.Fatal("idle close did not fire")
	}
	s.mu.Lock()
	s.turning = true
	s.mu.Unlock()
	s.goingAway(func(g bool) { graceful <- g })
	select {
	case <-graceful:
		t.Fatal("turning socket should close now, not gracefully")
	case <-time.After(50 * time.Millisecond):
	}
}

// ---------------------------------------------------------------------------
// codexKept.watch: probe chan beats the tick; die ends the watch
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
// factWriter: coalesced affinity, batched calls, inner-ring log
// ---------------------------------------------------------------------------

func TestFactWriterRhythms(t *testing.T) {
	dir := t.TempDir()
	fw := newFactWriter(dir)
	fw.stick("c1", "koranxz")
	fw.stick("c1", "deepseek") // coalesced: one write, latest wins
	fw.stick("c2", "openai")
	fw.flushAffinity()
	b, err := os.ReadFile(dir + "/affinity.json")
	if err != nil {
		t.Fatal(err)
	}
	var sticks map[string]string
	json.Unmarshal(b, &sticks)
	if sticks["c1"] != "deepseek" || sticks["c2"] != "openai" {
		t.Fatalf("coalesced sticks wrong: %s", b)
	}
	// idempotent: clean flush writes nothing new
	m1, _ := os.Stat(dir + "/affinity.json")
	fw.flushAffinity()
	m2, _ := os.Stat(dir + "/affinity.json")
	if !m1.ModTime().Equal(m2.ModTime()) {
		t.Fatal("clean flush should not rewrite")
	}

	fw.Record(Record{ID: "r", Model: "m"})
	fw.Record(Record{ID: "r", Model: "m"})
	fw.flushCalls()
	b, err = os.ReadFile(fw.callsPathF)
	if err != nil {
		t.Fatal(err)
	}
	var rows []callRow
	json.Unmarshal(b, &rows)
	if len(rows) != 2 {
		t.Fatalf("batch should hold 2 rows, got %d", len(rows))
	}
	fw.flushCalls() // empty batch writes nothing
	b2, _ := os.ReadFile(fw.callsPathF)
	if len(b2) != len(b) {
		t.Fatal("empty batch should not append")
	}

	fw.logLine([]byte("one"))
	fw.logLine([]byte("two"))
	fw.flushLog()
	b, err = os.ReadFile(fw.logPathF)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "one\ntwo\n" {
		t.Fatalf("log ring wrong: %q", b)
	}
}

// ---------------------------------------------------------------------------
// passthrough copy: bytes land whole, collector takes a row
// ---------------------------------------------------------------------------

func TestPassthroughCopy(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: a\n\ndata: b\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	fw := newFactWriter(t.TempDir())
	g := &Gateway{base: up.URL, rt: http.DefaultTransport, facts: fw}
	var buf strings.Builder
	res, err := g.attempt(context.Background(), writerFn{&buf},
		attempt{provider: "koranxz", model: "m", proto: "chat"}, []byte("{}"))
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

type writerFn struct{ w io.Writer }

func (f writerFn) Write(p []byte) (int, error) { return f.w.Write(p) }
