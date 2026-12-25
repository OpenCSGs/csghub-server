package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

var ErrPolicyConflict = errors.New("moderation policy was updated by another administrator")

const (
	// CredentialPurposeModerationPolicySecrets scopes moderation_policy_rows.encrypted_aliyun_secrets encryption.
	CredentialPurposeModerationPolicySecrets = "moderation-policy-secrets"
	// CredentialScopeModerationPolicySecrets is the fixed singleton scope for moderation policy secrets.
	CredentialScopeModerationPolicySecrets = "1"
	// moderationSettingsVersion marks rows written after the source/Aliyun
	// settings were moved into the database. Older rows keep deployment values
	// for fields they do not contain, without overriding explicit false or 0.
	moderationSettingsVersion = 1
)

// ModerationSecrets is the encrypted, write-only part of the policy.
type ModerationSecrets struct {
	AccessKeyID     string `json:"access_key_id"`
	AccessKeySecret string `json:"access_key_secret"`
}

// ModerationPolicyRow stores one version of the settings and selected model
// resources. Connection details remain with their owner (deployment
// configuration, upstream store, serverless deployment or moderation
// connection).
type ModerationPolicyRow struct {
	ID                int64 `bun:",pk"`
	Revision          int64
	SettingsVersion   int                              `bun:",notnull"`
	Settings          config.SensitiveCheckConfig      `bun:",type:jsonb"`
	Models            map[string]types.ModerationModel `bun:",type:jsonb"`
	EncryptedSecrets  string                           `bun:",column:encrypted_aliyun_secrets,notnull"`
	CredentialVersion int                              `bun:",notnull"`
}

func ModerationPolicyRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := GetDB().Core.NewSelect().Model((*ModerationPolicyRow)(nil)).Column("revision").Where("id = 1").Scan(ctx, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return revision, err
}

// LoadModerationPolicyRow returns the stored policy and whether a row exists.
// When no row exists the deployment configuration is returned as revision 0.
func LoadModerationPolicyRow(ctx context.Context, base *config.Config) (ModerationPolicyRow, bool, error) {
	return loadModerationPolicyRowWithDB(ctx, GetDB().Core, base)
}

func loadModerationPolicyRowWithDB(ctx context.Context, db bun.IDB, base *config.Config) (ModerationPolicyRow, bool, error) {
	var row ModerationPolicyRow
	err := db.NewSelect().Model(&row).Where("id = 1").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return ModerationPolicyRow{ID: 1, Settings: base.SensitiveCheck, Models: map[string]types.ModerationModel{}}, false, nil
	}
	if err != nil {
		return row, false, err
	}
	if row.Models == nil {
		row.Models = map[string]types.ModerationModel{}
	}
	if err = decryptModerationSecrets(&row); err != nil {
		return row, true, err
	}
	if row.SettingsVersion < moderationSettingsVersion && row.Settings.AccessKeyID == "" && row.Settings.AccessKeySecret == "" {
		// Rows written before secrets were encrypted kept Aliyun credentials in
		// the deployment configuration. A current-version row with no
		// encrypted secret explicitly cleared them.
		row.Settings.AccessKeyID, row.Settings.AccessKeySecret = base.SensitiveCheck.AccessKeyID, base.SensitiveCheck.AccessKeySecret
	}
	if row.SettingsVersion < moderationSettingsVersion {
		mergeLegacySettings(&row.Settings, base.SensitiveCheck)
	}
	// The dictionary directory is deployment-owned: only the controlled
	// dictionary name is stored in the policy.
	row.Settings.DictDir = base.SensitiveCheck.DictDir
	// Legacy slots without a selected resource keep using the deployment model
	// connection. Slots with a resource are resolved on load/reload.
	if !row.Models["guard"].Configured() {
		row.Settings.LLM.Guard = base.SensitiveCheck.LLM.Guard
	}
	if !row.Models["guard_stream"].Configured() {
		row.Settings.LLM.GuardStream = base.SensitiveCheck.LLM.GuardStream
	}
	if !row.Models["model_safety"].Configured() {
		row.Settings.ModelSafety.Model = base.SensitiveCheck.ModelSafety.Model
	}
	if !row.Models["prompt_injection"].Configured() {
		row.Settings.PromptInjection.Model = base.SensitiveCheck.PromptInjection.Model
	}
	return row, true, nil
}

func LoadModerationPolicy(ctx context.Context, base *config.Config) (ModerationPolicyRow, error) {
	row, _, err := LoadModerationPolicyRow(ctx, base)
	return row, err
}

// mergeLegacySettings fills fields that earlier stored rows could not contain.
// Explicit false and 0 values are preserved for rows already at the current
// settings version; older rows have no way to express them.
func mergeLegacySettings(stored *config.SensitiveCheckConfig, base config.SensitiveCheckConfig) {
	if stored.AccessKeyID == "" && stored.AccessKeySecret == "" {
		stored.AccessKeyID, stored.AccessKeySecret = base.AccessKeyID, base.AccessKeySecret
	}
	if stored.Region == "" {
		stored.Region = base.Region
	}
	if stored.Endpoint == "" {
		stored.Endpoint = base.Endpoint
	}
	if stored.OSSBucket == "" {
		stored.OSSBucket = base.OSSBucket
	}
	if stored.ImageCheckScenario == "" {
		stored.ImageCheckScenario = base.ImageCheckScenario
	}
	if stored.DictDir == "" {
		stored.DictDir = base.DictDir
	}
	if stored.StaticDict == "" {
		stored.StaticDict = base.StaticDict
	}
	if stored.StreamCheckMode == "" {
		stored.StreamCheckMode = base.StreamCheckMode
	}
	if stored.MaxContentLength == 0 {
		stored.MaxContentLength = base.MaxContentLength
	}
	if stored.AsyncBufferMaxChars == 0 {
		stored.AsyncBufferMaxChars = base.AsyncBufferMaxChars
	}
	if stored.PromptMaxChunks == 0 {
		stored.PromptMaxChunks = base.PromptMaxChunks
	}
	if stored.ImageCheckMaxRefsPerComment == 0 {
		stored.ImageCheckMaxRefsPerComment = base.ImageCheckMaxRefsPerComment
	}
	if stored.CommentMediaMaxRefsPerComment == 0 {
		stored.CommentMediaMaxRefsPerComment = base.CommentMediaMaxRefsPerComment
	}
	if stored.MediaModerationMaxRefsPerComment == 0 {
		stored.MediaModerationMaxRefsPerComment = base.MediaModerationMaxRefsPerComment
	}
	if stored.MediaModerationPollInterval == 0 {
		stored.MediaModerationPollInterval = base.MediaModerationPollInterval
	}
	if stored.MediaModerationWorkflowTimeout == 0 {
		stored.MediaModerationWorkflowTimeout = base.MediaModerationWorkflowTimeout
	}
}

func decryptModerationSecrets(row *ModerationPolicyRow) error {
	if row.EncryptedSecrets == "" {
		return nil
	}
	plain, err := decryptStoredCredential(row.EncryptedSecrets, row.CredentialVersion, CredentialPurposeModerationPolicySecrets, CredentialScopeModerationPolicySecrets)
	if err != nil {
		return err
	}
	var secrets ModerationSecrets
	if err = json.Unmarshal([]byte(plain), &secrets); err != nil {
		return err
	}
	row.Settings.AccessKeyID, row.Settings.AccessKeySecret = secrets.AccessKeyID, secrets.AccessKeySecret
	return nil
}

func encryptModerationSecrets(row *ModerationPolicyRow) error {
	secrets := ModerationSecrets{AccessKeyID: row.Settings.AccessKeyID, AccessKeySecret: row.Settings.AccessKeySecret}
	row.Settings.AccessKeyID, row.Settings.AccessKeySecret = "", ""
	if secrets.AccessKeyID == "" && secrets.AccessKeySecret == "" {
		row.EncryptedSecrets, row.CredentialVersion = "", 0
		return nil
	}
	payload, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	encrypted, err := encryptStoredCredential(string(payload), CredentialPurposeModerationPolicySecrets, CredentialScopeModerationPolicySecrets)
	if err != nil {
		return err
	}
	row.EncryptedSecrets, row.CredentialVersion = encrypted, credentialEncryptionVersion
	return nil
}

// Connections are resolved from references or deployment settings on load.
// Never persist resolved headers in the unencrypted settings JSON.
func clearPolicyModels(s *config.SensitiveCheckConfig) {
	s.LLM.Guard = config.ModelConfig{}
	s.LLM.GuardStream = config.ModelConfig{}
	s.PromptInjection.Model = config.ModelConfig{}
	s.ModelSafety.Model = config.ModelConfig{}
}

// SaveModerationPolicy persists a new revision with optimistic locking.
func SaveModerationPolicy(ctx context.Context, row ModerationPolicyRow) error {
	previous := row.Revision
	row.Revision++
	row.SettingsVersion = moderationSettingsVersion
	clearPolicyModels(&row.Settings)
	if err := encryptModerationSecrets(&row); err != nil {
		return err
	}
	var result sql.Result
	var err error
	if previous == 0 {
		result, err = GetDB().Core.NewInsert().Model(&row).On("CONFLICT (id) DO NOTHING").Exec(ctx)
	} else {
		result, err = GetDB().Core.NewUpdate().Model(&row).WherePK().Where("revision = ?", previous).Exec(ctx)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrPolicyConflict
	}
	return err
}

// ModerationPolicyNeedsUpgrade reports whether a stored row predates the
// database-owned source and Aliyun settings.
func ModerationPolicyNeedsUpgrade(row ModerationPolicyRow) bool {
	return row.SettingsVersion < moderationSettingsVersion
}

// InitModerationPolicy serializes first-time creation and legacy-row migration
// in one transaction. build mutates the loaded row and may create connections
// through the provided transaction; any failure rolls back both the policy and
// those connections. A transaction-scoped advisory lock ensures concurrent
// Moderation instances do not import duplicate connections.
func InitModerationPolicy(
	ctx context.Context,
	base *config.Config,
	build func(ctx context.Context, tx bun.IDB, row *ModerationPolicyRow, create bool) error,
) (bool, error) {
	tx, err := GetDB().BunDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.NewRaw("SELECT pg_advisory_xact_lock(?)", int64(0x6d6f64706c696379)).Exec(ctx); err != nil {
		return false, err
	}
	row, found, err := loadModerationPolicyRowWithDB(ctx, tx, base)
	if err != nil {
		return false, err
	}
	if found && !ModerationPolicyNeedsUpgrade(row) {
		return false, nil
	}
	if err = build(ctx, tx, &row, !found); err != nil {
		return false, err
	}
	row.SettingsVersion = moderationSettingsVersion
	clearPolicyModels(&row.Settings)
	if err = encryptModerationSecrets(&row); err != nil {
		return false, err
	}
	if !found {
		row.ID = 1
		row.Revision = 1
		result, err := tx.NewInsert().Model(&row).On("CONFLICT (id) DO NOTHING").Exec(ctx)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, nil
		}
	} else {
		previous := row.Revision
		row.Revision++
		result, err := tx.NewUpdate().Model(&row).WherePK().Where("revision = ?", previous).Exec(ctx)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, ErrPolicyConflict
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
