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

## Strict Benchmark & Hot-Path Optimization Audit (`strict_bench_test.go`, `realtime/bench_test.go`)

Running strict microbenchmarks and full-stack race stress gates under the 1 CPU / 1 GiB cgroup surfaced and verified concrete bottlenecks across the `v0.4.0`-`v0.7.0` hot paths, which were eliminated with zero external dependencies:

### Before / After Optimization Comparison (`linux/arm64`, `-benchtime 500ms`)

| Benchmark | Before Optimization | After Optimization | Gain |
|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op`, `213,334,638 B/op`, `5 allocs/op` | `380.3 ns/op`, `93 B/op`, `1 allocs/op` | Lazy circular ring growth in `rpmWindow` + `sync.RWMutex` fast path in `MemoryRateLimitStore` + 1ms coalescing in `tpmWindow` (~1.28M x latency / 2.29M x memory reduction on high-RPM virtual keys) |
| `RouterSelect/Serial` (16 weighted cands) | `5,647 ns/op`, `2,768 B/op`, `27 allocs/op` | `462.5 ns/op`, `128 B/op`, `1 allocs/op` | **12.2x faster**, **95.4% less memory** (`cachedHost` + pre-lowercased patterns + stack `[32]bool` dedup) |
| `RouterSelect/Parallel` | `5,713 ns/op`, `2,768 B/op`, `27 allocs/op` | `471.1 ns/op`, `128 B/op`, `1 allocs/op` | **12.1x faster**, **95.4% less memory** |
| `BedrockEventStream_1000Tokens` | `1,310,095 ns/op` (`116.35 MB/s`), `699,017 B/op`, `13,047 allocs/op` | `577,799 ns/op` (`263.82 MB/s`), `97,606 B/op`, `3,020 allocs/op` | **2.27x faster**, **86.0% less memory**, **-76.9% allocs** via scratch buffer reuse & header-map elimination (`readEventStreamFrameInto`) |
| `PIIRedact_FalsePositiveTrigger_32K` | `292,951 ns/op` (`104.93 MB/s`), `90,112 B/op`, `1 allocs/op` | `169,853 ns/op` (`180.97 MB/s`), `0 B/op`, `0 allocs/op` | **1.72x faster**, **0 B/op** (`strings.Split` removed; lazy `strings.Builder`) |
| `PIIRedact_HeavyPII_4K` | `22,845 ns/op` (`170.98 MB/s`), `10,240 B/op`, `2 allocs/op` | `10,521 ns/op` (`371.24 MB/s`), `4,096 B/op`, `1 allocs/op` | **2.17x faster**, **60.0% less memory** |
| `PromptInjection_MixedCase_32K` | full `strings.ToLower` copy | `76,330 ns/op` (`436.00 MB/s`), `0 B/op`, `0 allocs/op` | Zero-alloc ASCII fold search (`containsFoldASCII`) |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `9,089 ns/op`, `5,864 B/op`, `40 allocs/op` | `5,670 ns/op`, `5,817 B/op`, `40 allocs/op` | **1.60x faster** (~176k theoretical single-core req/s) |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `54,124 ns/op`, `16,916 B/op`, `171 allocs/op` | `41,665 ns/op`, `17,020 B/op`, `169 allocs/op` | **1.30x faster** |
| `RewriteJSONModel/2M` | `164,693 ns/op` (`12,733.73 MB/s`), `2,105,400 B/op`, `4 allocs/op` | `124,485 ns/op` (`16,846.66 MB/s`), `2,105,368 B/op`, `3 allocs/op` | **1.32x faster** (`~16.85 GB/s`, 1.00x payload allocs) |
| `realtime/ResamplePCM16_20ms/24kTo16k_Raw` | `1,622 ns/op` (`12,327 streams/core`), `640 B/op`, `1 allocs/op` | `1,144 ns/op` (`17,484 streams/core`), `640 B/op`, `1 allocs/op` | **+41.8% stream capacity** (Q16 fixed-point loop) |
| `realtime/ResamplePCM16_20ms/16kTo24k_Raw` | `2,949 ns/op` (`6,782 streams/core`), `1,024 B/op`, `1 allocs/op` | `1,696 ns/op` (`11,794 streams/core`), `1,024 B/op`, `1 allocs/op` | **+73.9% stream capacity** |
| `realtime/WSTranslator/OpenAIToGemini_AudioChunk` | `10,543 ns/op`, `7,057 B/op`, `28 allocs/op` | `7,052 ns/op`, `7,057 B/op`, `28 allocs/op` | **1.50x faster** |

### Additional Strict Microbenchmarks (Post-Optimization)

- **Pricing lookup (`DefaultPricingTable`)**: `Exact` `29.64 ns/op` (`0 B/op`), `Prefix` `392.7 ns/op` (`0 B/op`), `LongContext` `383.8 ns/op` (`0 B/op`).
- **AWS SigV4 signing (`BenchmarkStrict_BedrockSigV4`, 4 KB body)**: `7,080 ns/op` (`578.49 MB/s`), `5,896 B/op`, `65 allocs/op`.
- **Cache & KeyStore concurrency**: `MemoryCache/Hit100_Parallel` `189.7 ns/op` (`224 B/op`, `2 allocs/op`); `MemoryCache/EvictChurn_Parallel` `170.3 ns/op`; `KeyStore_LookupAndSpend_Parallel` `149.2 ns/op` (`128 B/op`, `2 allocs/op`).
- **Gateway Prometheus scrape (`PrometheusScrape`)**: `17,825 ns/op` (`21,680 B/op`, `135 allocs/op`).
- **Rerank & Media Jobs**: `Rerank_DashScopeToBedrock` `16,543 ns/op` (`53 allocs/op`); `MediaJob_OpenAIToVertex` `2,816 ns/op` (`26 allocs/op`).
- **Full-Stack Race Gate (`TestStrictBenchmarkGates`, `-race`, 16 workers x 50 reqs = 800 mixed cached/dynamic/stream requests + 10% primary 503 failover + concurrent `Reload()` + `/metrics` scrapes)**:
  - Before optimization: `805.6 req/s` (`993ms`), `p50=12.247ms`, `p95=59.701ms`, `p99=88.521ms`, `max=134.634ms`, `heapDelta=23.36MiB`.
  - After optimization: **`1,948.2 req/s` (`411ms`)**, `p50=6.888ms`, `p95=14.998ms`, `p99=20.109ms`, `max=31.487ms`, `0` errors, `cacheHits=400`, `primaryCalls=400`, `secondaryFailovers=40`, `reloads=16`, `scrapes=16`, `spend=$0.156000`, `heapDelta=0.59MiB`, goroutines `5->2`.
- **Post-optimization race runs**: root `-race` PASS (`22.147s`), `realtime` `-race` PASS (`1.015s`), `consumer` PASS (`0.003s`).
