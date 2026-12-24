package quadwire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sliceSink struct {
	mu   sync.Mutex
	rows []Record
}

func (s *sliceSink) Record(r Record) {
	s.mu.Lock()
	s.rows = append(s.rows, r)
	s.mu.Unlock()
}

func TestPerfHighConcurrencyLoad(t *testing.T) {
	runtime.GC()
	baseGoroutines := runtime.NumGoroutine()

	upChat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(benchSSE)
	}))
	defer upChat.Close()

	upAnth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7}}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"pong.\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		))
	}))
	defer upAnth.Close()

	sinkPass := &sliceSink{}
	sinkTrans := &sliceSink{}
	gwPass := NewGateway(Options{
		BaseURL:        upChat.URL,
		UpstreamProto:  PChat,
		KeyConcurrency: 16,
		MaxSessions:    32,
		FactSink:       sinkPass,
	})
	gwTrans := NewGateway(Options{
		BaseURL:        upAnth.URL,
		UpstreamProto:  PAnthropic,
		KeyConcurrency: 16,
		MaxSessions:    32,
		FactSink:       sinkTrans,
	})

	const workers = 32
	const perWorker = 10
	latencies := make([]time.Duration, workers*perWorker)
	var errCount atomic.Int64
	var wg sync.WaitGroup

	start := time.Now()
	for w := range workers {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for i := range perWorker {
				idx := wid*perWorker + i
				t0 := time.Now()
				req, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(benchChatBody))
				req.Header.Set("Authorization", fmt.Sprintf("key-%d", wid%8))
				rec := httptest.NewRecorder()
				if (wid+i)%2 == 0 {
					gwPass.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("[DONE]")) {
						errCount.Add(1)
					}
				} else {
					gwTrans.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"content":"pong."`)) {
						errCount.Add(1)
					}
				}
				latencies[idx] = time.Since(t0)
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	_ = gwPass.Close()
	_ = gwTrans.Close()
	upChat.Close()
	upAnth.Close()

	if errCount.Load() != 0 {
		t.Fatalf("high-concurrency load had %d errors", errCount.Load())
	}
	totalRows := len(sinkPass.rows) + len(sinkTrans.rows)
	if totalRows != workers*perWorker {
		t.Fatalf("fact rows mismatch: got %d, want %d", totalRows, workers*perWorker)
	}
	for _, r := range sinkPass.rows {
		if r.Usage.Prompt == 0 {
			t.Fatalf("passthrough row missing usage: %+v", r)
		}
	}
	for _, r := range sinkTrans.rows {
		if r.Usage.Prompt == 0 || r.Usage.Completion == 0 {
			t.Fatalf("translate row missing usage: %+v", r)
		}
	}

	slices.Sort(latencies)
	p50 := latencies[len(latencies)*50/100]
	p95 := latencies[len(latencies)*95/100]
	p99 := latencies[len(latencies)*99/100]
	maxLat := latencies[len(latencies)-1]
	rps := float64(workers*perWorker) / elapsed.Seconds()
	t.Logf("load: %d reqs in %s (%.1f req/s) p50=%s p95=%s p99=%s max=%s",
		workers*perWorker, elapsed.Round(time.Millisecond), rps, p50, p95, p99, maxLat)

	// Poll briefly for background HTTP server/transport goroutines to exit.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: base=%d after=%d", baseGoroutines, runtime.NumGoroutine())
}

// sseChunkGenReader generates N Chat SSE chunks lazily without pre-allocating
// the full stream in memory.
type sseChunkGenReader struct {
	total int
	idx   int
	cur   []byte
	pos   int
}

func (r *sseChunkGenReader) Read(p []byte) (int, error) {
	for r.pos >= len(r.cur) {
		if r.idx > r.total+1 {
			return 0, io.EOF
		}
		switch {
		case r.idx < r.total:
			r.cur = []byte("data: {\"choices\":[{\"delta\":{\"content\":\"tok\"}}]}\n\n")
		case r.idx == r.total:
			r.cur = []byte(fmt.Sprintf("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":%d}}\n\n", r.total))
		default:
			r.cur = []byte("data: [DONE]\n\n")
		}
		r.idx++
		r.pos = 0
	}
	n := copy(p, r.cur[r.pos:])
	r.pos += n
	return n, nil
}

func TestPerfStreamingMemoryBounded(t *testing.T) {
	const chunks = 20000

	// 1. Streaming TranslateStream into io.Discard must use O(1) heap memory.
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	u, err := TranslateStream(PChat, PAnthropic, &sseChunkGenReader{total: chunks}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.Prompt != 1000 || u.Completion != chunks {
		t.Fatalf("stream usage mismatch: %+v", u)
	}

	runtime.GC()
	runtime.ReadMemStats(&mAfter)
	var delta uint64
	if mAfter.HeapAlloc > mBefore.HeapAlloc {
		delta = mAfter.HeapAlloc - mBefore.HeapAlloc
	}
	if delta > 16<<20 {
		t.Fatalf("TranslateStream retained excessive heap: %d bytes", delta)
	}

	// 2. Streaming usageSniffer across 20,000 chunks must also stay bounded.
	sn := newUsageSniffer(PChat)
	if _, err := io.Copy(sn, &sseChunkGenReader{total: chunks}); err != nil {
		t.Fatal(err)
	}
	su := sn.Finish()
	if su == nil || su.Prompt != 1000 || su.Completion != chunks {
		t.Fatalf("sniffer usage mismatch: %+v", su)
	}
	t.Logf("20k-chunk stream heap delta=%d KB", delta/1024)
}

func TestPerfAllocationBudgets(t *testing.T) {
	if raceDetector {
		t.Skip("allocation budgets are measured without -race instrumentation")
	}

	largeBody := []byte(fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":%q}]}`, strings.Repeat("x", 256*1024)))
	if a := testing.AllocsPerRun(50, func() {
		if m := peekModel(largeBody); m != "gpt-4o" {
			t.Fatalf("bad model: %q", m)
		}
	}); a > 1 {
		t.Fatalf("peekModel alloc budget exceeded: %.1f > 1", a)
	}

	w := newRPM(1000)
	t0 := time.Now()
	if a := testing.AllocsPerRun(50, func() {
		ok, _ := w.reserve(t0)
		if !ok {
			t.Fatal("reserve failed")
		}
		w.giveBack(t0)
	}); a > 0 {
		t.Fatalf("rpmWindow reserve/giveBack alloc budget exceeded: %.1f > 0", a)
	}

	sse500 := buildBenchChatSSE(500)
	if a := testing.AllocsPerRun(50, func() {
		u := Sniff(PChat, sse500)
		if u == nil || u.Completion != 500 {
			t.Fatalf("sniff failed: %+v", u)
		}
	}); a > 10 {
		t.Fatalf("Sniff(500 chunks) alloc budget exceeded: %.1f > 10", a)
	}

	gate := newKeySlotGate()
	gate.defaultCap = 100
	ctx := context.Background()
	if a := testing.AllocsPerRun(50, func() {
		rel, ok := gate.acquire(ctx, "k1")
		if !ok {
			t.Fatal("acquire failed")
		}
		rel()
	}); a > 2 {
		t.Fatalf("keySlotGate acquire/release alloc budget exceeded: %.1f > 2", a)
	}

	fw := newFactWriter(t.TempDir())
	defer fw.Close()
	rec := Record{ID: "r1", Provider: "p", Model: "m", Usage: Usage{Prompt: 10, Completion: 20, Counted: true}}
	fw.Record(rec) // pre-warm slice
	if a := testing.AllocsPerRun(50, func() {
		fw.Record(rec)
	}); a > 1 {
		t.Fatalf("fileSink.Record alloc budget exceeded: %.1f > 1", a)
	}

	sse200 := buildBenchChatSSE(200)
	if a := testing.AllocsPerRun(20, func() {
		u, err := TranslateStream(PChat, PAnthropic, bytes.NewReader(sse200), io.Discard)
		if err != nil || u == nil || u.Completion != 200 {
			t.Fatalf("TranslateStream failed: %+v %v", u, err)
		}
	}); a > 1200 {
		t.Fatalf("TranslateStream(200 tokens) alloc budget exceeded: %.1f > 1200", a)
	}
}

func TestPerfSlotContentionAndNoLeaks(t *testing.T) {
	gate := newKeySlotGate()
	gate.defaultCap = 4

	var active, maxActive atomic.Int64
	var wg sync.WaitGroup
	for g := range 40 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 10 {
				ctx := context.Background()
				var cancel context.CancelFunc
				if (id+i)%5 == 0 {
					ctx, cancel = context.WithTimeout(ctx, 2*time.Millisecond)
				}
				rel, ok := gate.acquire(ctx, "hot")
				if cancel != nil {
					cancel()
				}
				if ok {
					cur := active.Add(1)
					for {
						prev := maxActive.Load()
						if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
							break
						}
					}
					time.Sleep(time.Millisecond)
					active.Add(-1)
					rel()
				}
			}
		}(g)
	}
	wg.Wait()

	if maxActive.Load() > 4 {
		t.Fatalf("concurrency cap violated: maxActive=%d > 4", maxActive.Load())
	}
	gate.mu.Lock()
	remOut := gate.out["hot"]
	remWaiters := len(gate.waiters["hot"])
	gate.mu.Unlock()
	if remOut != 0 || remWaiters != 0 {
		t.Fatalf("slot leak after contention: out=%d waiters=%d", remOut, remWaiters)
	}
}

func TestPerfFactWriterSustainedLoad(t *testing.T) {
	dir := t.TempDir()
	fw := newFactWriter(dir)

	const writers = 20
	const perWriter = 500
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range perWriter {
				fw.Record(Record{
					ID:       fmt.Sprintf("r-%d-%d", id, i),
					Provider: "p",
					Model:    "m",
					Usage:    Usage{Prompt: 10, Completion: 5, Counted: true},
					At:       time.Now(),
				})
			}
		}(w)
	}
	wg.Wait()
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(fw.callsPathF)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	lines := 0
	for sc.Scan() {
		var row callRow
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatalf("corrupt NDJSON line %d: %v", lines, err)
		}
		lines++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if lines == 0 {
		t.Fatal("expected persisted NDJSON rows")
	}
	t.Logf("factwriter persisted %d valid NDJSON lines across %d concurrent sends", lines, writers*perWriter)
}
