# AI Gateway Streaming Text-to-Speech (Streaming TTS) Guide

AI Gateway exposes the OpenAI Create Speech API (`POST /v1/audio/speech`) as a unified entry point, reusing gateway authentication and model IDs.
Streaming and non-streaming requests share the same endpoint; the response mode is selected entirely by request parameters.

## 1. Response Modes

| Mode | Request | Response | Completion Signal |
|---|---|---|---|
| Non-streaming (default) | Neither `stream_format` nor `stream` set | Complete audio body with an audio `Content-Type` | End of HTTP body |
| Raw audio stream | `stream_format: "audio"` | Chunked audio bytes (for example `audio/wav`, `audio/pcm`) | End of HTTP body |
| SSE event stream | `stream_format: "sse"` or `stream: true` | `text/event-stream` carrying `speech.audio.*` events | `speech.audio.done` or `speech.audio.error` |

`stream: true` is a compatibility alias for legacy clients and providers and is equivalent to `stream_format: "sse"`.
Prefer the standard OpenAI `stream_format` parameter when playing audio incrementally during synthesis.

## 2. Request Parameters

| Parameter | Required | Description |
|---|---|---|
| `model` | Yes | Gateway model ID |
| `input` | Yes | Text to synthesize |
| `voice` | No | Preset voice name (string), or custom voice reference `{"id":"<custom-voice-id>"}` |
| `response_format` | No | `mp3`, `opus`, `aac`, `flac`, `wav`, or `pcm`; default is model-dependent |
| `speed` | No | Playback speed in the range `0.25`–`4.0` |
| `instructions` | No | Emotion or style instructions (for example `"Speak in a calm tone"`); support depends on the model |
| `stream_format` | No | `audio` or `sse` |
| `stream` | No | Compatibility alias; `true` is equivalent to `stream_format: "sse"` |

Model-specific parameters (such as `task_type`, `language`, `sample_rate`, `ref_audio`, and `ref_text`) are passed through to the upstream unchanged.
The gateway validates only parameters with fixed OpenAI semantics. Values outside the supported sets for `response_format` or `stream_format`, an out-of-range `speed`, or a malformed `voice` return `400 invalid_request_error` immediately without forwarding the request upstream.

Available preset voices depend on model capabilities and can be queried via `GET /v1/audio/voices?model=<model-id>`.
Custom voice creation and management are handled by application services through `/v1/audio/voices` (`POST`/`PUT`/`DELETE`); reference a custom voice during synthesis using `{"id":"<custom-voice-id>"}` or the voice name returned by the upstream.

## 3. Examples

Non-streaming:

```bash
curl -sS https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"Hello, what would you like to talk about today?","voice":"<preset-voice>","response_format":"mp3"}' \
  -o reply.mp3
```

Raw audio stream (play while generating):

```bash
curl -sS https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"...","voice":{"id":"<custom-voice-id>"},"response_format":"pcm","stream_format":"audio"}' \
  | ffplay -f s16le -ar 24000 -ac 1 -
```

SSE event stream:

```bash
curl -sS -N https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"...","voice":"<preset-voice>","response_format":"pcm","stream_format":"sse"}'
```

## 4. SSE Event Contract

```text
event: speech.audio.delta
data: {"type":"speech.audio.delta","audio":"<base64>","response_format":"pcm"}

event: speech.audio.done
data: {"type":"speech.audio.done","duration":1.23,"usage":{"input_tokens":8,"output_tokens":42,"total_tokens":50}}

event: speech.audio.error
data: {"type":"speech.audio.error","error":{"message":"...","type":"server_error","code":500}}
```

- Audio chunks are base64-encoded in the `audio` field; concatenate decoded chunks in arrival order to reconstruct the full audio.
- `speech.audio.done` signals normal completion and may include `duration` (in seconds) and `usage`.
- `speech.audio.error` signals a mid-stream generation failure; previously received chunks may be incomplete and should be discarded.

## 5. Errors and Cancellation

- Errors occurring before response headers are sent (authentication, model not found, invalid parameters, content safety) return standard OpenAI error JSON with the corresponding HTTP status code.
- In SSE mode, the gateway forwards upstream `speech.audio.error` events as-is. If the connection closes before a terminal event arrives, clients should treat synthesis as incomplete.
- When a client disconnects, the gateway cancels its upstream HTTP request and terminates the response. When the upstream actually stops generating depends on its cancellation handling.

## 6. Provider Compatibility Matrix

| Capability | OpenAI | vLLM-Omni | DashScope Qwen3-TTS (Native) | Volcengine / ElevenLabs |
|---|---|---|---|---|
| Non-streaming HTTP | `POST /v1/audio/speech` | Same as OpenAI | DashScope HTTP returning an audio URL | Single HTTP response |
| Raw audio stream | `stream_format:"audio"` | `stream_format:"audio"` (`pcm`/`wav` required) | Base64 audio embedded in SSE | `/stream` chunked |
| SSE event stream | `stream_format:"sse"` | `stream_format:"sse"` or `stream:true` | `X-DashScope-SSE: enable` | — |
| Incremental text input | Unsupported | Not yet supported | WebSocket duplex | WebSocket duplex |
| Completion signal | `speech.audio.done` | `speech.audio.done` | `output.finish_reason: "stop"` | Body EOF / WS end event |

### Using Alibaba Cloud Qwen3-TTS Flash (non-realtime)

The gateway adapts Alibaba Cloud Bailian `qwen3-tts-flash` to the same OpenAI
`POST /v1/audio/speech` contract. No client or portal change is needed: configure
the model with the native endpoint and the `text-to-speech` task.

| Model setting | Value |
|---|---|
| Task | `text-to-speech` |
| Upstream URL (full URL) | `https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation` or `https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation` |
| Upstream model name | `qwen3-tts-flash` |
| Provider | `dashscope`, `aliyun`, `aliyuncs`, `bailian`, `alibaba`, `ali`, `ali-cs`/`alics`, or `modelscope` (case and `-`/`_`/spaces are ignored) |
| Auth header | `Authorization: Bearer <DASHSCOPE_API_KEY>` |

The gateway also recognises `*.aliyuncs.com` hosts and the native
`/api/v1/services/aigc/multimodal-generation/generation` path even when the
provider field is empty. OpenAI-compatible and vLLM-Omni upstreams keep their
existing direct-forwarding behavior.

Request mapping and validation (`POST /v1/audio/speech`):

- `input` → DashScope `input.text`; `voice` (preset name or `{"id":"..."}`) →
  `input.voice`; `language_type` is passed through; `model` is rewritten to the
  upstream model name.
- `response_format` supports `wav` only (default `wav`); other encodings return
  `400 invalid_request_error` because the model only produces WAV.
- `speed` is not supported (a value other than `1.0` is rejected); `instructions`
  and other unknown parameters are rejected with an explicit error.
- Streaming sends `X-DashScope-SSE: enable` upstream.

Response mapping:

- Non-streaming: `output.audio.data` (base64) is returned directly; otherwise
  the gateway downloads `output.audio.url` and returns the bytes as
  `audio/wav`.
- `stream_format: "audio"`: decoded SSE chunks are written as a chunked
  `audio/wav` stream (the first chunk carries the RIFF/WAVE header) and flushed
  as they arrive.
- `stream_format: "sse"` (or `stream: true`): upstream chunks become
  `speech.audio.delta` events; `speech.audio.done` carries the computed
  `duration` and the upstream `characters` count; mid-stream failures emit
  `speech.audio.error`.
- Upstream DashScope errors are mapped to OpenAI error JSON with the upstream
  message.

Voices and billing:

- `GET /v1/audio/voices?model=<id>` returns the static Qwen3-TTS preset list
  (`Cherry`, `Serena`, `Ethan`, `Chelsie`, ...) for Bailian speech models
  (including `qwen3-tts-flash-realtime`); voice creation/update/delete returns
  `400 unsupported_feature`.
- `usage.characters` is the billing quantity (`input_tokens`/`output_tokens` are
  fixed at 0 for this model). The gateway records the character count as the
  speech usage record, with audio duration derived from the WAV stream when
  available.
- The connection/sample probe sends a native DashScope TTS sample, so health
  checks work for the native endpoint.

Incremental text input remains a realtime WebSocket feature; see the
[Realtime TTS guide](aigateway-realtime-tts.md). Reference: [Alibaba Cloud Qwen-TTS API documentation](https://help.aliyun.com/en/model-studio/qwen-tts-api).

Incremental text input (starting speech synthesis before an LLM finishes generating its reply) is outside the OpenAI HTTP protocol: both OpenAI and vLLM-Omni accept only a complete `input` string on `/v1/audio/speech`. Realtime TTS models such as DashScope `qwen3-tts-flash-realtime` are served through the WebSocket entry point `GET /v1/realtime`; see the [Realtime TTS guide](aigateway-realtime-tts.md) for the upstream configuration, client events and billing. For other providers, use their WebSocket duplex session (for example ElevenLabs `/v1/text-to-speech/{voice_id}/stream-input`); the gateway does not transform those message formats.

## 7. Billing and Metering

- SSE: the gateway extracts `usage` and audio `duration` from `speech.audio.done`. When `usage` is absent, usage is recorded from the input text.
- Audio responses: the gateway prefers `X-Audio-Duration-Seconds` and remains compatible with the legacy `Audio-Duration-Seconds` header. Raw audio streams may not include a duration header.
- Per-second SKUs require a valid positive duration. Input text usage is not converted into audio duration.
