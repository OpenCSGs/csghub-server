package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/accounting"
	"opencsg.com/csghub-server/builder/instrumentation"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const systemTestKey = "private-test-platform-credential"

func systemTestGates(t *testing.T, mode string, users database.UserStore) []gin.HandlerFunc {
	t.Helper()
	cfg := &config.Config{APIToken: systemTestKey}
	auth := newAuthenticator(cfg, authenticatorDependencies{userStore: users, users: mockrpc.NewMockUserSvcClient(t)})
	key := needAPIKey(cfg, users)
	switch mode {
	case "authenticator":
		return []gin.HandlerFunc{auth}
	case "key":
		return []gin.HandlerFunc{key}
	case "stacked":
		return []gin.HandlerFunc{auth, key}
	case "reverse":
		return []gin.HandlerFunc{key, auth}
	default:
		t.Fatal("unknown gate")
		return nil
	}
}

func systemTestRequest(path string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "[::ffff:192.0.2.4]:1234"
	req.Header.Set("Authorization", "Bearer "+systemTestKey)
	return req
}

func assertSystemOperator(t *testing.T, c *gin.Context, name, uuid string) {
	t.Helper()
	assert.Equal(t, httpbase.AuthTypeSystemApiKey, httpbase.GetAuthType(c))
	assert.Equal(t, name, httpbase.GetCurrentUser(c))
	assert.Equal(t, uuid, httpbase.GetCurrentUserUUID(c))
	ctx := c.Request.Context()
	assert.Equal(t, name, httpbase.GetCurrentUserFromContext(ctx))
	assert.Equal(t, uuid, ctx.Value(httpbase.CurrentUserUUIDCtxVar))
	assert.Equal(t, string(httpbase.AuthTypeSystemApiKey), ctx.Value(httpbase.AuthTypeCtxVar))
	assert.Empty(t, c.Query(httpbase.CurrentUserQueryVar))
	assert.Empty(t, c.Query(httpbase.CurrentUserUUIDQueryVar))
	assert.NotContains(t, c.Request.RequestURI, "current_user")
}

func TestSystemIdentityPublicBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{APIToken: systemTestKey}
	r := gin.New()
	SetInfraMiddleware(r, cfg, instrumentation.Server)
	// Routes registered before Authenticator (including forwarded requests)
	// must receive a sanitized query even if no credential is supplied.
	r.GET("/proxy", func(c *gin.Context) {
		require.Equal(t, []string{"a&b", "2"}, c.QueryArray("page"))
		require.Equal(t, "page=a%26b&page=2", c.Request.URL.RawQuery)
		require.Equal(t, "/proxy?page=a%26b&page=2", c.Request.RequestURI)
		c.Status(http.StatusNoContent)
	})
	r.GET("/untouched", func(c *gin.Context) {
		require.Equal(t, "/untouched?z=a%20b&a=%ZZ", c.Request.RequestURI)
		require.Equal(t, "z=a%20b&a=%ZZ", c.Request.URL.RawQuery)
		c.Status(http.StatusNoContent)
	})
	r.Use(systemTestGates(t, "stacked", mockdb.NewMockUserStore(t))...)
	r.GET("/admin", newPlatformAdmin(mockdb.NewMockAdminRoleStore(t))(types.AdminPermissionAll),
		func(*gin.Context) { t.Fatal("platform query must not grant administrator access") })
	for _, target := range []string{
		"current_user=admin", "current_user_uuid=subject", "%63urrent_user=admin&CURRENT_USER_UUID=subject",
		"current_user=one&current_user=two", "current_user=%ZZ", "current_user=foo;current_user_uuid=bar",
	} {
		query := "?page=a%26b&" + target + "&page=2"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/proxy"+query, nil))
		require.Equal(t, http.StatusNoContent, w.Code)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, systemTestRequest("/admin"+query))
		require.Equal(t, http.StatusForbidden, w.Code)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/untouched?z=a%20b&a=%ZZ", nil))
	require.Equal(t, http.StatusNoContent, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, systemTestRequest("/admin"))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestSystemIdentityGates(t *testing.T) {
	for _, mode := range []string{"authenticator", "key", "stacked", "reverse"} {
		t.Run(mode, func(t *testing.T) {
			for _, query := range []string{"", "current_user=", "current_user=alice", "current_user_uuid=uid", "current_user=alice&current_user_uuid=uid"} {
				t.Run(query, func(t *testing.T) {
					logs := captureDefaultLogs(t)
					users := mockdb.NewMockUserStore(t)
					var user database.User
					r := gin.New()
					if strings.Contains(query, "alice") || strings.Contains(query, "uid") {
						r.Use(SystemIdentityBoundary(&config.Config{APIToken: systemTestKey}))
						user = database.User{Username: "alice", UUID: "uid"}
						if strings.Contains(query, "uid") {
							users.EXPECT().FindByUUID(mock.Anything, "uid").Return(&user, nil).Once()
						} else {
							users.EXPECT().FindByUsername(mock.Anything, "alice").Return(user, nil).Once()
						}
					}
					r.Use(systemTestGates(t, mode, users)...)
					r.GET("/resource/:id", func(c *gin.Context) {
						assertSystemOperator(t, c, user.Username, user.UUID)
						require.Equal(t, "owner", c.Query("user_uuid"))
						c.Status(http.StatusNoContent)
					})
					w := httptest.NewRecorder()
					r.ServeHTTP(w, systemTestRequest("/resource/private-path?user_uuid=owner&"+query))
					require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
					entry := logs.String()
					require.Equal(t, 1, strings.Count(entry, "system API identity"))
					require.Contains(t, entry, "peer_ip=192.0.2.4")
					require.Contains(t, entry, "method=GET")
					require.Contains(t, entry, "route=/resource/:id")
					require.NotContains(t, entry, "private-path")
					require.NotContains(t, entry, systemTestKey)
					if user.Username == "" {
						require.Contains(t, entry, "result=service")
					} else {
						require.Contains(t, entry, "result=delegated")
						require.Contains(t, entry, "current_user=alice")
						require.Contains(t, entry, "current_user_uuid=uid")
					}
				})
			}
		})
	}
}

func TestSystemIdentityUntrustedTarget(t *testing.T) {
	for _, mode := range []string{"authenticator", "key", "stacked", "reverse"} {
		t.Run(mode, func(t *testing.T) {
			for _, tc := range []struct {
				name, peer, header, query string
				public                    bool
			}{
				{name: "no opt in", public: true},
				{name: "invalid peer", peer: "unknown"},
				{name: "spoofed proxy", peer: "203.0.113.2:456", header: "X-Forwarded-For"},
				{name: "proxy", header: "X-Forwarded-For"},
				{name: "forwarded", header: "Forwarded"},
				{name: "real ip", header: "X-Real-IP"},
				{name: "repeated", query: "&current_user=alice"},
				{name: "ambiguous", query: "&CURRENT_USER=alice"},
				{name: "invalid encoding", query: "&current_user_uuid=%ZZ"},
				{name: "invalid UTF-8", query: "&current_user_uuid=%ff"},
				{name: "control byte", query: "&current_user_uuid=a%00b"},
				{name: "whitespace", query: "&current_user_uuid=+uid"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					logs := captureDefaultLogs(t)
					r := gin.New()
					if !tc.public {
						r.Use(SystemIdentityBoundary(&config.Config{APIToken: systemTestKey}))
					}
					r.Use(systemTestGates(t, mode, mockdb.NewMockUserStore(t))...)
					r.GET("/account", func(*gin.Context) { t.Fatal("untrusted identity reached handler") })
					req := systemTestRequest("/account?current_user=private-target" + tc.query)
					if tc.peer != "" {
						req.RemoteAddr = tc.peer
					}
					if tc.header != "" {
						req.Header.Set(tc.header, "192.0.2.4")
					}
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Equal(t, 1, strings.Count(logs.String(), "system API identity"))
					require.Contains(t, logs.String(), "result=denied")
					require.Regexp(t, "target_fingerprint=[a-f0-9]{32}", logs.String())
					require.NotContains(t, logs.String()+w.Body.String(), "private-target")
					require.NotContains(t, logs.String()+w.Body.String(), systemTestKey)
					if tc.name == "spoofed proxy" {
						require.Contains(t, logs.String(), "peer_ip=203.0.113.2")
					}
				})
			}
		})
	}
}

func TestSystemIdentityAccountChecks(t *testing.T) {
	for _, tc := range []struct {
		name string
		user *database.User
		err  error
	}{
		{name: "no row", err: errorx.ErrDatabaseNoRows},
		{name: "nil user"},
		{name: "empty username", user: &database.User{UUID: "uid"}},
		{name: "empty UUID", user: &database.User{Username: "alice"}},
		{name: "conflicting name", user: &database.User{Username: "bob", UUID: "uid"}},
		{name: "conflicting UUID", user: &database.User{Username: "alice", UUID: "other"}},
		{name: "deleted", user: &database.User{Username: "alice", UUID: "uid", DeletedAt: time.Unix(1, 0)}},
		{name: "frozen", user: &database.User{Username: "alice", UUID: "uid", LoginFrozen: true}},
		{name: "banned", user: &database.User{Username: "alice", UUID: "uid", AccountStatus: types.AccountStatusBanned}},
		{name: "unavailable", err: errors.New("private store detail")},
	} {
		for _, mode := range []string{"authenticator", "key", "stacked", "reverse"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				logs := captureDefaultLogs(t)
				users := mockdb.NewMockUserStore(t)
				users.EXPECT().FindByUUID(mock.Anything, "uid").Return(tc.user, tc.err).Once()
				r := gin.New()
				r.Use(SystemIdentityBoundary(&config.Config{APIToken: systemTestKey}))
				r.Use(systemTestGates(t, mode, users)...)
				r.GET("/account", func(*gin.Context) { t.Fatal("invalid operator reached handler") })
				w := httptest.NewRecorder()
				r.ServeHTTP(w, systemTestRequest("/account?current_user=alice&current_user_uuid=uid"))
				require.Equal(t, 1, strings.Count(logs.String(), "system API identity"))
				if tc.name == "unavailable" {
					require.Equal(t, http.StatusInternalServerError, w.Code)
					require.Contains(t, logs.String(), "result=lookup_error")
				} else {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Contains(t, logs.String(), "result=denied")
				}
				require.NotContains(t, logs.String()+w.Body.String(), "private store detail")
				require.NotContains(t, w.Body.String(), "alice")
				if tc.name == "banned" || tc.name == "frozen" {
					require.Contains(t, logs.String(), "current_user=alice")
					require.Contains(t, logs.String(), "current_user_uuid=uid")
				} else {
					require.NotContains(t, logs.String(), "alice")
				}
			})
		}
	}
}

func TestSystemIdentityPublicDefaultCannotDelegate(t *testing.T) {
	field, ok := reflect.TypeFor[config.Config]().FieldByName("APIToken")
	require.True(t, ok)
	cfg := &config.Config{APIToken: field.Tag.Get("default")}
	require.NotEmpty(t, cfg.APIToken)
	r := gin.New()
	r.Use(SystemIdentityBoundary(cfg), needAPIKey(cfg, mockdb.NewMockUserStore(t)))
	r.GET("/", func(*gin.Context) { t.Fatal("default credential delegated") })
	req := systemTestRequest("/?current_user=alice")
	req.Header.Set(types.HeaderAuthorization, "Bearer "+cfg.APIToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestSystemIdentityCredentials(t *testing.T) {
	for _, mode := range []string{"authenticator", "key", "stacked", "reverse"} {
		t.Run(mode, func(t *testing.T) {
			logs := captureDefaultLogs(t)
			r := gin.New()
			r.Use(systemTestGates(t, mode, mockdb.NewMockUserStore(t))...)
			r.GET("/", func(*gin.Context) { t.Fatal("invalid credentials reached handler") })
			for _, headers := range [][]string{
				{systemTestKey}, {"Bearer "}, {"Bearer " + systemTestKey, "Bearer second"}, {"Bearer first", "Bearer " + systemTestKey},
			} {
				req := systemTestRequest("/")
				req.Header[types.HeaderAuthorization] = headers
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				require.Equal(t, http.StatusUnauthorized, w.Code)
			}
			require.Equal(t, 2, strings.Count(logs.String(), "result=denied"))
			require.Equal(t, 2, strings.Count(logs.String(), "system API identity"))
			require.NotContains(t, logs.String(), systemTestKey)
		})
	}
	for _, key := range []string{"", "  "} {
		cfg := &config.Config{APIToken: key}
		for _, gate := range []gin.HandlerFunc{NeedAPIKey(cfg), newAuthenticator(cfg, authenticatorDependencies{})} {
			r := gin.New()
			r.GET("/", gate, func(*gin.Context) { t.Fatal("empty key reached handler") })
			req := systemTestRequest("/")
			req.Header.Set(types.HeaderAuthorization, "Bearer "+key)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code)
		}
	}
}

func TestSystemIdentityCannotReuseOtherCredentials(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change gin.HandlerFunc
		status int
	}{
		{"header", func(c *gin.Context) { c.Request.Header.Del(types.HeaderAuthorization) }, http.StatusUnauthorized},
		{"username", func(c *gin.Context) { httpbase.SetCurrentUser(c, "admin") }, http.StatusForbidden},
		{"UUID", func(c *gin.Context) { httpbase.SetCurrentUserUUID(c, "other") }, http.StatusForbidden},
		{"context UUID", func(c *gin.Context) {
			ctx := context.WithValue(c.Request.Context(), httpbase.CurrentUserUUIDCtxVar, "other")
			c.Request = c.Request.WithContext(ctx)
		}, http.StatusForbidden},
		{"context auth type", func(c *gin.Context) {
			ctx := context.WithValue(c.Request.Context(), httpbase.AuthTypeCtxVar, string(httpbase.AuthTypeJwt))
			c.Request = c.Request.WithContext(ctx)
		}, http.StatusForbidden},
	} {
		for _, mode := range []string{"stacked", "reverse"} {
			for _, target := range []string{"", "alice"} {
				t.Run(tc.name+"/"+mode+"/target="+target, func(t *testing.T) {
					logs := captureDefaultLogs(t)
					r := gin.New()
					users := mockdb.NewMockUserStore(t)
					if target != "" {
						r.Use(SystemIdentityBoundary(&config.Config{APIToken: systemTestKey}))
						users.EXPECT().FindByUsername(mock.Anything, target).Return(database.User{Username: target, UUID: "uid"}, nil).Once()
					}
					gates := systemTestGates(t, mode, users)
					r.GET("/", gates[0], tc.change, gates[1], func(*gin.Context) { t.Fatal("changed identity reached handler") })
					w := httptest.NewRecorder()
					r.ServeHTTP(w, systemTestRequest("/?current_user="+target))
					require.Equal(t, tc.status, w.Code)
					entry := logs.String()
					require.Equal(t, 1, strings.Count(entry, "system API identity"))
					require.Contains(t, entry, "result=denied")
					require.NotContains(t, entry, "result=service")
					require.NotContains(t, entry, "result=delegated")
					require.NotContains(t, entry, "current_user=admin")
					require.NotContains(t, entry, "current_user_uuid=other")
					if target != "" {
						require.Contains(t, entry, "current_user=alice current_user_uuid=uid")
					}
				})
			}
		}
	}
}

func TestSystemIdentityAuditOnExit(t *testing.T) {
	for _, mode := range []string{"authenticator", "key", "stacked", "reverse"} {
		for _, outcome := range []string{"business forbidden", "panic"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				logs := captureDefaultLogs(t)
				r := gin.New()
				r.Use(systemTestGates(t, mode, mockdb.NewMockUserStore(t))...)
				r.GET("/resource/:id", func(c *gin.Context) {
					require.NotContains(t, logs.String(), "system API identity")
					c.Request.Method = http.MethodPost
					c.Request.RemoteAddr = "203.0.113.9:9999"
					if outcome == "panic" {
						panic("handler stopped")
					}
					c.AbortWithStatus(http.StatusForbidden)
				})
				w := httptest.NewRecorder()
				serve := func() { r.ServeHTTP(w, systemTestRequest("/resource/private-path")) }
				if outcome == "panic" {
					require.PanicsWithValue(t, "handler stopped", serve)
				} else {
					serve()
					require.Equal(t, http.StatusForbidden, w.Code)
				}
				entry := logs.String()
				require.Equal(t, 1, strings.Count(entry, "system API identity"))
				require.Contains(t, entry, "result=service")
				require.Contains(t, entry, "peer_ip=192.0.2.4 method=GET route=/resource/:id")
				require.NotContains(t, entry, "private-path")
			})
		}
	}
}

func TestSystemIdentityDeniedFingerprint(t *testing.T) {
	logs := captureDefaultLogs(t)
	r := gin.New()
	r.Use(systemTestGates(t, "stacked", mockdb.NewMockUserStore(t))...)
	r.GET("/", func(*gin.Context) { t.Fatal("invalid target reached handler") })
	fingerprint := func(query string) string {
		t.Helper()
		logs.Reset()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, systemTestRequest("/?"+query))
		require.Equal(t, http.StatusForbidden, w.Code)
		entry := logs.String()
		require.Equal(t, 1, strings.Count(entry, "system API identity"))
		require.Contains(t, entry, "result=denied")
		require.NotContains(t, entry, "private-")
		require.NotContains(t, entry, systemTestKey)
		_, digest, ok := strings.Cut(entry, "target_fingerprint=")
		require.True(t, ok)
		digest = strings.TrimSpace(digest)
		require.Regexp(t, "^[a-f0-9]{32}$", digest)
		return digest
	}
	for _, key := range []string{
		"CURRENT_USER=", "%20Current_User_UUID=",
		"current_user=private-first&current_user=", "current_user_uuid=private-first&current_user_uuid=",
		"current_user=private-first;current_user_uuid=%ZZ",
	} {
		first := fingerprint(key + "private-a")
		require.NotEqual(t, first, fingerprint(key+"private-b"), key)
		require.Equal(t, first, fingerprint("user_uuid=private-resource&"+key+"private-a&page=2"), key)
	}
	require.NotEqual(t, fingerprint("current_user=private-a&current_user=private-b"),
		fingerprint("current_user=private-b&current_user=private-a"))
	require.NotEqual(t, fingerprint("current_user=private-a%26current_user%3Dprivate-b"),
		fingerprint("current_user=private-a&current_user=private-b"))
}

func TestSystemIdentityBrowserAndJWT(t *testing.T) {
	for _, source := range []string{"session", "JWT", "mixed", "existing UUID"} {
		t.Run(source, func(t *testing.T) {
			cfg := &config.Config{APIToken: systemTestKey}
			cfg.JWT.SigningKey = "test-session-key"
			users := mockdb.NewMockUserStore(t)
			client := mockrpc.NewMockUserSvcClient(t)
			r := gin.New()
			SetInfraMiddleware(r, cfg, instrumentation.Server)
			r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-cookie-key"))))
			r.Use(func(c *gin.Context) {
				switch source {
				case "session", "mixed":
					setSessionSource(sessions.Default(c))
					sessions.Default(c).Set(httpbase.CurrentUserCtxVar, "alice")
					sessions.Default(c).Set(httpbase.CurrentUserUUIDCtxVar, "uid")
				case "existing UUID":
					httpbase.SetCurrentUserUUID(c, "uid")
				}
			})
			r.Use(newAuthenticator(cfg, authenticatorDependencies{userStore: users, users: client, redis: sessionRedis(t)}))
			r.GET("/", func(c *gin.Context) {
				require.Equal(t, httpbase.AuthTypeJwt, httpbase.GetAuthType(c))
				require.Equal(t, "alice", httpbase.GetCurrentUser(c))
				require.Equal(t, "uid", httpbase.GetCurrentUserUUID(c))
				require.Empty(t, c.Request.URL.RawQuery)
				c.Status(http.StatusNoContent)
			})
			req := systemTestRequest("/")
			want := http.StatusForbidden
			if source == "session" || source == "JWT" {
				want = http.StatusNoContent
				req = httptest.NewRequest(http.MethodGet, "/?current_user=admin&current_user_uuid=other", nil)
				users.EXPECT().CheckTokenIdentity(mock.Anything, "uid", mock.Anything).Return(nil).Once()
				expectJWTSessionResolve(t, client, "uid", "alice")
				if source == "JWT" {
					claims := types.JWTClaims{UUID: "uid", CurrentUser: "alice",
						RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
					token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.JWT.SigningKey))
					require.NoError(t, err)
					req.Header.Set(types.HeaderAuthorization, "Bearer "+token)
				}
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, want, w.Code, w.Body.String())
		})
	}
}

func TestSystemIdentityInternalClients(t *testing.T) {
	cfg := &config.Config{APIToken: systemTestKey}
	users := mockdb.NewMockUserStore(t)
	user := database.User{Username: "alice", UUID: "uid"}
	users.EXPECT().FindByUUID(mock.Anything, user.UUID).Return(&user, nil).Once()
	users.EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	r := gin.New()
	r.Use(SystemIdentityBoundary(cfg))
	SetInfraMiddleware(r, cfg, instrumentation.User)
	r.Use(newAuthenticator(cfg, authenticatorDependencies{userStore: users}))
	r.GET("/api/v1/internal/playground/builtin-key", needAPIKey(cfg, users), func(c *gin.Context) {
		assertSystemOperator(t, c, user.Username, user.UUID)
		assert.Equal(t, "ns", c.Query("namespace_uuid"))
		httpbase.OK(c, &types.CheckAccessTokenResp{Token: "test-key"})
	})
	r.GET("/api/v1/accounting/metering/:id/statements", func(c *gin.Context) {
		assertSystemOperator(t, c, user.Username, user.UUID)
		assert.Equal(t, "resource", c.Param("id"))
		httpbase.OK(c, "accepted")
	})
	server := httptest.NewServer(r)
	defer server.Close()
	client := rpc.NewUserSvcHttpClient(server.URL, rpc.AuthWithApiKey(cfg.APIToken))
	key, err := client.GetPlaygroundBuiltinKey(t.Context(), user.Username, user.UUID, "organization", "ns")
	require.NoError(t, err)
	require.Equal(t, "test-key", key)
	endpoint, err := url.Parse(server.URL)
	require.NoError(t, err)
	cfg.Accounting.Host = endpoint.Scheme + "://" + endpoint.Hostname()
	cfg.Accounting.Port, err = strconv.Atoi(endpoint.Port())
	require.NoError(t, err)
	ac, err := accounting.NewAccountingClient(cfg)
	require.NoError(t, err)
	result, err := ac.ListMeteringsByUserIDAndTime(types.ActStatementsReq{CurrentUser: "alice", UserUUID: "resource"})
	require.NoError(t, err)
	require.Equal(t, "accepted", result)
}
