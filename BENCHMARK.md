# Quadwire Performance Benchmark Report (`v0.7.0` Zero-Reflection Streaming + Code Compaction)

This report documents the strict microbenchmarks, cross-protocol context-window scaling tests (`32K` to `2M` tokens), real-time audio resampling benchmarks, and concurrent `-race` stress gates executed on `github.com/alex179/quadwire` (`v0.7.0` after zero-reflection JSON scanning, stack-value JSON serialization, and codebase compaction).

---

## 1. Environment & Reproduction

- **OS / Arch**: `linux/arm64` (inside Docker `go-build-limited` cgroup)
- **Resource Envelope**: `1 CPU`, `1 GiB RAM`, `0 swap`, `128 PIDs`, `--network none`
- **Toolchain / Deps**: Go 1.26, root `go.mod` strictly stdlib-only (`0` external `require` lines)
- **Production Go Footprint** (`*.go`, `cmd/quadwire-gw/*.go`, `realtime/*.go`, excluding `*_test.go` and `consumer/`):
  - Prior baseline: `16,158` lines
  - Current total: **`14,344` lines** (`-1,814` net lines, **`-11.2%`**; excluding the new `496`-line zero-reflection `jsonscan.go`, original files shrunk `16,158 -> 13,848`, **`-2,310` lines / `-14.3%`**)
- **Suites Executed**:
  - Control plane, routing, Bedrock, cache, keys, guardrails, and full-stack gate: [strict_bench_test.go](strict_bench_test.go)
  - Core protocol, SSE streaming, and 1M/2M context scaling: [bench_test.go](bench_test.go), [context_perf_test.go](context_perf_test.go)
  - Realtime PCM16 audio & WebSocket translation: [realtime/bench_test.go](realtime/bench_test.go)

Reproduction commands:

```bash
# 1. Strict control-plane, routing, Bedrock, cache, keys, and guardrail benchmarks
go test -run '^$' -bench '^BenchmarkStrict_' -benchmem -benchtime 500ms -timeout 300s .

# 2. Core gateway, sniffing, and 128K -> 2M context scaling benchmarks
go test -run '^$' -bench '^(BenchmarkPassthrough$|BenchmarkTranslate$|BenchmarkTranslateStream_1000Tokens|BenchmarkSniff_AllProtocols_Large|BenchmarkContext_PeekModel|BenchmarkContext_Passthrough|BenchmarkContext_ParseBuild_AllEdges|BenchmarkContext_LongOutput)' -benchmem -benchtime 500ms -timeout 300s .

# 3. Full-stack mixed workload race stress gate (VirtualKey + Cache + Guardrails + Failover + Reload + Prometheus)
go test -v -race -run 'TestStrictBenchmarkGates' -timeout 180s .

# 4. Realtime PCM16 24kHz <-> 16kHz and WebSocket translator benchmarks
(cd realtime && go test -run '^$' -bench '^Benchmark' -benchmem -benchtime 500ms -timeout 180s ./...)
```

---

## 2. Executive Summary

- **Bedrock Binary EventStream + JSON Streaming (`BedrockEventStream_1000Tokens`)**: `257,449 ns/op` (`592.10 MB/s`, `25,376 B/op`, `2,016 allocs/op`) vs original `1,310,095 ns/op` (`699,017 B/op`, `13,047 allocs/op`): **5.09x faster**, **-96.4% memory**, **-84.5% allocations**.
- **Anthropic -> Chat Streaming Translation (`TranslateStream_1000Tokens/anthropic->chat`)**: `377,317 ns/op` (`323.11 MB/s`, `9,555 B/op`, `1,015 allocs/op`) vs prior `1,133,083 ns/op` (`170,636 B/op`, `2,044 allocs/op`): **3.00x faster**, **-94.4% memory**.
- **64K-Token Long Output Streaming (`BenchmarkContext_LongOutput/64000_tok`)**:
  - `chat->anthropic`: **`19.38 ms/op`** (`168.45 MB/s`, `344,766 B/op`) vs prior `46.21 ms/op` (`1,034,555 B/op`): **2.38x faster**, **-66.7% memory** (~**3.30M tok/s**).
  - `chat->responses`: **`23.85 ms/op`** (`136.84 MB/s`, `5,835,207 B/op`) vs prior `52.18 ms/op` (`6,566,569 B/op`): **2.19x faster**.
  - `sniff`: **`5.42 ms/op`** (`602.46 MB/s`, `80 B/op`, `1 alloc/op`) vs prior `6.98 ms/op` (`251 B/op`, `5 allocs/op`): ~**11.8M tok/s** with **1 allocation** total.
- **Full Control-Plane Cache Hit (`FullStack_CacheHit`)**: `5,254 ns/op` (`5.25 us`), `5,935 B/op`, `42 allocs/op` (~190k theoretical single-core req/s across VirtualKey auth, rate limiting, guardrails, LRU cache, tracing, and Prometheus histograms).
- **Weighted Multi-Tier Router Selection (`RouterSelect/Parallel`, 16 candidates, 3 tiers)**: `462.5 ns/op`, `128 B/op`, `1 allocs/op`.
- **Zero-Unmarshal Passthrough Model Rewriting (`RewriteJSONModel/2M`)**: `126,534 ns/op` (`16,573.82 MB/s`, `1.00x` payload copy, `3 allocs/op`).
- **Realtime Audio Capacity (`20ms` 24kHz -> 16kHz PCM16)**: `1,102 ns/op` (`871.51 MB/s`), supporting **18,156 concurrent real-time voice streams per CPU core** (`8,453 streams/core` including base64 decode/re-encode).
- **Sustained `-race` Stress Gate (`TestStrictBenchmarkGates`, 800 mixed requests + 10% 503 failover + concurrent `Reload()` + `/metrics` scrapes)**: `1,798.9 req/s` (`445 ms`), `p50=7.428ms`, `p95=17.546ms`, `p99=28.476ms`, `0` errors, `0.46 MiB` heap delta, `0` leaked goroutines.

---

## 3. Before / After Hot-Path Optimization Audit

Combining prior structural fixes (`a93c030`) with zero-reflection JSON field scanning ([jsonscan.go](jsonscan.go)) across all five stream decoders and `usageSniffer` (all measured with `-benchtime 500ms` under 1 CPU / 1 GiB cgroup):

| Benchmark | Original Baseline | Current Measurement | Overall Gain |
|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op`, `213,334,638 B/op`, `5 allocs/op` | `363.9 ns/op`, `90 B/op`, `1 allocs/op` | Lazy circular ring growth in [lanes.go](lanes.go) + `sync.RWMutex` read fast path in [store.go](store.go) |
| `RouterSelect/Parallel` (16 weighted cands) | `5,713 ns/op`, `2,768 B/op`, `27 allocs/op` | `462.5 ns/op`, `128 B/op`, `1 allocs/op` | **12.35x faster, -95.4% B/op** ([router.go](router.go)) |
| `BedrockEventStream_1000Tokens` | `1,310,095 ns/op` (`116.35 MB/s`), `699,017 B/op`, `13,047 allocs/op` | `257,449 ns/op` (`592.10 MB/s`), `25,376 B/op`, `2,016 allocs/op` | **5.09x faster, -96.4% B/op, -84.5% allocs**: reusable frame scratch + zero-reflection `bedrockStreamDecoder` |
| `TranslateStream_1000Tokens/anthropic->chat` | `1,133,083 ns/op` (`107.59 MB/s`), `170,636 B/op`, `2,044 allocs/op` | `377,317 ns/op` (`323.11 MB/s`), `9,555 B/op`, `1,015 allocs/op` | **3.00x faster, -94.4% B/op, -50.3% allocs**: zero-reflection `anthropicStreamDecoder` |
| `Context_LongOutput/64000_tok/chat->anthropic` | `46.21 ms/op` (`70.64 MB/s`), `1,034,555 B/op`, `64,029 allocs/op` | `19.38 ms/op` (`168.45 MB/s`), `344,766 B/op`, `64,019 allocs/op` | **2.38x faster, -66.7% B/op**: zero-reflection `chatStreamDecoder` + `writeBlockDelta` direct write |
| `Context_LongOutput/64000_tok/chat->responses` | `52.18 ms/op` (`62.56 MB/s`), `6,566,569 B/op`, `64,085 allocs/op` | `23.85 ms/op` (`136.84 MB/s`), `5,835,207 B/op`, `64,201 allocs/op` | **2.19x faster, -11.1% B/op**: zero-reflection `chatStreamDecoder` + `writeDeltaSSE` direct write |
| `Context_LongOutput/64000_tok/sniff` | `6.98 ms/op` (`467.46 MB/s`), `251 B/op`, `5 allocs/op` | `5.42 ms/op` (`602.46 MB/s`), `80 B/op`, `1 allocs/op` | **1.29x faster, 1 alloc** for entire 64K stream |
| `PIIRedact_FalsePositiveTrigger_32K` | `292,951 ns/op`, `90,112 B/op`, `1 allocs/op` | `190,525 ns/op`, `0 B/op`, `0 allocs/op` | **1.54x faster, 0 B/op** ([middleware.go](middleware.go)) |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `9,089 ns/op`, `5,864 B/op`, `40 allocs/op` | `5,254 ns/op`, `5,935 B/op`, `42 allocs/op` | **1.73x faster** (~190k req/s single-core) |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `54,124 ns/op`, `16,916 B/op`, `171 allocs/op` | `42,750 ns/op`, `16,509 B/op`, `170 allocs/op` | **1.27x faster** |
| `RewriteJSONModel/2M` | `164,693 ns/op` (`12,733.73 MB/s`), `2,105,400 B/op`, `4 allocs/op` | `126,534 ns/op` (`16,573.82 MB/s`), `2,105,368 B/op`, `3 allocs/op` | **1.30x faster** (`~16.57 GB/s`) |
| `realtime/ResamplePCM16_20ms/24kTo16k_Raw` | `1,622 ns/op` (`12,327 streams/core`), `640 B/op`, `1 allocs/op` | `1,102 ns/op` (`18,156 streams/core`), `640 B/op`, `1 allocs/op` | **+47.3% stream capacity** (Q16 fixed-point loop) |
| `realtime/ResamplePCM16_20ms/16kTo24k_Raw` | `2,949 ns/op` (`6,782 streams/core`), `1,024 B/op`, `1 allocs/op` | `1,659 ns/op` (`12,058 streams/core`), `1,024 B/op`, `1 allocs/op` | **+77.8% stream capacity** |
| `realtime/WSTranslator/OpenAIToGemini_AudioChunk` | `10,543 ns/op`, `7,057 B/op`, `28 allocs/op` | `7,115 ns/op`, `7,089 B/op`, `28 allocs/op` | **1.48x faster** |

---

## 4. Control Plane, Cloud Native & Routing Microbenchmarks (`strict_bench_test.go`)

Exact measurements from `go test -run '^$' -bench '^BenchmarkStrict_' -benchmem -benchtime 500ms`:

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `RewriteJSONModel/32K` | `191,745` | `3,044` | `10,763.71 MB/s` | `40,981` | `3` |
| `RewriteJSONModel/200K` | `39,723` | `15,316` | `13,371.64 MB/s` | `213,013` | `3` |
| `RewriteJSONModel/1M` | `7,220` | `86,651` | `12,101.19 MB/s` | `1,056,792` | `3` |
| `RewriteJSONModel/2M` | `4,642` | `126,534` | `16,573.82 MB/s` | `2,105,368` | `3` |
| `RouterSelect/Serial` | `1,277,247` | `465.8` | - | `128` | `1` |
| `RouterSelect/Parallel` | `1,240,467` | `462.5` | - | `128` | `1` |
| `BedrockSigV4` (4 KB body) | `83,474` | `7,187` | `569.92 MB/s` | `5,896` | `65` |
| `BedrockEventStream_1000Tokens` | `2,698` | `257,449` | `592.10 MB/s` | `25,376` | `2,016` |
| `PricingLookup/Exact` | `20,876,251` | `29.11` | - | `0` | `0` |
| `PricingLookup/Prefix` | `1,445,570` | `408.6` | - | `0` | `0` |
| `PricingLookup/LongContext` | `1,580,553` | `384.5` | - | `0` | `0` |
| `PricingLookup/Miss` | `1,553,786` | `381.3` | - | `0` | `0` |
| `Guardrails/PIIRedact_Clean_32K` | `7,713` | `80,369` | `414.09 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_FalsePositiveTrigger_32K` | `3,100` | `190,525` | `161.33 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_HeavyPII_4K` | `56,728` | `10,682` | `365.67 MB/s` | `4,096` | `1` |
| `Guardrails/PromptInjection_Clean_32K` | `7,567` | `76,510` | `434.98 MB/s` | `0` | `0` |
| `Guardrails/PromptInjection_MixedCase_32K` | `7,300` | `77,315` | `430.44 MB/s` | `0` | `0` |
| `MemoryCache_Parallel/ExactKey_4K` | `287,874` | `2,263` | `1,810.09 MB/s` | `208` | `4` |
| `MemoryCache_Parallel/Hit100_Parallel` | `3,574,586` | `169.0` | - | `224` | `2` |
| `MemoryCache_Parallel/EvictChurn_Parallel` | `3,861,457` | `168.3` | - | `152` | `1` |
| `KeyStore_LookupAndSpend_Parallel` | `4,456,844` | `134.2` | - | `128` | `2` |
| `RateLimitStore_RPM_TPM_Session_Parallel` | `1,725,985` | `363.9` | - | `90` | `1` |
| `Rerank_DashScopeToBedrock` | `17,852` | `34,380` | `51.37 MB/s` | `25,248` | `303` |
| `MediaJob_OpenAIToVertex` | `213,374` | `2,637` | `41.34 MB/s` | `1,608` | `26` |
| `Gateway_FullControlPlane/BarePassthrough` | `21,922` | `28,099` | - | `12,469` | `147` |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `131,836` | `5,254` | - | `5,935` | `42` |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `14,944` | `42,750` | - | `16,509` | `170` |
| `Gateway_FullControlPlane/PrometheusScrape` | `33,238` | `17,980` | - | `21,680` | `135` |

---

## 5. Core Protocol & Context-Window Scaling (`32K` to `2M` Tokens)

### 5.1 Gateway, Sniffing & 1,000-Token Stream (`-benchtime 500ms`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkPassthrough` | `25,703` | - | `11,200` | `135` |
| `BenchmarkTranslate` | `32,425` | - | `15,260` | `157` |
| `BenchmarkSniff_AllProtocols_Large/chat` | `66,886` | `841.79 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/anthropic` | `71,676` | `844.97 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/gemini` | `59,516` | `674.98 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/responses` | `90,352` | `965.54 MB/s` | `80` | `1` |
| `BenchmarkTranslateStream_1000Tokens/anthropic->chat` | `377,317` | `323.11 MB/s` | `9,555` | `1,015` |
| `BenchmarkTranslateStream_1000Tokens/chat->anthropic` (isolated rerun) | `658,464` | `172.27 MB/s` | `10,594` | `1,020` |

### 5.2 Model Peek & Passthrough (`context_perf_test.go`, `-benchtime 500ms`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkContext_PeekModel/128K_First` | `103.4` | `5,348,992.03 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/128K_Last` | `6,535` | `84,643.74 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_First` | `54.01` | `81,599,078.26 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_Last` | `4,292` | `1,026,911.96 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/2M_Last` | `4,526` | `1,947,027.06 MB/s` | `24` | `1` |
| `BenchmarkContext_Passthrough/32K` | `93,524` | `1,552.12 MB/s` | `194,221` | `139` |
| `BenchmarkContext_Passthrough/128K` | `229,574` | `2,423.97 MB/s` | `604,026` | `141` |
| `BenchmarkContext_Passthrough/200K` | `332,865` | `2,602.35 MB/s` | `915,390` | `142` |
| `BenchmarkContext_Passthrough/1M` | `1,289,063` | `3,421.60 MB/s` | `4,462,776` | `143` |

### 5.3 Cross-Protocol `Parse + Build` (`1M` and `2M` Contexts, `-benchtime 500ms`)

| Context | Directed Edge | Latency (`ms/op`) | Throughput | Memory (`MB/op`) | Allocs/op |
|---|---|---|---|---|---|
| `1M` | `chat->anthropic` | `32.41` | `135.97 MB/s` | `14.62` | `15,766` |
| `1M` | `anthropic->gemini` | `29.41` | `150.29 MB/s` | `14.30` | `16,007` |
| `1M` | `gemini->responses` | `18.56` | `239.29 MB/s` | `13.16` | `16,973` |
| `1M` | `responses->chat` | `28.26` | `157.08 MB/s` | `16.27` | `12,997` |
| `2M` | `chat->anthropic` | `42.15` | `209.08 MB/s` | `29.05` | `29,759` |
| `2M` | `anthropic->gemini` | `50.11` | `176.36 MB/s` | `28.98` | `31,919` |
| `2M` | `gemini->responses` | `36.53` | `243.03 MB/s` | `26.59` | `33,908` |
| `2M` | `responses->chat` | `49.31` | `180.02 MB/s` | `33.85` | `25,940` |

### 5.4 Long Output Streaming (`4K`, `16K`, `64K` Tokens, `-benchtime 500ms`)

| Tokens | Pipeline | Latency (`ms/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `4,000` | `chat->anthropic` | `1.23` | `166.21 MB/s` | `23,762` | `4,019` |
| `4,000` | `chat->responses` | `1.61` | `126.93 MB/s` | `361,034` | `4,183` |
| `4,000` | `sniff` | `0.34` | `599.26 MB/s` | `80` | `1` |
| `16,000` | `chat->anthropic` | `5.19` | `157.39 MB/s` | `88,034` | `16,019` |
| `16,000` | `chat->responses` | `6.31` | `129.31 MB/s` | `1,462,475` | `16,192` |
| `16,000` | `sniff` | `1.36` | `601.77 MB/s` | `80` | `1` |
| `64,000` | `chat->anthropic` | `19.38` | `168.45 MB/s` | `344,766` | `64,019` |
| `64,000` | `chat->responses` | `23.85` | `136.84 MB/s` | `5,835,207` | `64,201` |
| `64,000` | `sniff` | `5.42` | `602.46 MB/s` | `80` | `1` |

---

## 6. Realtime Audio & WebSocket Benchmarks (`realtime/bench_test.go`)

Measured with `go test -run '^$' -bench '^Benchmark' -benchmem -benchtime 500ms` inside [realtime](realtime):

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Stream Capacity | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|---|
| `ResamplePCM16_20ms/24kTo16k_Raw` | `579,630` | `1,102` | `871.51 MB/s` | `18,156 streams/core` | `640` | `1` |
| `ResamplePCM16_20ms/16kTo24k_Raw` | `380,480` | `1,659` | `385.87 MB/s` | `12,058 streams/core` | `1,024` | `1` |
| `ResamplePCM16_20ms/24kTo16k_Base64` | `264,644` | `2,366` | `541.00 MB/s` | `8,453 streams/core` | `3,456` | `4` |
| `ResamplePCM16_20ms/16kTo24k_Base64` | `208,404` | `2,934` | `291.73 MB/s` | `6,816 streams/core` | `4,288` | `4` |
| `WSTranslator/OpenAIToGemini_AudioChunk` | `81,405` | `7,115` | `186.50 MB/s` | - | `7,089` | `28` |
| `WSTranslator/GeminiToOpenAI_AudioChunk` | `146,796` | `3,836` | `250.28 MB/s` | - | `2,584` | `19` |
| `WSTranslator/OpenAIToGemini_TextTurn` | `155,196` | `3,865` | `45.28 MB/s` | - | `2,136` | `35` |
| `WSTranslator/SniffRealtimeUsage` | `727,890` | `958.0` | `137.78 MB/s` | - | `200` | `5` |

---

## 7. Concurrency, Verification & Race Stress Gates

- **Full-Stack Control-Plane Stress Gate (`TestStrictBenchmarkGates`, `-race`)**:
  - `800` mixed requests across `16` concurrent workers (`50%` cached `temperature=0`, `25%` translated chat, `25%` SSE stream; `10%` primary HTTP 503 failover to priority-1 secondary) + concurrent `Gateway.Reload()` (`17` reloads) + `17` `/metrics` scrapes:
  - **`1,798.9 req/s`** (`445ms`), `p50=7.428ms`, `p95=17.546ms`, `p99=28.476ms`, `max=36.945ms`, `0` errors, `cacheHits=400`, `primaryCalls=400`, `secondaryFailovers=40`, `spend=$0.156000`, `heapDelta=0.46MiB`, goroutines `5->2`.
- **Full Module Verification After Final Edits (`-race`)**:
  - Root (`github.com/alex179/quadwire`): `go-build-limited test -race -cover -timeout 300s ./...` PASS (`68.469s`, **78.7%** statement coverage).
  - Realtime submodule (`github.com/alex179/quadwire/realtime`): `go-build-limited test -race -cover -count=1 ./...` PASS (`1.043s`, **72.2%** statement coverage).
  - Consumer smoke (`consumer/`): `go-build-limited test -count=1 ./...` PASS (`0.007s`).
  - Standalone CLI (`cmd/quadwire-gw`): `go-build-limited build` PASS (`0` external root dependencies).
