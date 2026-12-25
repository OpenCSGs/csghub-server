package types

import "time"

// UserTokenRevocationRequest contains only identities resolved by the administrator route.
type UserTokenRevocationRequest struct {
	UserUUID     string
	OperatorUUID string
}

type UserTokenRevocation struct {
	UserUUID               string    `json:"user_uuid"`
	ValidAfter             time.Time `json:"tokens_valid_after"`
	Revoked                int64     `json:"revoked_personal_tokens"`
	OrganizationKeys       int64     `json:"affected_organization_keys"`
	RevokedOAuthSessionIDs []string  `json:"-"`
}

type CasdoorFreezeResult struct {
	UserUUID string                   `json:"user_uuid"`
	Frozen   bool                     `json:"frozen"`
	Ban      *UserAccountStatusResult `json:"ban,omitempty"`
}
