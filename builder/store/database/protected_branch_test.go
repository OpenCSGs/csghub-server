package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func newProtectedBranchTestDB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := database.NewDB(ctx, database.DBConfig{Dialect: database.DialectSQLite, DSN: dsn, DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.BunDB.ExecContext(ctx, `
		CREATE TABLE protected_branches (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repository_id INTEGER NOT NULL,
			pattern TEXT NOT NULL,
			allow_owner_push BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (repository_id, pattern)
		)`)
	require.NoError(t, err)
	return db
}

func TestProtectedBranchStore_CRUD(t *testing.T) {
	ctx := context.Background()
	db := newProtectedBranchTestDB(t)
	store := database.NewProtectedBranchStoreWithDB(db)

	created, err := store.Create(ctx, database.ProtectedBranch{RepositoryID: 7, Pattern: "release/*", AllowOwnerPush: true})
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	got, err := store.FindByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, "release/*", got.Pattern)
	require.True(t, got.AllowOwnerPush)

	byPattern, err := store.FindByRepoIDAndPattern(ctx, 7, "release/*")
	require.NoError(t, err)
	require.Equal(t, created.ID, byPattern.ID)

	rules, err := store.ListByRepoID(ctx, 7)
	require.NoError(t, err)
	require.Len(t, rules, 1)

	_, err = store.Create(ctx, database.ProtectedBranch{RepositoryID: 7, Pattern: "release/*"})
	require.Error(t, err)

	got.AllowOwnerPush = false
	updated, err := store.Update(ctx, *got)
	require.NoError(t, err)
	require.False(t, updated.AllowOwnerPush)

	require.NoError(t, store.Delete(ctx, created.ID))
	_, err = store.FindByID(ctx, created.ID)
	require.Error(t, err)
}
