package executors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	deploybuilder "opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/deploy/common"
	bldmq "opencsg.com/csghub-server/builder/mq"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	runnerTypes "opencsg.com/csghub-server/runner/types"
)

type KServiceExecutor interface {
	updateDeployStatus(ctx context.Context, event *types.ServiceEvent) error
}

type kserviceExecutorImpl struct {
	cfg                   *config.Config
	deployTaskStore       database.DeployTaskStore
	namespaceStore        database.NamespaceStore
	userStore             database.UserStore
	orgStore              database.OrgStore
	memberStore           database.MemberStore
	orchestratorStore     database.AgentOrchestratorStore
	notificationSvcClient rpc.NotificationSvcClient
	sandboxLookup         func(context.Context, string, string) (*runnerTypes.SandboxDetail, error)
	// sandboxV2Status reads a Sandbox V2 workload's live status; nil skips the
	// event ordering check (CE has no Sandbox V2).
	sandboxV2Status sandboxV2StatusLookup
}

// sandboxV2StatusLookup returns a sandbox's live deploy status and whether it exists.
type sandboxV2StatusLookup func(ctx context.Context, clusterID, name string) (status int, exists bool, err error)

var _ KServiceExecutor = (*kserviceExecutorImpl)(nil)
var _ WebHookExecutor = (*kserviceExecutorImpl)(nil)

func NewKServiceExecutor(config *config.Config) (KServiceExecutor, error) {
	notificationSvcClient := rpc.NewNotificationSvcHttpClient(fmt.Sprintf("%s:%d", config.Notification.Host, config.Notification.Port), rpc.AuthWithApiKey(config.APIToken))
	executor := &kserviceExecutorImpl{
		cfg:                   config,
		deployTaskStore:       database.NewDeployTaskStore(),
		namespaceStore:        database.NewNamespaceStore(),
		userStore:             database.NewUserStore(),
		orgStore:              database.NewOrgStore(config.IsHierarchicalOrganization(), nil),
		memberStore:           database.NewMemberStore(),
		orchestratorStore:     database.NewAgentOrchestratorStore(),
		notificationSvcClient: notificationSvcClient,
		sandboxLookup: func(ctx context.Context, clusterID, name string) (*runnerTypes.SandboxDetail, error) {
			return deploybuilder.NewDeployer().GetSandbox(ctx, clusterID, name)
		},
		sandboxV2Status: newSandboxV2StatusLookup(),
	}
	// register the kservice executor for webhook callback func ProcessEvent
	err := RegisterWebHookExecutor(types.RunnerServiceCreate, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register kservice create executor: %w", err)
	}
	err = RegisterWebHookExecutor(types.RunnerServiceChange, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register kservice update executor: %w", err)
	}
	err = RegisterWebHookExecutor(types.RunnerServiceStop, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register kservice stop executor: %w", err)
	}
	return executor, nil
}

func (k *kserviceExecutorImpl) ProcessEvent(ctx context.Context, event *types.WebHookRecvEvent) error {
	slog.Info("deploy_event_received", slog.Any("event", event))

	kserviceEvent := &types.ServiceEvent{}

	err := json.Unmarshal(event.Data, kserviceEvent)
	if err != nil {
		return fmt.Errorf("failed to unmarshal webhook kservice event error: %w", err)
	}

	err = k.updateDeployStatus(ctx, kserviceEvent)
	if err != nil {
		return fmt.Errorf("failed to update deploy status in webhook error: %w", err)
	}

	return nil
}

func (k *kserviceExecutorImpl) updateDeployStatus(ctx context.Context, event *types.ServiceEvent) error {
	deployTask, err := k.deployTaskStore.GetDeployTask(ctx, event.TaskID)
	if err != nil {
		return fmt.Errorf("failed to get deploy task by task id %d in webhook error: %w", event.TaskID, err)
	}

	lastTask, err := k.deployTaskStore.GetLastTaskByType(ctx, deployTask.DeployID, deployTask.TaskType)
	if err != nil {
		return fmt.Errorf("failed to get last deploy task by deploy id %d in webhook error: %w", deployTask.DeployID, err)
	}

	if lastTask.ID != deployTask.ID {
		slog.Warn("skip update deploy status as last task is not current task in webhook",
			slog.Any("event", event),
			slog.Int64("last_task_id", lastTask.ID),
			slog.Any("current_task_id", deployTask.ID),
		)
		return nil
	}

	deploy, err := k.deployTaskStore.GetDeployBySvcName(ctx, event.ServiceName)
	if errors.Is(err, sql.ErrNoRows) {
		slog.Warn("skip update deploy status as no deploy found by svc name in webhook",
			slog.Any("event", event))
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to get deploy by service name %s in webhook", event.ServiceName)
	}

	if deploy.Status == common.Stopped && event.Status == common.DeployFailed {
		slog.Warn("do not allow update deploy which has been stopped to failed in webhook", slog.Any("event", event))
		return nil
	}

	if deploy.Status == common.Deleted {
		slog.Warn("do not allow update deploy which has been deleted in webhook", slog.Any("event", event))
		return nil
	}

	if live, stale := k.staleSandboxV2Event(ctx, deploy, event); stale {
		slog.Warn("skip stale sandbox v2 webhook event: live sandbox status differs",
			slog.Any("event", event), slog.Int("read_status", deploy.Status), slog.Int("live_status", live))
		return nil
	}

	oldStatus := deploy.Status
	deploy.Status = event.Status
	deploy.StatusUpdateAt = time.Now()
	deploy.Message = event.Message
	deploy.Reason = event.Reason
	deploy.Endpoint = event.Endpoint
	if len(event.ClusterNode) > 0 {
		if deploy.Type == types.InferenceType {
			// Append for inference type, dedup
			if !slices.Contains(strings.Split(deploy.ClusterNode, ","), event.ClusterNode) {
				if len(deploy.ClusterNode) > 0 {
					deploy.ClusterNode += ","
				}
				deploy.ClusterNode += event.ClusterNode
			}
		} else {
			// Overwrite for other deploy types
			deploy.ClusterNode = event.ClusterNode
		}
	}
	if len(event.QueueName) > 0 {
		deploy.QueueName = event.QueueName
	}
	if len(event.Instances) > 0 {
		deploy.Instances = event.Instances
	}
	if event.Status == common.Stopped {
		deploy.Instances = []types.Instance{}
	}

	if event.Status == common.Sleeping {
		// Record the allocation transition before persisting Sleeping. If this
		// fails, leaving the previous deploy status intact keeps the webhook
		// retry actionable. Recording is idempotent, so it is safe to repeat if
		// the subsequent deploy update fails. Non-orchestrated deploys have no
		// allocation and are ignored by the store.
		if err := k.orchestratorStore.RecordAllocationSuspended(ctx, types.AgentAllocationRuntime{DeployID: deploy.ID}); err != nil {
			return fmt.Errorf("failed to record allocation suspension for deploy %d in webhook error: %w", deploy.ID, err)
		}
	}
	if event.Status == common.Stopped && event.Message == "sandbox deleted" && strings.HasPrefix(event.ServiceName, types.AgentOrchestratedRuntimeResourcePrefix) {
		skip, err := k.reconcileDeletedSandbox(ctx, deploy)
		if err != nil {
			return err
		}
		if skip {
			return nil
		}
	}

	// CAS on the status observed when the record was loaded. Another writer
	// (deployer delete, reconcile, a newer webhook event) may have advanced the
	// row while this event was in flight. Losing the race means this event is
	// stale: dropping it keeps Deleted(27) an absorb state (a late Stopped
	// event can no longer overwrite it) and prevents status regressions. The
	// column-scoped write also never clobbers fields owned by other flows.
	applied, err := k.deployTaskStore.UpdateDeployStatusCAS(ctx, deploy, oldStatus)
	if err != nil {
		return fmt.Errorf("failed to update deploy %s status %d in webhook error: %w", event.ServiceName, event.Status, err)
	}
	if !applied {
		slog.Warn("skip stale webhook event: deploy status changed since it was read",
			slog.Any("event", event),
			slog.Int("read_status", oldStatus),
		)
		return nil
	}

	if (event.Status == common.Running || event.Status == common.Sleeping) && oldStatus != common.Running && oldStatus != common.Sleeping {
		go k.handleDeployRunning(ctx, event.TaskID, deploy)
	}

	if event.Status == common.Stopped && oldStatus != common.Stopped {
		go k.handleDeployStopped(ctx, deploy.ID)
	}

	if event.Status == common.Deleted && oldStatus != common.Deleted {
		go k.handleDeployDeleted(ctx, deploy.ID)
	}

	return nil
}

func (k *kserviceExecutorImpl) handleDeployRunning(parentCtx context.Context, sourceDeployTaskID int64, deploy *database.Deploy) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 30*time.Second)
	defer cancel()

	if err := k.sendNotification(ctx, deploy); err != nil {
		slog.Error("failed to send notification", slog.Any("err", err))
	}

	// Run the deploy running callback first so upstream sync never blocks
	// or interferes with the core deploy lifecycle.
	if deploybuilder.DeployRunningCallback != nil {
		if err := deploybuilder.DeployRunningCallback(ctx, deploy, sourceDeployTaskID); err != nil {
			slog.Error("failed to execute deploy running callback", slog.Any("deploy_id", deploy.ID), slog.Any("source_task_id", sourceDeployTaskID), slog.Any("err", err))
		}
	}

	// Only serverless and inference deploys serve LLM traffic; other deploy
	// types (spaces, finetunes, evaluations, notebooks) are not synced.
	if types.DeployTypeSyncsUpstream(deploy.Type) {
		k.syncDeployUpstream(ctx, deploy.ID)
	}
}

// syncDeployUpstream loads the deploy with relations, builds the upstream
// info, resolves the owner type, and publishes a running-sync event. It is
// best-effort: errors are logged but never returned.
func (k *kserviceExecutorImpl) syncDeployUpstream(ctx context.Context, deployID int64) {
	fullDeploy, err := k.deployTaskStore.GetDeployByIDWithRelations(ctx, deployID)
	if err != nil {
		slog.Error("failed to load deploy with relations for upstream sync", slog.Any("deploy_id", deployID), slog.Any("err", err))
		return
	}
	if fullDeploy == nil {
		slog.Warn("deploy not found when loading relations for upstream sync", slog.Any("deploy_id", deployID))
		return
	}

	info := deploybuilder.BuildDeployUpstreamInfoWithDeploy(ctx, fullDeploy, k.namespaceStore)
	if info == nil {
		slog.Warn("deploy has no repository, skipping upstream sync", slog.Any("deploy_id", deployID))
		return
	}
	deploybuilder.PublishDeployUpstreamSyncEvent(ctx, bldmq.DeployUpstreamSyncRunningSubject, deployID, info)
}

func (k *kserviceExecutorImpl) handleDeployStopped(parentCtx context.Context, deployID int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 10*time.Second)
	defer cancel()

	deploybuilder.PublishDeployUpstreamSyncEvent(ctx, bldmq.DeployUpstreamSyncStopSubject, deployID, nil)
}

func (k *kserviceExecutorImpl) handleDeployDeleted(parentCtx context.Context, deployID int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 10*time.Second)
	defer cancel()

	deploybuilder.PublishDeployUpstreamSyncEvent(ctx, bldmq.DeployUpstreamSyncDeleteSubject, deployID, nil)
}

func (k *kserviceExecutorImpl) resolveNotificationRecipient(ctx context.Context, deploy *database.Deploy) (string, error) {
	if deploy == nil {
		return "", nil
	}

	var user *database.User
	if deploy.User != nil && strings.TrimSpace(deploy.User.UUID) != "" {
		user = deploy.User
	} else {
		if deploy.UserID <= 0 {
			return "", nil
		}
		if k.userStore == nil {
			return "", fmt.Errorf("user store is required to resolve deploy trigger user %d", deploy.UserID)
		}
		found, err := k.userStore.FindByID(ctx, deploy.UserID)
		if err != nil {
			if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
				return "", nil
			}
			return "", fmt.Errorf("failed to find deploy trigger user %d: %w", deploy.UserID, err)
		}
		user = &found
	}

	recipientUUID := strings.TrimSpace(user.UUID)
	if recipientUUID == "" || !user.DeletedAt.IsZero() || user.LoginFrozen || user.AccountStatus == types.AccountStatusBanned {
		return "", nil
	}

	allowed, err := k.verifyDeployOwnerAccess(ctx, deploy, user)
	if err != nil {
		return "", err
	}
	if !allowed {
		return "", nil
	}

	return recipientUUID, nil
}

func (k *kserviceExecutorImpl) verifyDeployOwnerAccess(ctx context.Context, deploy *database.Deploy, triggerUser *database.User) (bool, error) {
	if k.namespaceStore == nil {
		return true, nil
	}

	ns, skipCheck, err := k.resolveDeployOwnerNamespace(ctx, deploy, triggerUser)
	if err != nil {
		return false, err
	}
	if skipCheck {
		return true, nil
	}
	if ns == nil {
		return false, nil
	}
	if ns.NamespaceType != database.OrgNamespace {
		return true, nil
	}
	if k.orgStore == nil || k.memberStore == nil {
		return false, fmt.Errorf("organization and member stores are required to verify org deploy recipient")
	}

	org, err := k.orgStore.FindByNamespaceID(ctx, ns.ID)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("failed to find deploy organization for namespace %d: %w", ns.ID, err)
	}
	if org == nil {
		return false, nil
	}

	active, err := k.memberStore.IsActiveMemberByUserUUID(ctx, org.ID, strings.TrimSpace(triggerUser.UUID))
	if err != nil {
		return false, fmt.Errorf("failed to verify deploy recipient membership for org %d: %w", org.ID, err)
	}
	return active, nil
}

// resolveDeployOwnerNamespace distinguishes deploy records whose UserUUID stores
// the trigger user's own UUID (e.g. legacy SaaS personal sandboxes, personal
// notebooks/models) from records whose UserUUID stores a namespace UUID.
func (k *kserviceExecutorImpl) resolveDeployOwnerNamespace(ctx context.Context, deploy *database.Deploy, triggerUser *database.User) (*database.Namespace, bool, error) {
	recipientUUID := strings.TrimSpace(triggerUser.UUID)
	username := strings.TrimSpace(triggerUser.Username)
	nsUUID := strings.TrimSpace(deploy.UserUUID)
	ownerNS := strings.TrimSpace(deploy.OwnerNamespace)

	if nsUUID != "" && nsUUID != recipientUUID {
		ns, err := k.namespaceStore.FindByUUID(ctx, nsUUID)
		if err != nil {
			if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("failed to find deploy namespace %s: %w", nsUUID, err)
		}
		return &ns, false, nil
	}

	if ownerNS == "" || (username != "" && ownerNS == username) {
		return nil, true, nil
	}

	ns, err := k.namespaceStore.FindByPath(ctx, ownerNS)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to find deploy owner namespace %s: %w", ownerNS, err)
	}
	return &ns, false, nil
}

func (k *kserviceExecutorImpl) sendNotification(ctx context.Context, deploy *database.Deploy) error {
	recipientUUID, err := k.resolveNotificationRecipient(ctx, deploy)
	if err != nil {
		return err
	}
	if recipientUUID == "" {
		slog.WarnContext(ctx, "skip deploy notification: no active trigger user",
			slog.Int64("deploy_id", deploy.ID),
			slog.Int64("user_id", deploy.UserID))
		return nil
	}

	payload, url := buildDeployNotification(deploy)

	msg := types.NotificationMessage{
		MsgUUID:          uuid.New().String(),
		UserUUIDs:        []string{recipientUUID},
		NotificationType: types.NotificationDeploymentManagement,
		ClickActionURL:   url,
		Template:         string(types.MessageScenarioDeployment),
		Payload:          payload,
	}
	msgBytes, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("failed to marshal message, err: %w", err)
	}
	notificationMsg := types.MessageRequest{
		Scenario:   types.MessageScenarioDeployment,
		Parameters: string(msgBytes),
		Priority:   types.MessagePriorityHigh,
	}

	var sendErr error
	retryCount := max(k.cfg.Notification.NotificationRetryCount, 1)
	for i := range retryCount {
		if sendErr = k.notificationSvcClient.Send(ctx, &notificationMsg); sendErr == nil {
			break
		}
		if i < retryCount-1 {
			slog.Warn("failed to send notification, retrying", "notification_msg", notificationMsg, "attempt", i+1, "error", sendErr.Error())
		}
	}

	if sendErr != nil {
		return fmt.Errorf("failed to send notification after %d attempts, err: %w", retryCount, sendErr)
	}

	return nil
}

func buildDeployNotification(deploy *database.Deploy) (payload map[string]any, url string) {
	payload = map[string]any{
		"deploy_name": deploy.DeployName,
		"deploy_id":   deploy.ID,
		"git_path":    deploy.GitPath,
	}

	switch deploy.Type {
	case types.SpaceType:
		payload["deploy_type"] = "space"
		url = fmt.Sprintf("/spaces/%s", deploy.GitPath)
	case types.InferenceType:
		payload["deploy_type"] = "inference"
		url = fmt.Sprintf("/endpoints/%s/%d", deploy.GitPath, deploy.ID)
	case types.FinetuneType:
		payload["deploy_type"] = "finetune"
		url = fmt.Sprintf("/finetune/%s/%s/%d", deploy.GitPath, deploy.DeployName, deploy.ID)
	case types.EvaluationType:
		payload["deploy_type"] = "evaluation"
		url = ""
	case types.ServerlessType:
		payload["deploy_type"] = "serverless"
		url = ""
	default:
		payload = map[string]any{}
		url = ""
	}
	return
}
