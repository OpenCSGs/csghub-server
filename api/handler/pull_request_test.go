package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/types"
	csgcomponent "opencsg.com/csghub-server/component"
)

type PullRequestTester struct {
	*testutil.GinTester
	handler *PullRequestHandler
	mocks   struct {
		pr *component.MockPullRequestComponent
	}
}

func TestPullRequestHandler_CreateActivity(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc {
		return h.CreatePullRequestActivity
	})
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").
		WithHeader("Content-Type", "application/json").
		WithBody(t, gin.H{"kind": "approve", "body": "Looks good", "number": 42, "current_user": "wrong"})
	tester.mocks.pr.EXPECT().CreatePullRequestActivity(tester.Ctx(), types.CreatePullRequestActivityReq{
		GetPullRequestReq: types.GetPullRequestReq{
			RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u", Number: 2,
		},
		Kind: types.PullRequestApprove, Body: "Looks good",
	}).Return(&types.PullRequestActivity{ID: 7, Kind: types.PullRequestApprove}, nil).Once()
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.PullRequestActivity{ID: 7, Kind: types.PullRequestApprove})
}

func NewPullRequestTester(t *testing.T) *PullRequestTester {
	tester := &PullRequestTester{GinTester: testutil.NewGinTester()}
	tester.mocks.pr = component.NewMockPullRequestComponent(t)
	tester.handler = &PullRequestHandler{pr: tester.mocks.pr}
	tester.WithParam("name", "r")
	tester.WithParam("namespace", "u")
	return tester
}

func (t *PullRequestTester) WithHandleFunc(fn func(h *PullRequestHandler) gin.HandlerFunc) *PullRequestTester {
	t.Handler(fn(t.handler))
	return t
}

func TestPullRequestHandler_Create(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.CreatePullRequest })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.CreatePullRequestReq{Title: "t", SourceBranch: "feature", TargetBranch: "main"})
	tester.mocks.pr.EXPECT().CreatePullRequest(tester.Ctx(), types.CreatePullRequestReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
		Title: "t", SourceBranch: "feature", TargetBranch: "main",
	}).Return(&types.PullRequest{Number: 1, Title: "t"}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.PullRequest{Number: 1, Title: "t"})
}

func TestPullRequestHandler_List(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.ListPullRequests })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithQuery("status", "open").WithQuery("per", "10").WithQuery("page", "1")
	tester.mocks.pr.EXPECT().ListPullRequests(tester.Ctx(), types.ListPullRequestsReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u",
		Status: types.PullRequestStatusOpen, Per: 10, Page: 1,
	}).Return([]types.PullRequest{{Number: 1}}, 1, nil)
	tester.Execute()
	tester.ResponseEqSimple(t, http.StatusOK, httpbase.R{Msg: "OK", Data: []types.PullRequest{{Number: 1}}, Total: 1})
}

func TestPullRequestHandler_Show(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.ShowPullRequest })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2")
	tester.mocks.pr.EXPECT().GetPullRequest(tester.Ctx(), types.GetPullRequestReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u", Number: 2,
	}).Return(&types.PullRequest{Number: 2}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.PullRequest{Number: 2})
}

func TestPullRequestHandler_Files(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.ListPullRequestFiles })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").WithQuery("per", "20").WithQuery("page", "1")
	tester.mocks.pr.EXPECT().ListPullRequestFiles(tester.Ctx(), types.ListPullRequestFilesReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u", Number: 2, Per: 20, Page: 1,
	}).Return(&types.PullRequestFilesResp{Total: 1, Files: []types.PullRequestFile{{Path: "a.go"}}}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.PullRequestFilesResp{Total: 1, Files: []types.PullRequestFile{{Path: "a.go"}}})
}

func TestPullRequestHandler_Merge(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.MergePullRequest })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.MergePullRequestReq{ExpectedBaseSHA: "base", ExpectedHeadSHA: "reviewed", Strategy: types.MergeStrategyMergeCommit})
	tester.mocks.pr.EXPECT().MergePullRequest(tester.Ctx(), types.MergePullRequestReq{
		RepoType: types.ModelRepo, Namespace: "u", Name: "r", CurrentUser: "u", Number: 2,
		ExpectedBaseSHA: "base", ExpectedHeadSHA: "reviewed", Strategy: types.MergeStrategyMergeCommit,
	}).Return(&types.MergePullRequestResp{PullRequest: &types.PullRequest{Number: 2, Status: types.PullRequestStatusMerged}}, nil)
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", &types.MergePullRequestResp{
		PullRequest: &types.PullRequest{Number: 2, Status: types.PullRequestStatusMerged},
	})
}

func TestPullRequestHandler_MergeConflict(t *testing.T) {
	for _, conflict := range []error{csgcomponent.ErrPullRequestMergeConflict, csgcomponent.ErrPullRequestMergeUnconfirmed} {
		t.Run(conflict.Error(), func(t *testing.T) {
			tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.MergePullRequest })
			tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").WithHeader("Content-Type", "application/json")
			tester.WithBody(t, types.MergePullRequestReq{ExpectedBaseSHA: "base", ExpectedHeadSHA: "reviewed", Strategy: types.MergeStrategyMergeCommit})
			tester.mocks.pr.EXPECT().MergePullRequest(tester.Ctx(), mock.Anything).
				Return(nil, conflict)
			tester.Execute()
			tester.ResponseEqCode(t, http.StatusConflict)
		})
	}
}

func TestPullRequestHandler_MergeRequiresBothEndpoints(t *testing.T) {
	for _, missing := range []string{"expected_base_sha", "expected_head_sha"} {
		t.Run(missing, func(t *testing.T) {
			tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.MergePullRequest })
			body := gin.H{"strategy": "merge_commit", "expected_base_sha": "base", "expected_head_sha": "source"}
			delete(body, missing)
			tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").WithHeader("Content-Type", "application/json").WithBody(t, body)
			tester.Execute()
			tester.ResponseEqCode(t, http.StatusBadRequest)
		})
	}
}

func TestPullRequestHandler_MergeVersionChanged(t *testing.T) {
	tester := NewPullRequestTester(t).WithHandleFunc(func(h *PullRequestHandler) gin.HandlerFunc { return h.MergePullRequest })
	tester.WithUser().WithKV("repo_type", types.ModelRepo).WithParam("number", "2").WithHeader("Content-Type", "application/json").
		WithBody(t, gin.H{"strategy": "merge_commit", "expected_base_sha": "previous", "expected_head_sha": "source"})
	tester.mocks.pr.EXPECT().MergePullRequest(tester.Ctx(), mock.Anything).Return(nil, csgcomponent.ErrPullRequestVersionChanged).Once()
	tester.Execute()
	tester.ResponseEqCode(t, http.StatusConflict)
	var response httpbase.R
	require.NoError(t, json.Unmarshal(tester.Response().Body.Bytes(), &response))
	require.Equal(t, "REPO-ERR-11", response.Code)
	require.Contains(t, response.Msg, "review the latest diff")
}
