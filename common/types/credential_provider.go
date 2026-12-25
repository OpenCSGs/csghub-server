package types

// ResolveCredentialRequest carries the parsed transport inputs for resolving
// one Agent Substrate egress credential URI on behalf of an attested actor.
type ResolveCredentialRequest struct {
	URI           string
	ActorSPIFFEID string
}
