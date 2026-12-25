package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"opencsg.com/csghub-server/common/errorx"
)

// ErrJWTRevocationUnavailable deliberately omits the Redis command and its arguments.
var ErrJWTRevocationUnavailable = errors.New("JWT revocation store unavailable")

const jwtRevocationPrefix = "jwt_revoked:"

// JWTDigest identifies one credential without putting it in a cookie or Redis key.
func JWTDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// CheckJWTRevocation checks legacy logout entries and per-token refresh markers.
func CheckJWTRevocation(ctx context.Context, rc RedisClient, token string) error {
	if rc == nil {
		return ErrJWTRevocationUnavailable
	}
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return errorx.ErrInvalidJWT
	}
	revoked, err := rc.SIsMember(ctx, "jwt_blacklist", token)
	if err != nil {
		return ErrJWTRevocationUnavailable
	}
	if revoked {
		return errorx.ErrInvalidJWT
	}
	return CheckJWTSession(ctx, rc, JWTDigest(token))
}

// CheckJWTSession checks the signed cookie's digest against the consumed-token marker.
func CheckJWTSession(ctx context.Context, rc RedisClient, digest string) error {
	if rc == nil {
		return ErrJWTRevocationUnavailable
	}
	if len(digest) != sha256.Size*2 {
		return errorx.ErrInvalidJWT
	}
	count, err := rc.Exists(ctx, jwtRevocationPrefix+digest)
	if err != nil {
		return ErrJWTRevocationUnavailable
	}
	if count != 0 {
		return errorx.ErrInvalidJWT
	}
	return nil
}

// ConsumeJWT permits just one replacement until the original JWT expires.
// Do not remove the marker on ambiguous writes or downstream failures.
func ConsumeJWT(ctx context.Context, rc RedisClient, token string, remaining time.Duration) error {
	if rc == nil {
		return ErrJWTRevocationUnavailable
	}
	if token == "" || remaining <= 0 {
		return errorx.ErrInvalidJWT
	}
	ok, err := rc.SetNX(ctx, jwtRevocationPrefix+JWTDigest(token), "1", remaining+time.Second)
	if err != nil {
		return ErrJWTRevocationUnavailable
	}
	if !ok {
		return errorx.ErrInvalidJWT
	}
	return nil
}
