package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5/stdlib"

	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
)

// RunLocked serializes schema work from both startup and administrative commands.
// A process paused past the Redis TTL still holds its PostgreSQL session lock.
func RunLocked(ctx context.Context, db *database.DB, client cache.RedisClient, fn func(context.Context) error) error {
	return cache.RunWithMigrationLock(WithDatabase(ctx, db), client, func(work context.Context) error {
		pool, postgres := db.GetPGXPool()
		if !postgres {
			return fn(work)
		}
		// Use a private physical connection. Returning a session lock to the
		// application pool would leak it, and borrowing the only connection
		// would deadlock migrations on small pools.
		guard := stdlib.OpenDB(*pool.Config().ConnConfig)
		guard.SetMaxIdleConns(0)
		defer guard.Close()
		return withMigrationSession(work, guard, fn)
	})
}

func withMigrationSession(ctx context.Context, guard *sql.DB, fn func(context.Context) error) error {
	conn, err := guard.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open migration lock session: %w", err)
	}
	// Closing the private session releases the lock even on cancellation or panic.
	defer conn.Close()
	var acquired bool
	const query = "SELECT pg_try_advisory_lock(hashtextextended('csghub:migration_migrate', 0))"
	if err := conn.QueryRowContext(ctx, query).Scan(&acquired); err != nil {
		return fmt.Errorf("acquire PostgreSQL migration lock: %w", err)
	}
	if !acquired {
		return fmt.Errorf("PostgreSQL migration lock: %w", cache.ErrResourceAlreadyLocked)
	}
	return fn(ctx)
}
