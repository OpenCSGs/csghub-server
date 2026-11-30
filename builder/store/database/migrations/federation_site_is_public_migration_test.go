package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

const federationSiteIsPublicMigrationName = "20261125093639"

func federationSiteIsPublicMigration(t *testing.T) (up, down func(context.Context, *bun.DB) error) {
	t.Helper()
	for _, migration := range Migrations.Sorted() {
		if migration.Name == federationSiteIsPublicMigrationName {
			return func(ctx context.Context, db *bun.DB) error { return migration.Up(ctx, db, nil) },
				func(ctx context.Context, db *bun.DB) error { return migration.Down(ctx, db, nil) }
		}
	}
	t.Fatal("federation site is_public migration is not registered")
	return nil, nil
}

// TestFederationSiteIsPublicMigration pins both paths: the column is added with
// a private default, and rollback removes only that column.
func TestFederationSiteIsPublicMigration(t *testing.T) {
	up, down := federationSiteIsPublicMigration(t)

	t.Run("up", func(t *testing.T) {
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec(`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS is_public BOOLEAN NOT NULL DEFAULT FALSE`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, up(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("down", func(t *testing.T) {
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec(`ALTER TABLE federation_sites DROP COLUMN IF EXISTS is_public`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, down(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
