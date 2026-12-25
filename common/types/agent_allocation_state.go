package types

// This file is compiled in every edition because the shared store models
// (builder/store/database) use these types.
//
// The values are persisted as text, so they must not change. The types add
// compile-time naming; they do not alter the schema or any JSON payload.

// AgentAllocationDesiredState is the state an allocation is asked to reach.
type AgentAllocationDesiredState string

const (
	AgentAllocationDesiredStateRunning  AgentAllocationDesiredState = "running"
	AgentAllocationDesiredStateReleased AgentAllocationDesiredState = "released"
)

// AgentAllocationObservedState is the lifecycle state last observed for an allocation.
type AgentAllocationObservedState string

const (
	AgentAllocationObservedStatePending      AgentAllocationObservedState = "pending"
	AgentAllocationObservedStateProvisioning AgentAllocationObservedState = "provisioning"
	AgentAllocationObservedStateReady        AgentAllocationObservedState = "ready"
	AgentAllocationObservedStateFailed       AgentAllocationObservedState = "failed"
	AgentAllocationObservedStateSuspending   AgentAllocationObservedState = "suspending"
	AgentAllocationObservedStateSuspended    AgentAllocationObservedState = "suspended"
	AgentAllocationObservedStateResuming     AgentAllocationObservedState = "resuming"
	AgentAllocationObservedStateDeleting     AgentAllocationObservedState = "deleting"
	AgentAllocationObservedStateReleased     AgentAllocationObservedState = "released"
)

// AgentAllocationOperationType names a lifecycle operation on an allocation.
type AgentAllocationOperationType string

const (
	AgentAllocationOperationTypeProvision AgentAllocationOperationType = "provision"
	AgentAllocationOperationTypeRestart   AgentAllocationOperationType = "restart"
	AgentAllocationOperationTypeResume    AgentAllocationOperationType = "resume"
	AgentAllocationOperationTypeSuspend   AgentAllocationOperationType = "suspend"
	AgentAllocationOperationTypeDelete    AgentAllocationOperationType = "delete"
)

// AgentAllocationOperationStatus is the progress of a lifecycle operation.
type AgentAllocationOperationStatus string

const (
	AgentAllocationOperationStatusPending     AgentAllocationOperationStatus = "pending"
	AgentAllocationOperationStatusDispatching AgentAllocationOperationStatus = "dispatching"
	AgentAllocationOperationStatusDispatched  AgentAllocationOperationStatus = "dispatched"
	AgentAllocationOperationStatusRunning     AgentAllocationOperationStatus = "running"
	AgentAllocationOperationStatusCompleted   AgentAllocationOperationStatus = "completed"
	AgentAllocationOperationStatusFailed      AgentAllocationOperationStatus = "failed"
	AgentAllocationOperationStatusCanceled    AgentAllocationOperationStatus = "canceled"
)

// AgentAllocationOperationActiveStatuses returns the statuses of an operation
// that has not reached a terminal state.
func AgentAllocationOperationActiveStatuses() []AgentAllocationOperationStatus {
	return []AgentAllocationOperationStatus{
		AgentAllocationOperationStatusPending, AgentAllocationOperationStatusDispatching,
		AgentAllocationOperationStatusDispatched, AgentAllocationOperationStatusRunning,
	}
}

// AgentAllocationOperationQueuedStatuses returns the active statuses before an
// operation has started running.
func AgentAllocationOperationQueuedStatuses() []AgentAllocationOperationStatus {
	return []AgentAllocationOperationStatus{
		AgentAllocationOperationStatusPending, AgentAllocationOperationStatusDispatching,
		AgentAllocationOperationStatusDispatched,
	}
}

// AgentExecutionAdmissionStatus is the state of an execution admission.
type AgentExecutionAdmissionStatus string

const (
	AgentExecutionAdmissionStatusReserved    AgentExecutionAdmissionStatus = "reserved"
	AgentExecutionAdmissionStatusRunning     AgentExecutionAdmissionStatus = "running"
	AgentExecutionAdmissionStatusUnknown     AgentExecutionAdmissionStatus = "unknown"
	AgentExecutionAdmissionStatusCompleted   AgentExecutionAdmissionStatus = "completed"
	AgentExecutionAdmissionStatusFailed      AgentExecutionAdmissionStatus = "failed"
	AgentExecutionAdmissionStatusCanceled    AgentExecutionAdmissionStatus = "canceled"
	AgentExecutionAdmissionStatusInterrupted AgentExecutionAdmissionStatus = "interrupted"
)

// AgentExecutionAdmissionOpenStatuses returns the statuses of an admission that
// still holds capacity: it was reserved, is running, or ended ambiguously.
func AgentExecutionAdmissionOpenStatuses() []AgentExecutionAdmissionStatus {
	return []AgentExecutionAdmissionStatus{
		AgentExecutionAdmissionStatusReserved, AgentExecutionAdmissionStatusRunning,
		AgentExecutionAdmissionStatusUnknown,
	}
}

// AgentExecutionAdmissionTerminalStatuses returns the statuses of an admission
// that has ended.
func AgentExecutionAdmissionTerminalStatuses() []AgentExecutionAdmissionStatus {
	return []AgentExecutionAdmissionStatus{
		AgentExecutionAdmissionStatusCompleted, AgentExecutionAdmissionStatusFailed,
		AgentExecutionAdmissionStatusCanceled, AgentExecutionAdmissionStatusInterrupted,
	}
}

// AgentAllocationRuntime is the runtime an allocation operation accepts.
// Exactly one field is set: DeployID for providers that keep a deploy row,
// RuntimeRef for providers that name their runtime themselves (for Agent
// Substrate, the actor uid).
type AgentAllocationRuntime struct {
	DeployID   int64
	RuntimeRef string
}

// Valid reports whether exactly one runtime identity is set.
func (r AgentAllocationRuntime) Valid() bool {
	return (r.DeployID > 0) != (r.RuntimeRef != "")
}

// Matches reports whether the allocation's stored runtime is r.
func (r AgentAllocationRuntime) Matches(deployID *int64, runtimeRef *string) bool {
	if r.DeployID > 0 {
		return deployID != nil && *deployID == r.DeployID
	}
	return r.RuntimeRef != "" && runtimeRef != nil && *runtimeRef == r.RuntimeRef
}
