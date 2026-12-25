package database_test

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestInferenceArchStore_GetInferenceArch verifies latest-row mapping and the existing fallback behavior.
func TestInferenceArchStore_GetInferenceArch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rows     *sqlmock.Rows
		queryErr error
		wantID   int
		patterns string
	}{
		{name: "found", rows: sqlmock.NewRows([]string{"id", "patterns"}).AddRow(7, "Qwen.*"), wantID: 7, patterns: "Qwen.*"},
		{name: "empty", rows: sqlmock.NewRows([]string{"id", "patterns"})},
		{name: "zero ID", rows: sqlmock.NewRows([]string{"id", "patterns"}).AddRow(0, "ignored")},
		{name: "database error falls back", queryErr: errors.New("query failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bunDB, mock := testutil.NewMockBunDB(t)
			store := database.NewInferenceArchStoreWithDB(&database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB})
			query := mock.ExpectQuery(`^SELECT .* FROM "inference_arches" AS "inference_arch" ORDER BY id DESC LIMIT 1$`)
			if tc.queryErr != nil {
				query.WillReturnError(tc.queryErr)
			} else {
				query.WillReturnRows(tc.rows)
			}

			arch, err := store.GetInferenceArch(context.Background())
			require.NoError(t, err)
			require.NotNil(t, arch)
			require.Equal(t, tc.wantID, arch.ID)
			require.Equal(t, tc.patterns, arch.Patterns)
		})
	}
}

// TestInferenceArchStore_UpdateInferenceArch checks insert/update selection, values, and write failures.
func TestInferenceArchStore_UpdateInferenceArch(t *testing.T) {
	t.Parallel()
	writeErr := errors.New("write failed")
	for _, tc := range []struct {
		name       string
		existingID int
		writeErr   error
	}{
		{name: "insert"},
		{name: "update", existingID: 7},
		{name: "insert error", writeErr: writeErr},
		{name: "update error", existingID: 7, writeErr: writeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bunDB, mock := testutil.NewMockBunDB(t)
			store := database.NewInferenceArchStoreWithDB(&database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB})
			selectSQL := `^SELECT .* FROM "inference_arches" AS "inference_arch" ORDER BY id DESC LIMIT 1$`
			rows := sqlmock.NewRows([]string{"id", "patterns"})
			if tc.existingID > 0 {
				rows.AddRow(tc.existingID, "old-pattern")
			}
			mock.ExpectQuery(selectSQL).WillReturnRows(rows)

			if tc.existingID > 0 {
				write := mock.ExpectExec("^" + regexp.QuoteMeta(`UPDATE "inference_arches" AS "inference_arch" SET patterns = 'new-pattern' WHERE (id = 7)`) + "$")
				if tc.writeErr != nil {
					write.WillReturnError(tc.writeErr)
				} else {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			} else {
				write := mock.ExpectQuery(`^INSERT INTO "inference_arches" .*VALUES \(DEFAULT, 'new-pattern', DEFAULT, DEFAULT\) RETURNING .*`)
				if tc.writeErr != nil {
					write.WillReturnError(tc.writeErr)
				} else {
					write.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
				}
			}
			if tc.writeErr == nil {
				mock.ExpectQuery(selectSQL).WillReturnRows(sqlmock.NewRows([]string{"id", "patterns"}).AddRow(7, "new-pattern"))
			}

			arch, err := store.UpdateInferenceArch(context.Background(), &types.CreateInferenceArchReq{Patterns: "new-pattern"})
			if tc.writeErr != nil {
				require.ErrorIs(t, err, tc.writeErr)
				require.Nil(t, arch)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 7, arch.ID)
			require.Equal(t, "new-pattern", arch.Patterns)
		})
	}
}
