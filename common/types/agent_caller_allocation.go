package types

// AgentCallerAllocation is a caller's view of its allocation of a logical
// agent.
type AgentCallerAllocation struct {
	LogicalInstanceID int64
	// Status is the display status derived from the allocation state.
	Status string
	// ProxyResourceKey is set only when the allocation is bound, wants to
	// run, and the caller is both its actor and its runtime principal.
	ProxyResourceKey string
}

// AgentAllocationControlAction is a caller-requested allocation lifecycle
// change.
type AgentAllocationControlAction string

const (
	AgentAllocationControlSuspend AgentAllocationControlAction = "suspend"
	AgentAllocationControlResume  AgentAllocationControlAction = "resume"
	AgentAllocationControlRestart AgentAllocationControlAction = "restart"
)

// AgentAllocationControlRequest asks to change the caller's allocation of a
// logical agent.
type AgentAllocationControlRequest struct {
	ResourceID        int64
	Substrate         bool
	AgentType         string
	LogicalInstanceID int64
	Actor             AgentActor
	Action            AgentAllocationControlAction
}

// AgentLiveSessionRequest identifies a chat session that must belong to the
// caller's live allocation.
type AgentLiveSessionRequest struct {
	LogicalInstanceID int64
	Actor             AgentActor
	SessionUUID       string
}

// AgentRestartRequest optionally selects a different Substrate profile.
type AgentRestartRequest struct {
	ResourceID *int64 `json:"resource_id,omitempty" binding:"omitempty,gt=0"`
}

// AgentAllocationRestartTarget binds a checked resource to the generation
// observed during restart preflight.
type AgentAllocationRestartTarget struct {
	ObservedState     AgentAllocationObservedState
	ResourceID        int64
	RuntimeGeneration int64
}
