package migrations

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// InviteeAwardTask is the durable record of an invitee award that a trigger
// requested; it stays pending until the award is settled, so a transient
// failure is retried instead of being lost. It holds only the invitee: each
// attempt loads the current user.
type InviteeAwardTask struct {
	ID            int64     `bun:",pk,autoincrement" json:"id"`
	InviteeUUID   string    `bun:",notnull,unique" json:"invitee_uuid"`
	Status        string    `bun:",notnull,default:'pending'" json:"status"`
	Attempts      int       `bun:",notnull,default:0" json:"attempts"`
	NextAttemptAt time.Time `bun:",notnull,default:current_timestamp" json:"next_attempt_at"`
	LastError     string    `bun:",nullzero" json:"last_error"`
	// Generation increases on every enqueue, so an attempt started for an older
	// request cannot settle a task that a newer trigger reopened.
	Generation int64 `bun:",notnull,default:0" json:"generation"`
	times
}

const inviteeAwardTaskDueIndex = "idx_invitee_award_tasks_status_next_attempt_at"

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		if err := createTables(ctx, db, InviteeAwardTask{}); err != nil {
			return fmt.Errorf("create table invitee_award_tasks: %w", err)
		}
		_, err := db.NewCreateIndex().
			Model((*InviteeAwardTask)(nil)).
			Index(inviteeAwardTaskDueIndex).
			IfNotExists().
			Column("status", "next_attempt_at").
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("create index %s: %w", inviteeAwardTaskDueIndex, err)
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		_, err := db.NewDropIndex().
			Model((*InviteeAwardTask)(nil)).
			Index(inviteeAwardTaskDueIndex).
			IfExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("drop index %s: %w", inviteeAwardTaskDueIndex, err)
		}
		if err := dropTables(ctx, db, InviteeAwardTask{}); err != nil {
			return fmt.Errorf("drop table invitee_award_tasks: %w", err)
		}
		return nil
	})
}
