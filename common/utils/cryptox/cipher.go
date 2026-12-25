// Package cryptox provides shared encryption and keyed lookup helpers for secrets at rest.
//
// The package expects high-entropy master keys. Do not pass user passwords
// directly; derive password-based keys with a dedicated password KDF first.
package cryptox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// minMasterKeySize requires at least 256 bits of master key material for AES-256 key derivation.
	minMasterKeySize = 32
	// minSaltSize requires at least 128 bits of independent salt for HKDF-Extract.
	minSaltSize = 16
	// derivedKeySize is the AES-256 key size produced by HKDF-SHA256.
	derivedKeySize = 32
	// ciphertextVersionV1 identifies the first ciphertext format for AES-256-GCM.
	ciphertextVersionV1 = "v1"
	// ciphertextPrefixV1 prefixes encoded ciphertexts so future formats can coexist safely.
	ciphertextPrefixV1 = ciphertextVersionV1 + ":"
	// ciphertextVersionV2 identifies key-ID-tagged AES-256-GCM ciphertexts for rotation.
	ciphertextVersionV2 = "v2"
	// ciphertextPrefixV2 prefixes key-ID-tagged ciphertexts ("v2:<key_id>:<payload>").
	ciphertextPrefixV2 = ciphertextVersionV2 + ":"
	// maxKeyIDLength bounds embedded key IDs inside v2 ciphertext headers.
	maxKeyIDLength = 64
)

var (
	// ErrInvalidConfig indicates the cipher was configured with invalid keying material or state.
	ErrInvalidConfig = errors.New("invalid cryptox config")
	// ErrInvalidCiphertext indicates ciphertext decoding or authentication failed.
	ErrInvalidCiphertext = errors.New("invalid cryptox ciphertext")
	// ErrUnsupportedVersion indicates the ciphertext version is not supported by this package.
	ErrUnsupportedVersion = errors.New("unsupported cryptox ciphertext version")
	// ErrUnknownKeyID indicates a v2 ciphertext references a key ID absent from the key ring.
	ErrUnknownKeyID = errors.New("unknown cryptox key id")
)

// Config defines the minimum settings required to create a Cipher.
type Config struct {
	// MasterKey is high-entropy key material used as HKDF input keying material.
	MasterKey []byte
	// Salt is independent, non-secret HKDF salt; use a stable random value per application domain.
	Salt []byte
	// InfoPrefix namespaces derived keys for one application purpose, such as "agent/secret/".
	InfoPrefix string
}

// Cipher encrypts values with AES-256-GCM and computes keyed lookup hashes using HKDF-SHA256 keys.
//
// A Cipher is immutable after NewCipher returns, so it is safe for concurrent use by
// multiple goroutines. Calls derive scoped keys without sharing mutable state;
// encryption also allocates a fresh nonce and output buffer for each operation.
type Cipher struct {
	prk        []byte
	infoPrefix string
	random     io.Reader
}

// NewCipher creates a reusable cipher from high-entropy master key material and salt.
//
// It follows RFC 5869 HKDF by extracting a pseudorandom key once during initialization
// and expanding per scope during encryption and decryption. AES is provided by Go's
// standard library implementation of FIPS 197, and GCM uses the standard 96-bit nonce
// size from cipher.NewGCM as recommended by NIST SP 800-38D.
func NewCipher(cfg Config) (*Cipher, error) {
	if len(cfg.MasterKey) < minMasterKeySize {
		return nil, fmt.Errorf("%w: master key must be at least %d bytes", ErrInvalidConfig, minMasterKeySize)
	}
	if len(cfg.Salt) < minSaltSize {
		return nil, fmt.Errorf("%w: salt must be at least %d bytes", ErrInvalidConfig, minSaltSize)
	}

	masterKey := append([]byte(nil), cfg.MasterKey...)
	defer zeroBytes(masterKey)
	salt := append([]byte(nil), cfg.Salt...)

	prk, err := extractHKDF(masterKey, salt)
	if err != nil {
		return nil, fmt.Errorf("%w: extract pseudorandom key: %v", ErrInvalidConfig, err)
	}

	return &Cipher{
		prk:        prk,
		infoPrefix: cfg.InfoPrefix,
		random:     rand.Reader,
	}, nil
}

// Encrypt encrypts plaintext bytes for scope and returns a versioned encoded ciphertext.
//
// scope is a variadic list of context parts that participate in key derivation; the same
// parts, in the same order, must be supplied to Decrypt. Parts are joined unambiguously
// inside the package, so callers pass identifiers directly without pre-joining them.
func (c *Cipher) Encrypt(plaintext []byte, scope ...string) (string, error) {
	return c.encryptVersioned(plaintext, ciphertextVersionV1, "", scope)
}

func (c *Cipher) encryptVersioned(plaintext []byte, version, keyID string, scope []string) (string, error) {
	key, err := c.deriveKeyForVersion(version, keyID, scope)
	if err != nil {
		return "", err
	}
	defer zeroBytes(key)

	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(c.randomReader(), nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}

	header := versionHeader(version, keyID)
	sealed := gcm.Seal(nil, nonce, plaintext, []byte(header))
	payload := make([]byte, 0, len(nonce)+len(sealed))
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)

	return header + ":" + base64.RawURLEncoding.EncodeToString(payload), nil
}

// Decrypt decrypts a versioned encoded ciphertext for scope.
//
// scope must match the parts passed to Encrypt exactly, in the same order; otherwise key
// derivation yields a different key and authentication fails.
func (c *Cipher) Decrypt(encodedCiphertext string, scope ...string) ([]byte, error) {
	if !strings.HasPrefix(encodedCiphertext, ciphertextPrefixV1) {
		return nil, fmt.Errorf("%w: expected %s prefix", ErrUnsupportedVersion, ciphertextPrefixV1)
	}

	payload := strings.TrimPrefix(encodedCiphertext, ciphertextPrefixV1)
	data, err := decodePayload(payload)
	if err != nil {
		return nil, err
	}

	return c.decryptRaw(data, ciphertextVersionV1, "", scope)
}

func decodePayload(payload string) ([]byte, error) {
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode: %v", ErrInvalidCiphertext, err)
	}
	return data, nil
}

func (c *Cipher) decryptRaw(data []byte, version, keyID string, scope []string) ([]byte, error) {
	key, err := c.deriveKeyForVersion(version, keyID, scope)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(key)

	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize+gcm.Overhead() {
		return nil, fmt.Errorf("%w: ciphertext too short", ErrInvalidCiphertext)
	}

	nonce := data[:nonceSize]
	sealed := data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, sealed, []byte(versionHeader(version, keyID)))
	if err != nil {
		return nil, fmt.Errorf("%w: gcm open: %v", ErrInvalidCiphertext, err)
	}
	return plaintext, nil
}

func versionHeader(version, keyID string) string {
	if version == ciphertextVersionV2 {
		return ciphertextPrefixV2 + keyID
	}
	return version
}

// EncryptString encrypts plaintext for scope and returns a versioned encoded ciphertext.
func (c *Cipher) EncryptString(plaintext string, scope ...string) (string, error) {
	return c.Encrypt([]byte(plaintext), scope...)
}

// DecryptString decrypts a versioned encoded ciphertext for scope and returns plaintext as a string.
func (c *Cipher) DecryptString(encodedCiphertext string, scope ...string) (string, error) {
	plaintext, err := c.Decrypt(encodedCiphertext, scope...)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// buildScope joins scope parts into a stable, length-prefixed context string.
//
// The length prefix makes the encoding unambiguous: ("ab","c") and ("a","bc") produce
// different results, so distinct part lists can never collide onto the same derived key.
func buildScope(parts ...string) string {
	if len(parts) == 0 {
		return ""
	}

	var builder strings.Builder
	for _, part := range parts {
		builder.WriteString(strconv.Itoa(len(part)))
		builder.WriteByte(':')
		builder.WriteString(part)
		builder.WriteByte(';')
	}
	return builder.String()
}

// deriveKey expands the initialized HKDF pseudorandom key into one 256-bit key for scope.
func (c *Cipher) deriveKey(scope []string) ([]byte, error) {
	return c.deriveKeyForVersion(ciphertextVersionV1, "", scope)
}

func (c *Cipher) deriveKeyForVersion(version, keyID string, scope []string) ([]byte, error) {
	if c == nil || len(c.prk) == 0 {
		return nil, fmt.Errorf("%w: cipher is not initialized", ErrInvalidConfig)
	}

	var info string
	if version == ciphertextVersionV2 {
		info = buildInfoV2(c.infoPrefix, keyID, scope)
	} else {
		info = buildInfo(c.infoPrefix, scope)
	}
	key, err := expandHKDF(c.prk, info, derivedKeySize)
	if err != nil {
		return nil, fmt.Errorf("%w: expand scoped key: %v", ErrInvalidConfig, err)
	}
	return key, nil
}

// randomReader returns the configured random source and falls back to crypto/rand.
func (c *Cipher) randomReader() io.Reader {
	if c == nil || c.random == nil {
		return rand.Reader
	}
	return c.random
}

// buildInfo creates a domain-separated HKDF info string for one cipher and scope.
//
// The fixed leading parts bind every derived key to this package, ciphertext version, and
// the cipher's InfoPrefix; the caller-supplied scope parts follow as additional context.
func buildInfo(infoPrefix string, scope []string) string {
	parts := make([]string, 0, len(scope)+3)
	parts = append(parts, "cryptox", ciphertextVersionV1, infoPrefix)
	parts = append(parts, scope...)
	return buildScope(parts...)
}

func buildInfoV2(infoPrefix, keyID string, scope []string) string {
	parts := make([]string, 0, len(scope)+4)
	parts = append(parts, "cryptox", ciphertextVersionV2, keyID, infoPrefix)
	parts = append(parts, scope...)
	return buildScope(parts...)
}

// extractHKDF extracts an RFC 5869 pseudorandom key with SHA-256.
func extractHKDF(masterKey, salt []byte) ([]byte, error) {
	return hkdf.Extract(sha256.New, masterKey, salt)
}

// expandHKDF expands an RFC 5869 pseudorandom key with SHA-256.
func expandHKDF(prk []byte, info string, keyLength int) ([]byte, error) {
	return hkdf.Expand(sha256.New, prk, info, keyLength)
}

// newGCM creates an AES-GCM AEAD from a derived AES key.
func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: aes new cipher: %v", ErrInvalidConfig, err)
	}
	return newGCMFromBlock(block)
}

// newGCMFromBlock creates a GCM AEAD from a block cipher.
func newGCMFromBlock(block cipher.Block) (cipher.AEAD, error) {
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: new gcm: %v", ErrInvalidConfig, err)
	}
	return gcm, nil
}

// zeroBytes overwrites a byte slice in place after temporary secret use.
func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

// MaskCredential returns a display-only value. Short credentials are fully hidden;
// longer values retain only their first and last two Unicode characters.
func MaskCredential(value string) string {
	if value == "" {
		return ""
	}
	chars := []rune(value)
	if len(chars) <= 4 {
		return "********"
	}
	return string(chars[:2]) + "********" + string(chars[len(chars)-2:])
}

// LookupHash computes a stable HMAC-SHA256 index using a purpose-separated key.
// RFC 5869 HKDF derivation separates it from encryption, including for equal scopes.
// Do not include user identifiers in scope when cross-user equality is required.
func (c *Cipher) LookupHash(plaintext string, scope ...string) (string, error) {
	key, err := c.deriveKey(append([]string{"hmac-sha256-index/v1"}, scope...))
	if err != nil {
		return "", err
	}
	defer zeroBytes(key)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(plaintext))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// Zero overwrites the extracted pseudorandom key in memory and disables subsequent use.
func (c *Cipher) Zero() {
	if c == nil {
		return
	}
	zeroBytes(c.prk)
	c.prk = nil
}

// KeyRingConfig configures a multi-key KeyRing sharing one Salt and InfoPrefix for seamless key rotation.
type KeyRingConfig struct {
	// ActiveKeyID identifies the key used for all new Encrypt operations.
	ActiveKeyID string
	// Keys maps each key ID to high-entropy master key bytes (must include ActiveKeyID).
	Keys map[string][]byte
	// OrderedIDs optionally specifies deterministic fallback order for decrypting legacy v1 ciphertexts.
	OrderedIDs []string
	// Salt is independent, non-secret HKDF salt shared across key versions in one domain.
	Salt []byte
	// InfoPrefix namespaces derived keys for one application purpose.
	InfoPrefix string
}

// DecryptMetadata describes which format and key decrypted a ciphertext, supporting rotation observability.
type DecryptMetadata struct {
	Version      string
	KeyID        string
	IsActiveKey  bool
	NeedsUpgrade bool
}

// KeyRing encrypts with an active key using v2:<key_id>:<payload> envelopes and decrypts
// both v2:<key_id> ciphertexts and legacy v1 ciphertexts across all configured keys.
type KeyRing struct {
	activeID   string
	active     *Cipher
	ciphers    map[string]*Cipher
	orderedIDs []string
}

// NewKeyRing validates key IDs and constructs an immutable multi-key KeyRing.
func NewKeyRing(cfg KeyRingConfig) (*KeyRing, error) {
	activeID := strings.TrimSpace(cfg.ActiveKeyID)
	if err := ValidateKeyID(activeID); err != nil {
		return nil, err
	}
	if len(cfg.Keys) == 0 {
		return nil, fmt.Errorf("%w: key ring must contain at least one key", ErrInvalidConfig)
	}

	ciphers := make(map[string]*Cipher, len(cfg.Keys))
	cleanup := func() {
		for _, c := range ciphers {
			c.Zero()
		}
	}
	for rawID, masterKey := range cfg.Keys {
		id := strings.TrimSpace(rawID)
		if err := ValidateKeyID(id); err != nil {
			cleanup()
			return nil, err
		}
		if _, dup := ciphers[id]; dup {
			cleanup()
			return nil, fmt.Errorf("%w: duplicate key id", ErrInvalidConfig)
		}
		c, err := NewCipher(Config{
			MasterKey:  masterKey,
			Salt:       cfg.Salt,
			InfoPrefix: cfg.InfoPrefix,
		})
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("invalid key entry: %w", err)
		}
		ciphers[id] = c
	}

	active, ok := ciphers[activeID]
	if !ok {
		cleanup()
		return nil, fmt.Errorf("%w: active key id not found in keys", ErrInvalidConfig)
	}

	orderedIDs := normalizeOrderedKeyIDs(activeID, cfg.OrderedIDs, ciphers)
	return &KeyRing{
		activeID:   activeID,
		active:     active,
		ciphers:    ciphers,
		orderedIDs: orderedIDs,
	}, nil
}

// ActiveKeyID returns the key identifier used for new encryptions.
func (r *KeyRing) ActiveKeyID() string {
	if r == nil {
		return ""
	}
	return r.activeID
}

// Zero overwrites all extracted pseudorandom keys in the ring and disables subsequent use.
func (r *KeyRing) Zero() {
	if r == nil {
		return
	}
	for _, c := range r.ciphers {
		c.Zero()
	}
	r.activeID = ""
	r.active = nil
	r.ciphers = nil
	r.orderedIDs = nil
}

// ActiveCiphertextPrefix returns the v2 prefix ("v2:<active_key_id>:") written by Encrypt.
func (r *KeyRing) ActiveCiphertextPrefix() string {
	if r == nil || r.activeID == "" {
		return ""
	}
	return ciphertextPrefixV2 + r.activeID + ":"
}

// IsActiveCiphertext reports whether encodedCiphertext was encrypted using the active key's v2 format.
func (r *KeyRing) IsActiveCiphertext(encodedCiphertext string) bool {
	prefix := r.ActiveCiphertextPrefix()
	return prefix != "" && strings.HasPrefix(encodedCiphertext, prefix)
}

// CipherByID returns the underlying Cipher for a configured key ID.
func (r *KeyRing) CipherByID(keyID string) (*Cipher, bool) {
	if r == nil {
		return nil, false
	}
	c, ok := r.ciphers[keyID]
	return c, ok
}

// Encrypt encrypts plaintext bytes with the active key and returns a v2:<key_id>:<payload> ciphertext.
func (r *KeyRing) Encrypt(plaintext []byte, scope ...string) (string, error) {
	if r == nil || r.active == nil || r.activeID == "" {
		return "", fmt.Errorf("%w: key ring is not initialized", ErrInvalidConfig)
	}
	return r.active.encryptVersioned(plaintext, ciphertextVersionV2, r.activeID, scope)
}

// EncryptString encrypts plaintext with the active key and returns a v2:<key_id>:<payload> ciphertext.
func (r *KeyRing) EncryptString(plaintext string, scope ...string) (string, error) {
	return r.Encrypt([]byte(plaintext), scope...)
}

// Decrypt decrypts either a v2:<key_id> ciphertext or a legacy v1 ciphertext for scope.
func (r *KeyRing) Decrypt(encodedCiphertext string, scope ...string) ([]byte, error) {
	plaintext, _, err := r.DecryptWithMetadata(encodedCiphertext, scope...)
	return plaintext, err
}

// DecryptString decrypts either a v2:<key_id> ciphertext or a legacy v1 ciphertext as a string.
func (r *KeyRing) DecryptString(encodedCiphertext string, scope ...string) (string, error) {
	plaintext, _, err := r.DecryptWithMetadata(encodedCiphertext, scope...)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// DecryptWithMetadata decrypts a v2 or legacy v1 ciphertext and reports which key version matched.
func (r *KeyRing) DecryptWithMetadata(encodedCiphertext string, scope ...string) ([]byte, DecryptMetadata, error) {
	if r == nil || r.active == nil || len(r.ciphers) == 0 {
		return nil, DecryptMetadata{}, fmt.Errorf("%w: key ring is not initialized", ErrInvalidConfig)
	}

	if strings.HasPrefix(encodedCiphertext, ciphertextPrefixV2) {
		return r.decryptV2(strings.TrimPrefix(encodedCiphertext, ciphertextPrefixV2), scope)
	}
	if strings.HasPrefix(encodedCiphertext, ciphertextPrefixV1) {
		return r.decryptLegacyV1(strings.TrimPrefix(encodedCiphertext, ciphertextPrefixV1), scope)
	}
	return nil, DecryptMetadata{}, fmt.Errorf("%w: expected %s or %s prefix", ErrUnsupportedVersion, ciphertextPrefixV2, ciphertextPrefixV1)
}

// LookupHash computes the active key's keyed lookup hash for plaintext and scope.
func (r *KeyRing) LookupHash(plaintext string, scope ...string) (string, error) {
	if r == nil || r.active == nil {
		return "", fmt.Errorf("%w: key ring is not initialized", ErrInvalidConfig)
	}
	return r.active.LookupHash(plaintext, scope...)
}

// LookupHashes computes deterministic keyed lookup hashes across all keys in the key ring, active key first.
func (r *KeyRing) LookupHashes(plaintext string, scope ...string) ([]string, error) {
	if r == nil || r.active == nil || len(r.orderedIDs) == 0 {
		return nil, fmt.Errorf("%w: key ring is not initialized", ErrInvalidConfig)
	}
	hashes := make([]string, 0, len(r.orderedIDs))
	seen := make(map[string]struct{}, len(r.orderedIDs))
	for _, id := range r.orderedIDs {
		h, err := r.ciphers[id].LookupHash(plaintext, scope...)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		hashes = append(hashes, h)
	}
	return hashes, nil
}

func (r *KeyRing) decryptV2(body string, scope []string) ([]byte, DecryptMetadata, error) {
	keyID, payload, ok := strings.Cut(body, ":")
	if !ok || keyID == "" || ValidateKeyID(keyID) != nil {
		return nil, DecryptMetadata{}, fmt.Errorf("%w: malformed v2 header", ErrInvalidCiphertext)
	}
	c, exists := r.ciphers[keyID]
	if !exists {
		return nil, DecryptMetadata{}, fmt.Errorf("%w: %s", ErrUnknownKeyID, keyID)
	}
	data, err := decodePayload(payload)
	if err != nil {
		return nil, DecryptMetadata{}, err
	}
	plaintext, err := c.decryptRaw(data, ciphertextVersionV2, keyID, scope)
	if err != nil {
		return nil, DecryptMetadata{}, err
	}
	isActive := keyID == r.activeID
	return plaintext, DecryptMetadata{
		Version:      ciphertextVersionV2,
		KeyID:        keyID,
		IsActiveKey:  isActive,
		NeedsUpgrade: !isActive,
	}, nil
}

func (r *KeyRing) decryptLegacyV1(payload string, scope []string) ([]byte, DecryptMetadata, error) {
	data, err := decodePayload(payload)
	if err != nil {
		return nil, DecryptMetadata{}, err
	}
	var lastErr error
	for _, id := range r.orderedIDs {
		plaintext, decErr := r.ciphers[id].decryptRaw(data, ciphertextVersionV1, "", scope)
		if decErr == nil {
			return plaintext, DecryptMetadata{
				Version:      ciphertextVersionV1,
				KeyID:        id,
				IsActiveKey:  id == r.activeID,
				NeedsUpgrade: true,
			}, nil
		}
		lastErr = decErr
	}
	if lastErr == nil {
		lastErr = ErrInvalidCiphertext
	}
	return nil, DecryptMetadata{}, lastErr
}

// ValidateKeyID ensures a key identifier is safe to embed in v2 ciphertext headers.
func ValidateKeyID(id string) error {
	if id == "" || len(id) > maxKeyIDLength {
		return fmt.Errorf("%w: key id must be 1..%d ASCII characters", ErrInvalidConfig, maxKeyIDLength)
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		valid := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == '.'
		if !valid {
			return fmt.Errorf("%w: key id contains unsupported characters (allowed: ASCII letters, digits, '-', '_', '.')", ErrInvalidConfig)
		}
	}
	return nil
}

// LogThrottle atomically rate-limits repeated diagnostic warnings per key.
type LogThrottle struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// Allow reports whether key may emit a log now and records the timestamp atomically.
func (t *LogThrottle) Allow(key string, interval time.Duration) bool {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		t.last = make(map[string]time.Time)
	}
	if prev, ok := t.last[key]; ok && now.Sub(prev) < interval {
		return false
	}
	t.last[key] = now
	return true
}

func normalizeOrderedKeyIDs(activeID string, preferred []string, ciphers map[string]*Cipher) []string {
	ordered := make([]string, 0, len(ciphers))
	seen := make(map[string]struct{}, len(ciphers))
	appendIfKnown := func(raw string) {
		id := strings.TrimSpace(raw)
		if _, ok := ciphers[id]; !ok {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ordered = append(ordered, id)
	}

	appendIfKnown(activeID)
	for _, id := range preferred {
		appendIfKnown(id)
	}

	remaining := make([]string, 0, len(ciphers)-len(ordered))
	for id := range ciphers {
		if _, dup := seen[id]; !dup {
			remaining = append(remaining, id)
		}
	}
	slices.Sort(remaining)
	return append(ordered, remaining...)
}
