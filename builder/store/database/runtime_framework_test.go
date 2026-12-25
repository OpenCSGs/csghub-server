package database_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// TestRuntimeFrameworksStore_AddAndUpdateAndList checks generated IDs, updates, and deployment-type filtering.
func TestRuntimeFrameworksStore_AddAndUpdateAndList(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRuntimeFrameworksStoreWithDB(db)
	ctx := context.Background()
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "runtime_frameworks"`,
		`VALUES (DEFAULT, 'vllm'`,
		`RETURNING "id", "engine_args", "model_format", "tool_call_parsers", "created_at", "updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	got, err := store.Add(ctx, database.RuntimeFramework{FrameName: "vllm", Type: 1})
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	got.Type = 2
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "runtime_frameworks" AS "runtime_framework" SET`,
		`"frame_name" = 'vllm'`,
		`"type" = 2`,
		`WHERE ("runtime_framework"."id" = 7)`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	got, err = store.Update(ctx, *got)
	require.NoError(t, err)
	require.Equal(t, 2, got.Type)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "runtime_frameworks" AS "runtime_framework" WHERE (type = 2)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name", "type"}).AddRow(7, "vllm", 2))
	rows, err := store.List(ctx, 2)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 2, rows[0].Type)
}

// TestRuntimeFrameworksStore_FindByIDAndDelete checks primary-key lookup, deletion, and missing results.
func TestRuntimeFrameworksStore_FindByIDAndDelete(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRuntimeFrameworksStoreWithDB(db)
	ctx := context.Background()
	lookup := mockSQLPattern("SELECT", `FROM "runtime_frameworks" AS "runtime_framework" WHERE ("runtime_framework"."id" = 7)`)
	mock.ExpectQuery(lookup).WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name"}).AddRow(7, "vllm"))
	got, err := store.FindByID(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, "vllm", got.FrameName)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "runtime_frameworks" AS "runtime_framework" WHERE ("runtime_framework"."id" = 7)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(ctx, *got))
	mock.ExpectQuery(lookup).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	_, err = store.FindByID(ctx, 7)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// TestRuntimeFrameworksStore_FindEnabledByID checks lookup predicates and missing-row errors.
func TestRuntimeFrameworksStore_FindEnabledByID(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		store := database.NewRuntimeFrameworksStoreWithDB(db)
		ctx := context.Background()
		rows := sqlmock.NewRows([]string{"id", "frame_name", "enabled", "compute_type", "frame_image"})
		if found {
			rows.AddRow(7, "vllm", 1, "gpu", "vllm:1")
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "runtime_frameworks" AS "runtime_framework" WHERE (enabled = 1) AND ("runtime_framework"."id" = 7)`,
		)).
			WillReturnRows(rows)
		got, err := store.FindEnabledByID(ctx, 7)
		if !found {
			require.ErrorIs(t, err, sql.ErrNoRows)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "vllm", got.FrameName)
		require.Equal(t, int64(1), got.Enabled)
		require.Equal(t, "gpu", got.ComputeType)
	}
}

// TestRuntimeFrameworksStore_FindEnabledByName checks lookup predicates and missing-row errors.
func TestRuntimeFrameworksStore_FindEnabledByName(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		store := database.NewRuntimeFrameworksStoreWithDB(db)
		ctx := context.Background()
		rows := sqlmock.NewRows([]string{"id", "frame_name", "enabled", "compute_type", "frame_image"})
		if found {
			rows.AddRow(7, "vllm", 1, "gpu", "vllm:1")
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "runtime_frameworks" AS "runtime_framework" WHERE (LOWER(frame_name) = LOWER('VLLM')) AND (enabled = 1)`,
		)).
			WillReturnRows(rows)
		got, err := store.FindEnabledByName(ctx, "VLLM")
		if !found {
			require.ErrorIs(t, err, sql.ErrNoRows)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "vllm", got.FrameName)
		require.Equal(t, int64(1), got.Enabled)
		require.Equal(t, "gpu", got.ComputeType)
	}
}

// TestRuntimeFrameworksStore_FindByFrameName checks that every image sharing
// the engine name is returned.
func TestRuntimeFrameworksStore_FindByFrameName(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRuntimeFrameworksStoreWithDB(db)
	ctx := context.Background()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "runtime_frameworks" AS "runtime_framework" WHERE (frame_name = 'vllm')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name", "frame_version", "compute_type"}).
			AddRow(1, "vllm", "v0.32.0", "gpu").
			AddRow(2, "vllm", "v0.24.0", "gpu"))
	rows, err := store.FindByFrameName(ctx, "vllm")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "vllm", rows[0].FrameName)
	require.Equal(t, "v0.32.0", rows[0].FrameVersion)
}

// TestRuntimeFrameworksStore_FindByNameAndComputeType checks lookup predicates and missing-row errors.
func TestRuntimeFrameworksStore_FindByNameAndComputeType(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		store := database.NewRuntimeFrameworksStoreWithDB(db)
		ctx := context.Background()
		rows := sqlmock.NewRows([]string{"id", "frame_name", "enabled", "compute_type", "frame_image"})
		if found {
			rows.AddRow(7, "vllm", 1, "gpu", "vllm:1")
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "runtime_frameworks" AS "runtime_framework" WHERE (compute_type = 'gpu') AND (frame_image = 'vllm:1')`,
		)).
			WillReturnRows(rows)
		got, err := store.FindByFrameImageAndComputeType(ctx, "vllm:1", "gpu")
		if !found {
			require.ErrorIs(t, err, sql.ErrNoRows)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "vllm", got.FrameName)
		require.Equal(t, int64(1), got.Enabled)
		require.Equal(t, "gpu", got.ComputeType)
	}
}

// TestRuntimeFrameworksStore_ListAll checks list predicates, mapping, and query errors.
func TestRuntimeFrameworksStore_ListAll(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "runtime_frameworks" AS "runtime_framework"`))
		if fail {
			query.WillReturnError(errors.New("read failed"))
		} else {
			query.WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name"}).AddRow(7, "vllm").AddRow(8, "laya"))
		}
		got, err := database.NewRuntimeFrameworksStoreWithDB(db).ListAll(context.Background())
		if fail {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, int64(8), got[1].ID)
	}
}

// TestRuntimeFrameworksStore_ListByIDs checks list predicates, mapping, and query errors.
func TestRuntimeFrameworksStore_ListByIDs(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "runtime_frameworks" AS "runtime_framework" WHERE (id in (7, 8))`))
		if fail {
			query.WillReturnError(errors.New("read failed"))
		} else {
			query.WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name"}).AddRow(7, "vllm").AddRow(8, "laya"))
		}
		got, err := database.NewRuntimeFrameworksStoreWithDB(db).ListByIDs(context.Background(), []int64{7, 8})
		if fail {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, int64(8), got[1].ID)
	}
}

// TestRuntimeFrameworksStore_FindSpaceSupportedCUDAVersionsz checks numeric version ordering and both empty and populated driver filters.
func TestRuntimeFrameworksStore_FindSpaceSupportedCUDAVersionsz(t *testing.T) {
	t.Parallel()
	for _, driver := range []string{"", "12.1"} {
		t.Run(driver, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "runtime_frameworks" AS "runtime_framework" WHERE (frame_name = 'space') AND (driver_version = '`+driver+`') ORDER BY (string_to_array(frame_version, '.')::int[]) DESC LIMIT 1`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"frame_version", "driver_version"}).AddRow("1.10.1", driver))
			got, err := database.NewRuntimeFrameworksStoreWithDB(db).FindSpaceLatestVersion(context.Background(), "space", driver)
			require.NoError(t, err)
			require.Equal(t, "1.10.1", got.FrameVersion)
			require.Equal(t, driver, got.DriverVersion)
		})
	}
}

// TestRuntimeFrameworksStore_FindByFrameNameAndDriverVersion checks all lookup keys, latest-row ordering, and missing results.
func TestRuntimeFrameworksStore_FindByFrameNameAndDriverVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, version, driver string
		found                 bool
	}{{"space", "1.0.0", "12.1", true}, {"space", "1.0.0", "", true}, {"space", "3.0.0", "12.1", false}, {"space", "1.0.0", "13.0", false}, {"missing", "1.0.0", "12.1", false}, {"space", "2.0.0", "12.1", true}, {"other", "1.0.0", "12.1", true}} {
		t.Run(tc.name+"/"+tc.version+"/"+tc.driver, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			rows := sqlmock.NewRows([]string{"frame_name", "frame_version", "driver_version"})
			if tc.found {
				rows.AddRow(tc.name, tc.version, tc.driver)
			}
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "runtime_frameworks" AS "runtime_framework" WHERE (frame_name = '`+tc.name+`') AND (frame_version = '`+tc.version+`') AND (driver_version = '`+tc.driver+`') ORDER BY "created_at" DESC LIMIT 1`,
			)).
				WillReturnRows(rows)
			got, err := database.NewRuntimeFrameworksStoreWithDB(db).FindByFrameNameAndDriverVersion(context.Background(), tc.name, tc.version, tc.driver)
			require.NoError(t, err)
			if !tc.found {
				require.Nil(t, got)
				return
			}
			require.Equal(t, tc.name, got.FrameName)
			require.Equal(t, tc.version, got.FrameVersion)
			require.Equal(t, tc.driver, got.DriverVersion)
		})
	}
}

// TestRuntimeFrameworksStore_FindSpaceSupportedCUDAVersions checks the latest-version lookup and subsequent compute-type-scoped list.
func TestRuntimeFrameworksStore_FindSpaceSupportedCUDAVersions(t *testing.T) {
	t.Parallel()
	for _, compute := range []string{"gpu", "cpu", "npu"} {
		t.Run(compute, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			latest := sqlmock.NewRows([]string{"frame_version"})
			if compute != "npu" {
				latest.AddRow("2.0.0")
			}
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "runtime_frameworks" AS "runtime_framework" WHERE (frame_name = 'space') AND (compute_type = '`+compute+`') ORDER BY (string_to_array(frame_version, '.')::int[]) DESC LIMIT 1`,
			)).
				WillReturnRows(latest)
			drivers := []string{""}
			if compute == "gpu" {
				drivers = []string{"11.8", "12.1", "12.2"}
			}
			if compute != "npu" {
				rows := sqlmock.NewRows([]string{"frame_name", "frame_version", "compute_type", "driver_version"})
				for _, driver := range drivers {
					rows.AddRow("space", "2.0.0", compute, driver)
				}
				mock.ExpectQuery(mockSQLPattern(
					"SELECT",
					`FROM "runtime_frameworks" AS "runtime_framework" WHERE (frame_name = 'space') AND (frame_version = '2.0.0') AND (compute_type = '`+compute+`')`,
				)).
					WillReturnRows(rows)
			}
			got, err := database.NewRuntimeFrameworksStoreWithDB(db).FindSpaceSupportedCUDAVersions(context.Background(), compute)
			require.NoError(t, err)
			if compute == "npu" {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, len(drivers))
			for i, row := range got {
				require.Equal(t, drivers[i], row.DriverVersion)
				require.Equal(t, compute, row.ComputeType)
				require.Equal(t, "2.0.0", row.FrameVersion)
			}
		})
	}
}

// TestRuntimeFrameworksStore_ListByArchsNameAndType_DeduplicatesByFrameworkID checks architecture predicates and deduplicates repeated database rows in Go.
func TestRuntimeFrameworksStore_ListByArchsNameAndType_DeduplicatesByFrameworkID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT DISTINCT ON (runtime_framework.id)`,
		`FROM "runtime_architectures" AS "runtime_architecture" LEFT JOIN "runtime_frameworks" AS "runtime_framework"`,
		`WHERE (architecture_name in ('LayaTypedDecisions') or model_name='laya') AND (model_format = 'safetensors') AND (type = 1) ORDER BY runtime_framework.id DESC`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "frame_name"}).AddRow(7, "laya").AddRow(7, "laya").AddRow(6, "other"))
	got, err := database.NewRuntimeFrameworksStoreWithDB(db).ListByArchsNameAndType(context.Background(), "laya", "safetensors", []string{"LayaTypedDecisions"}, 1)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, int64(7), got[0].ID)
	require.Equal(t, "laya", got[0].FrameName)
	require.Equal(t, int64(6), got[1].ID)
}

func TestRuntimeFrameworksStore_RemoveRuntimeFrameworkAndArch(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRuntimeFramework)

	ctx := context.TODO()

	rfStore := database.NewRuntimeFrameworksStoreWithDB(db)
	raStore := database.NewRuntimeArchitecturesStoreWithDB(db)

	// Add a runtime framework
	rf, err := rfStore.Add(ctx, database.RuntimeFramework{
		ID:           1,
		FrameName:    "test-framework",
		Type:         1,
		Enabled:      1,
		FrameVersion: "1.0.0",
	})
	require.Nil(t, err)

	// Add runtime architectures associated with the framework
	err = raStore.Add(ctx, database.RuntimeArchitecture{
		RuntimeFrameworkID: rf.ID,
		ArchitectureName:   "x86_64",
		ModelName:          "test-model-1",
	})
	require.Nil(t, err)

	err = raStore.Add(ctx, database.RuntimeArchitecture{
		RuntimeFrameworkID: rf.ID,
		ArchitectureName:   "arm64",
		ModelName:          "test-model-2",
	})
	require.Nil(t, err)

	// Verify that the runtime framework and architectures exist
	foundRf, err := rfStore.FindByID(ctx, rf.ID)
	require.Nil(t, err)
	require.Equal(t, "test-framework", foundRf.FrameName)

	archs, err := raStore.ListByRuntimeFrameworkID(ctx, rf.ID)
	require.Nil(t, err)
	require.Equal(t, 2, len(archs))

	// Remove the runtime framework and its architectures
	err = rfStore.RemoveRuntimeFrameworkAndArch(ctx, 1)
	require.Nil(t, err)

	// Verify that the runtime framework is deleted
	_, err = rfStore.FindByID(ctx, rf.ID)
	require.Equal(t, sql.ErrNoRows, err)

	// Verify that the associated architectures are deleted
	archs, err = raStore.ListByRuntimeFrameworkID(ctx, rf.ID)
	require.Nil(t, err)
	require.Equal(t, 0, len(archs))
}

// sqlFixturesRuntimeFramework shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRuntimeFramework = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectRuntimeFrameworks_142f3f0":    `SELECT "runtime_framework"."id", "runtime_framework"."frame_name", "runtime_framework"."frame_version", "runtime_framework"."frame_image", "runtime_framework"."compute_type", "runtime_framework"."driver_version", "runtime_framework"."description", "runtime_framework"."enabled", "runtime_framework"."container_port", "runtime_framework"."type", "runtime_framework"."engine_args", "runtime_framework"."model_format", "runtime_framework"."tool_call_parsers", "runtime_framework"."created_at", "runtime_framework"."updated_at" FROM "runtime_frameworks" AS "runtime_framework" WHERE ("runtime_framework"."id" = 1)`,
		"selectRuntimeArchitectures_598424d": `SELECT "runtime_architecture"."id", "runtime_architecture"."runtime_framework_id", "runtime_architecture"."architecture_name", "runtime_architecture"."model_name" FROM "runtime_architectures" AS "runtime_architecture" WHERE (runtime_framework_id = 1)`,
	},
	Columns: map[string][]string{
		"runtimeFrameworksFields_ef346cf": {"id", "frame_name", "frame_version", "frame_image", "compute_type", "driver_version", "description", "enabled", "container_port", "type", "engine_args", "model_format", "tool_call_parsers", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestRuntimeFrameworksStore_RemoveRuntimeFrameworkAndArch": {
			"default": `[
{"sql":"INSERT INTO \"runtime_frameworks\" (\"id\", \"frame_name\", \"frame_version\", \"frame_image\", \"compute_type\", \"driver_version\", \"description\", \"enabled\", \"container_port\", \"type\", \"engine_args\", \"model_format\", \"tool_call_parsers\", \"created_at\", \"updated_at\") VALUES (1, 'test-framework', '1.0.0', '', '', '', '', 1, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"engine_args\", \"model_format\", \"tool_call_parsers\", \"created_at\", \"updated_at\"","columns":["engine_args","model_format","tool_call_parsers","created_at","updated_at"],"rows":[[null,null,null,{"time":"2026-11-04T17:38:19.292809Z"},{"time":"2026-11-04T17:38:19.292809Z"}]]},
{"sql":"INSERT INTO \"runtime_architectures\" (\"id\", \"runtime_framework_id\", \"architecture_name\", \"model_name\") VALUES (DEFAULT, 1, 'x86_64', 'test-model-1') RETURNING \"id\"","columns":["id"],"rows":[[1]]},
{"sql":"INSERT INTO \"runtime_architectures\" (\"id\", \"runtime_framework_id\", \"architecture_name\", \"model_name\") VALUES (DEFAULT, 1, 'arm64', 'test-model-2') RETURNING \"id\"","columns":["id"],"rows":[[2]]},
{"rows":[[1,"test-framework","1.0.0","","","","",1,0,1,null,null,null,{"time":"2026-11-04T17:38:19.292809Z"},{"time":"2026-11-04T17:38:19.292809Z"}]],"sql_ref":"selectRuntimeFrameworks_142f3f0","columns_ref":"runtimeFrameworksFields_ef346cf"},
{"columns":["id","runtime_framework_id","architecture_name","model_name"],"sql_ref":"selectRuntimeArchitectures_598424d","rows":[
  [1,1,"x86_64","test-model-1"],
  [2,1,"arm64","test-model-2"]
]},
{"tx":"begin"},
{"sql":"DELETE FROM \"runtime_architectures\" AS \"runtime_architecture\" WHERE (runtime_framework_id = 1)","affected":2},
{"sql":"DELETE FROM \"runtime_frameworks\" AS \"runtime_framework\" WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql_ref":"selectRuntimeFrameworks_142f3f0","columns_ref":"runtimeFrameworksFields_ef346cf"},
{"columns":["id","runtime_framework_id","architecture_name","model_name"],"sql_ref":"selectRuntimeArchitectures_598424d"}
]`,
		},
	},
})
