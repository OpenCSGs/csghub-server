package component

import (
	"context"
	"errors"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// Zero represents a permanent credential in storage. Transport decoding
// distinguishes a deliberate null from an invalid zero timestamp.
func validateTokenExpiration(at time.Time) error {
	if !at.IsZero() && !at.After(time.Now()) {
		return errorx.ReqParamInvalid(errors.New("expiration must be in the future"), nil)
	}
	return nil
}

// IDE login historically accepts the first usable Starship credential. Only
// rotate an expired active credential for this IDE's reserved personal name.
func (c *accessTokenComponentImpl) resolveIDEToken(ctx context.Context, username, name string) (string, error) {
	app := types.AccessTokenAppStarship
	tokens, err := c.ts.FindByUser(ctx, username, string(app))
	if err != nil {
		return "", err
	}
	now := time.Now()
	var stale *database.AccessToken
	for i := range tokens {
		key := &tokens[i]
		if !personalIDEKey(key) {
			continue
		}
		if key.ExpiredAt.IsZero() || key.ExpiredAt.After(now) {
			return key.Token, nil
		}
		if stale == nil && key.Name == name {
			stale = key
		}
	}
	if stale == nil {
		key, err := c.Create(ctx, &types.CreateUserTokenRequest{Username: username, Application: app, TokenName: name})
		if err != nil {
			return "", err
		}
		return key.Token, nil
	}
	// Refresh compares the exact row and active flag under the owner's lock.
	key, err := c.ts.Refresh(ctx, stale, c.genUnique(), time.Time{})
	if err == nil {
		return key.Token, nil
	}
	// A second login may have rotated that row. Reuse its replacement only
	// after checking the same owner, scope and name. Never retry the write.
	winner, readErr := c.ts.FindByTokenName(ctx, username, name, string(app))
	if readErr == nil && personalIDEKey(winner) && winner.UserID == stale.UserID && winner.Name == stale.Name &&
		winner.ID > stale.ID && winner.Token != stale.Token &&
		(winner.ExpiredAt.IsZero() || winner.ExpiredAt.After(time.Now())) {
		return winner.Token, nil
	}
	return "", err
}

func personalIDEKey(key *database.AccessToken) bool {
	return key != nil && key.Application == types.AccessTokenAppStarship && key.NsUUID == "" &&
		key.IsActive && key.DeletedAt.IsZero() && key.Token != ""
}
