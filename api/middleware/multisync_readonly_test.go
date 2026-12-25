package middleware

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func signTestJWT(t *testing.T, signingKey, uuid, username string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, &types.JWTClaims{
		UUID:        uuid,
		CurrentUser: username,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "OpenCSG",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	})
	signed, err := token.SignedString([]byte(signingKey))
	require.NoError(t, err)
	return signed
}

func TestRestrictMultiSyncAccountAndReadOnlyPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfgWithExtra := &config.Config{}
	cfgWithExtra.MultiSync.ReadOnlyAccounts = []string{"syncbot"}

	tests := []struct {
		name           string
		cfg            *config.Config
		username       string
		authType       httpbase.AuthType
		tokenPerm      string
		method         string
		expectedStatus int
	}{
		// Canonical multisync account across all non-system auth types
		{name: "multisync AccessToken GET allowed", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodGet, expectedStatus: http.StatusOK},
		{name: "multisync AccessToken HEAD allowed", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodHead, expectedStatus: http.StatusOK},
		{name: "multisync AccessToken POST forbidden", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "multisync AccessToken PUT forbidden", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodPut, expectedStatus: http.StatusForbidden},
		{name: "multisync AccessToken PATCH forbidden", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodPatch, expectedStatus: http.StatusForbidden},
		{name: "multisync AccessToken DELETE forbidden", username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodDelete, expectedStatus: http.StatusForbidden},
		{name: "multisync JWT POST forbidden", username: "multisync", authType: httpbase.AuthTypeJwt, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "multisync MultiSyncToken POST forbidden", username: "multisync", authType: httpbase.AuthTypeMultiSyncToken, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "multisync UserOrgApiKey POST forbidden", username: "multisync", authType: httpbase.AuthTypeUserOrgApiKey, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "multisync AgentJWT POST forbidden", username: "multisync", authType: httpbase.AuthTypeAgentJwt, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "multisync empty authType (Basic starship) POST forbidden", username: "multisync", authType: "", method: http.MethodPost, expectedStatus: http.StatusForbidden},

		// Case variants and surrounding whitespace
		{name: "MultiSync mixed-case POST forbidden", username: "MultiSync", authType: httpbase.AuthTypeAccessToken, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "MULTISYNC uppercase DELETE forbidden", username: "MULTISYNC", authType: httpbase.AuthTypeJwt, method: http.MethodDelete, expectedStatus: http.StatusForbidden},
		{name: "padded multisync PUT forbidden", username: "  multisync \t", authType: httpbase.AuthTypeAccessToken, method: http.MethodPut, expectedStatus: http.StatusForbidden},

		// Configurable additional read-only account + nil config fail-closed behavior
		{name: "configured syncbot POST forbidden", cfg: cfgWithExtra, username: "SyncBot", authType: httpbase.AuthTypeAccessToken, method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "configured syncbot GET allowed", cfg: cfgWithExtra, username: "syncbot", authType: httpbase.AuthTypeAccessToken, method: http.MethodGet, expectedStatus: http.StatusOK},
		{name: "nil config still forbids canonical multisync", cfg: nil, username: "multisync", authType: httpbase.AuthTypeAccessToken, method: http.MethodPost, expectedStatus: http.StatusForbidden},

		// Trusted internal SystemApiKey remains exempt
		{name: "SystemApiKey with current_user=multisync POST allowed", username: "multisync", authType: httpbase.AuthTypeSystemApiKey, method: http.MethodPost, expectedStatus: http.StatusOK},

		// Token-level permission=read enforcement for ordinary users
		{name: "normal user read-permission token GET allowed", username: "alice", authType: httpbase.AuthTypeAccessToken, tokenPerm: "read", method: http.MethodGet, expectedStatus: http.StatusOK},
		{name: "normal user read-permission token POST forbidden", username: "alice", authType: httpbase.AuthTypeAccessToken, tokenPerm: "read", method: http.MethodPost, expectedStatus: http.StatusForbidden},
		{name: "normal user READ-permission token DELETE forbidden", username: "alice", authType: httpbase.AuthTypeAccessToken, tokenPerm: " READ ", method: http.MethodDelete, expectedStatus: http.StatusForbidden},

		// Normal users with standard tokens remain unaffected
		{name: "normal user AccessToken default permission POST allowed", username: "alice", authType: httpbase.AuthTypeAccessToken, tokenPerm: "", method: http.MethodPost, expectedStatus: http.StatusOK},
		{name: "normal user AccessToken write permission POST allowed", username: "alice", authType: httpbase.AuthTypeAccessToken, tokenPerm: "write", method: http.MethodPost, expectedStatus: http.StatusOK},
		{name: "normal user JWT POST allowed", username: "alice", authType: httpbase.AuthTypeJwt, method: http.MethodPost, expectedStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				httpbase.SetCurrentUser(c, tt.username)
				httpbase.SetAuthType(c, tt.authType)
				httpbase.SetCurrentTokenPermission(c, tt.tokenPerm)
				c.Next()
			})
			if tt.cfg != nil {
				router.Use(RestrictMultiSyncTokenToRead(tt.cfg))
			} else {
				router.Use(RestrictMultiSyncTokenToRead())
			}

			reached := false
			router.Handle(tt.method, "/api/v1/notebooks", func(c *gin.Context) {
				reached = true
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(tt.method, "/api/v1/notebooks", nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, tt.expectedStatus, w.Code, w.Body.String())
			require.Equal(t, tt.expectedStatus == http.StatusOK, reached)
		})
	}
}

func TestAuthenticatorEnforcesMultiSyncAccountReadOnlyAcrossAuthTypes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{APIToken: "system-api-token"}
	cfg.JWT.SigningKey = "test-jwt-signing-key"
	cfg.MultiSync.ReadOnlyAccounts = []string{"multisync", "sync-ro"}

	t.Run("multisync AccessToken allowed on GET/HEAD and rejected on POST/PUT/PATCH/DELETE", func(t *testing.T) {
		for _, tc := range []struct {
			method     string
			path       string
			username   string
			wantStatus int
		}{
			{http.MethodGet, "/api/v1/sync/version/latest", "multisync", http.StatusOK},
			{http.MethodHead, "/api/v1/models/org/repo", "multisync", http.StatusOK},
			{http.MethodPost, "/api/v1/notebooks", "multisync", http.StatusForbidden},
			{http.MethodPost, "/api/v1/spaces", "MultiSync", http.StatusForbidden},
			{http.MethodPut, "/api/v1/spaces/multisync/app/raw/app.py", "MULTISYNC", http.StatusForbidden},
			{http.MethodPatch, "/api/v1/user/multisync/access-tokens/1/status", "multisync", http.StatusForbidden},
			{http.MethodDelete, "/api/v1/spaces/multisync/app", "sync-ro", http.StatusForbidden},
		} {
			t.Run(tc.method+"_"+tc.username, func(t *testing.T) {
				client := mockrpc.NewMockUserSvcClient(t)
				client.EXPECT().VerifyByAccessToken(mock.Anything, "ordinary-token").Return(&types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub,
					Username:    tc.username,
					UserUUID:    "sync-uuid",
				}, nil).Once()
				users := mockdb.NewMockUserStore(t)
				expectAccountIdentityCheck(users, "sync-uuid")

				router := gin.New()
				router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: users}))
				reached := false
				router.Handle(tc.method, tc.path, func(c *gin.Context) {
					reached = true
					require.True(t, httpbase.GetMultiSyncReadOnly(c))
					c.Status(http.StatusOK)
				})

				req := httptest.NewRequest(tc.method, tc.path, nil)
				req.Header.Set("Authorization", "Bearer ordinary-token")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
				require.Equal(t, tc.wantStatus == http.StatusOK, reached)
			})
		}
	})

	t.Run("multisync JWT uses authoritative resolved username before read-only enforcement", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			t.Run(method, func(t *testing.T) {
				client := mockrpc.NewMockUserSvcClient(t)
				users := mockdb.NewMockUserStore(t)
				users.EXPECT().CheckTokenIdentity(mock.Anything, "multisync-uuid", mock.Anything).Return(nil).Once()
				// Even if the JWT claim carried a stale non-multisync username, the authoritative lookup resolves "MultiSync".
				expectJWTSessionResolve(t, client, "multisync-uuid", "MultiSync")

				router := gin.New()
				router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: users, redis: sessionRedis(t)}))
				reached := false
				router.Handle(method, "/api/v1/notebooks", func(c *gin.Context) {
					reached = true
					c.Status(http.StatusOK)
				})

				token := signTestJWT(t, cfg.JWT.SigningKey, "multisync-uuid", "stale-alias")
				req := httptest.NewRequest(method, "/api/v1/notebooks", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				if method == http.MethodGet {
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					require.True(t, reached)
				} else {
					require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
					require.False(t, reached)
				}
			})
		}
	})

	t.Run("multisync Basic auth with starship token rejected on POST", func(t *testing.T) {
		client := mockrpc.NewMockUserSvcClient(t)
		client.EXPECT().VerifyByAccessToken(mock.Anything, "ship-token").Return(&types.CheckAccessTokenResp{
			Application: types.AccessTokenAppStarship,
			Username:    "multisync",
			UserUUID:    "sync-uuid",
		}, nil).Once()
		users := mockdb.NewMockUserStore(t)
		expectAccountIdentityCheck(users, "sync-uuid")

		router := gin.New()
		router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: users}))
		reached := false
		router.POST("/api/v1/spaces", func(c *gin.Context) {
			reached = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/spaces", nil)
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("multisync:ship-token")))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		require.False(t, reached)
	})

	t.Run("normal user AccessToken and read-only permission token behavior", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			permission string
			method     string
			wantStatus int
		}{
			{name: "full-permission POST allowed", permission: "", method: http.MethodPost, wantStatus: http.StatusOK},
			{name: "write-permission POST allowed", permission: "write", method: http.MethodPost, wantStatus: http.StatusOK},
			{name: "read-permission GET allowed", permission: "read", method: http.MethodGet, wantStatus: http.StatusOK},
			{name: "read-permission POST forbidden", permission: "read", method: http.MethodPost, wantStatus: http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := mockrpc.NewMockUserSvcClient(t)
				client.EXPECT().VerifyByAccessToken(mock.Anything, "alice-token").Return(&types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub,
					Username:    "alice",
					UserUUID:    "alice-uuid",
					Permission:  tc.permission,
				}, nil).Once()
				users := mockdb.NewMockUserStore(t)
				expectAccountIdentityCheck(users, "alice-uuid")

				router := gin.New()
				router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: users}))
				reached := false
				router.Handle(tc.method, "/api/v1/notebooks", func(c *gin.Context) {
					reached = true
					c.Status(http.StatusOK)
				})

				req := httptest.NewRequest(tc.method, "/api/v1/notebooks", nil)
				req.Header.Set("Authorization", "Bearer alice-token")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
				require.Equal(t, tc.wantStatus == http.StatusOK, reached)
			})
		}
	})

	t.Run("internal accounting download opt-in preserves mirror proxy accounting without opening public API or non-mirror tokens", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			allowAccounting bool
			path            string
			app             types.AccessTokenApp
			username        string
			permission      string
			wantStatus      int
		}{
			{name: "public API blocks mirror token POST /accounting/multisync/downloads", allowAccounting: false, path: "/api/v1/accounting/multisync/downloads", app: types.AccessTokenAppMirror, username: "multisync", wantStatus: http.StatusForbidden},
			{name: "internal accounting allows mirror token POST /accounting/multisync/downloads", allowAccounting: true, path: "/api/v1/accounting/multisync/downloads", app: types.AccessTokenAppMirror, username: "multisync", wantStatus: http.StatusOK},
			{name: "internal accounting rejects ordinary user read-only AccessToken on POST /accounting/multisync/downloads", allowAccounting: true, path: "/api/v1/accounting/multisync/downloads", app: types.AccessTokenAppGit, username: "alice", permission: "read", wantStatus: http.StatusForbidden},
			{name: "internal accounting rejects multisync ordinary git AccessToken on POST /accounting/multisync/downloads", allowAccounting: true, path: "/api/v1/accounting/multisync/downloads", app: types.AccessTokenAppGit, username: "multisync", wantStatus: http.StatusForbidden},
			{name: "internal accounting still blocks POST /accounting/multisync/quotas", allowAccounting: true, path: "/api/v1/accounting/multisync/quotas", app: types.AccessTokenAppMirror, username: "multisync", wantStatus: http.StatusForbidden},
			{name: "internal accounting still blocks POST /accounting/order", allowAccounting: true, path: "/api/v1/accounting/order", app: types.AccessTokenAppMirror, username: "multisync", wantStatus: http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := mockrpc.NewMockUserSvcClient(t)
				client.EXPECT().VerifyByAccessToken(mock.Anything, "sync-or-ro-token").Return(&types.CheckAccessTokenResp{
					Application: tc.app,
					Username:    tc.username,
					UserUUID:    "sync-uuid",
					Permission:  tc.permission,
				}, nil).Once()
				users := mockdb.NewMockUserStore(t)
				expectAccountIdentityCheck(users, "sync-uuid")

				router := gin.New()
				router.Use(newAuthenticator(cfg, authenticatorDependencies{
					users:                            client,
					userStore:                        users,
					allowMultiSyncAccountingDownload: tc.allowAccounting,
				}))
				reached := false
				router.POST(tc.path, func(c *gin.Context) {
					reached = true
					c.Status(http.StatusOK)
				})

				req := httptest.NewRequest(http.MethodPost, tc.path, nil)
				req.Header.Set("Authorization", "Bearer sync-or-ro-token")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
				require.Equal(t, tc.wantStatus == http.StatusOK, reached)
			})
		}
	})
}

func TestMustUserOrgApiKeyRejectsMultiSyncAndReadOnlyTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.MultiSync.ReadOnlyAccounts = []string{"sync-ro"}

	for _, tc := range []struct {
		name       string
		authType   httpbase.AuthType
		username   string
		permission string
		wantStatus int
	}{
		{name: "normal user API key allowed on GET /v1/realtime", authType: httpbase.AuthTypeUserOrgApiKey, username: "alice", wantStatus: http.StatusOK},
		{name: "normal user AgentAccessToken allowed on GET /v1/realtime", authType: httpbase.AuthTypeAgentAccessToken, username: "alice", wantStatus: http.StatusOK},
		{name: "multisync AgentAccessToken forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeAgentAccessToken, username: "multisync", wantStatus: http.StatusForbidden},
		{name: "normal user OAuthAccessToken allowed on GET /v1/realtime", authType: httpbase.AuthTypeOAuthAccessToken, username: "alice", wantStatus: http.StatusOK},
		{name: "multisync OAuthAccessToken forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeOAuthAccessToken, username: "multisync", wantStatus: http.StatusForbidden},
		{name: "normal user ordinary AccessToken gets 401 on GET /v1/realtime", authType: httpbase.AuthTypeAccessToken, username: "alice", wantStatus: http.StatusUnauthorized},
		{name: "anonymous request gets 401 on GET /v1/realtime", wantStatus: http.StatusUnauthorized},
		{name: "multisync API key forbidden on GET /v1/realtime", authType: httpbase.AuthTypeUserOrgApiKey, username: "multisync", wantStatus: http.StatusForbidden},
		{name: "multisync ordinary AccessToken forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeAccessToken, username: "multisync", wantStatus: http.StatusForbidden},
		{name: "multisync JWT forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeJwt, username: "multisync", wantStatus: http.StatusForbidden},
		{name: "mixed-case MultiSync API key forbidden", authType: httpbase.AuthTypeUserOrgApiKey, username: "MultiSync", wantStatus: http.StatusForbidden},
		{name: "configured read-only account API key forbidden", authType: httpbase.AuthTypeUserOrgApiKey, username: "sync-ro", wantStatus: http.StatusForbidden},
		{name: "MultiSyncToken forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeMultiSyncToken, username: "alice", wantStatus: http.StatusForbidden},
		{name: "read-permission AccessToken forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeAccessToken, username: "alice", permission: "read", wantStatus: http.StatusForbidden},
		{name: "read-permission API key forbidden (403) on GET /v1/realtime", authType: httpbase.AuthTypeUserOrgApiKey, username: "alice", permission: "read", wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				if tc.authType != "" {
					httpbase.SetAuthType(c, tc.authType)
					httpbase.SetAccessToken(c, "gk_test_key")
					httpbase.SetCurrentTokenName(c, "builtin")
				}
				if tc.username != "" {
					httpbase.SetCurrentUser(c, tc.username)
					httpbase.SetCurrentUserUUID(c, "user-uuid")
					httpbase.SetCurrentNamespaceUUID(c, "ns-uuid")
				}
				httpbase.SetCurrentTokenPermission(c, tc.permission)
				c.Next()
			})
			reached := false
			router.GET("/v1/realtime", MustUserOrgApiKey(cfg), func(c *gin.Context) {
				reached = true
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/realtime", nil))
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusOK, reached)
		})
	}
}

func TestForbidMultiSyncReadOnlyAccountBlocksEvenGet(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.MultiSync.ReadOnlyAccounts = []string{"sync-ro"}

	for _, tc := range []struct {
		name       string
		username   string
		authType   httpbase.AuthType
		ctxMarked  bool
		wantStatus int
	}{
		{name: "anonymous allowed", wantStatus: http.StatusOK},
		{name: "normal user allowed", username: "alice", authType: httpbase.AuthTypeAccessToken, wantStatus: http.StatusOK},
		{name: "multisync AccessToken GET forbidden", username: "multisync", authType: httpbase.AuthTypeAccessToken, wantStatus: http.StatusForbidden},
		{name: "multisync JWT GET forbidden", username: "MULTISYNC", authType: httpbase.AuthTypeJwt, wantStatus: http.StatusForbidden},
		{name: "context-marked configured read-only account forbidden even without cfg", username: "custom-ro", authType: httpbase.AuthTypeAccessToken, ctxMarked: true, wantStatus: http.StatusForbidden},
		{name: "MultiSyncToken GET forbidden", username: "alice", authType: httpbase.AuthTypeMultiSyncToken, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				if tc.username != "" {
					httpbase.SetCurrentUser(c, tc.username)
				}
				if tc.authType != "" {
					httpbase.SetAuthType(c, tc.authType)
				}
				if tc.ctxMarked {
					httpbase.SetMultiSyncReadOnly(c, true)
				}
				c.Next()
			})
			reached := false
			router.GET("/v1/sandboxes/demo", ForbidMultiSyncReadOnlyAccount(), func(c *gin.Context) {
				reached = true
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/sandboxes/demo", nil))
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusOK, reached)
		})
	}
}

func TestRestrictMultiSyncGitToRead(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const oid = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	for _, tc := range []struct {
		name       string
		username   string
		authType   httpbase.AuthType
		method     string
		target     string
		body       string
		wantStatus int
	}{
		// Allowed read operations for multisync
		{name: "multisync info/refs upload-pack allowed", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-upload-pack", wantStatus: http.StatusOK},
		{name: "multisync git-upload-pack allowed", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "multisync lfs batch download allowed", username: "multisync", authType: httpbase.AuthTypeJwt, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[{"oid":"` + oid + `","size":12}]}`, wantStatus: http.StatusOK},
		{name: "multisync lfs object download allowed", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/lfs/" + oid, wantStatus: http.StatusOK},
		{name: "multisync lfs list locks allowed", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/lfs/locks", wantStatus: http.StatusOK},

		// Forbidden write operations for multisync
		{name: "multisync info/refs receive-pack forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "multisync info/refs duplicate service param forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-upload-pack&service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "multisync info/refs semicolon query pollution forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-upload-pack;service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "multisync git-receive-pack forbidden", username: "MultiSync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch upload forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch duplicate operation key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"upload","operation":"download"}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch case-colliding operation key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"Operation":"download"}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch duplicate objects key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch case-colliding objects key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"Objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch unicode-folded objects key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: "{\"operation\":\"download\",\"objects\":[],\"object\u017f\":[]}", wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch case-colliding transfers key forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","transfers":["basic"],"Transfers":["basic"]}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch trailing json object forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download"}{"operation":"upload"}`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs batch malformed forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{bad-json`, wantStatus: http.StatusForbidden},
		{name: "multisync lfs upload PUT forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPut, target: "/models/org/repo.git/info/lfs/objects/" + oid + "/12", wantStatus: http.StatusForbidden},
		{name: "multisync lfs verify POST forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/verify", wantStatus: http.StatusForbidden},
		{name: "multisync lfs create lock POST forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/locks", wantStatus: http.StatusForbidden},
		{name: "multisync lfs unlock POST forbidden", username: "multisync", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/locks/1/unlock", wantStatus: http.StatusForbidden},

		// Normal user remains allowed to push and upload LFS
		{name: "normal user git-receive-pack allowed", username: "alice", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/git-receive-pack", wantStatus: http.StatusOK},
		{name: "normal user lfs batch upload allowed", username: "alice", authType: httpbase.AuthTypeGitAccessToken, method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			gitHTTP := router.Group("/:repo_type/:namespace/:name")
			gitHTTP.Use(func(c *gin.Context) {
				httpbase.SetCurrentUser(c, tc.username)
				httpbase.SetAuthType(c, tc.authType)
				c.Next()
			})
			gitHTTP.Use(RestrictMultiSyncGitToRead(&config.Config{}))

			var capturedBody string
			handler := func(c *gin.Context) {
				if c.Request.Body != nil {
					b, _ := io.ReadAll(c.Request.Body)
					capturedBody = string(b)
				}
				c.Status(http.StatusOK)
			}
			gitHTTP.GET("/info/refs", handler)
			gitHTTP.POST("/git-upload-pack", handler)
			gitHTTP.POST("/git-receive-pack", handler)
			gitHTTP.POST("/info/lfs/objects/batch", handler)
			gitHTTP.PUT("/info/lfs/objects/:oid/:size", handler)
			gitHTTP.GET("/info/lfs/:oid", handler)
			gitHTTP.POST("/info/lfs/verify", handler)
			gitHTTP.GET("/info/lfs/locks", handler)
			gitHTTP.POST("/info/lfs/locks", handler)
			gitHTTP.POST("/info/lfs/locks/:lid/unlock", handler)

			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = bytes.NewBufferString(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.target, bodyReader)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			if tc.wantStatus == http.StatusOK && tc.body != "" {
				require.Equal(t, tc.body, capturedBody, "LFS batch body must be restored for downstream handler")
			}
		})
	}
}

func TestRestrictMultiSyncMirrorProxyToRead(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var capturedBody string
	router := gin.New()
	rGroup := router.Group("/:repo_type/:namespace/:name", RestrictMultiSyncMirrorProxyToRead())
	okHandler := func(c *gin.Context) {
		if c.Request.Body != nil {
			b, _ := io.ReadAll(c.Request.Body)
			capturedBody = string(b)
		}
		c.Status(http.StatusOK)
	}
	rGroup.POST("/git-upload-pack", okHandler)
	rGroup.POST("/git-receive-pack", okHandler)
	rGroup.GET("/info/refs", okHandler)
	rGroup.GET("/HEAD", okHandler)
	rGroup.POST("/info/lfs/objects/batch", okHandler)
	rGroup.GET("/info/lfs/objects/:oid", okHandler)

	for _, tc := range []struct {
		name       string
		method     string
		target     string
		body       string
		wantStatus int
	}{
		{name: "upload-pack allowed", method: http.MethodPost, target: "/models/org/repo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "info/refs upload-pack allowed", method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-upload-pack", wantStatus: http.StatusOK},
		{name: "info/refs dumb http allowed", method: http.MethodGet, target: "/models/org/repo.git/info/refs", wantStatus: http.StatusOK},
		{name: "HEAD allowed", method: http.MethodGet, target: "/models/org/repo.git/HEAD", wantStatus: http.StatusOK},
		{name: "lfs batch download allowed", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[{"oid":"abc123","size":10}]}`, wantStatus: http.StatusOK},
		{name: "lfs object download allowed", method: http.MethodGet, target: "/models/org/repo.git/info/lfs/objects/abc123", wantStatus: http.StatusOK},
		{name: "git-receive-pack forbidden", method: http.MethodPost, target: "/models/org/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "info/refs receive-pack forbidden", method: http.MethodGet, target: "/models/org/repo.git/info/refs?service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "lfs batch upload forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusForbidden},
		{name: "lfs batch duplicate operation key forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"upload","operation":"download"}`, wantStatus: http.StatusForbidden},
		{name: "lfs batch case-colliding operation key forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"Operation":"download"}`, wantStatus: http.StatusForbidden},
		{name: "lfs batch duplicate objects key forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "lfs batch case-colliding objects key forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"Objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "lfs batch unicode-folded objects key forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: "{\"operation\":\"download\",\"objects\":[],\"object\u017f\":[]}", wantStatus: http.StatusForbidden},
		{name: "lfs batch trailing json object forbidden", method: http.MethodPost, target: "/models/org/repo.git/info/lfs/objects/batch", body: `{"operation":"download"}{"operation":"upload"}`, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capturedBody = ""
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, body))
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			if tc.wantStatus == http.StatusOK && tc.body != "" {
				require.Equal(t, tc.body, capturedBody, "LFS batch body must be restored for downstream handler")
			}
		})
	}
}

// TestGitHTTPRealAuthChainReadOnlyEnforcement exercises the real Git HTTP middleware
// chain (GitHTTPParamMiddleware -> gitJWTAuthenticator -> gitAccountAuthenticator ->
// RestrictMultiSyncGitToRead) with mocked token/user verification to verify that
// ordinary users' permission="read" Git tokens and multisync credentials are restricted
// to reads while ordinary users' standard Git tokens keep write access.
func TestGitHTTPRealAuthChainReadOnlyEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		signingKey = "git-real-auth-chain-signing-key"
		oid        = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	cfg := &config.Config{}
	cfg.JWT.SigningKey = signingKey

	multisyncJWT := signTestJWT(t, signingKey, "multisync-uuid", "multisync")
	basicHeader := func(user, secret string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+secret))
	}

	type testCase struct {
		name       string
		authHeader string
		token      string
		isJWT      bool
		user       *database.User
		method     string
		target     string
		body       string
		wantStatus int
	}

	aliceReadOnly := &database.User{
		UUID: "alice-uuid", Username: "alice", AccountStatus: types.AccountStatusActive, MatchedTokenPermission: "read",
	}
	aliceReadOnlyPadded := &database.User{
		UUID: "alice-uuid", Username: "alice", AccountStatus: types.AccountStatusActive, MatchedTokenPermission: " READ ",
	}
	aliceDefault := &database.User{
		UUID: "alice-uuid", Username: "alice", AccountStatus: types.AccountStatusActive, MatchedTokenPermission: "",
	}
	aliceWrite := &database.User{
		UUID: "alice-uuid", Username: "alice", AccountStatus: types.AccountStatusActive, MatchedTokenPermission: "write",
	}
	multisyncNormal := &database.User{
		UUID: "multisync-uuid", Username: "multisync", AccountStatus: types.AccountStatusActive, MatchedTokenPermission: "",
	}

	cases := []testCase{
		// Ordinary user with permission="read" Git token (Basic & Bearer): reads allowed, writes forbidden
		{name: "alice read token basic info/refs upload-pack allowed", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodGet, target: "/models/alice/repo.git/info/refs?service=git-upload-pack", wantStatus: http.StatusOK},
		{name: "alice read token bearer git-upload-pack allowed", authHeader: "Bearer alice-ro-token", token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "alice read token basic lfs batch download allowed", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[{"oid":"` + oid + `","size":10}]}`, wantStatus: http.StatusOK},
		{name: "alice read token bearer lfs object download allowed", authHeader: "Bearer alice-ro-token", token: "alice-ro-token", user: aliceReadOnly, method: http.MethodGet, target: "/models/alice/repo.git/info/lfs/" + oid, wantStatus: http.StatusOK},
		{name: "alice read token basic info/refs receive-pack forbidden", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodGet, target: "/models/alice/repo.git/info/refs?service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice read token basic git-receive-pack forbidden", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice read token bearer git-receive-pack forbidden", authHeader: "Bearer alice-ro-token", token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice padded READ token basic git-receive-pack forbidden", authHeader: basicHeader("alice", "alice-ro-pad"), token: "alice-ro-pad", user: aliceReadOnlyPadded, method: http.MethodPost, target: "/models/alice/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice read token basic lfs batch upload forbidden", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusForbidden},
		{name: "alice read token basic lfs batch duplicate objects forbidden", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"Objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "alice read token basic lfs upload PUT forbidden", authHeader: basicHeader("alice", "alice-ro-token"), token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPut, target: "/models/alice/repo.git/info/lfs/objects/" + oid + "/10", wantStatus: http.StatusForbidden},
		{name: "alice read token bearer lfs create lock forbidden", authHeader: "Bearer alice-ro-token", token: "alice-ro-token", user: aliceReadOnly, method: http.MethodPost, target: "/models/alice/repo.git/info/lfs/locks", wantStatus: http.StatusForbidden},

		// Ordinary user with normal/write Git token: writes remain allowed
		{name: "alice default token basic info/refs receive-pack allowed", authHeader: basicHeader("alice", "alice-rw-token"), token: "alice-rw-token", user: aliceDefault, method: http.MethodGet, target: "/models/alice/repo.git/info/refs?service=git-receive-pack", wantStatus: http.StatusOK},
		{name: "alice default token basic git-receive-pack allowed", authHeader: basicHeader("alice", "alice-rw-token"), token: "alice-rw-token", user: aliceDefault, method: http.MethodPost, target: "/models/alice/repo.git/git-receive-pack", wantStatus: http.StatusOK},
		{name: "alice write token bearer git-receive-pack allowed", authHeader: "Bearer alice-write-token", token: "alice-write-token", user: aliceWrite, method: http.MethodPost, target: "/models/alice/repo.git/git-receive-pack", wantStatus: http.StatusOK},
		{name: "alice default token basic lfs batch upload allowed", authHeader: basicHeader("alice", "alice-rw-token"), token: "alice-rw-token", user: aliceDefault, method: http.MethodPost, target: "/models/alice/repo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusOK},
		{name: "alice default token basic lfs upload PUT allowed", authHeader: basicHeader("alice", "alice-rw-token"), token: "alice-rw-token", user: aliceDefault, method: http.MethodPut, target: "/models/alice/repo.git/info/lfs/objects/" + oid + "/10", wantStatus: http.StatusOK},

		// multisync account with ordinary Git token or JWT: reads allowed, writes forbidden
		{name: "multisync git token basic git-upload-pack allowed", authHeader: basicHeader("multisync", "ms-git-token"), token: "ms-git-token", user: multisyncNormal, method: http.MethodPost, target: "/models/org/repo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "multisync git token basic git-receive-pack forbidden", authHeader: basicHeader("multisync", "ms-git-token"), token: "ms-git-token", user: multisyncNormal, method: http.MethodPost, target: "/models/org/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "multisync login JWT bearer git-upload-pack allowed", authHeader: "Bearer " + multisyncJWT, token: multisyncJWT, isJWT: true, user: multisyncNormal, method: http.MethodPost, target: "/models/org/repo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "multisync login JWT bearer git-receive-pack forbidden", authHeader: "Bearer " + multisyncJWT, token: multisyncJWT, isJWT: true, user: multisyncNormal, method: http.MethodPost, target: "/models/org/repo.git/git-receive-pack", wantStatus: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			rc := mockcache.NewMockRedisClient(t)
			if tc.isJWT {
				rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, tc.token).Return(false, nil).Once()
				rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
				var queryOpts []any
				for _, opt := range gitJWTUserQueryOptions(true) {
					queryOpts = append(queryOpts, opt)
				}
				users.EXPECT().FindByUUID(mock.Anything, tc.user.UUID, queryOpts...).Return(tc.user, nil).Once()
				users.EXPECT().CheckTokenIdentity(mock.Anything, tc.user.UUID, mock.Anything).Return(nil).Once()
			} else {
				users.EXPECT().FindByGitAccessToken(mock.Anything, tc.token).Return(tc.user, nil).Once()
			}

			var reached bool
			var capturedBody string
			handler := func(c *gin.Context) {
				reached = true
				require.Equal(t, tc.user.Username, httpbase.GetCurrentUser(c))
				if !tc.isJWT {
					require.Equal(t, tc.user.MatchedTokenPermission, httpbase.GetCurrentTokenPermission(c))
				}
				if c.Request.Body != nil {
					b, _ := io.ReadAll(c.Request.Body)
					capturedBody = string(b)
				}
				c.Status(http.StatusOK)
			}

			router := gin.New()
			gitHTTP := router.Group("/:repo_type/:namespace/:name")
			gitHTTP.Use(GitHTTPParamMiddleware())
			gitHTTP.Use(gitJWTAuthenticator(cfg, users, rc))
			gitHTTP.Use(gitAccountAuthenticator(users))
			gitHTTP.Use(RestrictMultiSyncGitToRead(cfg))
			gitHTTP.GET("/info/refs", handler)
			gitHTTP.POST("/git-upload-pack", handler)
			gitHTTP.POST("/git-receive-pack", handler)
			gitHTTP.POST("/info/lfs/objects/batch", handler)
			gitHTTP.PUT("/info/lfs/objects/:oid/:size", handler)
			gitHTTP.GET("/info/lfs/:oid", handler)
			gitHTTP.POST("/info/lfs/locks", handler)

			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.target, bodyReader)
			req.Header.Set("Authorization", tc.authHeader)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusOK, reached)
			if tc.wantStatus == http.StatusOK && tc.body != "" {
				require.Equal(t, tc.body, capturedBody)
			}
		})
	}
}

func TestAuthSessionEnforcesConfiguredReadOnlyAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.MultiSync.ReadOnlyAccounts = []string{"sync-ro"}

	for _, tc := range []struct {
		name       string
		username   string
		method     string
		wantStatus int
	}{
		{name: "configured sync-ro session GET allowed", username: "sync-ro", method: http.MethodGet, wantStatus: http.StatusOK},
		{name: "configured sync-ro session POST forbidden", username: "sync-ro", method: http.MethodPost, wantStatus: http.StatusForbidden},
		{name: "normal alice session POST allowed", username: "alice", method: http.MethodPost, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().CheckTokenIdentity(mock.Anything, "sess-uuid", mock.Anything).Return(nil).Once()

			router := gin.New()
			router.Use(sessions.Sessions("test_session", cookie.NewStore([]byte("secret"))))
			router.Use(func(c *gin.Context) {
				s := sessions.Default(c)
				s.Set(httpbase.CurrentUserCtxVar, tc.username)
				setSessionSource(s)
				s.Set(httpbase.CurrentUserUUIDCtxVar, "sess-uuid")
				c.Next()
			})
			router.Use(restoreSession(users, cfg, sessionRedis(t)))
			reached := false
			router.Handle(tc.method, "/resource", func(c *gin.Context) {
				reached = true
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(tc.method, "/resource", nil))
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusOK, reached)
		})
	}
}
