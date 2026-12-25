package component

import (
	"context"

	"opencsg.com/csghub-server/common/types"
)

// InstanceShareComponent manages direct user shares for personal private instances
// and evaluates recipient share access on read/use paths.
type InstanceShareComponent interface {
	LookupUser(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, currentUser, targetUsername string) (*types.InstanceShareLookupResponse, error)
	List(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, currentUser string, pageSize, page int) (*types.InstanceShareListResponse, int, error)
	Create(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, currentUser string, req types.InstanceShareCreateRequest) (*types.InstanceShareItem, error)
	UpdateExpiry(ctx context.Context, instanceType types.InstanceShareType, instanceID, shareID int64, currentUser string, req types.InstanceShareUpdateExpiryRequest) (*types.InstanceShareItem, error)
	Revoke(ctx context.Context, instanceType types.InstanceShareType, instanceID, shareID int64, currentUser string) error
	ListHistory(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, currentUser string, pageSize, page int) ([]types.InstanceShareHistoryItem, int, error)
	ResolveAccess(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, currentUser string) (types.InstanceShareResolveResult, error)
	InvalidateByInstance(ctx context.Context, instanceType types.InstanceShareType, instanceID int64, reason string) error
}

// SanitizeSpaceForShare strips owner-only secrets and management flags from Space details
// before returning the payload to a shared recipient.
func SanitizeSpaceForShare(space *types.Space, access *types.InstanceShareAccess) {
	if space == nil {
		return
	}
	space.Env = ""
	space.Secrets = ""
	space.Variables = ""
	space.Repository = nil
	if space.User != nil {
		space.User.Email = ""
	}
	space.CanRead = true
	space.CanWrite = false
	space.CanAdmin = false
	space.ShareAccess = access
}

// SanitizeDeployForShare strips owner-only secrets and operational config from Deploy details
// before returning the payload to a shared recipient.
func SanitizeDeployForShare(deploy *types.DeployRequest, access *types.InstanceShareAccess) {
	if deploy == nil {
		return
	}
	deploy.Env = ""
	deploy.Secret = ""
	deploy.Variables = ""
	deploy.EngineArgs = ""
	deploy.Annotation = ""
	deploy.OrderDetailID = 0
	if deploy.Type == types.FinetuneType {
		deploy.Endpoint = ""
		deploy.ProxyEndpoint = ""
	}
	deploy.ShareAccess = access
}

// SanitizeNotebookForShare strips owner-only billing identifiers from Notebook details
// before returning the payload to a shared recipient.
func SanitizeNotebookForShare(notebook *types.NotebookRes, access *types.InstanceShareAccess) {
	if notebook == nil {
		return
	}
	notebook.OrderDetailID = 0
	notebook.ShareAccess = access
}
