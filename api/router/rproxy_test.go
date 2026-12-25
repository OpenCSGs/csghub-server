package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestRProxyRouterSharesSingleJWTRevocationClientAndLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)

	userSvc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(userSvc.Close)
	userAddr, err := url.Parse(userSvc.URL)
	require.NoError(t, err)
	userPort, err := strconv.Atoi(userAddr.Port())
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.User.Host = userAddr.Scheme + "://" + userAddr.Hostname()
	cfg.User.Port = userPort
	cfg.JWT.SigningKey = "rproxy-signing-key"
	cfg.Space.SessionSecretKey = "rproxy-session-secret"
	cfg.Redis.Endpoint = mr.Addr()

	revocationStore := middleware.NewJWTRevocationStore(cfg)
	initialCommands := mr.CommandCount()
	require.Positive(t, initialCommands, "shared JWT revocation Redis client must initialize eagerly")
	require.Equal(t, 1, mr.TotalConnectionCount())

	// Building the RProxy router with the shared revocation store must NOT open
	// additional Redis connection pools for BuildJwtSession, Authenticator, or handler.
	r := buildRProxyRouter(cfg, revocationStore, &handler.RProxyHandler{})
	require.Equal(t, initialCommands, mr.CommandCount(), "wiring RProxy middlewares must not initialize extra Redis clients")
	require.Equal(t, 1, mr.TotalConnectionCount(), "RProxy must reuse a single Redis connection pool")

	// Revoking a token in Redis must be enforced identically by both
	// BuildJwtSession (?jwt=) and Authenticator (Authorization: Bearer)
	// through the single shared client.
	revokedToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &types.JWTClaims{
		UUID:        "user-uuid-1",
		CurrentUser: "alice",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString([]byte(cfg.JWT.SigningKey))
	require.NoError(t, err)
	_, err = mr.SAdd("jwt_blacklist", revokedToken)
	require.NoError(t, err)

	queryReq := httptest.NewRequest(http.MethodGet, "/healthz?jwt="+url.QueryEscape(revokedToken), nil)
	queryRec := httptest.NewRecorder()
	r.ServeHTTP(queryRec, queryReq)
	require.Equal(t, http.StatusUnauthorized, queryRec.Code)

	bearerReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	bearerReq.Header.Set(types.HeaderAuthorization, types.HeaderBearerPrefix+revokedToken)
	bearerRec := httptest.NewRecorder()
	r.ServeHTTP(bearerRec, bearerReq)
	require.Equal(t, http.StatusUnauthorized, bearerRec.Code)
	require.Equal(t, 1, mr.TotalConnectionCount(), "revocation checks must continue reusing the single Redis connection")

	// Closing the revocation store cleanly shuts down its underlying Redis pool
	// and subsequent revocation checks fail closed.
	require.NoError(t, revocationStore.Close())
	require.Error(t, revocationStore.Check(context.Background(), revokedToken))
}
