package component

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
)

// gitReadJWTValidity is the fixed lifetime of repository read credentials.
const gitReadJWTValidity = 72 * time.Hour

type jwtComponentImpl struct {
	SigningKey         []byte
	ValidTime          time.Duration
	AdminTimeoutPolicy config.AdminJWTTimeoutPolicy
	us                 database.UserStore
	audit              database.AuditLogStore
	rc                 cache.RedisClient
	now                func() time.Time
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
// Deprecated: Use NewJwtComponentWithConfig; NewJwtComponent leaves the Redis idle
// store unset, so EE/SaaS administrator JWT operations will fail with
// ErrAdminIdleStoreUnavailable.
func NewJwtComponent(signKey string, validHour int) JwtComponent {
	validTime := config.JWTValidDuration(validHour)
	return &jwtComponentImpl{
		SigningKey:         []byte(signKey),
		ValidTime:          validTime,
		AdminTimeoutPolicy: (config.AdminJWTTimeoutPolicy{}).Normalize(validTime),
		us:                 database.NewUserStore(),
		audit:              database.NewAuditLogStore(),
	}
}

// NewJwtComponentWithConfig constructs the signer with configured administrator timeout policies and Redis store.
func NewJwtComponentWithConfig(cfg *config.Config, rc cache.RedisClient) JwtComponent {
	var signKey string
	var validTime time.Duration
	if cfg != nil {
		signKey = cfg.JWT.SigningKey
		validTime = config.JWTValidDuration(cfg.JWT.ValidHour)
	}
	return &jwtComponentImpl{
		SigningKey:         []byte(signKey),
		ValidTime:          validTime,
		AdminTimeoutPolicy: cfg.EffectiveAdminJWTTimeoutPolicy(),
		us:                 database.NewUserStore(),
		audit:              database.NewAuditLogStore(),
		rc:                 rc,
	}
}

func (c *jwtComponentImpl) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// loginUser rejects frozen accounts before issuing or refreshing login credentials.
func (c *jwtComponentImpl) loginUser(ctx context.Context, uuid string) (*database.User, error) {
	u, err := c.us.FindByUUID(ctx, uuid, types.UserWithAdminPermissions)
	if err != nil {
		return nil, err
	}
	if u == nil || u.UUID == "" || u.UUID != uuid {
		return nil, errorx.ErrInvalidJWT
	}
	if u.LoginFrozen {
		return nil, errorx.ErrForbidden
	}
	return u, u.CheckAccountStatus()
}

// GenerateLoginToken checks the persisted account before issuing a new login JWT.
func (c *jwtComponentImpl) GenerateLoginToken(ctx context.Context, req types.CreateJWTReq) (claims *types.JWTClaims, signed string, err error) {
	u, err := c.loginUser(ctx, req.UUID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to find user by uuid '%s',error: %w", req.UUID, err)
	}

	claims = c.loginClaims(u)
	if err := c.us.CheckTokenIdentity(ctx, u.UUID, claims.IssuedAt.Unix()); err != nil {
		return nil, "", err
	}
	signed, err = c.signClaims(claims)
	if err != nil {
		return nil, "", fmt.Errorf("generate jwt token failed: %w", err)
	}
	if err := c.recordAdminLoginActivity(ctx, u, claims.ID); err != nil {
		return nil, "", fmt.Errorf("record admin login activity failed: %w", err)
	}

	return claims, signed, nil
}

// RefreshToken verifies the old credential and consumes it before publishing a replacement.
func (c *jwtComponentImpl) RefreshToken(ctx context.Context, req types.RefreshJWTReq) (*types.JWTClaims, string, error) {
	if req.OldToken == "" {
		return nil, "", errorx.ErrNeedOldToken
	}
	old, err := c.parseClaims(req.OldToken)
	if err != nil || old.UUID != req.UUID {
		return nil, "", errorx.ErrInvalidJWT
	}
	user, err := c.verifyLoginCredential(ctx, old, req.OldToken)
	if err != nil {
		return nil, "", err
	}
	claims := c.refreshClaims(old, user)
	// Both identity checks may miss an uncommitted cutoff. Refresh extends
	// the same login, so retain its original boundary, even for legacy tokens.
	claims.IssuedAt = old.IssuedAt
	signed, err := c.signClaims(claims)
	if err != nil {
		return nil, "", fmt.Errorf("refresh jwt token failed: %w", err)
	}
	remaining := old.ExpiresAt.Time.Sub(c.currentTime())
	if err := cache.ConsumeJWT(ctx, c.rc, req.OldToken, remaining); err != nil {
		return nil, "", err
	}
	// Reject a cutoff that became visible while consuming the old token.
	if err := c.us.CheckTokenIdentity(ctx, old.UUID, old.IssuedAtUnix()); err != nil {
		return nil, "", err
	}
	if err := c.touchAdminSessionActivity(ctx, user, claims.ID); err != nil {
		return nil, "", err
	}
	return claims, signed, nil
}

// GenerateToken is the audited, platform-authenticated refresh endpoint.
func (c *jwtComponentImpl) GenerateToken(ctx context.Context, req types.CreateJWTReq) (*types.JWTClaims, string, error) {
	claims, signed, err := c.RefreshToken(ctx, types.RefreshJWTReq{UUID: req.UUID, OldToken: req.OldToken})
	if auditErr := c.auditJWTIssuance(ctx, req, err == nil); auditErr != nil && err == nil {
		return nil, "", auditErr
	}
	return claims, signed, err
}

func (c *jwtComponentImpl) auditJWTIssuance(ctx context.Context, req types.CreateJWTReq, success bool) error {
	if c.audit == nil {
		return errors.New("JWT audit unavailable")
	}
	// The authenticated principal is a platform service, never the supplied subject.
	log := &database.AuditLog{TableName: "jwt_issuance", Action: enum.AuditActionCreation,
		AuthType: req.AuthType, IPAddress: req.IPAddress, After: []byte(`{"outcome":"denied"}`)}
	if _, err := uuid.Parse(req.UUID); err == nil {
		log.ResourceID = req.UUID
	}
	if success {
		log.ResourceID = req.UUID
		log.After = []byte(`{"outcome":"issued"}`)
	}
	if err := c.audit.Create(ctx, log); err != nil {
		return errors.New("JWT issuance audit failed")
	}
	return nil
}

func (c *jwtComponentImpl) verifyLoginCredential(ctx context.Context, claims *types.JWTClaims, token string) (*database.User, error) {
	if err := cache.CheckJWTRevocation(ctx, c.rc, token); err != nil {
		return nil, err
	}
	user, err := c.loginUser(ctx, claims.UUID)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, errorx.ErrUserNotFound) ||
			errors.Is(err, errorx.ErrAccountBanned) || errors.Is(err, errorx.ErrForbidden) {
			return nil, errorx.ErrInvalidJWT
		}
		return nil, err
	}
	if err := c.us.CheckTokenIdentity(ctx, claims.UUID, claims.IssuedAtUnix()); err != nil {
		return nil, err
	}
	if err := c.verifyAdminSessionActivity(ctx, user, claims.ID); err != nil {
		return nil, err
	}
	return user, nil
}

// ParseToken resolves a verified token by immutable UUID and returns current names and permissions.
// Missing UUIDs are rejected; falling back to a reusable username can select another account.
func (c *jwtComponentImpl) ParseToken(ctx context.Context, token string) (user *types.User, err error) {
	claims, err := c.parseClaims(token)
	if err != nil {
		return nil, errorx.InvalidJWT(err, nil)
	}

	dbu, err := c.verifyLoginCredential(ctx, claims, token)
	if err != nil {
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
		Nonce:       uuid.NewString(),
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expireAt),
			IssuedAt:  jwt.NewNumericDate(c.currentTime()),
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
		jwt.WithIssuer("OpenCSG"), jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding(),
		jwt.WithTimeFunc(c.currentTime),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, fmt.Errorf("%w: %w", errorx.ErrInvalidJWT, err)
		}
		return nil, err
	}
	if claims.UUID == "" || len(claims.Audience) != 0 || len(c.SigningKey) == 0 {
		return nil, errorx.ErrInvalidJWT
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
	now := c.currentTime()
	if err := c.us.CheckTokenIdentity(ctx, u.UUID, now.Unix()); err != nil {
		return nil, err
	}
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
