package component

import (
	"context"
	"fmt"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// Personal namespace credentials authenticate their owner. Organization keys
// retain the issuer identity, so that account must also be able to sign in.
func (c *accessTokenComponentImpl) checkTokenAccount(ctx context.Context, token *database.AccessToken) (*database.User, bool, error) {
	if token == nil || (!token.ExpiredAt.IsZero() && !token.ExpiredAt.After(time.Now())) {
		return nil, false, errorx.ErrNotFound
	}
	if token.Application == types.AccessTokenAppAIGateway && token.NsUUID != "" {
		if c.nsStore == nil {
			return nil, false, fmt.Errorf("API key namespace store is unavailable")
		}
		namespace, err := c.nsStore.FindByUUID(ctx, token.NsUUID)
		if err != nil {
			return nil, false, fmt.Errorf("resolve API key namespace: %w", err)
		}
		if namespace.NamespaceType == database.OrgNamespace {
			return token.User, true, checkCredentialOwner(token.User)
		}
		if namespace.NamespaceType != database.UserNamespace || namespace.User.ID == 0 || namespace.User.ID != namespace.UserID || namespace.User.UUID == "" {
			return nil, false, errorx.ErrUserNotFound
		}
		return &namespace.User, false, checkCredentialOwner(&namespace.User)
	}
	return token.User, false, checkCredentialOwner(token.User)
}

func checkCredentialOwner(u *database.User) error {
	if u == nil || u.LoginFrozen || !u.DeletedAt.IsZero() {
		return errorx.ErrInvalidAuthHeader
	}
	return u.CheckAccountStatus()
}
