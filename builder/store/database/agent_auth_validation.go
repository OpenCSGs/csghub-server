package database

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
)

const (
	DefaultMaxExternalAgentIdentitiesPerUser = 50
	DefaultMaxPublicKeysPerAgent             = 5

	AgentIdentityTypeExternal = "external"

	AgentIdentityStatusActive   = "active"
	AgentIdentityStatusDisabled = "disabled"
	AgentIdentityStatusDeleted  = "deleted"

	AgentPublicKeyStatusActive  = "active"
	AgentPublicKeyStatusRevoked = "revoked"

	maxAgentAuthNameLen       = 128
	maxAgentPublicKeyKidLen   = 128
	maxAgentPublicKeyJWKBytes = 4096
	maxAgentDescriptionLen    = 500
	maxAgentTypeLen           = 64
)

var (
	ErrAgentAuthInvalidInput       = errors.New("invalid agent auth input")
	ErrAgentIdentityDeleted        = errors.New("agent identity has been deleted")
	ErrAgentExternalQuotaExceeded  = errors.New("external agent identity quota exceeded")
	ErrAgentPublicKeyQuotaExceeded = errors.New("agent public key quota exceeded")
	ErrAgentPublicKeyDuplicate     = errors.New("public key is already bound to an active agent")
	ErrAgentPublicKeyKidDuplicate  = errors.New("kid already exists for this agent")
	ErrAgentExternalNameDuplicate  = errors.New("agent name already exists for this user")
)

func containsControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key value") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "sqlstate=23505")
}

// lockAgentAuthOwnerTx serializes write transactions for one owner_user_uuid
// via a 64-bit PostgreSQL transaction-scoped advisory lock (automatically released on COMMIT/ROLLBACK).
func lockAgentAuthOwnerTx(ctx context.Context, tx bun.Tx, ownerUserUUID string) error {
	sum := sha256.Sum256([]byte("agent_auth_owner:" + ownerUserUUID))
	lockKey := int64(binary.BigEndian.Uint64(sum[:8]))
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", lockKey); err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "lock_agent_auth_owner"})
	}
	return nil
}

// AgentPublicKeyJWK stores the normalized public portion of an Ed25519 JWK (RFC 8037).
type AgentPublicKeyJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
}

// ParseAndNormalizeEd25519JWK validates a raw Ed25519 JWK object, rejects any private-key
// field ("d"), verifies the 32-byte base64url public key material, and returns both the
// canonical public JWK and its RFC 7638 SHA-256 JWK Thumbprint.
func ParseAndNormalizeEd25519JWK(raw json.RawMessage) (AgentPublicKeyJWK, string, error) {
	if len(raw) > maxAgentPublicKeyJWKBytes {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key exceeds %d bytes", ErrAgentAuthInvalidInput, maxAgentPublicKeyJWKBytes)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key is required", ErrAgentAuthInvalidInput)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key must be a valid JWK JSON object", ErrAgentAuthInvalidInput)
	}
	if _, hasPrivate := obj["d"]; hasPrivate {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key must not contain private key field \"d\"", ErrAgentAuthInvalidInput)
	}

	kty, err := decodeJWKStringField(obj, "kty")
	if err != nil {
		return AgentPublicKeyJWK{}, "", err
	}
	if kty != "OKP" {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key kty must be \"OKP\", got %q", ErrAgentAuthInvalidInput, kty)
	}
	crv, err := decodeJWKStringField(obj, "crv")
	if err != nil {
		return AgentPublicKeyJWK{}, "", err
	}
	if crv != "Ed25519" {
		return AgentPublicKeyJWK{}, "", fmt.Errorf("%w: public_key crv must be \"Ed25519\", got %q", ErrAgentAuthInvalidInput, crv)
	}
	x, err := decodeJWKStringField(obj, "x")
	if err != nil {
		return AgentPublicKeyJWK{}, "", err
	}
	canonicalX, err := validateEd25519PublicKeyX(x)
	if err != nil {
		return AgentPublicKeyJWK{}, "", err
	}

	normalized := AgentPublicKeyJWK{
		Kty: "OKP",
		Crv: "Ed25519",
		X:   canonicalX,
	}
	return normalized, ComputeEd25519JWKThumbprint(normalized), nil
}

func validateEd25519PublicKeyX(raw string) (string, error) {
	x := strings.TrimSpace(raw)
	if x == "" {
		return "", fmt.Errorf("%w: public_key.x is required", ErrAgentAuthInvalidInput)
	}
	if strings.Contains(x, "=") {
		return "", fmt.Errorf("%w: public_key x must be unpadded base64url", ErrAgentAuthInvalidInput)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(x)
	if err != nil {
		return "", fmt.Errorf("%w: public_key x is not valid base64url", ErrAgentAuthInvalidInput)
	}
	if len(decoded) != ed25519.PublicKeySize {
		return "", fmt.Errorf("%w: Ed25519 public_key x must decode to %d bytes, got %d", ErrAgentAuthInvalidInput, ed25519.PublicKeySize, len(decoded))
	}
	canonicalX := base64.RawURLEncoding.EncodeToString(decoded)
	if canonicalX != x {
		return "", fmt.Errorf("%w: public_key x must use canonical base64url encoding", ErrAgentAuthInvalidInput)
	}
	if !isValidEd25519PublicKeyPoint(decoded) {
		return "", fmt.Errorf("%w: public_key x is not a valid non-trivial Ed25519 curve point", ErrAgentAuthInvalidInput)
	}
	return canonicalX, nil
}

var (
	ed25519Prime = func() *big.Int {
		p := new(big.Int).Lsh(big.NewInt(1), 255)
		return p.Sub(p, big.NewInt(19))
	}()
	ed25519CurveD = func() *big.Int {
		// d = -121665 * inv(121666) mod p (RFC 8032 Section 5.1)
		num := big.NewInt(-121665)
		num.Mod(num, ed25519Prime)
		den := new(big.Int).ModInverse(big.NewInt(121666), ed25519Prime)
		return new(big.Int).Mod(new(big.Int).Mul(num, den), ed25519Prime)
	}()
	ed25519SmallOrderPoints = [][32]byte{
		// Order 1: (0, 1)
		{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		// Order 2: (0, -1)
		{0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
		// Order 4: (±sqrt(-1), 0)
		{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80},
		// Order 8 torsion points
		{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0x7a},
		{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0xfa},
		{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x05},
		{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x85},
	}
)

// isValidEd25519PublicKeyPoint verifies canonical RFC 8032 Section 5.1.3 encoding,
// curve membership on Edwards25519, and excludes small-order torsion points.
func isValidEd25519PublicKeyPoint(decoded []byte) bool {
	if len(decoded) != ed25519.PublicKeySize {
		return false
	}
	var raw [32]byte
	copy(raw[:], decoded)
	for _, small := range ed25519SmallOrderPoints {
		if raw == small {
			return false
		}
	}

	signBit := raw[31] >> 7
	var yBE [32]byte
	for i := 0; i < 32; i++ {
		yBE[31-i] = raw[i]
	}
	yBE[0] &= 0x7f

	y := new(big.Int).SetBytes(yBE[:])
	if y.Cmp(ed25519Prime) >= 0 {
		return false
	}

	y2 := new(big.Int).Mul(y, y)
	y2.Mod(y2, ed25519Prime)

	u := new(big.Int).Sub(y2, big.NewInt(1))
	u.Mod(u, ed25519Prime)

	v := new(big.Int).Mul(ed25519CurveD, y2)
	v.Add(v, big.NewInt(1))
	v.Mod(v, ed25519Prime)
	vInv := new(big.Int).ModInverse(v, ed25519Prime)
	if vInv == nil {
		return false
	}

	x2 := new(big.Int).Mul(u, vInv)
	x2.Mod(x2, ed25519Prime)
	if x2.Sign() == 0 {
		return signBit == 0
	}
	return new(big.Int).ModSqrt(x2, ed25519Prime) != nil
}

func decodeJWKStringField(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", fmt.Errorf("%w: public_key.%s is required", ErrAgentAuthInvalidInput, key)
	}
	var val string
	if err := json.Unmarshal(raw, &val); err != nil {
		return "", fmt.Errorf("%w: public_key.%s must be a string", ErrAgentAuthInvalidInput, key)
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return "", fmt.Errorf("%w: public_key.%s is required", ErrAgentAuthInvalidInput, key)
	}
	return val, nil
}

// ComputeEd25519JWKThumbprint computes the RFC 7638 SHA-256 JWK Thumbprint for an OKP Ed25519 key.
func ComputeEd25519JWKThumbprint(jwk AgentPublicKeyJWK) string {
	// RFC 7638 Section 3.2: members in lexicographical order with no whitespace.
	canonical := fmt.Sprintf(`{"crv":%q,"kty":%q,"x":%q}`, jwk.Crv, jwk.Kty, jwk.X)
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ValidateAgentPublicKeyKid normalizes and validates a URL-path-safe key ID, defaulting to fingerprint when empty.
func ValidateAgentPublicKeyKid(raw, defaultFingerprint string) (string, error) {
	kid := strings.TrimSpace(raw)
	if kid == "" {
		kid = strings.TrimSpace(defaultFingerprint)
	}
	if kid == "" {
		return "", fmt.Errorf("%w: kid is required", ErrAgentAuthInvalidInput)
	}
	if len(kid) > maxAgentPublicKeyKidLen {
		return "", fmt.Errorf("%w: kid exceeds %d bytes", ErrAgentAuthInvalidInput, maxAgentPublicKeyKidLen)
	}
	if kid == "." || strings.Contains(kid, "..") {
		return "", fmt.Errorf("%w: kid must not be \".\" or contain \"..\"", ErrAgentAuthInvalidInput)
	}
	for i := 0; i < len(kid); i++ {
		c := kid[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return "", fmt.Errorf("%w: kid contains invalid character", ErrAgentAuthInvalidInput)
		}
	}
	return kid, nil
}

// ValidateExternalAgentDescription validates an optional external agent description.
func ValidateExternalAgentDescription(raw string) (string, error) {
	desc := strings.TrimSpace(raw)
	if len(desc) > maxAgentDescriptionLen {
		return "", fmt.Errorf("%w: description exceeds %d bytes", ErrAgentAuthInvalidInput, maxAgentDescriptionLen)
	}
	for _, r := range desc {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return "", fmt.Errorf("%w: description contains control character", ErrAgentAuthInvalidInput)
		}
	}
	return desc, nil
}

// ValidateExternalAgentType validates an optional agent_type label on external identities.
func ValidateExternalAgentType(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if len(t) > maxAgentTypeLen {
		return "", fmt.Errorf("%w: agent_type exceeds %d bytes", ErrAgentAuthInvalidInput, maxAgentTypeLen)
	}
	if containsControlChar(t) {
		return "", fmt.Errorf("%w: agent_type contains control character", ErrAgentAuthInvalidInput)
	}
	return t, nil
}
