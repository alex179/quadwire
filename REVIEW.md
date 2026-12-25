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
| Root tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS (`68.469s`), 78.7% statement coverage |
| Strict race stress gate (`TestStrictBenchmarkGates`) | `go-build-limited test -v -race -run 'TestStrictBenchmarkGates' -timeout 180s .` | PASS (`1.661s`): `1,798.9 req/s`, `p50=7.428ms`, `0` errors, `heapDelta=0.46MiB`, goroutines `5->2` |
| Realtime submodule (`realtime/`) | `cd realtime && go-build-limited test -race -cover -count=1 ./...` | PASS (`1.043s`), 72.2% statement coverage |
| Consumer smoke | `cd consumer && go-build-limited test -count=1 ./...` | PASS (`0.007s`) |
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

## Strict Benchmark & Hot-Path Optimization Audit (`strict_bench_test.go`, `realtime/bench_test.go`)

Running strict microbenchmarks and full-stack race stress gates under the 1 CPU / 1 GiB cgroup surfaced and verified concrete bottlenecks across the `v0.4.0`-`v0.7.0` hot paths, which were eliminated with zero external dependencies:

### Before / After Optimization Summary (`linux/arm64`, `-benchtime 500ms`)

| Benchmark | Original Baseline | Current Measurement | Gain |
|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op`, `213,334,638 B/op`, `5 allocs/op` | `363.9 ns/op`, `90 B/op`, `1 allocs/op` | Lazy circular ring growth in `rpmWindow` + `sync.RWMutex` fast path + 1ms coalescing in `tpmWindow` |
| `RouterSelect/Parallel` (16 weighted cands) | `5,713 ns/op`, `2,768 B/op`, `27 allocs/op` | `462.5 ns/op`, `128 B/op`, `1 allocs/op` | **12.35x faster**, **95.4% less memory** (`cachedHost` + pre-lowercased patterns + stack `[32]bool` dedup) |
| `BedrockEventStream_1000Tokens` | `1,310,095 ns/op` (`116.35 MB/s`), `699,017 B/op`, `13,047 allocs/op` | `257,449 ns/op` (`592.10 MB/s`), `25,376 B/op`, `2,016 allocs/op` | **5.09x faster**, **96.4% less memory**, **-84.5% allocs** (`readEventStreamFrameInto` + zero-reflection `bedrockStreamDecoder`) |
| `TranslateStream_1000Tokens/anthropic->chat` | `1,133,083 ns/op`, `170,636 B/op`, `2,044 allocs/op` | `377,317 ns/op`, `9,555 B/op`, `1,015 allocs/op` | **3.00x faster**, **-94.4% memory** (zero-reflection `anthropicStreamDecoder` + `jsonscan.go`) |
| `Context_LongOutput/64000_tok/chat->anthropic` | `46.21 ms/op`, `1,034,555 B/op`, `64,029 allocs/op` | `19.38 ms/op`, `344,766 B/op`, `64,019 allocs/op` | **2.38x faster**, **-66.7% memory** (~3.30M tok/s) |
| `Context_LongOutput/64000_tok/chat->responses` | `52.18 ms/op`, `6,566,569 B/op` | `23.85 ms/op`, `5,835,207 B/op` | **2.19x faster** |
| `Context_LongOutput/64000_tok/sniff` | `6.98 ms/op`, `251 B/op`, `5 allocs/op` | `5.42 ms/op`, `80 B/op`, `1 allocs/op` | **1.29x faster**, `1 alloc` total |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `9,089 ns/op`, `5,864 B/op`, `40 allocs/op` | `5,254 ns/op`, `5,935 B/op`, `42 allocs/op` | **1.73x faster** (~190k req/s single-core) |
| `RewriteJSONModel/2M` | `164,693 ns/op` (`12,733.73 MB/s`), `2,105,400 B/op`, `4 allocs/op` | `126,534 ns/op` (`16,573.82 MB/s`), `2,105,368 B/op`, `3 allocs/op` | **1.30x faster** (`~16.57 GB/s`, 1.00x payload copy) |
| `realtime/ResamplePCM16_20ms/24kTo16k_Raw` | `1,622 ns/op` (`12,327 streams/core`), `640 B/op`, `1 allocs/op` | `1,102 ns/op` (`18,156 streams/core`), `640 B/op`, `1 allocs/op` | **+47.3% stream capacity** (Q16 fixed-point loop) |

- **Production Go Code Footprint** (`*.go`, `cmd/quadwire-gw/*.go`, `realtime/*.go`, excluding `*_test.go` and `consumer/`): reduced from `16,158` to **`14,344` lines** (**`-11.2%`** net; or `16,158 -> 13,848`, **`-14.3%`** excluding the new `496`-line `jsonscan.go`) via zero-reflection JSON builder `jb`, shared media/reasoning/frame helpers, table-driven `dialect.go`, and removal of dead wire structs.
- **Post-optimization race runs**: root `-race` PASS (`68.469s`, `78.7%` coverage), `TestStrictBenchmarkGates` PASS (`1.661s`), `realtime` `-race` PASS (`1.043s`, `72.2%` coverage), `consumer` PASS (`0.007s`). See [BENCHMARK.md](BENCHMARK.md) for the full dataset.
