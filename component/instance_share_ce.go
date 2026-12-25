//go:build !ee && !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type noopInstanceShareComponent struct{}

// NewInstanceShareComponent returns a disabled instance share component in CE.
func NewInstanceShareComponent(_ *config.Config) (InstanceShareComponent, error) {
	return &noopInstanceShareComponent{}, nil
}

func (*noopInstanceShareComponent) LookupUser(context.Context, types.InstanceShareType, int64, string, string) (*types.InstanceShareLookupResponse, error) {
	return nil, errorx.ErrForbidden
}

func (*noopInstanceShareComponent) List(context.Context, types.InstanceShareType, int64, string, int, int) (*types.InstanceShareListResponse, int, error) {
	return nil, 0, errorx.ErrForbidden
}

func (*noopInstanceShareComponent) Create(context.Context, types.InstanceShareType, int64, string, types.InstanceShareCreateRequest) (*types.InstanceShareItem, error) {
	return nil, errorx.ErrForbidden
}

func (*noopInstanceShareComponent) UpdateExpiry(context.Context, types.InstanceShareType, int64, int64, string, types.InstanceShareUpdateExpiryRequest) (*types.InstanceShareItem, error) {
	return nil, errorx.ErrForbidden
}

func (*noopInstanceShareComponent) Revoke(context.Context, types.InstanceShareType, int64, int64, string) error {
	return errorx.ErrForbidden
}

func (*noopInstanceShareComponent) ListHistory(context.Context, types.InstanceShareType, int64, string, int, int) ([]types.InstanceShareHistoryItem, int, error) {
	return nil, 0, errorx.ErrForbidden
}

func (*noopInstanceShareComponent) ResolveAccess(context.Context, types.InstanceShareType, int64, string) (types.InstanceShareResolveResult, error) {
	return types.InstanceShareResolveResult{}, nil
}

func (*noopInstanceShareComponent) InvalidateByInstance(context.Context, types.InstanceShareType, int64, string) error {
	return nil
}

func isInstanceShareEnabled(_ InstanceShareComponent) bool {
	return false
}

var _ InstanceShareComponent = (*noopInstanceShareComponent)(nil)
