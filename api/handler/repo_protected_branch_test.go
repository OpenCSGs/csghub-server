package handler

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestRepoHandler_GetBranchWritePermission(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(h *RepoHandler) gin.HandlerFunc {
		return h.GetBranchWritePermission
	})
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithQuery("branch", "release/v1").WithQuery("current_user", "other")
	permission := &types.BranchWritePermission{Reason: "protected_branch"}
	tester.mocks.repo.EXPECT().GetBranchWritePermission(tester.Ctx(), types.GetBranchWritePermissionReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u", Branch: "release/v1",
	}).Return(permission, nil).Once()
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", permission)
}

func TestRepoHandler_ListProtectedBranches(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.ListProtectedBranches })
	tester.WithUser().WithKV("repo_type", types.ModelRepo)
	tester.mocks.repo.EXPECT().ListProtectedBranches(tester.Ctx(), types.ListProtectedBranchesReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
	}).Return([]types.ProtectedBranch{{ID: 1, Pattern: "main"}}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", []types.ProtectedBranch{{ID: 1, Pattern: "main"}})
}

func TestRepoHandler_CreateProtectedBranch(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.CreateProtectedBranch })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.CreateProtectedBranchReq{Pattern: "release/*", AllowOwnerPush: true})
	tester.mocks.repo.EXPECT().CreateProtectedBranch(tester.Ctx(), types.CreateProtectedBranchReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
		Pattern: "release/*", AllowOwnerPush: true,
	}).Return(&types.ProtectedBranch{ID: 2, Pattern: "release/*", AllowOwnerPush: true}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.ProtectedBranch{ID: 2, Pattern: "release/*", AllowOwnerPush: true})
}

func TestRepoHandler_UpdateProtectedBranch(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.UpdateProtectedBranch })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("id", "2").WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.UpdateProtectedBranchReq{Pattern: "main", AllowOwnerPush: true})
	tester.mocks.repo.EXPECT().UpdateProtectedBranch(tester.Ctx(), types.UpdateProtectedBranchReq{
		ID: 2, RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
		Pattern: "main", AllowOwnerPush: true,
	}).Return(&types.ProtectedBranch{ID: 2, Pattern: "main", AllowOwnerPush: true}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.ProtectedBranch{ID: 2, Pattern: "main", AllowOwnerPush: true})
}

func TestRepoHandler_DeleteProtectedBranch(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.DeleteProtectedBranch })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("id", "2")
	tester.mocks.repo.EXPECT().DeleteProtectedBranch(tester.Ctx(), types.DeleteProtectedBranchReq{
		ID: 2, RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
	}).Return(nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", nil)
}

func TestRepoHandler_CreateProtectedBranchForbidden(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.CreateProtectedBranch })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.CreateProtectedBranchReq{Pattern: "main"})
	tester.mocks.repo.EXPECT().CreateProtectedBranch(tester.Ctx(), mock.Anything).
		Return(nil, errorx.ErrForbiddenMsg("not allowed"))
	tester.Execute()
	tester.ResponseEqCode(t, http.StatusForbidden)
}
