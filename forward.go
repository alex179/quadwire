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

// handler composes the guard chain around the endpoint.
func (g *Gateway) handler(next http.HandlerFunc) http.Handler {
	guards := []func(*routeMux, http.Handler) http.Handler{
		g.routingUntold, g.readOnlyGuard, g.keySurfaceGuard,
		g.withCaller, g.keptBodyRequests, g.keyLimited,
		g.remoteHeld, g.agentHeld,
		g.keySessions, g.keySlots,
	}
	var h http.Handler = next
	mux := &routeMux{}
	for i := len(guards) - 1; i >= 0; i-- {
		h = guards[i](mux, h)
	}
	return h
}

type routeMux struct{}

func (m *routeMux) Handler(*http.Request) (any, string) { return nil, "" }

func (g *Gateway) routingUntold(mux *routeMux, n http.Handler) http.Handler    { return n }
func (g *Gateway) readOnlyGuard(mux *routeMux, n http.Handler) http.Handler    { return n }
func (g *Gateway) keySurfaceGuard(mux *routeMux, n http.Handler) http.Handler  { return n }
func (g *Gateway) withCaller(mux *routeMux, n http.Handler) http.Handler       { return n }
func (g *Gateway) keptBodyRequests(mux *routeMux, n http.Handler) http.Handler { return n }
func (g *Gateway) keyLimited(mux *routeMux, n http.Handler) http.Handler       { return n }
func (g *Gateway) remoteHeld(mux *routeMux, n http.Handler) http.Handler       { return n }
func (g *Gateway) agentHeld(mux *routeMux, n http.Handler) http.Handler        { return n }

func (g *Gateway) keySessions(mux *routeMux, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := requestKey(r)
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
	proto       string
	try         int
	queued      time.Duration
	ClientProto string
	path        string
	rawQuery    string
	headers     http.Header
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

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, body []byte) {
	clientProto := ProtoOfPath(r.URL.Path)
	model := peekModel(body)
	if model == "" && clientProto == PGemini {
		model = modelFromGeminiPath(r.URL.Path)
	}
	provider := g.provider
	if provider == "" {
		provider = "upstream"
	}
	cand := attempt{
		provider:    provider,
		model:       model,
		proto:       g.upstreamProto,
		ClientProto: clientProto,
		path:        r.URL.Path,
		rawQuery:    r.URL.RawQuery,
		headers:     r.Header,
	}

	var lastRes *http.Response
	var lastErrBody []byte
	var lastErr error
	var wrote bool

	for range 3 {
		lastRes, lastErrBody, wrote, lastErr = g.attemptOnce(r.Context(), w, cand, body)
		if wrote {
			return
		}
		if lastErr != nil {
			var ce *clientError
			var rr *rpmRefused
			var nr *nonRetryableError
			if errors.As(lastErr, &ce) || errors.As(lastErr, &rr) || errors.As(lastErr, &nr) || r.Context().Err() != nil {
				break
			}
		} else if lastRes != nil && lastRes.StatusCode < 500 && lastRes.StatusCode != http.StatusTooManyRequests {
			break
		}
		cand.try++
	}

	if lastErr != nil {
		var ce *clientError
		var rr *rpmRefused
		switch {
		case errors.As(lastErr, &ce):
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", ce.Error())
		case errors.As(lastErr, &rr):
			secs := int(rr.RetryAfter().Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			writeProtoError(w, clientProto, http.StatusTooManyRequests, "rate_limit_error", rr.Error())
		default:
			writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", lastErr.Error())
		}
		return
	}
	if lastRes != nil {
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
	res, _, _, err := g.attemptOnce(ctx, w, a, body)
	return res, err
}

func (g *Gateway) attemptOnce(ctx context.Context, w io.Writer, a attempt, body []byte) (*http.Response, []byte, bool, error) {
	post := func(targetURL string, b []byte) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		g.setUpstreamAuthHeaders(req.Header, a.headers, a.proto, a.provider)
		return g.transport().RoundTrip(req)
	}

	// Same protocol on both sides: passthrough copy + incremental usage sniff.
	if a.ClientProto == "" || a.ClientProto == a.proto {
		targetURL := upstreamURL(g.base, a.proto, a.path, a.rawQuery, a.model, false)
		res, err := post(targetURL, body)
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
		copyWithFlush(io.MultiWriter(w, sniffer), res.Body)
		u := sniffer.Finish()
		g.record(a, sniffer.sawSSE, u)
		return res, nil, true, nil
	}

	// Translated path: parse -> IR -> build, then incremental stream or whole reply.
	req, err := Parse(a.ClientProto, body)
	if err != nil {
		return nil, nil, false, &clientError{err: err}
	}
	if a.ClientProto == PGemini && isGeminiStreamPath(a.path) {
		req.Stream = true
	}
	if req.Model == "" && a.model != "" {
		req.Model = a.model
	}
	dialect := ResolveDialect(g.upstreamDialect, g.base, req.Model)
	if req.Dialect == "" {
		req.Dialect = dialect
	}
	up, err := BuildWithDialect(a.proto, dialect, req)
	if err != nil {
		return nil, nil, false, &clientError{err: err}
	}
	targetURL := upstreamURL(g.base, a.proto, a.path, a.rawQuery, req.Model, req.Stream)
	res, err := post(targetURL, up)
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
			rw.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			rw.Header().Set("Cache-Control", "no-cache")
			if res.StatusCode != http.StatusOK {
				rw.WriteHeader(res.StatusCode)
			}
		}
		u, derr := TranslateStream(a.proto, a.ClientProto, res.Body, w)
		if derr != nil {
			return res, nil, true, derr
		}
		g.record(a, true, u)
		return res, nil, true, nil
	}

	maxResp := maxWholeRespBytes
	if g.maxBodyBytes > maxResp {
		maxResp = g.maxBodyBytes
	}
	upBytes, rerr := io.ReadAll(io.LimitReader(res.Body, maxResp))
	if rerr != nil {
		return res, nil, false, &nonRetryableError{err: rerr}
	}
	resp, derr := DecodeWhole(a.proto, upBytes)
	if derr != nil {
		return res, nil, false, &nonRetryableError{err: derr}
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
		g.record(a, false, &resp.Usage)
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

func (g *Gateway) setUpstreamAuthHeaders(dst, src http.Header, proto, provider string) {
	if v := src.Get("anthropic-version"); v != "" {
		dst.Set("anthropic-version", v)
	}
	if v := src.Get("X-Quadwire-Who"); v != "" {
		dst.Set("X-Quadwire-Who", v)
	}
	if g.upstreamAPIKey != "" {
		switch proto {
		case PAnthropic:
			dst.Set("x-api-key", g.upstreamAPIKey)
		case PGemini:
			dst.Set("x-goog-api-key", g.upstreamAPIKey)
		default:
			dst.Set("Authorization", "Bearer "+g.upstreamAPIKey)
		}
	} else {
		for _, hdr := range []string{"Authorization", "x-api-key", "x-goog-api-key"} {
			if v := src.Get(hdr); v != "" {
				dst.Set(hdr, v)
			}
		}
	}
	if proto == PAnthropic && dst.Get("anthropic-version") == "" {
		dst.Set("anthropic-version", "2023-06-01")
	}
	if dst.Get("X-Quadwire-Who") == "" && provider != "" {
		dst.Set("X-Quadwire-Who", provider)
	}
}

// serveHTTPPassthrough transparently proxies non-chat endpoints (GET/DELETE,
// /models, /images/*, multipart /audio/*, /files, /batches) without buffering.
func (g *Gateway) serveHTTPPassthrough(w http.ResponseWriter, r *http.Request) {
	targetURL := joinUpstreamPath(g.base, r.URL.Path, r.URL.RawQuery)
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
		case "Host", "Connection", "Content-Length", "Authorization", "X-Api-Key", "X-Goog-Api-Key":
			continue
		default:
			for _, v := range vals {
				upReq.Header.Add(k, v)
			}
		}
	}
	provider := g.provider
	if provider == "" {
		provider = "upstream"
	}
	g.setUpstreamAuthHeaders(upReq.Header, r.Header, g.upstreamProto, provider)

	res, err := g.transport().RoundTrip(upReq)
	if err != nil {
		writeProtoError(w, ProtoOfPath(r.URL.Path), http.StatusBadGateway, "upstream_error", err.Error())
		return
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
		proto:       g.upstreamProto,
		ClientProto: ProtoOfPath(r.URL.Path),
		path:        r.URL.Path,
	}, false, nil)
}

func (g *Gateway) serveEmbed(w http.ResponseWriter, r *http.Request, body []byte) {
	clientProto := protoOfEmbedPath(r.URL.Path)
	upProto := g.upstreamProto
	if upProto == "" || upProto == PAnthropic || upProto == PResponses {
		upProto = PChat
	}
	provider := g.provider
	if provider == "" {
		provider = "upstream"
	}
	model := peekModel(body)
	if model == "" && clientProto == PGemini {
		model = modelFromGeminiPath(r.URL.Path)
	}
	sameFamily := clientProto == "" || clientProto == upProto || (clientProto != PGemini && upProto != PGemini)

	var upBytes []byte
	var targetURL string
	if sameFamily {
		upBytes = body
		targetURL = embedUpstreamURL(g.base, upProto, r.URL.Path, r.URL.RawQuery, model, false)
	} else {
		er, err := ParseEmbed(clientProto, body)
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		if er.Model == "" && model != "" {
			er.Model = model
		}
		if model == "" {
			model = er.Model
		}
		upBytes, err = BuildEmbed(upProto, er)
		if err != nil {
			writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		targetURL = embedUpstreamURL(g.base, upProto, r.URL.Path, r.URL.RawQuery, er.Model, len(er.Inputs) > 1)
	}

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(upBytes))
	if err != nil {
		writeProtoError(w, clientProto, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	g.setUpstreamAuthHeaders(upReq.Header, r.Header, upProto, provider)

	res, err := g.transport().RoundTrip(upReq)
	if err != nil {
		writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	defer res.Body.Close()

	maxResp := maxWholeRespBytes
	if g.maxBodyBytes > maxResp {
		maxResp = g.maxBodyBytes
	}
	raw, rerr := io.ReadAll(io.LimitReader(res.Body, maxResp))
	if rerr != nil {
		writeProtoError(w, clientProto, http.StatusBadGateway, "upstream_error", rerr.Error())
		return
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
}
