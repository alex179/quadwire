package quadwire

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TraceInfo describes a gateway request passed to TraceHook.Start.
type TraceInfo struct {
	Model         string
	ClientProto   string
	UpstreamProto string
	Candidate     string
	Stream        bool
}

// TraceResult reports final timing, status, and token/cost outcome to TraceHook.
type TraceResult struct {
	StatusCode int
	Usage      Usage
	CostUSD    float64
	TTFT       time.Duration
	Duration   time.Duration
	CacheHit   bool
	Err        error
}

// TraceHook observes request lifecycles for distributed tracing (e.g. OTel).
type TraceHook interface {
	Start(ctx context.Context, info TraceInfo) (context.Context, func(TraceResult))
}

var defaultHistBounds = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

type atomicHistogram struct {
	bounds    []float64
	buckets   []atomic.Int64
	count     atomic.Int64
	sumMicros atomic.Int64
}

func newAtomicHistogram() *atomicHistogram {
	return &atomicHistogram{
		bounds:  defaultHistBounds,
		buckets: make([]atomic.Int64, len(defaultHistBounds)+1),
	}
}

func (h *atomicHistogram) observe(d time.Duration) {
	if h == nil || d < 0 {
		return
	}
	secs := d.Seconds()
	h.count.Add(1)
	h.sumMicros.Add(d.Microseconds())
	placed := false
	for i, b := range h.bounds {
		if secs <= b {
			h.buckets[i].Add(1)
			placed = true
			break
		}
	}
	if !placed {
		h.buckets[len(h.bounds)].Add(1)
	}
}

func (h *atomicHistogram) writePrometheus(sb *strings.Builder, name, help string) {
	sb.WriteString("# HELP ")
	sb.WriteString(name)
	sb.WriteByte(' ')
	sb.WriteString(help)
	sb.WriteByte('\n')
	sb.WriteString("# TYPE ")
	sb.WriteString(name)
	sb.WriteString(" histogram\n")
	var cum int64
	for i, b := range h.bounds {
		cum += h.buckets[i].Load()
		fmt.Fprintf(sb, "%s_bucket{le=\"%g\"} %d\n", name, b, cum)
	}
	cum += h.buckets[len(h.bounds)].Load()
	fmt.Fprintf(sb, "%s_bucket{le=\"+Inf\"} %d\n", name, cum)
	fmt.Fprintf(sb, "%s_sum %.6f\n", name, float64(h.sumMicros.Load())/1e6)
	fmt.Fprintf(sb, "%s_count %d\n", name, h.count.Load())
}

type gatewayHistograms struct {
	e2e  *atomicHistogram
	ttft *atomicHistogram
	tpot *atomicHistogram
}

func newGatewayHistograms() *gatewayHistograms {
	return &gatewayHistograms{
		e2e:  newAtomicHistogram(),
		ttft: newAtomicHistogram(),
		tpot: newAtomicHistogram(),
	}
}

type ttftWriter struct {
	dst     io.Writer
	fl      http.Flusher
	start   time.Time
	mu      sync.Mutex
	firstAt time.Time
	sawAny  bool
}

func newTTFTWriter(dst io.Writer, start time.Time) *ttftWriter {
	fl, _ := dst.(http.Flusher)
	return &ttftWriter{dst: dst, fl: fl, start: start}
}

func (w *ttftWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.mu.Lock()
		if !w.sawAny {
			w.sawAny = true
			w.firstAt = time.Now()
		}
		w.mu.Unlock()
	}
	return w.dst.Write(p)
}

func (w *ttftWriter) Flush() {
	if w.fl != nil {
		w.fl.Flush()
	}
}

func (w *ttftWriter) ttft() (time.Duration, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.sawAny || w.firstAt.Before(w.start) {
		return 0, false
	}
	return w.firstAt.Sub(w.start), true
}

func (w *ttftWriter) tpot(completionTokens int) (time.Duration, bool) {
	if completionTokens <= 1 {
		return 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.sawAny {
		return 0, false
	}
	tail := time.Since(w.firstAt)
	if tail <= 0 {
		return 0, false
	}
	return tail / time.Duration(completionTokens-1), true
}

// PrometheusHandler returns an http.Handler serving gateway counters, cost,
// and TTFT/TPOT/E2E histograms in Prometheus text exposition format.
func (g *Gateway) PrometheusHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := g.Stats()
		var sb strings.Builder
		sb.WriteString("# TYPE quadwire_requests_total counter\n")
		fmt.Fprintf(&sb, "quadwire_requests_total %d\n", st.RequestsTotal)
		sb.WriteString("# TYPE quadwire_passthrough_total counter\n")
		fmt.Fprintf(&sb, "quadwire_passthrough_total %d\n", st.PassthroughTotal)
		sb.WriteString("# TYPE quadwire_translate_total counter\n")
		fmt.Fprintf(&sb, "quadwire_translate_total %d\n", st.TranslateTotal)
		sb.WriteString("# TYPE quadwire_failovers_total counter\n")
		fmt.Fprintf(&sb, "quadwire_failovers_total %d\n", st.FailoversTotal)
		sb.WriteString("# TYPE quadwire_cache_hits_total counter\n")
		fmt.Fprintf(&sb, "quadwire_cache_hits_total %d\n", st.CacheHitsTotal)
		sb.WriteString("# TYPE quadwire_errors_total counter\n")
		fmt.Fprintf(&sb, "quadwire_errors_total{kind=\"4xx\"} %d\n", st.Errors4xx)
		fmt.Fprintf(&sb, "quadwire_errors_total{kind=\"429\"} %d\n", st.Errors429)
		fmt.Fprintf(&sb, "quadwire_errors_total{kind=\"5xx\"} %d\n", st.Errors5xx)
		fmt.Fprintf(&sb, "quadwire_errors_total{kind=\"transport\"} %d\n", st.ErrorsTransport)
		sb.WriteString("# TYPE quadwire_tokens_total counter\n")
		fmt.Fprintf(&sb, "quadwire_tokens_total{kind=\"prompt\"} %d\n", st.PromptTokens)
		fmt.Fprintf(&sb, "quadwire_tokens_total{kind=\"completion\"} %d\n", st.CompletionTokens)
		fmt.Fprintf(&sb, "quadwire_tokens_total{kind=\"cached_read\"} %d\n", st.CachedReadTokens)
		fmt.Fprintf(&sb, "quadwire_tokens_total{kind=\"reasoning\"} %d\n", st.ReasoningTokens)
		sb.WriteString("# TYPE quadwire_cost_usd_total counter\n")
		fmt.Fprintf(&sb, "quadwire_cost_usd_total %.6f\n", float64(st.TotalCostMicros)/1e6)
		if g.histos != nil {
			g.histos.e2e.writePrometheus(&sb, "quadwire_e2e_seconds", "End-to-end request latency in seconds.")
			g.histos.ttft.writePrometheus(&sb, "quadwire_ttft_seconds", "Time to first token in seconds.")
			g.histos.tpot.writePrometheus(&sb, "quadwire_tpot_seconds", "Time per output token in seconds.")
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = io.WriteString(w, sb.String())
	})
}
