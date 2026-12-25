package database

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

const (
	// CredentialSecretVersionLegacyAES identifies rows encrypted directly with raw AES-256-GCM and a separate nonce column.
	CredentialSecretVersionLegacyAES = 1
	// CredentialSecretVersionCryptox identifies rows encrypted by the shared cryptox KeyRing envelope.
	CredentialSecretVersionCryptox = 2
	// CredentialSecretLegacyKMSKeyPrefix prefixes historical local KMS key identifiers ("local-master-key-v1").
	CredentialSecretLegacyKMSKeyPrefix = "local-master-key-"
	// CredentialSecretCryptoxSalt is the fixed HKDF salt for agent credential secret encryption.
	CredentialSecretCryptoxSalt = "csghub/agent-credentials/storage/v1/salt"
	// CredentialSecretCryptoxInfoPrefix namespaces cryptox key derivation for agent credential secrets.
	CredentialSecretCryptoxInfoPrefix = "csghub/agent-credentials/storage/"
	// CredentialSecretCryptoxScope binds ciphertexts stored in credential_secrets.
	CredentialSecretCryptoxScope = "agent-credential-secret"
	// CredentialSecretCryptoxPlaceholderNonceSize matches the standard 96-bit AES-GCM nonce size.
	// Cryptox v2 embeds its real random nonce inside SecretCiphertext; writing a 12-byte
	// placeholder avoids a Go GCM panic if an unexpected rollback reads a v2 row with legacy v1 code.
	CredentialSecretCryptoxPlaceholderNonceSize = 12
)

// NewCredentialSecretPlaceholderNonce returns a 12-byte placeholder nonce for cryptox v2 rows.
func NewCredentialSecretPlaceholderNonce() []byte {
	return make([]byte, CredentialSecretCryptoxPlaceholderNonceSize)
}

// LegacyCredentialSecretKeySet holds 32-byte raw AES-256-GCM keys extracted from a
// CredentialKeyRing to decrypt historical secret_version=1 credential_secrets rows.
type LegacyCredentialSecretKeySet struct {
	orderedIDs []string
	keys       map[string][]byte
}

// NewLegacyCredentialSecretKeySet copies all 32-byte keys from keyRing in deterministic order.
func NewLegacyCredentialSecretKeySet(keyRing *config.CredentialKeyRing) *LegacyCredentialSecretKeySet {
	if keyRing == nil {
		return &LegacyCredentialSecretKeySet{}
	}
	set := &LegacyCredentialSecretKeySet{
		orderedIDs: make([]string, 0, len(keyRing.OrderedIDs)),
		keys:       make(map[string][]byte, len(keyRing.OrderedIDs)),
	}
	for _, id := range keyRing.OrderedIDs {
		if raw := keyRing.Keys[id]; len(raw) == 32 {
			set.keys[id] = append([]byte(nil), raw...)
			set.orderedIDs = append(set.orderedIDs, id)
		}
	}
	return set
}

// Decrypt decrypts a v1 raw AES-256-GCM credential_secrets row, trying the recorded
// kms_key_id first before falling back across ordered 32-byte keys.
func (s *LegacyCredentialSecretKeySet) Decrypt(kmsKeyID string, ciphertext, nonce []byte) ([]byte, string, error) {
	if s == nil || len(s.orderedIDs) == 0 {
		return nil, "", errors.New("no compatible 32-byte key configured to decrypt legacy credential secret")
	}
	preferred := strings.TrimPrefix(strings.TrimSpace(kmsKeyID), CredentialSecretLegacyKMSKeyPrefix)
	candidates := make([]string, 0, len(s.orderedIDs))
	if preferred != "" {
		if _, ok := s.keys[preferred]; ok {
			candidates = append(candidates, preferred)
		}
	}
	for _, id := range s.orderedIDs {
		if id != preferred {
			candidates = append(candidates, id)
		}
	}
	var lastErr error
	for _, keyID := range candidates {
		plain, err := openRawAESGCM(s.keys[keyID], ciphertext, nonce)
		if err == nil {
			return plain, keyID, nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

// Zero overwrites all copied legacy key material in memory.
func (s *LegacyCredentialSecretKeySet) Zero() {
	if s == nil {
		return
	}
	for _, k := range s.keys {
		clear(k)
	}
	s.keys = nil
	s.orderedIDs = nil
}

func openRawAESGCM(key, ciphertext, nonce []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("invalid legacy secret nonce length")
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}

type CredentialSecret struct {
	ID               int64  `bun:",pk,autoincrement" json:"id"`
	SecretCiphertext []byte `bun:",notnull" json:"secret_ciphertext"`
	SecretNonce      []byte `bun:",notnull" json:"secret_nonce"`
	SecretVersion    int    `bun:",notnull,default:1" json:"secret_version"`
	KMSKeyID         string `bun:",nullzero" json:"kms_key_id"`
	times
}

type CredentialSecretStore interface {
	Create(ctx context.Context, secret *CredentialSecret) (*CredentialSecret, error)
	FindByID(ctx context.Context, id int64) (*CredentialSecret, error)
	UpdateCipher(ctx context.Context, id int64, ciphertext []byte, nonce []byte, version int, kmsKeyID string) error
	Delete(ctx context.Context, id int64) error
}

type credentialSecretStoreImpl struct {
	db *DB
}

func NewCredentialSecretStore() CredentialSecretStore {
	return &credentialSecretStoreImpl{db: defaultDB}
}

func NewCredentialSecretStoreWithDB(db *DB) CredentialSecretStore {
	return &credentialSecretStoreImpl{db: db}
}

func (s *credentialSecretStoreImpl) Create(ctx context.Context, secret *CredentialSecret) (*CredentialSecret, error) {
	_, err := s.db.Operator.Core.NewInsert().Model(secret).Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return secret, nil
}

func (s *credentialSecretStoreImpl) FindByID(ctx context.Context, id int64) (*CredentialSecret, error) {
	var secret CredentialSecret
	err := s.db.Operator.Core.NewSelect().Model(&secret).Where("id = ?", id).Scan(ctx)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, errorx.ErrNotFound
		}
		return nil, errorx.HandleDBError(err, nil)
	}
	return &secret, nil
}

func (s *credentialSecretStoreImpl) UpdateCipher(ctx context.Context, id int64, ciphertext []byte, nonce []byte, version int, kmsKeyID string) error {
	_, err := s.db.Operator.Core.NewUpdate().
		Model((*CredentialSecret)(nil)).
		Set("secret_ciphertext = ?", ciphertext).
		Set("secret_nonce = ?", nonce).
		Set("secret_version = ?", version).
		Set("kms_key_id = ?", kmsKeyID).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("update credential secret failed: %w", errorx.HandleDBError(err, nil))
	}
	return nil
}

func (s *credentialSecretStoreImpl) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Operator.Core.NewDelete().Model((*CredentialSecret)(nil)).Where("id = ?", id).Exec(ctx)
	return errorx.HandleDBError(err, nil)
}
