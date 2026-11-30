package component

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockbldmq "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/mq"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	deployStatus "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/event"
	"opencsg.com/csghub-server/builder/loki"
	bldmq "opencsg.com/csghub-server/builder/mq"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var errTestDeployer = errors.New("deployer error")

// TestRepoComponent_DeleteDeploy_ServerlessModuleGrant permits cross-owner administration and price cleanup.
func TestRepoComponent_DeleteDeploy_ServerlessModuleGrant(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	c := initializeTestRepoComponent(ctx, t)
	d := &database.Deploy{ID: 42, RepoID: 7, Type: types.ServerlessType, UserUUID: "another-user", OwnerNamespace: "other-org"}
	c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "model").Return(&database.Repository{ID: 7, Path: "ns/model"}, nil)
	c.mocks.stores.DeployTaskMock().EXPECT().GetServerlessDeployByRepID(ctx, int64(7)).Return(d, nil)
	c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "operator").Return(database.User{Username: "operator"}, nil)
	c.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(42)).Return(d, nil)
	dr := types.DeployRequest{DeployID: 42, Namespace: "ns", Name: "model"}
	c.mocks.deployer.EXPECT().Purge(ctx, dr).Return(nil)
	c.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, nil)
	c.mocks.stores.DeployTaskMock().EXPECT().DeleteDeployNow(ctx, int64(42)).Return(nil)
	c.mocks.components.accounting.EXPECT().OffLinePrice(ctx, types.AcctPriceOffLineReq{
		SkuType: types.SKUCSGHub, ResourceID: "csghub://serverless/ns/model",
	}).Return(nil, nil)
	err := c.DeleteDeploy(ctx, types.DeployActReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "model", CurrentUser: "operator", DeployType: types.ServerlessType,
	})
	require.NoError(t, err)
}

func TestRepoComponent_DeployInstanceLastLogs_NormalUser(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	logReq := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "test-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
		Limit:       100,
	}

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "test-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	lokiResp := &loki.LokiQueryResponse{}
	lokiResp.Status = "success"
	lokiResp.Data.ResultType = "streams"
	lokiResp.Data.Result = []loki.LokiStream{
		{
			Stream: map[string]string{"app": "a"},
			Values: [][]string{
				{"3000000000", "log3"},
				{"1000000000", "log1"},
			},
		},
		{
			Stream: map[string]string{"app": "b"},
			Values: [][]string{
				{"2000000000", "log2"},
				{"4000000000", "log4"},
			},
		},
	}

	repo.mocks.deployer.EXPECT().InstanceLastLogs(ctx, mock.AnythingOfType("types.DeployRequest")).Return(lokiResp, nil)

	result, err := repo.DeployInstanceLastLogs(ctx, logReq)
	require.NoError(t, err)
	require.NotNil(t, result)

	// Verify merged and sorted by timestamp ascending
	require.Equal(t, 4, len(result.Values))
	require.Equal(t, "1000000000", result.Values[0][0])
	require.Equal(t, "2000000000", result.Values[1][0])
	require.Equal(t, "3000000000", result.Values[2][0])
	require.Equal(t, "4000000000", result.Values[3][0])

	require.Equal(t, "4", result.Stream["count"])
}

func TestRepoComponent_DeployInstanceLastLogs_SingleStream(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	logReq := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "test-user",
		DeployID:    2,
		DeployType:  types.InferenceType,
		Limit:       50,
	}

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          2,
		UserID:      123,
		SvcName:     "svc-2",
		ClusterID:   "cluster-2",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "test-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(2)).Return(dbDeploy, nil)

	lokiResp := &loki.LokiQueryResponse{}
	lokiResp.Status = "success"
	lokiResp.Data.ResultType = "streams"
	lokiResp.Data.Result = []loki.LokiStream{
		{
			Stream: map[string]string{"app": "a"},
			Values: [][]string{
				{"3000000000", "log3"},
				{"1000000000", "log1"},
				{"2000000000", "log2"},
			},
		},
	}

	repo.mocks.deployer.EXPECT().InstanceLastLogs(ctx, mock.AnythingOfType("types.DeployRequest")).Return(lokiResp, nil)

	result, err := repo.DeployInstanceLastLogs(ctx, logReq)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 3, len(result.Values))
	require.Equal(t, "1000000000", result.Values[0][0])
	require.Equal(t, "2000000000", result.Values[1][0])
	require.Equal(t, "3000000000", result.Values[2][0])
}

func TestRepoComponent_DeployInstanceLastLogs_EmptyResult(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	logReq := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "test-user",
		DeployID:    3,
		DeployType:  types.InferenceType,
		Limit:       100,
	}

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          3,
		UserID:      123,
		SvcName:     "svc-3",
		ClusterID:   "cluster-3",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "test-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(dbDeploy, nil)

	lokiResp := &loki.LokiQueryResponse{}
	lokiResp.Status = "success"
	lokiResp.Data.ResultType = "streams"
	lokiResp.Data.Result = []loki.LokiStream{}

	repo.mocks.deployer.EXPECT().InstanceLastLogs(ctx, mock.AnythingOfType("types.DeployRequest")).Return(lokiResp, nil)

	result, err := repo.DeployInstanceLastLogs(ctx, logReq)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 0, len(result.Values))
	require.Equal(t, "0", result.Stream["count"])
}

func TestRepoComponent_DeployInstanceLastLogs_DeployerError(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	logReq := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "test-user",
		DeployID:    4,
		DeployType:  types.InferenceType,
		Limit:       100,
	}

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          4,
		UserID:      123,
		SvcName:     "svc-4",
		ClusterID:   "cluster-4",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "test-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(4)).Return(dbDeploy, nil)

	repo.mocks.deployer.EXPECT().InstanceLastLogs(ctx, mock.AnythingOfType("types.DeployRequest")).Return(nil, errTestDeployer)

	result, err := repo.DeployInstanceLastLogs(ctx, logReq)
	require.Error(t, err)
	require.Nil(t, result)
}

func TestCheckDeployPermissionForUser_ZeroSecureLevel_OwnerAllowed(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: 0,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "owner-user",
		DeployID:    1,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	require.NotNil(t, deploy)
	require.Equal(t, int64(123), user.ID)
}

func TestCheckDeployPermissionForUser_ZeroSecureLevel_NonOwnerForbidden(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.orgStore = repo.mocks.stores.Org

	dbUser := database.User{
		ID:       456,
		RoleMask: "",
	}
	// legacy deploy without owner_namespace stays creator-only
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: 0,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "other-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "other-user",
		DeployID:    1,
	})
	require.Error(t, err)
	require.Nil(t, user)
	require.Nil(t, deploy)
}

func TestCheckDeployPermissionForUser_PrivateEndpoint_OwnerAllowed(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPrivate,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "owner-user",
		DeployID:    1,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	require.NotNil(t, deploy)
}

func TestCheckDeployPermissionForUser_PrivateEndpoint_AdminForbidden(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:              456,
		RoleAssignments: superAdminRoleAssignments(),
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		Type:        types.InferenceType,
		SecureLevel: types.EndpointPrivate,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "admin-user",
		DeployID:    1,
	})
	require.Error(t, err)
	require.Nil(t, user)
	require.Nil(t, deploy)
}

func TestCheckDeployPermissionForUser_PrivateInference_AdminForbiddenWithOwnerNamespace(t *testing.T) {
	// New inference deploys always have OwnerNamespace. A platform admin must
	// not bypass namespace ReBAC for another user's private instance.
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:              456,
		UUID:            "admin-uuid",
		RoleAssignments: superAdminRoleAssignments(),
	}
	dbDeploy := &database.Deploy{
		ID:             1,
		UserID:         123,
		SvcName:        "svc-1",
		ClusterID:      "cluster-1",
		Type:           types.InferenceType,
		SecureLevel:    types.EndpointPrivate,
		OwnerNamespace: "user1",
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "user1").Return(database.Namespace{
		UUID: "user1-uuid",
	}, nil)
	expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, false)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "admin-user",
		DeployID:    1,
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, user)
	require.Nil(t, deploy)
}

func TestCheckDeployPermissionForUser_PrivateInference_AdminWithNamespaceReadAllowed(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:              456,
		UUID:            "admin-uuid",
		RoleAssignments: superAdminRoleAssignments(),
	}
	dbDeploy := &database.Deploy{
		ID:             1,
		UserID:         123,
		SvcName:        "svc-1",
		ClusterID:      "cluster-1",
		Type:           types.InferenceType,
		SecureLevel:    types.EndpointPrivate,
		OwnerNamespace: "user1",
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "user1").Return(database.Namespace{
		UUID: "user1-uuid",
	}, nil)
	expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, true)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "admin-user",
		DeployID:    1,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	require.NotNil(t, deploy)
}

func TestCheckDeployPermissionForUser_PublicEndpoint_OwnerAllowed(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:       123,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "owner-user",
		DeployID:    1,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	require.NotNil(t, deploy)
	require.Equal(t, int64(123), user.ID)
}

func TestCheckDeployPermissionForUser_PublicEndpoint_AdminForbidden(t *testing.T) {
	// issue csghub-portal#3416: system administrators have no implicit access
	// to other users' dedicated instances
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:              456,
		RoleAssignments: superAdminRoleAssignments(),
	}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "admin-user",
		DeployID:    1,
	})
	require.Error(t, err)
	require.Nil(t, user)
	require.Nil(t, deploy)
}

// TestCheckDeployPermissionForUser_PublicEndpoint_OwnerNamespaceReadMemberAllowed checks the expected user query options.
func TestCheckDeployPermissionForUser_PublicEndpoint_OwnerNamespaceReadMemberAllowed(t *testing.T) {
	// issue csghub-portal#3416: org members of the owner namespace can view the instance
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{
		ID:       456,
		RoleMask: "",
	}
	dbDeploy := &database.Deploy{
		ID:             1,
		UserID:         123,
		SvcName:        "svc-1",
		ClusterID:      "cluster-1",
		SecureLevel:    types.EndpointPublic,
		OwnerNamespace: "org1",
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "org-member").Return(dbUser, nil).Twice()
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{
		UUID: "ns-uuid-1",
	}, nil)
	expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, true)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "org-member",
		DeployID:    1,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	require.NotNil(t, deploy)
}

func TestCheckDeployPermissionForUser_PublicEndpoint_DifferentOrgForbidden(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.orgStore = repo.mocks.stores.Org

	dbUser := database.User{
		ID:       456,
		RoleMask: "",
	}
	// legacy deploy without owner_namespace stays creator-only
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "other-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

	user, deploy, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{
		CurrentUser: "other-user",
		DeployID:    1,
	})
	require.Error(t, err)
	require.Nil(t, user)
	require.Nil(t, deploy)
}

// TestRepoComponent_DeployInstanceLastLogs_ServerlessType checks the expected user query options.
func TestRepoComponent_DeployInstanceLastLogs_ServerlessType(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)

	logReq := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "admin-user",
		DeployID:    6,
		DeployType:  types.ServerlessType,
		Limit:       100,
	}

	dbUser := database.User{
		ID: 1,
	}
	dbDeploy := &database.Deploy{
		Type:        types.ServerlessType,
		ID:          6,
		UserID:      1,
		SvcName:     "svc-6",
		ClusterID:   "cluster-6",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(6)).Return(dbDeploy, nil)

	lokiResp := &loki.LokiQueryResponse{}
	lokiResp.Status = "success"
	lokiResp.Data.ResultType = "streams"
	lokiResp.Data.Result = []loki.LokiStream{
		{
			Values: [][]string{
				{"5000000000", "log5"},
			},
		},
	}

	repo.mocks.deployer.EXPECT().InstanceLastLogs(ctx, mock.AnythingOfType("types.DeployRequest")).Return(lokiResp, nil)

	result, err := repo.DeployInstanceLastLogs(ctx, logReq)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, len(result.Values))
	require.Equal(t, "5000000000", result.Values[0][0])
	require.Equal(t, "1", result.Stream["count"])
}

// =====================================================================
// DeployUpdate → upstream sync event
// =====================================================================

// After a successful DeployUpdate of a running deploy, a running-sync event
// must be published so changed deploy fields (endpoint, cluster, secure
// level...) reach the AIGateway upstream store without waiting for the
// periodic reconcile pass.
func TestRepoComponent_DeployUpdate_PublishesUpstreamSyncEventForRunningDeploy(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{ID: 123}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		Status:      deployStatus.Running,
		Type:        types.InferenceType,
		SecureLevel: types.EndpointPrivate,
	}
	// The goroutine re-loads the persisted deploy with relations before
	// building the upstream info.
	fullDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		Status:      deployStatus.Running,
		SecureLevel: types.EndpointPublic,
		Repository: &database.Repository{
			Path: "ns/model-1",
			Name: "model-1",
		},
		User: &dbUser,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, mock.Anything, dbDeploy).Return(nil)

	var relationsLoaded atomic.Bool
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).
		RunAndReturn(func(ctx context.Context, deployID int64) (*database.Deploy, error) {
			relationsLoaded.Store(true)
			return fullDeploy, nil
		}).Once()

	// a running deploy: keep the update restart-free (no SecureLevel change)
	err := repo.DeployUpdate(ctx, types.DeployActReq{
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}, &types.DeployUpdateReq{})
	require.NoError(t, err)

	// The sync runs in a goroutine — wait for the relations load, which is
	// the last observable store interaction before the (no-op in tests)
	// publish.
	assert.Eventually(t, relationsLoaded.Load, 2*time.Second, 10*time.Millisecond,
		"running-sync goroutine should reload the deploy with relations")
}

// Updating a stopped deploy must not publish a running-sync event: its
// upstream was already disabled by the stop event, and a running event would
// wrongly re-enable it.
func TestRepoComponent_DeployUpdate_SkipsUpstreamSyncForStoppedDeploy(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbUser := database.User{ID: 123}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		Status:      deployStatus.Stopped,
		SecureLevel: types.EndpointPrivate,
	}

	var relationsLoaded atomic.Bool
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByIDWithRelations(mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, deployID int64) (*database.Deploy, error) {
			relationsLoaded.Store(true)
			return nil, nil
		}).Maybe()

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, mock.Anything, dbDeploy).Return(nil)

	newLevel := types.EndpointPublic
	err := repo.DeployUpdate(ctx, types.DeployActReq{
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}, &types.DeployUpdateReq{SecureLevel: &newLevel})
	require.NoError(t, err)

	// Give a wrongly spawned goroutine a chance to run before asserting.
	time.Sleep(150 * time.Millisecond)
	assert.False(t, relationsLoaded.Load(), "stopped deploy must not trigger an upstream sync")
}

// Direct tests for the sync helper: gated on syncable deploy type and
// running/sleeping status (checked both at call time and against the
// reloaded DB row), resilient to store errors and deploys without a
// repository. The MQ publisher is swapped in so tests observe the actual
// publish call instead of a silent no-op.
func TestPublishUpstreamSyncAfterUpdate(t *testing.T) {
	ctx := context.TODO()

	// swapTestMQ replaces the package-level publisher's MQ with a strict mock
	// for the duration of the test; any unexpected Publish fails the test.
	swapTestMQ := func(t *testing.T) *mockbldmq.MockMessageQueue {
		t.Helper()
		orig := event.DefaultEventPublisher.MQ
		t.Cleanup(func() { event.DefaultEventPublisher.MQ = orig })
		mq := mockbldmq.NewMockMessageQueue(t)
		event.DefaultEventPublisher.MQ = mq
		return mq
	}

	// expectPublish registers a Publish expectation that records the call in
	// an atomic flag; the publish runs in a goroutine inside
	// EventPublisher.PublishDeployUpstreamSyncEvent, so tests must poll.
	expectPublish := func(t *testing.T, mq *mockbldmq.MockMessageQueue) *atomic.Bool {
		t.Helper()
		var published atomic.Bool
		mq.EXPECT().Publish(bldmq.DeployUpstreamSyncRunningSubject, mock.Anything).
			RunAndReturn(func(topic string, data []byte) error {
				published.Store(true)
				return nil
			}).Once()
		return &published
	}

	// noPublish gives a wrongly spawned async publisher time to hit the
	// strict mock (which fails the test on the unexpected call).
	noPublish := func() {
		time.Sleep(150 * time.Millisecond)
	}

	newRepoComponent := func(t *testing.T) (*repoComponentImpl, *mockdb.MockDeployTaskStore) {
		t.Helper()
		repo := initializeTestRepoComponent(ctx, t)
		return repo.repoComponentImpl, repo.mocks.stores.DeployTaskMock()
	}

	runningFullDeploy := func(deployType int) *database.Deploy {
		return &database.Deploy{
			ID:         1,
			Status:     deployStatus.Running,
			Type:       deployType,
			User:       &database.User{UUID: "uuid-1", Username: "user1"},
			Repository: &database.Repository{Path: "ns/model", Name: "model"},
		}
	}

	t.Run("running inference deploy reloads relations and publishes", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		mockMQ := swapTestMQ(t)
		mockDeploy.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(runningFullDeploy(types.InferenceType), nil).Once()
		published := expectPublish(t, mockMQ)

		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.InferenceType})
		require.True(t, mockDeploy.AssertExpectations(t))
		assert.Eventually(t, published.Load, 2*time.Second, 10*time.Millisecond, "running-sync event should be published")
	})

	t.Run("sleeping serverless deploy reloads relations and publishes", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		mockMQ := swapTestMQ(t)
		fullDeploy := runningFullDeploy(types.ServerlessType)
		fullDeploy.Status = deployStatus.Sleeping
		mockDeploy.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(fullDeploy, nil).Once()
		published := expectPublish(t, mockMQ)

		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Sleeping, Type: types.ServerlessType})
		require.True(t, mockDeploy.AssertExpectations(t))
		assert.Eventually(t, published.Load, 2*time.Second, 10*time.Millisecond, "running-sync event should be published")
	})

	t.Run("non-syncable deploy type is skipped without store access", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		swapTestMQ(t)

		// Zero expectations: spaces, finetunes, evaluations, and notebooks are
		// not synced to the AIGateway upstream store, even when running.
		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.SpaceType})
		noPublish()
		require.True(t, mockDeploy.AssertExpectations(t))
	})

	t.Run("stopped deploy is skipped without store access", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		swapTestMQ(t)

		// With zero expectations set, any store call would fail the test via
		// the strict mock; AssertExpectations confirms none were made.
		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Stopped, Type: types.InferenceType})
		noPublish()
		require.True(t, mockDeploy.AssertExpectations(t))
	})

	// The deploy may be stopped or deleted between the update request and the
	// async sync — the reloaded DB row's status must be re-checked before
	// publishing, otherwise a stopped deploy's upstream would be re-enabled.
	t.Run("deploy stopped in DB before sync is skipped without publish", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		swapTestMQ(t)
		stoppedInDB := runningFullDeploy(types.InferenceType)
		stoppedInDB.Status = deployStatus.Stopped
		mockDeploy.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(stoppedInDB, nil).Once()
		// No Publish expectation: publishing would fail the strict mock.

		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.InferenceType})
		noPublish()
		require.True(t, mockDeploy.AssertExpectations(t))
	})

	t.Run("store error is logged and swallowed", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		swapTestMQ(t)
		mockDeploy.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(nil, errors.New("db down")).Once()

		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.InferenceType})
		noPublish()
		require.True(t, mockDeploy.AssertExpectations(t))
	})

	t.Run("deploy without repository is skipped", func(t *testing.T) {
		comp, mockDeploy := newRepoComponent(t)
		swapTestMQ(t)
		fullDeploy := &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.InferenceType}
		mockDeploy.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(fullDeploy, nil).Once()

		comp.publishUpstreamSyncAfterUpdate(ctx, &database.Deploy{ID: 1, Status: deployStatus.Running, Type: types.InferenceType})
		noPublish()
		require.True(t, mockDeploy.AssertExpectations(t))
	})
}

// TestRepoComponent_DeployDetail_ResolvesLLMConfigID verifies that DeployDetail
// attaches the llm_config resolved from the deploy's csghub upstream.
func TestRepoComponent_DeployDetail_ResolvesLLMConfigID(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	req := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}

	dbUser := database.User{ID: 123, RoleMask: ""}
	dbDeploy := &database.Deploy{
		ID:          1,
		UserID:      123,
		SvcName:     "svc-1",
		ClusterID:   "cluster-1",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
	repo.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, nil)
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster-1").Return(false, nil)
	repo.mocks.stores.UpstreamMock().EXPECT().
		GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(1)).
		Return(int64(76), nil)

	result, err := repo.DeployDetail(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, int64(76), result.LLMConfigID)
}

// TestRepoComponent_DeployDetail_LLMConfigID_NoUpstream verifies a deploy
// without a synced upstream returns no llm_config_id.
func TestRepoComponent_DeployDetail_LLMConfigID_NoUpstream(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	req := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "owner-user",
		DeployID:    2,
		DeployType:  types.InferenceType,
	}

	dbUser := database.User{ID: 123, RoleMask: ""}
	dbDeploy := &database.Deploy{
		ID:          2,
		UserID:      123,
		SvcName:     "svc-2",
		ClusterID:   "cluster-2",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(2)).Return(dbDeploy, nil)
	repo.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-2").Return(database.ClusterInfo{}, nil)
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster-2").Return(false, nil)
	repo.mocks.stores.UpstreamMock().EXPECT().
		GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(2)).
		Return(int64(0), nil)

	result, err := repo.DeployDetail(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, int64(0), result.LLMConfigID)
}

// TestRepoComponent_DeployDetail_LLMConfigID_LookupErrorDegrades verifies a
// lookup failure only degrades (id absent) instead of failing the request.
func TestRepoComponent_DeployDetail_LLMConfigID_LookupErrorDegrades(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	req := types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "repo",
		CurrentUser: "owner-user",
		DeployID:    3,
		DeployType:  types.InferenceType,
	}

	dbUser := database.User{ID: 123, RoleMask: ""}
	dbDeploy := &database.Deploy{
		ID:          3,
		UserID:      123,
		SvcName:     "svc-3",
		ClusterID:   "cluster-3",
		SecureLevel: types.EndpointPublic,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(dbDeploy, nil)
	repo.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-3").Return(database.ClusterInfo{}, nil)
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster-3").Return(false, nil)
	repo.mocks.stores.UpstreamMock().EXPECT().
		GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(3)).
		Return(int64(0), errTestDeployer)

	result, err := repo.DeployDetail(ctx, req)
	require.NoError(t, err, "lookup failure should degrade, not fail the detail request")
	require.NotNil(t, result)
	require.Equal(t, int64(0), result.LLMConfigID)
}

// TestRepoComponent_AttachUpstreamLLMConfigID verifies the extracted
// attachUpstreamLLMConfigID helper: type gate, pointer in/out mutation,
// and error degradation.
func TestRepoComponent_AttachUpstreamLLMConfigID(t *testing.T) {
	ctx := context.TODO()

	t.Run("serverless type with upstream hit fills LLMConfigID", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UpstreamMock().EXPECT().
			GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(9)).
			Return(int64(76), nil)
		res := types.DeployRequest{DeployID: 9}
		repo.attachUpstreamLLMConfigID(ctx, types.ServerlessType, &res)
		require.Equal(t, int64(76), res.LLMConfigID)
	})

	t.Run("non-syncing deploy type never touches the store", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		// Strict mock: any GetLLMConfigIDBySourceID call would fail the test.
		res := types.DeployRequest{DeployID: 9, LLMConfigID: 5}
		repo.attachUpstreamLLMConfigID(ctx, types.FinetuneType, &res)
		require.Equal(t, int64(5), res.LLMConfigID, "must stay untouched")
	})

	t.Run("lookup error degrades without raising", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UpstreamMock().EXPECT().
			GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(9)).
			Return(int64(0), errTestDeployer)
		res := types.DeployRequest{DeployID: 9}
		repo.attachUpstreamLLMConfigID(ctx, types.InferenceType, &res)
		require.Equal(t, int64(0), res.LLMConfigID)
	})

	t.Run("zero id (deleted config) is not attached", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UpstreamMock().EXPECT().
			GetLLMConfigIDBySourceID(ctx, types.UpstreamSourceCSGHubDeploy, int64(9)).
			Return(int64(0), nil)
		res := types.DeployRequest{DeployID: 9}
		repo.attachUpstreamLLMConfigID(ctx, types.InferenceType, &res)
		require.Equal(t, int64(0), res.LLMConfigID)
	})
}

func TestRepoComponent_CheckDeployPermissionForUser_SecureLevel(t *testing.T) {
	ctx := context.TODO()

	newDeploy := func(spaceID int64, deployType, secureLevel int) *database.Deploy {
		return &database.Deploy{ID: 1, UserID: 100, SpaceID: spaceID, Type: deployType, SecureLevel: secureLevel}
	}

	t.Run("space deploy private allows same org member", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "u").Return(database.User{ID: 200}, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newDeploy(11, types.SpaceType, types.EndpointPrivate), nil)
		repo.mocks.stores.OrgMock().EXPECT().GetSharedOrgIDs(ctx, []int64{200, 100}).Return([]int64{1}, nil)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "u", DeployID: 1})
		require.NoError(t, err)
	})

	t.Run("space deploy private forbids unrelated user", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "u").Return(database.User{ID: 200}, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newDeploy(11, types.SpaceType, types.EndpointPrivate), nil)
		repo.mocks.stores.OrgMock().EXPECT().GetSharedOrgIDs(ctx, []int64{200, 100}).Return(nil, nil)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "u", DeployID: 1})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("inference deploy private still creator only", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "u").Return(database.User{ID: 200}, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newDeploy(0, types.InferenceType, types.EndpointPrivate), nil)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "u", DeployID: 1})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("legacy untyped row with private level stays creator only", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "u").Return(database.User{ID: 200}, nil)
		// unset Type is 0 which collides with SpaceType; SpaceID 0 marks non-space
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newDeploy(0, 0, types.EndpointPrivate), nil)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "u", DeployID: 1})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("creator always allowed", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "u").Return(database.User{ID: 100}, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newDeploy(11, types.SpaceType, types.EndpointPrivate), nil)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "u", DeployID: 1})
		require.NoError(t, err)
	})
}

// Issue csghub-portal#3416: read access (view detail/logs/status) vs operate
// access (start/stop/delete/public switch) on dedicated instances.
func TestRepoComponent_DeployAccessOrgInstance(t *testing.T) {
	ctx := context.TODO()

	newOrgDeploy := func() *database.Deploy {
		return &database.Deploy{
			ID:             1,
			UserID:         100,
			SvcName:        "svc-1",
			ClusterID:      "cluster-1",
			SecureLevel:    types.EndpointPublic,
			OwnerNamespace: "org1",
		}
	}

	t.Run("org member with read permission can view", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{ID: 200, UUID: "member-uuid"}, nil).Twice()
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newOrgDeploy(), nil)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{UUID: "ns-uuid-1"}, nil)
		expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, true)

		user, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "member", DeployID: 1})
		require.NoError(t, err)
		require.NotNil(t, user)
	})

	t.Run("org member without read permission cannot view", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{ID: 200, UUID: "member-uuid"}, nil).Twice()
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newOrgDeploy(), nil)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{UUID: "ns-uuid-1"}, nil)
		expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, false)

		_, _, err := repo.CheckDeployPermissionForUser(ctx, types.DeployActReq{CurrentUser: "member", DeployID: 1})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("org member with only read permission cannot stop", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{ID: 200, UUID: "member-uuid"}, nil).Twice()
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newOrgDeploy(), nil)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{UUID: "ns-uuid-1"}, nil)
		expectNamespacePermissionCheck(repo, rebac.NamespaceCanWrite, false)

		err := repo.DeployStop(ctx, types.DeployActReq{
			CurrentUser: "member",
			DeployID:    1,
			DeployType:  types.InferenceType,
		})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("org member with write permission can stop", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{ID: 200, UUID: "member-uuid"}, nil).Twice()
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(newOrgDeploy(), nil)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{UUID: "ns-uuid-1"}, nil)
		expectNamespacePermissionCheck(repo, rebac.NamespaceCanWrite, true)
		repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(ctx, types.RepositoryType(""), int64(0), int64(1)).Return(nil)
		repo.mocks.deployer.EXPECT().Stop(ctx, mock.Anything).Return(nil)
		repo.mocks.deployer.EXPECT().Exist(ctx, mock.Anything).Return(false, nil)

		err := repo.DeployStop(ctx, types.DeployActReq{
			CurrentUser: "member",
			DeployID:    1,
			DeployType:  types.InferenceType,
		})
		require.NoError(t, err)
	})

	t.Run("personal instance is owner only for operate", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "other").Return(database.User{ID: 200}, nil).Once()
		// legacy personal deploy without owner namespace
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(&database.Deploy{
			ID:          1,
			UserID:      100,
			SecureLevel: types.EndpointPublic,
		}, nil)

		err := repo.DeployStop(ctx, types.DeployActReq{
			CurrentUser: "other",
			DeployID:    1,
			DeployType:  types.InferenceType,
		})
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})
}

// Regression test for the org-member delete path: CheckDeployOperateAccess
// returns the OPERATOR (an org write member, not the deploy creator), and
// DeleteDeploy must match the deploy by id and repo only so the delete
// succeeds. The old implementation passed the operator's user.ID into a store
// query filtered by user_id (the creator), which affected zero rows and failed
// the delete.
func TestRepoComponent_DeleteDeploy_OrgMemberOperator(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	// operator is an org member with write permission, creator is user 100
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{ID: 200, UUID: "member-uuid"}, nil).Twice()
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(&database.Deploy{
		ID:             1,
		UserID:         100,
		RepoID:         1,
		SvcName:        "svc-1",
		ClusterID:      "cluster-1",
		SecureLevel:    types.EndpointPublic,
		OwnerNamespace: "org1",
	}, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{UUID: "ns-uuid-1"}, nil)
	expectNamespacePermissionCheck(repo, rebac.NamespaceCanWrite, true)

	dr := types.DeployRequest{
		SpaceID:   0,
		DeployID:  1,
		Namespace: "ns",
		Name:      "n",
		SvcName:   "svc-1",
		ClusterID: "cluster-1",
	}
	repo.mocks.deployer.EXPECT().Purge(ctx, dr).Return(nil)
	repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, nil)
	// the store expectation omits any user id: matching is by deploy id and
	// repo only
	repo.mocks.stores.DeployTaskMock().EXPECT().DeleteDeploy(
		ctx, types.ModelRepo, int64(1), int64(1),
	).Return(nil)

	err := repo.DeleteDeploy(ctx, types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "member",
		DeployID:    1,
		DeployType:  types.InferenceType,
	})
	require.NoError(t, err)
}

// Issue csghub-portal#3416: switching the endpoint visibility operates the
// instance, so it is rejected while the deploy is running and allowed when it
// is stopped.
func TestRepoComponent_DeployUpdateSecureLevel(t *testing.T) {
	ctx := context.TODO()

	t.Run("running deploy rejects secure level switch", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		dbUser := database.User{ID: 123}
		dbDeploy := &database.Deploy{
			ID:          1,
			UserID:      123,
			SvcName:     "svc-1",
			ClusterID:   "cluster-1",
			Status:      deployStatus.Running,
			SecureLevel: types.EndpointPublic,
		}
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)

		newLevel := types.EndpointPrivate
		err := repo.DeployUpdate(ctx, types.DeployActReq{
			CurrentUser: "owner-user",
			DeployID:    1,
			DeployType:  types.InferenceType,
		}, &types.DeployUpdateReq{SecureLevel: &newLevel})
		require.ErrorIs(t, err, errorx.ErrDeployStopFirst)
	})

	t.Run("stopped deploy accepts secure level switch", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		dbUser := database.User{ID: 123}
		dbDeploy := &database.Deploy{
			ID:          1,
			UserID:      123,
			SvcName:     "svc-1",
			ClusterID:   "cluster-1",
			Status:      deployStatus.Stopped,
			SecureLevel: types.EndpointPublic,
		}
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(dbUser, nil)
		repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(dbDeploy, nil)
		repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, mock.Anything, dbDeploy).Return(nil)

		newLevel := types.EndpointPrivate
		err := repo.DeployUpdate(ctx, types.DeployActReq{
			CurrentUser: "owner-user",
			DeployID:    1,
			DeployType:  types.InferenceType,
		}, &types.DeployUpdateReq{SecureLevel: &newLevel})
		require.NoError(t, err)
	})
}

// An explicit framework change on a decision model must be revalidated against
// the new image: the task drives both the advertised capability and the gateway
// protocol, so a stale label would leave the model visible but unusable.
func TestRepoComponent_DeployUpdate_TypedDecisionsFrameworkChange(t *testing.T) {
	tests := []struct {
		name         string
		tags         []database.Tag
		task         types.PipelineTask
		deployImage  string
		deployEngine string
		frame        database.RuntimeFramework
		wantTask     types.PipelineTask
		wantErr      string
	}{
		{
			name:        "old vllm image is rejected for a decision model",
			tags:        []database.Tag{{Name: "decision-model"}},
			task:        types.TypedDecisions,
			deployImage: "opencsghq/vllm:v0.32.0",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "opencsghq/vllm:v0.24.0"},
			wantTask:    types.TypedDecisions,
			wantErr:     "opencsghq/vllm:v0.24.0 does not serve typed decisions",
		},
		{
			name:        "capable vllm image relabels the task",
			tags:        []database.Tag{{Name: "decision-model"}},
			task:        types.TextGeneration,
			deployImage: "opencsghq/vllm:v0.24.0",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.32.0", FrameImage: "opencsghq/vllm:v0.32.0"},
			wantTask:    types.TypedDecisions,
		},
		{
			name:        "plain model keeps its task on an old image",
			tags:        []database.Tag{{Name: string(types.TextGeneration)}},
			task:        types.TextGeneration,
			deployImage: "opencsghq/vllm:v0.32.0",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "opencsghq/vllm:v0.24.0"},
			wantTask:    types.TextGeneration,
		},
		{
			name:        "moving to an engine outside the SystemOne set falls back to the built-in task",
			tags:        []database.Tag{{Name: "decision-model"}},
			task:        types.TypedDecisions,
			deployImage: "opencsghq/vllm:v0.32.0",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "sglang", FrameVersion: "v0.5.22", FrameImage: "opencsghq/sglang:v0.5.22"},
			wantTask:    types.TextGeneration,
		},
		{
			// Two engines can register the same image. The engine name changes
			// even though the image does not, so the task must still be rechecked.
			name:        "same image under a different engine name is revalidated",
			tags:        []database.Tag{{Name: "decision-model"}},
			task:        types.TypedDecisions,
			deployImage: "opencsghq/sglang:v0.5.22",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "sglang", FrameVersion: "v0.5.22", FrameImage: "opencsghq/sglang:v0.5.22"},
			wantTask:    types.TextGeneration,
		},
		{
			// The portal re-sends the current framework alongside a resource
			// change; an unchanged image must not block that update.
			name:        "repeating the current image leaves the task alone",
			tags:        []database.Tag{{Name: "decision-model"}},
			task:        types.TextGeneration,
			deployImage: "opencsghq/vllm:v0.24.0",
			frame:       database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "opencsghq/vllm:v0.24.0"},
			wantTask:    types.TextGeneration,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			frame := tt.frame
			frameID := frame.ID
			req := &types.DeployUpdateReq{RuntimeFrameworkID: &frameID}
			engine := tt.deployEngine
			if engine == "" {
				engine = "vllm"
			}
			deploy := &database.Deploy{
				ID:               1,
				UserID:           123,
				RepoID:           7,
				SvcName:          "svc",
				ImageID:          tt.deployImage,
				RuntimeFramework: engine,
				Status:           deployStatus.Stopped,
				Task:             tt.task,
			}

			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(database.User{ID: 123}, nil)
			repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(deploy, nil)
			repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, frameID).Return(&frame, nil)
			// The tags come from the deploy's own repository; the request path is
			// not read. The test does not repeat the skip condition so a change to
			// it cannot silently stop the mock from being used.
			repo.mocks.stores.RepoMock().EXPECT().Tags(ctx, int64(7)).
				Return(tt.tags, nil).Maybe()
			if tt.wantErr == "" {
				repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, req, deploy).Return(nil)
			}

			err := repo.DeployUpdate(ctx, types.DeployActReq{
				RepoType:    types.ModelRepo,
				Namespace:   "ns",
				Name:        "n",
				CurrentUser: "owner-user",
				DeployID:    1,
				DeployType:  types.InferenceType,
			}, req)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantTask, deploy.Task)
		})
	}
}

// A resource-only update backfills the framework by engine name. Several images
// share the vllm name, so the backfill must pick the newest enabled frame for
// the target compute type instead of whichever row the store returns first.
func TestRepoComponent_DeployUpdate_ResourceChangePicksLatestFrameForDecisionModel(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	olderFrame := database.RuntimeFramework{
		ID:            12,
		FrameName:     "vllm",
		FrameVersion:  "v0.24.0",
		FrameImage:    "opencsghq/vllm:v0.24.0",
		ComputeType:   "gpu",
		DriverVersion: "11.8",
		Enabled:       1,
	}
	latestFrame := database.RuntimeFramework{
		ID:            13,
		FrameName:     "vllm",
		FrameVersion:  "v0.32.0",
		FrameImage:    "opencsghq/vllm:v0.32.0",
		ComputeType:   "gpu",
		DriverVersion: "13.0",
		Enabled:       1,
	}
	// Newer than every other frame but requires a driver the system does not
	// have, so it must not be backfilled.
	tooNewFrame := database.RuntimeFramework{
		ID:            14,
		FrameName:     "vllm",
		FrameVersion:  "v0.40.0",
		FrameImage:    "opencsghq/vllm:v0.40.0",
		ComputeType:   "gpu",
		DriverVersion: "14.0",
		Enabled:       1,
	}
	repo.config.Runner.SystemCUDAVersion = "13.0"
	resourceID := int64(5)
	deploy := &database.Deploy{
		ID:               1,
		UserID:           123,
		RepoID:           7,
		SvcName:          "svc",
		ImageID:          "opencsghq/vllm:v0.9.2-cu118",
		RuntimeFramework: "vllm",
		Status:           deployStatus.Stopped,
		Type:             types.InferenceType,
		Task:             types.TypedDecisions,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(database.User{ID: 123}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(deploy, nil)
	repo.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, resourceID).
		Return(&database.SpaceResource{ID: 5, ClusterID: "cluster", Resources: `{"memory": "1000", "gpu": {"num": "1"}}`}, nil)
	// CE checks capacity directly; EE/SAAS first ask the cluster component.
	repo.mocks.components.cluster.EXPECT().CheckExclusiveResource(ctx, mock.Anything).
		Return(&types.CheckExclusiveResp{UsedExclusive: true}, nil).Maybe()
	repo.mocks.deployer.EXPECT().CheckResourceAvailable(ctx, "cluster", mock.Anything, mock.Anything).
		Return(true, nil, nil).Maybe()
	// SAAS prices the resource before checking capacity; CE and EE skip this.
	repo.mocks.components.accounting.EXPECT().QueryPricesBySKUType("", mock.Anything).
		Return(&database.PriceResp{Total: 1, Prices: []database.AccountPrice{{SkuPrice: 0}}}, nil).Maybe()
	repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).
		Return(&database.Repository{ID: 7, Path: "ns/n", Name: "n", RepositoryType: types.ModelRepo}, nil)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
		Return(&database.Repository{
			ID:             7,
			Path:           "ns/n",
			Name:           "n",
			RepositoryType: types.ModelRepo,
			Metadata:       database.Metadata{Architecture: "Qwen3ForCausalLM"},
			Tags: []database.Tag{
				{Category: "framework", Name: "safetensors"},
				{Name: "decision-model"},
			},
		}, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().
		ListByArchsNameAndType(ctx, "n", "safetensors", []string{"Qwen3ForCausalLM"}, types.InferenceType).
		Return([]database.RuntimeFramework{olderFrame, latestFrame, tooNewFrame}, nil)
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster").Return(true, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(13)).Return(&latestFrame, nil)
	repo.mocks.stores.RepoMock().EXPECT().Tags(ctx, int64(7)).
		Return([]database.Tag{{Name: "decision-model"}}, nil)

	req := &types.DeployUpdateReq{ResourceID: &resourceID}
	repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, req, deploy).Return(nil)

	err := repo.DeployUpdate(ctx, types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}, req)
	require.NoError(t, err)
	require.Equal(t, int64(13), *req.RuntimeFrameworkID)
	require.Equal(t, types.TypedDecisions, deploy.Task)
}

// A decision model must not be moved onto an image that cannot serve
// /v1/systemone, so the backfill skips such frames and takes the newest one
// that can. The task stays typed-decisions because the chosen image serves it.
func TestRepoComponent_DeployUpdate_ResourceChangeSkipsFrameThatCannotServeTypedDecisions(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	oldFrame := database.RuntimeFramework{
		ID:            12,
		FrameName:     "vllm",
		FrameVersion:  "v0.24.0",
		FrameImage:    "opencsghq/vllm:v0.24.0",
		ComputeType:   "gpu",
		DriverVersion: "11.8",
		Enabled:       1,
	}
	latestFrame := database.RuntimeFramework{
		ID:            13,
		FrameName:     "vllm",
		FrameVersion:  "v0.32.0",
		FrameImage:    "opencsghq/vllm:v0.32.0",
		ComputeType:   "gpu",
		DriverVersion: "13.0",
		Enabled:       1,
	}
	repo.config.Runner.SystemCUDAVersion = "13.0"
	resourceID := int64(5)
	deploy := &database.Deploy{
		ID:               1,
		UserID:           123,
		RepoID:           7,
		SvcName:          "svc",
		ImageID:          "opencsghq/vllm:v0.9.2-cu118",
		RuntimeFramework: "vllm",
		Status:           deployStatus.Stopped,
		Type:             types.InferenceType,
		Task:             types.TypedDecisions,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(database.User{ID: 123}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(deploy, nil)
	repo.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, resourceID).
		Return(&database.SpaceResource{ID: 5, ClusterID: "cluster", Resources: `{"memory": "1000", "gpu": {"num": "1"}}`}, nil)
	// CE checks capacity directly; EE/SAAS first ask the cluster component.
	repo.mocks.components.cluster.EXPECT().CheckExclusiveResource(ctx, mock.Anything).
		Return(&types.CheckExclusiveResp{UsedExclusive: true}, nil).Maybe()
	repo.mocks.deployer.EXPECT().CheckResourceAvailable(ctx, "cluster", mock.Anything, mock.Anything).
		Return(true, nil, nil).Maybe()
	// SAAS prices the resource before checking capacity; CE and EE skip this.
	repo.mocks.components.accounting.EXPECT().QueryPricesBySKUType("", mock.Anything).
		Return(&database.PriceResp{Total: 1, Prices: []database.AccountPrice{{SkuPrice: 0}}}, nil).Maybe()
	repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).
		Return(&database.Repository{ID: 7, Path: "ns/n", Name: "n", RepositoryType: types.ModelRepo}, nil)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
		Return(&database.Repository{
			ID:             7,
			Path:           "ns/n",
			Name:           "n",
			RepositoryType: types.ModelRepo,
			Metadata:       database.Metadata{Architecture: "Qwen3ForCausalLM"},
			Tags: []database.Tag{
				{Category: "framework", Name: "safetensors"},
				{Name: "decision-model"},
			},
		}, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().
		ListByArchsNameAndType(ctx, "n", "safetensors", []string{"Qwen3ForCausalLM"}, types.InferenceType).
		Return([]database.RuntimeFramework{oldFrame, latestFrame}, nil)
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster").Return(true, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(13)).Return(&latestFrame, nil)
	repo.mocks.stores.RepoMock().EXPECT().Tags(ctx, int64(7)).
		Return([]database.Tag{{Name: "decision-model"}}, nil)

	req := &types.DeployUpdateReq{ResourceID: &resourceID}
	repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, req, deploy).Return(nil)
	err := repo.DeployUpdate(ctx, types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}, req)
	require.NoError(t, err)
	require.Equal(t, int64(13), *req.RuntimeFrameworkID)
	require.Equal(t, types.TypedDecisions, deploy.Task)
}

// A resource change must not override the framework the caller picked: the
// backfill only fills the gap when RuntimeFrameworkID is nil. The store mocks
// are strict, so an unexpected architecture lookup fails the test.
func TestRepoComponent_DeployUpdate_ResourceChangeKeepsExplicitFramework(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	currentFrame := database.RuntimeFramework{
		ID:            11,
		FrameName:     "vllm",
		FrameVersion:  "v0.24.0",
		FrameImage:    "opencsghq/vllm:v0.24.0",
		ComputeType:   "gpu",
		DriverVersion: "11.8",
		Enabled:       1,
	}
	resourceID := int64(5)
	deploy := &database.Deploy{
		ID:               1,
		UserID:           123,
		RepoID:           7,
		SvcName:          "svc",
		ImageID:          currentFrame.FrameImage,
		RuntimeFramework: currentFrame.FrameName,
		Status:           deployStatus.Stopped,
		Type:             types.InferenceType,
		Task:             types.TextGeneration,
	}

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(database.User{ID: 123}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(deploy, nil)
	repo.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, resourceID).
		Return(&database.SpaceResource{ID: 5, ClusterID: "cluster", Resources: `{"memory": "1000", "gpu": {"num": "1"}}`}, nil)
	// CE checks capacity directly; EE/SAAS first ask the cluster component.
	repo.mocks.components.cluster.EXPECT().CheckExclusiveResource(ctx, mock.Anything).
		Return(&types.CheckExclusiveResp{UsedExclusive: true}, nil).Maybe()
	repo.mocks.deployer.EXPECT().CheckResourceAvailable(ctx, "cluster", mock.Anything, mock.Anything).
		Return(true, nil, nil).Maybe()
	// SAAS prices the resource before checking capacity; CE and EE skip this.
	repo.mocks.components.accounting.EXPECT().QueryPricesBySKUType("", mock.Anything).
		Return(&database.PriceResp{Total: 1, Prices: []database.AccountPrice{{SkuPrice: 0}}}, nil).Maybe()
	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster").Return(true, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, currentFrame.ID).Return(&currentFrame, nil)

	frameID := currentFrame.ID
	req := &types.DeployUpdateReq{ResourceID: &resourceID, RuntimeFrameworkID: &frameID}
	repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, req, deploy).Return(nil)

	err := repo.DeployUpdate(ctx, types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "owner-user",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}, req)
	require.NoError(t, err)
	require.Equal(t, currentFrame.ID, *req.RuntimeFrameworkID)
	require.Equal(t, types.TextGeneration, deploy.Task)
}

// A resource-only update backfills a frame only from what the framework list
// offers for the model: same engine, target compute type, enabled, and able to
// serve the model's architecture. The deploy keeps its current image when that
// image is still compatible.
func TestRepoComponent_BackfillFrameForResourceChange(t *testing.T) {
	ctx := context.TODO()
	frame := func(id int64, version, image, computeType, driver string) database.RuntimeFramework {
		return database.RuntimeFramework{
			ID:            id,
			FrameName:     "vllm",
			FrameVersion:  version,
			FrameImage:    image,
			ComputeType:   computeType,
			DriverVersion: driver,
			Enabled:       1,
		}
	}
	olderFrame := frame(11, "v0.24.0", "opencsghq/vllm:v0.24.0", "gpu", "11.8")
	newerFrame := frame(12, "v0.32.0", "opencsghq/vllm:v0.32.0", "gpu", "13.0")
	repoRow := &database.Repository{ID: 7, Path: "ns/n", Name: "n", RepositoryType: types.ModelRepo}
	repoWithRelations := &database.Repository{
		ID:             7,
		Path:           "ns/n",
		Name:           "n",
		RepositoryType: types.ModelRepo,
		Metadata:       database.Metadata{Architecture: "AyaVisionForConditionalGeneration"},
		Tags:           []database.Tag{{Category: "framework", Name: "safetensors"}},
	}

	tests := []struct {
		name    string
		deploy  *database.Deploy
		tags    []database.Tag
		frames  []database.RuntimeFramework
		byName  []database.RuntimeFramework
		wantID  int64
		wantErr string
	}{
		{
			name:   "picks the newest compatible frame",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.9.2-cu118", Type: types.InferenceType},
			frames: []database.RuntimeFramework{olderFrame, newerFrame},
			wantID: newerFrame.ID,
		},
		{
			name:   "keeps the image the deploy already runs",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: olderFrame.FrameImage, Type: types.InferenceType},
			frames: []database.RuntimeFramework{olderFrame, newerFrame},
			wantID: olderFrame.ID,
		},
		{
			name:   "breaks a frame version tie by image tag",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.4.0", Type: types.InferenceType},
			frames: []database.RuntimeFramework{
				frame(21, "v0.5.22-cu130", "opencsghq/vllm:v0.5.22-cu130", "gpu", "13.0"),
				frame(22, "v0.5.22-cu130", "opencsghq/vllm:v0.5.22-cu130-r1", "gpu", "13.0"),
			},
			wantID: 22,
		},
		{
			name:    "rejects a compute type the engine has no image for",
			deploy:  &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.32.0", Type: types.InferenceType},
			frames:  []database.RuntimeFramework{frame(31, "v0.32.0", "opencsghq/vllm:v0.32.0", "cpu", "")},
			byName:  []database.RuntimeFramework{frame(31, "v0.32.0", "opencsghq/vllm:v0.32.0", "cpu", "")},
			wantErr: "has no enabled image for gpu resources",
		},
		{
			name:    "rejects frames that need a newer driver",
			deploy:  &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.9.2-cu118", Type: types.InferenceType},
			frames:  []database.RuntimeFramework{frame(41, "v0.40.0", "opencsghq/vllm:v0.40.0", "gpu", "14.0")},
			wantErr: "runs on driver version",
		},
		{
			name:   "skips a decision model image that cannot serve typed decisions",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.9.2-cu118", Type: types.InferenceType},
			tags:   []database.Tag{{Name: "decision-model"}},
			frames: []database.RuntimeFramework{olderFrame, newerFrame},
			wantID: newerFrame.ID,
		},
		{
			name:    "rejects a decision model with no image that serves typed decisions",
			deploy:  &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.9.2-cu118", Type: types.InferenceType},
			tags:    []database.Tag{{Name: "decision-model"}},
			frames:  []database.RuntimeFramework{olderFrame},
			wantErr: "supports this model",
		},
		{
			name:   "falls back to the engine name when the architecture lookup is empty",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "vllm", ImageID: "opencsghq/vllm:v0.9.2-cu118", Type: types.InferenceType},
			byName: []database.RuntimeFramework{olderFrame, newerFrame},
			wantID: newerFrame.ID,
		},
		{
			name:   "falls back to the engine name when the architecture lookup cannot see the engine",
			deploy: &database.Deploy{RepoID: 7, RuntimeFramework: "sglang", ImageID: "opencsghq/sglang:v0.5.22-cu130", Type: types.InferenceType},
			frames: []database.RuntimeFramework{newerFrame},
			byName: []database.RuntimeFramework{
				{ID: 51, FrameName: "sglang", FrameVersion: "v0.5.22-cu130", FrameImage: "opencsghq/sglang:v0.5.22-cu130", ComputeType: "gpu", DriverVersion: "13.0", Enabled: 1},
			},
			wantID: 51,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := initializeTestRepoComponent(ctx, t)
			repo.config.Runner.SystemCUDAVersion = "13.0"
			loadedRepo := *repoWithRelations
			loadedRepo.Tags = append([]database.Tag{{Category: "framework", Name: "safetensors"}}, tt.tags...)
			repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).Return(repoRow, nil)
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&loadedRepo, nil)
			repo.mocks.stores.RuntimeFrameworkMock().EXPECT().
				ListByArchsNameAndType(ctx, "n", "safetensors", []string{"AyaVisionForConditionalGeneration"}, types.InferenceType).
				Return(tt.frames, nil)
			if tt.byName != nil {
				repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByFrameName(ctx, tt.deploy.RuntimeFramework).Return(tt.byName, nil)
			}
			got, err := repo.backfillFrameForResourceChange(ctx, types.DeployActReq{DeployType: types.InferenceType}, tt.deploy, types.ResourceTypeGPU)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.True(t, errors.Is(err, errorx.ErrBadRequest))
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantID, got.ID)
		})
	}
}

// driverTooNew keeps frames whose driver version is missing or unparseable,
// which is what prevents the framework list from dereferencing a nil version
// for administrator-created frames without driver_version.
func TestDriverTooNew(t *testing.T) {
	gpuFrame := func(driver string) database.RuntimeFramework {
		return database.RuntimeFramework{ComputeType: "gpu", DriverVersion: driver}
	}

	require.True(t, driverTooNew(gpuFrame("13.0"), "12.8"))
	require.False(t, driverTooNew(gpuFrame("12.8"), "13.0"))
	require.False(t, driverTooNew(gpuFrame("13.0"), "13.0"))
	require.False(t, driverTooNew(gpuFrame(""), "12.8"))
	require.False(t, driverTooNew(gpuFrame("not-a-version"), "12.8"))
	require.False(t, driverTooNew(gpuFrame("13.0"), ""))
	require.False(t, driverTooNew(gpuFrame("13.0"), "not-a-version"))
	require.False(t, driverTooNew(database.RuntimeFramework{ComputeType: "npu", DriverVersion: "99.0"}, "12.8"))
}

func TestRepoComponent_DeployRepo(t *testing.T) {
	ctx := context.TODO()

	t.Run("follows the deploy repository and loads its relations", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).
			Return(&database.Repository{ID: 7, Path: "ns/n", RepositoryType: types.ModelRepo}, nil)
		want := &database.Repository{ID: 7, Path: "ns/n", Tags: []database.Tag{{Name: "decision-model"}}}
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(want, nil)

		got, err := repo.deployRepo(ctx, types.DeployActReq{RepoType: types.ModelRepo, Namespace: "other", Name: "other"}, &database.Deploy{RepoID: 7})
		require.NoError(t, err)
		require.Same(t, want, got)
	})

	t.Run("falls back to the request path when the repository row is gone", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).Return(nil, errorx.ErrDatabaseNoRows)
		want := &database.Repository{ID: 9, Path: "ns/n"}
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(want, nil)

		got, err := repo.deployRepo(ctx, types.DeployActReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n"}, &database.Deploy{RepoID: 7})
		require.NoError(t, err)
		require.Same(t, want, got)
	})

	t.Run("reports other store failures", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(7)).Return(nil, errors.New("db down"))

		_, err := repo.deployRepo(ctx, types.DeployActReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n"}, &database.Deploy{RepoID: 7})
		require.ErrorContains(t, err, "db down")
	})
}

// The update path reads the tags of the repository the deploy belongs to. The
// handler only checks read access on the repository in the request path while
// the deploy is authorized by its own ID, so the two can point at different
// repositories; letting the path decide would exempt a decision model from the
// image check or relabel a plain one.
func TestRepoComponent_DeployUpdate_TypedDecisionsUsesDeployRepository(t *testing.T) {
	tests := []struct {
		name     string
		tags     []database.Tag
		task     types.PipelineTask
		wantErr  string
		wantTask types.PipelineTask
	}{
		{
			name:     "plain deploy keeps its task when the request path names another repository",
			tags:     []database.Tag{{Name: string(types.TextGeneration)}},
			task:     types.TextGeneration,
			wantTask: types.TextGeneration,
		},
		{
			name:     "decision deploy is still validated when the request path names another repository",
			tags:     []database.Tag{{Name: "decision-model"}},
			task:     types.TypedDecisions,
			wantErr:  "does not serve typed decisions",
			wantTask: types.TypedDecisions,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			oldFrame := database.RuntimeFramework{
				ID:           12,
				FrameName:    "vllm",
				FrameVersion: "v0.24.0",
				FrameImage:   "opencsghq/vllm:v0.24.0",
			}
			frameID := oldFrame.ID
			deploy := &database.Deploy{
				ID:               1,
				UserID:           123,
				RepoID:           7,
				SvcName:          "svc",
				ImageID:          "opencsghq/vllm:v0.32.0",
				RuntimeFramework: "vllm",
				Status:           deployStatus.Stopped,
				Task:             tt.task,
			}

			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "owner-user").Return(database.User{ID: 123}, nil)
			repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(deploy, nil)
			repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, frameID).Return(&oldFrame, nil)
			repo.mocks.stores.RepoMock().EXPECT().Tags(ctx, int64(7)).Return(tt.tags, nil)
			req := &types.DeployUpdateReq{RuntimeFrameworkID: &frameID}
			if tt.wantErr == "" {
				repo.mocks.deployer.EXPECT().UpdateDeploy(ctx, req, deploy).Return(nil)
			}

			err := repo.DeployUpdate(ctx, types.DeployActReq{
				RepoType:    types.ModelRepo,
				Namespace:   "other",
				Name:        "decision",
				CurrentUser: "owner-user",
				DeployID:    1,
				DeployType:  types.InferenceType,
			}, req)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantTask, deploy.Task)
		})
	}
}
