package quadwire

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The public surface: Options, NewGateway, Handler, ServeHTTP, FactSink.
// Everything else — the guard chain, the slots, the RPM window, the
// transport chain, the IR — is internal; a caller configures and runs it.

// Version is the SDK version.
const Version = "0.1.0"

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
	At            time.Time
}

// FactSink receives Record rows. The file sink (DataDir) writes the three
// observed rhythms: coalesced affinity, batched calls, inner-ring log. A
// nil Options.FactSink means the file sink.
type FactSink interface {
	Record(rec Record)
}

// Options configures NewGateway.
type Options struct {
	// BaseURL is the upstream origin. Empty means the observed default,
	// the koranxz candidate.
	BaseURL string
	// RT is the transport the chain sits on. Nil means http.DefaultTransport.
	RT http.RoundTripper
	// FactSink receives Record rows. Nil means the file sink under DataDir.
	FactSink FactSink
	// DataDir is where the file sink writes. Empty means ./quadwire-facts.
	DataDir string
	// KeyConcurrency is the per-gateway-key slot count (key_slots.go).
	KeyConcurrency int
	// MaxSessions is the per-key conversation cap (session_cap.go).
	MaxSessions int
	// RPMWindows maps a provider key/account (the chain's who()) to its
	// per-minute limit (rpm.go).
	RPMWindows map[string]int
	// Stall bounds a request body's sending (upstream_stall.go). Zero means
	// 90s.
	Stall time.Duration
	// ShunTick is the socket shun window unit (codex_socket.go). Zero means
	// 30s.
	ShunTick time.Duration
	// UpstreamProto is what the default candidate speaks. Empty means
	// PChat.
	UpstreamProto string
}

// rtAdapter lifts an http.RoundTripper onto the internal chain interface.
type rtAdapter struct{ rt http.RoundTripper }

func (a rtAdapter) RoundTrip(r *http.Request) (*http.Response, error) {
	return a.rt.RoundTrip(r)
}

// Gateway is the runtime: the guard chain, the IR seam and the attempt
// loop, wired from Options.
type Gateway struct {
	slots         *keySlotGate
	sessions      *sessionCap
	rt            roundTripper
	facts         FactSink
	base          string
	chain         roundTripper
	upstreamProto string
}

// NewGateway wires the runtime.
func NewGateway(o Options) *Gateway {
	if o.BaseURL == "" {
		o.BaseURL = "https://koranxz.duckdns.org"
	}
	rt := o.RT
	if rt == nil {
		rt = http.DefaultTransport
	}
	if o.Stall <= 0 {
		o.Stall = bodyStall
	}
	if o.ShunTick <= 0 {
		o.ShunTick = 30 * time.Second
	}
	if o.UpstreamProto == "" {
		o.UpstreamProto = PChat
	}
	windows := map[string]*rpmWindow{}
	for who, limit := range o.RPMWindows {
		windows[who] = newRPM(limit)
	}
	g := &Gateway{
		slots:         newKeySlotGate(),
		sessions:      &sessionCap{caps: map[string]int{}, out: map[string]int{}},
		rt:            rt,
		facts:         o.FactSink,
		base:          o.BaseURL,
		upstreamProto: o.UpstreamProto,
		chain:         newChain(windows, rt, o.Stall, o.ShunTick),
	}
	if g.facts == nil {
		dir := o.DataDir
		if dir == "" {
			dir = filepath.Join(".", "quadwire-facts")
		}
		_ = os.MkdirAll(dir, 0o755)
		g.facts = newFileSink(dir)
	}
	if o.KeyConcurrency > 0 {
		g.slots.defaultCap = o.KeyConcurrency
	}
	if o.MaxSessions > 0 {
		g.sessions.defaultCap = o.MaxSessions
	}
	return g
}

// Handler composes the observed guard chain around the endpoint.
func (g *Gateway) Handler() http.Handler {
	return g.handler(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		g.serve(w, r, body)
	})
}

// ServeHTTP lets a *Gateway be an http.Handler directly.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.Handler().ServeHTTP(w, r)
}

// record hands one fact row to the sink.
func (g *Gateway) record(a attempt, stream bool, u *Usage) {
	rec := Record{
		ID:            a.model + "#" + time.Now().Format("150405.000000"),
		Provider:      a.provider,
		Model:         a.model,
		ClientProto:   a.ClientProto,
		UpstreamProto: a.proto,
		Stream:        stream,
		At:            time.Now(),
	}
	if u != nil {
		rec.Usage = *u
	}
	g.facts.Record(rec)
}

// transport is the chain the attempt posts through.
func (g *Gateway) transport() roundTripper {
	if g.chain != nil {
		return g.chain
	}
	return g.rt
}
