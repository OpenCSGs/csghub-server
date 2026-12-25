package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

const allowPendingAgentSubstrateActorsMigrationName = "20261214092803"

func TestAllowPendingAgentSubstrateActorsMigration(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != allowPendingAgentSubstrateActorsMigrationName {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec(`SET statement_timeout = 0`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS agent_substrate_actors_uid_idx`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_uid_idx\s+ON agent_substrate_actors \(actor_uid\) WHERE actor_uid <> ''`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_pending_create_id_idx\s+ON agent_substrate_actors \(create_id\)\s+WHERE actor_uid = '' AND deleted_at IS NULL AND create_id <> ''`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, migration.Up(t.Context(), db, nil))

		// Simulate two unfinalized pending rows created by concurrent creates or
		// a crash; rollback must delete them before restoring UNIQUE(actor_uid).
		mock.ExpectExec(`SET statement_timeout = 0`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS agent_substrate_actors_pending_create_id_idx`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DROP INDEX IF EXISTS agent_substrate_actors_uid_idx`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM agent_substrate_actors WHERE actor_uid = ''`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_uid_idx\s+ON agent_substrate_actors \(actor_uid\);$`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, migration.Down(t.Context(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("allow pending agent substrate actors migration missing")
}
