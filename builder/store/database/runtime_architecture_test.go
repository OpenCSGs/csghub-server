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
)

// newRuntimeArchitectureMock creates an isolated Store using the shared Bun mock fixture.
func newRuntimeArchitectureMock(t *testing.T) (database.RuntimeArchitecturesStore, sqlmock.Sqlmock) {
	t.Helper()
	bunDB, mock := testutil.NewMockBunDB(t)
	return database.NewRuntimeArchitecturesStoreWithDB(&database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB}), mock
}

// TestRuntimeArchitecturesStore_AddAndListByRuntimeFrameworkID checks insert values and framework filtering.
func TestRuntimeArchitecturesStore_AddAndListByRuntimeFrameworkID(t *testing.T) {
	t.Parallel()
	store, mock := newRuntimeArchitectureMock(t)
	mock.ExpectQuery("^" + regexp.QuoteMeta(`INSERT INTO "runtime_architectures" ("id", "runtime_framework_id", "architecture_name", "model_name") VALUES (DEFAULT, 17, 'Qwen2ForCausalLM', DEFAULT) RETURNING "id", "model_name"`) + "$").
		WillReturnRows(sqlmock.NewRows([]string{"id", "model_name"}).AddRow(42, nil))
	err := store.Add(context.Background(), database.RuntimeArchitecture{RuntimeFrameworkID: 17, ArchitectureName: "Qwen2ForCausalLM"})
	require.NoError(t, err)

	mock.ExpectQuery(`^SELECT .* FROM "runtime_architectures" AS "runtime_architecture" ` + regexp.QuoteMeta(`WHERE (runtime_framework_id = 17)`) + `$`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "runtime_framework_id", "architecture_name"}).AddRow(42, 17, "Qwen2ForCausalLM"))
	architectures, err := store.ListByRuntimeFrameworkID(context.Background(), 17)
	require.NoError(t, err)
	require.Len(t, architectures, 1)
	require.Equal(t, int64(42), architectures[0].ID)
	require.Equal(t, int64(17), architectures[0].RuntimeFrameworkID)
	require.Equal(t, "Qwen2ForCausalLM", architectures[0].ArchitectureName)
}

// TestRuntimeArchitecturesStore_DeleteByRuntimeIDAndArchName verifies both delete predicates and errors.
func TestRuntimeArchitecturesStore_DeleteByRuntimeIDAndArchName(t *testing.T) {
	t.Parallel()
	for _, deleteErr := range []error{nil, errors.New("delete failed")} {
		name := "success"
		if deleteErr != nil {
			name = "error"
		}
		t.Run(name, func(t *testing.T) {
			store, mock := newRuntimeArchitectureMock(t)
			query := mock.ExpectExec("^" + regexp.QuoteMeta(`DELETE FROM "runtime_architectures" AS "runtime_architecture" WHERE (runtime_framework_id = 17 and architecture_name = 'Qwen2ForCausalLM')`) + "$")
			if deleteErr != nil {
				query.WillReturnError(deleteErr)
			} else {
				query.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err := store.DeleteByRuntimeIDAndArchName(context.Background(), 17, "Qwen2ForCausalLM")
			require.ErrorIs(t, err, deleteErr)
		})
	}
}

// TestRuntimeArchitecturesStore_FindByRuntimeIDAndArchName checks mapped rows, missing rows, and query errors.
func TestRuntimeArchitecturesStore_FindByRuntimeIDAndArchName(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("query failed")
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		err  error
	}{
		{name: "found", rows: sqlmock.NewRows([]string{"id", "runtime_framework_id", "architecture_name"}).AddRow(42, 17, "Qwen2ForCausalLM")},
		{name: "empty", rows: sqlmock.NewRows([]string{"id"})},
		{name: "error", err: queryErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := newRuntimeArchitectureMock(t)
			query := mock.ExpectQuery(`^SELECT .* FROM "runtime_architectures" AS "runtime_architecture" ` + regexp.QuoteMeta(`WHERE (runtime_framework_id = 17 and architecture_name = 'Qwen2ForCausalLM')`) + `$`)
			if tc.err != nil {
				query.WillReturnError(tc.err)
			} else {
				query.WillReturnRows(tc.rows)
			}
			arch, err := store.FindByRuntimeIDAndArchName(context.Background(), 17, "Qwen2ForCausalLM")
			require.ErrorIs(t, err, tc.err)
			if tc.name != "found" {
				require.Nil(t, arch)
				return
			}
			require.NotNil(t, arch)
			require.Equal(t, int64(42), arch.ID)
			require.Equal(t, int64(17), arch.RuntimeFrameworkID)
			require.Equal(t, "Qwen2ForCausalLM", arch.ArchitectureName)
		})
	}
}

// TestRuntimeArchitecturesStore_ListByRArchName verifies architecture filtering and list outcomes.
func TestRuntimeArchitecturesStore_ListByRArchName(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("query failed")
	for _, tc := range []struct {
		name  string
		empty bool
		err   error
	}{
		{name: "found"},
		{name: "empty", empty: true},
		{name: "error", err: queryErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := newRuntimeArchitectureMock(t)
			query := mock.ExpectQuery(`^SELECT .* FROM "runtime_architectures" AS "runtime_architecture" ` + regexp.QuoteMeta(`WHERE (architecture_name = 'Qwen2ForCausalLM')`) + `$`)
			if tc.err != nil {
				query.WillReturnError(tc.err)
			} else {
				rows := sqlmock.NewRows([]string{"id", "runtime_framework_id", "architecture_name"})
				if !tc.empty {
					rows.AddRow(42, 17, "Qwen2ForCausalLM")
				}
				query.WillReturnRows(rows)
			}
			architectures, err := store.ListByRArchName(context.Background(), "Qwen2ForCausalLM")
			require.ErrorIs(t, err, tc.err)
			if tc.err != nil || tc.empty {
				require.Empty(t, architectures)
				return
			}
			require.Len(t, architectures, 1)
			require.Equal(t, int64(17), architectures[0].RuntimeFrameworkID)
			require.Equal(t, "Qwen2ForCausalLM", architectures[0].ArchitectureName)
		})
	}
}

// TestRuntimeArchitecturesStore_ListByRArchNameAndModel verifies the architecture-set OR model predicate.
func TestRuntimeArchitecturesStore_ListByRArchNameAndModel(t *testing.T) {
	t.Parallel()
	store, mock := newRuntimeArchitectureMock(t)
	mock.ExpectQuery(`^SELECT .* FROM "runtime_architectures" AS "runtime_architecture" ` + regexp.QuoteMeta(`WHERE (architecture_name in ('Qwen2ForCausalLM', 'LlamaForCausalLM') or model_name='model1')`) + `$`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "architecture_name", "model_name"}).
			AddRow(1, "Qwen2ForCausalLM", "").AddRow(2, "OtherArchitecture", "model1"))

	architectures, err := store.ListByArchNameAndModel(context.Background(), []string{"Qwen2ForCausalLM", "LlamaForCausalLM"}, "model1")
	require.NoError(t, err)
	require.Len(t, architectures, 2)
	require.Equal(t, "Qwen2ForCausalLM", architectures[0].ArchitectureName)
	require.Equal(t, "model1", architectures[1].ModelName)
}

// TestRuntimeArchitecturesStore_ListByRArchFormateAndType verifies relation predicates and existence results.
func TestRuntimeArchitecturesStore_ListByRArchFormateAndType(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("query failed")
	for _, tc := range []struct {
		name  string
		found bool
		err   error
	}{
		{name: "found", found: true},
		{name: "empty"},
		{name: "error", err: queryErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := newRuntimeArchitectureMock(t)
			query := mock.ExpectQuery(`^SELECT .* FROM "runtime_architectures" AS "runtime_architecture" ` + regexp.QuoteMeta(`LEFT JOIN "runtime_frameworks" AS "runtime_framework" ON ("runtime_framework"."id" = "runtime_architecture"."runtime_framework_id") WHERE (architecture_name in ('Qwen2ForCausalLM') or model_name='model1') AND (model_format = 'safetensors') AND (type = 1)`) + `$`)
			if tc.err != nil {
				query.WillReturnError(tc.err)
			} else {
				rows := sqlmock.NewRows([]string{"id", "runtime_framework_id", "architecture_name"})
				if tc.found {
					rows.AddRow(42, 17, "Qwen2ForCausalLM")
				}
				query.WillReturnRows(rows)
			}
			found, err := store.CheckEngineByArchModelNameAndType(context.Background(), []string{"Qwen2ForCausalLM"}, "model1", "safetensors", 1)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.found, found)
		})
	}
}
