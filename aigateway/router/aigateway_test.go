package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

// TestInferenceRouteAuthentication exercises production authentication assembly for inference and ordinary groups.
// It stops before upstream execution while verifying the quota, scope, priority, and metrics chain.
func TestInferenceRouteAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Server handlers run outside the test goroutine, so assertions must not call FailNow.
		if !assert.Equal(t, http.MethodPost, r.Method) || !assert.Equal(t, "/api/v1/internal/token/verify", r.URL.Path) {
			http.Error(w, "unexpected token verification path", http.StatusInternalServerError)
			return
		}
		var req types.CheckAccessTokenReq
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) || !assert.Equal(t, "key", req.Token) {
			http.Error(w, "unexpected token verification body", http.StatusInternalServerError)
			return
		}
		if !assert.Equal(t, "Bearer system-key", r.Header.Get("Authorization")) {
			http.Error(w, "unexpected token verification credentials", http.StatusInternalServerError)
			return
		}
		body, err := json.Marshal(httpbase.R{Data: &types.CheckAccessTokenResp{
			Application: types.AccessTokenAppAIGateway, OrganizationKey: true,
			Username: "creator", UserUUID: "creator-uuid", NSUUID: "organization-uuid",
			ID: 42, TokenName: "inference-key",
		}})
		if !assert.NoError(t, err) {
			http.Error(w, "failed to encode token identity", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, err = w.Write(body)
		assert.NoError(t, err)
	}))
	defer userService.Close()
	address, err := url.Parse(userService.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(address.Port())
	require.NoError(t, err)
	cfg := &config.Config{APIToken: "system-key"}
	cfg.User.Host, cfg.User.Port = address.Scheme+"://"+address.Hostname(), port
	redis := miniredis.RunT(t)
	cfg.Redis.Endpoint = redis.Addr()

	var calls, expected []string
	var withKey bool
	record := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) {
			calls = append(calls, name)
			if name != expected[len(expected)-1] {
				return
			}
			if withKey {
				require.Equal(t, httpbase.AuthTypeUserOrgApiKey, httpbase.GetAuthType(c))
				require.Equal(t, "organization-uuid", httpbase.GetCurrentNamespaceUUID(c))
				require.Equal(t, "creator-uuid", httpbase.GetCurrentUserUUID(c))
				require.Equal(t, "key", httpbase.GetAccessToken(c))
				require.EqualValues(t, 42, httpbase.GetCurrentTokenID(c))
			}
			c.AbortWithStatus(http.StatusNoContent)
		}
	}
	r := gin.New()
	groups := createAuthenticatedRoutes(r, cfg, &handler.OpenAIHandlerImpl{}, inferenceMiddlewares{
		apiKey: middleware.MustUserOrgApiKey(cfg), quota: record("quota"), scope: record("scope"),
		userTags: record("user_tags"), metrics: record("metrics"),
	})
	require.Equal(t, 1, redis.TotalConnectionCount(), "inference and ordinary authentication must share Redis initialization")
	ordinaryHandler := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	groups.apiV1.GET("/user", ordinaryHandler)
	groups.admin.GET("", ordinaryHandler)
	groups.v1.GET("/mcp/resources", ordinaryHandler)

	textChain := []string{"quota", "user_tags", "metrics"}
	mediaChain := []string{"scope", "user_tags", "metrics"}
	for _, tc := range []struct {
		method, path string
		chain        []string
		catalog      bool
	}{
		{http.MethodPost, "/anthropic/v1/messages", textChain, false},
		{http.MethodPost, "/v1/responses", textChain, false},
		{http.MethodPost, "/v1/chat/completions", textChain, false},
		{http.MethodPost, "/v1/systemone", textChain, false},
		{http.MethodPost, "/v1/decisions", textChain, false},
		{http.MethodPost, "/v1/messages", textChain, false},
		{http.MethodPost, "/v1/embeddings", textChain, false},
		{http.MethodPost, "/v1/rerank", textChain, false},
		{http.MethodPost, "/v1/images/generations", mediaChain, false},
		{http.MethodPost, "/v1/images/edits", mediaChain, false},
		{http.MethodPost, "/v1/audio/transcriptions", mediaChain, false},
		{http.MethodPost, "/v1/audio/speech", mediaChain, false},
		{http.MethodPost, "/v1/audio/speech/batch", mediaChain, false},
		{http.MethodGet, "/v1/audio/voices", []string{"user_tags"}, false},
		{http.MethodPost, "/v1/audio/voices", []string{"user_tags"}, false},
		{http.MethodPut, "/v1/audio/voices", []string{"user_tags"}, false},
		{http.MethodDelete, "/v1/audio/voices/voice", []string{"user_tags"}, false},
		{http.MethodPost, "/v1/videos", mediaChain, false},
		{http.MethodGet, "/v1/videos/video", []string{"user_tags", "metrics"}, false},
		{http.MethodGet, "/v1/videos/video/content", []string{"user_tags", "metrics"}, false},
		{http.MethodPost, "/v1/video/generations", mediaChain, false},
		{http.MethodGet, "/v1/video/generations/video", []string{"user_tags", "metrics"}, false},
		{http.MethodGet, "/v1/video/generations/video/content", []string{"user_tags", "metrics"}, false},
		{http.MethodPost, "/v1/ocr", mediaChain, false},
		{http.MethodGet, "/v1/models", []string{"scope"}, true},
		{http.MethodGet, "/v1/models/model", []string{"scope", "user_tags"}, true},
	} {
		for _, credential := range []string{"Bearer key", "", "Bearer system-key"} {
			t.Run(tc.method+tc.path+"/"+credential, func(t *testing.T) {
				calls, expected, withKey = nil, tc.chain, credential == "Bearer key"
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"model":"test"}`))
				req.Header.Set("Authorization", credential)
				res := httptest.NewRecorder()
				r.ServeHTTP(res, req)
				if withKey || tc.catalog {
					require.Equal(t, http.StatusNoContent, res.Code, res.Body.String())
					require.Equal(t, expected, calls)
				} else {
					require.Equal(t, http.StatusUnauthorized, res.Code, res.Body.String())
					require.Empty(t, calls)
				}
			})
		}
	}
	for _, path := range []string{"/api/v1/user", "/api/v1/admin", "/v1/mcp/resources", "/metrics"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer key")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, http.StatusUnauthorized, res.Code, res.Body.String())

			// These groups still accept the existing system credential; denial is specific to inference keys.
			req.Header.Set("Authorization", "Bearer system-key")
			res = httptest.NewRecorder()
			r.ServeHTTP(res, req)
			if path == "/metrics" {
				require.Equal(t, http.StatusOK, res.Code, res.Body.String())
				require.Contains(t, res.Body.String(), "# HELP")
			} else {
				require.Equal(t, http.StatusNoContent, res.Code, res.Body.String())
			}
		})
	}
}
