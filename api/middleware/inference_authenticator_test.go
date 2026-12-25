package middleware

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

// TestNewAuthenticatorOptionsAndInitialization checks one Redis initialization and isolated route options.
// Interleaved construction and requests catch options leaking in either direction between middlewares.
func TestNewAuthenticatorOptionsAndInitialization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req types.CheckAccessTokenReq
		if !assert.Equal(t, http.MethodPost, r.Method) ||
			!assert.Equal(t, "/api/v1/internal/token/verify", r.URL.Path) ||
			!assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) ||
			!assert.Equal(t, "key", req.Token) ||
			!assert.Equal(t, "Bearer system-key", r.Header.Get("Authorization")) {
			http.Error(w, "unexpected verification request", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
			Application: types.AccessTokenAppAIGateway, OrganizationKey: true,
			Username: "creator", UserUUID: "creator-uuid", NSUUID: "organization-uuid",
		}}))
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
	auth := NewAuthenticator(cfg)
	initialCommands := redis.CommandCount()
	require.Positive(t, initialCommands, "the shared Redis client must initialize eagerly")
	require.Equal(t, 1, redis.TotalConnectionCount())

	router := gin.New()
	routes := []struct {
		path      string
		inference bool
	}{
		{"/ordinary-before", false},
		{"/inference-first", true},
		{"/ordinary-after", false},
		{"/inference-last", true},
	}
	for _, route := range routes {
		var opts []AuthenticatorOption
		if route.inference {
			opts = append(opts, WithAPIKey)
		}
		router.GET(route.path, auth(opts...), func(c *gin.Context) {
			if c.GetHeader("Authorization") == "Bearer key" {
				require.Equal(t, httpbase.AuthTypeUserOrgApiKey, httpbase.GetAuthType(c))
				require.Equal(t, "organization-uuid", httpbase.GetCurrentNamespaceUUID(c))
			} else {
				require.Equal(t, httpbase.AuthTypeSystemApiKey, httpbase.GetAuthType(c))
			}
			c.Status(http.StatusNoContent)
		})
	}
	require.Equal(t, initialCommands, redis.CommandCount(), "building middlewares must not initialize Redis again")
	require.Equal(t, 1, redis.TotalConnectionCount())

	for _, credential := range []string{"key", "system-key", "key"} {
		for _, route := range routes {
			request := httptest.NewRequest(http.MethodGet, route.path, nil)
			request.Header.Set("Authorization", "Bearer "+credential)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			want := http.StatusNoContent
			if credential == "key" && !route.inference {
				want = http.StatusUnauthorized
			}
			require.Equal(t, want, response.Code, "%s with %s: %s", route.path, credential, response.Body.String())
		}
	}
	require.Equal(t, initialCommands, redis.CommandCount(), "requests must reuse the initialized dependencies")
}

func TestAuthenticationReturns503WhenAPIKeyLookupTimesOut(t *testing.T) {
	done := make(chan struct{})
	userService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/internal/token/verify", r.URL.Path)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	t.Cleanup(userService.Close)
	t.Cleanup(func() { close(done) })
	address, err := url.Parse(userService.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(address.Port())
	require.NoError(t, err)
	cfg := &config.Config{APIToken: "system-key"}
	cfg.User.Host, cfg.User.Port = address.Scheme+"://"+address.Hostname(), port
	cfg.Redis.Endpoint = miniredis.RunT(t).Addr()

	router := gin.New()
	auth := NewAuthenticatorWithUserServiceTimeout(cfg, 50*time.Millisecond)
	router.GET("/inference", auth(WithAPIKey), func(c *gin.Context) {
		t.Error("request continued after key lookup timed out")
	})
	req := httptest.NewRequest(http.MethodGet, "/inference", nil)
	req.Header.Set("Authorization", "Bearer key")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// TestAuthenticatorDoesNotAcceptInferenceKeys verifies API-server-style authentication stops keys
// before public, login, ownership, or administrator handlers can use their creator identity.
func TestAuthenticatorDoesNotAcceptInferenceKeys(t *testing.T) {
	for _, organization := range []bool{false, true} {
		for _, gate := range []string{"public", "login", "owner", "platform_admin"} {
			name := "personal/" + gate
			if organization {
				name = "organization/" + gate
			}
			t.Run(name, func(t *testing.T) {
				client := mockrpc.NewMockUserSvcClient(t)
				client.EXPECT().VerifyByAccessToken(mock.Anything, "key").Return(&types.CheckAccessTokenResp{
					Application: types.AccessTokenAppAIGateway, Username: "admin", UserUUID: "admin-uuid",
					NSUUID: "billing-namespace", OrganizationKey: organization,
				}, nil).Once()
				cfg := &config.Config{APIToken: "system-key"}
				r := gin.New()
				r.Use(func(c *gin.Context) {
					c.Next()
					require.Empty(t, httpbase.GetCurrentUser(c))
					require.Empty(t, httpbase.GetCurrentUserUUID(c))
					require.Empty(t, httpbase.GetCurrentNamespaceUUID(c))
					require.Empty(t, httpbase.GetAuthType(c))
				})
				r.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: mockdb.NewMockUserStore(t)}))
				gates := map[string]gin.HandlerFunc{
					"public":         func(c *gin.Context) { c.Next() },
					"login":          MustLogin(),
					"owner":          UserMatch(),
					"platform_admin": newPlatformAdmin(mockdb.NewMockAdminRoleStore(t))(types.AdminPermissionAll),
				}
				r.GET("/api/v1/user/:username", gates[gate], func(c *gin.Context) {
					t.Error("inference key reached an ordinary API handler")
					c.Status(http.StatusNoContent)
				})
				req := httptest.NewRequest(http.MethodGet, "/api/v1/user/admin", nil)
				req.Header.Set("Authorization", "Bearer key")
				res := httptest.NewRecorder()
				r.ServeHTTP(res, req)
				require.Equal(t, http.StatusUnauthorized, res.Code, res.Body.String())
			})
		}
	}
}

// TestInferenceAuthenticationPreservesIdentity checks personal and organization billing identities,
// including organization keys whose frozen creator no longer supplies a login identity.
func TestInferenceAuthenticationPreservesIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, username, userUUID string
		organization             bool
	}{
		{name: "personal", username: "owner", userUUID: "owner-uuid"},
		{name: "organization", username: "creator", userUUID: "creator-uuid", organization: true},
		{name: "frozen organization creator", organization: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := mockrpc.NewMockUserSvcClient(t)
			client.EXPECT().VerifyByAccessToken(mock.Anything, "key").Return(&types.CheckAccessTokenResp{
				Application: types.AccessTokenAppAIGateway, Username: tc.username, UserUUID: tc.userUUID,
				NSUUID: "billing-namespace", OrganizationKey: tc.organization, ID: 42, TokenName: "inference-key",
			}, nil).Once()
			users := mockdb.NewMockUserStore(t)
			if !tc.organization {
				// CE does not query account restrictions; EE/SaaS do.
				users.EXPECT().CheckAccountIdentity(mock.Anything, tc.userUUID).Return(nil).Maybe()
			}
			cfg := &config.Config{APIToken: "system-key"}
			r := gin.New()
			inference := r.Group("", newAuthenticator(cfg, authenticatorDependencies{
				users: client, userStore: users, allowInferenceKey: true,
			}))
			inference.POST("/v1/chat/completions", MustUserOrgApiKey(cfg), func(c *gin.Context) {
				require.Equal(t, httpbase.AuthTypeUserOrgApiKey, httpbase.GetAuthType(c))
				require.Equal(t, tc.username, httpbase.GetCurrentUser(c))
				require.Equal(t, tc.userUUID, httpbase.GetCurrentUserUUID(c))
				require.Equal(t, "billing-namespace", httpbase.GetCurrentNamespaceUUID(c))
				require.Equal(t, "key", httpbase.GetAccessToken(c))
				require.Equal(t, "inference-key", httpbase.GetCurrentTokenName(c))
				require.EqualValues(t, 42, httpbase.GetCurrentTokenID(c))
				c.Status(http.StatusNoContent)
			})
			// Later ordinary authentication must not run on previously registered inference routes.
			r.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: users}))
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set("Authorization", "Bearer key")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, http.StatusNoContent, res.Code, res.Body.String())
		})
	}
}

func TestAbortAuthenticationPreservesRemoteUnavailable(t *testing.T) {
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	abortAuthentication(ctx, fmt.Errorf("verify token: %w", &rpc.HTTPStatusError{StatusCode: http.StatusServiceUnavailable}))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.True(t, ctx.IsAborted())
}
