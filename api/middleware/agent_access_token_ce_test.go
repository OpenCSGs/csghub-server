//go:build !saas && !ee

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/agenttoken"
)

func TestAuthenticateAgentAccessTokenRejectedInCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)

	matched, err := authenticateAgentAccessToken(c, &config.Config{}, authenticatorDependencies{}, "token")
	require.False(t, matched)
	require.ErrorIs(t, err, errorx.ErrInvalidAuthHeader)
}

func TestAuthenticatorAgentAccessTokenRejectedInCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const signingKey = "agent-access-ce-signing-key"
	key, err := agenttoken.DeriveKey(signingKey)
	require.NoError(t, err)
	now := time.Now()
	token, err := agenttoken.Sign(key, agenttoken.Claims{
		Username:  "alice",
		NSUUID:    "ns-uuid-1",
		AuthTime:  1710000000,
		ClientID:  agenttoken.ClientID,
		ActorUID:  "actor-1",
		ActorName: "agent-1",
		Atespace:  "default",
		TokenUse:  agenttoken.TokenUse,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    agenttoken.Issuer,
			Subject:   "user-uuid-1",
			Audience:  jwt.ClaimStrings{agenttoken.Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-agent-access-1",
		},
	})
	require.NoError(t, err)
	cfg := &config.Config{APIToken: "system-secret"}
	cfg.JWT.SigningKey = signingKey

	userStore := mockdb.NewMockUserStore(t)
	called := false
	router := gin.New()
	router.Use(newAuthenticator(cfg, authenticatorDependencies{
		allowAgentAccessToken:       true,
		agentTokenKey:               key,
		userStore:                   userStore,
		agentIDPVerifierInitialized: true,
		agentLicenseCheck:           func(context.Context) error { return nil },
	}))
	router.GET("/api/v1/models", func(c *gin.Context) {
		called = true
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	req.Header.Set(types.HeaderAuthorization, types.HeaderBearerPrefix+token)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	require.Equal(t, http.StatusUnauthorized, res.Code, res.Body.String())
	require.False(t, called)
}
