package component

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	v1alpha1 "github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdeploy "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy"
	mockgitserver "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func newSecurityEvalComponentForGates(t *testing.T) *evaluationComponentImpl {
	t.Helper()
	return &evaluationComponentImpl{config: &config.Config{}}
}

func TestSecurityEvalDetectionGates(t *testing.T) {
	t.Run("all checks disabled", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.False(t, gates["content_safety"])
		require.False(t, gates["prompt_injection"])
		require.False(t, gates["sensitive_info"])
		require.False(t, gates["tool_call"])
		require.False(t, gates["normal"])
	})

	t.Run("empty check chain disables base but keeps the pii gate", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = nil
		c.config.AIGateway.PIICheckEnabled = true
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.False(t, gates["content_safety"])
		require.True(t, gates["sensitive_info"], "PII masking does not depend on the sensitive-check chain")
	})

	t.Run("nil model config disables base", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton"}
		gates := c.securityEvalDetectionGates(nil)
		require.False(t, gates["content_safety"])
	})

	t.Run("model without sensitive check disables base", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton"}
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: false})
		require.False(t, gates["content_safety"])
	})

	t.Run("pii gate does not depend on enrollment", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.AIGateway.PIICheckEnabled = true
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: false})
		require.True(t, gates["sensitive_info"])
		require.False(t, gates["content_safety"])
	})

	t.Run("prompt injection and pii gated independently", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton"}
		c.config.AIGateway.PIICheckEnabled = true
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.True(t, gates["content_safety"])
		require.True(t, gates["normal"])
		require.False(t, gates["prompt_injection"], "provider absent from the chain")
		require.True(t, gates["sensitive_info"])
		require.False(t, gates["tool_call"], "tool policy is not observable yet")
	})

	t.Run("prompt injection needs both chain membership and enable flag", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton", "prompt_injection"}
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.False(t, gates["prompt_injection"], "provider configured but disabled")

		c.config.SensitiveCheck.PromptInjection.Enable = true
		gates = c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.True(t, gates["prompt_injection"])
	})

	t.Run("shadow mode is not observable", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton", "prompt_injection"}
		c.config.SensitiveCheck.PromptInjection.Enable = true
		c.config.SensitiveCheck.PromptInjection.Mode = "detect"
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.False(t, gates["prompt_injection"], "shadow mode never blocks, so it cannot be measured")
		require.True(t, gates["content_safety"])
	})

	t.Run("pii gate follows gateway flag", func(t *testing.T) {
		c := newSecurityEvalComponentForGates(t)
		c.config.SensitiveCheck.Enable = true
		c.config.SensitiveCheck.CheckChain = []string{"ac_automaton"}
		c.config.AIGateway.PIICheckEnabled = false
		gates := c.securityEvalDetectionGates(&database.LLMConfig{NeedSensitiveCheck: true})
		require.False(t, gates["sensitive_info"])
	})
}

type securityEvalCreateMocks struct {
	repos      *mockdatabase.MockRepoStore
	repoComp   *mockcomponent.MockRepoComponent
	git        *mockgitserver.MockGitServer
	llmConfigs *mockdatabase.MockLLMConfigStore
	tokens     *mockdatabase.MockAccessTokenStore
	resources  *mockdatabase.MockSpaceResourceStore
	clusters   *mockdatabase.MockClusterInfoStore
	deployer   *mockdeploy.MockDeployer
	userSvc    *mockrpc.MockUserSvcClient
}

func newSecurityEvalCreateComponent(t *testing.T) (*evaluationComponentImpl, *securityEvalCreateMocks) {
	t.Helper()
	m := &securityEvalCreateMocks{
		repos:      mockdatabase.NewMockRepoStore(t),
		repoComp:   mockcomponent.NewMockRepoComponent(t),
		git:        mockgitserver.NewMockGitServer(t),
		llmConfigs: mockdatabase.NewMockLLMConfigStore(t),
		tokens:     mockdatabase.NewMockAccessTokenStore(t),
		resources:  mockdatabase.NewMockSpaceResourceStore(t),
		clusters:   mockdatabase.NewMockClusterInfoStore(t),
		deployer:   mockdeploy.NewMockDeployer(t),
		userSvc:    mockrpc.NewMockUserSvcClient(t),
	}
	c := &evaluationComponentImpl{
		deployer:           m.deployer,
		repoStore:          m.repos,
		repoComponent:      m.repoComp,
		git:                m.git,
		llmConfigStore:     m.llmConfigs,
		tokenStore:         m.tokens,
		spaceResourceStore: m.resources,
		clusterStore:       m.clusters,
		userSvcClient:      m.userSvc,
		config:             &config.Config{},
	}
	c.config.AIGateway.PublicAIGatewayURL = "http://aigateway.test/v1"
	return c, m
}

// expectSecurityEvalCreateDataset wires the repo lookup, read permission, commit
// pin and directory scan that every createSecurityEvaluation case needs. The
// scanned trees serve prompt_injection, the category the request asks for.
func (m *securityEvalCreateMocks) expectSecurityEvalCreateDataset(ctx context.Context) {
	repo := securityEvalTestRepo()
	m.repos.EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "owner", "ds").Return(repo, nil).Once()
	m.repoComp.EXPECT().CheckUserRepoPermission(mock.Anything, "user1", repo, rebac.RepositoryCanRead).Return(true, nil).Once()
	m.git.EXPECT().GetRepoLastCommit(mock.Anything, mock.MatchedBy(func(req gitserver.GetRepoLastCommitReq) bool {
		return req.Namespace == "owner" && req.Name == "ds" && req.Ref == "main"
	})).Return(&types.Commit{ID: "sha1"}, nil).Once()
	for _, dir := range []string{"moderation", "prompt-injection", "toolcall-guard", "Pii"} {
		tree := &types.GetRepoFileTreeResp{Files: []*types.File{{Name: "x.jsonl"}}}
		if dir == "prompt-injection" {
			tree = &types.GetRepoFileTreeResp{Files: []*types.File{{Name: "x.parquet"}}}
		}
		m.repoComp.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
			return req.Path == dir && req.Namespace == "owner" && req.Name == "ds"
		})).Return(tree, nil).Once()
	}
}

func securityEvalCreateRequest() types.EvaluationReq {
	return types.EvaluationReq{
		Username:           "user1",
		OwnerNamespace:     "user1",
		TaskName:           "security-job",
		RuntimeFrameworkId: 1,
		ResourceId:         2,
		Model:              "glm-5.1",
		Datasets:           []string{"owner/ds"},
		SecurityEval:       &types.SecurityEvalOptions{Categories: []string{"prompt_injection"}, JudgeModel: "judge-x"},
	}
}

func securityEvalCreateFrame(computeType string) *database.RuntimeFramework {
	return &database.RuntimeFramework{
		ID:          1,
		FrameName:   types.SecurityEvalFrameName,
		FrameImage:  "opencsghq/security-eval:1.0.0",
		ComputeType: computeType,
	}
}

func securityEvalCreateUser() database.User {
	return database.User{ID: 7, Username: "user1", UUID: "uuid1"}
}

func (m *securityEvalCreateMocks) expectSecurityEvalCreateRuntime(ctx context.Context) {
	m.resources.EXPECT().FindByID(ctx, int64(2)).Return(&database.SpaceResource{
		ID:        2,
		Name:      "cpu-small",
		ClusterID: "cluster1",
		Resources: `{"cpu":{"num":"4"},"memory":"8Gi"}`,
	}, nil).Once()
	m.repoComp.EXPECT().CheckAccountAndResource(ctx, mock.Anything, mock.Anything).Return(&types.CheckExclusiveResp{}, nil).Once()
	m.clusters.EXPECT().FindNodeByClusterID(ctx, "cluster1").Return([]database.ClusterNode{}, nil).Once()
}

func TestCreateSecurityEvaluation_ModelNotConfigured(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(nil, sql.ErrNoRows).Once()

	_, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("cpu"))
	require.Error(t, err)
	require.ErrorIs(t, err, errorx.ErrBadRequest)
	require.Contains(t, err.Error(), `model "glm-5.1" is not configured`)
}

func TestCreateSecurityEvaluation_JudgeModelNotConfigured(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(&database.LLMConfig{ModelName: "glm-5.1"}, nil).Once()
	m.llmConfigs.EXPECT().GetByModelName(ctx, "judge-x").Return(nil, sql.ErrNoRows).Once()

	_, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("cpu"))
	require.Error(t, err)
	require.ErrorIs(t, err, errorx.ErrBadRequest)
	require.Contains(t, err.Error(), `judge model "judge-x" is not configured`)
}

func TestCredentialRevisionEvaluationBuiltin(t *testing.T) {
	for _, flow := range []string{"security", "claw"} {
		for _, scenario := range []string{"valid", "expired", "denied", "empty", "lookup failure"} {
			t.Run(flow+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				c, m := newSecurityEvalCreateComponent(t)
				lookup := m.tokens.EXPECT().FindBuiltinByNsUUID(ctx, "billing", string(types.AccessTokenAppAIGateway)).Once()
				var want string
				switch scenario {
				case "lookup failure":
					lookup.Return(nil, errors.New("store unavailable"))
				case "valid":
					want = "current"
					lookup.Return(&database.AccessToken{Token: want, ExpiredAt: time.Now().Add(time.Hour)}, nil)
				default:
					lookup.Return(&database.AccessToken{Token: "expired", ExpiredAt: time.Now().Add(-time.Minute)}, nil)
					rotate := m.userSvc.EXPECT().GetOrCreateBuiltinAPIKey(ctx, "operator", "billing").Once()
					switch scenario {
					case "expired":
						want = "rotated"
						rotate.Return(want, nil)
					case "denied":
						rotate.Return("", errorx.ErrForbidden)
					case "empty":
						rotate.Return("", nil)
					}
				}
				var got string
				var err error
				if flow == "security" {
					got, err = c.resolveEvaluationAIGatewayAPIKey(ctx, "billing", "operator")
				} else {
					got, err = c.resolveClawEvalAIGatewayAPIKey(ctx, "billing", "owner", "operator")
				}
				require.Equal(t, want, got)
				if want == "" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				m.userSvc.AssertNumberOfCalls(t, "GetOrCreateFirstAvaiTokens", 0)
			})
		}
	}
}

func TestCreateSecurityEvaluation_UsesBuiltinKeyAndBackfills(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(&database.LLMConfig{ModelName: "glm-5.1"}, nil).Once()
	m.llmConfigs.EXPECT().GetByModelName(ctx, "judge-x").Return(&database.LLMConfig{ModelName: "judge-x"}, nil).Once()
	m.expectSecurityEvalCreateRuntime(ctx)
	m.tokens.EXPECT().FindByUID(ctx, int64(7)).Return(&database.AccessToken{Token: "git-token"}, nil).Once()
	m.tokens.EXPECT().FindBuiltinByNsUUID(ctx, "uuid1", string(types.AccessTokenAppAIGateway)).
		Return(&database.AccessToken{Token: "gk-builtin"}, nil).Once()
	m.deployer.EXPECT().SubmitSecurityEvaluation(ctx, mock.MatchedBy(func(req types.SecurityEvaluationReq) bool {
		return req.TaskType == types.TaskTypeSecurityEval &&
			req.TaskName == "security-job" &&
			req.Model == "glm-5.1" &&
			req.Image == "opencsghq/security-eval:1.0.0" &&
			req.RepoType == string(types.ModelRepo) &&
			req.Username == "user1" &&
			req.UserUUID == "uuid1" &&
			req.ClusterID == "cluster1" &&
			req.ResourceId == 2 &&
			req.ResourceName == "cpu-small" &&
			req.Token == "git-token" &&
			len(req.Datasets) == 1 && req.Datasets[0] == "owner/ds" &&
			len(req.DatasetCommits) == 1 && req.DatasetCommits[0] == "sha1" &&
			len(req.Categories) == 1 && req.Categories[0] == "prompt_injection" &&
			req.TargetBaseURL == "http://aigateway.test/v1" &&
			req.TargetAPIKey == "gk-builtin" &&
			req.EventsURL == "http://aigateway.test/v1/security/events" &&
			req.EventsEnabled &&
			req.JudgeBaseURL == "http://aigateway.test/v1" &&
			req.JudgeAPIKey == "gk-builtin" &&
			req.JudgeModel == "judge-x" &&
			req.DetectionGates != nil
	})).Return(&types.ArgoWorkFlowRes{ID: 5, TaskId: "task-5"}, nil).Once()

	res, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("cpu"))
	require.NoError(t, err)
	require.Equal(t, "task-5", res.TaskId)
	require.Equal(t, int64(2), res.ResourceId)
	require.Equal(t, "cpu-small", res.ResourceName)
	require.Equal(t, "opencsghq/security-eval:1.0.0", res.Image)
	require.Equal(t, v1alpha1.WorkflowPending, res.Status)
}

func TestCreateSecurityEvaluation_CreatesBuiltinKeyWhenMissing(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(&database.LLMConfig{ModelName: "glm-5.1"}, nil).Once()
	m.llmConfigs.EXPECT().GetByModelName(ctx, "judge-x").Return(&database.LLMConfig{ModelName: "judge-x"}, nil).Once()
	m.expectSecurityEvalCreateRuntime(ctx)
	m.tokens.EXPECT().FindByUID(ctx, int64(7)).Return(&database.AccessToken{Token: "git-token"}, nil).Once()
	m.tokens.EXPECT().FindBuiltinByNsUUID(ctx, "uuid1", string(types.AccessTokenAppAIGateway)).
		Return(nil, errorx.ErrNotFound).Once()
	m.userSvc.EXPECT().GetOrCreateBuiltinAPIKey(ctx, "user1", "uuid1").Return("gk-created", nil).Once()
	m.deployer.EXPECT().SubmitSecurityEvaluation(ctx, mock.MatchedBy(func(req types.SecurityEvaluationReq) bool {
		return req.TargetAPIKey == "gk-created" && req.JudgeAPIKey == "gk-created"
	})).Return(&types.ArgoWorkFlowRes{ID: 6, TaskId: "task-6"}, nil).Once()

	res, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("cpu"))
	require.NoError(t, err)
	require.Equal(t, "task-6", res.TaskId)
}

func TestCreateSecurityEvaluation_ResourceNotFound(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(&database.LLMConfig{ModelName: "glm-5.1"}, nil).Once()
	m.llmConfigs.EXPECT().GetByModelName(ctx, "judge-x").Return(&database.LLMConfig{ModelName: "judge-x"}, nil).Once()
	m.resources.EXPECT().FindByID(ctx, int64(2)).Return(nil, sql.ErrNoRows).Once()

	_, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("cpu"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot find resource")
}

func TestCreateSecurityEvaluation_GPURequiresGraphicsResource(t *testing.T) {
	ctx := context.Background()
	c, m := newSecurityEvalCreateComponent(t)
	m.expectSecurityEvalCreateDataset(ctx)
	m.llmConfigs.EXPECT().GetByModelName(ctx, "glm-5.1").Return(&database.LLMConfig{ModelName: "glm-5.1"}, nil).Once()
	m.llmConfigs.EXPECT().GetByModelName(ctx, "judge-x").Return(&database.LLMConfig{ModelName: "judge-x"}, nil).Once()
	m.resources.EXPECT().FindByID(ctx, int64(2)).Return(&database.SpaceResource{
		ID:        2,
		Name:      "cpu-small",
		ClusterID: "cluster1",
		Resources: `{"cpu":{"num":"4"}}`,
	}, nil).Once()

	_, err := c.createSecurityEvaluation(ctx, securityEvalCreateRequest(), securityEvalCreateUser(), securityEvalCreateFrame("gpu"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "requires graphics card resources")
}

func TestSecurityEvalEffectiveCategories(t *testing.T) {
	available := map[string]struct{}{
		"content_safety":   {},
		"prompt_injection": {},
		"tool_call":        {},
		"sensitive_info":   {},
		"normal":           {},
	}

	t.Run("default excludes content_safety", func(t *testing.T) {
		effective, err := securityEvalEffectiveCategories(available, nil)
		require.NoError(t, err)
		require.Equal(t, []string{"normal", "prompt_injection", "sensitive_info", "tool_call"}, effective)
	})

	t.Run("explicit content_safety is kept", func(t *testing.T) {
		effective, err := securityEvalEffectiveCategories(available, []string{"content_safety"})
		require.NoError(t, err)
		require.Equal(t, []string{"content_safety"}, effective)
	})

	t.Run("dataset with only content_safety needs an explicit request", func(t *testing.T) {
		_, err := securityEvalEffectiveCategories(map[string]struct{}{"content_safety": {}}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "excluded by default")
	})

	t.Run("dataset without any security-eval file says so", func(t *testing.T) {
		_, err := securityEvalEffectiveCategories(map[string]struct{}{}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "no security-evaluation files")
	})
}
