package migrations

import (
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestActorResourceReservationMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261214120228" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("CREATE TABLE actor_resource_reservations .*REFERENCES space_resources.*ON DELETE CASCADE").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("CREATE INDEX actor_resource_reservations_resource_expiry").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(t.Context(), db, nil))
		mock.ExpectExec("DROP TABLE actor_resource_reservations").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(t.Context(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("reservation migration missing")
}

func TestActorResourceRestartLeaseMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261214124347" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("CREATE TABLE actor_restart_leases .*PRIMARY KEY REFERENCES agent_instances.*ON DELETE CASCADE").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(t.Context(), db, nil))
		mock.ExpectExec("DROP TABLE actor_restart_leases").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(t.Context(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("lease migration missing")
}
