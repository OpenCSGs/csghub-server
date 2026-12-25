package database

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

type times struct {
	CreatedAt time.Time `bun:",nullzero,notnull,skipupdate,default:current_timestamp" json:"created_at"`
	UpdatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

func (t *times) BeforeAppendModel(ctx context.Context, query schema.Query) error {
	switch query.(type) {
	case *bun.UpdateQuery:
		q := query.(*bun.UpdateQuery)
		m := q.GetModel().Value()
		//skip update for Repository, and related assets
		if _, ok := m.(*Repository); ok {
			return nil
		}
		if _, ok := m.(*Model); ok {
			return nil
		}
		if _, ok := m.(*Dataset); ok {
			return nil
		}
		if _, ok := m.(*Code); ok {
			return nil
		}
		if _, ok := m.(*Space); ok {
			return nil
		}
		t.UpdatedAt = time.Now()
	}

	return nil
}

func assertAffectedOneRow(result sql.Result, err error) error {
	return assertAffectedXRows(1, result, err)
}

func assertAffectedXRows(X int64, result sql.Result, err error) error {
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		err = fmt.Errorf("retrieving affected row count: %w", err)
		return err
	}
	if affected != X {
		err = fmt.Errorf("affected %d row(s), want %d", affected, X)
		return err
	}

	return nil
}

// credentialEncryptionVersion marks rows encrypted by the shared cryptox envelope.
const (
	credentialEncryptionVersion = 1
	// CredentialStorageSalt is the fixed HKDF salt shared across stored database credentials.
	CredentialStorageSalt = "csghub/credentials/storage/v1/salt"
	// CredentialStorageInfoPrefix namespaces cryptox key derivation for stored database credentials.
	CredentialStorageInfoPrefix = "csghub/credentials/storage/"
	// CredentialLookupPurpose domain-separates the bearer-token lookup HMAC key from AES keys.
	CredentialLookupPurpose = "csghub/credentials/lookup/v1"
	// CredentialPurposeAccessTokenPrefix prefixes per-kind scopes for access_tokens.token encryption.
	CredentialPurposeAccessTokenPrefix = "access-token/"
	// CredentialPurposeAPIKeyQuota scopes account_access_token_quota.api_key encryption.
	CredentialPurposeAPIKeyQuota = "api-key-quota"
	// CredentialPurposeUpstreamAPIKey scopes ai_gateway_upstreams.auth_header encryption.
	CredentialPurposeUpstreamAPIKey = "upstream-api-key"
	legacyKeyWarnInterval           = time.Minute
	sqlFixtureMasterKeyBase64       = "b3BlbmNzZy1jcmVkZW50aWFsLWRldi1rZXktMDAwMDE="
)

// credentialKeySet holds the domain-separated multi-key cipher and lookup keys for rotation.
type credentialKeySet struct {
	ring         *cryptox.KeyRing
	activeLookup []byte
	allLookups   [][]byte
}

var (
	// allowSQLFixtureMasterKeyInTests is strictly gated by testing.Testing() so recorded
	// SQL fixture tests across packages can run without ever permitting the leaked key in production.
	allowSQLFixtureMasterKeyInTests atomic.Bool

	// storageKeys initializes shared keys once per process, separately from FedAP scopes.
	storageKeys = sync.OnceValues(loadStorageKeys)

	// legacyCredentialLogThrottle atomically throttles repeated non-active key warnings per (purpose, version, key_id).
	legacyCredentialLogThrottle cryptox.LogThrottle
)

// EnableSQLFixtureMasterKeyForTest permits the recorded SQL fixture key during `go test` runs.
// Calling this outside `go test` panics immediately so production binaries can never bypass key checks.
func EnableSQLFixtureMasterKeyForTest() {
	if !testing.Testing() {
		panic("EnableSQLFixtureMasterKeyForTest may only be called under go test")
	}
	allowSQLFixtureMasterKeyInTests.Store(true)
}

func loadStorageKeys() (*credentialKeySet, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	ring, err := ResolveStorageKeyRing(cfg)
	if err != nil {
		return nil, fmt.Errorf("load credential master keyring: %w", err)
	}
	defer ring.Zero()
	return buildCredentialKeySet(ring)
}

// ResolveStorageKeyRing validates and decodes the configured storage credential
// master keyring, preserving single-key SQL fixture compatibility strictly under go test.
func ResolveStorageKeyRing(cfg *config.Config) (*config.CredentialKeyRing, error) {
	if testing.Testing() && allowSQLFixtureMasterKeyInTests.Load() &&
		strings.TrimSpace(cfg.Credential.MasterKeyBase64) == sqlFixtureMasterKeyBase64 &&
		len(cfg.Credential.PreviousMasterKeys) == 0 {
		decoded, err := base64.StdEncoding.DecodeString(sqlFixtureMasterKeyBase64)
		if err != nil {
			return nil, err
		}
		activeID := strings.TrimSpace(cfg.Credential.MasterKeyID)
		if activeID == "" {
			activeID = config.DefaultCredentialMasterKeyID
		}
		return &config.CredentialKeyRing{
			ActiveKeyID: activeID,
			ActiveKey:   decoded,
			Keys:        map[string][]byte{activeID: append([]byte(nil), decoded...)},
			OrderedIDs:  []string{activeID},
		}, nil
	}
	return cfg.Credential.MasterKeyRing()
}

func buildCredentialKeySet(ring *config.CredentialKeyRing) (*credentialKeySet, error) {
	cr, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: ring.ActiveKeyID,
		Keys:        ring.Keys,
		OrderedIDs:  ring.OrderedIDs,
		Salt:        []byte(CredentialStorageSalt),
		InfoPrefix:  CredentialStorageInfoPrefix,
	})
	if err != nil {
		return nil, err
	}

	// A separate HMAC purpose prevents reuse of an AES key as a lookup key.
	allLookups := make([][]byte, 0, len(ring.OrderedIDs))
	for _, id := range ring.OrderedIDs {
		allLookups = append(allLookups, DeriveCredentialLookupKey(ring.Keys[id]))
	}
	return &credentialKeySet{
		ring:         cr,
		activeLookup: allLookups[0],
		allLookups:   allLookups,
	}, nil
}

// DeriveCredentialLookupKey derives the domain-separated HMAC key for bearer token lookup hashes.
func DeriveCredentialLookupKey(master []byte) []byte {
	h := hmac.New(sha256.New, master)
	_, _ = h.Write([]byte(CredentialLookupPurpose))
	return h.Sum(nil)
}

// ComputeCredentialLookupDigest computes the deterministic hex lookup digest for a bearer token.
func ComputeCredentialLookupDigest(lookupKey []byte, value string) string {
	h := hmac.New(sha256.New, lookupKey)
	_, _ = h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}

// storageCipher exposes the immutable initialized key ring and active lookup key.
func storageCipher() (*cryptox.KeyRing, []byte, error) {
	keys, err := storageKeys()
	if err != nil {
		return nil, nil, err
	}
	return keys.ring, keys.activeLookup, nil
}

// CredentialLookupHash indexes an unchanged bearer credential under the active key without storing plaintext.
// The index is independent of its owner and app because authentication starts with only a token.
func CredentialLookupHash(value string) (string, error) {
	keys, err := storageKeys()
	if err != nil {
		return "", err
	}
	return ComputeCredentialLookupDigest(keys.activeLookup, value), nil
}

// CredentialLookupHashes returns deterministic candidate lookup digests for all configured keys (active first).
func CredentialLookupHashes(value string) ([]string, error) {
	keys, err := storageKeys()
	if err != nil {
		return nil, err
	}
	return keys.lookupHashes(value), nil
}

func (k *credentialKeySet) lookupHashes(value string) []string {
	digests := make([]string, 0, len(k.allLookups))
	seen := make(map[string]struct{}, len(k.allLookups))
	for _, lookupKey := range k.allLookups {
		digest := ComputeCredentialLookupDigest(lookupKey, value)
		if _, dup := seen[digest]; dup {
			continue
		}
		seen[digest] = struct{}{}
		digests = append(digests, digest)
	}
	return digests
}

// credentialLookupPredicate builds an equality predicate in single-key steady state
// and an IN predicate while previous rotation keys are configured.
// Plaintext tokens are never embedded into SQL queries because migration
// 20261020064423 encrypted all legacy credential_version = 0 rows.
func credentialLookupPredicate(alias string, digests []string) (string, []any) {
	if len(digests) == 1 {
		return fmt.Sprintf("%stoken_lookup_hash = ?", alias), []any{digests[0]}
	}
	return fmt.Sprintf("%stoken_lookup_hash IN (?)", alias), []any{bun.In(digests)}
}

// encryptStoredCredential encrypts a nonempty value under its purpose and stable owner scope.
func encryptStoredCredential(value, purpose string, scope ...string) (string, error) {
	if value == "" {
		return "", nil
	}
	keys, err := storageKeys()
	if err != nil {
		return "", err
	}
	return keys.encrypt(value, purpose, scope...)
}

func (k *credentialKeySet) encrypt(value, purpose string, scope ...string) (string, error) {
	if value == "" {
		return "", nil
	}
	return k.ring.EncryptString(value, append([]string{purpose}, scope...)...)
}

// decryptStoredCredential accepts legacy plaintext only on explicitly unversioned rows.
// Versioned rows fail closed on an unknown format, a wrong key, or authentication failure.
func decryptStoredCredential(value string, version int, purpose string, scope ...string) (string, error) {
	if version == 0 {
		return value, nil
	}
	if version != credentialEncryptionVersion {
		return "", fmt.Errorf("unsupported credential storage version %d", version)
	}
	if value == "" {
		return "", nil
	}
	keys, err := storageKeys()
	if err != nil {
		return "", err
	}
	return keys.decrypt(value, purpose, scope...)
}

func (k *credentialKeySet) decrypt(value, purpose string, scope ...string) (string, error) {
	plain, meta, err := k.ring.DecryptWithMetadata(value, append([]string{purpose}, scope...)...)
	if err != nil {
		return "", err
	}
	if meta.NeedsUpgrade {
		logLegacyCredentialDecrypt(purpose, meta, k.ring.ActiveKeyID())
	}
	return string(plain), nil
}

func logLegacyCredentialDecrypt(purpose string, meta cryptox.DecryptMetadata, activeKeyID string) {
	throttleKey := purpose + "|" + meta.Version + "|" + meta.KeyID
	if !legacyCredentialLogThrottle.Allow(throttleKey, legacyKeyWarnInterval) {
		return
	}
	slog.Warn("decrypted stored credential with non-active key",
		slog.String("purpose", purpose),
		slog.String("ciphertext_version", meta.Version),
		slog.String("key_id", meta.KeyID),
		slog.String("active_key_id", activeKeyID),
	)
}

// credentialOwner formats a stable numeric identity without relying on editable display names.
func credentialOwner(id int64) string { return strconv.FormatInt(id, 10) }
