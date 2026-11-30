package types

// RouterReasoning is the normalized auto-routing requirement. Effort is ordinal,
// not a promise of equal token usage or capability across providers.
type RouterReasoning struct {
	Mode   string `json:"mode"`
	Effort string `json:"effort,omitempty"`
}
