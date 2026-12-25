package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var finishedDeployStatuses = []int{common.Stopped, common.Deleted, common.BuildFailed, common.DeployFailed}

type Deploy struct {
	ID int64 `bun:",pk,autoincrement" json:"id"`
	// space_id to deploy, it's 0 if deploy model
	SpaceID   int64  `bun:",notnull" json:"space_id"`
	Status    int    `bun:",notnull" json:"status"`
	GitPath   string `bun:",notnull" json:"git_path"`
	GitBranch string `bun:",notnull" json:"git_branch"`
	Env       string `bun:",nullzero" json:"env"`
	Secret    string `bun:",nullzero" json:"secret"`
	Template  string `bun:",notnull" json:"template"`
	Hardware  string `bun:",notnull" json:"hardware"`
	// for image run task, aka task_type = 1
	// running image of cluster, comes from builder or pre-define
	ImageID string `bun:",nullzero" json:"image_id"`
	// add at 2024-05
	DeployName string `json:"deploy_name"`
	// user_id trigger deploy action, rather than repo owner user_id
	UserID int64 `bun:",notnull" json:"user_id"`
	User   *User `bun:"rel:belongs-to,join:user_id=id" json:"user,omitempty"`
	// model_id to deploy, it's 0 if deploy space
	ModelID int64 `json:"model_id"`
	// repository_id of model/space/code/dataset
	RepoID     int64       `json:"repo_id"`
	Repository *Repository `bun:"rel:belongs-to,join:repo_id=id" json:"repository,omitempty"`
	// model running engine vllm or TGI
	RuntimeFramework string `bun:",nullzero" json:"runtime_framework"`
	ContainerPort    int    `json:"container_port"`
	Annotation       string `bun:",nullzero" json:"annotation"`
	MinReplica       int    `json:"min_replica"`
	MaxReplica       int    `json:"max_replica"`
	SvcName          string `json:"svc_name"`
	Endpoint         string `json:"endpoint"`
	ClusterID        string `json:"cluster_id"`
	// 1-public, 2-private, 3-extension in future
	SecureLevel int `json:"secure_level"`
	// 0-space, 1-inference, 2-finetune, 3-serverless, 4-evaluation, 5-notebook
	Type           int                          `json:"type"`
	Task           types.PipelineTask           `bun:",nullzero" json:"task"` // text-generation,text-to-image,image-to-image,text-to-speech
	UserUUID       string                       `bun:"," json:"user_uuid"`
	SKU            string                       `bun:"," json:"sku"`
	OrderDetailID  int64                        `bun:"," json:"order_detail_id"`
	EngineArgs     string                       `bun:"," json:"engine_args"`
	Variables      string                       `bun:",nullzero" json:"variables"`
	Message        string                       `bun:",nullzero" json:"message"`
	Reason         string                       `bun:",nullzero" json:"reason"`
	ClusterNode    string                       `bun:"," json:"cluster_node"`
	QueueName      string                       `bun:"," json:"queue_name"`
	OwnerNamespace string                       `bun:"," json:"owner_namespace"`
	Instances      []types.Instance             `bun:"type:jsonb" json:"instances"`
	NodeAffinity   *corev1.NodeAffinity         `json:"node_affinity,omitempty"`
	Tolerations    []types.Toleration           `json:"tolerations,omitempty"`
	PD             *types.PDConfig              `bun:"type:jsonb,nullzero" json:"pd,omitempty"`
	VolumeMounts   []types.VolumeMount          `bun:"type:jsonb,nullzero" json:"volume_mounts,omitempty"`
	ReadinessProbe *types.SandboxReadinessProbe `bun:"type:jsonb,nullzero" json:"readiness_probe,omitempty"`
	Timeout        int                          `json:"timeout,omitempty"` // reserved: written from dr.Sandbox.Timeout but not yet consumed downstream
	StatusUpdateAt time.Time                    `bun:",nullzero,notnull,default:current_timestamp" json:"status_update_at,omitempty"`
	times
}

type DeployTask struct {
	ID int64 `bun:",pk,autoincrement" json:"id"`
	// 0: build, 1: run
	TaskType int     `bun:",notnull" json:"task_type"`
	Status   int     `bun:",notnull" json:"status"`
	Message  string  `bun:",nullzero" json:"message"`
	DeployID int64   `bun:",notnull" json:"deploy_id"`
	Deploy   *Deploy `bun:"rel:belongs-to,join:deploy_id=id" json:"deploy"`
	// Insert once and load only under the dispatch lock. Excluding this
	// column from Bun's model keeps full and bulk status writes immutable.
	SandboxImageRef string `bun:"-" json:"-"`
	times
}

type deployTaskStoreImpl struct {
	db *DB
}

type DeployTaskStore interface {
	CreateDeploy(ctx context.Context, deploy *Deploy) error
	UpdateDeploy(ctx context.Context, deploy *Deploy) error
	// UpdateDeployStatusCAS writes only the webhook-managed status columns of
	// the deploy, and only when the row still carries expectedStatus — the
	// status the caller observed when it loaded and validated the record. It
	// returns false when another writer changed the row in between: the
	// caller's update is stale and must be dropped instead of clobbering the
	// newer state. This keeps terminal states (e.g. Deleted) absorb-only.
	UpdateDeployStatusCAS(ctx context.Context, deploy *Deploy, expectedStatus int) (bool, error)
	// UpdateDeployStatusIf writes only status, status_update_at and updated_at,
	// and only when the row still carries expectedStatus. It returns false when
	// another writer changed the status first, so a stale caller cannot revive
	// a Deleted deploy or overwrite webhook-managed columns.
	UpdateDeployStatusIf(ctx context.Context, deployID int64, expectedStatus, status int) (bool, error)
	// UpdateDeployStatus writes only the status and status_update_at columns,
	// unconditionally by primary key. Use it for authoritative terminal
	// transitions (e.g. marking a deploy Deleted after its workload is
	// confirmed gone) where a full-row write from a stale in-memory copy would
	// clobber concurrent webhook field updates.
	UpdateDeployStatus(ctx context.Context, deployID int64, status int) error
	// UpdateDeploySpec writes only the deploy-spec columns a config update
	// owns (image_id, env, container_port, timeout, cluster_id, hardware,
	// sku), unconditionally by primary key. It never touches the status
	// columns, so it can neither regress a concurrently written terminal
	// status nor clobber webhook status fields from a stale snapshot.
	UpdateDeploySpec(ctx context.Context, deploy *Deploy) error
	// UpdateDeployColumnsIfNotDeleted writes the given deploy columns (plus
	// updated_at, and status_update_at when "status" is included) but only
	// while the row has not been deleted. Status writes also skip stopped deploys.
	// When no row matches, the caller must treat its operation as cancelled instead of
	// resurrecting the terminal row — e.g. a sandbox created on the runner
	// while a concurrent delete finalized the deploy must be cleaned up, not
	// persisted.
	UpdateDeployColumnsIfNotDeleted(ctx context.Context, deploy *Deploy, columns ...string) (bool, error)
	GetLatestDeployBySpaceID(ctx context.Context, spaceID int64) (*Deploy, error)
	GetLatestDeploysBySpaceIDs(ctx context.Context, spaceIDs []int64) (map[int64]*Deploy, error)
	CreateDeployTask(ctx context.Context, deployTask *DeployTask) error
	UpdateDeployTask(ctx context.Context, deployTask *DeployTask) error
	// DispatchPendingTask runs submit only for eligible work. It fills the
	// sandbox task's original image under lock before submit. Use the supplied
	// store to read current state and persist the result.
	DispatchPendingTask(ctx context.Context, task *DeployTask, submit func(DeployTaskStore) error) error
	GetDeployTask(ctx context.Context, id int64) (*DeployTask, error)
	GetDeployTasksOfDeploy(ctx context.Context, deployID int64) ([]*DeployTask, error)
	// GetNewTaskAfter return the first task of the next deploy
	GetNewTaskAfter(ctx context.Context, currentDeployTaskID int64) (*DeployTask, error)
	// GetNewTaskFirst returns the first task which has  not end
	GetNewTaskFirst(ctx context.Context) (*DeployTask, error)
	// UpdateInTx updates a deploy and its tasks in one transaction. The deploy
	// status write skips finished deploys, and cancelled tasks keep their status.
	UpdateInTx(ctx context.Context, deployColumns, deployTaskColumns []string, deploy *Deploy, deployTasks ...*DeployTask) error
	// ListDeploy returns deploys of the repo visible to the user: the ones the
	// user created plus the ones owned by a namespace the user belongs to
	// (username is used to resolve the namespace membership).
	ListDeploy(ctx context.Context, repoType types.RepositoryType, repoID, userID int64, username string) ([]Deploy, error)
	ListDeployByType(ctx context.Context, req types.DeployReq) ([]Deploy, int, error)
	// DeleteDeploy marks one deploy of a repo as deleted. Permission checks
	// happen in the component layer, so it matches by deploy id and repo only.
	DeleteDeploy(ctx context.Context, repoType types.RepositoryType, repoID, deployID int64) error
	DeleteDeployNow(ctx context.Context, deployID int64) error
	// DeleteDeployByID marks one deploy as deleted by ID. Permission checks
	// happen in the component layer, so it matches by deploy id only.
	DeleteDeployByID(ctx context.Context, deployID int64) error
	ListDeployByUserID(ctx context.Context, userID int64, req *types.DeployReq) ([]Deploy, int, error)
	ListDeployByOwnerNamespace(ctx context.Context, ownerNamespace string, req *types.DeployReq) ([]Deploy, int, error)
	ListInstancesByUserID(ctx context.Context, userID int64, per, page int) ([]Deploy, int, error)
	ListFinetunesByOwnerNamespace(ctx context.Context, ownerNamespace string, per, page int) ([]Deploy, int, error)
	GetDeployByID(ctx context.Context, deployID int64) (*Deploy, error)
	// GetDeployByIDWithRelations returns a deploy by ID with Repository and User relations loaded.
	GetDeployByIDWithRelations(ctx context.Context, deployID int64) (*Deploy, error)
	GetDeployBySvcName(ctx context.Context, svcName string) (*Deploy, error)
	FindActiveDeployByName(ctx context.Context, name string) (*Deploy, error)
	// StopDeploy marks one deploy as stopped by ID, even if its repository was unlinked.
	// Repository arguments are retained for caller compatibility; callers must authorize access.
	StopDeploy(ctx context.Context, repoType types.RepositoryType, repoID, deployID int64) error
	// StopDeployByID marks one deploy as stopped by ID. Permission checks happen
	// in the component layer, so it matches by deploy id only.
	StopDeployByID(ctx context.Context, deployID int64) error
	GetServerlessDeployByRepID(ctx context.Context, repoID int64) (*Deploy, error)
	ListServerless(ctx context.Context, req types.DeployReq) ([]Deploy, int, error)
	GetRunningDeployByUserUUID(ctx context.Context, userUUID string) ([]Deploy, error)
	ListAllDeployByUID(ctx context.Context, userID int64) ([]Deploy, error)
	ListAllDeploys(ctx context.Context, req types.DeployReq, isActive bool) ([]Deploy, int, error)
	RunningVisibleToUser(ctx context.Context, nsUUID string) ([]Deploy, error)
	ListAllRunningDeploys(ctx context.Context) ([]Deploy, error)
	ListRunningDeploysByTypes(ctx context.Context, deployTypes []int) ([]Deploy, error)
	GetLastTaskByType(ctx context.Context, deployID int64, taskType int) (*DeployTask, error)
	GetClusterDeploys(ctx context.Context, req types.ClusterDeployReq) ([]Deploy, int, error)
	ListDeploysByTimeRange(ctx context.Context, req types.DeployTimeRangeReq) ([]Deploy, int, error)
	FindByDeployNameAndType(ctx context.Context, uuid, deployName string, deployType int) (*Deploy, error)
	FindActiveDeployByNameAndType(ctx context.Context, userUUID, deployName string, deployType int) (*Deploy, error)
	FindActiveSandboxByDeployName(ctx context.Context, uuid, deployName string) (*Deploy, error)
	FindActiveSandboxByResourceKey(ctx context.Context, resourceKey string) (*Deploy, error)
	FindLatestSandboxByResourceKey(ctx context.Context, resourceKey string) (*Deploy, error)
	CountRunningDeploysByNodeName(ctx context.Context, nodeName string) (int, error)
	ListDeploysNeedingReconcile(ctx context.Context, statuses []int, timeoutMin int, limit int) ([]Deploy, error)
	CountByRepoID(ctx context.Context, repoID int64) (int, error)
}

// LatestDeployBySvcNameStore provides RProxy's latest-lifecycle lookup without
// changing the shared GetDeployBySvcName contract.
type LatestDeployBySvcNameStore interface {
	GetLatestDeployBySvcName(ctx context.Context, svcName string) (*Deploy, error)
}

func NewDeployTaskStore() DeployTaskStore {
	return &deployTaskStoreImpl{db: defaultDB}
}

func NewDeployTaskStoreWithDB(db *DB) DeployTaskStore {
	return &deployTaskStoreImpl{db: db}
}

func NewLatestDeployBySvcNameStore() LatestDeployBySvcNameStore {
	return &deployTaskStoreImpl{db: defaultDB}
}

func NewLatestDeployBySvcNameStoreWithDB(db *DB) LatestDeployBySvcNameStore {
	return &deployTaskStoreImpl{db: db}
}

func (s *deployTaskStoreImpl) CreateDeploy(ctx context.Context, deploy *Deploy) error {
	return s.writeDeployAdmission(ctx, deploy, func(db bun.IDB) error {
		_, err := db.NewInsert().Model(deploy).Exec(ctx, deploy)
		return errorx.HandleDBError(err, nil)
	})
}

func (s *deployTaskStoreImpl) UpdateDeploy(ctx context.Context, deploy *Deploy) error {
	update := func(db bun.IDB) error {
		_, err := db.NewUpdate().Model(deploy).WherePK().Exec(ctx)
		return errorx.HandleDBError(err, nil)
	}
	if deploy.Status == common.Pending {
		return s.writeDeployAdmission(ctx, deploy, update)
	}
	return update(s.db.Core)
}

func (s *deployTaskStoreImpl) UpdateDeployStatusCAS(ctx context.Context, deploy *Deploy, expectedStatus int) (bool, error) {
	// updated_at is in the column list so the row keeps advancing its
	// modification time (clients that watch updated_at instead of
	// status_update_at must not see it frozen). The BeforeAppendModel hook
	// does not run for Column()-restricted updates, so the value is set
	// explicitly here.
	deploy.UpdatedAt = time.Now()
	res, err := s.db.Core.NewUpdate().Model(deploy).
		Column("status", "status_update_at", "message", "reason",
			"endpoint", "cluster_node", "queue_name", "instances", "updated_at").
		WherePK().
		Where("status = ?", expectedStatus).
		Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	return affected == 1, nil
}

func (s *deployTaskStoreImpl) UpdateDeployStatusIf(ctx context.Context, deployID int64, expectedStatus, status int) (bool, error) {
	now := time.Now()
	res, err := s.db.Core.NewUpdate().Model((*Deploy)(nil)).
		Set("status = ?", status).
		Set("status_update_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", deployID).
		Where("status = ?", expectedStatus).
		Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	return affected == 1, nil
}

func (s *deployTaskStoreImpl) UpdateDeployStatus(ctx context.Context, deployID int64, status int) error {
	_, err := s.db.Core.NewUpdate().Model((*Deploy)(nil)).
		Set("status = ?", status).
		Set("status_update_at = ?", time.Now()).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", deployID).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *deployTaskStoreImpl) UpdateDeploySpec(ctx context.Context, deploy *Deploy) error {
	// Explicit like the other column-scoped writers: the BeforeAppendModel
	// hook does not run for Column()-restricted updates.
	deploy.UpdatedAt = time.Now()
	_, err := s.db.Core.NewUpdate().Model(deploy).
		Column("image_id", "env", "container_port", "timeout",
			"cluster_id", "hardware", "sku", "updated_at").
		WherePK().
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *deployTaskStoreImpl) UpdateDeployColumnsIfNotDeleted(ctx context.Context, deploy *Deploy, columns ...string) (bool, error) {
	cols := make([]string, 0, len(columns)+2)
	cols = append(cols, columns...)
	cols = append(cols, "updated_at")
	deploy.UpdatedAt = time.Now()
	q := s.db.Core.NewUpdate().Model(deploy).WherePK().Where("status != ?", common.Deleted)
	if slices.Contains(columns, "status") {
		cols = append(cols, "status_update_at")
		deploy.StatusUpdateAt = time.Now()
		q.Where("status != ?", common.Stopped)
	}
	res, err := q.Column(cols...).Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	return affected == 1, nil
}

func (s *deployTaskStoreImpl) GetLatestDeployBySpaceID(ctx context.Context, spaceID int64) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Core.NewSelect().Model(deploy).Where("space_id = ?", spaceID).Order("created_at DESC").Limit(1).Scan(ctx, deploy)
	err = errorx.HandleDBError(err, nil)
	return deploy, err
}

// GetLatestDeploysBySpaceIDs gets the latest deploy for each space ID in a single query
func (s *deployTaskStoreImpl) GetLatestDeploysBySpaceIDs(ctx context.Context, spaceIDs []int64) (map[int64]*Deploy, error) {
	if len(spaceIDs) == 0 {
		return make(map[int64]*Deploy), nil
	}

	var deploys []Deploy
	err := s.db.Core.NewSelect().
		ColumnExpr("DISTINCT ON (space_id) *").
		Model(&deploys).
		Where("space_id IN (?)", bun.In(spaceIDs)).
		Order("space_id", "created_at DESC").
		Scan(ctx)

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, errorx.HandleDBError(err, nil)
	}

	result := make(map[int64]*Deploy, len(deploys))
	for i := range deploys {
		deploy := &deploys[i]
		result[deploy.SpaceID] = deploy
	}

	return result, nil
}

func (s *deployTaskStoreImpl) CreateDeployTask(ctx context.Context, deployTask *DeployTask) error {
	return s.writeDeployTaskAdmission(ctx, deployTask.DeployID, func(db bun.IDB) error {
		return insertDeployTask(ctx, db, deployTask)
	})
}

func insertDeployTask(ctx context.Context, db bun.IDB, task *DeployTask) error {
	q := db.NewInsert().Model(task)
	if task.TaskType == common.TaskTypeDeploy && task.SandboxImageRef != "" {
		q.Value("sandbox_image_ref", "?", task.SandboxImageRef)
	}
	_, err := q.Exec(ctx, task)
	return errorx.HandleDBError(err, nil)
}

// A task may have been requeued. Ignore any in-memory binding and read the
// original value together with the status that authorizes submission.
func lockDispatchTask(ctx context.Context, tx bun.IDB, task *DeployTask) (int, error) {
	q := tx.NewSelect().Model((*DeployTask)(nil)).Column("status").
		Where("id = ? AND deploy_id = ?", task.ID, task.DeployID).For("UPDATE")
	var status int
	if task.Deploy == nil || !types.IsSandboxType(task.Deploy.Type) {
		err := q.Scan(ctx, &status)
		return status, err
	}
	var ref sql.NullString
	err := q.Column("deploy_task.sandbox_image_ref").Scan(ctx, &status, &ref)
	task.SandboxImageRef = ref.String
	return status, err
}

func (s *deployTaskStoreImpl) UpdateDeployTask(ctx context.Context, deployTask *DeployTask) error {
	update := func(db bun.IDB) error {
		_, err := db.NewUpdate().Model(deployTask).WherePK().Exec(ctx)
		return errorx.HandleDBError(err, nil)
	}
	// Adopting a sandbox can requeue an existing task instead of inserting one.
	if deployTask.Status == common.TaskStatusDeployPending {
		return s.writeDeployTaskAdmission(ctx, deployTask.DeployID, update)
	}
	return update(s.db.Core)
}

func (s *deployTaskStoreImpl) GetDeployTask(ctx context.Context, id int64) (*DeployTask, error) {
	deployTask := &DeployTask{}
	err := s.db.Core.NewSelect().Model(deployTask).Where("deploy_task.id = ?", id).
		Relation("Deploy").
		Limit(1).
		Scan(ctx, deployTask)
	err = errorx.HandleDBError(err, nil)
	return deployTask, err
}

func (s *deployTaskStoreImpl) GetDeployTasksOfDeploy(ctx context.Context, deployID int64) ([]*DeployTask, error) {
	var deployTasks []*DeployTask
	err := s.db.Core.NewSelect().Model((*DeployTask)(nil)).Where("deploy_id = ?", deployID).Scan(ctx, &deployTasks)
	err = errorx.HandleDBError(err, nil)
	return deployTasks, err
}

// GetNewTaskAfter return the first task of the next deploy
func (s *deployTaskStoreImpl) GetNewTaskAfter(ctx context.Context, currentDeployTaskID int64) (*DeployTask, error) {
	deployTask := &DeployTask{}
	err := s.db.Core.NewSelect().Model(deployTask).Relation("Deploy").
		Where("deploy_task.id > ? ", currentDeployTaskID).
		Where("(task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))").
		Order("id ASC").
		Limit(1).
		Scan(ctx, deployTask)
	err = errorx.HandleDBError(err, nil)
	return deployTask, err
}

// GetNewTaskFirst returns the first task which has  not end
func (s *deployTaskStoreImpl) GetNewTaskFirst(ctx context.Context) (*DeployTask, error) {
	deployTask := &DeployTask{}
	err := s.db.Core.NewSelect().Model(deployTask).Relation("Deploy").
		Where("(task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))").
		Order("id asc").
		Limit(1).
		Scan(ctx, deployTask)
	err = errorx.HandleDBError(err, nil)
	return deployTask, err
}

func (s *deployTaskStoreImpl) UpdateInTx(ctx context.Context, deployColumns, deployTaskColumns []string, deploy *Deploy, deployTasks ...*DeployTask) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if deploy != nil {
			deployColumns = append(deployColumns, "updated_at")
			deploy.UpdatedAt = time.Now()
			q := tx.NewUpdate().Model(deploy).WherePK().Where("status != ?", common.Deleted)
			if slices.Contains(deployColumns, "status") {
				q.Where("status NOT IN (?)", bun.In(finishedDeployStatuses))
				// A PATCH may replace the image while the worker holds KEY SHARE.
				// A failed dispatch must not mark that newer configuration failed.
				if types.IsSandboxType(deploy.Type) && len(deployTasks) == 1 && deployTasks[0].SandboxImageRef != "" {
					q.Where("image_id = ?", deployTasks[0].SandboxImageRef)
				}
				deployColumns = append(deployColumns, "status_update_at")
				deploy.StatusUpdateAt = time.Now()
			}
			_, err := q.Column(deployColumns...).Exec(ctx)
			err = errorx.HandleDBError(err, nil)
			if err != nil {
				return fmt.Errorf("failed to update deploy,%w", err)
			}
		}

		if len(deployTasks) > 0 {
			for _, t := range deployTasks {
				t.UpdatedAt = time.Now()
			}
			deployTaskColumns = append(deployTaskColumns, "updated_at")
			_, err := tx.NewUpdate().
				Model(&deployTasks).
				Column(deployTaskColumns...).
				Where("deploy_task.status != ?", common.TaskStatusCancelled).
				Bulk().
				Exec(ctx)
			err = errorx.HandleDBError(err, nil)
			if err != nil {
				return fmt.Errorf("failed to update deploy tasks in tx,%w", err)
			}
		}

		return nil
	})
}

// ListDeploy returns the deploys of a repo visible to the user: the deploys
// the user created plus the deploys whose owner namespace is a namespace the
// user belongs to (user namespace or an organization the user is a member of).
// Organization instances stay visible to every member per issue
// csghub-portal#3416, while other users' personal instances stay hidden.
func (s *deployTaskStoreImpl) ListDeploy(ctx context.Context, repoType types.RepositoryType, repoID, userID int64, username string) ([]Deploy, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).
		Where("repo_id = ?", repoID).
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.
				WhereOr("user_id = ?", userID).
				WhereOr("owner_namespace = ? OR owner_namespace IN (?)",
					username,
					s.db.Operator.Core.NewSelect().
						Model((*Organization)(nil)).
						Column("organization.path").
						Join("JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL").
						Where("member.user_id = ?", userID),
				)
		})
	if repoType == types.ModelRepo {
		query = query.Where("status != ?", common.Deleted)
	}
	query = query.Order("id desc")
	if repoType == types.SpaceRepo {
		query = query.Limit(1)
	}
	_, err := query.Exec(ctx, &result)
	err = errorx.HandleDBError(err, nil)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *deployTaskStoreImpl) DeleteDeployNow(ctx context.Context, deployID int64) error {
	// only delete the deploy of specific repo was triggered by current login user
	res, err := s.db.BunDB.Exec("Delete from deploys where id = ?", deployID)
	err = assertAffectedOneRow(res, err)
	err = errorx.HandleDBError(err, nil)
	return err
}

// DeleteDeploy marks one deploy of a repo as deleted and atomically invalidates
// any active private instance shares in the same transaction. Permission checks
// happen in the component layer, so it matches by deploy id and repo only.
func (s *deployTaskStoreImpl) DeleteDeploy(ctx context.Context, repoType types.RepositoryType, repoID, deployID int64) error {
	return s.deleteDeployAndInvalidateShares(ctx, deployID, &repoID)
}

// DeleteDeployByID marks one deploy as deleted by ID and atomically invalidates
// any active private instance shares in the same transaction. Permission checks
// happen in the component layer, so it matches by deploy id only.
func (s *deployTaskStoreImpl) DeleteDeployByID(ctx context.Context, deployID int64) error {
	return s.deleteDeployAndInvalidateShares(ctx, deployID, nil)
}

func (s *deployTaskStoreImpl) deleteDeployAndInvalidateShares(ctx context.Context, deployID int64, repoID *int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var deployType int
		sel := tx.NewSelect().Model((*Deploy)(nil)).Column("type").Where("id = ?", deployID)
		upd := tx.NewUpdate().Model((*Deploy)(nil)).Set("status = ?", common.Deleted).Where("id = ?", deployID)
		if repoID != nil {
			sel = sel.Where("repo_id = ?", *repoID)
			upd = upd.Where("repo_id = ?", *repoID)
		}
		if err := lockForPG(tx, sel, "UPDATE").Scan(ctx, &deployType); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		res, err := upd.Exec(ctx)
		if err := assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if shareType, ok := types.InstanceShareTypeFromDeployType(deployType); ok {
			key := InstanceShareKey{InstanceType: shareType, InstanceID: deployID}
			if err := autoRevokeSharesTx(ctx, tx, &key, 0, types.InstanceShareReasonInstanceDeleted, time.Now().UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *deployTaskStoreImpl) ListDeployByUserID(ctx context.Context, userID int64, req *types.DeployReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Where("user_id = ? and type = ?", userID, req.DeployType)
	query = query.Where("status != ?", common.Deleted)
	if req.RepoType == types.ModelRepo {
		query = query.Where("model_id > 0")
	}
	query = query.Order("id desc")
	if req.RepoType == types.SpaceRepo {
		query = query.Where("space_id > 0")
		query = query.Limit(1)
	}
	query = query.Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

func (s *deployTaskStoreImpl) ListDeployByOwnerNamespace(ctx context.Context, ownerNamespace string, req *types.DeployReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Where("owner_namespace = ? and type = ?", ownerNamespace, req.DeployType)
	query = query.Where("status != ?", common.Deleted)
	if req.RepoType == types.ModelRepo {
		query = query.Where("model_id > 0")
	}
	query = query.Order("id desc")
	if req.RepoType == types.SpaceRepo {
		query = query.Where("space_id > 0")
	}
	query = query.Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

func (s *deployTaskStoreImpl) ListInstancesByUserID(ctx context.Context, userID int64, per, page int) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Where("user_id = ?", userID)
	query = query.Where("type = ? and status != ?", types.FinetuneType, common.Deleted)
	query = query.Order("id desc")
	query = query.Limit(per).Offset((page - 1) * per)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

func (s *deployTaskStoreImpl) ListFinetunesByOwnerNamespace(ctx context.Context, ownerNamespace string, per, page int) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Where("owner_namespace = ?", ownerNamespace)
	query = query.Where("type = ? and status != ?", types.FinetuneType, common.Deleted)
	query = query.Order("id desc")
	query = query.Limit(per).Offset((page - 1) * per)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

func (s *deployTaskStoreImpl) GetDeployByID(ctx context.Context, deployID int64) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Operator.Core.NewSelect().Model(deploy).Where("id = ?", deployID).Scan(ctx, deploy)
	err = errorx.HandleDBError(err, errorx.Ctx().Set("deploy_id", deployID))
	return deploy, err
}

func (s *deployTaskStoreImpl) GetDeployByIDWithRelations(ctx context.Context, deployID int64) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Operator.Core.NewSelect().Model(deploy).
		Relation("Repository").
		Relation("User").
		Where("deploy.id = ?", deployID).
		Scan(ctx, deploy)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("deploy_id", deployID))
	}
	return deploy, nil
}

func (s *deployTaskStoreImpl) GetDeployBySvcName(ctx context.Context, svcName string) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Operator.Core.NewSelect().Model(deploy).Where("svc_name = ?", svcName).Scan(ctx, deploy)
	err = errorx.HandleDBError(err, nil)
	return deploy, err
}

// GetLatestDeployBySvcName returns the newest lifecycle row for a service
// name. This lookup is intentionally reserved for RProxy, where names may be
// reclaimed after deletion and routing must honor the latest row.
func (s *deployTaskStoreImpl) GetLatestDeployBySvcName(ctx context.Context, svcName string) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Operator.Core.NewSelect().Model(deploy).
		Where("svc_name = ?", svcName).
		Order("id DESC").Limit(1).
		Scan(ctx, deploy)
	err = errorx.HandleDBError(err, nil)
	return deploy, err
}

// FindActiveDeployByName reserves public service names across every deploy type.
func (s *deployTaskStoreImpl) FindActiveDeployByName(ctx context.Context, name string) (*Deploy, error) {
	var deploy Deploy
	err := s.db.Core.NewSelect().Model(&deploy).
		Where("(svc_name = ? OR deploy_name = ?) AND status != ?", name, name, common.Deleted).
		Order("id DESC").Limit(1).Scan(ctx, &deploy)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &deploy, nil
}

// StopDeploy uses the deployment ID because repository deletion can clear repo_id.
// Repository arguments are retained for caller compatibility; callers must authorize access.
func (s *deployTaskStoreImpl) StopDeploy(ctx context.Context, repoType types.RepositoryType, repoID, deployID int64) error {
	return s.StopDeployByID(ctx, deployID)
}

// StopDeployByID marks one deploy as stopped by ID. Permission checks happen
// in the component layer, so it matches by deploy id only.
func (s *deployTaskStoreImpl) StopDeployByID(ctx context.Context, deployID int64) error {
	res, err := s.db.BunDB.Exec("Update deploys set status=?,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = ?", common.Stopped, deployID)
	err = assertAffectedOneRow(res, err)
	err = errorx.HandleDBError(err, nil)
	return err
}

func (s *deployTaskStoreImpl) GetServerlessDeployByRepID(ctx context.Context, repoID int64) (*Deploy, error) {
	deploy := &Deploy{}
	err := s.db.Operator.Core.NewSelect().Model(deploy).Where("repo_id = ? and type = ?", repoID, types.ServerlessType).Scan(ctx, deploy)
	err = errorx.HandleDBError(err, nil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("select serverless deploy error, %w", err)
	}
	return deploy, nil
}

func (s *deployTaskStoreImpl) CountByRepoID(ctx context.Context, repoID int64) (int, error) {
	count, err := s.db.Operator.Core.NewSelect().
		Model((*Deploy)(nil)).
		Where("repo_id = ?", repoID).
		Count(ctx)
	return count, errorx.HandleDBError(err, nil)
}

func (s *deployTaskStoreImpl) ListServerless(ctx context.Context, req types.DeployReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Where("type = ?", req.DeployType)
	query = query.Where("status != ?", common.Deleted)

	if len(req.Status) > 0 {
		query = query.Where("status in (?)", bun.In(req.Status))
	}

	searchQuery := strings.TrimSpace(req.Query)
	if searchQuery != "" {
		searchPattern := "%" + strings.ToLower(searchQuery) + "%"
		query = query.Where("LOWER(deploy_name) LIKE ? OR LOWER(git_path) LIKE ?", searchPattern, searchPattern)
	}

	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}

	query = query.Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	_, err = query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

func (s *deployTaskStoreImpl) ListDeployByType(ctx context.Context, req types.DeployReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Relation("User")
	// remove invalid records
	query = query.Where("user_id != 0")
	if len(req.DeployTypes) > 0 {
		query = query.Where("type in (?)", bun.In(req.DeployTypes))
	}
	if len(req.Status) == 0 {
		query = query.Where("status != ?", common.Deleted)
	} else {
		query = query.Where("status in (?)", bun.In(req.Status))
	}

	if req.Query != "" {
		query = query.Where("deploy_name LIKE ? OR  \"user\".\"username\" LIKE ? OR cluster_id LIKE ?", "%"+req.Query+"%", "%"+req.Query+"%", "%"+req.Query+"%")
	}

	if req.StartTime != nil {
		query = query.Where("deploy.created_at >= ?", req.StartTime)
	}
	if req.EndTime != nil {
		query = query.Where("deploy.created_at <= ?", req.EndTime)
	}

	query = query.Order("deploy.created_at DESC").Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

type DeployFilter struct {
	UserID *int64
	Type   *int
	Status []int
}

func (s *deployTaskStoreImpl) GetDeploys(ctx context.Context, filter DeployFilter) ([]Deploy, error) {
	var result []Deploy
	q := s.db.Operator.Core.NewSelect().Model(&result)
	if filter.UserID != nil {
		q = q.Where("user_id = ?", *filter.UserID)
	}
	if filter.Type != nil {
		q = q.Where("type = ?", *filter.Type)
	}
	if len(filter.Status) > 0 {
		q = q.Where("status in (?)", bun.In(filter.Status))
	}
	_, err := q.Exec(ctx, &result)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		err = errorx.HandleDBError(err, nil)
		return nil, fmt.Errorf("select deploy with filter from db failed, error:%w", err)
	}

	return result, nil
}

func (s *deployTaskStoreImpl) GetRunningDeployByUserUUID(ctx context.Context, userUUID string) ([]Deploy, error) {
	// get all running inference and finetune of user
	var result []Deploy
	_, err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("user_uuid = ?", userUUID).
		Where("type in (?)", bun.In([]int{
			types.SpaceType,
			types.InferenceType,
			types.FinetuneType,
			types.EvaluationType,
			types.NotebookType,
			types.SandboxType,
		})).
		Where("status not in (?)", bun.In([]int{common.Stopped, common.Deleted})).
		Exec(ctx, &result)
	if err != nil && errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

func (s *deployTaskStoreImpl) ListAllDeployByUID(ctx context.Context, userID int64) ([]Deploy, error) {
	var result []Deploy
	err := s.db.Core.NewSelect().Model((*Deploy)(nil)).Where("user_id = ? AND status IN (?)", userID, bun.In([]int{common.Running, common.Deploying, common.Building, common.BuildInQueue})).Scan(ctx, &result)

	err = errorx.HandleDBError(err, nil)
	return result, err
}

func (s *deployTaskStoreImpl) RunningVisibleToUser(ctx context.Context, nsUUID string) ([]Deploy, error) {
	var result []Deploy
	q := s.db.Operator.Core.NewSelect().
		Model(&result).
		Relation("Repository").
		Relation("User").
		// running dedicated and serverless model inference
		Where("status = ? and type in (?)", common.Running, bun.In([]int64{types.InferenceType, types.ServerlessType}))
	if strings.TrimSpace(nsUUID) != "" {
		q = q.WhereGroup("AND", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.WhereOr("deploy.user_uuid = ?", nsUUID). // user owned
										WhereOr("secure_level = ?", types.EndpointPublic) // other users owned but public
		})
	} else {
		q = q.Where("secure_level = ?", types.EndpointPublic)
	}
	err := q.Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return []Deploy{}, nil
	}
	err = errorx.HandleDBError(err, nil)
	return result, err
}

// list all deploy
func (s *deployTaskStoreImpl) ListAllDeploys(ctx context.Context, req types.DeployReq, isActive bool) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result)
	if isActive {
		query = query.Where("status != ?", common.Deleted)
	}
	query = query.Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}
	return result, total, nil
}

// ListAllRunningDeploys returns only Running deployments for accounting
// metering and compute usage statistics.
func (s *deployTaskStoreImpl) ListAllRunningDeploys(ctx context.Context) ([]Deploy, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result)
	query = query.Where("status = ?", common.Running)
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, err
	}
	return result, nil
}

func (s *deployTaskStoreImpl) ListRunningDeploysByTypes(ctx context.Context, deployTypes []int) ([]Deploy, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result)
	query = query.Where("status IN (?, ?)", common.Running, common.Sleeping)
	query = query.Where("type IN (?)", bun.In(deployTypes))
	_, err := query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, err
	}
	return result, nil
}

func (s *deployTaskStoreImpl) CountRunningDeploysByNodeName(ctx context.Context, nodeName string) (int, error) {
	count, err := s.db.Operator.Core.NewSelect().Model(&Deploy{}).
		Where("status = ?", common.Running).
		Where("? = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ','))", nodeName).
		Count(ctx)
	if err != nil {
		return 0, errorx.HandleDBError(err, nil)
	}
	return count, nil
}

func (s *deployTaskStoreImpl) GetLastTaskByType(ctx context.Context, deployID int64, taskType int) (*DeployTask, error) {
	var result DeployTask
	err := s.db.Operator.Core.NewSelect().Model(&result).Relation("Deploy").
		Where("deploy_id = ? and task_type = ?", deployID, taskType).
		Order("id DESC").
		Limit(1).
		Scan(ctx, &result)
	err = errorx.HandleDBError(err, nil)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *deployTaskStoreImpl) GetClusterDeploys(ctx context.Context, req types.ClusterDeployReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Relation("User")

	if req.ClusterID != "" {
		query = query.Where("cluster_id = ?", req.ClusterID)
	}
	if req.ClusterNode != "" {
		query = query.Where(
			"? = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ','))",
			req.ClusterNode,
		)
	}
	query = query.Where("status != ?", common.Deleted)
	if req.Status != nil {
		query = query.Where("status = ?", *req.Status)
	}
	if req.ResourceName != "" {
		query = query.Where("hardware = ?", req.ResourceName)
	}
	if req.ResourceID > 0 {
		query = query.Where("sku = ?", strconv.Itoa(req.ResourceID))
	}
	if req.Search != "" {
		searchPattern := "%" + req.Search + "%"
		query = query.Where("deploy_name LIKE ? OR svc_name LIKE ? OR \"user\".\"username\" LIKE ?",
			searchPattern, searchPattern, searchPattern)
	}

	if req.StartTime != nil {
		query = query.Where("deploy.created_at >= ?", req.StartTime)
	}
	if req.EndTime != nil {
		query = query.Where("deploy.created_at <= ?", req.EndTime)
	}

	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}

	query = query.Order("id DESC").Limit(req.Per).Offset((req.Page - 1) * req.Per)
	_, err = query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}

	return result, total, nil
}
func (s *deployTaskStoreImpl) ListDeploysByTimeRange(ctx context.Context, req types.DeployTimeRangeReq) ([]Deploy, int, error) {
	var result []Deploy
	query := s.db.Operator.Core.NewSelect().Model(&result).Relation("User")

	if req.StartTime != nil {
		query = query.Where("deploy.created_at >= ?", req.StartTime)
	}
	if req.EndTime != nil {
		query = query.Where("deploy.created_at <= ?", req.EndTime)
	}

	// Get total count
	total, err := query.Count(ctx)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}

	// Apply pagination
	if req.PageSize > 0 {
		query = query.Limit(req.PageSize)
	}
	if req.Page > 0 {
		query = query.Offset((req.Page - 1) * req.PageSize)
	}

	query = query.Order("deploy.created_at DESC")
	_, err = query.Exec(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, err
	}

	return result, total, nil
}

func (s *deployTaskStoreImpl) FindByDeployNameAndType(ctx context.Context, uuid, deployName string, deployType int) (*Deploy, error) {
	var result Deploy
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("user_uuid = ? and deploy_name = ? and type = ?", uuid, deployName, deployType).
		Scan(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

func (s *deployTaskStoreImpl) FindActiveDeployByNameAndType(ctx context.Context, userUUID, deployName string, deployType int) (*Deploy, error) {
	var result Deploy
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("user_uuid = ? and deploy_name = ? and type = ? and status != ?", userUUID, deployName, deployType, common.Deleted).
		Scan(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

// FindActiveSandboxByDeployName looks up a non-deleted sandbox deploy (persistent or
// ephemeral) by user UUID and deploy name. Returns (nil, nil) when absent. The
// status != Deleted filter matters for proxy lookup: a deleted deploy's SvcName is
// still populated, so without it GetProxyURL would hand back a proxy URL for a
// sandbox that no longer exists (404).
func (s *deployTaskStoreImpl) FindActiveSandboxByDeployName(ctx context.Context, uuid, deployName string) (*Deploy, error) {
	var result Deploy
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("user_uuid = ? and deploy_name = ? and type IN (?) and status != ?", uuid, deployName,
			bun.In([]int{types.SandboxType, types.SandboxEphemeralType}), common.Deleted).
		Order("id DESC").
		Limit(1).
		Scan(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

// FindActiveSandboxByResourceKey performs the global collision check required
// for orchestrated resource keys. Ownership is verified separately from the
// persisted allocation annotations; the key alone never authorizes adoption.
func (s *deployTaskStoreImpl) FindActiveSandboxByResourceKey(ctx context.Context, resourceKey string) (*Deploy, error) {
	if strings.TrimSpace(resourceKey) == "" {
		return nil, errorx.BadRequest(errors.New("sandbox resource key is required"), nil)
	}
	var result Deploy
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("(deploy_name = ? OR svc_name = ?) AND type IN (?) AND status != ?", resourceKey, resourceKey,
			bun.In([]int{types.SandboxType, types.SandboxEphemeralType}), common.Deleted).
		Order("id DESC").Limit(1).Scan(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

func (s *deployTaskStoreImpl) FindLatestSandboxByResourceKey(ctx context.Context, resourceKey string) (*Deploy, error) {
	if strings.TrimSpace(resourceKey) == "" {
		return nil, errorx.BadRequest(errors.New("sandbox resource key is required"), nil)
	}
	var result Deploy
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("(deploy_name = ? OR svc_name = ?) AND type IN (?)", resourceKey, resourceKey,
			bun.In([]int{types.SandboxType, types.SandboxEphemeralType})).
		Order("id DESC").Limit(1).Scan(ctx, &result)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

func (s *deployTaskStoreImpl) ListDeploysNeedingReconcile(ctx context.Context, statuses []int, timeoutMin int, limit int) ([]Deploy, error) {
	var result []Deploy
	timeoutAt := time.Now().Add(-time.Duration(timeoutMin) * time.Minute)

	err := s.db.Operator.Core.NewSelect().
		Model(&result).
		Where("status_update_at < ?", timeoutAt).
		Where("status IN (?)", bun.In(statuses)).
		Limit(limit).
		Order("status_update_at ASC").
		Scan(ctx)

	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}
