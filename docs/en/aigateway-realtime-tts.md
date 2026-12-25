# AI Gateway Realtime Text-to-Speech (DashScope Qwen3-TTS) Guide

The AI Gateway exposes realtime TTS models through the OpenAI Realtime WebSocket entry point:

```text
GET /v1/realtime?model=<gateway-model-id>
Upgrade: websocket
Authorization: Bearer <OPENCSG_API_KEY>
```

This guide covers model/upstream configuration, the client event contract and billing for
DashScope Qwen3-TTS Realtime models (for example `qwen3-tts-flash-realtime`).

## 1. Which endpoint to use

| Model capability | Endpoint | Notes |
|---|---|---|
| Complete text, HTTP audio response | `POST /v1/audio/speech` | OpenAI Create Speech contract; use for non-realtime TTS models |
| Incremental text, streaming audio (LLM replies spoken while still generating) | `GET /v1/realtime` (WebSocket) | DashScope TTS Realtime models only |
| Speech-to-speech / omni realtime | `GET /v1/realtime` | Same entry, vendor realtime dialect |

A realtime-only upstream cannot serve `POST /v1/audio/speech`. The gateway rejects that pairing
with `400 unsupported_feature: protocol chat is not available for this model`; it is a protocol
mismatch, not a configuration error.

## 2. Model and upstream configuration

Configure the model in the admin console (or through the LLM config API) with:

| Field | Value |
|---|---|
| Model task (`metadata.tasks`) | `text-to-speech` |
| Upstream URL | `https://ws-<workspace>.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime` or `https://dashscope.aliyuncs.com/api-ws/v1/realtime` |
| Upstream model name | `qwen3-tts-flash-realtime` (the upstream ID, not the gateway model ID) |
| Provider | `dashscope` (or `aliyun` / `aliyuncs` / `bailian` / `ali`; the gateway also recognizes `*.aliyuncs.com` hosts) |
| Auth header | `Authorization` = `Bearer <DASHSCOPE_API_KEY>` |
| Full URL | Enabled (`https://` and `wss://` are both accepted; the gateway dials `wss://`) |
| Supported endpoints | `{"realtime": ""}` when the admin form allows an explicit declaration |
| Health check | Optional; the probe is a WebSocket handshake expecting `101 Switching Protocols` |

### Portal (admin UI) API-format selection

The model form lists the API formats the upstream speaks natively. For a TTS model:

1. Choose task type **text-to-speech**.
2. The **OpenAI Realtime (/v1/realtime)** checkbox is currently offered for text-generation and
   ASR tasks only. For TTS, select **Custom (full URL)** and enter the realtime URL above.
3. The URL ending in `/realtime` is inferred as the realtime protocol, so the model is routed to
   `GET /v1/realtime` automatically. No chat/audio-speech format needs to be selected.
4. Do not also enable chat formats for this upstream: a realtime-declared upstream only serves
   realtime sessions, and a chat request is rejected by design.

When the explicit declaration is available (API or a future portal checkbox), set
`supported_endpoints` to `{"realtime": ""}`. It has the same effect as URL inference.

### Pricing

`/v1/realtime` runs the quota/balance middleware, so SaaS deployments must configure the model's
SKU prices before the first session; otherwise planning fails with a pricing error.

## 3. Client session

Connect with the gateway model ID and a gateway API key. The upstream model ID and the DashScope
API key are substituted by the gateway; the client never sees them.

```python
import asyncio, base64, json, wave
import websockets

async def synthesize():
    uri = "wss://<gateway>/v1/realtime?model=qwen3-tts-flash-realtime"
    headers = {"Authorization": "Bearer <OPENCSG_API_KEY>"}
    pcm = bytearray()
    async with websockets.connect(uri, additional_headers=headers) as ws:
        print(await ws.recv())  # session.created
        await ws.send(json.dumps({
            "event_id": "e1", "type": "session.update",
            "session": {
                "voice": "Cherry",
                "mode": "server_commit",   # or "commit"
                "language_type": "Auto",   # or "Chinese"
                "response_format": "pcm",  # pcm (default), wav, mp3, opus
                "sample_rate": 24000,
            },
        }))
        # session.updated follows
        await ws.send(json.dumps({"event_id": "e2", "type": "input_text_buffer.append",
                                  "text": "你好，今天想聊些什么？"}))
        await ws.send(json.dumps({"event_id": "e3", "type": "input_text_buffer.commit"}))
        await ws.send(json.dumps({"event_id": "e4", "type": "session.finish"}))
        while True:
            event = json.loads(await ws.recv())
            if event["type"] == "response.audio.delta":
                pcm.extend(base64.b64decode(event["delta"]))
            elif event["type"] == "response.done":
                print("usage:", event["response"]["usage"])
            elif event["type"] == "session.finished":
                break
    with wave.open("reply.wav", "wb") as f:
        f.setnchannels(1); f.setsampwidth(2); f.setframerate(24000); f.writeframes(pcm)

asyncio.run(synthesize())
```

## 4. Event contract

The gateway forwards upstream events unchanged (byte-for-byte). Clients speak the DashScope
TTS Realtime dialect; it is not the OpenAI Realtime speech-to-speech shape.

### Client → upstream

| Event | Purpose |
|---|---|
| `session.update` | Select voice, commit mode, language, audio format and sample rate |
| `input_text_buffer.append` | Append a text chunk (`text`); may be sent multiple times |
| `input_text_buffer.commit` | Submit the buffered text for synthesis |
| `input_text_buffer.clear` | Drop buffered text that has not been committed |
| `session.finish` | No more input; flush remaining audio and close the session |

Each client event needs a unique `event_id`.

`session.update.session` fields:

| Field | Required | Values |
|---|---|---|
| `voice` | Yes | Preset voice name, e.g. `Cherry`, `Serena` |
| `mode` | No | `server_commit` (default) or `commit` |
| `language_type` | No | `Auto` (default) or `Chinese`, `English`, ... |
| `response_format` | No | `pcm` (default), `wav`, `mp3`, `opus` |
| `sample_rate` | No | 8000, 16000, 24000 (default), 48000 |
| `speech_rate` | No | 0.5–2.0 |
| `volume`, `pitch_rate`, `bit_rate` | No | See the upstream API reference |

`server_commit` lets the service decide when to synthesize; `commit` gives the client full
control over sentence boundaries.

### Upstream → client

| Event | Payload |
|---|---|
| `session.created` / `session.updated` | Session configuration |
| `input_text_buffer.committed` | Buffer accepted; `item_id` |
| `response.created` / `response.output_item.added` / `response.content_part.added` | Response lifecycle |
| `response.audio.delta` | Base64 audio chunk in `delta` |
| `response.audio.done` | Audio finished for the response |
| `response.content_part.done` / `response.output_item.done` | Text/audio part finished |
| `response.done` | Response finished; `response.usage` (see billing) |
| `session.finished` | Session ended after `session.finish` |
| `error` | `error.code` / `error.message`; the session may stay open |

Assemble audio by base64-decoding each `response.audio.delta.delta` and concatenating in arrival
order. PCM is signed 16-bit little-endian mono at the configured sample rate.

### Multi-round sessions and incremental text

A single connection can synthesize multiple responses:

1. append text chunks as the LLM produces them;
2. send `input_text_buffer.commit` per sentence/segment;
3. each commit produces a `response.created` … `response.done` cycle with its own audio;
4. the voice stays the same across rounds; `session.finish` ends the whole session.

### Cancellation and close

There is no `response.cancel` event. To stop:

- `input_text_buffer.clear` discards text that has not been committed;
- closing the WebSocket cancels the session upstream and ends billing for it.

`session.finish` is graceful: it flushes the remaining audio, then the upstream sends
`session.finished` and closes.

## 5. Voices

Qwen3-TTS Realtime uses a static preset list, shared with the non-realtime model
(`Cherry`, `Serena`, `Ethan`, `Chelsie`, `Momo`, `Vivian`, `Moon`, `Maia`, `Kai`, ...). See the
Alibaba Cloud Qwen3-TTS voice list for the full set and display names.

There is no HTTP voice-listing endpoint upstream. In the current release
`GET /v1/audio/voices` for a realtime model returns `502` (the gateway tries to proxy HTTP to a
WebSocket-only URL); clients should use the static preset list. Voice creation/cloning is not
part of the realtime TTS API.

## 6. Billing and metering

`response.done.response.usage` contains:

```json
{
  "characters": 20,
  "total_tokens": 32,
  "input_tokens": 7,
  "output_tokens": 25,
  "input_tokens_details": {"text_tokens": 7},
  "output_tokens_details": {"text_tokens": 0, "audio_tokens": 25}
}
```

- `characters` is the provider's official billing quantity for Qwen3-TTS Realtime.
- DashScope reports a **running session total** in every `response.done`: a two-round session
  shows the cumulative values in the second event, not the amount of that round.
- The gateway records the session's final cumulative usage once the connection closes and feeds
  only the growth of each snapshot into the per-user TPM window. Do not sum `response.done`
  events yourself when reconciling.
- Pricing currently uses the model's configured token/count SKUs. If a product needs per-character
  pricing, align the SKU unit with `characters` explicitly.

## 7. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `400 unsupported_feature: protocol chat is not available for this model` | The client called `/v1/audio/speech` for a realtime-only upstream; use `/v1/realtime?model=...` |
| `404` before the WebSocket upgrade | Unknown/disabled gateway model, or the model is not visible to the API key |
| `401` on the handshake | Missing/invalid gateway API key |
| `502` on `GET /v1/audio/voices` | Realtime upstream has no HTTP voice listing; use the static voice list |
| Session closes immediately after `session.update` | Upstream rejected the configuration (voice/format), see the `error` event |
| `session.created` shows the default voice | `session.update` was not sent or was rejected; wait for `session.updated` |
| No audio after `commit` | In `commit` mode send `input_text_buffer.commit`; in `server_commit` mode the service may wait for more text |
