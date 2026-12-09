package database

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

type queryTimeoutHook time.Duration
type queryTimeoutCancelKey struct{}

// Gateway stores use Bun Scan and Exec, whose AfterQuery runs after row consumption.
// Bun's streaming Rows and QueryContext APIs require a caller-owned deadline.
func (h queryTimeoutHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	// BEGIN is a raw Bun event. Its context owns the lifetime of the
	// transaction, so it must stay with the caller.
	if event.IQuery == nil {
		return ctx
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(h))
	if event.Stash == nil {
		event.Stash = make(map[interface{}]interface{})
	}
	event.Stash[queryTimeoutCancelKey{}] = cancel
	return ctx
}

func (queryTimeoutHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if cancel, ok := event.Stash[queryTimeoutCancelKey{}].(context.CancelFunc); ok {
		cancel()
	}
}
