package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
	"opencsg.com/csghub-server/common/types"
)

// expiredAccountClosure measures elapsed hours on the database clock, including across DST changes.
func expiredAccountClosure(retentionDays uint32) schema.QueryWithArgs {
	return bun.SafeQuery("login_frozen AND closure_requested_at <= CURRENT_TIMESTAMP - INTERVAL ?", fmt.Sprintf("%d hours", uint64(retentionDays)*24))
}

// PurgeExpiredRuntimes removes remote personal runtimes before deleting their database records.
// Remote deletion runs outside the database transaction so slow clusters never hold user row locks.
func (s *UserStoreImpl) PurgeExpiredRuntimes(ctx context.Context, user User, retentionDays uint32, remove func(context.Context, types.ResourceStopTarget) error) error {
	if remove == nil {
		return errors.New("runtime purge requires a remote remover")
	}
	due, err := s.isClosureExpired(ctx, s.db.Core, user, retentionDays)
	if err != nil {
		return err
	}
	if !due {
		return errClosureNotDue
	}
	boundedRemove := func(ctx context.Context, target types.ResourceStopTarget) error {
		attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return remove(attempt, target)
	}
	dataflowErr := s.purgeExpiredDataflows(ctx, user, retentionDays, boundedRemove)
	if errors.Is(dataflowErr, errClosureNotDue) || ctx.Err() != nil {
		return dataflowErr
	}
	deployErr := s.purgeExpiredDeploys(ctx, user, retentionDays, boundedRemove)
	return errors.Join(dataflowErr, deployErr)
}

func (s *UserStoreImpl) isClosureExpired(ctx context.Context, db bun.IDB, user User, retentionDays uint32) (bool, error) {
	return db.NewSelect().Model((*User)(nil)).WhereAllWithDeleted().
		Where("id = ? AND uuid = ?", user.ID, user.UUID).
		Where("?", expiredAccountClosure(retentionDays)).Exists(ctx)
}

func (s *UserStoreImpl) lockExpiredUserTx(ctx context.Context, tx bun.Tx, user User, retentionDays uint32) error {
	var locked int64
	err := tx.NewSelect().Model((*User)(nil)).WhereAllWithDeleted().Column("id").
		Where("id = ? AND uuid = ?", user.ID, user.UUID).
		Where("?", expiredAccountClosure(retentionDays)).For("UPDATE").Scan(ctx, &locked)
	if errors.Is(err, sql.ErrNoRows) {
		return errClosureNotDue
	}
	return err
}

func (s *UserStoreImpl) purgeExpiredDataflows(ctx context.Context, user User, retentionDays uint32, remove func(context.Context, types.ResourceStopTarget) error) error {
	var failures error
	for after := int64(0); ; {
		var flow ArgoWorkflow
		err := s.db.Core.NewSelect().Model(&flow).WhereAllWithDeleted().Column("id", "cluster_id", "task_id").
			Where("id > ? AND user_uuid = ? AND task_type = ?", after, user.UUID, types.TaskTypeDataflow).
			OrderExpr("id ASC").Limit(1).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return failures
		}
		if err != nil {
			return errors.Join(failures, err)
		}
		after = flow.ID
		target := types.ResourceStopTarget{Kind: "workflow", ResourceID: flow.ID, UserUUID: user.UUID, ClusterID: flow.ClusterID, Name: flow.TaskId}
		if err := remove(ctx, target); err != nil {
			failures = errors.Join(failures, fmt.Errorf("purge dataflow %d: %w", flow.ID, err))
			if ctx.Err() != nil {
				return failures
			}
			continue
		}
		if err := s.deleteExpiredDataflowRecord(ctx, user, retentionDays, flow.ID); err != nil {
			failures = errors.Join(failures, err)
			if errors.Is(err, errClosureNotDue) || ctx.Err() != nil {
				return failures
			}
		}
	}
}

func (s *UserStoreImpl) deleteExpiredDataflowRecord(ctx context.Context, user User, retentionDays uint32, flowID int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.lockExpiredUserTx(ctx, tx, user, retentionDays); err != nil {
			return err
		}
		_, err := tx.NewDelete().Model((*ArgoWorkflow)(nil)).Where("id = ?", flowID).ForceDelete().Exec(ctx)
		return err
	})
}

func (s *UserStoreImpl) purgeExpiredDeploys(ctx context.Context, user User, retentionDays uint32, remove func(context.Context, types.ResourceStopTarget) error) error {
	var failures error
	for after := int64(0); ; {
		var d Deploy
		err := s.db.Core.NewSelect().Model(&d).Column("id", "user_uuid", "svc_name", "cluster_id", "type", "runtime_framework").
			Where("id > ? AND user_uuid = ?", after, user.UUID).
			OrderExpr("id ASC").Limit(1).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return failures
		}
		if err != nil {
			return errors.Join(failures, err)
		}
		after = d.ID
		if err := remove(ctx, deploymentStopTarget(d)); err != nil {
			failures = errors.Join(failures, fmt.Errorf("purge deployment %d: %w", d.ID, err))
			if ctx.Err() != nil {
				return failures
			}
			continue
		}
		if err := s.deleteExpiredDeployRecords(ctx, user, retentionDays, d.ID); err != nil {
			failures = errors.Join(failures, err)
			if errors.Is(err, errClosureNotDue) || ctx.Err() != nil {
				return failures
			}
		}
	}
}

func (s *UserStoreImpl) deleteExpiredDeployRecords(ctx context.Context, user User, retentionDays uint32, deployID int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.lockExpiredUserTx(ctx, tx, user, retentionDays); err != nil {
			return err
		}
		var allocations []AgentAllocation
		if err := tx.NewSelect().Model(&allocations).Where("deploy_id = ?", deployID).OrderExpr("id ASC").For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		for i := range allocations {
			if err := completeAllocationRelease(ctx, tx, &allocations[i], deployID); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Model((*AgentAllocation)(nil)).Set("deploy_id = NULL").Where("deploy_id = ?", deployID).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model((*UserResources)(nil)).Set("deploy_id = 0").Where("deploy_id = ? AND user_uid = ?", deployID, user.UUID).Exec(ctx); err != nil {
			return err
		}
		for _, model := range []any{(*DeployLog)(nil), (*DeployBenchmarkTask)(nil), (*DeployTask)(nil)} {
			if _, err := tx.NewDelete().Model(model).Where("deploy_id = ?", deployID).Exec(ctx); err != nil {
				return err
			}
		}
		_, err := tx.NewDelete().Model((*Deploy)(nil)).Where("id = ?", deployID).Exec(ctx)
		return err
	})
}
