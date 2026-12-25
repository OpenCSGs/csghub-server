package handler

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestSpeechPipelineHandler_ExecuteSensitiveGate verifies that the speech
// prompt check honors the model-level sensitive-check enrollment and that the
// request still reaches the upstream when the check is disabled.
func TestSpeechPipelineHandler_ExecuteSensitiveGate(t *testing.T) {
	newMeta := func() *types.RequestMetadata {
		return &types.RequestMetadata{
			Model:    "tts-model",
			Task:     "speech",
			TenantID: "testuuid",
			ParsedBody: &speechParsedBody{Req: &types.SpeechRequest{
				Model: "tts-model",
				Input: "hello",
			}},
		}
	}
	newModel := func(enrolled bool) *types.Model {
		return &types.Model{
			BaseModel:         types.BaseModel{ID: "tts-model", Task: string(commontypes.TextToSpeech)},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: enrolled},
		}
	}
	newRequest := func() *http.Request {
		return &http.Request{
			Method: http.MethodPost,
			URL:    &url.URL{Path: "/v1/audio/speech"},
			Header: http.Header{},
			Body:   http.NoBody,
		}
	}

	t.Run("model with sensitive check disabled skips moderation", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &speechPipelineHandler{handler: tester.handler}
		// A disabled model must not even query the whitelist store.
		tester.mocks.whitelistRule.ExpectedCalls = nil

		var upstreamHits int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&upstreamHits, 1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}))
		defer upstream.Close()

		c.Request = newRequest()
		p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:     newModel(false),
			Upstream:  commontypes.UpstreamConfig{Provider: "test-provider"},
			Target:    upstream.URL,
			ModelName: "tts-model",
		}}

		err := pipeline.Execute(c, newMeta(), p)
		assert.NoError(t, err)
		assert.Equal(t, int32(1), atomic.LoadInt32(&upstreamHits))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		tester.mocks.moderationComp.AssertNotCalled(t, "CheckImagePrompts", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("enrolled model blocks a sensitive prompt before the upstream call", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &speechPipelineHandler{handler: tester.handler}
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().
			ListBySensitiveCheckTargets(mock.Anything, []string{"tts-model", "test-provider"}, "tts-model").
			Return(nil, nil).Once()
		tester.mocks.moderationComp.EXPECT().
			CheckImagePrompts(mock.Anything, "hello", "testuuid").
			Return(&rpc.CheckResult{IsSensitive: true, Reason: "blocked"}, nil).Once()

		var upstreamHits int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&upstreamHits, 1)
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		c.Request = newRequest()
		p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:     newModel(true),
			Upstream:  commontypes.UpstreamConfig{Provider: "test-provider"},
			Target:    upstream.URL,
			ModelName: "tts-model",
		}}

		err := pipeline.Execute(c, newMeta(), p)
		assert.NoError(t, err)
		assert.Equal(t, int32(0), atomic.LoadInt32(&upstreamHits))
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), types.ErrCodeContentPolicyViolation)
	})
}

func newSpeechExtractContext(t *testing.T, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, w
}

// TestSpeechPipelineHandler_ExtractNormalizesStreaming covers the OpenAI
// stream_format/legacy stream aliasing and the custom voice object form.
func TestSpeechPipelineHandler_ExtractNormalizesStreaming(t *testing.T) {
	h := &speechPipelineHandler{handler: &OpenAIHandlerImpl{}}
	c, _ := newSpeechExtractContext(t, `{"model":"tts-model","input":"hi","stream":true,"voice":{"id":"voice_1234"}}`)

	meta, err := h.Extract(c)
	assert.NoError(t, err)
	assert.True(t, meta.Streaming)
	assert.True(t, meta.ResponseStreaming)

	parsed, ok := meta.ParsedBody.(*speechParsedBody)
	assert.True(t, ok)
	assert.Equal(t, new(speechStreamFormatSSE), parsed.Req.StreamFormat)
	assert.JSONEq(t, `{"id":"voice_1234"}`, string(parsed.Req.Voice))
}

// TestSpeechPipelineHandler_ExtractRawAudioStreaming covers the raw audio
// stream: it is streamed for metrics/TTFT purposes but must not flip the
// SSE-only Streaming flag that selects the moderation mode.
func TestSpeechPipelineHandler_ExtractRawAudioStreaming(t *testing.T) {
	h := &speechPipelineHandler{handler: &OpenAIHandlerImpl{}}
	c, _ := newSpeechExtractContext(t, `{"model":"tts-model","input":"hi","response_format":"pcm","stream_format":"audio"}`)

	meta, err := h.Extract(c)
	assert.NoError(t, err)
	assert.False(t, meta.Streaming)
	assert.True(t, meta.ResponseStreaming)
	assert.True(t, meta.MetricsStreaming())
}

func TestSpeechPipelineHandler_ExplicitAudioOverridesLegacyStream(t *testing.T) {
	h := &speechPipelineHandler{handler: &OpenAIHandlerImpl{}}
	c, _ := newSpeechExtractContext(t, `{"model":"tts-model","input":"hi","stream":true,"stream_format":"audio"}`)
	meta, err := h.Extract(c)
	if assert.NoError(t, err) {
		assert.False(t, meta.Streaming)
		assert.True(t, meta.MetricsStreaming())
	}
}

func TestSpeechPipelineHandler_ExtractRejectsUnsupportedParameters(t *testing.T) {
	h := &speechPipelineHandler{handler: &OpenAIHandlerImpl{}}

	cases := []struct {
		name string
		body string
		want string
	}{
		{"response_format", `{"model":"m","input":"hi","response_format":"ogg"}`, "unsupported response_format"},
		{"stream_format", `{"model":"m","input":"hi","stream_format":"chunked"}`, "unsupported stream_format"},
		{"empty response_format", `{"model":"m","input":"hi","response_format":""}`, "unsupported response_format"},
		{"blank stream_format", `{"model":"m","input":"hi","stream":true,"stream_format":" "}`, "unsupported stream_format"},
		{"zero speed", `{"model":"m","input":"hi","speed":0}`, "unsupported speed"},
		{"speed", `{"model":"m","input":"hi","speed":9}`, "unsupported speed"},
		{"voice", `{"model":"m","input":"hi","voice":{"name":"x"}}`, "voice object must contain a non-empty"},
		{"voice id must match the JSON key", `{"model":"m","input":"hi","voice":{"ID":"x"}}`, "voice object must contain a non-empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newSpeechExtractContext(t, tc.body)
			_, err := h.Extract(c)
			assert.Error(t, err)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

// TestSpeechPipelineHandler_ExecuteForwardsStreamingFields verifies that the
// normalized streaming fields and the custom voice object reach the backend.
func TestSpeechPipelineHandler_ExecuteForwardsStreamingFields(t *testing.T) {
	tester, c, _ := setupTest(t)
	pipeline := &speechPipelineHandler{handler: tester.handler}
	tester.mocks.whitelistRule.ExpectedCalls = nil

	var forwarded map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&forwarded)
		// Non-2xx keeps the asynchronous usage recorder out of this test while
		// still proving the forwarded request body.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer upstream.Close()

	c.Request = &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Path: "/v1/audio/speech"},
		Header: http.Header{},
		Body:   http.NoBody,
	}
	meta := &types.RequestMetadata{
		Model:     "tts-model",
		Task:      "speech",
		TenantID:  "testuuid",
		Streaming: true,
		ParsedBody: &speechParsedBody{Req: &types.SpeechRequest{
			Model:        "tts-model",
			Input:        "hello",
			Voice:        json.RawMessage(`{"id":"voice_1234"}`),
			Stream:       true,
			StreamFormat: new(speechStreamFormatSSE),
		}},
	}
	p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "tts-model", Task: string(commontypes.TextToSpeech)},
		},
		Upstream:  commontypes.UpstreamConfig{Provider: "test-provider"},
		Target:    upstream.URL,
		ModelName: "backend-model",
	}}

	err := pipeline.Execute(c, meta, p)
	assert.NoError(t, err)
	assert.Equal(t, "backend-model", forwarded["model"])
	assert.Equal(t, speechStreamFormatSSE, forwarded["stream_format"])
	assert.Equal(t, map[string]any{"id": "voice_1234"}, forwarded["voice"])
}

func TestSpeechPipelineHandler_StreamsRawAudioBeforeUpstreamCompletes(t *testing.T) {
	tester, _, _ := setupTest(t)
	pipeline := &speechPipelineHandler{handler: tester.handler}
	tester.mocks.whitelistRule.ExpectedCalls = nil

	const first, last = "first", "last"
	const tokenID = int64(42)
	continueUpstream := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.Itoa(len(first)+len(last)))
		_, _ = io.WriteString(w, first)
		w.(http.Flusher).Flush()
		select {
		case <-continueUpstream:
			_, _ = io.WriteString(w, last)
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()

	model := &types.Model{BaseModel: types.BaseModel{ID: "tts-model", Task: string(commontypes.TextToSpeech)}}
	usageRecorded := make(chan struct{})
	tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(
		mock.Anything, mock.Anything, model, "backend-model", mock.Anything, tokenID,
	).Run(func(context.Context, string, *types.Model, string, *token.Usage, int64) {
		close(usageRecorded)
	}).Return(nil).Once()

	router := gin.New()
	router.POST("/v1/audio/speech", func(c *gin.Context) {
		httpbase.SetCurrentTokenID(c, tokenID)
		meta, err := pipeline.Extract(c)
		if !assert.NoError(t, err) {
			return
		}
		assert.True(t, meta.MetricsStreaming())
		plan := &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:     model,
			Target:    upstream.URL,
			ModelName: "backend-model",
		}}
		assert.NoError(t, pipeline.Execute(c, meta, plan))
	})
	gateway := httptest.NewServer(router)
	defer gateway.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+"/v1/audio/speech",
		strings.NewReader(`{"model":"tts-model","input":"你好","stream_format":"audio"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := gateway.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	buf := make([]byte, len(first))
	_, err = io.ReadFull(resp.Body, buf)
	require.NoError(t, err, "the first chunk must arrive before upstream completion")
	require.Equal(t, first, string(buf))
	continueUpstream <- struct{}{}
	tail, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, last, string(tail))
	select {
	case <-usageRecorded:
	case <-ctx.Done():
		t.Fatal("speech usage was not recorded")
	}
}

func TestSpeechTraceMetadata(t *testing.T) {
	req := &types.SpeechRequest{
		Voice:          json.RawMessage(`"alloy"`),
		ResponseFormat: new("pcm"),
		StreamFormat:   new("sse"),
	}
	require.Equal(t, map[string]any{
		"aigateway.audio.voice":           "alloy",
		"aigateway.audio.response_format": "pcm",
		"aigateway.audio.stream_format":   "sse",
	}, speechTraceMetadata(req))

	req.Voice = json.RawMessage(`{"id":"custom-voice-id"}`)
	require.NotContains(t, speechTraceMetadata(req), "aigateway.audio.voice")
}

func testTTSWAV(pcm []byte) []byte {
	const sampleRate = 24000
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+len(pcm)))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], sampleRate)
	binary.LittleEndian.PutUint32(wav[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	copy(wav[44:], pcm)
	return wav
}

func TestSpeechPipelineHandler_ExecuteDashScopeAdapter(t *testing.T) {
	wav := testTTSWAV([]byte{1, 2, 3, 4})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, types.DashScopeTTSNativePath, r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "qwen3-tts-flash", body["model"])
		input := body["input"].(map[string]any)
		require.Equal(t, "你好", input["text"])
		require.Equal(t, "Cherry", input["voice"])
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"output":{"audio":{"data":%q}},"usage":{"characters":7}}`, base64.StdEncoding.EncodeToString(wav))
	}))
	defer upstream.Close()

	tester, c, w := setupTest(t)
	tester.mocks.whitelistRule.ExpectedCalls = nil
	usageCh := make(chan *token.Usage, 1)
	tester.mocks.openAIComp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Run(func(_ context.Context, _ string, _ *types.Model, _ string, usage *token.Usage, _ int64) {
			usageCh <- usage
		}).Return(nil).Maybe()

	c.Request = &http.Request{Method: http.MethodPost, URL: &url.URL{Path: "/v1/audio/speech"}, Header: http.Header{}, Body: http.NoBody}
	meta := &types.RequestMetadata{
		Model: "qwen3-tts-flash", Task: "speech", TenantID: "testuuid",
		ParsedBody: &speechParsedBody{Req: &types.SpeechRequest{
			Model: "qwen3-tts-flash", Input: "你好", Voice: json.RawMessage(`"Cherry"`),
		}},
	}
	p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "qwen3-tts-flash", Task: string(commontypes.TextToSpeech)},
		},
		Upstream:  commontypes.UpstreamConfig{Provider: "dashscope"},
		Target:    upstream.URL + types.DashScopeTTSNativePath,
		ModelName: "qwen3-tts-flash",
	}}

	err := (&speechPipelineHandler{handler: tester.handler}).Execute(c, meta, p)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "audio/wav", w.Header().Get("Content-Type"))
	require.Equal(t, wav, w.Body.Bytes())

	select {
	case usage := <-usageCh:
		require.Equal(t, int64(7), usage.TotalTokens)
		require.Equal(t, int64(7), usage.CompletionTokens)
	case <-time.After(2 * time.Second):
		t.Fatal("dashscope speech usage was not recorded")
	}
}
