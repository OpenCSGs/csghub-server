package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// Upstream represents a single upstream endpoint linked to an LLMConfig.
type Upstream struct {
	bun.BaseModel `bun:"table:ai_gateway_upstreams"`

	ReasoningConfig *types.UpstreamReasoningConfig `bun:",type:jsonb,nullzero" json:"reasoning_config,omitempty"`

	ID                    int64                `bun:",pk,autoincrement" json:"id"`
	LLMConfigID           int64                `bun:",notnull" json:"llm_config_id"`
	URL                   string               `bun:",notnull" json:"url"`
	Weight                int                  `bun:",notnull,default:1" json:"weight"`
	Enabled               bool                 `bun:",notnull,default:true" json:"enabled"`
	ModelName             string               `bun:",nullzero" json:"model_name"`
	AuthHeader            string               `bun:"-" json:"auth_header"`
	EncryptedAuthHeader   string               `bun:"column:auth_header,nullzero" json:"-"`
	CredentialVersion     int                  `bun:",notnull,default:0" json:"-"`
	Provider              string               `bun:",nullzero" json:"provider"`
	HealthCheckEnabled    bool                 `bun:",notnull,default:false" json:"health_check_enabled"`
	CircuitBreakerEnabled bool                 `bun:",notnull,default:false" json:"circuit_breaker_enabled"`
	Source                types.UpstreamSource `bun:",notnull,default:external" json:"source"`
	SourceID              int64                `bun:",notnull,default:0" json:"source_id"`
	// IsFullURL marks the URL as a complete endpoint URL that must be used
	// as-is. When false, the URL is a base URL and the client protocol path
	// is appended for natively supported API formats.
	IsFullURL bool `bun:",notnull,default:false" json:"is_full_url"`
	// Priority is the routing channel tier of this upstream: higher numbers
	// are preferred for non-low-priority callers. Zero (the default) marks
	// the low-priority channel every caller may reach.
	Priority int `bun:",notnull,default:0" json:"priority"`
	// SupportedEndpoints maps a protocol (chat/responses/messages/systemone/
	// realtime/decisions) to an optional per-protocol endpoint URL; an empty
	// value means "use the main URL field". Realtime endpoints may use ws(s).
	SupportedEndpoints map[types.ApiFormat]string     `bun:",type:jsonb,nullzero" json:"supported_endpoints,omitempty"`
	Tags               map[string]string              `bun:",type:jsonb,nullzero" json:"tags,omitempty"`
	Metadata           *types.UpstreamMetadata        `bun:",type:jsonb,nullzero" json:"metadata,omitempty"`
	CapacityPolicy     *types.CapacityPolicy          `bun:",type:jsonb,nullzero" json:"capacity_policy,omitempty"`
	HealthState        *AIGatewayUpstreamHealthState  `bun:"rel:has-one,join:id=upstream_id" json:"health_state,omitempty"`
	CircuitState       *AIGatewayUpstreamCircuitState `bun:"rel:has-one,join:id=upstream_id" json:"circuit_state,omitempty"`
	times
}

// EffectiveSampleEndpoint resolves the concrete endpoint a health check or
// connection test should probe for this upstream (see
// commontypes.ResolveSampleEndpoint): full URLs and URLs already carrying a
// protocol path are used as-is; base URLs declared with API formats (or
// CSGHub-hosted deploys, which default to chat) get the protocol's standard
// path appended.
func (u *Upstream) EffectiveSampleEndpoint() string {
	return types.UpstreamConfig{
		URL:                u.URL,
		IsFullURL:          u.IsFullURL,
		Source:             u.Source,
		SupportedEndpoints: u.SupportedEndpoints,
		Metadata:           u.Metadata,
	}.EffectiveSampleEndpoint()
}

// UpstreamStore is the data access interface for upstreams.
type UpstreamStore interface {
	// Create creates a new upstream.
	Create(ctx context.Context, upstream *Upstream) error
	// Update updates an existing upstream.
	Update(ctx context.Context, upstream *Upstream) error
	// Delete deletes an upstream by ID.
	Delete(ctx context.Context, id int64) error
	// GetByID returns an upstream by ID.
	GetByID(ctx context.Context, id int64) (*Upstream, error)
	// ListByLLMConfigID returns all upstreams for a given llm_config.
	ListByLLMConfigID(ctx context.Context, llmConfigID int64) ([]*Upstream, error)
	// ListAllEnabled returns all enabled upstreams across all llm_configs.
	ListAllEnabled(ctx context.Context) ([]*Upstream, error)
	// ListHealthCheckEnabled returns all enabled upstreams with
	// health_check_enabled=true whose LLM config still exists and is enabled
	// (inner join on llm_configs).
	ListHealthCheckEnabled(ctx context.Context) ([]*Upstream, error)
	// DeleteByLLMConfigID deletes all upstreams for a given llm_config.
	DeleteByLLMConfigID(ctx context.Context, llmConfigID int64) error
	// GetBySourceID returns the upstream for a given source and source_id (e.g. csghub deploy).
	// Returns (nil, nil) when no matching upstream exists.
	GetBySourceID(ctx context.Context, source types.UpstreamSource, sourceID int64) (*Upstream, error)
	// GetLLMConfigIDBySourceID resolves the llm_config_id for a csghub deploy
	// upstream, verifying that the referenced llm_configs row still exists.
	// The inner join guarantees consistency: orphaned upstreams whose
	// llm_config has been deleted yield no row. Returns (0, nil) in that case.
	GetLLMConfigIDBySourceID(ctx context.Context, source types.UpstreamSource, sourceID int64) (int64, error)
	// UpsertInternalDeployTarget creates or updates an internal deploy upstream.
	// It looks up an existing upstream by source + source_id; if found, only
	// source-owned fields (URL, ModelName, Metadata, Enabled, etc.) are updated.
	// If not found, a new upstream is inserted.
	UpsertInternalDeployTarget(ctx context.Context, upstream *Upstream) error
	// ListEnabledBySource returns all enabled upstreams for a given source.
	ListEnabledBySource(ctx context.Context, source types.UpstreamSource) ([]*Upstream, error)
	// ListEnabledByLogicalModelIDs returns all enabled upstreams whose
	// llm_config_id is in the given set of logical model IDs.
	ListEnabledByLogicalModelIDs(ctx context.Context, modelIDs []int64) ([]*Upstream, error)
	// MapUpstreamIDsToLLMConfigIDs resolves llm_config_id for the given
	// upstream IDs. Upstream IDs that do not exist (or whose llm_config was
	// deleted) are simply absent from the returned map.
	MapUpstreamIDsToLLMConfigIDs(ctx context.Context, upstreamIDs []int64) (map[int64]int64, error)
}

type upstreamStoreImpl struct {
	db *DB
}

// NewUpstreamStore creates a new UpstreamStore with the default DB.
func NewUpstreamStore(cfg *config.Config) UpstreamStore {
	return &upstreamStoreImpl{db: defaultDB}
}

// NewUpstreamStoreWithDB creates a new UpstreamStore with a given DB.
func NewUpstreamStoreWithDB(db *DB, _ *config.Config) UpstreamStore {
	return &upstreamStoreImpl{db: db}
}

// Create explicitly encrypts the external credential before inserting the upstream.
func (s *upstreamStoreImpl) Create(ctx context.Context, upstream *Upstream) error {
	if err := s.defaultReasoningConfig(ctx, upstream); err != nil {
		return err
	}
	if err := upstream.encryptCredentials(); err != nil {
		return err
	}
	res, err := s.db.Core.NewInsert().Model(upstream).Exec(ctx)
	if err != nil {
		return fmt.Errorf("create upstream: %w", err)
	}
	if err := assertAffectedOneRow(res, err); err != nil {
		return fmt.Errorf("create upstream: %w", err)
	}
	return nil
}

// Update explicitly encrypts the external credential before updating the upstream.
func (s *upstreamStoreImpl) Update(ctx context.Context, upstream *Upstream) error {
	if err := upstream.encryptCredentials(); err != nil {
		return err
	}
	_, err := s.db.Core.NewUpdate().Model(upstream).WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("update upstream: %w", err)
	}
	return nil
}

func (s *upstreamStoreImpl) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewDelete().Model((*Upstream)(nil)).Where("upstream.id = ?", id).Exec(ctx)
	return err
}

// GetByID explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) GetByID(ctx context.Context, id int64) (*Upstream, error) {
	var u Upstream
	err := s.db.Core.NewSelect().Model(&u).Where("upstream.id = ?", id).Relation("HealthState").Relation("CircuitState").Scan(ctx)
	if err == nil {
		err = u.decryptCredentials()
	}
	if err != nil {
		return nil, fmt.Errorf("get upstream by id: %w", err)
	}
	return &u, nil
}

// ListByLLMConfigID explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) ListByLLMConfigID(ctx context.Context, llmConfigID int64) ([]*Upstream, error) {
	var upstreams []*Upstream
	err := s.db.Core.NewSelect().Model(&upstreams).Where("upstream.llm_config_id = ?", llmConfigID).Relation("HealthState").Relation("CircuitState").Order("upstream.id ASC").Scan(ctx)
	if err == nil {
		err = decryptUpstreams(upstreams)
	}
	if err != nil {
		return nil, fmt.Errorf("list upstreams by llm_config_id: %w", err)
	}
	return upstreams, nil
}

// ListAllEnabled explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) ListAllEnabled(ctx context.Context) ([]*Upstream, error) {
	var upstreams []*Upstream
	err := s.db.Core.NewSelect().Model(&upstreams).Where("enabled = true").Order("id ASC").Scan(ctx)
	if err == nil {
		err = decryptUpstreams(upstreams)
	}
	if err != nil {
		return nil, fmt.Errorf("list all enabled upstreams: %w", err)
	}
	return upstreams, nil
}

// ListHealthCheckEnabled explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) ListHealthCheckEnabled(ctx context.Context) ([]*Upstream, error) {
	var upstreams []*Upstream
	err := s.db.Core.NewSelect().Model(&upstreams).
		Join("JOIN llm_configs AS c ON c.id = upstream.llm_config_id").
		Where("upstream.enabled = true").
		Where("upstream.health_check_enabled = true").
		Where("c.enabled = true").
		Order("upstream.id ASC").
		Scan(ctx)
	if err == nil {
		err = decryptUpstreams(upstreams)
	}
	if err != nil {
		return nil, fmt.Errorf("list health check enabled upstreams: %w", err)
	}
	return upstreams, nil
}

func (s *upstreamStoreImpl) DeleteByLLMConfigID(ctx context.Context, llmConfigID int64) error {
	_, err := s.db.Core.NewDelete().Model((*Upstream)(nil)).Where("llm_config_id = ?", llmConfigID).Exec(ctx)
	return err
}

// GetBySourceID explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) GetBySourceID(ctx context.Context, source types.UpstreamSource, sourceID int64) (*Upstream, error) {
	var u Upstream
	err := s.db.Core.NewSelect().Model(&u).
		Where("source = ?", source).
		Where("source_id = ?", sourceID).
		Relation("HealthState").
		Relation("CircuitState").
		Limit(1).
		Scan(ctx)
	if err == nil {
		err = u.decryptCredentials()
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get upstream by source %q source_id %d: %w", source, sourceID, err)
	}
	return &u, nil
}

// sourceOwnedColumns are the columns that the deploy sync is allowed to
// overwrite when updating an existing internal upstream. UI-configured fields
// (health_check_enabled, circuit_breaker_enabled, capacity_policy, tags, etc.)
// are deliberately excluded so that admin settings survive re-syncs.
var sourceOwnedColumns = []string{
	"url", "model_name", "provider", "enabled",
	"metadata", "source", "source_id", "llm_config_id", "updated_at",
}

// UpsertInternalDeployTarget encrypts credentials on insert or when their owner changes.
func (s *upstreamStoreImpl) UpsertInternalDeployTarget(ctx context.Context, upstream *Upstream) error {
	existing, err := s.GetBySourceID(ctx, upstream.Source, upstream.SourceID)
	if err != nil {
		return fmt.Errorf("upsert internal deploy target: lookup existing: %w", err)
	}
	if existing != nil {
		// Update only source-owned fields on the existing row. Source and
		// SourceID are copied too — they match the lookup key today, but
		// copying them keeps the update correct if the lookup logic changes
		// and avoids silently persisting stale values.
		rebindCredential := existing.LLMConfigID != upstream.LLMConfigID
		existing.URL = upstream.URL
		existing.ModelName = upstream.ModelName
		existing.Provider = upstream.Provider
		existing.Enabled = upstream.Enabled
		existing.Metadata = upstream.Metadata
		existing.Source = upstream.Source
		existing.SourceID = upstream.SourceID
		existing.LLMConfigID = upstream.LLMConfigID
		columns := sourceOwnedColumns
		if rebindCredential {
			if err := existing.encryptCredentials(); err != nil {
				return err
			}
			columns = append(append([]string{}, columns...), "auth_header", "credential_version")
		}
		_, err := s.db.Core.NewUpdate().
			Model(existing).
			Column(columns...).
			WherePK().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("upsert internal deploy target: update: %w", err)
		}
		// Copy the ID back so the caller has the persisted ID.
		upstream.ID = existing.ID
		return nil
	}
	// Create new upstream.
	if err := s.defaultReasoningConfig(ctx, upstream); err != nil {
		return err
	}
	if err := upstream.encryptCredentials(); err != nil {
		return err
	}
	res, err := s.db.Core.NewInsert().Model(upstream).Exec(ctx)
	if err != nil {
		return fmt.Errorf("upsert internal deploy target: create: %w", err)
	}
	if err := assertAffectedOneRow(res, err); err != nil {
		return fmt.Errorf("upsert internal deploy target: create: %w", err)
	}
	return nil
}

// ListEnabledBySource explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) ListEnabledBySource(ctx context.Context, source types.UpstreamSource) ([]*Upstream, error) {
	var upstreams []*Upstream
	err := s.db.Core.NewSelect().Model(&upstreams).
		Where("source = ?", source).
		Where("enabled = true").
		Order("id ASC").
		Scan(ctx)
	if err == nil {
		err = decryptUpstreams(upstreams)
	}
	if err != nil {
		return nil, fmt.Errorf("list enabled upstreams by source %q: %w", source, err)
	}
	return upstreams, nil
}

// ListEnabledByLogicalModelIDs explicitly restores upstream credentials after database reads.
func (s *upstreamStoreImpl) ListEnabledByLogicalModelIDs(ctx context.Context, modelIDs []int64) ([]*Upstream, error) {
	if len(modelIDs) == 0 {
		return nil, nil
	}
	var upstreams []*Upstream
	err := s.db.Core.NewSelect().Model(&upstreams).
		Where("llm_config_id IN (?)", bun.In(modelIDs)).
		Where("enabled = true").
		Order("llm_config_id").
		Order("id").
		Scan(ctx)
	if err == nil {
		err = decryptUpstreams(upstreams)
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return upstreams, nil
}

func (s *upstreamStoreImpl) MapUpstreamIDsToLLMConfigIDs(ctx context.Context, upstreamIDs []int64) (map[int64]int64, error) {
	result := make(map[int64]int64, len(upstreamIDs))
	if len(upstreamIDs) == 0 {
		return result, nil
	}
	var rows []Upstream
	err := s.db.Core.NewSelect().
		Column("id", "llm_config_id").
		Model(&rows).
		Where("id IN (?)", bun.In(upstreamIDs)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("map upstream ids to llm_config ids: %w", err)
	}
	for _, r := range rows {
		result[r.ID] = r.LLMConfigID
	}
	return result, nil
}

// GetLLMConfigIDBySourceID resolves the llm_config_id for a csghub deploy
// upstream, verifying that the referenced llm_configs row still exists.
// The inner join guarantees consistency: orphaned upstreams whose
// llm_config has been deleted yield no row. Returns (0, nil) in that case.
func (s *upstreamStoreImpl) GetLLMConfigIDBySourceID(ctx context.Context, source types.UpstreamSource, sourceID int64) (int64, error) {
	var id int64
	err := s.db.Core.NewSelect().
		TableExpr("ai_gateway_upstreams AS u").
		Column("u.llm_config_id").
		Join("JOIN llm_configs AS c ON c.id = u.llm_config_id").
		Where("u.source = ?", source).
		Where("u.source_id = ?", sourceID).
		Limit(1).
		Scan(ctx, &id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("get llm_config_id by source %q source_id %d: %w", source, sourceID, err)
	}
	return id, nil
}

// encryptCredentials prepares storage fields explicitly before a credential write.
// Plaintext remains available in memory for existing callers and create responses.
func (t *Upstream) encryptCredentials() error {
	var err error
	t.EncryptedAuthHeader, err = encryptStoredCredential(t.AuthHeader, CredentialPurposeUpstreamAPIKey, credentialOwner(t.LLMConfigID))
	if err != nil {
		return err
	}
	t.CredentialVersion = credentialEncryptionVersion
	return nil
}

// decryptCredentials restores stored values explicitly after a successful query.
func (t *Upstream) decryptCredentials() error {
	var err error
	t.AuthHeader, err = decryptStoredCredential(t.EncryptedAuthHeader, t.CredentialVersion, CredentialPurposeUpstreamAPIKey, credentialOwner(t.LLMConfigID))
	return err
}

// decryptUpstreams restores credentials in the rows loaded by an explicit store query.
func decryptUpstreams(rows []*Upstream) error {
	for i := range rows {
		if err := rows[i].decryptCredentials(); err != nil {
			return err
		}
	}
	return nil
}

// defaultReasoningConfig snapshots a matching template only for new rows.
// Existing rows and explicitly supplied configurations are never overwritten.
func (s *upstreamStoreImpl) defaultReasoningConfig(ctx context.Context, upstream *Upstream) error {
	if upstream.ReasoningConfig != nil || (strings.TrimSpace(upstream.ModelName) == "" && upstream.LLMConfigID == 0) {
		return nil
	}
	var raw []byte
	err := s.db.Core.NewRaw(`SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles
 WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with(
   lower(COALESCE(NULLIF(btrim(?), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = ?), '')),
   lower(btrim(model)))
 ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(?))) DESC, id
 LIMIT 1`, upstream.ModelName, upstream.LLMConfigID, upstream.Provider).Scan(ctx, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find upstream reasoning template: %w", err)
	}
	var config types.UpstreamReasoningConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		slog.WarnContext(ctx, "skipping invalid upstream reasoning template", "model", upstream.ModelName, "error", err)
		return nil
	}
	if err := config.Validate(); err != nil {
		slog.WarnContext(ctx, "skipping invalid upstream reasoning template", "model", upstream.ModelName, "error", err)
		return nil
	}
	upstream.ReasoningConfig = &config
	return nil
}
