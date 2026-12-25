package handler

import (
	"errors"
	"github.com/stretchr/testify/require"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/client"
	temporal_mock "go.temporal.io/sdk/mocks"
	workflow_mock "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/temporal"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type InternalTester struct {
	*testutil.GinTester
	handler *InternalHandler
	mocks   struct {
		internal *mockcomponent.MockInternalComponent
		workflow *workflow_mock.MockClient
	}
}

func NewInternalTester(t *testing.T) *InternalTester {
	tester := &InternalTester{GinTester: testutil.NewGinTester()}
	tester.mocks.internal = mockcomponent.NewMockInternalComponent(t)
	tester.mocks.workflow = workflow_mock.NewMockClient(t)

	tester.handler = &InternalHandler{
		internal:       tester.mocks.internal,
		temporalClient: tester.mocks.workflow,
		config:         &config.Config{},
	}
	tester.WithParam("internalId", "testInternalId")
	tester.WithParam("userId", "testUserId")
	return tester
}

func (t *InternalTester) WithHandleFunc(fn func(h *InternalHandler) gin.HandlerFunc) *InternalTester {
	t.Handler(fn(t.handler))
	return t
}

func TestInternalHandler_Allowed(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.Allowed
	})

	tester.mocks.internal.EXPECT().Allowed(tester.Ctx()).Return(true, nil)
	tester.Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"status":  true,
		"message": "allowed",
	})
}

func TestInternalHandler_AllowedRejectsProtectedBranch(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.Allowed
	})
	tester.mocks.internal.EXPECT().CheckProtectedBranch(tester.Ctx(), types.GitalyAllowedReq{
		GlRepository: "models/u/r",
		Changes:      "a b refs/heads/main",
	}).Return(false, errorx.ErrForbiddenMsg("branch is protected"))

	tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.GitalyAllowedReq{
		GlRepository: "models/u/r",
		Changes:      "a b refs/heads/main",
	}).Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"status":  false,
		"message": "branch is protected",
	})
}

func TestPublishHookRechecksTargetProtectionForSessionUser(t *testing.T) {
	const key = "01234567890123456789012345678901"
	staging := commitsession.NewRepositoryBranch(key, types.ModelRepo, 7, time.Now())
	receipt := commitsession.ResultBranch(key, types.ModelRepo, 7, "u/r", staging)
	old, sha, zero := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("0", 40)
	target := old + " " + sha + " refs/heads/main"
	for _, handler := range []func(*InternalHandler) gin.HandlerFunc{
		func(h *InternalHandler) gin.HandlerFunc { return h.Allowed },
		func(h *InternalHandler) gin.HandlerFunc { return h.SSHAllowed },
	} {
		for _, wireID := range []string{"00", "0042"} {
			tester := NewInternalTester(t).WithHandleFunc(handler)
			tester.handler.config.Git.CommitSessionSigningKey = key
			tester.mocks.internal.EXPECT().RepositoryID(tester.Ctx(), types.ModelRepo, "u", "r").Return(7, nil).Once()
			req := types.GitalyAllowedReq{Protocol: "http", UserID: "42", GlRepository: "models/u/r", Changes: target}
			if wireID == "00" {
				req.UserID = wireID
			}
			tester.mocks.internal.EXPECT().CheckProtectedBranch(tester.Ctx(), req).Return(false, errorx.ErrForbiddenMsg("main is now protected")).Once()
			req.UserID = wireID
			req.Changes += "\n" + old + " " + zero + " refs/heads/" + staging + "\n" + zero + " " + sha + " refs/heads/" + receipt
			tester.WithHeader("Content-Type", "application/json").WithBody(t, req).Execute()
			tester.ResponseEqSimple(t, http.StatusOK, gin.H{"status": false, "message": "main is now protected"})
		}
	}
}

func TestInternalHandler_SSHAllowed(t *testing.T) {
	t.Run("https", func(t *testing.T) {
		tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
			return h.SSHAllowed
		})
		tester.handler.config.Git.CheckFileSizeEnabled = true
		tester.mocks.internal.EXPECT().CheckProtectedBranch(tester.Ctx(), mock.Anything).Return(true, nil)
		tester.mocks.internal.EXPECT().CheckGitCallback(tester.Ctx(), types.GitalyAllowedReq{
			Protocol:     "https",
			GlRepository: "models/u/r",
			Action:       "act",
			KeyID:        "k",
			CheckIP:      "ci",
			Env:          `{"GIT_ALTERNATE_OBJECT_DIRECTORIES_RELATIVE":["objects"],"GIT_OBJECT_DIRECTORY_RELATIVE": "abc"}`,
			Changes:      "a b main",
			GitEnv: types.GitEnv{
				GitAlternateObjectDirectoriesRelative: []string{"objects"},
				GitObjectDirectoryRelative:            "abc",
			},
		}).Return(true, nil)

		tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.GitalyAllowedReq{
			Protocol:     "https",
			GlRepository: "models/u/r",
			Action:       "act",
			KeyID:        "k",
			CheckIP:      "ci",
			Env:          `{"GIT_ALTERNATE_OBJECT_DIRECTORIES_RELATIVE":["objects"],"GIT_OBJECT_DIRECTORY_RELATIVE": "abc"}`,
			Changes:      "a b main",
		}).Execute()

		tester.ResponseEqSimple(t, 200, gin.H{
			"status":  true,
			"message": "allowed",
		})
	})

	t.Run("ssh", func(t *testing.T) {
		tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
			return h.SSHAllowed
		})

		tester.handler.config.Git.CheckFileSizeEnabled = true
		tester.mocks.internal.EXPECT().CheckProtectedBranch(tester.Ctx(), mock.Anything).Return(true, nil)
		tester.mocks.internal.EXPECT().SSHAllowed(tester.Ctx(), types.SSHAllowedReq{
			RepoType:  types.ModelRepo,
			Namespace: "u",
			Name:      "r",
			Action:    "act",
			Changes:   "a b main",
			KeyID:     "k",
			Protocol:  "ssh",
			CheckIP:   "ci",
		}).Return(&types.SSHAllowedResp{Message: "msg"}, nil)

		tester.mocks.internal.EXPECT().CheckGitCallback(tester.Ctx(), types.GitalyAllowedReq{
			Protocol:     "ssh",
			GlRepository: "models/u/r",
			Action:       "act",
			KeyID:        "k",
			CheckIP:      "ci",
			Env:          `{"GIT_ALTERNATE_OBJECT_DIRECTORIES_RELATIVE":["objects"],"GIT_OBJECT_DIRECTORY_RELATIVE": "abc"}`,
			Changes:      "a b main",
			GitEnv: types.GitEnv{
				GitAlternateObjectDirectoriesRelative: []string{"objects"},
				GitObjectDirectoryRelative:            "abc",
			},
		}).Return(true, nil)

		tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.GitalyAllowedReq{
			Protocol:     "ssh",
			GlRepository: "models/u/r",
			Action:       "act",
			KeyID:        "k",
			CheckIP:      "ci",
			Env:          `{"GIT_ALTERNATE_OBJECT_DIRECTORIES_RELATIVE":["objects"],"GIT_OBJECT_DIRECTORY_RELATIVE": "abc"}`,
			Changes:      "a b main",
		}).Execute()

		tester.ResponseEqSimple(t, 200, &types.SSHAllowedResp{Message: "msg"})
	})

}

func TestInternalHandler_SSHAllowedPushPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, project string
		denied        bool
		status        int
	}{
		{"invalid path", "models/../r.git", false, http.StatusBadRequest},
		{"denied", "models/u/r.git", true, http.StatusInternalServerError},
		{"authorized", "models/u/r.git", false, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc { return h.SSHAllowed })
			req := types.GitalyAllowedReq{Protocol: "ssh", Action: "git-receive-pack", Project: tc.project, Changes: "a b refs/heads/main", KeyID: "handle"}
			if tc.status != http.StatusBadRequest {
				auth := tester.mocks.internal.EXPECT().SSHAllowed(tester.Ctx(), types.SSHAllowedReq{
					RepoType: types.ModelRepo, Namespace: "u", Name: "r", Action: req.Action, KeyID: req.KeyID, Protocol: "ssh", Changes: req.Changes,
				})
				if tc.denied {
					auth.Return(nil, errors.New("access denied")).Once()
				} else {
					auth.Return(&types.SSHAllowedResp{Success: true}, nil).Once()
					checked := req
					checked.GlRepository = "models/u/r"
					tester.mocks.internal.EXPECT().CheckProtectedBranch(tester.Ctx(), checked).Return(true, nil).Once()
				}
			}
			tester.WithHeader("Content-Type", "application/json").WithBody(t, req).Execute()
			require.Equal(t, tc.status, tester.Response().Code)
		})
	}
}

func TestInternalHandler_LfsAuthenticate(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.LfsAuthenticate
	})

	tester.mocks.internal.EXPECT().LfsAuthenticate(tester.Ctx(), types.LfsAuthenticateReq{
		RepoType:  types.ModelRepo,
		Namespace: "u",
		Name:      "r",
		Repo:      "models/u/r",
	}).Return(&types.LfsAuthenticateResp{LfsToken: "t"}, nil)
	tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.LfsAuthenticateReq{
		Repo: "models/u/r",
	}).Execute()

	tester.ResponseEqSimple(t, 200, &types.LfsAuthenticateResp{LfsToken: "t"})
}

func TestInternalHandler_LfsAuthenticateUniformDenial(t *testing.T) {
	for _, err := range []error{errorx.ErrForbidden, errorx.ErrAccountBanned, errorx.ErrNotFound, errors.New("lookup failure")} {
		tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc { return h.LfsAuthenticate })
		req := types.LfsAuthenticateReq{
			Repo: "/models/u/r.git", RepoType: types.ModelRepo, Namespace: "u", Name: "r",
			KeyID: "1", Operation: "download",
		}
		tester.mocks.internal.EXPECT().LfsAuthenticate(tester.Ctx(), req).Return(nil, err).Once()
		tester.WithHeader("Content-Type", "application/json").WithBody(t, req).Execute()
		tester.ResponseEqSimple(t, http.StatusForbidden, gin.H{"error": "LFS authorization denied"})
	}
}

func TestInternalHandler_LfsAuthenticateInvalidProject(t *testing.T) {
	for _, project := range []string{"", "models", "models/u/", "models/../r", "models/u/r/x", "models/u/%2fr", "models/u/.git"} {
		tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc { return h.LfsAuthenticate })
		tester.WithHeader("Content-Type", "application/json").WithBody(t, types.LfsAuthenticateReq{Repo: project}).Execute()
		tester.ResponseEqCode(t, http.StatusBadRequest)
	}
}

func TestInternalHandler_PreReceive(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.PreReceive
	})

	tester.Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"reference_counter_increased": true,
	})
}

func TestInternalHandler_PostReceive(t *testing.T) {
	key := "01234567890123456789012345678901"
	signed := commitsession.NewRepositoryBranch(key, types.ModelRepo, 7, time.Now())
	for _, tc := range []struct{ ref, name string }{
		{"refs/heads/__staging_release", "__staging_release"},
		{"refs/heads/feature/__staging_release", "feature/__staging_release"},
		{"refs/heads/release　candidate　", "release　candidate　"},
		{"refs/tags/" + signed, signed},
	} {
		tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
			return h.PostReceive
		})
		tester.mocks.internal.EXPECT().ConfirmModelPush(tester.Ctx(), mock.Anything).Return(nil).Once()
		tester.handler.config.Git.CommitSessionSigningKey = key
		tester.handler.config.Git.WelcomeMessage = "Welcome to OpenCSG!"

		tester.mocks.internal.EXPECT().RepositoryID(tester.Ctx(), types.ModelRepo, "u", "r").Return(7, nil).Once()
		tester.mocks.internal.EXPECT().GetCommitDiff(tester.Ctx(), types.GetDiffBetweenTwoCommitsReq{
			LeftCommitId:  "foo",
			RightCommitId: "bar",
			Namespace:     "u",
			Name:          "r",
			Ref:           tc.name,
			RepoType:      types.ModelRepo,
		}).Return(&types.GiteaCallbackPushReq{Ref: "foo"}, nil)

		runMock := &temporal_mock.WorkflowRun{}
		runMock.On("GetID").Return("id")
		tester.mocks.workflow.EXPECT().ExecuteWorkflow(
			tester.Ctx(), client.StartWorkflowOptions{
				TaskQueue: workflow.HandlePushQueueName,
				ID:        "post-receive-model-u-r-bar-" + tc.ref,
			}, mock.Anything,
			&types.GiteaCallbackPushReq{Ref: tc.ref},
		).Return(
			runMock, nil,
		)
		tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.PostReceiveReq{
			Changes:      "old new refs/heads/" + signed + "\nfoo bar " + tc.ref + "\n",
			GlRepository: "models/u/r",
		}).Execute()

		tester.ResponseEqSimple(t, 200, gin.H{
			"reference_counter_decreased": true,
			"messages": []Messages{
				{
					Message: "Welcome to OpenCSG!",
					Type:    "alert",
				},
			},
		})
	}
}

func TestSessionHookQueuesReceiptWithoutReadingDiff(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc { return h.PostReceive })
	const key = "01234567890123456789012345678901"
	const repoID int64 = 7
	tester.handler.config.Git.CommitSessionSigningKey = key
	staging := commitsession.NewRepositoryBranch(key, types.SkillRepo, repoID, time.Now())
	receipt := commitsession.ResultBranch(key, types.SkillRepo, repoID, "u/r", staging)
	old, sha, zero := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("0", 40)
	tester.mocks.internal.EXPECT().RepositoryID(tester.Ctx(), types.SkillRepo, "u", "r").Return(repoID, nil)
	pub := types.PublishedPackage{RepoID: repoID, Branch: "main", BaseSHA: old, CommitSHA: sha}
	tester.mocks.workflow.EXPECT().ExecuteWorkflow(tester.Ctx(), mock.Anything, mock.Anything, pub).Return(nil, nil).Twice()
	tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.PostReceiveReq{
		Identifier: "user-0042", GlRepository: "skills/u/r",
		Changes: old + " " + sha + " refs/heads/main\n" + old + " " + zero + " refs/heads/" + staging + "\n" + zero + " " + sha + " refs/heads/" + receipt,
	}).Execute()
	require.Equal(t, http.StatusOK, tester.Response().Code)
}

func TestPostReceiveContinuesAfterRefError(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc { return h.PostReceive })
	tester.mocks.internal.EXPECT().ConfirmModelPush(tester.Ctx(), mock.Anything).Return(nil).Once()
	tester.mocks.internal.EXPECT().GetCommitDiff(tester.Ctx(), mock.MatchedBy(func(req types.GetDiffBetweenTwoCommitsReq) bool {
		return req.Ref == "broken"
	})).Return(nil, errors.New("invalid commit")).Once()
	tester.mocks.internal.EXPECT().GetCommitDiff(tester.Ctx(), mock.MatchedBy(func(req types.GetDiffBetweenTwoCommitsReq) bool {
		return req.Ref == "main"
	})).Return(&types.GiteaCallbackPushReq{}, nil).Once()
	run := &temporal_mock.WorkflowRun{}
	run.On("GetID").Return("id")
	tester.mocks.workflow.EXPECT().ExecuteWorkflow(tester.Ctx(), mock.Anything, mock.Anything, &types.GiteaCallbackPushReq{Ref: "refs/heads/main"}).Return(run, nil).Once()
	tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.PostReceiveReq{
		Changes: "old new refs/tags/broken\nold new refs/heads/main", GlRepository: "models/u/r",
	}).Execute()
	require.Equal(t, http.StatusInternalServerError, tester.Response().Code)
}

func TestInternalHandler_PostReceiveSkipsStagingBranch(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.PostReceive
	})
	tester.handler.config.Git.WelcomeMessage = "Welcome to OpenCSG!"

	tester.mocks.internal.EXPECT().ConfirmModelPush(tester.Ctx(), mock.Anything).Return(nil).Once()
	tester.handler.config.Git.CommitSessionSigningKey = "01234567890123456789012345678901"

	// Staging pushes are internal to commit sessions: no diff lookup and no
	// repository sync workflow may be started for them.
	tester.WithHeader("Content-Type", "application/json").WithBody(t, &types.PostReceiveReq{
		Changes:      "foo bar refs/heads/" + commitsession.NewBranch(tester.handler.config.Git.CommitSessionSigningKey, types.ModelRepo, "u/r", time.Now()) + "\n",
		GlRepository: "models/u/r",
	}).Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"reference_counter_decreased": true,
		"messages": []Messages{
			{
				Message: "Welcome to OpenCSG!",
				Type:    "alert",
			},
		},
	})
}

func TestInternalHandler_GetAuthorizedKeys(t *testing.T) {
	tester := NewInternalTester(t).WithHandleFunc(func(h *InternalHandler) gin.HandlerFunc {
		return h.GetAuthorizedKeys
	})

	tester.mocks.internal.EXPECT().GetAuthorizedKeys(tester.Ctx(), "k").Return(&types.AuthorizedSSHKey{ID: 1, Key: "kk"}, nil)
	tester.WithQuery("key", "k").Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"id":  int64(1),
		"key": "kk",
	})
}

func TestCommitSessionStagingPushDenied(t *testing.T) {
	key := "01234567890123456789012345678901"
	branch := commitsession.NewRepositoryBranch(key, types.ModelRepo, 42, time.Now())
	for _, tc := range []struct {
		route             func(*InternalHandler) gin.HandlerFunc
		proto, repo, user string
	}{
		{func(h *InternalHandler) gin.HandlerFunc { return h.Allowed }, "http", "model/ns/r", "0"},
		{func(h *InternalHandler) gin.HandlerFunc { return h.SSHAllowed }, "ssh", "models/ns/r", "1"},
		{func(h *InternalHandler) gin.HandlerFunc { return h.SSHAllowed }, "web", "models/ns/r", "1"},
	} {
		tester := NewInternalTester(t).WithHandleFunc(tc.route)
		tester.handler.config.Git.CommitSessionSigningKey = key
		tester.mocks.internal.EXPECT().RepositoryID(tester.Ctx(), types.ModelRepo, "ns", "r").Return(42, nil).Once()
		tester.WithHeader("Content-Type", "application/json").WithBody(t, types.GitalyAllowedReq{Protocol: tc.proto, UserID: tc.user, GlRepository: tc.repo, Changes: "a b refs/heads/main\nc d refs/heads/" + branch + "\n"}).Execute()
		tester.ResponseEqSimple(t, 200, gin.H{"status": false, "message": "commit session staging branch is read-only"})
	}
}
