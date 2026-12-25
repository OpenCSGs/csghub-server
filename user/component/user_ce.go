//go:build !ee && !saas

package component

import (
	"context"
	"errors"

	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type userEdition struct{}

func newSSOSigninErrorClassifier(*database.DB) func(context.Context, *rpc.SSOUserInfo, error) error {
	return nil
}

// manualVerificationUUID preserves the existing manual verification contract in CE.
func (uv *UserVerifyComponentImpl) manualVerificationUUID(_ context.Context, req *types.UserVerifyReq) (string, error) {
	return req.UUID, nil
}

// authorizeVerificationQuery preserves the existing CE verification access contract.
func (uv *UserVerifyComponentImpl) authorizeVerificationQuery(context.Context, string) error {
	return nil
}

func (c *userEdition) initEdition(*config.Config) error                         { return nil }
func (c *userEdition) enrichProfile(context.Context, *types.User)               {}
func (c *userComponentImpl) afterUserCreated(*database.User)                    {}
func (c *userComponentImpl) afterSSOUserCreated(*database.User)                 {}
func (c *userComponentImpl) afterSSOUserLogin(*database.User)                   {}
func (c *userComponentImpl) afterProfileUpdated(*database.User, *database.User) {}
func (c *userComponentImpl) checkContactUpdateRisk(context.Context, string, string, string) error {
	return nil
}

func (c *userComponentImpl) checkContactCodeRequestRisk(context.Context, string, string, string) error {
	return nil
}

// OAuthExchangeToken validates a Casdoor JWT access token and returns a
// locally issued JWT for the mapped user.
func (c *userComponentImpl) OAuthExchangeToken(ctx context.Context, req *types.OAuthExchangeTokenReq) (*types.OAuthExchangeTokenResp, error) {
	return nil, errors.New("not implemented")
}

// ChangeAccountStatus leaves account restrictions unavailable in CE.
func (c *userComponentImpl) ChangeAccountStatus(context.Context, types.ChangeUserAccountStatusReq) (*types.UserAccountStatusResult, error) {
	return nil, errorx.ErrNotFound
}

func (*userComponentImpl) RevokeTokens(context.Context, types.UserTokenRevocationRequest) (*types.UserTokenRevocation, error) {
	return nil, errorx.ErrNotFound
}

func (*userComponentImpl) SyncCasdoorFreeze(context.Context, types.UserTokenRevocationRequest) (*types.CasdoorFreezeResult, error) {
	return nil, errorx.ErrNotFound
}

// IsAgentCustomUISigninTarget leaves agent custom-UI signin redirects unavailable in CE.
func (c *userComponentImpl) IsAgentCustomUISigninTarget(context.Context, string) (bool, error) {
	return false, nil
}

// configureResourceStopJobs leaves automatic runtime shutdown unavailable in CE.
func (c *userComponentImpl) configureResourceStopJobs() error { return nil }
