package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
)

// ArgoWorkflowPriorityReservation records the target value of a priority change
// whose Argo request has not settled. The target counts as in use while the row
// exists, because a patch that is still in flight may apply it.
type ArgoWorkflowPriorityReservation struct {
	ID            int64  `bun:",pk,autoincrement" json:"id"`
	ChangeID      string `bun:",notnull" json:"change_id"`
	WorkflowID    int64  `bun:",notnull" json:"workflow_id"`
	PriorityValue int32  `bun:",notnull" json:"priority_value"`
	IsCurrent     bool   `bun:",notnull,default:false" json:"is_current"`
	InFlight      bool   `bun:",notnull,default:false" json:"in_flight"`
	// IsCreation marks a reservation of job creation. When the creation
	// outcome is unknown NeedsConfirmation is set; the reservation then keeps
	// blocking the tier delete even for a terminal row until Argo reports the
	// workflow exists (which confirms creation).
	IsCreation        bool      `bun:",notnull,default:false" json:"is_creation"`
	NeedsConfirmation bool      `bun:",notnull,default:false" json:"needs_confirmation"`
	CreatedAt         time.Time `bun:",notnull,default:current_timestamp" json:"created_at"`
}

// queuedReasonPattern matches the reason Argo sets on a workflow that waits for
// a semaphore ("Waiting for <name> lock. Lock status: n/m"). The "lock. Lock
// status:" fragment keeps other Pending reasons, such as the PVC wait
// "Waiting for a PVC to be created.", out of the semaphore queue.
const queuedReasonPattern = "%lock. Lock status: %"

// UpdatePriority sets the Argo priority recorded for a workflow.
func (s *argoWorkFlowStoreImpl) UpdatePriority(ctx context.Context, id int64, priority int32) error {
	res, err := s.db.Operator.Core.NewUpdate().Model((*ArgoWorkflow)(nil)).
		Set("priority = ?", priority).
		Where("id = ?", id).
		Exec(ctx)
	if err := assertAffectedOneRowOrNoRows(res, err); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return nil
}

// lockTier takes the tier row lock that a tier delete also takes, so a value
// can only be assigned while its tier still exists. The tier is matched by id
// as well as cluster and value: a request that resolved a tier which was then
// deleted and recreated with the same value must not be served by the new row.
// Returns ErrDatabaseNoRows when that exact tier is gone.
func lockTier(ctx context.Context, tx bun.Tx, tierID int64, clusterID string, priority int32) error {
	tier := &ClusterWorkflowPriority{}
	err := tx.NewSelect().Model(tier).
		Where("id = ?", tierID).
		Where("cluster_id = ?", clusterID).
		Where("priority_value = ?", priority).
		For("UPDATE").
		Limit(1).
		Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errorx.ErrDatabaseNoRows
		}
		return errorx.HandleDBError(err, errorx.Ctx().Set("cluster_id", clusterID).Set("tier_id", tierID))
	}
	return nil
}

// UpdatePriorityForTier records a creation's priority under the tier row lock,
// so the tier cannot be deleted between validating it and using it. The tier is
// identified by id, cluster and value; one that no longer exists is reported
// instead of being written. It also records a reservation for the assigned
// value under changeID, which the caller releases once the Argo object exists:
// until then the stored value alone cannot protect the tier, because a change
// made while creation is still in flight can move the stored value away.
func (s *argoWorkFlowStoreImpl) UpdatePriorityForTier(ctx context.Context, id, tierID int64, clusterID string, priority int32, changeID string) error {
	return s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockTier(ctx, tx, tierID, clusterID, priority); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Model((*ArgoWorkflow)(nil)).
			Set("priority = ?", priority).
			Where("id = ?", id).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		if err := claimPriorityReservation(ctx, tx, id, changeID, priority, true); err != nil {
			return err
		}
		return nil
	})
}

// ReservePriorityForTier is UpdatePriorityIfUnchanged under the same tier lock,
// used by an administrator's change so a concurrent tier delete is serialized
// with it. It also records a reservation for the target value under changeID,
// which keeps that value counted until the caller releases it or the job
// finishes, even if a later change moves the stored value on.
func (s *argoWorkFlowStoreImpl) ReservePriorityForTier(ctx context.Context, id int64, from, to int32, tierID int64, clusterID, changeID string) (bool, error) {
	var updated bool
	err := s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockTier(ctx, tx, tierID, clusterID, to); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*ArgoWorkflow)(nil)).
			Set("priority = ?", to).
			Where("id = ? AND priority = ?", id, from).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		if affected != 1 {
			// The guarded write lost to a concurrent change, so this request
			// will not call Argo and nothing is reserved. A reservation here
			// would count a value no request carries and block its tier.
			return nil
		}
		if err := claimPriorityReservation(ctx, tx, id, changeID, to, false); err != nil {
			return err
		}
		updated = true
		return nil
	})
	return updated, err
}

// claimPriorityReservation records the reservation of the change that just
// wrote the workflow's priority and marks every older reservation of that
// workflow as no longer current. It runs in the same transaction as the write.
func claimPriorityReservation(ctx context.Context, tx bun.Tx, id int64, changeID string, priority int32, isCreation bool) error {
	if _, err := tx.NewUpdate().Model((*ArgoWorkflowPriorityReservation)(nil)).
		Set("is_current = FALSE").
		Where("workflow_id = ?", id).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	if _, err := tx.NewInsert().Model(&ArgoWorkflowPriorityReservation{
		ChangeID: changeID, WorkflowID: id, PriorityValue: priority, IsCurrent: true, InFlight: true, IsCreation: isCreation,
	}).Exec(ctx); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return nil
}

// RevertPriorityIfOwned restores a rejected change's reservation only when the
// stored priority is still the value that change reserved and its reservation
// is still the current owner of the row. Comparing the value alone is not
// enough: a later change can move A -> C -> B and leave the same reserved value
// on the row, and reverting an earlier rejected A -> B must not overwrite that
// newer successful change. Returns false when a later change owns the row.
func (s *argoWorkFlowStoreImpl) RevertPriorityIfOwned(ctx context.Context, id int64, changeID string, reserved, previous int32) (bool, error) {
	res, err := s.db.Operator.Core.NewUpdate().Model((*ArgoWorkflow)(nil)).
		Set("priority = ?", previous).
		Where("id = ? AND priority = ?", id, reserved).
		Where("EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation "+
			"WHERE reservation.workflow_id = argo_workflow.id AND reservation.change_id = ? "+
			"AND reservation.priority_value = ? AND reservation.is_current)", changeID, reserved).
		Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return affected == 1, nil
}

// ReleasePriorityReservation drops the reservation of one change once its Argo
// request has settled. An unknown outcome keeps it, so the value stays counted
// while a patch that may still apply is outstanding.
func (s *argoWorkFlowStoreImpl) ReleasePriorityReservation(ctx context.Context, changeID string) error {
	_, err := s.db.Operator.Core.NewDelete().Model((*ArgoWorkflowPriorityReservation)(nil)).
		Where("change_id = ?", changeID).
		Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().Set("change_id", changeID))
}

// UnsettlePriorityReservation records that a priority operation finished with
// an unknown outcome. A reservation whose workflow is already terminal is
// removed; otherwise the row stays counted for the tier delete guard with
// in_flight cleared, so the next terminal transition can remove it.
func (s *argoWorkFlowStoreImpl) UnsettlePriorityReservation(ctx context.Context, changeID string) error {
	return s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		var workflowID int64
		err := tx.NewSelect().Model((*ArgoWorkflowPriorityReservation)(nil)).
			Column("workflow_id").
			Where("change_id = ?", changeID).
			Limit(1).
			Scan(ctx, &workflowID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return errorx.HandleDBError(err, errorx.Ctx().Set("change_id", changeID))
		}
		// Lock the workflow row before checking its status and marking the
		// reservation. Terminal transitions lock the same row first too, so an
		// unsettle that runs after a terminal transition sees the final status
		// and removes a change reservation instead of leaving it settled on a
		// terminal workflow with no later cleanup.
		var lockedRow struct {
			ID int64 `bun:"id"`
		}
		if err := tx.NewSelect().Model((*ArgoWorkflow)(nil)).
			Column("id").
			Where("id = ?", workflowID).
			For("UPDATE").
			Scan(ctx, &lockedRow); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return errorx.HandleDBError(err, errorx.Ctx().Set("workflow_id", workflowID))
		}
		// A change reservation whose workflow is already terminal has nothing
		// left to protect. A creation reservation is never dropped here: the
		// remote Argo object may still appear, so it needs confirmation first.
		if _, err := tx.NewDelete().Model((*ArgoWorkflowPriorityReservation)(nil)).
			Where("change_id = ?", changeID).
			Where("is_creation = FALSE").
			Where("EXISTS (SELECT 1 FROM argo_workflows AS w WHERE w.id = argo_workflow_priority_reservation.workflow_id "+
				"AND (w.status NOT IN (?) OR w.deleted_at IS NOT NULL))",
				bun.In([]string{string(v1alpha1.WorkflowPending), string(v1alpha1.WorkflowRunning)})).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("change_id", changeID))
		}
		if _, err := tx.NewUpdate().Model((*ArgoWorkflowPriorityReservation)(nil)).
			Set("in_flight = FALSE").
			Set("needs_confirmation = is_creation").
			Where("change_id = ?", changeID).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("change_id", changeID))
		}
		return nil
	})
}

// UnconfirmedPriorityReservation is a creation reservation whose remote
// outcome is still unknown, with the workflow data needed to ask the runner
// (and therefore Argo) whether the object exists.
type UnconfirmedPriorityReservation struct {
	ChangeID   string    `bun:"change_id"`
	WorkflowID int64     `bun:"workflow_id"`
	TaskId     string    `bun:"task_id"`
	ClusterID  string    `bun:"cluster_id"`
	CreatedAt  time.Time `bun:"created_at"`
}

// ListUnconfirmedPriorityReservations lists creation reservations whose remote
// outcome is unknown. Reconciliation confirms them against Argo: an existing
// object confirms creation, and an absent object after the grace period
// confirms the original create request can no longer land.
func (s *argoWorkFlowStoreImpl) ListUnconfirmedPriorityReservations(ctx context.Context, limit int) ([]UnconfirmedPriorityReservation, error) {
	rows := make([]UnconfirmedPriorityReservation, 0)
	err := s.db.Operator.Core.NewSelect().
		TableExpr("argo_workflow_priority_reservations AS reservation").
		ColumnExpr("reservation.change_id, reservation.workflow_id, reservation.created_at, workflow.task_id, workflow.cluster_id").
		Join("JOIN argo_workflows AS workflow ON workflow.id = reservation.workflow_id").
		Where("reservation.is_creation = TRUE").
		Where("reservation.needs_confirmation = TRUE").
		OrderExpr("reservation.id ASC").
		Limit(limit).
		Scan(ctx, &rows)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return rows, nil
}

// ConfirmPriorityReservation drops a creation reservation whose outcome is now
// confirmed, either because Argo reports the workflow exists or because it is
// still absent after the grace period. Other reservations of the change or
// workflow are left untouched.
func (s *argoWorkFlowStoreImpl) ConfirmPriorityReservation(ctx context.Context, changeID string) error {
	_, err := s.db.Operator.Core.NewDelete().Model((*ArgoWorkflowPriorityReservation)(nil)).
		Where("change_id = ?", changeID).
		Where("is_creation = TRUE").
		Where("needs_confirmation = TRUE").
		Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().Set("change_id", changeID))
}

// CountUnfinishedByPriority counts the pending or running workflows of a
// cluster that use the given priority value, as their stored value or through
// a reservation of a change that has not settled. It is a fast first check; the
// tier delete guard also asks Argo, because the stored value can lag behind
// what a job actually runs with.
func (s *argoWorkFlowStoreImpl) CountUnfinishedByPriority(ctx context.Context, clusterID string, priority int32) (int, error) {
	count, err := s.db.Operator.Core.NewSelect().
		Model((*ArgoWorkflow)(nil)).
		Where("cluster_id = ?", clusterID).
		Where("((priority = ? AND status IN (?)) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation "+
			"WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = ?))",
			priority, bun.In([]string{string(v1alpha1.WorkflowPending), string(v1alpha1.WorkflowRunning)}), priority).
		Count(ctx)
	return count, errorx.HandleDBError(err, nil)
}

// CountQueueAhead counts the queued workflows of the same cluster that run before
// the given workflow: a higher priority, or the same priority submitted earlier.
// Argo orders the semaphore queue the same way.
func (s *argoWorkFlowStoreImpl) CountQueueAhead(ctx context.Context, workflowID int64) (int, error) {
	var count int
	err := s.db.Operator.Core.NewRaw(`
SELECT COUNT(*) FROM argo_workflows a
JOIN argo_workflows w ON w.id = ?
WHERE a.cluster_id = w.cluster_id
  AND a.status = ?
  AND a.reason LIKE ?
  AND a.deleted_at IS NULL
  AND (a.priority > w.priority OR (a.priority = w.priority AND a.submit_time < w.submit_time))`,
		workflowID, string(v1alpha1.WorkflowPending), queuedReasonPattern).Scan(ctx, &count)
	return count, errorx.HandleDBError(err, nil)
}

// PrioritiesByIDs returns the stored priority of the given workflows.
func (s *argoWorkFlowStoreImpl) PrioritiesByIDs(ctx context.Context, ids []int64) (map[int64]int32, error) {
	priorities := make(map[int64]int32, len(ids))
	if len(ids) == 0 {
		return priorities, nil
	}
	var rows []struct {
		ID       int64 `bun:"id"`
		Priority int32 `bun:"priority"`
	}
	err := s.db.Operator.Core.NewSelect().TableExpr("argo_workflows").
		ColumnExpr("id, priority").
		Where("id IN (?)", bun.In(ids)).
		Scan(ctx, &rows)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	for _, r := range rows {
		priorities[r.ID] = r.Priority
	}
	return priorities, nil
}

// CountPendingAndRunning returns how many workflows of a cluster are pending and
// how many are running.
func (s *argoWorkFlowStoreImpl) CountPendingAndRunning(ctx context.Context, clusterID string) (pending int, running int, err error) {
	var rows []struct {
		Status v1alpha1.WorkflowPhase `bun:"status"`
		Count  int                    `bun:"count"`
	}
	err = s.db.Operator.Core.NewSelect().
		Model((*ArgoWorkflow)(nil)).
		ColumnExpr("status").
		ColumnExpr("COUNT(*) AS count").
		Where("cluster_id = ?", clusterID).
		Where("status IN (?)", bun.In([]string{string(v1alpha1.WorkflowPending), string(v1alpha1.WorkflowRunning)})).
		Group("status").
		Scan(ctx, &rows)
	if err != nil {
		return 0, 0, errorx.HandleDBError(err, nil)
	}
	for _, r := range rows {
		switch r.Status {
		case v1alpha1.WorkflowPending:
			pending = r.Count
		case v1alpha1.WorkflowRunning:
			running = r.Count
		}
	}
	return pending, running, nil
}
