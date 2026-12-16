package database

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/common/types"
)

func TestDeleteRepoIfMirrorUnchangedSkipsCommittedChanges(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "repository transferred", path: "new-owner/model"},
		{name: "mirror source repaired", path: "owner/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			db := bun.NewDB(sqlDB, pgdialect.New())
			db.RegisterModel((*RepositoryTag)(nil))
			jobs := &recordingRepositoryDeletionJobClient{}
			store := &repoStoreImpl{db: &DB{Operator: Operator{Core: db}}, repositoryDeletionJobClient: jobs}
			repo := Repository{ID: 10, Path: "owner/model", RepositoryType: types.ModelRepo}
			mirror := Mirror{ID: 20, RepositoryID: repo.ID, SourceUrl: "invalid"}

			mock.ExpectBegin()
			source := mirror.SourceUrl
			if tc.path == repo.Path {
				source = "https://github.com/owner/model"
			}
			mock.ExpectQuery(`SELECT .* FROM "mirrors" AS "mirror" WHERE .* FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "source_url"}).AddRow(mirror.ID, repo.ID, source))
			if tc.path != repo.Path {
				mock.ExpectQuery(`SELECT .* FROM "repositories" AS "repository" WHERE .* FOR UPDATE`).
					WillReturnRows(sqlmock.NewRows([]string{"id", "path", "repository_type"}).AddRow(repo.ID, tc.path, repo.RepositoryType))
			}

			mock.ExpectCommit()
			deleted, err := store.DeleteRepoIfMirrorUnchanged(context.Background(), repo, mirror, nil)
			require.NoError(t, err)
			require.False(t, deleted)
			require.Empty(t, jobs.inputs)
			mock.ExpectClose()
			require.NoError(t, db.Close())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDeleteRepoIfMirrorUnchangedGuardsUnderLocks(t *testing.T) {
	for _, tc := range []struct {
		active    bool
		verifyErr error
	}{{active: true}, {}, {verifyErr: errors.New("Git unavailable")}} {
		active := tc.active
		t.Run(fmt.Sprintf("active=%v/error=%v", active, tc.verifyErr), func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			db := bun.NewDB(sqlDB, pgdialect.New())
			defer db.Close()
			db.RegisterModel((*RepositoryTag)(nil))
			store := &repoStoreImpl{db: &DB{Operator: Operator{Core: db}}}
			repo := Repository{ID: 10, Path: "owner/model", RepositoryType: types.ModelRepo}
			mirror := Mirror{ID: 20, RepositoryID: 10, SourceUrl: "invalid", RepositoryType: types.ModelRepo}
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT .* FROM "mirrors" AS "mirror" WHERE .* FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "source_url", "repository_type"}).AddRow(20, 10, "invalid", types.ModelRepo))
			mock.ExpectQuery(`SELECT .* FROM "repositories" AS "repository" WHERE .* FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "path", "repository_type"}).AddRow(10, "owner/model", types.ModelRepo))
			mock.ExpectQuery(`SELECT EXISTS .*mirror_tasks.*status IN`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(active))
			if tc.verifyErr != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			called := false
			deleted, err := store.DeleteRepoIfMirrorUnchanged(context.Background(), repo, mirror, func(context.Context) (bool, error) { called = true; return false, tc.verifyErr })
			require.ErrorIs(t, err, tc.verifyErr)
			require.False(t, deleted)
			require.Equal(t, !active, called)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
