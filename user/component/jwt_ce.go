//go:build !ee && !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func (c *jwtComponentImpl) loginClaims(u *database.User) *types.JWTClaims {
	return c.buildClaims(u, c.currentTime().Add(c.ValidTime))
}

func (c *jwtComponentImpl) refreshClaims(_ *types.JWTClaims, u *database.User) *types.JWTClaims {
	return c.loginClaims(u)
}

func (c *jwtComponentImpl) recordAdminLoginActivity(_ context.Context, _ *database.User, _ string) error {
	return nil
}

func (c *jwtComponentImpl) verifyAdminSessionActivity(_ context.Context, _ *database.User, _ string) error {
	return nil
}

func (c *jwtComponentImpl) touchAdminSessionActivity(_ context.Context, _ *database.User, _ string) error {
	return nil
}
