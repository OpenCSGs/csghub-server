package types

// ModerationSource identifies where a moderation slot resolves its model
// connection from.
type ModerationSource string

const (
	// ModerationSourceAIGateway resolves an AIGateway upstream by upstream_id.
	ModerationSourceAIGateway ModerationSource = "aigateway"
	// ModerationSourceServerless resolves a runnable Serverless deployment by deploy_id.
	ModerationSourceServerless ModerationSource = "serverless"
	// ModerationSourceCustom resolves an encrypted moderation connection by connection_id.
	ModerationSourceCustom ModerationSource = "custom"
)

// ModerationModel identifies a model connection without exposing its URL or
// credentials. A zero resource ID preserves the deployment's existing
// connection for that slot.
type ModerationModel struct {
	// Source is aigateway, serverless or custom. An empty source is treated as
	// aigateway for policies stored by earlier versions.
	Source       ModerationSource `json:"source,omitempty"`
	ServiceID    int64            `json:"service_id,omitempty"`
	UpstreamID   int64            `json:"upstream_id,omitempty"`
	DeployID     int64            `json:"deploy_id,omitempty"`
	ConnectionID int64            `json:"connection_id,omitempty"`
	Model        string           `json:"model"`
	// RestoreDeployment explicitly releases this slot's binding on save.
	RestoreDeployment bool `json:"restore_deployment,omitempty"`
}

// EffectiveSource normalizes the legacy empty value and the pre-3-source
// representation to the AIGateway source.
func (m ModerationModel) EffectiveSource() ModerationSource {
	if m.Source != "" {
		return m.Source
	}
	if m.UpstreamID > 0 || m.ServiceID > 0 {
		return ModerationSourceAIGateway
	}
	return ""
}

// ResourceID returns the selected source-specific resource identifier.
func (m ModerationModel) ResourceID() int64 {
	switch m.EffectiveSource() {
	case ModerationSourceServerless:
		return m.DeployID
	case ModerationSourceCustom:
		return m.ConnectionID
	case ModerationSourceAIGateway:
		return m.UpstreamID
	}
	return 0
}

// Configured reports whether the slot selects a source-managed connection.
func (m ModerationModel) Configured() bool {
	return m.ResourceID() > 0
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
type ModerationModelSafetyConfig struct {
	Enabled   bool            `json:"enabled"`
	Mode      string          `json:"mode"`
	TimeoutMS int             `json:"timeout_ms"`
	Model     ModerationModel `json:"model"`
}

type ModerationInjectionConfig struct {
	Enabled       bool            `json:"enabled"`
	Model         ModerationModel `json:"model"`
	Mode          string          `json:"mode"`
	RiskThreshold float64         `json:"risk_threshold"`
	TimeoutMS     int             `json:"timeout_ms"`
}

// ModerationAliyunConfig is the database-managed Aliyun Green connection.
// AccessKeyID and AccessKeySecret are accepted on save and never returned;
// display-only masked previews are exposed via AccessKeyIDMasked and
// AccessKeySecretMasked, consistent with AIGateway upstream credentials.
type ModerationAliyunConfig struct {
	Region                    string `json:"region"`
	Endpoint                  string `json:"endpoint"`
	EnableSSL                 bool   `json:"enable_ssl"`
	OSSBucket                 string `json:"oss_bucket"`
	AccessKeyID               string `json:"access_key_id,omitempty"`
	AccessKeySecret           string `json:"access_key_secret,omitempty"`
	AccessKeyIDMasked         string `json:"access_key_id_masked,omitempty"`
	AccessKeySecretMasked     string `json:"access_key_secret_masked,omitempty"`
	ClearCredentials          bool   `json:"clear_credentials,omitempty"`
	CredentialConfigured      bool   `json:"credential_configured"`
	ImageCheckEnable          bool   `json:"image_check_enable"`
	ImageCheckScenario        string `json:"image_check_scenario"`
	ImageCheckMaxRefsPerItem  int    `json:"image_check_max_refs"`
	MediaModerationEnable     bool   `json:"media_moderation_enable"`
	MediaModerationMaxRefs    int    `json:"media_moderation_max_refs"`
	ModerationPollSeconds     int    `json:"moderation_poll_seconds"`
	ModerationWorkflowSeconds int    `json:"moderation_workflow_seconds"`
}

// ModerationSlotStatus reports whether a configured slot currently resolves to
// a usable connection.
type ModerationSlotStatus struct {
	Ready    bool   `json:"ready"`
	Degraded bool   `json:"degraded"`
	Message  string `json:"message,omitempty"`
}

type ModerationConfig struct {
	Revision            int64                           `json:"revision"`
	AppliedRevision     int64                           `json:"applied_revision"`
	AppliedAt           int64                           `json:"applied_at,omitempty"`
	ReloadIntervalMS    int64                           `json:"reload_interval_ms"`
	Enabled             bool                            `json:"enabled"`
	CheckChain          []string                        `json:"check_chain"`
	Guard               ModerationGuardConfig           `json:"guard"`
	ModelSafety         *ModerationModelSafetyConfig    `json:"model_safety,omitempty"`
	PromptInjection     ModerationInjectionConfig       `json:"prompt_injection"`
	Aliyun              ModerationAliyunConfig          `json:"aliyun"`
	StaticDict          string                          `json:"static_dict"`
	StreamCheckMode     string                          `json:"stream_check_mode"`
	AsyncBufferMaxChars int                             `json:"async_buffer_max_chars"`
	MaxContentLength    int                             `json:"max_content_length"`
	PromptMaxChunks     int                             `json:"prompt_max_chunks"`
	SlotStatus          map[string]ModerationSlotStatus `json:"slot_status,omitempty"`
}

// ModerationConfigInput distinguishes optional sections omitted by older
// Portal versions from explicitly supplied empty values. The embedded
// ModerationConfig provides every policy field; the outer pointer fields win
// during JSON decoding when the section is present.
type ModerationConfigInput struct {
	ModerationConfig
	Aliyun     *ModerationAliyunConfig `json:"aliyun,omitempty"`
	StaticDict *string                 `json:"static_dict,omitempty"`
}

// Config resolves omitted optional sections against the currently stored
// values, preserving them during a rolling upgrade.
func (in ModerationConfigInput) Config(currentAliyun ModerationAliyunConfig, currentDict string) ModerationConfig {
	cfg := in.ModerationConfig
	if in.Aliyun != nil {
		cfg.Aliyun = *in.Aliyun
	} else {
		cfg.Aliyun = currentAliyun
	}
	if in.StaticDict != nil {
		cfg.StaticDict = *in.StaticDict
	} else {
		cfg.StaticDict = currentDict
	}
	return cfg
}

// ModerationConfigView exposes only the model names of the available deployment connections.
type ModerationConfigView struct {
	ModerationConfig
	DeploymentModels map[string]string `json:"deployment_models"`
}

// ModerationConnection is an administrator-managed moderation endpoint with an
// encrypted bearer token. The token itself is never returned.
type ModerationConnection struct {
	ID                   int64    `json:"id"`
	Name                 string   `json:"name"`
	URL                  string   `json:"url"`
	Model                string   `json:"model"`
	Protocols            []string `json:"protocols"`
	Enabled              bool     `json:"enabled"`
	CredentialConfigured bool     `json:"credential_configured"`
	CreatedAt            int64    `json:"created_at,omitempty"`
	UpdatedAt            int64    `json:"updated_at,omitempty"`
}

// ModerationConnectionInput is the write shape for a moderation connection.
// Token is write-only; omit it to keep the stored credential, or set
// ClearToken to remove it.
type ModerationConnectionInput struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Model      string   `json:"model"`
	Protocols  []string `json:"protocols"`
	Enabled    bool     `json:"enabled"`
	Token      string   `json:"token,omitempty"`
	ClearToken bool     `json:"clear_token,omitempty"`
}
