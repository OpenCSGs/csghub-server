package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	rtypes "opencsg.com/csghub-server/runner/types"
	"opencsg.com/csghub-server/runner/utils"

	"opencsg.com/csghub-server/component/reporter"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	versioned "github.com/argoproj/argo-workflows/v3/pkg/client/clientset/versioned"
	argoclient "github.com/argoproj/argo-workflows/v3/pkg/client/clientset/versioned/typed/workflow/v1alpha1"
	"github.com/argoproj/argo-workflows/v3/pkg/client/informers/externalversions"
	internalinterfaces "github.com/argoproj/argo-workflows/v3/pkg/client/informers/externalversions/internalinterfaces"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/builder/event"
	"opencsg.com/csghub-server/builder/redis"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/runner/common"
	sched "opencsg.com/csghub-server/runner/component/kube_scheduler"
)

const (
	// finetuneWorkspaceVolume is the volume that mounts the user's shared
	// finetune PVC into every staged finetune template.
	finetuneWorkspaceVolume = "workspace"
	// finetuneWorkspaceMountPath is where finetuneWorkspaceVolume is mounted.
	finetuneWorkspaceMountPath = "/workspace"
	// finetuneCleanupTemplate is the OnExit template that releases the task
	// directory on the shared PVC.
	finetuneCleanupTemplate = "finetune-cleanup"
	// finetuneWorkDirEnv holds the task directory finetuneCleanupTemplate removes.
	finetuneWorkDirEnv = "FINETUNE_WORK_DIR"
)

type workFlowComponentImpl struct {
	config      *config.Config
	wf          database.ArgoWorkFlowStore
	clusterPool cluster.Pool
	eventPub    *event.EventPublisher
	redisLocker *redis.DistributedLocker
	logReporter reporter.LogCollector
}

type WorkFlowComponent interface {
	// Create workflow
	CreateWorkflow(ctx context.Context, req types.ArgoWorkFlowReq) (*database.ArgoWorkflow, error)
	// Update workflow
	UpdateWorkflow(ctx context.Context, update *v1alpha1.Workflow, cluster *cluster.Cluster) (*database.ArgoWorkflow, error)
	// find workflow by user name
	FindWorkFlows(ctx context.Context, username string, taskType types.TaskType, per, page int) ([]database.ArgoWorkflow, int, error)
	// generate workflow templates
	DeleteWorkflow(ctx context.Context, req *types.ArgoWorkFlowDeleteReq) error
	GetWorkflow(ctx context.Context, id int64, username string) (*database.ArgoWorkflow, error)
	DeleteWorkflowInargo(ctx context.Context, delete *v1alpha1.Workflow) error
	FindWorkFlowById(ctx context.Context, id int64) (database.ArgoWorkflow, error)
	RunInformer(config *config.Config)
}

func NewWorkFlowComponent(config *config.Config, clusterPool cluster.Pool, logReporter reporter.LogCollector) WorkFlowComponent {
	wf := database.NewArgoWorkFlowStore()
	wc := &workFlowComponentImpl{
		config:      config,
		wf:          wf,
		clusterPool: clusterPool,
		eventPub:    &event.DefaultEventPublisher,
		redisLocker: redis.InitDistributedLocker(config),
		logReporter: logReporter,
	}
	return wc
}

// Create workflow
// ErrWorkflowNotRetryable reports a submission retry whose task id already has
// a workflow row that is no longer pending or running.
var ErrWorkflowNotRetryable = errors.New("workflow is not pending or running and cannot be retried")

func workflowRetryable(status v1alpha1.WorkflowPhase) bool {
	return status == v1alpha1.WorkflowPending || status == v1alpha1.WorkflowRunning
}

// definiteArgoCreateFailure reports whether an Argo create error proves the
// object was not created (a 4xx status other than a timeout or a rate limit).
// Network errors, deadline errors and 5xx statuses are unknown: the API server
// may still create the object.
func definiteArgoCreateFailure(err error) bool {
	var status interface{ Status() v1.Status }
	if errors.As(err, &status) {
		code := status.Status().Code
		return code >= 400 && code < 500 && code != 408 && code != 429
	}
	return false
}

func (wc *workFlowComponentImpl) CreateWorkflow(ctx context.Context, req types.ArgoWorkFlowReq) (*database.ArgoWorkflow, error) {
	// create workflow in db
	namespace := wc.config.Cluster.SpaceNamespace
	if req.ShareMode {
		namespace = wc.config.Cluster.ResourceQuotaNamespace
	}
	cluster, err := wc.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster by id: %v", err)
	}
	clusterId := cluster.ID
	argowf := &database.ArgoWorkflow{
		Username:       req.Username,
		UserUUID:       req.UserUUID,
		TaskName:       req.TaskName,
		TaskId:         req.TaskId,
		TaskType:       req.TaskType,
		RepoIds:        req.RepoIds,
		TaskDesc:       req.TaskDesc,
		Image:          req.Image,
		Datasets:       req.Datasets,
		ResourceId:     req.ResourceId,
		ResourceName:   req.ResourceName,
		ClusterID:      clusterId,
		RepoType:       req.RepoType,
		Namespace:      namespace,
		Status:         v1alpha1.WorkflowPhase(v1alpha1.NodePending),
		StatusUpdateAt: time.Now().UTC(),

		RepoRevisions:    req.RepoRevisions,
		DatasetRevisions: req.DatasetRevisions,
		FrameworkConfig:  req.FrameworkConfig,
		Hardware:         req.Hardware,
	}
	if req.TaskType == types.TaskTypeFinetune {
		argowf.ResultURL = req.Username + "/" + req.FinetunedModelName
	}
	// create workflow in argo
	pvcName := ""
	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 && cluster.StorageClass != "" {
		pvcName = utils.SafeName(req.UserUUID)
		if pvcName == "" {
			pvcName = utils.SafeName(req.Username)
		}
		if err := wc.ensureWorkflowPVC(ctx, cluster, namespace, pvcName, req); err != nil {
			return nil, fmt.Errorf("failed to prepare finetune workflow storage: %w", err)
		}
	}
	awf, err := generateWorkflow(req, wc.config, pvcName)
	if err != nil {
		return nil, fmt.Errorf("failed to generate workflow: %v", err)
	}
	wc.setLabels(argowf, awf)
	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 && pvcName != "" {
		argowf.DagTasks = finetuneStageStatusesJSON(awf)
	} else if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 {
		slog.WarnContext(ctx, "falling back to legacy finetune workflow because shared storage is unavailable",
			slog.String("cluster_id", clusterId), slog.String("task_id", req.TaskId))
	}
	slog.InfoContext(ctx, "create workflow in runner",
		slog.String("namespace", namespace),
		slog.String("workflow_name", awf.Name),
		slog.String("task_id", argowf.TaskId),
		slog.String("result-url", argowf.ResultURL),
		slog.Any("task-type", argowf.TaskType))
	// Persist the record before creating the Argo object. The record is kept on
	// every failure and reconciled by task id: a failed create may still have
	// been applied, and another request of the same task id can share the row,
	// so deleting it here could orphan a job that is running and would also
	// make that task id unusable for later attempts. An existing row (a retry)
	// must still be pending or running.
	wf, err := wc.wf.CreateWorkFlow(ctx, *argowf)
	if err != nil {
		return nil, fmt.Errorf("failed to record workflow %s in db, error: %w", req.TaskId, err)
	}
	if !workflowRetryable(wf.Status) {
		return nil, ErrWorkflowNotRetryable
	}
	// The server resolves the priority tier into Priority before submission;
	// the runner only applies that value and keeps PriorityTierID unused.
	argowf.Priority = req.Priority
	awf.Spec.Priority = ptr.To(req.Priority)
	if req.Priority > 0 {
		applyJobPriority(awf, wc.config, req.Priority)
	} else {
		awf.Spec.Synchronization = nil
	}
	wf.Priority = req.Priority
	if _, err := cluster.ArgoClient.ArgoprojV1alpha1().Workflows(namespace).Create(ctx, awf, v1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("failed to create workflow in argo: %v", err)
	}

	wc.addKServiceWithEvent(ctx, types.RunnerWorkflowCreate, argowf)
	wc.logReporter.Report(types.LogEntry{
		Message:  "succeeded create ksvc",
		Stage:    types.StageDeploy,
		Step:     types.StepDeployRunning,
		DeployID: req.TaskId,
		Labels: map[string]string{
			types.LogLabelTypeKey:       types.LogLabelDeploy,
			types.StreamKeyDeployTypeID: req.TaskId,
			types.StreamKeyDeployType:   string(req.TaskType),
		},
	})
	return wf, nil
}

func (wc *workFlowComponentImpl) ensureWorkflowPVC(
	ctx context.Context,
	cluster *cluster.Cluster,
	namespace string,
	pvcName string,
	req types.ArgoWorkFlowReq,
) error {
	if pvcName == "" {
		return errors.New("workflow PVC name is empty")
	}
	_, err := cluster.Client.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, pvcName, v1.GetOptions{})
	if err == nil {
		return nil
	}
	if !k8serrors.IsNotFound(err) {
		return fmt.Errorf("get PVC %s: %w", pvcName, err)
	}

	storageSize := "50Gi"
	for _, template := range req.Templates {
		if template.Name == "finetune-train" && template.HardWare.EphemeralStorage != "" {
			storageSize = template.HardWare.EphemeralStorage
			break
		}
	}
	storage, err := resource.ParseQuantity(storageSize)
	if err != nil {
		return fmt.Errorf("parse PVC size %s: %w", storageSize, err)
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: v1.ObjectMeta{Name: pvcName, Namespace: namespace},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: storage},
			},
			StorageClassName: &cluster.StorageClass,
		},
	}
	_, err = cluster.Client.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, v1.CreateOptions{})
	if k8serrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

func (wc *workFlowComponentImpl) DeleteWorkflow(ctx context.Context, req *types.ArgoWorkFlowDeleteReq) error {
	cls, err := wc.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return fmt.Errorf("failed to get cluster by id: %v", err)
	}
	wfClient := cls.ArgoClient.ArgoprojV1alpha1().Workflows(req.Namespace)
	awf, err := wfClient.Get(ctx, req.TaskID, v1.GetOptions{})
	if err != nil {
		if !k8serrors.IsNotFound(err) {
			slog.WarnContext(ctx, "failed to read argo workflow before deleting it",
				slog.Any("error", err), slog.String("task_id", req.TaskID))
		}
		return deleteWorkflowInArgo(ctx, wfClient, req.TaskID)
	}
	if isStoppingForExitCleanup(awf) {
		// An earlier cancel already asked argo to stop; deleting the workflow
		// now would abort the cleanup node that is still releasing the storage.
		// This is decided before any evidence about what the workflow wrote, so
		// that a repeated cancel cannot interrupt a cleanup that is under way.
		slog.InfoContext(ctx, "argo workflow is already stopping for storage cleanup",
			slog.String("task_id", req.TaskID))
		return nil
	}
	if !wc.hasPendingExitCleanup(ctx, cls, req.Namespace, awf) {
		return deleteWorkflowInArgo(ctx, wfClient, req.TaskID)
	}
	// Deleting or terminating the workflow skips spec.onExit, leaving the task
	// directory behind on the shared PVC. "Stop" tears the running nodes down
	// but still runs finetune-cleanup, and the workflow itself is reclaimed by
	// its TTLStrategy once that cleanup finishes.
	if err := stopWorkflowInArgo(ctx, wfClient, req.TaskID); err != nil {
		slog.WarnContext(ctx, "failed to stop argo workflow for storage cleanup, deleting it instead",
			slog.Any("error", err), slog.String("task_id", req.TaskID))
		return deleteWorkflowInArgo(ctx, wfClient, req.TaskID)
	}
	slog.InfoContext(ctx, "stopped argo workflow so that finetune cleanup can release its storage",
		slog.String("task_id", req.TaskID))
	return nil
}

func deleteWorkflowInArgo(ctx context.Context, wfClient argoclient.WorkflowInterface, taskID string) error {
	err := wfClient.Delete(ctx, taskID, v1.DeleteOptions{})
	if err != nil && !k8serrors.IsNotFound(err) {
		slog.WarnContext(ctx, "Error deleting argo workflow", slog.Any("error", err))
		return err
	}
	return nil
}

func stopWorkflowInArgo(ctx context.Context, wfClient argoclient.WorkflowInterface, taskID string) error {
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{
			"shutdown": string(v1alpha1.ShutdownStrategyStop),
		},
	})
	if err != nil {
		return fmt.Errorf("marshal shutdown patch: %w", err)
	}
	if _, err := wfClient.Patch(ctx, taskID, k8stypes.MergePatchType, patch, v1.PatchOptions{}); err != nil {
		return fmt.Errorf("patch workflow shutdown: %w", err)
	}
	return nil
}

// hasPendingExitCleanup reports whether the workflow still owes a
// finetune-cleanup run against the user's shared PVC. Only staged v2 finetune
// workflows keep data outside the pod, so every other workflow (evaluation,
// dataflow, legacy-fallback finetune) can be deleted right away.
//
// The decision deliberately reads spec, never status. Argo creates the pod
// before it persists the node that describes it (executeContainer builds the
// node in memory, createWorkflowPod calls the API server, and operate only
// persists the status when it returns), and the controller may create a pod at
// any point between this read and the delete that follows. Node status
// therefore cannot prove that the task directory is absent, and a workflow that
// merely could have written one is stopped so that the idempotent cleanup
// decides.
func (wc *workFlowComponentImpl) hasPendingExitCleanup(
	ctx context.Context,
	cls *cluster.Cluster,
	namespace string,
	awf *v1alpha1.Workflow,
) bool {
	if awf.Spec.OnExit != finetuneCleanupTemplate {
		return false
	}
	if _, finished := types.WorkFlowFinished[awf.Status.Phase]; finished {
		// argo already ran the exit handler for a finished workflow.
		return false
	}
	if finetuneWorkDir(awf) == "" {
		return false
	}
	pvcName := finetuneWorkspacePVCName(awf)
	if pvcName == "" {
		return false
	}
	_, err := cls.Client.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, pvcName, v1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		// The user has no shared PVC any more, nothing is left to release.
		return false
	}
	if err != nil {
		// Cleanup is idempotent, so prefer running it over leaking the task
		// directory when the PVC state cannot be confirmed.
		slog.WarnContext(ctx, "failed to check finetune workflow PVC before cleanup",
			slog.Any("error", err), slog.String("pvc", pvcName), slog.String("task_id", awf.Name))
	}
	return true
}

// finetuneWorkDir returns the task directory finetuneCleanupTemplate would
// remove, or an empty string when the workflow does not declare a directory
// that belongs to this task alone.
func finetuneWorkDir(awf *v1alpha1.Workflow) string {
	for _, template := range awf.Spec.Templates {
		if template.Name != finetuneCleanupTemplate || template.Container == nil {
			continue
		}
		for _, env := range template.Container.Env {
			if env.Name != finetuneWorkDirEnv {
				continue
			}
			workDir := path.Clean(strings.TrimSpace(env.Value))
			// Never stop a workflow to clean the shared mount root or a
			// directory owned by another task.
			if !strings.HasPrefix(workDir, finetuneWorkspaceMountPath+"/") || path.Base(workDir) != awf.Name {
				return ""
			}
			return workDir
		}
	}
	return ""
}

func finetuneWorkspacePVCName(awf *v1alpha1.Workflow) string {
	for _, volume := range awf.Spec.Volumes {
		if volume.Name == finetuneWorkspaceVolume && volume.PersistentVolumeClaim != nil {
			return volume.PersistentVolumeClaim.ClaimName
		}
	}
	return ""
}

// isStoppingForExitCleanup reports whether an earlier cancel already asked argo
// to stop this workflow so that finetune-cleanup can release its storage. Argo
// keeps the workflow out of a finished phase until the exit handler completes,
// so a workflow that is still running under ShutdownStrategyStop owes a cleanup
// that must not be aborted.
func isStoppingForExitCleanup(awf *v1alpha1.Workflow) bool {
	if awf.Spec.OnExit != finetuneCleanupTemplate || awf.Spec.Shutdown != v1alpha1.ShutdownStrategyStop {
		return false
	}
	_, finished := types.WorkFlowFinished[awf.Status.Phase]
	return !finished
}

func (wc *workFlowComponentImpl) GetWorkflow(ctx context.Context, id int64, username string) (*database.ArgoWorkflow, error) {
	wf, err := wc.FindWorkFlowById(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get workflow by id: %v", err)
	}
	if wf.Username != username {
		return nil, fmt.Errorf("no permission to get workflow")
	}
	return &wf, nil
}

// Update workflow
func (wc *workFlowComponentImpl) UpdateWorkflow(ctx context.Context, update *v1alpha1.Workflow, cluster *cluster.Cluster) (*database.ArgoWorkflow, error) {
	oldwf, err := wc.wf.FindByTaskID(ctx, update.Name)
	slog.InfoContext(ctx, "get-UpdateWorkflow-from-db", slog.Any("oldwf", oldwf), slog.Any("err", err))
	if errors.Is(err, sql.ErrNoRows) {
		oldwf = wc.getWorkflowFromLabels(ctx, update)
		priority := oldwf.Priority
		wf, err := wc.wf.CreateWorkFlow(ctx, *oldwf)
		if err != nil {
			slog.ErrorContext(ctx, "failed to create workflow in db", slog.Any("error", err))
			return nil, fmt.Errorf("failed to create workflow in db: %v", err)
		}
		wf.Priority = priority
		oldwf = wf
	}
	if err != nil {
		return nil, err
	}

	if oldwf.Status == types.DFCancelled {
		// The task was cancelled by its owner or an admin. Argo keeps reporting
		// node changes while the onExit cleanup runs, but the cancelled status
		// is final and must not be turned back into a failure.
		if _, finished := types.WorkFlowFinished[update.Status.Phase]; finished {
			slog.InfoContext(ctx, "cancelled workflow finished after cleanup",
				slog.String("task_id", oldwf.TaskId), slog.Any("phase", update.Status.Phase),
				slog.String("message", update.Status.Message))
		}
		return oldwf, nil
	}

	lastStatus := oldwf.Status
	oldwf.Reason = update.Status.Message
	if node, ok := update.Status.Nodes[oldwf.TaskId]; ok {
		oldwf.Status = v1alpha1.WorkflowPhase(node.Phase)
		if node.Phase == v1alpha1.NodeRunning {
			oldwf.StartTime = time.Now()
		}
		if _, exists := types.WorkFlowFinished[oldwf.Status]; exists {
			oldwf.EndTime = time.Now()
		}
		if node.Outputs != nil && node.Outputs.Parameters != nil {
			for _, output := range node.Outputs.Parameters {
				if output.Name == "result" && output.Value != nil {
					result := strings.Split(output.Value.String(), ",")
					if len(result) > 0 {
						oldwf.ResultURL = result[0]
					}
					if len(result) > 1 {
						oldwf.DownloadURL = result[1]
					}
					break
				}
			}
		}
		//if oldwf.Status is error, get the log from the pod and save to reason field
		if oldwf.Status == v1alpha1.WorkflowFailed || oldwf.Status == v1alpha1.WorkflowError {
			//podName := fmt.Sprintf("%s-%s", oldwf.TaskId, oldwf.ClusterID)
			logs, err := common.GetPodLog(ctx, cluster.Client, update.Name, update.Namespace, "main")
			if err != nil {
				slog.ErrorContext(ctx, "failed to get pod log", slog.Any("error", err), slog.Any("pod name", update.Name))
			} else {
				if len(logs) > 0 {
					oldwf.Reason = string(logs)
				}
			}
		}
		// get node name of pod
		pod, err := cluster.Client.CoreV1().Pods(update.Namespace).Get(ctx, update.Name, v1.GetOptions{})
		if err != nil {
			slog.WarnContext(ctx, "failed to get pod of workflow", slog.Any("error", err),
				slog.Any("pod name", update.Name), slog.Any("namespace", update.Namespace))
		} else {
			oldwf.ClusterNode = pod.Spec.NodeName
		}
	}
	if oldwf.TaskType == types.TaskTypeFinetune && update.Annotations["WorkflowVersion"] != "" {
		oldwf.DagTasks = finetuneStageStatusesJSON(update)
	}
	oldwf.StatusUpdateAt = time.Now().UTC()
	if update.Spec.Priority != nil {
		oldwf.Priority = *update.Spec.Priority
	}

	slog.InfoContext(ctx, "UpdateWorkflow-report", slog.Any("name", oldwf.TaskId), slog.Any("result-url", oldwf.ResultURL))
	wc.addKServiceWithEvent(ctx, types.RunnerWorkflowChange, oldwf)
	if lastStatus != oldwf.Status {
		wc.reportWorFlowLog(types.WorkflowUpdated.String(), oldwf)
	}
	return wc.wf.UpdateWorkFlow(ctx, *oldwf)
}

// DeleteWorkflowInargo
func (wc *workFlowComponentImpl) DeleteWorkflowInargo(ctx context.Context, delete *v1alpha1.Workflow) error {
	wf, err := wc.wf.FindByTaskID(ctx, delete.Name)
	if err != nil {
		return fmt.Errorf("failed to get workflow by id: %v", err)
	}

	wc.reportWorFlowLog(types.WorkflowDeleted.String(), wf)
	// for deleted case,check if the workflow did not finish
	if wf.Status == v1alpha1.WorkflowPending || wf.Status == v1alpha1.WorkflowRunning {
		wf.Status = v1alpha1.WorkflowFailed
		wf.Reason = "deleted by system, please check if your required resources are sufficient or if your account has enough credit"
		wf.StatusUpdateAt = time.Now().UTC()
		slog.InfoContext(ctx, "DeleteWorkflowInargo-report", slog.Any("name", wf.TaskId), slog.Any("result-url", wf.ResultURL))
		_, err = wc.wf.UpdateWorkFlow(ctx, *wf)
		if err != nil {
			return err
		}
		wc.addKServiceWithEvent(ctx, types.RunnerWorkflowChange, wf)
		return nil
	}
	return nil
}

func (wc *workFlowComponentImpl) FindWorkFlowById(ctx context.Context, id int64) (database.ArgoWorkflow, error) {
	return wc.wf.FindByID(ctx, id)
}

// find workflow by user name
func (wc *workFlowComponentImpl) FindWorkFlows(ctx context.Context, username string, taskType types.TaskType, per, page int) ([]database.ArgoWorkflow, int, error) {
	return wc.wf.FindByUsername(ctx, username, taskType, per, page)
}

// create workflow in argo
func generateWorkflow(req types.ArgoWorkFlowReq, config *config.Config, pvcName string) (*v1alpha1.Workflow, error) {
	applier := sched.NewApplier(req.Scheduler)
	templates := []v1alpha1.Template{}
	for _, v := range req.Templates {
		if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 {
			if pvcName != "" && v.Name == "finetune" {
				continue
			}
			if pvcName == "" && v.Name != "finetune" {
				continue
			}
		}
		deployExt := types.DeployExtend{
			NodeAffinity: req.NodeAffinity,
			Tolerations:  req.Tolerations,
		}
		nodes := req.Nodes
		if req.WorkflowVersion >= 2 && (v.Name == "finetune-download" || v.Name == "finetune-upload" || v.Name == finetuneCleanupTemplate) {
			// Match the multi-node nginx workaround: transfer pods keep tolerations
			// so they can run on tainted clusters, but do not inherit accelerator
			// node affinity or selectors.
			deployExt.NodeAffinity = nil
			nodes = nil
		}
		genRes, err := common.GenerateResources(rtypes.ResourceGeneratorParams{
			Hardware:  v.HardWare,
			Nodes:     nodes,
			DeployExt: deployExt,
			Config:    config,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to generate resources for template %s: %w", v.Name, err)
		}
		resReq, nodeAffinity := genRes.ResourceRequirements, genRes.NodeAffinity
		environments := []corev1.EnvVar{}
		for key, value := range v.Env {
			environments = append(environments, corev1.EnvVar{Name: key, Value: value})
		}
		// S3 credentials are always injected, but set to empty when gateway
		// upload mode is enabled. In gateway mode, upload_files.py uses
		// ACCESS_TOKEN + gateway proxy, so S3_ACCESS_ID/SECRET should not be exposed.
		uploadViaGateway := config.StorageGateway.EnableUploadViaGateway
		s3AccessID := config.S3.AccessKeyID
		s3AccessSecret := config.S3.AccessKeySecret
		if uploadViaGateway {
			s3AccessID = ""
			s3AccessSecret = ""
		}
		environments = append(environments, corev1.EnvVar{Name: "S3_ACCESS_ID", Value: s3AccessID})
		environments = append(environments, corev1.EnvVar{Name: "S3_ACCESS_SECRET", Value: s3AccessSecret})
		environments = append(environments, corev1.EnvVar{Name: "S3_BUCKET", Value: config.Argo.S3PublicBucket})
		environments = append(environments, corev1.EnvVar{Name: "S3_ENDPOINT", Value: config.S3.Endpoint})
		environments = append(environments, corev1.EnvVar{Name: "S3_SSL_ENABLED", Value: strconv.FormatBool(config.S3.EnableSSL)})
		// Storage gateway upload configuration
		// STARHUB_SERVER_PUBLIC_DOMAIN is used by upload_files.py as the gateway URL
		// UPLOAD_VIA_GATEWAY toggles gateway proxy mode for file uploads
		environments = append(environments, corev1.EnvVar{Name: "STARHUB_SERVER_PUBLIC_DOMAIN", Value: config.Model.DownloadEndpoint})
		environments = append(environments, corev1.EnvVar{Name: "UPLOAD_VIA_GATEWAY", Value: strconv.FormatBool(uploadViaGateway)})
		// fix no gpu request case
		if v.HardWare.Gpu.ResourceName == "" || v.HardWare.Gpu.Num == "" {
			environments = append(environments, corev1.EnvVar{Name: "NVIDIA_VISIBLE_DEVICES", Value: "none"})
		}
		if v.HardWare.Npu.ResourceName == "" || v.HardWare.Npu.Num == "" {
			environments = append(environments, corev1.EnvVar{Name: "ASCEND_VISIBLE_DEVICES", Value: "void"})
		}

		if v.HardWare.Gcu.ResourceName == "" || v.HardWare.Gcu.Num == "" {
			environments = append(environments, corev1.EnvVar{Name: "ENFLAME_VISIBLE_DEVICES", Value: "none"})
		}

		if v.HardWare.Dcu.ResourceName == "" || v.HardWare.Dcu.Num == "" {
			environments = append(environments, corev1.EnvVar{Name: "ROCR_VISIBLE_DEVICES", Value: "none"})
		}

		resources := corev1.ResourceRequirements{
			Limits:   resReq,
			Requests: resReq,
		}

		containerImg := v.Image
		// add prefix if image is not full path

		if req.RepoType == string(types.ModelRepo) {
			// choose registry
			if strings.Count(containerImg, "/") == 1 {
				containerImg = path.Join(config.Model.DockerRegBase, v.Image)
			}
		} else if req.RepoType == string(types.SpaceRepo) {
			// choose registry
			containerImg = path.Join(config.Space.DockerRegBase, v.Image)
		}

		temp := v1alpha1.Template{
			Name: v.Name,
			//NodeSelector: nodeSelector,
			Container: &corev1.Container{
				Image:           containerImg,
				Command:         v.Command,
				Env:             environments,
				Args:            v.Args,
				Resources:       resources,
				ImagePullPolicy: corev1.PullAlways,
			},
			Affinity: &corev1.Affinity{
				NodeAffinity: nodeAffinity,
			},
		}
		if pvcName != "" {
			temp.Container.VolumeMounts = []corev1.VolumeMount{
				{Name: finetuneWorkspaceVolume, MountPath: finetuneWorkspaceMountPath},
			}
		}

		// merge node affinity
		utils.FillAffinity(&temp.Affinity, nodeAffinity)

		// fill tolerations
		if len(genRes.Tolerations) > 0 {
			temp.Tolerations = genRes.Tolerations
		}

		if err := applier.ApplyToArgo(&temp); err != nil {
			return nil, fmt.Errorf("failed to apply scheduler to argo template: %v", err)
		}

		if req.TaskType == types.TaskTypeEvaluation || req.TaskType == types.TaskTypeClawEval || req.TaskType == types.TaskTypeSecurityEval {
			temp.Outputs = v1alpha1.Outputs{
				Parameters: []v1alpha1.Parameter{
					{
						Name: "result",
						ValueFrom: &v1alpha1.ValueFrom{
							Path: "/tmp/output.txt",
						},
					},
				},
			}
		}

		templates = append(templates, temp)
	}

	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 && pvcName != "" {
		templates = append(templates, v1alpha1.Template{
			Name: req.Entrypoint,
			DAG: &v1alpha1.DAGTemplate{
				Tasks: []v1alpha1.DAGTask{
					{Name: "download", Template: "finetune-download"},
					{Name: "train", Template: "finetune-train", Dependencies: []string{"download"}},
					{Name: "upload", Template: "finetune-upload", Dependencies: []string{"train"}},
				},
			},
		})
	}

	volumes := []corev1.Volume{}
	if pvcName != "" {
		volumes = append(volumes, corev1.Volume{
			Name: finetuneWorkspaceVolume,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: pvcName,
				},
			},
		})
	}
	entrypoint := req.Entrypoint
	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 && pvcName == "" {
		entrypoint = "finetune"
	}
	workflowAnnotations := map[string]string{}
	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 {
		workflowAnnotations["FinetuneWorkflowMode"] = "legacy-fallback"
		if pvcName != "" {
			workflowAnnotations["FinetuneWorkflowMode"] = "staged"
			workflowAnnotations["WorkflowVersion"] = strconv.Itoa(req.WorkflowVersion)
		}
	}

	workflowObject := &v1alpha1.Workflow{
		ObjectMeta: v1.ObjectMeta{
			Name:        req.TaskId,
			Annotations: workflowAnnotations,
			Labels: map[string]string{
				"workflow-scope": "csghub",
			},
		},
		Spec: v1alpha1.WorkflowSpec{
			Priority:           ptr.To(req.Priority),
			ServiceAccountName: config.Argo.ServiceAccountName,
			Templates:          templates,
			Entrypoint:         entrypoint,
			Volumes:            volumes,
			TTLStrategy: &v1alpha1.TTLStrategy{
				// Set TTL here
				SecondsAfterCompletion: ptr.To(int32(config.Argo.JobTTL)),
			},
			PodMetadata: &v1alpha1.Metadata{
				Labels: map[string]string{
					types.LogLabelTypeKey:       types.LogLabelDeploy,
					types.StreamKeyDeployID:     req.TaskId, // should be replace with deployID
					types.StreamKeyDeployTypeID: req.TaskId,
				},
			},
		},
	}

	if req.TaskType == types.TaskTypeFinetune && req.WorkflowVersion >= 2 && pvcName != "" {
		workflowObject.Spec.OnExit = finetuneCleanupTemplate
	}
	applyJobPriority(workflowObject, config, req.Priority)

	return workflowObject, nil
}

func (wc *workFlowComponentImpl) RunInformer(c *config.Config) {
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	defer close(stopCh)
	defer runtime.HandleCrash()
	clusters := wc.clusterPool.GetAllCluster()
	for _, cls := range clusters {
		_, err := cls.Client.Discovery().ServerVersion()
		if err != nil {
			slog.Error("cluster is unavailable ", slog.Any("cluster config", cls.CID), slog.Any("error", err))
			continue
		}
		if wc.config.Cluster.ResourceQuotaNamespace != wc.config.Cluster.SpaceNamespace {
			wg.Go(func() {
				wc.RunArgoInformer(stopCh, wc.config.Cluster.SpaceNamespace, cls)
			})
			wg.Go(func() {
				wc.RunArgoInformer(stopCh, wc.config.Cluster.ResourceQuotaNamespace, cls)
			})
		} else {
			wg.Go(func() {
				wc.RunArgoInformer(stopCh, wc.config.Cluster.SpaceNamespace, cls)
			})
		}
	}
	wg.Wait()
}

func (wc *workFlowComponentImpl) RunArgoInformer(stopCh <-chan struct{}, namespace string, cluster *cluster.Cluster) {
	labelSelector := "workflow-scope=csghub"
	client := cluster.ArgoClient
	f := externalversions.NewFilteredSharedInformerFactory(client, 2*time.Minute, namespace, internalinterfaces.TweakListOptionsFunc(func(list *v1.ListOptions) {
		list.LabelSelector = labelSelector
	}))

	informer := f.Argoproj().V1alpha1().Workflows().Informer()

	eventHandler := wc.argoWorkflowEventHandler(cluster)

	stopper := make(chan struct{})
	defer close(stopper)

	defer runtime.HandleCrash()
	_, err := informer.AddEventHandler(eventHandler)
	if err != nil {
		runtime.HandleError(fmt.Errorf("failed to add event handler for argo workflow informer"))
	}
	informer.Run(stopper)
	if !cache.WaitForCacheSync(stopper, informer.HasSynced) {
		runtime.HandleError(fmt.Errorf("timed out waiting for caches to sync"))
		return
	}
}

// argoWorkflowEventHandler mirrors Argo workflow events into the database.
func (wc *workFlowComponentImpl) argoWorkflowEventHandler(cluster *cluster.Cluster) cache.ResourceEventHandlerFuncs {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			// triggered in startup
			wf := obj.(*v1alpha1.Workflow)
			bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := wc.UpdateWorkflow(bg, wf, cluster)
			if err != nil {
				slog.Error("fail to update workflow", slog.Any("error", err), slog.Any("job id", wf.Name))
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			oldWF := oldObj.(*v1alpha1.Workflow)
			newWF := newObj.(*v1alpha1.Workflow)

			// Compare only the status the database mirrors. The informer also
			// fires on its periodic resync, so an unchanged object must not be
			// written again.
			if !argoWorkflowStatusChanged(oldWF, newWF) {
				return
			}
			bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := wc.UpdateWorkflow(bg, newWF, cluster)
			if err != nil {
				slog.Error("fail to update workflow", slog.Any("error", err), slog.Any("job id", newWF.Name))
			}
		},
		DeleteFunc: func(obj interface{}) {
			//handle some special case
			switch wf := obj.(type) {
			case *v1alpha1.Workflow:
				bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				err := wc.DeleteWorkflowInargo(bg, wf)
				if err != nil {
					slog.Error("fail to update workflow", slog.Any("error", err), slog.Any("job id", wf.Name))
				}
			default:
				slog.Error("unknown type", slog.Any("type", wf))
				return
			}
		},
	}
}

// argoWorkflowStatusChanged reports whether an event carries status the database
// mirrors: the root node phase, the semaphore wait message, or the finetune
// stage statuses. A workflow that starts waiting on a semaphore may have no
// nodes yet, so a missing node map must not skip the message comparison: the
// stored message is what the queue listing reads to report a job as queued. A
// message change also keeps the reported queue position current while the
// workflow waits.
func argoWorkflowStatusChanged(oldWF, newWF *v1alpha1.Workflow) bool {
	if workflowRootPhase(oldWF) != workflowRootPhase(newWF) {
		return true
	}
	if oldWF.Status.Message != newWF.Status.Message {
		return true
	}
	return newWF.Annotations["WorkflowVersion"] != "" &&
		finetuneStageStatusesJSON(oldWF) != finetuneStageStatusesJSON(newWF)
}

func workflowRootPhase(wf *v1alpha1.Workflow) v1alpha1.NodePhase {
	if wf.Status.Nodes == nil {
		return ""
	}
	return wf.Status.Nodes[wf.Name].Phase
}

func runBuildInformer(ctx context.Context, client versioned.Interface, namespace, labelSelector string, eventHandler cache.ResourceEventHandler) {
	f := externalversions.NewFilteredSharedInformerFactory(client, 2*time.Minute, namespace, internalinterfaces.TweakListOptionsFunc(func(list *v1.ListOptions) {
		list.LabelSelector = labelSelector
	}))

	informer := f.Argoproj().V1alpha1().Workflows().Informer()

	defer runtime.HandleCrash()
	_, _ = informer.AddEventHandler(eventHandler)
	informer.Run(ctx.Done())
}

func (wc *workFlowComponentImpl) setLabels(wf *database.ArgoWorkflow, awf *v1alpha1.Workflow) {
	if awf.ObjectMeta.Annotations == nil {
		awf.ObjectMeta.Annotations = make(map[string]string)
	}
	awf.ObjectMeta.Annotations["Username"] = wf.Username
	awf.ObjectMeta.Annotations["UserUUID"] = wf.UserUUID
	awf.ObjectMeta.Annotations["TaskName"] = wf.TaskName
	awf.ObjectMeta.Annotations["TaskId"] = wf.TaskId
	awf.ObjectMeta.Annotations["TaskType"] = string(wf.TaskType)
	awf.ObjectMeta.Annotations["RepoIds"] = strings.Join(wf.RepoIds, ",")
	awf.ObjectMeta.Annotations["TaskDesc"] = wf.TaskDesc
	awf.ObjectMeta.Annotations["Image"] = wf.Image
	awf.ObjectMeta.Annotations["Datasets"] = strings.Join(wf.Datasets, ",")
	awf.ObjectMeta.Annotations["ResourceId"] = strconv.FormatInt(wf.ResourceId, 10)
	awf.ObjectMeta.Annotations["ResourceName"] = wf.ResourceName
	awf.ObjectMeta.Annotations["ClusterID"] = wf.ClusterID
	awf.ObjectMeta.Annotations["RepoType"] = wf.RepoType
	awf.ObjectMeta.Annotations["Namespace"] = wf.Namespace
	if wf.TaskType == types.TaskTypeFinetune {
		awf.ObjectMeta.Annotations["FinetinedModelName"] = wf.ResultURL
	}
}

func (wc *workFlowComponentImpl) getWorkflowFromLabels(ctx context.Context, awf *v1alpha1.Workflow) *database.ArgoWorkflow {
	wf := &database.ArgoWorkflow{}
	annotations := awf.ObjectMeta.Annotations
	// Basic string fields
	wf.Username = annotations["Username"]
	wf.UserUUID = annotations["UserUUID"]
	wf.TaskName = annotations["TaskName"]
	wf.TaskId = annotations["TaskId"]
	wf.TaskType = types.TaskType(annotations["TaskType"])
	wf.TaskDesc = annotations["TaskDesc"]
	wf.Image = annotations["Image"]
	wf.ResourceName = annotations["ResourceName"]
	wf.ClusterID = annotations["ClusterID"]
	wf.RepoType = annotations["RepoType"]
	wf.Namespace = annotations["Namespace"]
	if wf.TaskType == types.TaskTypeFinetune {
		wf.ResultURL = annotations["FinetinedModelName"]
	}

	// String slice fields
	if repoIdsStr, ok := annotations["RepoIds"]; ok && repoIdsStr != "" {
		wf.RepoIds = strings.Split(repoIdsStr, ",")
	}
	if datasetsStr, ok := annotations["Datasets"]; ok && datasetsStr != "" {
		wf.Datasets = strings.Split(datasetsStr, ",")
	}

	// Numeric fields
	if resourceIdStr, ok := annotations["ResourceId"]; ok && resourceIdStr != "" {
		resourceId, err := strconv.ParseInt(resourceIdStr, 10, 64)
		if err == nil {
			wf.ResourceId = resourceId
		}
	}

	if awf.Spec.Priority != nil {
		wf.Priority = *awf.Spec.Priority
	}
	wf.Status = awf.Status.Phase
	wf.StatusUpdateAt = time.Now().UTC()
	if wf.TaskType == types.TaskTypeFinetune && annotations["WorkflowVersion"] != "" {
		wf.DagTasks = finetuneStageStatusesJSON(awf)
	}

	return wf
}

func finetuneStageStatusesJSON(awf *v1alpha1.Workflow) string {
	statuses := make(types.WorkflowStageStatuses)
	for _, template := range awf.Spec.Templates {
		if template.Container == nil {
			continue
		}
		statuses[template.Name] = types.WorkflowStageStatus{
			Phase:    v1alpha1.NodePending,
			Billable: templateRequestsAccelerator(template),
		}
	}
	for _, node := range awf.Status.Nodes {
		status, ok := statuses[node.TemplateName]
		if !ok {
			continue
		}
		status.Phase = node.Phase
		statuses[node.TemplateName] = status
	}
	data, err := json.Marshal(statuses)
	if err != nil {
		return ""
	}
	return string(data)
}

func templateRequestsAccelerator(template v1alpha1.Template) bool {
	for name, quantity := range template.Container.Resources.Requests {
		if strings.Contains(string(name), "/") && quantity.Sign() > 0 {
			return true
		}
	}
	return false
}

func (wc *workFlowComponentImpl) addKServiceWithEvent(ctx context.Context, eventType types.WebHookEventType, wf *database.ArgoWorkflow) {
	event := &types.WebHookSendEvent{
		WebHookHeader: types.WebHookHeader{
			EventType: eventType,
			EventTime: time.Now().Unix(),
			ClusterID: wf.ClusterID,
			DataType:  types.WebHookDataTypeObject,
		},
		Data: wf,
	}
	slog.Info("report-workflow-event", slog.Any("event-type", eventType), slog.Any("name", wf.TaskId),
		slog.Any("status", wf.Status), slog.Any("result-url", wf.ResultURL))
	err := common.Push(wc.config.Runner.WebHookEndpoint, wc.config.APIToken, event)
	if err != nil {
		slog.Error("failed to push workflow service status event", slog.Any("error", err))
	}
}

func (s *workFlowComponentImpl) reportWorFlowLog(msg string, wf *database.ArgoWorkflow) {
	logEntry := types.LogEntry{
		Message: fmt.Sprintf("%s, argo workflow statue: %s", msg, wf.Status),
		Stage:   types.StageDeploy,
		Step:    types.StepDeployRunning,
		// should be deployID;
		DeployID: wf.TaskId,
		Labels: map[string]string{
			types.LogLabelTypeKey:       types.LogLabelDeploy,
			types.LogLabelKeyClusterID:  wf.ClusterID,
			types.StreamKeyDeployType:   string(wf.TaskType),
			types.StreamKeyDeployTypeID: strconv.FormatInt(wf.ID, 10),
		},
	}
	s.logReporter.Report(logEntry)
}
