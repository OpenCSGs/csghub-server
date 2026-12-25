package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/deploy/imagebuilder"
	"opencsg.com/csghub-server/builder/deploy/imagerunner"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/securityscan"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	scanpolicy "opencsg.com/csghub-server/common/securityscan"
	"opencsg.com/csghub-server/common/types"
	utilcommon "opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component/reporter"
)

const (
	TaskTypeBuild  = 0
	TaskTypeDeploy = 1
)

const (
	DeployStatusPending      = common.TaskStatusDeployPending
	DeployStatusDeploying    = common.TaskStatusDeploying
	DeployStatusFailed       = common.TaskStatusDeployFailed
	DeployStatusStartUp      = common.TaskStatusDeployStartUp
	DeployStatusRunning      = common.TaskStatusDeployRunning
	DeployStatusRunTimeError = common.TaskStatusDeployRunTimeError
)

type DeployActivity struct {
	scans *database.SecurityScanStore
	cfg   common.DeployConfig
	lr    reporter.LogCollector
	ib    imagebuilder.Builder
	ir    imagerunner.Runner
	gs    gitserver.GitServer

	ds  database.DeployTaskStore
	ts  database.AccessTokenStore
	ss  database.SpaceStore
	ms  database.ModelStore
	rfs database.RuntimeFrameworksStore
	urs database.UserResourcesStore
	mds database.MetadataStore
	cls database.ClusterInfoStore
}

func NewDeployActivity(
	cfg common.DeployConfig,
	lr reporter.LogCollector,
	ib imagebuilder.Builder,
	ir imagerunner.Runner,
	gs gitserver.GitServer,
	ds database.DeployTaskStore,
	ts database.AccessTokenStore,
	ss database.SpaceStore,
	ms database.ModelStore,
	rfs database.RuntimeFrameworksStore,
	urs database.UserResourcesStore,
	mds database.MetadataStore,
	cls database.ClusterInfoStore,
) *DeployActivity {
	return &DeployActivity{
		cfg: cfg,
		lr:  lr,
		ib:  ib,
		ir:  ir,
		gs:  gs,
		ds:  ds,
		ts:  ts,
		ss:  ss,
		ms:  ms,
		rfs: rfs,
		urs: urs,
		mds: mds,
		cls: cls,
	}
}

func (a *DeployActivity) Deploy(ctx context.Context, taskId int64) error {
	task, err := a.ds.GetDeployTask(ctx, taskId)
	if err != nil {
		return fmt.Errorf("failed to get deploy task %d in Deploy activity error: %w", taskId, err)
	}
	if task.Status == common.TaskStatusCancelled {
		return nil
	}
	a.reportLog(types.DeployInProgress.String(), types.StepDeploying, task)

	// Sandboxes skip the build phase (image already exists) and repo lookup; they create the
	// sandbox directly via the runner. deploySandboxV2 is implemented for ee/saas and returns
	// "not supported" in CE.
	if types.IsSandboxType(task.Deploy.Type) {
		return a.deploySandboxV2(ctx, task)
	}

	repoInfo, err := a.getRepositoryInfo(ctx, task)
	if err != nil {
		if herr := a.handleRepoInfoError(ctx, task, err); herr != nil {
			return herr
		}
		return fmt.Errorf("deploy failed because of get repository info: %w", err)
	}

	deployRequest, err := a.createDeployRequest(ctx, task, repoInfo)
	if err != nil {
		return fmt.Errorf("failed to create deploy task id %d request: %w", task.ID, err)
	}

	if deployRequest.ImageID == "" {
		return fmt.Errorf("failed to deploy task id %d: image id is empty", task.ID)
	}

	if deployRequest.OrderDetailID != 0 {
		if err = a.updateUserResourceDeployID(ctx, deployRequest); err != nil {
			return err
		}
	}

	return a.submitDeploy(ctx, task, deployRequest)
}

func (a *DeployActivity) submitDeploy(ctx context.Context, task *database.DeployTask, deployRequest *types.RunRequest) error {
	updatedTask, err := a.ds.GetDeployTask(ctx, task.ID)
	if err != nil {
		return fmt.Errorf("failed to get deploy by task id %d error: %w", task.ID, err)
	}

	if updatedTask.Status != common.Pending {
		return nil
	}

	return a.dispatch(ctx, updatedTask, func(a *DeployActivity) error {
		if securityscan.Enforced && task.Deploy.SpaceID > 0 {
			if err := securityscan.NewPolicyGateWithStore(a.cfg.SecurityScan, a.scans).AuthorizeRun(ctx, updatedTask, deployRequest); err != nil {
				return a.rejectSpaceTask(ctx, updatedTask, err)
			}
		}
		runResponse, err := a.ir.Run(ctx, deployRequest)
		if err != nil {
			a.reportLog(types.DeployFailed.String()+": \n"+err.Error(), types.StepDeploying, task)
			if herr := a.handleDeployError(task, err); herr != nil {
				return herr
			}
			return fmt.Errorf("failed to call image runner by deploy task id %d error: %w", task.ID, err)
		}
		if securityscan.Enforced && task.Deploy.SpaceID > 0 {
			if err := a.scans.MarkSpaceDispatched(ctx, task.ID); err != nil {
				return err
			}
		}
		return a.updateDeployTaskStatus(task, runResponse.Message)
	})
}

// A policy rejection terminates only this task. A temporary store error
// remains retryable, and each retry must re-evaluate the approved release.
func (a *DeployActivity) rejectSpaceTask(ctx context.Context, task *database.DeployTask, err error) error {
	if !errors.Is(err, errorx.ErrSpaceSecurityAdmissionBlocked) {
		return err
	}
	task.Status = common.TaskStatusDeployFailed
	if task.TaskType == common.TaskTypeBuild {
		task.Status = common.TaskStatusBuildFailed
	}
	task.Message = "space security admission denied"
	var denied errorx.CustomError
	if errors.As(err, &denied) {
		task.Message = fmt.Sprintf("space security admission denied: %v", denied.Context()["reason"])
	}
	if e := a.ds.UpdateDeployTask(ctx, task); e != nil {
		return e
	}
	return temporal.NewNonRetryableApplicationError(task.Message, "SpaceSecurityAdmission", err)
}

func (a *DeployActivity) dispatch(ctx context.Context, task *database.DeployTask, submit func(*DeployActivity) error) error {
	return a.ds.DispatchPendingTask(ctx, task, func(store database.DeployTaskStore) error {
		scoped := *a
		scoped.ds = store
		if securityscan.Enforced && scoped.scans == nil && task.Deploy != nil && task.Deploy.SpaceID > 0 {
			scoped.scans = database.SecurityScanStoreForDispatch(store)
			if scoped.scans == nil {
				return errors.New("missing Space admission store")
			}
		}
		return submit(&scoped)
	})
}

func (a *DeployActivity) Build(ctx context.Context, taskId int64) error {
	task, err := a.ds.GetDeployTask(ctx, taskId)
	if err != nil {
		return fmt.Errorf("failed to get build task %d error: %w", taskId, err)
	}
	if task.Status == common.TaskStatusBuildSkip || task.Status == common.TaskStatusCancelled {
		return nil
	}
	repoInfo, err := a.getRepositoryInfo(ctx, task)
	if err != nil {
		if herr := a.handleRepoInfoError(ctx, task, err); herr != nil {
			return herr
		}
		return fmt.Errorf("failed to get repository info for build task %d error: %w", taskId, err)
	}

	buildRequest, err := a.createBuildRequest(ctx, task, repoInfo)
	if err != nil {
		return fmt.Errorf("failed to create build request for build task %d error: %w", taskId, err)
	}

	return a.pollBuildStatus(ctx, task, repoInfo, buildRequest)
}

func (a *DeployActivity) getLogger(ctx context.Context) log.Logger {
	if ctx.Value("test") == "test" {
		return slog.Default()
	}
	return activity.GetLogger(ctx)
}

// pollBuildStatus
func (a *DeployActivity) pollBuildStatus(ctx context.Context, task *database.DeployTask, repoInfo common.RepoInfo, buildRequest *types.ImageBuilderRequest) error {
	continueLoop, err := a.checkBuildTaskStatus(ctx, task, buildRequest)
	if err != nil {
		return err
	}
	if !continueLoop {
		return nil
	}

	heartbeatTicker := time.NewTicker(1 * time.Second)
	defer heartbeatTicker.Stop()

	statusCheckTicker := time.NewTicker(5 * time.Second)
	defer statusCheckTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.getLogger(ctx).Info("Build activity cancelled before core logic", "task_id", task.ID)
			// stop build task by call runner
			go a.stopBuild(task, repoInfo)
			// update deploy task status to cancelled
			return a.handleBuildTaskCancelled(task)

		case <-heartbeatTicker.C:
			// probe if build task is cancelled
			activity.RecordHeartbeat(ctx, task.ID)
			if ctx.Err() != nil {
				a.getLogger(ctx).Info("Build activity cancelled during heartbeat", "task_id", task.ID)
				return a.handleBuildError(task, fmt.Errorf("build activity cancelled: %w", ctx.Err()))
			}
		case <-statusCheckTicker.C:
			continueLoop, err := a.checkBuildTaskStatus(ctx, task, buildRequest)
			if err != nil {
				return err
			}
			if !continueLoop {
				return nil
			}
		}
	}
}

func (a *DeployActivity) checkBuildTaskStatus(ctx context.Context, task *database.DeployTask, buildRequest *types.ImageBuilderRequest) (bool, error) {
	updatedTask, err := a.ds.GetDeployTask(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("failed to get deploy task %d error: %w", task.ID, err)
	}

	switch {
	case updatedTask.Status == common.TaskStatusCancelled:
		return false, nil
	case updatedTask.Status == common.TaskStatusBuildPending:
		err := a.dispatch(ctx, updatedTask, func(a *DeployActivity) error {
			if securityscan.Enforced && task.Deploy.SpaceID > 0 {
				if err := securityscan.NewPolicyGateWithStore(a.cfg.SecurityScan, a.scans).AuthorizeBuild(ctx, updatedTask, buildRequest); err != nil {
					return a.rejectSpaceTask(ctx, updatedTask, err)
				}
			}
			if err := a.ib.Build(ctx, buildRequest); err != nil {
				if herr := a.handleBuildError(task, err); herr != nil {
					return herr
				}
				a.reportLog(types.BuildFailed.String()+": \n"+err.Error(), types.StepBuildFailed, task)
				return fmt.Errorf("start pending build task %d failed: %w", task.ID, err)
			}
			if err := a.handleBuildTaskToBuildInQueue(task); err != nil {
				return err
			}
			a.reportLog(types.BuildInProgress.String(), types.StepBuildInProgress, task)
			return nil
		})
		return err == nil, err
	case updatedTask.Status == common.TaskStatusBuildFailed:
		a.getLogger(ctx).Info("Build task failed", "task_id", task.ID, "status", updatedTask.Status)
		return false, fmt.Errorf("build task failed: %s", updatedTask.Message)
	case updatedTask.Status == common.TaskStatusBuildSucceed:
		a.getLogger(ctx).Info("Build task succeed", "task_id", task.ID, "status", updatedTask.Status)
		return false, nil
	case a.isTaskTimedOut(updatedTask):
		a.reportLog("build task timeout", types.StepBuildFailed, task)
		return false, a.handleBuildTaskTimeout(updatedTask)
	default:
		return true, nil
	}
}

// IsTaskTimedOut
func (a *DeployActivity) isTaskTimedOut(task *database.DeployTask) bool {
	var timeoutMinutes int

	if task.TaskType == 0 {
		timeoutMinutes = a.cfg.BuildTimeoutInMin // build task
	} else {
		timeoutMinutes = a.cfg.SpaceDeployTimeoutInMin // deploy task
		if task.Deploy.SpaceID == 0 && task.Deploy.ModelID > 0 {
			timeoutMinutes = a.cfg.ModelDeployTimeoutInMin
		}
	}

	timeoutDuration := time.Duration(timeoutMinutes) * time.Minute
	deadline := task.CreatedAt.Add(timeoutDuration)
	return time.Now().After(deadline)
}

// getRepositoryInfo
func (a *DeployActivity) getRepositoryInfo(ctx context.Context, task *database.DeployTask) (common.RepoInfo, error) {
	var repoInfo common.RepoInfo

	if task.Deploy.SpaceID > 0 {
		space, err := a.ss.ByID(ctx, task.Deploy.SpaceID)
		if err != nil {
			return repoInfo, fmt.Errorf("failed to get repo space by space ID %d: %w", task.Deploy.SpaceID, err)
		}
		return a.createSpaceRepoInfo(space, task.Deploy.ID), nil
	}

	if task.Deploy.ModelID > 0 {
		model, err := a.ms.ByID(ctx, task.Deploy.ModelID)
		if err != nil {
			return repoInfo, fmt.Errorf("failed to get repo model by deploy ID %d: %w", task.Deploy.ID, err)
		}
		return a.createModelRepoInfo(model, task.Deploy.ID), nil
	}

	repoInfo.Path = "/"
	return repoInfo, nil
}

// createSpaceRepoInfo
func (a *DeployActivity) createSpaceRepoInfo(space *database.Space, deployID int64) common.RepoInfo {
	cloneInfo := utilcommon.BuildCloneInfoByDomain(a.cfg.PublicDomain, a.cfg.SSHDomain, space.Repository)

	return common.RepoInfo{
		Path:          space.Repository.Path,
		Name:          space.Repository.Name,
		Sdk:           space.Sdk,
		SdkVersion:    space.SdkVersion,
		DriverVersion: space.DriverVersion,
		HTTPCloneURL:  cloneInfo.HTTPCloneURL,
		SpaceID:       space.ID,
		RepoID:        space.Repository.ID,
		UserName:      space.Repository.User.Username,
		DeployID:      deployID,
		ModelID:       0,
		RepoType:      string(types.SpaceRepo),
	}
}

// createModelRepoInfo
func (a *DeployActivity) createModelRepoInfo(model *database.Model, deployID int64) common.RepoInfo {
	return common.RepoInfo{
		Path:     model.Repository.Path,
		Name:     model.Repository.Name,
		ModelID:  model.ID,
		RepoID:   model.Repository.ID,
		UserName: model.Repository.User.Username,
		DeployID: deployID,
		SpaceID:  0,
		RepoType: string(types.ModelRepo),
	}
}

func (a *DeployActivity) handleRepoInfoError(ctx context.Context, task *database.DeployTask, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return a.handleRepositoryNotFound(task)
	}
	return fmt.Errorf("failed to get repository for deploy id %d task id %d error: %w", task.Deploy.ID, task.ID, err)
}

func (a *DeployActivity) updateDeployTaskStatus(task *database.DeployTask, serviceName string) error {
	task.Status = DeployStatusDeploying
	task.Message = "deploy in progress"
	task.Deploy.Status = common.Deploying
	task.Deploy.StatusUpdateAt = time.Now()

	if len(serviceName) > 0 {
		task.Deploy.SvcName = serviceName
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*time.Duration(5))
	defer cancel()

	lastTask, err := a.ds.GetLastTaskByType(ctx, task.Deploy.ID, task.TaskType)
	if err != nil {
		return fmt.Errorf("failed to get last task by id %d and type %d: %w", task.ID, task.TaskType, err)
	}
	if lastTask.ID != task.ID {
		// only update task
		if err := a.ds.UpdateInTx(ctx, []string{"status", "svc_name"}, []string{"status", "message"}, nil, task); err != nil {
			return err
		}
	} else {
		if err := a.ds.UpdateInTx(ctx, []string{"status", "svc_name"}, []string{"status", "message"}, task.Deploy, task); err != nil {
			return err
		}
	}
	return nil
}

func (a *DeployActivity) updateTaskStatus(task *database.DeployTask) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*time.Duration(5))
	defer cancel()
	lastTask, err := a.ds.GetLastTaskByType(ctx, task.Deploy.ID, task.TaskType)
	if err != nil {
		return fmt.Errorf("failed to get last task by deploy id %d by type %d: %w", task.Deploy.ID, task.TaskType, err)
	}

	if lastTask.ID != task.ID {
		// only update task
		if err := a.ds.UpdateInTx(ctx, []string{"status"}, []string{"status", "message"}, nil, task); err != nil {
			return err
		}
	} else {
		// update task and deploy status
		if err := a.ds.UpdateInTx(ctx, []string{"status"}, []string{"status", "message"}, task.Deploy, task); err != nil {
			return err
		}
	}

	return nil
}

// handleRepositoryNotFound
func (a *DeployActivity) handleRepositoryNotFound(task *database.DeployTask) error {
	task.Status = common.TaskStatusBuildFailed
	task.Message = "repository not found, please check the repository path"
	task.Deploy.Status = common.BuildFailed
	task.Deploy.StatusUpdateAt = time.Now()
	if err := a.updateTaskStatus(task); err != nil {
		return fmt.Errorf("handleRepositoryNotFound failed to update deploy task %d status: %w", task.ID, err)
	}
	return nil
}

func (a *DeployActivity) handleBuildTaskCancelled(task *database.DeployTask) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*time.Duration(5))
	defer cancel()
	task.Status = common.TaskStatusCancelled
	task.Message = "Cancelled"
	if err := a.ds.UpdateDeployTask(ctx, task); err != nil {
		return fmt.Errorf("handleBuildCancelled failed to update deploy task status: %w", err)
	}

	return nil
}

func (a *DeployActivity) handleBuildTaskTimeout(task *database.DeployTask) error {
	task.Status = common.TaskStatusBuildFailed
	task.Message = "build task timeout"
	task.Deploy.Status = common.BuildFailed

	if err := a.updateTaskStatus(task); err != nil {
		return fmt.Errorf("handleBuildTaskTimeout failed to update deploy task status: %w", err)
	}

	return nil
}

// handleBuildError
func (a *DeployActivity) handleBuildError(task *database.DeployTask, err error) error {
	task.Status = common.TaskStatusBuildFailed
	task.Message = fmt.Sprintf("build task failed: %s", err.Error())
	task.Deploy.Status = common.BuildFailed

	if err := a.updateTaskStatus(task); err != nil {
		return fmt.Errorf("handleBuildError failed to update deploy task status: %w", err)
	}
	return nil
}

// updateTaskStatusToBuildInQueue
func (a *DeployActivity) handleBuildTaskToBuildInQueue(task *database.DeployTask) error {
	task.Status = common.TaskStatusBuildInQueue
	task.Message = "build in queue"
	task.Deploy.Status = common.BuildInQueue

	if err := a.updateTaskStatus(task); err != nil {
		return fmt.Errorf("handleBuildTaskToBuildInQueue failed to update build task %d status: %w", task.ID, err)
	}

	return nil
}

// handleImageRunnerError
func (a *DeployActivity) handleDeployError(task *database.DeployTask, err error) error {
	task.Status = DeployStatusFailed
	task.Message = err.Error()
	task.Deploy.Status = common.DeployFailed

	if err := a.updateTaskStatus(task); err != nil {
		return fmt.Errorf("handleDeployError failed to update deploy task %d status: %w", task.ID, err)
	}
	return nil
}

func (a *DeployActivity) reportLog(message string, step types.Step, task *database.DeployTask) {
	stage := types.StageBuild
	logkey := types.LogLabelImageBuilder
	if task.TaskType == TaskTypeDeploy {
		stage = types.StageDeploy
		logkey = types.LogLabelDeploy
	}
	logEntry := types.LogEntry{
		Message:  message,
		Stage:    stage,
		Step:     step,
		DeployID: strconv.FormatInt(task.DeployID, 10),
		Labels: map[string]string{
			types.LogLabelTypeKey: logkey,
		},
	}

	if task.Deploy != nil {
		logEntry.Labels[types.StreamKeyDeployType] = strconv.Itoa(task.Deploy.Type)
		logEntry.Labels[types.StreamKeyDeployTypeID] = strconv.FormatInt(task.DeployID, 10)
		logEntry.Labels[types.StreamKeyDeployTaskID] = strconv.FormatInt(task.ID, 10)
	}

	a.lr.Report(logEntry)
}

// createBuildRequest
func (a *DeployActivity) createBuildRequest(ctx context.Context, task *database.DeployTask, repoInfo common.RepoInfo) (*types.ImageBuilderRequest, error) {
	cluster, err := a.cls.ByClusterID(ctx, task.Deploy.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster %s for build deploy task %d, error: %w", task.Deploy.ClusterID, task.ID, err)
	}

	accessToken, err := a.ts.FindByUID(ctx, task.Deploy.UserID)
	if err != nil {
		return nil, fmt.Errorf("failed to get git access for user id %d error: %w", task.Deploy.UserID, err)
	}

	pathParts := strings.Split(repoInfo.Path, "/")
	if len(pathParts) < 2 {
		return nil, fmt.Errorf("invalid repository path format: %s", repoInfo.Path)
	}

	// EE/SaaS Spaces resolve identity from the persisted release inside dispatch.
	lastCommitID := ""
	if !securityscan.Enforced || task.Deploy.SpaceID == 0 {
		lastCommitReq := gitserver.GetRepoLastCommitReq{
			RepoType:  types.RepositoryType(repoInfo.RepoType),
			Namespace: pathParts[0],
			Name:      pathParts[1],
			Ref:       task.Deploy.GitBranch,
		}
		lastCommit, err := a.gs.GetRepoLastCommit(ctx, lastCommitReq)
		if err != nil {
			return nil, fmt.Errorf("failed to get repository %s last commit: %w", repoInfo.Path, err)
		}

		lastCommitID = lastCommit.ID
	}
	return &types.ImageBuilderRequest{
		OrgName:        pathParts[0],
		SpaceName:      pathParts[1],
		Hardware:       a.parseHardware(task.Deploy.Hardware),
		PythonVersion:  "3.10",
		Sdk:            repoInfo.Sdk,
		DriverVersion:  repoInfo.DriverVersion,
		Sdk_version:    repoInfo.SdkVersion,
		SpaceURL:       repoInfo.HTTPCloneURL,
		GitRef:         task.Deploy.GitBranch,
		UserId:         accessToken.User.Username,
		GitAccessToken: accessToken.Token,
		DeployId:       strconv.FormatInt(task.DeployID, 10),
		FactoryBuild:   false,
		ClusterID:      task.Deploy.ClusterID,
		LastCommitID:   lastCommitID,
		TaskId:         task.ID,
		RepoId:         repoInfo.RepoID,
		Scheduler:      common.GenerateScheduler(cluster.VXPUConfig),
	}, nil
}

// createDeployRequest
func (a *DeployActivity) createDeployRequest(ctx context.Context, task *database.DeployTask, repoInfo common.RepoInfo) (*types.RunRequest, error) {
	logger := a.getLogger(ctx)

	cluster, err := a.cls.ByClusterID(ctx, task.Deploy.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster %s for deploy task %d, error: %w", task.Deploy.ClusterID, task.ID, err)
	}

	accessToken, err := a.ts.FindByUID(ctx, task.Deploy.UserID)
	if err != nil {
		return nil, fmt.Errorf("failed to get git access token for user id %d error: %w", task.Deploy.UserID, err)
	}

	deployInfo, err := a.ds.GetDeployByID(ctx, task.DeployID)
	if err != nil {
		return nil, fmt.Errorf("failed to get deploy info for deploy id %d error: %w", task.DeployID, err)
	}

	if securityscan.Enforced && task.Deploy.SpaceID > 0 && (deployInfo.RepoID != repoInfo.RepoID || deployInfo.SpaceID != repoInfo.SpaceID) {
		return nil, errorx.SpaceSecurityAdmissionBlocked(errorx.Ctx().Set("reason", "release_binding_missing"))
	}
	pathParts := strings.Split(repoInfo.Path, "/")
	orgName, repoName := "", ""
	if deployInfo.Type == types.NotebookType {
		//just a placeholder value
		orgName = "notebook"
		repoName = deployInfo.SvcName
	} else if len(pathParts) >= 2 {
		orgName = pathParts[0]
		repoName = pathParts[1]
	}

	var engineArgsTemplates []types.EngineArg
	var toolCallParsers map[string]string
	var engineVersion string
	var engineName string
	var computeType string
	if len(deployInfo.RuntimeFramework) > 0 {
		framework, err := a.rfs.FindByImageID(ctx, deployInfo.ImageID)
		if err != nil {
			return nil, fmt.Errorf("failed to get runtime framework by name %s for deploy task id %d error: %w", deployInfo.RuntimeFramework, task.ID, err)
		}
		if framework == nil {
			return nil, fmt.Errorf("runtime framework not found for image %s, deploy task id %d", deployInfo.ImageID, task.ID)
		}
		engineVersion = framework.FrameVersion
		engineName = framework.FrameName
		computeType = framework.ComputeType
		trimmedEngineArgs := strings.TrimSpace(framework.EngineArgs)
		if len(trimmedEngineArgs) > 0 {
			if err := json.Unmarshal([]byte(trimmedEngineArgs), &engineArgsTemplates); err != nil {
				return nil, fmt.Errorf("failed to unmarshal engine args for deploy task id %d : %w", task.ID, err)
			}
		}
		trimmedToolCallParsers := strings.TrimSpace(framework.ToolCallParsers)
		if len(trimmedToolCallParsers) > 0 {
			if err := json.Unmarshal([]byte(trimmedToolCallParsers), &toolCallParsers); err != nil {
				logger.Error("Failed to unmarshal tool call parsers", slog.Any("taskid", task.ID), slog.Any("err", err))
			}
		}
	}

	annotationMap, err := utilcommon.JsonStrToMap(deployInfo.Annotation)
	if err != nil {
		return nil, fmt.Errorf("failed to parse deploy annotation for deploy id %d error: %w", deployInfo.ID, err)
	}
	annotationMap[types.ResDeployID] = fmt.Sprintf("%v", deployInfo.ID)

	var hardware types.HardWare
	if err := json.Unmarshal([]byte(deployInfo.Hardware), &hardware); err != nil {
		logger.Error("Deploy hardware is invalid format", slog.Any("hardware", deployInfo.Hardware),
			slog.Any("task_id", task.ID))
		return nil, fmt.Errorf("failed to parse deploy hardware for deploy task id %d error: %w", task.ID, err)
	}

	envMap, err := a.makeDeployEnv(ctx, makeDeployEnvRequest{
		DeferRevision: securityscan.Enforced && task.Deploy.SpaceID > 0,
		Hardware:      hardware,
		AccessToken:   accessToken,
		DeployInfo:    deployInfo,
		Runtime: runtimeConfig{
			EngineArgsTemplates: engineArgsTemplates,
			ToolCallParsers:     toolCallParsers,
			EngineVersion:       engineVersion,
			EngineName:          engineName,
			ComputeType:         computeType,
		},
		RepoInfo: repoInfo,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to make deploy env for deploy id %d task id %d error: %w", deployInfo.ID, task.ID, err)
	}
	targetID := deployInfo.SpaceID

	if deployInfo.SpaceID == 0 && deployInfo.ModelID > 0 {
		targetID = deployInfo.ID
	}

	clusterNodes, err := a.cls.FindNodeByClusterID(ctx, deployInfo.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster %s nodes for deploy id %d task id %d, error: %w",
			deployInfo.ClusterID, deployInfo.ID, task.ID, err)
	}

	requestNodes := make([]types.Node, 0, len(clusterNodes))
	for _, node := range clusterNodes {
		requestNodes = append(requestNodes, node.ToSchedulingNode())
	}

	return &types.RunRequest{
		ID:            targetID,
		OrgName:       orgName,
		RepoName:      repoName,
		RepoType:      repoInfo.RepoType,
		UserName:      repoInfo.UserName,
		Annotation:    annotationMap,
		Hardware:      hardware,
		Env:           envMap,
		GitPath:       deployInfo.GitPath,
		GitRef:        deployInfo.GitBranch,
		ImageID:       deployInfo.ImageID,
		DeployID:      deployInfo.ID,
		MinReplica:    deployInfo.MinReplica,
		MaxReplica:    deployInfo.MaxReplica,
		Accesstoken:   accessToken.Token,
		ClusterID:     deployInfo.ClusterID,
		SvcName:       deployInfo.SvcName,
		DeployType:    deployInfo.Type,
		UserID:        deployInfo.UserUUID,
		Sku:           deployInfo.SKU,
		OrderDetailID: deployInfo.OrderDetailID,
		TaskId:        task.ID,
		Nodes:         requestNodes,
		Scheduler:     common.GenerateScheduler(cluster.VXPUConfig),
		DeployExtend: types.DeployExtend{
			NodeAffinity:  deployInfo.NodeAffinity,
			Tolerations:   deployInfo.Tolerations,
			PD:            deployInfo.PD,
			EngineVersion: engineVersion,
			ModelCache:    a.modelCacheSpec(ctx, deployInfo, engineName, envMap),
		},
	}, nil
}

func (a *DeployActivity) parseHardware(input string) string {
	if strings.Contains(input, "GPU") || strings.Contains(input, "NVIDIA") {
		return "gpu"
	}
	return "cpu"
}

func (a *DeployActivity) stopBuild(buildTask *database.DeployTask, repoInfo common.RepoInfo) {
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	paths := strings.Split(repoInfo.Path, "/")
	err := a.ib.Stop(stopCtx, types.ImageBuildStopReq{
		OrgName:   paths[0],
		SpaceName: repoInfo.Name,
		DeployId:  fmt.Sprintf("%d", buildTask.DeployID),
		TaskId:    fmt.Sprintf("%d", buildTask.ID),
		ClusterID: buildTask.Deploy.ClusterID,
	})
	if err != nil {
		slog.ErrorContext(stopCtx, "Failed to stop repo build", slog.Any("Path", repoInfo.Path), slog.Any("error", err))
		// Ignore the error of stopping the build, as it may be because the build has already been completed or does not exist
	}
}

// runtimeConfig aggregates engine metadata resolved from the runtime framework lookup.
type runtimeConfig struct {
	EngineArgsTemplates []types.EngineArg
	ToolCallParsers     map[string]string
	EngineVersion       string
	EngineName          string
	ComputeType         string
}

// makeDeployEnvRequest consolidates all inputs to makeDeployEnv except context.
type makeDeployEnvRequest struct {
	DeferRevision bool
	Hardware      types.HardWare
	AccessToken   *database.AccessToken
	DeployInfo    *database.Deploy
	Runtime       runtimeConfig
	RepoInfo      common.RepoInfo
}

func (a *DeployActivity) makeDeployEnv(ctx context.Context, req makeDeployEnvRequest) (map[string]string, error) {
	logger := a.getLogger(ctx)

	envMap, err := utilcommon.JsonStrToMap(req.DeployInfo.Env)
	if err != nil {
		logger.Error("Deploy env is invalid json data", "deploy_id", req.DeployInfo.ID)
	}
	if envMap == nil || err != nil {
		envMap = make(map[string]string)
	}

	varMap, err := utilcommon.JsonStrToMap(req.DeployInfo.Variables)
	if err != nil {
		logger.Error("Deploy variables is invalid json data", "deploy_id", req.DeployInfo.ID)
	} else {
		for key, value := range varMap {
			envMap[key] = value
		}
	}

	if securityscan.Enforced && req.DeployInfo.SpaceID > 0 {
		scanpolicy.StripSpaceBootstrapEnv(envMap)
		delete(varMap, "REVISION")
		delete(envMap, "SDK")
	}

	envMap["S3_INTERNAL"] = fmt.Sprintf("%v", a.cfg.S3Internal)
	envMap["ACCESS_TOKEN"] = req.AccessToken.Token
	addLongCatVideoRuntimeEnv(envMap, req.DeployInfo.RuntimeFramework, req.DeployInfo.SvcName, a.cfg)

	if err := a.setGitEnv(ctx, envMap, gitEnvInput{
		DeployInfo:  req.DeployInfo,
		RepoInfo:    req.RepoInfo,
		AccessToken: req.AccessToken,
		VarMap:      varMap, DeferRevision: req.DeferRevision,
	}); err != nil {
		return nil, err
	}

	a.setEngineArgs(ctx, logger, envMap, req.DeployInfo, req.Runtime, req.RepoInfo.Path)

	common.UpdateEvaluationEnvHardware(envMap, req.Hardware)

	a.setSpaceEnv(envMap, req.DeployInfo, req.RepoInfo)
	a.setInferenceEnv(envMap, req.DeployInfo, req.Hardware, req.Runtime.EngineVersion)
	a.setFinetuneEnv(envMap, req.DeployInfo, req.AccessToken)
	a.setNotebookEnv(envMap, req.DeployInfo)
	a.setContextPathEnv(envMap, req.DeployInfo)

	return envMap, nil
}

// gitEnvInput aggregates the inputs needed for git environment preparation.
type gitEnvInput struct {
	DeferRevision bool
	DeployInfo    *database.Deploy
	RepoInfo      common.RepoInfo
	AccessToken   *database.AccessToken
	VarMap        map[string]string
}

func (a *DeployActivity) setGitEnv(ctx context.Context, envMap map[string]string, in gitEnvInput) error {
	deployInfo := in.DeployInfo
	// Notebook has no git repo; skip GetRepoLastCommit and use empty git-related env
	if deployInfo.Type == types.NotebookType {
		envMap["HTTPCloneURL"] = ""
		envMap["REPO_ID"] = ""
		envMap["REVISION"] = ""
		return nil
	}

	if in.DeferRevision {
		envMap["HTTPCloneURL"] = a.getHttpCloneURLWithToken(in.RepoInfo.HTTPCloneURL, in.AccessToken.User.Username, in.AccessToken.Token)
		envMap["REPO_ID"] = in.RepoInfo.Path
		delete(envMap, "REVISION")
		return nil
	}
	pathParts := strings.Split(in.RepoInfo.Path, "/")
	commit, err := a.gs.GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
		Namespace: pathParts[0],
		Name:      pathParts[1],
		Ref:       deployInfo.GitBranch,
		RepoType:  types.RepositoryType(in.RepoInfo.RepoType),
	})
	if err != nil {
		return err
	}

	revision := strings.TrimSpace(in.VarMap["REVISION"])
	if revision == "" {
		revision, err = utilcommon.ShortenCommitID7(commit.ID)
		if err != nil {
			return errorx.ErrInvalidCommitID
		}
	}

	envMap["HTTPCloneURL"] = a.getHttpCloneURLWithToken(in.RepoInfo.HTTPCloneURL, in.AccessToken.User.Username, in.AccessToken.Token)
	envMap["REPO_ID"] = in.RepoInfo.Path // "namespace/name"
	envMap["REVISION"] = revision        // branch
	return nil
}

var booleanValues = []string{"false", "0", "", "disable"}

const (
	tensorParallelArg   = "tensor-parallel-size"
	pipelineParallelArg = "pipeline-parallel-size"
	dataParallelArg     = "data-parallel-size"
)

// alignMultiNodeParallelism rewrites TP/PP/DP to GPUs-per-node/nodes/1 when a
// multi-node vLLM deploy's TP*PP*DP does not match its total GPU count.
// Template defaults (TP=1, PP=1) are always rendered into ENGINE_ARGS, so
// multi-node.sh never gets to derive them from GPU_NUM and LWS_GROUP_SIZE.
func alignMultiNodeParallelism(logger log.Logger, argValues map[string]string, templates []types.EngineArg, deployInfo *database.Deploy) {
	if argValues == nil || deployInfo.PD != nil || !slices.ContainsFunc(templates, func(arg types.EngineArg) bool {
		return arg.Name == pipelineParallelArg
	}) {
		return
	}
	var hardware types.HardWare
	if err := json.Unmarshal([]byte(deployInfo.Hardware), &hardware); err != nil || hardware.Replicas <= 1 {
		return
	}
	gpuPerNode, err := common.GetXPUNumber(hardware)
	if err != nil || gpuPerNode < 1 {
		return
	}

	worldSize := parallelArgValue(argValues, templates, tensorParallelArg) *
		parallelArgValue(argValues, templates, pipelineParallelArg) *
		parallelArgValue(argValues, templates, dataParallelArg)
	totalGPU := gpuPerNode * hardware.Replicas
	if worldSize == totalGPU {
		return
	}

	argValues[tensorParallelArg] = strconv.Itoa(gpuPerNode)
	argValues[pipelineParallelArg] = strconv.Itoa(hardware.Replicas)
	argValues[dataParallelArg] = "1"
	logger.Warn("multi-node parallel topology does not match total GPUs, corrected",
		"deploy_id", deployInfo.ID, "world_size", worldSize, "total_gpu", totalGPU,
		"tensor_parallel_size", gpuPerNode, "pipeline_parallel_size", hardware.Replicas)
}

func parallelArgValue(argValues map[string]string, templates []types.EngineArg, name string) int {
	value, ok := argValues[name]
	if !ok {
		idx := slices.IndexFunc(templates, func(arg types.EngineArg) bool { return arg.Name == name })
		if idx < 0 {
			return 1
		}
		value = templates[idx].Value
	}
	size, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || size < 1 {
		return 1
	}
	return size
}

const (
	omniStageInitTimeoutFlag = "--stage-init-timeout"
	omniInitTimeoutFlag      = "--init-timeout"
	// omniStartupTimeoutSeconds is the startup budget appended for
	// text-to-speech deploys, which vLLM serves through vLLM-Omni (see
	// docker/inference/vllm/single-node.sh). Omni's own defaults (300s per
	// stage, 600s for the whole orchestrator) are shorter than a cold start of
	// a multi-stage pipeline, where weight loading, torch.compile and CUDA
	// graph capture of the first stage alone can take several minutes and the
	// stage is killed on timeout. Stages initialize sequentially inside the
	// orchestrator startup window, so the stage budget alone is capped by the
	// orchestrator one and both must be raised. The real upper bound is
	// knative's progress-deadline (Model.DeployTimeoutInMin, 60 minutes by
	// default), not the deploy activity timeout: the activity returns after
	// submitting the service without waiting for the pod to become ready.
	omniStartupTimeoutSeconds = "1800"
)

// applyOmniInitTimeouts appends the stage and orchestrator startup budgets for
// text-to-speech deploys. Only single-node GPU vLLM deploys reach the vLLM-Omni
// branch of docker/inference/vllm/single-node.sh; multi-node and PD
// disaggregation start a plain vLLM server that rejects the flags. The cpu, dcu
// and other accelerator images registered under the same vllm framework name
// also reject them, because only the NVIDIA and ROCm images install vllm-omni
// (docker/inference/Dockerfile.vllm and Dockerfile.vllm-amd), so the compute
// type gates the flags too. Explicit values, typically from custom engine
// options, win over the defaults.
func applyOmniInitTimeouts(engineArgs string, deployInfo *database.Deploy, rc runtimeConfig) string {
	if deployInfo.Task != types.TextToSpeech ||
		engineFamily(rc.EngineName) != "vllm" ||
		strings.ToLower(strings.TrimSpace(rc.ComputeType)) != string(types.GPU_TYPE) ||
		!isSingleNodeDeploy(deployInfo) {
		return engineArgs
	}
	// vLLM normalizes underscores to dashes, so accept either spelling. The
	// check is a literal substring test, matching the container entrypoint: it
	// only misfires if another argument's value embeds the flag name.
	if !strings.Contains(engineArgs, omniStageInitTimeoutFlag) &&
		!strings.Contains(engineArgs, "--stage_init_timeout") {
		engineArgs += " " + omniStageInitTimeoutFlag + " " + omniStartupTimeoutSeconds
	}
	if !strings.Contains(engineArgs, omniInitTimeoutFlag) &&
		!strings.Contains(engineArgs, "--init_timeout") {
		engineArgs += " " + omniInitTimeoutFlag + " " + omniStartupTimeoutSeconds
	}
	return engineArgs
}

// isSingleNodeDeploy reports whether the deploy runs on one node without PD
// disaggregation. It mirrors the runner branch condition, which only takes the
// PD path when the config is present and enabled (RunService in
// runner/component/service.go). Malformed hardware is treated as single node
// as a defensive fallback; createDeployRequest already rejects it before this
// runs.
func isSingleNodeDeploy(deployInfo *database.Deploy) bool {
	if deployInfo.PD != nil && deployInfo.PD.Enabled {
		return false
	}
	var hardware types.HardWare
	if err := json.Unmarshal([]byte(deployInfo.Hardware), &hardware); err != nil {
		return true
	}
	return hardware.Replicas <= 1
}

// setEngineArgs composes the ENGINE_ARGS env for a deploy. repoPath
// ("namespace/name") feeds the eagle3 draft registry lookup.
func (a *DeployActivity) setEngineArgs(ctx context.Context, logger log.Logger, envMap map[string]string, deployInfo *database.Deploy, rc runtimeConfig, repoPath string) specDecodeState {
	if len(rc.EngineArgsTemplates) == 0 {
		// Nothing to render, but the omni startup budgets are not template
		// driven and a text-to-speech deploy still needs them.
		if engineArgs := applyOmniInitTimeouts("", deployInfo, rc); engineArgs != "" {
			envMap["ENGINE_ARGS"] = engineArgs
		}
		return specDecodeState{}
	}

	var engineArgs strings.Builder
	argValuesMap, err := utilcommon.JsonStrToMap(deployInfo.EngineArgs)
	engineArgsValid := err == nil
	if err != nil {
		logger.Error("Deploy engine args is invalid json data", "deploy", *deployInfo, "error", err)
	} else {
		alignMultiNodeParallelism(logger, argValuesMap, rc.EngineArgsTemplates, deployInfo)
		for _, arg := range rc.EngineArgsTemplates {
			if arg.Virtual {
				continue
			}
			if slices.Contains(arg.OmitForTasks, string(deployInfo.Task)) {
				// A boolean flag the user disabled would not have been
				// rendered either, so only value-carrying args change behavior.
				if value, ok := argValuesMap[arg.Name]; ok &&
					strings.TrimSpace(value) != strings.TrimSpace(arg.Value) &&
					strings.Contains(arg.Format, "%") {
					logger.Warn("engine arg is not rendered for this task; the user value is ignored",
						"deploy_id", deployInfo.ID, "task", string(deployInfo.Task), "arg", arg.Name)
				}
				continue
			}
			paramValue := arg.Value
			value, ok := argValuesMap[arg.Name]
			if ok {
				// use user input value if its value has changed by user
				paramValue = value
			}
			if arg.OmitWhenDefault && strings.TrimSpace(paramValue) == strings.TrimSpace(arg.Value) {
				continue
			}

			if !strings.Contains(arg.Format, "%") {
				// handle boolean value to do not include this arg
				if slices.Contains(booleanValues, strings.ToLower(strings.TrimSpace(paramValue))) {
					continue
				}
				engineArgs.WriteString(" ")
				engineArgs.WriteString(arg.Format)
			} else {
				if strings.TrimSpace(paramValue) == "" {
					continue
				}
				engineArgs.WriteString(" ")
				fmt.Fprintf(&engineArgs, arg.Format, paramValue)
			}
		}
	}

	// Process tool-calling arguments
	engineArgsStr := engineArgs.String()
	engineArgsStr = applyOmniInitTimeouts(engineArgsStr, deployInfo, rc)
	if len(rc.ToolCallParsers) > 0 &&
		(strings.Contains(engineArgsStr, vllmToolChoiceFlag) || strings.Contains(engineArgsStr, sglangToolParserAuto)) {
		modelArch := a.getModelArchitecture(ctx, deployInfo.RepoID)
		engineArgsStr = applyToolCallParser(logger, engineArgsStr, modelArch, rc.ToolCallParsers)
	}

	var specState specDecodeState
	// eagle3 draft resolution (issue #1489): an explicitly filled
	// spec-draft-model always wins; otherwise consult the static registry
	// (configs/eagle3/models.toml) so users can select eagle3 without knowing
	// the draft repo name. The value must be in place before
	// composeSpeculativeArgs, which refuses eagle3 without a draft model, and
	// is later exported as SPEC_DRAFT_REPO_ID. The revision is stored locally
	// and only written to envMap after compose succeeds (fail-closed: a
	// failed compose must not leak DRAFT_REVISION into the container env).
	var draftRevision string
	if argValuesMap != nil &&
		strings.TrimSpace(argValuesMap[specArgMethod]) == specMethodEagle3 &&
		strings.TrimSpace(argValuesMap[specArgDraftModel]) == "" {
		if entry := lookupEagle3DraftRepo(repoPath); entry != nil {
			logger.Info("eagle3 draft repo resolved from registry",
				"repo", repoPath, "draft_repo", entry.DraftRepo)
			argValuesMap[specArgDraftModel] = entry.DraftRepo
			draftRevision = entry.Revision
		}
	}

	engineArgsStr, specState = composeSpeculativeArgs(logger, speculativeComposeInput{
		EngineArgsStr: engineArgsStr,
		ArgValues:     argValuesMap,
		Runtime:       rc,
		ArchLookup:    func() string { return a.getModelArchitecture(ctx, deployInfo.RepoID) },
	})

	// Automatic MTP injection only applies when the user made no spec-decode
	// choice at all: the template default is "" so an untouched form submits
	// "", while an explicit "off" or unknown method must never be overridden.
	// The feature flag must be on, and this is not a PD disaggregation deploy
	// (prefill/decode shares a hand-tuned ENGINE_ARGS split). Corrupt
	// engine_args JSON must not trigger auto-inject either, because the
	// nil map makes method appear empty (issue #1489 review).
	method := strings.TrimSpace(argValuesMap[specArgMethod])
	if !specState.Active && method == "" && engineArgsValid && a.cfg.AutoSpeculativeDecoding && deployInfo.PD == nil {
		engineArgsStr, specState = autoInjectMTPSpeculativeArgs(logger, speculativeAutoInjectInput{
			EngineArgsStr: engineArgsStr,
			Runtime:       rc,
			MTPMeta: func() (bool, int) {
				metadata, err := a.mds.FindByRepoID(ctx, deployInfo.RepoID)
				if err != nil {
					logger.Warn("Failed to get metadata from database", "error", err, "repo_id", deployInfo.RepoID)
					return false, 0
				}
				return metadata.HasMTPWeights, metadata.NumNextNPredictLayers
			},
			ArchLookup: func() string { return a.getModelArchitecture(ctx, deployInfo.RepoID) },
		})
	}

	// eagle3 draft weights are downloaded by the container entry script before
	// the engine starts (see docker/inference/*/entry.py); the env names match
	// the issue #1489 contract (SPEC_DRAFT_REPO_ID, DRAFT_REVISION).
	if specState.Active && method == specMethodEagle3 {
		if draft := strings.TrimSpace(argValuesMap[specArgDraftModel]); draft != "" {
			envMap["SPEC_DRAFT_REPO_ID"] = draft
		}
		if draftRevision != "" {
			envMap["DRAFT_REVISION"] = draftRevision
		}
	}

	// Issue #1489: enforce-eager disables CUDA graphs and eats most of the
	// speculative speedup; surface the combination instead of failing silently.
	if specState.Active && vllmEnforceEagerEnabled(deployInfo.EngineArgs) {
		logger.Warn("--enforce-eager is enabled together with speculative decoding, which significantly reduces its benefit",
			"deploy_id", deployInfo.ID)
	}
	// Issue #1489: explicitly enabled --async-scheduling combined with
	// speculative decoding can reduce or negate the speedup on conflicting
	// vLLM versions; surface the combination as a server-side warning. ngram is
	// excluded because composition strips the flag (issue #1659), so the
	// combination no longer reaches the engine.
	if specState.Active && method != specMethodNgram && asyncSchedulingEnabled(deployInfo.EngineArgs) {
		logger.Warn("--async-scheduling is explicitly enabled together with speculative decoding, which may reduce its benefit",
			"deploy_id", deployInfo.ID)
	}
	// Issue #1489 review R11: surface a visible skip reason when the user
	// selected a spec-decode method but composition was rejected (fail-closed).
	// The reason is exported as a container env var so operators can see that
	// the user's selection was silently dropped without reading server logs.
	if specState.SkipReason != "" {
		envMap["SPEC_DECODE_SKIP_REASON"] = specState.SkipReason
		logger.Warn("speculative decoding was requested but not applied",
			"deploy_id", deployInfo.ID, "skip_reason", specState.SkipReason)
	}

	logger.Info("makeDeployEnv", "ENGINE_ARGS", engineArgsStr, "ENGINE_ARGS.length", len(engineArgsStr),
		"deployName", deployInfo.DeployName, "deployID", deployInfo.ID)
	envMap["ENGINE_ARGS"] = engineArgsStr

	return specState
}

func (a *DeployActivity) setSpaceEnv(envMap map[string]string, deployInfo *database.Deploy, repoInfo common.RepoInfo) {
	if deployInfo.SpaceID <= 0 {
		return
	}

	// SDK port for space
	switch repoInfo.Sdk {
	case types.GRADIO.Name:
		envMap["port"] = strconv.Itoa(types.GRADIO.Port)
		envMap["SDK"] = types.GRADIO.Name
		envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint
	case types.STREAMLIT.Name:
		envMap["port"] = strconv.Itoa(types.STREAMLIT.Port)
		envMap["SDK"] = types.STREAMLIT.Name
		envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint
	case types.NGINX.Name:
		envMap["port"] = strconv.Itoa(types.NGINX.Port)
		envMap["SDK"] = types.NGINX.Name
		envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint
	case types.DOCKER.Name:
		envMap["SDK"] = types.DOCKER.Name
		envMap["port"] = strconv.Itoa(deployInfo.ContainerPort)
		envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint
	case types.MCPSERVER.Name:
		envMap["port"] = strconv.Itoa(types.MCPSERVER.Port)
		envMap["SDK"] = types.MCPSERVER.Name
		envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint
	default:
		envMap["port"] = strconv.Itoa(types.DefaultContainerPort)
	}
}

func (a *DeployActivity) setInferenceEnv(envMap map[string]string, deployInfo *database.Deploy, hardware types.HardWare, engineVersion string) {
	if deployInfo.Type != types.InferenceType && deployInfo.Type != types.ServerlessType {
		return
	}

	// Runtime framework port for model
	envMap["port"] = strconv.Itoa(deployInfo.ContainerPort)
	envMap["HF_ENDPOINT"] = a.cfg.ModelDownloadEndpoint // "https://hub.opencsg-stg.com/"
	envMap["HF_HUB_OFFLINE"] = "1"
	envMap["HF_TASK"] = string(deployInfo.Task)
	if vllmEnforceEagerEnabled(deployInfo.EngineArgs) {
		envMap["VLLM_ENFORCE_EAGER"] = "1"
	}
	if model := hardware.GetResXPUMode(); model != "" {
		envMap["XPU_MODEL"] = model
	}
	if engineVersion != "" {
		envMap["ENGINE_VERSION"] = engineVersion
	}
}

func (a *DeployActivity) setFinetuneEnv(envMap map[string]string, deployInfo *database.Deploy, accessToken *database.AccessToken) {
	if deployInfo.Type != types.FinetuneType {
		return
	}

	envMap["port"] = strconv.Itoa(deployInfo.ContainerPort)
	envMap["HF_ENDPOINT"], _ = url.JoinPath(a.cfg.ModelDownloadEndpoint, "csg")
	envMap["HF_TOKEN"] = accessToken.Token
	envMap["USE_CSGHUB_MODEL"] = "1"
	envMap["USE_CSGHUB_DATASET"] = "1"
	envMap["JUPYTER_ENABLE_LAB"] = "yes"
	envMap["TERM"] = "xterm-256color"
}

func (a *DeployActivity) setNotebookEnv(envMap map[string]string, deployInfo *database.Deploy) {
	if deployInfo.Type != types.NotebookType {
		return
	}

	envMap["port"] = strconv.Itoa(deployInfo.ContainerPort)
}

func (a *DeployActivity) setContextPathEnv(envMap map[string]string, deployInfo *database.Deploy) {
	if a.cfg.PublicRootDomain != "" {
		return
	}

	if deployInfo.Type == types.FinetuneType || deployInfo.Type == types.NotebookType {
		envMap["CONTEXT_PATH"] = "/endpoint/" + deployInfo.SvcName
	}
	if deployInfo.Type == types.SpaceType {
		envMap["GRADIO_ROOT_PATH"] = "/endpoint/" + deployInfo.SvcName
		envMap["STREAMLIT_SERVER_BASE_URL_PATH"] = "/endpoint/" + deployInfo.SvcName
	}
}

func isLongCatVideoRuntime(runtimeFramework string) bool {
	switch strings.ToLower(strings.TrimSpace(runtimeFramework)) {
	case "longcat-video", "amd-longcat-video":
		return true
	default:
		return false
	}
}

func addLongCatVideoRuntimeEnv(envMap map[string]string, runtimeFramework, taskNamespace string, cfg common.DeployConfig) {
	if !isLongCatVideoRuntime(runtimeFramework) {
		return
	}
	if taskNamespace != "" {
		envMap["LONGCAT_TASK_NAMESPACE"] = taskNamespace
	}
	if cfg.S3PublicBucket == "" {
		return
	}
	envMap["S3_ACCESS_ID"] = cfg.S3AccessID
	envMap["S3_ACCESS_SECRET"] = cfg.S3AccessSecret
	envMap["S3_BUCKET"] = cfg.S3PublicBucket
	envMap["S3_ENDPOINT"] = cfg.S3Endpoint
	envMap["S3_SSL_ENABLED"] = strconv.FormatBool(cfg.S3SSLEnabled)
}

// vllmEnforceEagerEnabled reports whether single-node vLLM should run with --enforce-eager.
// Disabled by default; intended for debugging only — enabling increases decode latency 20-40%.
// Set engine_args "enforce-eager" to enable/true/1 to turn it on.
func vllmEnforceEagerEnabled(engineArgs string) bool {
	if engineArgs == "" {
		return false
	}
	argValuesMap, err := utilcommon.JsonStrToMap(engineArgs)
	if err != nil {
		return false
	}
	value, ok := argValuesMap["enforce-eager"]
	if !ok {
		return false
	}
	switch value {
	case "enable", "true", "1":
		return true
	default:
		return false
	}
}

// asyncSchedulingEnabled reports whether the user explicitly enabled
// async-scheduling. Used to warn when speculative decoding is also active,
// since the combination can reduce or negate the spec-decode speedup.
func asyncSchedulingEnabled(engineArgs string) bool {
	if engineArgs == "" {
		return false
	}
	argValuesMap, err := utilcommon.JsonStrToMap(engineArgs)
	if err != nil {
		return false
	}
	value, ok := argValuesMap["async-scheduling"]
	if !ok {
		return false
	}
	switch value {
	case "enable", "true", "1":
		return true
	default:
		return false
	}
}

const (
	// vLLM enables tool calling with --enable-auto-tool-choice plus a companion --tool-call-parser.
	vllmToolChoiceFlag = "--enable-auto-tool-choice"
	// SGLang enables tool calling with --tool-call-parser alone; "auto" lets the
	// engine detect the parser from the model's chat template.
	sglangToolParserAuto = "--tool-call-parser auto"
)

// applyToolCallParser rewrites tool-calling flags in engine args based on the model architecture.
func applyToolCallParser(logger log.Logger, engineArgsStr, modelArch string, toolCallParsers map[string]string) string {
	switch {
	case strings.Contains(engineArgsStr, vllmToolChoiceFlag):
		if modelArch == "" {
			logger.Warn("Model architecture not found, removing --enable-auto-tool-choice")
			return strings.ReplaceAll(engineArgsStr, vllmToolChoiceFlag, "")
		}
		parser, ok := toolCallParsers[modelArch]
		if !ok {
			logger.Warn("No tool-call-parser found for architecture, using default openai parser", "architecture", modelArch)
			parser = "openai"
		} else {
			logger.Info("Added tool-call-parser", "architecture", modelArch, "parser", parser)
		}
		return strings.Replace(engineArgsStr, vllmToolChoiceFlag, vllmToolChoiceFlag+" --tool-call-parser "+parser, 1)
	case strings.Contains(engineArgsStr, sglangToolParserAuto):
		if parser, ok := toolCallParsers[modelArch]; ok && modelArch != "" {
			logger.Info("Added tool-call-parser", "architecture", modelArch, "parser", parser)
			return strings.Replace(engineArgsStr, sglangToolParserAuto, "--tool-call-parser "+parser, 1)
		}
		// Keep "auto": the engine detects the parser from the chat template and
		// gracefully disables tool calling when detection fails.
		logger.Info("No tool-call-parser mapping for architecture, keeping auto detection", "architecture", modelArch)
		return engineArgsStr
	}
	return engineArgsStr
}

// getModelArchitecture reads the model architecture from metadata
func (a *DeployActivity) getModelArchitecture(ctx context.Context, repoID int64) string {
	logger := a.getLogger(ctx)

	// Get metadata from database
	metadata, err := a.mds.FindByRepoID(ctx, repoID)
	if err != nil {
		logger.Warn("Failed to get metadata from database", "error", err, "repo_id", repoID)
		return ""
	}

	if metadata.Architecture != "" {
		return metadata.Architecture
	}

	logger.Warn("Model architecture not found in metadata", "repo_id", repoID)
	return ""
}

// getHttpCloneURLWithToken
func (a *DeployActivity) getHttpCloneURLWithToken(httpCloneURL, username, token string) string {
	protocolIndex := strings.Index(httpCloneURL, "://")
	if protocolIndex > -1 {
		return fmt.Sprintf("%s%s:%s@%s", httpCloneURL[0:protocolIndex+3], username, token, httpCloneURL[protocolIndex+3:])
	}
	return httpCloneURL
}

// updateUserResourceDeployID
func (a *DeployActivity) updateUserResourceDeployID(ctx context.Context, req *types.RunRequest) error {
	userResource, err := a.urs.FindUserResourcesByOrderDetailId(ctx, req.UserID, req.OrderDetailID)
	if err != nil {
		return fmt.Errorf("failed to find user resource by order detail id: %w", err)
	}

	userResource.DeployId = req.DeployID
	if err := a.urs.UpdateDeployId(ctx, userResource); err != nil {
		return fmt.Errorf("failed to update deploy id for user resource: %w", err)
	}
	return nil
}
