package realtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	qw "github.com/alex179/quadwire"
	"github.com/coder/websocket"
)

// Options configures a WebSocket Realtime proxy supporting OpenAI Realtime
// (/v1/realtime), compatible vendor endpoints, and Google Gemini Live.
type Options struct {
	BaseURL         string
	UpstreamProto   string // PResponses/PChat (OpenAI Realtime) | PGemini (Gemini Live)
	UpstreamDialect string
	UpstreamAPIKey  string
	APIVersion      string
	UpstreamHeaders http.Header
	MaxSessions     int
	FactSink        qw.FactSink
	DialTimeout     time.Duration
	OriginPatterns  []string
	HTTPClient      *http.Client
	ProviderName    string
	Pricing         qw.PricingTable
}

// Proxy relays bidirectional WebSocket realtime sessions with session capping,
// credential injection, usage sniffing, and OpenAI Realtime <-> Gemini Live
// frame translation.
type Proxy struct {
	opts      Options
	base      string
	upProto   string
	provider  string
	mu        sync.Mutex
	active    map[string]int
	idSeq     atomic.Uint64
}

// NewProxy constructs a WebSocket Realtime proxy handler.
func NewProxy(o Options) *Proxy {
	base := strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com"
	}
	upProto := o.UpstreamProto
	if upProto == "" || upProto == qw.PChat || upProto == qw.PAnthropic {
		upProto = qw.PResponses
	}
	provider := o.ProviderName
	if provider == "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			provider = u.Host
		} else {
			provider = "upstream"
		}
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 20 * time.Second
	}
	return &Proxy{
		opts:     o,
		base:     base,
		upProto:  upProto,
		provider: provider,
		active:   make(map[string]int),
	}
}

func callerKey(r *http.Request) string {
	if k := r.Header.Get("Authorization"); k != "" {
		return k
	}
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	return r.Header.Get("x-goog-api-key")
}

func (p *Proxy) acquireSession(key string) (func(), bool) {
	if p.opts.MaxSessions <= 0 {
		return func() {}, true
	}
	p.mu.Lock()
	if p.active[key] >= p.opts.MaxSessions {
		p.mu.Unlock()
		return nil, false
	}
	p.active[key]++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.active[key]--
		if p.active[key] <= 0 {
			delete(p.active, key)
		}
		p.mu.Unlock()
	}, true
}

func clientWSProto(r *http.Request) string {
	if strings.Contains(r.URL.Path, "BidiGenerateContent") || strings.Contains(r.URL.Path, "/v1beta/") {
		return qw.PGemini
	}
	return qw.PResponses
}

func upstreamWSURL(base, clientProto, upProto, dialect, apiVersion, model, clientPath, rawQuery string) string {
	wsBase := base
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	}
	resolvedDialect := qw.ResolveDialect(dialect, base, model)
	if resolvedDialect == qw.DialectAzure && upProto != qw.PGemini {
		ver := apiVersion
		if ver == "" {
			if q, err := url.ParseQuery(rawQuery); err == nil {
				ver = q.Get("api-version")
			}
		}
		if ver == "" {
			ver = "2024-10-01-preview"
		}
		q, _ := url.ParseQuery(rawQuery)
		if q.Get("api-version") == "" {
			q.Set("api-version", ver)
		}
		if model != "" && q.Get("deployment") == "" {
			q.Set("deployment", model)
		}
		q.Del("model")
		targetPath := wsBase + "/openai/realtime"
		if enc := q.Encode(); enc != "" {
			targetPath += "?" + enc
		}
		return targetPath
	}
	versioned := hasVerSuffix(wsBase)
	var targetPath string
	switch upProto {
	case qw.PGemini:
		if clientProto == qw.PGemini && clientPath != "" {
			rel := clientPath
			if versioned && strings.HasPrefix(rel, "/v1beta/") {
				rel = rel[len("/v1beta"):]
			}
			targetPath = wsBase + rel
		} else if versioned {
			targetPath = wsBase + "/BidiGenerateContent"
		} else {
			targetPath = wsBase + "/ws/google.ai.generativelanguage.v1alpha.GenerativeService.BidiGenerateContent"
		}
	default: // OpenAI Realtime
		if clientProto != qw.PGemini && clientPath != "" {
			rel := clientPath
			if versioned && strings.HasPrefix(rel, "/v1/") {
				rel = rel[len("/v1"):]
			}
			targetPath = wsBase + rel
		} else if versioned {
			targetPath = wsBase + "/realtime"
		} else {
			targetPath = wsBase + "/v1/realtime"
		}
	}
	if rawQuery != "" {
		targetPath += "?" + rawQuery
	}
	return targetPath
}

func hasVerSuffix(base string) bool {
	trimmed := strings.TrimRight(base, "/")
	slash := strings.LastIndexByte(trimmed, '/')
	if slash < 0 || slash+1 >= len(trimmed) {
		return false
	}
	seg := trimmed[slash+1:]
	return len(seg) >= 2 && (seg[0] == 'v' || seg[0] == 'V') && seg[1] >= '0' && seg[1] <= '9'
}

// ServeHTTP upgrades the incoming WebSocket request and bridges frames to upstream.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	release, ok := p.acquireSession(callerKey(r))
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"realtime session limit reached"}}`))
		return
	}
	defer release()

	cProto := clientWSProto(r)
	model := r.URL.Query().Get("model")
	resolvedDialect := qw.ResolveDialect(p.opts.UpstreamDialect, p.base, model)
	upURL := upstreamWSURL(p.base, cProto, p.upProto, resolvedDialect, p.opts.APIVersion, model, r.URL.Path, r.URL.RawQuery)

	hdr := make(http.Header)
	for k, vals := range r.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Host", "Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions", "Authorization", "X-Api-Key", "X-Goog-Api-Key", "Api-Key":
			continue
		default:
			for _, v := range vals {
				hdr.Add(k, v)
			}
		}
	}
	for k, vals := range p.opts.UpstreamHeaders {
		for _, v := range vals {
			hdr.Set(k, v)
		}
	}
	if p.opts.UpstreamAPIKey != "" {
		switch {
		case resolvedDialect == qw.DialectAzure:
			hdr.Set("api-key", p.opts.UpstreamAPIKey)
		case p.upProto == qw.PGemini:
			hdr.Set("x-goog-api-key", p.opts.UpstreamAPIKey)
		default:
			hdr.Set("Authorization", "Bearer "+p.opts.UpstreamAPIKey)
		}
	} else {
		for _, h := range []string{"Authorization", "x-api-key", "x-goog-api-key", "api-key"} {
			if v := r.Header.Get(h); v != "" {
				hdr.Set(h, v)
			}
		}
	}
	if p.upProto != qw.PGemini && resolvedDialect != qw.DialectAzure && hdr.Get("OpenAI-Beta") == "" {
		hdr.Set("OpenAI-Beta", "realtime=v1")
	}

	dialCtx, dialCancel := context.WithTimeout(r.Context(), p.opts.DialTimeout)
	upConn, resp, err := websocket.Dial(dialCtx, upURL, &websocket.DialOptions{
		HTTPClient: p.opts.HTTPClient,
		HTTPHeader: hdr,
	})
	dialCancel()
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		http.Error(w, "realtime upstream dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")

	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: p.opts.OriginPatterns,
	})
	if err != nil {
		return
	}
	defer clientConn.Close(websocket.StatusNormalClosure, "")

	var usageMu sync.Mutex
	var totalUsage qw.Usage

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	sameProto := cProto == p.upProto
	tr := newTranslator(cProto, p.upProto, model)

	var wg sync.WaitGroup
	wg.Add(2)

	// Client -> Upstream
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			typ, payload, rerr := clientConn.Read(ctx)
			if rerr != nil {
				return
			}
			if sameProto || typ != websocket.MessageText {
				if werr := upConn.Write(ctx, typ, payload); werr != nil {
					return
				}
				continue
			}
			outs := tr.ClientToUpstream(payload)
			for _, out := range outs {
				if werr := upConn.Write(ctx, websocket.MessageText, out); werr != nil {
					return
				}
			}
		}
	}()

	// Upstream -> Client
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			typ, payload, rerr := upConn.Read(ctx)
			if rerr != nil {
				return
			}
			if typ == websocket.MessageText {
				if u := sniffRealtimeUsage(p.upProto, payload); u != nil {
					usageMu.Lock()
					if u.Prompt > 0 {
						totalUsage.Prompt += u.Prompt
					}
					if u.Completion > 0 {
						totalUsage.Completion += u.Completion
					}
					if u.CachedRead > 0 {
						totalUsage.CachedRead += u.CachedRead
					}
					totalUsage.Protocol = p.upProto
					totalUsage.Counted = true
					usageMu.Unlock()
				}
			}
			if sameProto || typ != websocket.MessageText {
				if werr := clientConn.Write(ctx, typ, payload); werr != nil {
					return
				}
				continue
			}
			outs := tr.UpstreamToClient(payload)
			for _, out := range outs {
				if werr := clientConn.Write(ctx, websocket.MessageText, out); werr != nil {
					return
				}
			}
		}
	}()

	wg.Wait()

	if p.opts.FactSink != nil {
		usageMu.Lock()
		u := totalUsage
		usageMu.Unlock()
		cost := 0.0
		if len(p.opts.Pricing) > 0 && u.Counted {
			cost = qw.CalculateCost(p.opts.Pricing, model, u)
		}
		p.opts.FactSink.Record(qw.Record{
			ID:            "rt-" + time.Now().UTC().Format("20060102150405") + "#" + jsonUint(p.idSeq.Add(1)),
			Provider:      p.provider,
			Model:         model,
			ClientProto:   cProto,
			UpstreamProto: p.upProto,
			Stream:        true,
			Usage:         u,
			CostUSD:       cost,
			At:            time.Now(),
		})
	}
}

func jsonUint(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
