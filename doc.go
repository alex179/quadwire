// Package quadwire is an open-source reference SDK for a multi-protocol
// model gateway: four wire protocols over one middle representation, plus
// the concurrency runtime that carries a request through guards, slots,
// rate windows, stalls, sockets and a fact writer.
//
// It is a reverse-engineered reference implementation. The protocol layer
// and the concurrency architecture were recovered from the live
// yetone/magpie gateway — goroutine dumps of 127.0.0.1:3425, the shipped
// binary's pclntab funcname table, and the source tree at e2468fb /
// shipped e749ec2f — and every primitive here names the magpie file it
// came from in its comments. Stdlib only.
//
// # Architecture
//
//	client ─▶ guards ─▶ route ─▶ serve ─▶ plan ─▶ attempt ─▶ transport ─▶ upstream
//	                                    │                      ├ rpm window (60s+1s)
//	                                    │                      ├ stall guard (90s)
//	                                    │                      ├ socket shun
//	                                    │                      └ v4 retry
//	                                    ├ passthrough: bytes copy + sniff
//	                                    └ translate: parse ─▶ IR ─▶ build,
//	                                              decode ─▶ deltas ─▶ encode
//	                                    └▶ fact writer (coalesced/batched/ring)
//
// # The IR
//
// A request is parsed into a Request (Messages of Parts, Tools, flags);
// a stream is decoded into Deltas; a reply is decoded into a Resp. Any
// protocol's parser feeds any protocol's builder: the mesh test runs one
// canonical request through all 16 directed edges × 5 features. Usage
// carries the wire-evidence bools magpie's ir.go:692 carries (Protocol,
// Counted), because usage out of a stream is evidence, not arithmetic.
//
// # Support
//
// Support = write-set; full fidelity = passthrough; coverage = per-edge
// evidence. The translate whitelist per protocol is in README.md; the
// residue (logprobs family, asSent, seal byte-exactness, TTL family,
// live/bidi, WS dialect, compact, hosted tools) is the layer only byte
// fidelity holds, and magpie, new-api and this SDK leave it on the same
// path.
//
// # Evidence
//
//	goroutine dumps    live :3425 (guard order, transport chain, pumps)
//	source             /tmp/magpie-src sparse clone (e2468fb / e749ec2f)
//	watch              1s-resolution mtime watch, 10 minutes (fact rhythms)
//	kill -9            mid-stream crash window (measured, not assumed)
//	mesh               16 edges × 5 features, 80 checks
//
// See README.md for the coverage table, the quickstart and the license.
package quadwire
