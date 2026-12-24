# quadwire

An open-source reference SDK for a multi-protocol model gateway: four wire
protocols (OpenAI Chat Completions, Anthropic Messages, OpenAI Responses,
Google Gemini) over one middle representation, plus the concurrency runtime
that carries a request through guards, slots, rate windows, stalls, sockets
and a fact writer.

A reverse-engineered reference implementation. The protocol layer and the
concurrency architecture were recovered from the live `yetone/magpie`
gateway — goroutine dumps of `127.0.0.1:3425`, the shipped binary's
pclntab funcname table, and the source tree at `e2468fb` / shipped
`e749ec2f` — and every primitive names the magpie file it came from in its
comments. Stdlib only.

```
client ─▶ guards ─▶ route ─▶ serve ─▶ plan ─▶ attempt ─▶ transport ─▶ upstream
                                     │                      ├ rpm window (60s+1s)
                                     │                      ├ stall guard (90s)
                                     │                      ├ socket shun
                                     │                      └ v4 retry
                                     ├ passthrough: bytes copy + sniff
                                     └ translate: parse ─▶ IR ─▶ build,
                                               decode ─▶ deltas ─▶ encode
                                     └▶ fact writer (coalesced / batched / ring)
```

## Install

```
go get github.com/alex179/quadwire
```

Go 1.26 or newer.

## Quickstart

```go
g := quadwire.NewGateway(quadwire.Options{
    BaseURL:        "https://upstream.example.com",
    UpstreamProto:  quadwire.PAnthropic, // what the candidate speaks
    KeyConcurrency: 8,
    RPMWindows:     map[string]int{"upstream.example.com": 60},
    FactSink:       mySink, // nil = file sink under DataDir
})
http.Handle("/v1/", g) // Handler() composes the guard chain
```

A request for `/v1/chat/completions` whose candidate speaks Anthropic is
translated: the client wire is parsed into the IR, the IR is built onto the
candidate's wire, the upstream stream is decoded back into IR deltas and
encoded onto the client's wire. A same-protocol candidate passes through
byte for byte and the sniffer reads usage out of the copied bytes.

## Protocol API

| function | what |
|---|---|
| `Parse(proto, body)` | wire request → `*Request` (IR) |
| `Build(proto, req)` | IR → wire request |
| `DecodeStream(proto, data)` | wire SSE/NDJSON → `[]Delta` |
| `EncodeStream(proto, deltas)` | `[]Delta` → wire stream |
| `DecodeWhole(proto, body)` | wire reply → `*Resp` |
| `EncodeWhole(proto, resp)` | `*Resp` → wire reply |
| `Sniff(proto, bytes)` | usage out of bytes that never passed a parse |

`proto` is `PChat`, `PAnthropic`, `PGemini`, `PResponses`.

## Feature coverage

The 54-line protocol feature surface, per path:

| protocol | translate whitelist | passthrough-only residue |
|---|---|---|
| Chat | roles, tools/tool_choice/tool_calls, stream+include_usage, reasoning, response_format, stop, max_tokens, service_tier, prompt_cache_key, temperature, top_p | partial tool calls, gemini signature replay, MiniMax think tag, legacy functions, seed/n/logprobs/logit_bias/penalties, user/audio/prediction, image_url / image parts |
| Messages | system blocks, text/thinking/tool_use/tool_result/redacted_thinking, tools, tool_choice, thinking budget, output_config, speed, stop_sequences, scalars | defer_loading, media_type/source fields, domains, server-tool translation, citations/batch/container, asSent, byte-exact seal, TTL family |
| Gemini | systemInstruction, contents/parts (text/thought/thoughtSignature/functionCall/functionResponse), declarations, generationConfig family, includeThoughts | fileData, allowedFunctionNames, toolConfig, imageConfig/code-exec, safetySettings/cachedContent, live/bidi, inlineData / image parts |
| Responses | instructions, input items, named events, completed/failed terminal, tools function, tool_choice, parallel, truncation, metadata, text.format/verbosity | previous_response_id, WS dialect, reasoning seal, custom tool, hosted tools, compact, include |

Support = write-set; full fidelity = passthrough; coverage = per-edge
evidence. The residue is the layer only byte fidelity holds; magpie,
new-api and this SDK leave the same residue on the same path.

## Mesh

One canonical IR request through all 16 directed edges (4 sources × 4
targets) × 5 features (text, tool call, tool result, thinking text,
thinking signature) = 80 checks, all green. The signature survives only
edges whose both sides carry a signature field (Anthropic, Gemini): 4 of
16, by design.

## Runtime

Guards in observed order (two independent goroutine stacks agree):
routingUntold, readOnlyGuard, keySurfaceGuard, withCaller,
keptBodyRequests, keyLimited, remoteHeld, agentHeld, keySessions,
keySlots. Per gateway key: FIFO slot queue, slot held until the handler
returns (a stream's to its end). Per provider key: rolling 60s+1s RPM
window; room is waited for after the concurrency slot, right before the
send. Transport chain: rpm → stall guard (90s body stall, GetBody resend
once) → socket shun → v4 retry. WebSocket sessions: one reader goroutine
into an unbuffered channel — the channel is the backpressure. Fact writer:
three rhythms (coalesced affinity, ~180s batch, inner-ring log); the crash
window is measured, not assumed (kill -9 mid-stream loses the in-memory
tail).

## Limitations

Reference implementation, not magpie: the quirk layer is out (chattidy
member rewrites, sigstore, asSent rebuilds, per-model thinking gates),
Gemini live/bidi is a binary-only symbol upstream, the WS create dialect,
compact and hosted tools are passthrough-only. Production use adds the
per-edge evidence rule: an edge in use without samples is not a passing
edge.

## Tests and gates

`go test -race -cover ./...` (71.3%), the fuzz gate
`go test -fuzz FuzzParseRoundtrip` (an external consumer points garbage at
Parse first; refuse or survive, never panic), and the bench suite
(passthrough / translate / parse+build / sniff).

`consumer/` is an external module (replace => ..) that compiles and runs
the gateway through the public API only — the open-source gate: if an
exported field hides an unexported type, it fails there.

34 tests plus examples: per-protocol round-trips, the mesh (80 checks),
sniff, translate end-to-end, passthrough byte equality, concurrency
primitives (queue wake order, FIFO, RPM window, stall resend, WS graceful
close, fact rhythms), and the four Example functions. `go test ./...`.

## Run it

```
go run ./cmd/quadwire-gw -addr 127.0.0.1:3425 -upstream https://upstream.example.com -proto anthropic
```

Flags: -addr, -upstream, -proto, -facts (sink directory), -key-concurrency,
-max-sessions, -rpm. The rpm window keys on the X-Magpie-Who header; a
standalone server has no candidate layer, so -rpm installs it under the
empty who.

## Handover and review

[REVIEW.md](REVIEW.md): the handover (lineage, verified gates, publication
state, open items) and the review document (architecture map, API surface,
file map, coverage residue, ordered checklist, reproduction commands).

## License

MIT. See LICENSE.