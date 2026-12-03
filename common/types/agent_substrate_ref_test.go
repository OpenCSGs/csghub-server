package types

import (
	"reflect"
	"testing"
)

func TestAgentSubstrateActorRefRoundTrip(t *testing.T) {
	ref := AgentSubstrateActorRef{ClusterID: "c1", ActorName: "box", UID: "uid-1", TemplateRef: "s-csgclaw-v1", CreateID: "create-1"}
	got, ok := AgentSubstrateActorRefFromMetadata(map[string]any{AgentSubstrateMetadataKey: ref.Metadata()})
	if !ok || !reflect.DeepEqual(got, ref) {
		t.Fatalf("round trip = %+v, %v; want %+v", got, ok, ref)
	}
}

func TestAgentSubstrateActorRefFromMetadataRequiresIdentity(t *testing.T) {
	for name, metadata := range map[string]map[string]any{
		"nil metadata":    nil,
		"wrong type":      {AgentSubstrateMetadataKey: "c1/box"},
		"missing uid":     {AgentSubstrateMetadataKey: map[string]any{"cluster_id": "c1", "actor_name": "box"}},
		"missing name":    {AgentSubstrateMetadataKey: map[string]any{"cluster_id": "c1", "uid": "u"}},
		"missing cluster": {AgentSubstrateMetadataKey: map[string]any{"actor_name": "box", "uid": "u"}},
	} {
		if _, ok := AgentSubstrateActorRefFromMetadata(metadata); ok {
			t.Errorf("%s: expected no reference", name)
		}
	}
}
