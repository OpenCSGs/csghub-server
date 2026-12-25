package component

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/loki"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"

	mockdeploy "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockComps "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
)

func NewTestFinetuneComponent(config *config.Config,
	deployer deploy.Deployer, userStore database.UserStore, modelStore database.ModelStore,
	spaceResStore database.SpaceResourceStore, datasetStore database.DatasetStore,
	mirrorStore database.MirrorStore, tokenStore database.AccessTokenStore,
	repoStore database.RepoStore, frameStore database.RuntimeFrameworksStore,
	argoStore database.ArgoWorkFlowStore,
	acctComp AccountingComponent, repoComp RepoComponent, deployTaskStore database.DeployTaskStore,
	userSvcClient rpc.UserSvcClient, clusterStore database.ClusterInfoStore) FinetuneComponent {
	c := &finetuneComponentImpl{}
	c.deployer = deployer
	c.userStore = userStore
	c.modelStore = modelStore
	c.spaceResourceStore = spaceResStore
	c.datasetStore = datasetStore
	c.mirrorStore = mirrorStore
	c.tokenStore = tokenStore
	c.repoStore = repoStore
	c.runtimeFrameworkStore = frameStore
	c.workflowStore = argoStore
	c.deployTaskStore = deployTaskStore
	c.config = config
	c.repoComponent = repoComp
	c.accountingComponent = acctComp
	c.userSvcClient = userSvcClient
	c.clusterStore = clusterStore
	return c
}

// TestEvaluationComponent_CreateFinetune checks the expected user query options.
func TestEvaluationComponent_CreateFinetune(t *testing.T) {
	req := types.FinetuneReq{
		Username:           "testuser",
		TaskName:           "testtask",
		RuntimeFrameworkId: 1,
		ResourceId:         4,
		ModelId:            "opencsg/wukong",
		DatasetId:          "opencsg/hellaswag",
		Epochs:             3,
		ShareMode:          false,
	}

	ctx := context.TODO()

	cfg := &config.Config{}
	cfg.Argo.QuotaGPUNumber = "1"

	mockDeployer := mockdeploy.NewMockDeployer(t)
	mockUser := mockdb.NewMockUserStore(t)
	modelStore := mockdb.NewMockModelStore(t)
	spaceResStore := mockdb.NewMockSpaceResourceStore(t)
	datasetStore := mockdb.NewMockDatasetStore(t)
	mirrorStore := mockdb.NewMockMirrorStore(t)
	tokenStore := mockdb.NewMockAccessTokenStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
	argoStore := mockdb.NewMockArgoWorkFlowStore(t)
	acctComp := mockComps.NewMockAccountingComponent(t)
	repoComp := mockComps.NewMockRepoComponent(t)
	clusterStore := mockdb.NewMockClusterInfoStore(t)

	req2 := types.FinetuneReq{
		UserUUID:           "testuser",
		TaskName:           "testtask",
		ModelId:            "opencsg/wukong",
		Username:           "testuser",
		Namespace:          "testuser",
		ResourceId:         4,
		DatasetId:          "opencsg/hellaswag",
		RuntimeFrameworkId: 1,
		Hardware: types.HardWare{
			Gpu: types.Processor{
				Num:          "1",
				ResourceName: "nvidia.com/gpu",
			},
			Cpu: types.CPU{
				Num: "4",
			},
			Memory: "32Gi",
		},
		Image:           "lm-finetune:0.4.6",
		RepoType:        "model",
		TaskType:        "finetune",
		Token:           "foo",
		Epochs:          3,
		Revision:        "model-commit",
		DatasetRevision: "dataset-commit",
		Nodes:           []types.Node{{Name: "node1", EnableVXPU: false, HasXPU: false}},
	}

	resource, err := json.Marshal(req2.Hardware)
	require.Nil(t, err)

	c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
		tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, clusterStore)

	mockUser.EXPECT().FindByUsername(ctx, req.Username, types.UserWithAdminPermissions).Return(database.User{
		Username:        req.Username,
		UUID:            req.Username,
		ID:              1,
		RoleAssignments: superAdminRoleAssignments(),
	}, nil).Once()

	modelStore.EXPECT().FindByPath(ctx, "opencsg", "wukong").Return(&database.Model{
		Repository: &database.Repository{DefaultBranch: "main"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, types.DatasetRepo, "opencsg", "hellaswag").Return(&database.Repository{
		DefaultBranch: "main",
	}, nil)

	tokenStore.EXPECT().FindByUID(ctx, int64(1)).Return(&database.AccessToken{Token: "foo"}, nil)

	frameStore.EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{
		ID:          1,
		FrameImage:  "lm-finetune:0.4.6",
		ComputeType: string(types.ResourceTypeGPU),
	}, nil)

	spaceResStore.EXPECT().FindByID(ctx, int64(4)).Return(&database.SpaceResource{
		ID:        4,
		Name:      "1 GPU · 4 vCPU · 32Gi",
		ClusterID: "cluster-1",
		Resources: string(resource),
	}, nil)

	repoComp.EXPECT().GetNamespaceBillingUUID(ctx, "testuser").Return("testuser", nil)
	repoComp.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "cluster-1", OrderDetailID: 0, CurrentUser: "testuser"}, mock.Anything).Return(&types.CheckExclusiveResp{}, nil)

	clusterStore.EXPECT().FindNodeByClusterID(ctx, "cluster-1").Return([]database.ClusterNode{
		{Name: "node1", Schedulable: true},
	}, nil)

	repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
		return got.RepoType == types.ModelRepo && got.Ref == "main"
	})).Return(&types.Commit{ID: "model-commit"}, nil).Once()
	repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
		return got.RepoType == types.DatasetRepo && got.Ref == "main"
	})).Return(&types.Commit{ID: "dataset-commit"}, nil).Once()

	req2.ResourceName = "1 GPU · 4 vCPU · 32Gi"
	req2.ClusterID = "cluster-1"
	mockDeployer.EXPECT().SubmitFinetuneJob(ctx, req2).Return(&types.ArgoWorkFlowRes{
		ID:       1,
		TaskName: "test",
	}, nil)

	repoComp.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()
	e, err := c.CreateFinetuneJob(ctx, req)
	require.NotNil(t, e)
	require.Equal(t, "test", e.TaskName)
	require.Nil(t, err)
}

// TestFinetuneComponent_CreateFinetuneJob_UsesRequestedDatasetRevision checks the expected user query options.
func TestFinetuneComponent_CreateFinetuneJob_UsesRequestedDatasetRevision(t *testing.T) {
	req := types.FinetuneReq{
		Username:           "testuser",
		TaskName:           "testtask",
		RuntimeFrameworkId: 1,
		ModelId:            "opencsg/wukong",
		DatasetId:          "opencsg/hellaswag",
		DatasetRevision:    " dev ",
	}

	ctx := context.TODO()
	cfg := &config.Config{}
	cfg.Argo.QuotaGPUNumber = "1"

	mockDeployer := mockdeploy.NewMockDeployer(t)
	mockUser := mockdb.NewMockUserStore(t)
	modelStore := mockdb.NewMockModelStore(t)
	spaceResStore := mockdb.NewMockSpaceResourceStore(t)
	datasetStore := mockdb.NewMockDatasetStore(t)
	mirrorStore := mockdb.NewMockMirrorStore(t)
	tokenStore := mockdb.NewMockAccessTokenStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
	argoStore := mockdb.NewMockArgoWorkFlowStore(t)
	acctComp := mockComps.NewMockAccountingComponent(t)
	repoComp := mockComps.NewMockRepoComponent(t)

	c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
		tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, nil)

	mockUser.EXPECT().FindByUsername(ctx, req.Username, types.UserWithAdminPermissions).Return(database.User{
		Username:        req.Username,
		UUID:            req.Username,
		ID:              1,
		RoleAssignments: superAdminRoleAssignments(),
	}, nil).Once()

	modelStore.EXPECT().FindByPath(ctx, "opencsg", "wukong").Return(&database.Model{
		Repository: &database.Repository{DefaultBranch: "main"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, types.DatasetRepo, "opencsg", "hellaswag").Return(&database.Repository{
		DefaultBranch: "main",
	}, nil)

	tokenStore.EXPECT().FindByUID(ctx, int64(1)).Return(&database.AccessToken{Token: "foo"}, nil)

	frameStore.EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{
		ID:          1,
		FrameImage:  "lm-finetune:0.4.6",
		ComputeType: string(types.ResourceTypeCPU),
	}, nil)

	repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
		return got.RepoType == types.ModelRepo && got.Ref == "main"
	})).Return(&types.Commit{ID: "model-commit"}, nil).Once()
	repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
		return got.RepoType == types.DatasetRepo && got.Ref == "dev"
	})).Return(&types.Commit{ID: "dataset-commit"}, nil).Once()

	repoComp.EXPECT().GetNamespaceBillingUUID(ctx, "testuser").Return("testuser", nil)

	repoComp.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()
	e, err := c.CreateFinetuneJob(ctx, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "share mode is deprecated")
	require.Nil(t, e)
}

// TestFinetuneComponent_CreateFinetuneJob_ResolveRevision checks that the model
// and dataset revisions passed to the training job are commit SHAs, so clients
// such as ms-swift do not rewrite them to their own default branch convention.
func TestFinetuneComponent_CreateFinetuneJob_ResolveRevision(t *testing.T) {
	cases := []struct {
		name                    string
		defaultBranch           string
		requested               string
		datasetCommit           func(ref string) (*types.Commit, error)
		expectedDatasetRevision string
		wantDatasetRefs         []string
	}{
		{
			name:          "omitted revision resolves the default branch commit",
			defaultBranch: "master",
			requested:     "",
			datasetCommit: func(ref string) (*types.Commit, error) {
				return &types.Commit{ID: ref + "-commit"}, nil
			},
			expectedDatasetRevision: "master-commit",
			wantDatasetRefs:         []string{"master"},
		},
		{
			name:          "existing revision resolves its own commit",
			defaultBranch: "master",
			requested:     "dev",
			datasetCommit: func(ref string) (*types.Commit, error) {
				return &types.Commit{ID: ref + "-commit"}, nil
			},
			expectedDatasetRevision: "dev-commit",
			wantDatasetRefs:         []string{"dev"},
		},
		{
			name:          "missing revision falls back to the default branch commit",
			defaultBranch: "master",
			requested:     "main",
			datasetCommit: func(ref string) (*types.Commit, error) {
				if ref == "main" {
					return &types.Commit{}, nil
				}
				return &types.Commit{ID: ref + "-commit"}, nil
			},
			expectedDatasetRevision: "master-commit",
			wantDatasetRefs:         []string{"main", "master"},
		},
		{
			name:          "unresolvable revision keeps the requested value",
			defaultBranch: "master",
			requested:     "dev",
			datasetCommit: func(ref string) (*types.Commit, error) {
				return nil, errors.New("git error")
			},
			expectedDatasetRevision: "dev",
			wantDatasetRefs:         []string{"dev"},
		},
		{
			name:          "transient lookup error keeps the requested value when the default branch is readable",
			defaultBranch: "master",
			requested:     "dev",
			datasetCommit: func(ref string) (*types.Commit, error) {
				if ref == "dev" {
					return nil, errors.New("git backend timeout")
				}
				return &types.Commit{ID: ref + "-commit"}, nil
			},
			expectedDatasetRevision: "dev",
			wantDatasetRefs:         []string{"dev"},
		},
		{
			name:          "default branch lookup failure keeps the requested value",
			defaultBranch: "master",
			requested:     "main",
			datasetCommit: func(ref string) (*types.Commit, error) {
				if ref == "main" {
					return &types.Commit{}, nil
				}
				return nil, errors.New("git error")
			},
			expectedDatasetRevision: "main",
			wantDatasetRefs:         []string{"main", "master"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.TODO()
			cfg := &config.Config{}
			cfg.Argo.QuotaGPUNumber = "1"

			req := types.FinetuneReq{
				UserUUID:           "testuser",
				TaskName:           "testtask",
				ModelId:            "opencsg/wukong",
				Username:           "testuser",
				Namespace:          "testuser",
				ResourceId:         4,
				DatasetId:          "opencsg/hellaswag",
				RuntimeFrameworkId: 1,
				Hardware: types.HardWare{
					Gpu: types.Processor{
						Num:          "1",
						ResourceName: "nvidia.com/gpu",
					},
					Cpu: types.CPU{
						Num: "4",
					},
					Memory: "32Gi",
				},
				Image:           "lm-finetune:0.4.6",
				RepoType:        "model",
				TaskType:        "finetune",
				Token:           "foo",
				Epochs:          3,
				Revision:        "main",
				DatasetRevision: tc.requested,
				Nodes:           []types.Node{{Name: "node1", EnableVXPU: false, HasXPU: false}},
			}
			resource, err := json.Marshal(req.Hardware)
			require.Nil(t, err)

			mockDeployer := mockdeploy.NewMockDeployer(t)
			mockUser := mockdb.NewMockUserStore(t)
			modelStore := mockdb.NewMockModelStore(t)
			spaceResStore := mockdb.NewMockSpaceResourceStore(t)
			datasetStore := mockdb.NewMockDatasetStore(t)
			mirrorStore := mockdb.NewMockMirrorStore(t)
			tokenStore := mockdb.NewMockAccessTokenStore(t)
			repoStore := mockdb.NewMockRepoStore(t)
			frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
			argoStore := mockdb.NewMockArgoWorkFlowStore(t)
			acctComp := mockComps.NewMockAccountingComponent(t)
			repoComp := mockComps.NewMockRepoComponent(t)
			clusterStore := mockdb.NewMockClusterInfoStore(t)

			c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
				tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, clusterStore)

			mockUser.EXPECT().FindByUsername(ctx, req.Username, types.UserWithAdminPermissions).Return(database.User{
				Username:        req.Username,
				UUID:            req.Username,
				ID:              1,
				RoleAssignments: superAdminRoleAssignments(),
			}, nil).Once()

			modelStore.EXPECT().FindByPath(ctx, "opencsg", "wukong").Return(&database.Model{
				Repository: &database.Repository{DefaultBranch: "main"},
			}, nil)

			repoStore.EXPECT().FindByPath(ctx, types.DatasetRepo, "opencsg", "hellaswag").Return(&database.Repository{
				DefaultBranch: tc.defaultBranch,
			}, nil)

			tokenStore.EXPECT().FindByUID(ctx, int64(1)).Return(&database.AccessToken{Token: "foo"}, nil)

			frameStore.EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{
				ID:          1,
				FrameImage:  "lm-finetune:0.4.6",
				ComputeType: string(types.ResourceTypeGPU),
			}, nil)

			spaceResStore.EXPECT().FindByID(ctx, int64(4)).Return(&database.SpaceResource{
				ID:        4,
				Name:      "1 GPU · 4 vCPU · 32Gi",
				ClusterID: "cluster-1",
				Resources: string(resource),
			}, nil)

			repoComp.EXPECT().GetNamespaceBillingUUID(ctx, "testuser").Return("testuser", nil)
			repoComp.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "cluster-1", OrderDetailID: 0, CurrentUser: "testuser"}, mock.Anything).Return(&types.CheckExclusiveResp{}, nil)

			clusterStore.EXPECT().FindNodeByClusterID(ctx, "cluster-1").Return([]database.ClusterNode{
				{Name: "node1", Schedulable: true},
			}, nil)

			var datasetRefs []string
			repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
				return got.RepoType == types.ModelRepo
			})).Return(&types.Commit{ID: "model-commit"}, nil)
			repoComp.EXPECT().LastCommit(ctx, mock.MatchedBy(func(got *types.GetCommitsReq) bool {
				return got.RepoType == types.DatasetRepo
			})).RunAndReturn(func(_ context.Context, got *types.GetCommitsReq) (*types.Commit, error) {
				datasetRefs = append(datasetRefs, got.Ref)
				return tc.datasetCommit(got.Ref)
			})

			mockDeployer.EXPECT().SubmitFinetuneJob(ctx, mock.MatchedBy(func(got types.FinetuneReq) bool {
				return got.Revision == "model-commit" && got.DatasetRevision == tc.expectedDatasetRevision
			})).Return(&types.ArgoWorkFlowRes{
				ID:       1,
				TaskName: "test",
			}, nil)

			repoComp.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()

			res, err := c.CreateFinetuneJob(ctx, req)
			require.Nil(t, err)
			require.NotNil(t, res)
			require.Equal(t, "test", res.TaskName)
			require.Equal(t, tc.wantDatasetRefs, datasetRefs)
		})
	}
}

// TestFinetuneComponent_CreateFinetuneJob_NonAdminNamespace checks the expected user query options.
func TestFinetuneComponent_CreateFinetuneJob_NonAdminNamespace(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	cfg.Argo.QuotaGPUNumber = "1"
	mockDeployer := mockdeploy.NewMockDeployer(t)
	mockUser := mockdb.NewMockUserStore(t)
	modelStore := mockdb.NewMockModelStore(t)
	spaceResStore := mockdb.NewMockSpaceResourceStore(t)
	datasetStore := mockdb.NewMockDatasetStore(t)
	mirrorStore := mockdb.NewMockMirrorStore(t)
	tokenStore := mockdb.NewMockAccessTokenStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
	argoStore := mockdb.NewMockArgoWorkFlowStore(t)
	acctComp := mockComps.NewMockAccountingComponent(t)
	repoComp := mockComps.NewMockRepoComponent(t)

	req := types.FinetuneReq{
		Username:           "testuser",
		TaskName:           "testtask",
		RuntimeFrameworkId: 1,
		ResourceId:         4,
		ModelId:            "opencsg/wukong",
		DatasetId:          "opencsg/hellaswag",
		Namespace:          "org1",
		Epochs:             3,
		ShareMode:          false,
	}

	t.Run("namespace_permission_error", func(t *testing.T) {
		c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
			tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, nil)
		mockUser.EXPECT().FindByUsername(ctx, req.Username, types.UserWithAdminPermissions).Return(database.User{
			Username: req.Username,
			UUID:     req.Username,
			ID:       1,
			RoleMask: "",
		}, nil).Once()
		repoComp.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "org1", rebac.NamespaceCanWrite).Return(false, errors.New("rpc error")).Once()
		_, err := c.CreateFinetuneJob(ctx, req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to check namespace permission")
	})
	t.Run("namespace_forbidden", func(t *testing.T) {
		c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
			tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, nil)
		mockUser.EXPECT().FindByUsername(ctx, req.Username, types.UserWithAdminPermissions).Return(database.User{
			Username: req.Username,
			UUID:     req.Username,
			ID:       1,
			RoleMask: "",
		}, nil).Once()
		repoComp.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "org1", rebac.NamespaceCanWrite).Return(false, nil).Once()
		_, err := c.CreateFinetuneJob(ctx, req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "do not have permission to create finetune in this namespace")
	})
}

func TestEvaluationComponent_GetFinetune(t *testing.T) {
	ctx := context.TODO()

	cfg := &config.Config{}
	cfg.Argo.QuotaGPUNumber = "1"

	mockDeployer := mockdeploy.NewMockDeployer(t)
	mockUser := mockdb.NewMockUserStore(t)
	modelStore := mockdb.NewMockModelStore(t)
	spaceResStore := mockdb.NewMockSpaceResourceStore(t)
	datasetStore := mockdb.NewMockDatasetStore(t)
	mirrorStore := mockdb.NewMockMirrorStore(t)
	tokenStore := mockdb.NewMockAccessTokenStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
	argoStore := mockdb.NewMockArgoWorkFlowStore(t)
	acctComp := mockComps.NewMockAccountingComponent(t)
	repoComp := mockComps.NewMockRepoComponent(t)

	req := types.FinetineGetReq{
		Username: "testuser",
		ID:       1,
	}

	c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
		tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, nil)

	argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{
		ID:       1,
		TaskName: "test",
	}, nil)

	e, err := c.GetFinetuneJob(ctx, req)

	require.NotNil(t, e)
	require.Equal(t, "test", e.TaskName)
	require.Nil(t, err)
}

func TestEvaluationComponent_DeleteFinetune(t *testing.T) {
	ctx := context.TODO()

	cfg := &config.Config{}
	cfg.Argo.QuotaGPUNumber = "1"

	mockDeployer := mockdeploy.NewMockDeployer(t)
	mockUser := mockdb.NewMockUserStore(t)
	modelStore := mockdb.NewMockModelStore(t)
	spaceResStore := mockdb.NewMockSpaceResourceStore(t)
	datasetStore := mockdb.NewMockDatasetStore(t)
	mirrorStore := mockdb.NewMockMirrorStore(t)
	tokenStore := mockdb.NewMockAccessTokenStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	frameStore := mockdb.NewMockRuntimeFrameworksStore(t)
	argoStore := mockdb.NewMockArgoWorkFlowStore(t)
	acctComp := mockComps.NewMockAccountingComponent(t)
	repoComp := mockComps.NewMockRepoComponent(t)

	c := NewTestFinetuneComponent(cfg, mockDeployer, mockUser, modelStore, spaceResStore, datasetStore, mirrorStore,
		tokenStore, repoStore, frameStore, argoStore, acctComp, repoComp, nil, nil, nil)

	argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{
		ID:        1,
		RepoIds:   []string{"Rowan/hellaswag"},
		Datasets:  []string{"Rowan/hellaswag"},
		RepoType:  "model",
		Username:  "test",
		TaskName:  "test",
		TaskId:    "test",
		TaskType:  "evaluation",
		Status:    "Succeed",
		ClusterID: "test",
		Namespace: "test",
	}, nil)

	req := types.EvaluationDelReq{
		Username:  "test",
		ID:        1,
		TaskID:    "test",
		ClusterID: "test",
		Namespace: "test",
	}
	argoStore.EXPECT().DeleteWorkFlow(ctx, int64(1)).Return(nil)

	mockDeployer.EXPECT().DeleteFinetuneJob(ctx, req).Return(nil)

	err := c.DeleteFinetuneJob(ctx, req)
	require.Nil(t, err)
}

func TestFinetuneComponent_ReadJobLogsNonStream(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}

	t.Run("find-workflow-logs-success", func(t *testing.T) {
		mockDeployer := mockdeploy.NewMockDeployer(t)
		argoStore := mockdb.NewMockArgoWorkFlowStore(t)
		mockUserSvcClient := mockrpc.NewMockUserSvcClient(t)

		c := NewTestFinetuneComponent(cfg, mockDeployer, nil, nil, nil, nil, nil,
			nil, nil, nil, argoStore, nil, nil, nil, mockUserSvcClient, nil)

		req := types.FinetuneLogReq{
			CurrentUser: "testuser",
			ID:          1,
		}

		mockUserSvcClient.EXPECT().GetUserByName(ctx, "testuser").Return(&types.User{
			ID:         1,
			UUID:       "testuser",
			Roles:      []string{"super_admin"},
			Admin:      true,
			SuperAdmin: true,
		}, nil)

		argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{
			ID:         1,
			TaskId:     "test-task",
			SubmitTime: time.Now(),
			UserUUID:   "testuser",
		}, nil)

		mockUserSvcClient.EXPECT().GetNameSpaceInfoByUUID(ctx, "testuser").Return(&rpc.Namespace{
			UUID:   "testuser",
			NSType: "user",
			User:   rpc.User{ID: 1},
		}, nil)

		expectedLogs := &loki.LokiQueryResponse{}
		mockDeployer.EXPECT().GetWorkflowLogsNonStream(ctx, mock.Anything, mock.Anything).Return(expectedLogs, nil)

		logs, err := c.ReadJobLogsNonStream(ctx, req)
		require.NoError(t, err)
		require.Equal(t, "", logs)
	})

	t.Run("find-workflow-logs-failed", func(t *testing.T) {
		mockDeployer := mockdeploy.NewMockDeployer(t)
		argoStore := mockdb.NewMockArgoWorkFlowStore(t)
		mockUserSvcClient := mockrpc.NewMockUserSvcClient(t)

		c := NewTestFinetuneComponent(cfg, mockDeployer, nil, nil, nil, nil, nil,
			nil, nil, nil, argoStore, nil, nil, nil, mockUserSvcClient, nil)

		req := types.FinetuneLogReq{
			CurrentUser: "testuser",
			ID:          1,
		}

		expectedErr := errors.New("not found")
		argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{}, expectedErr)

		_, err := c.ReadJobLogsNonStream(ctx, req)
		require.NotNil(t, err)
	})

	t.Run("get-logs-failed", func(t *testing.T) {
		mockDeployer := mockdeploy.NewMockDeployer(t)
		argoStore := mockdb.NewMockArgoWorkFlowStore(t)
		mockUserSvcClient := mockrpc.NewMockUserSvcClient(t)

		c := NewTestFinetuneComponent(cfg, mockDeployer, nil, nil, nil, nil, nil,
			nil, nil, nil, argoStore, nil, nil, nil, mockUserSvcClient, nil)
		req := types.FinetuneLogReq{
			CurrentUser: "testuser",
			ID:          1,
		}

		mockUserSvcClient.EXPECT().GetUserByName(ctx, "testuser").Return(&types.User{
			ID:         1,
			UUID:       "testuser",
			Roles:      []string{"super_admin"},
			Admin:      true,
			SuperAdmin: true,
		}, nil)

		argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{
			ID:         1,
			TaskId:     "test-task",
			SubmitTime: time.Now(),
			UserUUID:   "testuser",
		}, nil)

		mockUserSvcClient.EXPECT().GetNameSpaceInfoByUUID(ctx, "testuser").Return(&rpc.Namespace{
			UUID:   "testuser",
			NSType: "user",
			User:   rpc.User{ID: 1},
		}, nil)

		expectedErr := errors.New("failed to get logs")
		mockDeployer.EXPECT().GetWorkflowLogsNonStream(ctx, mock.Anything, mock.Anything).Return(nil, expectedErr)

		_, err := c.ReadJobLogsNonStream(ctx, req)
		require.NotNil(t, err)
	})
}

func TestFinetuneComponent_ReadJobLogsInStream(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}

	t.Run("wf-logs-success", func(t *testing.T) {
		mockDeployer := mockdeploy.NewMockDeployer(t)
		argoStore := mockdb.NewMockArgoWorkFlowStore(t)
		mockUserSvcClient := mockrpc.NewMockUserSvcClient(t)

		c := NewTestFinetuneComponent(cfg, mockDeployer, nil, nil, nil, nil, nil,
			nil, nil, nil, argoStore, nil, nil, nil, mockUserSvcClient, nil)

		req := types.FinetuneLogReq{
			CurrentUser: "testuser",
			ID:          1,
		}

		mockUserSvcClient.EXPECT().GetUserByName(ctx, "testuser").Return(&types.User{
			ID:         1,
			UUID:       "testuser",
			Roles:      []string{"super_admin"},
			Admin:      true,
			SuperAdmin: true,
		}, nil)

		argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{
			ID:         1,
			TaskId:     "test-task",
			SubmitTime: time.Now(),
			UserUUID:   "testuser",
		}, nil)

		mockUserSvcClient.EXPECT().GetNameSpaceInfoByUUID(ctx, "testuser").Return(&rpc.Namespace{
			UUID:   "testuser",
			NSType: "user",
			User:   rpc.User{ID: 1},
		}, nil)

		expectedReader := &deploy.MultiLogReader{}
		mockDeployer.EXPECT().GetWorkflowLogsInStream(ctx, mock.Anything, mock.Anything).Return(expectedReader, nil)

		reader, err := c.ReadJobLogsInStream(ctx, req)
		require.NoError(t, err)
		require.Equal(t, expectedReader, reader)
	})

	t.Run("find workflow failed", func(t *testing.T) {
		mockDeployer := mockdeploy.NewMockDeployer(t)
		argoStore := mockdb.NewMockArgoWorkFlowStore(t)
		mockUserSvcClient := mockrpc.NewMockUserSvcClient(t)

		c := NewTestFinetuneComponent(cfg, mockDeployer, nil, nil, nil, nil, nil,
			nil, nil, nil, argoStore, nil, nil, nil, mockUserSvcClient, nil)

		req := types.FinetuneLogReq{
			CurrentUser: "testuser",
			ID:          1,
		}

		expectedErr := errors.New("not found")
		argoStore.EXPECT().FindByID(ctx, int64(1)).Return(database.ArgoWorkflow{}, expectedErr)

		_, err := c.ReadJobLogsInStream(ctx, req)
		require.NotNil(t, err)
	})
}

func TestFinetuneComponent_OrgFinetuneInstances(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	mockDeployTask := mockdb.NewMockDeployTaskStore(t)
	mockRepoComp := mockComps.NewMockRepoComponent(t)
	mockAcctComp := mockComps.NewMockAccountingComponent(t)
	req := &types.OrgFinetunesReq{
		Namespace:   "org1",
		CurrentUser: "user1",
		PageOpts:    types.PageOpts{Page: 1, PageSize: 10},
	}
	mockRepoComp.EXPECT().CheckCurrentUserPermission(ctx, "user1", "org1", rebac.NamespaceCanRead).Return(true, nil)
	mockAcctComp.EXPECT().QueryPricesBySKUType("", mock.Anything).Return(nil, nil)
	mockDeployTask.EXPECT().ListDeployByOwnerNamespace(ctx, "org1", mock.Anything).Return([]database.Deploy{
		{ID: 1, DeployName: "ft1", OwnerNamespace: "org1", RepoID: 101, Status: 1},
	}, 1, nil)
	c := NewTestFinetuneComponent(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, mockAcctComp, mockRepoComp, mockDeployTask, nil, nil)
	res, total, err := c.OrgFinetuneInstances(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, res, 1)
	require.Equal(t, "ft1", res[0].DeployName)
}

func TestFinetuneComponent_OrgFinetuneJobs(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	mockArgoStore := mockdb.NewMockArgoWorkFlowStore(t)
	mockRepoComp := mockComps.NewMockRepoComponent(t)
	mockAcctComp := mockComps.NewMockAccountingComponent(t)
	req := &types.OrgFinetunesReq{
		Namespace:   "org1",
		CurrentUser: "user1",
		PageOpts:    types.PageOpts{Page: 1, PageSize: 10},
	}
	mockRepoComp.EXPECT().CheckCurrentUserPermission(ctx, "user1", "org1", rebac.NamespaceCanRead).Return(true, nil)
	mockAcctComp.EXPECT().QueryPricesBySKUType("", mock.Anything).Return(nil, nil)
	mockArgoStore.EXPECT().FindByUsername(ctx, "org1", types.TaskTypeFinetune, 10, 1).Return([]database.ArgoWorkflow{
		{ID: 1, TaskName: "ftjob1", Username: "org1", TaskType: types.TaskTypeFinetune},
	}, 1, nil)
	c := NewTestFinetuneComponent(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, mockArgoStore, mockAcctComp, mockRepoComp, nil, nil, nil)
	res, total, err := c.OrgFinetuneJobs(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, res, 1)
	require.Equal(t, "ftjob1", res[0].TaskName)
}
