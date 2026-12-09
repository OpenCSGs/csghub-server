# AI Gateway 流式语音合成（Streaming TTS）接入说明

网关以 OpenAI Create Speech API（`POST /v1/audio/speech`）作为统一入口，复用网关鉴权与模型 ID。
流式与非流式共用同一路径，只由请求参数决定响应形态。

## 1. 三种响应形态

| 模式 | 请求 | 响应 | 结束信号 |
|---|---|---|---|
| 非流式（默认） | 不带 `stream_format` / `stream` | 完整音频体，`Content-Type` 为音频编码 | HTTP body 结束 |
| 原始音频流 | `stream_format: "audio"` | chunked 音频字节，如 `audio/wav`、`audio/pcm` | HTTP body 结束 |
| SSE 事件流 | `stream_format: "sse"` 或 `stream: true` | `text/event-stream`，`speech.audio.*` 事件 | `speech.audio.done` 或 `speech.audio.error` |

`stream: true` 是兼容旧客户端 / 厂商的别名，等价于 `stream_format: "sse"`。
需要边生成边播放时优先使用 OpenAI 标准的 `stream_format`。

## 2. 请求参数

| 参数 | 必填 | 说明 |
|---|---|---|
| `model` | 是 | 网关模型 ID |
| `input` | 是 | 待合成文本 |
| `voice` | 否 | 预设音色名（字符串），或自定义音色引用 `{"id":"<custom-voice-id>"}` |
| `response_format` | 否 | `mp3`、`opus`、`aac`、`flac`、`wav`、`pcm`，默认由模型决定 |
| `speed` | 否 | 语速，范围 `0.25`–`4.0` |
| `instructions` | 否 | 情绪 / 风格指令，如“用平静语气朗读”，是否生效取决于模型 |
| `stream_format` | 否 | `audio` 或 `sse` |
| `stream` | 否 | 兼容别名，`true` 等价 `stream_format: "sse"` |

模型专属参数（如 `task_type`、`language`、`sample_rate`、`ref_audio`、`ref_text`）按原样透传给上游，
网关只校验具有固定 OpenAI 语义的参数。取值不在上表范围内的 `response_format`、
`stream_format`，越界的 `speed`，或非法的 `voice` 会直接返回 `400 invalid_request_error`，
不会转发到上游。

预设音色列表由模型能力决定：`GET /v1/audio/voices?model=<model-id>`。
自定义音色创建 / 管理由业务层通过 `/v1/audio/voices`（POST/PUT/DELETE）完成，合成时用
`{"id":"<custom-voice-id>"}` 或上游返回的音色名引用。

## 3. 示例

非流式：

```bash
curl -sS https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"你好，今天想聊些什么？","voice":"<preset-voice>","response_format":"mp3"}' \
  -o reply.mp3
```

原始音频流（边生成边播放）：

```bash
curl -sS https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"...","voice":{"id":"<custom-voice-id>"},"response_format":"pcm","stream_format":"audio"}' \
  | ffplay -f s16le -ar 24000 -ac 1 -
```

SSE 事件流：

```bash
curl -sS -N https://<gateway>/v1/audio/speech \
  -H "Authorization: Bearer $OPENCSG_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"<tts-model>","input":"...","voice":"<preset-voice>","response_format":"pcm","stream_format":"sse"}'
```

## 4. SSE 事件契约

```
event: speech.audio.delta
data: {"type":"speech.audio.delta","audio":"<base64>","response_format":"pcm"}

event: speech.audio.done
data: {"type":"speech.audio.done","duration":1.23,"usage":{"input_tokens":8,"output_tokens":42,"total_tokens":50}}

event: speech.audio.error
data: {"type":"speech.audio.error","error":{"message":"...","type":"server_error","code":500}}
```

- 音频分块在 `audio` 字段中，base64 编码；按到达顺序拼接即为完整音频。
- `speech.audio.done` 是正常结束信号，可能附带 `duration`（秒）与 `usage`。
- `speech.audio.error` 表示生成中途失败；此前收到的分块可能不完整，应丢弃。

## 5. 错误与取消

- 响应头发出前的错误（鉴权、模型不存在、参数非法、内容安全）返回标准 OpenAI 错误 JSON 与对应 HTTP 状态码。
- SSE 模式下网关透传上游发出的 `speech.audio.error`。如果连接在终止事件之前断开，客户端应视为合成未完成。
- 客户端断开连接时，网关取消发往上游的 HTTP 请求并终止响应。上游停止生成的时机取决于其取消实现。

## 6. 厂商兼容对照

| 能力 | OpenAI | vLLM-Omni | DashScope Qwen3-TTS（原生） | Volcengine / ElevenLabs |
|---|---|---|---|---|
| 非流式 HTTP | `POST /v1/audio/speech` | 同左 | DashScope HTTP，返回音频 URL | HTTP 单次 |
| 原始音频流 | `stream_format:"audio"` | `stream_format:"audio"`（需 `pcm`/`wav`） | SSE 内嵌 Base64 音频 | `/stream` chunked |
| SSE 事件流 | `stream_format:"sse"` | `stream_format:"sse"` 或 `stream:true` | `X-DashScope-SSE: enable` | — |
| 增量文本输入 | 不支持 | 暂不支持 | WebSocket 双工 | WebSocket 双工 |
| 结束信号 | `speech.audio.done` | `speech.audio.done` | `output.finish_reason: "stop"` | body EOF / WS 结束事件 |

DashScope Qwen3-TTS 使用原生 `input.text` / `input.voice` 请求体，并在 SSE 的 `output.audio.data` 中返回音频。通过网关的 OpenAI 兼容合成入口接入时，需要适配请求体和 SSE 事件。参见[阿里云 Qwen-TTS API 文档](https://help.aliyun.com/en/model-studio/qwen-tts-api)。

增量文本输入（LLM 回复未生成完就开始朗读）不属于 OpenAI HTTP 协议：OpenAI 与 vLLM-Omni 的
`/v1/audio/speech` 都只接受整段 `input`。需要该能力时使用上游厂商的 WebSocket 双工会话
（如 DashScope `client.audio.tts.connect`、ElevenLabs `/v1/text-to-speech/{voice_id}/stream-input`），
网关不改造其消息格式。

## 7. 计费

- SSE：网关从 `speech.audio.done` 采集 `usage` 和音频时长。缺少 `usage` 时，网关按输入文本记录用量。
- 音频响应：网关优先读取 `X-Audio-Duration-Seconds`，并兼容旧的 `Audio-Duration-Seconds`。原始音频流的响应头可能没有时长。
- 按秒 SKU 需要有效的正时长。输入文本用量不会换算成音频时长。
