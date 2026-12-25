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

// ClusterWorkflowPriority is a priority tier an admin defines for one cluster.
type ClusterWorkflowPriority struct {
	ID            int64     `bun:",pk,autoincrement" json:"id"`
	ClusterID     string    `bun:",notnull" json:"cluster_id"`
	LevelName     string    `bun:",notnull" json:"level_name"`
	PriorityValue int32     `bun:",notnull" json:"priority_value"`
	SortOrder     int       `bun:",notnull,default:0" json:"sort_order"`
	CreatedAt     time.Time `bun:",notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt     time.Time `bun:",notnull,default:current_timestamp" json:"updated_at"`
}

type ClusterWorkflowPriorityStore interface {
	ListByCluster(ctx context.Context, clusterID string) ([]ClusterWorkflowPriority, error)
	FindByClusterAndID(ctx context.Context, clusterID string, id int64) (*ClusterWorkflowPriority, error)
	FindByID(ctx context.Context, id int64) (*ClusterWorkflowPriority, error)
	Create(ctx context.Context, priority *ClusterWorkflowPriority) error
	Update(ctx context.Context, priority *ClusterWorkflowPriority) error
	Delete(ctx context.Context, clusterID string, id int64) error
	DeleteIfUnused(ctx context.Context, clusterID string, id int64, verify func(context.Context, int32) error) error
}

type clusterWorkflowPriorityStoreImpl struct {
	db *DB
}

func NewClusterWorkflowPriorityStore() ClusterWorkflowPriorityStore {
	return &clusterWorkflowPriorityStoreImpl{db: defaultDB}
}

func NewClusterWorkflowPriorityStoreWithDB(db *DB) ClusterWorkflowPriorityStore {
	return &clusterWorkflowPriorityStoreImpl{db: db}
}

func (s *clusterWorkflowPriorityStoreImpl) ListByCluster(ctx context.Context, clusterID string) ([]ClusterWorkflowPriority, error) {
	var tiers []ClusterWorkflowPriority
	err := s.db.Operator.Core.NewSelect().Model(&tiers).
		Where("cluster_id = ?", clusterID).
		Order("sort_order ASC").Order("priority_value DESC").
		Scan(ctx)
	return tiers, errorx.HandleDBError(err, errorx.Ctx().Set("cluster_id", clusterID))
}

func (s *clusterWorkflowPriorityStoreImpl) FindByClusterAndID(ctx context.Context, clusterID string, id int64) (*ClusterWorkflowPriority, error) {
	tier := &ClusterWorkflowPriority{}
	err := s.db.Operator.Core.NewSelect().Model(tier).
		Where("cluster_id = ?", clusterID).
		Where("id = ?", id).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return tier, nil
}

func (s *clusterWorkflowPriorityStoreImpl) FindByID(ctx context.Context, id int64) (*ClusterWorkflowPriority, error) {
	tier := &ClusterWorkflowPriority{}
	err := s.db.Operator.Core.NewSelect().Model(tier).
		Where("id = ?", id).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return tier, nil
}

func (s *clusterWorkflowPriorityStoreImpl) Create(ctx context.Context, priority *ClusterWorkflowPriority) error {
	_, err := s.db.Operator.Core.NewInsert().Model(priority).Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().Set("cluster_id", priority.ClusterID))
}

func (s *clusterWorkflowPriorityStoreImpl) Update(ctx context.Context, priority *ClusterWorkflowPriority) error {
	priority.UpdatedAt = time.Now()
	res, err := s.db.Operator.Core.NewUpdate().Model(priority).
		Column("level_name", "priority_value", "sort_order", "updated_at").
		Where("id = ?", priority.ID).
		Where("cluster_id = ?", priority.ClusterID).
		Exec(ctx)
	if err := assertAffectedOneRowOrNoRows(res, err); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", priority.ID))
	}
	return nil
}

func (s *clusterWorkflowPriorityStoreImpl) Delete(ctx context.Context, clusterID string, id int64) error {
	res, err := s.db.Operator.Core.NewDelete().Model((*ClusterWorkflowPriority)(nil)).
		Where("id = ?", id).
		Where("cluster_id = ?", clusterID).
		Exec(ctx)
	if err := assertAffectedOneRowOrNoRows(res, err); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return nil
}

// DeleteIfUnused deletes a tier only when no unfinished workflow of the cluster
// uses its value. The tier row is locked for the whole check, verification and
// delete; the value is the one read under that lock, so an administrator's
// concurrent edit of the tier cannot make the count and the Argo check test a
// stale value. Every writer that assigns the value takes the same lock, so a
// job submitted while the check runs is either seen by the count or blocked
// until the tier is gone and then rejected. verify runs inside the lock after
// the count, so a value that has just become live in Argo (a change that settled
// and released its reservation) is seen before the delete commits. Returns the
// error of verify, ErrJobPriorityTierInUse when the counted value is used, and
// ErrDatabaseNoRows when the tier no longer exists.
func (s *clusterWorkflowPriorityStoreImpl) DeleteIfUnused(ctx context.Context, clusterID string, id int64, verify func(context.Context, int32) error) error {
	return s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		tier := &ClusterWorkflowPriority{}
		err := tx.NewSelect().Model(tier).
			Where("cluster_id = ?", clusterID).
			Where("id = ?", id).
			For("UPDATE").
			Limit(1).
			Scan(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorx.ErrDatabaseNoRows
			}
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		priorityValue := tier.PriorityValue
		count, err := tx.NewSelect().Model((*ArgoWorkflow)(nil)).
			Where("cluster_id = ?", clusterID).
			Where("((priority = ? AND status IN (?)) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation "+
				"WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = ?))",
				priorityValue, bun.In([]string{
					string(v1alpha1.WorkflowPending), string(v1alpha1.WorkflowRunning)}), priorityValue).
			Count(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		if count > 0 {
			return errorx.ErrJobPriorityTierInUse
		}
		if verify != nil {
			if err := verify(ctx, priorityValue); err != nil {
				return err
			}
		}
		_, err = tx.NewDelete().Model((*ClusterWorkflowPriority)(nil)).Where("id = ?", id).Exec(ctx)
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	})
}
