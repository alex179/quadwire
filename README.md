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
| `Sniff(proto, bytes)` | Zero-buffer line-level `*Usage` extraction |
| `BuildWithDialect(proto, dialect, req)` | IR -> vendor-tailored wire request |
| `ParseEmbed(proto, body)` / `BuildEmbed(proto, req)` | Bidirectional OpenAI <-> Gemini embeddings IR |

`proto` is one of `PChat`, `PAnthropic`, `PGemini`, `PResponses`, `PBedrock`. `Options.UpstreamDialect` defaults to `DialectAuto` (inferred from `BaseURL` and model name, or explicit across `DialectOpenAI`, `DialectAnthropic`, `DialectGemini`, `DialectDeepSeek`, `DialectQwen`, `DialectDoubao`, `DialectMiniMax`, `DialectGLM`, `DialectKimi`, `DialectHunyuan`, `DialectStepFun`, `DialectAzure`, `DialectBedrock`, `DialectVertex`).

| `ParseRerank` / `BuildRerank` | Standard `/v1/rerank` <-> DashScope <-> Bedrock Rerank IR |
| `ParseMediaJob` / `BuildMediaJob` | Async image/video tasks (OpenAI, Ark, Wanx, Gemini Veo) |

## Multi-Upstream Routing, Cloud Native, Control Plane & Caching

- `Options.Candidates` (`[]Candidate`): model glob allowlists (`*`, `prefix*`, `*suffix`), per-candidate `ModelMap` alias rewriting (`rewriteJSONModel` on passthrough without full decode), priority tiers, weighted round-robin scheduling, shun-aware candidate ordering, and automatic failover across `429`/`5xx`/transport errors (including chat, embeddings, rerank, and idempotent passthrough).
- **Cloud Native Providers**:
  - `DialectAzure`: `.openai.azure.com` / `.cognitiveservices.azure.com` deployment URLs and `api-key` auth.
  - `PBedrock` / `DialectBedrock` (`BedrockAuth`): pure-stdlib AWS SigV4 signing (`crypto/hmac` + `crypto/sha256`), AWS Converse request/response translation, and binary `application/vnd.amazon.eventstream` framing/decoding.
  - `DialectVertex` (`VertexAuth`): pure-stdlib Google Cloud Service Account RS256 JWT OAuth2 token exchange with thread-safe caching, regional publisher URLs, and Vertex Anthropic `rawPredict` payloads.
- **Control Plane & Governance (`v0.6.0` - `v0.7.0`)**:
  - `Gateway.Reload(Options)`: lock-free `atomic.Pointer` hot config reload without dropping idle transports or cumulative metrics.
  - `Options.Pricing` (`PricingTable`, `CalculateCost`): USD cost computation with cache discounts and long-context threshold multipliers recorded on `Record.CostUSD` and `Gateway.Stats().TotalCostMicros`.
  - `Gateway.PrometheusHandler()` & `Options.TraceHook`: zero-dependency Prometheus `/metrics` exposition with lock-free **TTFT**, **TPOT**, and **E2E** latency histograms plus span lifecycle hooks.
  - `Options.Guardrails` (`NewPIIRedactGuardrail`, `NewPromptInjectionGuardrail`, `NewModelAllowlistGuardrail`): pre-dispatch PII redaction and request/response policy validation.
  - `Options.RateLimitStore` (`RateLimitStore`, `MemoryRateLimitStore`), `Options.Cache` / `Options.SemanticCache` (`MemoryCache`), and `Options.KeyStore` (`VirtualKey`, `MemoryKeyStore` with 401/403/402 enforcement and spend accrual).

## Cross-Protocol Feature Coverage

- **Messages & Multimodal**: system/developer prompts, user/assistant/tool turns,
  inline base64 and remote URL images (`ImagePart`), non-image media (`KMedia`
  / `MediaPart` for PDF documents, audio, video, and files with explicit
  Anthropic rejection on unsupported audio/video), parallel tool calls, and
  tool results (`IsError` and `CacheControl` on Anthropic).
- **Multi-Vendor Dialects & Versioned Endpoints**: auto or explicit `UpstreamDialect`
  tailoring for DeepSeek (`thinking`, `prompt_cache_hit_tokens`), Qwen/DashScope
  (`enable_thinking`, `thinking_budget`, `enable_search`), Doubao/Volcengine Ark
  (`/api/v3`, `thinking`), MiniMax (`(0.01..1.0]` temperature clamp,
  `reasoning_split`, `reasoning_details`), GLM (`/api/paas/v4`, `thinking`),
  Kimi (`$web_search`), Hunyuan, and StepFun.
- **Built-In Server Tools & Grounding**: native pass-through (`Tool.Raw`) and
  cross-vendor mapping for `web_search`, `code_interpreter`, `file_search`, and
  `url_context`, plus `Resp.ServerBlocks` and `Delta.{ServerType,ServerRaw}` for
  server tool calls, search results, and Gemini `groundingMetadata`.
- **Embeddings, Rerank, CountTokens & Async Media**: `/v1/embeddings` <->
  Gemini `:embedContent`/`:batchEmbedContents` translation, `/v1/rerank` <->
  DashScope <-> Bedrock Rerank translation, `/v1/messages/count_tokens` <->
  Gemini `:countTokens`, async image/video job IR (`media_jobs.go`), plus zero-buffer
  streaming passthrough for multipart uploads (`files`, `audio/transcriptions`,
  `images`), `GET`/`DELETE`, and binary payloads.
- **Realtime WebSocket & WebRTC Submodule (`realtime/`)**: standalone module
  `github.com/alex179/quadwire/realtime` (isolating `github.com/coder/websocket`
  outside the zero-dep root module) providing `realtime.Proxy` (WebSocket) and
  `realtime.WebRTCProxy` (`/v1/realtime/sessions` and `/v1/realtime/calls` SDP),
  `MaxSessions` caps, usage + cost calculation, Azure Realtime, PCM16 24kHz <->
  16kHz resampling (`realtime/pcm.go`), and full OpenAI Realtime <-> Gemini Live
  frame translation (instructions/voice/modalities/tools, interrupts, `clear`/
  `truncate`, image frames, and tool calls/responses).
- **Extended Protocol & Embedding Fields**: Chat `logprobs`/`top_logprobs`/`n`/
  `modalities`/`audio`/`metadata`/`prediction`/`web_search_options`/`logit_bias`/
  `n > 1` choices; Responses `background`/`conversation`/`include`/`max_tool_calls`/
  `prompt`/`encrypted_content` and `shell`/`apply_patch`/`mcp`/`image_generation`/
  `refusal` stream events; Anthropic `mcp_servers`/`container`/`context_management`/
  `output_config.effort`, `citations`, and automatic `anthropic-beta` injection;
  Gemini `googleMaps`, `computerUse`, `mediaResolution`, `speechConfig`,
  `retrievalConfig`, `videoMetadata.fps`, `executableCode`/`codeExecutionResult`;
  plus Gemini `taskType`/`title` and OpenAI `InputTokens` on embeddings.
- **Sampling & Provider Controls**: `seed`, `presence_penalty`,
  `frequency_penalty`, `user` (Chat/Responses/Gemini), `safetySettings` /
  `cachedContent` (Gemini), `previous_response_id` / `store` (Responses).
- **Structured Outputs**: cross-translation between Chat `response_format`,
  Anthropic `output_config.format`, Responses `text.format`, and Gemini
  `responseMimeType` + `responseSchema`.
- **Tool Choice & Stop Sequences**: `auto`, `none`, `required`/`any`, and
  named-function choice across all four protocols (including Gemini
  `toolConfig.functionCallingConfig`); string stop normalized to array for
  Anthropic/Gemini.
- **Reasoning & Streaming Signatures**: effort <-> thinking budget/level
  mapping, streaming `signature_delta` / `thoughtSignature` preservation on
  same-vendor edges with automatic cross-vendor stripping, `reasoning_tokens`
  tracking, and Responses `response.completed.output` item aggregation.
- **Protocol-Native Errors**: gateway 400/413/429/502 errors rendered in the
  caller's native protocol JSON envelope.
- **Full 16-Edge Mesh**:
  - Request mesh: 176/176 checks across all 16 directed edges (`4 x 4`).
  - Stream mesh: 16/16 edges via `TranslateStream`.
  - Parallel tool & signature stream mesh: 16/16 edges pass.
  - Whole-reply mesh: 16/16 edges via `EncodeWhole` / `DecodeWhole`.

## Runtime & Performance

Full microbenchmarks, optimization audits, 2M context scaling tables, and
`-race` stress-gate results are documented in [BENCHMARK.md](BENCHMARK.md) and
[REVIEW.md](REVIEW.md).

- **Zero-copy SSE & direct JSON encoding**: `sseScanner` uses `ReadSlice('\n')`
  on pooled 32 KiB readers; `chatStreamEncoder`, `anthropicStreamEncoder`,
  `geminiStreamEncoder`, and `responsesStreamEncoder` write delta JSON frames
  via stack-buffered `appendJSONString` (`0 allocs/op`) without reflection
  (`~3.0 allocs/token` in 1000-token `TranslateStream`, `123–167 MB/s`).
- **O(1) sniffing & fast top-level model peek**: `usageSniffer` inspects lines
  in place (20,000-chunk stream yields `0 KB` retained heap delta; 500-chunk
  sniff takes 4-8 allocations at `561-890 MB/s`); `peekModel` uses 4 KiB
  head/tail fast windows with full depth-tracked fallback (`208.4 ns` on 1M
  head, `4.10 µs` on 2M tail).
- **Single-pass parsing & direct pre-sized building**: all four `Parse` codecs
  decode polymorphic JSON fields (`content`, `input`, `functionResponse`) via
  custom `UnmarshalJSON` without intermediate `json.RawMessage` copies, and all
  four `Build` codecs serialize directly into one pre-sized `[]byte` buffer
  via `appendJSONString`. Across all 4 directed 2M-token (`~8.4 MiB`) edges,
  memory amplification stays at `2.94x-3.70x`; 2M passthrough stays at `1.02x`
  (`1.99 GB/s`).
- **Low-allocation streaming**: `chatStreamDecoder` reuses its cleared `Choices`
  backing array (`1.00 alloc/token` and `1.03 MB` total alloc across 64,000
  tokens in `chat->anthropic`, `1.44M tok/s`).
- **Interleaved parallel tool streaming**: `anthropicStreamEncoder` and
  `responsesStreamEncoder` track multiple concurrent `ToolIndex` streams
  without splitting arguments or corrupting `ToolIndex`.
- **Non-blocking `fileSink`**: `Record` enqueues raw value structs with zero
  JSON marshaling on the request hot path and flushes NDJSON asynchronously
  (10,000/10,000 lines persisted cleanly under 20-goroutine concurrent load).

## Run the standalone server

```
go run ./cmd/quadwire-gw -addr 127.0.0.1:8080 -upstream https://api.openai.com -proto chat -stats-path /debug/stats -metrics-path /metrics -guardrail-pii
```

## License

MIT. See [LICENSE](LICENSE).
