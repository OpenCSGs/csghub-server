package migrations

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSandboxImageRefMigration(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261217000314" {
			continue
		}
		const up = "^ALTER TABLE deploy_tasks ADD COLUMN IF NOT EXISTS sandbox_image_ref TEXT$"
		const down = "^ALTER TABLE deploy_tasks DROP COLUMN IF EXISTS sandbox_image_ref$"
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
	t.Fatal("sandbox task image migration not registered")
}
