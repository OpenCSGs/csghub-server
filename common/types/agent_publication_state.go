package types

// AgentPublicationState is the publication lifecycle of an agent instance,
// persisted in agent_instances.publication_state. The values must match the
// agent_instances_publication_state_check constraint.
type AgentPublicationState string

const (
	AgentPublicationStateDeployed            AgentPublicationState = "deployed"
	AgentPublicationStateUndeployed          AgentPublicationState = "undeployed"
	AgentPublicationStateDeploying           AgentPublicationState = "deploying"
	AgentPublicationStateNeedsReconciliation AgentPublicationState = "needs_reconciliation"
	AgentPublicationStateDeleting            AgentPublicationState = "deleting"
)

// Deployed reports whether the agent is published. An empty state is a row
// written before the column existed and counts as deployed.
func (s AgentPublicationState) Deployed() bool {
	return s == "" || s == AgentPublicationStateDeployed
}

// Unpublished reports whether the agent has no live publication: a draft that
// was never deployed, or one being deleted.
func (s AgentPublicationState) Unpublished() bool {
	return s == AgentPublicationStateUndeployed || s == AgentPublicationStateDeleting
}
