# REVIEW.md: Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation and concurrency control across four wire
protocols (OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, and
Google Gemini), 11 explicit vendor dialects (`OpenAI`, `Anthropic`, `Gemini`,
`DeepSeek`, `Qwen`, `Doubao`, `MiniMax`, `GLM`, `Kimi`, `Hunyuan`, `StepFun`)
plus `DialectAuto`, non-image multimodal media (`KMedia`: PDF, audio, video,
file), built-in server tools (`web_search`, `code_interpreter`, `file_search`,
`url_context`), OpenAI <-> Gemini embeddings (`embed.go`), streaming non-chat
passthrough, and an isolated WebSocket Realtime/Live submodule
(`github.com/alex179/quadwire/realtime`). Root `go.mod` remains strictly
stdlib-only.

## Verified Gates (v0.3.0)

| Gate | Command | Result |
|---|---|---|
| Root tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS (`46.905s`), 81.2% statement coverage |
| Mesh + perf + context + dialect + media + builtin + embed + passthrough | `go-build-limited test -v -run 'TestMesh\|TestPerf\|TestContextScaleMatrix\|TestDialect\|TestMedia\|TestBuiltin\|TestEmbeddings\|TestNonChat' -timeout 300s .` | PASS (`1.100s`): Request mesh 176/176, Stream/Whole/Parallel-tool meshes 16/16, all 6 v0.3.0 feature suites PASS |
| Realtime submodule (`realtime/`) | `cd realtime && go-build-limited test -race -cover -timeout 300s ./...` | PASS, 73.2% statement coverage |
| Consumer smoke | `cd consumer && go-build-limited test ./...` | PASS |
| Fuzz | `go-build-limited test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 10s .` | PASS (`10.248s`, 111 execs, 104 baseline, 0 crashes) |
| Live E2E (`quadwire-demo` -> DeepSeek) | `quadwire-demo -mode test -upstream https://api.deepseek.com/v1 -upstream-proto responses\|chat -model deepseek-flash` | `responses`: 8/8 PASS + 9/9 FactSink; `chat`: 8/8 PASS + 9/9 FactSink |

## Measured Performance (v0.3.0, linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **18,764.2 req/s** (`17 ms` total), `p50 = 1.19 ms`, `p95 = 3.13 ms`, `p99 = 3.39 ms`, `max = 3.87 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Context-Window Scale Matrix (32K -> 2M tokens, `TestContextScaleMatrix`)**:
  - `1M` (`4.20 MiB`) passthrough: `1.205 ms` (`3,489.0 MB/s`, `4.34 MiB`, **`1.03x`**).
  - `1M` cross-protocol `Parse + Build`: `chat->anthropic` `20.65 ms` (`3.32x`), `anthropic->gemini` `24.82 ms` (`3.24x`), `gemini->responses` `18.86 ms` (`2.96x`), `responses->chat` `24.76 ms` (`3.63x`).
  - `2M` (`8.40 MiB`) passthrough: `2.183 ms` (`3,849.7 MB/s`, `8.53 MiB`, **`1.02x`**).
  - `2M` cross-protocol `Parse + Build`: `chat->anthropic` `40.09 ms` (`27.71 MiB`, **`3.30x`**), `anthropic->gemini` `49.70 ms` (`27.65 MiB`, **`3.28x`**), `gemini->responses` `37.35 ms` (`25.36 MiB`, **`3.00x`**), `responses->chat` `49.77 ms` (`31.84 MiB`, **`3.76x`**).
  - `64K` token long output stream: `chat->anthropic` `43 ms` (`1.49M tok/s`, `4.92 MiB`, `0 KB` retained); `chat->responses` `44 ms` (`1.45M tok/s`, `8.23 MiB`); `sniffer` `8 ms` (`7.57M tok/s`).
  - Concurrent `200K` load (`4x2`): passthrough `2,085.7 req/s` (`p50=2ms`, `7.2 MiB`), translate `214.2 req/s` (`p50=19ms`, `27.7 MiB`).
  - Concurrent `1M` load (`2x2`): passthrough `568.0 req/s` (`p50=4ms`, `17.2 MiB`), translate `43.4 req/s` (`p50=46ms`, `72.9 MiB`).
