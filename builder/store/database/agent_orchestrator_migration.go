package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	commontypes "opencsg.com/csghub-server/common/types"
)

// AgentAllocationMigrationStore provides focused persistence operations used
// when migrating a logical agent and its live allocations from Agent Sandbox
// to Agent Substrate.
type AgentAllocationMigrationStore interface {
	ListLiveAllocationsByLogicalInstanceID(ctx context.Context, logicalInstanceID int64) ([]AgentAllocation, error)
	HasActiveOperation(ctx context.Context, allocationID int64) (bool, error)
	CutoverAllocationToSubstrate(ctx context.Context, allocationID int64, runtimeRef string, observedState commontypes.AgentAllocationObservedState) error
	ReleaseAllocationForMigration(ctx context.Context, allocationID int64) error
}

type agentAllocationMigrationStoreImpl struct {
	db *DB
}

func NewAgentAllocationMigrationStore() AgentAllocationMigrationStore {
	return &agentAllocationMigrationStoreImpl{db: defaultDB}
}

func NewAgentAllocationMigrationStoreWithDB(db *DB) AgentAllocationMigrationStore {
	return &agentAllocationMigrationStoreImpl{db: db}
}

func (s *agentAllocationMigrationStoreImpl) ListLiveAllocationsByLogicalInstanceID(ctx context.Context, logicalInstanceID int64) ([]AgentAllocation, error) {
	var allocations []AgentAllocation
	err := s.db.Core.NewSelect().
		Model(&allocations).
		Where("logical_instance_id = ? AND binding_ended_at IS NULL", logicalInstanceID).
		OrderExpr("id ASC").
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"logical_instance_id": logicalInstanceID})
	}
	return allocations, nil
}

func (s *agentAllocationMigrationStoreImpl) HasActiveOperation(ctx context.Context, allocationID int64) (bool, error) {
	exists, err := s.db.Core.NewSelect().
		Model((*AgentAllocationOperation)(nil)).
		Where("allocation_id = ? AND status IN (?)", allocationID, bun.In(commontypes.AgentAllocationOperationActiveStatuses())).
		Exists(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, map[string]any{"allocation_id": allocationID})
	}
	return exists, nil
}

// CutoverAllocationToSubstrate atomically switches a live allocation from a
// SandboxV2 deploy_id to a Substrate Actor runtime_ref, satisfying the
// agent_allocations_one_runtime_check constraint.
func (s *agentAllocationMigrationStoreImpl) CutoverAllocationToSubstrate(
	ctx context.Context,
	allocationID int64,
	runtimeRef string,
	observedState commontypes.AgentAllocationObservedState,
) error {
	if allocationID <= 0 || runtimeRef == "" {
		return fmt.Errorf("allocation_id and runtime_ref are required")
	}
	now := time.Now()
	res, err := s.db.Core.NewUpdate().
		Model((*AgentAllocation)(nil)).
		Set("deploy_id = NULL").
		Set("runtime_ref = ?", runtimeRef).
		Set("observed_state = ?", observedState).
		Set("last_error = NULL").
		Set("updated_at = ?", now).
		Where("id = ? AND binding_ended_at IS NULL", allocationID).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"allocation_id": allocationID})
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return errorx.HandleDBError(sql.ErrNoRows, map[string]any{"allocation_id": allocationID})
	}
	return nil
}

// ReleaseAllocationForMigration marks a live stateless allocation released so
// the next UseLogicalAgent call provisions a fresh runtime on Agent Substrate.
// It delegates to completeAllocationRelease so sessions, capacity reservations,
// and old deploy credentials are cleaned up consistently.
func (s *agentAllocationMigrationStoreImpl) ReleaseAllocationForMigration(ctx context.Context, allocationID int64) error {
	if allocationID <= 0 {
		return errors.New("allocation_id must be positive")
	}
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		allocation := new(AgentAllocation)
		err := tx.NewSelect().
			Model(allocation).
			Where("id = ? AND binding_ended_at IS NULL", allocationID).
			For("UPDATE").
			Scan(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"allocation_id": allocationID})
		}
		if _, err := tx.NewUpdate().
			Model(allocation).
			Set("desired_state = ?", commontypes.AgentAllocationDesiredStateReleased).
			WherePK().
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, map[string]any{"allocation_id": allocationID})
		}
		return completeAllocationRelease(ctx, tx, allocation, 0)
	})
}
