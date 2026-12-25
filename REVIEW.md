# REVIEW.md: Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation, multi-upstream routing/failover, and
production governance across five wire protocols (OpenAI Chat Completions,
Anthropic Messages, OpenAI Responses, Google Gemini, and AWS Bedrock Converse /
EventStream), 14 explicit vendor dialects (`OpenAI`, `Anthropic`, `Gemini`,
`DeepSeek`, `Qwen`, `Doubao`, `MiniMax`, `GLM`, `Kimi`, `Hunyuan`, `StepFun`,
`Azure`, `Bedrock`, `Vertex`) plus `DialectAuto`, non-image multimodal media
(`KMedia`), built-in server tools, OpenAI <-> Gemini embeddings, Rerank
(`rerank.go`), CountTokens, streaming non-chat passthrough, lock-free `Reload`,
`PricingTable` cost accounting, Prometheus `/metrics` with TTFT/TPOT/E2E
histograms, `Guardrail` middleware, `RateLimitStore`, exact & semantic response
caching, `KeyStore` virtual key budgets, async media job IR, and an isolated
WebSocket + WebRTC Realtime submodule (`github.com/alex179/quadwire/realtime`).
Root `go.mod` remains strictly stdlib-only.

## Verified Gates (v0.7.0)

| Gate | Command | Result |
|---|---|---|
| Root tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS (`58.749s`), 75.0% statement coverage |
| Mesh + perf + context + v0.3-v0.7 suites | `go-build-limited test -v -run 'TestMesh\|TestPerf\|TestContextScaleMatrix\|TestDialect\|TestMedia\|TestBuiltin\|TestEmbeddings\|TestNonChat\|TestRouter\|TestAzure\|TestTPM\|TestV04\|TestBedrock\|TestVertex\|TestRerank\|TestP0\|TestP1\|TestP2' -timeout 300s .` | PASS (`1.462s`): Request mesh 176/176, Stream/Whole/Parallel-tool meshes 16/16, all v0.3-v0.7 feature & perf suites PASS |
| Realtime submodule (`realtime/`) | `cd realtime && go-build-limited test -race -cover -count=1 -timeout 300s ./...` | PASS (`1.022s`), 71.4% statement coverage |
| Consumer smoke | `cd consumer && go-build-limited test -count=1 ./...` | PASS (`0.005s`) |
| Standalone CLI build | `go-build-limited build -o /tmp/quadwire-gw ./cmd/quadwire-gw` | PASS (0 external root deps) |
| Live E2E (`quadwire-demo` -> DeepSeek) | `quadwire-demo -mode test -upstream https://api.deepseek.com/v1 -upstream-proto responses\|chat -model deepseek-flash` | `responses`: 8/8 PASS + 9/9 FactSink; `chat`: 8/8 PASS + 9/9 FactSink |

## Measured Performance (v0.7.0, linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **12,977.6 req/s** (`25 ms` total), `p50 = 1.71 ms`, `p95 = 4.26 ms`, `p99 = 5.06 ms`, `max = 6.16 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Context-Window Scale Matrix (32K -> 2M tokens, `TestContextScaleMatrix`)**:
  - `1M` (`4.20 MiB`) passthrough: `2.842 ms` (`1,479.2 MB/s`, `4.34 MiB`, **`1.03x`**).
  - `1M` cross-protocol `Parse + Build`: `chat->anthropic` `24.79 ms` (`3.32x`), `anthropic->gemini` `29.58 ms` (`3.24x`), `gemini->responses` `22.59 ms` (`2.97x`), `responses->chat` `30.40 ms` (`3.67x`).
  - `2M` (`8.40 MiB`) passthrough: `5.017 ms` (`1,675.2 MB/s`, `8.53 MiB`, **`1.02x`**).
  - `2M` cross-protocol `Parse + Build`: `chat->anthropic` `60.82 ms` (`27.70 MiB`, **`3.30x`**), `anthropic->gemini` `69.50 ms` (`27.65 MiB`, **`3.28x`**), `gemini->responses` `49.99 ms` (`25.40 MiB`, **`3.00x`**), `responses->chat` `64.10 ms` (`32.29 MiB`, **`3.81x`**).
  - `64K` token long output stream: `chat->anthropic` `49 ms` (`1.29M tok/s`, `4.92 MiB`, `0 KB` retained); `chat->responses` `60 ms` (`1.07M tok/s`, `8.23 MiB`); `sniffer` `11 ms` (`6.04M tok/s`).
  - Concurrent `200K` load (`4x2`): passthrough `1,286.3 req/s` (`p50=4ms`, `7.2 MiB`), translate `136.1 req/s` (`p50=27ms`, `27.7 MiB`).
  - Concurrent `1M` load (`2x2`): passthrough `324.4 req/s` (`p50=7ms`, `17.2 MiB`), translate `28.4 req/s` (`p50=73ms`, `73.0 MiB`).
