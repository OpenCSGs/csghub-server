package migrations

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestUserTokenRevocationCutoffMigration(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261217011013" {
			continue
		}
		const up = "^ALTER TABLE users ADD COLUMN IF NOT EXISTS tokens_valid_after TIMESTAMPTZ$"
		const down = "^ALTER TABLE users DROP COLUMN IF EXISTS tokens_valid_after$"
		mock.ExpectExec(up).WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(t.Context(), db, nil))
		mock.ExpectExec(down).WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(t.Context(), db, nil))

		failure := errors.New("alter denied")
		mock.ExpectExec(up).WillReturnError(failure)
		require.ErrorIs(t, m.Up(t.Context(), db, nil), failure)
		mock.ExpectExec(down).WillReturnError(failure)
		require.ErrorIs(t, m.Down(t.Context(), db, nil), failure)
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("user token cutoff migration not registered")
}
