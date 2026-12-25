package database_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// TestSpaceResourceStore_CRUD checks resource writes, lookups, and deletion by primary key.
func TestSpaceResourceStore_CRUD(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewSpaceResourceStoreWithDB(db)
	ctx := context.Background()
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "space_resources"`,
		`VALUES (DEFAULT, 'r1', '{}', 'c1'`,
		`RETURNING "id", "scenarios", "created_at", "updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	got, err := store.Create(ctx, database.SpaceResource{Name: "r1", Resources: "{}", ClusterID: "c1"})
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "space_resources" AS "space_resource" WHERE ("space_resource"."id" = 7)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "cluster_id"}).AddRow(7, "r1", "c1"))
	got, err = store.FindByID(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, "c1", got.ClusterID)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "space_resources" AS "space_resource" WHERE (name = 'r1')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "cluster_id"}).AddRow(7, "r1", "c1"))
	got, err = store.FindByName(ctx, "r1")
	require.NoError(t, err)
	require.Equal(t, "r1", got.Name)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "space_resources" AS "space_resource"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id"}).AddRow(7, "c1"))
	rows, err := store.FindAll(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	got.Name = "r2"
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "space_resources" AS "space_resource" SET "name" = 'r2'`,
		`WHERE ("space_resource"."id" = 7)`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	got, err = store.Update(ctx, *got)
	require.NoError(t, err)
	require.Equal(t, "r2", got.Name)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "space_resources" AS "space_resource" WHERE ("space_resource"."id" = 7)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(ctx, *got))
}

// TestSpaceResourceStore_FindAllResourceTypes checks paginated resource decoding, duplicate types, and malformed/empty data.
func TestSpaceResourceStore_FindAllResourceTypes(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	scope := `FROM "space_resources" AS "space_resource" WHERE (cluster_id = 'c1')`
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		scope+` ORDER BY "name" asc LIMIT 100`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"resources"}).AddRow("{\"gpu\":{\"type\":\"A100\"},\"cpu\":{\"type\":\"Intel\"}}").AddRow("{\"npu\":{\"type\":\"Ascend\"},\"cpu\":{\"type\":\"Intel\"}}").AddRow("{\"gcu\":{\"type\":\"Enflame\"}}"))
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

	mock.ExpectQuery(mockSQLPattern("SELECT", scope+` ORDER BY "name" asc LIMIT 100 OFFSET 100`)).WillReturnRows(sqlmock.NewRows([]string{"resources"}))
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	got, err := database.NewSpaceResourceStoreWithDB(db).FindAllResourceTypes(context.Background(), "c1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"A100", "Intel", "Ascend", "Enflame"}, got)
}

// TestSpaceResourceStore_FindAllResourceTypes_Empty checks paginated resource decoding, duplicate types, and malformed/empty data.
func TestSpaceResourceStore_FindAllResourceTypes_Empty(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	scope := `FROM "space_resources" AS "space_resource" WHERE (cluster_id = 'c1')`
	mock.ExpectQuery(mockSQLPattern("SELECT", scope+` ORDER BY "name" asc LIMIT 100`)).WillReturnRows(sqlmock.NewRows([]string{"resources"}))
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	got, err := database.NewSpaceResourceStoreWithDB(db).FindAllResourceTypes(context.Background(), "c1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{}, got)
}

// TestSpaceResourceStore_FindAllResourceTypes_InvalidJSON checks paginated resource decoding, duplicate types, and malformed/empty data.
func TestSpaceResourceStore_FindAllResourceTypes_InvalidJSON(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	scope := `FROM "space_resources" AS "space_resource" WHERE (cluster_id = 'c1')`
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		scope+` ORDER BY "name" asc LIMIT 100`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"resources"}).AddRow("{invalid json}"))
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(mockSQLPattern("SELECT", scope+` ORDER BY "name" asc LIMIT 100 OFFSET 100`)).WillReturnRows(sqlmock.NewRows([]string{"resources"}))
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	got, err := database.NewSpaceResourceStoreWithDB(db).FindAllResourceTypes(context.Background(), "c1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{}, got)
}

// TestSpaceResourceStore_FindByGPU checks the JSON hardware-type predicate and maps matching resources.
func TestSpaceResourceStore_FindByGPU(t *testing.T) {
	t.Parallel()
	for _, hardware := range []string{"A10", "A100", "Intel", "missing"} {
		t.Run(hardware, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			rows := sqlmock.NewRows([]string{"id", "name", "cluster_id"})
			if hardware != "missing" {
				rows.AddRow(7, "r1", "c1")
			}
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "space_resources" AS "space_resource" WHERE (EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE value->>'type' = '`+hardware+`'))`,
			)).
				WillReturnRows(rows)
			got, err := database.NewSpaceResourceStoreWithDB(db).FindByHardwareType(context.Background(), hardware)
			require.NoError(t, err)
			if hardware == "missing" {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			require.Equal(t, "c1", got[0].ClusterID)
		})
	}
}

// TestSpaceResourceStore_Filter checks each optional resource filter and the count/pagination contract.
func TestSpaceResourceStore_Filter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		filter types.SpaceResourceFilter
		where  string
	}{
		{"all", types.SpaceResourceFilter{}, ""},
		{"cluster", types.SpaceResourceFilter{ClusterID: "c1"}, ` WHERE (cluster_id = 'c1')`},
		{"hardware", types.SpaceResourceFilter{HardwareType: "A100"}, ` WHERE (EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE value->>'type' = 'A100'))`},
		{"resource", types.SpaceResourceFilter{ResourceType: "gpu"}, ` WHERE (EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE key = 'gpu'))`},
		{"combined", types.SpaceResourceFilter{ClusterID: "c1", HardwareType: "A100", ResourceType: "gpu"}, ` WHERE (cluster_id = 'c1') AND (EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE value->>'type' = 'A100')) AND (EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE key = 'gpu'))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			scope := `FROM "space_resources" AS "space_resource"` + tc.where
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				scope+` ORDER BY "name" asc LIMIT 2 OFFSET 2`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(7, "r1"))
			mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			got, total, err := database.NewSpaceResourceStoreWithDB(db).Index(context.Background(), tc.filter, 2, 2)
			require.NoError(t, err)
			require.Equal(t, 3, total)
			require.Len(t, got, 1)
			require.Equal(t, "r1", got[0].Name)
		})
	}
}

func expectProfileLock(mock sqlmock.Sqlmock, mask types.ScenarioType) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .*space_resources.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "resources", "scenarios"}).AddRow(5, "c", "original", int64(mask)))
}

func TestSpaceResourceReservation(t *testing.T) {
	db, m := newMockStoreDB(t)
	ctx := t.Context()
	store := database.NewSpaceResourceStoreWithDB(db)
	row := types.ActorResourceSnapshot{ID: 5, ClusterID: "c", Scenarios: int64(types.ScenarioSubstrateActor), Resources: "stale"}
	expectProfileLock(m, types.ScenarioSubstrateActor)
	m.ExpectRollback()
	_, _, err := store.ReserveActorResource(ctx, row)
	require.ErrorIs(t, err, errorx.ErrBadRequest)
	row.Resources = "original"
	expectProfileLock(m, types.ScenarioSubstrateActor)
	m.ExpectExec("DELETE FROM actor_resource_reservations WHERE resource_id").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec("INSERT INTO actor_resource_reservations").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	_, release, err := store.ReserveActorResource(ctx, row)
	require.NoError(t, err)
	m.ExpectExec("DELETE FROM actor_resource_reservations WHERE token").WillReturnResult(sqlmock.NewResult(0, 1))
	release(true)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestSpaceResourceActorReferences(t *testing.T) {
	db, mock := newMockStoreDB(t)
	store := database.NewSpaceResourceStoreWithDB(db)
	for _, mask := range []types.ScenarioType{types.ScenarioSubstrateActor, types.ScenarioSubstrateActor | types.ScenarioSandbox} {
		for _, n := range []int64{0, 1} {
			row := database.SpaceResource{ID: 5, ClusterID: "c", Scenarios: int64(mask), Resources: "{}"}
			for _, verb := range []string{"UPDATE", "DELETE"} {
				expectProfileLock(mock, mask)
				mock.ExpectExec(verb + " .*NOT EXISTS .*agent_substrate_actors .*NOT EXISTS .*account_prices.*NOT EXISTS .*actor_resource_reservations").WillReturnResult(sqlmock.NewResult(0, n))
				var want error
				if n == 0 {
					mock.ExpectRollback()
					want = database.ErrActorResourceReferenced
				} else {
					mock.ExpectCommit()
				}
				var err error
				if verb == "UPDATE" {
					_, err = store.Update(t.Context(), row)
				} else {
					err = store.Delete(t.Context(), row)
				}
				require.ErrorIs(t, err, want)
			}
		}
	}
	row := database.SpaceResource{ID: 5, Scenarios: int64(types.ScenarioSubstrateActor)}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .*space_resources.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	require.ErrorIs(t, store.Delete(t.Context(), row), sql.ErrNoRows)
	wildcard := database.SpaceResource{ID: 5, Scenarios: int64(types.ScenarioAll)}
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "space_resources" AS "space_resource" WHERE ("space_resource"."id" = 5)`)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(context.Background(), wildcard))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestActorResourceRestartLease(t *testing.T) {
	db, m := newMockStoreDB(t)
	claim := "INSERT INTO actor_restart_leases .*ON CONFLICT .*DO UPDATE.*WHERE actor_restart_leases.expires_at <= clock_timestamp"
	m.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, 1))
	work, release, err := database.AcquireActorRestartWithDB(t.Context(), db, 7)
	require.NoError(t, err)
	m.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, 0))
	_, _, err = database.AcquireActorRestartWithDB(t.Context(), db, 7)
	require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)
	m.ExpectExec("DELETE FROM actor_restart_leases WHERE instance_id = 7 AND token = '[0-9a-f-]+'").WillReturnResult(sqlmock.NewResult(0, 0))
	release()
	require.ErrorIs(t, work.Err(), context.Canceled)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestActorResourceQueuedRestart(t *testing.T) {
	db, m := newMockStoreDB(t)
	store := database.NewSpaceResourceStoreWithDB(db)
	row := database.SpaceResource{ID: 5, ClusterID: "c", Resources: "changed", Scenarios: int64(types.ScenarioSubstrateActor)}
	// While dispatch is paused only the committed operation protects the target.
	for _, affected := range []int64{0, 1} {
		for _, verb := range []string{"UPDATE", "DELETE"} {
			expectProfileLock(m, types.ScenarioSubstrateActor)
			m.ExpectExec(verb + " .*NOT EXISTS .*agent_allocation_operations.*operation_type = 'restart'.*status IN .*'pending'.*'dispatching'.*'dispatched'.*'running'.*payload->>'resource_id' = '5'").WillReturnResult(sqlmock.NewResult(0, affected))
			if affected == 0 {
				m.ExpectRollback()
			} else {
				m.ExpectCommit()
			}
			var err error
			if verb == "UPDATE" {
				_, err = store.Update(t.Context(), row)
			} else {
				err = store.Delete(t.Context(), row)
			}
			if affected == 0 {
				require.ErrorIs(t, err, database.ErrActorResourceReferenced)
			} else {
				require.NoError(t, err)
			}
		}
	}
	require.NoError(t, m.ExpectationsWereMet())
}
