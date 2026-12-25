package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

func TestClusterWorkflowPriorityStore_ListByCluster(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	rows := sqlmock.NewRows([]string{"id", "cluster_id", "level_name", "priority_value", "sort_order"}).
		AddRow(2, "c1", "high", 100, 0).
		AddRow(1, "c1", "low", 10, 1)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
		`WHERE (cluster_id = 'c1')`,
		`ORDER BY "sort_order" ASC, "priority_value" DESC`,
	)).WillReturnRows(rows)

	tiers, err := database.NewClusterWorkflowPriorityStoreWithDB(db).ListByCluster(context.Background(), "c1")
	require.NoError(t, err)
	require.Len(t, tiers, 2)
	require.Equal(t, "high", tiers[0].LevelName)
	require.Equal(t, int32(100), tiers[0].PriorityValue)
	require.Equal(t, "low", tiers[1].LevelName)
}

func TestClusterWorkflowPriorityStore_FindByClusterAndID(t *testing.T) {
	t.Parallel()
	t.Run("found", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "cluster_id", "level_name", "priority_value", "sort_order"}).
			AddRow(3, "c1", "medium", 50, 2)
		mock.ExpectQuery(mockSQLPattern(
			`SELECT`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (cluster_id = 'c1') AND (id = 3)`,
		)).WillReturnRows(rows)
		tier, err := database.NewClusterWorkflowPriorityStoreWithDB(db).FindByClusterAndID(context.Background(), "c1", 3)
		require.NoError(t, err)
		require.Equal(t, int64(3), tier.ID)
		require.Equal(t, int32(50), tier.PriorityValue)
	})

	// A tier of another cluster must not be reachable by id.
	t.Run("missing", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`SELECT`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (cluster_id = 'c1') AND (id = 4)`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		tier, err := database.NewClusterWorkflowPriorityStoreWithDB(db).FindByClusterAndID(context.Background(), "c1", 4)
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
		require.Nil(t, tier)
	})
}

func TestClusterWorkflowPriorityStore_FindByID(t *testing.T) {
	t.Parallel()
	t.Run("found", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "cluster_id", "level_name", "priority_value", "sort_order"}).
			AddRow(3, "c1", "medium", 50, 2)
		mock.ExpectQuery(mockSQLPattern(
			`SELECT`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (id = 3)`,
		)).WillReturnRows(rows)
		tier, err := database.NewClusterWorkflowPriorityStoreWithDB(db).FindByID(context.Background(), 3)
		require.NoError(t, err)
		require.Equal(t, int64(3), tier.ID)
		require.Equal(t, "c1", tier.ClusterID)
	})

	t.Run("missing", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`SELECT`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (id = 4)`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		tier, err := database.NewClusterWorkflowPriorityStoreWithDB(db).FindByID(context.Background(), 4)
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
		require.Nil(t, tier)
	})
}

func TestClusterWorkflowPriorityStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "cluster_workflow_priorities"`,
		`VALUES`,
		`RETURNING "id", "created_at", "updated_at"`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(9, nil, nil))

	tier := &database.ClusterWorkflowPriority{
		ClusterID:     "c1",
		LevelName:     "high",
		PriorityValue: 100,
		SortOrder:     1,
	}
	require.NoError(t, database.NewClusterWorkflowPriorityStoreWithDB(db).Create(context.Background(), tier))
	require.Equal(t, int64(9), tier.ID)
}

func TestClusterWorkflowPriorityStore_Update(t *testing.T) {
	t.Parallel()
	t.Run("changed", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "cluster_workflow_priorities" AS "cluster_workflow_priority" SET`,
			`"level_name" = 'urgent'`,
			`"priority_value" = 200`,
			`WHERE (id = 5) AND (cluster_id = 'c1')`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		tier := &database.ClusterWorkflowPriority{ID: 5, ClusterID: "c1", LevelName: "urgent", PriorityValue: 200}
		require.NoError(t, database.NewClusterWorkflowPriorityStoreWithDB(db).Update(context.Background(), tier))
	})

	t.Run("deleted meanwhile", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "cluster_workflow_priorities" AS "cluster_workflow_priority" SET`,
			`WHERE (id = 6) AND (cluster_id = 'c1')`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		tier := &database.ClusterWorkflowPriority{ID: 6, ClusterID: "c1", LevelName: "gone"}
		err := database.NewClusterWorkflowPriorityStoreWithDB(db).Update(context.Background(), tier)
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	})
}

func TestClusterWorkflowPriorityStore_Delete(t *testing.T) {
	t.Parallel()
	t.Run("removed", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "cluster_workflow_priorities"`,
			`WHERE (id = 7) AND (cluster_id = 'c1')`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, database.NewClusterWorkflowPriorityStoreWithDB(db).Delete(context.Background(), "c1", 7))
	})

	t.Run("removed elsewhere", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "cluster_workflow_priorities"`,
			`WHERE (id = 8) AND (cluster_id = 'c1')`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		err := database.NewClusterWorkflowPriorityStoreWithDB(db).Delete(context.Background(), "c1", 8)
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	})
}

// The tier row lock is what serializes a tier delete with a priority write, so
// both must take it.
func TestClusterWorkflowPriorityStore_DeleteIfUnused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("locks the tier, then deletes when unused", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (cluster_id = 'c1') AND (id = 11)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(11, "c1", 100))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
			`WHERE (cluster_id = 'c1') AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "cluster_workflow_priorities"`,
			`WHERE (id = 11)`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, database.NewClusterWorkflowPriorityStoreWithDB(db).
			DeleteIfUnused(ctx, "c1", 11, nil))
	})

	t.Run("refuses while the value is used", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(11, "c1", 100))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
			`AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectRollback()

		err := database.NewClusterWorkflowPriorityStoreWithDB(db).DeleteIfUnused(ctx, "c1", 11, nil)
		require.ErrorIs(t, err, errorx.ErrJobPriorityTierInUse)
	})

	t.Run("runs the verification inside the lock and deletes when it passes", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (cluster_id = 'c1') AND (id = 11)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(11, "c1", 100))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
			`AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "cluster_workflow_priorities"`,
			`WHERE (id = 11)`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		var seen int32
		err := database.NewClusterWorkflowPriorityStoreWithDB(db).DeleteIfUnused(ctx, "c1", 11,
			func(_ context.Context, value int32) error {
				seen = value
				return nil
			})
		require.NoError(t, err)
		require.Equal(t, int32(100), seen)
	})

	t.Run("skips the delete when the verification refuses", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (cluster_id = 'c1') AND (id = 11)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(11, "c1", 100))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
			`AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectRollback()

		err := database.NewClusterWorkflowPriorityStoreWithDB(db).DeleteIfUnused(ctx, "c1", 11,
			func(context.Context, int32) error { return errorx.ErrJobPriorityTierInUse })
		require.ErrorIs(t, err, errorx.ErrJobPriorityTierInUse)
	})

	t.Run("uses the value read under the lock", func(t *testing.T) {
		// An administrator can change the tier value before this delete gets
		// the row lock, so the count and the Argo check must use the locked
		// value rather than one read before the lock.
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`WHERE (cluster_id = 'c1') AND (id = 11)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(11, "c1", 200))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
			`WHERE (cluster_id = 'c1') AND (((priority = 200 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 200)))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "cluster_workflow_priorities"`,
			`WHERE (id = 11)`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		var seen int32
		err := database.NewClusterWorkflowPriorityStoreWithDB(db).DeleteIfUnused(ctx, "c1", 11,
			func(_ context.Context, value int32) error {
				seen = value
				return nil
			})
		require.NoError(t, err)
		require.Equal(t, int32(200), seen)
	})

	t.Run("reports a tier that is already gone", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		err := database.NewClusterWorkflowPriorityStoreWithDB(db).DeleteIfUnused(ctx, "c1", 11, nil)
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	})
}
