package component

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestGetBranchWritePermission(t *testing.T) {
	for _, tc := range []struct {
		name         string
		branch       string
		canWrite     bool
		ownerAllowed bool
		want         *types.BranchWritePermission
	}{
		{"feature branch", "feature", true, false, &types.BranchWritePermission{Allowed: true}},
		{"protected branch", "release/v1", true, false, &types.BranchWritePermission{Reason: "protected_branch"}},
		{"explicit owner permission", "release/v1", true, true, &types.BranchWritePermission{Allowed: true}},
		{"reader cannot query write permissions", "release/v1", false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tester := initializeTestRepoComponent(ctx, t)
			repo := &database.Repository{ID: 7, Path: "ns/n"}
			user := database.User{ID: 1, Username: "alice", UUID: "alice-id"}
			tester.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
				Return(repo, nil).Once()
			tester.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
			repoAuthorizerMock(tester).EXPECT().Check(ctx, rebac.CheckRequest{
				Subject: rebac.UserSubject(user.UUID), Object: rebac.RepositoryObject(repo.ID),
				Relation: rebac.RepositoryCanWrite, Consistency: rebac.ConsistencyHigher,
			}).Return(rebac.Decision{Allowed: tc.canWrite}, nil).Once()
			if tc.canWrite {
				tester.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, repo.ID).
					Return([]database.ProtectedBranch{{Pattern: "release/*", AllowOwnerPush: tc.ownerAllowed}}, nil).Once()
			}
			if tc.ownerAllowed {
				tester.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").
					Return(database.Namespace{NamespaceType: database.UserNamespace}, nil).Once()
				repoAuthorizerMock(tester).EXPECT().Check(ctx, rebac.CheckRequest{
					Subject: rebac.UserSubject(user.UUID), Object: rebac.RepositoryObject(repo.ID),
					Relation: rebac.RelationOwner, Consistency: rebac.ConsistencyHigher,
				}).Return(rebac.Decision{Allowed: true}, nil).Once()
			}
			got, err := tester.GetBranchWritePermission(ctx, types.GetBranchWritePermissionReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: user.Username, Branch: tc.branch,
			})
			if !tc.canWrite {
				require.ErrorIs(t, err, errorx.ErrForbidden)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRepoComponent_ProtectedBranchCRUD(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 7, Path: "ns/n", UserID: 1}, nil).Times(4)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "alice").
		Return(database.User{ID: 1, Username: "alice", UUID: "user-uuid"}, nil).Maybe()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, mock.Anything).
		Return(rebac.Decision{Allowed: true}, nil).Maybe()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, int64(7)).
		Return([]database.ProtectedBranch{{ID: 1, RepositoryID: 7, Pattern: "main"}}, nil).Once()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().FindByRepoIDAndPattern(ctx, int64(7), "release/*").
		Return(nil, sql.ErrNoRows).Once()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().Create(ctx, database.ProtectedBranch{RepositoryID: 7, Pattern: "release/*", AllowOwnerPush: true}).
		Return(&database.ProtectedBranch{ID: 2, RepositoryID: 7, Pattern: "release/*", AllowOwnerPush: true}, nil).Once()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().FindByID(ctx, int64(2)).
		Return(&database.ProtectedBranch{ID: 2, RepositoryID: 7, Pattern: "release/*", AllowOwnerPush: true}, nil).Twice()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().Update(ctx, mock.Anything).
		Return(&database.ProtectedBranch{ID: 2, RepositoryID: 7, Pattern: "release/*"}, nil).Once()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().Delete(ctx, int64(2)).Return(nil).Once()

	list, err := repo.ListProtectedBranches(ctx, types.ListProtectedBranchesReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice"})
	require.NoError(t, err)
	require.Len(t, list, 1)

	created, err := repo.CreateProtectedBranch(ctx, types.CreateProtectedBranchReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice", Pattern: "release/*", AllowOwnerPush: true})
	require.NoError(t, err)
	require.Equal(t, int64(2), created.ID)

	_, err = repo.UpdateProtectedBranch(ctx, types.UpdateProtectedBranchReq{ID: 2, RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice", Pattern: "release/*"})
	require.NoError(t, err)

	require.NoError(t, repo.DeleteProtectedBranch(ctx, types.DeleteProtectedBranchReq{ID: 2, RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice"}))
}

func TestRepoComponent_CheckProtectedBranchPush(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 7, Path: "ns/n", UserID: 1}, nil).Maybe()
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").
		Return(database.Namespace{Path: "ns", NamespaceType: database.UserNamespace}, nil).Maybe()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "alice").
		Return(database.User{ID: 1, Username: "alice", UUID: "user-uuid"}, nil).Maybe()
	repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(1)).
		Return(database.User{ID: 1, Username: "alice", UUID: "user-uuid"}, nil).Maybe()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, int64(7)).
		Return([]database.ProtectedBranch{{ID: 1, RepositoryID: 7, Pattern: "main", AllowOwnerPush: false}}, nil).Maybe()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, mock.Anything).
		Return(rebac.Decision{Allowed: false}, nil).Maybe()

	err := repo.CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n", Branches: []string{"main"}, Username: "alice"})
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestRepoComponent_CheckProtectedBranchPushMatrix(t *testing.T) {
	cases := []struct {
		name         string
		rules        []database.ProtectedBranch
		branches     []string
		username     string
		userID       int64
		internal     bool
		adminCtx     bool
		ownerAllowed bool
		orgOwnerID   int64
		wantErr      bool
	}{
		{name: "no rules", branches: []string{"main"}},
		{name: "internal bypass", internal: true, rules: []database.ProtectedBranch{{Pattern: "main"}}, branches: []string{"main"}},
		{name: "admin must use a pull request", adminCtx: true, rules: []database.ProtectedBranch{{Pattern: "main"}}, branches: []string{"main"}, username: "alice", wantErr: true},
		{name: "owner switch on", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: true}}, branches: []string{"main"}, username: "alice", ownerAllowed: true},
		{name: "deny rule wins over earlier allow", rules: []database.ProtectedBranch{{Pattern: "*", AllowOwnerPush: true}, {Pattern: "main"}}, branches: []string{"main"}, username: "alice", wantErr: true},
		{name: "deny rule wins over later allow", rules: []database.ProtectedBranch{{Pattern: "main"}, {Pattern: "*", AllowOwnerPush: true}}, branches: []string{"main"}, username: "alice", wantErr: true},
		{name: "owner switch off", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: false}}, branches: []string{"main"}, username: "alice", ownerAllowed: true, wantErr: true},
		{name: "organization administrator is not the owner", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: true}}, branches: []string{"main"}, username: "alice", adminCtx: true, orgOwnerID: 99, ownerAllowed: true, wantErr: true},
		{name: "organization owner switch on", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: true}}, branches: []string{"main"}, username: "alice", orgOwnerID: 1},
		{name: "non owner switch on", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: true}}, branches: []string{"main"}, username: "alice", ownerAllowed: false, wantErr: true},
		{name: "wildcard matches", rules: []database.ProtectedBranch{{Pattern: "release/*", AllowOwnerPush: true}}, branches: []string{"release/v1/hotfix"}, username: "alice", ownerAllowed: true},
		{name: "exact denial after wildcard allowance", rules: []database.ProtectedBranch{{Pattern: "release/*", AllowOwnerPush: true}, {Pattern: "release/v1"}}, branches: []string{"release/v1"}, username: "alice", ownerAllowed: true, wantErr: true},
		{name: "wildcard denial after exact allowance", rules: []database.ProtectedBranch{{Pattern: "release/v1", AllowOwnerPush: true}, {Pattern: "release/*"}}, branches: []string{"release/v1"}, username: "alice", ownerAllowed: true, wantErr: true},
		{name: "one protected branch rejects push", rules: []database.ProtectedBranch{{Pattern: "main"}}, branches: []string{"feature/x", "main"}, username: "alice", ownerAllowed: false, wantErr: true},
		{name: "user id actor", rules: []database.ProtectedBranch{{Pattern: "main", AllowOwnerPush: true}}, branches: []string{"main"}, userID: 1, ownerAllowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.adminCtx {
				ctx = types.WithAdminAuthorization(ctx)
			}
			repo := initializeTestRepoComponent(ctx, t)
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").
				Return(&database.Repository{ID: 7, Path: "ns/n"}, nil).Maybe()
			repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, int64(7)).
				Return(tc.rules, nil).Maybe()
			if tc.username != "" {
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, tc.username).
					Return(database.User{ID: 1, Username: tc.username, UUID: "user-uuid"}, nil).Maybe()
			}
			if tc.userID > 0 {
				repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, tc.userID).
					Return(database.User{ID: tc.userID, Username: "alice", UUID: "user-uuid"}, nil).Maybe()
			}
			if tc.username != "" || tc.userID > 0 {
				ns := database.Namespace{Path: "ns", NamespaceType: database.UserNamespace}
				if tc.orgOwnerID > 0 {
					ns.NamespaceType, ns.UserID = database.OrgNamespace, tc.orgOwnerID
				}
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").
					Return(ns, nil).Maybe()
				repoAuthorizerMock(repo).EXPECT().Check(ctx, mock.Anything).
					Return(rebac.Decision{Allowed: tc.ownerAllowed}, nil).Maybe()
			}
			err := repo.CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "n",
				Branches: tc.branches, Username: tc.username, UserID: tc.userID, Internal: tc.internal,
			})
			if tc.wantErr {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestLegacySessionPublishChecksCurrentRules(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 7}, nil).Twice()
	repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, int64(7)).Return([]database.ProtectedBranch{{Pattern: "release/*", AllowOwnerPush: true}}, nil).Twice()
	req := types.CheckProtectedBranchPushReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "n", RequireUnprotected: true, Branches: []string{"main"}}
	require.NoError(t, repo.CheckProtectedBranchPush(ctx, req))
	req.Branches = []string{"release/v1"}
	require.ErrorIs(t, repo.CheckProtectedBranchPush(ctx, req), errorx.ErrForbidden)
}
