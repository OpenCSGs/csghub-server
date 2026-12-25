package migrations

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/builder/store/cache"
)

func migrationSessionMock(t *testing.T, acquired bool) *sql.DB {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(acquired))
	mock.ExpectClose()
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()) })
	return db
}

func TestMigrationLockSessionOutlivesRedisLease(t *testing.T) {
	mr := miniredis.RunT(t)
	client, err := cache.NewCache(t.Context(), cache.RedisConfig{Addr: mr.Addr(), MaxRetries: -1})
	require.NoError(t, err)
	defer client.(*cache.Cache).Close()
	run := func(ctx context.Context, locked bool, fn func(context.Context) error) error {
		return cache.RunWithMigrationLock(ctx, client, func(ctx context.Context) error {
			db := migrationSessionMock(t, locked)
			defer db.Close()
			return withMigrationSession(ctx, db, fn)
		})
	}
	calls := 0
	work := func(context.Context) error { calls++; return nil }
	err = run(t.Context(), true, func(ctx context.Context) error {
		mr.FastForward(2 * time.Minute)
		// The second runner obtains Redis while the first session is paused.
		require.ErrorIs(t, run(ctx, false, work), cache.ErrResourceAlreadyLocked)
		require.Zero(t, calls)
		return work(ctx)
	})
	require.ErrorIs(t, err, cache.ErrResourceConflict)
	require.Equal(t, 1, calls)
	require.NoError(t, run(t.Context(), true, work))
	require.Equal(t, 2, calls)
}

func TestMigrationLockSessionFailure(t *testing.T) {
	db := migrationSessionMock(t, true)
	defer db.Close()
	failure := errors.New("migration failed")
	require.ErrorIs(t, withMigrationSession(t.Context(), db, func(context.Context) error { return failure }), failure)
}
