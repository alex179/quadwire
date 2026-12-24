# REVIEW.md: Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation and concurrency control across four wire
protocols: OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, and
Google Gemini.

## Verified Gates

| Gate | Command | Result |
|---|---|---|
| Tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS, 85.9% statement coverage |
| Mesh + perf + context + Phase 3 regression (non-race) | `go-build-limited test -v -run 'TestMesh\|TestPerf\|TestContextScaleMatrix\|TestInterleavedParallelToolCalls\|TestAnthropicToolResultWithImage\|TestPeekModelTailAndMiddle\|TestUpstreamAPIKeyDoesNotLeakClientAuth\|TestClientDisconnectStopsPassthroughDrain\|TestNoRetryAfterUpstream200DecodeError\|TestKeySlotGateQueueNoSliceLeak\|TestRPMRefusedReachable' -timeout 300s .` | Request mesh 176/176, Stream mesh 16/16, Parallel tool stream mesh 16/16, Whole mesh 16/16, all context, alloc & regression checks green |
| Race repeat | `go-build-limited test -race -count 2 -timeout 300s ./...` | PASS (51.752s) |
| Consumer smoke | `cd consumer && go-build-limited test ./...` | PASS (0.005s) |
| Fuzz | `go-build-limited test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 5s .` | PASS (50,504 execs, 0 crashes) |

## Measured Performance (linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **9,361.7 req/s** (`34 ms` total), `p50 = 3.46 ms`, `p95 = 5.04 ms`, `p99 = 7.41 ms`, `max = 8.33 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Context-Window Scale Matrix (32K -> 2M tokens, `TestContextScaleMatrix`)**:
  - `peekModel` tail lookup: `4.71 µs` on `2M` (`Bench`: `4.10 µs/op`, 1 alloc), `5.96 µs` on `1M` (`Bench`: `4.12 µs/op`, 1 alloc), `208.4 ns/op` on `1M` head.
  - `1M` (`4.20 MiB`) passthrough: `2.36 ms` (`1,779.3 MB/s`, `3.04x` alloc); `chat->anthropic`: `20.57 ms` (`17.00 MiB`, `4.04x`); `gemini->responses`: `24.22 ms` (`19.68 MiB`, `4.65x`).
  - `2M` (`8.40 MiB`) passthrough: `8.33 ms` (`1,009.4 MB/s`, `3.02x` alloc); `chat->anthropic`: `43.30 ms` (`33.83 MiB`, `4.03x`); `gemini->responses`: `51.94 ms` (`39.54 MiB`, `4.67x`).
  - `64K` token long output stream: `chat->anthropic` `46 ms` (`1.39M tok/s`, `0 KB` retained); `chat->responses` `49 ms` (`1.30M tok/s`); `sniffer` `9 ms` (`7.22M tok/s`).
  - Concurrent `200K` load (`4x2`): passthrough `1,178.1 req/s` (`p50=3ms`), translate `180.2 req/s` (`p50=20ms`).
  - Concurrent `1M` load (`2x2`): passthrough `351.7 req/s` (`p50=6ms`), translate `37.4 req/s` (`p50=59ms`).
- **Focused Benchmarks** (`go-build-limited test -run '^$' -bench ... -benchtime 5x .`):
  - `BenchmarkTranslateStream`: `164.4-184.2 µs/op` (`127.1-233.5 MB/s`), `286-712 allocs/op`
  - `BenchmarkTranslateStream_1000Tokens`: `chat->anthropic` `813.1 µs/op` (`139.5 MB/s`), `anthropic->chat` `836.8 µs/op` (`145.7 MB/s`)
  - `BenchmarkSniff_AllProtocols_Large` (500 SSE chunks): `63.3-155.5 µs/op` (`561.0-890.0 MB/s`), **4-8 allocs/op**
  - `BenchmarkContext_ParseBuild`: `2M/chat->anthropic` `47.3 ms/op` (`43.8 MiB`, `51,682 allocs`); `2M/chat->responses` `77.5 ms/op` (`58.8 MiB`, `47,712 allocs`)
  - `BenchmarkConcurrencyParallel` (`-benchtime 5x`): `rpmWindow` `850.0 ns/op` (`1 alloc`), `keySlotGate` `2.85 µs/op`, `lanes` `3.93 µs/op`, `sessionCap` `7.17 µs/op`, `fileSinkRecord` `18.88 µs/op`.
