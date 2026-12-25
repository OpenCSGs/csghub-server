// Package edgeserving lets CSGLite nodes serve approved local models through
// the AI gateway (EE/SaaS).
//
// A node dials an outbound WebSocket to the gateway and multiplexes it with
// yamux, so it needs no public address. The gateway reaches a node through
// the relay listener: an upstream of source "lite" points at
// <relay>/edge/nodes/<node_uuid>, and the relay forwards each request as
// HTTP/1.1 over a fresh stream of that node's tunnel, through whichever
// gateway replica holds it. Nothing is served before an administrator
// approves the node's application for that model, and a node that drops off
// is taken out of routing at once.
//
// An application can declare inference_protocols as paths relative to /v1.
// The node reports the same list per model in status messages. Approval
// publishes only those operations, and routing remains disabled until the
// node reports all of them. Older applications and nodes can omit the field
// and retain Chat Completions, Responses and Messages.
//
// prompt_price and completion_price use cents per million tokens.
// media_price uses cents per image, audio result or realtime transcription
// session and defaults to zero.
package edgeserving
