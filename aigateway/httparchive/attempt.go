package httparchive

// AttemptMetadata is a per-attempt snapshot. Nil flags distinguish missing
// decisions from explicit false values, including fallback target misses.
type AttemptMetadata struct {
	FromExploration *bool  `json:"from_exploration,omitempty"`
	DecisionID      string `json:"exploration_decision_id,omitempty"`
	TargetModelID   string `json:"exploration_target_model_id,omitempty"`
	TargetMatch     *bool  `json:"exploration_target_match,omitempty"`
	AttemptID       string `json:"gateway_attempt_id,omitempty"`
}
