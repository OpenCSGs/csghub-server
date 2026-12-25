package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

// EdgeNode is a CSGLite install registered to serve inference through the
// AI gateway edge tunnel.
type EdgeNode struct {
	bun.BaseModel `bun:"table:edge_nodes"`

	ID             int64                `bun:",pk,autoincrement" json:"id"`
	NodeUUID       string               `bun:",notnull" json:"node_uuid"`
	OwnerUUID      string               `bun:",notnull" json:"owner_uuid"`
	OwnerUsername  string               `bun:",notnull" json:"owner_username"`
	Name           string               `bun:",notnull" json:"name"`
	Hostname       string               `bun:",notnull" json:"hostname"`
	OS             string               `bun:"os,notnull" json:"os"`
	Arch           string               `bun:",notnull" json:"arch"`
	LiteVersion    string               `bun:",notnull" json:"lite_version"`
	Hardware       map[string]any       `bun:",type:jsonb,nullzero" json:"hardware"`
	TokenHash      string               `bun:",notnull" json:"-"`
	Status         types.EdgeNodeStatus `bun:",notnull" json:"status"`
	Disabled       bool                 `bun:",notnull" json:"disabled"`
	DisabledReason string               `bun:",notnull" json:"disabled_reason"`
	LastSeenAt     *time.Time           `bun:",nullzero" json:"last_seen_at"`
	LastOnlineAt   *time.Time           `bun:",nullzero" json:"last_online_at"`
	LastOfflineAt  *time.Time           `bun:",nullzero" json:"last_offline_at"`
	times
}

// EdgeNodeSession is one tunnel connection of a node.
type EdgeNodeSession struct {
	bun.BaseModel `bun:"table:edge_node_sessions"`

	ID               int64      `bun:",pk,autoincrement" json:"id"`
	NodeID           int64      `bun:",notnull" json:"node_id"`
	RelayAddr        string     `bun:",notnull" json:"relay_addr"`
	RemoteAddr       string     `bun:",notnull" json:"remote_addr"`
	ConnectedAt      time.Time  `bun:",notnull" json:"connected_at"`
	DisconnectedAt   *time.Time `bun:",nullzero" json:"disconnected_at"`
	DisconnectReason string     `bun:",notnull" json:"disconnect_reason"`
	times
}

// EdgeServingApplication asks to serve one local model of one node through
// the gateway. Its gateway upstream (source=lite, source_id=ID) exists only
// while it is approved or suspended.
type EdgeServingApplication struct {
	bun.BaseModel `bun:"table:edge_serving_applications"`

	ID                 int64                       `bun:",pk,autoincrement" json:"id"`
	NodeID             int64                       `bun:",notnull" json:"node_id"`
	Node               *EdgeNode                   `bun:"rel:belongs-to,join:node_id=id" json:"node,omitempty"`
	OwnerUUID          string                      `bun:",notnull" json:"owner_uuid"`
	OwnerUsername      string                      `bun:",notnull" json:"owner_username"`
	ModelName          string                      `bun:",notnull" json:"model_name"`
	PublicModelID      string                      `bun:",notnull" json:"public_model_id"`
	LocalModelID       string                      `bun:",notnull" json:"local_model_id"`
	FileSHA256         string                      `bun:"file_sha256,notnull" json:"file_sha256"`
	Quantization       string                      `bun:",notnull" json:"quantization"`
	ContextLength      int                         `bun:",notnull" json:"context_length"`
	Description        string                      `bun:",notnull" json:"description"`
	InferenceProtocols []string                    `bun:",type:jsonb,nullzero" json:"inference_protocols,omitempty"`
	MediaPrice         int64                       `bun:",notnull" json:"media_price"`
	PromptPrice        int64                       `bun:",notnull" json:"prompt_price"`
	CompletionPrice    int64                       `bun:",notnull" json:"completion_price"`
	Currency           string                      `bun:",notnull" json:"currency"`
	MaxConcurrency     int                         `bun:",notnull" json:"max_concurrency"`
	Status             types.EdgeApplicationStatus `bun:",notnull" json:"status"`
	CommissionRate     float64                     `bun:",notnull" json:"commission_rate"`
	ReviewerUUID       string                      `bun:",notnull" json:"reviewer_uuid"`
	ReviewerUsername   string                      `bun:",notnull" json:"reviewer_username"`
	ReviewMsg          string                      `bun:",notnull" json:"review_msg"`
	ReviewedAt         *time.Time                  `bun:",nullzero" json:"reviewed_at"`
	LLMConfigID        int64                       `bun:"llm_config_id,notnull" json:"llm_config_id"`
	Precheck           *types.EdgePrecheck         `bun:",type:jsonb,nullzero" json:"precheck"`
	// RuntimeState is the model's live state on its node (types.EdgeRuntime*),
	// written by the tunnel hub only when it changes.
	RuntimeState   string     `bun:",notnull,default:'offline'" json:"runtime_state"`
	RuntimeStateAt *time.Time `bun:",nullzero" json:"runtime_state_at"`
	times
}

// EdgeServingUsage is one metered request served by a node, with the amount
// and the owner's share frozen at request time (cents).
type EdgeServingUsage struct {
	bun.BaseModel `bun:"table:edge_serving_usages"`

	ID               int64     `bun:",pk,autoincrement" json:"id"`
	EventUUID        string    `bun:",notnull" json:"event_uuid"`
	ApplicationID    int64     `bun:",notnull" json:"application_id"`
	NodeID           int64     `bun:",notnull" json:"node_id"`
	OwnerUUID        string    `bun:",notnull" json:"owner_uuid"`
	CallerUUID       string    `bun:",notnull" json:"caller_uuid"`
	UpstreamID       int64     `bun:",notnull" json:"upstream_id"`
	PublicModelID    string    `bun:",notnull" json:"public_model_id"`
	PromptTokens     int64     `bun:",notnull" json:"prompt_tokens"`
	CompletionTokens int64     `bun:",notnull" json:"completion_tokens"`
	Amount           float64   `bun:",notnull" json:"amount"`
	CommissionRate   float64   `bun:",notnull" json:"commission_rate"`
	OwnerEarning     float64   `bun:",notnull" json:"owner_earning"`
	Currency         string    `bun:",notnull" json:"currency"`
	CreatedAt        time.Time `bun:",nullzero,notnull,skipupdate,default:current_timestamp" json:"created_at"`
	UpdatedAt        time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// EdgeServingStat holds one application's additive serving counters for one
// day (see migration edge_serving_stats).
type EdgeServingStat struct {
	bun.BaseModel `bun:"table:edge_serving_stats"`

	ApplicationID int64     `bun:",pk" json:"application_id"`
	Day           time.Time `bun:",pk,type:date" json:"day"`
	NodeID        int64     `bun:",notnull" json:"node_id"`
	PublicModelID string    `bun:",notnull" json:"public_model_id"`
	ServingCounters
	OnlineSeconds int64          `bun:",notnull" json:"online_seconds"`
	Extra         map[string]any `bun:",type:jsonb,nullzero" json:"extra,omitempty"`
	UpdatedAt     time.Time      `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// EdgeServingStatTotals is the sum of one application's EdgeServingStat
// counters over a window.
type EdgeServingStatTotals = ServingStatTotals

// edgeStatCounters are the columns AddServingStats adds up on conflict.
var edgeStatCounters = append(servingCounterColumns, "online_seconds")

// edgeStatSums selects the summed counters of a stats window.
const edgeStatSums = servingCounterSums + `,
	SUM(s.online_seconds) AS online_seconds, COUNT(DISTINCT s.node_id) AS nodes`

// EdgeServingPublication is everything an approval writes to the gateway
// catalogue: the model config (created when absent), the application's
// upstream and the caller-facing prices.
type EdgeServingPublication struct {
	Application *EdgeServingApplication
	LLMConfig   LLMConfig
	Upstream    Upstream
	Prices      []AccountPrice
}

// EdgeServingStore persists edge nodes, their tunnel sessions, serving
// applications and metered usage, and keeps the gateway upstreams of
// approved applications in step with them.
type EdgeServingStore interface {
	// UpsertNode creates the node or updates its descriptive fields and token
	// hash, keyed by node_uuid.
	UpsertNode(ctx context.Context, node *EdgeNode) (*EdgeNode, error)
	// FindNodeByUUID returns nil when the node does not exist.
	FindNodeByUUID(ctx context.Context, nodeUUID string) (*EdgeNode, error)
	FindNodeByID(ctx context.Context, id int64) (*EdgeNode, error)
	ListNodes(ctx context.Context, req types.ListEdgeNodesReq) ([]EdgeNode, int, error)
	// SetNodeStatus records an online/offline transition.
	SetNodeStatus(ctx context.Context, nodeID int64, status types.EdgeNodeStatus, at time.Time) error
	// TouchNodes refreshes last_seen_at of connected nodes in one statement.
	TouchNodes(ctx context.Context, nodeIDs []int64, at time.Time) error
	// ListOnlineNodes returns every node recorded online.
	ListOnlineNodes(ctx context.Context) ([]EdgeNode, error)
	SetNodeDisabled(ctx context.Context, nodeID int64, disabled bool, reason string) error

	CreateSession(ctx context.Context, session *EdgeNodeSession) error
	// CloseSession closes one session.
	CloseSession(ctx context.Context, sessionID int64, at time.Time, reason string) error
	// CloseOpenSessions closes every open session of a node.
	CloseOpenSessions(ctx context.Context, nodeID int64, at time.Time, reason string) error
	CountSessionsSince(ctx context.Context, nodeID int64, since time.Time) (int, error)

	CreateApplication(ctx context.Context, app *EdgeServingApplication) error
	// GetApplication loads an application with its node; nil when absent.
	GetApplication(ctx context.Context, id int64) (*EdgeServingApplication, error)
	UpdateApplication(ctx context.Context, app *EdgeServingApplication) error
	ListApplications(ctx context.Context, req types.ListEdgeApplicationsReq) ([]EdgeServingApplication, int, error)
	// ListLiveApplicationsByPublicModel returns the pending, approved and
	// suspended applications serving the same public model ID.
	ListLiveApplicationsByPublicModel(ctx context.Context, publicModelID string) ([]EdgeServingApplication, error)
	// ListApprovedApplicationsByNode returns the approved applications of a
	// node, the ones the tunnel state switches on and off.
	ListApprovedApplicationsByNode(ctx context.Context, nodeID int64) ([]EdgeServingApplication, error)
	// FindApplicationByUpstreamID resolves the application behind a lite
	// upstream; nil when the upstream is not a lite upstream.
	FindApplicationByUpstreamID(ctx context.Context, upstreamID int64) (*EdgeServingApplication, error)

	// ModelNameTakenByOthers reports whether a model config with this name
	// exists that is not served by the given provider.
	ModelNameTakenByOthers(ctx context.Context, modelName, provider string) (bool, error)

	// Publish applies an approval in one transaction: it reuses or creates
	// the model config, inserts the upstream (disabled until the node reports
	// the model ready), replaces the model prices and saves the application.
	Publish(ctx context.Context, pub EdgeServingPublication) error
	// Unpublish removes the application's upstream, disables the model config
	// once no upstream is left, and saves the application.
	Unpublish(ctx context.Context, app *EdgeServingApplication) error
	// SetApplicationUpstreamsEnabled switches the upstreams of the given
	// applications on or off.
	SetApplicationUpstreamsEnabled(ctx context.Context, applicationIDs []int64, enabled bool) error
	// DisableNodeUpstreams switches off every upstream of a node.
	DisableNodeUpstreams(ctx context.Context, nodeID int64) error

	// AddServingStats adds per-application daily counters, creating the
	// rows that do not exist yet.
	AddServingStats(ctx context.Context, deltas []EdgeServingStat) error
	// AddOnlineSeconds credits serving time for one day to every approved
	// application of the given nodes whose upstream is switched on.
	AddOnlineSeconds(ctx context.Context, nodeIDs []int64, day time.Time, seconds int64) error
	// ServingStatsByApplication sums each application's counters since from.
	ServingStatsByApplication(ctx context.Context, applicationIDs []int64, from time.Time) (map[int64]EdgeServingStatTotals, error)

	// SetRuntimeStates records the live model state of applications.
	SetRuntimeStates(ctx context.Context, states map[int64]string) error
	// RuntimeStatesByPublicModelIDs aggregates the live state of each public
	// model across its approved applications, preferring a serving replica.
	RuntimeStatesByPublicModelIDs(ctx context.Context, publicModelIDs []string) (map[string]string, error)
	// SetNodeOffline marks every application of a node offline.
	SetNodeOffline(ctx context.Context, nodeID int64) error

	// CreateUsage records one metered request; a repeated event is ignored.
	CreateUsage(ctx context.Context, usage *EdgeServingUsage) error
	// MonthlyEarnings aggregates usage in [from, to) per application,
	// optionally for one owner.
	MonthlyEarnings(ctx context.Context, ownerUUID string, from, to time.Time) ([]types.EdgeEarningRow, error)
}

type edgeServingStoreImpl struct {
	db *DB
}

func NewEdgeServingStore() EdgeServingStore {
	return &edgeServingStoreImpl{db: defaultDB}
}

func NewEdgeServingStoreWithDB(db *DB) EdgeServingStore {
	return &edgeServingStoreImpl{db: db}
}

var liveEdgeApplicationStatuses = []types.EdgeApplicationStatus{
	types.EdgeApplicationPending,
	types.EdgeApplicationApproved,
	types.EdgeApplicationSuspended,
}

func (s *edgeServingStoreImpl) UpsertNode(ctx context.Context, node *EdgeNode) (*EdgeNode, error) {
	_, err := s.db.Core.NewInsert().Model(node).
		On("CONFLICT (node_uuid) DO UPDATE").
		Set("name = EXCLUDED.name").
		Set("hostname = EXCLUDED.hostname").
		Set("os = EXCLUDED.os").
		Set("arch = EXCLUDED.arch").
		Set("lite_version = EXCLUDED.lite_version").
		Set("hardware = EXCLUDED.hardware").
		Set("token_hash = EXCLUDED.token_hash").
		Set("updated_at = current_timestamp").
		Returning("*").
		Exec(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("upsert edge node %s: %w", node.NodeUUID, err)
	}
	return node, nil
}

func (s *edgeServingStoreImpl) FindNodeByUUID(ctx context.Context, nodeUUID string) (*EdgeNode, error) {
	var node EdgeNode
	err := s.db.Core.NewSelect().Model(&node).Where("node_uuid = ?", nodeUUID).Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find edge node %s: %w", nodeUUID, err)
	}
	return &node, nil
}

func (s *edgeServingStoreImpl) FindNodeByID(ctx context.Context, id int64) (*EdgeNode, error) {
	var node EdgeNode
	err := s.db.Core.NewSelect().Model(&node).Where("id = ?", id).Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find edge node %d: %w", id, err)
	}
	return &node, nil
}

func (s *edgeServingStoreImpl) ListNodes(ctx context.Context, req types.ListEdgeNodesReq) ([]EdgeNode, int, error) {
	var nodes []EdgeNode
	q := s.db.Core.NewSelect().Model(&nodes)
	if req.OwnerUUID != "" {
		q.Where("owner_uuid = ?", req.OwnerUUID)
	}
	if req.Status != "" {
		q.Where("status = ?", req.Status)
	}
	per, page := normalizeEdgePage(req.Per, req.Page)
	total, err := q.Order("id DESC").Limit(per).Offset((page - 1) * per).ScanAndCount(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list edge nodes: %w", err)
	}
	return nodes, total, nil
}

func (s *edgeServingStoreImpl) SetNodeStatus(ctx context.Context, nodeID int64, status types.EdgeNodeStatus, at time.Time) error {
	q := s.db.Core.NewUpdate().Model((*EdgeNode)(nil)).
		Set("status = ?", status).
		Set("last_seen_at = ?", at).
		Set("updated_at = current_timestamp").
		Where("id = ?", nodeID)
	if status == types.EdgeNodeOnline {
		q.Set("last_online_at = ?", at)
	} else {
		q.Set("last_offline_at = ?", at)
	}
	if _, err := q.Exec(ctx); err != nil {
		return fmt.Errorf("set edge node %d %s: %w", nodeID, status, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) TouchNodes(ctx context.Context, nodeIDs []int64, at time.Time) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	_, err := s.db.Core.NewUpdate().Model((*EdgeNode)(nil)).
		Set("last_seen_at = ?", at).
		Where("id IN (?)", bun.In(nodeIDs)).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("touch edge nodes: %w", err)
	}
	return nil
}

func (s *edgeServingStoreImpl) ListOnlineNodes(ctx context.Context) ([]EdgeNode, error) {
	var nodes []EdgeNode
	err := s.db.Core.NewSelect().Model(&nodes).
		Column("id", "node_uuid", "owner_uuid", "last_seen_at").
		Where("status = ?", types.EdgeNodeOnline).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list online edge nodes: %w", err)
	}
	return nodes, nil
}

func (s *edgeServingStoreImpl) SetNodeDisabled(ctx context.Context, nodeID int64, disabled bool, reason string) error {
	_, err := s.db.Core.NewUpdate().Model((*EdgeNode)(nil)).
		Set("disabled = ?", disabled).
		Set("disabled_reason = ?", reason).
		Set("updated_at = current_timestamp").
		Where("id = ?", nodeID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set edge node %d disabled=%t: %w", nodeID, disabled, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) CreateSession(ctx context.Context, session *EdgeNodeSession) error {
	if _, err := s.db.Core.NewInsert().Model(session).Returning("id").Exec(ctx, session); err != nil {
		return fmt.Errorf("create edge node session: %w", err)
	}
	return nil
}

func (s *edgeServingStoreImpl) CloseSession(ctx context.Context, sessionID int64, at time.Time, reason string) error {
	_, err := s.db.Core.NewUpdate().Model((*EdgeNodeSession)(nil)).
		Set("disconnected_at = ?", at).
		Set("disconnect_reason = ?", reason).
		Set("updated_at = current_timestamp").
		Where("id = ?", sessionID).
		Where("disconnected_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("close edge node session %d: %w", sessionID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) CloseOpenSessions(ctx context.Context, nodeID int64, at time.Time, reason string) error {
	_, err := s.db.Core.NewUpdate().Model((*EdgeNodeSession)(nil)).
		Set("disconnected_at = ?", at).
		Set("disconnect_reason = ?", reason).
		Set("updated_at = current_timestamp").
		Where("node_id = ?", nodeID).
		Where("disconnected_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("close edge node %d sessions: %w", nodeID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) CountSessionsSince(ctx context.Context, nodeID int64, since time.Time) (int, error) {
	n, err := s.db.Core.NewSelect().Model((*EdgeNodeSession)(nil)).
		Where("node_id = ?", nodeID).
		Where("connected_at >= ?", since).
		Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count edge node %d sessions: %w", nodeID, err)
	}
	return n, nil
}

func (s *edgeServingStoreImpl) CreateApplication(ctx context.Context, app *EdgeServingApplication) error {
	if _, err := s.db.Core.NewInsert().Model(app).Returning("*").Exec(ctx, app); err != nil {
		return fmt.Errorf("create edge serving application: %w", err)
	}
	return nil
}

func (s *edgeServingStoreImpl) GetApplication(ctx context.Context, id int64) (*EdgeServingApplication, error) {
	var app EdgeServingApplication
	err := s.db.Core.NewSelect().Model(&app).Relation("Node").Where("edge_serving_application.id = ?", id).Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get edge serving application %d: %w", id, err)
	}
	return &app, nil
}

func (s *edgeServingStoreImpl) UpdateApplication(ctx context.Context, app *EdgeServingApplication) error {
	return updateEdgeApplication(ctx, s.db.Core, app)
}

func updateEdgeApplication(ctx context.Context, db bun.IDB, app *EdgeServingApplication) error {
	app.UpdatedAt = time.Now()
	// The runtime state belongs to the tunnel hub; a review or withdrawal
	// must not overwrite it with the value read before the change.
	_, err := db.NewUpdate().Model(app).ExcludeColumn("created_at", "runtime_state", "runtime_state_at").WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("update edge serving application %d: %w", app.ID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) ListApplications(ctx context.Context, req types.ListEdgeApplicationsReq) ([]EdgeServingApplication, int, error) {
	var apps []EdgeServingApplication
	q := s.db.Core.NewSelect().Model(&apps).Relation("Node")
	if req.OwnerUUID != "" {
		q.Where("edge_serving_application.owner_uuid = ?", req.OwnerUUID)
	}
	if req.Status != "" {
		q.Where("edge_serving_application.status = ?", req.Status)
	}
	per, page := normalizeEdgePage(req.Per, req.Page)
	total, err := q.Order("edge_serving_application.id DESC").Limit(per).Offset((page - 1) * per).ScanAndCount(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list edge serving applications: %w", err)
	}
	return apps, total, nil
}

func (s *edgeServingStoreImpl) ListLiveApplicationsByPublicModel(ctx context.Context, publicModelID string) ([]EdgeServingApplication, error) {
	var apps []EdgeServingApplication
	err := s.db.Core.NewSelect().Model(&apps).
		Where("public_model_id = ?", publicModelID).
		Where("status IN (?)", bun.In(liveEdgeApplicationStatuses)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list edge applications of %s: %w", publicModelID, err)
	}
	return apps, nil
}

func (s *edgeServingStoreImpl) ListApprovedApplicationsByNode(ctx context.Context, nodeID int64) ([]EdgeServingApplication, error) {
	var apps []EdgeServingApplication
	err := s.db.Core.NewSelect().Model(&apps).
		Where("node_id = ?", nodeID).
		Where("status = ?", types.EdgeApplicationApproved).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list approved edge applications of node %d: %w", nodeID, err)
	}
	return apps, nil
}

func (s *edgeServingStoreImpl) FindApplicationByUpstreamID(ctx context.Context, upstreamID int64) (*EdgeServingApplication, error) {
	var app EdgeServingApplication
	err := s.db.Core.NewSelect().Model(&app).
		Where("id = (SELECT u.source_id FROM ai_gateway_upstreams u WHERE u.id = ? AND u.source = ?)",
			upstreamID, types.UpstreamSourceLite).
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find edge application of upstream %d: %w", upstreamID, err)
	}
	return &app, nil
}

func (s *edgeServingStoreImpl) ModelNameTakenByOthers(ctx context.Context, modelName, provider string) (bool, error) {
	exists, err := s.db.Core.NewSelect().Model((*LLMConfig)(nil)).
		Where("model_name = ?", modelName).
		Where("COALESCE(provider, '') <> ?", provider).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("check model name %s: %w", modelName, err)
	}
	return exists, nil
}

func (s *edgeServingStoreImpl) Publish(ctx context.Context, pub EdgeServingPublication) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		cfg := pub.LLMConfig
		var existing LLMConfig
		err := tx.NewSelect().Model(&existing).Where("model_name = ?", cfg.ModelName).Limit(1).For("UPDATE").Scan(ctx)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.NewInsert().Model(&cfg).Returning("id").Exec(ctx, &cfg); err != nil {
				return fmt.Errorf("create llm config %s: %w", cfg.ModelName, err)
			}
		case err != nil:
			return fmt.Errorf("find llm config %s: %w", cfg.ModelName, err)
		default:
			if existing.Provider != cfg.Provider {
				return fmt.Errorf("model %s already exists and is not served by edge nodes", cfg.ModelName)
			}
			if existing.Enabled && !edgePublicationCompatible(existing, pub) {
				return fmt.Errorf("edge model %s already has different inference protocols or media pricing", cfg.ModelName)
			}
			cfg.ID = existing.ID
			update := tx.NewUpdate().Model((*LLMConfig)(nil)).
				Set("enabled = true").
				Set("metadata = ?", cfg.Metadata).
				Set("routing_policy = ?", cfg.RoutingPolicy).
				Set("updated_at = current_timestamp").
				Where("id = ?", cfg.ID)
			if !existing.Enabled {
				update.Set("api_endpoint = ?", cfg.ApiEndpoint)
				if err := disableObsoleteEdgeMediaPrice(ctx, tx, existing, pub); err != nil {
					return err
				}
			}
			_, err := update.Exec(ctx)
			if err != nil {
				return fmt.Errorf("enable llm config %s: %w", cfg.ModelName, err)
			}
		}

		upstream := pub.Upstream
		upstream.LLMConfigID = cfg.ID
		// The relay credential is stored like every other upstream credential.
		if err := upstream.encryptCredentials(); err != nil {
			return fmt.Errorf("encrypt lite upstream credential for application %d: %w", pub.Application.ID, err)
		}
		// enabled carries a DB default of true, which bun would substitute
		// for false: write it explicitly so the upstream starts switched off.
		if _, err := tx.NewInsert().Model(&upstream).Value("enabled", "?", upstream.Enabled).Returning("id").Exec(ctx, &upstream); err != nil {
			return fmt.Errorf("create lite upstream for application %d: %w", pub.Application.ID, err)
		}

		for _, price := range pub.Prices {
			if err := disablePreviousPrice(ctx, tx, price); err != nil {
				return fmt.Errorf("disable previous price of %s: %w", price.ResourceID, err)
			}
			if _, err := tx.NewInsert().Model(&price).Exec(ctx); err != nil {
				return fmt.Errorf("create price of %s: %w", price.ResourceID, err)
			}
		}

		pub.Application.LLMConfigID = cfg.ID
		return updateEdgeApplication(ctx, tx, pub.Application)
	})
}

func edgePublicationCompatible(existing LLMConfig, pub EdgeServingPublication) bool {
	edge, _ := existing.Metadata["edge"].(map[string]any)
	raw, _ := edge["inference_protocols"].([]any)
	var protocols []string
	for _, value := range raw {
		if protocol, ok := value.(string); ok {
			protocols = append(protocols, protocol)
		}
	}
	mediaPrice, _ := edge["media_price"].(float64)
	return int64(mediaPrice) == pub.Application.MediaPrice &&
		slices.Equal(types.EdgeInferenceEndpoints(protocols), types.EdgeInferenceEndpoints(pub.Application.InferenceProtocols))
}

// Model names can be reused after the final application is withdrawn. Remove
// any stale modal SKU when the new application publishes only token endpoints.
func disableObsoleteEdgeMediaPrice(ctx context.Context, tx bun.Tx, existing LLMConfig, pub EdgeServingPublication) error {
	edge, _ := existing.Metadata["edge"].(map[string]any)
	if _, advertised := edge["media_price"]; !advertised {
		return nil
	}
	for _, price := range pub.Prices {
		if price.SkuKind == types.SKUCompletionMultiModal {
			return nil
		}
	}
	return disablePreviousPrice(ctx, tx, AccountPrice{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUCompletionMultiModal,
		ResourceID: fmt.Sprintf(types.ExternalLLMResourceFmt, pub.LLMConfig.ModelName),
	})
}

func (s *edgeServingStoreImpl) Unpublish(ctx context.Context, app *EdgeServingApplication) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewDelete().Model((*Upstream)(nil)).
			Where("source = ?", types.UpstreamSourceLite).
			Where("source_id = ?", app.ID).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("delete lite upstream of application %d: %w", app.ID, err)
		}
		if app.LLMConfigID > 0 {
			_, err = tx.NewUpdate().Model((*LLMConfig)(nil)).
				Set("enabled = false").
				Set("updated_at = current_timestamp").
				Where("id = ?", app.LLMConfigID).
				Where("NOT EXISTS (SELECT 1 FROM ai_gateway_upstreams u WHERE u.llm_config_id = ?)", app.LLMConfigID).
				Exec(ctx)
			if err != nil {
				return fmt.Errorf("disable llm config %d: %w", app.LLMConfigID, err)
			}
		}
		return updateEdgeApplication(ctx, tx, app)
	})
}

func (s *edgeServingStoreImpl) SetApplicationUpstreamsEnabled(ctx context.Context, applicationIDs []int64, enabled bool) error {
	if len(applicationIDs) == 0 {
		return nil
	}
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if enabled {
			// Hold node locks until the upstream update commits. A concurrent
			// administrative disable either follows this update and switches
			// it off, or commits first and prevents it from being enabled.
			var allowed []int64
			if err := tx.NewSelect().TableExpr("edge_serving_applications AS a").
				ColumnExpr("a.id").
				Join("JOIN edge_nodes AS n ON n.id = a.node_id").
				Where("a.id IN (?)", bun.In(applicationIDs)).
				Where("NOT n.disabled").
				OrderExpr("n.id").
				For("SHARE OF n").Scan(ctx, &allowed); err != nil {
				return err
			}
			applicationIDs = allowed
			if len(applicationIDs) == 0 {
				return nil
			}
		}
		_, err := tx.NewUpdate().Model((*Upstream)(nil)).
			Set("enabled = ?", enabled).
			Set("updated_at = current_timestamp").
			Where("source = ?", types.UpstreamSourceLite).
			Where("source_id IN (?)", bun.In(applicationIDs)).
			Where("enabled <> ?", enabled).
			Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("set lite upstreams enabled=%t: %w", enabled, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) DisableNodeUpstreams(ctx context.Context, nodeID int64) error {
	_, err := s.db.Core.NewUpdate().Model((*Upstream)(nil)).
		Set("enabled = false").
		Set("updated_at = current_timestamp").
		Where("source = ?", types.UpstreamSourceLite).
		Where("enabled").
		Where("source_id IN (SELECT a.id FROM edge_serving_applications a WHERE a.node_id = ?)", nodeID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("disable lite upstreams of node %d: %w", nodeID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) AddServingStats(ctx context.Context, deltas []EdgeServingStat) error {
	if len(deltas) == 0 {
		return nil
	}
	now := time.Now()
	for i := range deltas {
		deltas[i].UpdatedAt = now
	}
	q := s.db.Core.NewInsert().Model(&deltas).On("CONFLICT (application_id, day) DO UPDATE")
	for _, col := range edgeStatCounters {
		q.Set(fmt.Sprintf("%s = edge_serving_stat.%s + EXCLUDED.%s", col, col, col))
	}
	q.Set("updated_at = EXCLUDED.updated_at")
	if _, err := q.Exec(ctx); err != nil {
		return fmt.Errorf("add edge serving stats: %w", err)
	}
	return nil
}

func (s *edgeServingStoreImpl) AddOnlineSeconds(ctx context.Context, nodeIDs []int64, day time.Time, seconds int64) error {
	if len(nodeIDs) == 0 || seconds <= 0 {
		return nil
	}
	_, err := s.db.Core.NewRaw(`INSERT INTO edge_serving_stats (application_id, day, node_id, public_model_id, online_seconds, updated_at)
		SELECT a.id, ?::date, a.node_id, a.public_model_id, ?, current_timestamp
		FROM edge_serving_applications a
		JOIN ai_gateway_upstreams u ON u.source = 'lite' AND u.source_id = a.id AND u.enabled
		WHERE a.node_id IN (?) AND a.status = ?
		ON CONFLICT (application_id, day) DO UPDATE
		SET online_seconds = edge_serving_stats.online_seconds + EXCLUDED.online_seconds,
			updated_at = EXCLUDED.updated_at`,
		day.Format("2006-01-02"), seconds, bun.In(nodeIDs), types.EdgeApplicationApproved).Exec(ctx)
	if err != nil {
		return fmt.Errorf("add edge online seconds: %w", err)
	}
	return nil
}

func (s *edgeServingStoreImpl) ServingStatsByApplication(ctx context.Context, applicationIDs []int64, from time.Time) (map[int64]EdgeServingStatTotals, error) {
	out := make(map[int64]EdgeServingStatTotals, len(applicationIDs))
	if len(applicationIDs) == 0 {
		return out, nil
	}
	var rows []EdgeServingStatTotals
	err := s.db.Core.NewSelect().
		TableExpr("edge_serving_stats AS s").
		ColumnExpr("s.application_id AS application_id").
		ColumnExpr(edgeStatSums).
		Where("s.application_id IN (?)", bun.In(applicationIDs)).
		Where("s.day >= ?::date", from.Format("2006-01-02")).
		GroupExpr("s.application_id").
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("sum edge serving stats by application: %w", err)
	}
	for _, r := range rows {
		out[r.ApplicationID] = r
	}
	return out, nil
}

func (s *edgeServingStoreImpl) SetRuntimeStates(ctx context.Context, states map[int64]string) error {
	now := time.Now()
	for id, state := range states {
		_, err := s.db.Core.NewUpdate().Model((*EdgeServingApplication)(nil)).
			Set("runtime_state = ?", state).
			Set("runtime_state_at = ?", now).
			Where("id = ?", id).
			Where("runtime_state <> ?", state).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("set runtime state of application %d: %w", id, err)
		}
	}
	return nil
}

func (s *edgeServingStoreImpl) RuntimeStatesByPublicModelIDs(ctx context.Context, publicModelIDs []string) (map[string]string, error) {
	states := make(map[string]string, len(publicModelIDs))
	if len(publicModelIDs) == 0 {
		return states, nil
	}
	var rows []EdgeServingApplication
	err := s.db.Core.NewSelect().Model(&rows).
		Column("public_model_id", "runtime_state").
		Where("public_model_id IN (?)", bun.In(publicModelIDs)).
		Where("status = ?", types.EdgeApplicationApproved).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("read edge runtime states: %w", err)
	}
	for _, row := range rows {
		states[row.PublicModelID] = preferredEdgeRuntimeState(states[row.PublicModelID], row.RuntimeState)
	}
	return states, nil
}

// preferredEdgeRuntimeState keeps the state that says the most about serving
// availability when several approved nodes serve the same public model.
func preferredEdgeRuntimeState(current, candidate string) string {
	if edgeRuntimeRank(candidate) > edgeRuntimeRank(current) {
		return candidate
	}
	return current
}

func edgeRuntimeRank(state string) int {
	switch state {
	case types.EdgeRuntimeBusy:
		return 6
	case types.EdgeRuntimeLoaded:
		return 5
	case types.EdgeRuntimeLoading:
		return 4
	case types.EdgeRuntimeSleeping:
		return 3
	case types.EdgeRuntimeUnavailable:
		return 2
	case types.EdgeRuntimeOffline:
		return 1
	default:
		return 0
	}
}

func (s *edgeServingStoreImpl) SetNodeOffline(ctx context.Context, nodeID int64) error {
	_, err := s.db.Core.NewUpdate().Model((*EdgeServingApplication)(nil)).
		Set("runtime_state = ?", types.EdgeRuntimeOffline).
		Set("runtime_state_at = ?", time.Now()).
		Where("node_id = ?", nodeID).
		Where("runtime_state <> ?", types.EdgeRuntimeOffline).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set applications of node %d offline: %w", nodeID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) CreateUsage(ctx context.Context, usage *EdgeServingUsage) error {
	_, err := s.db.Core.NewInsert().Model(usage).On("CONFLICT (event_uuid) DO NOTHING").Exec(ctx)
	if err != nil {
		return fmt.Errorf("create edge serving usage %s: %w", usage.EventUUID, err)
	}
	return nil
}

func (s *edgeServingStoreImpl) MonthlyEarnings(ctx context.Context, ownerUUID string, from, to time.Time) ([]types.EdgeEarningRow, error) {
	var rows []types.EdgeEarningRow
	q := s.db.Core.NewSelect().
		TableExpr("edge_serving_usages AS u").
		Join("JOIN edge_serving_applications AS a ON a.id = u.application_id").
		Join("JOIN edge_nodes AS n ON n.id = u.node_id").
		ColumnExpr("u.owner_uuid AS owner_uuid").
		ColumnExpr("a.owner_username AS owner_username").
		ColumnExpr("u.application_id AS application_id").
		ColumnExpr("a.public_model_id AS public_model_id").
		ColumnExpr("n.node_uuid AS node_uuid").
		ColumnExpr("COUNT(*) AS requests").
		ColumnExpr("SUM(u.prompt_tokens) AS prompt_tokens").
		ColumnExpr("SUM(u.completion_tokens) AS completion_tokens").
		ColumnExpr("SUM(u.amount) AS amount").
		ColumnExpr("SUM(u.owner_earning) AS owner_earning").
		ColumnExpr("SUM(u.amount - u.owner_earning) AS platform_earning").
		ColumnExpr("MAX(u.currency) AS currency").
		Where("u.created_at >= ?", from).
		Where("u.created_at < ?", to).
		GroupExpr("u.owner_uuid, a.owner_username, u.application_id, a.public_model_id, n.node_uuid").
		OrderExpr("owner_earning DESC")
	if ownerUUID != "" {
		q.Where("u.owner_uuid = ?", ownerUUID)
	}
	if err := q.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("aggregate edge earnings: %w", err)
	}
	return rows, nil
}

func normalizeEdgePage(per, page int) (int, int) {
	if per <= 0 || per > 200 {
		per = 50
	}
	if page <= 0 {
		page = 1
	}
	return per, page
}
