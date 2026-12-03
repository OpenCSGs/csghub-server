package types

// ModerationModel identifies an upstream without exposing its URL or credentials.
// A zero upstream ID preserves the deployment's existing connection.
type ModerationModel struct {
	ServiceID  int64  `json:"service_id"`
	UpstreamID int64  `json:"upstream_id"`
	Model      string `json:"model"`
}
type ModerationRiskRule struct {
	Level    string `json:"level"`
	Category string `json:"category"`
}
type ModerationGuardConfig struct {
	Enabled     bool                 `json:"enabled"`
	Gen         ModerationModel      `json:"gen"`
	Stream      ModerationModel      `json:"stream"`
	TimeoutMS   int                  `json:"timeout_ms"`
	MaxTokens   int                  `json:"max_tokens"`
	Temperature float64              `json:"temperature"`
	SafetyRegex string               `json:"safety_regex"`
	UnsafeRules []ModerationRiskRule `json:"unsafe_rules"`
}
type ModerationInjectionConfig struct {
	Enabled       bool            `json:"enabled"`
	Model         ModerationModel `json:"model"`
	Mode          string          `json:"mode"`
	RiskThreshold float64         `json:"risk_threshold"`
	TimeoutMS     int             `json:"timeout_ms"`
}
type ModerationConfig struct {
	Revision            int64                     `json:"revision"`
	Enabled             bool                      `json:"enabled"`
	CheckChain          []string                  `json:"check_chain"`
	Guard               ModerationGuardConfig     `json:"guard"`
	PromptInjection     ModerationInjectionConfig `json:"prompt_injection"`
	StreamCheckMode     string                    `json:"stream_check_mode"`
	AsyncBufferMaxChars int                       `json:"async_buffer_max_chars"`
	MaxContentLength    int                       `json:"max_content_length"`
	PromptMaxChunks     int                       `json:"prompt_max_chunks"`
}
