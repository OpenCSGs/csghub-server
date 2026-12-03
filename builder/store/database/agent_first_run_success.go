package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// AgentFirstRunSuccess records that an agent has already completed its first run.
type AgentFirstRunSuccess struct {
	bun.BaseModel `bun:"table:agent_first_run_successes"`

	AgentID     int64      `bun:"agent_id,pk"`
	CompletedAt time.Time  `bun:"completed_at,notnull"`
	EnqueuedAt  *time.Time `bun:"enqueued_at"`
}

// AgentFirstRunSuccessStore atomically claims and releases first-run successes.
type AgentFirstRunSuccessStore interface {
	Claim(ctx context.Context, agentID int64, completedAt time.Time) (bool, error)
	Release(ctx context.Context, agentID int64) error
}

type agentFirstRunSuccessStoreImpl struct {
	db *DB
}

// NewAgentFirstRunSuccessStore creates a store backed by the default database.
func NewAgentFirstRunSuccessStore() AgentFirstRunSuccessStore {
	return &agentFirstRunSuccessStoreImpl{db: defaultDB}
}

// NewAgentFirstRunSuccessStoreWithDB creates a store backed by db.
func NewAgentFirstRunSuccessStoreWithDB(db *DB) AgentFirstRunSuccessStore {
	return &agentFirstRunSuccessStoreImpl{db: db}
}

// Claim atomically records the first successful run for an agent. The primary
// key guarantees that concurrent successes have exactly one winner.
func (s *agentFirstRunSuccessStoreImpl) Claim(
	ctx context.Context, agentID int64, completedAt time.Time,
) (bool, error) {
	record := &AgentFirstRunSuccess{AgentID: agentID, CompletedAt: completedAt}
	result, err := s.db.Core.NewInsert().Model(record).Column("agent_id", "completed_at").
		On("CONFLICT (agent_id) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("claim agent first-run success: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("get agent first-run claim result: %w", err)
	}
	return affected == 1, nil
}

func (s *agentFirstRunSuccessStoreImpl) Release(ctx context.Context, agentID int64) error {
	_, err := s.db.Core.NewDelete().Model((*AgentFirstRunSuccess)(nil)).
		Where("agent_id = ? AND enqueued_at IS NULL", agentID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("release agent first-run success: %w", err)
	}
	return nil
}

// AgentFirstRunReceipts distinguishes SDK-accepted events from provisional
// (including legacy) claims. Lookup is scoped to the configured instance type.
type AgentFirstRunReceipts struct {
	db           *DB
	instanceType string
}

func NewAgentFirstRunReceipts(db *DB, instanceType string) *AgentFirstRunReceipts {
	return &AgentFirstRunReceipts{db: db, instanceType: instanceType}
}

// WorkspaceFirstRunReceipts retains the CSGClaw workspace store API.
type WorkspaceFirstRunReceipts = AgentFirstRunReceipts

func NewWorkspaceFirstRunReceipts(db *DB) *WorkspaceFirstRunReceipts {
	return NewAgentFirstRunReceipts(db, "csgclaw-workspace")
}

func (s *AgentFirstRunReceipts) Confirm(ctx context.Context, id int64) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentFirstRunSuccess)(nil)).
		Set("enqueued_at = COALESCE(enqueued_at, CURRENT_TIMESTAMP)").Where("agent_id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return fmt.Errorf("missing first-run claim for instance %d", id)
	}
	return err
}

// HasClaim intentionally includes unconfirmed claims; it does not prove SDK acceptance.
func (s *AgentFirstRunReceipts) HasClaim(ctx context.Context, id int64) (bool, error) {
	return s.db.Core.NewSelect().Model((*AgentFirstRunSuccess)(nil)).ColumnExpr("1").Where("agent_id = ?", id).Exists(ctx)
}

// Lookup returns zero ID only for a non-target workspace, never for a failed query.
func (s *AgentFirstRunReceipts) Lookup(ctx context.Context, user, sandbox string) (int64, bool, error) {
	var id int64
	var confirmed bool
	err := s.db.Core.NewSelect().TableExpr("agent_instances AS i").
		ColumnExpr("i.id, r.enqueued_at IS NOT NULL").
		Join("LEFT JOIN agent_first_run_successes AS r ON r.agent_id = i.id").
		Where("i.deleted_at IS NULL AND i.type = ? AND i.user_uuid = ? AND i.content_id = ?", s.instanceType, user, sandbox).Limit(1).Scan(ctx, &id, &confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, confirmed, err
}
