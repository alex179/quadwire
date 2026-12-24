# Notice

quadwire is an independent reimplementation of a multi-protocol model
gateway's architecture, recovered by reverse engineering from a running
reference deployment. No code is copied from the reference; the protocol
seams, the guard order, the concurrency primitives, the behaviour and —
under the reference's MIT license — some comment phrasing were recovered
from it, and the reference notice is retained accordingly.

## Reference

- **yetone/magpie** — github.com/yetone/magpie — MIT License,
  Copyright (c) yetone and magpie contributors.

## Evidence sources

- goroutine dumps, route probes and SSE captures of a live gateway
  (127.0.0.1:3425), taken with the gateway's own observation endpoints
- the shipped binary's pclntab funcname table and build-info
  (`vcs.revision e749ec2f`, clean tree, tags production/packedassets)
- the reference source tree at commit `e2468fb`, diffed against shipped
  `e749ec2f`
- reverse-engineering tooling: **morluto/rea** (REA 7.2.0) — `rea-agents`
  inspect-go-binary, analysis views, release-exposure audit

Per-primitive references in the comments (gateway.go:6240, concurrency.go,
upstream_stall.go, rpm.go, responses_ws.go, affinity.go, key_slots.go,
session_cap.go, codex_socket.go, …) name the reference file each primitive
came from; the reference reports live in the reverse-engineering thread
(gateway, four protocols, request journey).

## License

quadwire itself is MIT, see LICENSE. The reference's MIT notice is retained
here per its license terms.