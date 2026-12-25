package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"k8s.io/api/core/v1"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// createSecurityEvaluation validates and submits a security-evaluation job.
// The workflow row is created by the runner, so no placeholder is written here;
// the response is backfilled with the placement fields the runner does not
// return.
func (c *evaluationComponentImpl) createSecurityEvaluation(ctx context.Context, req types.EvaluationReq, user database.User, frame *database.RuntimeFramework) (*types.ArgoWorkFlowRes, error) {
	operatorUsername := req.Username
	secReq, err := req.ToSecurityEvaluationReq()
	if err != nil {
		return nil, err
	}

	resolved, err := c.resolveSecurityEvalDatasets(ctx, operatorUsername, secReq.Datasets, secReq.Categories)
	if err != nil {
		return nil, err
	}
	secReq.Datasets = resolved.Paths
	secReq.DatasetRevisions = resolved.Revisions
	secReq.DatasetCommits = resolved.Commits
	secReq.DatasetSources = resolved.Sources
	secReq.Categories = resolved.Effective

	llmConfig, err := c.llmConfigStore.GetByModelName(ctx, secReq.Model)
	if err != nil {
		if isEvaluationLookupMiss(err) {
			return nil, securityEvalInvalid("model %q is not configured in the ai gateway", secReq.Model)
		}
		return nil, fmt.Errorf("failed to load model %q, %w", secReq.Model, err)
	}
	if !secReq.NoJudge {
		if _, err := c.llmConfigStore.GetByModelName(ctx, secReq.JudgeModel); err != nil {
			if isEvaluationLookupMiss(err) {
				return nil, securityEvalInvalid("judge model %q is not configured in the ai gateway", secReq.JudgeModel)
			}
			return nil, fmt.Errorf("failed to load judge model %q, %w", secReq.JudgeModel, err)
		}
	}

	runtime, err := c.prepareSecurityEvalRuntime(ctx, req, user, frame)
	if err != nil {
		return nil, err
	}
	priority, err := resolveJobPriority(ctx, c.priorityStore, runtime.clusterID, req.PriorityTierID)
	if err != nil {
		return nil, err
	}

	token, err := c.tokenStore.FindByUID(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("cant get git access token:%w", err)
	}

	apiKey, err := c.resolveEvaluationAIGatewayAPIKey(ctx, runtime.billingUUID, operatorUsername)
	if err != nil {
		return nil, err
	}
	baseURL := c.config.PublicAIGatewayURL()

	secReq.Username = req.OwnerNamespace
	secReq.UserUUID = runtime.billingUUID
	secReq.Image = frame.FrameImage
	secReq.TaskType = types.TaskTypeSecurityEval
	secReq.RepoType = string(types.ModelRepo)
	secReq.ClusterID = runtime.clusterID
	secReq.ResourceId = runtime.resourceID
	secReq.ResourceName = runtime.resourceName
	secReq.Priority = priority
	secReq.PriorityTierID = req.PriorityTierID
	secReq.Hardware = runtime.hardware
	secReq.Nodes = runtime.nodes
	secReq.NodeAffinity = runtime.nodeAffinity
	secReq.Tolerations = runtime.tolerations
	secReq.Token = token.Token
	secReq.DownloadEndpoint = c.config.Model.DownloadEndpoint
	secReq.TargetBaseURL = baseURL
	secReq.TargetAPIKey = apiKey
	// PublicAIGatewayURL() only trims the trailing slash; the configured URL
	// must be the v1 root or this path 404s.
	secReq.EventsURL = strings.TrimRight(baseURL, "/") + "/security/events"
	secReq.EventsEnabled = true
	if !secReq.NoJudge {
		secReq.JudgeBaseURL = baseURL
		secReq.JudgeAPIKey = apiKey
	}
	secReq.DetectionGates = c.securityEvalDetectionGates(llmConfig)

	res, err := c.deployer.SubmitSecurityEvaluation(ctx, *secReq)
	if err != nil {
		return nil, err
	}
	if res == nil || res.TaskId == "" {
		return nil, fmt.Errorf("runner returned empty security evaluation task id")
	}
	res.ResourceId = secReq.ResourceId
	res.ResourceName = secReq.ResourceName
	res.Image = secReq.Image
	res.Status = v1alpha1.WorkflowPending
	return res, nil
}

// evaluationRuntime is the placement and billing context the security
// evaluation path resolves before it submits the job.
type evaluationRuntime struct {
	billingUUID  string
	clusterID    string
	resourceID   int64
	resourceName string
	hardware     types.HardWare
	nodes        []types.Node
	nodeAffinity *v1.NodeAffinity
	tolerations  []types.Toleration
}

func (c *evaluationComponentImpl) prepareSecurityEvalRuntime(ctx context.Context, req types.EvaluationReq, user database.User, frame *database.RuntimeFramework) (*evaluationRuntime, error) {
	billingUUID := user.UUID
	if req.OwnerNamespace != req.Username {
		resolved, err := c.repoComponent.GetNamespaceBillingUUID(ctx, req.OwnerNamespace)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve billing UUID for namespace %s, error: %w", req.OwnerNamespace, err)
		}
		billingUUID = resolved
	}

	resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, req.ResourceId)
	if err != nil {
		return nil, fmt.Errorf("cannot find resource, %w", err)
	}
	var hardware types.HardWare
	if err := json.Unmarshal([]byte(resource.Resources), &hardware); err != nil {
		return nil, fmt.Errorf("invalid hardware setting, %w", err)
	}
	if frame.ComputeType != string(types.ResourceTypeCPU) && !common.ContainsGraphicResource(hardware) {
		return nil, fmt.Errorf("security evaluation requires graphics card resources when runtime framework uses GPU")
	}

	exclusiveResp, err := c.repoComponent.CheckAccountAndResource(ctx,
		types.CheckResourceAndAccountReq{
			UserName:      req.OwnerNamespace,
			ClusterID:     resource.ClusterID,
			OrderDetailID: 0,
			CurrentUser:   req.Username,
		},
		resource)
	if err != nil {
		return nil, err
	}

	clusterNodes, err := c.clusterStore.FindNodeByClusterID(ctx, resource.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to find nodes by cluster id, clusterID: %s, error: %w", resource.ClusterID, err)
	}
	nodes := make([]types.Node, 0, len(clusterNodes))
	for _, node := range clusterNodes {
		nodes = append(nodes, node.ToSchedulingNode())
	}

	return &evaluationRuntime{
		billingUUID:  billingUUID,
		clusterID:    resource.ClusterID,
		resourceID:   resource.ID,
		resourceName: resource.Name,
		hardware:     hardware,
		nodes:        nodes,
		nodeAffinity: exclusiveResp.NodeAffinity,
		tolerations:  exclusiveResp.Tolerations,
	}, nil
}

// resolveEvaluationAIGatewayAPIKey returns a builtin AI Gateway key. Unlike the
// claw path it never falls back to an arbitrary first-available token: reliable
// event writes require TokenType == builtin.
func (c *evaluationComponentImpl) resolveEvaluationAIGatewayAPIKey(ctx context.Context, billingUUID, operatorUsername string) (string, error) {
	key, err := c.lookupEvaluationBuiltin(ctx, billingUUID, operatorUsername)
	if err != nil || key != "" {
		return key, err
	}
	return c.requestEvaluationBuiltin(ctx, billingUUID, operatorUsername)
}

// Only absence is represented by an empty result. An expired Builtin must
// be rotated by User in the original billing namespace, including for Claw.
func (c *evaluationComponentImpl) lookupEvaluationBuiltin(ctx context.Context, billingUUID, operatorUsername string) (string, error) {
	token, err := c.tokenStore.FindBuiltinByNsUUID(ctx, billingUUID, string(types.AccessTokenAppAIGateway))
	if isEvaluationLookupMiss(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to find builtin inference api key, %w", err)
	}
	if token == nil {
		return "", nil
	}
	if token.Token != "" && (token.ExpiredAt.IsZero() || token.ExpiredAt.After(time.Now())) {
		return token.Token, nil
	}
	return c.requestEvaluationBuiltin(ctx, billingUUID, operatorUsername)
}

func (c *evaluationComponentImpl) requestEvaluationBuiltin(ctx context.Context, billingUUID, operatorUsername string) (string, error) {
	apiKey, err := c.userSvcClient.GetOrCreateBuiltinAPIKey(ctx, operatorUsername, billingUUID)
	if err != nil {
		return "", fmt.Errorf("failed to resolve evaluation builtin key, %w", err)
	}
	if apiKey == "" {
		return "", errors.New("empty evaluation builtin key")
	}
	return apiKey, nil
}

// securityEvalDetectionGates computes which categories the deployment can
// actually observe. The Gateway query API returns its own gates and takes
// precedence when the two disagree.
func (c *evaluationComponentImpl) securityEvalDetectionGates(llmConfig *database.LLMConfig) map[string]bool {
	enrolled := llmConfig != nil && llmConfig.NeedSensitiveCheck
	return types.SecurityDetectionConfig{
		SensitiveCheckEnabled:  c.config.SensitiveCheck.Enable,
		CheckChain:             c.config.SensitiveCheck.CheckChain,
		PromptInjectionEnabled: c.config.SensitiveCheck.PromptInjection.Enable,
		PromptInjectionMode:    c.config.SensitiveCheck.PromptInjection.Mode,
		PIICheckEnabled:        c.config.AIGateway.PIICheckEnabled,
	}.Gates(enrolled)
}

func isEvaluationLookupMiss(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, errorx.ErrNotFound)
}
