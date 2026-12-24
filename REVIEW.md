# REVIEW.md — Quadwire Architecture & Verification Summary

## Overview

`quadwire` (`github.com/alex179/quadwire`) is a zero-dependency Go SDK for
multi-protocol LLM gateway translation and concurrency control across four wire
protocols: OpenAI Chat Completions, Anthropic Messages, OpenAI Responses, and
Google Gemini.

## Architecture

```
client -> guards -> route -> serve -> attempt -> transport -> upstream
             |                         |          |- rpm window (60s+1s)
             |                         |          |- stall guard (90s)
             |                         |          |- socket shun
             |                         |          `- round-tripper
             |                         |- passthrough: streamed copy + line sniff
             |                         `- translate: parse -> IR -> build,
             |                                      incremental decode -> encode
             `- sessions / slots / held gates
                                       `-> fact writer (affinity / NDJSON / ring)
```

## Public API Surface

| Symbol | Purpose |
|---|---|
| `Options` / `NewGateway` | Runtime configuration (`BaseURL`, `UpstreamProto`, `UpstreamAPIKey`, `ProviderName`, `MaxBodyBytes`, `RT`, `FactSink`, `DataDir`, `KeyConcurrency`, `MaxSessions`, `RPMWindows`, `Stall`, `ShunTick`) |
| `(*Gateway).Handler` / `ServeHTTP` / `Close` | Pre-built HTTP handler chain and graceful shutdown |
| `FactSink` / `Record` | Request telemetry interface |
| `Parse` / `Build` | Wire request <-> `*Request` (IR) |
| `DecodeStream` / `EncodeStream` / `TranslateStream` | Wire SSE <-> `[]Delta` and incremental cross-protocol streaming |
| `DecodeWhole` / `EncodeWhole` | Whole wire reply <-> `*Resp` |
| `Sniff` | Incremental line-level usage extraction |
| `PChat`, `PAnthropic`, `PGemini`, `PResponses`, `ProtoOfPath` | Protocol identifiers |

## Verified Gates

| Gate | Command | Result |
|---|---|---|
| Tests + race + cover | `go-build-limited test -race -cover -timeout 300s ./...` | PASS, 76.0% statement coverage |
| Race repeat | `go-build-limited test -race -count 3 -timeout 300s ./...` | PASS |
| Consumer smoke | `cd consumer && go-build-limited test ./...` | PASS |
| Fuzz | `go-build-limited test -run '^$' -fuzz FuzzParseRoundtrip -fuzztime 5s .` | PASS (33,090 execs, 0 crashes) |
| Benchmarks | `go-build-limited test -run '^$' -bench . -benchtime 100x .` | Passthrough 107.9µs, Translate 119.5µs, ParseBuild 10.5µs, Sniff 1.75µs, SniffLarge 26.2µs (7 allocs) |
