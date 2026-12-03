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
