# REVIEW.md: Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation and concurrency control across four wire
protocols: OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, and
Google Gemini.

## Verified Gates

| Gate | Command | Result |
|---|---|---|
| Tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS, 84.6% statement coverage |
| Mesh + perf + context + Phase 4 regression (non-race) | `go-build-limited test -v -run 'TestMesh\|TestPerf\|TestContextScaleMatrix\|TestUnwrapSingleResultJSON\|TestDirectBuildEdgeCases' -timeout 300s .` | Request mesh 176/176, Stream mesh 16/16, Parallel tool stream mesh 16/16, Whole mesh 16/16, all context, alloc & regression checks green |
| Race repeat | `go-build-limited test -race -count 2 -timeout 300s ./...` | PASS (42.320s) |
| Consumer smoke | `cd consumer && go-build-limited test ./...` | PASS (0.002s) |
| Fuzz | `go-build-limited test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 10s .` | PASS (111,038 execs, 0 crashes) |

## Measured Performance (linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **10,611.4 req/s** (`30 ms` total), `p50 = 2.91 ms`, `p95 = 5.22 ms`, `p99 = 5.81 ms`, `max = 5.99 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Context-Window Scale Matrix (32K -> 2M tokens, `TestContextScaleMatrix`)**:
  - `peekModel`: `1M` head `250.0 ns/op`, `1M` tail `4.13 µs/op`, `2M` tail `5.33 µs/op` (`24 B/op`, `1 alloc`).
  - `1M` (`4.20 MiB`) passthrough: `1.42 ms` (`2,955.3 MB/s`, `4.36 MiB`, **`1.04x`**).
  - `1M` cross-protocol `Parse + Build`: `chat->anthropic` `19.99 ms` (`3.12x`), `anthropic->gemini` `23.47 ms` (`3.16x`), `gemini->responses` `17.12 ms` (`2.91x`), `responses->chat` `25.07 ms` (`3.57x`).
  - `2M` (`8.40 MiB`) passthrough: `4.22 ms` (`1,990.0 MB/s`, `8.55 MiB`, **`1.02x`**).
  - `2M` cross-protocol `Parse + Build`: `chat->anthropic` `39.29 ms` (`27.01 MiB`, **`3.21x`**), `anthropic->gemini` `50.73 ms` (`26.98 MiB`, **`3.20x`**), `gemini->responses` `35.82 ms` (`24.87 MiB`, **`2.94x`**), `responses->chat` `49.25 ms` (`31.35 MiB`, **`3.70x`**).
  - `64K` token long output stream: `chat->anthropic` `45 ms` (`1.44M tok/s`, `4.92 MiB`, `0 KB` retained; Bench: `37.6 ms`, `1.03 MB/op`, `64,030 allocs` = `1.00 alloc/token`); `chat->responses` `49 ms` (`1.30M tok/s`, `8.23 MiB`); `sniffer` `9 ms` (`7.27M tok/s`; Bench: `5.82 ms`, `308 B/op`, `6 allocs`).
  - Concurrent `200K` load (`4x2`): passthrough `2,081.9 req/s` (`p50=2ms`, `7.2 MiB`), translate `207.5 req/s` (`p50=19ms`, `27.5 MiB`).
  - Concurrent `1M` load (`2x2`): passthrough `548.0 req/s` (`p50=4ms`, `17.2 MiB`), translate `42.7 req/s` (`p50=49ms`, `69.7 MiB`).
- **Focused Benchmarks** (`go-build-limited test -run '^$' -bench 'BenchmarkContext_|BenchmarkTranslateStream_1000Tokens' -benchtime 5x .`):
  - `BenchmarkTranslateStream_1000Tokens`: `chat->anthropic` `959.9 µs/op` (`22.6 KB/op`, `1,080 allocs`), `anthropic->chat` `816.7 µs/op` (`149.3 MB/s`, `2,078 allocs`)
  - `BenchmarkContext_Passthrough/1M`: `1.60 ms/op` (`2,757.9 MB/s`, `4.50 MB/op`, `214 allocs`)
  - `BenchmarkContext_ParseBuild_AllEdges/1M`: `chat->anthropic` `20.5 ms` (`13.8 MB`), `anthropic->gemini` `25.7 ms` (`14.0 MB`), `gemini->responses` `19.8 ms` (`12.9 MB`), `responses->chat` `32.5 ms` (`15.8 MB`)
  - `BenchmarkContext_ParseBuild_AllEdges/2M`: `chat->anthropic` `42.6 ms` (`28.3 MB`), `gemini->responses` `52.8 ms` (`26.1 MB`), `responses->chat` `50.7 ms` (`32.9 MB`), `anthropic->gemini` (`28.3 MB`).
