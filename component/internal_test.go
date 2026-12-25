package component

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	pb "gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/types"
)

func testShellStore(t *testing.T, c *internalComponentImpl) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client, err := cache.NewCache(t.Context(), cache.RedisConfig{Addr: server.Addr()})
	require.NoError(t, err)
	c.shellKeys = client
	return server
}

func testShellHandle(t *testing.T, c *internalComponentImpl, keyID int64, uuid string) string {
	t.Helper()
	testShellStore(t, c)
	handle := strconv.FormatInt(shellHandleMin, 10)
	err := c.shellKeys.SetEx(t.Context(), shellKeyPrefix+handle, strconv.FormatInt(keyID, 10)+":"+uuid, shellHandleTTL)
	require.NoError(t, err)
	return handle
}

func TestInternalComponent_Allowed(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	allowed, err := ic.Allowed(ctx)
	require.Nil(t, err)
	require.True(t, allowed)
}

func TestInternalComponent_SSHAllowed(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	ic.mocks.gitServer.EXPECT().PublicGitTransfer(mock.Anything, gitserver.PublicGitTransferReq{RepoID: 123, RepoType: types.ModelRepo, Namespace: "ns", Name: "n"}).Return(&gitserver.PublicGitTransfer{RelativePath: "models_ns/n.git", GitConfigOptions: []string{"transfer.hideRefs=refs/heads/internal"}}, nil)
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{ID: 123, Private: true}, nil,
	)

	ic.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{
		ID: 321,
	}, nil)
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{ID: 123, Private: true}, nil,
	)
	ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SSHKey{
		ID:   1,
		User: &database.User{ID: 11, Username: "user", UUID: "user-uuid"},
	}, nil)
	ic.mocks.components.repo.EXPECT().AllowWriteAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)
	ic.mocks.components.repo.EXPECT().AllowReadAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)

	req := types.SSHAllowedReq{
		RepoType:  types.ModelRepo,
		Changes:   "abc main ref",
		Namespace: "ns",
		Name:      "n",
		KeyID:     testShellHandle(t, ic.internalComponentImpl, 1, "user-uuid"),
		Action:    "git-receive-pack",
	}
	resp, err := ic.SSHAllowed(ctx, req)
	require.Nil(t, err)
	expected := &types.SSHAllowedResp{
		Success:          true,
		Message:          "allowed",
		Repo:             req.Repo,
		UserID:           "11",
		KeyType:          "ssh",
		KeyID:            shellHandleMin,
		ProjectID:        123,
		RootNamespaceID:  321,
		GitConfigOptions: []string{"uploadpack.allowFilter=true", "uploadpack.allowAnySHA1InWant=true", "transfer.hideRefs=refs/heads/internal"},
		Gitaly: types.Gitaly{
			Repo: pb.Repository{
				RelativePath: "models_ns/n.git",
				GlRepository: "models/ns/n",
			},
		},
		StatusCode: 200,
	}

	require.Equal(t, expected, resp)

	req.Action = "git-upload-pack"
	resp, err = ic.SSHAllowed(ctx, req)
	require.Nil(t, err)
	require.Equal(t, expected, resp)

}

func TestInternalComponent_SSHAllowed_RejectsMultiSyncPush(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	ic.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{ID: 321}, nil).Once()
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 123}, nil).Once()
	ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(2)).Return(&database.SSHKey{
		ID:   2,
		User: &database.User{ID: 22, Username: "multisync", UUID: "sync-uuid"},
	}, nil).Once()

	resp, err := ic.SSHAllowed(ctx, types.SSHAllowedReq{
		RepoType:  types.ModelRepo,
		Namespace: "ns",
		Name:      "n",
		KeyID:     testShellHandle(t, ic.internalComponentImpl, 2, "sync-uuid"),
		Action:    "git-receive-pack",
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestInternalComponent_GetAuthorizedKeys(t *testing.T) {
	ctx := t.Context()
	ic := initializeTestInternalComponent(ctx, t)
	server := testShellStore(t, ic.internalComponentImpl)
	key := &database.SSHKey{ID: 17, Content: "key", User: &database.User{UUID: "owner"}}
	ic.mocks.stores.SSHMock().EXPECT().FindByFingerpringSHA256(
		ctx, "dUQ5GwtKsCPC8Scv1OLnOEvIW0QWULVSWyj5bZwQHwM",
	).Return(key, nil)
	authorized, err := ic.GetAuthorizedKeys(ctx, "foobar")
	require.NoError(t, err)
	require.Equal(t, key.Content, authorized.Key)
	require.GreaterOrEqual(t, authorized.ID, int64(shellHandleMin))
	require.Less(t, authorized.ID, int64(2*shellHandleMin))
	require.Equal(t, authorized.ID, int64(float64(authorized.ID)))
	handle := strconv.FormatInt(authorized.ID, 10)
	ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, key.ID).Return(key, nil).Twice()
	for range 2 {
		got, err := ic.resolveShellKey(ctx, handle)
		require.NoError(t, err)
		require.Equal(t, key, got.SSHKey)
		require.Equal(t, authorized.ID, got.handle)
	}
	server.FastForward(shellHandleTTL)
	_, err = ic.resolveShellKey(ctx, handle)
	require.ErrorIs(t, err, errorx.ErrForbidden)
	server.SetError("ERR unavailable")
	_, err = ic.GetAuthorizedKeys(ctx, "foobar")
	require.Error(t, err)
	_, err = ic.resolveShellKey(ctx, handle)
	require.Error(t, err)
}

func TestInternalComponent_GetCommitDiff(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	req := types.GetDiffBetweenTwoCommitsReq{
		Namespace:     "ns",
		Name:          "n",
		RepoType:      types.ModelRepo,
		Ref:           "main",
		LeftCommitId:  "l",
		RightCommitId: "r",
	}
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{}, nil,
	)
	ic.mocks.gitServer.EXPECT().GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace:     req.Namespace,
		Name:          req.Name,
		RepoType:      req.RepoType,
		Ref:           req.Ref,
		LeftCommitId:  req.LeftCommitId,
		RightCommitId: req.RightCommitId,
	}).Return(&types.GiteaCallbackPushReq{Ref: "main"}, nil)

	resp, err := ic.GetCommitDiff(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.GiteaCallbackPushReq{Ref: "main"}, resp)
}

func TestInternalComponent_GetCommitDiffPassesRepoFields(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	req := types.GetDiffBetweenTwoCommitsReq{
		Namespace:     "ns",
		Name:          "n",
		RepoType:      types.ModelRepo,
		Ref:           "master",
		LeftCommitId:  "l",
		RightCommitId: "r",
	}
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{Private: true, DefaultBranch: "master"}, nil,
	)
	ic.mocks.gitServer.EXPECT().GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace:     req.Namespace,
		Name:          req.Name,
		RepoType:      req.RepoType,
		Ref:           req.Ref,
		LeftCommitId:  req.LeftCommitId,
		RightCommitId: req.RightCommitId,
		Private:       true,
		DefaultBranch: "master",
	}).Return(&types.GiteaCallbackPushReq{Ref: "master"}, nil)

	resp, err := ic.GetCommitDiff(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.GiteaCallbackPushReq{Ref: "master"}, resp)
}

func TestInternalComponent_LfsAuthenticate(t *testing.T) {
	for _, tc := range []struct {
		name, operation string
		private, allow  bool
	}{
		{"public read", "download", false, true},
		{"private read", "download", true, true},
		{"public read denied", "download", false, false},
		{"private read denied", "download", true, false},
		{"write", "upload", false, true},
		{"write denied", "upload", false, false},
		{"unknown", "git-receive-pack", false, false},
		{"missing operation", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			ic := initializeTestInternalComponent(ctx, t)
			ic.config.GitalyServer.JWTSecret = "test-shell-secret"
			ic.config.APIServer.PublicDomain = "https://example.test/"
			ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SSHKey{
				ID: 1, User: &database.User{ID: 11, UUID: "owner", Username: "user"},
			}, nil).Once()
			ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
				&database.Repository{ID: 42, Private: tc.private}, nil,
			).Once()
			switch tc.operation {
			case "download":
				ic.mocks.components.repo.EXPECT().AllowReadAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(tc.allow, nil).Once()
			case "upload":
				ic.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(tc.allow, nil).Once()
			}
			resp, err := ic.LfsAuthenticate(ctx, types.LfsAuthenticateReq{
				Namespace: "ns", Name: "n", RepoType: types.ModelRepo, Operation: tc.operation, UserID: "11",
				KeyID: testShellHandle(t, ic.internalComponentImpl, 1, "owner"),
			})
			if !tc.allow {
				require.ErrorIs(t, err, errorx.ErrForbidden)
				require.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "user", resp.Username)
			require.Equal(t, "https://example.test/models/ns/n.git", resp.RepoPath)
			require.Equal(t, 600, resp.ExpiresIn)
			claims, err := gitlfs.Parse(ic.config, resp.LfsToken)
			require.NoError(t, err)
			require.Equal(t, "owner", claims.Subject)
			require.Equal(t, gitlfs.Scope{KeyID: 1, RepositoryID: 42, Repository: "/models/ns/n.git", Operation: types.LFSBatchOperation(tc.operation)}, claims.Scope)
		})
	}
}

func TestInternalComponent_LfsAuthenticateDeniesReadOnlyUpload(t *testing.T) {
	ctx := t.Context()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SSHKey{
		ID: 1, User: &database.User{Username: "multisync", UUID: "sync"},
	}, nil).Once()
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "u", "r").Return(&database.Repository{ID: 32}, nil).Once()
	resp, err := ic.LfsAuthenticate(ctx, types.LfsAuthenticateReq{
		KeyID: testShellHandle(t, ic.internalComponentImpl, 1, "sync"), RepoType: types.ModelRepo, Namespace: "u", Name: "r", Operation: "upload",
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestInternalComponent_LfsAuthenticateDeniedIdentities(t *testing.T) {
	ctx := t.Context()
	ic := initializeTestInternalComponent(ctx, t)
	handle := testShellHandle(t, ic.internalComponentImpl, 1, "owner")
	for _, id := range []string{"", "1", "2", "-1", "invalid", strconv.FormatInt(shellHandleMin+1, 10)} {
		resp, err := ic.LfsAuthenticate(ctx, types.LfsAuthenticateReq{KeyID: id, Operation: "download"})
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, resp)
	}
	for _, tc := range []struct {
		key *database.SSHKey
		err error
	}{
		{nil, errors.New("deleted key")},
		{&database.SSHKey{ID: 1}, nil},
		{&database.SSHKey{ID: 1, User: &database.User{UUID: "other"}}, nil},
		{&database.SSHKey{ID: 1, User: &database.User{UUID: "owner", LoginFrozen: true}}, nil},
		{&database.SSHKey{ID: 1, User: &database.User{UUID: "owner", Username: "user", ID: 11}}, nil},
	} {
		ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(1)).Return(tc.key, tc.err).Once()
		resp, err := ic.LfsAuthenticate(ctx, types.LfsAuthenticateReq{KeyID: handle, Operation: "download", UserID: "12"})
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, resp)
	}
}

func TestInternalComponent_TriggerDataviewerWorkflow(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	req := types.UpdateViewerReq{
		Namespace: "ns",
		Name:      "n",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
	}

	result := &types.WorkFlowInfo{
		Namespace:  req.Namespace,
		Name:       req.Name,
		Branch:     req.Branch,
		RepoType:   req.RepoType,
		WorkFlowID: "xxxxx",
	}

	ic.mocks.dataviewerClient.EXPECT().TriggerWorkflow(mock.Anything, req).Return(result, nil)

	res, err := ic.TriggerDataviewerWorkflow(ctx, req)
	require.Nil(t, err)
	require.Equal(t, result, res)
}

func TestInternalComponent_CheckGitCallback(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)

	ic.mocks.checker.EXPECT().Check(ctx, mock.Anything).Return(true, nil)

	valid, err := ic.CheckGitCallback(ctx, types.GitalyAllowedReq{})
	require.Nil(t, err)
	require.Equal(t, true, valid)
}

func TestInternalComponent_CheckProtectedBranch(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{RepositoryType: types.ModelRepo, SyncStatus: types.SyncStatusCompleted}, nil).Maybe()
	ic.mocks.components.repo.EXPECT().CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n",
		Branches: []string{"main"}, UserID: 42,
	}).Return(nil).Once()

	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "models/ns/n",
		Changes:      "old new refs/heads/main",
		UserID:       "42",
	})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestInternalComponent_CheckProtectedBranchDeletionUsesActor(t *testing.T) {
	ctx := context.Background()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.components.repo.EXPECT().CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n",
		Branches: []string{"main"}, DeletedBranches: []string{"main"}, UserID: 42,
	}).Return(errorx.ErrForbidden).Once()

	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "models/ns/n", Protocol: "web", UserID: "42",
		Changes: "old 0000000000000000000000000000000000000000 refs/heads/main",
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.False(t, ok)
}

func TestInternalComponent_CheckProtectedBranchInternalBypass(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{RepositoryType: types.ModelRepo, SyncStatus: types.SyncStatusCompleted}, nil).Maybe()
	for _, userID := range []string{commitsession.HookUserID, commitsession.InternalHookUserID} {
		ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
			GlRepository: "models/ns/n",
			Changes:      "old new refs/heads/main",
			UserID:       userID,
			Protocol:     "web",
		})
		require.NoError(t, err)
		require.True(t, ok)
	}
	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "models/ns/n",
		Changes:      "old new refs/heads/main",
		UserID:       commitsession.InternalHookUserID,
		Protocol:     "http",
	})
	require.ErrorContains(t, err, "cannot identify the pushing user")
	require.False(t, ok)
}

func TestInternalComponent_CheckProtectedBranchKeyID(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.stores.SSHMock().EXPECT().FindByID(ctx, int64(7)).Return(&database.SSHKey{
		ID: 7, User: &database.User{ID: 3, Username: "alice", UUID: "alice-uuid"},
	}, nil).Once()
	ic.mocks.components.repo.EXPECT().CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: types.CodeRepo, Namespace: "ns", Name: "n",
		Branches: []string{"release/v1"}, Username: "alice",
	}).Return(nil).Once()

	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "codes/ns/n",
		Changes:      "old new refs/heads/release/v1",
		KeyID:        testShellHandle(t, ic.internalComponentImpl, 7, "alice-uuid"),
	})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestInternalComponent_CheckProtectedBranchDenied(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.components.repo.EXPECT().CheckProtectedBranchPush(ctx, mock.Anything).
		Return(errorx.ErrForbiddenMsg("branch is protected")).Once()

	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "models/ns/n",
		Changes:      "old new refs/heads/main",
		UserID:       "42",
	})
	require.False(t, ok)
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestInternalComponent_CheckProtectedBranchUnknownActor(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{
		GlRepository: "models/ns/n",
		Changes:      "old new refs/heads/main",
	})
	require.False(t, ok)
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestInternalComponent_CheckProtectedBranchNoChanges(t *testing.T) {
	ctx := context.TODO()
	ic := initializeTestInternalComponent(ctx, t)
	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{GlRepository: "models/ns/n"})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestLegacyPublishRequiresUnprotectedTarget(t *testing.T) {
	ctx := context.Background()
	ic := initializeTestInternalComponent(ctx, t)
	ic.mocks.components.repo.EXPECT().CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", Branches: []string{"main"}, RequireUnprotected: true,
	}).Return(errorx.ErrForbidden).Once()
	ok, err := ic.CheckProtectedBranch(ctx, types.GitalyAllowedReq{GlRepository: "models/ns/n", Protocol: "http",
		UserID: commitsession.PublishHookUserID, Username: "owner", Changes: "old new refs/heads/main"})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.False(t, ok)
}
