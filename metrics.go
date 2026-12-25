package quadwire

import (
	"context"
	"io"
	"net/http"
	"strconv"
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
var defaultHistLabels = []string{"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10", "30", "60"}

type atomicHistogram struct {
	bounds    []float64
	labels    []string
	buckets   []atomic.Int64
	count     atomic.Int64
	sumMicros atomic.Int64
}

func newAtomicHistogram() *atomicHistogram {
	return &atomicHistogram{
		bounds:  defaultHistBounds,
		labels:  defaultHistLabels,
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

func appendFixed6(b []byte, micros int64) []byte {
	if micros < 0 {
		b = append(b, '-')
		micros = -micros
	}
	sec := micros / 1_000_000
	frac := micros % 1_000_000
	b = strconv.AppendInt(b, sec, 10)
	b = append(b, '.')
	var d [6]byte
	for i := 5; i >= 0; i-- {
		d[i] = byte('0' + frac%10)
		frac /= 10
	}
	return append(b, d[:]...)
}

func appendPromCounterLine(b []byte, line string, v int64) []byte {
	b = append(b, line...)
	b = strconv.AppendInt(b, v, 10)
	return append(b, '\n')
}

func (h *atomicHistogram) writePrometheus(b []byte, name, help string) []byte {
	b = append(b, "# HELP "...)
	b = append(b, name...)
	b = append(b, ' ')
	b = append(b, help...)
	b = append(b, "\n# TYPE "...)
	b = append(b, name...)
	b = append(b, " histogram\n"...)
	var cum int64
	for i := range h.bounds {
		cum += h.buckets[i].Load()
		b = append(b, name...)
		b = append(b, `_bucket{le="`...)
		b = append(b, h.labels[i]...)
		b = append(b, `"} `...)
		b = strconv.AppendInt(b, cum, 10)
		b = append(b, '\n')
	}
	cum += h.buckets[len(h.bounds)].Load()
	b = append(b, name...)
	b = append(b, `_bucket{le="+Inf"} `...)
	b = strconv.AppendInt(b, cum, 10)
	b = append(b, '\n')
	b = append(b, name...)
	b = append(b, "_sum "...)
	b = appendFixed6(b, h.sumMicros.Load())
	b = append(b, '\n')
	b = append(b, name...)
	b = append(b, "_count "...)
	b = strconv.AppendInt(b, h.count.Load(), 10)
	return append(b, '\n')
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
		b := make([]byte, 0, 2048)
		b = appendPromCounterLine(b, "# TYPE quadwire_requests_total counter\nquadwire_requests_total ", st.RequestsTotal)
		b = appendPromCounterLine(b, "# TYPE quadwire_passthrough_total counter\nquadwire_passthrough_total ", st.PassthroughTotal)
		b = appendPromCounterLine(b, "# TYPE quadwire_translate_total counter\nquadwire_translate_total ", st.TranslateTotal)
		b = appendPromCounterLine(b, "# TYPE quadwire_failovers_total counter\nquadwire_failovers_total ", st.FailoversTotal)
		b = appendPromCounterLine(b, "# TYPE quadwire_cache_hits_total counter\nquadwire_cache_hits_total ", st.CacheHitsTotal)
		b = append(b, "# TYPE quadwire_errors_total counter\n"...)
		b = appendPromCounterLine(b, `quadwire_errors_total{kind="4xx"} `, st.Errors4xx)
		b = appendPromCounterLine(b, `quadwire_errors_total{kind="429"} `, st.Errors429)
		b = appendPromCounterLine(b, `quadwire_errors_total{kind="5xx"} `, st.Errors5xx)
		b = appendPromCounterLine(b, `quadwire_errors_total{kind="transport"} `, st.ErrorsTransport)
		b = append(b, "# TYPE quadwire_tokens_total counter\n"...)
		b = appendPromCounterLine(b, `quadwire_tokens_total{kind="prompt"} `, st.PromptTokens)
		b = appendPromCounterLine(b, `quadwire_tokens_total{kind="completion"} `, st.CompletionTokens)
		b = appendPromCounterLine(b, `quadwire_tokens_total{kind="cached_read"} `, st.CachedReadTokens)
		b = appendPromCounterLine(b, `quadwire_tokens_total{kind="reasoning"} `, st.ReasoningTokens)
		b = append(b, "# TYPE quadwire_cost_usd_total counter\nquadwire_cost_usd_total "...)
		b = appendFixed6(b, st.TotalCostMicros)
		b = append(b, '\n')
		if g.histos != nil {
			b = g.histos.e2e.writePrometheus(b, "quadwire_e2e_seconds", "End-to-end request latency in seconds.")
			b = g.histos.ttft.writePrometheus(b, "quadwire_ttft_seconds", "Time to first token in seconds.")
			b = g.histos.tpot.writePrometheus(b, "quadwire_tpot_seconds", "Time per output token in seconds.")
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write(b)
	})
}
