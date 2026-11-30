package component

import (
	"context"

	"opencsg.com/csghub-server/common/types"
)

// UserIdentityResolver resolves a sandbox owner identifier (username or
// UUID) to the user record the credential lookups key on. UserComponent
// satisfies it. Declared in a shared (edition-neutral) file because the CE
// router stub references the type in its signature.
type UserIdentityResolver interface {
	GetInternal(ctx context.Context, userNameOrUUID string, useUUID bool) (*types.User, error)
}
