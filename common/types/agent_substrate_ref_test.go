package types

import (
	"reflect"
	"testing"
)

func TestAgentSubstrateActorRefRoundTrip(t *testing.T) {
	ref := AgentSubstrateActorRef{ClusterID: "c1", ActorName: "box", UID: "uid-1", TemplateRef: "csgclaw-v1", CreateID: "create-1"}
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

func TestAgentSubstratePendingCreateFromMetadata(t *testing.T) {
	pending := AgentSubstrateActorRef{ClusterID: "c1", ActorName: "box", TemplateRef: "csgclaw-v1", CreateID: "create-1"}
	got, ok := AgentSubstratePendingCreateFromMetadata(map[string]any{AgentSubstrateMetadataKey: pending.Metadata()})
	if !ok || !reflect.DeepEqual(got, pending) {
		t.Fatalf("pending = %+v, %v; want %+v", got, ok, pending)
	}
	if _, ok := AgentSubstrateActorRefFromMetadata(map[string]any{AgentSubstrateMetadataKey: pending.Metadata()}); ok {
		t.Error("a pending create must not read as a created actor")
	}
	created := pending
	created.UID = "uid-1"
	for name, metadata := range map[string]map[string]any{
		"created actor":     {AgentSubstrateMetadataKey: created.Metadata()},
		"missing create id": {AgentSubstrateMetadataKey: map[string]any{"cluster_id": "c1", "actor_name": "box"}},
		"missing cluster":   {AgentSubstrateMetadataKey: map[string]any{"actor_name": "box", "create_id": "create-1"}},
		"nil metadata":      nil,
	} {
		if _, ok := AgentSubstratePendingCreateFromMetadata(metadata); ok {
			t.Errorf("%s: expected no pending create", name)
		}
	}
}

// A draft run's pending create keeps its marker; other references carry none.
func TestAgentSubstrateDraftRunRoundTrip(t *testing.T) {
	pending := AgentSubstrateActorRef{ClusterID: "c1", ActorName: "box", CreateID: "create-1", DraftRun: true}
	got, ok := AgentSubstratePendingCreateFromMetadata(map[string]any{AgentSubstrateMetadataKey: pending.Metadata()})
	if !ok || !got.DraftRun {
		t.Fatalf("pending = %+v, %v; want a draft run", got, ok)
	}
	if _, present := (AgentSubstrateActorRef{ClusterID: "c1", ActorName: "box", UID: "u"}).Metadata()["draft_run"]; present {
		t.Error("a reference that is not a draft run must not carry the marker")
	}
}
