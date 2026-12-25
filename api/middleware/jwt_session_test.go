package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func sessionRedis(t *testing.T) cache.RedisClient {
	t.Helper()
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{Addr: miniredis.RunT(t).Addr()})
	require.NoError(t, err)
	return rc
}

func setSessionSource(session sessions.Session) {
	session.Set(jwtIssuedAtKey, time.Now().Unix())
	session.Set(jwtExpiryKey, time.Now().Add(time.Hour).Unix())
	session.Set(jwtDigestKey, cache.JWTDigest("test-source"))
}

func TestJWTBrowserSessionRevocation(t *testing.T) {
	const key = "session-signing-key"
	now := time.Now().UTC()
	claims := &types.JWTClaims{CurrentUser: "owner", UUID: "owner-uuid", RegisteredClaims: jwt.RegisteredClaims{
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
	}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(key))
	require.NoError(t, err)
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(t.Context(), cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().CheckTokenIdentity(mock.Anything, claims.UUID, now.Unix()).Return(nil).Twice()
	users.EXPECT().CheckTokenIdentity(mock.Anything, claims.UUID, now.Unix()).Return(errorx.ErrInvalidJWT).Once()
	router := gin.New()
	router.Use(sessions.Sessions("browser", cookie.NewStore([]byte("cookie-secret"))))
	router.Use(buildJwtSessionWithDeps(key, users, rc, nil), restoreSession(users, &config.Config{}, rc))
	router.GET("/app", func(c *gin.Context) {
		require.Equal(t, claims.UUID, httpbase.GetCurrentUserUUID(c))
		require.Empty(t, httpbase.GetAccessToken(c))
		require.Equal(t, cache.JWTDigest(token), sessions.Default(c).Get(jwtDigestKey))
		c.Status(http.StatusNoContent)
	})
	exchange := httptest.NewRecorder()
	router.ServeHTTP(exchange, httptest.NewRequest(http.MethodGet, "/app?jwt="+token, nil))
	require.Equal(t, http.StatusFound, exchange.Code)
	cookies := exchange.Result().Cookies()
	require.Len(t, cookies, 1)
	restore := func(want int) {
		req := httptest.NewRequest(http.MethodGet, "/app", nil)
		req.AddCookie(cookies[0])
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code)
	}
	restore(http.StatusNoContent)
	restore(http.StatusUnauthorized) // A newer account cutoff invalidates the same signed cookie.
	mr.SetError("temporarily unavailable")
	restore(http.StatusServiceUnavailable)
	mr.SetError("")
	require.NoError(t, cache.ConsumeJWT(t.Context(), rc, token, time.Hour))
	restore(http.StatusUnauthorized) // Consumption blocks cookie restoration before the account lookup.
	replay := httptest.NewRecorder()
	router.ServeHTTP(replay, httptest.NewRequest(http.MethodGet, "/app?jwt="+token, nil))
	require.Equal(t, http.StatusUnauthorized, replay.Code)
	require.Empty(t, replay.Result().Cookies())
}
