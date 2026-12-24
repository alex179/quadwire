# REVIEW.md: Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation, multi-upstream routing/failover, and
concurrency control across four wire protocols (OpenAI Chat Completions,
Anthropic Messages, OpenAI Responses, and Google Gemini), 12 explicit vendor
dialects (`OpenAI`, `Anthropic`, `Gemini`, `DeepSeek`, `Qwen`, `Doubao`,
`MiniMax`, `GLM`, `Kimi`, `Hunyuan`, `StepFun`, `Azure`) plus `DialectAuto`,
non-image multimodal media (`KMedia`: PDF, audio, video, file), built-in server
tools (`web_search`, `code_interpreter`, `file_search`, `url_context`), OpenAI
<-> Gemini embeddings (`embed.go`), streaming non-chat passthrough, rolling
RPM/TPM windows, atomic `Gateway.Stats()`, and an isolated WebSocket
Realtime/Live submodule (`github.com/alex179/quadwire/realtime`). Root `go.mod`
remains strictly stdlib-only.

## Verified Gates (v0.4.0)

| Gate | Command | Result |
|---|---|---|
| Root tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS (`51.863s`), 81.5% statement coverage |
| Mesh + perf + context + v0.3/v0.4 suites | `go-build-limited test -v -run 'TestMesh\|TestPerf\|TestContextScaleMatrix\|TestDialect\|TestMedia\|TestBuiltin\|TestEmbeddings\|TestNonChat\|TestRouter\|TestAzure\|TestTPM\|TestV04' -timeout 300s .` | PASS (`1.084s`): Request mesh 176/176, Stream/Whole/Parallel-tool meshes 16/16, all 6 v0.3.0 & 5 v0.4.0 suites PASS |
| Realtime submodule (`realtime/`) | `cd realtime && go-build-limited test -race -cover -count=1 -timeout 300s ./...` | PASS (`1.017s`), 71.7% statement coverage |
| Consumer smoke | `cd consumer && go-build-limited test -count=1 ./...` | PASS (`0.002s`) |
| Standalone CLI build | `go-build-limited build -o /tmp/quadwire-gw ./cmd/quadwire-gw` | PASS (0 external root deps) |
| Live E2E (`quadwire-demo` -> DeepSeek) | `quadwire-demo -mode test -upstream https://api.deepseek.com/v1 -upstream-proto responses\|chat -model deepseek-flash` | `responses`: 8/8 PASS + 9/9 FactSink; `chat`: 8/8 PASS + 9/9 FactSink |

## Measured Performance (v0.4.0, linux/arm64, 1 CPU / 1 GiB cgroup)

- **High-concurrency gateway load** (`TestPerfHighConcurrencyLoad`, 32 workers, 320 mixed passthrough + translate requests):
  - **18,409.6 req/s** (`17 ms` total), `p50 = 1.49 ms`, `p95 = 3.45 ms`, `p99 = 3.56 ms`, `max = 3.91 ms`, 0 errors, 0 goroutine leaks.
- **20,000-chunk streaming memory bound** (`TestPerfStreamingMemoryBounded`):
  - **0 KB** retained heap delta for both `TranslateStream` and `usageSniffer`.
- **Sustained `fileSink` burst** (`TestPerfFactWriterSustainedLoad`, 20 writers x 500 records):
  - **10,000 / 10,000** valid NDJSON lines persisted with 0 drops.
- **Context-Window Scale Matrix (32K -> 2M tokens, `TestContextScaleMatrix`)**:
  - `1M` (`4.20 MiB`) passthrough: `1.224 ms` (`3,434.9 MB/s`, `4.34 MiB`, **`1.03x`**).
  - `1M` cross-protocol `Parse + Build`: `chat->anthropic` `20.28 ms` (`3.32x`), `anthropic->gemini` `24.19 ms` (`3.24x`), `gemini->responses` `18.88 ms` (`2.96x`), `responses->chat` `22.00 ms` (`3.63x`).
  - `2M` (`8.40 MiB`) passthrough: `2.995 ms` (`2,806.6 MB/s`, `8.53 MiB`, **`1.02x`**).
  - `2M` cross-protocol `Parse + Build`: `chat->anthropic` `39.47 ms` (`27.71 MiB`, **`3.30x`**), `anthropic->gemini` `49.96 ms` (`27.65 MiB`, **`3.28x`**), `gemini->responses` `37.35 ms` (`25.36 MiB`, **`3.00x`**), `responses->chat` `49.16 ms` (`31.84 MiB`, **`3.76x`**).
  - `64K` token long output stream: `chat->anthropic` `40 ms` (`1.59M tok/s`, `4.92 MiB`, `0 KB` retained); `chat->responses` `47 ms` (`1.36M tok/s`, `8.23 MiB`); `sniffer` `9 ms` (`7.12M tok/s`).
  - Concurrent `200K` load (`4x2`): passthrough `1,996.1 req/s` (`p50=2ms`, `7.2 MiB`), translate `197.5 req/s` (`p50=20ms`, `27.7 MiB`).
  - Concurrent `1M` load (`2x2`): passthrough `610.8 req/s` (`p50=3ms`, `17.2 MiB`), translate `41.8 req/s` (`p50=46ms`, `73.0 MiB`).
