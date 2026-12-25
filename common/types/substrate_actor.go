package types

import (
	"context"
	"time"
)

const (
	ActorJWTEnrollmentAudience = "agent-control-plane/worker"
	ActorJWTEnrollmentTTL      = 300
)

type actorServiceKey struct{}

// WithActorService carries a service identity verified at the Actor trust boundary.
func WithActorService(ctx context.Context, service string) context.Context {
	return context.WithValue(ctx, actorServiceKey{}, service)
}

// ActorService is empty for ordinary user requests.
func ActorService(ctx context.Context) string {
	service, _ := ctx.Value(actorServiceKey{}).(string)
	return service
}

type ActorJWTSource struct {
	Audiences         []string `json:"audiences"`
	ExpirationSeconds int64    `json:"expiration_seconds"`
}

// CreateSubstrateActorReq creates a generic Agent Substrate actor from any Ready
// base template using an explicit substrate_actor compute resource profile.
type CreateSubstrateActorReq struct {
	// Populated by the authenticated HTTP handler, never from the request body.
	IdempotencyKey string `json:"-" swaggerignore:"true"`
	// Name is an optional caller-chosen actor name (DNS-1123 label). When omitted,
	// the server generates a unique name that fits the Substrate clone template limit.
	Name string `json:"name,omitempty"`
	// TemplateRef names a Ready base ActorTemplate in the target cluster.
	TemplateRef string `json:"template_ref" binding:"required"`
	// ResourceID references a SpaceResource with the substrate_actor scenario.
	ResourceID int64 `json:"resource_id" binding:"required"`
	// Env specifies per-actor environment variables injected into the clone template.
	// Keys prefixed with CSGHUB_RUNNER_ are rejected.
	Env map[string]string `json:"env,omitempty"`
	// Credentials declares egress-injected credentials for outbound HTTP/HTTPS calls.
	Credentials []SubstrateActorCredentialBinding `json:"credentials,omitempty"`
	// Volumes declares DurableDir mounts persisted across suspend/resume.
	Volumes []SubstrateActorVolumeMount `json:"volumes,omitempty"`
	// IdleTimeoutMin overrides the runner's idle suspend timeout: nil uses the
	// runner global default, 0 disables idle suspend, and positive values set the
	// timeout in minutes. Negative values are rejected.
	IdleTimeoutMin *int `json:"idle_timeout_min,omitempty"`
	// Port optionally overrides the application port the proxy routes to (0..65535).
	Port int `json:"port,omitempty"`
	// Start controls whether the runner starts the actor in the background after
	// creation. Nil defaults to true.
	Start *bool `json:"start,omitempty"`
	// Metadata carries optional caller labels recorded in audit logs.
	Metadata map[string]string `json:"metadata,omitempty"`
}

// SubstrateActorCredentialBinding declares one egress-gateway credential injection.
// The actor receives a non-secret placeholder in EnvKey; the egress gateway replaces
// Header with the caller's secret on matching outbound requests.
type SubstrateActorCredentialBinding struct {
	ActorJWT   *ActorJWTSource `json:"actor_jwt,omitempty"`
	EnvKey     string          `json:"env_key,omitempty"`
	Credential string          `json:"credential,omitempty"`
	Header     string          `json:"header" binding:"required"`
	Prefix     string          `json:"prefix,omitempty"`
	Hostnames  []string        `json:"hostnames" binding:"required"`
	Scheme     string          `json:"scheme,omitempty"`
}

// SubstrateActorVolumeMount declares one DurableDir volume mounted into the actor.
type SubstrateActorVolumeMount struct {
	Name      string `json:"name" binding:"required"`
	MountPath string `json:"mount_path" binding:"required"`
}

// ListSubstrateActorsReq filters and paginates a user's live Substrate actors.
type ListSubstrateActorsReq struct {
	ActorName   string `form:"actor_name"`
	TemplateRef string `form:"template_ref"`
	ClusterID   string `form:"cluster_id"`
	Page        int    `form:"page"`
	Per         int    `form:"per"`
}

// SubstrateActorActionReq carries optional execution flags for lifecycle actions
// such as suspend and restart.
type SubstrateActorActionReq struct {
	Background bool `json:"background,omitempty"`
}

// SubstrateActorResp combines the CSGHub actor record with live Substrate state.
type SubstrateActorResp struct {
	ID           int64     `json:"id"`
	ActorName    string    `json:"actor_name"`
	ActorUID     string    `json:"actor_uid"`
	ClusterID    string    `json:"cluster_id"`
	Atespace     string    `json:"atespace"`
	TemplateRef  string    `json:"template_ref"`
	ResourceID   *int64    `json:"resource_id,omitempty"`
	Phase        string    `json:"phase"`
	ProxyURL     string    `json:"proxy_url"`
	Node         string    `json:"node,omitempty"`
	WorkerPool   string    `json:"worker_pool,omitempty"`
	CrashMessage string    `json:"crash_message,omitempty"`
	Version      int64     `json:"version,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// SubstrateActorResource identifies a compatible profile without exposing pool internals.
type SubstrateActorResource struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ClusterID string `json:"cluster_id"`
}

// ImportSubstrateActorReq identifies a single operator-approved placement.
type ImportSubstrateActorReq struct {
	BindingID  string `json:"binding_id,omitempty"`
	ComputerID string `json:"computer_id,omitempty"`
	ActorUID   string `json:"actor_uid" binding:"required"`
}
