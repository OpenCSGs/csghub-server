package types

// RoutingWeights describes model-selection preferences, never provider parameters.
type RoutingWeights struct {
	Quality float64 `json:"quality"`
	Money   float64 `json:"money"`
	TTFT    float64 `json:"ttft"`
	TPOT    float64 `json:"tpot"`
}
