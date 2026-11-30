package component

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/mock"

	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

func TestMCPServerComponent_Create(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	req := &types.CreateMCPServerReq{
		CreateRepoReq: types.CreateRepoReq{
			Username:      "user",
			Namespace:     "test-namespace",
			Name:          "test-server",
			Nickname:      "n",
			License:       "MIT",
			DefaultBranch: "main",
		},
	}

	user := database.User{
		UUID:     "user-uuid",
		Username: "user",
		Email:    "foo@bar.com",
	}

	dbrepo := &database.Repository{
		ID:       321,
		User:     user,
		Tags:     []database.Tag{{Name: "t1"}},
		Name:     "test-server",
		License:  "MIT",
		Nickname: "n",
		Path:     "test-namespace/test-server",
	}

	mc.mocks.components.repo.EXPECT().CreateRepo(ctx, types.CreateRepoReq{
		DefaultBranch: "main",
		Readme:        generateReadmeData("MIT"),
		License:       "MIT",
		Namespace:     "test-namespace",
		Name:          "test-server",
		Nickname:      "n",
		RepoType:      types.MCPServerRepo,
		Username:      "user",
		CommitFiles: []types.CommitFile{
			{
				Content: "\n---\nlicense: MIT\n---\n\t",
				Path:    types.ReadmeFileName,
			},
		},
	}).Return(nil, dbrepo, &gitserver.CommitFilesReq{}, nil)

	mc.mocks.gitServer.EXPECT().CommitFiles(ctx, gitserver.CommitFilesReq{}).Return(nil)

	mc.mocks.stores.MCPServerMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.MCPServer{
		RepositoryID:  dbrepo.ID,
		Configuration: req.Configuration,
		Repository:    dbrepo,
	}, "test-namespace/test-server").Return(&database.MCPServer{
		ID:            321,
		RepositoryID:  dbrepo.ID,
		Configuration: req.Configuration,
		Repository:    dbrepo,
	}, nil)

	var wg sync.WaitGroup
	wg.Add(1)
	mc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.MCPServerRepo &&
				req.Operation == types.OperationCreate &&
				req.RepoPath == "test-namespace/test-server" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()
	res, err := mc.Create(ctx, req)
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, res.RepositoryID, int64(321))
	require.Equal(t, res.Name, "test-server")
	require.Equal(t, res.Nickname, "n")
	require.Equal(t, res.Path, "test-namespace/test-server")
	wg.Wait()
}

func TestMCPServerComponent_Delete(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	req := &types.UpdateMCPServerReq{
		UpdateRepoReq: types.UpdateRepoReq{
			Username:  "user",
			Namespace: "test-namespace",
			Name:      "test-server",
		},
	}

	user := database.User{
		UUID:     "user-uuid",
		Username: "user",
		Email:    "foo@bar.com",
	}

	dbrepo := &database.Repository{
		ID:       321,
		User:     user,
		Tags:     []database.Tag{{Name: "t1"}},
		Name:     "test-server",
		License:  "MIT",
		Nickname: "n",
		Path:     "test-namespace/test-server",
	}

	mc.mocks.stores.MCPServerMock().EXPECT().ByPath(ctx, "test-namespace", "test-server").Return(&database.MCPServer{
		ID:           321,
		RepositoryID: 123,
		Repository:   dbrepo,
	}, nil)

	mc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, "user", dbrepo, rebac.RepositoryCanAdmin).Return(true, nil)

	mc.mocks.components.repo.EXPECT().DeleteRepo(ctx, types.DeleteRepoReq{
		Username:  req.Username,
		Namespace: req.Namespace,
		Name:      req.Name,
		RepoType:  types.MCPServerRepo,
	}).Return(dbrepo, nil)

	mc.mocks.stores.MCPServerMock().EXPECT().Delete(ctx, database.MCPServer{
		ID:           321,
		RepositoryID: 123,
		Repository:   dbrepo,
	}).Return(nil)

	var wg sync.WaitGroup
	wg.Add(1)
	mc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.MCPServerRepo &&
				req.Operation == types.OperationDelete &&
				req.RepoPath == "test-namespace/test-server" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()
	err := mc.Delete(ctx, req)
	require.Nil(t, err)
	wg.Wait()
}

func TestMCPServerComponent_Update(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	config := "abc"

	req := &types.UpdateMCPServerReq{
		UpdateRepoReq: types.UpdateRepoReq{
			Username:  "user",
			Namespace: "test-namespace",
			Name:      "test-server",
			RepoType:  types.MCPServerRepo,
		},
		Configuration: &config,
	}

	user := database.User{
		Username: "user",
		Email:    "foo@bar.com",
	}

	dbrepo := &database.Repository{
		ID:       321,
		User:     user,
		Tags:     []database.Tag{{Name: "t1"}},
		Name:     "test-server",
		License:  "MIT",
		Nickname: "n",
		Path:     "test-namespace/test-server",
	}

	mc.mocks.stores.MCPServerMock().EXPECT().ByPath(ctx, "test-namespace", "test-server").Return(&database.MCPServer{
		RepositoryID: 123,
		Repository:   dbrepo,
	}, nil)

	mc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, "user", dbrepo, rebac.RepositoryCanAdmin).Return(true, nil)

	mc.mocks.components.repo.EXPECT().UpdateRepo(ctx, req.UpdateRepoReq).Return(dbrepo, nil)

	mc.mocks.stores.MCPServerMock().EXPECT().Update(ctx, database.MCPServer{
		RepositoryID:  int64(123),
		Repository:    dbrepo,
		Configuration: config,
	}).Return(&database.MCPServer{
		RepositoryID:  int64(123),
		Repository:    dbrepo,
		Configuration: config,
	}, nil)

	res, err := mc.Update(ctx, req)
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, res.Configuration, config)
}

func TestMCPServerComponent_Show(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	user := database.User{
		Username: "user",
		Email:    "foo@bar.com",
	}

	dbrepo := &database.Repository{
		ID:         321,
		User:       user,
		Tags:       []database.Tag{{Name: "t1"}},
		Name:       "n",
		License:    "MIT",
		Nickname:   "n",
		Path:       "ns/n",
		SyncStatus: types.SyncStatusInProgress,
	}

	mc.mocks.stores.MCPServerMock().EXPECT().ByPath(ctx, "ns", "n").Return(&database.MCPServer{
		RepositoryID: 123,
		Repository:   dbrepo,
	}, nil)

	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", dbrepo).Return(&types.UserRepoPermission{
		CanRead:  true,
		CanWrite: true,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(dbrepo).Return(
		types.MirrorRepoSyncStart,
	)

	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{}, nil)

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", dbrepo.ID).Return(false, nil)

	res, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, res.UserLikes, false)
	require.Equal(t, res.Path, "ns/n")
	require.Equal(t, res.MirrorTaskStatus, types.MirrorRepoSyncStart)
	require.Equal(t, res.SyncStatus, types.SyncStatusInProgress)
	require.True(t, res.CanWrite)
	require.True(t, res.CanRead)
	require.False(t, res.CanAdmin)
}

func TestMCPServerComponent_Index(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	user := database.User{
		Username: "user",
		Email:    "foo@bar.com",
	}

	dbrepo := &database.Repository{
		ID:       321,
		User:     user,
		Tags:     []database.Tag{{Name: "t1"}},
		Name:     "n",
		License:  "MIT",
		Nickname: "n",
		Path:     "ns/n",
	}

	filter := &types.RepoFilter{
		Username: "user",
	}

	mc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.MCPServerRepo, "user", filter, 10, 1).
		Return([]*database.Repository{dbrepo}, 1, nil)

	mc.mocks.stores.MCPServerMock().EXPECT().ByRepoIDs(ctx, []int64{321}).Return([]database.MCPServer{
		{
			RepositoryID: 321,
			Repository:   dbrepo,
		},
	}, nil)

	res, total, err := mc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, total, 1)
}

func TestMCPServerComponent_Index_HalfCreatedRepos(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	user := database.User{
		Username: "user",
		Email:    "foo@bar.com",
	}

	repo1 := &database.Repository{
		ID:       321,
		User:     user,
		Tags:     []database.Tag{{Name: "t1"}},
		Name:     "complete-repo",
		License:  "MIT",
		Nickname: "complete-repo",
		Path:     "ns/complete-repo",
	}

	repo2 := &database.Repository{
		ID:       322,
		User:     user,
		Tags:     []database.Tag{{Name: "t2"}},
		Name:     "half-created",
		License:  "MIT",
		Nickname: "half-created",
		Path:     "ns/half-created",
	}

	filter := &types.RepoFilter{
		Username: "user",
	}

	mc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.MCPServerRepo, "user", filter, 10, 1).
		Return([]*database.Repository{repo1, repo2}, 2, nil)

	mc.mocks.stores.MCPServerMock().EXPECT().ByRepoIDs(ctx, []int64{321, 322}).Return([]database.MCPServer{
		{
			RepositoryID: 321,
			Repository:   repo1,
		},
	}, nil)

	res, total, err := mc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, total, 2)
	require.Len(t, res, 1)
}

// TestMCPServerComponent_PropertiesAdminAuthorized verifies request authorization removes repository scope filtering.
func TestMCPServerComponent_PropertiesAdminAuthorized(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	mc := initializeTestMCPServerComponent(ctx, t)
	req := &types.MCPPropertyFilter{CurrentUser: "module-admin", Kind: types.MCPPropTool, Search: "tool", Per: 10, Page: 2}
	mc.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).
		Return(&rpc.User{UUID: "module-admin-uuid", Roles: []string{"asset_admin"}}, nil).Once()
	mc.mocks.stores.MCPServerMock().EXPECT().ListProperties(ctx, mock.MatchedBy(func(filter *types.MCPPropertyFilter) bool {
		return filter.IsAdmin && len(filter.AccessibleRepositoryIDs) == 0 &&
			filter.Kind == types.MCPPropTool && filter.Search == "tool" && filter.Per == 10 && filter.Page == 2
	})).Return(nil, 0, nil).Once()

	result, total, err := mc.Properties(ctx, req)
	require.NoError(t, err)
	require.Empty(t, result)
	require.Zero(t, total)
}

// TestMCPServerComponent_Properties verifies an ordinary super-admin request lists tools within its readable repositories.
func TestMCPServerComponent_Properties(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	req := &types.MCPPropertyFilter{
		CurrentUser: "user",
		Kind:        types.MCPPropTool,
	}

	mc.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user", "user").Return(&rpc.User{
		Username:   "user",
		UUID:       "user-uuid",
		Roles:      []string{"maintainer"},
		SuperAdmin: true,
	}, nil)
	mc.rebac.(*mockrebac.MockAuthorizer).EXPECT().ListObjects(ctx, rebac.ListObjectsRequest{
		Subject: rebac.UserSubject("user-uuid"), Relation: rebac.RepositoryCanRead,
		ObjectType: rebac.ObjectTypeRepository, Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.ListObjectsResult{Objects: []rebac.Object{rebac.RepositoryObject(1)}}, nil).Once()

	mc.mocks.stores.MCPServerMock().EXPECT().ListProperties(ctx, req).Return([]database.MCPServerProperty{
		{
			ID:          1,
			Kind:        "tool",
			MCPServerID: 1,
			MCPServer: &database.MCPServer{
				RepositoryID: 1,
				Repository:   &database.Repository{},
			},
		},
	}, 1, nil)

	res, total, err := mc.Properties(ctx, req)
	require.Nil(t, err)
	require.False(t, req.IsAdmin)
	require.Equal(t, []int64{1}, req.AccessibleRepositoryIDs)
	require.NotNil(t, res)
	require.Equal(t, total, 1)
}

func TestMCPServerComponent_OrgMCPServers(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	cases := []struct {
		role       types.UserRole
		publicOnly bool
	}{
		{"", true},
		{types.UserAdmin, false},
	}

	for _, c := range cases {
		t.Run(string(c.role), func(t *testing.T) {
			mc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "foo", "ns", rebac.NamespaceCanRead).Return(c.role != "", nil).Once()
			mc.mocks.stores.MCPServerMock().EXPECT().ByOrgPath(ctx, "ns", 1, 1, c.publicOnly).Return([]database.MCPServer{
				{ID: 1, Repository: &database.Repository{Name: "r1"}},
				{ID: 2, Repository: &database.Repository{Name: "r2"}},
				{ID: 3, Repository: &database.Repository{Name: "r3"}},
			}, 100, nil)
			res, count, err := mc.OrgMCPServers(ctx, &types.OrgMCPsReq{
				Namespace:   "ns",
				CurrentUser: "foo",
				PageOpts: types.PageOpts{
					Page:     1,
					PageSize: 1,
				},
			})
			require.Nil(t, err)
			require.Equal(t, 100, count)
			require.Equal(t, []types.MCPServer{
				{ID: 1, Name: "r1"},
				{ID: 2, Name: "r2"},
				{ID: 3, Name: "r3"},
			}, res)
		})

	}
}

func TestMCPServerComponent_updateSpaceMetaTag(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	user := &rpc.User{
		Username: "user",
		Roles:    []string{"admin"},
	}

	req := &types.DeployMCPServerReq{
		CreateRepoReq: types.CreateRepoReq{
			Username:  "user",
			Namespace: "test-namespace",
			Name:      "test-server",
			RepoType:  types.SpaceRepo,
		},
	}

	getFileContentReq := gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.DefaultBranch,
		Path:      types.REPOCARD_FILENAME,
		RepoType:  types.SpaceRepo,
	}

	updateReq := &types.UpdateFileReq{
		Username:  req.Username,
		Branch:    types.MainBranch,
		Message:   "update mcp server tag",
		FilePath:  types.REPOCARD_FILENAME,
		RepoType:  types.SpaceRepo,
		Namespace: req.Namespace,
		Name:      req.Name,
		Content:   "LS0tCm1jcHNlcnZlcnM6CiAgICAtIC8KCi0tLQo=",
	}

	mc.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, getFileContentReq).Return(&types.File{
		Content: "",
	}, nil)

	mc.mocks.gitServer.EXPECT().UpdateRepoFile(updateReq).Return(nil)

	err := mc.updateSpaceMetaTag(req, user)
	require.Nil(t, err)
}

// TestMCPServerComponent_DeployNamespaceWritePermission verifies deployment follows the destination namespace permission decision for every role.
func TestMCPServerComponent_DeployNamespaceWritePermission(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		superAdmin bool
		canWrite   bool
	}{
		{name: "module administrator", role: "asset_admin"},
		{name: "legacy administrator", role: "admin"},
		{name: "global administrator denied", role: "maintainer", superAdmin: true},
		{name: "global administrator allowed", role: "maintainer", superAdmin: true, canWrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			mc := initializeTestMCPServerComponent(ctx, t)
			req := &types.DeployMCPServerReq{
				CurrentUser: "alice", MCPRepo: types.RepoRequest{Namespace: "source", Name: "mcp"},
				CreateRepoReq: types.CreateRepoReq{Namespace: "target", Name: "space"},
				ResourceID:    1, ClusterID: "cluster",
			}
			source := &database.Repository{ID: 4, DefaultBranch: "main"}
			resource := &database.SpaceResource{ID: 1}
			mc.mocks.stores.MCPServerMock().EXPECT().ByPath(ctx, "source", "mcp").Return(&database.MCPServer{Repository: source}, nil).Once()
			mc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", source, rebac.RepositoryCanRead).Return(true, nil).Once()
			mc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, req.ResourceID).Return(resource, nil).Once()
			mc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{
				UserName: "alice", CurrentUser: "alice", ClusterID: "cluster",
			}, resource).Return(&types.CheckExclusiveResp{}, nil).Once()
			mc.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "target").Return(database.Namespace{Path: "target"}, nil).Once()
			mc.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "alice", "alice").Return(&rpc.User{
				ID: 7, UUID: "alice-uuid", Username: "alice", Email: "alice@example.com",
				Roles: []string{tc.role}, SuperAdmin: tc.superAdmin,
			}, nil).Once()
			persistErr := fmt.Errorf("stop at persistence")
			mc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "alice", "target", rebac.NamespaceCanWrite).Return(tc.canWrite, nil).Once()
			if tc.canWrite {
				mc.mocks.stores.MCPServerMock().EXPECT().CreateSpaceAndRepoForDeploy(ctx, mock.Anything, mock.Anything).Return(rebac.Relationship{}, persistErr).Once()
			}
			result, err := mc.Deploy(ctx, req)
			require.Nil(t, result)
			if tc.canWrite {
				require.ErrorIs(t, err, persistErr)
			} else {
				require.ErrorIs(t, err, errorx.ErrForbidden)
				mc.mocks.stores.MCPServerMock().AssertNotCalled(t, "CreateSpaceAndRepoForDeploy", mock.Anything, mock.Anything, mock.Anything)
			}
		})
	}
}

// TestMCPServerComponent_CheckDeployBranch checks success and both compensation paths.
func TestMCPServerComponent_CheckDeployBranch(t *testing.T) {
	for _, stage := range []string{"success", "clone failure", "default files failure"} {
		t.Run(stage, func(t *testing.T) { testMCPDeploy(t, stage) })
	}
}

// testMCPDeploy verifies that compensation receives the exact committed tuple.
func testMCPDeploy(t *testing.T, stage string) {
	t.Helper()
	ctx := context.TODO()
	mc := initializeTestMCPServerComponent(ctx, t)

	// Use a temporary directory to avoid touching real project files.
	tmpDir := t.TempDir()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	defer func() { require.NoError(t, os.Chdir(origDir)) }()

	templatePath := filepath.Join("docker", "spaces", "templates", "mcp_deploy")
	err = os.MkdirAll(templatePath, 0755)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(templatePath, "app.py"), []byte("print('hello')"), 0644)
	require.NoError(t, err)

	req := &types.DeployMCPServerReq{
		CurrentUser: "user",
		MCPRepo: types.RepoRequest{
			Namespace: "ns",
			Name:      "n",
		},
		CreateRepoReq: types.CreateRepoReq{
			Username:  "user",
			Namespace: "test-namespace",
			Name:      "test-server",
			RepoType:  types.SpaceRepo,
		},
		ResourceID: 1,
		ClusterID:  "cls",
	}

	dbrepo := &database.Repository{
		ID:            321,
		Tags:          []database.Tag{{Name: "t1"}},
		Name:          "n",
		License:       "MIT",
		Nickname:      "n",
		Path:          "ns/n",
		DefaultBranch: "master",
	}

	mc.mocks.stores.MCPServerMock().EXPECT().ByPath(ctx, req.MCPRepo.Namespace, req.MCPRepo.Name).Return(&database.MCPServer{
		RepositoryID: 123,
		Repository:   dbrepo,
	}, nil)

	mc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, req.CurrentUser, dbrepo, rebac.RepositoryCanRead).Return(true, nil)

	mc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, req.ResourceID).Return(&database.SpaceResource{
		ID: 1,
	}, nil)

	mc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "user", ClusterID: "cls", OrderDetailID: 0, CurrentUser: "user"}, &database.SpaceResource{
		ID: 1,
	}).Return(&types.CheckExclusiveResp{}, nil)

	mc.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{
		ID:            1,
		Path:          req.Namespace,
		NamespaceType: database.OrgNamespace,
	}, nil).Once()

	mc.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Email:    "email@example.com",
		Roles:    []string{"user"},
	}, nil)
	mc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, req.Username, req.Namespace, rebac.NamespaceCanWrite).Return(true, nil).Once()

	ownerTuple := rebac.Relationship{Subject: rebac.NewSubject(rebac.ObjectTypeOrganization, "org-uuid"), Relation: rebac.RelationOrganization, Object: rebac.RepositoryObject(dbrepo.ID)}
	mc.mocks.stores.MCPServerMock().EXPECT().CreateSpaceAndRepoForDeploy(ctx, &database.Repository{
		UserID:         int64(1),
		Path:           path.Join(req.Namespace, req.Name),
		GitPath:        common.BuildRelativePath(fmt.Sprintf("%ss", string(req.RepoType)), req.Namespace, req.Name),
		Name:           req.Name,
		Nickname:       req.Nickname,
		Description:    req.Description,
		Private:        req.Private,
		License:        "MIT",
		DefaultBranch:  "master",
		RepositoryType: req.RepoType,
		Hashed:         true,
	}, &database.Space{
		Sdk:           types.MCPSERVER.Name,
		SdkVersion:    "",
		CoverImageUrl: req.CoverImageUrl,
		Env:           "",
		Hardware:      "",
		Secrets:       "",
		Variables:     "",
		Template:      "",
		SKU:           strconv.FormatInt(1, 10),
		ClusterID:     req.ClusterID,
	}).Run(func(_ context.Context, repo *database.Repository, space *database.Space) {
		repo.ID = dbrepo.ID
		space.ID = 456
	}).Return(ownerTuple, nil).Once()

	deployErr := fmt.Errorf("injected deploy failure")
	var cloneErr, filesErr error
	if stage == "clone failure" {
		cloneErr = deployErr
	} else if stage == "default files failure" {
		filesErr = deployErr
		mc.mocks.gitServer.EXPECT().DeleteRepo(mock.Anything, mock.Anything).Return(nil).Once()
	}
	mc.mocks.gitServer.EXPECT().CopyRepository(mock.Anything, mock.Anything).Return(cloneErr).Once()
	if cloneErr == nil {
		mc.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, mock.Anything).Return(&types.File{Content: ""}, nil).Once()
		mc.mocks.gitServer.EXPECT().UpdateRepoFile(mock.Anything).Return(nil).Once()
		mc.mocks.gitServer.EXPECT().CommitFiles(ctx, mock.Anything).Return(filesErr).Once()
	}
	if stage != "success" {
		mc.mocks.stores.MCPServerMock().EXPECT().DeleteSpaceAndRepoForDeploy(ctx, int64(456), dbrepo.ID, ownerTuple).Return(nil).Once()
	}
	res, err := mc.Deploy(ctx, req)
	if stage == "success" {
		require.NoError(t, err)
		require.NotNil(t, res)
		mc.mocks.stores.MCPServerMock().AssertNotCalled(t, "DeleteSpaceAndRepoForDeploy", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	} else {
		require.ErrorIs(t, err, deployErr)
		require.Nil(t, res)
	}
}
