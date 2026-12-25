package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type XnetMigrationTaskStore interface {
	CreateXnetMigrationTask(ctx context.Context, repoID int64, lastMessage string) (*XnetMigrationTask, error)
	EnsureActiveXnetMigrationTask(ctx context.Context, repoID int64) (*XnetMigrationTask, error)
	StartModelXnetMigration(ctx context.Context, resume XnetDispatchResume) (*XnetMigrationTask, error)
	EnsureActiveModelXnetMigrationTask(ctx context.Context, repoID int64) (*XnetMigrationTask, error)
	PauseCurrentModelXnetMigrationTask(ctx context.Context, repoID int64) error
	FailModelXnetMigrationTask(ctx context.Context, repoID, expectedTaskID int64, lastMessage string) error
	UpdateXnetMigrationTask(ctx context.Context, id int64, lastMessage string, status types.XnetMigrationTaskStatus) error
	UpdateXnetMigrationTaskIfNonTerminal(ctx context.Context, id int64, lastMessage string, status types.XnetMigrationTaskStatus) error
	CompleteCurrentXnetMigrationTask(ctx context.Context, completion types.XnetMigrationCompletion) error
	GetXnetMigrationTaskByID(ctx context.Context, id int64) (*XnetMigrationTask, error)
	ListXnetMigrationTasksByStatus(ctx context.Context, status types.XnetMigrationTaskStatus) ([]*XnetMigrationTask, error)
	ListXnetMigrationTasksByRepoID(ctx context.Context, repoID int64) ([]*XnetMigrationTask, error)
}

// EnsureActiveXnetMigrationTask returns the repository's current non-terminal
// migration task, or atomically creates and attaches a replacement. Locking the
// repository row prevents concurrent global dispatchers from creating competing
// tasks for the same repository after an explicit retry.
func (s *XnetMigrationTaskStoreImpl) EnsureActiveXnetMigrationTask(ctx context.Context, repoID int64) (*XnetMigrationTask, error) {
	var task XnetMigrationTask
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Column("id", "current_xnet_migration_task_id").
			Where("id = ?", repoID).For("UPDATE").Scan(ctx); err != nil {
			return fmt.Errorf("lock repository %d: %w", repoID, err)
		}
		if repo.CurrentXnetMigrationTaskID != 0 {
			if err := tx.NewSelect().Model(&task).Where("id = ?", repo.CurrentXnetMigrationTaskID).Scan(ctx); err != nil {
				return fmt.Errorf("get current xnet migration task %d: %w", repo.CurrentXnetMigrationTaskID, err)
			}
			if task.Status != types.XnetMigrationTaskStatusCompleted && task.Status != types.XnetMigrationTaskStatusFailed {
				return nil
			}
		}
		task = XnetMigrationTask{RepositoryID: repoID, Status: types.XnetMigrationTaskStatusPending}
		if _, err := tx.NewInsert().Model(&task).Exec(ctx); err != nil {
			return fmt.Errorf("create xnet migration task: %w", err)
		}
		if _, err := tx.NewUpdate().Model((*Repository)(nil)).
			Set("current_xnet_migration_task_id = ?", task.ID).Where("id = ?", repoID).Exec(ctx); err != nil {
			return fmt.Errorf("attach xnet migration task %d: %w", task.ID, err)
		}
		return nil
	})
	return &task, err
}

// StartModelXnetMigration commits the migration start or resume in one
// transaction: active intent, resumed dispatch, and the current model task. A
// terminal task stays attached so a repeated request for an already-ready model
// preserves it instead of creating an idle pending task.
func (s *XnetMigrationTaskStoreImpl) StartModelXnetMigration(ctx context.Context, resume XnetDispatchResume) (*XnetMigrationTask, error) {
	if resume.RepositoryID == 0 {
		return nil, fmt.Errorf("repository id is required to start xnet migration")
	}
	if resume.LeaseDuration <= 0 || resume.MaxAttempts <= 0 {
		return nil, fmt.Errorf("lease duration and max attempts must be positive")
	}
	var task XnetMigrationTask
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		repoID := resume.RepositoryID
		if err := resumeXnetDispatchTx(ctx, tx, &repoID, resume, append(xnetDispatchPausedStatuses(), XnetDispatchFailed)); err != nil {
			return err
		}
		var repo Repository
		if err := lockModelXnetRepository(ctx, tx, repoID, &repo); err != nil {
			return err
		}
		if repo.CurrentXnetMigrationTaskID == 0 {
			return attachNewModelXnetTask(ctx, tx, repo.ID, &task)
		}
		if err := tx.NewSelect().Model(&task).Where("id = ?", repo.CurrentXnetMigrationTaskID).Scan(ctx); err != nil {
			return fmt.Errorf("get current xnet migration task %d: %w", repo.CurrentXnetMigrationTaskID, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// EnsureActiveModelXnetMigrationTask creates or replaces a terminal model task
// only while the repository is still active. A stop committed during a
// readiness scan leaves the paused intent visible here, so no pending task is
// created for a paused repository; the attached task, or a zero task when none
// exists, is returned.
func (s *XnetMigrationTaskStoreImpl) EnsureActiveModelXnetMigrationTask(ctx context.Context, repoID int64) (*XnetMigrationTask, error) {
	var task XnetMigrationTask
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockXnetDispatch(ctx, tx, &repoID, true); err != nil {
			return err
		}
		var repo Repository
		if err := lockModelXnetRepository(ctx, tx, repoID, &repo); err != nil {
			return err
		}
		if repo.XnetMigrationIntent == XnetMigrationPaused {
			if repo.CurrentXnetMigrationTaskID == 0 {
				return nil
			}
			if err := tx.NewSelect().Model(&task).Where("id = ?", repo.CurrentXnetMigrationTaskID).Scan(ctx); err != nil {
				return fmt.Errorf("get current xnet migration task %d: %w", repo.CurrentXnetMigrationTaskID, err)
			}
			return nil
		}
		if repo.CurrentXnetMigrationTaskID != 0 {
			if err := tx.NewSelect().Model(&task).Where("id = ?", repo.CurrentXnetMigrationTaskID).Scan(ctx); err != nil {
				return fmt.Errorf("get current xnet migration task %d: %w", repo.CurrentXnetMigrationTaskID, err)
			}
			if task.Status != types.XnetMigrationTaskStatusCompleted && task.Status != types.XnetMigrationTaskStatusFailed {
				return nil
			}
			unmigrated, err := tx.NewSelect().
				Model((*LfsMetaObject)(nil)).
				Where("repository_id = ? AND xnet_used = false", repoID).
				Exists(ctx)
			if err != nil {
				return fmt.Errorf("check unmigrated xnet objects for repository %d: %w", repoID, err)
			}
			if !unmigrated {
				return nil
			}
		}
		return attachNewModelXnetTask(ctx, tx, repo.ID, &task)
	})
	if err != nil {
		return nil, err
	}
	return &task, nil
}

func lockModelXnetRepository(ctx context.Context, tx bun.Tx, repoID int64, repo *Repository) error {
	query := tx.NewSelect().Model(repo).
		Column("id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent").
		Where("id = ?", repoID)
	if tx.Dialect().Name() == dialect.PG {
		query = query.For("UPDATE")
	}
	if err := query.Scan(ctx); err != nil {
		return fmt.Errorf("lock repository %d: %w", repoID, err)
	}
	if repo.RepositoryType != types.ModelRepo {
		return fmt.Errorf("repository %d is not a model", repoID)
	}
	return nil
}

func attachNewModelXnetTask(ctx context.Context, tx bun.Tx, repoID int64, task *XnetMigrationTask) error {
	*task = XnetMigrationTask{RepositoryID: repoID, Status: types.XnetMigrationTaskStatusPending}
	if _, err := tx.NewInsert().Model(task).Exec(ctx); err != nil {
		return fmt.Errorf("create xnet migration task: %w", err)
	}
	if _, err := tx.NewUpdate().Model((*Repository)(nil)).
		Set("current_xnet_migration_task_id = ?", task.ID).
		Where("id = ?", repoID).Exec(ctx); err != nil {
		return fmt.Errorf("attach xnet migration task %d: %w", task.ID, err)
	}
	return nil
}

// PauseCurrentModelXnetMigrationTask pauses the current model task only while
// the repository still carries a paused intent. The dispatch lock serializes it
// with resume, so an old stop cannot pause a task that a newer resume resumed.
func (s *XnetMigrationTaskStoreImpl) PauseCurrentModelXnetMigrationTask(ctx context.Context, repoID int64) error {
	return s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockXnetDispatch(ctx, tx, &repoID, true); err != nil {
			return err
		}
		current := tx.NewSelect().Model((*Repository)(nil)).
			Column("current_xnet_migration_task_id").
			Where("id = ?", repoID).
			Where("repository_type = ?", types.ModelRepo).
			Where("xnet_migration_intent = ?", XnetMigrationPaused)
		_, err := tx.NewUpdate().Model((*XnetMigrationTask)(nil)).
			Set("status = ?", types.XnetMigrationTaskStatusPaused).
			Set("last_message = ?", "Migration stopped").
			Where("id = (?)", current).
			Where("status NOT IN (?, ?, ?)", types.XnetMigrationTaskStatusCompleted, types.XnetMigrationTaskStatusFailed, types.XnetMigrationTaskStatusPaused).
			Exec(ctx)
		return err
	})
}

// FailModelXnetMigrationTask records a setup or scan failure only while the
// expected task is still current and the repository intent is still active. A
// stop that paused the repository or a replaced task is left untouched.
func (s *XnetMigrationTaskStoreImpl) FailModelXnetMigrationTask(ctx context.Context, repoID, expectedTaskID int64, lastMessage string) error {
	if repoID == 0 || expectedTaskID == 0 {
		return fmt.Errorf("repository id and task id are required to fail xnet migration")
	}
	return s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockXnetDispatch(ctx, tx, &repoID, true); err != nil {
			return err
		}
		current := tx.NewSelect().Model((*Repository)(nil)).
			Column("current_xnet_migration_task_id").
			Where("id = ?", repoID).
			Where("repository_type = ?", types.ModelRepo).
			Where("current_xnet_migration_task_id = ?", expectedTaskID).
			Where("xnet_migration_intent = ?", XnetMigrationActive)
		_, err := tx.NewUpdate().Model((*XnetMigrationTask)(nil)).
			Set("repository_id = ?", repoID).
			Set("status = ?", types.XnetMigrationTaskStatusFailed).
			Set("last_message = ?", lastMessage).
			Where("id = (?)", current).
			Where("(repository_id = ? OR repository_id = 0)", repoID).
			Where("status NOT IN (?, ?, ?)", types.XnetMigrationTaskStatusCompleted, types.XnetMigrationTaskStatusFailed, types.XnetMigrationTaskStatusPaused).
			Exec(ctx)
		return err
	})
}

type XnetMigrationTaskStoreImpl struct {
	db *DB
}

func NewXnetMigrationTaskStore() XnetMigrationTaskStore {
	return &XnetMigrationTaskStoreImpl{
		db: defaultDB,
	}
}

func NewXnetMigrationTaskStoreWithDB(db *DB) XnetMigrationTaskStore {
	return &XnetMigrationTaskStoreImpl{
		db: db,
	}
}

type XnetMigrationTask struct {
	ID           int64                         `bun:"id,pk,autoincrement"`
	RepositoryID int64                         `bun:"repository_id,notnull"`
	LastMessage  string                        `bun:"last_message"`
	Status       types.XnetMigrationTaskStatus `bun:"status,notnull"`

	times
}

func (s *XnetMigrationTaskStoreImpl) CreateXnetMigrationTask(ctx context.Context, repoID int64, lastMessage string) (*XnetMigrationTask, error) {
	task := &XnetMigrationTask{
		RepositoryID: repoID,
		LastMessage:  lastMessage,
		Status:       types.XnetMigrationTaskStatusPending,
	}
	_, err := s.db.Operator.Core.NewInsert().Model(task).Exec(ctx)
	return task, err
}
func (s *XnetMigrationTaskStoreImpl) UpdateXnetMigrationTask(ctx context.Context, id int64, lastMessage string, status types.XnetMigrationTaskStatus) error {
	_, err := s.db.Operator.Core.NewUpdate().Model(&XnetMigrationTask{
		ID:          id,
		LastMessage: lastMessage,
		Status:      status,
	}).WherePK().Exec(ctx)
	return err
}
func (s *XnetMigrationTaskStoreImpl) UpdateXnetMigrationTaskIfNonTerminal(ctx context.Context, id int64, lastMessage string, status types.XnetMigrationTaskStatus) error {
	_, err := s.db.Operator.Core.NewUpdate().
		Model((*XnetMigrationTask)(nil)).
		Set("last_message = ?", lastMessage).
		Set("status = ?", status).
		Where("id = ?", id).
		Where("status NOT IN (?, ?, ?)", types.XnetMigrationTaskStatusCompleted, types.XnetMigrationTaskStatusFailed, types.XnetMigrationTaskStatusPaused).
		Exec(ctx)
	return err
}

func (s *XnetMigrationTaskStoreImpl) CompleteCurrentXnetMigrationTask(ctx context.Context, completion types.XnetMigrationCompletion) error {
	return s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		query := tx.NewSelect().
			Model(&repo).
			Column("id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent", "default_branch").
			Where("id = ?", completion.RepositoryID)
		if tx.Dialect().Name() == dialect.PG {
			query = query.For("UPDATE")
		}
		if err := query.Scan(ctx); err != nil {
			return fmt.Errorf("lock repository %d: %w", completion.RepositoryID, err)
		}
		enable := tx.NewUpdate().Model((*Repository)(nil)).
			Set("xnet_enabled = ?", true).Where("id = ?", repo.ID)
		if repo.RepositoryType == types.ModelRepo {
			applied, err := completeModelXnetTask(ctx, tx, &repo, completion)
			if err != nil || !applied {
				return err
			}
		}
		if _, err := enable.Exec(ctx); err != nil {
			return fmt.Errorf("enable xnet for repository %d: %w", repo.ID, err)
		}
		if repo.RepositoryType == types.ModelRepo || repo.CurrentXnetMigrationTaskID == 0 {
			return nil
		}
		// Other repository types retain late-success convergence on their current task.
		_, err := tx.NewUpdate().Model((*XnetMigrationTask)(nil)).
			Set("last_message = ?", completion.LastMessage).
			Set("status = ?", types.XnetMigrationTaskStatusCompleted).
			Where("id = ?", repo.CurrentXnetMigrationTaskID).
			Where("status IN (?, ?, ?)", types.XnetMigrationTaskStatusPending, types.XnetMigrationTaskStatusRunning, types.XnetMigrationTaskStatusFailed).
			Exec(ctx)
		return err
	})
}

// The repository row is locked by the caller. An explicit resume commits its
// active intent before the readiness scan, so a stop during that scan leaves a
// paused intent here and blocks completion. Pending, running, and failed tasks
// converge when readiness passes; an existing completed task is preserved and
// only an explicit migration request may reuse it to enable a disabled repository.
func completeModelXnetTask(ctx context.Context, tx bun.Tx, repo *Repository, completion types.XnetMigrationCompletion) (bool, error) {
	if completion.ExpectedTaskID == 0 || completion.ExpectedTaskID != repo.CurrentXnetMigrationTaskID {
		return false, fmt.Errorf("complete model xnet task: expected task %d, current task %d: %w",
			completion.ExpectedTaskID, repo.CurrentXnetMigrationTaskID, errorx.ErrXnetMigrationRevalidate)
	}
	if completion.ExpectedBranch != repo.DefaultBranch {
		return false, fmt.Errorf("complete model xnet task %d: expected branch %q, current branch %q: %w",
			completion.ExpectedTaskID, completion.ExpectedBranch, repo.DefaultBranch, errorx.ErrXnetMigrationRevalidate)
	}
	if repo.XnetMigrationIntent == XnetMigrationPaused {
		return false, nil
	}
	var task XnetMigrationTask
	query := tx.NewSelect().Model(&task).Where("id = ?", completion.ExpectedTaskID)
	if tx.Dialect().Name() == dialect.PG {
		query = query.For("UPDATE")
	}
	if err := query.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("complete model xnet task %d: task is missing: %w",
				completion.ExpectedTaskID, errorx.ErrXnetMigrationRevalidate)
		}
		return false, fmt.Errorf("load model xnet task %d: %w", completion.ExpectedTaskID, err)
	}
	if task.RepositoryID != 0 && task.RepositoryID != repo.ID {
		return false, fmt.Errorf("complete model xnet task %d: task belongs to repository %d, not %d: %w",
			completion.ExpectedTaskID, task.RepositoryID, repo.ID, errorx.ErrXnetMigrationRevalidate)
	}
	if task.Status == types.XnetMigrationTaskStatusCompleted && !completion.AllowCompletedTask {
		return false, nil
	}
	switch task.Status {
	case types.XnetMigrationTaskStatusPending, types.XnetMigrationTaskStatusRunning,
		types.XnetMigrationTaskStatusFailed, types.XnetMigrationTaskStatusCompleted:
	default:
		return false, fmt.Errorf("complete model xnet task %d: unexpected status %q: %w",
			completion.ExpectedTaskID, task.Status, errorx.ErrXnetMigrationRevalidate)
	}
	ready, err := xnetMetadataReady(ctx, tx, repo.ID, completion.RequiredOIDs)
	if err != nil {
		return false, fmt.Errorf("check xnet metadata for repository %d: %w", repo.ID, err)
	}
	if !ready {
		return false, fmt.Errorf("model xnet metadata is not fully migrated for repository %d: %w",
			repo.ID, errorx.ErrXnetMigrationRevalidate)
	}
	update := tx.NewUpdate().Model((*XnetMigrationTask)(nil)).
		Set("repository_id = ?", repo.ID).
		Set("last_message = ?", completion.LastMessage).
		Set("status = ?", types.XnetMigrationTaskStatusCompleted).
		Where("id = ?", completion.ExpectedTaskID)
	result, err := update.Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("complete model xnet task %d: %w", completion.ExpectedTaskID, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows != 1 {
		return false, fmt.Errorf("complete model xnet task %d affected %d rows: %w",
			completion.ExpectedTaskID, rows, errorx.ErrXnetMigrationRevalidate)
	}
	return true, nil
}

func (s *XnetMigrationTaskStoreImpl) GetXnetMigrationTaskByID(ctx context.Context, id int64) (*XnetMigrationTask, error) {
	var task XnetMigrationTask
	err := s.db.Operator.Core.NewSelect().Model(&task).Where("id = ?", id).Scan(ctx)
	return &task, err
}
func (s *XnetMigrationTaskStoreImpl) ListXnetMigrationTasksByStatus(ctx context.Context, status types.XnetMigrationTaskStatus) ([]*XnetMigrationTask, error) {
	var tasks []*XnetMigrationTask
	err := s.db.Operator.Core.NewSelect().Model(&tasks).Where("status = ?", status).Scan(ctx)
	return tasks, err
}

func (s *XnetMigrationTaskStoreImpl) ListXnetMigrationTasksByRepoID(ctx context.Context, repoID int64) ([]*XnetMigrationTask, error) {
	var tasks []*XnetMigrationTask
	err := s.db.Operator.Core.NewSelect().Model(&tasks).Where("repository_id = ?", repoID).Scan(ctx)
	return tasks, err
}
