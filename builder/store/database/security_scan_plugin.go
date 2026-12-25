package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// SecurityScanPluginInstance identifies an installed local scanner binary.
type SecurityScanPluginInstance struct {
	bun.BaseModel    `bun:"table:security_scan_plugin_instances"`
	ID               int64           `bun:",pk,autoincrement" json:"id"`
	Name             string          `bun:",notnull,unique" json:"name"`
	Version          string          `bun:",notnull" json:"version"`
	PackageDigest    string          `bun:",notnull" json:"package_digest"`
	InstallSource    string          `bun:",notnull" json:"install_source"`
	Verification     string          `bun:",notnull" json:"verification"`
	ConfigJSON       json.RawMessage `bun:"type:jsonb,notnull" json:"-"`
	Enabled          bool            `bun:",notnull" json:"enabled"`
	ConfigVersion    int64           `bun:",notnull" json:"config_version"`
	ProtocolVersion  string          `bun:",notnull" json:"protocol_version"`
	CapabilitiesJSON json.RawMessage `bun:"type:jsonb,notnull" json:"-"`
	CreatedAt        time.Time       `bun:",nullzero,notnull,skipupdate,default:current_timestamp" json:"created_at"`
	UpdatedAt        time.Time       `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// PluginEnabled uses the scan store's connection so dispatch checks stay
// within the transaction that holds the deployment and task locks.
func (s *SecurityScanStore) PluginEnabled(ctx context.Context, name string) (bool, error) {
	return s.db.Core.NewSelect().Model((*SecurityScanPluginInstance)(nil)).
		Where("name = ? AND enabled = TRUE", name).Exists(ctx)
}

type SecurityScanPluginStore struct{ db *DB }

func NewSecurityScanPluginStore() *SecurityScanPluginStore {
	return &SecurityScanPluginStore{db: defaultDB}
}

func NewSecurityScanPluginStoreWithDB(db *DB) *SecurityScanPluginStore {
	return &SecurityScanPluginStore{db: db}
}

func (s *SecurityScanPluginStore) Create(ctx context.Context, plugin *SecurityScanPluginInstance) error {
	_, err := s.db.Operator.Core.NewInsert().Model(plugin).Exec(ctx)
	if err != nil {
		return fmt.Errorf("create security scan plugin: %w", err)
	}
	return nil
}

func (s *SecurityScanPluginStore) Get(ctx context.Context, id int64) (*SecurityScanPluginInstance, error) {
	var plugin SecurityScanPluginInstance
	err := s.db.Core.NewSelect().Model(&plugin).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &plugin, nil
}

func (s *SecurityScanPluginStore) List(ctx context.Context, enabledOnly bool) ([]SecurityScanPluginInstance, error) {
	var plugins []SecurityScanPluginInstance
	q := s.db.Core.NewSelect().Model(&plugins).Order("id ASC")
	if enabledOnly {
		q = q.Where("enabled = TRUE")
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list security scan plugins: %w", err)
	}
	return plugins, nil
}

// Update uses the previous version as an optimistic concurrency guard. Every
// change creates a new configuration version for future scan jobs.
func (s *SecurityScanPluginStore) Update(ctx context.Context, plugin *SecurityScanPluginInstance, previousVersion int64) error {
	result, err := s.db.Operator.Core.NewUpdate().Model(plugin).
		Column("name", "version", "package_digest", "install_source", "verification", "config_json", "enabled", "config_version", "protocol_version", "capabilities_json", "updated_at").
		Where("id = ? AND config_version = ?", plugin.ID, previousVersion).Exec(ctx)
	if err != nil {
		return fmt.Errorf("update security scan plugin: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SecurityScanPluginStore) Delete(ctx context.Context, id int64) error {
	result, err := s.db.Operator.Core.NewDelete().Model((*SecurityScanPluginInstance)(nil)).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return fmt.Errorf("delete security scan plugin: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("security scan plugin not found")
	}
	return nil
}
