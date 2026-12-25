package dashscope

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func testDashScopeModelTarget(endpoint string) *types.ModelTarget {
	return &types.ModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "qwen3-tts-flash", Task: string(commontypes.TextToSpeech)},
			ExternalModelInfo: types.ExternalModelInfo{
				Provider: "dashscope",
				AuthHead: `{"Authorization":"Bearer sk-test"}`,
			},
			Endpoint: endpoint,
		},
		Upstream:  commontypes.UpstreamConfig{Provider: "dashscope"},
		Target:    endpoint,
		ModelName: "qwen3-tts-flash",
	}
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

func newSpeechAdapterContext(method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	return c, w
}

func TestMatches(t *testing.T) {
	for _, provider := range []string{
		"dashscope", "DashScope", "aliyun", "aliyuncs", "bailian", "alibaba",
		"ali", "ali-cs", "ali_cs", "alics", "aliyun-cs", "ModelScope", "modelscope",
		"阿里", "阿里云", "百炼", "阿里 CS",
	} {
		require.True(t, Matches(Target{Provider: provider}), provider)
	}
	for _, provider := range []string{"openai", "vllm", "fake", "custom", "azure"} {
		require.False(t, Matches(Target{Provider: provider, URL: "https://example.com/v1/audio/speech"}), provider)
	}
	require.True(t, Matches(Target{URL: "https://ws-example.cn-beijing.maas.aliyuncs.com"}))
	require.True(t, Matches(Target{URL: "https://proxy.example.com/api/v1/services/aigc/multimodal-generation/generation"}))
	// Realtime endpoints are not treated as the non-realtime TTS adapter.
	require.False(t, types.IsDashScopeTTSURL("wss://ws-example.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime"))
	require.False(t, Matches(Target{URL: "https://example.com/v1/audio/speech"}))
}

func TestDashScopeTTSEndpoint(t *testing.T) {
	require.Equal(t,
		"https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation",
		types.DashScopeTTSEndpoint("https://dashscope.aliyuncs.com"))
	require.Equal(t,
		"https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation",
		types.DashScopeTTSEndpoint("https://dashscope.aliyuncs.com/api/v1"))
	native := "https://ws-example.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation"
	require.Equal(t, native, types.DashScopeTTSEndpoint(native))
}

func TestBuildDashScopeTTSRequest(t *testing.T) {
	req := &types.SpeechRequest{
		Model:   "qwen3-tts-flash",
		Input:   "你好",
		Voice:   json.RawMessage(`"Cherry"`),
		RawJSON: json.RawMessage(`{"language_type":"Chinese"}`),
	}
	out, err := buildDashScopeTTSRequest(req, "qwen3-tts-flash")
	require.NoError(t, err)
	require.Equal(t, "qwen3-tts-flash", out.Model)
	require.Equal(t, "你好", out.Input.Text)
	require.Equal(t, "Cherry", out.Input.Voice)
	require.Equal(t, "Chinese", out.Input.LanguageType)

	// Voice object is accepted and reduced to its id.
	req.Voice = json.RawMessage(`{"id":"Serena"}`)
	out, err = buildDashScopeTTSRequest(req, "qwen3-tts-flash")
	require.NoError(t, err)
	require.Equal(t, "Serena", out.Input.Voice)

	// Unsupported parameters get explicit errors.
	notWav := "mp3"
	speed := 2.0
	for name, mutate := range map[string]func(*types.SpeechRequest){
		"response_format": func(r *types.SpeechRequest) { r.ResponseFormat = &notWav },
		"speed":           func(r *types.SpeechRequest) { r.Speed = &speed },
		"instructions": func(r *types.SpeechRequest) {
			r.RawJSON = json.RawMessage(`{"instructions":"speak calmly"}`)
		},
		"unknown":  func(r *types.SpeechRequest) { r.RawJSON = json.RawMessage(`{"task_type":"Base"}`) },
		"no voice": func(r *types.SpeechRequest) { r.Voice = nil },
		"bad json": func(r *types.SpeechRequest) { r.RawJSON = json.RawMessage(`{`) },
	} {
		r := &types.SpeechRequest{Model: "m", Input: "你好", Voice: json.RawMessage(`"Cherry"`)}
		mutate(r)
		_, err := buildDashScopeTTSRequest(r, "qwen3-tts-flash")
		require.Error(t, err, name)
	}
}

func TestDashScopeNonStreamReturnsFetchedAudio(t *testing.T) {
	wav := testTTSWAV([]byte{1, 2, 3, 4})
	audioServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/audio.wav", r.URL.Path)
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	}))
	defer audioServer.Close()

	dashscope := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/services/aigc/multimodal-generation/generation", r.URL.Path)
		require.Equal(t, "Bearer sk-test", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "qwen3-tts-flash", body["model"])
		input := body["input"].(map[string]any)
		require.Equal(t, "你好", input["text"])
		require.Equal(t, "Cherry", input["voice"])
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status_code":200,"output":{"finish_reason":"stop","audio":{"url":%q}},"usage":{"characters":11}}`, audioServer.URL+"/audio.wav")
	}))
	defer dashscope.Close()

	mt := testDashScopeModelTarget(dashscope.URL + "/api/v1/services/aigc/multimodal-generation/generation")
	req := &types.SpeechRequest{Model: "qwen3-tts-flash", Input: "你好", Voice: json.RawMessage(`"Cherry"`)}
	payload, err := buildDashScopeTTSRequest(req, mt.ModelName)
	require.NoError(t, err)
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
	counter := token.NewAudioUsageCounter(nil)
	counter.Text(req.Input)
	status := dashScopeNonStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target), body, req.Input, counter)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "audio/wav", w.Header().Get("Content-Type"))
	require.Equal(t, wav, w.Body.Bytes())

	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(11), usage.TotalTokens)
	require.Equal(t, int64(11), usage.CompletionTokens)
	require.Equal(t, "audio", usage.DataType)
}

func TestDashScopeNonStreamBase64DataAndError(t *testing.T) {
	wav := testTTSWAV([]byte{9, 8, 7, 6})
	b64 := base64.StdEncoding.EncodeToString(wav)
	t.Run("base64 data", func(t *testing.T) {
		dashscope := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"output":{"audio":{"data":%q}},"usage":{"characters":4}}`, b64)
		}))
		defer dashscope.Close()
		mt := testDashScopeModelTarget(dashscope.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		counter := token.NewAudioUsageCounter(nil)
		status := dashScopeNonStream(c, context.Background(), mt,
			types.DashScopeTTSEndpoint(mt.Target), []byte(`{"model":"qwen3-tts-flash","input":{"text":"你好","voice":"Cherry"}}`), "你好", counter)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, wav, w.Body.Bytes())
	})

	t.Run("upstream error maps to openai error", func(t *testing.T) {
		dashscope := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"InvalidParameter","message":"voice not found"}`))
		}))
		defer dashscope.Close()
		mt := testDashScopeModelTarget(dashscope.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		status := dashScopeNonStream(c, context.Background(), mt,
			types.DashScopeTTSEndpoint(mt.Target), []byte(`{}`), "你好", token.NewAudioUsageCounter(nil))
		require.Equal(t, http.StatusBadRequest, status)
		var out struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, types.ErrCodeInvalidRequest, out.Error.Code)
		require.Contains(t, out.Error.Message, "voice not found")
	})
}

func streamDashScopeChunks(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	wav := testTTSWAV([]byte{1, 2})
	chunks := []string{
		base64.StdEncoding.EncodeToString(wav),
		base64.StdEncoding.EncodeToString([]byte{3, 4, 5, 6}),
	}
	for _, chunk := range chunks {
		fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":%q}},\"usage\":null}\n\n", chunk)
		if flusher != nil {
			flusher.Flush()
		}
	}
	fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"stop\",\"audio\":{\"url\":\"https://example.com/a.wav\"}},\"usage\":{\"characters\":12}}\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func TestDashScopeStreamAudioAndSSE(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "enable", r.Header.Get("X-DashScope-SSE"))
		streamDashScopeChunks(w)
	}))
	defer upstream.Close()
	mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
	body := []byte(`{"model":"qwen3-tts-flash","input":{"text":"你好","voice":"Cherry"}}`)

	t.Run("raw audio", func(t *testing.T) {
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		counter := token.NewAudioUsageCounter(nil)
		status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target), body, streamFormatAudio, "你好", counter)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "audio/wav", w.Header().Get("Content-Type"))
		want := append(testTTSWAV([]byte{1, 2}), 3, 4, 5, 6)
		require.Equal(t, want, w.Body.Bytes())
		usage, err := counter.Usage(context.Background())
		require.NoError(t, err)
		require.Equal(t, int64(12), usage.TotalTokens)
		require.Greater(t, usage.Duration, 0.0)
	})

	t.Run("sse events", func(t *testing.T) {
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		counter := token.NewAudioUsageCounter(nil)
		status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target), body, streamFormatSSE, "你好", counter)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
		var events []map[string]any
		scanner := bufio.NewScanner(bytes.NewReader(w.Body.Bytes()))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "data:") {
				var event map[string]any
				require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &event))
				events = append(events, event)
			}
		}
		require.NoError(t, scanner.Err())
		require.Len(t, events, 3)
		require.Equal(t, "speech.audio.delta", events[0]["type"])
		require.Equal(t, "speech.audio.delta", events[1]["type"])
		require.Equal(t, "speech.audio.done", events[2]["type"])
		require.Equal(t, float64(12), events[2]["characters"])
	})
}

func TestDashScopeStreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"InvalidApiKey","message":"invalid api key"}`))
	}))
	defer upstream.Close()
	mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
	c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
	status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target),
		[]byte(`{}`), streamFormatSSE, "你好", token.NewAudioUsageCounter(nil))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Contains(t, w.Body.String(), "invalid api key")
}

func TestVoicesResponse(t *testing.T) {
	resp := VoicesResponse()
	require.NotEmpty(t, resp.Voices)
	var names []string
	for _, v := range resp.Voices {
		names = append(names, v.Name)
	}
	require.Contains(t, names, "Cherry")
	require.Contains(t, names, "Serena")
}

func TestDashScopeStreamMidStreamErrorDoesNotReturn200OrDone(t *testing.T) {
	wav := testTTSWAV([]byte{1, 2, 3, 4})
	chunk := base64.StdEncoding.EncodeToString(wav)

	t.Run("upstream error event after first chunk", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":%q}}}\n\n", chunk)
			fmt.Fprintf(w, "data: {\"status_code\":429,\"code\":\"Throttling.RateQuota\",\"message\":\"rate limited\"}\n\n")
		}))
		defer upstream.Close()

		mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target),
			[]byte(`{}`), streamFormatSSE, "你好", token.NewAudioUsageCounter(nil))
		require.Equal(t, http.StatusTooManyRequests, status)
		body := w.Body.String()
		require.Contains(t, body, "event: speech.audio.delta")
		require.Contains(t, body, "event: speech.audio.error")
		require.NotContains(t, body, "event: speech.audio.done")
	})

	t.Run("invalid base64 after first chunk", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":%q}}}\n\n", chunk)
			fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":\"!!!not-base64!!!\"}}}\n\n")
		}))
		defer upstream.Close()

		mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target),
			[]byte(`{}`), streamFormatSSE, "你好", token.NewAudioUsageCounter(nil))
		require.Equal(t, http.StatusBadGateway, status)
		body := w.Body.String()
		require.Contains(t, body, "event: speech.audio.error")
		require.NotContains(t, body, "event: speech.audio.done")
	})

	t.Run("scanner error on oversized line emits error not done", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":%q}}}\n\n", chunk)
			_, _ = w.Write([]byte("data: " + strings.Repeat("a", dashScopeMaxSSELineBytes+128) + "\n\n"))
		}))
		defer upstream.Close()

		mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target),
			[]byte(`{}`), streamFormatSSE, "你好", token.NewAudioUsageCounter(nil))
		require.Equal(t, http.StatusBadGateway, status)
		body := w.Body.String()
		require.Contains(t, body, "event: speech.audio.delta")
		require.Contains(t, body, "event: speech.audio.error")
		require.NotContains(t, body, "event: speech.audio.done")
	})

	t.Run("client cancellation mid-stream returns 499 without done", func(t *testing.T) {
		firstSent := make(chan struct{})
		release := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"null\",\"audio\":{\"data\":%q}}}\n\n", chunk)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(firstSent)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			upstream.Close()
		}()

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-firstSent
			cancel()
		}()

		mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
		c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
		status := dashScopeStream(c, ctx, mt, types.DashScopeTTSEndpoint(mt.Target),
			[]byte(`{}`), streamFormatSSE, "你好", token.NewAudioUsageCounter(nil))
		require.Equal(t, statusClientClosedRequest, status)
		require.NotContains(t, w.Body.String(), "event: speech.audio.done")
	})
}

func TestDashScopeStreamTerminalURLWithoutDataChunks(t *testing.T) {
	wav := testTTSWAV([]byte{5, 6, 7, 8})
	audioServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	}))
	defer audioServer.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"output\":{\"finish_reason\":\"stop\",\"audio\":{\"url\":%q}},\"usage\":{\"characters\":9}}\n\n", audioServer.URL+"/a.wav")
	}))
	defer upstream.Close()

	mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
	c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
	counter := token.NewAudioUsageCounter(nil)
	status := dashScopeStream(c, context.Background(), mt, types.DashScopeTTSEndpoint(mt.Target),
		[]byte(`{}`), streamFormatAudio, "你好", counter)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, wav, w.Body.Bytes())
	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(9), usage.TotalTokens)
}

func TestFetchDashScopeAudioEnforcesMaxBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 256))
	}))
	defer server.Close()

	_, err := fetchDashScopeAudio(context.Background(), server.URL+"/big.wav", 128)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds limit")

	got, err := fetchDashScopeAudio(context.Background(), server.URL+"/ok.wav", 256)
	require.NoError(t, err)
	require.Len(t, got, 256)
}

func TestDashScopeStreamRequiresIntactEventsAndStop(t *testing.T) {
	const first = "data: {\"output\":{\"audio\":{\"data\":\"YQ==\"}}}\n\n"
	const stop = "data: {\"output\":{\"finish_reason\":\"stop\"},\"usage\":{\"characters\":2}}\n\n"
	for _, format := range []string{streamFormatAudio, streamFormatSSE} {
		for _, tc := range []struct {
			name, tail string
			status     int
		}{
			{"eof", "", 502}, {"malformed", "data: {\n\n" + stop, 502}, {"stop", stop, 200},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, first+tc.tail)
				}))
				defer upstream.Close()
				c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
				mt := testDashScopeModelTarget(upstream.URL + types.DashScopeTTSNativePath)
				require.Equal(t, tc.status, dashScopeStream(c, c.Request.Context(), mt, mt.Target, []byte("{}"), format, "hi", nil))
				if format == streamFormatAudio {
					require.Equal(t, "a", w.Body.String())
					return
				}
				require.Equal(t, tc.status == 200, strings.Contains(w.Body.String(), "event: speech.audio.done"))
				require.Equal(t, tc.status == 502, strings.Contains(w.Body.String(), "event: speech.audio.error"))
			})
		}
	}
}

type failedSpeechWriter struct {
	gin.ResponseWriter
	failAt, writes int
}

func (w *failedSpeechWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, http.ErrAbortHandler
	}
	return w.ResponseWriter.Write(p)
}

func TestDashScopeDeliveryWriteFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"output\":{\"audio\":{\"data\":\"YQ==\"},\"finish_reason\":\"stop\"}}\n\n")
			return
		}
		fmt.Fprint(w, `{"output":{"audio":{"data":"YQ=="}}}`)
	}))
	defer upstream.Close()
	for _, tc := range []struct {
		path, format string
		failAt       int
	}{
		{"/json", "", 1}, {"/json", streamFormatAudio, 1}, {"/json", streamFormatSSE, 1}, {"/json", streamFormatSSE, 2},
		{"/stream", streamFormatAudio, 1}, {"/stream", streamFormatSSE, 1}, {"/stream", streamFormatSSE, 2},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", tc.path, tc.format, tc.failAt), func(t *testing.T) {
			c, w := newSpeechAdapterContext(http.MethodPost, "/v1/audio/speech")
			writer := &failedSpeechWriter{ResponseWriter: c.Writer, failAt: tc.failAt}
			c.Writer = writer
			mt := testDashScopeModelTarget(upstream.URL + tc.path)
			var status int
			if tc.format == "" {
				status = dashScopeNonStream(c, c.Request.Context(), mt, mt.Target, []byte("{}"), "hi", nil)
			} else {
				status = dashScopeStream(c, c.Request.Context(), mt, mt.Target, []byte("{}"), tc.format, "hi", nil)
			}
			require.Equal(t, 502, status)
			require.Equal(t, tc.failAt, writer.writes)
			require.NotContains(t, w.Body.String(), "speech.audio.done")
		})
	}
}

func TestAudioDownloadFailureHidesSignedURL(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := fetchDashScopeAudio(ctx, "https://example.invalid/file?signature=secret", 100)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	require.NotContains(t, err.Error(), "example.invalid")
}
