package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/types"
)

const apiSecretHeaderName = "Gitlab-Shell-Api-Request"

// CheckGitlabShellJWTToken authenticates the calling service before any callback runs.
func CheckGitlabShellJWTToken(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.GetHeader(apiSecretHeaderName)
		if token == "" {
			if bearer, ok := strings.CutPrefix(c.GetHeader(types.HeaderAuthorization), types.HeaderBearerPrefix); ok {
				token = bearer
			}
		}
		if !validShellToken(cfg, token) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid GitLab Shell token"})
			return
		}
		c.Next()
	}
}

func validShellToken(cfg *config.Config, token string) bool {
	if token == "" || gitlfs.ValidateShellSecret(cfg) != nil {
		return false
	}
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return []byte(cfg.GitalyServer.JWTSecret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	// The OpenCSG Gitaly fork uses its own issuer with the same dedicated callback key.
	return err == nil && (claims.Issuer == "gitlab-shell" || claims.Issuer == "OpenCSG")
}
