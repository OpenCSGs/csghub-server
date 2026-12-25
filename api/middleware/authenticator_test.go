package middleware

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	mock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	mock_rpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestRestrictMultiSyncTokenToRead(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name           string
		authType       httpbase.AuthType
		method         string
		expectedStatus int
		shouldAbort    bool
	}{
		{
			name:           "MultiSyncToken with GET should pass",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "GET",
			expectedStatus: http.StatusOK,
			shouldAbort:    false,
		},
		{
			name:           "MultiSyncToken with HEAD should pass",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "HEAD",
			expectedStatus: http.StatusOK,
			shouldAbort:    false,
		},
		{
			name:           "MultiSyncToken with POST should be forbidden",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "POST",
			expectedStatus: http.StatusForbidden,
			shouldAbort:    true,
		},
		{
			name:           "MultiSyncToken with PUT should be forbidden",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "PUT",
			expectedStatus: http.StatusForbidden,
			shouldAbort:    true,
		},
		{
			name:           "MultiSyncToken with DELETE should be forbidden",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "DELETE",
			expectedStatus: http.StatusForbidden,
			shouldAbort:    true,
		},
		{
			name:           "MultiSyncToken with PATCH should be forbidden",
			authType:       httpbase.AuthTypeMultiSyncToken,
			method:         "PATCH",
			expectedStatus: http.StatusForbidden,
			shouldAbort:    true,
		},
		{
			name:           "JWT with POST should pass",
			authType:       httpbase.AuthTypeJwt,
			method:         "POST",
			expectedStatus: http.StatusOK,
			shouldAbort:    false,
		},
		{
			name:           "AccessToken with POST should pass",
			authType:       httpbase.AuthTypeAccessToken,
			method:         "POST",
			expectedStatus: http.StatusOK,
			shouldAbort:    false,
		},
		{
			name:           "ApiKey with DELETE should pass",
			authType:       httpbase.AuthTypeSystemApiKey,
			method:         "DELETE",
			expectedStatus: http.StatusOK,
			shouldAbort:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				httpbase.SetAuthType(c, tt.authType)
				httpbase.SetCurrentUser(c, "testuser")
				c.Next()
			})
			router.Use(RestrictMultiSyncTokenToRead())

			handlerCalled := false
			router.Handle(tt.method, "/test", func(c *gin.Context) {
				handlerCalled = true
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(tt.method, "/test", nil)
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)

			if tt.shouldAbort {
				assert.Equal(t, tt.expectedStatus, w.Code, "Expected status code to match")
				assert.False(t, handlerCalled, "Handler should not be called when request is aborted")
			} else {
				assert.Equal(t, tt.expectedStatus, w.Code, "Expected status code to match")
			}
		})
	}
}

func TestRestrictMultiSyncTokenToRead_CloneOperation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		httpbase.SetAuthType(c, httpbase.AuthTypeMultiSyncToken)
		httpbase.SetCurrentUser(c, "testuser")
		c.Next()
	})
	router.Use(RestrictMultiSyncTokenToRead())

	router.GET("/api/v1/models/:namespace/:name/resolve/:ref/*filepath", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest("GET", "/api/v1/models/user/model-name/resolve/main/file.txt", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "Clone operation (GET) should be allowed for MultiSyncToken")
}

// TestAuthenticator distinguishes invalid credentials from service failures without external dependencies.
func TestAuthenticator(t *testing.T) {
	gin.SetMode(gin.TestMode)

	apiToken := "test-api-token-for-ut"
	cfg := &config.Config{}
	cfg.APIToken = apiToken
	cfg.JWT.SigningKey = "test-signing-key"

	validClaims := &types.JWTClaims{
		UUID:        "test-user-uuid",
		CurrentUser: "testuser",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims)
	validToken, _ := token.SignedString([]byte(cfg.JWT.SigningKey))
	legacyClaims := *validClaims
	legacyClaims.UUID = ""
	legacyToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &legacyClaims).SignedString([]byte(cfg.JWT.SigningKey))
	require.NoError(t, err)

	tests := []struct {
		name           string
		authHeader     string
		expectedStatus int
		handlerCalled  bool
		isJWTTest      bool
		inBlacklist    bool
		verifyToken    string
		verifyErr      error
	}{
		{
			name:           "no Authorization header passes through",
			authHeader:     "",
			expectedStatus: http.StatusOK,
			handlerCalled:  true,
		},
		{
			name:           "invalid scheme returns 401",
			authHeader:     "Digest xxx",
			expectedStatus: http.StatusUnauthorized,
			handlerCalled:  false,
		},
		{
			name:           "Bearer with valid API token passes",
			authHeader:     "Bearer " + apiToken,
			expectedStatus: http.StatusOK,
			handlerCalled:  true,
		},
		{
			name:           "Bearer with invalid token returns 401",
			authHeader:     "Bearer invalid-token",
			expectedStatus: http.StatusUnauthorized,
			handlerCalled:  false,
			verifyToken:    "invalid-token",
			verifyErr:      &rpc.HTTPStatusError{StatusCode: http.StatusNotFound},
		},
		{
			name:           "Bearer JWT without UUID returns 401 without token lookup",
			authHeader:     "Bearer " + legacyToken,
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:           "Bearer dotted access token service failure returns 500",
			authHeader:     "Bearer access.token.value",
			expectedStatus: http.StatusInternalServerError,
			verifyToken:    "access.token.value",
			verifyErr:      errors.New("user service unavailable"),
		},
		{
			name:           "Bearer with user service failure returns 500",
			authHeader:     "Bearer token",
			expectedStatus: http.StatusInternalServerError,
			verifyToken:    "token",
			verifyErr:      errors.New("user service unavailable"),
		},
		{
			name:           "Basic with malformed credentials returns 401",
			authHeader:     "Basic invalid-base64-or-bad-credentials",
			expectedStatus: http.StatusUnauthorized,
			handlerCalled:  false,
		},
		{
			name:           "Basic with invalid token returns 401",
			authHeader:     "Basic " + base64.StdEncoding.EncodeToString([]byte("owner:invalid-token")),
			expectedStatus: http.StatusUnauthorized,
			verifyToken:    "invalid-token",
			verifyErr:      &rpc.HTTPStatusError{StatusCode: http.StatusNotFound},
		},
		{
			name:           "Basic with user service failure returns 500",
			authHeader:     "Basic " + base64.StdEncoding.EncodeToString([]byte("owner:token")),
			expectedStatus: http.StatusInternalServerError,
			verifyToken:    "token",
			verifyErr:      errors.New("user service unavailable"),
		},
		{
			name:           "JWT token in blacklist returns 401",
			authHeader:     "Bearer " + validToken,
			expectedStatus: http.StatusUnauthorized,
			handlerCalled:  false,
			isJWTTest:      true,
			inBlacklist:    true,
		},
		{
			name:           "JWT token not in blacklist passes",
			authHeader:     "Bearer " + validToken,
			expectedStatus: http.StatusOK,
			handlerCalled:  true,
			isJWTTest:      true,
			inBlacklist:    false,
		},
		{
			name:           "credential runtime token passes through",
			authHeader:     "Bearer runtime-credential-token",
			expectedStatus: http.StatusOK,
			handlerCalled:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.isJWTTest {
				mockRedis := cache.NewMockRedisClient(t)
				tokenStr := strings.TrimPrefix(tt.authHeader, "Bearer ")

				mockRedis.EXPECT().SIsMember(mock.Anything, "jwt_blacklist", tokenStr).Return(tt.inBlacklist, nil)

				mockRedis.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("GET", "/test", nil)

				result, err := isValidJWTToken(c, cfg, tokenStr, mockRedis)
				if tt.expectedStatus == http.StatusOK {
					require.NoError(t, err)
					assert.True(t, result)
				} else {
					require.Error(t, err)
					assert.False(t, result)
				}
			} else {
				client := mock_rpc.NewMockUserSvcClient(t)
				if tt.verifyToken != "" {
					client.EXPECT().VerifyByAccessToken(mock.Anything, tt.verifyToken).Return(nil, tt.verifyErr).Once()
				}
				store := mockdb.NewMockUserStore(t)
				router := gin.New()
				router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: store}))

				handlerCalled := false
				path := "/test"
				if tt.name == "credential runtime token passes through" {
					path = "/api/v1/agent/credentials/runtime/github"
				}

				router.GET(path, func(c *gin.Context) {
					handlerCalled = true
					c.Status(http.StatusOK)
				})

				req := httptest.NewRequest(http.MethodGet, path, nil)
				if tt.authHeader != "" {
					req.Header.Set("Authorization", tt.authHeader)
				}
				w := httptest.NewRecorder()

				router.ServeHTTP(w, req)

				assert.Equal(t, tt.expectedStatus, w.Code)
				assert.Equal(t, tt.handlerCalled, handlerCalled)
			}
		})
	}
}

// TestUsesDelegatedAuth checks exact endpoints and existing slash-terminated prefixes.
func TestUsesDelegatedAuth(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{
			name: "runtime credential get",
			path: "/api/v1/agent/credentials/runtime/gitlab-devops",
			want: true,
		},
		{
			name: "runtime credential session revoke",
			path: "/api/v1/agent/credentials/runtime/session/revoke",
			want: true,
		},
		{
			name: "management credential route",
			path: "/api/v1/agent/credentials/gitlab-devops",
			want: false,
		},
		{
			name: "runtime prefix without child path",
			path: "/api/v1/agent/credentials/runtime",
			want: false,
		},
		{name: "runtime prefix root", path: "/api/v1/agent/credentials/runtime/", want: true},
		{name: "runtime neighboring path", path: "/api/v1/agent/credentials/runtime-extra/item", want: false},
		{name: "OAuth exchange endpoint", path: "/api/v1/oauth/exchange", want: true},
		{name: "OAuth exchange child path", path: "/api/v1/oauth/exchange/other", want: false},
		{name: "OAuth exchange neighboring path", path: "/api/v1/oauth/exchange-extra", want: false},
		{name: "OAuth exchange trailing slash", path: "/api/v1/oauth/exchange/", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, usesDelegatedAuth(http.MethodGet, tt.path))
		})
	}
}

func TestIsValidAccessToken_CSGHubNamespaceUUID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const userUUID = "1413e7f5-5bf3-4614-bf35-0e8be73747ee"

	tests := []struct {
		name           string
		tokenNSUUID    string
		expectedNSUUID string
	}{
		{
			name:           "csghub token with empty ns_uuid falls back to user uuid",
			tokenNSUUID:    "",
			expectedNSUUID: userUUID,
		},
		{
			name:           "csghub token with ns_uuid keeps it",
			tokenNSUUID:    "org-ns-uuid",
			expectedNSUUID: "org-ns-uuid",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/test", nil)

			userSvcClient := mock_rpc.NewMockUserSvcClient(t)
			userSvcClient.EXPECT().VerifyByAccessToken(mock.Anything, "csghub-token").Return(&types.CheckAccessTokenResp{
				Application: types.AccessTokenAppCSGHub,
				Username:    "jun",
				UserUUID:    userUUID,
				NSUUID:      tt.tokenNSUUID,
				TokenName:   "test-token",
			}, nil)

			valid, err := isValidAccessToken(ctx, userSvcClient, "csghub-token", false)
			require.NoError(t, err)
			assert.True(t, valid)
			assert.Equal(t, "jun", httpbase.GetCurrentUser(ctx))
			assert.Equal(t, userUUID, httpbase.GetCurrentUserUUID(ctx))
			assert.Equal(t, tt.expectedNSUUID, httpbase.GetCurrentNamespaceUUID(ctx))
			assert.Equal(t, httpbase.AuthTypeAccessToken, httpbase.GetAuthType(ctx))
		})
	}
}

// TestAuthenticatedSyncTokenReadOnly covers the API and SDK chains with both credential formats.
func TestAuthenticatedSyncTokenReadOnly(t *testing.T) {
	for _, sdk := range []bool{false, true} {
		for _, scheme := range []string{"Bearer", "Basic"} {
			for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
				name := "api/" + scheme + "/" + method
				if sdk {
					name = "sdk/" + scheme + "/" + method
				}
				t.Run(name, func(t *testing.T) {
					client := mock_rpc.NewMockUserSvcClient(t)
					client.EXPECT().VerifyByAccessToken(mock.Anything, "sync-token").Return(&types.CheckAccessTokenResp{
						Application: types.AccessTokenAppMirror, Username: "owner", UserUUID: "owner-uuid",
					}, nil).Once()
					users := mockdb.NewMockUserStore(t)
					expectAccountIdentityCheck(users, "owner-uuid")
					auth := newAuthenticator(&config.Config{APIToken: "system-secret"}, authenticatorDependencies{users: client, userStore: users})
					router := gin.New()
					var group *gin.RouterGroup
					path := "/api/v1/models"
					if sdk {
						group = router.Group("/hf", auth, RestrictMultiSyncTokenToRead())
						path = "/hf/models"
					} else {
						router.Use(auth, RestrictMultiSyncTokenToRead())
						group = router.Group("/api/v1")
					}
					reached := false
					group.Handle(method, "/models", MustLogin(), func(c *gin.Context) {
						reached = true
						require.Equal(t, httpbase.AuthTypeMultiSyncToken, httpbase.GetAuthType(c))
						c.Status(http.StatusNoContent)
					})
					req := httptest.NewRequest(method, path, nil)
					header := "Bearer sync-token"
					if scheme == "Basic" {
						header = "Basic " + base64.StdEncoding.EncodeToString([]byte("owner:sync-token"))
					}
					req.Header.Set("Authorization", header)
					res := httptest.NewRecorder()
					router.ServeHTTP(res, req)
					allowed := method == "GET" || method == "HEAD"
					want := http.StatusForbidden
					if allowed {
						want = http.StatusNoContent
					}
					require.Equal(t, want, res.Code, res.Body.String())
					require.Equal(t, allowed, reached)
				})
			}
		}
	}
}

// TestBasicTokenIdentity verifies token metadata and preserves the legacy CSGShip Basic identity.
func TestBasicTokenIdentity(t *testing.T) {
	for _, tc := range []struct {
		app       types.AccessTokenApp
		authType  httpbase.AuthType
		namespace string
		org       bool
	}{
		{app: types.AccessTokenAppCSGHub, authType: httpbase.AuthTypeAccessToken, namespace: "owner-uuid"},
		{app: types.AccessTokenAppMirror, authType: httpbase.AuthTypeMultiSyncToken},

		{app: types.AccessTokenAppStarship},
	} {
		t.Run(string(tc.app), func(t *testing.T) {
			client := mock_rpc.NewMockUserSvcClient(t)
			ns := ""
			if tc.org {
				ns = tc.namespace
			}
			client.EXPECT().VerifyByAccessToken(mock.Anything, "token").Return(&types.CheckAccessTokenResp{
				Application: tc.app, Username: "owner", UserUUID: "owner-uuid", NSUUID: ns,
				OrganizationKey: tc.org, ID: 42, TokenName: "test-key",
			}, nil).Once()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			valid, err := isValidBasicToken(c, client, base64.StdEncoding.EncodeToString([]byte("owner:token")))
			require.NoError(t, err)
			require.True(t, valid)
			require.Equal(t, "owner", httpbase.GetCurrentUser(c))
			require.Equal(t, "owner-uuid", httpbase.GetCurrentUserUUID(c))
			require.Equal(t, tc.authType, httpbase.GetAuthType(c))
			require.Equal(t, tc.namespace, httpbase.GetCurrentNamespaceUUID(c))
			require.Equal(t, tc.org, c.GetBool("verifiedOrganizationKey"))
			if tc.authType != "" {
				require.Equal(t, "token", httpbase.GetAccessToken(c))
				require.Equal(t, "test-key", httpbase.GetCurrentTokenName(c))
			}
		})
	}
}

func TestFrozenCreatorOrgKeyCannotAuthenticatePersonalRequests(t *testing.T) {
	client := mock_rpc.NewMockUserSvcClient(t)
	client.EXPECT().VerifyByAccessToken(mock.Anything, "shared").Return(&types.CheckAccessTokenResp{
		Application: types.AccessTokenAppAIGateway, NSUUID: "organization", TokenName: "team",
	}, nil)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	valid, err := isValidAccessToken(ctx, client, "shared", true)
	require.NoError(t, err)
	assert.True(t, valid)
	MustUserOrgApiKey(&config.Config{})(ctx)
	assert.False(t, ctx.IsAborted())
	MustLogin()(ctx)
	assert.True(t, ctx.IsAborted())
	valid, err = isValidBasicToken(ctx, client, base64.StdEncoding.EncodeToString([]byte("alice:shared")))
	require.NoError(t, err)
	assert.False(t, valid)
	valid, err = isValidBasicToken(ctx, client, base64.StdEncoding.EncodeToString([]byte(":shared")))
	require.NoError(t, err)
	assert.False(t, valid)
}

// TestResolveJWTUserUsesUUID prevents old JWT names and browser sessions from selecting a reused account name.
func TestResolveJWTUserUsesUUID(t *testing.T) {
	for _, tc := range []struct {
		name, uuid string
		user       *types.User
		want       bool
	}{
		{"renamed", "source-uuid", &types.User{UUID: "source-uuid", Username: "APPLE_abcd"}, true},
		{"missing uuid", "", nil, false},
		{"deleted user", "source-uuid", nil, false},
		{"mismatched response", "source-uuid", &types.User{UUID: "other", Username: "APPLE"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := mock_rpc.NewMockUserSvcClient(t)
			if tc.uuid != "" {
				client.EXPECT().GetUserByUUID(mock.Anything, tc.uuid).Return(tc.user, nil).Once()
			}
			r := gin.New()
			r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-key"))))
			r.GET("/", func(c *gin.Context) {
				sessions.Default(c).Set(httpbase.CurrentUserCtxVar, "APPLE")
				sessions.Default(c).Set(httpbase.CurrentUserUUIDCtxVar, tc.uuid)
				httpbase.SetCurrentUser(c, "APPLE")
				httpbase.SetCurrentUserUUID(c, tc.uuid)
				require.Equal(t, tc.want, resolveJWTUser(c, client))
				if tc.want {
					require.Equal(t, "APPLE_abcd", httpbase.GetCurrentUser(c))
					require.Equal(t, "APPLE_abcd", sessions.Default(c).Get(httpbase.CurrentUserCtxVar))
					AuthSession()(c)
					require.Equal(t, "APPLE_abcd", httpbase.GetCurrentUser(c))
				}
			})
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			client.AssertNotCalled(t, "GetUserByName", mock.Anything, mock.Anything)
		})
	}
}

// TestParseJWTRejectsMissingUUID ensures legacy username-only tokens cannot select an account after name reuse.
func TestParseJWTRejectsMissingUUID(t *testing.T) {
	claims := &types.JWTClaims{CurrentUser: "APPLE", RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("key"))
	require.NoError(t, err)
	_, err = parseJWTToken("key", token)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	claims.UUID = "source-uuid"
	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("key"))
	require.NoError(t, err)
	parsed, err := parseJWTToken("key", token)
	require.NoError(t, err)
	require.Equal(t, claims.UUID, parsed.UUID)
}

// TestAuthenticatorRenamedIdentity exercises both entry paths through the production middleware chain.
func TestAuthenticatorRenamedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session bool
		deleted bool
	}{{name: "bearer"}, {name: "browser session", session: true}, {name: "deleted user", deleted: true}} {
		t.Run(tc.name, func(t *testing.T) {
			// CE uses the RPC fixture. EE and SaaS use the same database predicate that enforces account freezing.
			sqlDB, dbMock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			db := bun.NewDB(sqlDB, pgdialect.New())
			previousDB := database.GetDB()
			database.SetDB(&database.DB{BunDB: db, Operator: database.Operator{Core: db}})
			t.Cleanup(func() {
				database.SetDB(previousDB)
				_ = db.Close()
			})
			rows := sqlmock.NewRows([]string{"username", "is_admin", "is_super_admin"})
			if !tc.deleted {
				rows.AddRow("APPLE_abcd", false, false)
			}
			dbMock.ExpectQuery(`SELECT "user"."username", EXISTS (SELECT 1 FROM user_roles AS ur JOIN roles AS ar ON ar.role_code = ur.role_code WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE) AS is_admin, EXISTS (SELECT 1 FROM user_roles AS ur JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE AND arp.permission_code = '*') AS is_super_admin FROM "users" AS "user" WHERE (uuid = 'source-uuid' AND NOT login_frozen) AND "user"."deleted_at" IS NULL`).WillReturnRows(rows)

			var rpcCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rpcCalls.Add(1)
				assert.Equal(t, "/api/v1/user/source-uuid", r.URL.Path)
				assert.Equal(t, "uuid", r.URL.Query().Get("type"))
				if tc.deleted {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.User{UUID: "source-uuid", Username: "APPLE_abcd"}}))
			}))
			defer server.Close()
			address, err := url.Parse(server.URL)
			require.NoError(t, err)
			port, err := strconv.Atoi(address.Port())
			require.NoError(t, err)
			cfg := &config.Config{}
			cfg.User.Host, cfg.User.Port = address.Scheme+"://"+address.Hostname(), port
			cfg.APIToken, cfg.JWT.SigningKey = "internal-key", "jwt-key"
			claims := &types.JWTClaims{UUID: "source-uuid", CurrentUser: "APPLE", RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.JWT.SigningKey))
			require.NoError(t, err)
			router := gin.New()
			router.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-key"))))
			// Inject the ban lookup while retaining the real edition-specific identity refresh path.
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().CheckTokenIdentity(mock.Anything, "source-uuid", mock.Anything).Return(nil).Once()
			if tc.session {
				users.EXPECT().CheckTokenIdentity(mock.Anything, "source-uuid", mock.Anything).Return(nil).Once()
			}
			client := rpc.NewUserSvcHttpClient(server.URL, rpc.AuthWithApiKey(cfg.APIToken))
			router.Use(buildJwtSessionWithDeps(cfg.JWT.SigningKey, users, sessionRedis(t), nil), newAuthenticator(cfg, authenticatorDependencies{redis: sessionRedis(t),
				users: client, userStore: users,
			}), restoreSession(users, nil, sessionRedis(t)))
			called := false
			router.GET("/", func(c *gin.Context) {
				called = true
				require.Equal(t, "source-uuid", httpbase.GetCurrentUserUUID(c))
				require.Equal(t, "APPLE_abcd", httpbase.GetCurrentUser(c))
				c.Status(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.session {
				request.URL.RawQuery = url.Values{"jwt": {token}}.Encode()
				setupRes := httptest.NewRecorder()
				router.ServeHTTP(setupRes, request)
				require.Equal(t, http.StatusFound, setupRes.Code)
				require.Equal(t, "/", setupRes.Header().Get("Location"))
				require.False(t, called)
				request = httptest.NewRequest(http.MethodGet, setupRes.Header().Get("Location"), nil)
				for _, ck := range setupRes.Result().Cookies() {
					request.AddCookie(ck)
				}
			} else {
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			want := http.StatusNoContent
			if tc.deleted {
				want = http.StatusUnauthorized
			}
			require.Equal(t, want, response.Code)
			require.Equal(t, !tc.deleted, called)
			if rpcCalls.Load() == 0 {
				require.NoError(t, dbMock.ExpectationsWereMet())
			} else {
				require.EqualValues(t, 1, rpcCalls.Load())
				require.Error(t, dbMock.ExpectationsWereMet(), "the RPC path must not also query the database")
			}
		})
	}
}

// TestGitJWTAuthenticatorInitialization rejects startup without a working revocation store.
func TestGitJWTAuthenticatorInitialization(t *testing.T) {
	redis := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.Redis.Endpoint = redis.Addr()
	redis.SetError("ERR Redis unavailable")
	auth, err := GitJWTAuthenticator(cfg)
	require.ErrorContains(t, err, "initialize Git JWT revocation store")
	require.ErrorContains(t, err, "pinging Redis")
	require.Nil(t, auth, "initialization failure must not return a usable middleware")

	// A fresh startup succeeds once Redis becomes available.
	redis.SetError("")
	auth, err = GitJWTAuthenticator(cfg)
	require.NoError(t, err)
	require.NotNil(t, auth)
	router := gin.New()
	router.GET("/", auth, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNoContent, response.Code)
}

// TestGitJWTAuthenticatorRedisRecovery keeps runtime failures closed and reuses the initialized client after recovery.
func TestGitJWTAuthenticatorRedisRecovery(t *testing.T) {
	redis := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.Redis.Endpoint = redis.Addr()
	auth, err := GitJWTAuthenticator(cfg)
	require.NoError(t, err)
	const token = "revoked.jwt.token"
	_, err = redis.SAdd(jwtBlacklistKey, token)
	require.NoError(t, err)
	router := gin.New()
	router.GET("/", auth, func(c *gin.Context) { t.Error("JWT verification failure reached the Git handler") })
	for _, tc := range []struct {
		name, redisError string
		status           int
	}{
		{"outage", "ERR Redis unavailable", http.StatusServiceUnavailable},
		{"recovered", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redis.SetError(tc.redisError)
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, tc.status, response.Code)
		})
	}
}

func testGitJWTConfig(signingKey string) *config.Config {
	cfg := &config.Config{}
	cfg.JWT.SigningKey = signingKey
	return cfg
}

// TestGitJWTAuthentication covers JWT identity, revocation, account freezing and legacy credentials.
func TestGitJWTAuthentication(t *testing.T) {
	claims := types.JWTClaims{UUID: "uuid", CurrentUser: "old-name", RegisteredClaims: jwt.RegisteredClaims{Issuer: "OpenCSG", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("key"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name, header                  string
		revoked, frozen, cacheFailure bool
		status                        int
	}{
		{name: "JWT resolves current name", header: "Bearer " + token, status: 204},
		{name: "blacklisted", header: "Bearer " + token, revoked: true, status: 401},
		{name: "frozen", header: "Bearer " + token, frozen: true, status: 401},
		{name: "cache failure", header: "Bearer " + token, cacheFailure: true, status: 503},
		{name: "invalid JWT", header: "Bearer bad.jwt.value", status: 401},
		{name: "basic Git token", header: "Basic " + base64.StdEncoding.EncodeToString([]byte("current-name:git-token")), status: 204},
		{name: "bearer Git token", header: "Bearer git-token", status: 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().CheckTokenIdentity(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			rc := cache.NewMockRedisClient(t)
			if strings.Contains(tc.header, ".") {
				var cacheErr error
				if tc.cacheFailure {
					cacheErr = errors.New("unavailable")
				}
				rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, strings.TrimPrefix(tc.header, "Bearer ")).Return(tc.revoked, cacheErr)
				rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
				if tc.header == "Bearer "+token && !tc.revoked && !tc.cacheFailure {
					var queryOpts []interface{}
					for _, opt := range gitJWTUserQueryOptions(true) {
						queryOpts = append(queryOpts, opt)
					}
					users.EXPECT().FindByUUID(mock.Anything, "uuid", queryOpts...).Return(&database.User{UUID: "uuid", Username: "current-name", LoginFrozen: tc.frozen}, nil)
				}
			} else {
				users.EXPECT().FindByGitAccessToken(mock.Anything, "git-token").Return(&database.User{UUID: "uuid", Username: "current-name"}, nil)
			}
			r := gin.New()
			r.Use(gitJWTAuthenticator(testGitJWTConfig("key"), users, rc), gitAccountAuthenticator(users))
			r.GET("/", func(c *gin.Context) { require.Equal(t, "current-name", httpbase.GetCurrentUser(c)); c.Status(204) })
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Authorization", tc.header)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
		})
	}
}

// TestGitReadJWTReadScope verifies scoped tokens cannot push, upload LFS, or cross repositories.
func TestGitReadJWTReadScope(t *testing.T) {
	token, _, err := signGitCredentialForTest("key", "uuid", "/models/ns/repo.git", time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, err = parseJWTToken("key", token)
	require.Error(t, err, "sync JWT must not be accepted as a login session")
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/models/ns/repo.git/info/refs?service=git-upload-pack", "", 204},
		{"POST", "/models/ns/repo.git/git-upload-pack", "", 204},
		{"GET", "/models/ns/repo.git/info/refs?service=git-receive-pack", "", 403},
		{"POST", "/models/ns/repo.git/git-receive-pack", "", 403},
		{"POST", "/models/ns/repo.git/info/lfs/objects/batch", `{"operation":"download"}`, 204},
		{"POST", "/models/ns/repo.git/info/lfs/objects/batch", `{"operation":"upload"}`, 403},
		{"GET", "/models/ns/other.git/info/refs?service=git-upload-pack", "", 403},
	} {
		t.Run(tc.method+tc.path+tc.body, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().CheckTokenIdentity(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			rc := cache.NewMockRedisClient(t)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil)
			rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
			if tc.status == 204 {
				users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(&database.User{UUID: "uuid", Username: "user"}, nil)
			}
			r := gin.New()
			r.Use(gitJWTAuthenticator(testGitJWTConfig("key"), users, rc))
			r.Any("/:repo_type/:namespace/:name/*rest", func(c *gin.Context) { c.Status(204) })
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
		})
	}
}

// TestGitJWTRejectsExpiredAndForeignTokens verifies JWTs cannot fall back to anonymous access.
func TestGitJWTRejectsExpiredAndForeignTokens(t *testing.T) {
	for _, key := range []string{"key", "foreign"} {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.JWTClaims{UUID: "user", RegisteredClaims: jwt.RegisteredClaims{Issuer: "OpenCSG", ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute))}}).SignedString([]byte(key))
		require.NoError(t, err)
		_, err = gitJWTIdentity("key", token)
		require.Error(t, err)
	}
}

// TestGitBasicJWTAndLegacyCredentials exercises Git and LFS with the unchanged mirror wire format.
func TestGitBasicJWTAndLegacyCredentials(t *testing.T) {
	token, _, err := signGitCredentialForTest("key", "uuid", "/models/ns/repo.git", time.Now().Add(time.Hour))
	require.NoError(t, err)
	for _, legacy := range []bool{false, true} {
		for _, route := range []struct {
			method, path, body string
			jwtStatus          int
		}{
			{"GET", "/models/ns/repo.git/info/refs?service=git-upload-pack", "", 204},
			{"POST", "/models/ns/repo.git/git-upload-pack", "", 204},
			{"POST", "/models/ns/repo.git/info/lfs/objects/batch", `{"operation":"download","objects":[]}`, 204},
			{"GET", "/models/ns/repo.git/info/lfs/" + strings.Repeat("a", 64), "", 204},
			{"POST", "/models/ns/repo.git/git-receive-pack", "", 403},
			{"POST", "/models/ns/repo.git/info/lfs/objects/batch", `{"operation":"upload"}`, 403},
			{"GET", "/models/ns/other.git/info/refs?service=git-upload-pack", "", 403},
		} {
			label := "JWT "
			if legacy {
				label = "Git token "
			}
			t.Run(label+route.method+route.path+route.body, func(t *testing.T) {
				users := mockdb.NewMockUserStore(t)
				users.EXPECT().CheckTokenIdentity(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
				rc := cache.NewMockRedisClient(t)
				password, status := token, route.jwtStatus
				user := &database.User{UUID: "uuid", Username: "remote-user"}
				if legacy {
					password, status = "git-token", 204
					users.EXPECT().FindByGitAccessToken(mock.Anything, password).Return(user, nil).Once()
				} else {
					rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
					rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
					if status == 204 {
						users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(user, nil).Once()
					}
				}
				router := gin.New()
				router.Use(gitJWTAuthenticator(testGitJWTConfig("key"), users, rc), gitAccountAuthenticator(users))
				router.Any("/:repo_type/:namespace/:name/*rest", func(c *gin.Context) {
					require.Equal(t, "remote-user", httpbase.GetCurrentUser(c))
					if strings.Contains(route.path, "/objects/batch") {
						body, err := io.ReadAll(c.Request.Body)
						require.NoError(t, err)
						require.Equal(t, route.body, string(body), "scope validation must preserve the LFS request")
					}
					c.Status(204)
				})
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				req.SetBasicAuth("remote-user", password)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, req)
				require.Equal(t, status, response.Code, response.Body.String())
			})
		}
	}
}

// TestGitBasicJWTRejectsInvalidCredentials verifies failures cannot fall back to legacy or anonymous auth.
func TestGitBasicJWTRejectsInvalidCredentials(t *testing.T) {
	valid, _, err := signGitCredentialForTest("key", "uuid", "/models/ns/repo.git", time.Now().Add(time.Hour))
	require.NoError(t, err)
	foreign, _, err := signGitCredentialForTest("foreign-key", "uuid", "/models/ns/repo.git", time.Now().Add(time.Hour))
	require.NoError(t, err)
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.GitReadJWTClaims{Repository: "/models/ns/repo.git", RegisteredClaims: jwt.RegisteredClaims{Subject: "uuid", Issuer: "OpenCSG", Audience: jwt.ClaimStrings{types.GitReadJWTAudience}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute))}}).SignedString([]byte("key"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name, token, username   string
		revoked, frozen, lookup bool
	}{
		{"expired", expired, "remote-user", false, false, false},
		{"foreign signature", foreign, "remote-user", false, false, false},
		{"malformed", "bad.jwt.value", "remote-user", false, false, false},
		{"revoked", valid, "remote-user", true, false, false},
		{"wrong username", valid, "another-user", false, false, true},
		{"empty username", valid, "", false, false, true},
		{"frozen account", valid, "remote-user", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().CheckTokenIdentity(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			rc := cache.NewMockRedisClient(t)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, tc.token).Return(tc.revoked, nil)
			rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
			if tc.lookup {
				users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(&database.User{UUID: "uuid", Username: "remote-user", LoginFrozen: tc.frozen}, nil)
			}
			router := gin.New()
			router.Use(gitJWTAuthenticator(testGitJWTConfig("key"), users, rc), gitAccountAuthenticator(users))
			router.GET("/:repo_type/:namespace/:name/info/refs", func(c *gin.Context) { t.Error("invalid JWT reached the Git handler") })
			req := httptest.NewRequest("GET", "/models/ns/repo.git/info/refs?service=git-upload-pack", nil)
			req.SetBasicAuth(tc.username, tc.token)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, 401, response.Code, response.Body.String())
		})
	}
}

// signGitCredentialForTest creates wire-format fixtures without importing user-service business logic.
func signGitCredentialForTest(key, subject, repository string, expires time.Time) (string, time.Time, error) {
	claims := types.GitReadJWTClaims{Repository: repository, RegisteredClaims: jwt.RegisteredClaims{
		Subject: subject, Issuer: "OpenCSG", Audience: jwt.ClaimStrings{types.GitReadJWTAudience},
		ExpiresAt: jwt.NewNumericDate(expires),
	}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(key))
	return token, expires, err
}

// TestParseGitReadJWT checks validation independently of the user-service signer.
func TestParseGitReadJWT(t *testing.T) {
	for _, tc := range []struct {
		name, subject, repository, audience, issuer, key string
		expiry                                           *jwt.NumericDate
		valid                                            bool
	}{
		{"valid", "user", "/datasets/org/repo.git", types.GitReadJWTAudience, "OpenCSG", "key", jwt.NewNumericDate(time.Now().Add(24 * time.Hour)), true},
		{"foreign key", "user", "/datasets/org/repo.git", types.GitReadJWTAudience, "OpenCSG", "other", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
		{"invalid repository", "user", "/models/../repo.git", types.GitReadJWTAudience, "OpenCSG", "key", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
		{"expired", "user", "/models/org/repo.git", types.GitReadJWTAudience, "OpenCSG", "key", jwt.NewNumericDate(time.Now().Add(-time.Hour)), false},
		{"missing expiry", "user", "/models/org/repo.git", types.GitReadJWTAudience, "OpenCSG", "key", nil, false},
		{"missing identity", "", "/models/org/repo.git", types.GitReadJWTAudience, "OpenCSG", "key", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
		{"wrong audience", "user", "/models/org/repo.git", "login", "OpenCSG", "key", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
		{"wrong issuer", "user", "/models/org/repo.git", types.GitReadJWTAudience, "other", "key", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.GitReadJWTClaims{Repository: tc.repository, RegisteredClaims: jwt.RegisteredClaims{
				Subject: tc.subject, Issuer: tc.issuer, Audience: jwt.ClaimStrings{tc.audience}, ExpiresAt: tc.expiry,
			}}).SignedString([]byte(tc.key))
			require.NoError(t, err)
			claims, err := parseGitReadJWT("key", token)
			if !tc.valid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.subject, claims.Subject)
			require.Equal(t, tc.repository, claims.Repository)
			require.Equal(t, tc.expiry.Unix(), claims.ExpiresAt.Unix())
		})
	}
}

// TestParseGitReadJWTRejectsOtherAlgorithms preserves the HS256-only credential boundary.
func TestParseGitReadJWTRejectsOtherAlgorithms(t *testing.T) {
	claims := types.GitReadJWTClaims{Repository: "/models/ns/repo.git", RegisteredClaims: jwt.RegisteredClaims{
		Subject: "user", Issuer: "OpenCSG", Audience: jwt.ClaimStrings{types.GitReadJWTAudience},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS384, claims).SignedString([]byte("key"))
	require.NoError(t, err)
	_, err = parseGitReadJWT("key", token)
	require.Error(t, err)
	_, err = parseGitReadJWT("key", "malformed.jwt.token")
	require.Error(t, err)
}

// TestOAuthExchangeDelegatedAuthentication bypasses generic exchange only for the exact handler-owned route.
func TestOAuthExchangeDelegatedAuthentication(t *testing.T) {
	for _, tc := range []struct {
		path      string
		delegated bool
	}{
		{"/api/v1/oauth/exchange", true},
		{"/api/v1/oauth/exchange/other", false},
		{"/api/v1/oauth/exchange-extra", false},
		{"/api/v1/oauth/exchange/", false},
		{"/api/v1/internal/oauth/exchange", false},
		{"/api/v1/federation-adapter/git-token", false},
		{"/api/v1/git/token", false},
		{"/api/v1/user/tokens/issue", false},
		{"/api/v1/federation-adapter/syncs", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			users := mock_rpc.NewMockUserSvcClient(t)
			store := mockdb.NewMockUserStore(t)
			router := gin.New()
			router.Use(newAuthenticator(&config.Config{}, authenticatorDependencies{users: users, userStore: store}))
			reached := false
			router.POST(tc.path, func(c *gin.Context) { reached = true; c.Status(http.StatusNoContent) })
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			req.Header.Set("Authorization", "Unsupported credential")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, tc.delegated, reached)
			if tc.delegated {
				require.Equal(t, http.StatusNoContent, response.Code)
			} else {
				require.Equal(t, http.StatusUnauthorized, response.Code)
			}
		})
	}
}

func TestGitalyCallbackAuthentication(t *testing.T) {
	cfg := &config.Config{}
	cfg.GitalyServer.JWTSecret = "callback-test-secret"
	cfg.JWT.SigningKey = "user-signing-key"
	sign := func(method jwt.SigningMethod, key, issuer string, expiry *jwt.NumericDate) string {
		t.Helper()
		token, err := jwt.NewWithClaims(method, jwt.RegisteredClaims{Issuer: issuer, ExpiresAt: expiry}).SignedString([]byte(key))
		require.NoError(t, err)
		return token
	}
	exp := jwt.NewNumericDate(time.Now().Add(time.Minute))
	token := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "gitlab-shell", exp)
	openCSG := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "OpenCSG", exp)
	user := sign(jwt.SigningMethodHS256, cfg.JWT.SigningKey, "OpenCSG", exp)
	wrongIssuer := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "opencsg", exp)
	noIssuer := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "", exp)
	wrongAlgorithm := sign(jwt.SigningMethodHS512, cfg.GitalyServer.JWTSecret, "gitlab-shell", exp)
	noExpiry := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "gitlab-shell", nil)
	expired := sign(jwt.SigningMethodHS256, cfg.GitalyServer.JWTSecret, "gitlab-shell", jwt.NewNumericDate(time.Now().Add(-time.Minute)))
	r := gin.New()
	r.Use(newAuthenticator(cfg, authenticatorDependencies{}))
	for _, route := range []struct{ method, path string }{
		{"POST", "/api/v1/internal/allowed"}, {"POST", "/api/v1/internal/pre_receive"},
		{"POST", "/api/v1/internal/post_receive"}, {"GET", "/api/v4/internal/authorized_keys"},
		{"POST", "/api/v4/internal/allowed"}, {"POST", "/api/v4/internal/pre_receive"},
		{"POST", "/api/v4/internal/post_receive"}, {"POST", "/api/v4/internal/lfs_authenticate"},
	} {
		r.Handle(route.method, route.path, CheckGitlabShellJWTToken(cfg), func(c *gin.Context) { c.Status(http.StatusNoContent) })
		for _, tc := range []struct {
			header, value string
			status        int
		}{
			{"Authorization", "Bearer " + token, 204}, {apiSecretHeaderName, token, 204},
			{"Authorization", "Bearer " + openCSG, 204}, {apiSecretHeaderName, openCSG, 204},
			{"Authorization", "Bearer invalid", 401}, {"Authorization", "", 401}, {"Authorization", "B", 401},
			{"Authorization", "Basic " + token, 401}, {"Authorization", token, 401}, {"Authorization", "Bearer " + user, 401},
			{apiSecretHeaderName, user, 401}, {apiSecretHeaderName, noIssuer, 401},
			{apiSecretHeaderName, wrongIssuer, 401}, {apiSecretHeaderName, wrongAlgorithm, 401},
			{apiSecretHeaderName, noExpiry, 401}, {apiSecretHeaderName, expired, 401},
		} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.Header.Set(tc.header, tc.value)
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code, "%s %s", route.path, tc.header)
		}
		require.False(t, usesDelegatedAuth("PUT", route.path))
		require.False(t, usesDelegatedAuth(route.method, route.path+"/other"))
	}
	require.False(t, usesDelegatedAuth("GET", "/api/v1/internal/allowed"))
	require.False(t, usesDelegatedAuth("GET", "/api/v4/internal/lfs_authenticate"))
	require.False(t, usesDelegatedAuth("POST", "/api/v4/internal/authorized_keys"))
	require.False(t, usesDelegatedAuth("POST", "/api/v4/internal/unknown"))
}

func TestNewAuthenticator_PreservesEndpointTopologyAndFailsClosedOnRedisInitErr(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("preserves Endpoint topology when SentinelMode is set and traces Redis when OTel is enabled", func(t *testing.T) {
		exporter := tracetest.NewInMemoryExporter()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
		oldProvider := otel.GetTracerProvider()
		otel.SetTracerProvider(provider)
		t.Cleanup(func() {
			otel.SetTracerProvider(oldProvider)
			_ = provider.Shutdown(context.Background())
		})

		mr := miniredis.RunT(t)
		cfg := &config.Config{}
		cfg.JWT.SigningKey = "test-signing-key"
		cfg.Redis.Endpoint = mr.Addr()
		cfg.Redis.SentinelMode = true
		cfg.Redis.SentinelMaster = "mymaster"
		cfg.Redis.SentinelEndpoint = "127.0.0.1:26379"
		cfg.Instrumentation.OTLPEndpoint = "http://127.0.0.1:4317"

		claims := &types.JWTClaims{
			UUID:        "test-user-uuid",
			CurrentUser: "testuser",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}
		signedJWT, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.JWT.SigningKey))
		require.NoError(t, err)
		_, err = mr.SAdd(jwtBlacklistKey, signedJWT)
		require.NoError(t, err)

		auth := NewAuthenticator(cfg)()
		exporter.Reset()

		parentCtx, parentSpan := otel.Tracer("test").Start(context.Background(), "auth.request")
		router := gin.New()
		router.Use(auth)
		handlerCalled := false
		router.GET("/protected", func(c *gin.Context) {
			handlerCalled = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/protected", nil).WithContext(parentCtx)
		req.Header.Set("Authorization", "Bearer "+signedJWT)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		parentSpan.End()

		require.False(t, handlerCalled, "revoked JWT on Redis.Endpoint must be rejected")
		require.Greater(t, mr.CommandCount(), 0, "authenticator must continue using Redis.Endpoint")

		var sawSIsMember bool
		for _, sp := range exporter.GetSpans() {
			if sp.Name == "sismember" && sp.SpanContext.TraceID() == parentSpan.SpanContext().TraceID() {
				sawSIsMember = true
			}
		}
		require.True(t, sawSIsMember, "expected Redis sismember OTel span attached to caller trace")
	})

	t.Run("fails closed on JWT auth when redisInitErr is set", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.JWT.SigningKey = "test-signing-key"
		claims := &types.JWTClaims{
			UUID:        "test-user-uuid",
			CurrentUser: "testuser",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}
		signedJWT, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.JWT.SigningKey))
		require.NoError(t, err)

		router := gin.New()
		router.Use(newAuthenticator(cfg, authenticatorDependencies{
			redis:        nil,
			redisInitErr: errors.New("invalid redis configuration"),
			userStore:    mockdb.NewMockUserStore(t),
		}))
		handlerCalled := false
		router.GET("/protected", func(c *gin.Context) {
			handlerCalled = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+signedJWT)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.False(t, handlerCalled, "JWT must be rejected when Redis revocation client failed to initialize")
	})
}

func TestBuildJWTSessionStripsQueryAndEnforcesBlacklist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signingKey := "signing-key"
	claims := &types.JWTClaims{
		UUID:        "user-uuid-1",
		CurrentUser: "alice",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(signingKey))
	require.NoError(t, err)

	t.Run("redirects browser GET to cleaned same-origin URL and authenticates follow-up request", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-1", mock.Anything).Return(nil).Once()
		users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-1", mock.Anything).Return(nil).Once()
		rc := cache.NewMockRedisClient(t)
		rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
		rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

		called := false
		var downstreamRawQuery, downstreamUser string
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
		router.Use(restoreSession(users, nil, sessionRedis(t)))
		router.GET("/app", func(c *gin.Context) {
			called = true
			downstreamRawQuery = c.Request.URL.RawQuery
			downstreamUser = httpbase.GetCurrentUser(c)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/app?jwt="+url.QueryEscape(token)+"&jwt_token=stale&keep=1", nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusFound, res.Code)
		require.Equal(t, "/app?keep=1", res.Header().Get("Location"))
		require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", res.Header().Get("Referrer-Policy"))
		require.False(t, called, "downstream handler must not serve page while browser URL still holds jwt")
		cookies := res.Result().Cookies()
		require.NotEmpty(t, cookies)

		// Follow-up request to cleaned URL carries session cookie without jwt query param.
		followReq := httptest.NewRequest(http.MethodGet, res.Header().Get("Location"), nil)
		for _, ck := range cookies {
			followReq.AddCookie(ck)
		}
		followRes := httptest.NewRecorder()
		router.ServeHTTP(followRes, followReq)
		require.Equal(t, http.StatusOK, followRes.Code)
		require.True(t, called)
		require.Equal(t, "keep=1", downstreamRawQuery)
		require.Equal(t, "alice", downstreamUser)
	})

	t.Run("strips jwt and jwt_token in-place on non-GET requests without redirecting", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-1", mock.Anything).Return(nil).Once()
		rc := cache.NewMockRedisClient(t)
		rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
		rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

		var downstreamRawQuery string
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
		router.POST("/app", func(c *gin.Context) {
			downstreamRawQuery = c.Request.URL.RawQuery
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/app?jwt="+url.QueryEscape(token)+"&jwt_token=stale&keep=1", nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusOK, res.Code)
		require.Equal(t, "keep=1", downstreamRawQuery)
	})

	t.Run("rejects blacklisted query jwt", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		rc := cache.NewMockRedisClient(t)
		rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(true, nil).Once()

		called := false
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
		router.GET("/app", func(c *gin.Context) {
			called = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/app?jwt="+url.QueryEscape(token), nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusUnauthorized, res.Code)
		require.False(t, called)
	})

	t.Run("fails closed when redis blacklist check errors", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		rc := cache.NewMockRedisClient(t)
		rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, errors.New("redis down")).Once()

		called := false
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
		router.GET("/app", func(c *gin.Context) {
			called = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/app?jwt="+url.QueryEscape(token), nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusServiceUnavailable, res.Code)
		require.False(t, called)
	})

	t.Run("fails closed when config is nil or signing key is blank", func(t *testing.T) {
		emptySignedToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(""))
		require.NoError(t, err)
		whitespaceSignedToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("   "))
		require.NoError(t, err)

		cases := []struct {
			name string
			mw   gin.HandlerFunc
			tok  string
		}{
			{name: "BuildJwtSessionWithConfig(nil)", mw: BuildJwtSessionWithConfig(nil), tok: emptySignedToken},
			{name: "BuildJwtSessionWithConfig(empty)", mw: BuildJwtSessionWithConfig(&config.Config{}), tok: emptySignedToken},
			{name: "BuildJwtSession(whitespace)", mw: BuildJwtSession("   "), tok: whitespaceSignedToken},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				called := false
				router := gin.New()
				router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
				router.Use(tc.mw)
				router.GET("/app", func(c *gin.Context) {
					called = true
					c.Status(http.StatusOK)
				})

				res := httptest.NewRecorder()
				router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/app?jwt="+url.QueryEscape(tc.tok), nil))
				require.Equal(t, http.StatusUnauthorized, res.Code)
				require.Empty(t, res.Result().Cookies())
				require.False(t, called)
			})
		}

		// Requests without ?jwt= still pass through BuildJwtSessionWithConfig(nil).
		called := false
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(BuildJwtSessionWithConfig(nil))
		router.GET("/app", func(c *gin.Context) {
			called = true
			c.Status(http.StatusOK)
		})
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/app?keep=1", nil))
		require.Equal(t, http.StatusOK, res.Code)
		require.True(t, called)
	})

	t.Run("handles case-insensitive, semicolon, malformed sibling, and duplicate query JWT variants", func(t *testing.T) {
		redirectCases := []struct {
			name         string
			method       string
			target       string
			wantLocation string
		}{
			{
				name:         "uppercase JWT",
				method:       http.MethodGet,
				target:       "/app?JWT=" + url.QueryEscape(token) + "&keep=1",
				wantLocation: "/app?keep=1",
			},
			{
				name:         "mixed-case Jwt with stale jwt_token",
				method:       http.MethodGet,
				target:       "/app?Jwt=" + url.QueryEscape(token) + "&jwt_token=stale&keep=1",
				wantLocation: "/app?keep=1",
			},
			{
				name:         "semicolon separator",
				method:       http.MethodGet,
				target:       "/app?keep=1;JWT=" + url.QueryEscape(token),
				wantLocation: "/app?keep=1",
			},
			{
				name:         "malformed sibling query parameter",
				method:       http.MethodGet,
				target:       "/app?bad=%ZZ&JWT=" + url.QueryEscape(token) + "&keep=1",
				wantLocation: "/app?keep=1",
			},
			{
				name:         "duplicate empty then valid JWT",
				method:       http.MethodGet,
				target:       "/app?jwt=&JWT=" + url.QueryEscape(token) + "&keep=1",
				wantLocation: "/app?keep=1",
			},
			{
				name:         "HEAD redirect",
				method:       http.MethodHead,
				target:       "/app?JWT=" + url.QueryEscape(token) + "&keep=1",
				wantLocation: "/app?keep=1",
			},
			{
				name:         "open-redirect double slash normalization",
				method:       http.MethodGet,
				target:       "http://example.com//evil.example/app?JWT=" + url.QueryEscape(token),
				wantLocation: "/evil.example/app",
			},
		}

		for _, tc := range redirectCases {
			t.Run(tc.name, func(t *testing.T) {
				users := mockdb.NewMockUserStore(t)
				users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-1", mock.Anything).Return(nil).Once()
				rc := cache.NewMockRedisClient(t)
				rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
				rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

				called := false
				router := gin.New()
				router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
				router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
				router.Any("/*path", func(c *gin.Context) {
					called = true
					c.Status(http.StatusOK)
				})

				res := httptest.NewRecorder()
				router.ServeHTTP(res, httptest.NewRequest(tc.method, tc.target, nil))
				require.Equal(t, http.StatusFound, res.Code)
				require.Equal(t, tc.wantLocation, res.Header().Get("Location"))
				require.False(t, strings.HasPrefix(res.Header().Get("Location"), "//"))
				require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
				require.Equal(t, "no-referrer", res.Header().Get("Referrer-Policy"))
				require.NotEmpty(t, res.Result().Cookies())
				require.False(t, called)
			})
		}
	})

	t.Run("rejects malformed jwt query value fail-closed", func(t *testing.T) {
		for _, target := range []string{
			"/app?jwt=%ZZ&keep=1",
			"/app?jwt=" + url.QueryEscape(token) + "&JWT=%ZZ",
		} {
			users := mockdb.NewMockUserStore(t)
			called := false
			router := gin.New()
			router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
			router.Use(buildJwtSessionWithDeps(signingKey, users, nil, nil))
			router.GET("/app", func(c *gin.Context) {
				called = true
				c.Status(http.StatusOK)
			})

			res := httptest.NewRecorder()
			router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, target, nil))
			require.Equal(t, http.StatusUnauthorized, res.Code)
			require.Empty(t, res.Result().Cookies())
			require.False(t, called)
		}
	})

	t.Run("strips explicit empty jwt query parameter cleanly without intercepting jwt_token", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		called := false
		var downstreamRawQuery string
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, nil, nil))
		router.Any("/app", func(c *gin.Context) {
			called = true
			downstreamRawQuery = c.Request.URL.RawQuery
			c.Status(http.StatusOK)
		})

		// Browser GET with empty ?JWT= (and no jwt_token credential) redirects to cleaned URL.
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/app?JWT=&keep=1", nil))
		require.Equal(t, http.StatusFound, res.Code)
		require.Equal(t, "/app?keep=1", res.Header().Get("Location"))
		require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", res.Header().Get("Referrer-Policy"))
		require.Empty(t, res.Result().Cookies())
		require.False(t, called)

		// Browser GET with both empty ?JWT= and empty ?jwt_token= strips both and redirects cleanly.
		bothEmptyRes := httptest.NewRecorder()
		router.ServeHTTP(bothEmptyRes, httptest.NewRequest(http.MethodGet, "/app?JWT=&jwt_token=&keep=1", nil))
		require.Equal(t, http.StatusFound, bothEmptyRes.Code)
		require.Equal(t, "/app?keep=1", bothEmptyRes.Header().Get("Location"))
		require.False(t, called)

		// Malformed ?jwt_token= alongside empty ?JWT= fails closed with 401.
		malformedCBRes := httptest.NewRecorder()
		router.ServeHTTP(malformedCBRes, httptest.NewRequest(http.MethodGet, "/app?JWT=&jwt_token=%ZZ&keep=1", nil))
		require.Equal(t, http.StatusUnauthorized, malformedCBRes.Code)
		require.False(t, called)

		// Mixed empty ?JWT= with non-empty ?jwt_token= strips JWT in-place and hands off
		// to downstream Custom UI callback without ever putting jwt_token in a 302 Location.
		mixedRes := httptest.NewRecorder()
		router.ServeHTTP(mixedRes, httptest.NewRequest(http.MethodGet, "/app?JWT=&jwt_token=cb&keep=1", nil))
		require.Equal(t, http.StatusOK, mixedRes.Code)
		require.Empty(t, mixedRes.Header().Get("Location"))
		require.True(t, called)
		require.Equal(t, "jwt_token=cb&keep=1", downstreamRawQuery)

		// Non-GET with empty ?jwt= strips in-place and continues.
		called = false
		downstreamRawQuery = ""
		postRes := httptest.NewRecorder()
		router.ServeHTTP(postRes, httptest.NewRequest(http.MethodPost, "/app?jwt=&keep=1", nil))
		require.Equal(t, http.StatusOK, postRes.Code)
		require.True(t, called)
		require.Equal(t, "keep=1", downstreamRawQuery)

		// Request carrying only ?jwt_token= is not intercepted by BuildJwtSession.
		called = false
		downstreamRawQuery = ""
		cbRes := httptest.NewRecorder()
		router.ServeHTTP(cbRes, httptest.NewRequest(http.MethodGet, "/app?jwt_token=custom-ui-callback&keep=1", nil))
		require.Equal(t, http.StatusOK, cbRes.Code)
		require.True(t, called)
		require.Equal(t, "jwt_token=custom-ui-callback&keep=1", downstreamRawQuery)
	})

	t.Run("strips query JWT in-place on WebSocket upgrade without redirecting", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-1", mock.Anything).Return(nil).Once()
		rc := cache.NewMockRedisClient(t)
		rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
		rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

		called := false
		var downstreamRawQuery string
		router := gin.New()
		router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		router.Use(buildJwtSessionWithDeps(signingKey, users, rc, nil))
		router.GET("/ws", func(c *gin.Context) {
			called = true
			downstreamRawQuery = c.Request.URL.RawQuery
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ws?JWT="+url.QueryEscape(token)+"&jwt_token=stale&keep=1", nil)
		req.Header.Set("Upgrade", "websocket")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusOK, res.Code)
		require.True(t, called)
		require.Equal(t, "keep=1", downstreamRawQuery)
		require.NotEmpty(t, res.Result().Cookies())
	})
}

func TestJWTRevocationStoreSharedPolicyAndLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("blank redis endpoint opens no connection and blocks JWTs", func(t *testing.T) {
		store := NewJWTRevocationStore(&config.Config{})
		require.Nil(t, store.RedisClient())
		require.NoError(t, store.InitErr())
		require.Error(t, store.Check(context.Background(), "any-token"))
		require.NoError(t, store.Close())
	})

	t.Run("shared initErr fails closed consistently across BuildJwtSession and Authenticator", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.JWT.SigningKey = "shared-signing-key"
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &types.JWTClaims{
			UUID:        "user-uuid-1",
			CurrentUser: "alice",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}).SignedString([]byte(cfg.JWT.SigningKey))
		require.NoError(t, err)

		sharedStore := NewJWTRevocationStoreWithClient(nil, errors.New("redis startup failure"))

		r := gin.New()
		r.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
		r.Use(BuildJwtSessionWithRevocationStore(cfg.JWT.SigningKey, sharedStore))
		r.Use(NewAuthenticatorWithRevocationStore(cfg, 0, sharedStore)())
		reached := false
		r.GET("/protected", func(c *gin.Context) {
			reached = true
			c.Status(http.StatusOK)
		})

		queryRes := httptest.NewRecorder()
		r.ServeHTTP(queryRes, httptest.NewRequest(http.MethodGet, "/protected?jwt="+url.QueryEscape(token), nil))
		require.Equal(t, http.StatusServiceUnavailable, queryRes.Code)
		require.False(t, reached)

		bearerReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
		bearerReq.Header.Set("Authorization", "Bearer "+token)
		bearerRes := httptest.NewRecorder()
		r.ServeHTTP(bearerRes, bearerReq)
		require.Equal(t, http.StatusServiceUnavailable, bearerRes.Code)
		require.False(t, reached)
	})

	t.Run("single client shared across BuildJwtSession and Authenticator closes cleanly", func(t *testing.T) {
		mr := miniredis.RunT(t)
		cfg := &config.Config{}
		cfg.JWT.SigningKey = "shared-signing-key"
		cfg.Redis.Endpoint = mr.Addr()

		sharedStore := NewJWTRevocationStore(cfg)
		initialCommands := mr.CommandCount()
		require.Equal(t, 1, mr.TotalConnectionCount())

		_ = BuildJwtSessionWithRevocationStore(cfg.JWT.SigningKey, sharedStore)
		_ = NewAuthenticatorWithRevocationStore(cfg, 0, sharedStore)()
		require.Equal(t, initialCommands, mr.CommandCount())
		require.Equal(t, 1, mr.TotalConnectionCount())

		require.NoError(t, sharedStore.Close())
		require.Error(t, sharedStore.Check(context.Background(), "token"))
	})
}

func TestAuthenticator_OAuthAccessJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	cfg.Redis.Endpoint = mr.Addr()

	store := NewJWTRevocationStore(cfg)
	t.Cleanup(func() { _ = store.Close() })
	rc := store.RedisClient()

	accessKey, err := types.DeriveOAuthSubkey(cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoAccessJWT, nil)
	require.NoError(t, err)
	flowKey, err := types.DeriveOAuthSubkey(cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoFlowToken, nil)
	require.NoError(t, err)

	now := time.Now().UTC()
	authTime := now.Add(-10 * time.Minute).Unix()
	signAccess := func(jti, sid string) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, types.OAuthAccessJWTClaims{
			SessionID: sid,
			ClientID:  "csghub-opencode",
			Username:  "alice",
			Scope:     "*",
			AuthTime:  authTime,
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    cfg.EffectiveOAuthIssuer(),
				Subject:   "user-uuid-oauth",
				Audience:  jwt.ClaimStrings{types.OAuthAccessJWTAudience},
				ID:        jti,
				IssuedAt:  jwt.NewNumericDate(now),
				ExpiresAt: jwt.NewNumericDate(now.Add(30 * time.Minute)),
			},
		})
		tok.Header["typ"] = types.OAuthAccessJWTTyp
		signed, sErr := tok.SignedString(accessKey)
		require.NoError(t, sErr)
		return signed
	}

	// Verify exact delegated OAuth public paths do NOT accidentally include authorize/context or decision.
	require.True(t, usesDelegatedAuth(http.MethodGet, "/api/v1/oauth/metadata"))
	require.True(t, usesDelegatedAuth(http.MethodGet, "/api/v1/oauth/authorize"))
	require.True(t, usesDelegatedAuth(http.MethodPost, "/api/v1/oauth/token"))
	require.True(t, usesDelegatedAuth(http.MethodPost, "/api/v1/oauth/revoke"))
	require.False(t, usesDelegatedAuth(http.MethodGet, "/api/v1/oauth/authorize/context"))
	require.False(t, usesDelegatedAuth(http.MethodPost, "/api/v1/oauth/authorize/decision"))

	t.Run("accepts valid OAuthAccessJWT via RPC backfill on cache miss and anchors auth_time", func(t *testing.T) {
		sqlDB, dbMock, sErr := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, sErr)
		db := bun.NewDB(sqlDB, pgdialect.New())
		prevDB := database.GetDB()
		database.SetDB(&database.DB{BunDB: db, Operator: database.Operator{Core: db}})
		t.Cleanup(func() {
			database.SetDB(prevDB)
			_ = db.Close()
		})
		dbMock.ExpectQuery(`SELECT "user"."username", EXISTS (SELECT 1 FROM user_roles AS ur JOIN roles AS ar ON ar.role_code = ur.role_code WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE) AS is_admin, EXISTS (SELECT 1 FROM user_roles AS ur JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE AND arp.permission_code = '*') AS is_super_admin FROM "users" AS "user" WHERE (uuid = 'user-uuid-oauth' AND NOT login_frozen) AND "user"."deleted_at" IS NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"username", "is_admin", "is_super_admin"}).AddRow("alice_renamed", true, true))

		users := mockdb.NewMockUserStore(t)
		users.EXPECT().CheckTokenIdentity(mock.Anything, "user-uuid-oauth", authTime).Return(nil).Once()
		rpcClient := mock_rpc.NewMockUserSvcClient(t)
		rpcClient.EXPECT().VerifyOAuthSession(mock.Anything, "sid-1").Return(&types.OAuthSessionVerifyResp{Active: true, SessionID: "sid-1"}, nil).Once()
		rpcClient.EXPECT().GetUserByUUID(mock.Anything, "user-uuid-oauth").Return(&types.User{UUID: "user-uuid-oauth", Username: "alice_renamed"}, nil).Maybe()

		r := gin.New()
		r.Use(newAuthenticator(cfg, authenticatorDependencies{redis: rc, users: rpcClient, userStore: users}))
		r.GET("/protected", func(c *gin.Context) {
			require.Equal(t, httpbase.AuthTypeOAuthAccessToken, httpbase.GetAuthType(c))
			require.Equal(t, "alice_renamed", httpbase.GetCurrentUser(c))
			require.Equal(t, "csghub-opencode", httpbase.GetCurrentOAuthClientID(c))
			require.Equal(t, "*", httpbase.GetCurrentOAuthScope(c))
			require.Equal(t, "sid-1", httpbase.GetCurrentOAuthSessionID(c))
			c.Status(http.StatusNoContent)
		})

		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+signAccess("jti-1", "sid-1"))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	})

	t.Run("rejects revoked jti with WWW-Authenticate Bearer header", func(t *testing.T) {
		require.NoError(t, mr.Set(types.OAuthATRevokedKeyPrefix+"jti-revoked", "1"))
		r := gin.New()
		r.Use(newAuthenticator(cfg, authenticatorDependencies{redis: rc, users: mock_rpc.NewMockUserSvcClient(t), userStore: mockdb.NewMockUserStore(t)}))
		r.GET("/protected", func(c *gin.Context) { t.Error("revoked token reached handler") })

		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+signAccess("jti-revoked", "sid-1"))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, `Bearer error="invalid_token"`, w.Header().Get("WWW-Authenticate"))
	})

	t.Run("rejects flow_token presented as Bearer credential", func(t *testing.T) {
		flow := jwt.NewWithClaims(jwt.SigningMethodHS256, types.OAuthFlowJWTClaims{
			ClientID: "csghub-opencode", RedirectURI: "http://127.0.0.1:9999/cb",
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer: cfg.EffectiveOAuthIssuer(), Audience: jwt.ClaimStrings{types.OAuthFlowJWTAudience},
				ID: "flow-jti", ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute)),
			},
		})
		flow.Header["typ"] = types.OAuthFlowJWTTyp
		signedFlow, fErr := flow.SignedString(flowKey)
		require.NoError(t, fErr)

		r := gin.New()
		r.Use(newAuthenticator(cfg, authenticatorDependencies{redis: rc, users: mock_rpc.NewMockUserSvcClient(t), userStore: mockdb.NewMockUserStore(t)}))
		r.GET("/protected", func(c *gin.Context) { t.Error("flow_token reached handler") })

		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+signedFlow)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("does not overwrite concurrent revoked tombstone during active cache backfill", func(t *testing.T) {
		userSvc := mock_rpc.NewMockUserSvcClient(t)
		userSvc.EXPECT().VerifyOAuthSession(mock.Anything, "sid-race").RunAndReturn(func(_ context.Context, _ string) (*types.OAuthSessionVerifyResp, error) {
			// Simulate concurrent revocation writing the tombstone while the RPC is in flight.
			require.NoError(t, mr.Set(types.OAuthSessionActiveKeyPrefix+"sid-race", types.OAuthSessionStatusRevoked))
			return &types.OAuthSessionVerifyResp{Active: true, SessionID: "sid-race", UserUUID: "user-uuid-oauth"}, nil
		}).Once()

		err := verifyOAuthTokenRevocationAndSession(
			context.Background(),
			cfg,
			authenticatorDependencies{redis: rc, users: userSvc},
			&types.OAuthAccessJWTClaims{
				SessionID:        "sid-race",
				RegisteredClaims: jwt.RegisteredClaims{ID: "jti-race"},
			},
		)
		require.NoError(t, err)
		val, getErr := mr.Get(types.OAuthSessionActiveKeyPrefix + "sid-race")
		require.NoError(t, getErr)
		require.Equal(t, types.OAuthSessionStatusRevoked, val)
	})

	t.Run("SensitiveOAuthNoStoreNoReferrer sets headers before auth 401", func(t *testing.T) {
		r := gin.New()
		r.Use(SensitiveOAuthNoStoreNoReferrer())
		r.Use(newAuthenticator(cfg, authenticatorDependencies{redis: rc, users: mock_rpc.NewMockUserSvcClient(t), userStore: mockdb.NewMockUserStore(t)}))
		r.GET("/api/v1/oauth/authorize/context", MustLogin(), func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize/context?flow_token=secret-token", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	})

	t.Run("NeedAccessToken accepts AuthTypeOAuthAccessToken and rejects AuthTypeJwt", func(t *testing.T) {
		for _, tc := range []struct {
			authType   httpbase.AuthType
			wantStatus int
		}{
			{authType: httpbase.AuthTypeOAuthAccessToken, wantStatus: http.StatusNoContent},
			{authType: httpbase.AuthTypeJwt, wantStatus: http.StatusUnauthorized},
		} {
			r := gin.New()
			r.Use(func(c *gin.Context) {
				httpbase.SetAuthType(c, tc.authType)
				c.Next()
			})
			r.GET("/mcp-gate", NeedAccessToken(), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "/mcp-gate", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.wantStatus, w.Code)
		}
	})
}
