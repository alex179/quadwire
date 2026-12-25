package quadwire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The request path: guard chain -> route -> serve -> attempt -> passthrough/translate.

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

const maxWholeRespBytes int64 = 32 << 20

type clientError struct{ err error }

func (e *clientError) Error() string { return e.err.Error() }
func (e *clientError) Unwrap() error { return e.err }

type nonRetryableError struct{ err error }

func (e *nonRetryableError) Error() string { return e.err.Error() }
func (e *nonRetryableError) Unwrap() error { return e.err }

type guardrailError struct{ rej *GuardrailRejection }

func (e *guardrailError) Error() string { return e.rej.Message }

func geminiErrStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	default:
		return "INTERNAL"
	}
}

func writeProtoError(w http.ResponseWriter, proto string, status int, errType, msg string) {
	var b []byte
	switch proto {
	case PAnthropic:
		b, _ = json.Marshal(struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}{
			Type: "error",
			Error: struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			}{Type: errType, Message: msg},
		})
	case PGemini:
		b, _ = json.Marshal(struct {
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Status  string `json:"status"`
			} `json:"error"`
		}{
			Error: struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Status  string `json:"status"`
			}{Code: status, Message: msg, Status: geminiErrStatus(status)},
		})
	default:
		b, _ = json.Marshal(struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}{
			Error: struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			}{Message: msg, Type: errType},
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func requestKey(r *http.Request) string {
	if k := r.Header.Get("Authorization"); k != "" {
		return k
	}
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	return r.Header.Get("x-goog-api-key")
}

// handler composes the concurrency guard chain around the endpoint.
func (g *Gateway) handler(next http.HandlerFunc) http.Handler {
	return g.keySessions(nil, g.keySlots(nil, next))
}

type routeMux struct{}

func (m *routeMux) Handler(*http.Request) (any, string) { return nil, "" }

func (g *Gateway) keySessions(mux *routeMux, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := requestKey(r)
		cfg := g.config()
		if cfg.store != nil && g.sessions.defaultCap > 0 {
			release, ok, err := cfg.store.AcquireSession(r.Context(), key, g.sessions.defaultCap)
			if err == nil {
				if !ok {
					writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusTooManyRequests, "rate_limit_error", "session limit reached")
					return
				}
				if release != nil {
					defer release()
				}
				n.ServeHTTP(w, r)
				return
			}
		}
		release, ok := g.sessions.enter(key, r.URL.Query().Get("session") != "")
		if !ok {
			writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusTooManyRequests, "rate_limit_error", "session limit reached")
			return
		}
		defer release()
		n.ServeHTTP(w, r)
	})
}

func (g *Gateway) keySlots(mux *routeMux, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := requestKey(r)
		release, ok := g.slots.acquire(r.Context(), key)
		if !ok {
			writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusTooManyRequests, "rate_limit_error", "concurrency limit reached")
			return
		}
		defer release() // held until the handler returns: a stream to its end
		n.ServeHTTP(w, r)
	})
}

type attempt struct {
	provider    string
	model       string
	origModel   string
	proto       string
	try         int
	queued      time.Duration
	ClientProto string
	path        string
	rawQuery    string
	headers     http.Header
	httpReq     *http.Request
	startedAt   time.Time
}

func hasVersionSuffix(base string) bool {
	trimmed := strings.TrimRight(base, "/")
	slash := strings.LastIndexByte(trimmed, '/')
	if slash < 0 || slash+1 >= len(trimmed) {
		return false
	}
	seg := trimmed[slash+1:]
	if len(seg) >= 2 && (seg[0] == 'v' || seg[0] == 'V') && seg[1] >= '0' && seg[1] <= '9' {
		return true
	}
	return false
}

func joinUpstreamPath(base, clientPath, rawQuery string) string {
	trimmedBase := strings.TrimRight(base, "/")
	rel := clientPath
	if hasVersionSuffix(trimmedBase) {
		switch {
		case strings.HasPrefix(rel, "/v1beta/"):
			rel = rel[len("/v1beta"):]
		case strings.HasPrefix(rel, "/v1/"):
			rel = rel[len("/v1"):]
		}
	}
	u := trimmedBase + rel
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	return u
}

func azureAPIVersion(explicit, rawQuery string) string {
	if explicit != "" {
		return explicit
	}
	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			if v := q.Get("api-version"); v != "" {
				return v
			}
		}
	}
	return "2024-10-21"
}

func upstreamURLForCandidate(c *Candidate, proto, clientPath, rawQuery, model string, stream bool) string {
	base := ""
	dialect := ""
	apiVer := ""
	if c != nil {
		base = c.BaseURL
		dialect = c.Dialect
		apiVer = c.APIVersion
	}
	trimmedBase := strings.TrimRight(base, "/")
	resolvedDialect := ResolveDialect(dialect, trimmedBase, model)
	switch resolvedDialect {
	case DialectAzure:
		ver := azureAPIVersion(apiVer, rawQuery)
		switch proto {
		case PChat:
			if strings.Contains(trimmedBase, "/openai/deployments/") {
				return trimmedBase + "/chat/completions?api-version=" + url.QueryEscape(ver)
			}
			dep := model
			if dep == "" {
				dep = "gpt-4o"
			}
			return trimmedBase + "/openai/deployments/" + url.PathEscape(dep) + "/chat/completions?api-version=" + url.QueryEscape(ver)
		case PResponses:
			return trimmedBase + "/openai/v1/responses?api-version=" + url.QueryEscape(ver)
		}
	case DialectBedrock:
		if proto == PBedrock || strings.Contains(trimmedBase, "bedrock") {
			dep := model
			if dep == "" {
				dep = "anthropic.claude-3-5-sonnet-20241022-v2:0"
			}
			suffix := "/converse"
			if stream {
				suffix = "/converse-stream"
			}
			return trimmedBase + "/model/" + url.PathEscape(dep) + suffix
		}
	case DialectVertex:
		proj, loc := "", ""
		if c != nil && c.Vertex != nil {
			proj = c.Vertex.ProjectID
			loc = c.Vertex.Location
		}
		if proto == PGemini || proto == PAnthropic {
			return vertexPublisherURL(trimmedBase, proto, model, proj, loc, stream)
		}
	}
	return upstreamURL(trimmedBase, proto, clientPath, rawQuery, model, stream)
}

func upstreamURL(base, proto, clientPath, rawQuery, model string, stream bool) string {
	trimmedBase := strings.TrimRight(base, "/")
	versioned := hasVersionSuffix(trimmedBase)
	switch proto {
	case PChat:
		if versioned {
			return trimmedBase + "/chat/completions"
		}
		return trimmedBase + "/v1/chat/completions"
	case PAnthropic:
		if versioned {
			return trimmedBase + "/messages"
		}
		return trimmedBase + "/v1/messages"
	case PResponses:
		if versioned {
			return trimmedBase + "/responses"
		}
		return trimmedBase + "/v1/responses"
	case PGemini:
		if ProtoOfPath(clientPath) == PGemini {
			return joinUpstreamPath(trimmedBase, clientPath, rawQuery)
		}
		if model == "" {
			model = "gemini"
		}
		suffix := ":generateContent"
		if stream {
			suffix = ":streamGenerateContent?alt=sse"
		}
		if versioned {
			return trimmedBase + "/models/" + url.PathEscape(model) + suffix
		}
		return trimmedBase + "/v1beta/models/" + url.PathEscape(model) + suffix
	default:
		if clientPath != "" {
			return joinUpstreamPath(trimmedBase, clientPath, rawQuery)
		}
		if versioned {
			return trimmedBase + "/chat/completions"
		}
		return trimmedBase + "/v1/chat/completions"
	}
}

func (g *Gateway) isHostShunned(host string) bool {
	cfg := g.config()
	if cfg.shunner == nil || host == "" {
		return false
	}
	return cfg.shunner.shunned(host)
}

func (g *Gateway) tpmWindowFor(who string) *tpmWindow {
	cfg := g.config()
	if len(cfg.tpmWindows) == 0 {
		return nil
	}
	if w := cfg.tpmWindows[who]; w != nil {
		return w
	}
	return cfg.tpmWindows[""]
}

func (g *Gateway) checkTPM(who string, est int) (bool, time.Duration) {
	cfg := g.config()
	if cfg.store != nil {
		limit := cfg.tpmLimits[who]
		if limit == 0 {
			limit = cfg.tpmLimits[""]
		}
		if limit > 0 {
			ok, retry, err := cfg.store.AllowTPM(context.Background(), who, est, limit, time.Minute)
			if err == nil {
				return ok, retry
			}
		}
	}
	w := g.tpmWindowFor(who)
	if w == nil {
		return true, 0
	}
	return w.allow(time.Now(), est)
}

func (g *Gateway) addTPM(who string, u *Usage) {
	if u == nil || !u.Counted {
		return
	}
	cfg := g.config()
	if cfg.store != nil {
		_ = cfg.store.AddTPM(context.Background(), who, u.Prompt+u.Completion, time.Minute)
		return
	}
	w := g.tpmWindowFor(who)
	if w == nil {
		return
	}
	w.add(time.Now(), u.Prompt+u.Completion)
}

type cacheCaptureWriter struct {
	rw     http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (cw *cacheCaptureWriter) Header() http.Header { return cw.rw.Header() }
func (cw *cacheCaptureWriter) WriteHeader(code int) {
	cw.status = code
	cw.rw.WriteHeader(code)
}
func (cw *cacheCaptureWriter) Write(p []byte) (int, error) {
	cw.body.Write(p)
	return cw.rw.Write(p)
}
func (cw *cacheCaptureWriter) Flush() {
	if fl, ok := cw.rw.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, body []byte) {
	reqStart := time.Now()
	defer func() {
		if g.histos != nil {
			g.histos.e2e.observe(time.Since(reqStart))
		}
	}()
	cfg := g.config()
	g.metrics.requestsTotal.Add(1)
	clientProto := ProtoOfPath(r.URL.Path)
	model := peekModel(body)
	if model == "" && clientProto == PGemini {
		model = modelFromGeminiPath(r.URL.Path)
	}
	if model == "" && clientProto == PBedrock {
		model = modelFromBedrockPath(r.URL.Path)
	}

	var vk *VirtualKey
	var callerTok string
	var keyLim RateLimitStore
	if cfg.keyStore != nil {
		callerTok = extractCallerToken(r)
		var ok bool
		vk, ok = cfg.keyStore.Lookup(r.Context(), callerTok)
		if !ok || vk == nil || vk.Disabled {
			g.metrics.errors4xx.Add(1)
			writeProtoError(w, clientProto, http.StatusUnauthorized, "authentication_error", "invalid or disabled API key")
			return
		}
		if !vk.allowsModel(model) {
			g.metrics.errors4xx.Add(1)
			writeProtoError(w, clientProto, http.StatusForbidden, "permission_error", "model not permitted for virtual key: "+model)
			return
		}
		if vk.BudgetUSD > 0 && cfg.keyStore.SpendUSD(r.Context(), callerTok) >= vk.BudgetUSD {
			g.metrics.errors4xx.Add(1)
			writeProtoError(w, clientProto, http.StatusPaymentRequired, "insufficient_quota", "virtual key USD budget exceeded")
			return
		}
		keyLim = cfg.store
		if keyLim == nil {
			keyLim = cfg.keyLimiter
		}
		if keyLim != nil {
			if vk.MaxRPM > 0 {
				if ok, retry, _ := keyLim.AllowRPM(r.Context(), "vk:"+callerTok, vk.MaxRPM, time.Minute); !ok {
					secs := max(1, int(retry.Seconds()))
					g.metrics.errors429.Add(1)
					w.Header().Set("Retry-After", strconv.Itoa(secs))
					writeProtoError(w, clientProto, http.StatusTooManyRequests, "rate_limit_error", "virtual key RPM limit exceeded")
					return
				}
			}
			if vk.MaxTPM > 0 {
				est := max(1, len(body)/4)
				if ok, retry, _ := keyLim.AllowTPM(r.Context(), "vk:"+callerTok, est, vk.MaxTPM, time.Minute); !ok {
					secs := max(1, int(retry.Seconds()))
					g.metrics.errors429.Add(1)
					w.Header().Set("Retry-After", strconv.Itoa(secs))
					writeProtoError(w, clientProto, http.StatusTooManyRequests, "rate_limit_error", "virtual key TPM limit exceeded")
					return
				}
			}
		}
	}

	cands := cfg.router.selectFor(model, g.isHostShunned)
	if len(cands) == 0 {
		g.metrics.errors5xx.Add(1)
		writeProtoError(w, clientProto, http.StatusServiceUnavailable, "upstream_error", "no upstream candidate available for model")
		return
	}

	ctx := r.Context()
	var endTrace func(TraceResult)
	if cfg.traceHook != nil {
		ctx, endTrace = cfg.traceHook.Start(ctx, TraceInfo{
			Model:         model,
			ClientProto:   clientProto,
			UpstreamProto: cands[0].Proto,
			Candidate:     cands[0].Name,
		})
	}
	var traceRes TraceResult
	defer func() {
		if vk != nil {
			if traceRes.CostUSD > 0 {
				cfg.keyStore.AddSpend(ctx, callerTok, traceRes.CostUSD)
			}
			if keyLim != nil && vk.MaxTPM > 0 && traceRes.Usage.Counted {
				_ = keyLim.AddTPM(ctx, "vk:"+callerTok, traceRes.Usage.Prompt+traceRes.Usage.Completion, time.Minute)
			}
		}
		if endTrace != nil {
			traceRes.Duration = time.Since(reqStart)
			endTrace(traceRes)
		}
	}()

	var exactKey, promptText string
	var cacheable bool
	if cfg.cache != nil || cfg.semCache != nil {
		if parsedReq, perr := Parse(clientProto, body); perr == nil && isDeterministicCacheable(parsedReq) {
			cacheable = true
			exactKey = exactCacheKey(clientProto, model, body)
			if cfg.semCache != nil {
				promptText = extractPromptText(parsedReq)
			}
			if cfg.cache != nil {
				if hit, ok := cfg.cache.Get(ctx, exactKey); ok {
					g.metrics.cacheHitsTotal.Add(1)
					traceRes.CacheHit = true
					traceRes.StatusCode = hit.StatusCode
					if traceRes.StatusCode == 0 {
						traceRes.StatusCode = http.StatusOK
					}
					if hit.ContentType != "" {
						w.Header().Set("Content-Type", hit.ContentType)
					} else {
						w.Header().Set("Content-Type", "application/json")
					}
					w.Header().Set("X-Quadwire-Cache", "HIT")
					w.WriteHeader(traceRes.StatusCode)
					_, _ = w.Write(hit.Body)
					return
				}
			}
			if cfg.semCache != nil && promptText != "" {
				if hit, ok := cfg.semCache.Lookup(ctx, model, promptText); ok {
					g.metrics.cacheHitsTotal.Add(1)
					traceRes.CacheHit = true
					traceRes.StatusCode = hit.StatusCode
					if traceRes.StatusCode == 0 {
						traceRes.StatusCode = http.StatusOK
					}
					if hit.ContentType != "" {
						w.Header().Set("Content-Type", hit.ContentType)
					} else {
						w.Header().Set("Content-Type", "application/json")
					}
					w.Header().Set("X-Quadwire-Cache", "HIT")
					w.WriteHeader(traceRes.StatusCode)
					_, _ = w.Write(hit.Body)
					return
				}
			}
		}
	}

	outWriter := w
	var capW *cacheCaptureWriter
	if cacheable {
		w.Header().Set("X-Quadwire-Cache", "MISS")
		capW = &cacheCaptureWriter{rw: w, status: http.StatusOK}
		outWriter = capW
	}

	maxAttempts := len(cands)
	if maxAttempts < 3 {
		maxAttempts = 3
	}
	whoOverride := r.Header.Get("X-Quadwire-Who")

	var lastRes *http.Response
	var lastErrBody []byte
	var lastErr error
	var wrote bool
	var prevCand *Candidate

	for idx := range maxAttempts {
		cand := cands[idx%len(cands)]
		if idx > 0 && cand != prevCand {
			g.metrics.failoversTotal.Add(1)
		}
		prevCand = cand

		who := whoOverride
		if who == "" {
			who = cand.Name
		}
		estTokens := len(body) / 4
		if estTokens < 1 {
			estTokens = 1
		}
		if ok, retryAfter := g.checkTPM(who, estTokens); !ok {
			lastRes = nil
			lastErrBody = nil
			lastErr = &tpmRefused{retryAfter: retryAfter}
			if idx+1 < maxAttempts && len(cands) > 1 {
				continue
			}
			break
		}

		candAttr := attempt{
			provider:    cand.Name,
			model:       cand.resolveModel(model),
			origModel:   model,
			proto:       cand.Proto,
			try:         idx,
			ClientProto: clientProto,
			path:        r.URL.Path,
			rawQuery:    r.URL.RawQuery,
			headers:     r.Header,
			httpReq:     r,
			startedAt:   reqStart,
		}

		lastRes, lastErrBody, wrote, lastErr = g.attemptOnceCandidate(ctx, cfg, outWriter, cand, candAttr, body, &traceRes)
		if wrote {
			if lastRes != nil {
				traceRes.StatusCode = lastRes.StatusCode
			} else {
				traceRes.StatusCode = http.StatusOK
			}
			if capW != nil && capW.status == http.StatusOK && capW.body.Len() > 0 {
				entry := &CachedResponse{
					Body:        append([]byte(nil), capW.body.Bytes()...),
					ContentType: w.Header().Get("Content-Type"),
					StatusCode:  http.StatusOK,
					Usage:       traceRes.Usage,
					CreatedAt:   time.Now(),
				}
				if cfg.cache != nil {
					cfg.cache.Set(ctx, exactKey, entry, cfg.cacheTTL)
				}
				if cfg.semCache != nil && promptText != "" {
					cfg.semCache.Store(ctx, model, promptText, entry)
				}
			}
			return
		}
		if lastErr != nil {
			var ge *guardrailError
			var ce *clientError
			var rr *rpmRefused
			var tr *tpmRefused
			var nr *nonRetryableError
			if errors.As(lastErr, &ge) || errors.As(lastErr, &ce) {
				g.metrics.errors4xx.Add(1)
				break
			}
			if errors.As(lastErr, &rr) || errors.As(lastErr, &tr) {
				g.metrics.errors429.Add(1)
				if idx+1 < maxAttempts && len(cands) > 1 {
					continue
				}
				break
			}
			if errors.As(lastErr, &nr) {
				g.metrics.errors5xx.Add(1)
				break
			}
			g.metrics.errorsTransport.Add(1)
			if r.Context().Err() != nil {
				break
			}
		} else if lastRes != nil {
			switch {
			case lastRes.StatusCode == http.StatusTooManyRequests:
				g.metrics.errors429.Add(1)
			case lastRes.StatusCode >= 500:
				g.metrics.errors5xx.Add(1)
			case lastRes.StatusCode >= 400:
				g.metrics.errors4xx.Add(1)
			}
			if lastRes.StatusCode < 500 && lastRes.StatusCode != http.StatusTooManyRequests {
				break
			}
		}
	}

	if lastErr != nil {
		traceRes.Err = lastErr
		var ge *guardrailError
		var ce *clientError
		var rr *rpmRefused
		var tr *tpmRefused
		switch {
		case errors.As(lastErr, &ge):
			st := ge.rej.StatusCode
			if st <= 0 {
				st = http.StatusBadRequest
			}
			et := ge.rej.ErrType
			if et == "" {
				et = "policy_violation"
			}
			traceRes.StatusCode = st
			writeProtoError(w, clientProto, st, et, ge.rej.Message)
		case errors.As(lastErr, &ce):
			traceRes.StatusCode = http.StatusBadRequest
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", ce.Error())
		case errors.As(lastErr, &rr):
			secs := int(rr.RetryAfter().Seconds())
			if secs < 1 {
				secs = 1
			}
			traceRes.StatusCode = http.StatusTooManyRequests
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			writeProtoError(w, clientProto, http.StatusTooManyRequests, "rate_limit_error", rr.Error())
		case errors.As(lastErr, &tr):
			secs := int(tr.RetryAfter().Seconds())
			if secs < 1 {
				secs = 1
			}
			traceRes.StatusCode = http.StatusTooManyRequests
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			writeProtoError(w, clientProto, http.StatusTooManyRequests, "rate_limit_error", tr.Error())
		default:
			traceRes.StatusCode = http.StatusBadGateway
			writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", lastErr.Error())
		}
		return
	}
	if lastRes != nil {
		traceRes.StatusCode = lastRes.StatusCode
		if ct := lastRes.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(lastRes.StatusCode)
		_, _ = w.Write(lastErrBody)
	}
}

func (g *Gateway) attempt(ctx context.Context, w io.Writer, a attempt, body []byte) (*http.Response, error) {
	cfg := g.config()
	cand := cfg.router.primary()
	var tr TraceResult
	res, _, _, err := g.attemptOnceCandidate(ctx, cfg, w, cand, a, body, &tr)
	return res, err
}

func (g *Gateway) attemptOnceCandidate(ctx context.Context, cfg *gatewayConfig, w io.Writer, cand *Candidate, a attempt, body []byte, traceRes *TraceResult) (*http.Response, []byte, bool, error) {
	if cfg == nil {
		cfg = g.config()
	}
	if cand == nil {
		cand = &Candidate{
			Name:    cfg.provider,
			BaseURL: cfg.base,
			Proto:   cfg.upstreamProto,
			Dialect: cfg.upstreamDialect,
			APIKey:  cfg.upstreamAPIKey,
		}
	}
	post := func(targetURL string, b []byte, autoBetas []string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		g.setUpstreamAuthHeaders(req.Header, a.headers, cand, a.proto, autoBetas)
		if cand.vertexTok != nil {
			tok, terr := cand.vertexTok.bearer(ctx, time.Now())
			if terr != nil {
				return nil, terr
			}
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
				req.Header.Del("x-goog-api-key")
				req.Header.Del("x-api-key")
			}
		}
		if cand.Bedrock != nil {
			signAWSv4(req, b, *cand.Bedrock, time.Now())
		}
		return g.transport().RoundTrip(req)
	}

	// Same protocol on both sides: passthrough copy + incremental usage sniff.
	if a.ClientProto == "" || a.ClientProto == a.proto {
		g.metrics.passthroughTotal.Add(1)
		sendBody := body
		if a.model != "" && a.origModel != "" && a.model != a.origModel {
			sendBody = rewriteJSONModel(body, a.model)
		}
		if len(cfg.guardrails) > 0 {
			if reqIR, perr := Parse(a.ClientProto, sendBody); perr == nil {
				if reqIR.Model == "" {
					reqIR.Model = a.model
				}
				if rej := runRequestGuardrails(ctx, cfg.guardrails, reqIR, a.httpReq); rej != nil {
					return nil, nil, false, &guardrailError{rej: rej}
				}
				dialect := ResolveDialect(cand.Dialect, cand.BaseURL, reqIR.Model)
				if rebuilt, berr := BuildWithDialect(a.proto, dialect, reqIR); berr == nil {
					sendBody = rebuilt
				}
			}
		}
		targetURL := upstreamURLForCandidate(cand, a.proto, a.path, a.rawQuery, a.model, false)
		res, err := post(targetURL, sendBody, nil)
		if err != nil {
			return nil, nil, false, err
		}
		defer res.Body.Close()
		if res.StatusCode >= 400 {
			errBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			return res, errBody, false, nil
		}
		if rw, ok := w.(http.ResponseWriter); ok {
			if ct := res.Header.Get("Content-Type"); ct != "" {
				rw.Header().Set("Content-Type", ct)
			}
			if res.StatusCode != http.StatusOK {
				rw.WriteHeader(res.StatusCode)
			}
		}
		sniffer := newUsageSniffer(a.proto)
		startT := a.startedAt
		if startT.IsZero() {
			startT = time.Now()
		}
		tw := newTTFTWriter(w, startT)
		copyWithFlush(io.MultiWriter(tw, sniffer), res.Body)
		u := sniffer.Finish()
		g.addTPM(a.provider, u)
		cost := g.record(a, sniffer.sawSSE, u)
		if ttft, ok := tw.ttft(); ok {
			if g.histos != nil {
				g.histos.ttft.observe(ttft)
			}
			if traceRes != nil {
				traceRes.TTFT = ttft
			}
			if sniffer.sawSSE && u != nil && u.Completion > 1 {
				if tpot, ok2 := tw.tpot(u.Completion); ok2 {
					if g.histos != nil {
						g.histos.tpot.observe(tpot)
					}
				}
			}
		}
		if traceRes != nil && u != nil {
			traceRes.Usage = *u
			traceRes.CostUSD = cost
		}
		return res, nil, true, nil
	}

	// Translated path: parse -> IR -> build, then incremental stream or whole reply.
	g.metrics.translateTotal.Add(1)
	req, err := Parse(a.ClientProto, body)
	if err != nil {
		return nil, nil, false, &clientError{err: err}
	}
	if a.ClientProto == PGemini && isGeminiStreamPath(a.path) {
		req.Stream = true
	}
	if a.model != "" {
		req.Model = a.model
	}
	if len(cfg.guardrails) > 0 {
		if rej := runRequestGuardrails(ctx, cfg.guardrails, req, a.httpReq); rej != nil {
			return nil, nil, false, &guardrailError{rej: rej}
		}
	}
	dialect := ResolveDialect(cand.Dialect, cand.BaseURL, req.Model)
	if req.Dialect == "" {
		req.Dialect = dialect
	}
	up, err := BuildWithDialect(a.proto, dialect, req)
	if err != nil {
		return nil, nil, false, &clientError{err: err}
	}
	if dialect == DialectVertex && a.proto == PAnthropic {
		up = buildVertexAnthropic(up)
	}
	var autoBetas []string
	if a.proto == PAnthropic {
		autoBetas = anthropicAutoBetas(req)
	}
	targetURL := upstreamURLForCandidate(cand, a.proto, a.path, a.rawQuery, req.Model, req.Stream)
	res, err := post(targetURL, up, autoBetas)
	if err != nil {
		return nil, nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return res, errBody, false, nil
	}
	if req.Stream {
		if rw, ok := w.(http.ResponseWriter); ok {
			if a.ClientProto == PBedrock {
				rw.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			} else {
				rw.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				rw.Header().Set("Cache-Control", "no-cache")
			}
			if res.StatusCode != http.StatusOK {
				rw.WriteHeader(res.StatusCode)
			}
		}
		startT := a.startedAt
		if startT.IsZero() {
			startT = time.Now()
		}
		tw := newTTFTWriter(w, startT)
		u, derr := TranslateStream(a.proto, a.ClientProto, res.Body, tw)
		if derr != nil {
			return res, nil, true, derr
		}
		g.addTPM(a.provider, u)
		cost := g.record(a, true, u)
		if ttft, ok := tw.ttft(); ok {
			if g.histos != nil {
				g.histos.ttft.observe(ttft)
			}
			if traceRes != nil {
				traceRes.TTFT = ttft
			}
			if u != nil && u.Completion > 1 {
				if tpot, ok2 := tw.tpot(u.Completion); ok2 {
					if g.histos != nil {
						g.histos.tpot.observe(tpot)
					}
				}
			}
		}
		if traceRes != nil && u != nil {
			traceRes.Usage = *u
			traceRes.CostUSD = cost
		}
		return res, nil, true, nil
	}

	maxResp := maxWholeRespBytes
	if cfg.maxBodyBytes > maxResp {
		maxResp = cfg.maxBodyBytes
	}
	upBytes, rerr := io.ReadAll(io.LimitReader(res.Body, maxResp))
	if rerr != nil {
		return res, nil, false, &nonRetryableError{err: rerr}
	}
	resp, derr := DecodeWhole(a.proto, upBytes)
	if derr != nil {
		return res, nil, false, &nonRetryableError{err: derr}
	}
	if len(cfg.guardrails) > 0 {
		if rej := runResponseGuardrails(ctx, cfg.guardrails, resp); rej != nil {
			return nil, nil, false, &guardrailError{rej: rej}
		}
	}
	out, eerr := EncodeWhole(a.ClientProto, resp)
	if eerr != nil {
		return res, nil, false, &nonRetryableError{err: eerr}
	}
	if rw, ok := w.(http.ResponseWriter); ok {
		rw.Header().Set("Content-Type", "application/json")
		if res.StatusCode != http.StatusOK {
			rw.WriteHeader(res.StatusCode)
		}
	}
	_, _ = w.Write(out)
	if resp.Usage.Counted {
		g.addTPM(a.provider, &resp.Usage)
		cost := g.record(a, false, &resp.Usage)
		if traceRes != nil {
			traceRes.Usage = resp.Usage
			traceRes.CostUSD = cost
		}
	}
	return res, nil, true, nil
}

// copyWithFlush streams chunks from up to w, flushing after each read.
func copyWithFlush(w io.Writer, up io.Reader) {
	bp := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bp)
	buf := *bp
	fl, _ := w.(http.Flusher)
	for {
		n, err := up.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func (g *Gateway) setUpstreamAuthHeaders(dst, src http.Header, cand *Candidate, proto string, autoBetas []string) {
	if cand != nil {
		for k, vals := range cand.Headers {
			for i, v := range vals {
				if i == 0 {
					dst.Set(k, v)
				} else {
					dst.Add(k, v)
				}
			}
		}
	}
	if v := src.Get("anthropic-version"); v != "" {
		dst.Set("anthropic-version", v)
	}
	if v := src.Get("anthropic-beta"); v != "" {
		dst.Set("anthropic-beta", v)
	}
	if v := src.Get("X-Quadwire-Who"); v != "" {
		dst.Set("X-Quadwire-Who", v)
	}
	cfg := g.config()
	apiKey := ""
	candBase := cfg.base
	candDialect := cfg.upstreamDialect
	candName := cfg.provider
	if cand != nil {
		apiKey = cand.APIKey
		candBase = cand.BaseURL
		candDialect = cand.Dialect
		candName = cand.Name
	}
	if apiKey == "" {
		apiKey = cfg.upstreamAPIKey
	}
	resolvedDialect := ResolveDialect(candDialect, candBase, "")
	if apiKey != "" {
		switch {
		case resolvedDialect == DialectAzure:
			dst.Set("api-key", apiKey)
		case proto == PAnthropic:
			dst.Set("x-api-key", apiKey)
		case proto == PGemini:
			dst.Set("x-goog-api-key", apiKey)
		default:
			dst.Set("Authorization", "Bearer "+apiKey)
		}
	} else {
		for _, hdr := range []string{"Authorization", "x-api-key", "x-goog-api-key", "api-key"} {
			if v := src.Get(hdr); v != "" {
				dst.Set(hdr, v)
			}
		}
	}
	if proto == PAnthropic {
		if dst.Get("anthropic-version") == "" {
			dst.Set("anthropic-version", "2023-06-01")
		}
		if len(autoBetas) > 0 {
			existing := dst.Get("anthropic-beta")
			var parts []string
			seen := map[string]struct{}{}
			for _, cur := range strings.Split(existing, ",") {
				cur = strings.TrimSpace(cur)
				if cur != "" {
					if _, ok := seen[cur]; !ok {
						seen[cur] = struct{}{}
						parts = append(parts, cur)
					}
				}
			}
			for _, b := range autoBetas {
				if _, ok := seen[b]; !ok {
					seen[b] = struct{}{}
					parts = append(parts, b)
				}
			}
			if len(parts) > 0 {
				dst.Set("anthropic-beta", strings.Join(parts, ","))
			}
		}
	}
	if dst.Get("X-Quadwire-Who") == "" && candName != "" {
		dst.Set("X-Quadwire-Who", candName)
	}
}

// serveHTTPPassthrough transparently proxies non-chat endpoints (GET/DELETE,
// /models, /images/*, multipart /audio/*, /files, /batches) without buffering,
// with candidate failover on retryable idempotent GET/HEAD/DELETE requests.
func (g *Gateway) serveHTTPPassthrough(w http.ResponseWriter, r *http.Request) {
	cfg := g.config()
	g.metrics.requestsTotal.Add(1)
	g.metrics.nonChatTotal.Add(1)
	cands := cfg.router.selectFor("", g.isHostShunned)
	if len(cands) == 0 {
		if p := cfg.router.primary(); p != nil {
			cands = []*Candidate{p}
		}
	}
	canFailover := (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodDelete) && len(cands) > 1
	maxTry := 1
	if canFailover {
		maxTry = len(cands)
	}

	var lastRes *http.Response
	var lastErrBody []byte
	var lastErr error

	for idx := range maxTry {
		var cand *Candidate
		if idx < len(cands) {
			cand = cands[idx]
		}
		if idx > 0 {
			g.metrics.failoversTotal.Add(1)
		}
		base := cfg.base
		proto := cfg.upstreamProto
		provider := cfg.provider
		if cand != nil {
			base = cand.BaseURL
			proto = cand.Proto
			provider = cand.Name
		}
		if provider == "" {
			provider = "upstream"
		}
		targetURL := joinUpstreamPath(base, r.URL.Path, r.URL.RawQuery)
		var body io.Reader
		if r.Body != nil && r.Body != http.NoBody && r.Method != http.MethodGet && r.Method != http.MethodHead {
			body = r.Body
		}
		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, body)
		if err != nil {
			writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		if r.ContentLength > 0 {
			upReq.ContentLength = r.ContentLength
		}
		for k, vals := range r.Header {
			switch http.CanonicalHeaderKey(k) {
			case "Host", "Connection", "Content-Length", "Authorization", "X-Api-Key", "X-Goog-Api-Key", "Api-Key":
				continue
			default:
				for _, v := range vals {
					upReq.Header.Add(k, v)
				}
			}
		}
		g.setUpstreamAuthHeaders(upReq.Header, r.Header, cand, proto, nil)
		if cand != nil && cand.vertexTok != nil {
			tok, terr := cand.vertexTok.bearer(r.Context(), time.Now())
			if terr == nil && tok != "" {
				upReq.Header.Set("Authorization", "Bearer "+tok)
			}
		}
		if cand != nil && cand.Bedrock != nil {
			signAWSv4(upReq, nil, *cand.Bedrock, time.Now())
		}

		res, err := g.transport().RoundTrip(upReq)
		if err != nil {
			g.metrics.errorsTransport.Add(1)
			lastErr = err
			lastRes = nil
			continue
		}
		if canFailover && (res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500) && idx+1 < maxTry {
			if res.StatusCode == http.StatusTooManyRequests {
				g.metrics.errors429.Add(1)
			} else {
				g.metrics.errors5xx.Add(1)
			}
			lastErrBody, _ = io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			lastRes = res
			lastErr = nil
			continue
		}
		defer res.Body.Close()
		for k, vals := range res.Header {
			switch http.CanonicalHeaderKey(k) {
			case "Connection", "Transfer-Encoding":
				continue
			default:
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
		}
		w.WriteHeader(res.StatusCode)
		copyWithFlush(w, res.Body)
		g.record(attempt{
			provider:    provider,
			proto:       proto,
			ClientProto: ProtoOfPath(r.URL.Path),
			path:        r.URL.Path,
		}, false, nil)
		return
	}
	if lastErr != nil {
		writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusBadGateway, "upstream_error", lastErr.Error())
		return
	}
	if lastRes != nil {
		w.WriteHeader(lastRes.StatusCode)
		_, _ = w.Write(lastErrBody)
	}
}

func (g *Gateway) serveEmbed(w http.ResponseWriter, r *http.Request, body []byte) {
	cfg := g.config()
	g.metrics.requestsTotal.Add(1)
	g.metrics.embedTotal.Add(1)
	clientProto := protoOfEmbedPath(r.URL.Path)
	model := peekModel(body)
	if model == "" && clientProto == PGemini {
		model = modelFromGeminiPath(r.URL.Path)
	}
	cands := cfg.router.selectFor(model, g.isHostShunned)
	if len(cands) == 0 {
		if p := cfg.router.primary(); p != nil {
			cands = []*Candidate{p}
		}
	}
	if len(cands) == 0 {
		g.metrics.errors5xx.Add(1)
		writeProtoError(w, clientProto, http.StatusServiceUnavailable, "upstream_error", "no upstream candidate available for embedding model")
		return
	}

	var lastRes *http.Response
	var lastErrBody []byte
	var lastErr error

	for idx, cand := range cands {
		if idx > 0 {
			g.metrics.failoversTotal.Add(1)
		}
		upProto := cand.Proto
		provider := cand.Name
		if upProto == "" || upProto == PAnthropic || upProto == PResponses {
			upProto = PChat
		}
		if provider == "" {
			provider = "upstream"
		}
		targetModel := cand.resolveModel(model)
		sameFamily := clientProto == "" || clientProto == upProto || (clientProto != PGemini && upProto != PGemini)

		var upBytes []byte
		var targetURL string
		if sameFamily {
			upBytes = body
			if targetModel != "" && targetModel != model {
				upBytes = rewriteJSONModel(body, targetModel)
			}
			targetURL = embedUpstreamURLForCandidate(cand, upProto, r.URL.Path, r.URL.RawQuery, targetModel, false)
		} else {
			er, err := ParseEmbed(clientProto, body)
			if err != nil {
				writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
				return
			}
			if targetModel != "" {
				er.Model = targetModel
			}
			if model == "" {
				model = er.Model
			}
			upBytes, err = BuildEmbed(upProto, er)
			if err != nil {
				writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
				return
			}
			targetURL = embedUpstreamURLForCandidate(cand, upProto, r.URL.Path, r.URL.RawQuery, er.Model, len(er.Inputs) > 1)
		}

		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(upBytes))
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		upReq.Header.Set("Content-Type", "application/json")
		g.setUpstreamAuthHeaders(upReq.Header, r.Header, cand, upProto, nil)
		if cand.vertexTok != nil {
			if tok, terr := cand.vertexTok.bearer(r.Context(), time.Now()); terr == nil && tok != "" {
				upReq.Header.Set("Authorization", "Bearer "+tok)
				upReq.Header.Del("x-goog-api-key")
			}
		}
		if cand.Bedrock != nil {
			signAWSv4(upReq, upBytes, *cand.Bedrock, time.Now())
		}

		res, err := g.transport().RoundTrip(upReq)
		if err != nil {
			g.metrics.errorsTransport.Add(1)
			lastErr = err
			lastRes = nil
			continue
		}
		maxResp := maxWholeRespBytes
		if cfg.maxBodyBytes > maxResp {
			maxResp = cfg.maxBodyBytes
		}
		raw, rerr := io.ReadAll(io.LimitReader(res.Body, maxResp))
		res.Body.Close()
		if rerr != nil {
			g.metrics.errorsTransport.Add(1)
			lastErr = rerr
			lastRes = nil
			continue
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			if res.StatusCode == http.StatusTooManyRequests {
				g.metrics.errors429.Add(1)
			} else {
				g.metrics.errors5xx.Add(1)
			}
			lastRes = res
			lastErrBody = raw
			lastErr = nil
			if idx+1 < len(cands) {
				continue
			}
		}
		if res.StatusCode >= 400 {
			if ct := res.Header.Get("Content-Type"); ct != "" {
				w.Header().Set("Content-Type", ct)
			} else {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(res.StatusCode)
			_, _ = w.Write(raw)
			return
		}

		var outBytes []byte
		var u *Usage
		if sameFamily {
			outBytes = raw
			if dr, err := DecodeEmbedResp(upProto, raw); err == nil && dr.Usage.Counted {
				uCopy := dr.Usage
				u = &uCopy
			}
		} else {
			dr, err := DecodeEmbedResp(upProto, raw)
			if err != nil {
				writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", err.Error())
				return
			}
			if dr.Model == "" {
				dr.Model = model
			}
			outBytes, err = EncodeEmbedResp(clientProto, dr)
			if err != nil {
				writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", err.Error())
				return
			}
			if dr.Usage.Counted {
				uCopy := dr.Usage
				u = &uCopy
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(outBytes)
		g.record(attempt{
			provider:    provider,
			model:       model,
			proto:       upProto,
			ClientProto: clientProto,
			path:        r.URL.Path,
		}, false, u)
		return
	}
	if lastErr != nil {
		writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", lastErr.Error())
		return
	}
	if lastRes != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(lastRes.StatusCode)
		_, _ = w.Write(lastErrBody)
	}
}

func (g *Gateway) serveRerank(w http.ResponseWriter, r *http.Request, body []byte) {
	cfg := g.config()
	g.metrics.requestsTotal.Add(1)
	g.metrics.nonChatTotal.Add(1)
	clientProto := protoOfRerankPath(r.URL.Path)
	reqIR, err := ParseRerank(clientProto, body)
	if err != nil {
		writeProtoError(w, PChat, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	cands := cfg.router.selectFor(reqIR.Model, g.isHostShunned)
	if len(cands) == 0 {
		if p := cfg.router.primary(); p != nil {
			cands = []*Candidate{p}
		}
	}
	if len(cands) == 0 {
		g.metrics.errors5xx.Add(1)
		writeProtoError(w, PChat, http.StatusServiceUnavailable, "upstream_error", "no upstream candidate available for rerank")
		return
	}

	var lastRes *http.Response
	var lastErrBody []byte
	var lastErr error

	for idx, cand := range cands {
		if idx > 0 {
			g.metrics.failoversTotal.Add(1)
		}
		upProto := rerankProtoOfCandidate(cand)
		cp := *reqIR
		cp.Model = cand.resolveModel(reqIR.Model)
		upBytes, err := BuildRerank(upProto, &cp)
		if err != nil {
			writeProtoError(w, PChat, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		targetURL := rerankUpstreamURL(cand, upProto, r.URL.Path, r.URL.RawQuery)
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(upBytes))
		if err != nil {
			writeProtoError(w, PChat, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		upReq.Header.Set("Content-Type", "application/json")
		g.setUpstreamAuthHeaders(upReq.Header, r.Header, cand, cand.Proto, nil)
		if cand.Bedrock != nil {
			signAWSv4(upReq, upBytes, *cand.Bedrock, time.Now())
		}
		res, err := g.transport().RoundTrip(upReq)
		if err != nil {
			g.metrics.errorsTransport.Add(1)
			lastErr = err
			lastRes = nil
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(res.Body, maxWholeRespBytes))
		res.Body.Close()
		if rerr != nil {
			g.metrics.errorsTransport.Add(1)
			lastErr = rerr
			lastRes = nil
			continue
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			if res.StatusCode == http.StatusTooManyRequests {
				g.metrics.errors429.Add(1)
			} else {
				g.metrics.errors5xx.Add(1)
			}
			lastRes = res
			lastErrBody = raw
			lastErr = nil
			if idx+1 < len(cands) {
				continue
			}
		}
		if res.StatusCode >= 400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.StatusCode)
			_, _ = w.Write(raw)
			return
		}
		dr, err := DecodeRerankResp(upProto, raw)
		if err != nil {
			writeProtoError(w, PChat, http.StatusBadGateway, "upstream_error", err.Error())
			return
		}
		if dr.Model == "" {
			dr.Model = cp.Model
		}
		outBytes, err := EncodeRerankResp(clientProto, dr)
		if err != nil {
			writeProtoError(w, PChat, http.StatusBadGateway, "upstream_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(outBytes)
		var u *Usage
		if dr.Usage.Counted {
			uc := dr.Usage
			u = &uc
		}
		g.record(attempt{provider: cand.Name, model: cp.Model, proto: upProto, ClientProto: clientProto, path: r.URL.Path}, false, u)
		return
	}
	if lastErr != nil {
		writeProtoError(w, PChat, http.StatusBadGateway, "upstream_error", lastErr.Error())
		return
	}
	if lastRes != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(lastRes.StatusCode)
		_, _ = w.Write(lastErrBody)
	}
}

func (g *Gateway) serveCountTokens(w http.ResponseWriter, r *http.Request, body []byte) {
	cfg := g.config()
	g.metrics.requestsTotal.Add(1)
	g.metrics.nonChatTotal.Add(1)
	clientProto := PAnthropic
	if strings.HasSuffix(r.URL.Path, ":countTokens") {
		clientProto = PGemini
	}
	model := peekModel(body)
	if model == "" && clientProto == PGemini {
		model = modelFromGeminiPath(r.URL.Path)
	}
	cands := cfg.router.selectFor(model, g.isHostShunned)
	if len(cands) == 0 {
		if p := cfg.router.primary(); p != nil {
			cands = []*Candidate{p}
		}
	}
	if len(cands) == 0 {
		writeProtoError(w, clientProto, http.StatusServiceUnavailable, "upstream_error", "no upstream candidate available")
		return
	}
	cand := cands[0]
	upProto := cand.Proto
	if upProto == "" {
		upProto = PAnthropic
	}
	targetModel := cand.resolveModel(model)

	var upBytes []byte
	var targetURL string
	if clientProto == upProto {
		upBytes = body
		if targetModel != "" && targetModel != model {
			upBytes = rewriteJSONModel(body, targetModel)
		}
		targetURL = joinUpstreamPath(cand.BaseURL, r.URL.Path, r.URL.RawQuery)
	} else if upProto == PGemini {
		req, err := Parse(clientProto, body)
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		if targetModel != "" {
			req.Model = targetModel
		}
		gemBody, err := Build(PGemini, req)
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		upBytes = append([]byte(`{"generateContentRequest":`), gemBody...)
		upBytes = append(upBytes, '}')
		dep := req.Model
		if dep == "" {
			dep = "gemini-2.5-flash"
		}
		trimmed := strings.TrimRight(cand.BaseURL, "/")
		if hasVersionSuffix(trimmed) {
			targetURL = trimmed + "/models/" + url.PathEscape(dep) + ":countTokens"
		} else {
			targetURL = trimmed + "/v1beta/models/" + url.PathEscape(dep) + ":countTokens"
		}
	} else {
		srcBody := body
		if clientProto == PGemini {
			var wrap struct {
				GenerateContentRequest json.RawMessage `json:"generateContentRequest"`
			}
			if json.Unmarshal(body, &wrap) == nil && len(wrap.GenerateContentRequest) > 0 {
				srcBody = wrap.GenerateContentRequest
			}
		}
		req, err := Parse(clientProto, srcBody)
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		if targetModel != "" {
			req.Model = targetModel
		}
		var berr error
		upBytes, berr = Build(PAnthropic, req)
		if berr != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", berr.Error())
			return
		}
		trimmed := strings.TrimRight(cand.BaseURL, "/")
		if hasVersionSuffix(trimmed) {
			targetURL = trimmed + "/messages/count_tokens"
		} else {
			targetURL = trimmed + "/v1/messages/count_tokens"
		}
	}

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(upBytes))
	if err != nil {
		writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	g.setUpstreamAuthHeaders(upReq.Header, r.Header, cand, upProto, nil)
	res, err := g.transport().RoundTrip(upReq)
	if err != nil {
		writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxWholeRespBytes))
	w.Header().Set("Content-Type", "application/json")
	if res.StatusCode >= 400 || clientProto == upProto {
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(raw)
		return
	}
	var count int
	if upProto == PGemini {
		var gr struct {
			TotalTokens int `json:"totalTokens"`
		}
		_ = json.Unmarshal(raw, &gr)
		count = gr.TotalTokens
	} else {
		var ar struct {
			InputTokens int `json:"input_tokens"`
		}
		_ = json.Unmarshal(raw, &ar)
		count = ar.InputTokens
	}
	w.WriteHeader(res.StatusCode)
	if clientProto == PGemini {
		_, _ = w.Write([]byte(`{"totalTokens":` + strconv.Itoa(count) + `}`))
	} else {
		_, _ = w.Write([]byte(`{"input_tokens":` + strconv.Itoa(count) + `}`))
	}
}
