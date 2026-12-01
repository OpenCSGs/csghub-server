package handler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

func TestRepoHandler_CreateCommitSession(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.CreateCommitSession
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")

	expected := &types.CreateCommitSessionResp{
		SessionID:     "sid",
		StagingBranch: "__staging_1700000000_uuid",
		BaseSha:       "base-sha",
		ExpiresAt:     "2026-01-01T00:00:00Z",
	}
	tester.mocks.repo.EXPECT().CreateCommitSession(tester.Ctx(), types.CreateCommitSessionReq{
		Namespace:   "u",
		Name:        "r",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: "u",
	}).Return(expected, nil)

	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, tester.OKText, expected)
}

func TestRepoHandler_CommitSessionBatch(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.CommitSessionBatch
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")
	tester.WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.CommitSessionBatchReq{
		SessionID:      "sid",
		ExpectedOldSha: "base-sha",
		Message:        "batch",
		Files: []types.CommitFileReq{
			{Path: "a.txt", Action: types.CommitActionCreate, Content: "YQ=="},
		},
	})

	expected := &types.CommitSessionBatchResp{CommitSha: "batch-sha"}
	tester.mocks.repo.EXPECT().CommitSessionBatch(tester.Ctx(), types.CommitSessionBatchReq{
		Namespace:      "u",
		Name:           "r",
		RepoType:       types.ModelRepo,
		Revision:       "main",
		CurrentUser:    "u",
		SessionID:      "sid",
		ExpectedOldSha: "base-sha",
		Message:        "batch",
		Files: []types.CommitFileReq{
			{Path: "a.txt", Action: types.CommitActionCreate, Content: "YQ=="},
		},
	}).Return(expected, nil)

	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, tester.OKText, expected)
}

func TestRepoHandler_CommitSessionBatchRejectsInvalidBody(t *testing.T) {
	cases := []struct {
		name string
		req  types.CommitSessionBatchReq
	}{
		{
			name: "missing session id",
			req:  types.CommitSessionBatchReq{ExpectedOldSha: "base-sha"},
		},
		{
			name: "missing expected old sha",
			req:  types.CommitSessionBatchReq{SessionID: "sid"},
		},
		{
			name: "missing files",
			req:  types.CommitSessionBatchReq{SessionID: "sid", ExpectedOldSha: "base-sha"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
				return rp.CommitSessionBatch
			})
			tester.WithUser()
			tester.WithKV("repo_type", types.ModelRepo)
			tester.WithParam("revision", "main")
			tester.WithHeader("Content-Type", "application/json")
			tester.WithBody(t, tc.req)

			tester.Execute()
			tester.ResponseEqCode(t, http.StatusBadRequest)
		})
	}
}

func TestRepoHandler_FinalizeCommitSession(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.FinalizeCommitSession
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")
	tester.WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.FinalizeCommitSessionReq{SessionID: "sid", Message: "final"})

	expected := &types.FinalizeCommitSessionResp{CommitSha: "squash-sha"}
	tester.mocks.repo.EXPECT().FinalizeCommitSession(tester.Ctx(), types.FinalizeCommitSessionReq{
		Namespace:   "u",
		Name:        "r",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: "u",
		SessionID:   "sid",
		Message:     "final",
	}).Return(expected, nil)

	tester.mocks.workflow.EXPECT().ExecuteWorkflow(tester.Ctx(), mock.Anything, mock.Anything, types.PublishedPackage{CommitSHA: "squash-sha", Branch: "main"}).Return(nil, nil).Once()
	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, tester.OKText, expected)
}

func TestFinalizeRetriesPublishedPackage(t *testing.T) {
	pub := types.PublishedPackage{RepoID: 17, Branch: "release/a", BaseSHA: "base", CommitSHA: "published"}
	opts := client.StartWorkflowOptions{
		ID:                                       fmt.Sprintf("published-package-17-%x-published", sha256.Sum256([]byte(pub.Branch))),
		TaskQueue:                                workflow.HandlePushQueueName,
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
	}

	for _, tc := range []struct {
		name       string
		repoType   types.RepositoryType
		enqueueErr error
		status     int
	}{
		{"dataset dispatch unavailable", types.DatasetRepo, errors.New("temporal unavailable"), http.StatusServiceUnavailable},
		{"space receipt retry", types.SpaceRepo, serviceerror.NewWorkflowExecutionAlreadyStarted("started", "request", "run"), http.StatusOK},
		{"dataset receipt retry", types.DatasetRepo, nil, http.StatusOK},
		{"dispatch unavailable", types.SkillRepo, errors.New("temporal unavailable"), http.StatusServiceUnavailable},
		{"retry after recovery", types.SkillRepo, nil, http.StatusOK},
		{"retry after lost response", types.CodeRepo, serviceerror.NewWorkflowExecutionAlreadyStarted("started", "request", "run"), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.FinalizeCommitSession })
			tester.WithUser().WithKV("repo_type", tc.repoType).WithParam("revision", pub.Branch).WithHeader("Content-Type", "application/json").WithBody(t, types.FinalizeCommitSessionReq{SessionID: "session"})
			resp := &types.FinalizeCommitSessionResp{CommitSha: pub.CommitSHA, RepoID: pub.RepoID, BaseSHA: pub.BaseSHA}
			tester.mocks.repo.EXPECT().FinalizeCommitSession(tester.Ctx(), mock.Anything).Return(resp, nil).Once()
			pushOpts := opts
			pushOpts.WorkflowIDReusePolicy = enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE
			pushOpts.ID = fmt.Sprintf("published-push-17-%x-published", sha256.Sum256([]byte(pub.Branch)))
			tester.mocks.workflow.EXPECT().ExecuteWorkflow(tester.Ctx(), pushOpts, mock.Anything, pub).Return(nil, tc.enqueueErr).Once()
			if tc.repoType == types.SkillRepo || tc.repoType == types.CodeRepo {
				tester.mocks.workflow.EXPECT().ExecuteWorkflow(tester.Ctx(), opts, mock.Anything, pub).Return(nil, tc.enqueueErr).Once()
			}
			tester.Execute()
			if tc.status == http.StatusOK {
				tester.ResponseEq(t, http.StatusOK, tester.OKText, resp)
				return
			}
			tester.ResponseEqCode(t, tc.status)
			require.Contains(t, tester.Response().Body.String(), "commit published was published; retry finalize")
		})
	}
}

func TestRepoHandler_FinalizeCommitSessionConflict(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.FinalizeCommitSession
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")
	tester.WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.FinalizeCommitSessionReq{SessionID: "sid"})

	tester.mocks.repo.EXPECT().FinalizeCommitSession(tester.Ctx(), types.FinalizeCommitSessionReq{
		Namespace:   "u",
		Name:        "r",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: "u",
		SessionID:   "sid",
	}).Return(nil, component.ErrCommitSessionConflict)

	tester.Execute()
	tester.ResponseEqCode(t, http.StatusConflict)
}

func TestRepoHandler_AbortCommitSession(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.AbortCommitSession
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")
	tester.WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.AbortCommitSessionReq{SessionID: "sid"})

	tester.mocks.repo.EXPECT().AbortCommitSession(tester.Ctx(), types.AbortCommitSessionReq{
		Namespace:   "u",
		Name:        "r",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: "u",
		SessionID:   "sid",
	}).Return(nil)

	tester.Execute()
	tester.ResponseEq(t, http.StatusOK, tester.OKText, nil)
}

func TestRepoHandler_AbortCommitSessionForbidden(t *testing.T) {
	tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc {
		return rp.AbortCommitSession
	})
	tester.WithUser()
	tester.WithKV("repo_type", types.ModelRepo)
	tester.WithParam("revision", "main")
	tester.WithHeader("Content-Type", "application/json")
	tester.WithBody(t, types.AbortCommitSessionReq{SessionID: "sid"})

	tester.mocks.repo.EXPECT().AbortCommitSession(tester.Ctx(), types.AbortCommitSessionReq{
		Namespace:   "u",
		Name:        "r",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: "u",
		SessionID:   "sid",
	}).Return(errorx.ErrForbiddenMsg("no permission"))

	tester.Execute()
	tester.ResponseEqCode(t, http.StatusForbidden)
}

func TestCommitSessionLFSClientErrors(t *testing.T) {
	for _, err := range []error{errorx.ErrLFSNotFound, types.ErrSizeMismatch} {
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		respondCommitSessionError(ctx, err)
		if w.Code != http.StatusBadRequest {
			t.Errorf("LFS error %v returned HTTP %d", err, w.Code)
		}
	}
}
