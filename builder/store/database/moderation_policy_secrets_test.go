package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

func TestModerationSecretsEncryptedAtRest(t *testing.T) {
	row := ModerationPolicyRow{ID: 1}
	row.Settings.AccessKeyID = "access-key-id"
	row.Settings.AccessKeySecret = "access-key-secret"
	require.NoError(t, encryptModerationSecrets(&row))
	require.True(t, strings.HasPrefix(row.EncryptedSecrets, "v2:"))
	require.NotContains(t, row.EncryptedSecrets, "access-key")
	require.Empty(t, row.Settings.AccessKeyID)
	require.Empty(t, row.Settings.AccessKeySecret)
	settings, err := json.Marshal(row.Settings)
	require.NoError(t, err)
	require.NotContains(t, string(settings), "access-key")

	loaded := ModerationPolicyRow{ID: 1, EncryptedSecrets: row.EncryptedSecrets, CredentialVersion: row.CredentialVersion}
	require.NoError(t, decryptModerationSecrets(&loaded))
	require.Equal(t, "access-key-id", loaded.Settings.AccessKeyID)
	require.Equal(t, "access-key-secret", loaded.Settings.AccessKeySecret)
}

func TestModerationConnectionTokenEncryptedAtRest(t *testing.T) {
	row := ModerationConnectionRow{ID: 42}
	require.NoError(t, encryptModerationConnectionToken(&row, "secret-token"))
	require.True(t, strings.HasPrefix(row.EncryptedToken, "v2:"))
	require.NotContains(t, row.EncryptedToken, "secret-token")
	token, err := row.DecryptedToken()
	require.NoError(t, err)
	require.Equal(t, "secret-token", token)
	require.True(t, row.View().CredentialConfigured)

	require.NoError(t, encryptModerationConnectionToken(&row, ""))
	require.Empty(t, row.EncryptedToken)
	token, err = row.DecryptedToken()
	require.NoError(t, err)
	require.Empty(t, token)
	require.False(t, row.View().CredentialConfigured)
}

type moderationConnInterleaveHook struct {
	afterSelect  func(ctx context.Context)
	updateSQLs   []string
	selectFired  bool
	captureQuery bool
}

func (h *moderationConnInterleaveHook) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (h *moderationConnInterleaveHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
	if h.captureQuery && strings.HasPrefix(event.Query, "UPDATE ") && strings.Contains(event.Query, "moderation_connections") {
		h.updateSQLs = append(h.updateSQLs, event.Query)
	}
	if !h.selectFired && h.afterSelect != nil &&
		strings.HasPrefix(event.Query, "SELECT ") && strings.Contains(event.Query, "moderation_connections") {
		h.selectFired = true
		h.afterSelect(ctx)
	}
}

func TestUpdateModerationConnection_PreservesConcurrentRotation(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open(sqliteshim.ShimName, "file:"+uuid.NewString()+"?mode=memory&cache=shared")
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, sqlitedialect.New())
	t.Cleanup(func() { _ = bunDB.Close() })

	_, err = bunDB.ExecContext(ctx, `CREATE TABLE moderation_connections (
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
	)`)
	require.NoError(t, err)

	prevDB := GetDB()
	SetDB(&DB{Operator: Operator{Core: bunDB}, BunDB: bunDB})
	t.Cleanup(func() { SetDB(prevDB) })

	v1Key := []byte("opencsg-credential-dev-key-00001")
	v2Key := []byte(strings.Repeat("9", 32))
	v1Cipher, err := cryptox.NewCipher(cryptox.Config{
		MasterKey:  v1Key,
		Salt:       []byte(CredentialStorageSalt),
		InfoPrefix: CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)
	v2Ring, err := cryptox.NewKeyRing(cryptox.KeyRingConfig{
		ActiveKeyID: "v2",
		Keys:        map[string][]byte{"v2": v2Key},
		Salt:        []byte(CredentialStorageSalt),
		InfoPrefix:  CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)

	v1Ciphertext, err := v1Cipher.EncryptString("conn-bearer-secret", CredentialPurposeModerationConnectionToken, "7")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(v1Ciphertext, "v1:"))
	v2Ciphertext, err := v2Ring.EncryptString("conn-bearer-secret", CredentialPurposeModerationConnectionToken, "7")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(v2Ciphertext, "v2:v2:"))

	_, err = bunDB.ExecContext(ctx,
		`INSERT INTO moderation_connections (id, name, url, model, protocols, enabled, encrypted_token, credential_version)
		 VALUES (7, 'old-name', 'https://guard.example/v1', 'guard-m1', '["openai"]', 1, ?, 1)`,
		v1Ciphertext,
	)
	require.NoError(t, err)

	var rotateErr error
	hook := &moderationConnInterleaveHook{
		captureQuery: true,
		afterSelect: func(hookCtx context.Context) {
			// Simulate online key rotation committing from another session between SELECT and UPDATE.
			_, rotateErr = sqlDB.ExecContext(hookCtx,
				`UPDATE moderation_connections SET encrypted_token = ?, credential_version = 1 WHERE id = 7`,
				v2Ciphertext,
			)
		},
	}
	bunDB.AddQueryHook(hook)

	// 1. Name-only update must exclude encrypted_token and credential_version so v2 ciphertext is preserved
	// and the returned row reflects the refreshed rotated state.
	returned, err := UpdateModerationConnection(ctx, 7, types.ModerationConnectionInput{
		Name:      "renamed-conn",
		URL:       "https://guard.example/v1",
		Model:     "guard-m1",
		Protocols: []string{"openai"},
		Enabled:   true,
	})
	require.NoError(t, err)
	require.NoError(t, rotateErr)
	require.True(t, hook.selectFired)
	require.Len(t, hook.updateSQLs, 1)
	require.NotContains(t, hook.updateSQLs[0], "encrypted_token")
	require.NotContains(t, hook.updateSQLs[0], "credential_version")
	require.Equal(t, "renamed-conn", returned.Name)
	require.Equal(t, v2Ciphertext, returned.EncryptedToken)
	require.Equal(t, 1, returned.CredentialVersion)
	require.True(t, returned.View().CredentialConfigured)

	reloaded, err := GetModerationConnection(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, "renamed-conn", reloaded.Name)
	require.Equal(t, v2Ciphertext, reloaded.EncryptedToken)
	require.Equal(t, 1, reloaded.CredentialVersion)

	plain, err := v2Ring.DecryptString(reloaded.EncryptedToken, CredentialPurposeModerationConnectionToken, "7")
	require.NoError(t, err)
	require.Equal(t, "conn-bearer-secret", plain)

	// 2. Concurrent token clear between SELECT and UPDATE must be reflected in returned View().
	hook.captureQuery = false
	hook.selectFired = false
	hook.afterSelect = func(hookCtx context.Context) {
		_, rotateErr = sqlDB.ExecContext(hookCtx,
			`UPDATE moderation_connections SET encrypted_token = '', credential_version = 0 WHERE id = 7`,
		)
	}
	afterConcurrentClear, err := UpdateModerationConnection(ctx, 7, types.ModerationConnectionInput{
		Name:      "renamed-after-clear",
		URL:       "https://guard.example/v1",
		Model:     "guard-m1",
		Protocols: []string{"openai"},
		Enabled:   true,
	})
	require.NoError(t, err)
	require.NoError(t, rotateErr)
	require.Empty(t, afterConcurrentClear.EncryptedToken)
	require.Zero(t, afterConcurrentClear.CredentialVersion)
	require.False(t, afterConcurrentClear.View().CredentialConfigured)

	// 3. Explicit token update still persists the newly encrypted token and version.
	hook.afterSelect = nil
	updated, err := UpdateModerationConnection(ctx, 7, types.ModerationConnectionInput{
		Name:      "renamed-conn",
		URL:       "https://guard.example/v1",
		Model:     "guard-m1",
		Protocols: []string{"openai"},
		Enabled:   true,
		Token:     "replacement-secret",
	})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(updated.EncryptedToken, "v2:"))
	decrypted, err := updated.DecryptedToken()
	require.NoError(t, err)
	require.Equal(t, "replacement-secret", decrypted)

	// 4. ClearToken still wipes encrypted_token and resets credential_version to 0.
	cleared, err := UpdateModerationConnection(ctx, 7, types.ModerationConnectionInput{
		Name:       "renamed-conn",
		URL:        "https://guard.example/v1",
		Model:      "guard-m1",
		Protocols:  []string{"openai"},
		Enabled:    true,
		ClearToken: true,
	})
	require.NoError(t, err)
	require.Empty(t, cleared.EncryptedToken)
	require.Zero(t, cleared.CredentialVersion)

	// 5. Concurrent deletion between SELECT and UPDATE must return ErrModerationConnectionNotFound.
	hook.selectFired = false
	hook.afterSelect = func(hookCtx context.Context) {
		_, rotateErr = sqlDB.ExecContext(hookCtx, `DELETE FROM moderation_connections WHERE id = 7`)
	}
	_, err = UpdateModerationConnection(ctx, 7, types.ModerationConnectionInput{
		Name:      "ghost-update",
		URL:       "https://guard.example/v1",
		Model:     "guard-m1",
		Protocols: []string{"openai"},
		Enabled:   true,
	})
	require.NoError(t, rotateErr)
	require.ErrorIs(t, err, ErrModerationConnectionNotFound)
}
