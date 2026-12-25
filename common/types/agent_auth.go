package types

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	AgentIdentityTypeExternal = "external"

	AgentPublicKeyStatusActive  = "active"
	AgentPublicKeyStatusRevoked = "revoked"

	AgentJWTHeaderTyp          = "agent+jwt"
	AgentJWTSigningAlg         = "EdDSA"
	AgentIDPDefaultAPIAudience = "csghub-api"
	AgentIDPDefaultTokenTTLSec = 300
	AgentIDPDefaultClockSkew   = 60

	AgentIDPConfigPath = "/.well-known/agentid-configuration"
	AgentIDPJWKSPath   = "/.well-known/agentid-jwks"
	AgentIDPTokenPath  = "/api/v1/agent/auth/token"

	AgentAuthConflictCodeIdentityDeleted       = "agent_identity_deleted"
	AgentAuthConflictCodeDuplicateKey          = "agent_auth_duplicate"
	AgentAuthConflictCodePublicKeyDuplicate    = "agent_public_key_duplicate"
	AgentAuthConflictCodePublicKeyKidDuplicate = "agent_public_key_kid_duplicate"
	AgentAuthConflictCodeExternalNameDuplicate = "agent_external_name_duplicate"
)

var (
	ErrAgentAuthInvalidInput       = errors.New("invalid agent auth input")
	ErrAgentExternalQuotaExceeded  = errors.New("external agent identity quota exceeded")
	ErrAgentPublicKeyQuotaExceeded = errors.New("agent public key quota exceeded")
	ErrAgentIDPNotConfigured       = errors.New("agent identity provider is not configured")
	ErrAgentAuthUnauthorized       = errors.New("agent authentication failed")
	ErrAgentAuthReplay             = errors.New("agent authentication signature replay detected")
	ErrAgentAuthRateLimited        = errors.New("agent authentication rate limit exceeded")
)

// AgentAuthConflictError is a layer-owned 409 Conflict error with structured context.
type AgentAuthConflictError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *AgentAuthConflictError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// ContextMap returns structured details suitable for httpbase.R.Context.
func (e *AgentAuthConflictError) ContextMap() map[string]any {
	return nil
}

// AgentPublicKeyJWK is the normalized public Ed25519 JWK stored for an external agent.
type AgentPublicKeyJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
}

// AgentPublicKeyItem represents one Ed25519 public key bound to an external AgentIdentity.
type AgentPublicKeyItem struct {
	ID          int64             `json:"id,omitempty"`
	Kid         string            `json:"kid"`
	Fingerprint string            `json:"fingerprint"`
	PublicKey   AgentPublicKeyJWK `json:"public_key"`
	Status      string            `json:"status"`
	RevokedAt   *time.Time        `json:"revoked_at,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// CreateExternalAgentIdentityReq registers a user-owned external AgentIdentity with an Ed25519 public key.
type CreateExternalAgentIdentityReq struct {
	AgentName   string          `json:"agent_name" binding:"required"`
	AgentType   string          `json:"agent_type"`
	Description string          `json:"description"`
	PublicKey   json.RawMessage `json:"public_key" binding:"required"`
	Kid         string          `json:"kid"`
}

// AddAgentPublicKeyReq binds an additional Ed25519 public key to an existing external AgentIdentity.
type AddAgentPublicKeyReq struct {
	PublicKey json.RawMessage `json:"public_key" binding:"required"`
	Kid       string          `json:"kid"`
}

// AgentIdentityItem represents a non-deleted external Agent identity.
type AgentIdentityItem struct {
	AgentID       string               `json:"agent_id"`
	OwnerUserUUID string               `json:"owner_user_uuid"`
	AgentName     string               `json:"agent_name"`
	AgentType     string               `json:"agent_type"`
	IdentityType  string               `json:"identity_type,omitempty"`
	Description   string               `json:"description,omitempty"`
	Status        string               `json:"status"`
	Tags          []string             `json:"tags"`
	Kid           string               `json:"kid,omitempty"`
	PublicKey     *AgentPublicKeyJWK   `json:"public_key,omitempty"`
	PublicKeys    []AgentPublicKeyItem `json:"public_keys,omitempty"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// UpdateAgentIdentityStatusReq updates administrative status (active or disabled only).
type UpdateAgentIdentityStatusReq struct {
	Status string `json:"status" binding:"required"`
}

// AgentIDPConfiguration is returned by GET /.well-known/agentid-configuration.
type AgentIDPConfiguration struct {
	Issuer        string `json:"issuer"`
	TokenEndpoint string `json:"token_endpoint"`
	JWKSURI       string `json:"jwks_uri"`
	SigningAlg    string `json:"signing_alg"`
}

// AgentIDPJWK describes a single Ed25519 public verification key published in JWKS.
type AgentIDPJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Kid string `json:"kid"`
	X   string `json:"x"`
	Use string `json:"use"`
	Alg string `json:"alg"`
}

// AgentIDPJWKS is returned by GET /.well-known/agentid-jwks.
type AgentIDPJWKS struct {
	Keys []AgentIDPJWK `json:"keys"`
}

// ExchangeAgentTokenReq exchanges an Ed25519 signature over
// "{agent_id}|{kid}|{audience}|{timestamp}|{nonce}" for a short-lived Agent JWT.
type ExchangeAgentTokenReq struct {
	AgentID   string `json:"agent_id" binding:"required"`
	Kid       string `json:"kid" binding:"required"`
	Audience  string `json:"audience" binding:"required"`
	Timestamp int64  `json:"timestamp" binding:"required"`
	Nonce     string `json:"nonce" binding:"required"`
	Signature string `json:"signature" binding:"required"`
}

// ExchangeAgentTokenResp returns the minted short-lived EdDSA Agent JWT.
type ExchangeAgentTokenResp struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresIn   int       `json:"expires_in"`
	ExpiresAt   time.Time `json:"expires_at"`
	JTI         string    `json:"jti"`
}

// AgentJWTClaims carries the verified external agent identity, owner binding, and the
// external agent public key ID (akid) plus immutable DB key record ID (akid_id) used to mint
// the token so revoking a key invalidates its tokens immediately even if the same kid is reused.
type AgentJWTClaims struct {
	OwnerUserUUID    string `json:"uid"`
	CurrentUser      string `json:"current_user,omitempty"`
	AgentKeyID       string `json:"akid"`
	AgentKeyRecordID int64  `json:"akid_id"`
	jwt.RegisteredClaims
}
