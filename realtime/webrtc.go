package realtime

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"

	qw "github.com/alex179/quadwire"
)

// WebRTCProxy proxies OpenAI WebRTC Realtime session creation
// (/v1/realtime/sessions) and SDP offer/answer signaling (/v1/realtime/calls)
// with upstream credential injection and session concurrency enforcement.
type WebRTCProxy struct {
	px     *Proxy
	client *http.Client
}

// NewWebRTCProxy builds a WebRTC Realtime signaling proxy sharing Options with Proxy.
func NewWebRTCProxy(o Options) *WebRTCProxy {
	px := NewProxy(o)
	cl := o.HTTPClient
	if cl == nil {
		cl = http.DefaultClient
	}
	return &WebRTCProxy{px: px, client: cl}
}

func (w *WebRTCProxy) targetURL(r *http.Request) string {
	base := w.px.base
	model := r.URL.Query().Get("model")
	dialect := qw.ResolveDialect(w.px.opts.UpstreamDialect, base, model)
	if dialect == qw.DialectAzure {
		ver := w.px.opts.APIVersion
		if ver == "" {
			ver = "2025-04-01-preview"
		}
		q, _ := url.ParseQuery(r.URL.RawQuery)
		if q.Get("api-version") == "" {
			q.Set("api-version", ver)
		}
		if strings.HasSuffix(r.URL.Path, "/sessions") {
			return base + "/openai/realtimeapi/sessions?" + q.Encode()
		}
		return base + "/openai/realtimeapi/calls?" + q.Encode()
	}
	rel := r.URL.Path
	if hasVerSuffix(base) && strings.HasPrefix(rel, "/v1/") {
		rel = rel[len("/v1"):]
	}
	u := base + rel
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	return u
}

func (w *WebRTCProxy) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	release, ok := w.px.acquireSession(callerKey(r))
	if !ok {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusTooManyRequests)
		_, _ = rw.Write([]byte(`{"error":{"type":"rate_limit_error","message":"realtime session limit reached"}}`))
		return
	}
	defer release()

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(rw, "failed to read signaling body", http.StatusBadRequest)
		return
	}
	target := w.targetURL(r)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		upReq.Header.Set("Content-Type", ct)
	}
	model := r.URL.Query().Get("model")
	dialect := qw.ResolveDialect(w.px.opts.UpstreamDialect, w.px.base, model)
	for k, vals := range w.px.opts.UpstreamHeaders {
		for _, v := range vals {
			upReq.Header.Set(k, v)
		}
	}
	if w.px.opts.UpstreamAPIKey != "" {
		if dialect == qw.DialectAzure {
			upReq.Header.Set("api-key", w.px.opts.UpstreamAPIKey)
		} else {
			upReq.Header.Set("Authorization", "Bearer "+w.px.opts.UpstreamAPIKey)
		}
	} else {
		for _, h := range []string{"Authorization", "api-key", "x-api-key"} {
			if v := r.Header.Get(h); v != "" {
				upReq.Header.Set(h, v)
			}
		}
	}

	res, err := w.client.Do(upReq)
	if err != nil {
		http.Error(rw, "upstream webrtc signaling failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	for k, vals := range res.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Connection", "Transfer-Encoding":
			continue
		default:
			for _, v := range vals {
				rw.Header().Add(k, v)
			}
		}
	}
	rw.WriteHeader(res.StatusCode)
	_, _ = io.Copy(rw, res.Body)
}
