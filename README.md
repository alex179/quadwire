# quadwire

An open-source SDK for a multi-protocol model gateway: four wire protocols
(OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, Google Gemini)
over one intermediate representation (IR), plus a concurrency runtime with
guards, FIFO slot queues, session caps, rolling RPM windows, upload stall
protection, socket shunning, and an asynchronous fact writer. Stdlib only.

```
client -> guards -> route -> serve -> attempt -> transport -> upstream
                                        |          |- rpm window (60s+1s)
                                        |          |- stall guard (90s)
                                        |          |- socket shun
                                        |          `- round-tripper
                                        |- passthrough: streamed copy + line sniff
                                        `- translate: parse -> IR -> build,
                                                     incremental decode -> encode
                                        `-> fact writer (affinity / NDJSON / ring)
```

## Install

```
go get github.com/alex179/quadwire
```

Go 1.26 or newer.

## Quickstart

```go
g := quadwire.NewGateway(quadwire.Options{
    BaseURL:        "https://api.anthropic.com",
    UpstreamProto:  quadwire.PAnthropic,
    UpstreamAPIKey: os.Getenv("ANTHROPIC_API_KEY"),
    KeyConcurrency: 8,
    RPMWindows:     map[string]int{"api.anthropic.com": 60},
    FactSink:       mySink, // nil = file sink under DataDir
})
defer g.Close()
http.Handle("/v1/", g)
```

A request for `/v1/chat/completions` targeting an Anthropic upstream is
translated end to end: the client wire is parsed into the IR, built onto the
upstream wire, and streamed back incrementally via `TranslateStream` as the
upstream generates tokens. A same-protocol request passes through byte for
byte while `usageSniffer` inspects usage lines without buffering the stream.

## Protocol API

| Function | Description |
|---|---|
| `Parse(proto, body)` | Wire request -> `*Request` (IR) |
| `Build(proto, req)` | IR -> wire request |
| `DecodeStream(proto, data)` | Wire SSE -> `[]Delta` |
| `EncodeStream(proto, deltas)` | `[]Delta` -> wire SSE |
| `TranslateStream(src, dst, r, w)` | Incremental streaming cross-protocol translation |
| `DecodeWhole(proto, body)` | Non-stream wire reply -> `*Resp` |
| `EncodeWhole(proto, resp)` | `*Resp` -> non-stream wire reply |
| `Sniff(proto, bytes)` | Extract `*Usage` from raw stream bytes |

`proto` is one of `PChat`, `PAnthropic`, `PGemini`, `PResponses`.

## Mesh

All 16 directed edges (`4 sources x 4 targets`) are verified across system
prompts, user text, tool calls, tool results, thinking text, and same-vendor
thinking signatures (cross-vendor thinking signatures are stripped to satisfy
upstream validation).

## Runtime

- **Handler**: pre-built in `NewGateway` with `http.MaxBytesReader` protection
  (default 32 MiB via `Options.MaxBodyBytes`).
- **Key slots & sessions**: FIFO slot queue with `defaultCap` fallback and
  cancellation handoff; `MaxSessions` enforced uniformly across regular and
  socket requests.
- **RPM windows**: O(1) fixed-capacity ring buffer (`60s + 1s` slack) keyed on
  `X-Quadwire-Who` with `Options.ProviderName` / host fallback.
- **Stall guard**: monitors request body upload progress (`Options.Stall`,
  default 90s), stops once `io.EOF` is reached so slow reasoning TTFT is not
  killed, and retries once with a fresh context when `GetBody` is available.
- **Fact writer**: coalesced `affinity.json`, NDJSON `calls.ndjson`, and
  `log-v1.bin` flushed asynchronously and drained cleanly on `(*Gateway).Close()`.

## Run the standalone server

```
go run ./cmd/quadwire-gw -addr 127.0.0.1:8080 -upstream https://api.openai.com -proto chat
```

Flags: `-addr`, `-upstream`, `-proto`, `-facts`, `-key-concurrency`,
`-max-sessions`, `-rpm`.

## License

MIT. See [LICENSE](LICENSE).
