package types

// AgentSubstrateMetadataKey holds the Substrate actor reference on agent
// instance metadata. Standalone Substrate sandboxes have no deploy row, so the
// API and the AI Gateway both resolve the actor from this key. Allocation
// sandboxes have no deploy row either: their actor uid is the allocation's
// runtime_ref, resolved through agent_substrate_actors.
const AgentSubstrateMetadataKey = "substrate"

// AgentSubstrateRuntimeFramework is the runtime_framework of the deploy rows
// that allocations on Agent Substrate wrote before agent_substrate_actors.
// Nothing writes it now; readers use it to refuse such a row explicitly.
const AgentSubstrateRuntimeFramework = "agent-substrate"

// AgentSubstrateActorRef is the server-owned reference stored under
// AgentSubstrateMetadataKey. ActorName is the name the API passes to the
// runner and the Substrate actor's name. UID fences the actor: a delete and
// recreate under the same name yields a new UID.
type AgentSubstrateActorRef struct {
	ClusterID   string
	ActorName   string
	UID         string
	TemplateRef string
	// CreateID names the create that made the actor's clone templates; the
	// runner delete keeps templates another create wrote. Empty on actors
	// created before it was recorded.
	CreateID string
	// DraftRun marks a pending create a draft run recorded on its draft row:
	// a failed one returns the row to undeployed instead of deleting it.
	DraftRun bool
}

// Metadata returns the value stored under AgentSubstrateMetadataKey.
func (r AgentSubstrateActorRef) Metadata() map[string]any {
	metadata := map[string]any{
		"cluster_id":   r.ClusterID,
		"actor_name":   r.ActorName,
		"uid":          r.UID,
		"template_ref": r.TemplateRef,
		"create_id":    r.CreateID,
	}
	if r.DraftRun {
		metadata["draft_run"] = true
	}
	return metadata
}

// AgentSubstrateActorRefFromMetadata reads the reference from instance
// metadata. It reports false unless cluster, actor name and uid are all set.
func AgentSubstrateActorRefFromMetadata(metadata map[string]any) (AgentSubstrateActorRef, bool) {
	ref, ok := agentSubstrateRefFields(metadata)
	if !ok || ref.ClusterID == "" || ref.ActorName == "" || ref.UID == "" {
		return AgentSubstrateActorRef{}, false
	}
	return ref, true
}

// AgentSubstratePendingCreateFromMetadata reads the reference an instance
// records before its create reaches the runner: cluster, actor name and
// create ID, with no uid yet. It reports false for a created actor's
// reference, which has a uid, and for anything without a create ID.
func AgentSubstratePendingCreateFromMetadata(metadata map[string]any) (AgentSubstrateActorRef, bool) {
	ref, ok := agentSubstrateRefFields(metadata)
	if !ok || ref.ClusterID == "" || ref.ActorName == "" || ref.CreateID == "" || ref.UID != "" {
		return AgentSubstrateActorRef{}, false
	}
	return ref, true
}

// agentSubstrateRefFields reads the stored reference fields as they are.
func agentSubstrateRefFields(metadata map[string]any) (AgentSubstrateActorRef, bool) {
	raw, ok := metadata[AgentSubstrateMetadataKey].(map[string]any)
	if !ok {
		return AgentSubstrateActorRef{}, false
	}
	field := func(key string) string {
		value, _ := raw[key].(string)
		return value
	}
	return AgentSubstrateActorRef{
		ClusterID:   field("cluster_id"),
		ActorName:   field("actor_name"),
		UID:         field("uid"),
		TemplateRef: field("template_ref"),
		CreateID:    field("create_id"),
		DraftRun:    raw["draft_run"] == true,
	}, true
}
