package quadwire

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The public surface: Options, NewGateway, Handler, ServeHTTP, Close, FactSink.
// Everything else — the guard chain, the slots, the RPM window, the
// transport chain, the IR — is internal; a caller configures and runs it.

// Version is the SDK version.
const Version = "0.7.0"

// defaultMaxBodyBytes caps incoming request bodies at 32 MiB.
const defaultMaxBodyBytes int64 = 32 << 20

// Record is one request's fact row: what the fact writer keeps and what a
// FactSink sees. Usage is the sniffed or decoded usage; Counted says it
// came off the wire.
type Record struct {
	ID            string
	Provider      string
	Model         string
	ClientProto   string
	UpstreamProto string
	Stream        bool
	Usage         Usage
	CostUSD       float64
	At            time.Time
}

// FactSink receives Record rows. The file sink (DataDir) writes coalesced
// affinity, batched call rows, and an inner-ring log. A nil Options.FactSink
// means the file sink.
type FactSink interface {
	Record(rec Record)
}

// Options configures NewGateway.
type Options struct {
	// BaseURL is the upstream origin. Empty means https://api.openai.com.
	BaseURL string
	// RT is the transport the chain sits on. Nil means http.DefaultTransport.
	RT http.RoundTripper
	// FactSink receives Record rows. Nil means the file sink under DataDir.
	FactSink FactSink
	// DataDir is where the file sink writes. Empty means ./quadwire-facts.
	DataDir string
	// KeyConcurrency is the per-gateway-key slot count.
	KeyConcurrency int
	// MaxSessions is the per-key conversation cap.
	MaxSessions int
	// RPMWindows maps a provider key/account (X-Quadwire-Who) to its
	// per-minute limit.
	RPMWindows map[string]int
	// Stall bounds a request body's sending. Zero means 90s.
	Stall time.Duration
	// ShunTick is the socket shun window unit. Zero means 30s.
	ShunTick time.Duration
	// UpstreamProto is what the default candidate speaks. Empty means PChat.
	UpstreamProto string
	// UpstreamDialect selects a vendor dialect (openai, anthropic, gemini,
	// deepseek, qwen, doubao, minimax, glm, kimi, hunyuan, stepfun, azure).
	// Empty auto-detects from BaseURL and Model.
	UpstreamDialect string
	// MaxBodyBytes caps incoming request body size. Zero or negative means 32 MiB.
	MaxBodyBytes int64
	// UpstreamAPIKey is an optional API key injected onto upstream requests.
	UpstreamAPIKey string
	// UpstreamHeaders supplies extra static headers copied onto upstream requests.
	UpstreamHeaders http.Header
	// ProviderName labels the upstream provider in Record rows and fallback
	// RPM/TPM routing. Empty defaults to the host of BaseURL.
	ProviderName string
	// Candidates configures multi-upstream model routing, priority/weight
	// scheduling, model alias rewriting, and automatic failover. When empty,
	// a single default candidate is built from BaseURL/Upstream* fields.
	Candidates []Candidate
	// TPMWindows maps a provider key/account (candidate name or X-Quadwire-Who)
	// to its rolling tokens-per-minute cap.
	TPMWindows map[string]int
	// Bedrock configures AWS IAM SigV4 credentials when routing to AWS Bedrock
	// without explicit per-candidate configuration.
	Bedrock *BedrockAuth
	// Vertex configures Google Cloud Vertex AI credentials and regional routing
	// when routing to Vertex AI without explicit per-candidate configuration.
	Vertex *VertexAuth
	// Pricing configures USD per-million-token pricing used for Record.CostUSD
	// and Prometheus/Stats cost counters. Nil uses DefaultPricingTable().
	Pricing PricingTable
	// Guardrails installs request/response validation and PII redaction hooks.
	Guardrails []Guardrail
	// TraceHook observes request lifecycle start/finish for OTel/tracing.
	TraceHook TraceHook
	// RateLimitStore provides optional distributed RPM/TPM/session storage.
	RateLimitStore RateLimitStore
	// Cache enables exact deterministic non-stream response caching.
	Cache ResponseCache
	// SemanticCache enables prompt-text similarity response caching.
	SemanticCache SemanticCache
	// CacheTTL sets exact response cache expiration (defaults to 5m).
	CacheTTL time.Duration
	// KeyStore enables virtual API key auth, model allowlists, and USD budgets.
	KeyStore KeyStore
}

// rtAdapter lifts an http.RoundTripper onto the internal chain interface.
type rtAdapter struct{ rt http.RoundTripper }

func (a rtAdapter) RoundTrip(r *http.Request) (*http.Response, error) {
	return a.rt.RoundTrip(r)
}

type gatewayConfig struct {
	base            string
	upstreamProto   string
	upstreamDialect string
	provider        string
	upstreamAPIKey  string
	maxBodyBytes    int64
	stall           time.Duration
	shunTick        time.Duration
	chain           roundTripper
	shunner         *codexSocket
	router          *candidateRouter
	tpmWindows      map[string]*tpmWindow
	tpmLimits       map[string]int
	pricing         PricingTable
	guardrails      []Guardrail
	traceHook       TraceHook
	store           RateLimitStore
	cache           ResponseCache
	semCache        SemanticCache
	cacheTTL        time.Duration
	keyStore        KeyStore
	keyLimiter      *MemoryRateLimitStore
}

// Gateway is the runtime: the guard chain, the IR seam, and the attempt
// loop, wired from Options.
type Gateway struct {
	slots        *keySlotGate
	sessions     *sessionCap
	rt           roundTripper
	ownTransport *http.Transport
	facts        FactSink
	base         string
	cfg          atomic.Pointer[gatewayConfig]
	metrics      gatewayMetrics
	histos       *gatewayHistograms
	h            http.Handler
	idSeq        atomic.Uint64
}

func buildGatewayConfig(o Options, rt roundTripper, fallbackStall, fallbackShun time.Duration) *gatewayConfig {
	base := o.BaseURL
	if base == "" {
		base = "https://api.openai.com"
	}
	base = strings.TrimRight(base, "/")
	stall := o.Stall
	if stall <= 0 {
		if fallbackStall > 0 {
			stall = fallbackStall
		} else {
			stall = bodyStall
		}
	}
	shunTick := o.ShunTick
	if shunTick <= 0 {
		if fallbackShun > 0 {
			shunTick = fallbackShun
		} else {
			shunTick = 30 * time.Second
		}
	}
	upProto := o.UpstreamProto
	if upProto == "" {
		upProto = PChat
	}
	provider := o.ProviderName
	if provider == "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			provider = u.Host
		} else {
			provider = "upstream"
		}
	}
	maxBody := o.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBodyBytes
	}
	windows := map[string]*rpmWindow{}
	for who, limit := range o.RPMWindows {
		windows[who] = newRPM(limit)
	}
	tpmWins := map[string]*tpmWindow{}
	tpmLims := map[string]int{}
	for who, limit := range o.TPMWindows {
		tpmWins[who] = newTPM(limit)
		tpmLims[who] = limit
	}
	cands := o.Candidates
	if len(cands) == 0 {
		cands = []Candidate{{
			Name:    provider,
			BaseURL: base,
			Proto:   upProto,
			Dialect: o.UpstreamDialect,
			APIKey:  o.UpstreamAPIKey,
			Headers: o.UpstreamHeaders,
			Bedrock: o.Bedrock,
			Vertex:  o.Vertex,
		}}
	}
	pricing := o.Pricing
	if pricing == nil {
		pricing = DefaultPricingTable()
	}
	var gs []Guardrail
	if len(o.Guardrails) > 0 {
		gs = append([]Guardrail(nil), o.Guardrails...)
	}
	cacheTTL := o.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = 5 * time.Minute
	}
	var keyLim *MemoryRateLimitStore
	if o.KeyStore != nil && o.RateLimitStore == nil {
		keyLim = NewMemoryRateLimitStore()
	}
	chain, shunner := newChainWithShun(windows, rt, stall, shunTick)
	return &gatewayConfig{
		base:            base,
		upstreamProto:   upProto,
		upstreamDialect: o.UpstreamDialect,
		provider:        provider,
		upstreamAPIKey:  o.UpstreamAPIKey,
		maxBodyBytes:    maxBody,
		stall:           stall,
		shunTick:        shunTick,
		chain:           chain,
		shunner:         shunner,
		router:          newCandidateRouter(cands),
		tpmWindows:      tpmWins,
		tpmLimits:       tpmLims,
		pricing:         pricing,
		guardrails:      gs,
		traceHook:       o.TraceHook,
		store:           o.RateLimitStore,
		cache:           o.Cache,
		semCache:        o.SemanticCache,
		cacheTTL:        cacheTTL,
		keyStore:        o.KeyStore,
		keyLimiter:      keyLim,
	}
}

// NewGateway wires the runtime.
func NewGateway(o Options) *Gateway {
	rt := o.RT
	var ownTR *http.Transport
	if rt == nil {
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			cloned := dt.Clone()
			cloned.MaxIdleConns = 256
			cloned.MaxIdleConnsPerHost = 128
			cloned.IdleConnTimeout = 90 * time.Second
			ownTR = cloned
			rt = cloned
		} else {
			rt = http.DefaultTransport
		}
	}
	rtWrap := rtAdapter{rt: rt}
	cfg := buildGatewayConfig(o, rtWrap, 0, 0)
	g := &Gateway{
		slots:        newKeySlotGate(),
		sessions:     &sessionCap{caps: map[string]int{}, out: map[string]int{}},
		rt:           rtWrap,
		ownTransport: ownTR,
		facts:        o.FactSink,
		histos:       newGatewayHistograms(),
	}
	g.cfg.Store(cfg)
	if g.facts == nil {
		dir := o.DataDir
		if dir == "" {
			dir = filepath.Join(".", "quadwire-facts")
		}
		_ = os.MkdirAll(dir, 0o755)
		g.facts = newFileSink(dir)
	}
	if o.KeyConcurrency > 0 {
		g.slots.setDefaultCap(o.KeyConcurrency)
	}
	if o.MaxSessions > 0 {
		g.sessions.setDefaultCap(o.MaxSessions)
	}
	g.h = g.buildHandler()
	return g
}

func (g *Gateway) config() *gatewayConfig {
	if g == nil {
		return &gatewayConfig{}
	}
	if c := g.cfg.Load(); c != nil {
		return c
	}
	return &gatewayConfig{base: g.base}
}

// Reload atomically replaces the gateway's routing candidates, RPM/TPM windows,
// pricing table, guardrails, and trace hook without dropping active connections
// or resetting cumulative stats.
func (g *Gateway) Reload(o Options) {
	if g == nil {
		return
	}
	prev := g.config()
	rt := g.rt
	if o.RT != nil {
		rt = rtAdapter{rt: o.RT}
	}
	next := buildGatewayConfig(o, rt, prev.stall, prev.shunTick)
	g.cfg.Store(next)
	if o.KeyConcurrency > 0 {
		g.slots.setDefaultCap(o.KeyConcurrency)
	}
	if o.MaxSessions > 0 {
		g.sessions.setDefaultCap(o.MaxSessions)
	}
}

var bodyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 8192)
		return &b
	},
}

func (g *Gateway) buildHandler() http.Handler {
	return g.handler(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if !isGatewayJSONRequest(r) {
			g.serveHTTPPassthrough(w, r)
			return
		}
		cfg := g.config()
		maxBytes := cfg.maxBodyBytes
		if maxBytes <= 0 {
			maxBytes = defaultMaxBodyBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		bp := bodyBufPool.Get().(*[]byte)
		seed := (*bp)[:0]
		if r.ContentLength > 0 && r.ContentLength <= maxBytes && cap(seed) < int(r.ContentLength)+bytes.MinRead {
			seed = make([]byte, 0, int(r.ContentLength)+bytes.MinRead)
		}
		buf := bytes.NewBuffer(seed)
		_, err := io.Copy(buf, r.Body)
		body := buf.Bytes()
		*bp = body
		defer func(p *[]byte) {
			// Only recycle when context did not cancel so orphaned HTTP write loops cannot race.
			if r.Context().Err() == nil && cap(*p) <= 1<<20 {
				*p = (*p)[:0]
				bodyBufPool.Put(p)
			}
		}(bp)
		if err != nil {
			proto := ProtoOfPath(r.URL.Path)
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeProtoError(w, proto, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
				return
			}
			writeProtoError(w, proto, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
			return
		}
		if isEmbedPath(r.URL.Path) {
			g.serveEmbed(w, r, body)
			return
		}
		if isRerankPath(r.URL.Path) {
			g.serveRerank(w, r, body)
			return
		}
		if isCountTokensPath(r.URL.Path) {
			g.serveCountTokens(w, r, body)
			return
		}
		g.serve(w, r, body)
	})
}

// Handler returns the composed guard chain around the gateway endpoint.
func (g *Gateway) Handler() http.Handler {
	if g.h != nil {
		return g.h
	}
	return g.buildHandler()
}

// ServeHTTP lets a *Gateway be an http.Handler directly.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.Handler().ServeHTTP(w, r)
}

// Close flushes and stops background resources owned by the gateway (such as
// the default file FactSink and cloned idle transport connections).
func (g *Gateway) Close() error {
	if g.ownTransport != nil {
		g.ownTransport.CloseIdleConnections()
	}
	if c, ok := g.facts.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// record hands one fact row to the sink and returns the computed USD cost.
func (g *Gateway) record(a attempt, stream bool, u *Usage) float64 {
	now := time.Now()
	rec := Record{
		ID:            fmt.Sprintf("%s#%d-%d", a.model, now.UnixMicro(), g.idSeq.Add(1)),
		Provider:      a.provider,
		Model:         a.model,
		ClientProto:   a.ClientProto,
		UpstreamProto: a.proto,
		Stream:        stream,
		At:            now,
	}
	if u != nil {
		rec.Usage = *u
		g.metrics.addUsage(u)
		cost := CalculateCost(g.config().pricing, a.model, *u)
		if cost > 0 {
			rec.CostUSD = cost
			g.metrics.totalCostMicros.Add(int64(math.Round(cost * 1e6)))
		}
	}
	g.facts.Record(rec)
	return rec.CostUSD
}

// transport is the chain the attempt posts through.
func (g *Gateway) transport() roundTripper {
	if cfg := g.config(); cfg.chain != nil {
		return cfg.chain
	}
	return g.rt
}
