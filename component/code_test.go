package component

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/mock"

	"github.com/stretchr/testify/require"
	mock_component "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestCodeComponentCreateFork(t *testing.T) {
	ctx := context.Background()
	cc := initializeTestCodeComponent(ctx, t)
	req := types.CreateForkReq{SourceNamespace: "source", SourceName: "template", TargetNamespace: "alice", TargetName: "fork"}
	wantReq := req
	wantReq.SourceRepoType = types.CodeRepo
	repo := &database.Repository{ID: 12, Name: "fork", Private: true, DefaultBranch: "main"}
	cc.mocks.components.repo.EXPECT().CreateFork(ctx, wantReq).Return(repo, nil).Once()
	cc.mocks.stores.CodeMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.Code{RepositoryID: 12, Repository: repo}, "alice/fork").Return(&database.Code{ID: 13}, nil).Once()
	got, err := cc.CreateFork(ctx, req)
	require.NoError(t, err)
	require.Equal(t, int64(13), got.ID)
	require.Equal(t, "alice/fork", got.Path)
	require.True(t, got.Private)
}

func TestCodeComponentCreateForkPropagatesFailure(t *testing.T) {
	ctx := context.Background()
	cc := initializeTestCodeComponent(ctx, t)
	want := errors.New("fork failed")
	cc.mocks.components.repo.EXPECT().CreateFork(ctx, mock.Anything).Return(nil, want).Once()
	_, err := cc.CreateFork(ctx, types.CreateForkReq{})
	require.ErrorIs(t, err, want)
}

func TestCodeComponent_Create(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	req := &types.CreateCodeReq{
		CreateRepoReq: types.CreateRepoReq{
			Username:  "user",
			Namespace: "ns",
			Name:      "n",
			License:   "l",
			Readme:    "r",
		},
	}
	dbrepo := &database.Repository{
		ID:   1,
		Path: "ns/n",
		User: database.User{Username: "user", UUID: "user-uuid"},
		Tags: []database.Tag{{Name: "t1"}},
	}
	crq := req.CreateRepoReq
	crq.Nickname = "n"
	crq.Readme = generateReadmeData(req.License)
	crq.RepoType = types.CodeRepo
	crq.DefaultBranch = "main"
	crq.CommitFiles = []types.CommitFile{
		{
			Content: crq.Readme,
			Path:    types.ReadmeFileName,
		},
		{
			Content: codeGitattributesContent,
			Path:    types.GitattributesFileName,
		},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	cc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.CodeRepo &&
				req.Operation == types.OperationCreate &&
				req.RepoPath == "ns/n" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()
	cc.mocks.components.repo.EXPECT().CreateRepo(ctx, crq).Return(
		nil, dbrepo, &gitserver.CommitFilesReq{}, nil,
	)

	cc.mocks.gitServer.EXPECT().CommitFiles(ctx, gitserver.CommitFilesReq{}).Return(nil)
	cc.mocks.stores.CodeMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.Code{
		Repository:   dbrepo,
		RepositoryID: 1,
	}, "ns/n").Return(&database.Code{
		RepositoryID: 1,
		Repository:   dbrepo,
	}, nil)

	resp, err := cc.Create(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.Code{
		RepositoryID: 1,
		User: types.User{
			Username: "user",
		},
		Path: "ns/n",
		Repository: types.Repository{
			HTTPCloneURL: "/s/ns/n.git",
			SSHCloneURL:  ":s/ns/n.git",
		},
		Tags: []types.RepoTag{{Name: "t1"}},
	}, resp)
	wg.Wait()
}

func TestCodeComponent_Index(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user"}
	repos := []*database.Repository{
		{ID: 1, Name: "r1", Tags: []database.Tag{{Name: "t1"}}},
		{ID: 2, Name: "r2"},
		{ID: 5, Name: "r2"},
	}
	cc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.CodeRepo, "user", filter, 10, 1).Return(
		repos, 100, nil,
	)
	cc.mocks.stores.CodeMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 5}).Return([]database.Code{
		{ID: 11, RepositoryID: 2, Repository: &database.Repository{ID: 2, Name: "r2", Mirror: database.Mirror{}}},
		{ID: 12, RepositoryID: 1, Repository: &database.Repository{ID: 2, Name: "r2", Mirror: database.Mirror{}}},
		{ID: 13, RepositoryID: 6},
	}, nil)

	data, total, err := cc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []*types.Code{
		{ID: 12, RepositoryID: 1, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}}, RecomOpWeight: 0},
		{ID: 11, RepositoryID: 2, Name: "r2", RecomOpWeight: 0},
	}, data)
}

func TestCodeComponent_Index_HalfCreatedRepos(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user"}
	// PublicToUser returns 3 repositories, but only 2 have corresponding codes
	cc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.CodeRepo, "user", filter, 10, 1).Return(
		[]*database.Repository{
			{ID: 1, Name: "r1", Tags: []database.Tag{{Name: "t1"}}},
			{ID: 2, Name: "r2"},
			{ID: 3, Name: "half-created", Tags: []database.Tag{{Name: "t3"}}}, // This is a half-created repo with no code
		}, 3, nil, // Total should be 3
	)

	// ByRepoIDs returns only 2 codes (no code for repo ID 3)
	cc.mocks.stores.CodeMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return([]database.Code{
		{ID: 11, RepositoryID: 2, Repository: &database.Repository{ID: 2, Name: "r2", Mirror: database.Mirror{}}},
		{ID: 12, RepositoryID: 1, Repository: &database.Repository{ID: 1, Name: "r1", Mirror: database.Mirror{}}},
	}, nil)

	data, total, err := cc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 3, total) // Total should match PublicToUser's return value
	require.Len(t, data, 2)    // But only 2 codes should be returned

	require.Equal(t, []*types.Code{
		{ID: 12, RepositoryID: 1, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}}, RecomOpWeight: 0},
		{ID: 11, RepositoryID: 2, Name: "r2", RecomOpWeight: 0},
	}, data)
}

func TestCodeComponent_Update(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	req := &types.UpdateCodeReq{
		UpdateRepoReq: types.UpdateRepoReq{
			RepoType: types.CodeRepo,
		},
	}
	dbrepo := &database.Repository{Name: "name"}
	cc.mocks.components.repo.EXPECT().UpdateRepo(ctx, req.UpdateRepoReq).Return(dbrepo, nil)
	cc.mocks.stores.CodeMock().EXPECT().ByRepoID(ctx, dbrepo.ID).Return(&database.Code{ID: 1}, nil)
	cc.mocks.stores.CodeMock().EXPECT().Update(ctx, database.Code{
		ID: 1,
	}).Return(nil)

	data, err := cc.Update(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.Code{ID: 1, Name: "name"}, data)

}

func TestCodeComponent_Update_SyncsRepositoryManagedTemplateVisibility(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)
	private := false
	req := &types.UpdateCodeReq{UpdateRepoReq: types.UpdateRepoReq{
		Namespace: "owner",
		Name:      "agent",
		RepoType:  types.CodeRepo,
		Private:   &private,
	}}
	dbRepo := &database.Repository{ID: 1, UserID: 2, Path: "owner/agent", Name: "agent", Private: false}
	cc.mocks.components.repo.EXPECT().UpdateRepo(ctx, req.UpdateRepoReq).Return(dbRepo, nil)
	cc.mocks.stores.AgentTemplateMock().EXPECT().FindByTypeAndName(ctx, "csgclaw", "owner/agent").Return([]database.AgentTemplate{
		{ID: 10, UserUUID: "owner-uuid", Public: false, Metadata: map[string]any{"repo_path": "owner/agent"}},
		{ID: 11, UserUUID: "owner-uuid", Public: false, Metadata: map[string]any{"repo_path": "owner/other"}},
		{ID: 12, UserUUID: "owner-uuid", IsInternal: true, Public: false, Metadata: map[string]any{"repo_path": "owner/agent"}},
	}, nil)
	cc.mocks.stores.AgentTemplateMock().EXPECT().Update(ctx, mock.MatchedBy(func(template *database.AgentTemplate) bool {
		return template.ID == 10 && template.Public
	})).Return(nil)
	cc.mocks.stores.CodeMock().EXPECT().ByRepoID(ctx, int64(1)).Return(&database.Code{ID: 1}, nil)
	cc.mocks.stores.CodeMock().EXPECT().Update(ctx, database.Code{ID: 1}).Return(nil)

	_, err := cc.Update(ctx, req)
	require.NoError(t, err)
}

func TestCodeComponent_Delete(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	code := &database.Code{
		ID:           123,
		RepositoryID: 1,
		Repository: &database.Repository{
			ID: 1,
			User: database.User{
				UUID: "owner-uuid",
			},
			Path: "code-path",
		},
	}
	repo := &database.Repository{
		ID: 1,
		User: database.User{
			UUID: "owner-uuid",
		},
		Path: "ns/n",
	}
	cc.mocks.stores.CodeMock().EXPECT().FindByPath(ctx, "ns", "n").Return(code, nil)
	cc.mocks.components.repo.EXPECT().DeleteRepo(ctx, types.DeleteRepoReq{
		Username:  "user",
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.CodeRepo,
	}).Return(repo, nil)

	cc.mocks.stores.CodeMock().EXPECT().Delete(ctx, *code).Return(nil)
	cc.mocks.stores.AgentTemplateMock().EXPECT().FindByTypeAndName(ctx, "csgclaw", "ns/n").Return([]database.AgentTemplate{{
		ID: 9, Type: "csgclaw", Metadata: map[string]any{"repo_path": "ns/n"},
	}}, nil)
	cc.mocks.stores.AgentTemplateMock().EXPECT().Delete(ctx, int64(9)).Return(nil)
	var wg sync.WaitGroup
	wg.Add(1)
	cc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.CodeRepo &&
				req.Operation == types.OperationDelete &&
				req.RepoPath == "ns/n" &&
				req.UserUUID == "owner-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()
	err := cc.Delete(ctx, "ns", "n", "user")
	require.Nil(t, err)
	wg.Wait()
}

func TestCodeComponent_Show(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	code := &database.Code{ID: 1, Repository: &database.Repository{
		ID: 11, Name: "name", User: database.User{Username: "user"}, SyncStatus: types.SyncStatusInProgress,
	}}
	cc.mocks.stores.CodeMock().EXPECT().FindByPath(ctx, "ns", "n").Return(code, nil)
	cc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", code.Repository).Return(
		&types.UserRepoPermission{CanRead: true, CanWrite: true}, nil,
	)
	cc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(11)).Return(true, nil)
	cc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{}, nil)

	cc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(code.Repository).Return(
		types.MirrorRepoSyncStart,
	)
	data, err := cc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.Equal(t, &types.Code{
		ID: 1,
		Repository: types.Repository{
			HTTPCloneURL: "/s/.git",
			SSHCloneURL:  ":s/.git",
		},
		RepositoryID:     11,
		Namespace:        &types.Namespace{},
		Name:             "name",
		User:             types.User{Username: "user"},
		CanWrite:         true,
		CanRead:          true,
		UserLikes:        true,
		MirrorTaskStatus: types.MirrorRepoSyncStart,
		SyncStatus:       types.SyncStatusInProgress,
	}, data)
}

func TestCodeComponent_Relations(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	cc.mocks.stores.CodeMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Code{
		Repository:   &database.Repository{},
		RepositoryID: 1,
	}, nil)
	cc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, &database.Repository{}, "user").Return(true, nil)
	cc.mocks.components.repo.EXPECT().RelatedRepos(ctx, int64(1), "user").Return(
		map[types.RepositoryType][]*database.Repository{
			types.ModelRepo: {
				{Name: "r1"},
			},
		}, nil,
	)

	data, err := cc.Relations(ctx, "ns", "n", "user")
	require.Nil(t, err)
	require.Equal(t, &types.Relations{
		Models: []*types.Model{{Name: "r1"}},
	}, data)

}

func TestCodeComponent_OrgCodes(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	cc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "user", "ns", rebac.NamespaceCanRead).Return(true, nil)
	cc.mocks.stores.CodeMock().EXPECT().ByOrgPath(ctx, "ns", 10, 1, false).Return(
		[]database.Code{{
			ID: 1, Repository: &database.Repository{Name: "repo"},
			RepositoryID: 11,
		}}, 100, nil,
	)

	data, total, err := cc.OrgCodes(ctx, &types.OrgDatasetsReq{
		Namespace: "ns", CurrentUser: "user",
		PageOpts: types.PageOpts{Page: 1, PageSize: 10},
	})
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Code{
		{ID: 1, Name: "repo", RepositoryID: 11},
	}, data)

}

// TestCodeComponent_CreateWithGitURL verifies embedded source credentials are normalized before mirror creation.
func TestCodeComponent_CreateWithGitURL(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	req := &types.CreateCodeReq{
		CreateRepoReq: types.CreateRepoReq{
			Username:  "user",
			Namespace: "ns",
			Name:      "n",
			License:   "l",
			Readme:    "r",
		},
		GitURL: "https://testuser:testpass@github.com/test/test",
	}
	dbrepo := &database.Repository{
		ID:   1,
		Path: "ns/n",
		User: database.User{Username: "user", UUID: "user-uuid"},
		Tags: []database.Tag{{Name: "t1"}},
	}
	crq := req.CreateRepoReq
	crq.Nickname = "n"
	crq.Readme = generateReadmeData(req.License)
	crq.RepoType = types.CodeRepo
	crq.DefaultBranch = "main"
	crq.CommitFiles = []types.CommitFile{
		{
			Content: crq.Readme,
			Path:    types.ReadmeFileName,
		},
		{
			Content: codeGitattributesContent,
			Path:    types.GitattributesFileName,
		},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	cc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.CodeRepo &&
				req.Operation == types.OperationCreate &&
				req.RepoPath == "ns/n" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()
	cc.mocks.components.repo.EXPECT().CreateRepo(ctx, crq).Return(
		nil, dbrepo, &gitserver.CommitFilesReq{}, nil,
	)

	mirrorComponent := mock_component.NewMockMirrorComponent(t)
	cc.mirrorComponent = mirrorComponent
	mirrorComponent.EXPECT().CreateMirror(ctx, mock.MatchedBy(func(req types.CreateMirrorReq) bool {
		return req.Namespace == "ns" &&
			req.Name == "n" &&
			req.SourceUrl == "https://github.com/test/test.git" &&
			req.Username == "testuser" &&
			req.AccessToken == "testpass" &&
			req.RepoType == types.CodeRepo &&
			req.AuthorizedRepositoryID == dbrepo.ID
	})).Return(&database.Mirror{}, nil)

	cc.mocks.gitServer.EXPECT().CommitFiles(ctx, gitserver.CommitFilesReq{}).Return(nil)
	cc.mocks.stores.CodeMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.Code{
		Repository:   dbrepo,
		RepositoryID: 1,
	}, "ns/n").Return(&database.Code{
		RepositoryID: 1,
		Repository:   dbrepo,
	}, nil)

	resp, err := cc.Create(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.Code{
		RepositoryID: 1,
		User: types.User{
			Username: "user",
		},
		Path: "ns/n",
		Repository: types.Repository{
			HTTPCloneURL: "/s/ns/n.git",
			SSHCloneURL:  ":s/ns/n.git",
		},
		Tags: []types.RepoTag{{Name: "t1"}},
	}, resp)
	wg.Wait()
}

// TestCodeComponent_CreateRejectsIncompleteMirrorCredentials verifies validation happens before repository creation.
func TestCodeComponent_CreateRejectsIncompleteMirrorCredentials(t *testing.T) {
	ctx := context.TODO()
	cc := initializeTestCodeComponent(ctx, t)

	_, err := cc.Create(ctx, &types.CreateCodeReq{
		CreateRepoReq: types.CreateRepoReq{Username: "user", Namespace: "ns", Name: "repo"},
		GitURL:        "https://example.com/source.git",
		GitUsername:   "source-user",
	})

	require.ErrorIs(t, err, errorx.ErrMirrorSourceRepoAuthInvalid)
}
