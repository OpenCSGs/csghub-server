package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// TestClusterWorkflowPrioritiesMigration pins the shared schema used by job
// priorities: the tier table, the stored Argo priority, and the queue ordering
// index all ship in CE, EE and SaaS, while the feature code is edition gated.
func TestClusterWorkflowPrioritiesMigration(t *testing.T) {
	up, down := federationSiteMigration(t, "20261214025400")
	ctx := context.Background()

	t.Run("up", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS cluster_workflow_priorities`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER TABLE argo_workflows ADD COLUMN IF NOT EXISTS priority INTEGER NOT NULL DEFAULT 0`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS idx_argo_workflows_cluster_status_priority ON argo_workflows \(cluster_id, status, priority, submit_time\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, up(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 4)
	})

	t.Run("down", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS idx_argo_workflows_cluster_status_priority`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER TABLE argo_workflows DROP COLUMN IF EXISTS priority`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP TABLE IF EXISTS cluster_workflow_priorities`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, down(ctx, db))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, recorded(), 4)
	})
}
