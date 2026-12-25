package types

import "testing"

func TestAgentPublicationStateDeployed(t *testing.T) {
	for state, want := range map[AgentPublicationState]bool{
		"":                                       true,
		AgentPublicationStateDeployed:            true,
		AgentPublicationStateUndeployed:          false,
		AgentPublicationStateDeploying:           false,
		AgentPublicationStateNeedsReconciliation: false,
		AgentPublicationStateDeleting:            false,
	} {
		if got := state.Deployed(); got != want {
			t.Errorf("%q.Deployed() = %v, want %v", state, got, want)
		}
	}
}

func TestAgentPublicationStateUnpublished(t *testing.T) {
	for state, want := range map[AgentPublicationState]bool{
		"":                                       false,
		AgentPublicationStateDeployed:            false,
		AgentPublicationStateUndeployed:          true,
		AgentPublicationStateDeploying:           false,
		AgentPublicationStateNeedsReconciliation: false,
		AgentPublicationStateDeleting:            true,
	} {
		if got := state.Unpublished(); got != want {
			t.Errorf("%q.Unpublished() = %v, want %v", state, got, want)
		}
	}
}
