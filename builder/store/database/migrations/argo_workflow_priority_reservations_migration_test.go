package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// TestArgoWorkflowPriorityReservationsMigration pins the table that keeps an
// in-flight target value counted until its Argo request settles. It ships in
// CE, EE and SaaS like the tier schema.
func TestArgoWorkflowPriorityReservationsMigration(t *testing.T) {
	up, down := federationSiteMigration(t, "20261214140327")
	ctx := context.Background()

	t.Run("up", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS argo_workflow_priority_reservations`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS idx_argo_workflow_priority_reservations_value ON argo_workflow_priority_reservations \(priority_value\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS idx_argo_workflow_priority_reservations_workflow ON argo_workflow_priority_reservations \(workflow_id\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, up(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 4)
	})

	t.Run("down", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS idx_argo_workflow_priority_reservations_workflow`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS idx_argo_workflow_priority_reservations_value`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP TABLE IF EXISTS argo_workflow_priority_reservations`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, down(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 4)
	})
}
