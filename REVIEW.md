# REVIEW.md — handover and review document

Two audiences in one file. **Part A** is the handover: what this is, where
it came from, what is verified, what is open. **Part B** is the review
document: the architecture map, the API surface, the gates with their exact
commands, and an ordered checklist with the questions a reviewer should ask
at each step.

## Part A — handover

### What it is

A reference SDK for a multi-protocol model gateway: four wire protocols
(OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, Google
Gemini) over one middle representation (the IR), plus the concurrency
runtime that carries a request through guards, slots, rate windows, stalls,
sockets and a fact writer. Stdlib only. Module `github.com/alex179/quadwire`.

### Where it came from

Reverse engineering, not authorship in the usual sense. The protocol layer
and the concurrency architecture were recovered from a running reference
deployment:

- goroutine dumps and route probes of a live gateway (`127.0.0.1:3425`),
  taken with the gateway's own observation endpoints
- the shipped binary's pclntab funcname table and build-info
  (`vcs.revision e749ec2f`, clean tree)
- the reference source tree at `e2468fb`, diffed against shipped `e749ec2f`
- tooling: [morluto/rea](https://github.com/morluto/rea) (REA 7.2.0)

The reference is **yetone/magpie** (MIT); its notice is retained in
NOTICE.md, and per-primitive comments cite the reference file each primitive
came from (`gateway.go:6240`, `concurrency.go`, `upstream_stall.go`, …).
Citations name the reference; the product name is quadwire. Nothing in the
git log names magpie except those two citations (the attribution line and
the LICENSE-fix commit body).

### What is verified

| gate | command | result |
|---|---|---|
| vet | `go vet ./...` | clean |
| tests + race + cover | `go test -race -cover ./...` | 34 pass, 72.9% |
| race repeat | `go test -race -count 3 ./...` | clean (one real race found and fixed: `lanes.take` read the `freed` field unlocked) |
| fuzz | `go test -fuzz FuzzParseRoundtrip -fuzztime 8s` | 8 seeds, no crashes (container worker-limited exec rate) |
| bench | `go test -bench . -benchtime 200x` | passthrough 117µs, translate 4.7µs, parse+build 11.2µs, sniff 2.2µs |
| mesh | `TestMeshAllEdges` | 16 directed edges × 5 features = 80 checks |
| consumer | `cd consumer && go test ./...` | external module, replace => .. |
| stranger | fresh module, `go get …@v0.1.1`, sandbox test | pass |
| remote CI | `gh run list` | six runs, all success |
| display | pkg.go.dev, releases, proxy | 200 ×4 examples; v0.1.1 Latest; zip LICENSE correct |

### Publication state

- repo `github.com/alex179/quadwire`, PUBLIC, root commit + `b6020ad`
- tags `v0.1.0` (first release), `v0.1.1` (LICENSE holder fix; the proxy
  caches a version's zip immutably, so a fix ships as a new version string)
- releases v0.1.0 + v0.1.1, Latest = v0.1.1
- `go get github.com/alex179/quadwire` bare-resolves to v0.1.1 via
  `@v/list`; the proxy's `@latest` endpoint lags (display-only cache,
  self-heals)

### Open items

1. Proxy `@latest` display cache lags the moved tags; self-heals.
2. GitHub gc keeps the pre-squash commits hash-reachable for a while;
   unreachable from any ref, pollutes nothing.
3. Workspace-side: glab reports two config files
   (`~/.config/glab-cli/config.yml` and
   `~/Library/Application Support/glab-cli/config.yml`); clean one before
   the next DHB-side publish.
4. Cosmetic: repo topics/badges; a v0.1.2 tag if you want REVIEW.md inside
   the module zip (it ships in the repo now, not in the v0.1.1 zip).
5. Production rule not encoded in code: **per-edge evidence** — an edge in
   use without samples is not a passing edge. The mesh and the fuzz seeds
   are the beginning of that corpus, not the whole of it.

## Part B — review document

### Architecture map

```
client ─▶ guards ─▶ route ─▶ serve ─▶ plan ─▶ attempt ─▶ transport ─▶ upstream
              │                              │                      ├ rpm window (60s+1s)
              │                              │                      ├ stall guard (90s)
              │                              │                      ├ socket shun
              │                              │                      └ v4 retry
              │                              ├ passthrough: bytes copy + sniff
              │                              └ translate: parse ─▶ IR ─▶ build,
              │                                        decode ─▶ deltas ─▶ encode
              └ slots / sessions / rpm / held gates
                                             └▶ fact writer (coalesced / batched / ring)
```

Guards, in observed order (two independent goroutine stacks agree):
routingUntold, readOnlyGuard, keySurfaceGuard, withCaller,
keptBodyRequests, keyLimited, remoteHeld, agentHeld, keySessions, keySlots.

### API surface

| symbol | what |
|---|---|
| `Options` / `NewGateway` | configuration: BaseURL, UpstreamProto, RT (http.RoundTripper), FactSink, DataDir, KeyConcurrency, MaxSessions, RPMWindows, Stall, ShunTick |
| `(*Gateway).Handler` / `ServeHTTP` | the composed chain around the endpoint |
| `FactSink` / `Record` | the fact row: id, provider, model, protos, stream, usage, at |
| `Parse` / `Build` | wire request ↔ IR |
| `DecodeStream` / `EncodeStream` | wire stream ↔ `[]Delta` |
| `DecodeWhole` / `EncodeWhole` | wire reply ↔ `*Resp` |
| `Sniff` | usage out of bytes that never passed a parse |
| `PChat` `PAnthropic` `PGemini` `PResponses` `ProtoOfPath` | protocol identity |
| `Version` | 0.1.1 |

Internal (deliberately not exported): the guard chain, `keySlotGate`,
`sessionCap`, `rpmWindow`, the transport chain, `wsSession`, `codexKept`,
`fileSink`, the IR seam types' internals, `attempt`.

### File map

| file | what | review with |
|---|---|---|
| `doc.go` | package doc, architecture, evidence ledger | read first |
| `api.go` | Options / NewGateway / Handler / FactSink | the public seam |
| `ir.go` | Part / Message / Request / Delta / Resp / Usage | the seam's vocabulary |
| `wire.go` | the dispatch table + whole-message codecs + Sniff | one function per stage per protocol |
| `chatwire.go` `anthropicwire.go` `geminiwire.go` `responseswire.go` | parse / build / stream decode / stream encode per wire | the whitelist (what translates) |
| `lanes.go` | lanes, keySlots, sessionCap, rpmWindow | the concurrency primitives |
| `transport.go` | chain order, stallGuard, codexSocket, rpmTransport | the transport seam |
| `pumps.go` | wsSession (unbuffered chan backpressure), codexKept, backoff | the pumps |
| `forward.go` | guard composition, serve, attempt, passthrough vs translate | the request path |
| `factwriter.go` | fileSink: coalesced affinity, ~180s batch, inner ring | the fact rhythms |
| `*_test.go` | 34 tests + 4 examples + mesh + fuzz + bench | the evidence |
| `consumer/` | external module smoke | the open-source gate |

### Coverage and its residue

54 feature lines across the four protocols. Translate path = write-set;
passthrough path = byte fidelity. Residue (passthrough-only, by design,
same in magpie and new-api):

| protocol | residue |
|---|---|
| Chat | partial tool calls, gemini signature replay, MiniMax think tag, legacy functions, seed/n/logprobs/logit_bias/penalties, user/audio/prediction |
| Messages | defer_loading, media_type/source fields, domains, server-tool translation, citations/batch/container, asSent, byte-exact seal, TTL family |
| Gemini | fileData, allowedFunctionNames, toolConfig, imageConfig/code-exec, safetySettings/cachedContent, live/bidi |
| Responses | previous_response_id, WS dialect, reasoning seal, custom tool, hosted tools, compact, include |

The signature survives only edges whose both sides carry a signature field
(Anthropic, Gemini): 4 of 16 mesh edges, by design.

### Review checklist, in order

1. **doc.go / README** — does the story match the code? Evidence ledger vs
   the comments' citations.
2. **api.go** — is the public seam enough? Options covers what a caller
   needs; no unexported type hides in an exported field (that leak existed:
   `Options.RT roundTripper`, fixed to `http.RoundTripper` + rtAdapter).
3. **ir.go** — the Part kinds: six, with Signature/SignedBy/Sealed/SealedBy
   for the fidelity layer. Ask: does every protocol's wire have a home for
   every Part kind? (KImage has a parse and no build on the gemini side:
   known, in the residue table.)
4. **wire.go** — one dispatch function per stage. Ask: does any protocol
   branch leak into another's file?
5. **the four wire files** — the whitelist. Ask per file: which fields does
   Build write that Parse does not read, or vice versa? (Those are the
   translate losses; the residue table should match.)
6. **lanes.go** — the primitives. Ask: who holds the lock when `freed` is
   read? (Snapshot under the lock — the race that `-count 3` found.)
7. **transport.go** — chain order rpm→stall→socket→v4. Ask: where is room
   waited for? (After the concurrency slot, right before the send.)
8. **pumps.go** — the unbuffered chan is the backpressure; goingAway
   graceful when idle, immediate when turning.
9. **forward.go** — passthrough vs translate fork; the tee + Sniff on the
   passthrough path.
10. **factwriter.go** — three rhythms; the crash window is measured
    (kill -9 mid-stream loses the in-memory tail), not assumed.
11. **tests** — mesh 80 checks; fuzz seeds; the examples as documentation.
12. **consumer/** — if an exported field hides an unexported type, it fails
    here first.
13. **gates** — run the commands in Part A's table.

### Reproduction

```bash
cd magpie-sdk
go vet ./...
go test -race -cover -timeout 300s ./...
go test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 8s
go test -run '^$' -bench . -benchtime 200x
cd consumer && go test ./... && cd ..
go test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 8s   # from a stranger module:
#   go mod init extc && go get github.com/alex179/quadwire@v0.1.1 && go test
gh run list --repo alex179/quadwire
curl -s https://proxy.golang.org/github.com/alex179/quadwire/@v/v0.1.1.info
```

### Review verdict template

```
surface (api.go)        : enough / leaks / short
seam (ir.go, wire.go)   : one vocabulary / leaks
whitelist (4 wire files): matches residue table / drifts
concurrency (lanes, transport, pumps): locked / racy
request path (forward) : fork correct / tee correct
facts (factwriter)     : three rhythms / crash window honest
gates (Part A table)   : run / green
publication            : repo / tags / proxy / CI / display
```