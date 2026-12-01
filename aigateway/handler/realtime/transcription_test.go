package realtime

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// --- Scripted upstream ---

// wsScript reacts to one message received from the gateway.
type wsScript func(conn *websocket.Conn, eventType string, data []byte)

// scriptedWSUpstream records the handshake and every message the gateway sends,
// and lets each test drive the upstream side of the protocol.
type scriptedWSUpstream struct {
	mu       sync.Mutex
	received [][]byte
	headers  http.Header
	query    url.Values
	script   wsScript
}

func (s *scriptedWSUpstream) handle(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	s.mu.Lock()
	s.headers = r.Header.Clone()
	s.query = r.URL.Query()
	s.mu.Unlock()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.received = append(s.received, data)
		script := s.script
		s.mu.Unlock()

		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			continue
		}
		if script != nil {
			script(conn, envelope.Type, data)
		}
	}
}

func (s *scriptedWSUpstream) getHeaders() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers
}

func (s *scriptedWSUpstream) getQuery() url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.query
}

func (s *scriptedWSUpstream) firstReceived(eventType string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, data := range s.received {
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &envelope) == nil && envelope.Type == eventType {
			return data
		}
	}
	return nil
}

// newScriptedUpstream starts the fake upstream and returns its base URL.
func newScriptedUpstream(t *testing.T, script wsScript) (string, *scriptedWSUpstream) {
	t.Helper()
	upstream := &scriptedWSUpstream{script: script}
	server := httptest.NewServer(http.HandlerFunc(upstream.handle))
	t.Cleanup(server.Close)
	return server.URL, upstream
}

// testTranscriptionModelTarget builds a resolved model target for a streaming
// ASR session.
func testTranscriptionModelTarget(upstreamURL, provider, upstreamModel string) *types.ModelTarget {
	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "my-asr-model"},
		ExternalModelInfo: types.ExternalModelInfo{Provider: provider},
	}
	// A stale model-level auth head: the gateway must use the selected
	// upstream's credential, not this value.
	model.AuthHead = "Bearer stale-model-secret"
	return &types.ModelTarget{
		Model: model,
		Upstream: commontypes.UpstreamConfig{
			URL:        upstreamURL,
			Enabled:    true,
			Provider:   provider,
			AuthHeader: "Bearer upstream-secret",
		},
		Target:    upstreamURL,
		ModelName: upstreamModel,
	}
}

// dialTranscriptionClient connects to the gateway with the given raw query.
func dialTranscriptionClient(t *testing.T, gatewayURL, rawQuery string, header http.Header) *websocket.Conn {
	t.Helper()
	dialer := &websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	wsURL := strings.Replace(gatewayURL, "http://", "ws://", 1) + "/v1/realtime?" + rawQuery
	conn, resp, err := dialer.Dial(wsURL, header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
			_ = resp.Body.Close()
		}
		t.Fatalf("client dial failed (status %d): %v", status, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// readClientEvent reads one text event and returns its raw JSON.
func readClientEvent(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, msgType)
	return data
}

// closeClient closes the session and waits for the metering call.
func closeClient(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	_ = conn.WriteMessage(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
}

// --- Tests ---

// TestTranscriptionDashScopeNormalizationAndDurationBilling covers the primary
// streaming-ASR path: DashScope partial text events are converted to OpenAI
// deltas, the final transcript passes through, and the session is metered by
// the appended PCM duration.
func TestTranscriptionDashScopeNormalizationAndDurationBilling(t *testing.T) {
	upstreamURL, upstream := newScriptedUpstream(t, func(conn *websocket.Conn, eventType string, _ []byte) {
		switch eventType {
		case "session.update":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.updated"}`))
		case "input_audio_buffer.commit":
			for _, event := range []string{
				`{"type":"conversation.item.input_audio_transcription.text","event_id":"e1","item_id":"item_1","content_index":0,"text":"你好","stash":""}`,
				`{"type":"conversation.item.input_audio_transcription.text","event_id":"e2","item_id":"item_1","content_index":0,"text":"你好世界","stash":""}`,
				`{"type":"conversation.item.input_audio_transcription.completed","event_id":"e3","item_id":"item_1","content_index":0,"transcript":"你好世界"}`,
			} {
				_ = conn.WriteMessage(websocket.TextMessage, []byte(event))
			}
		case "session.finish":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.finished","event_id":"e4"}`))
		}
	})

	usageRecorder := newFakeUsageRecorder()
	planner := &fakePlanner{target: testTranscriptionModelTarget(upstreamURL+"/api-ws/v1/realtime", "dashscope", "qwen3-asr-flash-realtime")}
	gateway := newTestGateway(t, planner, Deps{UsageRecorder: usageRecorder})
	defer gateway.Close()

	client := dialTranscriptionClient(t, gateway.URL, "model=my-asr-model&intent=transcription", nil)

	// DashScope-native session config: 16 kHz PCM16 mono, manual turn handling.
	sessionUpdate := `{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":16000,"turn_detection":null}}`
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(sessionUpdate)))
	require.JSONEq(t, `{"type":"session.updated"}`, string(readClientEvent(t, client)))

	// One second of PCM16 mono at 16 kHz.
	pcm := base64.StdEncoding.EncodeToString(make([]byte, 32000))
	appendEvent := `{"type":"input_audio_buffer.append","audio":"` + pcm + `"}`
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(appendEvent)))
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.commit"}`)))

	// The gateway keeps the model query for DashScope and does not add intent.
	waitFor(t, func() bool { return upstream.getQuery() != nil })
	query := upstream.getQuery()
	assert.Equal(t, "qwen3-asr-flash-realtime", query.Get("model"))
	assert.Empty(t, query.Get("intent"))

	// Upstream credentials come from the model config; the client API key must
	// never be forwarded.
	headers := upstream.getHeaders()
	require.NotNil(t, headers)
	assert.Equal(t, "Bearer upstream-secret", headers.Get("Authorization"))
	assert.Equal(t, "realtime=v1", headers.Get("OpenAI-Beta"))

	// Partial text becomes incremental OpenAI deltas correlated by item_id.
	firstDelta := readClientEvent(t, client)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","event_id":"e1","item_id":"item_1","content_index":0,"delta":"你好"}`, string(firstDelta))
	secondDelta := readClientEvent(t, client)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","event_id":"e2","item_id":"item_1","content_index":0,"delta":"世界"}`, string(secondDelta))

	// The completed event passes through unchanged.
	completed := readClientEvent(t, client)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.completed","event_id":"e3","item_id":"item_1","content_index":0,"transcript":"你好世界"}`, string(completed))

	// session.finish is forwarded upstream and its session.finished reply is
	// relayed to the client.
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.finish"}`)))
	assert.JSONEq(t, `{"type":"session.finished","event_id":"e4"}`, string(readClientEvent(t, client)))
	waitFor(t, func() bool { return upstream.firstReceived("session.finish") != nil })

	closeClient(t, client)
	call := usageRecorder.waitCall(t)
	require.NotNil(t, call.Usage)
	assert.Equal(t, "qwen3-asr-flash-realtime", call.TargetModelName)
	assert.InDelta(t, 1.0, call.Usage.Duration, 0.01)
	assert.Equal(t, "你好世界", call.Usage.CompletionDesc)
	assert.Equal(t, string(commontypes.DataTypeAudio), call.Usage.DataType)
	assert.Equal(t, int64(1), call.Usage.CompletionRC)
}

// TestTranscriptionOpenAIInjectModelAndTokenUsage covers the OpenAI dialect:
// the model moves from the query string into session.update, and token usage
// reported on the completed event is recorded.
func TestTranscriptionOpenAIInjectModelAndTokenUsage(t *testing.T) {
	upstreamURL, upstream := newScriptedUpstream(t, func(conn *websocket.Conn, eventType string, _ []byte) {
		switch eventType {
		case "session.update":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.updated"}`))
		case "input_audio_buffer.commit":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(
				`{"type":"conversation.item.input_audio_transcription.completed","item_id":"item_1","content_index":0,"transcript":"hello","usage":{"type":"tokens","input_tokens":100,"output_tokens":7,"input_token_details":{"cached_tokens":3,"audio_tokens":90}}}`))
		}
	})

	usageRecorder := newFakeUsageRecorder()
	metrics := &fakeMetricsRecorder{}
	planner := &fakePlanner{target: testTranscriptionModelTarget(upstreamURL+"/v1/realtime", "openai", "gpt-4o-transcribe")}
	gateway := newTestGateway(t, planner, Deps{UsageRecorder: usageRecorder, MetricsRecorder: metrics})
	defer gateway.Close()

	client := dialTranscriptionClient(t, gateway.URL, "model=my-asr-model&intent=transcription", nil)

	// GA transcription session config names the gateway model; the gateway
	// must swap in the upstream model name and drop ?model= from the URL.
	sessionUpdate := `{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"my-asr-model","language":"zh"},"turn_detection":null}}}}`
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(sessionUpdate)))
	require.JSONEq(t, `{"type":"session.updated"}`, string(readClientEvent(t, client)))

	waitFor(t, func() bool { return upstream.firstReceived("session.update") != nil })
	rewritten := upstream.firstReceived("session.update")
	var envelope struct {
		Session struct {
			Audio struct {
				Input struct {
					Format struct {
						Type string `json:"type"`
						Rate int    `json:"rate"`
					} `json:"format"`
					Transcription struct {
						Model    string `json:"model"`
						Language string `json:"language"`
					} `json:"transcription"`
				} `json:"input"`
			} `json:"audio"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(rewritten, &envelope))
	assert.Equal(t, "gpt-4o-transcribe", envelope.Session.Audio.Input.Transcription.Model)
	assert.Equal(t, "zh", envelope.Session.Audio.Input.Transcription.Language)
	assert.Equal(t, "audio/pcm", envelope.Session.Audio.Input.Format.Type)
	assert.Equal(t, 24000, envelope.Session.Audio.Input.Format.Rate)

	// OpenAI selects the model in session.update, so the URL carries the
	// transcription intent without ?model=.
	waitFor(t, func() bool { return upstream.getQuery() != nil })
	query := upstream.getQuery()
	assert.Empty(t, query.Get("model"))
	assert.Equal(t, IntentTranscription, query.Get("intent"))

	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.commit"}`)))
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.completed","item_id":"item_1","content_index":0,"transcript":"hello","usage":{"type":"tokens","input_tokens":100,"output_tokens":7,"input_token_details":{"cached_tokens":3,"audio_tokens":90}}}`, string(readClientEvent(t, client)))

	closeClient(t, client)
	call := usageRecorder.waitCall(t)
	require.NotNil(t, call.Usage)
	assert.Equal(t, int64(100), call.Usage.PromptTokens)
	assert.Equal(t, int64(7), call.Usage.CompletionTokens)
	assert.Equal(t, int64(107), call.Usage.TotalTokens)
	assert.Equal(t, int64(3), call.Usage.CachedPromptTokens)
	assert.Equal(t, "hello", call.Usage.CompletionDesc)
	assert.Equal(t, string(commontypes.DataTypeAudio), call.Usage.DataType)

	waitFor(t, func() bool {
		metrics.mu.Lock()
		defer metrics.mu.Unlock()
		return len(metrics.calls) > 0
	})
	metrics.mu.Lock()
	assert.Equal(t, [3]int64{100, 7, 3}, metrics.calls[0])
	metrics.mu.Unlock()
}

// TestTranscriptionLegacySessionModelRewrite covers the legacy session.update
// shape (input_audio_transcription.model).
func TestTranscriptionLegacySessionModelRewrite(t *testing.T) {
	upstreamURL, upstream := newScriptedUpstream(t, func(conn *websocket.Conn, eventType string, _ []byte) {
		if eventType == "session.update" {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.updated"}`))
		}
	})
	planner := &fakePlanner{target: testTranscriptionModelTarget(upstreamURL+"/v1/realtime", "openai", "gpt-4o-transcribe")}
	gateway := newTestGateway(t, planner, Deps{})
	defer gateway.Close()

	client := dialTranscriptionClient(t, gateway.URL, "model=my-asr-model&intent=transcription", nil)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(
		`{"type":"session.update","session":{"input_audio_format":"pcm16","input_audio_transcription":{"model":"my-asr-model","language":"zh"}}}`)))
	require.JSONEq(t, `{"type":"session.updated"}`, string(readClientEvent(t, client)))

	waitFor(t, func() bool { return upstream.firstReceived("session.update") != nil })
	var envelope struct {
		Session struct {
			InputAudioFormat        string `json:"input_audio_format"`
			InputAudioTranscription struct {
				Model    string `json:"model"`
				Language string `json:"language"`
			} `json:"input_audio_transcription"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(upstream.firstReceived("session.update"), &envelope))
	assert.Equal(t, "gpt-4o-transcribe", envelope.Session.InputAudioTranscription.Model)
	assert.Equal(t, "zh", envelope.Session.InputAudioTranscription.Language)
	assert.Equal(t, "pcm16", envelope.Session.InputAudioFormat)
}

// TestTranscriptionCumulativeUsage covers the two usage shapes: DashScope
// reports a running session total (latest wins), OpenAI reports per-segment
// amounts (summed).
func TestTranscriptionCumulativeUsage(t *testing.T) {
	dashScope := newTranscriptionRelay(dashScopeTranscriptionDialect, "")
	dashScope.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你好","usage":{"input_tokens":44,"output_tokens":19,"input_token_details":{"cached_tokens":2}}}`))
	dashScope.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"world","usage":{"input_tokens":88,"output_tokens":38,"input_token_details":{"cached_tokens":4}}}`))
	snap := dashScope.snapshot()
	assert.Equal(t, int64(88), snap.InputTokens)
	assert.Equal(t, int64(38), snap.OutputTokens)
	assert.Equal(t, int64(4), snap.CachedTokens)
	assert.Equal(t, "你好\nworld", snap.Transcript)

	openAI := newTranscriptionRelay(openAITranscriptionDialect, "")
	openAI.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你","usage":{"input_tokens":10,"output_tokens":2}}`))
	openAI.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"好","usage":{"input_tokens":5,"output_tokens":1}}`))
	snap = openAI.snapshot()
	assert.Equal(t, int64(15), snap.InputTokens)
	assert.Equal(t, int64(3), snap.OutputTokens)
}

// TestTranscriptionPartialNormalization covers the confirmed-prefix contract:
// `text` is already confirmed and `stash` is a separate tentative suffix, so
// text is never trimmed; a suppressed revision must not replace the emitted
// baseline and cause duplicate text later.
func TestTranscriptionPartialNormalization(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	// The confirmed text happens to end with the same word as the stash; it
	// must still be forwarded in full.
	event, forward := relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i1","content_index":0,"text":"你好世界","stash":"世界"}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","item_id":"i1","content_index":0,"delta":"你好世界"}`, string(event))

	// A longer confirmed prefix yields only the newly grown suffix.
	event, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i1","content_index":0,"text":"你好世界呀","stash":"呀"}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","item_id":"i1","content_index":0,"delta":"呀"}`, string(event))

	// A duplicate partial is not forwarded.
	_, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i1","content_index":0,"text":"你好世界呀","stash":"呀"}`))
	assert.False(t, forward)

	// A non-monotonic revision cannot be expressed as a delta; the completed
	// event remains authoritative.  The emitted baseline is kept, so later
	// growth only appends the genuinely new suffix.
	_, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i1","content_index":0,"text":"你好"}`))
	assert.False(t, forward)
	event, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i1","content_index":0,"text":"你好世界呀啊","stash":"啊"}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","item_id":"i1","content_index":0,"delta":"啊"}`, string(event))

	// A separate item starts a fresh delta stream.
	event, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","item_id":"i2","content_index":0,"text":"world","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","item_id":"i2","content_index":0,"delta":"world"}`, string(event))
}

// TestTranscriptionNullSessionConfig verifies that null transcription blocks
// (a common client idiom) do not panic the relay and still receive the model.
func TestTranscriptionNullSessionConfig(t *testing.T) {
	relay := newTranscriptionRelay(openAITranscriptionDialect, "gpt-4o-transcribe")

	out := relay.observeClient([]byte(`{"type":"session.update","event_id":"evt_1","session":{"input_audio_format":"pcm16","input_audio_transcription":null}}`))
	var envelope struct {
		EventID string `json:"event_id"`
		Session struct {
			InputAudioTranscription struct {
				Model string `json:"model"`
			} `json:"input_audio_transcription"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.Equal(t, "evt_1", envelope.EventID, "the client's envelope fields must be preserved")
	assert.Equal(t, "gpt-4o-transcribe", envelope.Session.InputAudioTranscription.Model)

	// A null session is normalized to an object and receives the model, so the
	// GA transcription session can still be initialized.
	out = relay.observeClient([]byte(`{"type":"session.update","session":null}`))
	var nullSession struct {
		Session struct {
			InputAudioTranscription struct {
				Model string `json:"model"`
			} `json:"input_audio_transcription"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &nullSession))
	assert.Equal(t, "gpt-4o-transcribe", nullSession.Session.InputAudioTranscription.Model)

	// A null nested input does not panic and still yields an object model in
	// the GA transcription block.
	assert.NotPanics(t, func() {
		out = relay.observeClient([]byte(`{"type":"session.update","session":{"audio":{"input":null}}}`))
	})
	var gaSession struct {
		Session struct {
			Audio struct {
				Input struct {
					Transcription struct {
						Model string `json:"model"`
					} `json:"transcription"`
				} `json:"input"`
			} `json:"audio"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &gaSession))
	assert.Equal(t, "gpt-4o-transcribe", gaSession.Session.Audio.Input.Transcription.Model)
}

// TestTranscriptionNullSessionConfigDashScope verifies the DashScope dialect
// normalizes null session/config objects instead of forwarding null.
func TestTranscriptionNullSessionConfigDashScope(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "qwen3-asr-flash-realtime")

	out := relay.observeClient([]byte(`{"type":"session.update","session":null}`))
	var envelope struct {
		EventID string                     `json:"event_id"`
		Session map[string]json.RawMessage `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.NotEmpty(t, envelope.EventID)
	require.NotNil(t, envelope.Session, "session must be an object, not null")

	out = relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","input_audio_transcription":null,"turn_detection":null}}`))
	var withNulls struct {
		Session struct {
			InputAudioTranscription map[string]json.RawMessage `json:"input_audio_transcription"`
			TurnDetection           json.RawMessage            `json:"turn_detection"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &withNulls))
	require.NotNil(t, withNulls.Session.InputAudioTranscription, "transcription config must be an object")
	assert.JSONEq(t, `null`, string(withNulls.Session.TurnDetection), "turn_detection null keeps its manual-mode meaning")
}

// TestTranscriptionSynthesizesSegmentIDs covers the real DashScope behavior:
// committed/delta/completed events carry no item_id, so the gateway allocates
// one per segment and injects it into every event of that segment.
func TestTranscriptionSynthesizesSegmentIDs(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	// Speech start: conversation.item.created has no item id.
	out, forward := relay.observeUpstream([]byte(`{"type":"conversation.item.created","item":{"object":"realtime.item","type":"message"}}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_1"`)

	// The commit notification gets the same id.
	out, forward = relay.observeUpstream([]byte(`{"type":"input_audio_buffer.committed","event_id":"e1"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_1"`)

	// Partial and final of segment 1 share the id.
	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","text":"你好","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","delta":"你好","item_id":"item_1"}`, string(out))

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你好"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_1"`)

	// Segment 2 gets a fresh id.
	out, forward = relay.observeUpstream([]byte(`{"type":"input_audio_buffer.committed","event_id":"e2"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_2"`)

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","text":"world","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","delta":"world","item_id":"item_2"}`, string(out))

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"world"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_2"`)
}

// TestTranscriptionBindsVADVendorItemID covers VAD mode: speech_started carries
// a vendor item_id, and the later id-less item/committed/delta/completed events
// must reuse that ID instead of allocating a different one.
func TestTranscriptionBindsVADVendorItemID(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	out, forward := relay.observeUpstream([]byte(`{"type":"input_audio_buffer.speech_started","item_id":"item_vendor","audio_start_ms":0}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_vendor"`)

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.created","item":{"type":"message"}}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"id":"item_vendor"`)

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","text":"你好","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","delta":"你好","item_id":"item_vendor"}`, string(out))

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你好"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_vendor"`)

	// The next VAD segment binds its own vendor id.
	out, forward = relay.observeUpstream([]byte(`{"type":"input_audio_buffer.speech_started","item_id":"item_vendor_2","audio_start_ms":1000}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_vendor_2"`)
}

// TestTranscriptionCreatedNestedIDBound verifies that a vendor-provided nested
// item.id is bound instead of being overwritten by a synthesized ID.
func TestTranscriptionCreatedNestedIDBound(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	out, forward := relay.observeUpstream([]byte(`{"type":"conversation.item.created","item":{"id":"vendor_nested","type":"message"}}`))
	require.True(t, forward)
	var created struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	require.NoError(t, json.Unmarshal(out, &created))
	assert.Equal(t, "vendor_nested", created.Item.ID)

	// A later id-less final reuses the vendor's nested identity.
	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你好"}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"vendor_nested"`)
}

// TestTranscriptionFailedEventClosesSegment verifies that a failed segment is
// closed, so a later id-less manual segment gets a fresh identity and baseline.
func TestTranscriptionFailedEventClosesSegment(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	out, forward := relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","text":"你好","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","delta":"你好","item_id":"item_1"}`, string(out))

	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.failed","content_index":0,"error":{"code":"InternalError","message":"boom"}}`))
	require.True(t, forward)
	assert.Contains(t, string(out), `"item_id":"item_1"`)

	// The failed item must not leak its identity or partial baseline into the
	// next segment.
	out, forward = relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.text","text":"world","stash":""}`))
	require.True(t, forward)
	assert.JSONEq(t, `{"type":"conversation.item.input_audio_transcription.delta","delta":"world","item_id":"item_2"}`, string(out))
}

// TestTranscriptionDashScopeRewritesDeclaredModel ensures a client-named
// TestTranscriptionDashScopeSessionTranslation covers the DashScope dialect's
// flat session.update shape: a client-declared model is dropped (the URL
// selects the model), flat fields are preserved, and a missing event_id is
// added because DashScope documents it for client events.
func TestTranscriptionDashScopeSessionTranslation(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "qwen3-asr-flash-realtime")

	out := relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":16000,"input_audio_transcription":{"model":"my-asr-model","language":"zh"}}}`))
	var envelope struct {
		EventID string `json:"event_id"`
		Session struct {
			InputAudioFormat        string `json:"input_audio_format"`
			SampleRate              int    `json:"sample_rate"`
			InputAudioTranscription struct {
				Model    string `json:"model"`
				Language string `json:"language"`
			} `json:"input_audio_transcription"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.NotEmpty(t, envelope.EventID, "DashScope client events carry an event_id")
	assert.Equal(t, "pcm", envelope.Session.InputAudioFormat)
	assert.Equal(t, 16000, envelope.Session.SampleRate)
	assert.Equal(t, "zh", envelope.Session.InputAudioTranscription.Language)
	assert.Empty(t, envelope.Session.InputAudioTranscription.Model, "the URL query selects the model")

	// Without a transcription block the flat fields pass through unchanged.
	out = relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":16000}}`))
	var flat struct {
		EventID string `json:"event_id"`
		Session struct {
			InputAudioFormat string `json:"input_audio_format"`
			SampleRate       int    `json:"sample_rate"`
			Audio            string `json:"audio"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &flat))
	assert.NotEmpty(t, flat.EventID)
	assert.Equal(t, "pcm", flat.Session.InputAudioFormat)
	assert.Equal(t, 16000, flat.Session.SampleRate)
}

// TestTranscriptionDashScopeTranslatesGASessionUpdate verifies that the public
// OpenAI GA transcription session shape is flattened for DashScope.
func TestTranscriptionDashScopeTranslatesGASessionUpdate(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "qwen3-asr-flash-realtime")

	input := `{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":16000},"transcription":{"model":"my-asr-model","language":"zh"},"turn_detection":null}}}}`
	out := relay.observeClient([]byte(input))

	var envelope struct {
		EventID string `json:"event_id"`
		Session struct {
			InputAudioFormat        string `json:"input_audio_format"`
			SampleRate              int    `json:"sample_rate"`
			InputAudioTranscription struct {
				Language string `json:"language"`
				Model    string `json:"model"`
			} `json:"input_audio_transcription"`
			TurnDetection json.RawMessage `json:"turn_detection"`
			Audio         json.RawMessage `json:"audio"`
			Type          string          `json:"type"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.NotEmpty(t, envelope.EventID)
	assert.Equal(t, "pcm", envelope.Session.InputAudioFormat)
	assert.Equal(t, 16000, envelope.Session.SampleRate)
	assert.Equal(t, "zh", envelope.Session.InputAudioTranscription.Language)
	assert.Empty(t, envelope.Session.InputAudioTranscription.Model)
	assert.JSONEq(t, `null`, string(envelope.Session.TurnDetection))
	assert.Empty(t, envelope.Session.Audio, "the nested GA object is replaced")
	assert.Empty(t, envelope.Session.Type)

	// Explicit flat fields win over the nested GA values.
	input = `{"type":"session.update","session":{"input_audio_format":"opus","sample_rate":8000,"audio":{"input":{"format":{"type":"audio/pcm","rate":16000}}}}}`
	out = relay.observeClient([]byte(input))
	require.NoError(t, json.Unmarshal(out, &envelope))
	assert.Equal(t, "opus", envelope.Session.InputAudioFormat)
	assert.Equal(t, 8000, envelope.Session.SampleRate)
}

// TestTranscriptionOpenAIDeltasPassThrough ensures OpenAI partial events are
// not rewritten.
func TestTranscriptionOpenAIDeltasPassThrough(t *testing.T) {
	relay := newTranscriptionRelay(openAITranscriptionDialect, "")
	input := `{"type":"conversation.item.input_audio_transcription.delta","item_id":"i1","delta":"hel"}`
	event, forward := relay.observeUpstream([]byte(input))
	require.True(t, forward)
	assert.JSONEq(t, input, string(event))
}

// TestAudioPayloadLength covers the allocation-free append length scan for
// compact and spaced JSON, and for events without an audio field.
func TestAudioPayloadLength(t *testing.T) {
	assert.Equal(t, 3, audioPayloadLength([]byte(`{"type":"input_audio_buffer.append","audio":"AAAA"}`)))
	assert.Equal(t, 3, audioPayloadLength([]byte(`{"type": "input_audio_buffer.append", "audio": "AAAA"}`)))
	assert.Equal(t, 3, audioPayloadLength([]byte("{\n  \"type\": \"input_audio_buffer.append\",\n  \"audio\":\t\"AAAA\"\n}")))
	assert.Equal(t, 0, audioPayloadLength([]byte(`{"type":"input_audio_buffer.append"}`)))
	// A unicode-escaped member name is the same JSON field.
	assert.Equal(t, 3, audioPayloadLength([]byte(`{"type":"input_audio_buffer.append","\u0061udio":"AAAA"}`)))
	// A nested same-name member must not shadow the top-level audio field.
	assert.Equal(t, 3, audioPayloadLength([]byte(`{"meta":{"audio":"ZZZZ"},"type":"input_audio_buffer.append","audio":"AAAA"}`)))
	// Escaped characters in the value are decoded by JSON before measuring.
	assert.Equal(t, 3, audioPayloadLength([]byte(`{"type":"input_audio_buffer.append","audio":"\u0041AAA"}`)))
	// A nested-only audio member is not the append payload.
	assert.Equal(t, 0, audioPayloadLength([]byte(`{"type":"input_audio_buffer.append","meta":{"audio":"AAAA"}}`)))
}

// TestTranscriptionDurationMeteringFormats covers the format table and the
// base64 length helper.
func TestTranscriptionDurationMeteringFormats(t *testing.T) {
	tests := []struct {
		format string
		want   int
	}{
		{format: "pcm16", want: 2},
		{format: "pcm", want: 2},
		{format: "audio/pcm", want: 2},
		{format: "g711_ulaw", want: 1},
		{format: "audio/pcma", want: 1},
		{format: "opus", want: 0},
		{format: "audio/opus", want: 0},
		{format: "", want: -1},
		{format: "unknown", want: -1},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, audioBytesPerSample(tt.format), tt.format)
	}

	assert.Equal(t, 0, decodedBase64Len(""))
	assert.Equal(t, 1, decodedBase64Len("AA=="))
	assert.Equal(t, 2, decodedBase64Len("AAA="))
	assert.Equal(t, 3, decodedBase64Len("AAAA"))
	assert.Equal(t, 32000, decodedBase64Len(base64.StdEncoding.EncodeToString(make([]byte, 32000))))
}

// TestTranscriptionOpusUsesWallClock ensures a compressed format is measured
// from its first to its last append, excluding idle time after the last chunk.
func TestTranscriptionOpusUsesWallClock(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"opus"}}`))
	// The format only becomes effective after the upstream confirms it.
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))
	chunk := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 64000)) + `"}`
	relay.observeClient([]byte(chunk))
	time.Sleep(20 * time.Millisecond)
	relay.observeClient([]byte(chunk))
	// Idle time after the last append must not be billed.
	time.Sleep(100 * time.Millisecond)
	snapshot := relay.snapshot()
	assert.Greater(t, snapshot.DurationSeconds, 0.0)
	assert.Less(t, snapshot.DurationSeconds, 0.1)
}

// TestTranscriptionCompressedUsesUpstreamDuration prefers the upstream's
// reported audio duration for compressed formats.
func TestTranscriptionCompressedUsesUpstreamDuration(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"opus"}}`))
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))
	relay.observeClient([]byte(`{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 64000)) + `"}`))
	relay.observeUpstream([]byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"你好","usage":{"duration":4}}`))
	snapshot := relay.snapshot()
	assert.InDelta(t, 4.0, snapshot.DurationSeconds, 0.01)
}

// TestTranscriptionFormatSwitchKeepsBothSegments verifies that switching between
// byte-measured and wall-clock formats accumulates both segments.
func TestTranscriptionFormatSwitchKeepsBothSegments(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")
	pcm := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 16000)) + `"}`

	// Default DashScope format: PCM16 16 kHz, 16000 bytes = 0.5 s.
	relay.observeClient([]byte(pcm))

	// Switch to opus: the PCM segment is flushed, then wall-clock appends.
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"opus"}}`))
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))
	relay.observeClient([]byte(`{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 64000)) + `"}`))
	time.Sleep(10 * time.Millisecond)
	relay.observeClient([]byte(`{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 64000)) + `"}`))

	// Switch back to PCM: the opus segment is flushed, then another 0.5 s.
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":16000}}`))
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))
	relay.observeClient([]byte(pcm))

	snapshot := relay.snapshot()
	assert.GreaterOrEqual(t, snapshot.DurationSeconds, 1.0)
	assert.Less(t, snapshot.DurationSeconds, 1.2)
}

// TestTranscriptionRejectedUpdateKeepsConfirmedFormat verifies that a rejected
// session.update does not change the metering format of later audio.
func TestTranscriptionRejectedUpdateKeepsConfirmedFormat(t *testing.T) {
	relay := newTranscriptionRelay(dashScopeTranscriptionDialect, "")

	// A valid 8 kHz update is confirmed first.
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":8000}}`))
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))

	// A later invalid update is rejected by the upstream.
	relay.observeClient([]byte(`{"type":"session.update","session":{"input_audio_format":"pcm","sample_rate":44100}}`))
	relay.observeUpstream([]byte(`{"type":"error","error":{"code":"InvalidParameter"}}`))

	relay.observeClient([]byte(`{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 16000)) + `"}`))
	snapshot := relay.snapshot()
	// 16000 bytes at the confirmed 8 kHz PCM16 = 1.0 s, not 44100-based.
	assert.InDelta(t, 1.0, snapshot.DurationSeconds, 0.01)
}

// TestTranscriptionG711DefaultsTo8kHz ensures G.711 audio, whose GA format
// carries no rate field, is metered at its fixed 8 kHz rate.
func TestTranscriptionG711DefaultsTo8kHz(t *testing.T) {
	relay := newTranscriptionRelay(openAITranscriptionDialect, "")
	relay.observeClient([]byte(`{"type":"session.update","session":{"audio":{"input":{"format":{"type":"audio/pcmu"}}}}}`))
	relay.observeUpstream([]byte(`{"type":"session.updated"}`))
	relay.observeClient([]byte(`{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 8000)) + `"}`))
	snapshot := relay.snapshot()
	assert.InDelta(t, 1.0, snapshot.DurationSeconds, 0.01)
}

// TestRealtimeConversationSessionUnaffectedByTranscription verifies that the
// existing speech-to-speech session keeps its upstream URL and event flow when
// no intent is requested, so both session types share the route safely.
func TestRealtimeConversationSessionUnaffectedByTranscription(t *testing.T) {
	upstreamURL, upstream := newScriptedUpstream(t, func(conn *websocket.Conn, eventType string, _ []byte) {
		if eventType == "session.update" {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.updated"}`))
		}
	})
	planner := &fakePlanner{target: testModelTarget(upstreamURL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{})
	defer gateway.Close()

	// No ?intent= parameter: this is the omni speech-to-speech session.
	client := dialTranscriptionClient(t, gateway.URL, "model=my-realtime-model", nil)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{"modalities":["audio","text"]}}`)))
	require.JSONEq(t, `{"type":"session.updated"}`, string(readClientEvent(t, client)))

	waitFor(t, func() bool { return upstream.getQuery() != nil })
	query := upstream.getQuery()
	assert.Equal(t, "qwen3.5-omni-flash-realtime", query.Get("model"))
	assert.Empty(t, query.Get("intent"))
}

// TestRealtimeExtractUnsupportedIntent rejects intents other than transcription.
func TestRealtimeExtractUnsupportedIntent(t *testing.T) {
	gateway := newTestGateway(t, &fakePlanner{}, Deps{})
	defer gateway.Close()

	resp, err := http.Get(gateway.URL + "/v1/realtime?model=m&intent=translation")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "unsupported_intent", body.Error.Code)
}

// TestResolveTranscriptionDialect covers provider and host detection.
func TestResolveTranscriptionDialect(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		target   string
		wantName string
	}{
		{name: "dashscope provider", provider: "dashscope", target: "https://x/realtime", wantName: "dashscope"},
		{name: "aliyun host", target: "https://ws.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime", wantName: "dashscope"},
		{name: "openai provider", provider: "openai", target: "https://x/realtime", wantName: "openai"},
		{name: "openai host", target: "https://api.openai.com/v1/realtime", wantName: "openai"},
		{name: "unknown defaults to generic", provider: "custom", target: "https://x/realtime", wantName: "generic"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := &types.Model{}
			model.Provider = tt.provider
			target := &types.ModelTarget{Model: model, Target: tt.target}
			assert.Equal(t, tt.wantName, resolveTranscriptionDialect(target).name)
		})
	}
}
