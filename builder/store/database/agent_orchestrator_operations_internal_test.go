package database

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	commontypes "opencsg.com/csghub-server/common/types"
)

// These tests pin the operation-store contracts that C.2 relies on
// (.specs/agent-orchestrator/agent_allocation_operations_ee.md). A mock
// database stands in for PostgreSQL, so real interleavings of two transactions
// are not exercised: "concurrent" here means a second caller that observes the
// first caller's committed state.

func operationFixture(operationType commontypes.AgentAllocationOperationType, status commontypes.AgentAllocationOperationStatus, generation int64) *AgentAllocationOperation {
	return &AgentAllocationOperation{ID: 21, AllocationID: 9, OperationType: operationType, Status: status, RuntimeGeneration: generation}
}

func allocationFixture(desired commontypes.AgentAllocationDesiredState, generation int64) *AgentAllocation {
	return &AgentAllocation{ID: 9, DesiredState: desired, ObservedState: commontypes.AgentAllocationObservedStatePending, RuntimeGeneration: generation}
}

func TestStartProvisioningOperationGuards(t *testing.T) {
	ctx := context.Background()
	running := commontypes.AgentAllocationDesiredStateRunning
	for _, operationType := range []commontypes.AgentAllocationOperationType{commontypes.AgentAllocationOperationTypeProvision, commontypes.AgentAllocationOperationTypeRestart} {
		t.Run(string(operationType), func(t *testing.T) {
			// A retried or second caller after the first committed: no write.
			for _, status := range []commontypes.AgentAllocationOperationStatus{commontypes.AgentAllocationOperationStatusRunning, commontypes.AgentAllocationOperationStatusCompleted} {
				require.NoError(t, startProvisioningOperation(ctx, bun.Tx{}, operationFixture(operationType, status, 1), allocationFixture(running, 1)))
			}
			err := startProvisioningOperation(ctx, bun.Tx{}, operationFixture(operationType, commontypes.AgentAllocationOperationStatusPending, 1), allocationFixture(running, 1))
			require.EqualError(t, err, string(operationType)+" operation 21 cannot run from status pending")
			err = startProvisioningOperation(ctx, bun.Tx{}, operationFixture(operationType, commontypes.AgentAllocationOperationStatusDispatched, 1), allocationFixture(running, 2))
			require.EqualError(t, err, string(operationType)+" operation 21 is stale")
			err = startProvisioningOperation(ctx, bun.Tx{}, operationFixture(operationType, commontypes.AgentAllocationOperationStatusDispatched, 1), allocationFixture(commontypes.AgentAllocationDesiredStateReleased, 1))
			require.EqualError(t, err, string(operationType)+" operation 21 is stale")
			require.False(t, errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict))
		})
	}
}

func TestCheckRuntimeOperationCompletion(t *testing.T) {
	running := commontypes.AgentAllocationDesiredStateRunning
	deployed := func(id int64) *AgentAllocation {
		allocation := allocationFixture(running, 1)
		allocation.DeployID = &id
		return allocation
	}
	accepted := func(ref string) *AgentAllocation {
		allocation := allocationFixture(running, 1)
		allocation.RuntimeRef = &ref
		return allocation
	}
	deploy7 := commontypes.AgentAllocationRuntime{DeployID: 7}
	actorA := commontypes.AgentAllocationRuntime{RuntimeRef: "uid-a"}
	for _, operationType := range []commontypes.AgentAllocationOperationType{commontypes.AgentAllocationOperationTypeProvision, commontypes.AgentAllocationOperationTypeRestart} {
		t.Run(string(operationType), func(t *testing.T) {
			completed := operationFixture(operationType, commontypes.AgentAllocationOperationStatusCompleted, 1)
			done, err := checkRuntimeOperationCompletion(completed, deployed(7), deploy7)
			require.NoError(t, err)
			require.True(t, done)

			done, err = checkRuntimeOperationCompletion(completed, accepted("uid-a"), actorA)
			require.NoError(t, err)
			require.True(t, done)

			_, err = checkRuntimeOperationCompletion(completed, deployed(8), deploy7)
			require.EqualError(t, err, "completed "+string(operationType)+" operation 21 has another runtime")

			// A recreated actor has a new uid, so an operation that completed with the old one is stale.
			_, err = checkRuntimeOperationCompletion(completed, accepted("uid-b"), actorA)
			require.EqualError(t, err, "completed "+string(operationType)+" operation 21 has another runtime")

			// A runtime ref never matches a deploy ID, and the reverse.
			_, err = checkRuntimeOperationCompletion(completed, deployed(7), actorA)
			require.Error(t, err)
			_, err = checkRuntimeOperationCompletion(completed, accepted("uid-a"), deploy7)
			require.Error(t, err)

			_, err = checkRuntimeOperationCompletion(operationFixture(operationType, commontypes.AgentAllocationOperationStatusDispatched, 1), deployed(7), deploy7)
			require.EqualError(t, err, string(operationType)+" operation 21 cannot complete from status dispatched")

			_, err = checkRuntimeOperationCompletion(operationFixture(operationType, commontypes.AgentAllocationOperationStatusRunning, 0), accepted("uid-a"), actorA)
			require.EqualError(t, err, string(operationType)+" operation 21 is stale")

			done, err = checkRuntimeOperationCompletion(operationFixture(operationType, commontypes.AgentAllocationOperationStatusRunning, 1), deployed(7), deploy7)
			require.NoError(t, err)
			require.False(t, done)
		})
	}
}

func TestCompleteRuntimeOperationRequiresOneRuntime(t *testing.T) {
	store := &agentOrchestratorStoreImpl{}
	for _, runtime := range []commontypes.AgentAllocationRuntime{{}, {DeployID: 7, RuntimeRef: "uid-a"}} {
		require.Error(t, store.CompleteProvisionOperation(t.Context(), 21, runtime))
		require.Error(t, store.CompleteRestartOperation(t.Context(), 21, runtime))
		require.Error(t, store.CompleteResumeOperation(t.Context(), 21, runtime))
		require.NoError(t, store.RecordAllocationSuspended(t.Context(), runtime))
	}
}

// expectLockedOperation expects lockAllocationOperation's three statements:
// the unlocked allocation_id read, the allocation lock, then the operation lock.
func expectLockedOperation(mock sqlmock.Sqlmock, allocation *AgentAllocation, operation *AgentAllocationOperation) {
	mock.ExpectQuery(`SELECT "agent_allocation_operation"."allocation_id" FROM "agent_allocation_operations"`).
		WillReturnRows(sqlmock.NewRows([]string{"allocation_id"}).AddRow(operation.AllocationID))
	mock.ExpectQuery(`FROM "agent_allocations" AS "agent_allocation" WHERE \(id = 9\) FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "desired_state", "observed_state", "runtime_generation"}).
			AddRow(allocation.ID, allocation.DesiredState, allocation.ObservedState, allocation.RuntimeGeneration))
	mock.ExpectQuery(`FROM "agent_allocation_operations" AS "agent_allocation_operation" WHERE \(id = 21\) FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "allocation_id", "operation_type", "status", "runtime_generation"}).
			AddRow(operation.ID, operation.AllocationID, operation.OperationType, operation.Status, operation.RuntimeGeneration))
}

func newMockOrchestratorStore(t *testing.T) (AgentOrchestratorStore, sqlmock.Sqlmock) {
	bunDB, mock := testutil.NewMockBunDB(t)
	return NewAgentOrchestratorStoreWithDB(&DB{Operator: Operator{Core: bunDB}}), mock
}

func TestMarkOperationRunningRejectsStaleGenerationWithoutWrites(t *testing.T) {
	ctx := context.Background()
	running, released := commontypes.AgentAllocationDesiredStateRunning, commontypes.AgentAllocationDesiredStateReleased
	cases := []struct {
		operationType commontypes.AgentAllocationOperationType
		desired       commontypes.AgentAllocationDesiredState
		mark          func(AgentOrchestratorStore) error
		message       string
	}{
		{commontypes.AgentAllocationOperationTypeProvision, running, func(s AgentOrchestratorStore) error { return s.MarkProvisionOperationRunning(ctx, 21) }, "provision operation 21 is stale"},
		{commontypes.AgentAllocationOperationTypeRestart, running, func(s AgentOrchestratorStore) error { return s.MarkRestartOperationRunning(ctx, 21) }, "restart operation 21 is stale"},
		{commontypes.AgentAllocationOperationTypeResume, running, func(s AgentOrchestratorStore) error { return s.MarkResumeOperationRunning(ctx, 21) }, "resume operation 21 is stale"},
		{commontypes.AgentAllocationOperationTypeDelete, released, func(s AgentOrchestratorStore) error { return s.MarkDeleteOperationRunning(ctx, 21) }, "delete operation 21 is not current"},
	}
	for _, tc := range cases {
		t.Run(string(tc.operationType), func(t *testing.T) {
			store, mock := newMockOrchestratorStore(t)
			mock.ExpectBegin()
			expectLockedOperation(mock, allocationFixture(tc.desired, 2), operationFixture(tc.operationType, commontypes.AgentAllocationOperationStatusDispatched, 1))
			mock.ExpectRollback()

			require.EqualError(t, tc.mark(store), tc.message)
		})
	}
}

func TestCompleteProvisionRollsBackWhenReservationCannotBeConsumed(t *testing.T) {
	ctx := context.Background()
	store, mock := newMockOrchestratorStore(t)
	mock.ExpectBegin()
	expectLockedOperation(mock, allocationFixture(commontypes.AgentAllocationDesiredStateRunning, 1), operationFixture(commontypes.AgentAllocationOperationTypeProvision, commontypes.AgentAllocationOperationStatusRunning, 1))
	mock.ExpectQuery(`FROM "agent_capacity_reservations" AS "agent_capacity_reservation" WHERE \(allocation_id = 9 AND resource_kind = 'agent_runtime_instance'\) FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "scope_kind", "scope_id", "resource_kind", "allocation_id", "amount", "state"}).
			AddRow(3, "user", "owner", "agent_runtime_instance", 9, 1, "released"))
	mock.ExpectQuery(`FROM "agent_capacity_counters" AS "agent_capacity_counter" WHERE \(scope_kind = 'user' AND scope_id = 'owner' AND resource_kind = 'agent_runtime_instance'\) FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"scope_kind", "scope_id", "resource_kind"}).AddRow("user", "owner", "agent_runtime_instance"))
	// No operation or allocation update may follow the failed side effect.
	mock.ExpectRollback()

	require.EqualError(t, store.CompleteProvisionOperation(ctx, 21, commontypes.AgentAllocationRuntime{DeployID: 7}), "reservation 3 cannot be consumed from state released")
}

func TestMarkSuspendOperationRunningCancelsSupersededOperation(t *testing.T) {
	ctx := context.Background()
	store, mock := newMockOrchestratorStore(t)
	allocation := allocationFixture(commontypes.AgentAllocationDesiredStateRunning, 1)
	allocation.ObservedState = commontypes.AgentAllocationObservedStateReady
	mock.ExpectBegin()
	expectLockedOperation(mock, allocation, operationFixture(commontypes.AgentAllocationOperationTypeSuspend, commontypes.AgentAllocationOperationStatusDispatched, 1))
	mock.ExpectExec(`UPDATE "agent_allocation_operations" AS "agent_allocation_operation" SET status = 'canceled', completed_at = CURRENT_TIMESTAMP WHERE \("agent_allocation_operation"."id" = 21\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := store.MarkSuspendOperationRunning(ctx, 21)

	require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)
}

func TestCompleteRestartAcceptsRuntimeRef(t *testing.T) {
	ctx := context.Background()
	store, mock := newMockOrchestratorStore(t)
	mock.ExpectBegin()
	expectLockedOperation(mock, allocationFixture(commontypes.AgentAllocationDesiredStateRunning, 1), operationFixture(commontypes.AgentAllocationOperationTypeRestart, commontypes.AgentAllocationOperationStatusRunning, 1))
	mock.ExpectExec(`UPDATE "agent_allocation_operations" AS "agent_allocation_operation" SET status = 'completed'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "agent_allocations" AS "agent_allocation" SET observed_state = 'ready', runtime_ref = 'uid-a', accepted_generation = 1, last_error = NULL WHERE \("agent_allocation"."id" = 9\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, store.CompleteRestartOperation(ctx, 21, commontypes.AgentAllocationRuntime{RuntimeRef: "uid-a"}))
}

func TestRecordAllocationSuspendedFindsAllocationByRuntimeRef(t *testing.T) {
	ctx := context.Background()
	store, mock := newMockOrchestratorStore(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "agent_allocations" AS "agent_allocation" WHERE \(runtime_ref = 'uid-gone' AND binding_ended_at IS NULL\) FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectCommit()

	require.NoError(t, store.RecordAllocationSuspended(ctx, commontypes.AgentAllocationRuntime{RuntimeRef: "uid-gone"}))
}
