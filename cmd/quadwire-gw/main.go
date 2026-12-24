// Command quadwire-gw runs the gateway as a server: the composed guard
// chain around the endpoint, one upstream candidate, a fact sink on disk.
//
// The who() that rpm windows key on is the X-Magpie-Who request header
// (the candidate's identity: key, account, provider); a standalone server
// has no candidate layer, so -rpm installs the window under the empty who.
package main

import (
	"flag"
	"log"
	"net/http"

	qw "github.com/alex179/quadwire"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:3425", "listen address")
	upstream := flag.String("upstream", "https://koranxz.duckdns.org", "upstream origin")
	proto := flag.String("proto", string(qw.PChat), "upstream protocol: chat|anthropic|gemini|responses")
	facts := flag.String("facts", "", "fact sink directory (empty = ./magpiegw-facts)")
	slots := flag.Int("key-concurrency", 0, "per-key slot count (0 = unlimited)")
	sessions := flag.Int("max-sessions", 0, "per-key conversation cap (0 = unlimited)")
	rpm := flag.Int("rpm", 0, "requests per minute under the empty who (0 = unlimited)")
	flag.Parse()

	opts := qw.Options{
		BaseURL:        *upstream,
		UpstreamProto:  *proto,
		DataDir:        *facts,
		KeyConcurrency: *slots,
		MaxSessions:    *sessions,
	}
	if *rpm > 0 {
		opts.RPMWindows = map[string]int{"": *rpm}
	}

	g := qw.NewGateway(opts)
	log.Printf("quadwire listening on %s -> %s (%s)", *addr, *upstream, *proto)
	log.Fatal(http.ListenAndServe(*addr, g))
}
