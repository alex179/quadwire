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

func upstreamURL(base, proto, clientPath, rawQuery, model string, stream bool) string {
	switch proto {
	case PChat:
		return base + "/v1/chat/completions"
	case PAnthropic:
		return base + "/v1/messages"
	case PResponses:
		return base + "/v1/responses"
	case PGemini:
		if ProtoOfPath(clientPath) == PGemini {
			u := base + clientPath
			if rawQuery != "" {
				u += "?" + rawQuery
			}
			return u
		}
		if model == "" {
			model = "gemini"
		}
		suffix := ":generateContent"
		if stream {
			suffix = ":streamGenerateContent?alt=sse"
		}
		return base + "/v1beta/models/" + url.PathEscape(model) + suffix
	default:
		if clientPath != "" {
			u := base + clientPath
			if rawQuery != "" {
				u += "?" + rawQuery
			}
			return u
		}
		return base + "/v1/chat/completions"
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
		if v := a.headers.Get("anthropic-version"); v != "" {
			req.Header.Set("anthropic-version", v)
		}
		if v := a.headers.Get("X-Quadwire-Who"); v != "" {
			req.Header.Set("X-Quadwire-Who", v)
		}
		if g.upstreamAPIKey != "" {
			switch a.proto {
			case PAnthropic:
				req.Header.Set("x-api-key", g.upstreamAPIKey)
			case PGemini:
				req.Header.Set("x-goog-api-key", g.upstreamAPIKey)
			default:
				req.Header.Set("Authorization", "Bearer "+g.upstreamAPIKey)
			}
		} else {
			for _, hdr := range []string{"Authorization", "x-api-key", "x-goog-api-key"} {
				if v := a.headers.Get(hdr); v != "" {
					req.Header.Set(hdr, v)
				}
			}
		}
		if a.proto == PAnthropic && req.Header.Get("anthropic-version") == "" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		if req.Header.Get("X-Quadwire-Who") == "" && a.provider != "" {
			req.Header.Set("X-Quadwire-Who", a.provider)
		}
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
	up, err := Build(a.proto, req)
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
