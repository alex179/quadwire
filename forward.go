package quadwire

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"
)

// ---------------------------------------------------------------------------
// The request path (gateway.go, observed in goroutine 70546)
//
//	Handler chain (observed order, two independent stacks agree):
//	  routingUntold        unrouted.go:74
//	  readOnlyGuard        readonly_until.go:53
//	  keySurfaceGuard      key_surface.go:183
//	  withCaller           remote_magpie.go:202
//	  keptBodyRequests     remote_dict.go:709
//	  keyLimited           key_limit.go:54
//	  remoteHeld           remote_magpie.go:131
//	  agentHeld            agent_accounts.go:45
//	  keySessions          session_cap.go:287
//	  keySlots             key_slots.go:121
//	  routes.handle        gateway.go:3405 -> serveAgent middleware.go:99
//	  serve                gateway.go:6240   (104 KB monolith)
//	  attempt              gateway.go:8457
//	  passthrough          gateway.go:10039  (same-protocol: bytes copy)
//	  forward              gateway.go:8636 -> forwardOnce :9248
//	  Provider.Do          plugins.go:1345 -> Provider.do :1371
//	  transport x7 + v4Retry -> http.Transport.getConn
//
// One goroutine per request carries all of it: the guards, the plan, the
// tries, the copy, the collect. The concurrency is in what the goroutine
// waits on (slots, rpm, stalls, sockets), not in extra goroutines — except
// the socket reader and the fact writer.
// ---------------------------------------------------------------------------

// handler composes the observed guard order. Each guard is a plain
// middleware; keySlots and keySessions are the concurrency ones.
func (g *Gateway) handler(next http.HandlerFunc) http.Handler {
	guards := []func(*routeMux, http.Handler) http.Handler{
		g.routingUntold, g.readOnlyGuard, g.keySurfaceGuard,
		g.withCaller, g.keptBodyRequests, g.keyLimited,
		g.remoteHeld, g.agentHeld,
		g.keySessions, g.keySlots,
	}
	var h http.Handler = http.HandlerFunc(next)
	mux := &routeMux{}
	for i := len(guards) - 1; i >= 0; i-- {
		h = guards[i](mux, h)
	}
	return h
}

type routeMux struct{}

func (m *routeMux) Handler(*http.Request) (any, string) { return nil, "" }

// guard stubs: the two concurrency gates are real (lanes.go); the rest are
// order placeholders matching the observed stack.
func (g *Gateway) routingUntold(mux *routeMux, n http.Handler) http.Handler   { return n }
func (g *Gateway) readOnlyGuard(mux *routeMux, n http.Handler) http.Handler   { return n }
func (g *Gateway) keySurfaceGuard(mux *routeMux, n http.Handler) http.Handler { return n }
func (g *Gateway) withCaller(mux *routeMux, n http.Handler) http.Handler      { return n }
func (g *Gateway) keptBodyRequests(mux *routeMux, n http.Handler) http.Handler {
	return n
}
func (g *Gateway) keyLimited(mux *routeMux, n http.Handler) http.Handler { return n }
func (g *Gateway) remoteHeld(mux *routeMux, n http.Handler) http.Handler { return n }
func (g *Gateway) agentHeld(mux *routeMux, n http.Handler) http.Handler  { return n }

func (g *Gateway) keySessions(mux *routeMux, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		release, ok := g.sessions.enter(key, r.URL.Query().Get("session") != "")
		if !ok {
			http.Error(w, `{"error":{"message":"session limit","type":"rate_limit_error"}}`, http.StatusTooManyRequests)
			return
		}
		defer release()
		n.ServeHTTP(w, r)
	})
}

func (g *Gateway) keySlots(mux *routeMux, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		release, ok := g.slots.acquire(r.Context(), key)
		if !ok {
			http.Error(w, `{"error":{"message":"no slot","type":"rate_limit_error"}}`, http.StatusTooManyRequests)
			return
		}
		defer release() // held until the handler returns: a stream's to its end
		n.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// serve -> attempt -> passthrough/forward
// ---------------------------------------------------------------------------

type attempt struct {
	provider    string
	model       string
	proto       string
	try         int
	queued      time.Duration // what the slot wait cost (Try.Queued)
	ClientProto string        // the protocol the client spoke; empty = same as proto
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, body []byte) {
	// plan: keyFit fallback.go:588 + model/session affinity. Reference:
	// one candidate; magpie's loop refuses before the first byte and hands
	// the next candidate over ("refused: handed to the next candidate").
	cand := attempt{provider: "koranxz", model: "Qwen4-35B-A3B-BF16", proto: g.upstreamProto, ClientProto: ProtoOfPath(r.URL.Path)}
	for range 3 { // serve's tries: a refusal before the first byte is the
		// next candidate's problem; after the first byte it is this
		// stream's truth
		res, err := g.attempt(r.Context(), w, cand, body)
		if err == nil && res.StatusCode < 400 {
			break
		}
		cand.try++
		if cand.try >= 3 {
			break
		}
	}
}

// attempt is one try: slot (inside the try for lazy routes), rpm room,
// then either the passthrough copy or a translated forward.
func (g *Gateway) attempt(ctx context.Context, w io.Writer, a attempt, body []byte) (*http.Response, error) {
	post := func(b []byte) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
			g.base+"/v1/chat/completions", mustBody(b))
		req.Header.Set("Content-Type", "application/json")
		return g.transport().RoundTrip(req)
	}

	// Same protocol on both sides: the reply is the client's, bytes for
	// bytes, and the sniffer reads usage out of the very bytes it copies
	// (magpie gateway.go:10039 passthrough).
	if a.ClientProto == "" || a.ClientProto == a.proto {
		res, err := post(body)
		if err != nil {
			return nil, err
		}
		if res.StatusCode == http.StatusOK {
			var tee bytes.Buffer
			copyWithFlush(io.MultiWriter(w, &tee), res.Body)
			g.record(a, true, Sniff(a.proto, tee.Bytes()))
		}
		return res, err
	}

	// Translated: parse the client's wire into the IR, build the
	// candidate's wire, forward, decode the upstream stream back into IR
	// deltas, encode them onto the client's wire. magpie does this inside
	// serve's monolith; the seam is the IR.
	req, err := Parse(a.ClientProto, body)
	if err != nil {
		return nil, err
	}
	up, err := Build(a.proto, req)
	if err != nil {
		return nil, err
	}
	res, err := post(up)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return res, nil
	}
	upBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if req.Stream {
		ds, derr := DecodeStream(a.proto, upBytes)
		if derr != nil {
			return res, derr
		}
		out, _ := EncodeStream(a.ClientProto, ds)
		w.Write(out)
		for _, d := range ds {
			if d.Usage != nil {
				g.record(a, true, d.Usage)
				break
			}
		}
	} else {
		resp, derr := DecodeWhole(a.proto, upBytes)
		if derr != nil {
			return res, derr
		}
		out, _ := EncodeWhole(a.ClientProto, resp)
		w.Write(out)
		if resp.Usage.Counted {
			g.record(a, false, &resp.Usage)
		}
	}
	return res, nil
}

func mustBody(b []byte) io.Reader { return &nopBody{b: b} }

type nopBody struct {
	b []byte
	i int
}

func (n *nopBody) Read(p []byte) (int, error) {
	if n.i >= len(n.b) {
		return 0, io.EOF
	}
	c := copy(p, n.b[n.i:])
	n.i += c
	return c, nil
}

// copyWithFlush is the passthrough copy: each chunk out is flushed, so a
// stream's first byte reaches the client while the upstream is still
// generating (observed: SSE chunks with : keep-alive comments riding
// through untouched).
func copyWithFlush(w io.Writer, up io.Reader) {
	buf := make([]byte, 32*1024)
	fl, _ := w.(http.Flusher)
	for {
		n, err := up.Read(buf)
		if n > 0 {
			w.Write(buf[:n])
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
