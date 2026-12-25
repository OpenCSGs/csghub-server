package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/adapter/text2video"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestStreamVideoDownloadURL_Success(t *testing.T) {
	videoContent := "fake-video-bytes"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(videoContent))
	}))
	defer upstream.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, upstream.URL+"/path/to/video.mp4")

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, videoContent, w.Body.String())
	require.Equal(t, "video/mp4", w.Header().Get("Content-Type"))
}

func TestStreamVideoDownloadURL_InvalidURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, "://invalid-url")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "internal_error")
}

func TestStreamVideoDownloadURL_UpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}))
	defer upstream.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, upstream.URL+"/path/to/missing-video.mp4")

	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestStreamVideoDownloadURL_PreservesProviderSignedJWTQueryAndStripsCallerCredentials(t *testing.T) {
	const videoContent = "signed-video-bytes"

	t.Run("preserves provider jwt and jwt_token query params while never forwarding caller query or credentials", func(t *testing.T) {
		var gotPath, gotRawQuery, gotAuth, gotCookie, gotRange string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotRawQuery = r.URL.RawQuery
			gotAuth = r.Header.Get("Authorization")
			gotCookie = r.Header.Get("Cookie")
			gotRange = r.Header.Get("Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(videoContent))
		}))
		defer upstream.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(
			http.MethodGet,
			"/v1/video/generations/vid-1/content?jwt=caller-jwt&jwt_token=caller-jwt-token&caller_extra=leak",
			nil,
		)
		c.Request.Header.Set("Authorization", "Bearer caller-secret")
		c.Request.Header.Set("Cookie", "opencsg_jwt_session=caller-session")
		c.Request.Header.Set("Range", "bytes=0-17")

		const providerQuery = "jwt=provider-signed-jwt&jwt_token=provider-signed-token&expires=1799999999&sig=abc%2B123"
		streamVideoDownloadURL(c, upstream.URL+"/files/video.mp4?"+providerQuery)

		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, videoContent, w.Body.String())
		require.Equal(t, "/files/video.mp4", gotPath)
		require.Equal(t, providerQuery, gotRawQuery)
		require.NotContains(t, gotRawQuery, "caller-jwt")
		require.NotContains(t, gotRawQuery, "caller_extra")
		require.Empty(t, gotAuth)
		require.Empty(t, gotCookie)
		require.Equal(t, "bytes=0-17", gotRange)
	})

	t.Run("does not forward caller query params when provider download URL has no query", func(t *testing.T) {
		var gotPath, gotRawQuery string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotRawQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(videoContent))
		}))
		defer upstream.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(
			http.MethodGet,
			"/v1/video/generations/vid-1/content?jwt=caller-jwt&jwt_token=caller-jwt-token&variant=video",
			nil,
		)

		streamVideoDownloadURL(c, upstream.URL+"/files/plain.mp4")

		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "/files/plain.mp4", gotPath)
		require.Empty(t, gotRawQuery)
	})
}

func TestApplyBilledVideoSpec(t *testing.T) {
	input := &createVideoInput{adapterReq: types.VideoGenerationRequest{Prompt: "a fox"}}
	applyBilledVideoSpec(input, &text2video.ProviderRequest{BilledSize: "1344x768", BilledSeconds: 5})
	require.Equal(t, "1344x768", input.adapterReq.Size)
	require.Equal(t, int64(5), input.adapterReq.Seconds)

	// Adapters that do not report a spec leave the caller's values alone.
	input = &createVideoInput{adapterReq: types.VideoGenerationRequest{Size: "720x1280", Seconds: 10}}
	applyBilledVideoSpec(input, &text2video.ProviderRequest{})
	require.Equal(t, "720x1280", input.adapterReq.Size)
	require.Equal(t, int64(10), input.adapterReq.Seconds)
}

func TestCreateVideo_RejectsSeedanceOptionsForOtherAdapters(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"fake-video","prompt":"A fox","seedance":{"generate_audio":false}}`))
	c.Request.Header.Set("Content-Type", "application/json")

	input, err, ok := parseCreateVideoInput(c)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, input.adapterReq.Seedance)

	model := &types.Model{Task: "text-to-video"}
	require.False(t, validateCreateVideoAdapter(c, input, text2video.NewOpenAICompatibleAdapter(), model))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "selected model does not support seedance options")
}

func TestCreateVideoJSONBodyLimit(t *testing.T) {
	// The oversized prompt never closes, so the decoder keeps reading until
	// the bounded body errors instead of buffering an unbounded request.
	oversized := io.MultiReader(
		strings.NewReader(`{"model":"seedance-2-5","prompt":"`),
		&repeatByteReader{content: 'A', remaining: int(maxVideoJSONBodyBytes) + 1},
		strings.NewReader(`"}`),
	)
	request := httptest.NewRequest(http.MethodPost, "/v1/video/generations", oversized)
	request.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = request

	input, err, ok := parseCreateVideoInput(c)
	require.False(t, ok)
	require.Error(t, err)
	require.Nil(t, input)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.Contains(t, w.Body.String(), "request body too large")
}

type repeatByteReader struct {
	content   byte
	remaining int
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if len(p) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = r.content
	}
	r.remaining -= len(p)
	return len(p), nil
}

func TestSeedanceVideoCachedResponse(t *testing.T) {
	for _, tt := range []struct{ body, want string }{
		{`{"id":"ark","status":"succeeded","resolution":"720p","ratio":"9:16","duration":5,"frames":120,"framespersecond":24,"usage":{"completion_tokens":112,"total_tokens":112,"private":"ignore"},"content":{"last_frame_url":"https://example.com/frame","video_url":"https://example.com/internal"}}`,
			`{"id":"gateway","object":"video","status":"completed","size":"720p","ratio":"9:16","seconds":5,"duration":5,"frames":120,"framespersecond":24,"last_frame_url":"https://example.com/frame","usage":{"output_tokens":112,"total_tokens":112}}`},
		{`{"id":"ark","status":"succeeded","usage":{"completion_tokens":0,"total_tokens":0}}`, `{"id":"gateway","object":"video","status":"completed","usage":{"output_tokens":0,"total_tokens":0}}`},
		{`{"id":"ark","status":"succeeded","usage":{"completion_tokens":0}}`, `{"id":"gateway","object":"video","status":"completed","usage":{"output_tokens":0}}`},
		{`{"id":"ark","status":"succeeded","usage":{"total_tokens":0}}`, `{"id":"gateway","object":"video","status":"completed","usage":{"total_tokens":0}}`},
		{`{"id":"ark","status":"succeeded","usage":{}}`, `{"id":"gateway","object":"video","status":"completed"}`},
		{`{"id":"ark","status":"expired","error":{"code":"Timeout","message":"took too long"}}`, `{"id":"gateway","object":"video","status":"failed","error":{"code":"Timeout","message":"took too long"}}`},
		{`{"id":"ark","status":"canceled","error":{"code":"Abort","message":"stopped"}}`, `{"id":"gateway","object":"video","status":"cancelled","error":{"code":"Abort","message":"stopped"}}`},
	} {
		adapter := text2video.NewSeedanceAdapter()
		resp, err := adapter.ParseRetrieveResponse(t.Context(), []byte(tt.body))
		require.NoError(t, err)
		require.JSONEq(t, tt.want, string(normalizeVideoResponseBody(adapter, []byte(tt.body), resp.Video, "gateway")))
		raw, err := json.Marshal(resp.ProviderMetadata)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "private")
		generation := database.AIGeneration{ResourceID: "gateway"}
		updateVideoGenerationTaskFields(&generation, resp.Video)
		require.NoError(t, json.Unmarshal(raw, &generation.ProviderMetadata))
		cached, err := json.Marshal(videoObjectFromGeneration(&generation))
		require.NoError(t, err)
		require.JSONEq(t, tt.want, string(cached))
	}
}

func TestSeedanceVideoContentPreservesCachedOutput(t *testing.T) {
	adapter := text2video.NewSeedanceAdapter()
	resp, err := adapter.ParseRetrieveResponse(t.Context(), []byte(`{"id":"ark","status":"succeeded","resolution":"720p","ratio":"9:16","duration":5,"usage":{"completion_tokens":0,"total_tokens":20}}`))
	require.NoError(t, err)
	require.Empty(t, videoDownloadURL(resp.ProviderMetadata))
	content, err := adapter.ParseContentResponse(t.Context(), []byte(`{"id":"ark","content":{"video_url":"https://example.com/video"}}`))
	require.NoError(t, err)
	merged := text2video.MergeProviderMetadata(resp.ProviderMetadata, content.ProviderMetadata)
	raw, err := json.Marshal(merged)
	require.NoError(t, err)
	generation := database.AIGeneration{ResourceID: "gateway", Status: resp.Video.Status}
	require.NoError(t, json.Unmarshal(raw, &generation.ProviderMetadata))
	require.Equal(t, "https://example.com/video", videoDownloadURL(generation.ProviderMetadata))
	cached, err := json.Marshal(videoObjectFromGeneration(&generation))
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"gateway","object":"video","status":"completed","size":"720p","ratio":"9:16","seconds":5,"duration":5,"usage":{"output_tokens":0,"total_tokens":20}}`, string(cached))
}
