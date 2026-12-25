package types

// AgentSandboxProviderKind is persisted in agent_instances.sandbox_provider.
type AgentSandboxProviderKind string

const (
	AgentSandboxProviderAgentSandbox   AgentSandboxProviderKind = "agent_sandbox"
	AgentSandboxProviderAgentSubstrate AgentSandboxProviderKind = "agent_substrate"
)

// Known reports whether k names a sandbox provider.
func (k AgentSandboxProviderKind) Known() bool {
	return k == AgentSandboxProviderAgentSandbox || k == AgentSandboxProviderAgentSubstrate
}

// AgentSandboxProviderCapability reports which sandbox providers new agent
// instances may use. SubstrateEnabledTypes lists the agent types opted into
// Agent Substrate; it is empty while SubstrateEnabled is false.
type AgentSandboxProviderCapability struct {
	SubstrateEnabled      bool     `json:"substrate_enabled"`
	SubstrateEnabledTypes []string `json:"substrate_enabled_types"`
}

type (
	AgentSandboxEnsureResult   = SandboxV2EnsurePersistentResult
	AgentSandboxInspectRequest = SandboxV2InspectPersistentRequest
	AgentSandboxDeleteRequest  = SandboxV2DeletePersistentRequest
)

// AgentSandboxEnsureRequest ensures the sandbox of one allocation. The
// embedded Sandbox V2 request carries the fields both providers share; the
// remaining fields are read only by Agent Substrate.
type AgentSandboxEnsureRequest struct {
	SandboxV2EnsurePersistentRequest
	// TemplateAgentType and TemplateVersion identify the runtime profile
	// version the logical agent's blueprint was resolved from, which names the
	// Agent Substrate base template (AgentSubstrateTemplateName).
	TemplateAgentType string
	TemplateVersion   string
	// Credentials declares the env keys whose values are credentials, and
	// CredentialOwner is the user whose credentials the egress gateway injects.
	// Sandbox V2 receives the resolved values in Env instead.
	Credentials     []AgentCredentialBinding
	CredentialOwner string
}

// AgentSandboxCreateRequest creates a standalone sandbox. The embedded Sandbox
// V2 request carries the fields both providers share; the remaining fields are
// read only by the providers that need them.
type AgentSandboxCreateRequest struct {
	SandboxV2CreateRequest
	// TemplateAgentType and TemplateVersion identify the runtime profile
	// version the sandbox is created from. Agent Substrate derives its base
	// template name from them (AgentSubstrateTemplateName).
	TemplateAgentType string
	TemplateVersion   string
	// Credentials declares the env keys whose values are credentials. Sandbox
	// V2 keeps the resolved values already in Env; Agent Substrate replaces
	// them with placeholders and injects the credential at egress.
	Credentials []AgentCredentialBinding
	// Record names the agent instance the create is for. Agent Substrate
	// records the create on a deploying instance row before it calls the
	// runner, so a create whose outcome is lost can be found and cleaned up.
	// Sandbox V2 ignores it.
	Record *AgentSandboxCreateRecord
}

// AgentSandboxCreateRecord is what a provider records about the agent
// instance before its create starts.
type AgentSandboxCreateRecord struct {
	InstanceType string
	Name         string
	BuiltIn      bool
	// DraftID is the draft row a draft run records its create on, instead of
	// a new row. The draft row is never deleted when the create fails.
	DraftID int64
}

// AgentSandboxCreateResult is the outcome of a standalone create. DeployID is
// set by providers that keep a deploy row; Metadata holds provider-owned keys
// the caller stores on the agent instance. RecordID is the instance row the
// provider recorded before the create; the caller saves the instance onto it.
type AgentSandboxCreateResult struct {
	DeployID int64
	Metadata map[string]any
	RecordID int64
}

// AgentCredentialBinding binds one sandbox env key to a named user credential
// sent on one outbound header.
type AgentCredentialBinding struct {
	// EnvKey is the sandbox env key that carries the credential, for example
	// CSGCLAW_LLM_API_KEY.
	EnvKey string
	// Credential names the user credential. New bindings use
	// AgentCredentialAgentToken, the unified short-lived token accepted by both
	// CSGHub Server and AI Gateway. AgentCredentialAPIKey and
	// AgentCredentialAccessToken are retained for rolling compatibility.
	Credential string
	// Header and Prefix describe how the client sends the value, for example
	// "Authorization" and "Bearer ".
	Header string
	Prefix string
	// Scheme is "https" or "http", taken from the target URL. "http" is
	// accepted only for in-cluster hosts.
	Scheme string
	// Hostnames are the destination hosts the credential is sent to; never "*".
	Hostnames []string
}

const (
	// AgentCredentialAPIKey is the user's built-in AI Gateway API key. It is
	// retained for rolling compatibility; new bindings use
	// AgentCredentialAgentToken.
	AgentCredentialAPIKey = "api-key"
	// AgentCredentialAccessToken is the user's CSGHub access token (a git-app
	// token, as Sandbox V2 uses), accepted by the CSGHub server API. It is
	// retained for rolling compatibility; new bindings use
	// AgentCredentialAgentToken.
	AgentCredentialAccessToken = "access-token"
	// AgentCredentialAgentToken is the unified short-lived agent token accepted
	// by both CSGHub Server and AI Gateway. It replaces the separate API key and
	// access token bindings.
	AgentCredentialAgentToken = "agent-token"
)

// AgentSandboxRef identifies a hosted sandbox by its principal and name.
// InstanceType is the agent instance type; providers that keep their
// reference on the agent instance use it to find the instance row.
type AgentSandboxRef struct {
	UserUUID     string
	SandboxName  string
	InstanceType string
}
