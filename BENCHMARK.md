# Quadwire Performance Benchmark Report (`v0.7.0` Zero-Alloc Pull Parsing & Streaming)

This report documents the strict microbenchmarks, cross-protocol context-window scaling tests (`32K` to `2M` tokens), real-time audio resampling benchmarks, and concurrent `-race` stress gates executed on `github.com/alex179/quadwire` (`v0.7.0` after zero-alloc streaming `Delta.rawJSON`, single-pass `jsonCur` pull parsing, zero-reflection `DecodeWhole`/`EncodeWhole`/rerank codecs, raw cache pre-filtering, first-byte guardrail matching, and `90%+` test coverage).

---

## 1. Environment & Reproduction

- **OS / Arch**: `linux/arm64` (inside Docker `go-build-limited` cgroup)
- **Resource Envelope**: `1 CPU`, `1 GiB RAM`, `0 swap`, `128 PIDs`, `--network none`
- **Toolchain / Deps**: Go 1.26, root `go.mod` strictly stdlib-only (`0` external `require` lines)
- **Test Coverage (`-race`)**:
  - Root (`github.com/alex179/quadwire`): **`90.0%` of statements** (up from `78.7%`)
  - Realtime (`github.com/alex179/quadwire/realtime`): **`92.4%` of statements** (up from `72.2%`)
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

- **Zero-Alloc SSE Delta Streaming (`BenchmarkContext_LongOutput/64000_tok/chat->anthropic`)**: **`16.40 ms/op`** (`198.99 MB/s`, `3,429 B/op`, `19 allocs/op`) vs `441e487` (`19.38 ms/op`, `344,766 B/op`, `64,019 allocs/op`): **-99.97% allocations** and **-99.0% heap bytes** (~**3.90M tok/s**).
- **Zero-Alloc 1,000-Token Stream (`TranslateStream_1000Tokens`)**:
  - `anthropic->chat`: **`309,762 ns/op`** (`393.57 MB/s`, `1,552 B/op`, `14 allocs/op` vs `441e487` `1,015 allocs/op`, `-98.6% allocs`).
  - `chat->anthropic`: **`390,137 ns/op`** (`290.76 MB/s`, `2,652 B/op`, `19 allocs/op` vs `441e487` `658,464 ns/op`, **1.69x faster**, `-98.1% allocs`).
- **1M / 2M Context Single-Pass `jsonCur` Parse + Build (`BenchmarkContext_ParseBuild_AllEdges`)**:
  - `1M/chat->anthropic`: **`14.82 ms/op`** (`297.36 MB/s`, vs `441e487` `32.41 ms`: **2.19x faster**).
  - `1M/anthropic->gemini`: **`15.21 ms/op`** (`290.61 MB/s`, vs `441e487` `29.41 ms`: **1.93x faster**).
  - `1M/responses->chat`: **`14.58 ms/op`** (`304.41 MB/s`, vs `441e487` `28.26 ms`: **1.94x faster**).
  - `2M/responses->chat`: **`28.27 ms/op`** (`314.00 MB/s`, vs `441e487` `49.31 ms`: **1.74x faster**).
- **Single-Pass Guardrail Filter (`PromptInjection_Clean_32K` / `MixedCase_32K`)**: **`20,991 ns/op`** (`1,585.44 MB/s`, `0 B/op`) and **`25,346 ns/op`** (`1,313.01 MB/s`, `0 B/op`) vs `441e487` (`76,510` / `77,315 ns/op`): **3.05x-3.64x faster**.
- **Zero-Reflection Rerank Translation (`Rerank_DashScopeToBedrock`)**: **`10,446 ns/op`** (`169.06 MB/s`, `13,792 B/op`, `33 allocs/op`) vs `441e487` (`34,380 ns/op`, `25,248 B/op`, `303 allocs/op`): **3.29x faster, -89.1% allocs**.
- **Direct Byte-Append Prometheus (`PrometheusScrape`)**: **`8,472 ns/op`** (`18,472 B/op`, `21 allocs/op`) vs `441e487` (`17,980 ns/op`, `21,680 B/op`, `135 allocs/op`): **2.12x faster, -84.4% allocs**.
- **Sustained `-race` Stress Gate (`TestStrictBenchmarkGates`, 800 mixed requests + 10% 503 failover + concurrent `Reload()` + `/metrics` scrapes)**: **`2,367.2 req/s`** (`338 ms`), `p50=5.53ms`, `p95=12.348ms`, `p99=17.279ms`, `0` errors, `0.36 MiB` heap delta (up from `1,798.9 req/s`).

---

## 3. Before / After Hot-Path Optimization Audit

Combining zero-alloc `Delta.rawJSON` streaming, single-pass `jsonCur` pull parsing across all JSON wire codecs, raw cache key pre-filtering, fixed-order SigV4 canonical headers, first-byte guardrail dispatch, and byte-append Prometheus serialization (measured with `-benchtime 500ms` under 1 CPU / 1 GiB cgroup):

| Benchmark | Original Baseline | `441e487` Baseline | Current Measurement | Gain vs Original / Prior |
|---|---|---|---|---|
| `RateLimitStore_RPM_TPM_Session_Parallel` | `487,242,049 ns/op` | `363.9 ns/op`, `90 B/op` | `407.4 ns/op`, `105 B/op`, `1 allocs/op` | ~1.2M x vs original |
| `RouterSelect/Parallel` | `5,713 ns/op` | `462.5 ns/op` | `539.0 ns/op`, `128 B/op`, `1 allocs/op` | **10.6x vs original** |
| `PromptInjection_Clean_32K` | `~76,510 ns/op` | `76,510 ns/op`, `0 B/op` | `20,991 ns/op`, `0 B/op`, `0 allocs/op` | **3.64x faster** ([middleware.go](middleware.go)) |
| `PromptInjection_MixedCase_32K` | `~77,315 ns/op` | `77,315 ns/op`, `0 B/op` | `25,346 ns/op`, `0 B/op`, `0 allocs/op` | **3.05x faster** ([middleware.go](middleware.go)) |
| `Rerank_DashScopeToBedrock` | `~34,380 ns/op` | `34,380 ns/op`, `303 allocs/op` | `10,446 ns/op`, `13,792 B/op`, `33 allocs/op` | **3.29x faster, -89.1% allocs** ([rerank.go](rerank.go)) |
| `PrometheusScrape` | `~17,980 ns/op` | `17,980 ns/op`, `135 allocs/op` | `8,472 ns/op`, `18,472 B/op`, `21 allocs/op` | **2.12x faster, -84.4% allocs** ([metrics.go](metrics.go)) |
| `Context_ParseBuild_AllEdges/1M/chat->anthropic` | - | `32.41 ms/op` | `14.82 ms/op` (`297.36 MB/s`) | **2.19x faster** ([chatwire.go](chatwire.go)) |
| `Context_ParseBuild_AllEdges/1M/anthropic->gemini` | - | `29.41 ms/op` | `15.21 ms/op` (`290.61 MB/s`) | **1.93x faster** ([anthropicwire.go](anthropicwire.go)) |
| `Context_ParseBuild_AllEdges/1M/responses->chat` | - | `28.26 ms/op` | `14.58 ms/op` (`304.41 MB/s`) | **1.94x faster** ([responseswire.go](responseswire.go)) |
| `TranslateStream_1000Tokens/anthropic->chat` | `1,133,083 ns/op` | `377,317 ns/op`, `1,015 allocs/op` | `309,762 ns/op`, `1,552 B/op`, `14 allocs/op` | **3.66x vs original, -98.6% allocs** |
| `TranslateStream_1000Tokens/chat->anthropic` | - | `658,464 ns/op`, `1,020 allocs/op` | `390,137 ns/op`, `2,652 B/op`, `19 allocs/op` | **1.69x vs prior, -98.1% allocs** |
| `Context_LongOutput/64000_tok/chat->anthropic` | `46.21 ms/op` | `19.38 ms/op`, `64,019 allocs/op` | `16.40 ms/op`, `3,429 B/op`, `19 allocs/op` | **2.82x vs original, -99.97% allocs** |
| `BedrockSigV4` (4 KB body) | - | `7,187 ns/op`, `5,896 B/op`, `65 allocs/op` | `6,054 ns/op`, `3,664 B/op`, `45 allocs/op` | **1.19x faster, -37.9% memory** ([bedrock.go](bedrock.go)) |
| `FullStack_CacheHit` | `9,089 ns/op` | `5,254 ns/op`, `5,935 B/op`, `42 allocs/op` | `4,464 ns/op`, `3,238 B/op`, `35 allocs/op` | **2.04x vs original, -45.4% memory** |

---

## 4. Control Plane, Cloud Native & Routing Microbenchmarks (`strict_bench_test.go`)

Exact measurements from `go test -run '^$' -bench '^BenchmarkStrict_' -benchmem -benchtime 500ms`:

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `RewriteJSONModel/32K` | `194,373` | `3,327` | `9,850.15 MB/s` | `40,981` | `3` |
| `RewriteJSONModel/200K` | `31,304` | `18,976` | `10,792.36 MB/s` | `213,013` | `3` |
| `RewriteJSONModel/1M` | `3,147` | `173,301` | `6,050.60 MB/s` | `1,056,791` | `3` |
| `RewriteJSONModel/2M` | `4,201` | `212,871` | `9,851.76 MB/s` | `2,105,368` | `3` |
| `RouterSelect/Serial` | `1,240,656` | `476.4` | - | `128` | `1` |
| `RouterSelect/Parallel` | `1,000,000` | `539.0` | - | `128` | `1` |
| `BedrockSigV4` (4 KB body) | `102,594` | `6,054` | `676.58 MB/s` | `3,664` | `45` |
| `BedrockEventStream_1000Tokens` | `2,140` | `334,947` | `455.10 MB/s` | `17,408` | `1,016` |
| `PricingLookup/Exact` | `17,456,216` | `37.21` | - | `0` | `0` |
| `PricingLookup/Prefix` | `1,466,218` | `434.3` | - | `0` | `0` |
| `PricingLookup/LongContext` | `1,451,314` | `401.8` | - | `0` | `0` |
| `PricingLookup/Miss` | `1,626,429` | `394.0` | - | `0` | `0` |
| `Guardrails/PIIRedact_Clean_32K` | `10,000` | `56,092` | `593.31 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_FalsePositiveTrigger_32K` | `3,831` | `179,950` | `170.81 MB/s` | `0` | `0` |
| `Guardrails/PIIRedact_HeavyPII_4K` | `53,793` | `11,536` | `338.60 MB/s` | `4,096` | `1` |
| `Guardrails/PromptInjection_Clean_32K` | `29,559` | `20,991` | `1,585.44 MB/s` | `0` | `0` |
| `Guardrails/PromptInjection_MixedCase_32K` | `23,463` | `25,346` | `1,313.01 MB/s` | `0` | `0` |
| `MemoryCache_Parallel/ExactKey_4K` | `207,802` | `2,555` | `1,603.07 MB/s` | `208` | `4` |
| `MemoryCache_Parallel/Hit100_Parallel` | `2,472,686` | `287.5` | - | `224` | `2` |
| `MemoryCache_Parallel/EvictChurn_Parallel` | `2,465,696` | `214.8` | - | `152` | `1` |
| `KeyStore_LookupAndSpend_Parallel` | `3,114,964` | `205.6` | - | `128` | `2` |
| `RateLimitStore_RPM_TPM_Session_Parallel` | `1,373,696` | `407.4` | - | `105` | `1` |
| `Rerank_DashScopeToBedrock` | `56,605` | `10,446` | `169.06 MB/s` | `13,792` | `33` |
| `MediaJob_OpenAIToVertex` | `179,088` | `3,223` | `33.82 MB/s` | `1,608` | `26` |
| `Gateway_FullControlPlane/BarePassthrough` | `21,067` | `28,414` | - | `11,541` | `141` |
| `Gateway_FullControlPlane/FullStack_CacheHit` | `159,836` | `4,464` | - | `3,238` | `35` |
| `Gateway_FullControlPlane/FullStack_CacheMiss_Translate` | `14,070` | `41,332` | - | `14,289` | `160` |
| `Gateway_FullControlPlane/PrometheusScrape` | `66,698` | `8,472` | - | `18,472` | `21` |

---

## 5. Core Protocol & Context-Window Scaling (`32K` to `2M` Tokens)

### 5.1 Gateway, Sniffing & 1,000-Token Stream (`-benchtime 500ms`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkPassthrough` | `26,300` | - | `10,560` | `134` |
| `BenchmarkTranslate` | `29,219` | - | `13,991` | `155` |
| `BenchmarkSniff_AllProtocols_Large/chat` | `61,316` | `918.26 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/anthropic` | `73,404` | `825.08 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/gemini` | `55,919` | `718.40 MB/s` | `80` | `1` |
| `BenchmarkSniff_AllProtocols_Large/responses` | `94,882` | `919.44 MB/s` | `80` | `1` |
| `BenchmarkTranslateStream_1000Tokens/anthropic->chat` | `309,762` | `393.57 MB/s` | `1,552` | `14` |
| `BenchmarkTranslateStream_1000Tokens/chat->anthropic` | `390,137` | `290.76 MB/s` | `2,652` | `19` |

### 5.2 Model Peek & Passthrough (`context_perf_test.go`, `-benchtime 500ms`)

| Benchmark | Latency (`ns/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|
| `BenchmarkContext_PeekModel/128K_First` | `47.31` | `11,691,795.11 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/128K_Last` | `4,476` | `123,585.32 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_First` | `50.78` | `86,784,009.74 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/1M_Last` | `5,060` | `870,983.46 MB/s` | `24` | `1` |
| `BenchmarkContext_PeekModel/2M_Last` | `4,135` | `2,131,561.22 MB/s` | `24` | `1` |
| `BenchmarkContext_Passthrough/32K` | `67,404` | `2,153.59 MB/s` | `46,718` | `138` |
| `BenchmarkContext_Passthrough/128K` | `142,651` | `3,901.01 MB/s` | `46,857` | `138` |
| `BenchmarkContext_Passthrough/200K` | `205,829` | `4,208.50 MB/s` | `47,025` | `138` |
| `BenchmarkContext_Passthrough/1M` | `1,314,785` | `3,354.66 MB/s` | `4,471,253` | `148` |

### 5.3 Cross-Protocol `Parse + Build` (`1M` and `2M` Contexts, `-benchtime 500ms`)

| Context | Directed Edge | Latency (`ms/op`) | Throughput | Memory (`MB/op`) | Allocs/op |
|---|---|---|---|---|---|
| `1M` | `chat->anthropic` | `14.82` | `297.36 MB/s` | `11.22` | `15,959` |
| `1M` | `anthropic->gemini` | `15.21` | `290.61 MB/s` | `11.61` | `17,974` |
| `1M` | `gemini->responses` | `17.37` | `255.57 MB/s` | `13.82` | `17,941` |
| `1M` | `responses->chat` | `14.58` | `304.41 MB/s` | `11.89` | `16,956` |
| `2M` | `chat->anthropic` | `29.58` | `297.96 MB/s` | `22.42` | `31,880` |
| `2M` | `anthropic->gemini` | `31.55` | `280.13 MB/s` | `23.19` | `35,893` |
| `2M` | `gemini->responses` | `33.17` | `267.70 MB/s` | `27.63` | `35,851` |
| `2M` | `responses->chat` | `28.27` | `314.00 MB/s` | `23.76` | `33,871` |

### 5.4 Long Output Streaming (`4K`, `16K`, `64K` Tokens, `-benchtime 500ms`)

| Tokens | Pipeline | Latency (`ms/op`) | Throughput | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|
| `4,000` | `chat->anthropic` | `1.07` | `191.12 MB/s` | `2,466` | `19` |
| `4,000` | `chat->responses` | `1.40` | `146.19 MB/s` | `339,721` | `183` |
| `4,000` | `sniff` | `0.37` | `549.92 MB/s` | `80` | `1` |
| `16,000` | `chat->anthropic` | `4.23` | `192.96 MB/s` | `2,652` | `19` |
| `16,000` | `chat->responses` | `6.11` | `133.52 MB/s` | `1,377,119` | `192` |
| `16,000` | `sniff` | `1.40` | `583.15 MB/s` | `80` | `1` |
| `64,000` | `chat->anthropic` | `16.40` | `198.99 MB/s` | `3,429` | `19` |
| `64,000` | `chat->responses` | `21.98` | `148.50 MB/s` | `5,492,437` | `200` |
| `64,000` | `sniff` | `5.52` | `591.04 MB/s` | `80` | `1` |

---

## 6. Realtime Audio & WebSocket Benchmarks (`realtime/bench_test.go`)

Measured with `go test -run '^$' -bench '^Benchmark' -benchmem -benchtime 500ms` inside [realtime](realtime):

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Stream Capacity | Memory (`B/op`) | Allocs/op |
|---|---|---|---|---|---|---|
| `ResamplePCM16_20ms/24kTo16k_Raw` | `479,988` | `1,366` | `702.66 MB/s` | `14,639 streams/core` | `640` | `1` |
| `ResamplePCM16_20ms/16kTo24k_Raw` | `299,408` | `1,975` | `324.12 MB/s` | `10,129 streams/core` | `1,024` | `1` |
| `ResamplePCM16_20ms/24kTo16k_Base64` | `201,175` | `2,978` | `429.87 MB/s` | `6,717 streams/core` | `3,456` | `4` |
| `ResamplePCM16_20ms/16kTo24k_Base64` | `161,541` | `3,707` | `230.94 MB/s` | `5,396 streams/core` | `4,288` | `4` |
| `WSTranslator/OpenAIToGemini_AudioChunk` | `86,059` | `6,853` | `193.65 MB/s` | - | `7,224` | `9` |
| `WSTranslator/GeminiToOpenAI_AudioChunk` | `101,077` | `5,519` | `173.93 MB/s` | - | `1,944` | `3` |
| `WSTranslator/OpenAIToGemini_TextTurn` | `113,734` | `5,201` | `33.65 MB/s` | - | `2,136` | `35` |
| `WSTranslator/SniffRealtimeUsage` | `507,336` | `1,358` | `97.23 MB/s` | - | `200` | `5` |

---

## 7. Concurrency, Verification & Race Stress Gates

- **Full-Stack Control-Plane Stress Gate (`TestStrictBenchmarkGates`, `-race`)**:
  - `800` mixed requests across `16` concurrent workers (`50%` cached `temperature=0`, `25%` translated chat, `25%` SSE stream; `10%` primary HTTP 503 failover to priority-1 secondary) + concurrent `Gateway.Reload()` (`13` reloads) + `13` `/metrics` scrapes:
  - **`2,367.2 req/s`** (`338ms`), `p50=5.53ms`, `p95=12.348ms`, `p99=17.279ms`, `max=22.024ms`, `0` errors, `cacheHits=400`, `primaryCalls=400`, `secondaryFailovers=40`, `spend=$0.156000`, `heapDelta=0.36MiB`, goroutines `5->2`.
- **Full Module Verification After Final Edits (`-race`)**:
  - Root (`github.com/alex179/quadwire`): `go-build-limited test -race -cover -timeout 300s ./...` PASS (`73.204s`, **90.0%** statement coverage).
  - Realtime submodule (`github.com/alex179/quadwire/realtime`): `go-build-limited test -race -cover -count=1 ./...` PASS (`1.030s`, **92.4%** statement coverage).
  - Consumer smoke (`consumer/`): `go-build-limited test -count=1 ./...` PASS (`0.003s`).
  - Standalone CLI (`cmd/quadwire-gw`): `go-build-limited build` PASS (`0` external root dependencies).
