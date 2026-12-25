package database

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/common/types"
)

func moderationTestDB(t *testing.T) (*RepoModerationStore, sqlmock.Sqlmock) {
	t.Helper()
	raw, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(raw, pgdialect.New())
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()); _ = db.Close() })
	return &RepoModerationStore{db}, mock
}

func TestModerationRevisionComplete(t *testing.T) {
	store, mock := moderationTestDB(t)
	m := &ModerationSnapshot{RepoID: 1, Branch: "main", Generation: 2, Revision: "new", Removed: []string{"old.md"}, Results: []ModerationResult{{File: RepositoryFile{Path: "new.md", CommitSha: "blob"}, Status: types.SensitiveCheckPass}}}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT r.id .* FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"generation"}).AddRow(2))
	mock.ExpectQuery("SELECT .*repository_files.*path IN .*'old.md', 'new.md'").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	mock.ExpectExec("DELETE FROM repository_file_checks .*11").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM repository_files .*11").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "repository_files".*RETURNING id`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(123))
	mock.ExpectQuery(`INSERT INTO "repository_file_checks".*123, 1`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(14))
	// A failing unchanged file must continue to block publication.
	mock.ExpectQuery("SELECT DISTINCT .*LEFT JOIN repository_file_checks .*").WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(1).AddRow(-1))
	mock.ExpectExec("UPDATE repository_sensitive_check_states .*last_checked_sha='new'").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE repositories SET sensitive_check_status = -1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	status, err := store.Complete(t.Context(), m)
	require.NoError(t, err)
	require.Equal(t, types.SensitiveCheckFail, status)
}

func TestModerationRevisionRollback(t *testing.T) {
	for _, stale := range []bool{true, false} {
		store, mock := moderationTestDB(t)
		m := &ModerationSnapshot{RepoID: 1, Branch: "main", Generation: 2, Revision: "head", Full: true}
		mock.ExpectBegin()
		rows := sqlmock.NewRows([]string{"id"})
		if !stale {
			rows.AddRow(1)
		}
		mock.ExpectQuery("SELECT r.id .* FOR UPDATE").WillReturnRows(rows)
		if !stale {
			mock.ExpectQuery("SELECT .*repository_files.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
			mock.ExpectExec("DELETE FROM repository_file_checks .*11").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("DELETE FROM repository_files .*11").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT DISTINCT .*").WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(0))
		}
		mock.ExpectRollback()
		_, err := store.Complete(t.Context(), m)
		require.Error(t, err)
		if stale {
			require.ErrorIs(t, err, ErrModerationSuperseded)
		}
	}
}

func TestModerationRevisionSkipInvalidatesScan(t *testing.T) {
	store, mock := moderationTestDB(t)
	repos := repoStoreImpl{db: &DB{Operator: Operator{Core: store.db}}}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE repositories SET sensitive_check_status = 2 WHERE id = 7").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE repository_sensitive_check_states SET generation = generation \\+ 1 WHERE repository_id = 7").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repos.UpdateRepoSensitiveCheckStatus(t.Context(), 7, types.SensitiveCheckSkip))
	stale := &ModerationSnapshot{RepoID: 7, Branch: "main", Generation: 1}
	for _, write := range []func() error{
		func() error { return store.Hide(t.Context(), stale) },
		func() error { _, err := store.Complete(t.Context(), stale); return err },
	} {
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT r.id .*s.generation=1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()
		require.ErrorIs(t, write(), ErrModerationSuperseded)
	}
}
