package trigger

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database/migrations"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

func newRotateTestSQLiteDBWithDSN(t *testing.T, includeFedap bool) (*bun.DB, string) {
	t.Helper()
	dsn := "file:" + uuid.NewString() + "?mode=memory&cache=shared"
	sqlDB, err := sql.Open(sqliteshim.ShimName, dsn)
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, sqlitedialect.New())
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	ddl := []string{
		`CREATE TABLE ai_gateway_upstreams (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			llm_config_id INTEGER NOT NULL,
			auth_header TEXT,
			credential_version INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE account_access_token_quota (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			token_id INTEGER NOT NULL,
			api_key TEXT NOT NULL,
			credential_version INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE credential_secrets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			secret_ciphertext BLOB NOT NULL,
			secret_nonce BLOB NOT NULL,
			secret_version INTEGER NOT NULL DEFAULT 1,
			kms_key_id TEXT,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE access_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			app TEXT NOT NULL,
			ns_uuid TEXT,
			credential_kind TEXT NOT NULL DEFAULT '',
			token TEXT NOT NULL,
			token_lookup_hash TEXT UNIQUE,
			credential_version INTEGER NOT NULL DEFAULT 0,
			deleted_at TIMESTAMP
		)`,
		`CREATE TABLE moderation_policy_rows (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			revision INTEGER NOT NULL DEFAULT 0,
			settings_version INTEGER NOT NULL DEFAULT 1,
			encrypted_aliyun_secrets TEXT NOT NULL DEFAULT '',
			credential_version INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE moderation_connections (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL DEFAULT '',
			url TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			protocols TEXT NOT NULL DEFAULT '[]',
			enabled BOOLEAN NOT NULL DEFAULT 1,
			encrypted_token TEXT NOT NULL DEFAULT '',
			credential_version INTEGER NOT NULL DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	if includeFedap {
		ddl = append(ddl, `CREATE TABLE federation_adapter_oauth_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			version INTEGER NOT NULL DEFAULT 1,
			user_uuid TEXT NOT NULL,
			site_id TEXT NOT NULL,
			access_token TEXT NOT NULL,
			refresh_token TEXT,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`)
	}
	for _, stmt := range ddl {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	return db, dsn
}

func newRotateTestSQLiteDB(t *testing.T, includeFedap bool) *bun.DB {
	t.Helper()
	db, _ := newRotateTestSQLiteDBWithDSN(t, includeFedap)
	return db
}

func newEmptyRotateTestSQLiteDB(t *testing.T) *bun.DB {
	t.Helper()
	sqlDB, err := sql.Open(sqliteshim.ShimName, "file:"+uuid.NewString()+"?mode=memory&cache=shared")
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, sqlitedialect.New())
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func computeTestLookupHash(masterKey []byte, plaintext string) string {
	kMac := hmac.New(sha256.New, masterKey)
	_, _ = kMac.Write([]byte(database.CredentialLookupPurpose))
	vMac := hmac.New(sha256.New, kMac.Sum(nil))
	_, _ = vMac.Write([]byte(plaintext))
	return hex.EncodeToString(vMac.Sum(nil))
}

func reportsByTable(reports []rotateTableReport) map[string]rotateTableReport {
	out := make(map[string]rotateTableReport, len(reports))
	for _, rep := range reports {
		out[rep.Table] = rep
	}
	return out
}

func TestCredentialRotator_EditionTableMatrix(t *testing.T) {
	var expected, excluded []string
	switch config.Edition {
	case "ce":
		expected = []string{
			rotateTableUpstream,
			rotateTableQuota,
			rotateTableToken,
		}
		excluded = []string{
			"credential_secrets",
			"federation_adapter_oauth_tokens",
			"moderation_policy_rows",
			"moderation_connections",
		}
	case "ee":
		expected = []string{
			rotateTableUpstream,
			rotateTableQuota,
			"credential_secrets",
			rotateTableToken,
			"moderation_policy_rows",
			"moderation_connections",
		}
		excluded = []string{
			"federation_adapter_oauth_tokens",
		}
	case "saas":
		expected = []string{
			rotateTableUpstream,
			rotateTableQuota,
			"credential_secrets",
			"federation_adapter_oauth_tokens",
			rotateTableToken,
			"moderation_policy_rows",
			"moderation_connections",
		}
	default:
		t.Fatalf("unexpected edition %q", config.Edition)
	}

	require.Equal(t, expected, rotateTableNames())
	for _, spec := range rotateTableSpecs() {
		require.True(t, spec.required, "edition %s table %s must be required", config.Edition, spec.name)
	}

	tableFlag := rotateCredentialKeyCmd.Flags().Lookup("table")
	require.NotNil(t, tableFlag)
	for _, name := range expected {
		require.Contains(t, tableFlag.Usage, name)
	}
	for _, name := range excluded {
		require.NotContains(t, tableFlag.Usage, name)
	}

	db := newRotateTestSQLiteDB(t, false)
	v2Key := []byte(strings.Repeat("2", 32))
	keyRing, err := (config.CredentialConfig{
		MasterKeyID:     "v2",
		MasterKeyBase64: base64.StdEncoding.EncodeToString(v2Key),
	}).MasterKeyRing()
	require.NoError(t, err)
	defer keyRing.Zero()

	for _, name := range excluded {
		_, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: name, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.ErrorContains(t, err, "unsupported --table", "edition %s must not expose table %s", config.Edition, name)
	}
}

func TestCredentialRotator_DryRunFullRotationAndIdempotency(t *testing.T) {
	ctx := context.Background()
	db := newRotateTestSQLiteDB(t, true)

	leakedV1 := []byte("opencsg-credential-dev-key-00001")
	v2Key := []byte(strings.Repeat("2", 32))

	legacyStorage, err := cryptox.NewCipher(cryptox.Config{
		MasterKey:  leakedV1,
		Salt:       []byte(database.CredentialStorageSalt),
		InfoPrefix: database.CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)

	// 1. Seed ai_gateway_upstreams (2 encrypted, 1 empty).
	upCT1, err := legacyStorage.EncryptString("Bearer upstream-secret-1", database.CredentialPurposeUpstreamAPIKey, "10")
	require.NoError(t, err)
	upCT2, err := legacyStorage.EncryptString("Bearer upstream-secret-2", database.CredentialPurposeUpstreamAPIKey, "11")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO ai_gateway_upstreams (llm_config_id, auth_header, credential_version) VALUES (10, ?, 1), (11, ?, 1), (12, '', 1)`, upCT1, upCT2)
	require.NoError(t, err)

	// 2. Seed account_access_token_quota.
	qCT1, err := legacyStorage.EncryptString("sk-quota-secret-1", database.CredentialPurposeAPIKeyQuota, "101")
	require.NoError(t, err)
	qCT2, err := legacyStorage.EncryptString("sk-quota-secret-2", database.CredentialPurposeAPIKeyQuota, "102")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO account_access_token_quota (token_id, api_key, credential_version) VALUES (101, ?, 1), (102, ?, 1)`, qCT1, qCT2)
	require.NoError(t, err)

	// 3. Seed access_tokens (git active, org api-key active, soft-deleted token).
	tokCT1, err := legacyStorage.EncryptString("git-secret-1", database.CredentialPurposeAccessTokenPrefix+"git", "5", "")
	require.NoError(t, err)
	tokCT2, err := legacyStorage.EncryptString("org-secret-2", database.CredentialPurposeAccessTokenPrefix+"organization-api-key", "6", "ns-org-1")
	require.NoError(t, err)
	tokCT3, err := legacyStorage.EncryptString("deleted-secret-3", database.CredentialPurposeAccessTokenPrefix+"git", "7", "")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO access_tokens (user_id, app, ns_uuid, credential_kind, token, token_lookup_hash, credential_version, deleted_at) VALUES
		 (5, 'git', '', 'git', ?, ?, 1, NULL),
		 (6, 'aigateway', 'ns-org-1', 'organization-api-key', ?, ?, 1, NULL),
		 (7, 'git', '', 'git', ?, ?, 1, CURRENT_TIMESTAMP)`,
		tokCT1, computeTestLookupHash(leakedV1, "git-secret-1"),
		tokCT2, computeTestLookupHash(leakedV1, "org-secret-2"),
		tokCT3, computeTestLookupHash(leakedV1, "deleted-secret-3"),
	)
	require.NoError(t, err)

	// Build rotated keyring (include underscore in activeKeyID to verify exact prefix matching).
	keyRing, err := (config.CredentialConfig{
		MasterKeyID:     "v2_prod",
		MasterKeyBase64: base64.StdEncoding.EncodeToString(v2Key),
		PreviousMasterKeys: map[string]string{
			"v1": base64.StdEncoding.EncodeToString(leakedV1),
		},
	}).MasterKeyRing()
	require.NoError(t, err)
	defer keyRing.Zero()

	// Step A: Dry-run counts pending rows and verifies sample decryptions without mutating DB.
	dryRotator, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
		Table:       rotateTableAll,
		BatchSize:   1,
		Sleep:       0,
		DryRun:      true,
		SampleCheck: 5,
	})
	require.NoError(t, err)
	defer dryRotator.Close()

	dryReports, err := dryRotator.Run(ctx)
	require.NoError(t, err)
	require.Len(t, dryReports, len(rotateTableSpecs()))
	dryMap := reportsByTable(dryReports)
	require.Equal(t, int64(2), dryMap[rotateTableUpstream].PendingBefore)
	require.Equal(t, int64(2), dryMap[rotateTableUpstream].Remaining)
	require.Equal(t, int64(2), dryMap[rotateTableQuota].PendingBefore)
	require.Equal(t, int64(2), dryMap[rotateTableQuota].Remaining)
	require.Equal(t, int64(3), dryMap[rotateTableToken].PendingBefore)
	require.Equal(t, int64(3), dryMap[rotateTableToken].Remaining)

	var dryOut bytes.Buffer
	printRotateReports(&dryOut, rotateReportSummary{
		Edition:        config.Edition,
		ActiveKeyID:    keyRing.ActiveKeyID,
		Scope:          dryRotator.opts.Table,
		ExpectedTables: len(dryRotator.specs),
		DryRun:         true,
		Reports:        dryReports,
	})
	require.Contains(t, dryOut.String(), "Dry-run preview complete (edition="+config.Edition+", scope=all): 7 legacy row(s) pending; no data modified (exits 0).")
	require.NotContains(t, dryOut.String(), "retiring previous master keys")

	// Step B: Full rotation with BatchSize=1 (forces multi-batch cursor pagination).
	applyRotator, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
		Table:       rotateTableAll,
		BatchSize:   1,
		Sleep:       time.Millisecond,
		DryRun:      false,
		SampleCheck: defaultRotateSampleCheck,
	})
	require.NoError(t, err)
	defer applyRotator.Close()

	reports, err := applyRotator.Run(ctx)
	require.NoError(t, err)
	for _, rep := range reports {
		require.False(t, rep.SkippedTable)
		require.True(t, rep.Verified, "table=%s should be verified", rep.Table)
		require.Zero(t, rep.Remaining, "table=%s should have 0 remaining", rep.Table)
		require.Equal(t, rep.PendingBefore, rep.Updated, "table=%s", rep.Table)
	}

	// Verify report formatting contains edition, expected count, and zero plaintext secrets or key material.
	var out bytes.Buffer
	printRotateReports(&out, rotateReportSummary{
		Edition:        config.Edition,
		ActiveKeyID:    keyRing.ActiveKeyID,
		Scope:          applyRotator.opts.Table,
		ExpectedTables: len(applyRotator.specs),
		Reports:        reports,
		Err:            err,
	})
	summary := out.String()
	require.Contains(t, summary, "edition="+config.Edition)
	require.Contains(t, summary, fmt.Sprintf("Verification (edition=%s, scope=all): 0 legacy rows remaining across all %d edition tables.", config.Edition, len(applyRotator.specs)))
	for _, secret := range []string{"upstream-secret", "sk-quota-secret", "git-secret-1", "opencsg-credential-dev-key-00001"} {
		require.NotContains(t, summary, secret)
	}

	// Step C: Verify EVERY core row decrypts using a v2-ONLY keyring (leaked v1 completely retired!).
	v2OnlyStorage, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: "v2_prod",
		Keys:        map[string][]byte{"v2_prod": v2Key},
		Salt:        []byte(database.CredentialStorageSalt),
		InfoPrefix:  database.CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)

	var upHeader string
	require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE llm_config_id = 10").Scan(ctx, &upHeader))
	require.True(t, v2OnlyStorage.IsActiveCiphertext(upHeader))
	plain, err := v2OnlyStorage.DecryptString(upHeader, database.CredentialPurposeUpstreamAPIKey, "10")
	require.NoError(t, err)
	require.Equal(t, "Bearer upstream-secret-1", plain)

	var emptyUp string
	require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE llm_config_id = 12").Scan(ctx, &emptyUp))
	require.Empty(t, emptyUp)

	var quotaKey string
	require.NoError(t, db.NewRaw("SELECT api_key FROM account_access_token_quota WHERE token_id = 101").Scan(ctx, &quotaKey))
	require.True(t, v2OnlyStorage.IsActiveCiphertext(quotaKey))
	quotaPlain, err := v2OnlyStorage.DecryptString(quotaKey, database.CredentialPurposeAPIKeyQuota, "101")
	require.NoError(t, err)
	require.Equal(t, "sk-quota-secret-1", quotaPlain)

	var delTok, delHash string
	require.NoError(t, db.NewRaw("SELECT token, token_lookup_hash FROM access_tokens WHERE user_id = 7").Scan(ctx, &delTok, &delHash))
	require.True(t, v2OnlyStorage.IsActiveCiphertext(delTok))
	require.Equal(t, computeTestLookupHash(v2Key, "deleted-secret-3"), delHash)
	delPlain, err := v2OnlyStorage.DecryptString(delTok, database.CredentialPurposeAccessTokenPrefix+"git", "7", "")
	require.NoError(t, err)
	require.Equal(t, "deleted-secret-3", delPlain)

	// Step D: Idempotent re-run performs 0 updates.
	rerunReports, err := applyRotator.Run(ctx)
	require.NoError(t, err)
	for _, rep := range rerunReports {
		require.Zero(t, rep.PendingBefore)
		require.Zero(t, rep.Updated)
		require.Zero(t, rep.Remaining)
	}
}

func TestCredentialRotator_CaseSensitiveKeyIDRotation(t *testing.T) {
	ctx := context.Background()
	db := newRotateTestSQLiteDB(t, true)

	oldKey := []byte(strings.Repeat("A", 32))
	newKey := []byte(strings.Repeat("B", 32))

	oldStorageRing, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: "Prod",
		Keys:        map[string][]byte{"Prod": oldKey},
		Salt:        []byte(database.CredentialStorageSalt),
		InfoPrefix:  database.CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)

	// Seed rows encrypted under uppercase key ID "Prod".
	upCT, err := oldStorageRing.EncryptString("Bearer prod-upper-upstream", database.CredentialPurposeUpstreamAPIKey, "10")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(upCT, "v2:Prod:"))
	_, err = db.ExecContext(ctx, `INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1)`, upCT)
	require.NoError(t, err)

	tokCT, err := oldStorageRing.EncryptString("git-prod-upper-token", database.CredentialPurposeAccessTokenPrefix+"git", "5", "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(tokCT, "v2:Prod:"))
	_, err = db.ExecContext(ctx,
		`INSERT INTO access_tokens (id, user_id, app, ns_uuid, credential_kind, token, token_lookup_hash, credential_version) VALUES (1, 5, 'git', '', 'git', ?, ?, 1)`,
		tokCT, computeTestLookupHash(oldKey, "git-prod-upper-token"),
	)
	require.NoError(t, err)

	keyRing, err := (config.CredentialConfig{
		MasterKeyID:        "prod",
		MasterKeyBase64:    base64.StdEncoding.EncodeToString(newKey),
		PreviousMasterKeys: map[string]string{"Prod": base64.StdEncoding.EncodeToString(oldKey)},
	}).MasterKeyRing()
	require.NoError(t, err)
	defer keyRing.Zero()

	// Dry-run must detect every "Prod" row as pending rather than matching "prod" case-insensitively.
	dryRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
		Table:       rotateTableAll,
		BatchSize:   10,
		DryRun:      true,
		SampleCheck: 10,
	})
	require.NoError(t, err)
	defer dryRot.Close()

	// Verify active-only sampling does not misclassify "v2:Prod:" rows as active "v2:prod:".
	upActiveCount, err := dryRot.rotators[rotateTableUpstream].sampleDecrypt(ctx, 10, true)
	require.NoError(t, err)
	require.Zero(t, upActiveCount)

	dryReports, err := dryRot.Run(ctx)
	require.NoError(t, err)
	dryMap := reportsByTable(dryReports)
	require.Equal(t, int64(1), dryMap[rotateTableUpstream].PendingBefore)
	require.Equal(t, int64(0), dryMap[rotateTableQuota].PendingBefore)
	require.Equal(t, int64(1), dryMap[rotateTableToken].PendingBefore)

	// Apply must re-encrypt every "Prod" row to "prod".
	applyRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
		Table:       rotateTableAll,
		BatchSize:   10,
		SampleCheck: 10,
	})
	require.NoError(t, err)
	defer applyRot.Close()

	reports, err := applyRot.Run(ctx)
	require.NoError(t, err)
	for _, rep := range reports {
		require.True(t, rep.Verified, "table=%s", rep.Table)
		require.Zero(t, rep.Remaining, "table=%s", rep.Table)
		require.Equal(t, rep.PendingBefore, rep.Updated, "table=%s", rep.Table)
	}

	// Retire "Prod" completely: all rotated credentials must decrypt with a "prod"-only keyring.
	prodOnlyStorage, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: "prod",
		Keys:        map[string][]byte{"prod": newKey},
		Salt:        []byte(database.CredentialStorageSalt),
		InfoPrefix:  database.CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)

	var gotUpstream string
	require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE id = 1").Scan(ctx, &gotUpstream))
	require.True(t, strings.HasPrefix(gotUpstream, "v2:prod:"))
	plain, err := prodOnlyStorage.DecryptString(gotUpstream, database.CredentialPurposeUpstreamAPIKey, "10")
	require.NoError(t, err)
	require.Equal(t, "Bearer prod-upper-upstream", plain)

	var gotToken, gotLookup string
	require.NoError(t, db.NewRaw("SELECT token, token_lookup_hash FROM access_tokens WHERE id = 1").Scan(ctx, &gotToken, &gotLookup))
	require.True(t, strings.HasPrefix(gotToken, "v2:prod:"))
	require.Equal(t, computeTestLookupHash(newKey, "git-prod-upper-token"), gotLookup)
	plain, err = prodOnlyStorage.DecryptString(gotToken, database.CredentialPurposeAccessTokenPrefix+"git", "5", "")
	require.NoError(t, err)
	require.Equal(t, "git-prod-upper-token", plain)

	// Re-run must be a no-op with 0 pending and 0 remaining.
	rerunReports, err := applyRot.Run(ctx)
	require.NoError(t, err)
	for _, rep := range rerunReports {
		require.Zero(t, rep.PendingBefore, "table=%s", rep.Table)
		require.Zero(t, rep.Updated, "table=%s", rep.Table)
		require.Zero(t, rep.Remaining, "table=%s", rep.Table)
	}
}

func TestCredentialRotator_RequiredTablesFailWhenAbsent(t *testing.T) {
	ctx := context.Background()
	leakedV1 := []byte("opencsg-credential-dev-key-00001")
	v2Key := []byte(strings.Repeat("2", 32))

	keyRing, err := (config.CredentialConfig{
		MasterKeyID:        "v2",
		MasterKeyBase64:    base64.StdEncoding.EncodeToString(v2Key),
		PreviousMasterKeys: map[string]string{"v1": base64.StdEncoding.EncodeToString(leakedV1)},
	}).MasterKeyRing()
	require.NoError(t, err)
	defer keyRing.Zero()

	t.Run("empty database fails in both dry-run and apply modes", func(t *testing.T) {
		db := newEmptyRotateTestSQLiteDB(t)

		dryRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, DryRun: true, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer dryRot.Close()
		dryReports, dryErr := dryRot.Run(ctx)
		require.ErrorContains(t, dryErr, "required table")
		require.ErrorContains(t, dryErr, "does not exist")
		var dryOut bytes.Buffer
		printRotateReports(&dryOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(dryRot.specs),
			DryRun:         true,
			Reports:        dryReports,
			Err:            dryErr,
		})
		require.Contains(t, dryOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (dry-run aborted on error).")

		applyRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer applyRot.Close()
		applyReports, applyErr := applyRot.Run(ctx)
		require.ErrorContains(t, applyErr, "required table")
		require.ErrorContains(t, applyErr, "does not exist")
		var applyOut bytes.Buffer
		printRotateReports(&applyOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(applyRot.specs),
			Reports:        applyReports,
			Err:            applyErr,
		})
		require.Contains(t, applyOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, applyOut.String(), "0 legacy rows remaining")
	})

	t.Run("missing access_tokens fails even when other tables exist", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, true)
		_, err := db.ExecContext(ctx, `DROP TABLE access_tokens`)
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()
		reports, runErr := rot.Run(ctx)
		require.ErrorContains(t, runErr, "required table access_tokens does not exist")

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(rot.specs),
			Reports:        reports,
			Err:            runErr,
		})
		require.Contains(t, out.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, out.String(), "0 legacy rows remaining")
	})

	t.Run("zero verified tables always returns incomplete error", func(t *testing.T) {
		db := newEmptyRotateTestSQLiteDB(t)
		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()
		// Force all specs optional in this synthetic check to verify the zero-verified guard directly.
		for i := range rot.specs {
			rot.specs[i].required = false
			rot.specByName[rot.specs[i].name] = rot.specs[i]
		}

		reports, runErr := rot.Run(ctx)
		require.ErrorIs(t, runErr, errCredentialRotationIncomplete)
		require.ErrorContains(t, runErr, "no target tables were verified")

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(rot.specs),
			Reports:        reports,
			Err:            runErr,
		})
		require.Contains(t, out.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, out.String(), "0 legacy rows remaining")
	})
}

func TestCredentialRotator_EdgeCases(t *testing.T) {
	ctx := context.Background()
	leakedV1 := []byte("opencsg-credential-dev-key-00001")
	v2Key := []byte(strings.Repeat("2", 32))

	keyRing, err := (config.CredentialConfig{
		MasterKeyID:        "v2",
		MasterKeyBase64:    base64.StdEncoding.EncodeToString(v2Key),
		PreviousMasterKeys: map[string]string{"v1": base64.StdEncoding.EncodeToString(leakedV1)},
	}).MasterKeyRing()
	require.NoError(t, err)
	defer keyRing.Zero()

	t.Run("rolled back batch does not inflate report counts", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, false)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		validCT, err := legacyStorage.EncryptString("Bearer ok-1", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1), (2, 11, 'v1:corrupted-ciphertext', 1)`,
			validCT,
		)
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableUpstream, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()

		reports, err := rot.Run(ctx)
		require.ErrorContains(t, err, "ai_gateway_upstreams id 2 decrypt failed")
		require.Len(t, reports, 1)
		require.Zero(t, reports[0].Scanned)
		require.Zero(t, reports[0].Updated)
		require.Zero(t, reports[0].Skipped)

		var row1Header string
		require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE id = 1").Scan(ctx, &row1Header))
		require.Equal(t, validCT, row1Header)
	})

	t.Run("tx retry covers 40P01, 40001, exhaustion, backoff cancel, and failed batch cursor/count isolation", func(t *testing.T) {
		cases := []struct {
			name             string
			failUntilAttempt int
			failErr          error
			cancelOnAttempt  int
			retryDelay       time.Duration
			wantAttempts     int
			wantErr          error
			wantErrSubstr    string
		}{
			{
				name:             "deadlock 40P01 succeeds on retry",
				failUntilAttempt: 2,
				failErr:          fakeSQLStateError{code: "40P01"},
				wantAttempts:     3,
			},
			{
				name:             "serialization failure 40001 succeeds on retry",
				failUntilAttempt: 1,
				failErr:          fakeSQLStateError{code: "40001"},
				wantAttempts:     2,
			},
			{
				name:             "retryable 40001 exhaustion propagates final error",
				failUntilAttempt: maxRotateTxRetries + 5,
				failErr:          fakeSQLStateError{code: "40001"},
				wantAttempts:     maxRotateTxRetries + 1,
				wantErrSubstr:    "pg error 40001",
			},
			{
				name:             "non-retryable error stops without retrying",
				failUntilAttempt: 1,
				failErr:          errors.New("syntax error"),
				wantAttempts:     1,
				wantErrSubstr:    "syntax error",
			},
			{
				name:             "context canceled during retry backoff stops immediately",
				failUntilAttempt: maxRotateTxRetries + 5,
				failErr:          fakeSQLStateError{code: "40P01"},
				cancelOnAttempt:  1,
				retryDelay:       5 * time.Second,
				wantAttempts:     1,
				wantErr:          context.Canceled,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db := newRotateTestSQLiteDB(t, false)
				rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableUpstream, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
				require.NoError(t, err)
				defer rot.Close()
				rot.retryDelayFn = func(int) time.Duration { return tc.retryDelay }

				runCtx, cancel := context.WithCancel(ctx)
				defer cancel()

				attempts := 0
				err = rot.runTxWithRetry(runCtx, func(_ context.Context, _ bun.Tx) error {
					attempts++
					if tc.cancelOnAttempt == attempts {
						cancel()
					}
					if attempts <= tc.failUntilAttempt {
						return tc.failErr
					}
					return nil
				})
				require.Equal(t, tc.wantAttempts, attempts)
				switch {
				case tc.wantErr != nil:
					require.ErrorIs(t, err, tc.wantErr)
				case tc.wantErrSubstr != "":
					require.ErrorContains(t, err, tc.wantErrSubstr)
				default:
					require.NoError(t, err)
				}
			})
		}

		t.Run("failed batch does not advance cursor or accumulate counts", func(t *testing.T) {
			db := newRotateTestSQLiteDB(t, false)
			rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableUpstream, BatchSize: 2, SampleCheck: defaultRotateSampleCheck})
			require.NoError(t, err)
			defer rot.Close()
			rot.retryDelayFn = func(int) time.Duration { return 0 }

			var seenCursors []int64
			var report rotateTableReport
			batchCalls := 0
			err = rot.runRotateBatches(ctx, &report, func(ctx context.Context, cursor int64) (rotateBatchResult, error) {
				batchCalls++
				seenCursors = append(seenCursors, cursor)
				if batchCalls == 1 {
					return rotateBatchResult{nextCursor: 10, rowCount: 2, scanned: 2, updated: 2, skipped: 0}, nil
				}
				var retryAttempts int
				txErr := rot.runTxWithRetry(ctx, func(_ context.Context, _ bun.Tx) error {
					retryAttempts++
					return fakeSQLStateError{code: "40001"}
				})
				require.Equal(t, maxRotateTxRetries+1, retryAttempts)
				// Even if a failed batch returns partial counters/cursor, runRotateBatches must discard them.
				return rotateBatchResult{nextCursor: 99, rowCount: 2, scanned: 2, updated: 1, skipped: 1}, txErr
			})
			require.ErrorContains(t, err, "pg error 40001")
			require.Equal(t, []int64{0, 10}, seenCursors)
			require.Equal(t, int64(2), report.Scanned)
			require.Equal(t, int64(2), report.Updated)
			require.Equal(t, int64(0), report.Skipped)
		})
	})

	t.Run("access_tokens empty credential_kind matches runtime decrypt scope and rolls back via migration Down", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, false)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		emptyKindCT, err := legacyStorage.EncryptString("empty-kind-secret", database.CredentialPurposeAccessTokenPrefix, "42", "")
		require.NoError(t, err)
		gitKindCT, err := legacyStorage.EncryptString("git-kind-secret", database.CredentialPurposeAccessTokenPrefix+"git", "43", "")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO access_tokens (id, user_id, app, ns_uuid, credential_kind, token, token_lookup_hash, credential_version) VALUES
			 (1, 42, 'git', '', '', ?, ?, 1),
			 (2, 43, 'git', '', 'git', ?, ?, 1)`,
			emptyKindCT, computeTestLookupHash(leakedV1, "empty-kind-secret"),
			gitKindCT, computeTestLookupHash(leakedV1, "git-kind-secret"),
		)
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableToken, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()

		reports, err := rot.Run(ctx)
		require.NoError(t, err)
		require.Len(t, reports, 1)
		require.Equal(t, int64(2), reports[0].Updated)
		require.Zero(t, reports[0].Remaining)

		var rotatedCT, rotatedHash, kind string
		require.NoError(t, db.NewRaw("SELECT token, token_lookup_hash, credential_kind FROM access_tokens WHERE id = 1").Scan(ctx, &rotatedCT, &rotatedHash, &kind))
		require.Equal(t, "", kind)
		require.Equal(t, computeTestLookupHash(v2Key, "empty-kind-secret"), rotatedHash)
		plain, err := rot.storageRing.DecryptString(rotatedCT, database.CredentialPurposeAccessTokenPrefix+kind, "42", "")
		require.NoError(t, err)
		require.Equal(t, "empty-kind-secret", plain)

		// Roll back migration 20261020064423 under the rotated v2-only key:
		// Down must use the stored credential_kind verbatim (not derive "git" for empty kind).
		prevTZ := config.GetGlobalTimeZone()
		t.Cleanup(func() { config.SetGlobalTimeZone(prevTZ) })
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_ID", "v2")
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_BASE64", base64.StdEncoding.EncodeToString(v2Key))
		t.Setenv("OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS", "")

		var foundMigration bool
		for _, mig := range migrations.Migrations.Sorted() {
			if mig.Name == "20261020064423" {
				foundMigration = true
				require.NoError(t, mig.Down(ctx, db, nil))
				break
			}
		}
		require.True(t, foundMigration, "expected migration 20261020064423 to be registered")

		type rolledBackToken struct {
			ID                int64          `bun:"id"`
			Token             string         `bun:"token"`
			TokenLookupHash   sql.NullString `bun:"token_lookup_hash"`
			CredentialKind    string         `bun:"credential_kind"`
			CredentialVersion int            `bun:"credential_version"`
		}
		var rolledBack []rolledBackToken
		require.NoError(t, db.NewRaw("SELECT id, token, token_lookup_hash, credential_kind, credential_version FROM access_tokens ORDER BY id").Scan(ctx, &rolledBack))
		require.Len(t, rolledBack, 2)
		require.Equal(t, "empty-kind-secret", rolledBack[0].Token)
		require.False(t, rolledBack[0].TokenLookupHash.Valid)
		require.Equal(t, "", rolledBack[0].CredentialKind)
		require.Equal(t, 0, rolledBack[0].CredentialVersion)
		require.Equal(t, "git-kind-secret", rolledBack[1].Token)
		require.False(t, rolledBack[1].TokenLookupHash.Valid)
		require.Equal(t, "", rolledBack[1].CredentialKind)
		require.Equal(t, 0, rolledBack[1].CredentialVersion)
	})

	t.Run("apply mode returns error when legacy rows remain after rotation", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, false)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		legacyCT, err := legacyStorage.EncryptString("Bearer residual-1", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (10, 10, ?, 1)`,
			legacyCT,
		)
		require.NoError(t, err)
		// Simulate a concurrent writer introducing a legacy row behind the scan cursor.
		_, err = db.ExecContext(ctx, `
			CREATE TRIGGER reinject_legacy_after_rotate AFTER UPDATE ON ai_gateway_upstreams
			WHEN NEW.id = 10
			BEGIN
				INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version)
				VALUES (1, 10, OLD.auth_header, 1);
			END`)
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableUpstream, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()

		reports, err := rot.Run(ctx)
		require.ErrorContains(t, err, "1 legacy row(s) remaining")
		require.ErrorIs(t, err, errCredentialRotationIncomplete)
		require.Len(t, reports, 1)
		require.True(t, reports[0].Verified)
		require.Equal(t, int64(1), reports[0].Updated)
		require.Equal(t, int64(1), reports[0].Remaining)

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: keyRing.ActiveKeyID,
			Scope:       rot.opts.Table,
			Reports:     reports,
			Err:         err,
		})
		require.Contains(t, out.String(), "remaining=1")
		require.Contains(t, out.String(), "Verification (edition="+config.Edition+", scope=ai_gateway_upstreams): 1 legacy rows still remaining.")
		require.NotContains(t, out.String(), "edition tables")
	})

	t.Run("cross-table final verification catches legacy write to already-verified table during later table rotation", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, true)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		legacyUpstream1, err := legacyStorage.EncryptString("Bearer upstream-initial", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		legacyUpstreamLate, err := legacyStorage.EncryptString("Bearer upstream-late-writer", database.CredentialPurposeUpstreamAPIKey, "11")
		require.NoError(t, err)
		legacyQuota, err := legacyStorage.EncryptString("sk-quota-trigger", database.CredentialPurposeAPIKeyQuota, "100")
		require.NoError(t, err)

		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1)`,
			legacyUpstream1,
		)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO account_access_token_quota (id, token_id, api_key, credential_version) VALUES (1, 100, ?, 1)`,
			legacyQuota,
		)
		require.NoError(t, err)

		// While account_access_token_quota (table #2) rotates, an old-key instance writes
		// a legacy row into ai_gateway_upstreams (table #1), which was already verified at 0.
		_, err = db.ExecContext(ctx, fmt.Sprintf(`
			CREATE TRIGGER late_legacy_write_to_verified_table AFTER UPDATE ON account_access_token_quota
			WHEN NEW.id = 1
			BEGIN
				INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version)
				VALUES (2, 11, '%s', 1);
			END`, legacyUpstreamLate))
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()

		reports, runErr := rot.Run(ctx)
		require.ErrorIs(t, runErr, errCredentialRotationIncomplete)
		require.ErrorContains(t, runErr, "1 legacy row(s) remaining")
		require.ErrorContains(t, runErr, "old-key writers and in-flight writes have exited")

		repMap := reportsByTable(reports)
		require.True(t, repMap[rotateTableUpstream].Verified)
		require.Equal(t, int64(1), repMap[rotateTableUpstream].Updated)
		require.Equal(t, int64(1), repMap[rotateTableUpstream].Remaining)
		require.True(t, repMap[rotateTableQuota].Verified)
		require.Zero(t, repMap[rotateTableQuota].Remaining)

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(rot.specs),
			Reports:        reports,
			Err:            runErr,
		})
		summary := out.String()
		require.Contains(t, summary, "remaining=1")
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): 1 legacy rows still remaining. Re-run command before retiring previous master keys.")
		require.NotContains(t, summary, "0 legacy rows remaining")

		// Once old-key writers have exited, re-running rotates the late row and passes final verification.
		_, err = db.ExecContext(ctx, `DROP TRIGGER late_legacy_write_to_verified_table`)
		require.NoError(t, err)
		cleanReports, cleanErr := rot.Run(ctx)
		require.NoError(t, cleanErr)
		cleanMap := reportsByTable(cleanReports)
		require.Equal(t, int64(1), cleanMap[rotateTableUpstream].Updated)
		require.Zero(t, cleanMap[rotateTableUpstream].Remaining)
	})

	t.Run("mid-run abort across multiple tables never prints safe-to-retire summary", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, true)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		legacyUpstreamCT, err := legacyStorage.EncryptString("Bearer ok-upstream", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		legacyTokenCT, err := legacyStorage.EncryptString("sk-unreached-token", database.CredentialPurposeAccessTokenPrefix+"api-key", "1", "")
		require.NoError(t, err)

		// Table 1 succeeds; Table 2 has corrupted ciphertext and aborts; access_tokens still has unrotated rows.
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1)`,
			legacyUpstreamCT,
		)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO account_access_token_quota (id, token_id, api_key, credential_version) VALUES (2, 100, 'v1:corrupted-ciphertext', 1)`,
		)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO access_tokens (id, user_id, app, ns_uuid, credential_kind, token, token_lookup_hash, credential_version) VALUES (3, 1, 'git', '', 'api-key', ?, 'oldhash', 1)`,
			legacyTokenCT,
		)
		require.NoError(t, err)

		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.NoError(t, err)
		defer rot.Close()

		reports, runErr := rot.Run(ctx)
		require.ErrorContains(t, runErr, "account_access_token_quota id 2 decrypt failed")
		require.ErrorIs(t, runErr, cryptox.ErrInvalidCiphertext)
		require.NotContains(t, runErr.Error(), "corrupted-ciphertext")
		require.Len(t, reports, 2)
		require.True(t, reports[0].Verified)
		require.Equal(t, int64(0), reports[0].Remaining)
		require.False(t, reports[1].Verified)

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rot.opts.Table,
			ExpectedTables: len(rot.specs),
			Reports:        reports,
			Err:            runErr,
		})
		summary := out.String()
		require.Contains(t, summary, "ai_gateway_upstreams")
		require.Contains(t, summary, "remaining=0")
		require.Contains(t, summary, "account_access_token_quota")
		require.Contains(t, summary, "remaining=unverified")
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, summary, "0 legacy rows remaining")
		require.NotContains(t, summary, "edition tables")
	})

	t.Run("decrypt errors preserve cryptox sentinel classification without leaking secrets", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, true)
		_, err := db.ExecContext(ctx,
			`INSERT INTO access_tokens (id, user_id, app, ns_uuid, credential_kind, token, token_lookup_hash, credential_version) VALUES (1, 7, 'git', '', 'git', 'v2:v0_retired:opaque_payload_bytes', 'oldhash', 1)`,
		)
		require.NoError(t, err)

		dryRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
			Table:       rotateTableToken,
			BatchSize:   10,
			DryRun:      true,
			SampleCheck: 5,
		})
		require.NoError(t, err)
		defer dryRot.Close()

		_, dryErr := dryRot.Run(ctx)
		require.ErrorIs(t, dryErr, cryptox.ErrUnknownKeyID)
		require.ErrorContains(t, dryErr, "v0_retired")
		require.NotContains(t, dryErr.Error(), "opaque_payload_bytes")

		applyRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
			Table:       rotateTableToken,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.NoError(t, err)
		defer applyRot.Close()

		_, applyErr := applyRot.Run(ctx)
		require.ErrorIs(t, applyErr, cryptox.ErrUnknownKeyID)
		require.ErrorContains(t, applyErr, "v0_retired")
		require.NotContains(t, applyErr.Error(), "opaque_payload_bytes")
	})

	t.Run("dry-run and apply both catch reused MasterKeyID with different key bytes", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, false)
		v2Ring, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
			ActiveKeyID: "v2",
			Keys:        map[string][]byte{"v2": v2Key},
			Salt:        []byte(database.CredentialStorageSalt),
			InfoPrefix:  database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		v2CT, err := v2Ring.EncryptString("Bearer existing-v2-secret", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1)`,
			v2CT,
		)
		require.NoError(t, err)

		goodRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
			Table:       rotateTableUpstream,
			BatchSize:   10,
			DryRun:      true,
			SampleCheck: 5,
		})
		require.NoError(t, err)
		defer goodRot.Close()
		goodReports, err := goodRot.Run(ctx)
		require.NoError(t, err)
		require.Len(t, goodReports, 1)
		require.Zero(t, goodReports[0].PendingBefore)

		// Operator replaces key bytes with v3Key but forgets to bump MasterKeyID from "v2" to "v3".
		v3Key := []byte(strings.Repeat("3", 32))
		reusedIDRing, err := (config.CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: base64.StdEncoding.EncodeToString(v3Key),
			PreviousMasterKeys: map[string]string{
				"v1": base64.StdEncoding.EncodeToString(leakedV1),
			},
		}).MasterKeyRing()
		require.NoError(t, err)
		defer reusedIDRing.Zero()

		badDryRot, err := newCredentialRotator(db, reusedIDRing, rotateKeyOptions{
			Table:       rotateTableUpstream,
			BatchSize:   10,
			DryRun:      true,
			SampleCheck: 5,
		})
		require.NoError(t, err)
		defer badDryRot.Close()
		_, err = badDryRot.Run(ctx)
		require.ErrorContains(t, err, "dry-run active-key sanity check")
		require.ErrorIs(t, err, cryptox.ErrInvalidCiphertext)

		badApplyRot, err := newCredentialRotator(db, reusedIDRing, rotateKeyOptions{
			Table:       rotateTableUpstream,
			BatchSize:   10,
			DryRun:      false,
			SampleCheck: 5,
		})
		require.NoError(t, err)
		defer badApplyRot.Close()
		applyReports, applyErr := badApplyRot.Run(ctx)
		require.ErrorContains(t, applyErr, "active-key sanity check")
		require.ErrorIs(t, applyErr, cryptox.ErrInvalidCiphertext)
		require.Len(t, applyReports, 1)
		require.False(t, applyReports[0].Verified)

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: reusedIDRing.ActiveKeyID,
			Scope:       badApplyRot.opts.Table,
			Reports:     applyReports,
			Err:         applyErr,
		})
		require.Contains(t, out.String(), "remaining=unverified")
		require.Contains(t, out.String(), "Verification (edition="+config.Edition+", scope=ai_gateway_upstreams): INCOMPLETE (aborted on error)")
		require.NotContains(t, out.String(), "edition tables")

		// Adding a legacy v1 row must remain untouched because sanity check aborts before rotate().
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		v1CT, err := legacyStorage.EncryptString("Bearer legacy-v1-secret", database.CredentialPurposeUpstreamAPIKey, "11")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (2, 11, ?, 1)`,
			v1CT,
		)
		require.NoError(t, err)

		applyReports2, applyErr2 := badApplyRot.Run(ctx)
		require.ErrorContains(t, applyErr2, "active-key sanity check")
		require.Zero(t, applyReports2[0].Updated)
		var storedV1 string
		require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE id = 2").Scan(ctx, &storedV1))
		require.Equal(t, v1CT, storedV1)
	})

	t.Run("unsupported non-empty credential_version fails closed in dry-run, apply, and final verification while allowing empty credentials", func(t *testing.T) {
		// 1. Legal empty credentials (NULL and empty string with credential_version = 0 or 1) succeed in both modes.
		cleanDB := newRotateTestSQLiteDB(t, true)
		_, err := cleanDB.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, NULL, 0), (2, 11, '', 0), (3, 12, '', 1)`,
		)
		require.NoError(t, err)

		for _, dryRun := range []bool{true, false} {
			rot, err := newCredentialRotator(cleanDB, keyRing, rotateKeyOptions{
				Table:       rotateTableAll,
				BatchSize:   10,
				DryRun:      dryRun,
				SampleCheck: defaultRotateSampleCheck,
			})
			require.NoError(t, err)
			reports, runErr := rot.Run(ctx)
			rot.Close()
			require.NoError(t, runErr, "dryRun=%v", dryRun)
			for _, rep := range reports {
				require.True(t, rep.Verified, "dryRun=%v table=%s", dryRun, rep.Table)
				require.Zero(t, rep.Remaining, "dryRun=%v table=%s", dryRun, rep.Table)
			}
		}

		// 2. Non-empty credential with unsupported version (2 or 0) aborts before rotation in both dry-run and apply.
		for _, badVer := range []int{2, 0} {
			t.Run(fmt.Sprintf("version_%d", badVer), func(t *testing.T) {
				db := newRotateTestSQLiteDB(t, true)
				legacyStorage, err := cryptox.NewCipher(cryptox.Config{
					MasterKey:  leakedV1,
					Salt:       []byte(database.CredentialStorageSalt),
					InfoPrefix: database.CredentialStorageInfoPrefix,
				})
				require.NoError(t, err)
				validLegacyCT, err := legacyStorage.EncryptString("Bearer valid-legacy-secret", database.CredentialPurposeUpstreamAPIKey, "10")
				require.NoError(t, err)
				_, err = db.ExecContext(ctx,
					`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1), (2, 11, 'v1:opaque-bad-version-secret', ?)`,
					validLegacyCT, badVer,
				)
				require.NoError(t, err)

				// Dry-run fails closed and prints INCOMPLETE.
				dryRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
					Table:       rotateTableAll,
					BatchSize:   10,
					DryRun:      true,
					SampleCheck: defaultRotateSampleCheck,
				})
				require.NoError(t, err)
				defer dryRot.Close()

				dryReports, dryErr := dryRot.Run(ctx)
				require.ErrorContains(t, dryErr, fmt.Sprintf("unsupported credential_version %d in ai_gateway_upstreams id 2", badVer))
				require.NotContains(t, dryErr.Error(), "opaque-bad-version-secret")
				require.Len(t, dryReports, 1)
				require.False(t, dryReports[0].Verified)

				var dryOut bytes.Buffer
				printRotateReports(&dryOut, rotateReportSummary{
					Edition:        config.Edition,
					ActiveKeyID:    keyRing.ActiveKeyID,
					Scope:          rotateTableAll,
					ExpectedTables: len(dryRot.specs),
					DryRun:         true,
					Reports:        dryReports,
					Err:            dryErr,
				})
				require.Contains(t, dryOut.String(), "status=aborted")
				require.Contains(t, dryOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (dry-run aborted on error).")

				// Apply fails closed before rotating row 1 and prints INCOMPLETE without retirement guidance.
				applyRot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
					Table:       rotateTableAll,
					BatchSize:   10,
					DryRun:      false,
					SampleCheck: defaultRotateSampleCheck,
				})
				require.NoError(t, err)
				defer applyRot.Close()

				applyReports, applyErr := applyRot.Run(ctx)
				require.ErrorContains(t, applyErr, fmt.Sprintf("unsupported credential_version %d in ai_gateway_upstreams id 2", badVer))
				require.NotContains(t, applyErr.Error(), "opaque-bad-version-secret")
				require.Len(t, applyReports, 1)
				require.False(t, applyReports[0].Verified)
				require.Zero(t, applyReports[0].Updated)

				var storedRow1 string
				require.NoError(t, db.NewRaw("SELECT auth_header FROM ai_gateway_upstreams WHERE id = 1").Scan(ctx, &storedRow1))
				require.Equal(t, validLegacyCT, storedRow1)

				var applyOut bytes.Buffer
				printRotateReports(&applyOut, rotateReportSummary{
					Edition:        config.Edition,
					ActiveKeyID:    keyRing.ActiveKeyID,
					Scope:          rotateTableAll,
					ExpectedTables: len(applyRot.specs),
					Reports:        applyReports,
					Err:            applyErr,
				})
				require.Contains(t, applyOut.String(), "remaining=unverified")
				require.Contains(t, applyOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
				require.NotContains(t, applyOut.String(), "0 legacy rows remaining")
			})
		}

		// 3. Late concurrent write of unsupported version into earlier verified table is caught by final verification.
		lateDB := newRotateTestSQLiteDB(t, true)
		legacyStorage, err := cryptox.NewCipher(cryptox.Config{
			MasterKey:  leakedV1,
			Salt:       []byte(database.CredentialStorageSalt),
			InfoPrefix: database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		quotaCT, err := legacyStorage.EncryptString("sk-quota-late-ver", database.CredentialPurposeAPIKeyQuota, "100")
		require.NoError(t, err)
		_, err = lateDB.ExecContext(ctx, `INSERT INTO account_access_token_quota (id, token_id, api_key, credential_version) VALUES (1, 100, ?, 1)`, quotaCT)
		require.NoError(t, err)
		_, err = lateDB.ExecContext(ctx, `
			CREATE TRIGGER late_bad_version_insert AFTER UPDATE ON account_access_token_quota
			WHEN NEW.id = 1
			BEGIN
				INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version)
				VALUES (9, 99, 'v1:late-bad-version-secret', 2);
			END`)
		require.NoError(t, err)

		lateRot, err := newCredentialRotator(lateDB, keyRing, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.NoError(t, err)
		defer lateRot.Close()

		lateReports, lateErr := lateRot.Run(ctx)
		require.ErrorContains(t, lateErr, "final verification in ai_gateway_upstreams: unsupported credential_version 2 in ai_gateway_upstreams id 9")
		require.NotContains(t, lateErr.Error(), "late-bad-version-secret")
		require.False(t, reportsByTable(lateReports)[rotateTableUpstream].Verified)

		var lateOut bytes.Buffer
		printRotateReports(&lateOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    keyRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(lateRot.specs),
			Reports:        lateReports,
			Err:            lateErr,
		})
		require.Contains(t, lateOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, lateOut.String(), "0 legacy rows remaining")
	})

	t.Run("zero sample-check cannot bypass active-key sanity check or produce retirement guidance", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, true)
		v2Ring, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
			ActiveKeyID: "v2",
			Keys:        map[string][]byte{"v2": v2Key},
			Salt:        []byte(database.CredentialStorageSalt),
			InfoPrefix:  database.CredentialStorageInfoPrefix,
		})
		require.NoError(t, err)
		v2CT, err := v2Ring.EncryptString("Bearer existing-v2-secret", database.CredentialPurposeUpstreamAPIKey, "10")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO ai_gateway_upstreams (id, llm_config_id, auth_header, credential_version) VALUES (1, 10, ?, 1)`,
			v2CT,
		)
		require.NoError(t, err)

		// Operator replaces active key bytes with v3Key while reusing MasterKeyID "v2".
		v3Key := []byte(strings.Repeat("3", 32))
		reusedIDRing, err := (config.CredentialConfig{
			MasterKeyID:        "v2",
			MasterKeyBase64:    base64.StdEncoding.EncodeToString(v3Key),
			PreviousMasterKeys: map[string]string{"v1": base64.StdEncoding.EncodeToString(leakedV1)},
		}).MasterKeyRing()
		require.NoError(t, err)
		defer reusedIDRing.Zero()

		_, err = newCredentialRotator(db, reusedIDRing, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: 0,
		})
		require.ErrorContains(t, err, "--sample-check must be positive")

		_, err = newCredentialRotator(db, reusedIDRing, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			DryRun:      true,
			SampleCheck: 0,
		})
		require.ErrorContains(t, err, "--sample-check must be positive")

		// Defense-in-depth: even if SampleCheck is zeroed after construction, runTable fails closed and stays unverified.
		applyRot, err := newCredentialRotator(db, reusedIDRing, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: 1,
		})
		require.NoError(t, err)
		defer applyRot.Close()
		applyRot.opts.SampleCheck = 0

		applyReports, applyErr := applyRot.Run(ctx)
		require.ErrorContains(t, applyErr, "requires --sample-check >= 1")
		require.Len(t, applyReports, 1)
		require.False(t, applyReports[0].Verified)

		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    reusedIDRing.ActiveKeyID,
			Scope:          rotateTableAll,
			ExpectedTables: len(applyRot.specs),
			Reports:        applyReports,
			Err:            applyErr,
		})
		require.Contains(t, out.String(), "remaining=unverified")
		require.Contains(t, out.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, out.String(), "0 legacy rows remaining")
	})

	t.Run("option validation, cli help contract, and pg placeholder binding", func(t *testing.T) {
		db := newRotateTestSQLiteDB(t, false)
		_, err := newCredentialRotator(db, keyRing, rotateKeyOptions{Table: "unknown_table", BatchSize: 10, SampleCheck: defaultRotateSampleCheck})
		require.ErrorContains(t, err, "unsupported --table")
		_, err = newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 0, SampleCheck: defaultRotateSampleCheck})
		require.ErrorContains(t, err, "--batch-size")
		_, err = newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, Sleep: -time.Second, SampleCheck: defaultRotateSampleCheck})
		require.ErrorContains(t, err, "--sleep")
		_, err = newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: 0})
		require.ErrorContains(t, err, "--sample-check must be positive")
		_, err = newCredentialRotator(db, keyRing, rotateKeyOptions{Table: rotateTableAll, BatchSize: 10, SampleCheck: -1})
		require.ErrorContains(t, err, "--sample-check must be positive")

		dryRunFlag := rotateCredentialKeyCmd.Flags().Lookup("dry-run")
		require.NotNil(t, dryRunFlag)
		require.Contains(t, dryRunFlag.Usage, "exits 0 even when pending > 0")
		require.Contains(t, dryRunFlag.Usage, "only apply mode exits non-zero when remaining > 0")
		require.Contains(t, rotateCredentialKeyCmd.Long, "Required configuration:")
		require.Contains(t, rotateCredentialKeyCmd.Long, "OPENCSG_CREDENTIAL_MASTER_KEY_BASE64")
		require.Contains(t, rotateCredentialKeyCmd.Long, "Optional configuration:")
		require.Contains(t, rotateCredentialKeyCmd.Long, `default: "v1"`)
		require.Contains(t, rotateCredentialKeyCmd.Long, "required only while legacy")
		require.NotContains(t, rotateCredentialKeyCmd.Long, "Requires OPENCSG_CREDENTIAL_MASTER_KEY_ID")
		require.Contains(t, rotateCredentialKeyCmd.Long, "exits 0 even when pending")
		require.Contains(t, rotateCredentialKeyCmd.Long, "old-key writer instances and")
		require.Contains(t, rotateCredentialKeyCmd.Long, "re-checks")
		require.Contains(t, rotateCredentialKeyCmd.Long, "exits non-zero")

		sampleFlag := rotateCredentialKeyCmd.Flags().Lookup("sample-check")
		require.NotNil(t, sampleFlag)
		require.Contains(t, sampleFlag.Usage, ">= 1")

		pgRot := &credentialRotator{isPG: true}
		require.Equal(t, "UPDATE t SET a = $1, b = $2 WHERE id = $3", pgRot.bindSQL("UPDATE t SET a = ?, b = ? WHERE id = ?"))
	})

	t.Run("command lifecycle skips global storageKeys cache and zeroes keys on exit and init failure", func(t *testing.T) {
		prevGlobalDB := database.GetDB()
		_, dsn := newRotateTestSQLiteDBWithDSN(t, true)

		// Clear env master key so any accidental initialization of database's global storageKeys fails immediately.
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_BASE64", "")
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_ID", "")
		t.Setenv("OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS", "")

		// 1. Normal path with default MasterKeyID ("v1") and empty PreviousMasterKeys.
		cfg := &config.Config{}
		cfg.Database.Driver = string(database.DialectSQLite)
		cfg.Database.DSN = dsn
		cfg.Credential.MasterKeyBase64 = base64.StdEncoding.EncodeToString(v2Key)

		var out bytes.Buffer
		err := runRotateCredentialKeyCommand(ctx, &out, cfg, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.NoError(t, err)
		require.Equal(t, prevGlobalDB, database.GetDB())
		require.Contains(t, out.String(), "active_key_id=v1")
		require.Contains(t, out.String(), "0 legacy rows remaining")

		// 2. DB init failure path cleans up without mutating global DB.
		badDBCfg := &config.Config{}
		badDBCfg.Database.Driver = "unsupported-driver"
		badDBCfg.Credential.MasterKeyBase64 = base64.StdEncoding.EncodeToString(v2Key)
		err = runRotateCredentialKeyCommand(ctx, &out, badDBCfg, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.ErrorContains(t, err, "database initialization failed")
		require.Equal(t, prevGlobalDB, database.GetDB())

		// 3. Invalid master key fails before touching DB.
		badKeyCfg := &config.Config{}
		badKeyCfg.Database.Driver = "unsupported-driver"
		err = runRotateCredentialKeyCommand(ctx, &out, badKeyCfg, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.ErrorContains(t, err, "load credential master keyring")

		// 4. Close() zeroes derived storageRing and activeLookupKey; partial spec.build failure runs prior cleanups.
		db := newRotateTestSQLiteDB(t, false)
		rot, err := newCredentialRotator(db, keyRing, rotateKeyOptions{
			Table:       rotateTableUpstream,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		})
		require.NoError(t, err)
		ct, err := rot.storageRing.EncryptString("zero-check-secret", database.CredentialPurposeUpstreamAPIKey, "1")
		require.NoError(t, err)
		rot.Close()
		require.Equal(t, make([]byte, len(rot.activeLookupKey)), rot.activeLookupKey)
		_, decErr := rot.storageRing.DecryptString(ct, database.CredentialPurposeUpstreamAPIKey, "1")
		require.Error(t, decErr)

		cleanedUp := false
		_, buildErr := newCredentialRotatorWithSpecs(db, keyRing, rotateKeyOptions{
			Table:       rotateTableAll,
			BatchSize:   10,
			SampleCheck: defaultRotateSampleCheck,
		}, []rotateTableRegistration{
			{
				name:     rotateTableUpstream,
				order:    10,
				required: true,
				build: func(*credentialRotator, *config.CredentialKeyRing) (tableRotator, func(), error) {
					return nil, func() { cleanedUp = true }, nil
				},
			},
			{
				name:     rotateTableQuota,
				order:    20,
				required: true,
				build: func(*credentialRotator, *config.CredentialKeyRing) (tableRotator, func(), error) {
					return nil, nil, errors.New("spec build boom")
				},
			},
		})
		require.ErrorContains(t, buildErr, "spec build boom")
		require.True(t, cleanedUp, "partial rotator initialization failure must invoke already-registered cleanups")
	})
}

func TestPrintRotateReports(t *testing.T) {
	t.Run("all edition tables verified zero remaining prints global retirement guidance with edition", func(t *testing.T) {
		specs := rotateTableSpecs()
		reports := make([]rotateTableReport, 0, len(specs))
		for _, spec := range specs {
			reports = append(reports, rotateTableReport{Table: spec.name, Verified: true, PendingBefore: 1, Scanned: 1, Updated: 1, Remaining: 0})
		}
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    "v2",
			Scope:          rotateTableAll,
			ExpectedTables: len(specs),
			Reports:        reports,
		})
		summary := out.String()
		require.Contains(t, summary, "edition="+config.Edition)
		require.Contains(t, summary, "scope=all")
		require.Contains(t, summary, "remaining=0")
		require.Contains(t, summary, fmt.Sprintf(`Verification (edition=%s, scope=all): 0 legacy rows remaining across all %d edition tables. Confirm all old-key writers and in-flight writes have exited (only active key "v2" writes remain) before observing and retiring previous master keys.`, config.Edition, len(specs)))
	})

	t.Run("any skipped table in all mode never declares global retirement", func(t *testing.T) {
		specs := rotateTableSpecs()
		reports := make([]rotateTableReport, 0, len(specs))
		for i, spec := range specs {
			if i == len(specs)-1 {
				reports = append(reports, rotateTableReport{Table: spec.name, SkippedTable: true})
				continue
			}
			reports = append(reports, rotateTableReport{Table: spec.name, Verified: true, PendingBefore: 1, Scanned: 1, Updated: 1, Remaining: 0})
		}

		var applyOut bytes.Buffer
		printRotateReports(&applyOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    "v2",
			Scope:          rotateTableAll,
			ExpectedTables: len(specs),
			Reports:        reports,
		})
		require.Contains(t, applyOut.String(), "skipped (table absent)")
		require.Contains(t, applyOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, applyOut.String(), "0 legacy rows remaining")

		var dryOut bytes.Buffer
		printRotateReports(&dryOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    "v2",
			Scope:          rotateTableAll,
			ExpectedTables: len(specs),
			DryRun:         true,
			Reports:        reports,
		})
		require.Contains(t, dryOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (dry-run aborted on error).")
	})

	t.Run("single table zero remaining scopes verification and never declares global retirement", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableUpstream,
			Reports: []rotateTableReport{
				{Table: rotateTableUpstream, Verified: true, PendingBefore: 1, Scanned: 1, Updated: 1, Remaining: 0},
			},
		})
		summary := out.String()
		require.Contains(t, summary, "edition="+config.Edition)
		require.Contains(t, summary, "scope=ai_gateway_upstreams")
		require.Contains(t, summary, fmt.Sprintf(`Verification (edition=%s, scope=ai_gateway_upstreams): 0 legacy rows remaining in table ai_gateway_upstreams. Other tables were not verified; ensure all old-key writers and in-flight writes have exited, run with --table=all, and confirm only active key "v2" writes remain before retiring previous master keys.`, config.Edition))
		require.NotContains(t, summary, "edition tables")
		require.NotContains(t, summary, "Safe to observe")
	})

	t.Run("all skipped tables never declares zero remaining or global retirement", func(t *testing.T) {
		specs := rotateTableSpecs()
		reports := make([]rotateTableReport, 0, len(specs))
		for _, spec := range specs {
			reports = append(reports, rotateTableReport{Table: spec.name, SkippedTable: true})
		}

		var applyOut bytes.Buffer
		printRotateReports(&applyOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    "v2",
			Scope:          rotateTableAll,
			ExpectedTables: len(specs),
			Reports:        reports,
		})
		require.Contains(t, applyOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, applyOut.String(), "0 legacy rows remaining")

		var dryOut bytes.Buffer
		printRotateReports(&dryOut, rotateReportSummary{
			Edition:        config.Edition,
			ActiveKeyID:    "v2",
			Scope:          rotateTableAll,
			ExpectedTables: len(specs),
			DryRun:         true,
			Reports:        reports,
		})
		require.Contains(t, dryOut.String(), "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (dry-run aborted on error).")
	})

	t.Run("all scope with incomplete table coverage never declares global retirement", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableAll,
			Reports: []rotateTableReport{
				{Table: rotateTableUpstream, Verified: true, PendingBefore: 1, Scanned: 1, Updated: 1, Remaining: 0},
			},
		})
		summary := out.String()
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, summary, "edition tables")
	})

	t.Run("empty reports with run error prints incomplete", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableAll,
			Err:         errors.New("db connection refused"),
		})
		summary := out.String()
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, summary, "0 legacy rows remaining")
	})

	t.Run("partial verified reports with subsequent table check error prints incomplete", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableAll,
			Reports: []rotateTableReport{
				{Table: rotateTableUpstream, Verified: true, PendingBefore: 1, Scanned: 1, Updated: 1, Remaining: 0},
			},
			Err: errors.New("check table account_access_token_quota existence: connection reset"),
		})
		summary := out.String()
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, summary, "0 legacy rows remaining")
	})

	t.Run("partial remaining rows with non-incomplete error prints incomplete instead of partial count", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableAll,
			Reports: []rotateTableReport{
				{Table: rotateTableUpstream, Verified: true, PendingBefore: 2, Scanned: 2, Updated: 0, Remaining: 2},
			},
			Err: errors.New("check table account_access_token_quota existence: connection reset"),
		})
		summary := out.String()
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (aborted on error). Do NOT retire previous master keys.")
		require.NotContains(t, summary, "2 legacy rows still remaining")
	})

	t.Run("dry-run abort marks unverified table and prints incomplete", func(t *testing.T) {
		var out bytes.Buffer
		printRotateReports(&out, rotateReportSummary{
			Edition:     config.Edition,
			ActiveKeyID: "v2",
			Scope:       rotateTableAll,
			DryRun:      true,
			Reports: []rotateTableReport{
				{Table: rotateTableUpstream, Verified: true, PendingBefore: 1, SampleChecked: 1},
				{Table: rotateTableQuota, Verified: false, PendingBefore: 4, SampleChecked: 0},
			},
			Err: errors.New("dry-run sample decrypt in account_access_token_quota failed"),
		})
		summary := out.String()
		require.Contains(t, summary, "pending=4 sample_verified=0 status=aborted")
		require.Contains(t, summary, "Verification (edition="+config.Edition+", scope=all): INCOMPLETE (dry-run aborted on error).")
	})
}

type fakeSQLStateError struct {
	code string
}

func (e fakeSQLStateError) Error() string    { return "pg error " + e.code }
func (e fakeSQLStateError) SQLState() string { return e.code }
