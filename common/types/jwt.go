package types

import (
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type CreateJWTReq struct {
	UUID          string   `json:"uuid" binding:"required"`
	OldToken      string   `json:"old_token,omitempty"`
	Organizations []string `json:"-"`
	AuthType      string   `json:"-"`
	IPAddress     string   `json:"-"`
}

type RefreshJWTReq struct {
	UUID     string `json:"uuid" binding:"required"`
	OldToken string `json:"old_token" binding:"required"`
}

type VerifyJWTReq struct {
	Token string `json:"token" binding:"required"`
}

type CreateJWTResp struct {
	ExpireAt time.Time `json:"expire_at"`
	Token    string    `json:"token"`
}

type JWTClaims struct {
	UUID        string `json:"uuid"`
	CurrentUser string `json:"current_user"`
	Nonce       string `json:"nonce,omitempty"`
	jwt.RegisteredClaims
}

// IssuedAtUnix keeps older credentials without iat strictly behind any account cutoff.
func (c JWTClaims) IssuedAtUnix() int64 {
	if c.IssuedAt == nil {
		return 0
	}
	return c.IssuedAt.Unix()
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

// CustomUIAgentJWTAudience separates scoped Custom Agent UI tokens from ordinary login tokens.
const CustomUIAgentJWTAudience = "custom_ui_agent"

// CustomUIAgentJWTClaims uses sub instead of uuid and binds the token to a single AgentContentID
// so ordinary login JWT parsers reject it and only matching agent/sandbox routes accept it.
type CustomUIAgentJWTClaims struct {
	Username       string `json:"username"`
	AgentContentID string `json:"agent_content_id"`
	jwt.RegisteredClaims
}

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

const (
	// OAuthAccessJWTAudience separates OAuth 2.1 access tokens from ordinary Web login JWTs.
	OAuthAccessJWTAudience = "oauth_access"
	// OAuthAccessJWTTyp follows RFC 9068 section 2.1 explicit typing for JWT access tokens.
	OAuthAccessJWTTyp = "at+jwt"
	// OAuthFlowJWTAudience isolates signed authorization flow tokens from access tokens.
	OAuthFlowJWTAudience = "oauth_flow"
	// OAuthFlowJWTTyp explicitly types signed authorization flow tokens per RFC 8725 section 3.11.
	OAuthFlowJWTTyp = "oauth-flow+jwt"

	OAuthHKDFInfoAccessJWT = "csghub-oauth-access-jwt"
	OAuthHKDFInfoFlowToken = "csghub-oauth-flow-token"
	OAuthHKDFInfoIdempKey  = "csghub-oauth-refresh-idemp"

	OAuthClientTypePublic       = "public"
	OAuthClientTypeConfidential = "confidential"

	OAuthSessionStatusActive  = "active"
	OAuthSessionStatusRevoked = "revoked"

	OAuthRefreshTokenStatusActive  = "active"
	OAuthRefreshTokenStatusRotated = "rotated"
	OAuthRefreshTokenStatusRevoked = "revoked"

	OAuthDefaultScope = "*"

	// Shared cross-service Redis cache keys and tombstone TTL for OAuth 2.1 access tokens/sessions.
	OAuthSessionActiveKeyPrefix = "oauth:session:active:"
	OAuthATRevokedKeyPrefix     = "oauth:at:revoked:"
	OAuthRevokedCacheTTL        = 5 * time.Minute
)

// DeriveOAuthSubkey derives a 32-byte domain-separated subkey using HKDF-SHA256.
func DeriveOAuthSubkey(masterKey, info string, salt []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(masterKey)
	if trimmed == "" {
		return nil, fmt.Errorf("oauth signing key is empty")
	}
	return hkdf.Key(sha256.New, []byte(trimmed), salt, info, 32)
}

// OAuthAccessJWTClaims follows RFC 9068 with immutable sub (user_uuid), sid (session_id),
// and auth_time anchored to oauth_sessions.created_at so refresh never bypasses global revocation.
type OAuthAccessJWTClaims struct {
	SessionID string `json:"sid"`
	ClientID  string `json:"client_id"`
	Username  string `json:"username"`
	Scope     string `json:"scope"`
	AuthTime  int64  `json:"auth_time"`
	jwt.RegisteredClaims
}

// OAuthFlowJWTClaims carries validated authorization parameters from /authorize to Portal consent
// without writing unauthenticated state to Redis. It deliberately omits sub and uuid.
type OAuthFlowJWTClaims struct {
	ClientID            string `json:"client_id"`
	ClientName          string `json:"client_name"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state,omitempty"`
	Scope               string `json:"scope"`
	Resource            string `json:"resource,omitempty"`
	jwt.RegisteredClaims
}

type OAuthMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	ScopesSupported                            []string `json:"scopes_supported"`
}

type OAuthAuthorizeReq struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	State               string
	Scope               string
	Resource            string
}

type OAuthAuthorizeResult struct {
	RedirectURL string
}

type OAuthAuthorizeContextResp struct {
	ClientID       string   `json:"client_id"`
	ClientName     string   `json:"client_name"`
	RedirectOrigin string   `json:"redirect_origin"`
	Scopes         []string `json:"scopes"`
	ExpiresIn      int64    `json:"expires_in"`
}

type OAuthAuthorizeDecisionReq struct {
	FlowToken string `json:"flow_token" binding:"required"`
	Approved  bool   `json:"approved"`
}

type OAuthAuthorizeDecisionResp struct {
	RedirectURL string `json:"redirect_url"`
}

// OAuthClientAuth carries client authentication material parsed from Basic Auth or form body.
type OAuthClientAuth struct {
	ClientID              string
	ClientSecret          string
	UsedBasicAuth         bool
	UsedBodyAuth          bool
	BasicAuthInvalid      bool
	BasicAuthClientID     string
	BasicAuthClientSecret string
}

type OAuthTokenReq struct {
	GrantType    string
	Code         string
	RedirectURI  string
	CodeVerifier string
	RefreshToken string
	Scope        string
	OAuthClientAuth
}

type OAuthTokenResp struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

type OAuthRevokeReq struct {
	Token         string
	TokenTypeHint string
	OAuthClientAuth
}

type OAuthSessionVerifyReq struct {
	SessionID string `json:"session_id" binding:"required"`
}

type OAuthSessionVerifyResp struct {
	Active    bool   `json:"active"`
	SessionID string `json:"session_id"`
	UserUUID  string `json:"user_uuid,omitempty"`
}

type OAuthErrorResp struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

type OAuthClientItem struct {
	ID            int64     `json:"id"`
	ClientID      string    `json:"client_id"`
	Name          string    `json:"name"`
	ClientType    string    `json:"client_type"`
	RedirectURIs  []string  `json:"redirect_uris"`
	AllowedScopes []string  `json:"allowed_scopes"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type AdminListOAuthClientsResp struct {
	Items []OAuthClientItem `json:"items"`
	Total int               `json:"total"`
}

type AdminCreateOAuthClientReq struct {
	ClientID      string   `json:"client_id"`
	Name          string   `json:"name" binding:"required"`
	ClientType    string   `json:"client_type" binding:"required"`
	RedirectURIs  []string `json:"redirect_uris" binding:"required"`
	AllowedScopes []string `json:"allowed_scopes"`
	IsActive      *bool    `json:"is_active"`
}

type AdminCreateOAuthClientResp struct {
	Client       OAuthClientItem `json:"client"`
	ClientSecret string          `json:"client_secret,omitempty"`
}

type AdminUpdateOAuthClientReq struct {
	Name          string   `json:"name" binding:"required"`
	RedirectURIs  []string `json:"redirect_uris" binding:"required"`
	AllowedScopes []string `json:"allowed_scopes"`
	IsActive      bool     `json:"is_active"`
}

type AdminRotateOAuthClientSecretResp struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}
