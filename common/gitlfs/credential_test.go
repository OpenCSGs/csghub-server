package gitlfs

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestLFSJWT(t *testing.T) {
	cfg := &config.Config{}
	cfg.GitalyServer.JWTSecret = "private-shell"
	cfg.JWT.SigningKey = "signing-key"
	scope := Scope{KeyID: 2, RepositoryID: 5, Repository: "/codes/u/r.git", Operation: types.LFSBatchDownload}
	token, err := Sign(cfg, "user", scope)
	require.NoError(t, err)
	claims, err := Parse(cfg, token)
	require.NoError(t, err)
	require.Equal(t, scope, claims.Scope)
	require.Equal(t, "user", claims.Subject)
	require.Equal(t, Lifetime, claims.ExpiresAt.Sub(claims.IssuedAt.Time))
	other, err := Sign(cfg, "user", scope)
	require.NoError(t, err)
	require.NotEqual(t, token, other)

	for _, secret := range []string{cfg.JWT.SigningKey, cfg.GitalyServer.JWTSecret} {
		_, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return []byte(secret), nil })
		require.Error(t, err)
	}
	cfg.GitalyServer.JWTSecret = "rotated"
	_, err = Parse(cfg, token)
	require.Error(t, err)
	cfg.GitalyServer.JWTSecret = "signing-key"
	_, err = Sign(cfg, "user", scope)
	require.Error(t, err)
}

func TestLFSJWTRejectsInvalidClaims(t *testing.T) {
	cfg := &config.Config{}
	cfg.GitalyServer.JWTSecret = "shell"
	key, err := signingKey(cfg)
	require.NoError(t, err)
	now := time.Now()
	for name, mutate := range map[string]func(*Claims){
		"wrong issuer":       func(c *Claims) { c.Issuer = "gitlab-shell" },
		"wrong audience":     func(c *Claims) { c.Audience = jwt.ClaimStrings{types.GitReadJWTAudience} },
		"multiple audiences": func(c *Claims) { c.Audience = append(c.Audience, types.GitReadJWTAudience) },
		"missing owner":      func(c *Claims) { c.Subject = "" },
		"missing key":        func(c *Claims) { c.KeyID = 0 },
		"missing repository": func(c *Claims) { c.RepositoryID = 0 },
		"invalid operation":  func(c *Claims) { c.Operation = "push" },
		"missing issue time": func(c *Claims) { c.IssuedAt = nil },
		"missing expiry":     func(c *Claims) { c.ExpiresAt = nil },
		"too long":           func(c *Claims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(Lifetime + time.Minute)) },
		"expired": func(c *Claims) {
			c.IssuedAt = jwt.NewNumericDate(now.Add(-2 * time.Minute))
			c.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Minute))
		},
	} {
		t.Run(name, func(t *testing.T) {
			claims := Claims{
				Scope: Scope{KeyID: 1, RepositoryID: 2, Repository: "/models/u/r.git", Operation: types.LFSBatchUpload},
				RegisteredClaims: jwt.RegisteredClaims{
					Subject: "owner", Audience: jwt.ClaimStrings{audience}, Issuer: issuer, ID: "request",
					IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
				},
			}
			mutate(&claims)
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
			require.NoError(t, err)
			_, err = Parse(cfg, token)
			require.Error(t, err)
		})
	}
}
