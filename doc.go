// Package quadwire is an open-source SDK for a multi-protocol model gateway:
// four wire protocols (OpenAI Chat Completions, Anthropic Messages, OpenAI
// Responses, Google Gemini) over one intermediate representation (IR), plus
// the concurrency runtime that carries a request through guards, slots, rate
// windows, stall protection, socket shunning, and a fact writer.
//
// # Architecture
//
//	client -> guards -> route -> serve -> attempt -> transport -> upstream
//	                                        |          |- rpm window (60s+1s)
//	                                        |          |- stall guard (90s)
//	                                        |          |- socket shun
//	                                        |          `- round-tripper
//	                                        |- passthrough: streamed copy + line sniff
//	                                        `- translate: parse -> IR -> build,
//	                                                     incremental decode -> encode
//	                                        `-> fact writer (affinity / NDJSON / ring)
//
// # The IR
//
// A request is parsed into a Request (Messages of Parts, Tools, parameters);
// a stream is decoded incrementally into Deltas; a whole reply is decoded into
// a Resp. Any protocol's parser feeds any protocol's builder across all 16
// directed edges. Usage tracks token counts and wire-evidence metadata across
// streaming and non-streaming responses.
package quadwire
