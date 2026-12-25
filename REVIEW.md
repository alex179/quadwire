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
| Root tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS (`73.204s`), **90.0%** statement coverage |
| Strict race stress gate (`TestStrictBenchmarkGates`) | `go-build-limited test -v -race -run 'TestStrictBenchmarkGates' -timeout 180s .` | PASS (`1.558s`): **`2,367.2 req/s`**, `p50=5.53ms`, `0` errors, `heapDelta=0.36MiB`, goroutines `5->2` |
| Realtime submodule (`realtime/`) | `cd realtime && go-build-limited test -race -cover -count=1 ./...` | PASS (`1.030s`), **92.4%** statement coverage |
| Consumer smoke | `cd consumer && go-build-limited test -count=1 ./...` | PASS (`0.003s`) |
| Standalone CLI build | `go-build-limited build -o /tmp/quadwire-gw ./cmd/quadwire-gw` | PASS (0 external root deps) |
| Live E2E (`quadwire-demo` -> DeepSeek) | `quadwire-demo -mode test -upstream https://api.deepseek.com/v1 -upstream-proto responses\|chat -model deepseek-flash` | `responses`: 8/8 PASS + 9/9 FactSink; `chat`: 8/8 PASS + 9/9 FactSink |

## Measured Performance (v0.7.0, linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **12,977.6 req/s** (`25 ms` total), `p50 = 1.71 ms`, `p95 = 4.26 ms`, `p99 = 5.06 ms`, `max = 6.16 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Single-pass `jsonCur` & zero-alloc streaming updates (`-benchtime 500ms`)**:
  - `1M` cross-protocol `Parse + Build`: `chat->anthropic` **`14.82 ms`** (`297.36 MB/s`), `anthropic->gemini` **`15.21 ms`** (`290.61 MB/s`), `gemini->responses` **`17.37 ms`** (`255.57 MB/s`), `responses->chat` **`14.58 ms`** (`304.41 MB/s`).
  - `2M` cross-protocol `Parse + Build`: `chat->anthropic` **`29.58 ms`** (`297.96 MB/s`), `anthropic->gemini` **`31.55 ms`** (`280.13 MB/s`), `gemini->responses` **`33.17 ms`** (`267.70 MB/s`), `responses->chat` **`28.27 ms`** (`314.00 MB/s`).
  - `64K` token long output stream: `chat->anthropic` **`16.40 ms`** (`3,429 B/op`, `19 allocs/op`, -99.97% allocs); `chat->responses` **`21.98 ms`** (`148.50 MB/s`); `sniffer` **`5.52 ms`** (`591.04 MB/s`, `80 B/op`, `1 alloc/op`).

## Strict Benchmark & Hot-Path Optimization Audit (`strict_bench_test.go`, `realtime/bench_test.go`)

Running strict microbenchmarks and full-stack race stress gates under the 1 CPU / 1 GiB cgroup surfaced and verified concrete bottlenecks across the `v0.4.0`-`v0.7.0` hot paths, which were eliminated with zero external dependencies:

### Before / After Optimization Summary (`linux/arm64`, `-benchtime 500ms`)

| Benchmark | Original / Prior Baseline | Current Measurement | Gain |
|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op` | `407.4 ns/op`, `105 B/op`, `1 allocs/op` | Lazy circular ring growth + `sync.RWMutex` read fast path |
| `RouterSelect/Parallel` (16 weighted cands) | `5,713 ns/op`, `2,768 B/op`, `27 allocs/op` | `539.0 ns/op`, `128 B/op`, `1 allocs/op` | **10.6x faster**, **95.4% less memory** |
| `PromptInjection_Clean_32K` / `MixedCase_32K` | `76,510` / `77,315 ns/op` (`441e487`) | `20,991` / `25,346 ns/op`, `0 B/op` | **3.05x-3.64x faster** (first-byte `[256]bool` dispatch in `middleware.go`) |
| `Rerank_DashScopeToBedrock` | `34,380 ns/op`, `303 allocs/op` (`441e487`) | `10,446 ns/op`, `13,792 B/op`, `33 allocs/op` | **3.29x faster**, **-89.1% allocs** (`jsonCur` + `jb` in `rerank.go`) |
| `PrometheusScrape` | `17,980 ns/op`, `135 allocs/op` (`441e487`) | `8,472 ns/op`, `18,472 B/op`, `21 allocs/op` | **2.12x faster**, **-84.4% allocs** (direct `[]byte` formatting in `metrics.go`) |
| `TranslateStream_1000Tokens/anthropic->chat` | `1,133,083 ns/op` (orig) / `377,317 ns/op` | `309,762 ns/op`, `1,552 B/op`, `14 allocs/op` | **3.66x vs original**, **-98.6% allocs** (`Delta.rawJSON`) |
| `TranslateStream_1000Tokens/chat->anthropic` | `658,464 ns/op`, `1,020 allocs/op` (`441e487`) | `390,137 ns/op`, `2,652 B/op`, `19 allocs/op` | **1.69x vs prior**, **-98.1% allocs** |
| `Context_LongOutput/64000_tok/chat->anthropic` | `46.21 ms` (orig) / `19.38 ms`, `64,019 allocs` | `16.40 ms/op`, `3,429 B/op`, `19 allocs/op` | **2.82x vs original**, **-99.97% allocs** |
| `Context_ParseBuild_AllEdges/1M/chat->anthropic` | `32.41 ms/op` (`441e487`) | `14.82 ms/op` (`297.36 MB/s`) | **2.19x faster** (single-pass `jsonCur` pull parser) |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `9,089 ns/op` (orig) / `5,254 ns/op` | `4,464 ns/op`, `3,238 B/op`, `35 allocs/op` | **2.04x vs original** (raw cache check + pooled body buffers) |

- **Post-optimization race runs**: root `-race` PASS (`73.204s`, **90.0%** statement coverage), `TestStrictBenchmarkGates` PASS (`1.558s`, `2,367.2 req/s`), `realtime` `-race` PASS (`1.030s`, **92.4%** statement coverage), `consumer` PASS (`0.003s`). See [BENCHMARK.md](BENCHMARK.md) for the full dataset.
