package database_test

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

func TestArgoWorkFlowStore_UpdatePriority(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 100`,
		`WHERE (id = 5) AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, database.NewArgoWorkFlowStoreWithDB(db).UpdatePriority(context.Background(), 5, 100))
}

// A deleted workflow is reported as not found so the caller can stop early.
func TestArgoWorkFlowStore_UpdatePriorityMissing(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 100`,
		`WHERE (id = 6) AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))

	err := database.NewArgoWorkFlowStoreWithDB(db).UpdatePriority(context.Background(), 6, 100)
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
}

// A rejected change reverts only its own write. A later change that stored the
// same value again must keep its result, so the revert is bound to the change
// id as well as the value.
func TestArgoWorkFlowStore_RevertPriorityIfOwned(t *testing.T) {
	t.Parallel()

	t.Run("reverts while this change still owns the row", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 30`,
			`WHERE (id = 9 AND priority = 50) AND (EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.change_id = 'chg-1' AND reservation.priority_value = 50 AND reservation.is_current))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))

		reverted, err := database.NewArgoWorkFlowStoreWithDB(db).RevertPriorityIfOwned(context.Background(), 9, "chg-1", 50, 30)
		require.NoError(t, err)
		require.True(t, reverted)
	})

	t.Run("leaves a later same-value change alone", func(t *testing.T) {
		// Another change moved 50 -> 60 -> 50 after this one reserved 50. The
		// value matches but its reservation is no longer current, so no row is
		// affected and the revert is reported as skipped.
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 30`,
			`WHERE (id = 9 AND priority = 50) AND (EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.change_id = 'chg-1' AND reservation.priority_value = 50 AND reservation.is_current))`,
			`AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))

		reverted, err := database.NewArgoWorkFlowStoreWithDB(db).RevertPriorityIfOwned(context.Background(), 9, "chg-1", 50, 30)
		require.NoError(t, err)
		require.False(t, reverted)
	})
}

func TestArgoWorkFlowStore_CountUnfinishedByPriority(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1') AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

	count, err := database.NewArgoWorkFlowStoreWithDB(db).CountUnfinishedByPriority(context.Background(), "c1", 100)
	require.NoError(t, err)
	require.Equal(t, 3, count)
}

func TestArgoWorkFlowStore_CountQueueAhead(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT COUNT(*) FROM argo_workflows a`,
		`JOIN argo_workflows w ON w.id = 9`,
		`AND a.status = 'Pending'`,
		`AND a.reason LIKE '%lock. Lock status: %'`,
		`AND a.deleted_at IS NULL`,
		`(a.priority > w.priority OR (a.priority = w.priority AND a.submit_time < w.submit_time))`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))

	ahead, err := database.NewArgoWorkFlowStoreWithDB(db).CountQueueAhead(context.Background(), 9)
	require.NoError(t, err)
	require.Equal(t, 4, ahead)
}

func TestArgoWorkFlowStore_PrioritiesByIDs(t *testing.T) {
	t.Parallel()
	t.Run("empty input skips the query", func(t *testing.T) {
		db, _ := newMockStoreDB(t)
		priorities, err := database.NewArgoWorkFlowStoreWithDB(db).PrioritiesByIDs(context.Background(), nil)
		require.NoError(t, err)
		require.Empty(t, priorities)
	})

	t.Run("returns stored values", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`SELECT id, priority FROM argo_workflows`,
			`WHERE (id IN (1, 2, 3))`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "priority"}).
			AddRow(1, 100).
			AddRow(2, 0).
			AddRow(3, 50))

		priorities, err := database.NewArgoWorkFlowStoreWithDB(db).PrioritiesByIDs(context.Background(), []int64{1, 2, 3})
		require.NoError(t, err)
		require.Equal(t, map[int64]int32{1: 100, 2: 0, 3: 50}, priorities)
	})
}

func TestArgoWorkFlowStore_CountPendingAndRunning(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT status, COUNT(*) AS count FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1')`,
		`AND (status IN ('Pending', 'Running'))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
		`GROUP BY "status"`,
	)).WillReturnRows(sqlmock.NewRows([]string{"status", "count"}).
		AddRow("Pending", 7).
		AddRow("Running", 2))

	pending, running, err := database.NewArgoWorkFlowStoreWithDB(db).CountPendingAndRunning(context.Background(), "c1")
	require.NoError(t, err)
	require.Equal(t, 7, pending)
	require.Equal(t, 2, running)
}

// A priority write takes the tier row lock, so a tier delete is serialized with
// it and the value is never assigned after its tier is gone.
func TestArgoWorkFlowStore_UpdatePriorityForTier(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("locks the tier, then writes the priority", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`WHERE (id = 3) AND (cluster_id = 'c1') AND (priority_value = 100)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(3, "c1", 100))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 100`,
			`WHERE (id = 9) AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
			`WHERE (workflow_id = 9)`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(1, nil))
		mock.ExpectCommit()

		require.NoError(t, database.NewArgoWorkFlowStoreWithDB(db).
			UpdatePriorityForTier(ctx, 9, 3, "c1", 100, "create-1"))
	})

	t.Run("reports a tier that disappeared", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		err := database.NewArgoWorkFlowStoreWithDB(db).UpdatePriorityForTier(ctx, 9, 3, "c1", 100, "create-1")
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	})

	t.Run("refuses a recreated tier that reused the value", func(t *testing.T) {
		// Tier 3 was deleted and a new tier (id 4) created with the same value.
		// The query is keyed by the old id, so it matches nothing.
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`WHERE (id = 3) AND (cluster_id = 'c1') AND (priority_value = 100)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		err := database.NewArgoWorkFlowStoreWithDB(db).UpdatePriorityForTier(ctx, 9, 3, "c1", 100, "create-1")
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	})
}

// A change records its target value before calling Argo and releases it once the
// call settles, so an in-flight target stays counted even if a later change
// overwrites the stored value.
func TestArgoWorkFlowStore_PriorityReservations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("reserves the target under the tier lock and the change id", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`WHERE (id = 2) AND (cluster_id = 'c1') AND (priority_value = 50)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(2, "c1", 50))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 50`,
			`WHERE (id = 9 AND priority = 30) AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
			`WHERE (workflow_id = 9)`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(1, nil))
		mock.ExpectCommit()

		updated, err := database.NewArgoWorkFlowStoreWithDB(db).
			ReservePriorityForTier(ctx, 9, 30, 50, 2, "c1", "chg-1")
		require.NoError(t, err)
		require.True(t, updated)
	})

	t.Run("reserves nothing when the guarded write lost", func(t *testing.T) {
		// The change will not call Argo, so an unused value must not stay
		// reserved and block the delete of its tier.
		db, mock := newMockStoreDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`WHERE (id = 2) AND (cluster_id = 'c1') AND (priority_value = 50)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(2, "c1", 50))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 50`,
			`WHERE (id = 9 AND priority = 30) AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		updated, err := database.NewArgoWorkFlowStoreWithDB(db).
			ReservePriorityForTier(ctx, 9, 30, 50, 2, "c1", "chg-2")
		require.NoError(t, err)
		require.False(t, updated)
	})

	t.Run("releases a settled change", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "argo_workflow_priority_reservations"`,
			`WHERE (change_id = 'chg-1')`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, database.NewArgoWorkFlowStoreWithDB(db).ReleasePriorityReservation(ctx, "chg-1"))
	})
}

// A creation holds a reservation for its value until the Argo object exists.
// Even when an administrator's change moves the stored priority away before
// the creation finishes, deleting the original tier must stay blocked by that
// reservation; otherwise the original request could still create a job with a
// tier that was already deleted.
func TestArgoWorkFlowStore_CreationReservationBlocksDeleteAfterChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, mock := newMockStoreDB(t)
	workflowStore := database.NewArgoWorkFlowStoreWithDB(db)
	priorityStore := database.NewClusterWorkflowPriorityStoreWithDB(db)

	// Creation writes priority 100 under tier 3 and reserves it as create-1.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`,
		`WHERE (id = 3) AND (cluster_id = 'c1') AND (priority_value = 100)`,
		`LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 100`,
		`WHERE (id = 9) AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
		`WHERE (workflow_id = 9)`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(1, nil))
	mock.ExpectCommit()
	require.NoError(t, workflowStore.UpdatePriorityForTier(ctx, 9, 3, "c1", 100, "create-1"))

	// A change moves the stored value to 50 under tier 2 while creation is
	// still in flight; the creation reservation stays behind as a non-current
	// row and still counts as in use.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`,
		`WHERE (id = 2) AND (cluster_id = 'c1') AND (priority_value = 50)`,
		`LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 50`,
		`WHERE (id = 9 AND priority = 100) AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
		`WHERE (workflow_id = 9)`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(2, nil))
	mock.ExpectCommit()
	updated, err := workflowStore.ReservePriorityForTier(ctx, 9, 100, 50, 2, "c1", "chg-2")
	require.NoError(t, err)
	require.True(t, updated)

	// Deleting the original tier counts the reservation even though the row
	// now stores 50, and refuses the delete with an Argo check never reached.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`,
		`WHERE (cluster_id = 'c1') AND (id = 3)`,
		`LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(3, "c1", 100))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1') AND (((priority = 100 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 100)))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()

	err = priorityStore.DeleteIfUnused(ctx, "c1", 3, nil)
	require.ErrorIs(t, err, errorx.ErrJobPriorityTierInUse)
}

// The first change's late 409 revert must not overwrite a later change that
// moved B -> C -> B and stored the same value again: ownership is bound to the
// change id, not the value.
func TestArgoWorkFlowStore_RevertLeavesSameValueRoundtripAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, mock := newMockStoreDB(t)
	store := database.NewArgoWorkFlowStoreWithDB(db)

	reserve := func(workflowID int64, tierID int64, priorityValue int32, from, to int32, changeID string, reservationID int64) {
		t.Helper()
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "cluster_workflow_priority"."id"`,
			`WHERE (id = `+strconv.FormatInt(tierID, 10)+`) AND (cluster_id = 'c1') AND (priority_value = `+strconv.FormatInt(int64(priorityValue), 10)+`)`,
			`LIMIT 1 FOR UPDATE`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(tierID))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflows" AS "argo_workflow" SET priority = `+strconv.FormatInt(int64(to), 10),
			`WHERE (id = `+strconv.FormatInt(workflowID, 10)+` AND priority = `+strconv.FormatInt(int64(from), 10)+`) AND "argo_workflow"."deleted_at" IS NULL`,
		)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
			`WHERE (workflow_id = `+strconv.FormatInt(workflowID, 10)+`)`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(reservationID, nil))
		mock.ExpectCommit()
		updated, err := store.ReservePriorityForTier(ctx, workflowID, from, to, tierID, "c1", changeID)
		require.NoError(t, err)
		require.True(t, updated)
	}

	// First change A(30) -> B(50).
	reserve(9, 2, 50, 30, 50, "chg-1", 1)
	// Later changes B(50) -> C(60) and C(60) -> B(50).
	reserve(9, 3, 60, 50, 60, "chg-2", 2)
	reserve(9, 2, 50, 60, 50, "chg-3", 3)

	// The first change is rejected late. Its reservation is no longer current,
	// so the guarded update affects no row and leaves the latest B in place.
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 30`,
		`WHERE (id = 9 AND priority = 50) AND (EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.change_id = 'chg-1' AND reservation.priority_value = 50 AND reservation.is_current))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	reverted, err := store.RevertPriorityIfOwned(ctx, 9, "chg-1", 50, 30)
	require.NoError(t, err)
	require.False(t, reverted)
}

// A creation writes its priority under the tier lock and records an in-flight
// reservation. Reconciliation must not mark the row failed while that
// reservation is in flight, and the delete guard counts reservations
// independently of the workflow status. After the creation unsettles, the next
// reconciliation removes the settled reservation so the tier can be deleted.
func TestArgoWorkFlowStore_CreationReconcileDeleteInterleaving(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, mock := newMockStoreDB(t)
	workflowStore := database.NewArgoWorkFlowStoreWithDB(db)
	priorityStore := database.NewClusterWorkflowPriorityStoreWithDB(db)

	// 1. A creation locks the tier, writes priority 50 and inserts an in-flight
	//    creation reservation.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`,
		`FROM "cluster_workflow_priorities" AS "cluster_workflow_priority"`,
		`WHERE (id = 2) AND (cluster_id = 'c1') AND (priority_value = 50)`,
		`LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflows" AS "argo_workflow" SET priority = 50`,
		`WHERE (id = 9) AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET is_current = FALSE`,
		`WHERE (workflow_id = 9)`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO "argo_workflow_priority_reservations"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(1, nil))
	mock.ExpectCommit()
	require.NoError(t, workflowStore.UpdatePriorityForTier(ctx, 9, 2, "c1", 50, "retry-interleave"))

	// 2. Reconciliation timeout cannot mark the row failed while the retry is in
	//    flight: MarkWorkflowFailed returns marked=false and leaves the row open.
	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .*FROM "argo_workflows" AS "argo_workflow".*id = 9.*FOR UPDATE$`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectQuery(`^SELECT EXISTS \(SELECT .*FROM "argo_workflow_priority_reservations".*workflow_id = 9.*in_flight = TRUE.*\)$`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectCommit()
	marked, err := workflowStore.MarkWorkflowFailed(ctx, database.ArgoWorkflow{ID: 9, TaskId: "t1", ClusterID: "c1", Status: v1alpha1.WorkflowFailed})
	require.NoError(t, err)
	require.False(t, marked)

	// 3. Deleting the tier counts the in-flight reservation, regardless of the
	//    workflow status, and refuses the delete.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`, `WHERE (cluster_id = 'c1') AND (id = 2)`, `LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(2, "c1", 50))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1') AND (((priority = 50 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 50)))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()
	err = priorityStore.DeleteIfUnused(ctx, "c1", 2, nil)
	require.ErrorIs(t, err, errorx.ErrJobPriorityTierInUse)

	// 4. The retry settles with an unknown outcome: Unsettle first locks the
	//    workflow row so it serializes with terminal transitions, then marks the
	//    creation reservation as needing confirmation instead of releasing it.
	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT "argo_workflow_priority_reservation"."workflow_id" FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" WHERE \(change_id = 'retry-interleave'\) LIMIT 1$`).
		WillReturnRows(sqlmock.NewRows([]string{"workflow_id"}).AddRow(9))
	mock.ExpectQuery(`^SELECT "argo_workflow"."id" FROM "argo_workflows" AS "argo_workflow" WHERE \(id = 9\) AND "argo_workflow"."deleted_at" IS NULL FOR UPDATE$`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectExec(`^DELETE FROM "argo_workflow_priority_reservations".*change_id = 'retry-interleave'.*is_creation = FALSE.*`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`^UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET in_flight = FALSE, needs_confirmation = is_creation WHERE \(change_id = 'retry-interleave'\)$`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, workflowStore.UnsettlePriorityReservation(ctx, "retry-interleave"))

	// 5. The next reconciliation marks the row failed; the unknown creation
	//    reservation is not deleted with settled change reservations.
	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .*FROM "argo_workflows" AS "argo_workflow".*id = 9.*FOR UPDATE$`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectQuery(`^SELECT EXISTS \(SELECT .*FROM "argo_workflow_priority_reservations".*workflow_id = 9.*in_flight = TRUE.*\)$`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`^UPDATE "argo_workflows"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`^DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" WHERE \(workflow_id = 9\) AND \(is_creation = FALSE\) AND \(in_flight = FALSE\)$`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	marked, err = workflowStore.MarkWorkflowFailed(ctx, database.ArgoWorkflow{ID: 9, TaskId: "t1", ClusterID: "c1", Status: v1alpha1.WorkflowFailed})
	require.NoError(t, err)
	require.True(t, marked)

	// 6. The unknown creation reservation still blocks the delete even though
	//    the workflow row is failed; a late Argo object must not appear after
	//    its tier was deleted.
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`, `WHERE (cluster_id = 'c1') AND (id = 2)`, `LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(2, "c1", 50))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1') AND (((priority = 50 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 50)))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()
	err = priorityStore.DeleteIfUnused(ctx, "c1", 2, nil)
	require.ErrorIs(t, err, errorx.ErrJobPriorityTierInUse)

	// 7. A delayed Argo object reports its status inside one transaction: the
	//    workflow row update holds the lock, then the unknown creation
	//    reservation is removed and the object/row status protects the tier.
	mock.ExpectBegin()
	mock.ExpectExec(`^UPDATE "argo_workflows"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation"`,
		`WHERE (workflow_id = 9) AND (is_creation = TRUE) AND (needs_confirmation = TRUE)`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	_, err = workflowStore.UpdateWorkFlow(ctx, database.ArgoWorkflow{ID: 9, TaskId: "t1", Status: v1alpha1.WorkflowRunning})
	require.NoError(t, err)

	// 8. Once the workflow is terminal and the confirmed reservation is gone,
	//    the terminal cleanup runs in the update transaction before commit, so
	//    no concurrent unsettle can settle a reservation after it.
	mock.ExpectBegin()
	mock.ExpectExec(`^UPDATE "argo_workflows"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation"`,
		`WHERE (workflow_id = 9) AND (is_creation = TRUE) AND (needs_confirmation = TRUE)`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation"`,
		`WHERE (workflow_id = 9) AND (is_creation = FALSE) AND (in_flight = FALSE)`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	_, err = workflowStore.UpdateWorkFlow(ctx, database.ArgoWorkflow{ID: 9, TaskId: "t1", Status: v1alpha1.WorkflowSucceeded})
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "cluster_workflow_priority"."id"`, `WHERE (cluster_id = 'c1') AND (id = 2)`, `LIMIT 1 FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "priority_value"}).AddRow(2, "c1", 50))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		`WHERE (cluster_id = 'c1') AND (((priority = 50 AND status IN ('Pending', 'Running')) OR EXISTS (SELECT 1 FROM argo_workflow_priority_reservations AS reservation WHERE reservation.workflow_id = argo_workflow.id AND reservation.priority_value = 50)))`,
		`AND "argo_workflow"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "cluster_workflow_priorities"`, `WHERE (id = 2)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, priorityStore.DeleteIfUnused(ctx, "c1", 2, nil))
}

// An unsettle whose workflow is already terminal sees the final status under
// the serialized workflow row lock and removes a change reservation instead of
// leaving it settled on a terminal workflow with no later cleanup.
func TestArgoWorkFlowStore_UnsettleDeletesTerminalChangeReservation(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewArgoWorkFlowStoreWithDB(db)

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT "argo_workflow_priority_reservation"."workflow_id" FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" WHERE \(change_id = 'chg-done'\) LIMIT 1$`).
		WillReturnRows(sqlmock.NewRows([]string{"workflow_id"}).AddRow(9))
	mock.ExpectQuery(`^SELECT "argo_workflow"."id" FROM "argo_workflows" AS "argo_workflow" WHERE \(id = 9\) AND "argo_workflow"."deleted_at" IS NULL FOR UPDATE$`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation"`,
		`WHERE (change_id = 'chg-done') AND (is_creation = FALSE) AND (EXISTS (SELECT 1 FROM argo_workflows AS w WHERE w.id = argo_workflow_priority_reservation.workflow_id AND (w.status NOT IN ('Pending', 'Running') OR w.deleted_at IS NOT NULL)))`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`^UPDATE "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" SET in_flight = FALSE, needs_confirmation = is_creation WHERE \(change_id = 'chg-done'\)$`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	require.NoError(t, store.UnsettlePriorityReservation(context.Background(), "chg-done"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// An unsettle with no reservation left (released or already confirmed) is a
// no-op and does not lock or update anything.
func TestArgoWorkFlowStore_UnsettleMissingReservation(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewArgoWorkFlowStoreWithDB(db)

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT "argo_workflow_priority_reservation"."workflow_id" FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation" WHERE \(change_id = 'chg-gone'\) LIMIT 1$`).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectCommit()
	require.NoError(t, store.UnsettlePriorityReservation(context.Background(), "chg-gone"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// Reconciliation lists unknown creation reservations with the workflow data
// needed to ask the runner, and confirmation removes only that confirmation
// row.
func TestArgoWorkFlowStore_ListAndConfirmUnconfirmedReservations(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewArgoWorkFlowStoreWithDB(db)
	created := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT reservation.change_id, reservation.workflow_id, reservation.created_at, workflow.task_id, workflow.cluster_id`,
		`FROM argo_workflow_priority_reservations AS reservation`,
		`JOIN argo_workflows AS workflow ON workflow.id = reservation.workflow_id`,
		`WHERE (reservation.is_creation = TRUE) AND (reservation.needs_confirmation = TRUE)`,
		`ORDER BY reservation.id ASC LIMIT 10`,
	)).WillReturnRows(sqlmock.NewRows([]string{"change_id", "workflow_id", "created_at", "task_id", "cluster_id"}).
		AddRow("chg-unknown", 9, created, "t1", "c1"))
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "argo_workflow_priority_reservations" AS "argo_workflow_priority_reservation"`,
		`WHERE (change_id = 'chg-unknown') AND (is_creation = TRUE) AND (needs_confirmation = TRUE)`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))

	rows, err := store.ListUnconfirmedPriorityReservations(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, []database.UnconfirmedPriorityReservation{{
		ChangeID: "chg-unknown", WorkflowID: 9, TaskId: "t1", ClusterID: "c1", CreatedAt: created,
	}}, rows)
	require.NoError(t, store.ConfirmPriorityReservation(context.Background(), "chg-unknown"))
	require.NoError(t, mock.ExpectationsWereMet())
}
