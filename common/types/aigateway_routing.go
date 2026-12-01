package types

import "time"

const AIGatewayMaxColdConcurrency = 2

// AIGatewayRoutingScope identifies a tenant-owned conversation. Empty SessionKey
// means the request has no reusable conversation binding.
type AIGatewayRoutingScope struct {
	ModelID    string
	TenantID   string
	SessionKey string
}

type AIGatewayRoutingTarget struct {
	UpstreamID     int64
	ConfigIdentity string
}

// AIGatewayRoutingBinding records an assignment independently of its capacity
// lease. MinStayUntil starts when the first successful attempt confirms it.
type AIGatewayRoutingBinding struct {
	Version                  string    `json:"version"`
	UpstreamID               int64     `json:"upstream_id"`
	ConfigIdentity           string    `json:"config_identity"`
	Confirmed                bool      `json:"confirmed"`
	BoundAt                  time.Time `json:"bound_at"`
	MinStayUntil             time.Time `json:"min_stay_until"`
	ExpiresAt                time.Time `json:"expires_at"`
	LastPromptTokens         *int64    `json:"last_prompt_tokens,omitempty"`
	LastCachedTokens         *int64    `json:"last_cached_tokens,omitempty"`
	LastPrefixHash           string    `json:"last_prefix_hash,omitempty"`
	LastPrefixCount          int       `json:"last_prefix_count,omitempty"`
	LastObservationStartedAt time.Time `json:"last_observation_started_at"`
	LastSampleAt             time.Time `json:"last_sample_at"`
	PendingAttempts          int       `json:"pending_attempts,omitempty"`
}

// AIGatewayRoutingStart is an optional routing reservation. It never acquires
// an upstream capacity lease or changes the admission controller's limits.
type AIGatewayRoutingStart struct {
	Scope                  AIGatewayRoutingScope
	Target                 AIGatewayRoutingTarget
	ExpectedBindingVersion string
	TicketID               string
	ColdTokens             int64
	RequestBudget          int64
	TokenBudget            int64
	ColdConcurrency        int
	Dwell                  time.Duration
	BindingTTL             time.Duration
	LeaseTTL               time.Duration
	ProtectStart           bool
	PauseRamp              bool
	SkipCohort             bool
	Emergency              bool
	RampSteps              []int
	StageDuration          time.Duration
	Warm                   bool
	StageSamples           int
}

type AIGatewayRoutingDecision struct {
	Allowed     bool
	Reason      string
	Replay      bool
	Binding     *AIGatewayRoutingBinding
	RampPercent int
}

// AIGatewayRoutingResult is reported for the actual proxy attempt. An attempt
// that reached the upstream keeps its start-budget consumption on failure.
type AIGatewayRoutingResult struct {
	Scope            AIGatewayRoutingScope
	TicketID         string
	ActualUpstreamID int64
	Attempted        bool
	Success          bool
	Healthy          bool
	PrefixHash       string
	PrefixCount      int
	PromptTokens     *int64
	CachedTokens     *int64
	Degraded         bool
}
