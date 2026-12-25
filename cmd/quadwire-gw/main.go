// Command quadwire-gw runs the gateway as a server: the composed guard
// chain around the endpoint, one upstream candidate, and a fact sink on disk.
//
// The who() that RPM windows key on is the X-Quadwire-Who request header
// (the candidate's identity: key, account, or provider); a standalone server
// has no candidate layer, so -rpm installs the window under the empty key.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	qw "github.com/alex179/quadwire"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	upstream := flag.String("upstream", "https://api.openai.com", "upstream origin")
	proto := flag.String("proto", string(qw.PChat), "upstream protocol: chat|anthropic|gemini|responses")
	dialect := flag.String("dialect", "", "upstream vendor dialect (empty = auto-detect)")
	apiKey := flag.String("api-key", os.Getenv("QUADWIRE_UPSTREAM_KEY"), "upstream API key (or QUADWIRE_UPSTREAM_KEY)")
	facts := flag.String("facts", "", "fact sink directory (empty = ./quadwire-facts)")
	slots := flag.Int("key-concurrency", 0, "per-key slot count (0 = unlimited)")
	sessions := flag.Int("max-sessions", 0, "per-key conversation cap (0 = unlimited)")
	rpm := flag.Int("rpm", 0, "requests per minute under the empty who (0 = unlimited)")
	tpm := flag.Int("tpm", 0, "tokens per minute under the empty who (0 = unlimited)")
	maxBody := flag.Int64("max-body", 0, "max request body bytes (0 = 32 MiB)")
	statsPath := flag.String("stats-path", "", "optional HTTP GET endpoint returning gateway stats JSON")
	metricsPath := flag.String("metrics-path", "", "optional HTTP GET endpoint serving Prometheus metrics")
	guardrailPII := flag.Bool("guardrail-pii", false, "redact emails, phone numbers, and API keys from request text")
	allowModels := flag.String("allow-models", "", "comma-separated model allowlist patterns (e.g. gpt-4o*,claude-*)")
	flag.Parse()

	opts := qw.Options{
		BaseURL:         *upstream,
		UpstreamProto:   *proto,
		UpstreamDialect: *dialect,
		UpstreamAPIKey:  *apiKey,
		DataDir:         *facts,
		KeyConcurrency:  *slots,
		MaxSessions:     *sessions,
		MaxBodyBytes:    *maxBody,
	}
	if *guardrailPII {
		opts.Guardrails = append(opts.Guardrails, qw.NewPIIRedactGuardrail())
	}
	if strings.TrimSpace(*allowModels) != "" {
		var pats []string
		for _, p := range strings.Split(*allowModels, ",") {
			if p = strings.TrimSpace(p); p != "" {
				pats = append(pats, p)
			}
		}
		if len(pats) > 0 {
			opts.Guardrails = append(opts.Guardrails, qw.NewModelAllowlistGuardrail(pats))
		}
	}
	if *rpm > 0 {
		opts.RPMWindows = map[string]int{"": *rpm}
	}
	if *tpm > 0 {
		opts.TPMWindows = map[string]int{"": *tpm}
	}

	g := qw.NewGateway(opts)
	defer g.Close()

	var handler http.Handler = g
	if *statsPath != "" || *metricsPath != "" {
		promH := g.PrometheusHandler()
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && *statsPath != "" && r.URL.Path == *statsPath {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(g.Stats())
				return
			}
			if r.Method == http.MethodGet && *metricsPath != "" && r.URL.Path == *metricsPath {
				promH.ServeHTTP(w, r)
				return
			}
			g.ServeHTTP(w, r)
		})
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	log.Printf("quadwire listening on %s -> %s (%s)", *addr, *upstream, *proto)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		_ = g.Close()
		log.Fatal(err)
	}
}
