# Changelog

## v0.2.0 — 2026-12-24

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
