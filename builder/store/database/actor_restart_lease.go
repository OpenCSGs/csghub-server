package database

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"opencsg.com/csghub-server/common/errorx"
)

// AcquireActorRestart serializes standalone restart across API replicas.
// An expired holder cannot release a successor's lease.
func AcquireActorRestart(ctx context.Context, id int64) (context.Context, func(), error) {
	return AcquireActorRestartWithDB(ctx, defaultDB, id)
}

func AcquireActorRestartWithDB(ctx context.Context, db *DB, id int64) (context.Context, func(), error) {
	token := uuid.NewString()
	work, cancel := context.WithTimeout(ctx, 10*time.Minute)
	result, err := db.Core.ExecContext(work, `INSERT INTO actor_restart_leases (instance_id,token,expires_at)
 VALUES (?, ?, clock_timestamp() + interval '15 minutes')
 ON CONFLICT (instance_id) DO UPDATE SET token = EXCLUDED.token, expires_at = EXCLUDED.expires_at
 WHERE actor_restart_leases.expires_at <= clock_timestamp()`, id, token)
	if err != nil {
		cancel()
		return ctx, nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		cancel()
		return ctx, nil, err
	}
	if n != 1 {
		cancel()
		return ctx, nil, errorx.AgentAllocationLifecycleConflict(errors.New("actor restart already in progress"), nil)
	}
	return work, func() {
		cancel()
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if _, err := db.Core.ExecContext(cleanup, "DELETE FROM actor_restart_leases WHERE instance_id = ? AND token = ?", id, token); err != nil {
			slog.ErrorContext(cleanup, "release actor restart lease", "instance_id", id, "error", err)
		}
	}, nil
}
