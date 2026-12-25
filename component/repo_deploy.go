package component

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"time"

	"github.com/hashicorp/go-version"
	"opencsg.com/csghub-server/builder/deploy"
	deployStatus "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/loki"
	bldmq "opencsg.com/csghub-server/builder/mq"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// get runtime framework list with type
func (c *repoComponentImpl) ListRuntimeFrameworkWithType(ctx context.Context, deployType int) ([]types.RuntimeFramework, error) {
	frames, err := c.runtimeFrameworksStore.List(ctx, deployType)
	if err != nil {
		return nil, fmt.Errorf("failed to list runtime frameworks, error: %w", err)
	}
	var frameList []types.RuntimeFramework
	for _, frame := range frames {
		frameList = append(frameList, types.RuntimeFramework{
			ID:            frame.ID,
			FrameName:     frame.FrameName,
			FrameVersion:  frame.FrameVersion,
			FrameImage:    frame.FrameImage,
			Enabled:       frame.Enabled,
			ContainerPort: frame.ContainerPort,
			Type:          frame.Type,
			EngineArgs:    frame.EngineArgs,
			ComputeType:   frame.ComputeType,
			DriverVersion: frame.DriverVersion,
		})
	}
	return frameList, nil
}

// get runtime framework list
func (c *repoComponentImpl) ListRuntimeFramework(ctx context.Context, repoType types.RepositoryType, namespace, name string, deployType int) ([]types.RuntimeFramework, error) {
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}
	archs := repo.Archs()
	originName := repo.OriginName()
	format := repo.Format()
	frames, err := c.runtimeFrameworksStore.ListByArchsNameAndType(ctx, originName, format, archs, deployType)
	if err != nil {
		return nil, fmt.Errorf("failed to list runtime frameworks, error: %w", err)
	}
	frames = filterFramesForTypedDecisions(repo.Tags, frames)
	var frameList []types.RuntimeFramework
	for _, modelFrame := range frames {
		frameList = append(frameList, types.RuntimeFramework{
			ID:            modelFrame.ID,
			FrameName:     modelFrame.FrameName,
			FrameVersion:  modelFrame.FrameVersion,
			FrameImage:    modelFrame.FrameImage,
			Enabled:       modelFrame.Enabled,
			ContainerPort: modelFrame.ContainerPort,
			EngineArgs:    modelFrame.EngineArgs,
			ComputeType:   modelFrame.ComputeType,
			DriverVersion: modelFrame.DriverVersion,
			Description:   modelFrame.Description,
			Type:          modelFrame.Type,
		})
	}
	return frameList, nil
}

func (c *repoComponentImpl) ListRuntimeFrameworkV2(ctx context.Context, repoType types.RepositoryType, namespace, name string, deployType int) ([]types.RuntimeFrameworkV2, error) {
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}
	archs := repo.Archs()
	originName := repo.OriginName()
	format := repo.Format()
	frames, err := c.runtimeFrameworksStore.ListByArchsNameAndType(ctx, originName, format, archs, deployType)
	if err != nil {
		return nil, fmt.Errorf("failed to list runtime frameworks, error: %w", err)
	}
	frames = filterFramesForTypedDecisions(repo.Tags, frames)
	// Map frame id to the version recorded in the database (config
	// engine_version). Unlike the image tag, engine_version strips
	// hardware/variant suffixes such as -cpu, -cu118, and -dtk25.04,
	// so variants of the same release compare equal and keep store order
	// instead of competing with the releases they derive from.
	dbVersions := make(map[int64]string, len(frames))
	for _, f := range frames {
		dbVersions[f.ID] = f.FrameVersion
	}
	frameList := c.groupRuntimeFrameworks(frames, dbVersions)
	// when deploy_type=1 (inference), put vllm first if present
	if deployType == types.InferenceType {
		for i, f := range frameList {
			if f.FrameName == string(types.VLLM) && i > 0 {
				// shift vllm to index 0 without allocating new slice
				for j := i; j > 0; j-- {
					frameList[j], frameList[j-1] = frameList[j-1], frameList[j]
				}
				break
			}
		}
	}
	return frameList, nil
}

// groupRuntimeFrameworks groups frames by engine name and sorts each
// group's versions newest first by the database frame_version
// (engine_version). Frames whose GPU driver version exceeds the system
// driver version are dropped. Group order follows first-seen store order.
func (c *repoComponentImpl) groupRuntimeFrameworks(frames []database.RuntimeFramework, dbVersions map[int64]string) []types.RuntimeFrameworkV2 {
	var frameList []types.RuntimeFrameworkV2
	for _, modelFrame := range frames {
		if driverTooNew(modelFrame, c.config.Runner.SystemCUDAVersion) {
			continue
		}
		exist, index := c.checkFrameNameExist(modelFrame.FrameName, frameList)
		if !exist {
			frameList = append(frameList, types.RuntimeFrameworkV2{
				ID:        modelFrame.FrameName,
				FrameName: modelFrame.FrameName,
			})
			index = len(frameList) - 1
		}
		frameVersion := strings.Split(modelFrame.FrameImage, ":")[1]
		frameList[index].Versions = append(frameList[index].Versions, types.RuntimeFramework{
			ID:            modelFrame.ID,
			FrameName:     modelFrame.FrameName,
			FrameVersion:  frameVersion,
			FrameImage:    modelFrame.FrameImage,
			Enabled:       modelFrame.Enabled,
			ContainerPort: modelFrame.ContainerPort,
			EngineArgs:    modelFrame.EngineArgs,
			ComputeType:   modelFrame.ComputeType,
			DriverVersion: modelFrame.DriverVersion,
			Description:   modelFrame.Description,
			Type:          modelFrame.Type,
		})
		if !slices.Contains(frameList[index].ComputeTypes, modelFrame.ComputeType) {
			frameList[index].ComputeTypes = append(frameList[index].ComputeTypes, modelFrame.ComputeType)
		}

	}
	// sort versions of each framework group newest first so clients can
	// default to the latest version. Sorting keys on the database
	// frame_version; sort only within groups because sorting the whole
	// frameList would reorder the framework groups themselves.
	for i := range frameList {
		slices.SortStableFunc(frameList[i].Versions, func(a, b types.RuntimeFramework) int {
			return compareVersionTagsDesc(dbVersions[a.ID], dbVersions[b.ID])
		})
	}
	return frameList
}

// check if the frame name is in the list
func (c *repoComponentImpl) checkFrameNameExist(frameName string, frameList []types.RuntimeFrameworkV2) (bool, int) {
	for index, frame := range frameList {
		if frameName == frame.FrameName {
			return true, index
		}
	}
	return false, 0
}

var versionTokenPattern = regexp.MustCompile(`\d+|\D+`)

// compareVersionTagsDesc compares image-tag style version strings newest
// first. Digit runs compare numerically and text runs lexicographically,
// ignoring a leading "v", so tags like "v0.31.0", "0.25.0", "2.4",
// "rocm7.2.3_vllm_0.31.0", and "25.12-py3" order by version magnitude
// instead of lexicographically. Equal versions keep input order; version
// segments that are not digits compare lexicographically.
func compareVersionTagsDesc(a, b string) int {
	trimLeadingV := func(s string) string {
		s = strings.TrimPrefix(s, "v")
		return strings.TrimPrefix(s, "V")
	}
	aTokens := versionTokenPattern.FindAllString(trimLeadingV(a), -1)
	bTokens := versionTokenPattern.FindAllString(trimLeadingV(b), -1)
	for i := 0; i < len(aTokens) && i < len(bTokens); i++ {
		aNum, aErr := strconv.Atoi(aTokens[i])
		bNum, bErr := strconv.Atoi(bTokens[i])
		if aErr == nil && bErr == nil {
			if c := cmp.Compare(aNum, bNum); c != 0 {
				return -c
			}
			continue
		}
		if c := strings.Compare(aTokens[i], bTokens[i]); c != 0 {
			return -c
		}
	}
	return -cmp.Compare(len(aTokens), len(bTokens))
}

// driverTooNew reports whether a GPU frame needs a newer driver than the system
// reports. Unparseable versions stay eligible instead of being dropped, which
// would hide images the previous lookup returned.
func driverTooNew(frame database.RuntimeFramework, systemDriverVersion string) bool {
	if systemDriverVersion == "" || frame.ComputeType != string(types.ResourceTypeGPU) {
		return false
	}
	frameDriverVersion, err := version.NewVersion(frame.DriverVersion)
	if err != nil {
		return false
	}
	systemVersion, err := version.NewVersion(systemDriverVersion)
	if err != nil {
		return false
	}
	return frameDriverVersion.GreaterThan(systemVersion)
}

// filterFramesForTypedDecisions drops engine images that would be labelled
// typed-decisions without serving the SystemOne API, which leaves a decision
// model that reports ready but fails every decision call.
func filterFramesForTypedDecisions(tags []database.Tag, frames []database.RuntimeFramework) []database.RuntimeFramework {
	if !isTypedDecisionModel(tags) {
		return frames
	}
	return slices.DeleteFunc(frames, frameLacksSystemOneSupport)
}

// CreateRuntimeFramework requires an authorized administrator request.
func (c *repoComponentImpl) CreateRuntimeFramework(ctx context.Context, req *types.RuntimeFrameworkReq) (*types.RuntimeFramework, error) {
	_, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("cannot find user for runtime framework, %w", err)
	}
	if !types.IsAdminAuthorized(ctx) {
		return nil, errorx.ErrForbiddenMsg("need admin permission for runtime framework")
	}
	newFrame := database.RuntimeFramework{
		FrameName:     req.FrameName,
		FrameVersion:  req.FrameVersion,
		FrameImage:    req.FrameImage,
		Enabled:       req.Enabled,
		ContainerPort: req.ContainerPort,
		ComputeType:   req.ComputeType,
		Type:          req.Type,
		EngineArgs:    req.EngineArgs,
	}
	_, err = c.runtimeFrameworksStore.Add(ctx, newFrame)
	if err != nil {
		return nil, fmt.Errorf("failed to create runtime framework, error: %w", err)
	}
	frame := &types.RuntimeFramework{
		FrameName:     req.FrameName,
		FrameVersion:  req.FrameVersion,
		FrameImage:    req.FrameImage,
		Enabled:       req.Enabled,
		ContainerPort: req.ContainerPort,
		Type:          req.Type,
		EngineArgs:    req.EngineArgs,
		ComputeType:   req.ComputeType,
		DriverVersion: req.DriverVersion,
	}
	return frame, nil
}

// UpdateRuntimeFramework requires an authorized administrator request.
func (c *repoComponentImpl) UpdateRuntimeFramework(ctx context.Context, id int64, req *types.RuntimeFrameworkReq) (*types.RuntimeFramework, error) {
	_, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("cannot find user for runtime framework, %w", err)
	}
	if !types.IsAdminAuthorized(ctx) {
		return nil, errorx.ErrForbiddenMsg("need admin permission for runtime framework")
	}
	newFrame := database.RuntimeFramework{
		ID:            id,
		FrameName:     req.FrameName,
		FrameVersion:  req.FrameVersion,
		FrameImage:    req.FrameImage,
		Enabled:       req.Enabled,
		ContainerPort: req.ContainerPort,
		Type:          req.Type,
		EngineArgs:    req.EngineArgs,
	}
	frame, err := c.runtimeFrameworksStore.Update(ctx, newFrame)
	if err != nil {
		return nil, fmt.Errorf("failed to update runtime frameworks, error: %w", err)
	}
	return &types.RuntimeFramework{
		ID:            frame.ID,
		FrameName:     frame.FrameName,
		FrameVersion:  frame.FrameVersion,
		FrameImage:    frame.FrameImage,
		Enabled:       frame.Enabled,
		ContainerPort: frame.ContainerPort,
		Type:          req.Type,
		EngineArgs:    req.EngineArgs,
	}, nil
}

// DeleteRuntimeFramework requires an authorized administrator request.
func (c *repoComponentImpl) DeleteRuntimeFramework(ctx context.Context, currentUser string, id int64) error {
	_, err := c.userStore.FindByUsername(ctx, currentUser)
	if err != nil {
		return fmt.Errorf("cannot find user for runtime framework, %w", err)
	}
	if !types.IsAdminAuthorized(ctx) {
		return errorx.ErrForbiddenMsg("need admin permission for runtime framework")
	}
	frame, err := c.runtimeFrameworksStore.FindByID(ctx, id)
	if err != nil {
		return fmt.Errorf("failed to find runtime frameworks, error: %w", err)
	}
	err = c.runtimeFrameworksStore.Delete(ctx, *frame)
	return err
}

// generate endpoint
func (c *repoComponentImpl) GenerateEndpoint(ctx context.Context, deploy *database.Deploy) (string, string) {
	var endpoint string
	provider := ""
	cls, err := c.clusterInfoStore.ByClusterID(ctx, deploy.ClusterID)
	zone := ""
	if err != nil {
		slog.Warn("Get cluster with error", slog.Any("error", err))
	} else {
		zone = cls.Zone
		provider = cls.Provider
	}
	if len(deploy.SvcName) > 0 && deploy.Status == deployStatus.Running {
		// todo: zone.provider.endpoint to support multi-zone, multi-provider
		regionDomain := ""
		if len(zone) > 0 && len(provider) > 0 {
			regionDomain = fmt.Sprintf(".%s.%s", zone, provider)
		}
		if c.publicRootDomain == "" {
			endpoint, _ = url.JoinPath(c.serverBaseUrl, "endpoint", deploy.SvcName)
			endpoint = strings.Replace(endpoint, "http://", "", 1)
			endpoint = strings.Replace(endpoint, "https://", "", 1)
		} else {
			endpoint = fmt.Sprintf("%s%s.%s", deploy.SvcName, regionDomain, c.publicRootDomain)
		}

	}

	return endpoint, provider
}

// check access repo permission by repo id
func (c *repoComponentImpl) AllowAccessByRepoID(ctx context.Context, repoID int64, username string) (bool, error) {
	r, err := c.repoStore.FindById(ctx, repoID)
	if err != nil {
		return false, fmt.Errorf("failed to get repository by repo_id: %d, %w", repoID, err)
	}
	if r == nil {
		return false, fmt.Errorf("invalid repository by repo_id: %d", repoID)
	}
	fields := strings.Split(r.Path, "/")
	return c.AllowReadAccess(ctx, r.RepositoryType, fields[0], fields[1], username)
}

// check access endpoint for rproxy. Public endpoints require an authenticated
// user (any valid user access token per issue csghub-portal#3416). Private
// endpoints require the owner, an organization member, or a caller identified
// by an organization token for the owner namespace.
func (c *repoComponentImpl) AllowAccessEndpoint(ctx context.Context, currentUser string, deploy *database.Deploy) (bool, error) {
	if currentUser == "" {
		return false, nil
	}
	if deploy.SecureLevel == types.EndpointPublic {
		// public endpoint, any authenticated user
		return true, nil
	}
	if deploy.UserID == 0 {
		return false, fmt.Errorf("deploy %d has no owner", deploy.ID)
	}
	owner, err := c.userStore.FindByID(ctx, deploy.UserID)
	if err != nil && !(deploy.OwnerNamespace != "" && errors.Is(err, sql.ErrNoRows)) {
		return false, fmt.Errorf("failed to find deploy owner %d, %w", deploy.UserID, err)
	}
	if err == nil && owner.Username == currentUser {
		return true, nil
	}
	if deploy.OwnerNamespace != "" {
		allowed, err := c.CheckCurrentUserPermission(ctx, currentUser, deploy.OwnerNamespace, rebac.NamespaceCanRead)
		slog.InfoContext(ctx, "check endpoint can read access",
			slog.String("namespace", deploy.OwnerNamespace),
			slog.Any("currentUser", currentUser),
			slog.Bool("allowed", allowed), slog.Any("err", err))
		if err != nil {
			return false, fmt.Errorf("failed to check namespace read permission, %w", err)
		}
		if allowed {
			return true, nil
		}
	}
	// Finetune shares are strictly read-only (view_finetune): never expose rproxy
	// access to the Finetune container's LLaMA-Factory WebUI or JupyterLab.
	if deploy.Type != types.InferenceType && deploy.Type != types.NotebookType {
		return false, nil
	}
	shareRes, shareErr := c.resolveSharedDeployAccess(ctx, currentUser, deploy)
	if shareErr != nil {
		return false, fmt.Errorf("failed to check deploy share permission, %w", shareErr)
	}
	return shareRes.Allowed, nil
}

// check access deploy permission
func (c *repoComponentImpl) AllowAccessDeploy(ctx context.Context, req types.DeployActReq) (bool, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return false, fmt.Errorf("failed to find repo, error: %w", err)
	}
	if repo == nil {
		return false, fmt.Errorf("failed to find %s repo %s/%s", req.RepoType, req.Namespace, req.Name)
	}
	deploy, err := c.deployTaskStore.GetDeployByID(ctx, req.DeployID)
	if err != nil {
		return false, fmt.Errorf("fail to get deploy by ID: %v, %w", req.DeployID, err)
	}
	if deploy == nil || deploy.Status == deployStatus.Deleted {
		return false, errorx.ErrDatabaseNoRows
	}
	if req.DeployType == types.ServerlessType {
		return c.checkAccessDeployForServerless(ctx, repo.ID, req.CurrentUser, deploy)
	} else {
		return c.checkAccessDeployForUser(ctx, repo.ID, req.CurrentUser, deploy)
	}
}

// CheckDeployPermissionForUser verifies read access on a deploy and returns
// the acting user together with the deploy. Dedicated instances follow the
// issue csghub-portal#3416 rules: the owner and organization members with read
// permission may view an instance; system administrators and unrelated users
// have no implicit access. Legacy deploys without owner_namespace keep the
// creator/admin/same-org fallback.
func (c *repoComponentImpl) CheckDeployPermissionForUser(ctx context.Context, deployReq types.DeployActReq) (*database.User, *database.Deploy, error) {
	return c.getDeployForAccess(ctx, deployReq.CurrentUser, deployReq.DeployID, types.DeployAccessRead)
}

// checkDeployPermissionForServerless requires an authorized administrator request.
func (c *repoComponentImpl) checkDeployPermissionForServerless(ctx context.Context, deployReq types.DeployActReq) (*database.User, *database.Deploy, error) {
	user, err := c.userStore.FindByUsername(ctx, deployReq.CurrentUser)
	if err != nil {
		return nil, nil, fmt.Errorf("deploy permission check user failed, %w", err)
	}
	if !types.IsAdminAuthorized(ctx) {
		return nil, nil, errorx.ErrForbiddenMsg("need admin permission for Serverless deploy")
	}
	deploy, err := c.deployTaskStore.GetDeployByID(ctx, deployReq.DeployID)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get serverless deploy:%v, %w", deployReq.DeployID, err)
	}
	if deploy == nil {
		return nil, nil, fmt.Errorf("do not found serverless deploy %v", deployReq.DeployID)
	}
	if deploy.Type != types.ServerlessType {
		return nil, nil, errorx.ErrForbiddenMsg("deployment is not a Serverless instance")
	}
	return &user, deploy, nil
}

func (c *repoComponentImpl) ListDeploy(ctx context.Context, repoType types.RepositoryType, namespace, name, currentUser string) ([]types.DeployRequest, error) {
	user, err := c.userStore.FindByUsername(ctx, currentUser)
	if err != nil {
		return nil, errors.New("user does not exist")
	}
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		slog.Error("Failed to query deploy", slog.Any("error", err), slog.Any("repotype", repoType), slog.Any("namespace", namespace), slog.Any("name", name))
		return nil, errors.New("invalid repository for query parameters")
	}
	if repo == nil {
		slog.Error("nothing found for deploys", slog.Any("repotype", repoType), slog.Any("namespace", namespace), slog.Any("name", name))
		return nil, errors.New("nothing found for deploys")
	}
	deploys, err := c.deployTaskStore.ListDeploy(ctx, repoType, repo.ID, user.ID, user.Username)
	if err != nil {
		return nil, errors.New("fail to list user deploys")
	}
	var resDeploys []types.DeployRequest
	for _, deploy := range deploys {
		resDeploys = append(resDeploys, types.DeployRequest{
			DeployID:         deploy.ID,
			DeployName:       deploy.DeployName,
			RepoID:           deploy.RepoID,
			SvcName:          deploy.SvcName,
			Status:           deployStatusCodeToString(deploy.Status),
			Hardware:         deploy.Hardware,
			Env:              deploy.Env,
			RuntimeFramework: deploy.RuntimeFramework,
			ImageID:          deploy.ImageID,
			MinReplica:       deploy.MinReplica,
			MaxReplica:       deploy.MaxReplica,
			GitBranch:        deploy.GitBranch,
			ClusterID:        deploy.ClusterID,
			SecureLevel:      deploy.SecureLevel,
			CreatedAt:        deploy.CreatedAt,
			UpdatedAt:        deploy.UpdatedAt,
			Task:             string(deploy.Task),
			EngineArgs:       deploy.EngineArgs,
		})
	}
	return resDeploys, nil
}

// DeleteDeploy applies Serverless administration or ordinary deployment access before cleanup.
func (c *repoComponentImpl) DeleteDeploy(ctx context.Context, delReq types.DeployActReq) error {
	repoPath := ""
	if delReq.DeployType == types.ServerlessType {
		repo, err := c.repoStore.FindByPath(ctx, delReq.RepoType, delReq.Namespace, delReq.Name)
		if err != nil {
			return fmt.Errorf("failed to find repo for serverless, %w", err)
		}
		repoPath = repo.Path
		d, err := c.deployTaskStore.GetServerlessDeployByRepID(ctx, repo.ID)
		if err != nil {
			return fmt.Errorf("failed to get deploy for serverless, %w", err)
		}
		if d != nil {
			delReq.DeployID = d.ID
		} else {
			return fmt.Errorf("no deploy found for serverless type")
		}
	}
	// Serverless administration follows its route grant, independently of the creator's namespace.
	var deploy *database.Deploy
	var err error
	if delReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, delReq)
	} else {
		_, deploy, err = c.getDeployForAccess(ctx, delReq.CurrentUser, delReq.DeployID, types.DeployAccessOperate)
	}
	if err != nil {
		return err
	}

	// delete service
	deployRepo := types.DeployRequest{
		SpaceID:   0,
		DeployID:  delReq.DeployID,
		Namespace: delReq.Namespace,
		Name:      delReq.Name,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}
	// purge service
	err = c.deployer.Purge(ctx, deployRepo)
	if err != nil {
		// fail to purge deploy instance, maybe service is gone
		slog.Warn("purge deploy instance", slog.Any("error", err))
	}

	exist, err := c.deployer.Exist(ctx, deployRepo)
	if err != nil {
		//add deploy id and repo in the log
		slog.Warn("failed to check deploy instance exist in remote cluster, will delete deploy instance in database", slog.Any("deploy id", delReq.DeployID), slog.Any("repo", deployRepo.Name))
	}

	if exist && err == nil {
		// fail to delete service
		return errors.New("failed to delete service")
	}

	// update database deploy. The store matches the deploy by id and repo
	// only, so organization write members can delete instances they did not
	// create
	if delReq.DeployType == types.ServerlessType {
		err = c.deployTaskStore.DeleteDeployNow(ctx, delReq.DeployID)
	} else {
		err = c.deployTaskStore.DeleteDeploy(ctx, types.RepositoryType(delReq.RepoType), deploy.RepoID, delReq.DeployID)
	}

	if err != nil {
		return fmt.Errorf("failed to remove deploy instance %d error: %w", delReq.DeployID, err)
	}

	// Publish upstream sync delete event.
	publishDeployUpstreamSyncEvent(ctx, bldmq.DeployUpstreamSyncDeleteSubject, delReq.DeployID)

	if delReq.DeployType == types.ServerlessType {
		llmID := fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, repoPath)
		// Off-line the corresponding price info
		pDelReq := types.AcctPriceOffLineReq{
			SkuType:    types.SKUCSGHub,
			ResourceID: llmID,
		}
		_, err = c.accountingComponent.OffLinePrice(ctx, pDelReq)
		if err != nil {
			slog.WarnContext(ctx, "off-line price failed for delete serverless",
				slog.Any("err", err), slog.Any("deployid", delReq.DeployID), slog.Any("delReq", pDelReq))
		}
	}

	// release resource if it's a order case
	if deploy.OrderDetailID != 0 {
		ur, err := c.userResourcesStore.FindUserResourcesByOrderDetailId(ctx, deploy.UserUUID, deploy.OrderDetailID)
		if err != nil {
			return fmt.Errorf("failed to find user resource, %w", err)
		}
		ur.DeployId = 0
		err = c.userResourcesStore.UpdateDeployId(ctx, ur)
		if err != nil {
			return fmt.Errorf("failed to release resource, %w", err)
		}

	}

	return err
}

func (c *repoComponentImpl) DeployDetail(ctx context.Context, detailReq types.DeployActReq) (*types.DeployRequest, error) {
	var (
		deploy      *database.Deploy
		shareAccess *types.InstanceShareAccess
		err         error
	)
	if detailReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, detailReq)
	} else {
		_, deploy, shareAccess, err = c.getDeployReadAccessWithShare(ctx, detailReq, func(deployType int) bool {
			return detailReq.RepoType == types.ModelRepo && (deployType == types.InferenceType || deployType == types.FinetuneType)
		})
	}
	if err != nil {
		return nil, err
	}

	actualReplica, desiredReplica, instList := c.queryDeployReplica(ctx, detailReq, deploy)

	deploy.StatusUpdateAt = time.Now()

	endpoint, _ := c.GenerateEndpoint(ctx, deploy)

	endpointPrivate := deploy.SecureLevel != types.EndpointPublic
	proxyEndPoint := ""
	if deploy.Type == types.FinetuneType {
		proxyEndPoint = endpoint + "/proxy/7860/"
	}
	repoPath := strings.TrimPrefix(deploy.GitPath, string(detailReq.RepoType)+"s_")

	varMap, err := common.JsonStrToMap(deploy.Variables)
	if err != nil {
		return nil, fmt.Errorf("failed to convert variables to map, error: %w", err)
	}
	var entrypoint string
	val, exist := varMap[types.GGUFEntryPoint]
	if exist {
		entrypoint = val
	}

	// Check if engine_args contains tool-call-parser parameter
	supportFunctionCall := strings.Contains(deploy.EngineArgs, "tool-call-parser")

	resDeploy := types.DeployRequest{
		DeployID:            deploy.ID,
		DeployName:          deploy.DeployName,
		RepoID:              deploy.RepoID,
		SvcName:             deploy.SvcName,
		Status:              deployStatusCodeToString(deploy.Status),
		Hardware:            deploy.Hardware,
		Env:                 deploy.Env,
		RuntimeFramework:    deploy.RuntimeFramework,
		ImageID:             deploy.ImageID,
		MinReplica:          deploy.MinReplica,
		MaxReplica:          deploy.MaxReplica,
		GitBranch:           deploy.GitBranch,
		ClusterID:           deploy.ClusterID,
		SecureLevel:         deploy.SecureLevel,
		CreatedAt:           deploy.CreatedAt,
		UpdatedAt:           deploy.UpdatedAt,
		Endpoint:            endpoint,
		ActualReplica:       actualReplica,
		DesiredReplica:      desiredReplica,
		Instances:           instList,
		Private:             endpointPrivate,
		Path:                repoPath,
		Type:                deploy.Type,
		ProxyEndpoint:       proxyEndPoint,
		SKU:                 deploy.SKU,
		Task:                string(deploy.Task),
		EngineArgs:          deploy.EngineArgs,
		Variables:           deploy.Variables,
		Entrypoint:          entrypoint,
		Reason:              deploy.Reason,
		Message:             deploy.Message,
		SupportFunctionCall: supportFunctionCall,
		UserUUID:            deploy.UserUUID,
		OwnerNamespace:      deploy.OwnerNamespace,
	}
	resDeploy.PD = deploy.PD

	// Attach the aigateway llm_config (if any) for serverless/inference detail
	// pages. The lookup joins llm_configs so a deleted config yields no id.
	c.attachUpstreamLLMConfigID(ctx, detailReq.DeployType, &resDeploy)
	if shareAccess != nil {
		SanitizeDeployForShare(&resDeploy, shareAccess)
	}

	return &resDeploy, nil
}

// attachUpstreamLLMConfigID retrieves the upstream AI Gateway LLM configuration associated with the deployment
// and populates the LLMConfigID into resDeploy (using an in-place pointer update). This applies only to
// deployment types that synchronize with upstream services (e.g., serverless, inference).
// It performs an INNER JOIN with llm_configs; deleted configurations are not populated.
// Query failures trigger only a warning/degradation—this field is populated on a best-effort basis
// to ensure the details request itself does not fail.
func (c *repoComponentImpl) attachUpstreamLLMConfigID(ctx context.Context, deployType int, resDeploy *types.DeployRequest) {
	if !types.DeployTypeSyncsUpstream(deployType) {
		return
	}
	llmConfigID, err := c.upstreamStore.GetLLMConfigIDBySourceID(
		ctx, types.UpstreamSourceCSGHubDeploy, resDeploy.DeployID)
	if err != nil {
		slog.WarnContext(ctx, "failed to resolve llm_config for deploy",
			slog.Any("deployId", resDeploy.DeployID), slog.Any("error", err))
		return
	}
	if llmConfigID > 0 {
		resDeploy.LLMConfigID = llmConfigID
	}
}

func (c *repoComponentImpl) queryDeployReplica(ctx context.Context, detailReq types.DeployActReq, deploy *database.Deploy) (int, int, []types.Instance) {
	ok, err := c.deployer.CheckClusterHealthy(ctx, deploy.ClusterID)
	if !ok || err != nil {
		slog.WarnContext(ctx, "failed to check cluster healthy", slog.Any("cluster id", deploy.ClusterID), slog.Any("error", err))
		return 0, 0, []types.Instance{}
	}

	req := types.DeployRequest{
		DeployID:  deploy.ID,
		SpaceID:   deploy.SpaceID,
		ModelID:   deploy.ModelID,
		Namespace: detailReq.Namespace,
		Name:      detailReq.Name,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}
	actualReplica, desiredReplica, instList, err := c.deployer.GetReplica(ctx, req)
	if err != nil {
		slog.WarnContext(ctx, "failed to get deploy replica from runner", slog.Any("req", req), slog.Any("error", err))
	}

	return actualReplica, desiredReplica, instList
}

func deployStatusCodeToString(code int) string {
	// Pending    = 0
	// DeployBuildPending    = 10
	// DeployBuildInProgress = 11
	// DeployBuildFailed     = 12
	// DeployBuildSucceed    = 13
	// DeployBuildSkip       = 14
	//
	// DeployPrepareToRun = 20
	// DeployStartUp      = 21
	// DeployRunning      = 22
	// DeployRunTimeError = 23
	// DeployStopped      = 26
	// DeployRunDeleted   = 27 // end user trigger delete action for deploy

	// simplified status for frontend show
	var txt string
	switch code {
	case 0:
		txt = SpaceStatusPending
	case 10:
		txt = SpaceStatusBuilding // need to change it to queue? This requires UI modification as well
	case 11:
		txt = SpaceStatusBuilding
	case 12:
		txt = SpaceStatusBuildFailed
	case 13:
		txt = SpaceStatusDeploying
	case 20:
		txt = SpaceStatusDeploying
	case 21:
		txt = SpaceStatusDeployFailed
	case 22:
		txt = SpaceStatusDeploying
	case 23:
		txt = SpaceStatusRunning
	case 24:
		txt = SpaceStatusRuntimeError
	case 25:
		txt = SpaceStatusSleeping
	case 26:
		txt = SpaceStatusStopped
	case 27:
		txt = RepoStatusDeleted
	case 28:
		txt = ResourceUnhealthy
	default:
		txt = SpaceStatusStopped
	}
	return txt
}

func (c *repoComponentImpl) DeployInstanceLogs(ctx context.Context, logReq types.DeployActReq) (*deploy.MultiLogReader, error) {
	var (
		deploy      *database.Deploy
		shareAccess *types.InstanceShareAccess
		err         error
	)
	if logReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, logReq)
	} else {
		_, deploy, shareAccess, err = c.getDeployReadAccessWithShare(ctx, logReq, func(deployType int) bool {
			return logReq.RepoType == types.ModelRepo && logReq.DeployType == types.FinetuneType && deployType == types.FinetuneType
		})
	}

	if err != nil {
		return nil, err
	}
	if shareAccess == nil {
		if err := c.verifyDeployRepoMatch(ctx, logReq, deploy); err != nil {
			return nil, err
		}
	}
	return c.deployer.InstanceLogs(ctx, types.DeployRequest{
		DeployID:     deploy.ID,
		SpaceID:      deploy.SpaceID,
		ModelID:      deploy.ModelID,
		Namespace:    logReq.Namespace,
		Name:         logReq.Name,
		ClusterID:    deploy.ClusterID,
		SvcName:      deploy.SvcName,
		InstanceName: logReq.InstanceName,
		Since:        logReq.Since,
		CommitID:     logReq.CommitID,
		Limit:        logReq.Limit,
	})
}

func (c *repoComponentImpl) DeployInstanceLastLogs(ctx context.Context, logReq types.DeployActReq) (*loki.LokiStream, error) {
	var (
		deploy      *database.Deploy
		shareAccess *types.InstanceShareAccess
		err         error
	)
	if logReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, logReq)
	} else {
		_, deploy, shareAccess, err = c.getDeployReadAccessWithShare(ctx, logReq, func(deployType int) bool {
			return logReq.RepoType == types.ModelRepo && logReq.DeployType == types.FinetuneType && deployType == types.FinetuneType
		})
	}

	if err != nil {
		return nil, err
	}
	if shareAccess == nil {
		if err := c.verifyDeployRepoMatch(ctx, logReq, deploy); err != nil {
			return nil, err
		}
	}

	lokiResp, err := c.deployer.InstanceLastLogs(ctx, types.DeployRequest{
		DeployID:     deploy.ID,
		SpaceID:      deploy.SpaceID,
		ModelID:      deploy.ModelID,
		Namespace:    logReq.Namespace,
		Name:         logReq.Name,
		ClusterID:    deploy.ClusterID,
		SvcName:      deploy.SvcName,
		InstanceName: logReq.InstanceName,
		Since:        logReq.Since,
		Limit:        logReq.Limit,
		CommitID:     logReq.CommitID,
	})
	if err != nil {
		return nil, err
	}

	var mergedValues [][]string
	for _, stream := range lokiResp.Data.Result {
		mergedValues = append(mergedValues, stream.Values...)
	}

	slices.SortFunc(mergedValues, func(a, b []string) int {
		aTs, err1 := strconv.ParseInt(a[0], 10, 64)
		bTs, err2 := strconv.ParseInt(b[0], 10, 64)
		if err1 != nil || err2 != nil {
			slog.WarnContext(ctx, "parse timestamp failed in query instance log",
				slog.Any("err", err1), slog.Any("err2", err2))
		}
		return int(aTs - bTs)
	})

	return &loki.LokiStream{
		Stream: map[string]string{
			"count": fmt.Sprintf("%d", len(mergedValues)),
		},
		Values: mergedValues,
	}, nil
}

func (c *repoComponentImpl) verifySharedDeployRepoMatch(ctx context.Context, req types.DeployActReq, deploy *database.Deploy) error {
	if req.RepoType != types.ModelRepo || deploy == nil || deploy.RepoID <= 0 || req.Namespace == "" || req.Name == "" {
		return fmt.Errorf("invalid deploy found: %w", errorx.ErrForbidden)
	}
	err := c.matchDeployRepo(ctx, req, deploy)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return fmt.Errorf("invalid deploy found: %w", errorx.ErrForbidden)
	}
	return err
}

func (c *repoComponentImpl) verifyDeployRepoMatch(ctx context.Context, req types.DeployActReq, deploy *database.Deploy) error {
	if req.DeployType != types.FinetuneType || deploy == nil || deploy.RepoID <= 0 || req.Namespace == "" || req.Name == "" {
		return nil
	}
	return c.matchDeployRepo(ctx, req, deploy)
}

func (c *repoComponentImpl) matchDeployRepo(ctx context.Context, req types.DeployActReq, deploy *database.Deploy) error {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errorx.ErrDatabaseNoRows) {
			return errorx.ErrDatabaseNoRows
		}
		return fmt.Errorf("failed to find repo %s/%s: %w", req.Namespace, req.Name, err)
	}
	if repo == nil || deploy.RepoID != repo.ID {
		return fmt.Errorf("invalid deploy found: %w", errorx.ErrForbidden)
	}
	return nil
}

// common check function for apiserver and rproxy
func (c *repoComponentImpl) checkAccessDeployForUser(ctx context.Context, repoID int64, currentUser string, deploy *database.Deploy) (bool, error) {
	user, err := c.userStore.FindByUsername(ctx, currentUser)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, errorx.ErrUserNotFound) {
			return false, fmt.Errorf("user does not exist: %w", errorx.ErrUserNotFound)
		}
		return false, fmt.Errorf("find user %q: %w", currentUser, err)
	}
	if deploy.RepoID != repoID {
		return false, fmt.Errorf("invalid deploy found: %w", errorx.ErrForbidden)
	}
	if deploy.UserID == user.ID {
		return true, nil
	}
	// Serverless deployments are platform-managed: an authorized platform
	// administrator may read any of them without namespace access.
	if deploy.Type == types.ServerlessType && types.IsAdminAuthorized(ctx) {
		return true, nil
	}
	if deploy.OwnerNamespace == "" {
		// space deploys (SpaceID > 0) derive visibility from the repo; keep the
		// legacy same-org fallback for them. Non-space legacy deploys stay
		// creator-only unless directly shared.
		if deploy.SpaceID > 0 && c.IsInSameOrg(ctx, user.ID, deploy.UserID) {
			return true, nil
		}
	} else {
		// Dedicated instances keep the documented policy: administrators have no
		// implicit access to other users' deployments.
		if deploy.Type != types.ServerlessType && types.IsAdminAuthorized(ctx) {
			ctx = types.WithoutAdminAuthorization(ctx)
		}
		allowed, err := c.CheckCurrentUserPermission(ctx, currentUser, deploy.OwnerNamespace, rebac.NamespaceCanRead)
		if err != nil {
			return false, fmt.Errorf("failed to check namespace read permission, %w", err)
		}
		if allowed {
			return true, nil
		}
	}
	shareRes, shareErr := c.resolveSharedDeployAccess(ctx, currentUser, deploy)
	if shareErr != nil {
		return false, fmt.Errorf("failed to check deploy share permission, %w", shareErr)
	}
	if shareRes.Allowed {
		return true, nil
	}
	if shareRes.ExpiredOrRevoked {
		return false, errorx.ErrInstanceShareExpiredOrRevoked
	}
	return false, errorx.ErrForbiddenMsg("deploy was not created by user")
}

// checkAccessDeployForServerless requires an authorized administrator request.
func (c *repoComponentImpl) checkAccessDeployForServerless(ctx context.Context, repoID int64, currentUser string, deploy *database.Deploy) (bool, error) {
	_, err := c.userStore.FindByUsername(ctx, currentUser)
	if err != nil {
		return false, fmt.Errorf("user %s does not exist", currentUser)
	}
	if !types.IsAdminAuthorized(ctx) {
		return false, errorx.ErrForbiddenMsg("need admin permission to see Serverless deploy instances")
	}
	if deploy.Type != types.ServerlessType || deploy.RepoID != repoID {
		// Module authorization does not allow using a Serverless route for a different resource kind.
		return false, errors.New("invalid deploy found")
	}
	return true, nil
}

// DeployStop preserves forced and already-absent stops, releasing order bindings before marking the deployment stopped.
func (c *repoComponentImpl) DeployStop(ctx context.Context, stopReq types.DeployActReq) error {
	var (
		deploy *database.Deploy
		err    error
	)
	if stopReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, stopReq)
	} else {
		_, deploy, err = c.getDeployForAccess(ctx, stopReq.CurrentUser, stopReq.DeployID, types.DeployAccessOperate)
	}
	if err != nil {
		return fmt.Errorf("failed to check permission for stop deploy, %w", err)
	}

	// delete service
	deployRepo := types.DeployRequest{
		DeployID:      stopReq.DeployID,
		SpaceID:       deploy.SpaceID,
		ModelID:       deploy.ModelID,
		Namespace:     stopReq.Namespace,
		Name:          stopReq.Name,
		SvcName:       deploy.SvcName,
		ClusterID:     deploy.ClusterID,
		OrderDetailID: deploy.OrderDetailID,
		// use the billing subject recorded on the deploy, not the operator:
		// the operator may be an org member without an order on this instance
		UserUUID: deploy.UserUUID,
	}
	stopErr := c.deployer.Stop(ctx, deployRepo)
	if stopErr != nil {
		// fail to stop deploy instance, maybe service is gone
		slog.Warn("stop deploy instance with error", slog.Any("error", stopErr), slog.Any("stopReq", stopReq))
	}

	if !stopReq.Force {
		exist, err := c.deployer.Exist(ctx, deployRepo)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			// failed to check service in cluster
			return err
		}

		if errors.Is(err, sql.ErrNoRows) {
			exist = false
		}

		if exist {
			// failed to delete service in cluster
			return errors.New("failed to stop deploy instance")
		}
	}

	// Stop releases the order on success; accepted failures need the same cleanup before finalizing.
	if stopErr != nil {
		if err := c.deployer.ReleaseUserResourceByOrder(ctx, deployRepo); err != nil {
			return fmt.Errorf("failed to release stopped deploy order, %w", err)
		}
	}

	// Mark the authorized deployment as stopped by ID, even if repository cleanup
	// has removed its optional repository link.
	err = c.deployTaskStore.StopDeploy(ctx, stopReq.RepoType, deploy.RepoID, stopReq.DeployID)
	if err != nil {
		return fmt.Errorf("failed to stop deploy instance, %w", err)
	}

	return err
}

func (c *repoComponentImpl) AllowReadAccessByDeployID(ctx context.Context, repoType types.RepositoryType, namespace, name, currentUser string, deployID int64) (bool, error) {
	user, err := c.userStore.FindByUsername(ctx, currentUser)
	if err != nil {
		return false, errors.New("user does not exist")
	}
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		return false, fmt.Errorf("failed to find repo, error: %w", err)
	}
	deploy, err := c.deployTaskStore.GetDeployByID(ctx, deployID)
	if err != nil {
		return false, err
	}
	if deploy == nil {
		return false, errors.New("fail to get deploy by ID")
	}
	if deploy.UserID != user.ID {
		return false, errors.New("deploy was not created by user")
	}
	if deploy.RepoID != repo.ID {
		return false, errors.New("found incorrect repo")
	}
	return c.AllowReadAccessRepo(ctx, repo, currentUser)
}

func (c *repoComponentImpl) DeployStatus(ctx context.Context, repoType types.RepositoryType, namespace, name string, deployID int64) (types.ModelStatusEventData, error) {
	var status types.ModelStatusEventData
	deploy, err := c.deployTaskStore.GetDeployByID(ctx, deployID)
	if err != nil {
		status.Status = SpaceStatusStopped
		return status, err
	}
	// request deploy status by deploy id
	_, code, instances, err := c.deployer.Status(ctx, types.DeployRequest{
		DeployID:  deploy.ID,
		SpaceID:   deploy.SpaceID,
		ModelID:   deploy.ModelID,
		Namespace: namespace,
		Name:      name,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}, true)
	if err != nil {
		slog.Error("error happen when get deploy status", slog.Any("error", err), slog.String("path", deploy.GitPath))
		status.Status = SpaceStatusStopped
		status.Details = instances
		return status, err
	}
	status.Status = deployStatusCodeToString(code)
	status.Details = instances
	status.Message = deploy.Message
	status.Reason = deploy.Reason
	return status, nil
}

func (c *repoComponentImpl) GetDeployBySvcName(ctx context.Context, svcName string) (*database.Deploy, error) {
	d, err := c.deployTaskStore.GetDeployBySvcName(ctx, svcName)
	if err != nil {
		return nil, fmt.Errorf("failed to get deploy by svc name:%s, %w", svcName, err)
	}
	if d == nil {
		return nil, fmt.Errorf("do not found deploy by svc name:%s", svcName)
	}
	return d, nil
}

func (c *repoComponentImpl) DeployUpdate(ctx context.Context, updateReq types.DeployActReq, req *types.DeployUpdateReq) error {
	var (
		deploy *database.Deploy
		err    error
	)
	if updateReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, updateReq)
	} else {
		_, deploy, err = c.getDeployForAccess(ctx, updateReq.CurrentUser, updateReq.DeployID, types.DeployAccessOperate)
	}
	if err != nil {
		return fmt.Errorf("failed to check permission for update deploy, %w", err)
	}
	if spaceAdmissionEnabled && deploy.SpaceID > 0 {
		return errorx.ErrForbiddenMsg("use the Space deployment endpoint")
	}

	// check user balance if resource changed
	if req.ResourceID != nil {
		// don't support switch reserved resource
		if deploy.OrderDetailID != 0 {
			return fmt.Errorf("don't support switch reserved resource so far")
		}
		// resource available only if err is nil, err message should contain
		// the reason why resource is unavailable
		resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, *req.ResourceID)
		if err != nil {
			return fmt.Errorf("cannot find available resource, %w", err)
		}
		billingNamespace := deploy.OwnerNamespace
		if billingNamespace == "" {
			billingNamespace = updateReq.CurrentUser
		}
		exclusiveResp, err := c.CheckAccountAndResource(ctx,
			types.CheckResourceAndAccountReq{
				UserName:      billingNamespace,
				ClusterID:     resource.ClusterID,
				OrderDetailID: deploy.OrderDetailID,
				CurrentUser:   updateReq.CurrentUser,
			},
			resource)
		if err != nil {
			return err
		}
		req.NodeAffinity = exclusiveResp.NodeAffinity
		req.Tolerations = exclusiveResp.Tolerations
		// update deploy's cluster_id together with resource_id (same as notebook update)
		if req.ClusterID == nil {
			req.ClusterID = &resource.ClusterID
		}
		// Parse the hardware lazily: a malformed resource row must only fail the
		// paths that actually read it, not every resource change.
		var hardware types.HardWare
		var hardwareLoaded bool
		loadHardware := func() (types.HardWare, error) {
			if !hardwareLoaded {
				if err := json.Unmarshal([]byte(resource.Resources), &hardware); err != nil {
					return types.HardWare{}, fmt.Errorf("invalid hardware setting for resource %d, %w", resource.ID, err)
				}
				hardwareLoaded = true
			}
			return hardware, nil
		}
		if req.RuntimeFrameworkID == nil {
			hw, err := loadHardware()
			if err != nil {
				return err
			}
			frame, err := c.backfillFrameForResourceChange(ctx, updateReq, deploy, deployStatus.ResourceType(hw))
			if err != nil {
				return err
			}
			// update runtime image once user changed cpu to gpu
			req.RuntimeFrameworkID = &frame.ID
		}
		// When resource changes, rebuild PD config with the new hardware.
		// If the client sent a new PD config in the request body, use that;
		// otherwise fall back to the existing DB config.
		var pdConfigToBuild *types.PDConfig
		if req.PD != nil {
			pdConfigToBuild = req.PD
		} else if deploy.PD != nil && deploy.PD.Enabled {
			pdConfigToBuild = deploy.PD
		}
		if pdConfigToBuild != nil && pdConfigToBuild.Enabled {
			newHardware, err := loadHardware()
			if err != nil {
				return err
			}
			minReplica, maxReplica := extractReplicaBounds(req, deploy)
			if err := buildPDConfig(pdConfigToBuild, newHardware, minReplica, maxReplica); err != nil {
				return errorx.PDConfigInvalid(err, nil)
			}
			req.PD = pdConfigToBuild
		}
	}

	// Validate and process PD config from the request body, even if resource
	// didn't change. This ensures client-provided TP/DP/EP/PodsSize values
	// are validated and persisted to the database.
	if req.PD != nil && req.PD.Enabled {
		if req.PD.Prefill == nil || req.PD.Decode == nil {
			return errorx.PDConfigInvalid(fmt.Errorf("PD config must include both prefill and decode role configs"), nil)
		}
		// When resource didn't change, always rebuild PD config with the
		// existing deploy's hardware so GPU capacity is validated and
		// CPU/memory/GPU are all recalculated — same logic as initial deploy.
		// This covers both first-time PD enable and PD config updates.
		if req.ResourceID == nil {
			var existingHardware types.HardWare
			if err := json.Unmarshal([]byte(deploy.Hardware), &existingHardware); err != nil {
				return fmt.Errorf("invalid existing hardware setting, %w", err)
			}
			// Preserve existing replica/HPA settings when the request doesn't
			// specify MinReplica/MaxReplica.
			minReplica, maxReplica := extractReplicaBounds(req, deploy)
			// Also preserve existing HPA config if the request's PD config
			// doesn't include one.
			if req.PD.HPA == nil && deploy.PD != nil && deploy.PD.HPA != nil {
				req.PD.HPA = deploy.PD.HPA
			}
			if err := buildPDConfig(req.PD, existingHardware, minReplica, maxReplica); err != nil {
				return errorx.PDConfigInvalid(err, nil)
			}
		} else {
			if err := validateAndFillPDRoleConfigs(req.PD); err != nil {
				return errorx.PDConfigInvalid(err, nil)
			}
			minReplica, maxReplica := extractReplicaBounds(req, deploy)
			req.PD.ApplyDefaults(minReplica, maxReplica)
		}
	}

	if req.ClusterID != nil {
		clusterHealthy, err := c.deployer.CheckClusterHealthy(ctx, *req.ClusterID)
		if err != nil {
			return errorx.ClusterUnavailable(err, errorx.Ctx().Set("cluster ID", *req.ClusterID))
		}
		if !clusterHealthy {
			return errorx.ClusterUnavailable(fmt.Errorf("cluster is not healthy"),
				errorx.Ctx().Set("cluster ID", *req.ClusterID))
		}
	}

	// check service status
	exist := deploy.Status != deployStatus.Stopped && deploy.Status != deployStatus.Deleted

	if needRestartDeploy(req) && exist {
		return errorx.ErrDeployStopFirst
	}

	// The framework is either the caller's explicit choice or the one backfilled
	// for a resource change. Both can change the deploy image, so both go through
	// the decision-model check: the backfill looks the frame up by engine name,
	// and several images share that name.
	if req.RuntimeFrameworkID != nil {
		if err := c.applyDecisionTaskForFrameworkChange(ctx, updateReq, deploy, *req.RuntimeFrameworkID); err != nil {
			return err
		}
	}

	if req.EngineArgs != nil {
		_, err = common.JsonStrToMap(*req.EngineArgs)
		if err != nil {
			return fmt.Errorf("invalid engine args, %w", err)
		}
	}

	// update inference service and keep deploy_id and svc_name unchanged
	err = c.deployer.UpdateDeploy(ctx, req, deploy)
	if err != nil {
		return err
	}
	// An update can change fields the AIGateway upstream carries (endpoint,
	// cluster, secure level...). Re-sync the upstream without blocking the
	// request; the periodic reconcile pass catches any missed event.
	go c.publishUpstreamSyncAfterUpdate(ctx, deploy)
	return nil
}

// applyDecisionTaskForFrameworkChange keeps a decision model's deploy task in
// step with the engine image the update settles on — either the caller's
// explicit choice or the frame backfilled when only the resource changes.
// Moving such a deploy onto an image that cannot serve /v1/systemone is
// rejected, and every accepted move recomputes the task the way the create path
// would, so the gateway never advertises a capability the pod lacks. That
// includes moves to engines outside the SystemOne set: the create path records
// the built-in tag task there, and a deploy that keeps its old typed-decisions
// label would still be listed as a decision model the engine cannot serve. A
// request that repeats the deploy's current image changes nothing, so it must
// not block an unrelated update such as a resource switch.
func (c *repoComponentImpl) applyDecisionTaskForFrameworkChange(ctx context.Context, updateReq types.DeployActReq, deploy *database.Deploy, frameID int64) error {
	frame, err := c.runtimeFrameworksStore.FindEnabledByID(ctx, frameID)
	if err != nil {
		return fmt.Errorf("cannot find available runtime framework, %w", err)
	}
	// A frame that repeats the deploy's current image and engine name changes
	// nothing, so it must not block an unrelated update such as a resource
	// switch. Compare the engine name too: two engines can share an image, and
	// the deploy's RuntimeFramework is rewritten from the requested frame even
	// when the image is unchanged.
	if frame.FrameImage == deploy.ImageID &&
		(deploy.RuntimeFramework == "" || strings.EqualFold(frame.FrameName, deploy.RuntimeFramework)) {
		return nil
	}
	// Read the tags of the repository the deploy belongs to, not of the
	// repository in the request path: the handler checks read access on the
	// path, while the deploy is authorized by its own ID, so the two can point
	// at different repositories and the task must follow the deployed model.
	tags, err := c.deployRepoTags(ctx, updateReq, deploy)
	if err != nil {
		return err
	}
	if !isTypedDecisionModel(tags) {
		return nil
	}
	if err := validateTypedDecisionsEngine(tags, frame); err != nil {
		return err
	}
	deploy.Task = types.PipelineTask(resolveDeployTask(tags, frame.FrameName, frame.FrameVersion))
	return nil
}

// deployRepoTags loads the tags of the repository a deploy belongs to. Rows
// created before Deploy.RepoID was populated fall back to the request path,
// which is the only link they carry.
func (c *repoComponentImpl) deployRepoTags(ctx context.Context, updateReq types.DeployActReq, deploy *database.Deploy) ([]database.Tag, error) {
	if deploy.RepoID == 0 {
		repo, err := c.repoStore.FindByPath(ctx, updateReq.RepoType, updateReq.Namespace, updateReq.Name)
		if err != nil {
			return nil, fmt.Errorf("cannot find repository, %w", err)
		}
		return repo.Tags, nil
	}
	tags, err := c.repoStore.Tags(ctx, deploy.RepoID)
	if err != nil {
		return nil, fmt.Errorf("cannot find tags of deploy repository %d, %w", deploy.RepoID, err)
	}
	return tags, nil
}

// backfillFrameForResourceChange picks the runtime framework a resource-only
// update should move the deployment to. The deploy keeps the image it already
// runs when that image still serves the new hardware and the model; otherwise
// it takes the newest compatible frame of the same engine. Candidates come from
// the architecture/model lookup that backs the framework list whenever that
// lookup can see the engine, so an update does not land on an image the list
// hides for this model.
func (c *repoComponentImpl) backfillFrameForResourceChange(ctx context.Context, updateReq types.DeployActReq, deploy *database.Deploy, computeType types.ResourceType) (*database.RuntimeFramework, error) {
	repo, err := c.deployRepo(ctx, updateReq, deploy)
	if err != nil {
		return nil, err
	}
	candidates, err := c.compatibleFrames(ctx, repo, deploy.RuntimeFramework, updateReq.DeployType, computeType)
	if err != nil {
		return nil, err
	}
	candidates = filterFramesForTypedDecisions(repo.Tags, candidates)
	if len(candidates) == 0 {
		return nil, errorx.BadRequest(fmt.Errorf(
			"engine %s has no enabled image for %s resources that supports this model; choose a runtime framework version explicitly",
			deploy.RuntimeFramework, computeType), nil)
	}
	// A resource change alone must not upgrade the engine behind the user's
	// back. This runs before the driver filter so a deploy keeps its image even
	// when the driver version cannot be compared.
	if deploy.ImageID != "" {
		for i := range candidates {
			if candidates[i].FrameImage == deploy.ImageID {
				return &candidates[i], nil
			}
		}
	}
	eligible := slices.DeleteFunc(candidates, func(frame database.RuntimeFramework) bool {
		return driverTooNew(frame, c.config.Runner.SystemCUDAVersion)
	})
	if len(eligible) == 0 {
		return nil, errorx.BadRequest(fmt.Errorf(
			"engine %s has no enabled image for %s resources that runs on driver version %q; choose a runtime framework version explicitly",
			deploy.RuntimeFramework, computeType, c.config.Runner.SystemCUDAVersion), nil)
	}
	slices.SortStableFunc(eligible, func(a, b database.RuntimeFramework) int {
		if c := compareVersionTagsDesc(a.FrameVersion, b.FrameVersion); c != 0 {
			return c
		}
		if c := compareVersionTagsDesc(frameImageTag(a.FrameImage), frameImageTag(b.FrameImage)); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return &eligible[0], nil
}

// deployRepo loads the repository a deploy belongs to together with the tags
// and metadata the framework lookup reads. Rows created before Deploy.RepoID
// was populated, and rows whose repository no longer exists, fall back to the
// request path, which is the only link they carry.
func (c *repoComponentImpl) deployRepo(ctx context.Context, updateReq types.DeployActReq, deploy *database.Deploy) (*database.Repository, error) {
	if deploy.RepoID != 0 {
		repo, err := c.repoStore.FindById(ctx, deploy.RepoID)
		if err != nil && !errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, fmt.Errorf("cannot find deploy repository %d, %w", deploy.RepoID, err)
		}
		if err == nil {
			// FindById does not load relations, and the framework lookup needs
			// the model metadata to match architectures. Reload by path to get
			// them.
			fields := strings.SplitN(repo.Path, "/", 2)
			if len(fields) != 2 {
				return nil, fmt.Errorf("deploy repository %d has an invalid path %q", deploy.RepoID, repo.Path)
			}
			repo, err = c.repoStore.FindByPath(ctx, repo.RepositoryType, fields[0], fields[1])
			if err != nil {
				return nil, fmt.Errorf("cannot find deploy repository %d, %w", deploy.RepoID, err)
			}
			return repo, nil
		}
		// The row is gone; the request path is the only remaining link.
	}
	repo, err := c.repoStore.FindByPath(ctx, updateReq.RepoType, updateReq.Namespace, updateReq.Name)
	if err != nil {
		return nil, fmt.Errorf("cannot find repository, %w", err)
	}
	return repo, nil
}

// compatibleFrames lists the enabled frames of the deploy's engine that serve
// the model on the target compute type, mirroring the lookup behind the
// framework list. It falls back to the engine name when that lookup cannot see
// the engine at all.
func (c *repoComponentImpl) compatibleFrames(ctx context.Context, repo *database.Repository, engineName string, deployType int, computeType types.ResourceType) ([]database.RuntimeFramework, error) {
	matchesEngine := func(frame database.RuntimeFramework) bool {
		return frame.ComputeType == string(computeType) && strings.EqualFold(frame.FrameName, engineName)
	}
	frames, err := c.runtimeFrameworksStore.ListByArchsNameAndType(
		ctx, repo.OriginName(), repo.Format(), repo.Archs(), deployType)
	if err != nil {
		return nil, fmt.Errorf("failed to list runtime frameworks, %w", err)
	}
	matching := slices.DeleteFunc(frames, func(frame database.RuntimeFramework) bool {
		return !matchesEngine(frame)
	})
	if len(matching) == 0 {
		// Engines without architecture metadata are invisible to the lookup
		// above, and some deploy types store frames under another type. Fall
		// back to the engine name for them; the architecture filter still
		// applies whenever the lookup can see the engine.
		slog.DebugContext(ctx, "no architecture match for runtime framework, falling back to engine name",
			slog.String("engine", engineName),
			slog.String("compute_type", string(computeType)),
			slog.Int("deploy_type", deployType),
			slog.String("model", repo.OriginName()))
		frames, err = c.runtimeFrameworksStore.FindByFrameName(ctx, engineName)
		if err != nil {
			return nil, fmt.Errorf("cannot find available runtime framework by name, %w", err)
		}
		matching = slices.DeleteFunc(frames, func(frame database.RuntimeFramework) bool {
			return !matchesEngine(frame)
		})
	}
	return slices.DeleteFunc(matching, func(frame database.RuntimeFramework) bool {
		return frame.Enabled != 1
	}), nil
}

// frameImageTag returns the tag of an image reference. Comparing whole image
// references would let a registry prefix outrank the version.
func frameImageTag(image string) string {
	if i := strings.LastIndex(image, ":"); i >= 0 {
		return image[i+1:]
	}
	return image
}

// publishUpstreamSyncAfterUpdate republishes a running-sync event for a
// running serverless/inference deploy after an update. Non-syncable deploy
// types (spaces, finetunes, evaluations, notebooks) and non-running deploys
// are skipped: their upstream was already disabled by the stop event, and a
// running event would wrongly re-enable it. The status is re-checked against
// the reloaded DB row because the deploy may be stopped between the update
// request and this async sync. Best-effort — errors are logged, never
// returned, since the Temporal cron reconciliation will catch up.
func (c *repoComponentImpl) publishUpstreamSyncAfterUpdate(parentCtx context.Context, updatedDeploy *database.Deploy) {
	if updatedDeploy == nil || !types.DeployTypeSyncsUpstream(updatedDeploy.Type) {
		return
	}
	if !deployStatus.IsRunnableDeployStatus(updatedDeploy.Status) {
		return
	}
	deployID := updatedDeploy.ID
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 30*time.Second)
	defer cancel()

	fullDeploy, err := c.deployTaskStore.GetDeployByIDWithRelations(ctx, deployID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load deploy with relations for upstream sync after update",
			slog.Int64("deploy_id", deployID), slog.Any("error", err))
		return
	}
	if fullDeploy == nil {
		slog.WarnContext(ctx, "deploy not found for upstream sync after update", slog.Int64("deploy_id", deployID))
		return
	}
	// Re-check against the persisted state: the deploy may have been stopped
	// or deleted while this sync was pending.
	if !deployStatus.IsRunnableDeployStatus(fullDeploy.Status) {
		slog.InfoContext(ctx, "upstream sync after update: deploy no longer running, skipping",
			slog.Int64("deploy_id", deployID), slog.Int("status", fullDeploy.Status))
		return
	}
	info := deploy.BuildDeployUpstreamInfoWithDeploy(ctx, fullDeploy, c.namespaceStore)
	if info == nil {
		slog.WarnContext(ctx, "deploy has no repository, skipping upstream sync after update", slog.Int64("deploy_id", deployID))
		return
	}
	deploy.PublishDeployUpstreamSyncEvent(ctx, bldmq.DeployUpstreamSyncRunningSubject, deployID, info)
}

// extractReplicaBounds extracts minReplica and maxReplica from the DeployUpdateReq
// pointer fields, falling back to the existing deploy's values when the request
// doesn't specify them. This prevents accidentally resetting HPA configuration
// when the client only updates PD parallelism (TP/DP/EP/PodsSize).
func extractReplicaBounds(req *types.DeployUpdateReq, deploy *database.Deploy) (minReplica, maxReplica int) {
	if req.MinReplica != nil {
		minReplica = *req.MinReplica
	} else if deploy != nil {
		minReplica = deploy.MinReplica
	}
	if req.MaxReplica != nil {
		maxReplica = *req.MaxReplica
	} else if deploy != nil {
		maxReplica = deploy.MaxReplica
	}
	return
}

func needRestartDeploy(req *types.DeployUpdateReq) bool {
	if req.ClusterID != nil || req.RuntimeFrameworkID != nil || req.ResourceID != nil ||
		req.MaxReplica != nil || req.MinReplica != nil || req.Env != nil ||
		req.EngineArgs != nil || req.Variables != nil || req.Entrypoint != nil ||
		req.PD != nil {
		return true
	}
	// switching endpoint visibility takes effect on the running service
	if req.SecureLevel != nil {
		return true
	}
	return false
}

func (c *repoComponentImpl) DeployStart(ctx context.Context, startReq types.DeployActReq) error {
	var (
		deploy *database.Deploy
		err    error
	)
	if startReq.DeployType == types.ServerlessType {
		_, deploy, err = c.checkDeployPermissionForServerless(ctx, startReq)
	} else {
		_, deploy, err = c.getDeployForAccess(ctx, startReq.CurrentUser, startReq.DeployID, types.DeployAccessOperate)
	}

	if err != nil {
		return fmt.Errorf("failed to check permission for start deploy, %w", err)
	}
	// check user balance
	resourceId, err := strconv.ParseInt(deploy.SKU, 10, 64)
	if err != nil {
		return fmt.Errorf("failed to parse resource id, %w", err)
	}
	resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, resourceId)
	if err != nil {
		return fmt.Errorf("failed to find resource, %w", err)
	}
	billingNamespace := deploy.OwnerNamespace
	if billingNamespace == "" {
		billingNamespace = startReq.CurrentUser
	}
	exclusiveResp, err := c.CheckAccountAndResource(ctx,
		types.CheckResourceAndAccountReq{
			UserName:      billingNamespace,
			ClusterID:     deploy.ClusterID,
			OrderDetailID: deploy.OrderDetailID,
			CurrentUser:   startReq.CurrentUser,
		},
		resource)
	if err != nil {
		return err
	}
	deploy.NodeAffinity = exclusiveResp.NodeAffinity
	deploy.Tolerations = exclusiveResp.Tolerations

	if err := setSpaceRestartOperator(deploy, startReq.CurrentUser); err != nil {
		return err
	}
	if err := c.prepareDeployRestart(ctx, startReq, deploy); err != nil {
		return err
	}
	if err := c.deployer.StartDeploy(ctx, deploy); err != nil {
		return fmt.Errorf("fail to start deploy, %w", err)
	}
	return nil
}

func (c *repoComponentImpl) prepareDeployRestart(ctx context.Context, startReq types.DeployActReq, deploy *database.Deploy) error {
	deployRepo := types.DeployRequest{
		DeployID:  startReq.DeployID,
		SpaceID:   deploy.SpaceID,
		ModelID:   deploy.ModelID,
		Namespace: startReq.Namespace,
		Name:      startReq.Name,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}
	exist, err := c.deployer.Exist(ctx, deployRepo)
	if err != nil {
		return err
	}

	if !exist {
		return nil
	}
	_, status, _, err := c.deployer.Status(ctx, deployRepo, false)
	if err != nil {
		return fmt.Errorf("failed to get deploy status, %w", err)
	}
	if status == deployStatus.TaskStatusDeployRunning || (spaceAdmissionEnabled && deploy.SpaceID > 0 && status == deployStatus.Running) {
		return errorx.ErrDeployStopFirst
	}
	// A Space must pass the restart and dispatch checks before any replacement.
	if spaceAdmissionEnabled && deploy.SpaceID > 0 {
		return nil
	}
	if err := c.deployer.Stop(ctx, deployRepo); err != nil {
		return fmt.Errorf("failed to stop existing deploy, %w", err)
	}
	return nil
}

// publishDeployUpstreamSyncEvent publishes a deploy upstream sync event to the
// specified MQ subject. It is a fire-and-forget call — errors are logged but
// not returned, since the Temporal cron reconciliation will catch up on failures.
func publishDeployUpstreamSyncEvent(ctx context.Context, subject string, deployID int64) {
	deploy.PublishDeployUpstreamSyncEvent(ctx, subject, deployID, nil)
}
