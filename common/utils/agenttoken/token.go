package agenttoken

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	Issuer     = "csghub-user"
	Audience   = "agent-access"
	HeaderType = "agent+jwt"
	TokenUse   = "agent_access"
	ClientID   = "csghub-agent-substrate"
	KeyInfo    = "csghub-agent-token-v1"
	DefaultTTL = 15 * time.Minute
	MinTTL     = time.Second
	MaxTTL     = time.Hour
)

const (
	derivedKeyLength = 32
	signingAlg       = "HS256"
)

// ErrInvalidToken is wrapped by every Parse failure.
var ErrInvalidToken = errors.New("invalid agent token")

// Claims carries the identity and authorization context of an agent access token.
type Claims struct {
	Username  string `json:"username"`
	NSUUID    string `json:"ns_uuid"`
	AuthTime  int64  `json:"auth_time"`
	ClientID  string `json:"client_id"`
	ActorUID  string `json:"actor_uid"`
	ActorName string `json:"actor_name"`
	Atespace  string `json:"atespace"`
	AgentName string `json:"agent_name,omitempty"`
	TokenUse  string `json:"token_use"`
	jwt.RegisteredClaims
}

// DeriveKey derives a 32-byte HS256 signing key from signingKey using HKDF-SHA256.
func DeriveKey(signingKey string) ([]byte, error) {
	signingKey = strings.TrimSpace(signingKey)
	if signingKey == "" {
		return nil, errors.New("agent token signing key is required")
	}
	if signingKey == "signing-key" {
		return nil, errors.New("agent token signing key must not use the public development default")
	}
	key, err := hkdf.Key(sha256.New, []byte(signingKey), nil, KeyInfo, derivedKeyLength)
	if err != nil {
		return nil, fmt.Errorf("derive agent token signing key: %w", err)
	}
	return key, nil
}

// Sign signs claims as an HS256 JWT with the agent access token type.
func Sign(key []byte, claims Claims) (string, error) {
	if len(key) == 0 {
		return "", errors.New("agent token signing key is required")
	}
	if claims.TokenUse == "" {
		claims.TokenUse = TokenUse
	}
	if claims.ClientID == "" {
		claims.ClientID = ClientID
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["typ"] = HeaderType
	signed, err := token.SignedString(key)
	if err != nil {
		return "", fmt.Errorf("sign agent token: %w", err)
	}
	return signed, nil
}

// Parse validates an agent access token and returns its claims.
func Parse(key []byte, tokenString string) (*Claims, error) {
	if len(key) == 0 {
		return nil, invalidToken("signing key is required")
	}
	claims := &Claims{}
	parsed, err := jwt.ParseWithClaims(tokenString, claims, func(tok *jwt.Token) (any, error) {
		if tok.Method == nil || tok.Method.Alg() != signingAlg {
			return nil, fmt.Errorf("unexpected signing method %q", tokenAlg(tok))
		}
		if alg, _ := tok.Header["alg"].(string); alg != signingAlg {
			return nil, fmt.Errorf("unexpected header alg %q", alg)
		}
		if typ, _ := tok.Header["typ"].(string); typ != HeaderType {
			return nil, fmt.Errorf("unexpected header typ %q", typ)
		}
		return key, nil
	},
		jwt.WithValidMethods([]string{signingAlg}),
		jwt.WithIssuer(Issuer),
		jwt.WithAudience(Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithStrictDecoding(),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	if parsed == nil || !parsed.Valid {
		return nil, invalidToken("token is not valid")
	}
	if err := validateClaims(claims); err != nil {
		return nil, err
	}
	return claims, nil
}

// IsAgentAccessToken reports whether the unverified JWT header identifies an HS256
// agent access token. It performs routing detection only and verifies neither the
// signature nor the claims.
func IsAgentAccessToken(tokenString string) bool {
	if strings.Count(tokenString, ".") != 2 {
		return false
	}
	dot := strings.IndexByte(tokenString, '.')
	if dot <= 0 {
		return false
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(tokenString[:dot])
	if err != nil {
		return false
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return false
	}
	return header.Alg == signingAlg && header.Typ == HeaderType
}

func validateClaims(claims *Claims) error {
	if claims.TokenUse != TokenUse {
		return invalidToken("unexpected token_use %q", claims.TokenUse)
	}
	if claims.ClientID != ClientID {
		return invalidToken("unexpected client_id %q", claims.ClientID)
	}
	if claims.Subject == "" {
		return invalidToken("missing subject")
	}
	if claims.ID == "" {
		return invalidToken("missing jti")
	}
	if claims.Username == "" {
		return invalidToken("missing username")
	}
	if claims.NSUUID == "" {
		return invalidToken("missing ns_uuid")
	}
	if claims.AuthTime <= 0 {
		return invalidToken("invalid auth_time")
	}
	if claims.ActorUID == "" {
		return invalidToken("missing actor_uid")
	}
	if claims.ActorName == "" {
		return invalidToken("missing actor_name")
	}
	if claims.Atespace == "" {
		return invalidToken("missing atespace")
	}
	if claims.IssuedAt == nil {
		return invalidToken("missing iat")
	}
	if claims.ExpiresAt == nil {
		return invalidToken("missing exp")
	}
	if !claims.ExpiresAt.Time.After(claims.IssuedAt.Time) {
		return invalidToken("exp must be after iat")
	}
	if claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time) > MaxTTL {
		return invalidToken("exp-iat exceeds max ttl")
	}
	return nil
}

func invalidToken(format string, args ...any) error {
	reason := format
	if len(args) > 0 {
		reason = fmt.Sprintf(format, args...)
	}
	return fmt.Errorf("%w: %s", ErrInvalidToken, reason)
}

func tokenAlg(tok *jwt.Token) string {
	if tok == nil || tok.Method == nil {
		return ""
	}
	return tok.Method.Alg()
}
