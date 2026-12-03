package types

import (
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type CreateJWTReq struct {
	UUID          string   `json:"uuid" binding:"required"`
	OldToken      string   `json:"old_token,omitempty"`
	Organizations []string `json:"-"`
}

type RefreshJWTReq struct {
	UUID     string `json:"uuid" binding:"required"`
	OldToken string `json:"old_token" binding:"required"`
}

type CreateJWTResp struct {
	ExpireAt time.Time `json:"expire_at"`
	Token    string    `json:"token"`
}

type JWTClaims struct {
	UUID        string `json:"uuid"`
	CurrentUser string `json:"current_user"`
	jwt.RegisteredClaims
}

// OAuthTokenExchangeRequest selects the credential type and purpose exchanged for verified OAuth identity.
type OAuthTokenExchangeRequest struct {
	AccessToken string `json:"access_token" binding:"required"`
	Type        string `json:"type" binding:"required"`
	Purpose     string `json:"purpose" binding:"required"`
	Repository  string `json:"repository" binding:"required"`
}

// UserTokenCredential contains an issued user credential and its identity and expiration.
type UserTokenCredential struct {
	// Username is the server account used as the HTTP Basic username.
	Username  string    `json:"username"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// GitReadJWTAudience separates repository read credentials from ordinary login tokens.
const GitReadJWTAudience = "repo_read"

// GitReadJWTClaims deliberately uses sub instead of uuid so login JWT parsers reject this credential.
type GitReadJWTClaims struct {
	Repository string `json:"repository"`
	jwt.RegisteredClaims
}

// ValidateRepository validates the canonical repository path bound into a credential.
func (c GitReadJWTClaims) ValidateRepository() error {
	repository := c.Repository
	parts := strings.Split(strings.TrimPrefix(repository, "/"), "/")
	if len(parts) != 3 || (parts[0] != "models" && parts[0] != "datasets") || !strings.HasSuffix(parts[2], ".git") {
		return fmt.Errorf("invalid repository path")
	}
	for _, part := range parts[1:] {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\?#%") {
			return fmt.Errorf("invalid repository segment")
		}
	}
	if parts[2] == ".git" || repository != "/"+strings.Join(parts, "/") {
		return fmt.Errorf("invalid repository path")
	}
	return nil
}
