// Package gitlfs issues and verifies SSH-authenticated, single-repository LFS credentials.
package gitlfs

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

const (
	Lifetime = 10 * time.Minute
	audience = "git_lfs"
	issuer   = "OpenCSG"
)

// ValidateShellSecret rejects public defaults and cross-protocol key reuse.
func ValidateShellSecret(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("missing STARHUB_SERVER_GITALY_JWT_SECRET configuration")
	}
	secret := strings.TrimSpace(cfg.GitalyServer.JWTSecret)
	if secret == "" || secret == "signing-key" || secret == strings.TrimSpace(cfg.JWT.SigningKey) {
		return errors.New("set STARHUB_SERVER_GITALY_JWT_SECRET to a private random secret shared by GitLab Shell, Gitaly and API, distinct from the platform JWT signing key")
	}
	return nil
}

// RepositoryPath produces the same canonical binding at issuance and on Git HTTP requests.
func RepositoryPath(kind types.RepositoryType, namespace, name string) string {
	return "/" + string(kind) + "s/" + namespace + "/" + name + ".git"
}

// Scope binds one operation to the SSH key and the repository at issuance.
type Scope struct {
	KeyID        int64                   `json:"key_id"`
	RepositoryID int64                   `json:"repository_id"`
	Repository   string                  `json:"repository"`
	Operation    types.LFSBatchOperation `json:"operation"`
}

// Claims uses sub for the owner UUID, keeping the login JWT identity fields absent.
type Claims struct {
	Scope
	jwt.RegisteredClaims
}

func signingKey(cfg *config.Config) ([]byte, error) {
	if err := ValidateShellSecret(cfg); err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(cfg.GitalyServer.JWTSecret))
	mac.Write([]byte("csghub/git-lfs/ssh/v1"))
	return mac.Sum(nil), nil
}

// Sign issues a fresh credential, including when two requests arrive within a second.
func Sign(cfg *config.Config, owner string, scope Scope) (string, error) {
	key, err := signingKey(cfg)
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := Claims{Scope: scope, RegisteredClaims: jwt.RegisteredClaims{
		Subject: owner, Issuer: issuer, Audience: jwt.ClaimStrings{audience}, ID: uuid.NewString(),
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(Lifetime)),
	}}
	if err := claims.Validate(); err != nil {
		return "", err
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
}

// Validate checks the LFS-specific claims in addition to the JWT parser's checks.
func (c Claims) Validate() error {
	if c.IssuedAt == nil || c.ExpiresAt == nil || !c.ExpiresAt.After(c.IssuedAt.Time) ||
		c.ExpiresAt.Sub(c.IssuedAt.Time) > Lifetime || len(c.Audience) != 1 ||
		c.Subject == "" || c.ID == "" || c.KeyID <= 0 || c.RepositoryID <= 0 ||
		c.Repository == "" || (c.Operation != types.LFSBatchDownload && c.Operation != types.LFSBatchUpload) {
		return errors.New("invalid Git LFS credential")
	}
	return nil
}

// Parse verifies the signature and required registered and LFS-specific claims.
func Parse(cfg *config.Config, token string) (*Claims, error) {
	key, err := signingKey(cfg)
	if err != nil {
		return nil, err
	}
	claims := new(Claims)
	_, err = jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(audience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil {
		return nil, err
	}
	return claims, nil
}
