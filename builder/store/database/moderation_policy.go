package database

import (
	"context"
	"database/sql"
	"errors"

	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

var ErrPolicyConflict = errors.New("moderation policy was updated by another administrator")

// ModerationPolicyRow stores one version of the settings and selected upstream IDs.
// Connection details remain with their owner (deployment configuration or upstream store).
type ModerationPolicyRow struct {
	ID       int64 `bun:",pk"`
	Revision int64
	Settings config.SensitiveCheckConfig      `bun:",type:jsonb"`
	Models   map[string]types.ModerationModel `bun:",type:jsonb"`
}

func ModerationPolicyRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := GetDB().Core.NewSelect().Model((*ModerationPolicyRow)(nil)).Column("revision").Where("id = 1").Scan(ctx, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return revision, err
}

func LoadModerationPolicy(ctx context.Context, base *config.Config) (ModerationPolicyRow, error) {
	var row ModerationPolicyRow
	err := GetDB().Core.NewSelect().Model(&row).Where("id = 1").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return ModerationPolicyRow{ID: 1, Settings: base.SensitiveCheck, Models: map[string]types.ModerationModel{}}, nil
	}
	if err != nil {
		return row, err
	}
	// Legacy secrets and connection URLs are owned by deployment configuration.
	row.Settings.AccessKeyID, row.Settings.AccessKeySecret = base.SensitiveCheck.AccessKeyID, base.SensitiveCheck.AccessKeySecret
	row.Settings.LLM.Guard = base.SensitiveCheck.LLM.Guard
	row.Settings.LLM.GuardStream = base.SensitiveCheck.LLM.GuardStream
	row.Settings.PromptInjection.Model = base.SensitiveCheck.PromptInjection.Model
	return row, nil
}

func SaveModerationPolicy(ctx context.Context, row ModerationPolicyRow) error {
	previous := row.Revision
	row.Revision++
	row.Settings.AccessKeyID, row.Settings.AccessKeySecret = "", ""
	row.Settings.LLM.Guard, row.Settings.LLM.GuardStream, row.Settings.PromptInjection.Model = config.ModelConfig{}, config.ModelConfig{}, config.ModelConfig{}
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
