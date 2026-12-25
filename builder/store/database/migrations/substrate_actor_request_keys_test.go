package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSubstrateActorRequestKeysMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261217140750" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("ALTER TABLE agent_substrate_actors ADD COLUMN IF NOT EXISTS caller_service .* ADD COLUMN IF NOT EXISTS request_key_hash .* ADD COLUMN IF NOT EXISTS request_fingerprint").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_owner_request_key_idx ON agent_substrate_actors \(owner, caller_service, request_key_hash\) WHERE request_key_hash IS NOT NULL`).WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(t.Context(), db, nil))
		mock.ExpectExec("DROP INDEX IF EXISTS agent_substrate_actors_owner_request_key_idx").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("ALTER TABLE agent_substrate_actors DROP COLUMN IF EXISTS request_fingerprint, DROP COLUMN IF EXISTS request_key_hash, DROP COLUMN IF EXISTS caller_service").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(t.Context(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("actor request migration not registered")
}
