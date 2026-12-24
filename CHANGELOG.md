# Changelog

## v0.1.1 — 2026-12-24

- LICENSE copyright holder: quadwire contributors, not the pre-rename
  product name (the rename's file globs missed the extension-less
  LICENSE). A module proxy caches a version's zip immutably, so the fix
  ships as a new version string rather than a moved tag.

## v0.1.0 — 2026-12-24

First open-source release.

- Four wire protocols (Chat Completions, Messages, Responses, Gemini) over
  one IR: Parse / Build / DecodeStream / EncodeStream / DecodeWhole /
  EncodeWhole / Sniff, six stages each.
- Concurrency runtime recovered from yetone/magpie: ten-guard chain, FIFO
  key slots, session caps, rolling 60s+1s RPM windows, 90s stall guard with
  GetBody resend, socket shun, v4 retry, WebSocket session pump over an
  unbuffered channel, three-rhythm fact writer (coalesced affinity, ~180s
  batch, inner-ring log).
- Mesh: one canonical request through all 16 directed edges × 5 features,
  80 checks.
- 34 tests plus 4 examples; race-clean under `go test -race -count 3`;
  coverage 71.3%.
- Fuzz gate FuzzParseRoundtrip (8 seeds, four protocols × parse/build/
  reparse + four sniffs per input; no crashes) and a bench suite:
  passthrough 117µs/op (httptest overhead dominated), translate 4.7µs,
  parse+build 11.2µs, sniff 2.2µs.
- External consumer smoke module under consumer/ (replace => ..): an
  outside module compiling and running the gateway, the sink and the
  protocol surface through the public API only. Options.RT is an
  http.RoundTripper; the go directive is 1.26.
- Recovered from the live gateway (goroutine dumps of 127.0.0.1:3425, the
  shipped binary's pclntab, source tree e2468fb / shipped e749ec2f). See
  doc.go for the evidence ledger.