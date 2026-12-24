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
| leak scan | grep for sk-/ghp_/glpat-/AKIA/xox/PRIVATE KEY, .env/pem/key files, hardcoded Bearer | clean |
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

### Evidence artifacts

| artifact | what |
|---|---|
| `new-api-analysis/magpie-gateway-rea.html` | report I: the gateway reverse (REA + live dumps) |
| `new-api-analysis/magpie-four-protocols-rea.html` | report II: the four protocol wires |
| `new-api-analysis/magpie-request-journey-rea.html` | report III: one request end to end |
| `new-api-analysis/magpie-concurrency/` | the original dir, pre-SDK (same code, module magpiegw) |
| `new-api-analysis/*.drawio` / `.png` | capability and mapping diagrams |
| live evidence | goroutine dumps, route probes, 1s mtime watch, kill -9 mid-stream — commands in Part B |

### Decisions and why

- **quadwire**, not the reference's name: four wires. The reference keeps
  magpie wherever it is a reference (NOTICE, citations, reports); the
  product name goes everywhere else.
- **v0.1.1 instead of a moved v0.1.0 tag**: a module proxy caches a
  version's zip immutably; a moved tag cannot fix a shipped LICENSE line.
- **Squash to one root commit**: log hygiene — the story lives in
  CHANGELOG, and magpie appears in the log only as a citation.
- **`Options.RT http.RoundTripper`**: an exported field must not hide an
  unexported type; the consumer smoke module is the gate that proves it.
- **consumer/ nested + repo git init**: the build sandbox mounts the git
  toplevel; replace => .. needs both modules under one root.
- **go 1.26**: consumer reach; the code tops out at 1.24 (t.Context).
- **b.Loop() over b.N**: the 1.24 benchmark rule.

### What the thread established

The document is shaped by one invariant, arrived at after the coverage
question was asked of every subject it could be asked of:

> **Support = write-set; full fidelity = passthrough; coverage = per-edge
> evidence.**

Subjects and their one-line answers:

| subject | answer |
|---|---|
| magpie | three paths: passthrough all / builder whitelist / sniffer usage-only |
| new-api | DTO mirror widest, leaks at converter and vendor edges |
| the reference SDK, round one | zero protocol stages; concurrency + passthrough only |
| the reference SDK, after build | four protocols × six stages; whitelist ≈ magpie minus quirk layer |
| the feature surface | 54 lines; ✓ set translates, PT set is byte-fidelity |
| new-api's DTO | ~52 lines in the DTO, two leaks at the edges |
| the mesh | 16 edges × 5 features all live; signature 4/16 by design |
| the residue | 17 lines, isomorphic across magpie / new-api / quadwire |
| the thread itself | ten passes: surface, gates, consumer, fuzz+bench, repo, NOTICE, naming, publish, stranger, LICENSE+CI |

Ten passes, in order: SDK surface (API/docs/license/examples) → gates
(vet/race/cover/CI/CHANGELOG/godoc) → consumer (smoke module, RT type, go
directive) → fuzz + bench → repo form (commit/tag/NOTICE) → publish (repo,
pkg.go.dev, single-commit log) → stranger go get → LICENSE holder + v0.1.1
(proxy immutability) → remote CI + releases + @latest cache fact → this
document.

The raw reverse-engineering evidence lives in the three HTML reports listed
under Evidence artifacts; this document is the distillation.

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
| Chat | partial tool calls, gemini signature replay, MiniMax think tag, legacy functions, seed/n/logprobs/logit_bias/penalties, user/audio/prediction, **image_url / image parts** (parse and build both drop them; found by running the checklist against the tree) |
| Messages | defer_loading, media_type/source fields, domains, server-tool translation, citations/batch/container, asSent, byte-exact seal, TTL family |
| Gemini | fileData, allowedFunctionNames, toolConfig, imageConfig/code-exec, safetySettings/cachedContent, live/bidi, **inlineData / image parts** (parse keeps the mime, drops the data; build drops KImage — second checklist-run drift, same species as chat image_url) |
| Responses | previous_response_id, WS dialect, reasoning seal, custom tool, hosted tools, compact, include |

The signature survives only edges whose both sides carry a signature field
(Anthropic, Gemini): 4 of 16 mesh edges, by design.

### Operations and failure modes

| situation | behaviour | knob |
|---|---|---|
| key slots full | FIFO queue of no bound; slot held until the handler returns (a stream's to its end); an agent gone leaves the queue unsent | `Options.KeyConcurrency` |
| session cap | 429 naming the limit, before any provider is asked; a realtime socket is one conversation | `Options.MaxSessions` |
| rpm window | room waited for after the concurrency slot, right before the send; past 2 min → 429 + Retry-After | `Options.RPMWindows` |
| body stall | 90s without progress → cancel, close the conn, GetBody resend once; else errUploadStalled (the vendor never had the whole request) | `Options.Stall` |
| socket failure | host shunned for 4×tick; whole requests over HTTP meanwhile | `Options.ShunTick` |
| fact rows | queue 512 → flush at cap or on the 180s tick; affinity coalesced ≤90s; log ring 1MB / 10min | `FactSink` / `DataDir` |
| crash mid-stream | the in-memory tail dies with the process; disk records nothing for that request (measured, kill -9) | FactSink durability |
| unknown path/model | ProtoOfPath "" → passthrough candidate; serve's tries hand a pre-first-byte refusal to the next candidate | — |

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

The checklist has been run twice against the tree. The first run caught
the chat image_url drift (step 5); the second caught the gemini inlineData
drift (steps 3 and 5) and re-verified steps 6, 9 and 10 clean.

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

### Bug ledger — what the gates caught

| bug | gate that caught it | fix |
|---|---|---|
| `lanes.take` read the `freed` field unlocked while a releaser closed and remade it | `go test -race -count 3` | snapshot under the lock |
| `sessionCap` zero-cap refused: the middleware refactor dropped magpie's skip-if-no-cap rule | ExampleGateway: 429, empty body | cap 0 = unlimited |
| `mustString` returned unquoted inner bytes into RawMessage → invalid JSON on the wire | mesh: chat→gemini parse died | `rawText` |
| buildGemini `tr := p.Thought` (IR flag false) → `thought:false` → thinking+sig lost on six edges | mesh | `tr := true` |
| KToolResult on user-role messages ignored by the anthropic and responses builders | mesh: gemini→X lost result | tool_result block / function_call_output item |
| the empty-shell rule swallowed reasoning-only assistant messages | mesh: responses→chat | land when thinking != "" |
| LICENSE holder still magpiegw: the rename globs missed the extension-less file | ninth-pass rescan of the published artifact | v0.1.1 |
| test-side: NewRequest auto-sets GetBody for strings.Reader; a drained buffer lied about `len(seen)` | protocol tests | test fixes |

### Glossary

- **IR** — the middle representation: Part / Message / Request / Delta /
  Resp / Usage. Any protocol parses into it, any renders out of it.
- **write-set** — what a protocol's Build writes. The translate whitelist.
- **passthrough** — same protocol both sides: bytes copied, usage sniffed.
- **residue** — features only byte fidelity holds; the passthrough-only
  column per protocol.
- **mesh** — the 16 directed protocol edges × features fidelity test.
- **edge** — one (client, model, route, mode) pair with samples; the
  per-edge evidence rule's unit.
- **sniffer** — usage out of bytes that never passed a parse.
- **fact writer rhythms** — coalesced affinity (<90s), batched calls
  (~180s), inner-ring log (>10min), as observed live.
- **stick** — which account answered a conversation; the prompt-cache
  affinity key.
- **tee** — the passthrough copy's second writer: bytes to the client and
  to the sniffer at once.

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