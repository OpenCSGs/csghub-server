package database_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

type failLastBatchJob struct {
	database.MirrorJobClient
	failPath string
}

func (c *failLastBatchJob) InsertMirrorRepoJobTx(ctx context.Context, tx *sql.Tx, input database.MirrorJobInput) (int64, error) {
	// Validate transaction ownership even for the failing enqueue.
	id, err := c.MirrorJobClient.InsertMirrorRepoJobTx(ctx, tx, input)
	if err != nil {
		return 0, err
	}
	if input.RepoPath == c.failPath {
		return 0, errors.New("injected enqueue failure")
	}
	return id, nil
}

func batchCode(name string) database.MirrorBatchItem {
	target, source := "ns/"+name, "upstream/"+name
	url := "https://gitlab.example/" + source + ".git"
	return database.MirrorBatchItem{SourcePath: source, LocalPath: target, SourceURL: url, Private: true, Create: &database.CreateMirrorRepoRecordsInput{
		CreateRepository: true,
		Repository:       &database.Repository{UserID: 1, Path: target, GitPath: "codes_" + target, Name: name, Nickname: name, Private: true, DefaultBranch: "main", RepositoryType: types.CodeRepo},
		Mirror:           database.Mirror{SourceUrl: url, SourceRepoPath: source, Priority: types.LowMirrorPriority},
	}}
}

// batchSQL owns one ordered SQL contract and the job producer bound to its transaction.
type batchSQL struct {
	db   *database.DB
	mock sqlmock.Sqlmock
	jobs *fakeMirrorJobClient
}

func newBatchSQL(t *testing.T) *batchSQL {
	t.Helper()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	core.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	return &batchSQL{db: db, mock: mock, jobs: &fakeMirrorJobClient{db: db}}
}

func (f *batchSQL) store(jobs database.MirrorJobClient) database.MirrorRepoStore {
	return database.NewMirrorRepoStoreWithJobClients(f.db, jobs, testutil.SQLMockTupleJobs{DB: f.db.BunDB})
}

func (f *batchSQL) expectNamespace(id int64) {
	f.mock.ExpectQuery(f.db.Core.NewSelect().Model((*database.Namespace)(nil)).Column("id").Where("lower(path) = lower(?)", "ns").For("KEY SHARE").String()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
}

// expectRepositoryInsert pins the namespace lock, target and visibility before any child writes.
func (f *batchSQL) expectRepositoryInsert(item database.MirrorBatchItem) *sqlmock.ExpectedQuery {
	core := f.db.Core
	f.mock.ExpectQuery(core.NewSelect().Model((*database.Namespace)(nil)).WhereAllWithDeleted().Where("LOWER(path) = LOWER(?)", "ns").OrderExpr("deleted_at IS NULL DESC").OrderExpr("(path = ?) DESC", "ns").OrderExpr("id ASC").Limit(1).For("KEY SHARE").String()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "path"}).AddRow(1, "ns"))
	repo := *item.Create.Repository
	repo.Migrated, repo.Hashed, repo.SyncStatus = true, true, types.SyncStatusPending
	return f.mock.ExpectQuery(core.NewInsert().Model(&repo).String())
}

// expectCreate checks all writes use the same business transaction; the fake producer
// separately validates that its SQL transaction belongs to this mock database.
func (f *batchSQL) expectCreate(item database.MirrorBatchItem, id int64, failJob bool) {
	core, mock := f.db.Core, f.mock
	f.expectRepositoryInsert(item).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	score := database.RecomRepoScore{RepositoryID: id, WeightName: database.RecomWeightTotal}
	mock.ExpectQuery(core.NewInsert().Model(&score).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	code := database.Code{RepositoryID: id, LastUpdatedAt: time.Now()}
	mock.ExpectQuery(core.NewInsert().Model(&code).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	mirror := item.Create.Mirror
	mirror.RepositoryID, mirror.Status = id, types.MirrorQueued
	mock.ExpectQuery(core.NewInsert().Model(&mirror).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	task := database.MirrorTask{MirrorID: id, Status: types.MirrorQueued, Priority: mirror.Priority}
	mock.ExpectQuery(core.NewInsert().Model(&task).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	mirror.ID, mirror.CurrentTaskID = id, id
	mock.ExpectExec(core.NewUpdate().Model(&mirror).WherePK().Column("current_task_id").String()).WillReturnResult(sqlmock.NewResult(0, 1))
	if failJob {
		return
	}
	task.ID, task.RepoJobID = id, 123
	mock.ExpectExec(core.NewUpdate().Model(&task).Column("repo_job_id").WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(core.NewSelect().Model((*database.Namespace)(nil)).Relation("User").Where("LOWER(namespace.path) = LOWER(?)", "ns").OrderExpr("(namespace.path = ?) DESC", "ns").OrderExpr("namespace.id ASC").Limit(1).String()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "path", "namespace_type", "user__uuid"}).AddRow(1, "ns", "user", "owner-uuid"))
}

// SQL mocks assert atomic transaction boundaries, not PostgreSQL isolation or River persistence.
func TestMirrorBatchAtomic(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("enqueue_failure_%t", fail), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newBatchSQL(t)
				jobs := &failLastBatchJob{MirrorJobClient: f.jobs}
				if fail {
					jobs.failPath = "ns/z"
				}
				first := batchCode("a")
				first.ResolveMirrorSource = "gitlab"
				items := []database.MirrorBatchItem{first, batchCode("z")}
				f.mock.ExpectBegin()
				f.expectNamespace(1)
				sourceLookup := f.db.Core.NewSelect().Model((*database.MirrorSource)(nil)).Column("id").Where("source_name = ?", "gitlab").String()
				f.mock.ExpectQuery(sourceLookup).WillReturnError(sql.ErrNoRows)
				source := database.MirrorSource{SourceName: "gitlab"}
				f.mock.ExpectExec(f.db.Core.NewInsert().Model(&source).On("CONFLICT (source_name) DO NOTHING").Returning("NULL").String()).WillReturnResult(sqlmock.NewResult(0, 1))
				f.mock.ExpectQuery(sourceLookup).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
				expected := first
				expectedCreate := *first.Create
				expected.Create = &expectedCreate
				expected.Create.Mirror.MirrorSourceID = 7
				f.expectCreate(expected, 1, false)
				f.expectCreate(items[1], 2, fail)
				if fail {
					f.mock.ExpectRollback()
				} else {
					f.mock.ExpectCommit()
				}
				result, err := f.store(jobs).CreateMirrorBatch(t.Context(), items)
				require.Len(t, f.jobs.inputs, 2)
				if fail {
					require.ErrorContains(t, err, "submit upstream/z to ns/z")
					require.ErrorContains(t, err, "injected enqueue failure")
					require.Nil(t, result)
				} else {
					require.NoError(t, err)
					require.Equal(t, []types.MirrorImportTask{
						{SourcePath: "upstream/a", LocalPath: "ns/a", Status: "pending", RepositoryID: 1, MirrorID: 1, TaskID: 1},
						{SourcePath: "upstream/z", LocalPath: "ns/z", Status: "pending", RepositoryID: 2, MirrorID: 2, TaskID: 2},
					}, result)
				}
			})
		})
	}
}

func TestMirrorBatchLargeAndCanceled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newBatchSQL(t)
		store := f.store(f.jobs)
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		result, err := store.CreateMirrorBatch(canceled, []database.MirrorBatchItem{batchCode("canceled")})
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, result)
		// A large batch must have one Begin/Commit, not a partial commit per repository.
		items := make([]database.MirrorBatchItem, 250)
		f.mock.ExpectBegin()
		f.expectNamespace(1)
		for i := range items {
			items[i] = batchCode(fmt.Sprintf("repo-%03d", i))
			f.expectCreate(items[i], int64(i+1), false)
		}
		f.mock.ExpectCommit()
		result, err = store.CreateMirrorBatch(t.Context(), items)
		require.NoError(t, err)
		require.Len(t, result, len(items))
		require.Len(t, f.jobs.inputs, len(items))
	})
}

func TestMirrorBatchConflictClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		constraint   string
		wantConflict bool
	}{
		{"idx_repositories_lower_git_path_unique", true},
		{"idx_repositories_git_path", true},
		{"idx_repositories_repository_type_lower_path", true},
		{"idx_repositories_repository_type_path", true},
		{"test_unique_nickname", false},
	} {
		t.Run(tc.constraint, func(t *testing.T) {
			f := newBatchSQL(t)
			item := batchCode("existing")
			failure := &pgconn.PgError{Code: "23505", TableName: "repositories", ConstraintName: tc.constraint}
			f.mock.ExpectBegin()
			f.expectNamespace(1)
			f.expectRepositoryInsert(item).WillReturnError(failure)
			f.mock.ExpectRollback()
			result, err := f.store(f.jobs).CreateMirrorBatch(t.Context(), []database.MirrorBatchItem{item})
			require.Nil(t, result)
			if tc.wantConflict {
				require.ErrorIs(t, err, errorx.ErrRepoAlreadyExist)
			} else {
				require.ErrorIs(t, err, failure)
				require.NotErrorIs(t, err, errorx.ErrRepoAlreadyExist)
			}
			require.Empty(t, f.jobs.inputs)
		})
	}
}

func TestMirrorBatchNamespaceChanged(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing_%t", missing), func(t *testing.T) {
			f := newBatchSQL(t)
			item := batchCode("stale")
			item.NamespaceID = 2
			f.mock.ExpectBegin()
			rows := sqlmock.NewRows([]string{"id"})
			if !missing {
				rows.AddRow(1)
			}
			f.mock.ExpectQuery(f.db.Core.NewSelect().Model((*database.Namespace)(nil)).Column("id").Where("lower(path) = lower(?)", "ns").For("KEY SHARE").String()).WillReturnRows(rows)
			f.mock.ExpectRollback()
			result, err := f.store(f.jobs).CreateMirrorBatch(t.Context(), []database.MirrorBatchItem{item})
			require.ErrorIs(t, err, errorx.ErrMirrorTargetConflict)
			require.Nil(t, result)
		})
	}
}

func (f *batchSQL) retryItem() database.MirrorBatchItem {
	item := batchCode("existing")
	item.Create = nil
	item.SourceID = 7
	item.Requeue = &database.RequeueMirrorRepoTaskInput{MirrorID: 2, RepositoryID: 1, Priority: types.LowMirrorPriority, JobClient: f.jobs}
	return item
}

// expectRetryLocks returns a current source and target independent of the submitted values.
func (f *batchSQL) expectRetryLocks(private bool) {
	f.mock.ExpectQuery(f.db.Core.NewSelect().Model((*database.Mirror)(nil)).Where("id = ?", 2).For("UPDATE").String()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "current_task_id", "mirror_source_id", "source_url", "username", "access_token"}).AddRow(2, 1, 3, 7, "https://gitlab.example/upstream/existing.git", "old-user", "old-token"))
	f.mock.ExpectQuery(f.db.Core.NewSelect().Model((*database.Repository)(nil)).Where("id = ?", 1).For("UPDATE").String()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "path", "repository_type", "private"}).AddRow(1, "ns/existing", "code", private))
}

func TestMirrorBatchRetryConflicts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*database.MirrorBatchItem)
		want   error
	}{
		{"source URL", func(i *database.MirrorBatchItem) { i.SourceURL += "/different" }, errorx.ErrMirrorSourceConflict},
		{"source ID", func(i *database.MirrorBatchItem) { i.SourceID = 8 }, errorx.ErrMirrorSourceConflict},
		{"target path", func(i *database.MirrorBatchItem) { i.LocalPath = "ns/renamed" }, errorx.ErrMirrorTargetConflict},
		{"target visibility", func(*database.MirrorBatchItem) {}, errorx.ErrMirrorTargetConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBatchSQL(t)
			item := f.retryItem()
			tc.change(&item)
			f.mock.ExpectBegin()
			f.expectRetryLocks(tc.name != "target visibility")
			f.mock.ExpectRollback()
			result, err := f.store(f.jobs).CreateMirrorBatch(t.Context(), []database.MirrorBatchItem{item})
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, result)
			require.Empty(t, f.jobs.inputs)
		})
	}
}

func (f *batchSQL) expectCurrentTask(live bool) {
	core := f.db.Core
	f.mock.ExpectQuery(core.NewSelect().Model((*database.MirrorTask)(nil)).Where("mirror_task.id = ?", 3).Where("mirror_task.mirror_id = ?", 2).For("UPDATE OF mirror_task").String()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mirror_id", "status", "repo_job_id"}).AddRow(3, 2, "queued", 123))
	f.mock.ExpectQuery(`SELECT EXISTS (SELECT "id" FROM "river_job" WHERE (id IN (123, 0)) AND (finalized_at IS NULL))`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(live))
}

func TestMirrorBatchActiveRetryCredentials(t *testing.T) {
	t.Parallel()
	for _, rollback := range []bool{false, true} {
		t.Run(fmt.Sprintf("rollback_%t", rollback), func(t *testing.T) {
			f := newBatchSQL(t)
			item := f.retryItem()
			item.Requeue.Username, item.Requeue.AccessToken = new("new-user"), new("new-token")
			f.mock.ExpectBegin()
			f.expectRetryLocks(true)
			f.expectCurrentTask(true)
			mirror := database.Mirror{ID: 2, Username: "new-user", AccessToken: "new-token"}
			f.mock.ExpectExec(f.db.Core.NewUpdate().Model(&mirror).Column("username", "access_token").WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
			items := []database.MirrorBatchItem{item}
			if rollback {
				invalid := batchCode("stale")
				invalid.NamespaceID = 2
				items = append(items, invalid)
				f.expectNamespace(1)
				f.mock.ExpectRollback()
			} else {
				f.mock.ExpectCommit()
			}
			result, err := f.store(f.jobs).CreateMirrorBatch(t.Context(), items)
			require.Empty(t, f.jobs.inputs, "a live task must not be enqueued again")
			if rollback {
				require.ErrorIs(t, err, errorx.ErrMirrorTargetConflict)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, int64(3), result[0].TaskID)
			}
		})
	}
}

func TestMirrorBatchReplacesOrphanedActiveTask(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newBatchSQL(t)
		core := f.db.Core
		item := f.retryItem()
		cancelJobs := &fakeMirrorJobCancelClient{db: f.db}
		item.Requeue.JobCancelClient = cancelJobs
		f.mock.ExpectBegin()
		f.expectRetryLocks(true)
		f.expectCurrentTask(false)
		old := database.MirrorTask{ID: 3, Status: types.MirrorCanceled, FinishedAt: time.Now()}
		old.UpdatedAt = time.Now()
		f.mock.ExpectExec(core.NewUpdate().Model(&old).Column("status", "updated_at", "finished_at").WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
		task := database.MirrorTask{MirrorID: 2, Priority: types.LowMirrorPriority, Status: types.MirrorQueued}
		f.mock.ExpectQuery(core.NewInsert().Model(&task).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(4))
		f.mock.ExpectExec(core.NewUpdate().Model((*database.Repository)(nil)).Set("sync_status = ?", types.SyncStatusPending).Where("id = ?", 1).String()).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectExec(core.NewUpdate().Model((*database.Mirror)(nil)).Set("status = ?", types.MirrorQueued).Set("mirror_priority = ?", types.LowMirrorPriority).Set("current_task_id = ?", 4).Set("updated_at = ?", time.Now()).Where("id = ?", 2).String()).WillReturnResult(sqlmock.NewResult(0, 1))
		task.ID, task.RepoJobID = 4, 123
		f.mock.ExpectExec(core.NewUpdate().Model(&task).Column("repo_job_id").WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()
		result, err := f.store(f.jobs).CreateMirrorBatch(t.Context(), []database.MirrorBatchItem{item})
		require.NoError(t, err)
		require.Equal(t, int64(4), result[0].TaskID)
		require.Len(t, f.jobs.inputs, 1)
		require.Equal(t, int64(4), f.jobs.inputs[0].MirrorTaskID)
		require.Equal(t, []int64{123}, cancelJobs.jobIDs)
	})
}

// Task reads must project job liveness and retain the GitLab/code/ID filters.
func TestMirrorBatchTaskLivenessStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status types.MirrorTaskStatus
		live   bool
		want   string
	}{
		{"live", types.MirrorQueued, true, "pending"},
		{"orphaned", types.MirrorQueued, false, "unavailable"},
		{"canceled", types.MirrorCanceled, false, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBatchSQL(t)
			core := f.db.Core
			live := core.NewSelect().Table("river_job").Column("id").
				Where("id IN (?, ?)", bun.Ident("mirror_task.repo_job_id"), bun.Ident("mirror_task.lfs_job_id")).Where("finalized_at IS NULL")
			query := core.NewSelect().Model((*database.MirrorTask)(nil)).Column("id", "status", "error_message", "mirror_id").
				ColumnExpr("EXISTS (?) AS has_live_job", live).
				Relation("Mirror", func(q *bun.SelectQuery) *bun.SelectQuery {
					return q.Column("id", "source_repo_path", "repository_id", "mirror_source_id")
				}).
				Relation("Mirror.Repository").Relation("Mirror.MirrorSource", func(q *bun.SelectQuery) *bun.SelectQuery { return q.Column("id", "source_name") }).
				Where("mirror_task.id IN (?)", bun.In([]int64{3})).
				Where("mirror__mirror_source.source_name = ? AND mirror__repository.repository_type = ?", "gitlab", types.CodeRepo)
			f.mock.ExpectQuery(query.String()).WillReturnRows(sqlmock.NewRows([]string{"id", "status", "mirror_id", "has_live_job", "mirror__id", "mirror__repository_id", "mirror__repository__id", "mirror__repository__path"}).
				AddRow(3, tc.status, 2, tc.live, 2, 1, 1, "ns/existing"))
			tasks, err := database.NewMirrorTaskStoreWithDB(f.db).FindGitlabTasks(t.Context(), []int64{3})
			require.NoError(t, err)
			require.Len(t, tasks, 1)
			require.Equal(t, "ns/existing", tasks[0].Mirror.Repository.Path)
			require.Equal(t, tc.want, tasks[0].GitlabImportStatus())
		})
	}
}
