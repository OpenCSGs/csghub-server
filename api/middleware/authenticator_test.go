package middleware

import (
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

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("GET", "/test", nil)

				result, err := isValidJWTToken(c, cfg, tokenStr, mockRedis)
				require.NoError(t, err)

				if tt.expectedStatus == http.StatusOK {
					assert.True(t, result)
				} else {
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
				require.True(t, isValidBrowserSession(c))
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
			rows := sqlmock.NewRows([]string{"username"})
			if !tc.deleted {
				rows.AddRow("APPLE_abcd")
			}
			dbMock.ExpectQuery(`SELECT "user"."username" FROM "users" AS "user" WHERE (uuid = 'source-uuid' AND NOT login_frozen) AND "user"."deleted_at" IS NULL`).WillReturnRows(rows)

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
			expectAccountIdentityCheck(users, "source-uuid")
			client := rpc.NewUserSvcHttpClient(server.URL, rpc.AuthWithApiKey(cfg.APIToken))
			router.Use(buildJwtSession(cfg.JWT.SigningKey, users), newAuthenticator(cfg, authenticatorDependencies{
				users: client, userStore: users,
			}), authSession(users))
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
		{"outage", "ERR Redis unavailable", http.StatusInternalServerError},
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
		{name: "cache failure", header: "Bearer " + token, cacheFailure: true, status: 500},
		{name: "invalid JWT", header: "Bearer bad.jwt.value", status: 401},
		{name: "basic Git token", header: "Basic " + base64.StdEncoding.EncodeToString([]byte("current-name:git-token")), status: 204},
		{name: "bearer Git token", header: "Bearer git-token", status: 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users := mockdb.NewMockUserStore(t)
			rc := cache.NewMockRedisClient(t)
			if strings.Contains(tc.header, ".") {
				var cacheErr error
				if tc.cacheFailure {
					cacheErr = errors.New("unavailable")
				}
				rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, strings.TrimPrefix(tc.header, "Bearer ")).Return(tc.revoked, cacheErr)
				if tc.header == "Bearer "+token && !tc.revoked && !tc.cacheFailure {
					users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(&database.User{UUID: "uuid", Username: "current-name", LoginFrozen: tc.frozen}, nil)
				}
			} else {
				users.EXPECT().FindByGitAccessToken(mock.Anything, "git-token").Return(&database.User{UUID: "uuid", Username: "current-name"}, nil)
			}
			r := gin.New()
			r.Use(gitJWTAuthenticator("key", users, rc), gitAccountAuthenticator(users))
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
			rc := cache.NewMockRedisClient(t)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil)
			if tc.status == 204 {
				users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(&database.User{UUID: "uuid", Username: "user"}, nil)
			}
			r := gin.New()
			r.Use(gitJWTAuthenticator("key", users, rc))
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
		_, _, err = gitJWTIdentity("key", token)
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
				rc := cache.NewMockRedisClient(t)
				password, status := token, route.jwtStatus
				user := &database.User{UUID: "uuid", Username: "remote-user"}
				if legacy {
					password, status = "git-token", 204
					users.EXPECT().FindByGitAccessToken(mock.Anything, password).Return(user, nil).Once()
				} else {
					rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
					if status == 204 {
						users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(user, nil).Once()
					}
				}
				router := gin.New()
				router.Use(gitJWTAuthenticator("key", users, rc), gitAccountAuthenticator(users))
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
			rc := cache.NewMockRedisClient(t)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, tc.token).Return(tc.revoked, nil)
			if tc.lookup {
				users.EXPECT().FindByUUID(mock.Anything, "uuid").Return(&database.User{UUID: "uuid", Username: "remote-user", LoginFrozen: tc.frozen}, nil)
			}
			router := gin.New()
			router.Use(gitJWTAuthenticator("key", users, rc), gitAccountAuthenticator(users))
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
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{Issuer: "OpenCSG", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))}).SignedString([]byte(cfg.GitalyServer.JWTSecret))
	require.NoError(t, err)
	r := gin.New()
	r.Use(newAuthenticator(cfg, authenticatorDependencies{}))
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	for _, path := range []string{"/api/v1/internal/allowed", "/api/v1/internal/pre_receive", "/api/v1/internal/post_receive"} {
		r.POST(path, CheckGitlabShellJWTToken(cfg), ok)
		for _, tc := range []struct {
			header, value string
			status        int
		}{
			{"Authorization", "Bearer " + token, 204}, {apiSecretHeaderName, token, 204},
			{"Authorization", "Bearer invalid", 401}, {"Authorization", "", 401}, {"Authorization", "B", 401}, {"Authorization", "Basic " + token, 401},
		} {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set(tc.header, tc.value)
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code, "%s %s", path, tc.header)
		}
	}
	require.False(t, usesDelegatedAuth(http.MethodGet, "/api/v1/internal/allowed"))
	require.False(t, usesDelegatedAuth(http.MethodPost, "/api/v1/internal/allowed/other"))
}
