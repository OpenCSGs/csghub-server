package types

// AgentSandboxProviderKind is persisted in agent_instances.sandbox_provider.
type AgentSandboxProviderKind string

const (
	AgentSandboxProviderAgentSandbox   AgentSandboxProviderKind = "agent_sandbox"
	AgentSandboxProviderAgentSubstrate AgentSandboxProviderKind = "agent_substrate"
)

type (
	AgentSandboxEnsureRequest  = SandboxV2EnsurePersistentRequest
	AgentSandboxEnsureResult   = SandboxV2EnsurePersistentResult
	AgentSandboxInspectRequest = SandboxV2InspectPersistentRequest
	AgentSandboxDeleteRequest  = SandboxV2DeletePersistentRequest
)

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
}

// AgentSandboxCreateResult is the outcome of a standalone create. DeployID is
// set by providers that keep a deploy row; Metadata holds provider-owned keys
// the caller stores on the agent instance.
type AgentSandboxCreateResult struct {
	DeployID int64
	Metadata map[string]any
}

// AgentCredentialBinding binds one sandbox env key to a named user credential
// sent on one outbound header.
type AgentCredentialBinding struct {
	// EnvKey is the sandbox env key that carries the credential, for example
	// CSGCLAW_LLM_API_KEY.
	EnvKey string
	// Credential names the user credential: AgentCredentialAPIKey or
	// AgentCredentialAccessToken.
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
	// AgentCredentialAPIKey is the user's built-in AI Gateway API key.
	AgentCredentialAPIKey = "api-key"
	// AgentCredentialAccessToken is the user's CSGHub access token (a git-app
	// token, as Sandbox V2 uses), accepted by the CSGHub server API.
	AgentCredentialAccessToken = "access-token"
)

// AgentSandboxRef identifies a hosted sandbox by its principal and name.
// InstanceType is the agent instance type; providers that keep their
// reference on the agent instance use it to find the instance row.
type AgentSandboxRef struct {
	UserUUID     string
	SandboxName  string
	InstanceType string
}
