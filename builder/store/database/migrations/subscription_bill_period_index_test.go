package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

func TestSubscriptionBillPeriodIndexMigration_UpDown(t *testing.T) {
	const name = "20261204021244"
	var up, down func(ctx context.Context, db *bun.DB) error
	for _, migration := range Migrations.Sorted() {
		if migration.Name == name {
			up = func(ctx context.Context, db *bun.DB) error { return migration.Up(ctx, db, nil) }
			down = func(ctx context.Context, db *bun.DB) error { return migration.Down(ctx, db, nil) }
		}
	}
	require.NotNil(t, up, "subscription bill period index migration is not registered")

	db, mock := newMigrationMockDB(t)
	mock.ExpectExec(`^CREATE INDEX IF NOT EXISTS "idx_account_subscription_bill_useruuid_skutype_status_period" ON "account_subscription_bills" \("user_uuid", "sku_type", "status", "period_start", "period_end"\)$`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, up(context.Background(), db))

	mock.ExpectExec(`DROP INDEX IF EXISTS idx_account_subscription_bill_useruuid_skutype_status_period`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, down(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}
