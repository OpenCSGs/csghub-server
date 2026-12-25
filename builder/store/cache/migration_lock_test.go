package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/require"
)

func newMigrationLockTest(t *testing.T) (*miniredis.Miniredis, RedisClient) {
	t.Helper()
	mr := miniredis.RunT(t)
	client, err := NewCache(t.Context(), RedisConfig{Addr: mr.Addr(), MaxRetries: -1})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.(*Cache).Close() })
	return mr, client
}

func TestMigrationLockSerializesAndReleasesAfterError(t *testing.T) {
	mr, client := newMigrationLockTest(t)
	const key = "lock-migration_migrate"
	failure := errors.New("migration failed")
	err := RunWithMigrationLock(t.Context(), client, func(ctx context.Context) error {
		require.Equal(t, migrationLockTTL, mr.TTL(key))
		_, bounded := ctx.Deadline()
		require.False(t, bounded)
		blocked, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		err := RunWithMigrationLock(blocked, client, func(context.Context) error {
			t.Fatal("competing migration started")
			return nil
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.False(t, mr.Exists(key))
}

func TestMigrationLockRenewsAndCancelsOnLeaseLoss(t *testing.T) {
	mr, client := newMigrationLockTest(t)
	const key = "lock-migration_migrate"
	owner, err := acquireLock(t.Context(), client, migrationLockName, migrationLockTTL, false)
	require.NoError(t, err)
	lease := migrationLease{client: client, owner: owner}
	ticks := make(chan time.Time, 1)
	err = lease.run(t.Context(), ticks, func(ctx context.Context) error {
		mr.FastForward(45 * time.Second)
		ticks <- time.Now()
		require.Eventually(t, func() bool { return mr.TTL(key) == migrationLockTTL }, time.Second, time.Millisecond)
		mr.FastForward(migrationLockTTL)
		require.NoError(t, mr.Set(key, "other"))
		mr.SetTTL(key, 5*time.Minute)
		ticks <- time.Now()
		select {
		case <-ctx.Done():
			require.ErrorIs(t, context.Cause(ctx), ErrResourceConflict)
		case <-time.After(time.Second):
			t.Fatal("migration did not stop on lease loss")
		}
		return ctx.Err()
	})
	require.ErrorIs(t, err, ErrResourceConflict)
	value, err := mr.Get(key)
	require.NoError(t, err)
	require.Equal(t, "other", value)
	require.Equal(t, 5*time.Minute, mr.TTL(key))
}

func TestMigrationLockCanceledWorkReleases(t *testing.T) {
	mr, client := newMigrationLockTest(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := RunWithMigrationLock(ctx, client, func(context.Context) error { cancel(); return nil })
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, mr.Exists("lock-migration_migrate"))
}
