package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type mirrorStoreImpl struct {
	db *DB
}

type MirrorStore interface {
	IsExist(ctx context.Context, repoID int64) (exists bool, err error)
	IsRepoExist(ctx context.Context, repoType types.RepositoryType, namespace, name string) (exists bool, err error)
	FindByRepoID(ctx context.Context, repoID int64) (*Mirror, error)
	FindByID(ctx context.Context, ID int64, forUpdate ...bool) (*Mirror, error)
	FindByIDs(ctx context.Context, IDs []int64) ([]Mirror, error)
	FindByRepoPath(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*Mirror, error)
	IndexSyncWithPagination(ctx context.Context, query MirrorSyncListQuery) ([]Mirror, int, error)
	FindWithMapping(ctx context.Context, repoType types.RepositoryType, namespace, name string, mapping types.Mapping) (*Repository, error)
	Create(ctx context.Context, mirror *Mirror) (*Mirror, error)
	NoPushMirror(ctx context.Context) ([]Mirror, error)
	PushedMirror(ctx context.Context) ([]Mirror, error)
	Update(ctx context.Context, mirror *Mirror) (err error)
	Unfinished(ctx context.Context) ([]Mirror, error)
	Finished(ctx context.Context) ([]Mirror, error)
	ToSyncRepo(ctx context.Context) ([]Mirror, error)
	ToSyncLfs(ctx context.Context) ([]Mirror, error)
	IndexWithPagination(ctx context.Context, per, page int, filter types.MirrorFilter, hasRepo bool) (mirrors []Mirror, count int, err error)
	StatusCount(ctx context.Context) ([]MirrorStatusCount, error)
	// QueueCounts counts distinct waiting repositories for the Repo and LFS stages.
	QueueCounts(ctx context.Context) (types.MirrorMetricsQueues, error)
	UpdateMirrorAndRepository(ctx context.Context, mirror *Mirror, repo *Repository) error
	FindBySourceURLs(ctx context.Context, sourceURLs []string) ([]Mirror, error)
	BatchUpdate(ctx context.Context, mirrors []Mirror) error
	BatchCreate(ctx context.Context, mirrors []Mirror) error
	ToBeScheduled(ctx context.Context) ([]Mirror, error)
	DeferScheduledMirror(ctx context.Context, mirrorID int64, until time.Time) error
	Delete(ctx context.Context, mirror *Mirror) error
	DeleteWithTaskCancelTx(ctx context.Context, mirrorID int64, jobCancelClient MirrorJobCancelClient) error
}

// MirrorSyncListQuery contains database-level mirror sync filters and pagination.
type MirrorSyncListQuery struct {
	Page     int
	Per      int
	Search   string
	Statuses []types.MirrorTaskStatus
}

func NewMirrorStore() MirrorStore {
	return &mirrorStoreImpl{
		db: defaultDB,
	}
}

func NewMirrorStoreWithDB(db *DB) MirrorStore {
	return &mirrorStoreImpl{
		db: db,
	}
}

type Mirror struct {
	ID int64 `bun:",pk,autoincrement" json:"id"`
	// Interval is retained only for database schema compatibility.
	Interval       string       `bun:",notnull" json:"-"`
	SourceUrl      string       `bun:",notnull" json:"source_url"`
	MirrorSourceID int64        `bun:",notnull" json:"mirror_source_id"`
	MirrorSource   MirrorSource `bun:"rel:belongs-to,join:mirror_source_id=id" json:"mirror_source"`
	//source user name
	Username string `bun:",nullzero" json:"-"`
	// source access token
	AccessToken            string                 `bun:",nullzero" json:"-"`
	PushUrl                string                 `bun:",nullzero" json:"-"`
	PushUsername           string                 `bun:",nullzero" json:"-"`
	PushAccessToken        string                 `bun:",nullzero" json:"-"`
	RepositoryID           int64                  `bun:",notnull" json:"repository_id"`
	RepositoryType         types.RepositoryType   `bun:"repository_type,nullzero" json:"repository_type"`
	RepositoryCreatorID    int64                  `bun:"repository_creator_id,nullzero" json:"-"`
	Repository             *Repository            `bun:"rel:belongs-to,join:repository_id=id" json:"repository"`
	LastUpdatedAt          time.Time              `bun:",nullzero" json:"last_updated_at"`
	SourceRepoPath         string                 `bun:",nullzero" json:"source_repo_path"`
	LocalRepoPath          string                 `bun:",nullzero" json:"local_repo_path"`
	LastMessage            string                 `bun:",nullzero" json:"last_message"`
	MirrorTaskID           int64                  `bun:",nullzero" json:"mirror_task_id"`
	MirrorTasks            []*MirrorTask          `bun:"rel:has-many,join:mirror_task_id=id" json:"mirror_task"`
	PushMirrorCreated      bool                   `bun:",nullzero,default:false" json:"push_mirror_created"`
	Status                 types.MirrorTaskStatus `bun:",nullzero" json:"status"`
	Progress               int8                   `bun:",nullzero" json:"progress"`
	NextExecutionTimestamp time.Time              `bun:",nullzero" json:"next_execution_timestamp"`
	Priority               types.MirrorPriority   `bun:"mirror_priority,notnull,default:0" json:"priority"`
	RetryCount             int                    `bun:",nullzero" json:"retry_count"`
	RemoteUpdatedAt        time.Time              `bun:",nullzero" json:"remote_updated_at"`
	CurrentTaskID          int64                  `bun:",nullzero" json:"current_task_id"`
	CurrentTask            *MirrorTask            `bun:"rel:has-one,join:current_task_id=id" json:"current_task"`

	times
}

type MirrorStatusCount struct {
	Status types.MirrorTaskStatus `bun:"status"`
	Count  int                    `bun:"count"`
}

func (m *Mirror) RepoPath() string {
	if m.Repository != nil {
		return fmt.Sprintf("%ss/%s", m.Repository.RepositoryType, m.Repository.Path)
	}
	return ""
}

func (m *Mirror) SetStatus(status types.MirrorTaskStatus) {
	m.Status = status
}

func (s *mirrorStoreImpl) IsExist(ctx context.Context, repoID int64) (exists bool, err error) {
	var mirror Mirror
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model(&mirror).
		Where("repository_id=?", repoID).
		Exists(ctx)
	return
}

// IsRepoExist checks repository identity without treating path casing as distinct.
func (s *mirrorStoreImpl) IsRepoExist(ctx context.Context, repoType types.RepositoryType, namespace, name string) (exists bool, err error) {
	var repo Repository
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model(&repo).
		Where("LOWER(path) = LOWER(?)", fmt.Sprintf("%s/%s", namespace, name)).
		Where("repository_type=?", repoType).
		Exists(ctx)
	return
}

func (s *mirrorStoreImpl) FindByRepoID(ctx context.Context, repoID int64) (*Mirror, error) {
	var mirror Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirror).
		Relation("CurrentTask").
		Relation("Repository").
		Relation("MirrorTasks").
		Where("repository_id=?", repoID).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &mirror, nil
}

func (s *mirrorStoreImpl) FindByID(ctx context.Context, ID int64, forUpdate ...bool) (*Mirror, error) {
	var mirror Mirror
	query := s.db.Operator.Core.NewSelect().
		Model(&mirror).
		Relation("Repository").
		Where("mirror.id=?", ID)

	// Check if forUpdate is true
	if len(forUpdate) > 0 && forUpdate[0] {
		query = query.For("UPDATE OF mirror")
	}

	err := query.Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &mirror, nil
}

// IndexSyncWithPagination applies database filters and orders current tasks by latest update before loading one page.
func (s *mirrorStoreImpl) IndexSyncWithPagination(ctx context.Context, query MirrorSyncListQuery) ([]Mirror, int, error) {
	var mirrors []Mirror
	q := s.newMirrorSyncSelect(&mirrors, query.Search).
		OrderExpr("current_task.updated_at DESC NULLS LAST, mirror.id DESC")
	if len(query.Statuses) > 0 {
		q = q.Where("current_task.status IN (?)", bun.In(query.Statuses))
	}
	count, err := q.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	if err := q.Limit(query.Per).Offset((query.Page - 1) * query.Per).Scan(ctx); err != nil {
		return nil, 0, err
	}
	return mirrors, count, nil
}

// newMirrorSyncSelect applies relations and static search shared by mirror sync queries.
func (s *mirrorStoreImpl) newMirrorSyncSelect(mirrors *[]Mirror, search string) *bun.SelectQuery {
	q := s.db.Operator.Core.NewSelect().
		Model(mirrors).
		Relation("Repository").
		Relation("CurrentTask")
	if search == "" {
		return q
	}
	pattern := fmt.Sprintf("%%%s%%", strings.ToLower(search))
	return q.Where(
		"LOWER(mirror.source_url) LIKE ? OR LOWER(mirror.username) LIKE ? OR LOWER(repository.path) LIKE ? OR LOWER(mirror.local_repo_path) LIKE ?",
		pattern, pattern, pattern, pattern,
	)
}

func (s *mirrorStoreImpl) FindByIDs(ctx context.Context, IDs []int64) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("mirror.id in (?)", bun.In(IDs)).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) FindByRepoPath(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*Mirror, error) {
	var mirror Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirror).
		Join("JOIN repositories AS r ON mirror.repository_id = r.id ").
		Where("r.repository_type = ? AND LOWER(r.path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", namespace, name)).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &mirror, nil
}

// FindWithMapping resolves source and local repository paths without treating casing as distinct.
func (s *mirrorStoreImpl) FindWithMapping(ctx context.Context, repoType types.RepositoryType, namespace, name string, mapping types.Mapping) (*Repository, error) {
	resRepo := new(Repository)
	query := s.db.Operator.Core.
		NewSelect().
		Model(resRepo)
	path := fmt.Sprintf("%s/%s", namespace, name)
	query.Where("repository_type = ?", repoType)
	switch mapping {
	case types.HFMapping:
		// Compatibility with old data.
		// TODO: Remove path after SDK 0.4.6.
		query.Where("LOWER(hf_path) = LOWER(?) or LOWER(path) = LOWER(?)", path, path)
	case types.ModelScopeMapping:
		query.Where("LOWER(ms_path) = LOWER(?)", path)
	case types.AutoMapping:
		query.Where("LOWER(hf_path) = LOWER(?) or LOWER(ms_path) = LOWER(?) or LOWER(path) = LOWER(?)", path, path, path)
	default:
		// for csg path
		query.Where("LOWER(path) = LOWER(?)", path)
	}
	err := query.Order("created_at desc").Limit(1).Scan(ctx)
	return resRepo, err
}

func (s *mirrorStoreImpl) Create(ctx context.Context, mirror *Mirror) (*Mirror, error) {
	err := s.db.Operator.Core.NewInsert().
		Model(mirror).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirror, nil
}

func (s *mirrorStoreImpl) NoPushMirror(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Where("push_mirror_created = ?", false).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) PushedMirror(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("push_mirror_created = ?", true).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

// Update changes mirror configuration without overwriting task-owned state from
// a stale snapshot. Taskless legacy mirrors may still record scheduling failures.
// A zero repository ID from a pre-binding snapshot must not detach a bound mirror.
func (s *mirrorStoreImpl) Update(ctx context.Context, mirror *Mirror) (err error) {
	err = assertAffectedOneRow(s.db.Operator.Core.NewUpdate().
		Model(mirror).
		Column("interval", "source_url", "mirror_source_id", "username", "access_token",
			"push_url", "push_username", "push_access_token", "repository_id",
			"repository_type", "repository_creator_id", "last_updated_at",
			"source_repo_path", "local_repo_path", "push_mirror_created",
			"mirror_priority", "remote_updated_at", "updated_at", "status", "last_message").
		Value("repository_id", "COALESCE(NULLIF(?, 0), mirror.repository_id)", mirror.RepositoryID).
		Value("status", "CASE WHEN COALESCE(mirror.current_task_id, 0) = 0 THEN ? ELSE mirror.status END", mirror.Status).
		Value("last_message", "CASE WHEN COALESCE(mirror.current_task_id, 0) = 0 THEN ? ELSE mirror.last_message END", mirror.LastMessage).
		WherePK().
		Exec(ctx),
	)

	return
}

func (s *mirrorStoreImpl) Delete(ctx context.Context, mirror *Mirror) (err error) {
	err = s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err = tx.
			NewDelete().
			Model(mirror).
			WherePK().
			Exec(ctx)
		if err != nil {
			return err
		}

		_, err = tx.
			NewDelete().
			Model(&MirrorTask{}).
			Where("mirror_id = ?", mirror.ID).
			Exec(ctx)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}

	return nil
}

// DeleteWithTaskCancelTx cancels the current workhub job and deletes the mirror and its task history atomically.
func (s *mirrorStoreImpl) DeleteWithTaskCancelTx(ctx context.Context, mirrorID int64, jobCancelClient MirrorJobCancelClient) (err error) {
	err = s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var mirror Mirror
		if err := tx.NewSelect().
			Model(&mirror).
			Where("id = ?", mirrorID).
			For("UPDATE").
			Scan(ctx); err != nil {
			return err
		}

		if mirror.RepositoryID != 0 {
			var repo Repository
			if err := tx.NewSelect().
				Model(&repo).
				Where("id = ?", mirror.RepositoryID).
				For("UPDATE").
				Scan(ctx); err != nil {
				// The repository may have been hard-deleted already; in that case
				// there is no row to lock or sync-status to update, so proceed with
				// deleting the mirror and its tasks.
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			} else {
				mirror.Repository = &repo
			}
		}

		var currentTask *MirrorTask
		if mirror.CurrentTaskID != 0 {
			var task MirrorTask
			if err := tx.NewSelect().
				Model(&task).
				Where("mirror_task.id = ?", mirror.CurrentTaskID).
				Where("mirror_task.mirror_id = ?", mirror.ID).
				For("UPDATE OF mirror_task").
				Scan(ctx); err != nil {
				return err
			}
			currentTask = &task
		}

		if mirror.Repository != nil && shouldCancelRepoSyncOnMirrorDelete(mirror, currentTask) {
			if err := updateRepoSyncStatus(ctx, tx, mirror.RepositoryID, types.SyncStatusCanceled); err != nil {
				return err
			}
		}

		if _, err := tx.NewDelete().
			Model(&MirrorTask{}).
			Where("mirror_id = ?", mirror.ID).
			Exec(ctx); err != nil {
			return err
		}

		if currentTask != nil {
			if err := cancelMirrorTaskJobsTx(ctx, tx.Tx, *currentTask, jobCancelClient); err != nil {
				return err
			}
		}

		_, err := tx.NewDelete().
			Model(&mirror).
			WherePK().
			Exec(ctx)
		return err
	})
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}

	return nil
}

// shouldCancelRepoSyncOnMirrorDelete reports whether deleting a mirror interrupts active synchronization.
func shouldCancelRepoSyncOnMirrorDelete(mirror Mirror, currentTask *MirrorTask) bool {
	if currentTask != nil && currentTask.Status != "" && !isMirrorTaskTerminalStatus(currentTask.Status) {
		return true
	}
	return mirror.Status != "" && !isMirrorTaskTerminalStatus(mirror.Status)
}

func (s *mirrorStoreImpl) Unfinished(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("status != ? OR status IS NULL", types.MirrorLfsSyncFinished).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) Finished(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("status = ?", types.MirrorLfsSyncFinished).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) ToSyncRepo(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where(
			"next_execution_timestamp < ? or status in (?,?,?)",
			time.Now(),
			types.MirrorLfsSyncFailed,
			types.MirrorRepoSyncFailed,
			types.MirrorQueued,
		).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) ToSyncLfs(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("next_execution_timestamp < ? or status = ?", time.Now(), types.MirrorRepoSyncFinished).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return mirrors, nil
}

func (s *mirrorStoreImpl) IndexWithPagination(ctx context.Context, per, page int, filter types.MirrorFilter, hasRepo bool) (mirrors []Mirror, count int, err error) {
	q := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Relation("CurrentTask").
		Order("id desc")

	if hasRepo {
		q = q.Where("repository.id is not null")
	}
	if filter.Search != "" {
		q = q.Where("LOWER(repository.path) like ? or LOWER(mirror.source_url) like ? or LOWER(mirror.local_repo_path) like ?",
			fmt.Sprintf("%%%s%%", strings.ToLower(filter.Search)),
			fmt.Sprintf("%%%s%%", strings.ToLower(filter.Search)),
			fmt.Sprintf("%%%s%%", strings.ToLower(filter.Search)),
		)
	}
	if filter.Status != nil {
		q = q.Where("current_task.status = ? or (current_task.status IS NULL and mirror.status = ?)", *filter.Status, *filter.Status)
	}
	count, err = q.Count(ctx)
	if err != nil {
		return
	}
	err = q.Limit(per).
		Offset((page - 1) * per).
		Scan(ctx)

	if err != nil {
		return
	}

	return
}

func (s *mirrorStoreImpl) StatusCount(ctx context.Context) ([]MirrorStatusCount, error) {
	var statusCounts []MirrorStatusCount
	err := s.db.Operator.Core.NewSelect().
		Model((*Mirror)(nil)).
		Column("status").
		ColumnExpr("COUNT(*) AS count").
		Group("status").
		Scan(ctx, &statusCounts)
	return statusCounts, err
}

func (s *mirrorStoreImpl) UpdateMirrorAndRepository(ctx context.Context, mirror *Mirror, repo *Repository) error {
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewUpdate().Model(mirror).WherePK().Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to update mirror: %v", err)
		}
		_, err = tx.NewUpdate().Model(repo).WherePK().Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to update repository: %v", err)
		}
		return nil
	})
	return err
}

func (s *mirrorStoreImpl) FindBySourceURLs(ctx context.Context, sourceURLs []string) ([]Mirror, error) {
	// Preserve exact host/path matching while recognizing historical URLs without .git.
	candidates := make([]string, 0, len(sourceURLs)*2)
	for _, sourceURL := range sourceURLs {
		base := strings.TrimSuffix(sourceURL, ".git")
		candidates = append(candidates, base, base+".git")
	}
	var mirrors []Mirror
	_, err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("Repository").
		Where("mirror.source_url in (?)", bun.In(candidates)).
		Exec(ctx, &mirrors)
	return mirrors, err
}

func (s *mirrorStoreImpl) BatchUpdate(ctx context.Context, mirrors []Mirror) error {
	return s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for i := range mirrors {
			mirror := &mirrors[i]
			_, err := tx.NewUpdate().Model(mirror).
				Set("remote_updated_at = ?", mirror.RemoteUpdatedAt).
				Set("mirror_priority = ?", mirror.Priority).
				Set("username = ?", mirror.Username).
				Set("access_token = ?", mirror.AccessToken).
				Set("status = CASE WHEN mirror.repository_id = 0 THEN ? ELSE mirror.status END", mirror.Status).
				Set("repository_type = CASE WHEN mirror.repository_id = 0 THEN ? ELSE mirror.repository_type END", mirror.RepositoryType).
				Set("repository_creator_id = CASE WHEN mirror.repository_id = 0 THEN ? ELSE mirror.repository_creator_id END", mirror.RepositoryCreatorID).
				WherePK().Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *mirrorStoreImpl) BatchCreate(ctx context.Context, mirrors []Mirror) error {
	_, err := s.db.Operator.Core.NewInsert().
		Model(&mirrors).
		Exec(ctx)
	return err
}

func (s *mirrorStoreImpl) ToBeScheduled(ctx context.Context) ([]Mirror, error) {
	var mirrors []Mirror
	err := s.db.Operator.Core.NewSelect().
		Model(&mirrors).
		Relation("MirrorTasks").
		// remote_updated_at and updated_at are both zone-less UTC wall clocks after the
		// UTC timestamp normalization, so compare them directly. The scheduling partial
		// index uses the same expression, which keeps its predicate IMMUTABLE.
		Where(
			"mirror.remote_updated_at > mirror.updated_at or (mirror.repository_id = 0 and mirror.status = ?)",
			types.MirrorQueued,
		).
		Where("mirror.repository_id != 0 OR mirror.next_execution_timestamp IS NULL OR mirror.next_execution_timestamp <= ?", time.Now()).
		// Bound mirrors with active work wait outside the limited scheduling batch.
		Where("mirror.repository_id = 0 OR NOT EXISTS (SELECT 1 FROM mirror_tasks AS active_task WHERE active_task.id = mirror.current_task_id AND active_task.status IN (?))", bun.In(activeMirrorTaskStatuses)).
		// Fresh work precedes retries even when the cron interval exceeds the backoff.
		OrderExpr("CASE WHEN mirror.repository_id = 0 AND mirror.next_execution_timestamp IS NOT NULL THEN 1 ELSE 0 END ASC").
		OrderExpr("CASE WHEN mirror.repository_id = 0 THEN mirror.next_execution_timestamp END ASC NULLS FIRST").
		Order("mirror_priority asc").
		Order("mirror.id asc").
		Limit(100).
		Scan(ctx)
	return mirrors, err
}

// DeferScheduledMirror releases a legacy scheduling slot without overwriting source
// metadata that a concurrent crawler may have refreshed.
func (s *mirrorStoreImpl) DeferScheduledMirror(ctx context.Context, mirrorID int64, until time.Time) error {
	_, err := s.db.Operator.Core.NewUpdate().Model((*Mirror)(nil)).
		Set("next_execution_timestamp = ?", until).
		Where("id = ?", mirrorID).Where("repository_id = 0").Exec(ctx)
	return err
}

// QueueCounts aggregates current tasks whose recorded River job is waiting.
// It trusts the recorded job ID and returns at most two rows. Repository deduplication
// happens after filtering so any waiting mirror of a repository contributes once per stage.
func (s *mirrorStoreImpl) QueueCounts(ctx context.Context) (types.MirrorMetricsQueues, error) {
	const query = `SELECT
  CASE WHEN t.status IN ('repo_synced', 'lfs_start', 'failed') THEN 'lfs' ELSE 'repo' END AS stage,
  COUNT(DISTINCT m.repository_id) AS waiting
 FROM mirrors AS m
 JOIN mirror_tasks AS t ON t.id = m.current_task_id AND t.mirror_id = m.id
 JOIN river_job AS j ON j.id = CASE
  WHEN t.status IN ('repo_synced', 'lfs_start', 'failed') THEN t.lfs_job_id ELSE t.repo_job_id END
 WHERE t.status IN ('queued', 'running', 'repo_failed', 'repo_synced', 'lfs_start', 'failed')
  AND j.state IN ('available', 'scheduled', 'retryable')
 GROUP BY stage`
	var rows []struct {
		Stage string
		types.MirrorMetricsQueue
	}
	var result types.MirrorMetricsQueues
	if err := s.db.Operator.Core.NewRaw(query).Scan(ctx, &rows); err != nil {
		return result, err
	}
	// Only the two stage aggregates cross the database boundary.
	for _, row := range rows {
		if row.Stage == "repo" {
			result.Repo = row.MirrorMetricsQueue
		} else if row.Stage == "lfs" {
			result.LFS = row.MirrorMetricsQueue
		}
	}
	return result, nil
}
