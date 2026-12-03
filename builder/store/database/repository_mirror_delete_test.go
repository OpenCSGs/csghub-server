package database

import (
	"context"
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
			mock.ExpectQuery(`SELECT .* FROM "repositories" AS "repository" WHERE .* FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "path", "repository_type"}).AddRow(repo.ID, tc.path, repo.RepositoryType))
			if tc.path == repo.Path {
				mock.ExpectQuery(`SELECT .* FROM "mirrors" AS "mirror" WHERE .* FOR UPDATE`).
					WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "source_url"}).AddRow(mirror.ID, repo.ID, "https://github.com/owner/model"))
			}
			mock.ExpectCommit()
			deleted, err := store.DeleteRepoIfMirrorUnchanged(context.Background(), repo, mirror)
			require.NoError(t, err)
			require.False(t, deleted)
			require.Empty(t, jobs.inputs)
			mock.ExpectClose()
			require.NoError(t, db.Close())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
