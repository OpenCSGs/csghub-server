package component

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// gitReadJWTValidity is the fixed lifetime of repository read credentials.
const gitReadJWTValidity = 72 * time.Hour

type jwtComponentImpl struct {
	SigningKey []byte
	ValidTime  time.Duration
	us         database.UserStore
}

type JwtComponent interface {
	// GenerateGitReadToken checks the account and issues a repository-scoped read credential.
	GenerateGitReadToken(ctx context.Context, uuid, repository string) (*types.UserTokenCredential, error)
	// GenerateLoginToken generates a jwt token for a new login session.
	GenerateLoginToken(ctx context.Context, req types.CreateJWTReq) (claims *types.JWTClaims, signed string, err error)
	// RefreshToken generates a jwt token for an existing login session.
	RefreshToken(ctx context.Context, req types.RefreshJWTReq) (claims *types.JWTClaims, signed string, err error)
	// GenerateToken generate a jwt token, and return the token and signed string.
	// Deprecated: use GenerateLoginToken or RefreshToken instead.
	GenerateToken(ctx context.Context, req types.CreateJWTReq) (claims *types.JWTClaims, signed string, err error)
	ParseToken(ctx context.Context, token string) (user *types.User, err error)
}

// NewJwtComponent constructs the signer with the configured login-session duration.
func NewJwtComponent(signKey string, validHour int) JwtComponent {
	var validTime time.Duration
	if validHour > 0 && validHour <= int((1<<63-1)/time.Hour) {
		validTime = time.Duration(validHour) * time.Hour
	}
	return &jwtComponentImpl{
		SigningKey: []byte(signKey),
		ValidTime:  validTime,
		us:         database.NewUserStore(),
	}
}

// loginUser rejects frozen accounts before issuing or refreshing login credentials.
func (c *jwtComponentImpl) loginUser(ctx context.Context, uuid string) (*database.User, error) {
	u, err := c.us.FindByUUID(ctx, uuid, types.UserWithAdminPermissions)
	if err == nil && u.LoginFrozen {
		return nil, errorx.ErrForbidden
	}
	return u, err
}

// GenerateLoginToken checks the persisted account before issuing a new login JWT.
func (c *jwtComponentImpl) GenerateLoginToken(ctx context.Context, req types.CreateJWTReq) (claims *types.JWTClaims, signed string, err error) {
	u, err := c.loginUser(ctx, req.UUID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to find user by uuid '%s',error: %w", req.UUID, err)
	}

	if err := c.checkAccountStatus(u); err != nil {
		return nil, "", err
	}

	claims = c.loginClaims(u)
	signed, err = c.signClaims(claims)
	if err != nil {
		return nil, "", fmt.Errorf("generate jwt token failed: %w", err)
	}

	return claims, signed, nil
}

// RefreshToken checks the account before applying the edition-specific renewal policy.
func (c *jwtComponentImpl) RefreshToken(ctx context.Context, req types.RefreshJWTReq) (claims *types.JWTClaims, signed string, err error) {
	u, err := c.loginUser(ctx, req.UUID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to find user by uuid '%s',error: %w", req.UUID, err)
	}

	if err := c.checkAccountStatus(u); err != nil {
		return nil, "", err
	}

	claims, err = c.refreshClaims(req, u)
	if err != nil {
		return nil, "", err
	}
	signed, err = c.signClaims(claims)
	if err != nil {
		return nil, "", fmt.Errorf("refresh jwt token failed: %w", err)
	}
	return claims, signed, nil
}

// GenerateToken generate a jwt token, and return the token and signed string.
func (c *jwtComponentImpl) GenerateToken(ctx context.Context, req types.CreateJWTReq) (claims *types.JWTClaims, signed string, err error) {
	if req.OldToken != "" {
		return c.RefreshToken(ctx, types.RefreshJWTReq{UUID: req.UUID, OldToken: req.OldToken})
	}
	u, err := c.loginUser(ctx, req.UUID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to find user by uuid '%s',error: %w", req.UUID, err)
	}
	if err := c.checkAccountStatus(u); err != nil {
		return nil, "", err
	}

	claims, err = c.createClaims(u)
	if err != nil {
		return nil, "", err
	}
	signed, err = c.signClaims(claims)
	if err != nil {
		return nil, "", fmt.Errorf("generate jwt token failed: %w", err)
	}
	return claims, signed, nil
}

// ParseToken resolves a verified token by immutable UUID and returns current names and permissions.
// Missing UUIDs are rejected; falling back to a reusable username can select another account.
func (c *jwtComponentImpl) ParseToken(ctx context.Context, token string) (user *types.User, err error) {
	claims, err := c.parseClaims(token)
	if err != nil {
		return nil, errorx.InvalidJWT(err, nil)
	}

	if claims.UUID == "" {
		return nil, fmt.Errorf("jwt token has no user UUID: %w", errorx.ErrInvalidJWT)
	}
	dbu, err := c.us.FindByUUID(ctx, claims.UUID, types.UserWithAdminPermissions)
	if err != nil {
		return nil, fmt.Errorf("failed to find user by UUID %q: %w", claims.UUID, err)
	}

	if dbu == nil || dbu.UUID != claims.UUID {
		return nil, fmt.Errorf("jwt user UUID mismatch: %w", errorx.ErrInvalidJWT)
	}

	if dbu.LoginFrozen {
		return nil, errorx.ErrInvalidJWT
	}

	if err := c.checkAccountStatus(dbu); err != nil {
		return nil, err
	}

	// Return current database identity, including a username changed after issuance.
	u := &types.User{
		UUID:              dbu.UUID,
		Username:          dbu.Username,
		Email:             dbu.Email,
		Roles:             dbu.Roles(),
		Admin:             dbu.HasAdminRole(),
		SuperAdmin:        dbu.HasSuperAdminPermission(),
		CanChangeUserName: dbu.CanChangeUserName,
	}
	return u, nil
}

func (c *jwtComponentImpl) buildClaims(u *database.User, expireAt time.Time) *types.JWTClaims {
	return &types.JWTClaims{
		UUID:        u.UUID,
		CurrentUser: u.Username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expireAt),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    "OpenCSG",
		},
	}
}

func (c *jwtComponentImpl) parseClaims(token string) (*types.JWTClaims, error) {
	claims := &types.JWTClaims{}
	_, err := jwt.ParseWithClaims(token, claims,
		func(token *jwt.Token) (interface{}, error) {
			return c.SigningKey, nil
		},
		jwt.WithIssuer("OpenCSG"),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, fmt.Errorf("%w: %w", errorx.ErrInvalidJWT, err)
		}
		return nil, err
	}
	return claims, nil
}

// signClaims signs both login and repository read JWT claims with the user service key.
func (c *jwtComponentImpl) signClaims(claims jwt.Claims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(c.SigningKey)
}

// GenerateGitReadToken binds an OAuth-authenticated account to one repository (RFC 7519).
// Its read-only lifetime is fixed at 72 hours, independently of login configuration and OAuth expiry.
func (c *jwtComponentImpl) GenerateGitReadToken(ctx context.Context, uuid, repository string) (*types.UserTokenCredential, error) {
	claims := &types.GitReadJWTClaims{Repository: repository}
	if err := claims.ValidateRepository(); err != nil {
		return nil, errorx.ErrReqParamInvalid
	}
	if len(c.SigningKey) == 0 || uuid == "" {
		return nil, fmt.Errorf("missing JWT signing configuration or identity")
	}
	u, err := c.loginUser(ctx, uuid)
	if err != nil {
		return nil, err
	}
	if err := c.checkAccountStatus(u); err != nil {
		return nil, err
	}
	now := time.Now()
	expires := now.Add(gitReadJWTValidity).Truncate(time.Second)
	claims.RegisteredClaims = jwt.RegisteredClaims{
		Subject: u.UUID, Issuer: "OpenCSG", Audience: jwt.ClaimStrings{types.GitReadJWTAudience},
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires),
	}
	token, err := c.signClaims(claims)
	if err != nil {
		return nil, err
	}
	return &types.UserTokenCredential{Username: u.Username, Token: token, ExpiresAt: expires}, nil
}
