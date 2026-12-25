package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/bwmarrin/snowflake"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/loki"
	"opencsg.com/csghub-server/builder/rebac"
	rebacfactory "opencsg.com/csghub-server/builder/rebac/factory"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type PlatformDataflowComponent interface {
	CreateJob(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error)
	DeleteJob(ctx context.Context, req *types.DataflowDeleteReq) error
	GetJob(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error)
	ReadJobLogsInStream(ctx context.Context, req types.DataflowLogReq) (*deploy.MultiLogReader, error)
	ReadJobLogsNonStream(ctx context.Context, req types.DataflowLogReq) (string, error)
	CheckUserPermission(ctx context.Context, req types.DataflowLogReq) (bool, error)
}

type platformDataflowComponentImpl struct {
	deployer           deploy.Deployer
	workflowStore      database.ArgoWorkFlowStore
	userSvcClient      rpc.UserSvcClient
	clusterStore       database.ClusterInfoStore
	spaceResourceStore database.SpaceResourceStore
	repoComponent      RepoComponent
	rebac              rebac.Authorizer
	snowflakeNode      *snowflake.Node
	config             *config.Config
	priorityStore      database.ClusterWorkflowPriorityStore
}

func NewPlatformDataflowComponent(cfg *config.Config) (PlatformDataflowComponent, error) {
	var err error
	c := &platformDataflowComponentImpl{}
	c.config = cfg
	c.deployer = deploy.NewDeployer()
	c.workflowStore = database.NewArgoWorkFlowStore()
	c.userSvcClient = rpc.NewUserSvcHttpClient(
		fmt.Sprintf("%s:%d", cfg.User.Host, cfg.User.Port),
		rpc.AuthWithApiKey(cfg.APIToken),
	)
	c.clusterStore = database.NewClusterInfoStore()
	c.spaceResourceStore = database.NewSpaceResourceStore()
	c.priorityStore = database.NewClusterWorkflowPriorityStore()
	c.repoComponent, err = NewRepoComponent(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create repo component, error: %w", err)
	}
	c.rebac, err = rebacfactory.NewAuthorizer()
	if err != nil {
		return nil, fmt.Errorf("failed to create ReBAC authorizer, error: %w", err)
	}
	node, err := snowflake.NewNode(1)
	if err != nil || node == nil {
		return nil, fmt.Errorf("failed to create snowflake node, error: %w", err)
	}
	c.snowflakeNode = node
	return c, nil
}

func (c *platformDataflowComponentImpl) CreateJob(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error) {
	// Check user or org permission
	ns, err := checkOwnerOrOrgMemberPermission(ctx, c.userSvcClient, c.rebac, req.Username, req.NSUUID)
	if err != nil {
		return nil, err
	}

	var hardware types.HardWare

	resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, req.ResourceId)
	if err != nil {
		return nil, fmt.Errorf("cannot find resource %d error: %w", req.ResourceId, err)
	}

	err = json.Unmarshal([]byte(resource.Resources), &hardware)
	if err != nil {
		return nil, fmt.Errorf("invalid hardware setting error: %w", err)
	}

	// check resource available
	exclusiveResp, err := c.repoComponent.CheckAccountAndResource(ctx,
		types.CheckResourceAndAccountReq{
			UserName:      ns.Path,
			ClusterID:     resource.ClusterID,
			OrderDetailID: 0,
			CurrentUser:   req.Username,
		},
		resource)
	if err != nil {
		return nil, fmt.Errorf("failed to check account and resource, error: %w", err)
	}

	req.ClusterID = resource.ClusterID
	req.ResourceName = resource.Name
	priority, err := resolveJobPriority(ctx, c.priorityStore, req.ClusterID, req.PriorityTierID)
	// creationOutcome is set when a priority reservation is created; it marks
	// the creation outcome as unknown, which leaves the reservation counted in
	// the delete guard instead of releasing it.
	creationOutcome := func(bool) {}
	if err != nil {
		return nil, err
	}
	req.Priority = priority

	req.NodeAffinity = exclusiveResp.NodeAffinity
	req.Tolerations = exclusiveResp.Tolerations

	clusterNodes, err := c.clusterStore.FindNodeByClusterID(ctx, req.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to find nodes by clusterID %s, error: %w", req.ClusterID, err)
	}

	uniqueJobID := c.snowflakeNode.Generate().Base36()

	now := time.Now()
	workflow := database.ArgoWorkflow{
		Username:     req.Username,
		UserUUID:     req.NSUUID,
		TaskName:     req.JobName,
		TaskId:       fmt.Sprintf("df%s", uniqueJobID),
		TaskType:     types.TaskTypeDataflow,
		ClusterID:    req.ClusterID,
		RepoIds:      req.RepoIds,
		RepoType:     string(types.DatasetRepo),
		TaskDesc:     req.JobDesc,
		Status:       v1alpha1.WorkflowPending,
		Image:        req.Template.Image,
		Datasets:     req.RepoIds,
		ResourceId:   req.ResourceId,
		ResourceName: req.ResourceName,
		SubmitTime:   now,
	}

	for _, node := range clusterNodes {
		req.Nodes = append(req.Nodes, node.ToSchedulingNode())
	}

	createdWorkflow, err := c.workflowStore.CreateWorkFlow(ctx, workflow)
	if err != nil {
		return nil, fmt.Errorf("failed to create ArgoWorkflow record, error: %w", err)
	}
	if priority > 0 {
		// The tier must still exist while the value is assigned, so a tier
		// delete cannot slip in between validating it and using it. The id is
		// passed as well: a tier removed and recreated with the same value must
		// not serve a request that picked the old one. A reservation keeps the
		// value protected until the runner has created the Argo object: while
		// creation is in flight a priority change can move the stored value,
		// and the reservation is then the only record that this job will be
		// created with the original value.
		changeID := uuid.NewString()
		if err := c.workflowStore.UpdatePriorityForTier(ctx, createdWorkflow.ID, req.PriorityTierID, req.ClusterID, priority, changeID); err != nil {
			if errors.Is(err, errorx.ErrDatabaseNoRows) {
				err = errorx.InvalidJobPriority(errors.New("priority tier no longer exists"), nil)
			}
			// The record is kept, like every other creation failure: a soft
			// delete would orphan a job that may exist and would reserve the
			// task id, and the kept row is reconciled by task id.
			return nil, fmt.Errorf("failed to record dataflow job priority, error: %w", err)
		}
		outcomeUnknown := false
		defer func() {
			if outcomeUnknown {
				c.unsettlePriorityReservation(ctx, changeID)
				return
			}
			c.releasePriorityReservation(ctx, changeID)
		}()
		creationOutcome = func(unknown bool) { outcomeUnknown = unknown }
	}

	req.ID = createdWorkflow.ID
	req.ArgoTaskID = createdWorkflow.TaskId

	// The token is fetched last: a rejected or invalid tier must fail before a
	// token is created, because the token service is an external side effect.
	token, err := c.userSvcClient.GetOrCreateFirstAvaiTokens(ctx, req.Username, req.Username, string(types.AccessTokenAppGit), "dataflow")
	if err != nil {
		return nil, fmt.Errorf("failed to get user access token: %w", err)
	}
	if len(token) == 0 {
		return nil, fmt.Errorf("no available access token for user %s", req.Username)
	}
	req.AccessToken = token

	resp, err := c.deployer.CreateDataflowJob(ctx, req)
	if err != nil {
		// The runner may have created the Argo object and only lost the reply,
		// so the record is kept and reconciled by task id. Deleting it would
		// orphan a running job, hide it from the tier delete guard, and reserve
		// the task id against later attempts. The creation reservation is
		// dropped only when the failure proves the object was not created.
		creationOutcome(!deploy.IsDefiniteDataflowCreateFailure(err))
		return nil, fmt.Errorf("failed to create dataflow workflow, error: %w", err)
	}

	resp.ID = createdWorkflow.ID
	return resp, nil
}

// releasePriorityReservation drops a creation reservation once the runner has
// answered. A failed release only keeps a delete blocked.
func (c *platformDataflowComponentImpl) releasePriorityReservation(ctx context.Context, changeID string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.workflowStore.ReleasePriorityReservation(cleanupCtx, changeID); err != nil {
		slog.ErrorContext(cleanupCtx, "failed to release priority reservation", slog.String("change_id", changeID), slog.Any("error", err))
	}
}

// unsettlePriorityReservation records an unknown creation outcome. The
// reservation stays counted until a terminal transition removes it.
func (c *platformDataflowComponentImpl) unsettlePriorityReservation(ctx context.Context, changeID string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.workflowStore.UnsettlePriorityReservation(cleanupCtx, changeID); err != nil {
		slog.ErrorContext(cleanupCtx, "failed to unsettle priority reservation", slog.String("change_id", changeID), slog.Any("error", err))
	}
}

func (c *platformDataflowComponentImpl) DeleteJob(ctx context.Context, req *types.DataflowDeleteReq) error {
	wf, err := c.workflowStore.FindByTaskID(ctx, req.ArgoTaskID)
	if err != nil {
		return fmt.Errorf("failed to find dataflow workflow by task_id %s error: %w", req.ArgoTaskID, err)
	}

	if wf.UserUUID != req.NSUUID {
		return fmt.Errorf("do not have permission to operate the target namespace's data: %w", err)
	}

	// Check owner or org permission
	_, err = checkOwnerOrOrgMemberPermission(ctx, c.userSvcClient, c.rebac, req.Username, req.NSUUID)
	if err != nil {
		return err
	}

	deleteReq := &types.DataflowArgoReq{
		ArgoTaskID: wf.TaskId,
		ClusterID:  wf.ClusterID,
	}
	err = c.deployer.DeleteDataflowJob(ctx, deleteReq)
	if err != nil {
		return fmt.Errorf("failed to delete dataflow workflow %s error: %w", req.ArgoTaskID, err)
	}

	err = c.workflowStore.DeleteWorkFlow(ctx, wf.ID)
	if err != nil {
		return fmt.Errorf("failed to delete dataflow workflow record %d error: %w", wf.ID, err)
	}

	return nil
}

func (c *platformDataflowComponentImpl) GetJob(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error) {
	wf, err := c.workflowStore.FindByTaskID(ctx, req.ArgoTaskID)
	if err != nil {
		return nil, fmt.Errorf("failed to find dataflow workflow by task_id %s: %w", req.ArgoTaskID, err)
	}

	_, err = checkOwnerOrOrgMemberPermission(ctx, c.userSvcClient, c.rebac, req.Username, req.NSUUID)
	if err != nil {
		return nil, err
	}

	priorities, err := c.workflowStore.PrioritiesByIDs(ctx, []int64{wf.ID})
	if err != nil {
		return nil, fmt.Errorf("failed to get dataflow job priority: %w", err)
	}
	priority := priorities[wf.ID]
	var priorityTierID int64
	if priority > 0 {
		tiers, err := c.priorityStore.ListByCluster(ctx, wf.ClusterID)
		if err != nil {
			return nil, fmt.Errorf("failed to get dataflow job priority tier: %w", err)
		}
		for _, tier := range tiers {
			if tier.PriorityValue == priority {
				priorityTierID = tier.ID
				break
			}
		}
	}

	resp := &types.DataflowArgoJobResp{
		ID:             wf.ID,
		ArgoTaskID:     wf.TaskId,
		JobID:          wf.TaskId,
		JobName:        wf.TaskName,
		Status:         string(wf.Status),
		Message:        wf.Reason,
		CreatedAt:      wf.SubmitTime.Unix(),
		DagTasks:       wf.DagTasks,
		DeleteAt:       wf.DeletedAt.Unix(),
		Priority:       priority,
		PriorityTierID: priorityTierID,
	}
	return resp, nil
}

func (c *platformDataflowComponentImpl) CheckUserPermission(ctx context.Context, req types.DataflowLogReq) (bool, error) {
	wf, err := c.workflowStore.FindByTaskID(ctx, req.TaskId)
	if err != nil {
		return false, fmt.Errorf("failed to find dataflow workflow by task_id %s error: %w", req.TaskId, err)
	}

	_, err = checkOwnerOrOrgMemberPermission(ctx, c.userSvcClient, c.rebac, req.CurrentUser, wf.UserUUID)
	if err != nil {
		return false, err
	}

	return true, nil
}

func (c *platformDataflowComponentImpl) ReadJobLogsNonStream(ctx context.Context, req types.DataflowLogReq) (string, error) {
	wf, err := c.workflowStore.FindByTaskID(ctx, req.TaskId)
	if err != nil {
		return "", fmt.Errorf("failed to find dataflow workflow by task_id %s error: %w", req.TaskId, err)
	}

	logReq := types.WorkflowLogReq{
		Since:      req.Since,
		SubmitTime: wf.SubmitTime,
	}

	labels := map[string]string{
		types.DFArgoTaskIDKey: req.TaskId,
	}
	if len(req.DagTaskId) > 0 {
		labels[types.DFLabelDagTaskIDKey] = req.DagTaskId
	}

	lokiResp, err := c.deployer.GetWorkflowLogsNonStream(ctx, logReq, labels)
	if err != nil {
		return "", fmt.Errorf("failed to read dataflow job logs, error:%w", err)
	}

	return c.formatLogs(lokiResp), nil
}

func (c *platformDataflowComponentImpl) ReadJobLogsInStream(ctx context.Context, req types.DataflowLogReq) (*deploy.MultiLogReader, error) {
	wf, err := c.workflowStore.FindByTaskID(ctx, req.TaskId)
	if err != nil {
		return nil, fmt.Errorf("fail to find dataflow workflow by task_id %s error: %w", req.TaskId, err)
	}

	logReq := types.WorkflowLogReq{
		CurrentUser: req.CurrentUser,
		Since:       req.Since,
		PodName:     req.TaskId,
		SubmitTime:  wf.SubmitTime,
	}

	labels := map[string]string{
		types.DFArgoTaskIDKey: req.TaskId,
	}
	if len(req.DagTaskId) > 0 {
		labels[types.DFLabelDagTaskIDKey] = req.DagTaskId
	}

	return c.deployer.GetWorkflowLogsInStream(ctx, logReq, labels)
}

func (c *platformDataflowComponentImpl) formatLogs(lokiLog *loki.LokiQueryResponse) string {
	var bulkLog strings.Builder
	for _, item := range lokiLog.Data.Result {
		for _, valuePair := range item.Values {
			for _, log := range strings.Split(valuePair[1], "\n") {
				if log == "" {
					continue
				}
				bulkLog.WriteString(log)
				bulkLog.WriteString(c.config.LogCollector.LineSeparator)
			}
		}
	}
	return strings.TrimSuffix(bulkLog.String(), c.config.LogCollector.LineSeparator)
}
