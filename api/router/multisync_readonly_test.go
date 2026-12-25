package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func expectMultiSyncCredentialCheck(dbMock sqlmock.Sqlmock, uuid string, isJWT bool) {
	if isJWT {
		dbMock.ExpectQuery("SELECT account_status, login_frozen, tokens_valid_after FROM .*uuid = '" + uuid + "'").
			WillReturnRows(sqlmock.NewRows([]string{"account_status", "login_frozen", "tokens_valid_after"}).AddRow("active", false, nil))
		return
	}
	dbMock.ExpectQuery("SELECT.*account_status.*uuid = '" + uuid + "'").
		WillReturnRows(sqlmock.NewRows([]string{"account_status"}).AddRow("active"))
}

func newMultiSyncRouterTestFixture(t *testing.T) (*config.Config, sqlmock.Sqlmock, map[string]string) {
	t.Helper()
	sqlDB, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	previousDB := database.GetDB()
	database.SetDB(&database.DB{BunDB: db, Operator: database.Operator{Core: db}})
	t.Cleanup(func() {
		database.SetDB(previousDB)
		assert.NoError(t, dbMock.ExpectationsWereMet())
		dbMock.ExpectClose()
		assert.NoError(t, db.Close())
	})

	userService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/internal/token/verify" {
			if !assert.Equal(t, "Bearer system-key", r.Header.Get("Authorization")) {
				http.Error(w, "unexpected service credential", http.StatusInternalServerError)
				return
			}
			var req types.CheckAccessTokenReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("failed to decode verification body: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			switch req.Token {
			case "multisync-git-token":
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub, Username: "multisync", UserUUID: "multisync-uuid",
				}}))
			case "multisync-upper-token":
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub, Username: "MultiSync", UserUUID: "multisync-uuid",
				}}))
			case "multisync-mirror-token":
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
					Application: types.AccessTokenAppMirror, Username: "multisync", UserUUID: "multisync-uuid",
				}}))
			case "alice-git-token":
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub, Username: "alice", UserUUID: "alice-uuid",
				}}))
			case "alice-readonly-token":
				assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
					Application: types.AccessTokenAppCSGHub, Username: "alice", UserUUID: "alice-uuid", Permission: "read",
				}}))
			default:
				t.Errorf("unexpected token verification request: %q", req.Token)
				http.Error(w, "unexpected token", http.StatusInternalServerError)
			}
			return
		}
		switch r.URL.Path {
		case "/api/v1/user/multisync-uuid":
			assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.User{
				UUID: "multisync-uuid", Username: "multisync",
			}}))
		case "/api/v1/user/alice-uuid":
			assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.User{
				UUID: "alice-uuid", Username: "alice",
			}}))
		default:
			t.Errorf("unexpected user-service request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(userService.Close)

	address, err := url.Parse(userService.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(address.Port())
	require.NoError(t, err)

	cfg := &config.Config{APIToken: "system-key"}
	cfg.User.Host = address.Scheme + "://" + address.Hostname()
	cfg.User.Port = port
	cfg.Redis.Endpoint = miniredis.RunT(t).Addr()
	cfg.JWT.SigningKey = "router-multisync-test-key"

	signJWT := func(uuid, username string) string {
		tok, signErr := jwt.NewWithClaims(jwt.SigningMethodHS256, types.JWTClaims{
			UUID: uuid, CurrentUser: username,
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    "OpenCSG",
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
		}).SignedString([]byte(cfg.JWT.SigningKey))
		require.NoError(t, signErr)
		return tok
	}

	creds := map[string]string{
		"multisync-access": "multisync-git-token",
		"multisync-upper":  "multisync-upper-token",
		"multisync-mirror": "multisync-mirror-token",
		"multisync-jwt":    signJWT("multisync-uuid", "multisync"),
		"alice-access":     "alice-git-token",
		"alice-readonly":   "alice-readonly-token",
		"alice-jwt":        signJWT("alice-uuid", "alice"),
	}
	return cfg, dbMock, creds
}

// TestAPIRouterMultiSyncReadOnlyEnforcement verifies end-to-end authentication and read-only
// enforcement across the API, SDK, playground proxy, and reverse-proxy route chains.
func TestAPIRouterMultiSyncReadOnlyEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg, dbMock, creds := newMultiSyncRouterTestFixture(t)

	authenticator := middleware.NewAuthenticator(cfg)
	r := gin.New()

	var handlerCalled bool
	okHandler := func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	}

	// SDK group mirrors api/router/api.go wiring.
	sdkGroup := r.Group("")
	sdkGroup.Use(authenticator())
	sdkGroup.Use(middleware.RestrictMultiSyncTokenToRead(cfg))
	sdkGroup.GET("/hf/:namespace/:name/resolve/:branch/*file_path", okHandler)
	sdkGroup.HEAD("/hf/:namespace/:name/resolve/:branch/*file_path", okHandler)
	sdkGroup.POST("/hf/api/repos/create", middleware.MustLogin(), okHandler)

	// Main API group mirrors api/router/api.go wiring.
	r.Use(authenticator())
	r.Use(middleware.RestrictMultiSyncTokenToRead(cfg))
	apiGroup := r.Group("/api/v1")
	apiGroup.GET("/sync/version/latest", middleware.MustLogin(), okHandler)
	apiGroup.GET("/models/:namespace/:name", okHandler)
	apiGroup.POST("/notebooks", middleware.MustLogin(), okHandler)
	apiGroup.POST("/spaces", middleware.MustLogin(), okHandler)
	apiGroup.POST("/spaces/:namespace/:name/run", middleware.MustLogin(), okHandler)
	apiGroup.PUT("/spaces/:namespace/:name/raw/*file_path", middleware.MustLogin(), okHandler)
	apiGroup.DELETE("/spaces/:namespace/:name", middleware.MustLogin(), okHandler)
	apiGroup.POST("/user/:username/access-tokens", middleware.MustLogin(), okHandler)
	apiGroup.POST("/token/:app/:token_name", middleware.MustLogin(), okHandler)
	apiGroup.POST("/namespaces/:uuid/apikeys", middleware.MustLogin(), okHandler)
	apiGroup.Any("/aigateway/playground/*path", middleware.MustLogin(), middleware.ForbidMultiSyncReadOnlyAccount(cfg), okHandler)

	// RProxy chain mirrors api/router/rproxy.go wiring.
	rproxy := gin.New()
	rproxy.Use(authenticator())
	rproxy.Any("/*api", middleware.ForbidMultiSyncReadOnlyAccount(cfg), okHandler)

	type testCase struct {
		name       string
		useRProxy  bool
		credKey    string
		uuid       string
		username   string
		isJWT      bool
		method     string
		path       string
		wantStatus int
	}

	cases := []testCase{
		// Legitimate read-only multi-sync traffic remains allowed across AccessToken, JWT, and MultiSyncToken.
		{name: "multisync AccessToken GET sync version", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodGet, path: "/api/v1/sync/version/latest", wantStatus: http.StatusOK},
		{name: "multisync JWT GET model metadata", credKey: "multisync-jwt", uuid: "multisync-uuid", username: "multisync", isJWT: true, method: http.MethodGet, path: "/api/v1/models/org/demo", wantStatus: http.StatusOK},
		{name: "multisync MirrorToken HEAD SDK resolve", credKey: "multisync-mirror", uuid: "multisync-uuid", username: "multisync", method: http.MethodHead, path: "/hf/org/demo/resolve/main/README.md", wantStatus: http.StatusOK},

		// Incident #161 compute & write paths blocked with 403 for multisync across every credential type.
		{name: "multisync AccessToken POST /api/v1/notebooks", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusForbidden},
		{name: "multisync mixed-case AccessToken POST /api/v1/notebooks", credKey: "multisync-upper", uuid: "multisync-uuid", username: "MultiSync", method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusForbidden},
		{name: "multisync JWT POST /api/v1/notebooks", credKey: "multisync-jwt", uuid: "multisync-uuid", username: "multisync", isJWT: true, method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusForbidden},
		{name: "multisync MirrorToken POST /api/v1/notebooks", credKey: "multisync-mirror", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST /api/v1/spaces", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/spaces", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST /api/v1/spaces/run", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/spaces/multisync/demo/run", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken PUT space file", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPut, path: "/api/v1/spaces/multisync/demo/raw/app.py", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken DELETE space", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodDelete, path: "/api/v1/spaces/multisync/demo", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST create PAT", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/user/multisync/access-tokens", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST create app token", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/token/git/new", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST create API key", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/api/v1/namespaces/ns-1/apikeys", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST HF create repo", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodPost, path: "/hf/api/repos/create", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken GET playground proxy forbidden", credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodGet, path: "/api/v1/aigateway/playground/v1/models", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken GET rproxy forbidden", useRProxy: true, credKey: "multisync-access", uuid: "multisync-uuid", username: "multisync", method: http.MethodGet, path: "/endpoint/space-demo", wantStatus: http.StatusForbidden},
		{name: "multisync JWT GET rproxy forbidden", useRProxy: true, credKey: "multisync-jwt", uuid: "multisync-uuid", username: "multisync", isJWT: true, method: http.MethodGet, path: "/endpoint/space-demo", wantStatus: http.StatusForbidden},

		// Normal user read-only permission token is enforced read-only.
		{name: "alice read-only token GET allowed", credKey: "alice-readonly", uuid: "alice-uuid", username: "alice", method: http.MethodGet, path: "/api/v1/models/org/demo", wantStatus: http.StatusOK},
		{name: "alice read-only token POST /api/v1/notebooks forbidden", credKey: "alice-readonly", uuid: "alice-uuid", username: "alice", method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusForbidden},

		// Normal user standard tokens remain completely unaffected.
		{name: "alice AccessToken POST /api/v1/notebooks allowed", credKey: "alice-access", uuid: "alice-uuid", username: "alice", method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusOK},
		{name: "alice AccessToken POST /api/v1/spaces allowed", credKey: "alice-access", uuid: "alice-uuid", username: "alice", method: http.MethodPost, path: "/api/v1/spaces", wantStatus: http.StatusOK},
		{name: "alice JWT POST /api/v1/notebooks allowed", credKey: "alice-jwt", uuid: "alice-uuid", username: "alice", isJWT: true, method: http.MethodPost, path: "/api/v1/notebooks", wantStatus: http.StatusOK},
		{name: "alice AccessToken GET rproxy allowed", useRProxy: true, credKey: "alice-access", uuid: "alice-uuid", username: "alice", method: http.MethodGet, path: "/endpoint/space-demo", wantStatus: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlerCalled = false
			expectMultiSyncRouterAuthDB(t, dbMock, tc.uuid, tc.username, tc.isJWT)

			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+creds[tc.credKey])
			w := httptest.NewRecorder()
			if tc.useRProxy {
				rproxy.ServeHTTP(w, req)
			} else {
				r.ServeHTTP(w, req)
			}

			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusOK, handlerCalled)
			require.NoError(t, dbMock.ExpectationsWereMet())
		})
	}
}
