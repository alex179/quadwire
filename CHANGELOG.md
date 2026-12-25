# Changelog

## Unreleased (Zero-Alloc Pull Parsing, Streaming & 90%+ Coverage on v0.7.0)

- **Zero-Alloc Delta Streaming (`ir.go`, `wire.go`, `*wire.go`, `bedrock.go`)**:
  added unexported `Delta.rawJSON` slice + `rawModeDecoder` fast path inside
  `TranslateStream` and `Encode`, cutting `64K` token stream allocations by
  `-99.97%` (`64,019 -> 19 allocs/op`, `344 KB -> 3.4 KB`), `anthropic->chat`
  `1K` stream allocations by `-98.6%` (`1,015 -> 14 allocs/op`), and `chat->anthropic`
  latency by `1.69x`. Added single-pass `crc32.Update` and zero-map delta
  encoding in `bedrockStreamEncoder`.
- **Single-Pass Sticky-Error `jsonCur` Pull Parser (`jsonscan.go`, `*wire.go`, `rerank.go`)**:
  replaced `json.Unmarshal` and closure-based field/array callbacks in `parseChat`,
  `parseAnthropic`, `parseResponses`, `parseGemini`, `DecodeWhole`, `EncodeWhole`,
  and `rerank.go` with single-pass sticky-error `jsonCur` + `jb` byte building.
  Delivered `1.93x-2.19x` faster `1M` cross-protocol `Parse + Build` (`14.58-17.37 ms`)
  and `3.29x` faster `Rerank_DashScopeToBedrock` (`-89.1%` allocations).
- **Control-Plane, Guardrails, Metrics, SigV4 & Realtime Fast Paths**:
  added `isDeterministicCacheableRaw` (bypassing `Parse` on exact cache hits),
  `sync.Pool` request body buffers in `api.go`, direct `[]byte` Prometheus
  exposition in `metrics.go` (`2.12x` faster), fixed-order stack SigV4 canonical
  headers in `bedrock.go`, first-byte `[256]bool` dispatch in `promptInjectionGuardrail`
  (`3.05x-3.64x` faster on `32K`), and zero-reflection hot-frame paths in `realtime/translate.go`.
  `TestStrictBenchmarkGates` (`-race`) throughput rose to `2,367.2 req/s`.
- **90%+ Statement Test Coverage (`coverage_boost_test.go`, `realtime/coverage_test.go`)**:
  raised statement coverage from `78.7%` to `90.0%` in root and from `72.2%`
  to `92.4%` in `realtime/` with zero `0.0%` functions remaining.

## Previously Unreleased (Initial Zero-Reflection Streaming on v0.7.0)

- **Zero-Reflection JSON Stream Scanning & Stack-Value Builder (`jsonscan.go`)**:
  added zero-reflection JSON field/array scanners (`jsonForEachField`,
  `jsonForEachElem`, `jsonGetRaw`, `jsonGetStr`, `jsonScanString`), `jb` stack
  JSON builder, and shared `parseMediaRef` / `appendOpenAIMediaPart` helpers.
  Rewrote all five stream decoders (`chatStreamDecoder`, `anthropicStreamDecoder`,
  `responsesStreamDecoder`, `geminiStreamDecoder`, `bedrockStreamDecoder`) and
  `usageSniffer` to avoid per-frame reflection unmarshaling (`BedrockEventStream`
  5.09x faster / -96.4% B/op; `anthropic->chat` 3.00x faster / -94.4% B/op;
  `64K tok chat->anthropic` 2.38x faster).
- **Wire Codec & Control-Plane Compaction**: removed dead request builder
  structs and duplicate helpers, table-drove `dialect.go`, unified
  `streamFrameReader`, `roundTripUpstream`, and `finalizeAttemptUsage`, and
  trimmed non-test production Go code from `16,158` to `14,344` lines (`-11.2%`
  net; `-14.3%` on original files excluding `jsonscan.go`) while keeping root
  `go.mod` strictly zero-dependency.
- **Rate Limiter Memory & Contention (`lanes.go`, `store.go`)**: switched
  `rpmWindow` from eager `make([]time.Time, limit)` allocation to lazy circular
  growth (`cap <= 256`, doubling on demand up to `limit`), added 1ms coalescing
  in `tpmWindow.add`, and converted `MemoryRateLimitStore` to `sync.RWMutex`
  read-fast-path lookups.
- **Router & Guardrail Zero-Alloc Paths (`router.go`, `middleware.go`, `keys.go`, `cache.go`)**:
  cached `Candidate` parsed hosts and lowercased model globs, replaced per-tier
  `seen` map allocations in `candidateRouter.selectFor` with stack `[32]bool`,
  eliminated `strings.Split` and full-string `strings.ToLower` allocations in
  PII redaction and ASCII prompt-injection checks, made `MemoryKeyStore` spend
  accrual atomic under `RLock`, and stack-allocated `exactCacheKey` buffers.
- **Bedrock EventStream & Realtime PCM (`bedrock.go`, `wire.go`, `realtime/pcm.go`)**:
  added `readEventStreamFrameInto` with reusable scratch buffers and zero-map
  `:event-type` extraction, and switched `ResamplePCM16` to Q16 fixed-point
  integer arithmetic.
- **Strict Benchmark & Stress Gate Suites (`strict_bench_test.go`, `realtime/bench_test.go`)**:
  added microbenchmarks and `TestStrictBenchmarkGates` covering multi-upstream
  routing, Bedrock SigV4/EventStream, pricing, guardrails, virtual keys, rate
  limits, cache churn, Prometheus scrapes, full-stack control-plane overhead, and
  real-time PCM/WebSocket translation.

## v0.7.0: 2026-12-25

- **Distributed Rate-Limit Store Interface (`store.go`)**: added `RateLimitStore`
  interface (`AllowRPM`, `AllowTPM`, `AddTPM`, `AcquireSession`) and
  `MemoryRateLimitStore`, wired via `Options.RateLimitStore`.
- **Exact & Semantic Response Cache (`cache.go`)**: added `ResponseCache` /
  `MemoryCache` (SHA-256 keyed LRU with TTL expiry) and `SemanticCache` hooks
  for deterministic non-stream requests (`X-Quadwire-Cache: HIT|MISS`).
- **Virtual Keys, Multi-Tenant Quotas & USD Budgets (`keys.go`)**: added
  `VirtualKey`, `KeyStore`, and `MemoryKeyStore` supporting 401/403/402
  enforcement, per-key RPM/TPM throttling, and automatic USD spend accrual.
- **WebRTC Realtime Signaling (`realtime/webrtc.go`)**: added `WebRTCProxy`
  handling `/v1/realtime/sessions` and `/v1/realtime/calls` SDP exchanges.
- **Async Media Jobs IR (`media_jobs.go`)**: added `ParseMediaJob`,
  `BuildMediaJob`, and `DecodeMediaJobStatus` across OpenAI, Volcengine Ark
  (Seedance/Seedream), DashScope Wanx, and Gemini Veo. Bumped `Version` to
  `"0.7.0"`.

## v0.6.0: 2026-12-25

- **Lock-Free Hot Config Reload (`api.go`, `forward.go`)**: moved mutable runtime
  config into `atomic.Pointer[gatewayConfig]` and added `(g *Gateway) Reload(o)`.
- **Pricing Engine (`pricing.go`, `stats.go`)**: added `ModelPrice`,
  `PricingTable`, `DefaultPricingTable()`, and `CalculateCost()` with cache and
  long-context multipliers feeding `Record.CostUSD` and `GatewayStats.TotalCostMicros`.
- **Prometheus & Tracing (`metrics.go`)**: added `Gateway.PrometheusHandler()`,
  lock-free **TTFT**, **TPOT**, and **E2E** histograms, and `TraceHook` lifecycle
  spans.
- **Guardrail Middleware (`middleware.go`, `forward.go`)**: added `Guardrail`
  interface plus `NewPIIRedactGuardrail`, `NewPromptInjectionGuardrail`, and
  `NewModelAllowlistGuardrail`; removed unused guard stubs.
- **Realtime & CLI Polish (`realtime/`, `cmd/quadwire-gw`)**: added pricing cost
  recording, `input_audio_buffer.clear`, `conversation.item.truncate`,
  `turn_detection`, image frames, and `-metrics-path` / `-guardrail-pii` /
  `-allow-models` CLI flags.

## v0.5.0: 2026-12-25

- **AWS Bedrock (`bedrock.go`)**: added pure-stdlib SigV4 signer (`signAWSv4`),
  binary `application/vnd.amazon.eventstream` codec with CRC32 checks, and full
  Converse IR translation (`PBedrock`).
- **Google Vertex AI (`vertex.go`)**: added pure-stdlib Service Account RS256 JWT
  OAuth2 token exchange and caching (`DialectVertex`), regional publisher URLs,
  and Vertex Anthropic `rawPredict` body formatting.
- **Unified Rerank & CountTokens (`rerank.go`, `forward.go`)**: added
  `ParseRerank`/`BuildRerank`/`DecodeRerankResp`/`EncodeRerankResp` across
  standard, DashScope, and Bedrock Rerank, plus `/v1/messages/count_tokens` <->
  Gemini `:countTokens` translation and candidate failover on Embed, Rerank, and
  idempotent passthrough.
- **Extended Protocol Fields (`ir.go`, codecs)**: added Responses `background`/
  `conversation`/`include`/`max_tool_calls`/`prompt`/`encrypted_content` and
  `shell`/`apply_patch`/`mcp`/`image_generation`/`refusal` stream events;
  Anthropic `mcp_servers`/`container`/`context_management`/`output_config.effort`,
  extended 1h cache & feature auto-betas, and stream citations/MCP blocks;
  Gemini `googleMaps`, `computerUse`, `mediaResolution`, `speechConfig`,
  `retrievalConfig`, and `videoMetadata.fps`; plus Chat `prediction`,
  `web_search_options`, `logit_bias`, `store`, and multi-choice capture.

## v0.4.0: 2026-12-24

- **Multi-Upstream Router, Model Rewriting & Failover (`router.go`, `forward.go`, `api.go`)**:
  added `Options.Candidates` (`Candidate` struct with glob `Models`, `ModelMap`,
  `Priority` tiers, weighted round-robin scheduling, shun-aware selection, and
  automatic failover on `429`/`5xx`/transport errors) plus zero-unmarshal
  `rewriteJSONModel` for passthrough alias rewriting.
- **Azure OpenAI Dialect (`dialect.go`, `forward.go`, `embed.go`, `realtime/proxy.go`)**:
  added `DialectAzure` with `.openai.azure.com`/`.cognitiveservices.azure.com`
  detection, deployment URLs (`/openai/deployments/{model}/chat/completions`,
  `/embeddings`, `/openai/v1/responses`), `api-version` routing, and `api-key` auth.
- **TPM Rolling Window & Atomic Metrics (`lanes.go`, `stats.go`)**: added
  `Options.TPMWindows` (`tpmWindow` rolling 61s token cap with failover / HTTP 429
  `Retry-After`) and `Gateway.Stats()` (`GatewayStats` atomic snapshot). Bumped
  `Version` to `"0.4.0"`.
- **Protocol Field Completeness (`ir.go`, `chatwire.go`, `anthropicwire.go`, `geminiwire.go`, `wire.go`, `embed.go`)**:
  added Chat `logprobs`/`top_logprobs`/`n`/`modalities`/`audio`/`metadata`; Gemini
  `executableCode`/`codeExecutionResult` in stream & whole codecs; Anthropic whole
  `citations` capture and automatic `anthropic-beta` injection (`pdfs-2024-09-25`,
  `prompt-caching-2024-07-31`); and Gemini `taskType`/`title` plus OpenAI
  token ID arrays (`InputTokens`) on embeddings.
- **Realtime Tooling, Interrupts & PCM Resampling (`realtime/`)**: added linear
  PCM16 24kHz <-> 16kHz resampler (`realtime/pcm.go`), OpenAI Realtime <-> Gemini
  Live `tools`/`voice`/`modalities`, `input_audio_buffer.commit`, `response.cancel`
  <-> `interrupted`, bidirectional tool responses/calls, and Azure Realtime support.
- **CLI Flags (`cmd/quadwire-gw`)**: added `-dialect`, `-api-key`, `-max-body`,
  `-tpm`, and `-stats-path`.

## v0.3.0: 2026-12-24

- **Multi-Vendor Dialects (`dialect.go`)**: added `DialectAuto` plus 11 explicit
  dialects (`OpenAI`, `Anthropic`, `Gemini`, `DeepSeek`, `Qwen`, `Doubao`,
  `MiniMax`, `GLM`, `Kimi`, `Hunyuan`, `StepFun`), `InferDialect`,
  `ResolveDialect`, `BuildWithDialect`, and version-aware upstream path joining
  (`/v1`, `/api/v3`, `/compatible-mode/v1`, `/api/paas/v4`, `/v1beta`).
- **Vendor-Specific Reasoning & Tool Controls**: wired `thinking` objects
  (DeepSeek/Doubao/GLM), `enable_thinking` / `thinking_budget` / `enable_search`
  (Qwen), `$web_search` (Kimi), `(0.01..1.0]` temperature clamp and
  `reasoning_split` / `reasoning_details` (MiniMax), and cache hit extraction
  (`prompt_cache_hit_tokens` / `cached_tokens`).
- **Non-Image Multimodal (`KMedia`)**: added `MediaPart` (`document`, `audio`,
  `video`, `file` with PDF/audio/video/URL/FileID/FPS support) across OpenAI
  Chat, Anthropic Messages (explicit error on audio/video), OpenAI Responses,
  and Gemini.
- **Built-In Server Tools & Grounding**: added `Tool.{Type,Vendor,Raw}`,
  cross-vendor mapping for `web_search`, `code_interpreter`, `file_search`, and
  `url_context`, plus `Resp.ServerBlocks` and `Delta.{ServerType,ServerRaw}` for
  server tool execution and Gemini `groundingMetadata`.
- **Embeddings & Non-Chat HTTP Passthrough (`embed.go`, `api.go`, `forward.go`)**:
  added bidirectional OpenAI <-> Gemini embeddings translation and unbuffered
  streaming passthrough for multipart uploads and binary endpoints.
- **Standalone WebSocket Realtime Submodule (`realtime/`)**: added
  `github.com/alex179/quadwire/realtime` (using `github.com/coder/websocket`
  while keeping root `go.mod` strictly stdlib-only) with `MaxSessions` guards,
  same-protocol usage sniffing, and bidirectional OpenAI Realtime <-> Gemini
  Live translation.

## v0.2.3: 2026-12-24

- **Fix `stallGuard` premature stream cancellation**: stopped calling
  `defer cancel()` unconditionally on HTTP response header return inside
  `stallGuard.RoundTrip`; wrapped `res.Body` in `cancelOnCloseBody` so
  the attempt context stays active across real multi-second HTTP/TLS SSE
  streams and cancels cleanly on `res.Body.Close()`.
- **Skip empty Chat role-chunk deltas**: ignored empty `delta.content` and
  `delta.reasoning_content` strings in `chatStreamDecoder.Feed` so OpenAI/vLLM
  initial role frames (`{"delta":{"role":"assistant","content":""}}`) do not
  emit spurious empty text blocks ahead of thinking or tool calls.

## v0.2.2: 2026-12-24

### Large-Context & Streaming Allocation Compression

- **Eliminated `bytes.Buffer.ReadFrom` doubling trap in `api.go`**: pre-sized
  known-length request buffers with `ContentLength + bytes.MinRead`, cutting 2M
  passthrough memory amplification from `3.02x` down to **`1.02x`** (`1.99 GB/s`)
  and 1M passthrough from `3.04x` down to **`1.04x`** (`2.96 GB/s`).
- **Single-pass `UnmarshalJSON` across all four `Parse` codecs**: eliminated
  intermediate `json.RawMessage` copies and redundant decode passes in
  `parseChat`, `parseAnthropic`, `parseGemini` (including zero-map
  `unwrapSingleResultJSON` for `{"result":"..."}`), and `parseResponses`.
- **Direct pre-sized `[]byte` JSON builders across all four `Build` codecs**:
  replaced `json.Marshal` reflection and buffer doubling in `buildChat`,
  `buildAnthropic`, `buildGemini`, and `buildResponses` with `estimateBuildBytes`
  + direct `appendJSONString` assembly. Compressed 2M memory amplification across
  all four edges (`chat->anthropic`, `anthropic->gemini`, `gemini->responses`,
  `responses->chat`) from `4.03x-11.55x` down to **`2.94x-3.70x`**.
- **Low-allocation Chat SSE decoding**: reused cleared `Choices` backing array
  in `chatStreamDecoder`, dropping 64K-token `chat->anthropic` stream allocations
  from `11.28 MB / 192k allocs` down to **`1.03 MB / 64k allocs`**
  (`1.00 alloc/token`) and pushing high-concurrency load past **`10,611 req/s`**.

## v0.2.1: 2026-12-24

### Protocol & Streaming Improvements

- **Full multimodal & provider-feature mesh**: added `ImagePart` (inline
  base64 + remote URL), `ToolResult.IsError`, `CacheControl`, structured outputs
  (`json_schema` / `json_object`), cross-protocol `tool_choice` (including
  Gemini `ToolConfig`), sampling/session fields (`seed`, `presence_penalty`,
  `frequency_penalty`, `user`, `previous_response_id`, `store`,
  `safetySettings`, `cachedContent`), reasoning `signature_delta` /
  `thoughtSignature` preservation, Responses `response.completed.output`,
  and protocol-native error envelopes (`writeProtoError`).
- **Interleaved parallel tool streaming**: updated `anthropicStreamEncoder` to
  buffer secondary interleaved `ToolIndex` calls cleanly instead of premature
  close/reopen, and `responsesStreamEncoder` to track concurrent open tool items
  by `ToolIndex`.
- **Anthropic `tool_result` multimodal arrays**: parsed image sub-blocks nested
  inside `tool_result.content` arrays into IR `KImage` parts.

### Large-Context Performance (32K-2M Tokens) & Runtime Fixes

- **Single-pass JSON request building**: eliminated double/triple JSON
  serialization in `buildChat`, `buildAnthropic`, and `buildResponses` via typed
  output structs (`cwOutReq`/`aOutReq`/`rOutReq`), reducing 2M `chat->anthropic`
  allocation amplification from `~12.7x` down to `4.03x`.
- **O(1) tail `peekModel` & interned SSE `error` event**: added a 4 KiB
  head+tail fast path in `peekModel` (bringing 2M tail lookup from `9.04 ms` to
  `4.1-4.7 µs`) and avoided per-event string allocations in `sseScanner`.
- **Security & retry safety**: prevented leaking client `Authorization`,
  `x-api-key`, and `x-goog-api-key` headers when `UpstreamAPIKey` is set; stopped
  retrying upstream calls after HTTP 200 decode/encode errors (`nonRetryableError`);
  stopped passthrough drain immediately when `w.Write` fails on client disconnect.
- **Transport, queue & daemon hygiene**: pooled cloned `http.Transport` per
  gateway and closed idle connections in `Close()`; replaced `progressReader`
  mutex + ticker goroutine with lock-free atomics and `time.AfterFunc` +
  `r.WithContext`; shrank waiter queue backing arrays in `lanes`/`keySlotGate`;
  made `rpmRefused` reachable under sustained saturation with deterministic
  spread; moved `fileSink` affinity marshaling off-lock, reused `callsSpare`
  batch buffers, and made oversized log flushes asynchronous via `logFlushCh`;
  added `http.Server` graceful `SIGINT`/`SIGTERM` shutdown and `ReadHeaderTimeout`
  in `cmd/quadwire-gw`.

## v0.2.0: 2026-12-24

### Protocol Fixes

- **Gateway routing & error handling**: route upstream requests to each target
  protocol's native path (`/v1/chat/completions`, `/v1/messages`,
  `/v1/responses`, `/v1beta/models/<model>:generateContent|:streamGenerateContent`),
  propagate upstream 4xx responses without retrying, forward auth headers /
  `UpstreamAPIKey`, and set SSE `Content-Type` headers.
- **Chat Completions**: emit `Request.System` in `buildChat`, omit
  `max_completion_tokens` when `MaxTokens == 0`, preserve `tool_choice` and
  `developer` role in `parseChat`, fix missing `data: ` prefix on streamed
  `tool_calls`, and include `PromptTokensDetails` / `CompletionTokensDetails`.
- **Anthropic Messages**: map `tool` role messages to `user` and merge
  consecutive same-role messages, set `thinking.type = "enabled"`, use
  `redacted_thinking.data`, strip cross-vendor signatures, capture
  `message_start` input/cache usage and zero-arg `tool_use` blocks in
  `DecodeStream`, emit `content_block_stop` with monotonic block indices,
  coalesce `message_delta`, and fix unreachable `error` event branch.
- **Google Gemini**: populate `functionResponse.name` and wrap non-object tool
  results as JSON objects, move `includeThoughts` into
  `generationConfig.thinkingConfig`, detect stream mode from
  `:streamGenerateContent` paths, preserve `MAX_TOKENS` / `SAFETY` finish
  reasons, buffer chunked tool arguments in `EncodeStream`, and handle `Done`
  cleanly.
- **OpenAI Responses**: parse `input_text` / `output_text` parts, fix invalid
  JSON output in `EncodeWhole(PResponses)`, replace unsafe `rawText` injection
  with `marshalJSONString`, use `summary_text` objects on `reasoning` items,
  track `output_index` for parallel tool calls, and emit `sequence_number`,
  `response.created`, and `.done` events in `EncodeStream`.
- **SSE & normalization**: accept `data:` with or without a following space and
  normalize finish reasons across all four protocols.

### Performance & Concurrency Fixes

- **True incremental streaming**: added `TranslateStream` so translated SSE
  streams decode, encode, and flush delta-by-delta without `io.ReadAll`
  buffering.
- **Zero-buffer usage sniffing**: replaced full-stream `bytes.Buffer` tee +
  full `DecodeStream` with line-by-line `usageSniffer` that only unmarshals
  frames containing usage fields.
- **Resource & leak fixes**: closed `res.Body` on every path, pooled 32 KiB
  passthrough copy buffers, pre-built `Gateway` handler chain once in
  `NewGateway` with `MaxBytesReader` limits, and added `(*Gateway).Close()` to
  flush and stop the `fileSink` goroutine cleanly.
- **Concurrency correctness**: fixed `keySlotGate.wake` missing `defaultCap`
  fallback and cancellation slot leaks, removed global lock thundering herd in
  `lanes`, enforced `sessionCap` for socket requests, replaced `rpmWindow`
  slice shifting with a ring buffer and exact `giveBack`, stopped `stallGuard`
  timer at request body `io.EOF` and cloned a live context on resend, fixed
  `wsSession.turning` state inversion, and switched `fileSink` call logs to
  atomic NDJSON writes.

## v0.1.1 — 2026-12-24

- Updated LICENSE copyright holder.

## v0.1.0 — 2026-12-24

- Initial release of `quadwire`.
