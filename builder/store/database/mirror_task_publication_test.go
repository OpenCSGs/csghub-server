package database

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/types"
)

func TestMirrorTaskPublicationOwnership(t *testing.T) {
	const taskID = int64(7)
	sha := strings.Repeat("a", 40)
	receipt := (modelmirror.Snapshot{Branch: "release/current", Refs: map[string]string{"refs/heads/release/current": sha}}).Receipt()
	for _, tc := range []struct {
		name              string
		currentID         int64
		requested, stored types.MirrorTaskStatus
		payload           string
		publish           bool
		gitError          bool
	}{
		{"no LFS fast path", taskID, types.MirrorRepoSyncStart, types.MirrorRepoSyncStart, "checkpoint", true, false},
		{"LFS publish", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, true, false},
		{"replacement already published", 8, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, false, false},
		{"cancelled", taskID, types.MirrorLfsSyncStart, types.MirrorCanceled, receipt, false, false},
		{"renamed during LFS", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, false, false},
		{"source changed during LFS", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, false, false},
		{"description changed during LFS", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, false, false},
		{"receipt superseded", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, "other snapshot", false, false},
		{"Git failure releases lock", taskID, types.MirrorLfsSyncStart, types.MirrorLfsSyncStart, receipt, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			bunDB := bun.NewDB(sqlDB, pgdialect.New())
			bunDB.RegisterModel((*RepositoryTag)(nil))
			db := &DB{Operator: Operator{Core: bunDB}, BunDB: bunDB}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if tc.requested == types.MirrorRepoSyncStart {
				mock.ExpectExec(`UPDATE "mirror_tasks".*SET payload = .*after_last_commit_id =`).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "mirror_tasks".*mirror_task.id = 7`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "mirror_id"}).AddRow(taskID, 3))
			mock.ExpectQuery(`SELECT .* FROM "mirrors".*FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "current_task_id", "repository_id"}).AddRow(3, tc.currentID, 42))
			mock.ExpectQuery(`SELECT .* FROM "repositories".*FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "default_branch"}).AddRow(42, "main"))
			mock.ExpectQuery(`SELECT .* FROM "mirror_tasks".*FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "mirror_id", "status", "payload", "after_last_commit_id"}).AddRow(taskID, 3, tc.stored, tc.payload, sha))
			if tc.publish && !tc.gitError {
				mock.ExpectExec(`UPDATE "mirror_tasks".*SET payload = 'refreshed'.*id.* = 7`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec(`UPDATE "repositories".*default_branch = 'release/current'.*id = 42`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			updated := false
			plan := MirrorPublication{RepositoryID: 42, RefreshedPayload: "refreshed", TaskID: taskID, Status: tc.requested, Commit: sha, Branch: "release/current", Payload: receipt}
			if tc.requested == types.MirrorRepoSyncStart {
				plan.Payload = "checkpoint"
				plan.PreviousPayload = new(string)
			}
			if tc.name == "renamed during LFS" {
				plan.Path = "org/original"
			}
			if tc.name == "source changed during LFS" {
				plan.SourceURL = "https://example.org/original"
			}
			if tc.name == "description changed during LFS" {
				plan.Description = "original"
			}
			err = db.WithMirrorTaskPublication(ctx, plan, func(lockedCtx context.Context, _ bool) error {
				updated = true
				cancel()
				require.NoError(t, lockedCtx.Err())
				if tc.gitError {
					return errors.New("Git unavailable")
				}
				return nil
			})
			require.Equal(t, tc.publish, updated)
			if tc.publish && !tc.gitError {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			mock.ExpectClose()
			require.NoError(t, bunDB.Close())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestMirrorTaskStaleCompletionCannotOverwriteRefreshedPayload(t *testing.T) {
	conn, m, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(conn, pgdialect.New())
	db.RegisterModel((*RepositoryTag)(nil))
	defer db.Close()
	m.ExpectBegin()
	m.ExpectQuery(`SELECT .* FROM "mirror_tasks".*mirror_task.id = 7`).WillReturnRows(sqlmock.NewRows([]string{"id", "mirror_id"}).AddRow(7, 3))
	m.ExpectQuery(`SELECT .* FROM "mirrors".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "current_task_id", "repository_id"}).AddRow(3, 7, 42))
	m.ExpectQuery(`SELECT .* FROM "repositories".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
	m.ExpectQuery(`SELECT .* FROM "mirror_tasks".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "mirror_id", "status", "payload", "after_last_commit_id"}).AddRow(7, 3, types.MirrorRepoSyncStart, "new-checkpoint", "sha"))
	m.ExpectRollback()
	err = db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := updateMirrorTaskStateTx(ctx, tx, MirrorTask{ID: 7, AfterLastCommitID: "sha"}, MirrorNoLfsToSync, "old-receipt", "old-checkpoint")
		return err
	})
	require.ErrorContains(t, err, "publication checkpoint changed")
	require.NoError(t, m.ExpectationsWereMet())
}
