package database

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

var ErrModerationConnectionNotFound = errors.New("moderation connection not found")

// CredentialPurposeModerationConnectionToken scopes moderation_connections.encrypted_token encryption.
const CredentialPurposeModerationConnectionToken = "moderation-connection-token"

// ModerationConnectionRow stores an administrator-managed moderation endpoint.
// The bearer token is encrypted at rest and never selected into API responses.
type ModerationConnectionRow struct {
	bun.BaseModel     `bun:"table:moderation_connections"`
	ID                int64    `bun:",pk,autoincrement"`
	Name              string   `bun:",notnull"`
	URL               string   `bun:",notnull"`
	Model             string   `bun:",notnull"`
	Protocols         []string `bun:",type:jsonb,notnull"`
	Enabled           bool     `bun:",notnull"`
	EncryptedToken    string   `bun:",notnull"`
	CredentialVersion int      `bun:",notnull"`
	times
}

// View hides the credential and returns the public connection shape.
func (r ModerationConnectionRow) View() types.ModerationConnection {
	return types.ModerationConnection{
		ID: r.ID, Name: r.Name, URL: r.URL, Model: r.Model, Protocols: r.Protocols,
		Enabled: r.Enabled, CredentialConfigured: r.EncryptedToken != "",
		CreatedAt: r.CreatedAt.Unix(), UpdatedAt: r.UpdatedAt.Unix(),
	}
}

// DecryptedToken returns the stored bearer token, or empty when none is set.
func (r ModerationConnectionRow) DecryptedToken() (string, error) {
	if r.EncryptedToken == "" {
		return "", nil
	}
	return decryptStoredCredential(r.EncryptedToken, r.CredentialVersion, CredentialPurposeModerationConnectionToken, credentialOwner(r.ID))
}

func encryptModerationConnectionToken(row *ModerationConnectionRow, token string) error {
	if token == "" {
		row.EncryptedToken, row.CredentialVersion = "", 0
		return nil
	}
	encrypted, err := encryptStoredCredential(token, CredentialPurposeModerationConnectionToken, credentialOwner(row.ID))
	if err != nil {
		return err
	}
	row.EncryptedToken, row.CredentialVersion = encrypted, credentialEncryptionVersion
	return nil
}

func ListModerationConnections(ctx context.Context, enabledOnly bool, keyword string, after, limit int) ([]ModerationConnectionRow, error) {
	var rows []ModerationConnectionRow
	q := GetDB().Core.NewSelect().Model(&rows).Where("id > ?", after)
	if enabledOnly {
		q = q.Where("enabled")
	}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		q = q.Where("(strpos(lower(name), ?) > 0 OR strpos(lower(model), ?) > 0 OR strpos(lower(url), ?) > 0)",
			strings.ToLower(keyword), strings.ToLower(keyword), strings.ToLower(keyword))
	}
	err := q.OrderExpr("id ASC").Limit(limit).Scan(ctx)
	return rows, err
}

func GetModerationConnection(ctx context.Context, id int64) (*ModerationConnectionRow, error) {
	var row ModerationConnectionRow
	err := GetDB().Core.NewSelect().Model(&row).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrModerationConnectionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func CreateModerationConnection(ctx context.Context, input types.ModerationConnectionInput) (*ModerationConnectionRow, error) {
	return CreateModerationConnectionWithDB(ctx, GetDB().Core, input)
}

// CreateModerationConnectionWithDB creates a connection through the supplied
// executor so a first-time policy import can create it in the same transaction.
func CreateModerationConnectionWithDB(ctx context.Context, db bun.IDB, input types.ModerationConnectionInput) (*ModerationConnectionRow, error) {
	row := ModerationConnectionRow{
		Name: input.Name, URL: input.URL, Model: input.Model,
		Protocols: normalizeProtocols(input.Protocols), Enabled: input.Enabled,
	}
	if _, err := db.NewInsert().Model(&row).Exec(ctx); err != nil {
		return nil, err
	}
	// The encryption scope includes the generated ID, so encrypt after insert.
	if input.Token != "" {
		if err := encryptModerationConnectionToken(&row, input.Token); err != nil {
			return nil, err
		}
		if _, err := db.NewUpdate().Model(&row).Column("encrypted_token", "credential_version").WherePK().Exec(ctx); err != nil {
			return nil, err
		}
	}
	return &row, nil
}

func UpdateModerationConnection(ctx context.Context, id int64, input types.ModerationConnectionInput) (*ModerationConnectionRow, error) {
	row, err := GetModerationConnection(ctx, id)
	if err != nil {
		return nil, err
	}
	row.Name, row.URL, row.Model = input.Name, input.URL, input.Model
	row.Protocols, row.Enabled = normalizeProtocols(input.Protocols), input.Enabled
	update := GetDB().Core.NewUpdate().Model(row).WherePK()
	tokenModified := true
	switch {
	case input.ClearToken:
		if err := encryptModerationConnectionToken(row, ""); err != nil {
			return nil, err
		}
	case input.Token != "":
		if err := encryptModerationConnectionToken(row, input.Token); err != nil {
			return nil, err
		}
	default:
		// Preserve concurrent credential rotation or updates when token is unchanged.
		tokenModified = false
		update = update.ExcludeColumn("encrypted_token", "credential_version")
	}
	result, err := update.Exec(ctx)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return nil, ErrModerationConnectionNotFound
	}
	if !tokenModified {
		return GetModerationConnection(ctx, id)
	}
	return row, nil
}

func DeleteModerationConnection(ctx context.Context, id int64) error {
	result, err := GetDB().Core.NewDelete().Model((*ModerationConnectionRow)(nil)).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrModerationConnectionNotFound
	}
	return err
}

func normalizeProtocols(protocols []string) []string {
	out := make([]string, 0, len(protocols))
	seen := map[string]struct{}{}
	for _, protocol := range protocols {
		protocol = strings.ToLower(strings.TrimSpace(protocol))
		if protocol == "" {
			continue
		}
		if _, ok := seen[protocol]; ok {
			continue
		}
		seen[protocol] = struct{}{}
		out = append(out, protocol)
	}
	return out
}
