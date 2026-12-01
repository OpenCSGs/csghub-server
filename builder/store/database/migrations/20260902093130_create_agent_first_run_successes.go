package migrations

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

func init() {
	type AgentFirstRunSuccess struct {
		bun.BaseModel `bun:"table:agent_first_run_successes"`

		AgentID     int64     `bun:"agent_id,pk"`
		CompletedAt time.Time `bun:"completed_at,notnull"`
	}

	Migrations.MustRegister(
		func(ctx context.Context, db *bun.DB) error {
			_, err := db.NewCreateTable().
				Model((*AgentFirstRunSuccess)(nil)).
				IfNotExists().
				Exec(ctx)
			return err
		},
		func(ctx context.Context, db *bun.DB) error {
			_, err := db.NewDropTable().
				Model((*AgentFirstRunSuccess)(nil)).
				IfExists().
				Exec(ctx)
			return err
		},
	)
}
