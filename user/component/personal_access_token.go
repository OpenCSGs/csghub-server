package component

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// PersonalAccessTokenComponent manages Git access tokens owned by the signed-in user.
type PersonalAccessTokenComponent interface {
	ListPersonal(ctx context.Context, username string) ([]types.PersonalAccessToken, error)
	CreatePersonal(ctx context.Context, username string, settings types.PersonalAccessTokenSettings) (types.PersonalAccessTokenSecret, error)
	EditPersonal(ctx context.Context, username string, id int64, edit types.PersonalAccessTokenEdit) error
	SetPersonalActive(ctx context.Context, username string, id int64, active bool) error
	RotatePersonal(ctx context.Context, username string, id int64) (types.PersonalAccessTokenSecret, error)
	DeletePersonal(ctx context.Context, username string, id int64) error
}

// ListPersonal returns a masked projection of both enabled and disabled tokens.
func (c *accessTokenComponentImpl) ListPersonal(ctx context.Context, username string) ([]types.PersonalAccessToken, error) {
	id, err := c.personalTokenOwner(ctx, username)
	if err != nil {
		return nil, err
	}
	tokens, err := c.personal.ListPersonal(ctx, id)
	if err != nil {
		return nil, err
	}
	result := make([]types.PersonalAccessToken, 0, len(tokens))
	for _, token := range tokens {
		item := types.PersonalAccessToken{
			ID: token.ID, Name: token.Name, Token: maskToken(token.Token),
			CreatedAt: token.CreatedAt, IsActive: token.IsActive,
		}
		if !token.ExpiredAt.IsZero() {
			item.ExpiredAt = &token.ExpiredAt
		}
		result = append(result, item)
	}
	return result, nil
}

// CreatePersonal validates metadata and returns the generated secret once.
func (c *accessTokenComponentImpl) CreatePersonal(ctx context.Context, username string, settings types.PersonalAccessTokenSettings) (types.PersonalAccessTokenSecret, error) {
	name, err := validatePersonalTokenName(settings.Name)
	if err != nil {
		return types.PersonalAccessTokenSecret{}, err
	}
	req := types.CreateUserTokenRequest{Username: username, TokenName: name, Application: types.AccessTokenAppGit}
	if settings.ExpiredAt != nil {
		if settings.ExpiredAt.IsZero() {
			return types.PersonalAccessTokenSecret{}, errorx.ReqParamInvalid(errors.New("expiration must be in the future"), nil)
		}
		req.ExpiredAt = *settings.ExpiredAt
	}
	token, err := c.Create(ctx, &req)
	if err != nil {
		return types.PersonalAccessTokenSecret{}, err
	}
	return types.PersonalAccessTokenSecret{Token: token.Token}, nil
}

// EditPersonal updates only the supplied metadata without changing the secret or status.
func (c *accessTokenComponentImpl) EditPersonal(ctx context.Context, username string, id int64, edit types.PersonalAccessTokenEdit) error {
	if edit.ExpirationProvided && edit.ExpiredAt != nil {
		if err := validateTokenExpiration(*edit.ExpiredAt); err != nil {
			return err
		}
	}
	if edit.Name == nil && !edit.ExpirationProvided {
		return errorx.ReqParamInvalid(errors.New("name or expiration is required"), nil)
	}
	if edit.Name != nil {
		name, err := validatePersonalTokenName(*edit.Name)
		if err != nil {
			return err
		}
		edit.Name = &name
	}
	owner, err := c.personalTokenOwner(ctx, username)
	if err != nil {
		return err
	}
	return c.personal.EditPersonal(ctx, owner, id, edit)
}

// SetPersonalActive changes the selected token's availability without changing its value.
func (c *accessTokenComponentImpl) SetPersonalActive(ctx context.Context, username string, id int64, active bool) error {
	owner, err := c.personalTokenOwner(ctx, username)
	if err != nil {
		return err
	}
	return c.personal.SetPersonalActive(ctx, owner, id, active)
}

// RotatePersonal replaces and returns only the selected token's secret.
func (c *accessTokenComponentImpl) RotatePersonal(ctx context.Context, username string, id int64) (types.PersonalAccessTokenSecret, error) {
	owner, err := c.personalTokenOwner(ctx, username)
	if err != nil {
		return types.PersonalAccessTokenSecret{}, err
	}
	value := c.genUnique()
	if err := c.personal.RotatePersonal(ctx, owner, id, types.PersonalTokenRotation{Value: value}); err != nil {
		return types.PersonalAccessTokenSecret{}, err
	}
	return types.PersonalAccessTokenSecret{Token: value}, nil
}

// DeletePersonal removes the selected token from the owning user's inventory.
func (c *accessTokenComponentImpl) DeletePersonal(ctx context.Context, username string, id int64) error {
	owner, err := c.personalTokenOwner(ctx, username)
	if err != nil {
		return err
	}
	return c.personal.DeletePersonal(ctx, owner, id)
}

// personalTokenOwner resolves the authenticated username to the token ownership key.
func (c *accessTokenComponentImpl) personalTokenOwner(ctx context.Context, username string) (int64, error) {
	user, err := c.us.FindByUsername(ctx, username)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return 0, errorx.ErrNotFound
	}
	return user.ID, err
}

// validatePersonalTokenName accepts human-readable names without line and null characters.
func validatePersonalTokenName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 128 || strings.ContainsAny(raw, "\r\n\x00") {
		return "", errorx.ReqParamInvalid(errors.New("name must contain 1 to 128 characters without line breaks or null characters"), nil)
	}
	return name, nil
}

// refreshActivePersonalToken keeps the legacy name-based Git route compatible
// with the new active, disabled and historical-rotation states.
func (c *accessTokenComponentImpl) refreshActivePersonalToken(ctx context.Context, req *types.RefreshTokenReq) (types.CheckAccessTokenResp, error) {
	user, err := c.us.FindByUsername(ctx, req.Username)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return types.CheckAccessTokenResp{}, errorx.ErrNotFound
	}
	if err != nil {
		return types.CheckAccessTokenResp{}, err
	}
	token, err := c.personal.RefreshActivePersonalByName(ctx, user.ID, req.TokenName, types.PersonalTokenRotation{
		Value: c.genUnique(), RequestedExpiry: req.NewExpiredAt, ClearExpiration: req.ClearExpiration,
	})
	if err != nil {
		return types.CheckAccessTokenResp{}, err
	}
	token.User = &user
	return refreshedAccessToken(token), nil
}

// resolveGitTokenAfterCreationConflict reads the current inventory from the writer.
// Concurrent callers try the same free name and reuse the winner's token.
func (c *accessTokenComponentImpl) resolveGitTokenAfterCreationConflict(ctx context.Context, req types.CreateUserTokenRequest, creationErr error) (string, error) {
	owner, err := c.personalTokenOwner(ctx, req.Username)
	if err != nil {
		return "", err
	}
	preferredName := req.TokenName
	for {
		tokens, err := c.personal.ListPersonal(ctx, owner)
		if err != nil {
			return "", err
		}
		names := make(map[string]struct{}, len(tokens))
		now := time.Now()
		for _, token := range tokens {
			if token.IsActive && (token.ExpiredAt.IsZero() || token.ExpiredAt.After(now)) {
				return token.Token, nil
			}
			names[token.Name] = struct{}{}
		}
		if errors.Is(creationErr, errorx.ErrAccessTokenLimitReached) {
			return "", creationErr
		}

		// Allocate a separate credential without changing the reserved token.
		req.TokenName = preferredName
		for suffix := 2; ; suffix++ {
			if _, taken := names[req.TokenName]; !taken {
				break
			}
			req.TokenName = fmt.Sprintf("%s-%d", preferredName, suffix)
		}
		token, err := c.Create(ctx, &req)
		if err == nil {
			return token.Token, nil
		}
		if !errors.Is(err, errorx.ErrAccessTokenNameExists) && !errors.Is(err, errorx.ErrAccessTokenLimitReached) {
			return "", err
		}
		creationErr = err
	}
}
