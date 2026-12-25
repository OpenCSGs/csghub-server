package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// TestArgoWorkflowPriorityReservationCurrentMigration pins the column that
// binds a rejected priority revert to its own change. It ships in CE, EE and
// SaaS like the reservation table.
func TestArgoWorkflowPriorityReservationCurrentMigration(t *testing.T) {
	up, down := federationSiteMigration(t, "20261216060855")
	ctx := context.Background()

	t.Run("up", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER TABLE argo_workflow_priority_reservations ADD COLUMN IF NOT EXISTS is_current BOOLEAN NOT NULL DEFAULT FALSE`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, up(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 2)
	})

	t.Run("down", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER TABLE argo_workflow_priority_reservations DROP COLUMN IF EXISTS is_current`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, down(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 2)
	})
}
