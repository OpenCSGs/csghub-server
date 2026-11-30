package middleware

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

const apiSecretHeaderName = "Gitlab-Shell-Api-Request"

func parseGitlabShellJWTToken(signKey, tokenString string) (bool, error) {
	if signKey == "" {
		return false, errors.New("GitLab Shell signing key is not configured")
	}
	token, err := jwt.ParseWithClaims(tokenString, &jwt.RegisteredClaims{}, func(token *jwt.Token) (interface{}, error) {
		return []byte(signKey), nil
	})
	if err != nil {
		return false, fmt.Errorf("invilid JWT token,%w", err)
	}

	if !token.Valid {
		return false, errors.New("invalid JWT token")
	}
	return true, nil
}

func CheckGitlabShellJWTToken(config *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenString := c.Request.Header.Get(apiSecretHeaderName)
		if tokenString == "" {
			var ok bool
			tokenString, ok = strings.CutPrefix(c.GetHeader(types.HeaderAuthorization), types.HeaderBearerPrefix)
			if !ok || tokenString == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing GitLab Shell token"})
				return
			}
		}
		pass, err := parseGitlabShellJWTToken(config.GitalyServer.JWTSecret, tokenString)
		if err != nil {
			slog.Debug("fail to parse gitlab-shell jwt token", slog.Any("error", err))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		if !pass {
			slog.Debug("invalid gitlab-shell jwt token")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid gitlab-shell jwt token"})
			return
		}
		c.Next()
	}
}
