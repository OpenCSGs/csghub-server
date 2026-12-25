package handler

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type playgroundProbe struct {
	path   string
	query  string
	header http.Header
	body   []byte
}

func newPlaygroundTestHandler(t *testing.T, gatewayURL string, extras ...string) (*AIGatewayPlaygroundProxyHandler, *mockrpc.MockUserSvcClient) {
	t.Helper()
	cfg := &config.Config{}
	cfg.AIGateway.InternalURL = gatewayURL
	cfg.AIGateway.PlaygroundExtraInferenceEndpoints = extras
	handler, err := NewAIGatewayPlaygroundProxyHandler(cfg)
	require.NoError(t, err)
	userSvc := mockrpc.NewMockUserSvcClient(t)
	handler.userSvcClient = userSvc
	return handler, userSvc
}

func newPlaygroundTestRouter(handler *AIGatewayPlaygroundProxyHandler, authType httpbase.AuthType) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/api/v1/aigateway/playground/*path", func(ctx *gin.Context) {
		if authType != "" {
			httpbase.SetAuthType(ctx, authType)
		}
		httpbase.SetCurrentUser(ctx, "alice")
		httpbase.SetCurrentUserUUID(ctx, "user-uuid")
		ctx.Next()
	}, handler.Proxy())
	return router
}

type playgroundResponse struct {
	status int
	header http.Header
	body   string
}

// doPlaygroundRequest mounts the router behind a real HTTP server: the
// stdlib reverse proxy needs a writer with connection-notification support,
// which a bare httptest.ResponseRecorder does not provide. The body is
// consumed and closed here so callers never leak it.
func doPlaygroundRequest(t *testing.T, handler *AIGatewayPlaygroundProxyHandler, authType httpbase.AuthType,
	method, target string, body io.Reader, headers map[string]string) playgroundResponse {
	t.Helper()
	server := httptest.NewServer(newPlaygroundTestRouter(handler, authType))
	t.Cleanup(server.Close)

	req, err := http.NewRequest(method, server.URL+target, body)
	require.NoError(t, err)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return playgroundResponse{
		status: resp.StatusCode,
		header: resp.Header.Clone(),
		body:   string(responseBody),
	}
}

func captureGateway(t *testing.T, status int, responseBody string, responseType string) (*httptest.Server, *playgroundProbe) {
	t.Helper()
	probe := &playgroundProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		probe.path = r.URL.Path
		probe.query = r.URL.RawQuery
		probe.header = r.Header.Clone()
		probe.body = body
		w.Header().Set("Content-Type", responseType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(responseBody))
	}))
	t.Cleanup(server.Close)
	return server, probe
}

func TestAIGatewayPlaygroundProxy_ForwardsOrgRequestWithServerKey(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{"ok":true}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "organization", "org-uuid").
		Return("gk_server_side", nil).Once()

	body := `{"model":"qwen","messages":[{"role":"user","content":"hi"}],"stream":true}`
	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt,
		http.MethodPost, "/api/v1/aigateway/playground/v1/chat/completions?namespace_type=organization&namespace_uuid=org-uuid&foo=bar",
		strings.NewReader(body), map[string]string{
			"Content-Type":      "application/json",
			"Authorization":     "Bearer browser-jwt",
			"Cookie":            "user_token=browser-jwt",
			"X-CSGHub-Actor-ID": "forged",
			"X-Forwarded-For":   "10.0.0.1",
			"X-PII-Check":       "true",
		})

	require.Equal(t, http.StatusOK, response.status)
	require.JSONEq(t, `{"ok":true}`, response.body)
	require.Equal(t, "/v1/chat/completions", probe.path)
	// The selection and reserved impersonation params are consumed by the API.
	require.Equal(t, "foo=bar", probe.query)
	require.Equal(t, types.HeaderBearerPrefix+"gk_server_side", probe.header.Get(types.HeaderAuthorization))
	require.Empty(t, probe.header.Get("Cookie"))
	require.Empty(t, probe.header.Get("X-CSGHub-Actor-ID"))
	// The reverse proxy sets X-Forwarded-For from the real peer; the forged
	// client value must not survive into it.
	require.NotContains(t, probe.header.Get("X-Forwarded-For"), "10.0.0.1")
	require.Equal(t, "true", probe.header.Get("X-PII-Check"))
	require.Equal(t, "application/json", probe.header.Get("Content-Type"))
	require.Equal(t, body, string(probe.body))
}

func TestAIGatewayPlaygroundProxy_RejectsUnconfiguredPath(t *testing.T) {
	// Without a preset/config entry, a new /v1 path is not proxyable: the
	// allowlist is the capability boundary.
	gateway, probe := captureGateway(t, http.StatusOK, `{"ok":true}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/brand-new/endpoint", strings.NewReader(`{"x":1}`),
		map[string]string{"Content-Type": "application/json"})

	require.Equal(t, http.StatusBadRequest, response.status)
	require.Empty(t, probe.path)
}

func TestAIGatewayPlaygroundProxy_ForwardsConfiguredExtraEndpoint(t *testing.T) {
	// Operators may append inference endpoints through configuration.
	gateway, probe := captureGateway(t, http.StatusOK, `{"ok":true}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL, "POST /v1/brand-new/endpoint")
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("gk_new", nil).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/brand-new/endpoint", strings.NewReader(`{"x":1}`),
		map[string]string{"Content-Type": "application/json"})

	require.Equal(t, http.StatusOK, response.status)
	require.Equal(t, "/v1/brand-new/endpoint", probe.path)
	require.Equal(t, types.HeaderBearerPrefix+"gk_new", probe.header.Get(types.HeaderAuthorization))
}

func TestNewAIGatewayPlaygroundProxyHandler_RejectsManagementExtraEndpoints(t *testing.T) {
	for _, extra := range []string{
		"POST /v1/audio/voices",
		"PUT /v1/audio/voices/name",
		"GET /v1/audio/voices/Vivian",
		"POST /v1/mcp/resources",
		"POST /v1/agent/code",
		"POST /v1/sandboxes/box",
		"DELETE /v1/chat/completions",
		"POST /metrics",
		"not-a-method /v1/chat/completions",
	} {
		t.Run(extra, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.AIGateway.InternalURL = "http://aigateway:8094"
			cfg.AIGateway.PlaygroundExtraInferenceEndpoints = []string{extra}
			_, err := NewAIGatewayPlaygroundProxyHandler(cfg)
			require.Error(t, err)
		})
	}
}

func TestAIGatewayPlaygroundProxy_RejectsVoiceManagement(t *testing.T) {
	// P0 regression: a normal member must not use the shared key's creator
	// identity to upload/overwrite voices through the proxy.
	gateway, probe := captureGateway(t, http.StatusOK, `{"ok":true}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, method,
			"/api/v1/aigateway/playground/v1/audio/voices", strings.NewReader(`{"voice":"x"}`), nil)
		require.Equal(t, http.StatusBadRequest, response.status, "method=%s", method)
		require.Empty(t, probe.path)
	}
}

func TestAIGatewayPlaygroundProxy_PersonalScopeDropsClientUUID(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("gk_personal", nil).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt,
		http.MethodPost, "/api/v1/aigateway/playground/v1/embeddings?namespace_type=user&namespace_uuid=forged-uuid",
		strings.NewReader(`{"model":"m","input":"x"}`), map[string]string{"Content-Type": "application/json"})

	require.Equal(t, http.StatusOK, response.status)
	require.Equal(t, "/v1/embeddings", probe.path)
	require.Empty(t, probe.query)
	require.Equal(t, types.HeaderBearerPrefix+"gk_personal", probe.header.Get(types.HeaderAuthorization))
}

func TestAIGatewayPlaygroundProxy_NonMemberIsForbiddenBeforeUpstream(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "organization", "org-uuid").
		Return("", errorx.ErrForbiddenMsg("current user cannot use the selected namespace")).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions?namespace_type=organization&namespace_uuid=org-uuid",
		strings.NewReader(`{}`), nil)

	require.Equal(t, http.StatusForbidden, response.status)
	require.Empty(t, probe.path)
}

func TestAIGatewayPlaygroundProxy_UserServiceFailureIsBadGateway(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("", errorx.NewCustomError("SYS-ERR", 1, nil, nil)).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions", strings.NewReader(`{}`), nil)

	require.Equal(t, http.StatusBadGateway, response.status)
	require.Empty(t, probe.path)
}

func TestAIGatewayPlaygroundProxy_RejectsAPIKeyIdentity(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeUserOrgApiKey, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions", strings.NewReader(`{}`), nil)

	require.Equal(t, http.StatusForbidden, response.status)
	require.Empty(t, probe.path)
}

func TestAIGatewayPlaygroundProxy_RejectsDisallowedPaths(t *testing.T) {
	paths := []string{
		"/api/v1/aigateway/playground/metrics",
		"/api/v1/aigateway/playground/v1/../metrics",
		"/api/v1/aigateway/playground/v1/agent/code",
		"/api/v1/aigateway/playground/v1/mcp/resources",
		"/api/v1/aigateway/playground/v1/sandboxes/box",
		"/api/v1/aigateway/playground/v1/admin/settings",
		"/api/v1/aigateway/playground/api/v1/models",
		"/api/v1/aigateway/playground/v1/audio/voices",
		"/api/v1/aigateway/playground/v1/brand-new/endpoint",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
			handler, _ := newPlaygroundTestHandler(t, gateway.URL)
			response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost, path,
				strings.NewReader(`{}`), nil)

			require.NotEqual(t, http.StatusOK, response.status)
			require.Empty(t, probe.path)
		})
	}
}

func TestAIGatewayPlaygroundProxy_RejectsWrongMethod(t *testing.T) {
	gateway, _ := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)
	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodDelete,
		"/api/v1/aigateway/playground/v1/chat/completions", nil, nil)

	require.Equal(t, http.StatusBadRequest, response.status)
}

func TestAIGatewayPlaygroundProxy_RequiresOrganizationUUID(t *testing.T) {
	gateway, _ := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)
	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions?namespace_type=organization",
		strings.NewReader(`{}`), nil)

	require.Equal(t, http.StatusBadRequest, response.status)
}

func TestAIGatewayPlaygroundProxy_StreamsSSE(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: first\n\n"))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("data: second\n\n"))
	}))
	t.Cleanup(gateway.Close)

	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("gk_stream", nil).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions", strings.NewReader(`{"stream":true}`),
		map[string]string{"Accept": "text/event-stream"})

	require.Equal(t, http.StatusOK, response.status)
	require.Equal(t, "text/event-stream", response.header.Get("Content-Type"))
	require.Equal(t, "no", response.header.Get("X-Accel-Buffering"))
	require.Contains(t, response.body, "data: first")
	require.Contains(t, response.body, "data: second")
}

func TestAIGatewayPlaygroundProxy_PreservesMultipartBody(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("gk_ocr", nil).Once()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filePart, err := writer.CreateFormFile("file", "sample.txt")
	require.NoError(t, err)
	_, _ = filePart.Write([]byte("hello ocr"))
	require.NoError(t, writer.WriteField("model", "ocr-model"))
	require.NoError(t, writer.Close())
	expectedBody := append([]byte(nil), body.Bytes()...)

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/ocr", bytes.NewReader(expectedBody),
		map[string]string{"Content-Type": writer.FormDataContentType()})

	require.Equal(t, http.StatusOK, response.status)
	require.Equal(t, "/v1/ocr", probe.path)
	require.Equal(t, writer.FormDataContentType(), probe.header.Get("Content-Type"))
	require.Equal(t, expectedBody, probe.body)
}

func TestAIGatewayPlaygroundProxy_ForwardsVisionMultipartRequests(t *testing.T) {
	type formField struct {
		key   string
		value string
	}
	tests := []struct {
		name         string
		gatewayPath  string
		responseBody string
		fields       []formField
		imageBytes   []byte
	}{
		{
			name:         "segmentations",
			gatewayPath:  "/v1/segmentations",
			responseBody: `{"masks":[{"index":0,"png":"abc"}]}`,
			fields: []formField{
				{key: "model", value: "facebook/sam-vit-base"},
				{key: "mask_format", value: "png"},
				{key: "max_masks", value: "5"},
			},
			imageBytes: []byte("\x89PNG\r\n\x1a\nsam-image-bytes"),
		},
		{
			name:         "detections",
			gatewayPath:  "/v1/detections",
			responseBody: `{"data":[{"label":"cat","score":0.95}]}`,
			fields: []formField{
				{key: "model", value: "google/owlv2-base-patch16-ensemble"},
				{key: "labels", value: "cat,dog"},
			},
			imageBytes: []byte("\x89PNG\r\n\x1a\ndetect-image-bytes"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gateway, probe := captureGateway(t, http.StatusOK, tc.responseBody, "application/json")
			handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
			userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
				Return("gk_vision", nil).Once()

			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			partHeader := make(textproto.MIMEHeader)
			partHeader.Set("Content-Disposition", `form-data; name="file"; filename="sample.png"`)
			partHeader.Set("Content-Type", "image/png")
			filePart, err := writer.CreatePart(partHeader)
			require.NoError(t, err)
			_, err = filePart.Write(tc.imageBytes)
			require.NoError(t, err)
			for _, field := range tc.fields {
				require.NoError(t, writer.WriteField(field.key, field.value))
			}
			require.NoError(t, writer.Close())
			expectedBody := append([]byte(nil), body.Bytes()...)

			response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
				"/api/v1/aigateway/playground"+tc.gatewayPath+"?namespace_type=user",
				bytes.NewReader(expectedBody),
				map[string]string{"Content-Type": writer.FormDataContentType()})

			require.Equal(t, http.StatusOK, response.status)
			require.JSONEq(t, tc.responseBody, response.body)
			require.Equal(t, tc.gatewayPath, probe.path)
			require.Empty(t, probe.query)
			require.Equal(t, types.HeaderBearerPrefix+"gk_vision", probe.header.Get(types.HeaderAuthorization))
			require.Equal(t, writer.FormDataContentType(), probe.header.Get("Content-Type"))
			require.Equal(t, expectedBody, probe.body)
		})
	}
}

func TestAIGatewayPlaygroundProxy_PassesThroughGatewayError(t *testing.T) {
	gatewayBody := `{"error":{"message":"model not found","type":"invalid_request_error"}}`
	gateway, _ := captureGateway(t, http.StatusNotFound, gatewayBody, "application/json")
	handler, userSvc := newPlaygroundTestHandler(t, gateway.URL)
	userSvc.EXPECT().GetPlaygroundBuiltinKey(mock.Anything, "alice", "user-uuid", "user", "").
		Return("gk_key", nil).Once()

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions", strings.NewReader(`{}`), nil)

	require.Equal(t, http.StatusNotFound, response.status)
	require.JSONEq(t, gatewayBody, response.body)
}

func TestAIGatewayPlaygroundProxy_RejectsOversizedBody(t *testing.T) {
	gateway, probe := captureGateway(t, http.StatusOK, `{}`, "application/json")
	handler, _ := newPlaygroundTestHandler(t, gateway.URL)

	previousLimit := playgroundProxyMaxBodyBytes
	playgroundProxyMaxBodyBytes = 8
	t.Cleanup(func() { playgroundProxyMaxBodyBytes = previousLimit })

	response := doPlaygroundRequest(t, handler, httpbase.AuthTypeJwt, http.MethodPost,
		"/api/v1/aigateway/playground/v1/chat/completions", strings.NewReader(`{"model":"a-long-model-name"}`), nil)

	require.Equal(t, http.StatusRequestEntityTooLarge, response.status)
	require.Empty(t, probe.path)
}

func TestValidatePlaygroundGatewayPath(t *testing.T) {
	allowed, err := buildPlaygroundAllowedEndpoints(nil)
	require.NoError(t, err)
	handler := &AIGatewayPlaygroundProxyHandler{allowedEndpoints: allowed}

	cases := map[[2]string]bool{
		{http.MethodPost, "/v1/chat/completions"}:         true,
		{http.MethodPost, "/v1/responses"}:                true,
		{http.MethodPost, "/v1/messages"}:                 true,
		{http.MethodPost, "/anthropic/v1/messages"}:       true,
		{http.MethodPost, "/v1/detections"}:               true,
		{http.MethodPost, "/v1/segmentations"}:            true,
		{http.MethodGet, "/v1/audio/voices"}:              true,
		{http.MethodPost, "/v1/brand-new/endpoint"}:       false, // not in the preset
		{http.MethodGet, "/v1/chat/completions"}:          false, // exact method+path
		{http.MethodGet, "/v1/detections"}:                false, // exact method+path
		{http.MethodGet, "/v1/segmentations"}:             false, // exact method+path
		{http.MethodPost, "/v1/detections/extra"}:         false, // exact path only
		{http.MethodPost, "/v1/segmentations/"}:           false, // trailing slash rejected
		{http.MethodPost, "/v1/audio/voices"}:             false, // voice management
		{http.MethodPut, "/v1/audio/voices/Vivian"}:       false,
		{http.MethodGet, "/v1/audio/voices/Vivian"}:       false,
		{http.MethodDelete, "/v1/chat/completions"}:       false,
		{http.MethodPost, "/metrics"}:                     false,
		{http.MethodPost, "/v1/../metrics"}:               false,
		{http.MethodPost, "/v1//chat/completions"}:        false,
		{http.MethodPost, "/v1/chat/./completions"}:       false,
		{http.MethodPost, "/v1/chat%2fcompletions"}:       false,
		{http.MethodPost, `/v1/chat\completions`}:         false,
		{http.MethodPost, "https://evil.example/v1/chat"}: false,
		{http.MethodPost, "/v1/mcp/resources"}:            false,
		{http.MethodPost, "/v1/agent/code"}:               false,
		{http.MethodPost, "/v1/sandboxes/box"}:            false,
		{http.MethodPost, "/v1/admin/settings"}:           false,
	}
	for input, want := range cases {
		_, got := handler.validateGatewayPath(input[0], input[1])
		require.Equal(t, want, got, "method=%s path=%s", input[0], input[1])
	}

	withExtra, err := buildPlaygroundAllowedEndpoints([]string{"POST /v1/brand-new/endpoint"})
	require.NoError(t, err)
	extraHandler := &AIGatewayPlaygroundProxyHandler{allowedEndpoints: withExtra}
	_, ok := extraHandler.validateGatewayPath(http.MethodPost, "/v1/brand-new/endpoint")
	require.True(t, ok)
}
