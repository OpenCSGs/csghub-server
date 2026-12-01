package types

// AgentSubstrateMetadataKey holds the Substrate actor reference on agent
// instance metadata. Substrate sandboxes have no deploy row, so the API and the
// AI Gateway both resolve the actor from this key.
const AgentSubstrateMetadataKey = "substrate"

// AgentSubstrateActorRef is the server-owned reference stored under
// AgentSubstrateMetadataKey. ActorName is the name the API passes to the
// runner (the runner adds its ActorNamePrefix). UID fences the actor: a delete
// and recreate under the same name yields a new UID.
type AgentSubstrateActorRef struct {
	ClusterID   string
	ActorName   string
	UID         string
	TemplateRef string
	// CreateID names the create that made the actor's clone templates; the
	// runner delete keeps templates another create wrote. Empty on actors
	// created before it was recorded.
	CreateID string
}

// Metadata returns the value stored under AgentSubstrateMetadataKey.
func (r AgentSubstrateActorRef) Metadata() map[string]any {
	return map[string]any{
		"cluster_id":   r.ClusterID,
		"actor_name":   r.ActorName,
		"uid":          r.UID,
		"template_ref": r.TemplateRef,
		"create_id":    r.CreateID,
	}
}

// AgentSubstrateActorRefFromMetadata reads the reference from instance
// metadata. It reports false unless cluster, actor name and uid are all set.
func AgentSubstrateActorRefFromMetadata(metadata map[string]any) (AgentSubstrateActorRef, bool) {
	raw, ok := metadata[AgentSubstrateMetadataKey].(map[string]any)
	if !ok {
		return AgentSubstrateActorRef{}, false
	}
	field := func(key string) string {
		value, _ := raw[key].(string)
		return value
	}
	ref := AgentSubstrateActorRef{
		ClusterID:   field("cluster_id"),
		ActorName:   field("actor_name"),
		UID:         field("uid"),
		TemplateRef: field("template_ref"),
		CreateID:    field("create_id"),
	}
	if ref.ClusterID == "" || ref.ActorName == "" || ref.UID == "" {
		return AgentSubstrateActorRef{}, false
	}
	return ref, true
}
