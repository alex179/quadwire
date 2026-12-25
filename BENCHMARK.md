# Quadwire Performance Benchmark Report (`v0.7.0` + `a93c030`)

This report documents the strict microbenchmarks, cross-protocol context-window scaling tests (`32K` to `2M` tokens), real-time audio resampling benchmarks, and concurrent `-race` stress gates executed on `github.com/alex179/quadwire` (`v0.7.0` with hot-path optimizations landed at commit `a93c030`).

---

## 1. Environment & Reproduction

- **OS / Arch**: `linux/arm64` (inside Docker `go-build-limited` cgroup)
- **Resource Envelope**: `1 CPU`, `1 GiB RAM`, `0 swap`, `128 PIDs`, `--network none`
- **Toolchain / Deps**: Go 1.26, root `go.mod` strictly stdlib-only (`0` external `require` lines)
- **Suites Executed**:
  - Control plane, routing, Bedrock, cache, keys, guardrails, and full-stack gate: [strict_bench_test.go](strict_bench_test.go)
  - Core protocol, SSE streaming, and 1M/2M context scaling: [bench_test.go](bench_test.go), [context_perf_test.go](context_perf_test.go)
  - Realtime PCM16 audio & WebSocket translation: [realtime/bench_test.go](realtime/bench_test.go)

Reproduction commands:

```bash
# 1. Strict control-plane, routing, Bedrock, cache, keys, and guardrail benchmarks
go test -run '^$' -bench 'BenchmarkStrict_' -benchmem -benchtime 500ms -timeout 300s .

# 2. Core gateway, sniffing, and 128K -> 2M context scaling benchmarks
go test -run '^$' -bench 'BenchmarkPassthrough$|BenchmarkTranslate$|BenchmarkTranslateStream_1000Tokens|BenchmarkSniff_AllProtocols_Large|BenchmarkContext_PeekModel|BenchmarkContext_Passthrough|BenchmarkContext_ParseBuild_AllEdges|BenchmarkContext_LongOutput' -benchmem -benchtime 5x -timeout 300s .

# 3. Full-stack mixed workload race stress gate (VirtualKey + Cache + Guardrails + Failover + Reload + Prometheus)
go test -v -race -run 'TestStrictBenchmarkGates' -timeout 180s .

# 4. Realtime PCM16 24kHz <-> 16kHz and WebSocket translator benchmarks
(cd realtime && go test -run '^$' -bench 'Benchmark' -benchmem -benchtime 500ms -timeout 180s ./...)
```

---

## 2. Executive Summary

- **Full Control-Plane Cache Hit (`FullStack_CacheHit`)**: `5,670 ns/op` (`5.67 us`), `5,817 B/op`, `40 allocs/op` (~176k theoretical single-core req/s across VirtualKey auth, rate limiting, guardrails, LRU cache, tracing, and Prometheus histograms).
- **Weighted Multi-Tier Router Selection (`RouterSelect/Parallel`, 16 candidates, 3 tiers)**: `471.1 ns/op`, `128 B/op`, `1 allocs/op`.
- **Zero-Unmarshal Passthrough Model Rewriting (`RewriteJSONModel/2M`)**: `124,485 ns/op` (`16,846.66 MB/s`, `1.00x` payload copy, `3 allocs/op`).
- **Large Context Memory Amplification (`TestContextScaleMatrix`)**: `1M` passthrough `1.03x`, `2M` (`8.40 MiB`) passthrough `1.02x`; `2M` full cross-protocol `Parse + Build` stays `3.00x-3.81x`.
- **Long Streaming Memory Bound**: `0 KB` retained heap delta across `20,000` chunks (`TestPerfStreamingMemoryBounded`) and `64,000` output tokens (`BenchmarkContext_LongOutput`).
- **Realtime Audio Capacity (`20ms` 24kHz -> 16kHz PCM16)**: `1,144 ns/op` (`839.22 MB/s`), supporting **17,484 concurrent real-time voice streams per CPU core** (`8,114 streams/core` including base64 decode/re-encode).
- **Sustained `-race` Stress Gate (`TestStrictBenchmarkGates`, 800 mixed requests + 10% 503 failover + concurrent `Reload()` + `/metrics` scrapes)**: `1,948.2 req/s` (`411 ms`), `p50=6.888ms`, `p95=14.998ms`, `p99=20.109ms`, `0` errors, `0.59 MiB` heap delta, `0` leaked goroutines.

---

## 3. Before / After Hot-Path Optimization Audit

Strict profiling under the 1 CPU / 1 GiB cgroup identified and eliminated allocations and lock contention across the `v0.4.0`-`v0.7.0` paths (all measured with identical `-benchtime 500ms`):

| Benchmark | Before Optimization | After Optimization | Improvement & Root Fix |
|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op`, `213,334,638 B/op`, `5 allocs/op` | `380.3 ns/op`, `93 B/op`, `1 allocs/op` | Lazy `cap<=256` circular ring growth in [lanes.go](lanes.go) (`rpmWindow` no longer pre-allocates `MaxRPM` slots eagerly) + 1ms coalescing in `tpmWindow.add` + `sync.RWMutex` read fast path in [store.go](store.go) |
| `RouterSelect/Serial` (16 weighted cands) | `5,647 ns/op`, `2,768 B/op`, `27 allocs/op` | `462.5 ns/op`, `128 B/op`, `1 allocs/op` | **12.2x faster, -95.4% B/op**: cached `cachedHost` and lowercased glob patterns in `normalizeCandidate`, stack `[32]bool` dedup replacing `seen` map ([router.go](router.go)) |
| `RouterSelect/Parallel` | `5,713 ns/op`, `2,768 B/op`, `27 allocs/op` | `471.1 ns/op`, `128 B/op`, `1 allocs/op` | **12.1x faster, -95.4% B/op** ([router.go](router.go)) |
| `BedrockEventStream_1000Tokens` | `1,310,095 ns/op` (`116.35 MB/s`), `699,017 B/op`, `13,047 allocs/op` | `577,799 ns/op` (`263.82 MB/s`), `97,606 B/op`, `3,020 allocs/op` | **2.27x faster, -86.0% B/op, -76.9% allocs**: reusable scratch buffer and zero-map `:event-type` extraction in `readEventStreamFrameInto` ([bedrock.go](bedrock.go), [wire.go](wire.go)) |
| `PIIRedact_FalsePositiveTrigger_32K` | `292,951 ns/op` (`104.93 MB/s`), `90,112 B/op`, `1 allocs/op` | `169,853 ns/op` (`180.97 MB/s`), `0 B/op`, `0 allocs/op` | **1.72x faster, 0 B/op**: eliminated `strings.Split` allocation via in-place token span scanning and lazy `strings.Builder` ([middleware.go](middleware.go)) |
| `PIIRedact_HeavyPII_4K` | `22,845 ns/op` (`170.98 MB/s`), `10,240 B/op`, `2 allocs/op` | `10,521 ns/op` (`371.24 MB/s`), `4,096 B/op`, `1 allocs/op` | **2.17x faster, -60.0% B/op** ([middleware.go](middleware.go)) |
| `PromptInjection_MixedCase_32K` | Full `strings.ToLower` copy on mixed-case text | `76,330 ns/op` (`436.00 MB/s`), `0 B/op`, `0 allocs/op` | Zero-alloc ASCII fold substring scan (`containsFoldASCII`) ([middleware.go](middleware.go)) |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `9,089 ns/op`, `5,864 B/op`, `40 allocs/op` | `5,670 ns/op`, `5,817 B/op`, `40 allocs/op` | **1.60x faster**: atomic `spendMicros` under `RLock` ([keys.go](keys.go)) and stack `[64]byte` key formatting ([cache.go](cache.go)) |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `54,124 ns/op`, `16,916 B/op`, `171 allocs/op` | `41,665 ns/op`, `17,020 B/op`, `169 allocs/op` | **1.30x faster** across full control-plane + translation path |
| `RewriteJSONModel/2M` | `164,693 ns/op` (`12,733.73 MB/s`), `2,105,400 B/op`, `4 allocs/op` | `124,485 ns/op` (`16,846.66 MB/s`), `2,105,368 B/op`, `3 allocs/op` | **1.32x faster** (`~16.85 GB/s`): direct `appendJSONString` into output slice ([router.go](router.go)) |
| `realtime/ResamplePCM16_20ms/24kTo16k_Raw` | `1,622 ns/op` (`12,327 streams/core`), `640 B/op`, `1 allocs/op` | `1,144 ns/op` (`17,484 streams/core`), `640 B/op`, `1 allocs/op` | **+41.8% stream capacity**: Q16 fixed-point integer interpolation loop ([realtime/pcm.go](realtime/pcm.go)) |
| `realtime/ResamplePCM16_20ms/16kTo24k_Raw` | `2,949 ns/op` (`6,782 streams/core`), `1,024 B/op`, `1 allocs/op` | `1,696 ns/op` (`11,794 streams/core`), `1,024 B/op`, `1 allocs/op` | **+73.9% stream capacity** ([realtime/pcm.go](realtime/pcm.go)) |
| `realtime/WSTranslator/OpenAIToGemini_AudioChunk` | `10,543 ns/op`, `7,057 B/op`, `28 allocs/op` | `7,052 ns/op`, `7,057 B/op`, `28 allocs/op` | **1.50x faster** frame translation + audio resampling |

---

## 4. Control Plane, Cloud Native & Routing Microbenchmarks (`strict_bench_test.go`)

All results below are exact post-optimization measurements from `go test -run '^$' -bench 'BenchmarkStrict_' -benchmem -benchtime 500ms`:

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `RewriteJSONModel/32K` | `220,708` | `2,973` | `11,023.23 MB/s` | `40,981` | `3` |
| `RewriteJSONModel/200K` | `39,417` | `15,490` | `13,221.46 MB/s` | `213,013` | `3` |
| `RewriteJSONModel/1M` | `7,293` | `91,929` | `11,406.39 MB/s` | `1,056,791` | `3` |
| `RewriteJSONModel/2M` | `4,806` | `124,485` | `16,846.66 MB/s` | `2,105,368` | `3` |
| `RouterSelect/Serial` | `1,307,238` | `462.5` | - | `128` | `1` |
| `RouterSelect/Parallel` | `1,296,858` | `471.1` | - | `128` | `1` |
| `BedrockSigV4` (4 KB body) | `88,047` | `7,080` | `578.49 MB/s` | `5,896` | `65` |
| `BedrockEventStream_1000Tokens` | `1,030` | `577,799` | `263.82 MB/s` | `97,606` | `3,020` |
| `PricingLookup/Exact` | `21,624,966` | `29.64` | - | `0` | `0` |
| `PricingLookup/Prefix` | `1,543,110` | `392.7` | - | `0` | `0` |
| `PricingLookup/LongContext` | `1,573,083` | `383.8` | - | `0` | `0` |
| `PricingLookup/Miss` | `1,608,795` | `377.9` | - | `0` | `0` |
| `Guardrails/PIIRedact_Clean_32K` | `10,000` | `54,381` | `611.98 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_FalsePositiveTrigger_32K` | `3,961` | `169,853` | `180.97 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_HeavyPII_4K` | `59,564` | `10,521` | `371.24 MB/s` | `4,096` | `1` |
| `Guardrails/PromptInjection_Clean_32K` | `6,895` | `78,857` | `422.03 MB/s` | `0` | `0` |
| `Guardrails/PromptInjection_MixedCase_32K` | `8,161` | `76,330` | `436.00 MB/s` | `0` | `0` |
| `MemoryCache_Parallel/ExactKey_4K` | `287,202` | `2,129` | `1,923.55 MB/s` | `208` | `4` |
| `MemoryCache_Parallel/Hit100_Parallel` | `3,253,798` | `189.7` | - | `224` | `2` |
| `MemoryCache_Parallel/EvictChurn_Parallel` | `3,452,056` | `170.3` | - | `152` | `1` |
| `KeyStore_LookupAndSpend_Parallel` | `3,949,297` | `149.2` | - | `128` | `2` |
| `RateLimitStore_RPM_TPM_Session_Parallel` | `1,643,474` | `380.3` | - | `93` | `1` |
| `Rerank_DashScopeToBedrock` | `37,230` | `16,543` | `106.75 MB/s` | `9,826` | `53` |
| `MediaJob_OpenAIToVertex` | `212,722` | `2,816` | `38.71 MB/s` | `1,608` | `26` |
| `Gateway_FullControlPlane/BarePassthrough` | `20,984` | `28,311` | - | `12,613` | `148` |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `127,282` | `5,670` | - | `5,817` | `40` |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `14,294` | `41,665` | - | `17,020` | `169` |
| `Gateway_FullControlPlane/PrometheusScrape` | `33,656` | `17,825` | - | `21,680` | `135` |

---

## 5. Core Protocol & Context-Window Scaling (`32K` to `2M` Tokens)

### 5.1 Gateway, Sniffing & 1,000-Token Stream (`-benchtime 5x`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkPassthrough` | `476,825` | - | `42,884` | `208` |
| `BenchmarkTranslate` | `192,600` | - | `39,811` | `323` |
| `BenchmarkSniff_AllProtocols_Large/chat` | `79,058` | `712.18 MB/s` | `1,566` | `12` |
| `BenchmarkSniff_AllProtocols_Large/anthropic` | `84,408` | `717.51 MB/s` | `428` | `8` |
| `BenchmarkSniff_AllProtocols_Large/gemini` | `74,250` | `541.04 MB/s` | `254` | `4` |
| `BenchmarkSniff_AllProtocols_Large/responses` | `130,892` | `666.49 MB/s` | `1,715` | `27` |
| `BenchmarkTranslateStream_1000Tokens/anthropic->chat` | `1,133,083` | `107.59 MB/s` | `170,636` | `2,044` |
| `BenchmarkTranslateStream_1000Tokens/chat->anthropic` | `1,126,767` | `100.67 MB/s` | `20,595` | `1,047` |

### 5.2 Model Peek & Passthrough (`context_perf_test.go`, `-benchtime 5x`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkContext_PeekModel/128K_First` | `233.4` | `2,369,871.47 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/128K_Last` | `6,225` | `88,855.90 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_First` | `325.0` | `13,560,932.31 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_Last` | `5,050` | `872,733.27 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/2M_Last` | `5,133` | `1,716,892.19 MB/s` | `24` | `1` |
| `BenchmarkContext_Passthrough/32K` | `1,047,383` | `138.59 MB/s` | `215,145` | `169` |
| `BenchmarkContext_Passthrough/128K` | `1,184,158` | `469.94 MB/s` | `619,953` | `152` |
| `BenchmarkContext_Passthrough/200K` | `622,117` | `1,392.39 MB/s` | `931,478` | `155` |
| `BenchmarkContext_Passthrough/1M` | `5,082,900` | `867.74 MB/s` | `4,480,366` | `156` |

### 5.3 Cross-Protocol `Parse + Build` (`1M` and `2M` Contexts, `-benchtime 5x`)

| Context | Directed Edge | Latency (`ms/op`) | Throughput | Memory (`MB/op`) | Allocs/op |
|---|---|---|---|---|---|
| `1M` | `chat->anthropic` | `25.56` | `172.42 MB/s` | `13.95` | `15,770` |
| `1M` | `anthropic->gemini` | `32.44` | `136.22 MB/s` | `13.64` | `16,068` |
| `1M` | `gemini->responses` | `25.61` | `173.36 MB/s` | `12.57` | `18,044` |
| `1M` | `responses->chat` | `34.08` | `130.25 MB/s` | `15.52` | `13,056` |
| `2M` | `chat->anthropic` | `53.35` | `165.21 MB/s` | `27.70` | `29,763` |
| `2M` | `anthropic->gemini` | `62.05` | `142.42 MB/s` | `27.64` | `31,921` |
| `2M` | `gemini->responses` | `45.99` | `193.04 MB/s` | `25.39` | `35,902` |
| `2M` | `responses->chat` | `62.00` | `143.16 MB/s` | `32.28` | `25,945` |

### 5.4 Long Output Streaming (`4K`, `16K`, `64K` Tokens, `-benchtime 5x`)

| Tokens | Pipeline | Latency (`ms/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `4,000` | `chat->anthropic` | `2.68` | `76.28 MB/s` | `74,467` | `4,027` |
| `4,000` | `chat->responses` | `2.95` | `69.22 MB/s` | `404,091` | `4,068` |
| `4,000` | `sniff` | `0.43` | `478.24 MB/s` | `251` | `5` |
| `16,000` | `chat->anthropic` | `10.94` | `74.61 MB/s` | `266,467` | `16,027` |
| `16,000` | `chat->responses` | `12.68` | `64.36 MB/s` | `1,644,990` | `16,077` |
| `16,000` | `sniff` | `1.73` | `472.68 MB/s` | `324` | `6` |
| `64,000` | `chat->anthropic` | `46.21` | `70.64 MB/s` | `1,034,555` | `64,029` |
| `64,000` | `chat->responses` | `52.18` | `62.56 MB/s` | `6,566,569` | `64,085` |
| `64,000` | `sniff` | `6.98` | `467.46 MB/s` | `251` | `5` |

### 5.5 Scale Matrix Memory Amplification & Multi-Stream Load (`TestContextScaleMatrix`)

- `1M` (`4.20 MiB`) passthrough: `2.842 ms` (`1,479.2 MB/s`, `4.34 MiB`, **`1.03x`**).
- `2M` (`8.40 MiB`) passthrough: `5.017 ms` (`1,675.2 MB/s`, `8.53 MiB`, **`1.02x`**).
- `2M` cross-protocol `Parse + Build`: `chat->anthropic` **`3.30x`** (`60.82 ms`), `anthropic->gemini` **`3.28x`** (`69.50 ms`), `gemini->responses` **`3.00x`** (`49.99 ms`), `responses->chat` **`3.81x`** (`64.10 ms`).
- Concurrent `200K` load (`4x2`): passthrough `1,286.3 req/s` (`p50=4ms`, `7.2 MiB`), translate `136.1 req/s` (`p50=27ms`, `27.7 MiB`).
- Concurrent `1M` load (`2x2`): passthrough `324.4 req/s` (`p50=7ms`, `17.2 MiB`), translate `28.4 req/s` (`p50=73ms`, `73.0 MiB`).

---

## 6. Realtime Audio & WebSocket Benchmarks (`realtime/bench_test.go`)

Measured with `go test -run '^$' -bench 'Benchmark' -benchmem -benchtime 500ms` inside [realtime](realtime):

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Stream Capacity | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|---|
| `ResamplePCM16_20ms/24kTo16k_Raw` | `588,973` | `1,144` | `839.22 MB/s` | `17,484 streams/core` | `640` | `1` |
| `ResamplePCM16_20ms/16kTo24k_Raw` | `353,869` | `1,696` | `377.40 MB/s` | `11,794 streams/core` | `1,024` | `1` |
| `ResamplePCM16_20ms/24kTo16k_Base64` | `269,478` | `2,465` | `519.27 MB/s` | `8,114 streams/core` | `3,456` | `4` |
| `ResamplePCM16_20ms/16kTo24k_Base64` | `208,310` | `2,940` | `291.16 MB/s` | `6,803 streams/core` | `4,288` | `4` |
| `WSTranslator/OpenAIToGemini_AudioChunk` | `83,454` | `7,052` | `188.17 MB/s` | - | `7,057` | `28` |
| `WSTranslator/GeminiToOpenAI_AudioChunk` | `147,832` | `3,881` | `247.38 MB/s` | - | `2,528` | `18` |
| `WSTranslator/OpenAIToGemini_TextTurn` | `165,511` | `3,756` | `46.59 MB/s` | - | `2,048` | `34` |
| `WSTranslator/SniffRealtimeUsage` | `753,267` | `939.1` | `140.56 MB/s` | - | `144` | `5` |

---

## 7. Concurrency, Memory-Bound & Race Stress Gates

- **Full-Stack Control-Plane Stress Gate (`TestStrictBenchmarkGates`, `-race`)**:
  - Workload: 16 concurrent workers x 50 requests = 800 mixed requests (50% cached `temperature=0`, 25% translated chat, 25% SSE stream; 10% primary HTTP 503 failover to priority-1 secondary), concurrently running `Gateway.Reload()` and `/metrics` scrapes every 25ms.
  - Pre-optimization (`-race`): `805.6 req/s` (`993ms`), `p50=12.247ms`, `p95=59.701ms`, `p99=88.521ms`, `max=134.634ms`, `heapDelta=23.36MiB`.
  - Post-optimization (`-race`): **`1,948.2 req/s` (`411ms`)**, `p50=6.888ms`, `p95=14.998ms`, `p99=20.109ms`, `max=31.487ms`, `0` errors, `cacheHits=400`, `primaryCalls=400`, `secondaryFailovers=40`, `reloads=16`, `scrapes=16`, `spend=$0.156000`, `heapDelta=0.59MiB`, goroutines `5->2`.
- **High-Concurrency Gateway Load (`TestPerfHighConcurrencyLoad`, 32 workers x 10 requests)**:
  - **12,977.6 req/s** (`25 ms` total), `p50 = 1.71 ms`, `p95 = 4.26 ms`, `p99 = 5.06 ms`, `max = 6.16 ms`, `0` errors, `0` goroutine leaks.
- **20,000-Chunk Streaming Memory Bound (`TestPerfStreamingMemoryBounded`)**:
  - `0 KB` retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` Burst (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records)**:
  - `10,000 / 10,000` valid NDJSON lines persisted with `0` drops.
- **Post-Optimization Full Module Verification (`-race`)**:
  - Root (`github.com/alex179/quadwire`): `go test -race -timeout 300s ./...` PASS (`22.147s`).
  - Realtime submodule (`github.com/alex179/quadwire/realtime`): `go test -race -count=1 ./...` PASS (`1.015s`).
  - Consumer smoke (`consumer/`): `go test -count=1 ./...` PASS (`0.003s`).
