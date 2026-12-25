package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/user/handler"
)

type routerTokenCompStub struct {
	*mockcomp.MockAccessTokenComponent
	component.PersonalAccessTokenComponent
}

func (s *routerTokenCompStub) ListNamespaceAPIKeys(context.Context, *types.GetAccessTokenRequest) (*types.NamespaceAPIKeyList, error) {
	return nil, nil
}

func TestUserRouter_TokenAndInternalVerifyAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sqlDB, _, err := sqlmock.New()
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, pgdialect.New())
	oldDB := database.GetDB()
	database.SetDB(&database.DB{BunDB: bunDB, Operator: database.Operator{Core: bunDB}})
	t.Cleanup(func() {
		database.SetDB(oldDB)
		_ = bunDB.Close()
	})

	mr := miniredis.RunT(t)
	userStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(userStub.Close)
	u, err := url.Parse(userStub.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	cfg := &config.Config{APIToken: "internal-api-key"}
	cfg.User.Host = u.Scheme + "://" + u.Hostname()
	cfg.User.Port = port
	cfg.JWT.SigningKey = "test-jwt-signing-key"
	cfg.Redis.Endpoint = mr.Addr()

	tokenComp := mockcomp.NewMockAccessTokenComponent(t)
	acHandler, err := handler.NewAccessTokenHandlerWithComponent(cfg, &routerTokenCompStub{MockAccessTokenComponent: tokenComp})
	require.NoError(t, err)
	jwtHandler, err := handler.NewJWTHandler(cfg)
	require.NoError(t, err)

	engine := gin.New()
	needAPIKey := middleware.NeedAPIKey(cfg)
	engine.Use(middleware.Authenticator(cfg))
	apiV1Group := engine.Group("/api/v1")
	jwtGroup := apiV1Group.Group("/jwt")
	tokenGroup := apiV1Group.Group("/token")
	internalGroup := apiV1Group.Group("/internal", needAPIKey)
	registerInternalTokenRoutes(jwtGroup, tokenGroup, internalGroup, needAPIKey, acHandler, jwtHandler)

	// 1. Legacy GET /token/:token_value, /token/:token_value/quotas, and /jwt/:token must require NeedAPIKey.
	for _, path := range []string{
		"/api/v1/token/secret-tok",
		"/api/v1/token/secret-tok/quotas",
		"/api/v1/jwt/not-a-valid-jwt",
	} {
		t.Run("anonymous "+path+" returns 401", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code)
		})

		t.Run("wrong API key "+path+" returns 401", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer wrong-key")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code)
		})
	}

	// Valid API key still works for rolling-upgrade compatibility on legacy GET routes.
	tokenComp.EXPECT().Check(mock.Anything, &types.CheckAccessTokenReq{Token: "secret-tok"}).
		Return(types.CheckAccessTokenResp{Username: "alice", UserUUID: "u-1"}, nil).Once()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/token/secret-tok", nil)
	req.Header.Set("Authorization", "Bearer internal-api-key")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	tokenComp.EXPECT().GetAPIKeyQuotas(mock.Anything, "secret-tok").
		Return([]database.AccountAccessTokenQuota{}, nil).Once()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/token/secret-tok/quotas", nil)
	req.Header.Set("Authorization", "Bearer internal-api-key")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// Valid API key on legacy GET /api/v1/jwt/:token reaches JWTHandler (401 malformed JWT, not missing API key).
	req = httptest.NewRequest(http.MethodGet, "/api/v1/jwt/not-a-valid-jwt", nil)
	req.Header.Set("Authorization", "Bearer internal-api-key")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Contains(t, w.Body.String(), "AUTH-ERR-4")

	// 2. New internal POST routes require NeedAPIKey and accept JSON body.
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/v1/internal/token/verify", `{"token":"secret-tok","include_quotas":true}`},
		{"/api/v1/internal/token/quotas", `{"token":"secret-tok"}`},
		{"/api/v1/internal/jwt/verify", `{"token":"not-a-valid-jwt"}`},
	} {
		t.Run("anonymous POST "+tc.path+" returns 401", func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, r)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
		})

		t.Run("wrong API key POST "+tc.path+" returns 401", func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer wrong-key")
			r.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, r)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}

	tokenComp.EXPECT().Check(mock.Anything, &types.CheckAccessTokenReq{
		Token:         "secret-tok",
		IncludeQuotas: true,
	}).Return(types.CheckAccessTokenResp{Username: "alice", UserUUID: "u-1", QuotasLoaded: true}, nil).Once()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/internal/token/verify", strings.NewReader(`{"token":"secret-tok","include_quotas":true}`))
	r.Header.Set("Authorization", "Bearer internal-api-key")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, r)
	require.Equal(t, http.StatusOK, rec.Code)

	tokenComp.EXPECT().GetAPIKeyQuotas(mock.Anything, "secret-tok").
		Return([]database.AccountAccessTokenQuota{}, nil).Once()
	r = httptest.NewRequest(http.MethodPost, "/api/v1/internal/token/quotas", strings.NewReader(`{"token":"secret-tok"}`))
	r.Header.Set("Authorization", "Bearer internal-api-key")
	r.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, r)
	require.Equal(t, http.StatusOK, rec.Code)

	// Valid API key on POST /api/v1/internal/jwt/verify reaches JWTHandler (401 malformed JWT, not missing API key).
	r = httptest.NewRequest(http.MethodPost, "/api/v1/internal/jwt/verify", strings.NewReader(`{"token":"not-a-valid-jwt"}`))
	r.Header.Set("Authorization", "Bearer internal-api-key")
	r.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, r)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "AUTH-ERR-4")
}

func TestUserRouter_OAuthRoutesAndInternalBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{APIToken: "internal-api-key"}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-jwt-signing-key"

	oauthComp := mockcomp.NewMockOAuthComponent(t)
	oauthHandler := handler.NewOAuthHandlerWithComponent(cfg, oauthComp, nil)

	engine := gin.New()
	engine.Use(middleware.SensitiveOAuthNoStoreNoReferrer())
	needAPIKey := middleware.NeedAPIKey(cfg)
	mustLogin := middleware.MustLogin()
	apiV1Group := engine.Group("/api/v1")
	engine.GET("/.well-known/oauth-authorization-server", middleware.NoStoreNoReferrer(), oauthHandler.Metadata)
	oauthGroup := apiV1Group.Group("/oauth", middleware.NoStoreNoReferrer())
	oauthGroup.GET("/metadata", oauthHandler.Metadata)
	oauthGroup.GET("/authorize/context", mustLogin, oauthHandler.AuthorizeContext)
	oauthGroup.POST("/authorize/decision", mustLogin, oauthHandler.AuthorizeDecision)
	internalGroup := apiV1Group.Group("/internal", needAPIKey)
	internalGroup.POST("/oauth/session/verify", oauthHandler.VerifySessionInternal)

	// 1. Both RFC 8414 well-known and /api/v1/oauth/metadata work without auth and set no-store/no-referrer.
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/api/v1/oauth/metadata"} {
		oauthComp.EXPECT().Metadata(mock.Anything).Return(&types.OAuthMetadata{Issuer: "https://hub.example.com"}, nil).Once()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	}

	// 2. Unauthenticated consent endpoints return 401 (mustLogin) AND still carry no-store/no-referrer.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/oauth/authorize/context?flow_token=secret"},
		{http.MethodPost, "/api/v1/oauth/authorize/decision"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	}

	// 3. Internal session verify requires API key.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/oauth/session/verify", strings.NewReader(`{"session_id":"sid-1"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	oauthComp.EXPECT().VerifySession(mock.Anything, "sid-1").Return(&types.OAuthSessionVerifyResp{Active: true, SessionID: "sid-1"}, nil).Once()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/internal/oauth/session/verify", strings.NewReader(`{"session_id":"sid-1"}`))
	req.Header.Set("Authorization", "Bearer internal-api-key")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}
