package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// MirrorBatchItem carries the prepared operation for one normalized target.
type MirrorBatchItem struct {
	SourcePath, LocalPath, SourceURL string
	Private                          bool
	SourceID                         int64
	ResolveMirrorSource              string
	NamespaceID                      int64
	Create                           *CreateMirrorRepoRecordsInput
	Requeue                          *RequeueMirrorRepoTaskInput
}

func (s *mirrorRepoStoreImpl) CreateMirrorBatch(ctx context.Context, items []MirrorBatchItem) ([]types.MirrorImportTask, error) {
	if s.jobClient == nil {
		return nil, fmt.Errorf("mirror repo job client required")
	}
	results := make([]types.MirrorImportTask, 0, len(items))
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		sources := map[string]int64{}
		locked := map[string]int64{}
		for _, item := range items {
			if item.Create != nil && item.Create.Repository != nil {
				if err := item.lockNamespace(ctx, tx, locked); err != nil {
					return fmt.Errorf("lock namespace for %s to %s: %w", item.SourcePath, item.LocalPath, err)
				}
			}
			if name := item.ResolveMirrorSource; name != "" {
				id := sources[name]
				if id == 0 {
					var err error
					id, err = resolveBatchMirrorSource(ctx, tx, name)
					if err != nil {
						return fmt.Errorf("resolve mirror source %s: %w", name, err)
					}
					sources[name] = id
				}
				item.SourceID = id
			}
			result, err := s.commitBatchItem(ctx, tx, item)
			if err != nil {
				return fmt.Errorf("submit %s to %s: %w", item.SourcePath, item.LocalPath, err)
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (item MirrorBatchItem) lockNamespace(ctx context.Context, tx bun.Tx, locked map[string]int64) error {
	namespace, _ := item.Create.Repository.NamespaceAndName()
	id, ok := locked[namespace]
	if !ok {
		err := tx.NewSelect().Model((*Namespace)(nil)).Column("id").Where("lower(path) = lower(?)", namespace).For("KEY SHARE").Scan(ctx, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("target namespace no longer exists: %w", errorx.ErrMirrorTargetConflict)
		}
		if err != nil {
			return err
		}
		locked[namespace] = id
	}
	if item.NamespaceID != 0 && id != item.NamespaceID {
		return fmt.Errorf("target namespace changed: %w", errorx.ErrMirrorTargetConflict)
	}
	return nil
}

func isRepositoryPathConflict(err error) bool {
	var pgxErr *pgconn.PgError
	var bunErr pgdriver.Error
	var code, table, constraint string
	switch {
	case errors.As(err, &pgxErr):
		code, table, constraint = pgxErr.Code, pgxErr.TableName, pgxErr.ConstraintName
	case errors.As(err, &bunErr):
		code, table, constraint = bunErr.Field('C'), bunErr.Field('t'), bunErr.Field('n')
	default:
		return false
	}
	if code != "23505" || table != "repositories" {
		return false
	}
	switch constraint {
	case "idx_repositories_git_path", "idx_repositories_lower_git_path_unique",
		"idx_repositories_repository_type_lower_path", "idx_repositories_repository_type_path":
		return true
	default:
		return false
	}
}

func (item MirrorBatchItem) validateRetryTarget(mirror *Mirror, repo *Repository) error {
	if mirror.SourceUrl != item.SourceURL || (item.SourceID != 0 && mirror.MirrorSourceID != 0 && item.SourceID != mirror.MirrorSourceID) {
		return fmt.Errorf("existing mirror belongs to another source: %w", errorx.ErrMirrorSourceConflict)
	}
	if !strings.EqualFold(repo.Path, item.LocalPath) || repo.RepositoryType != types.CodeRepo || (item.Private && !repo.Private) {
		return fmt.Errorf("mirror target or visibility changed: %w", errorx.ErrMirrorTargetConflict)
	}
	return nil
}

// prepareTaskReuse repairs legacy source links and keeps only tasks with live River work.
func (item MirrorBatchItem) prepareTaskReuse(ctx context.Context, tx bun.Tx, mirror *Mirror, task *MirrorTask, credentialsChanged bool) (bool, error) {
	if mirror.MirrorSourceID == 0 && item.SourceID != 0 {
		mirror.MirrorSourceID = item.SourceID
		if _, err := tx.NewUpdate().Model(mirror).Column("mirror_source_id").WherePK().Exec(ctx); err != nil {
			return false, err
		}
	}
	if task == nil || !isRequeueCancelableMirrorTaskStatus(task.Status) {
		return false, nil
	}
	live, err := liveMirrorJobs(tx, task.RepoJobID, task.LFSJobID).Exists(ctx)
	if err != nil || !live {
		return false, err
	}
	if credentialsChanged {
		if _, err := tx.NewUpdate().Model(mirror).Column("username", "access_token").WherePK().Exec(ctx); err != nil {
			return false, fmt.Errorf("update credentials for active mirror: %w", err)
		}
	}
	return true, nil
}

func (s *mirrorRepoStoreImpl) commitBatchItem(ctx context.Context, tx bun.Tx, item MirrorBatchItem) (types.MirrorImportTask, error) {
	result := types.MirrorImportTask{SourcePath: item.SourcePath, LocalPath: item.LocalPath, Status: string(types.SyncStatusPending)}
	switch {
	case item.Create != nil && item.Requeue == nil:
		var mirror Mirror
		input := *item.Create
		if item.SourceID != 0 {
			input.Mirror.MirrorSourceID = item.SourceID
		}
		if err := s.createMirrorRepoTx(ctx, tx, input, &mirror); err != nil {
			if isRepositoryPathConflict(err) {
				return result, errorx.ErrRepoAlreadyExist
			}
			return result, err
		}
		result.RepositoryID, result.MirrorID, result.TaskID = mirror.RepositoryID, mirror.ID, mirror.CurrentTaskID
	case item.Requeue != nil && item.Create == nil:
		var task MirrorTask
		if err := requeueMirrorRepoTx(ctx, tx, *item.Requeue, &item, &task); err != nil {
			return result, err
		}
		result.RepositoryID, result.MirrorID, result.TaskID = task.Mirror.RepositoryID, task.MirrorID, task.ID
		result.Status = ImportTaskStatus(task.Status)
	default:
		return result, fmt.Errorf("expected one mirror operation")
	}
	return result, nil
}

// ImportTaskStatus keeps retryable River attempts active until the worker exhausts retries.
func ImportTaskStatus(status types.MirrorTaskStatus) string {
	switch status {
	case types.MirrorRepoSyncFailed, types.MirrorLfsSyncFailed:
		return string(types.SyncStatusInProgress)
	default:
		return string(mirrorTaskStatusToRepoStatusMap[status])
	}
}

// resolveBatchMirrorSource handles simultaneous first imports without an independent commit.
func resolveBatchMirrorSource(ctx context.Context, tx bun.Tx, name string) (int64, error) {
	lookup := func() (int64, error) {
		var id int64
		err := tx.NewSelect().Model((*MirrorSource)(nil)).Column("id").Where("source_name = ?", name).Scan(ctx, &id)
		return id, err
	}
	id, err := lookup()
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	source := MirrorSource{SourceName: name}
	if _, err = tx.NewInsert().Model(&source).On("CONFLICT (source_name) DO NOTHING").Returning("NULL").Exec(ctx); err != nil {
		return 0, err
	}
	return lookup()
}
