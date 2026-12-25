package cache

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// Keep the existing key for rolling upgrades. Old servers used a 15m20s TTL.
	migrationLockName      = "migration_migrate"
	migrationLockWait      = 16 * time.Minute
	migrationLockTTL       = time.Minute
	migrationLockIOTimeout = 3 * time.Second
)

const renewMigrationLock = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0`

// RunWithMigrationLock serializes schema changes across server startup and CLI.
// The acquisition deadline does not limit the callback. The callback must use
// the supplied context for database operations so lease loss stops migration.
func RunWithMigrationLock(ctx context.Context, client RedisClient, fn func(context.Context) error) error {
	wait, cancel := context.WithTimeout(ctx, migrationLockWait)
	owner, err := acquireLock(wait, client, migrationLockName, migrationLockTTL, true)
	cancel()
	if err != nil {
		return fmt.Errorf("acquiring migration lock: %w", err)
	}
	ticker := time.NewTicker(migrationLockTTL / 4)
	defer ticker.Stop()
	lease := migrationLease{client: client, owner: owner}
	return lease.run(ctx, ticker.C, fn)
}

type migrationLease struct {
	client RedisClient
	owner  string
}

func (l migrationLease) run(ctx context.Context, ticks <-chan time.Time, fn func(context.Context) error) (err error) {
	work, cancel := context.WithCancelCause(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-work.Done():
				return
			case <-ticks:
				if renewErr := l.renew(work); renewErr != nil {
					cancel(renewErr)
					return
				}
			}
		}
	}()
	defer func() {
		cancel(nil)
		<-stopped
		// A canceled migration still needs an independent cleanup deadline.
		cleanup, stop := context.WithTimeout(context.Background(), migrationLockIOTimeout)
		defer stop()
		result, releaseErr := l.client.RunScript(cleanup, releaseLockScript, []string{lockKeyPrefix + migrationLockName}, l.owner)
		if releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("releasing migration lock: %w", releaseErr))
		} else if result != int64(1) {
			err = errors.Join(err, ErrResourceConflict)
		}
	}()
	if work.Err() == nil {
		err = fn(work)
	}
	return errors.Join(err, context.Cause(work))
}

func (l migrationLease) renew(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, migrationLockIOTimeout)
	defer cancel()
	result, err := l.client.RunScript(ctx, renewMigrationLock, []string{lockKeyPrefix + migrationLockName}, l.owner, migrationLockTTL.Milliseconds())
	if err != nil {
		return fmt.Errorf("renewing migration lock: %w", err)
	}
	if result != int64(1) {
		return fmt.Errorf("migration lease lost: %w", ErrResourceConflict)
	}
	return nil
}
