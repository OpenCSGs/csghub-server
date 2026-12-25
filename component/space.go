package component

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"opencsg.com/csghub-server/builder/deploy"
	deployCommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/securityscan"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

const (
	// compatible version 1.0.3
	EngineVersion103 = "1.0.3"
)

const spaceGitattributesContent = modelGitattributesContent

const spaceAdmissionEnabled = securityscan.Enforced

var (
	streamlitConfigContent = `[server]
enableCORS = false
enableXsrfProtection = false
`
	streamlitConfig = ".streamlit/config.toml"
)

type SpaceComponent interface {
	Create(ctx context.Context, req types.CreateSpaceReq) (*types.Space, error)
	// CreateWithFiles behaves like Create and additionally commits extraFiles
	// into the new repo in the same initial commit as the default files.
	CreateWithFiles(ctx context.Context, req types.CreateSpaceReq, extraFiles []types.SpaceSeedFile) (*types.Space, error)
	Show(ctx context.Context, namespace, name, currentUser string, needOpWeight bool) (*types.Space, error)
	Update(ctx context.Context, req *types.UpdateSpaceReq) (*types.Space, error)
	Index(ctx context.Context, repoFilter *types.RepoFilter, per, page int, needOpWeight bool) ([]*types.Space, int, error)
	OrgSpaces(ctx context.Context, req *types.OrgSpacesReq) ([]types.Space, int, error)
	// UserSpaces get spaces of owner and visible to current user
	UserSpaces(ctx context.Context, req *types.UserSpacesReq) ([]types.Space, int, error)
	UserLikesSpaces(ctx context.Context, req *types.UserCollectionReq, userID int64) ([]types.Space, int, error)
	ListByPath(ctx context.Context, paths []string, currentUser string) ([]*types.Space, error)
	AllowCallApi(ctx context.Context, spaceID int64, username string) (bool, error)
	Delete(ctx context.Context, namespace, name, currentUser string) error
	Deploy(ctx context.Context, namespace, name, currentUser string) (int64, error)
	Wakeup(ctx context.Context, namespace, name, currentUser string) error
	Stop(ctx context.Context, namespace, name, currentUser string) error
	// FixHasEntryFile checks whether git repo has entry point file and update space's HasAppFile property in db
	FixHasEntryFile(ctx context.Context, s *database.Space) *database.Space
	Status(ctx context.Context, namespace, name string) (string, string, error)
	StatusByPaths(ctx context.Context, paths []string) (map[string]string, error)
	Logs(ctx context.Context, namespace, name, since, instance string) (*deploy.MultiLogReader, error)
	// HasEntryFile checks whether space repo has entry point file to run with
	HasEntryFile(ctx context.Context, space *database.Space) bool
	GetByID(ctx context.Context, spaceID int64) (*database.Space, error)
	MCPIndex(ctx context.Context, repoFilter *types.RepoFilter, per, page int) ([]*types.MCPService, int, error)
	GetMCPServiceBySvcName(ctx context.Context, svcName, currentUser string) (*types.MCPService, error)
	GetSupportedCUDAVersions(ctx context.Context, resourceType string) ([]string, error)
}

func (c *spaceComponentImpl) Create(ctx context.Context, req types.CreateSpaceReq) (*types.Space, error) {
	return c.CreateWithFiles(ctx, req, nil)
}

func (c *spaceComponentImpl) CreateWithFiles(ctx context.Context, req types.CreateSpaceReq, extraFiles []types.SpaceSeedFile) (*types.Space, error) {
	var nickname string
	if req.Nickname != "" {
		nickname = req.Nickname
	} else {
		nickname = req.Name
	}

	if req.DefaultBranch == "" {
		req.DefaultBranch = types.MainBranch
	}

	if req.Sdk == types.GRADIO.Name && len(req.SdkVersion) < 1 {
		req.SdkVersion = types.GRADIO.Version
	}

	if req.Sdk == types.STREAMLIT.Name && len(req.SdkVersion) < 1 {
		req.SdkVersion = types.STREAMLIT.Version
	}

	req.Nickname = nickname
	req.RepoType = types.SpaceRepo
	req.Readme = generateReadmeData(req.License)
	resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, req.ResourceID)
	if err != nil {
		if errors.Is(err, errorx.ErrResourceScenarioMismatch) {
			return nil, err
		}
		return nil, errorx.ErrResourceNotFound
	}
	_, err = c.repoComponent.CheckAccountAndResource(ctx,
		types.CheckResourceAndAccountReq{
			UserName:      req.Username,
			ClusterID:     req.ClusterID,
			OrderDetailID: req.OrderDetailID,
			CurrentUser:   req.Username,
		},
		resource)
	if err != nil {
		slog.ErrorContext(ctx, "CheckAccountAndResource failed", slog.Any("error", err))
		return nil, err
	}

	// Resolve built-in Docker seeds before persisting a repository. A
	// missing template must not leave a half-created Space.
	var dockerFiles []gitserver.CommitFile
	if req.Sdk == types.DOCKER.Name {
		dockerFiles, err = c.getSpaceDockerTemplateFiles(ctx, req, extraFiles)
		if err != nil {
			slog.ErrorContext(ctx, "failed to prepare Space Docker template", slog.Any("error", err))
			return nil, errorx.ErrGetSpaceDockerTemplatePathFailed
		}
	}

	_, dbRepo, commitFilesReq, err := c.repoComponent.CreateRepo(ctx, req.CreateRepoReq)
	if err != nil {
		return nil, err
	}

	dbSpace := database.Space{
		RepositoryID:  dbRepo.ID,
		Sdk:           req.Sdk,
		SdkVersion:    req.SdkVersion,
		DriverVersion: req.DriverVersion,
		CoverImageUrl: req.CoverImageUrl,
		Env:           req.Env,
		Hardware:      resource.Resources,
		Secrets:       req.Secrets,
		SKU:           strconv.FormatInt(resource.ID, 10),
		Variables:     req.Variables,
		Template:      req.Template,
		ClusterID:     req.ClusterID,
		MinReplica:    req.MinReplica,
	}
	dbSpace = c.updateSpaceByReq(dbSpace, req)

	repoPath := path.Join(req.Namespace, req.Name)
	resSpace, err := c.spaceStore.CreateAndUpdateRepoPath(ctx, dbSpace, repoPath)
	if err != nil {
		slog.Error("failed to create new space in db", slog.Any("req", req), slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to create new space in db, error: %w", err)
	}
	if commitFilesReq != nil {
		_ = c.git.CommitFiles(ctx, *commitFilesReq)
	}

	dbRepo.Path = repoPath

	err = c.createSpaceDefaultFiles(ctx, dbRepo, req, dockerFiles, extraFiles)
	if err != nil {
		slog.Error("failed to create new space default files", slog.Any("req", req), slog.Any("error", err))
		return nil, errorx.ErrSpaceInitFailed
	}

	space := &types.Space{
		ID:            resSpace.ID,
		Creator:       req.Username,
		License:       req.License,
		Path:          repoPath,
		Name:          req.Name,
		Sdk:           req.Sdk,
		SdkVersion:    req.SdkVersion,
		DriverVersion: req.DriverVersion,
		Template:      resSpace.Template,
		Env:           req.Env,
		Hardware:      resource.Resources,
		Secrets:       req.Secrets,
		Variables:     resSpace.Variables,
		CoverImageUrl: resSpace.CoverImageUrl,
		Endpoint:      "",
		Status:        "",
		Private:       req.Private,
		CreatedAt:     resSpace.CreatedAt,
		MinReplica:    req.MinReplica,
	}

	go func() {
		notificationCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		repoNotificationReq := types.RepoNotificationReq{
			RepoType:  types.SpaceRepo,
			RepoPath:  repoPath,
			Operation: types.OperationCreate,
			UserUUID:  dbRepo.User.UUID,
		}
		if err = c.repoComponent.SendAssetManagementMsg(notificationCtx, repoNotificationReq); err != nil {
			slog.Error("failed to send asset management notification message", slog.Any("req", repoNotificationReq), slog.Any("err", err))
		}
	}()

	return space, nil
}

func (c *spaceComponentImpl) getSpaceDockerTemplateFiles(ctx context.Context, req types.CreateSpaceReq, extraFiles []types.SpaceSeedFile) ([]gitserver.CommitFile, error) {
	if req.Template == "" {
		return nil, errors.New("template must be specified when creating a docker space")
	}
	template, err := c.templateStore.FindByName(ctx, req.Sdk, req.Template)
	if err != nil {
		return nil, fmt.Errorf("get %s template by name %s error: %w", req.Sdk, req.Template, err)
	}
	if template == nil || template.Path == "" {
		return nil, errors.New("invalid docker template path")
	}
	return c.genTemplateCommitFiles(template.Path, extraFiles)
}

func (c *spaceComponentImpl) createSpaceDefaultFiles(ctx context.Context, dbRepo *database.Repository,
	req types.CreateSpaceReq, dockerFiles []gitserver.CommitFile, extraFiles []types.SpaceSeedFile) error {

	var commitFiles []gitserver.CommitFile

	// Default files are skipped when an extra file already provides the same
	// path: two create actions on one path would fail the initial commit.
	extraPaths := make(map[string]bool, len(extraFiles))
	for _, f := range extraFiles {
		extraPaths[f.Path] = true
	}

	// readme
	if !extraPaths[types.ReadmeFileName] {
		commitFiles = append(commitFiles, gitserver.CommitFile{
			Content: base64.StdEncoding.EncodeToString([]byte(req.Readme)),
			Path:    types.ReadmeFileName,
			Action:  gitserver.CommitActionCreate,
		})
	}

	// gitattributes
	if !extraPaths[types.GitattributesFileName] {
		commitFiles = append(commitFiles, gitserver.CommitFile{
			Content: base64.StdEncoding.EncodeToString([]byte(spaceGitattributesContent)),
			Path:    types.GitattributesFileName,
			Action:  gitserver.CommitActionCreate,
		})
	}

	if req.Sdk == types.STREAMLIT.Name && !extraPaths[streamlitConfig] {
		commitFiles = append(commitFiles, gitserver.CommitFile{
			Content: base64.StdEncoding.EncodeToString([]byte(streamlitConfigContent)),
			Path:    streamlitConfig,
			Action:  gitserver.CommitActionCreate,
		})
	}

	commitFiles = append(commitFiles, dockerFiles...)
	if req.Sdk == types.MCPSERVER.Name || req.Sdk == types.NGINX.Name {
		files, err := c.genTemplateCommitFiles(req.Sdk, nil)
		if err != nil {
			return fmt.Errorf("failed to list %s template files: %w", req.Sdk, err)
		}
		commitFiles = append(commitFiles, files...)
	}

	for _, f := range extraFiles {
		commitFiles = append(commitFiles, gitserver.CommitFile{
			Content: base64.StdEncoding.EncodeToString(f.Content),
			Path:    f.Path,
			Action:  gitserver.CommitActionCreate,
		})
	}

	commitReq := gitserver.CommitFilesReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		RepoType:  types.SpaceRepo,
		Revision:  req.DefaultBranch,
		Username:  dbRepo.User.Username,
		Email:     dbRepo.User.Email,
		Message:   types.InitCommitMessage,
		Files:     commitFiles,
	}

	err := c.git.CommitFiles(ctx, commitReq)
	if err != nil {
		return fmt.Errorf("failed to commit space files, error: %w", err)
	}
	return nil
}

func getSpaceTemplatePath(subPath string) (string, error) {
	currentDir, err := filepath.Abs(filepath.Dir("."))
	if err != nil {
		return "", fmt.Errorf("getting current directory error: %w", err)
	}
	templatePath := filepath.Join(currentDir, "docker", "spaces", "templates", subPath)
	_, err = os.Stat(templatePath)
	if err != nil {
		return "", fmt.Errorf("get template path %s error: %w", templatePath, err)
	}
	return templatePath, nil
}

func (c *spaceComponentImpl) genTemplateCommitFiles(name string, extraFiles []types.SpaceSeedFile) ([]gitserver.CommitFile, error) {
	name = filepath.Clean(name)
	templatePath, err := getSpaceTemplatePath(name)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(templatePath)
	if err != nil {
		return nil, fmt.Errorf("failed to list template directory: %w", err)
	}
	hasDockerfile := slices.ContainsFunc(extraFiles, func(f types.SpaceSeedFile) bool { return f.Path == "Dockerfile" })
	needChatUISeed := name == "model_chatui" && !hasDockerfile
	commitFiles := make([]gitserver.CommitFile, 0, len(entries))
	for _, entry := range entries {
		fileName := entry.Name()
		if !entry.Type().IsRegular() || (hasDockerfile && fileName == "Dockerfile") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(templatePath, fileName))
		if err != nil {
			return nil, fmt.Errorf("failed to read %s template file %s: %w", name, fileName, err)
		}
		if fileName == "Dockerfile" {
			needChatUISeed = false
		}

		commitFiles = append(commitFiles, gitserver.CommitFile{
			Content: base64.StdEncoding.EncodeToString(content),
			Path:    fileName,
			Action:  gitserver.CommitActionCreate,
		})
	}
	if needChatUISeed {
		return nil, errors.New("missing ChatUI Dockerfile")
	}
	return commitFiles, nil
}

func (c *spaceComponentImpl) Show(ctx context.Context, namespace, name, currentUser string, needOpWeight bool) (*types.Space, error) {
	var tags []types.RepoTag
	space, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to find space %s/%s, error: %w", namespace, name, err)
	}

	permission, err := c.repoComponent.GetUserRepoPermission(ctx, currentUser, space.Repository)
	if err != nil {
		return nil, fmt.Errorf("failed to get user %s repo permission, error: %w", currentUser, err)
	}
	var shareAccess *types.InstanceShareAccess
	if !permission.CanRead {
		if currentUser == "" {
			return nil, errorx.ErrUnauthorized
		}
		if c.instanceShare != nil && space.Sdk != types.MCPSERVER.Name {
			res, shareErr := c.instanceShare.ResolveAccess(ctx, types.InstanceShareTypeSpace, space.ID, currentUser)
			if shareErr != nil {
				return nil, fmt.Errorf("failed to check space share permission: %w", shareErr)
			}
			if res.Allowed {
				shareAccess = res.Access
			} else if res.ExpiredOrRevoked {
				return nil, errorx.ErrInstanceShareExpiredOrRevoked
			} else {
				return nil, errorx.ErrUnauthorized
			}
		} else {
			return nil, errorx.ErrUnauthorized
		}
	}

	ns, err := c.repoComponent.GetNameSpaceInfo(ctx, namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to get namespace %s info for space, error: %w", namespace, err)
	}

	spaceStatus, _ := c.status(ctx, space)
	endpoint := c.getEndpoint(spaceStatus.SvcName, space)

	instList := []types.Instance{}
	if spaceStatus.SvcName != "" {
		req := types.DeployRequest{
			DeployID:  spaceStatus.DeployID,
			SpaceID:   space.ID,
			Namespace: namespace,
			Name:      name,
			SvcName:   spaceStatus.SvcName,
			ClusterID: spaceStatus.ClusterID,
		}
		_, _, instList, err = c.deployer.GetReplica(ctx, req)
		if err != nil {
			slog.Warn("no space deployment replica found", slog.Any("req", req), slog.Any("err", err))
		}
	}

	likeExists, err := c.userLikesStore.IsExist(ctx, currentUser, space.Repository.ID)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user likes,error:%w", err)
		return nil, newError
	}
	repository := common.BuildCloneInfo(c.config, space.Repository)

	for _, tag := range space.Repository.Tags {
		tags = append(tags, types.RepoTag{
			Name:     tag.Name,
			Category: tag.Category,
			Group:    tag.Group,
			BuiltIn:  tag.BuiltIn,
			ShowName: tag.I18nKey, //ShowName:  tag.ShowName,
		})
	}

	resSpace := &types.Space{
		ID:            space.ID,
		Name:          space.Repository.Name,
		Nickname:      space.Repository.Nickname,
		Description:   space.Repository.Description,
		Likes:         space.Repository.Likes,
		Path:          space.Repository.Path,
		License:       space.Repository.License,
		DefaultBranch: space.Repository.DefaultBranch,
		Repository:    &repository,
		Private:       space.Repository.Private,
		Tags:          tags,
		User: &types.User{
			Username: space.Repository.User.Username,
			Nickname: space.Repository.User.NickName,
			Email:    space.Repository.User.Email,
		},
		CreatedAt:     space.CreatedAt,
		UpdatedAt:     space.Repository.UpdatedAt,
		Status:        spaceStatus.Status,
		Endpoint:      endpoint,
		Hardware:      space.Hardware,
		RepositoryID:  space.Repository.ID,
		UserLikes:     likeExists,
		Sdk:           space.Sdk,
		SdkVersion:    space.SdkVersion,
		Variables:     space.Variables,
		CoverImageUrl: space.CoverImageUrl,
		Source:        space.Repository.Source,
		SyncStatus:    space.Repository.SyncStatus,
		SKU:           space.SKU,
		SvcName:       spaceStatus.SvcName,
		CanWrite:      permission.CanWrite,
		CanRead:       permission.CanRead,
		CanAdmin:      permission.CanAdmin,
		Namespace:     ns,
		DeployID:      spaceStatus.DeployID,
		Instances:     instList,
		ClusterID:     space.ClusterID,
		MinReplica:    space.MinReplica,
		DriverVersion: space.DriverVersion,
	}
	if permission.CanAdmin {
		resSpace.SensitiveCheckStatus = space.Repository.SensitiveCheckStatus.String()
	}
	if permission.CanWrite {
		resSpace.Env = space.Env
		resSpace.Secrets = space.Secrets
	}
	if needOpWeight {
		c.addOpWeightToSpaces(ctx, []int64{resSpace.RepositoryID}, []*types.Space{resSpace})
	}
	if shareAccess != nil {
		SanitizeSpaceForShare(resSpace, shareAccess)
	}

	return resSpace, nil
}

// AllowSharedReadAccess verifies lightweight non-MCP private space share access
// without triggering full Show metadata, likes, or replica RPC calls.
func (c *spaceComponentImpl) AllowSharedReadAccess(ctx context.Context, namespace, name, currentUser string) (bool, error) {
	if c.instanceShare == nil || currentUser == "" {
		return false, nil
	}
	space, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		return false, err
	}
	if space == nil || space.Sdk == types.MCPSERVER.Name {
		return false, nil
	}
	res, err := c.instanceShare.ResolveAccess(ctx, types.InstanceShareTypeSpace, space.ID, currentUser)
	if err != nil {
		return false, err
	}
	if res.Allowed {
		return true, nil
	}
	if res.ExpiredOrRevoked {
		return false, errorx.ErrInstanceShareExpiredOrRevoked
	}
	return false, nil
}

func (c *spaceComponentImpl) Update(ctx context.Context, req *types.UpdateSpaceReq) (*types.Space, error) {
	req.RepoType = types.SpaceRepo
	if req.ResourceID != nil {
		resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, *req.ResourceID)
		if err != nil {
			return nil, fmt.Errorf("fail to find resource by id, %w", err)
		}

		err = c.checkResourcePurchasableForUpdate(ctx, *req, resource)
		if err != nil {
			return nil, err
		}
	}
	dbRepo, err := c.repoComponent.UpdateRepo(ctx, req.UpdateRepoReq)
	if err != nil {
		return nil, err
	}

	space, err := c.spaceStore.ByRepoID(ctx, dbRepo.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to find space, error: %w", err)
	}
	// don't support switch reserved resource
	if c.resourceReserved(space, req) {
		return nil, fmt.Errorf("don't support switch reserved resource so far")
	}
	err = c.mergeUpdateSpaceRequest(ctx, space, req)
	if err != nil {
		return nil, fmt.Errorf("failed to merge update space request, error: %w", err)
	}

	if req.Private != nil {
		// space deploys derive endpoint secure level from repo visibility;
		// sync the space's current deploy together with the space row update
		secureLevel := types.EndpointPublic
		if dbRepo.Private {
			secureLevel = types.EndpointPrivate
		}
		deploy, err := c.deployTaskStore.GetLatestDeployBySpaceID(ctx, space.ID)
		if err != nil && !errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, fmt.Errorf("failed to get space deploy to sync secure level, error: %w", err)
		}
		if deploy != nil && deploy.ID > 0 {
			err = c.spaceStore.UpdateWithDeploySecureLevel(ctx, *space, deploy.ID, secureLevel)
		} else {
			err = c.spaceStore.Update(ctx, *space)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to update database space, error: %w", err)
		}

		c.syncCodeAgentIfExists(dbRepo.User.UUID, dbRepo.User.Username, dbRepo.Path, types.CodeAgentSyncOperationVisibility)
	} else {
		err = c.spaceStore.Update(ctx, *space)
		if err != nil {
			return nil, fmt.Errorf("failed to update database space, error: %w", err)
		}
	}

	resDataset := &types.Space{
		ID:            space.ID,
		Name:          dbRepo.Name,
		Path:          dbRepo.Path,
		Sdk:           space.Sdk,
		SdkVersion:    space.SdkVersion,
		Template:      space.Template,
		Env:           space.Env,
		Hardware:      space.Hardware,
		Secrets:       space.Secrets,
		Variables:     space.Variables,
		CoverImageUrl: space.CoverImageUrl,
		License:       dbRepo.License,
		Private:       dbRepo.Private,
		CreatedAt:     dbRepo.CreatedAt,
		SKU:           space.SKU,
		MinReplica:    space.MinReplica,
	}

	return resDataset, nil
}

func (c *spaceComponentImpl) Index(ctx context.Context, repoFilter *types.RepoFilter, per, page int, needOpWeight bool) ([]*types.Space, int, error) {
	repos, total, err := c.repoComponent.PublicToUser(
		ctx, types.SpaceRepo, repoFilter.Username, repoFilter, per, page,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get public space repos,error:%w", err)
	}
	resSpaces, err := c.convertReposToSpaces(ctx, repos)
	if err != nil {
		return nil, 0, err
	}

	if needOpWeight {
		var repoIDs []int64
		for _, s := range resSpaces {
			repoIDs = append(repoIDs, s.RepositoryID)
		}
		c.addOpWeightToSpaces(ctx, repoIDs, resSpaces)
	}

	return resSpaces, total, nil
}

func (c *spaceComponentImpl) convertReposToSpaces(ctx context.Context, repos []*database.Repository) ([]*types.Space, error) {
	var resSpaces []*types.Space

	var repoIDs []int64
	for _, repo := range repos {
		repoIDs = append(repoIDs, repo.ID)
	}

	if len(repoIDs) == 0 {
		return resSpaces, nil
	}

	spaces, err := c.spaceStore.ByRepoIDs(ctx, repoIDs)
	if err != nil {
		newError := fmt.Errorf("failed to get spaces by repo ids,error:%w", err)
		return nil, newError
	}
	spaceIDs := make([]int64, 0, len(spaces))
	for i := range spaces {
		if spaces[i].HasAppFile {
			spaceIDs = append(spaceIDs, spaces[i].ID)
		}
	}
	latestDeploys := make(map[int64]*database.Deploy)
	if len(spaceIDs) > 0 {
		latestDeploys, err = c.deployTaskStore.GetLatestDeploysBySpaceIDs(ctx, spaceIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to get latest space deploys: %w", err)
		}
	}

	for _, repo := range repos {
		var space *database.Space
		for _, s := range spaces {
			if s.RepositoryID == repo.ID {
				space = &s
				space.Repository = repo
				break
			}
		}
		if space == nil {
			continue
		}
		spaceStatus := persistedSpaceStatus(space, latestDeploys[space.ID])

		var tags []types.RepoTag
		for _, tag := range space.Repository.Tags {
			tags = append(tags, types.RepoTag{
				Name:      tag.Name,
				Category:  tag.Category,
				Group:     tag.Group,
				BuiltIn:   tag.BuiltIn,
				ShowName:  tag.I18nKey,
				I18nKey:   tag.I18nKey,
				CreatedAt: tag.CreatedAt,
				UpdatedAt: tag.UpdatedAt,
			})
		}
		resSpaces = append(resSpaces, &types.Space{
			Name:          space.Repository.Name,
			Nickname:      space.Repository.Nickname,
			Description:   space.Repository.Description,
			Path:          space.Repository.Path,
			Sdk:           space.Sdk,
			SdkVersion:    space.SdkVersion,
			Template:      space.Template,
			Hardware:      space.Hardware,
			CoverImageUrl: space.CoverImageUrl,
			License:       space.Repository.License,
			Private:       space.Repository.Private,
			Likes:         space.Repository.Likes,
			CreatedAt:     space.Repository.CreatedAt,
			UpdatedAt:     space.Repository.UpdatedAt,
			Tags:          tags,
			Status:        spaceStatus.Status,
			SvcName:       spaceStatus.SvcName,
			DeployID:      spaceStatus.DeployID,
			ClusterID:     spaceStatus.ClusterID,
			RepositoryID:  space.Repository.ID,
			Source:        repo.Source,
			SyncStatus:    repo.SyncStatus,
			User: &types.User{
				Nickname: space.Repository.User.NickName,
				Avatar:   space.Repository.User.Avatar,
			},
			MinReplica: space.MinReplica,
		})
	}

	return resSpaces, nil
}

func persistedSpaceStatus(space *database.Space, deploy *database.Deploy) types.SpaceStatus {
	if !space.HasAppFile {
		if space.Sdk == types.NGINX.Name {
			return types.SpaceStatus{Status: SpaceStatusNoNGINXConf}
		}
		return types.SpaceStatus{Status: SpaceStatusNoAppFile}
	}
	if deploy == nil {
		return types.SpaceStatus{Status: SpaceStatusStopped}
	}
	return types.SpaceStatus{
		SvcName:   deploy.SvcName,
		Status:    deployStatusCodeToString(deploy.Status),
		DeployID:  deploy.ID,
		ClusterID: deploy.ClusterID,
	}
}

func (c *spaceComponentImpl) OrgSpaces(ctx context.Context, req *types.OrgSpacesReq) ([]types.Space, int, error) {
	var resSpaces []types.Space
	var err error
	canRead := false
	if req.CurrentUser != "" {
		canRead, err = c.repoComponent.CheckCurrentUserPermission(ctx, req.CurrentUser, req.Namespace, rebac.NamespaceCanRead)
		if err != nil {
			slog.ErrorContext(ctx, "failed to check namespace permission",
				slog.String("namespace", req.Namespace), slog.String("user", req.CurrentUser),
				slog.Any("error", err))
			canRead = false
		}
	}
	onlyPublic := !canRead
	spaces, total, err := c.spaceStore.ByOrgPath(ctx, req.Namespace, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get org spaces,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	for _, data := range spaces {
		spaceStatus, _ := c.status(ctx, &data)
		resSpaces = append(resSpaces, types.Space{
			ID:            data.ID,
			Name:          data.Repository.Name,
			Nickname:      data.Repository.Nickname,
			Description:   data.Repository.Description,
			Likes:         data.Repository.Likes,
			Path:          data.Repository.Path,
			Private:       data.Repository.Private,
			CreatedAt:     data.CreatedAt,
			UpdatedAt:     data.Repository.UpdatedAt,
			RepositoryID:  data.Repository.ID,
			CoverImageUrl: data.CoverImageUrl,
			Status:        spaceStatus.Status,
			MinReplica:    data.MinReplica,
		})
	}

	return resSpaces, total, nil
}

// UserSpaces get spaces of owner and visible to current user
func (c *spaceComponentImpl) UserSpaces(ctx context.Context, req *types.UserSpacesReq) ([]types.Space, int, error) {
	onlyPublic := req.Owner != req.CurrentUser
	ms, total, err := c.spaceStore.ByUsername(ctx, req, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get spaces by username,%w", err)
		return nil, 0, newError
	}

	var resSpaces []types.Space
	for _, data := range ms {
		spaceStatus, _ := c.status(ctx, &data)
		endpoint := c.getEndpoint(spaceStatus.SvcName, &data)
		resSpaces = append(resSpaces, types.Space{
			ID:            data.ID,
			Name:          data.Repository.Name,
			Nickname:      data.Repository.Nickname,
			Description:   data.Repository.Description,
			Likes:         data.Repository.Likes,
			Path:          data.Repository.Path,
			RepositoryID:  data.RepositoryID,
			Private:       data.Repository.Private,
			CreatedAt:     data.CreatedAt,
			UpdatedAt:     data.Repository.UpdatedAt,
			Hardware:      data.Hardware,
			Status:        spaceStatus.Status,
			CoverImageUrl: data.CoverImageUrl,
			Sdk:           data.Sdk,
			Endpoint:      endpoint,
			MinReplica:    data.MinReplica,
		})
	}

	return resSpaces, total, nil
}

func (c *spaceComponentImpl) UserLikesSpaces(ctx context.Context, req *types.UserCollectionReq, userID int64) ([]types.Space, int, error) {
	ms, total, err := c.spaceStore.ByUserLikes(ctx, userID, req.PageSize, req.Page)
	if err != nil {
		newError := fmt.Errorf("failed to get spaces by username,%w", err)
		return nil, 0, newError
	}

	var resSpaces []types.Space
	for _, data := range ms {
		spaceStatus, _ := c.status(ctx, &data)
		resSpaces = append(resSpaces, types.Space{
			ID:            data.ID,
			Name:          data.Repository.Name,
			Nickname:      data.Repository.Nickname,
			Description:   data.Repository.Description,
			Likes:         data.Repository.Likes,
			Path:          data.Repository.Path,
			Private:       data.Repository.Private,
			CreatedAt:     data.CreatedAt,
			UpdatedAt:     data.Repository.UpdatedAt,
			Hardware:      data.Hardware,
			Status:        spaceStatus.Status,
			CoverImageUrl: data.CoverImageUrl,
			MinReplica:    data.MinReplica,
		})
	}

	return resSpaces, total, nil
}

func (c *spaceComponentImpl) ListByPath(ctx context.Context, paths []string, currentUser string) ([]*types.Space, error) {
	if len(paths) == 0 {
		return nil, nil
	}

	var spaces []*types.Space
	onlyPublic := currentUser == ""
	spacesData, err := c.spaceStore.ListByPath(ctx, paths, onlyPublic)
	if err != nil {
		return nil, fmt.Errorf("list space db failed, %w", err)
	}
	for _, data := range spacesData {
		if data.Repository == nil {
			continue
		}
		if data.Repository.Private {
			if currentUser == "" {
				continue
			}
			allow, err := c.repoComponent.AllowReadAccessRepo(ctx, data.Repository, currentUser)
			if err != nil {
				return nil, fmt.Errorf("failed to check space read permission, error: %w", err)
			}
			if !allow {
				continue
			}
		}
		spaceStatus, _ := c.status(ctx, &data)
		var tags []types.RepoTag
		for _, tag := range data.Repository.Tags {
			tags = append(tags, types.RepoTag{
				Name:      tag.Name,
				Category:  tag.Category,
				Group:     tag.Group,
				BuiltIn:   tag.BuiltIn,
				ShowName:  tag.I18nKey, //ShowName:  tag.ShowName,
				I18nKey:   tag.I18nKey,
				CreatedAt: tag.CreatedAt,
				UpdatedAt: tag.UpdatedAt,
			})
		}
		spaces = append(spaces, &types.Space{
			Name:          data.Repository.Name,
			Description:   data.Repository.Description,
			Path:          data.Repository.Path,
			Sdk:           data.Sdk,
			SdkVersion:    data.SdkVersion,
			Template:      data.Template,
			Hardware:      data.Hardware,
			CoverImageUrl: data.CoverImageUrl,
			License:       data.Repository.License,
			Private:       data.Repository.Private,
			Likes:         data.Repository.Likes,
			CreatedAt:     data.Repository.CreatedAt,
			UpdatedAt:     data.Repository.UpdatedAt,
			Tags:          tags,
			Status:        spaceStatus.Status,
			RepositoryID:  data.Repository.ID,
		})
	}
	return spaces, nil
}

func (c *spaceComponentImpl) AllowCallApi(ctx context.Context, spaceID int64, username string) (bool, error) {
	if username == "" {
		return false, errorx.ErrUserNotFound
	}
	s, err := c.spaceStore.ByID(ctx, spaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get space by id:%d, %w", spaceID, err)
	}
	fields := strings.Split(s.Repository.Path, "/")
	return c.repoComponent.AllowReadAccess(ctx, s.Repository.RepositoryType, fields[0], fields[1], username)
}

func (c *spaceComponentImpl) Delete(ctx context.Context, namespace, name, currentUser string) error {
	space, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		return fmt.Errorf("failed to find space, error: %w", err)
	}

	deleteDatabaseRepoReq := types.DeleteRepoReq{
		Username:  currentUser,
		Namespace: namespace,
		Name:      name,
		RepoType:  types.SpaceRepo,
	}
	repo, err := c.repoComponent.DeleteRepo(ctx, deleteDatabaseRepoReq)
	if err != nil {
		return fmt.Errorf("failed to delete repo of space, error: %w", err)
	}

	err = c.spaceStore.Delete(ctx, *space)
	if err != nil {
		return fmt.Errorf("failed to delete database space, error: %w", err)
	}

	// stop any running space instance
	go func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := c.stopSpaceDeploy(cleanCtx, namespace, name, space)
		if err != nil {
			slog.Error("stop space failed", slog.Any("error", err))
		}
	}()

	go func() {
		notificationCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		repoNotificationReq := types.RepoNotificationReq{
			RepoType:  types.SpaceRepo,
			RepoPath:  repo.Path,
			Operation: types.OperationDelete,
			UserUUID:  repo.User.UUID,
		}
		if err = c.repoComponent.SendAssetManagementMsg(notificationCtx, repoNotificationReq); err != nil {
			slog.Error("failed to send asset management notification message", slog.Any("req", repoNotificationReq), slog.Any("err", err))
		}
	}()

	c.syncCodeAgentIfExists(repo.User.UUID, repo.User.Username, repo.Path, types.CodeAgentSyncOperationDelete)

	return nil
}

func (c *spaceComponentImpl) Deploy(ctx context.Context, namespace, name, currentUser string) (int64, error) {
	space, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		slog.Error("can't find space to deploy", slog.Any("error", err), slog.String("namespace", namespace), slog.String("name", name))
		return -1, err
	}
	if err := c.requireSpaceOperationPermission(ctx, namespace, space, currentUser); err != nil {
		return -1, err
	}
	if !space.HasAppFile {
		return -1, errorx.NoEntryFile(errors.New("no app file"),
			errorx.Ctx().
				Set("path", fmt.Sprintf("%s/%s", namespace, name)),
		)
	}

	// The namespace is the billing owner.
	billingUUID, err := c.repoComponent.GetNamespaceBillingUUID(ctx, namespace)
	if err != nil {
		return -1, fmt.Errorf("failed to resolve billing namespace %s, error: %w", namespace, err)
	}

	exclusiveResp, err := c.spaceDeployResources(ctx, space, namespace, currentUser)
	if err != nil {
		return -1, err
	}
	annoStr, err := spaceDeployAnnotation(namespace, name, currentUser)
	if err != nil {
		return -1, err
	}
	containerPort, imageID, err := c.spaceRuntime(ctx, space)
	if err != nil {
		return -1, err
	}
	// map endpoint secure level from repo visibility so rproxy can allow
	// public access to endpoints (e.g. mcp_server spaces) of public repos
	secureLevel := types.EndpointPublic
	if space.Repository.Private {
		secureLevel = types.EndpointPrivate
	}

	// create deploy for space
	dr := types.DeployRequest{
		SpaceID:       space.ID,
		Path:          space.Repository.Path,
		GitPath:       space.Repository.GitPath,
		GitBranch:     space.Repository.DefaultBranch,
		CommitID:      c.spaceReleaseCommit(ctx, space.Repository),
		Sdk:           space.Sdk,
		SdkVersion:    space.SdkVersion,
		Template:      space.Template,
		Env:           space.Env,
		Hardware:      space.Hardware,
		Secret:        space.Secrets,
		RepoID:        space.Repository.ID,
		ModelID:       0,
		UserID:        space.Repository.UserID,
		Annotation:    annoStr,
		ImageID:       imageID,
		Type:          types.SpaceType,
		UserUUID:      billingUUID,
		SKU:           space.SKU,
		ContainerPort: containerPort,
		Variables:     space.Variables,
		ClusterID:     space.ClusterID,
		SecureLevel:   secureLevel,

		OwnerNamespace: namespace,
		DeployExtend: types.DeployExtend{
			NodeAffinity: exclusiveResp.NodeAffinity,
			Tolerations:  exclusiveResp.Tolerations,
		},
	}
	dr = c.updateDeployRepoBySpace(dr, space)

	deployID, err := c.deployer.Deploy(ctx, dr)
	if err != nil {
		return -1, err
	}

	c.syncCodeAgentIfExists(billingUUID, namespace, space.Repository.Path, types.CodeAgentSyncOperationUpdate)
	return deployID, nil
}

func (c *spaceComponentImpl) spaceDeployResources(ctx context.Context, space *database.Space, namespace, operator string) (*types.CheckExclusiveResp, error) {
	resID, err := strconv.ParseInt(space.SKU, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid space %s resource id %s, error: %w", space.Repository.Path, space.SKU, err)
	}
	resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, resID)
	if err != nil {
		return nil, fmt.Errorf("fail to find resource by id %d, error: %w", resID, err)
	}
	slog.InfoContext(ctx, "deploy space with resource", "resource_id", resource.ID, "namespace", namespace, "username", operator, "cluster_id", resource.ClusterID)
	return c.repoComponent.CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{
		UserName: namespace, ClusterID: resource.ClusterID, CurrentUser: operator,
	}, resource)
}

func spaceDeployAnnotation(namespace, name, operator string) (string, error) {
	annotation, err := json.Marshal(map[string]string{
		types.ResTypeKey:    string(types.SpaceRepo),
		types.ResNameKey:    namespace + "/" + name,
		types.ResDeployUser: operator,
	})
	return string(annotation), err
}

func (c *spaceComponentImpl) spaceRuntime(ctx context.Context, space *database.Space) (int, string, error) {
	containerPort := types.DefaultContainerPort
	switch space.Sdk {
	case types.GRADIO.Name:
		containerPort = types.GRADIO.Port
	case types.STREAMLIT.Name:
		containerPort = types.STREAMLIT.Port
	case types.NGINX.Name:
		containerPort = types.NGINX.Port
	case types.DOCKER.Name:
		template, err := c.templateStore.FindByName(ctx, types.DOCKER.Name, space.Template)
		if err != nil {
			return 0, "", fmt.Errorf("fail to query %s template %s error: %w", types.DOCKER.Name, space.Template, err)
		}
		return template.Port, "", nil
	case types.MCPSERVER.Name:
		containerPort = types.MCPSERVER.Port
	}

	var frame *database.RuntimeFramework
	var err error
	// Earlier SDK versions use the legacy Space runtime.
	if (space.Sdk == types.GRADIO.Name && space.SdkVersion != types.GRADIO.Version) ||
		(space.Sdk == types.STREAMLIT.Name && space.SdkVersion != types.STREAMLIT.Version) {
		frame, err = c.rfs.FindByFrameNameAndDriverVersion(ctx, "space", EngineVersion103, space.DriverVersion)
		if err != nil {
			return 0, "", fmt.Errorf("cannot find available (%s) runtime framework, %w", EngineVersion103, err)
		}
	} else {
		frame, err = c.rfs.FindSpaceLatestVersion(ctx, "space", space.DriverVersion)
		if err != nil {
			return 0, "", fmt.Errorf("cannot find available latest space runtime framework, %w", err)
		}
	}
	if frame == nil {
		return containerPort, "", nil
	}
	return containerPort, frame.FrameImage, nil
}

func (c *spaceComponentImpl) Wakeup(ctx context.Context, namespace, name, currentUser string) error {
	s, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		slog.ErrorContext(ctx, "No space found", slog.Any("error", err), slog.String("namespace", namespace), slog.String("name", name))
		return err
	}
	if err := c.requireSpaceWakeupAccess(ctx, s, currentUser); err != nil {
		return err
	}
	if !s.HasAppFile {
		return errorx.NoEntryFile(errors.New("no app file"),
			errorx.Ctx().
				Set("path", fmt.Sprintf("%s/%s", namespace, name)),
		)
	}
	// get latest Deploy for space
	deploy, err := c.deployTaskStore.GetLatestDeployBySpaceID(ctx, s.ID)
	if err != nil {
		return fmt.Errorf("can't get space deployment,%w", err)
	}
	dr := types.DeployRequest{
		SpaceID:   s.ID,
		Namespace: namespace,
		Name:      name,
		SvcName:   deploy.SvcName,
		Endpoint:  deploy.Endpoint,
		ClusterID: deploy.ClusterID,
	}
	if err := bindSpaceWakeup(&dr, s, deploy, currentUser); err != nil {
		return err
	}
	return c.deployer.Wakeup(ctx, dr)
}

func (c *spaceComponentImpl) Stop(ctx context.Context, namespace, name, currentUser string) error {
	s, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		slog.Error("can't stop space", slog.Any("error", err), slog.String("namespace", namespace), slog.String("name", name))
		return err
	}
	if err := c.requireSpaceOperationPermission(ctx, namespace, s, currentUser); err != nil {
		return err
	}
	// A missing entry in a rejected push must not prevent stopping the previous release.
	if !spaceAdmissionEnabled && !s.HasAppFile {
		return errorx.NoEntryFile(errors.New("no app file"),
			errorx.Ctx().
				Set("path", fmt.Sprintf("%s/%s", namespace, name)),
		)
	}

	err = c.stopSpaceDeploy(ctx, namespace, name, s)
	if err != nil {
		return fmt.Errorf("fail stop space %s/%s deploy error: %w", namespace, name, err)
	}
	return nil
}

func (c *spaceComponentImpl) requireSpaceOperationPermission(ctx context.Context, namespace string, space *database.Space, currentUser string) error {
	if currentUser == "" || space.Repository == nil {
		return errorx.ErrForbiddenMsg(fmt.Sprintf("invalid user or space %s", namespace))
	}
	if space.Repository.User.Username == currentUser {
		return nil
	}

	namespaceInfo, err := c.userSvcClient.GetNameSpaceInfo(ctx, namespace)
	if err != nil {
		return fmt.Errorf("failed to get namespace %s, error: %w", namespace, err)
	}
	if namespaceInfo == nil {
		return errorx.ErrForbiddenMsg(fmt.Sprintf("do not have namespace %s", namespace))
	}
	if namespaceInfo.NSType != types.OrganizationNamespaceType {
		return errorx.ErrForbiddenMsg(fmt.Sprintf("namespace %s is not organization namespace, type: %s",
			namespace, namespaceInfo.NSType))
	}

	canWrite, err := c.repoComponent.CheckCurrentUserPermission(ctx, currentUser, namespace, rebac.NamespaceCanWrite)
	if err != nil {
		return fmt.Errorf("failed to check namespace write permission, error: %w", err)
	}
	if canWrite {
		return nil
	}

	return errorx.ErrForbiddenMsg("only the space creator or namespace admin/writer can operate this space")
}

func (c *spaceComponentImpl) stopSpaceDeploy(ctx context.Context, namespace, name string, s *database.Space) error {
	// get latest Deploy of space
	deploy, err := c.deployTaskStore.GetLatestDeployBySpaceID(ctx, s.ID)
	if err != nil {
		slog.Error("can't get space deployment", slog.Any("error", err), slog.Any("space id", s.ID))
		return fmt.Errorf("can't get space deployment,%w", err)
	}

	dr := types.DeployRequest{
		SpaceID:   s.ID,
		Namespace: namespace,
		Name:      name,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}
	dr = c.updateDeployRepoByDeploy(dr, deploy)

	if deploy.Status == deployCommon.Building {
		deployTasks, err := c.deployTaskStore.GetDeployTasksOfDeploy(ctx, deploy.ID)
		if err != nil {
			return fmt.Errorf("can't get space deployment,%w", err)
		}

		sort.Slice(deployTasks, func(i, j int) bool {
			return deployTasks[i].ID > deployTasks[j].ID
		})

		if len(deployTasks) < 2 {
			return fmt.Errorf("can't get space deployment")
		}
		buildTask := deployTasks[1]

		req := types.ImageBuildStopReq{
			OrgName:   namespace,
			SpaceName: name,
			DeployId:  fmt.Sprintf("%d", deploy.ID),
			TaskId:    fmt.Sprintf("%d", buildTask.ID),
			ClusterID: deploy.ClusterID,
		}

		err = c.deployer.StopBuild(ctx, req)
		if err != nil {
			return fmt.Errorf("can't stop space service build for service '%s', %w", deploy.SvcName, err)
		}
	}
	err = c.deployer.Stop(ctx, dr)
	if err != nil {
		return fmt.Errorf("can't stop space service deploy for service '%s', %w", deploy.SvcName, err)
	}

	err = c.deployTaskStore.StopDeploy(ctx, types.SpaceRepo, deploy.RepoID, deploy.ID)
	if err != nil {
		return fmt.Errorf("failed to update space deploy status to stopped for deploy ID '%d', %w", deploy.ID, err)
	}
	return nil
}

// FixHasEntryFile checks whether git repo has entry point file and update space's HasAppFile property in db
func (c *spaceComponentImpl) FixHasEntryFile(ctx context.Context, s *database.Space) *database.Space {
	hasAppFile := c.HasEntryFile(ctx, s)
	if s.HasAppFile != hasAppFile {
		s.HasAppFile = hasAppFile
		_ = c.spaceStore.Update(ctx, *s)
	}

	return s
}

func (c *spaceComponentImpl) status(ctx context.Context, s *database.Space) (types.SpaceStatus, error) {
	if !s.HasAppFile {
		if s.Sdk == types.NGINX.Name {
			return types.SpaceStatus{
				Status: SpaceStatusNoNGINXConf,
			}, nil
		}
		return types.SpaceStatus{
			Status: SpaceStatusNoAppFile,
		}, nil
	}
	// get latest Deploy for space by space id
	deploy, err := c.deployTaskStore.GetLatestDeployBySpaceID(ctx, s.ID)
	if err != nil || deploy == nil {
		return types.SpaceStatus{
			Status: SpaceStatusStopped,
		}, fmt.Errorf("failed to get latest space deploy by space id %d, error: %w", s.ID, err)
	}

	svcName, statusCode, _, err := c.deployer.Status(ctx, types.DeployRequest{
		DeployID: deploy.ID,
	}, false)
	if err != nil {
		return types.SpaceStatus{
			Status: SpaceStatusStopped,
		}, fmt.Errorf("failed to get latest space deploy by space id %d, error: %w", s.ID, err)
	}

	slog.Debug("space deploy", "deploy_id", deploy.ID, "space_id", s.ID)
	return types.SpaceStatus{
		SvcName:   svcName,
		Status:    deployStatusCodeToString(statusCode),
		DeployID:  deploy.ID,
		ClusterID: deploy.ClusterID,
	}, nil
}

func (c *spaceComponentImpl) Status(ctx context.Context, namespace, name string) (string, string, error) {
	s, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		return "", SpaceStatusStopped, fmt.Errorf("can't find space by path status, error: %w", err)
	}
	spaceStatus, err := c.status(ctx, s)
	return spaceStatus.SvcName, spaceStatus.Status, err
}

// StatusByPaths queries status for multiple spaces in a single query
// paths is a slice of space paths in the format "namespace/name"
// Returns a map where key is the path and value is the status string
func (c *spaceComponentImpl) StatusByPaths(ctx context.Context, paths []string) (map[string]string, error) {
	if len(paths) == 0 {
		return make(map[string]string), nil
	}

	dbSpaces, err := c.spaceStore.ListByPath(ctx, paths, false)
	if err != nil {
		return nil, fmt.Errorf("failed to find spaces by paths, error: %w", err)
	}

	pathToDBSpace := make(map[string]*database.Space)
	spaceIDs := make([]int64, 0, len(dbSpaces))
	for i := range dbSpaces {
		space := &dbSpaces[i]
		path := space.Repository.Path
		pathToDBSpace[path] = space
		spaceIDs = append(spaceIDs, space.ID)
	}

	// Get latest deploys for all spaces in one query
	deployMap, err := c.deployTaskStore.GetLatestDeploysBySpaceIDs(ctx, spaceIDs)
	if err != nil {
		return nil, err
	}

	result := make(map[string]string)
	for _, path := range paths {
		dbSpace, exists := pathToDBSpace[path]
		if !exists {
			// Space not found, set status to Empty
			result[path] = SpaceStatusEmpty
			continue
		}

		if !dbSpace.HasAppFile {
			if dbSpace.Sdk == types.NGINX.Name {
				result[path] = SpaceStatusNoNGINXConf
			} else {
				result[path] = SpaceStatusNoAppFile
			}
			continue
		}

		deploy, hasDeploy := deployMap[dbSpace.ID]
		if !hasDeploy || deploy == nil {
			result[path] = SpaceStatusStopped
			continue
		}

		result[path] = deployStatusCodeToString(deploy.Status)
	}

	return result, nil
}

func (c *spaceComponentImpl) Logs(ctx context.Context, namespace, name, since, instance string) (*deploy.MultiLogReader, error) {
	s, err := c.spaceStore.FindByPath(ctx, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("can't find space for logs, error: %w", err)
	}
	return c.deployer.Logs(ctx, types.DeployRequest{
		SpaceID:   s.ID,
		Namespace: namespace,
		Name:      name,
		Since:     since,
		Instance:  instance,
	})
}

// HasEntryFile checks whether space repo has entry point file to run with
func (c *spaceComponentImpl) HasEntryFile(ctx context.Context, space *database.Space) bool {
	namespace, name := space.Repository.NamespaceAndName()
	entryFile := types.EntryFileAppFile
	if space.Sdk == types.NGINX.Name {
		entryFile = types.EntryFileNginx
	} else if space.Sdk == types.DOCKER.Name {
		entryFile = types.EntryFileDockerfile
	}

	return c.hasEntryFile(ctx, namespace, name, entryFile)
}

func (c *spaceComponentImpl) hasEntryFile(ctx context.Context, namespace, name, entryFile string) bool {
	var req gitserver.GetRepoInfoByPathReq
	req.Namespace = namespace
	req.Name = name
	// root dir
	req.Path = ""
	req.RepoType = types.SpaceRepo
	files, err := c.git.GetRepoFileTree(ctx, req)
	if err != nil {
		slog.Error("check repo entry file existence failed", slog.Any("entryFile", entryFile), slog.Any("eror", err))
		return false
	}

	for _, f := range files {
		if f.Type == "file" && f.Path == entryFile {
			return true
		}
	}

	return false
}

func (c *spaceComponentImpl) mergeUpdateSpaceRequest(ctx context.Context, space *database.Space, req *types.UpdateSpaceReq) error {
	// Do not update column value if request body do not have it
	if req.Sdk != nil {
		space.Sdk = *req.Sdk
	}
	if req.SdkVersion != nil {
		space.SdkVersion = *req.SdkVersion
	}
	if req.Env != nil {
		space.Env = *req.Env
	}
	if req.Secrets != nil {
		space.Secrets = *req.Secrets
	}
	if req.Template != nil {
		space.Template = *req.Template
	}
	if req.CoverImageUrl != nil {
		space.CoverImageUrl = *req.CoverImageUrl
	}

	if req.ResourceID != nil {
		resource, err := lookupKubernetesResource(ctx, c.spaceResourceStore, *req.ResourceID)
		if err != nil {
			return fmt.Errorf("can't find space resource by id, resource id:%d, error:%w", *req.ResourceID, err)
		}
		space.Hardware = resource.Resources
		space.SKU = strconv.FormatInt(resource.ID, 10)

		var hardware types.HardWare
		err = json.Unmarshal([]byte(resource.Resources), &hardware)
		if err != nil {
			slog.ErrorContext(ctx, "invalid hardware setting", slog.Any("error", err))
			return fmt.Errorf("invalid hardware setting, %w", err)
		}
		resourceType := deployCommon.ResourceType(hardware)
		if resourceType == types.ResourceTypeCPU { // only cpu resource
			space.DriverVersion = ""
		} else {
			if req.DriverVersion == nil {
				// set default value(compatible old version) latest cuda version by resocouurce type
				frame, err := c.FindSpaceLatestCUDAVersion(ctx, string(resourceType))
				if err != nil {
					return fmt.Errorf("can't find latest cuda version for space resource, resource type:%s, error:%w", string(resourceType), err)
				}

				req.DriverVersion = &frame.DriverVersion
			}
			space.DriverVersion = *req.DriverVersion
		}

	}

	if req.Variables != nil {
		space.Variables = *req.Variables
	}

	if req.ClusterID != nil {
		space.ClusterID = *req.ClusterID
	}

	if req.MinReplica != nil {
		space.MinReplica = *req.MinReplica
	}
	return nil
}

func (c *spaceComponentImpl) GetByID(ctx context.Context, spaceID int64) (*database.Space, error) {
	return c.spaceStore.ByID(ctx, spaceID)
}

func (c *spaceComponentImpl) MCPIndex(ctx context.Context, repoFilter *types.RepoFilter, per, page int) ([]*types.MCPService, int, error) {
	var (
		resSpaces []*types.MCPService
		err       error
	)
	repos, total, err := c.repoComponent.PublicToUser(ctx, types.SpaceRepo, repoFilter.Username, repoFilter, per, page)
	if err != nil {
		newError := fmt.Errorf("failed to get public space repos,error:%w", err)
		return nil, 0, newError
	}
	var repoIDs []int64
	for _, repo := range repos {
		repoIDs = append(repoIDs, repo.ID)
	}
	spaces, err := c.spaceStore.ByRepoIDs(ctx, repoIDs)
	if err != nil {
		newError := fmt.Errorf("failed to get spaces by repo ids,error:%w", err)
		return nil, 0, newError
	}

	// loop through repos to keep the repos in sort order
	for _, repo := range repos {
		var space *database.Space
		for _, s := range spaces {
			if s.RepositoryID == repo.ID {
				space = &s
				space.Repository = repo
				break
			}
		}
		if space == nil {
			continue
		}

		spaceStatus, _ := c.status(ctx, space)
		endpoint := c.getEndpoint(spaceStatus.SvcName, space)

		resSpaces = append(resSpaces, &types.MCPService{
			ID:           space.ID,
			Name:         space.Repository.Name,
			Description:  space.Repository.Description,
			Path:         space.Repository.Path,
			License:      space.Repository.License,
			Private:      space.Repository.Private,
			CreatedAt:    space.Repository.CreatedAt,
			UpdatedAt:    space.Repository.UpdatedAt,
			Status:       spaceStatus.Status,
			RepositoryID: space.Repository.ID,
			SvcName:      spaceStatus.SvcName,
			Endpoint:     endpoint,
		})
	}
	return resSpaces, total, nil
}

func (c *spaceComponentImpl) GetMCPServiceBySvcName(ctx context.Context, svcName, currentUser string) (*types.MCPService, error) {
	deploy, err := c.deployTaskStore.GetDeployBySvcName(ctx, svcName)
	if err != nil {
		return nil, fmt.Errorf("failed to get deploy by svcName %s, error: %w", svcName, err)
	}

	space, err := c.spaceStore.ByID(ctx, deploy.SpaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get space by id %d, error: %w", deploy.SpaceID, err)
	}

	// Match rproxy MCP Space auth: public requires a logged-in user;
	// private requires owner or namespace read permission.
	allow, err := c.repoComponent.AllowAccessEndpoint(ctx, currentUser, deploy)
	if err != nil {
		return nil, fmt.Errorf("failed to check mcp endpoint access for svc %s, error: %w", svcName, err)
	}
	if !allow {
		return nil, errorx.ErrForbiddenMsg(fmt.Sprintf("no permission to access mcp service '%s'", svcName))
	}

	// Prefer the in-cluster deploy endpoint for aigateway MCP proxy so
	// requests reach the pod directly instead of bouncing through rproxy.
	// Fall back to the public Space URL when the deploy has no endpoint yet.
	endpoint := deploy.Endpoint
	proxyHost := ""
	if endpoint == "" {
		endpoint = c.getEndpoint(deploy.SvcName, space)
	} else if deploy.ClusterID != "" {
		cluster, err := c.clusterInfoStore.ByClusterID(ctx, deploy.ClusterID)
		if err != nil {
			return nil, fmt.Errorf("failed to get cluster by id %s, error: %w", deploy.ClusterID, err)
		}
		target, host, err := common.ExtractDeployTargetAndHost(ctx, &cluster, types.EndpointReq{
			ClusterID: deploy.ClusterID,
			Target:    deploy.Endpoint,
			Endpoint:  deploy.Endpoint,
			SvcName:   deploy.SvcName,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to resolve mcp proxy target for svc %s, error: %w", svcName, err)
		}
		endpoint = target
		proxyHost = host
	}

	resSvc := &types.MCPService{
		ID:           space.ID,
		Name:         space.Repository.Name,
		Description:  space.Repository.Description,
		Path:         space.Repository.Path,
		Env:          space.Env,
		License:      space.Repository.License,
		Private:      space.Repository.Private,
		CreatedAt:    space.Repository.CreatedAt,
		UpdatedAt:    space.Repository.UpdatedAt,
		Status:       deployStatusCodeToString(deploy.Status),
		RepositoryID: space.Repository.ID,
		SvcName:      deploy.SvcName,
		Endpoint:     endpoint,
		ProxyHost:    proxyHost,
	}

	return resSvc, nil
}

func (c *spaceComponentImpl) getEndpoint(svcName string, space *database.Space) string {
	if space == nil {
		return ""
	}
	return buildSpaceEndpoint(svcName, space.Sdk, c.publicRootDomain, c.serverBaseUrl)
}

func buildSpaceEndpoint(svcName, sdk, publicRootDomain, serverBaseURL string) string {
	if len(svcName) < 1 {
		return ""
	}
	if publicRootDomain != "" {
		return fmt.Sprintf("%s.%s", svcName, publicRootDomain)
	}
	var endpoint string
	if sdk == types.STREAMLIT.Name || sdk == types.GRADIO.Name {
		// FastAPI-based apps redirect with HTTP 307 if the endpoint lacks a trailing slash.
		endpoint, _ = url.JoinPath(serverBaseURL, "endpoint", svcName, "/")
	} else {
		endpoint, _ = url.JoinPath(serverBaseURL, "endpoint", svcName)
	}
	endpoint = strings.Replace(endpoint, "http://", "", 1)
	endpoint = strings.Replace(endpoint, "https://", "", 1)

	return endpoint
}

// GetSupportedCUDAVersion returns the supported CUDA version based on the input resource type (cpu/gpu/npu, etc.)
func (c *spaceComponentImpl) GetSupportedCUDAVersions(ctx context.Context, resourceType string) ([]string, error) {
	frames, err := c.rfs.FindSpaceSupportedCUDAVersions(ctx, resourceType)
	if err != nil {
		return nil, err
	}

	var versions = []string{}
	for _, frame := range frames {
		versions = append(versions, frame.DriverVersion)
	}
	return versions, nil
}

func (c *spaceComponentImpl) FindSpaceLatestCUDAVersion(ctx context.Context, computeType string) (*database.RuntimeFramework, error) {
	frames, err := c.rfs.FindSpaceSupportedCUDAVersions(ctx, computeType)
	if err != nil {
		return nil, err
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("no supported cuda version found for compute type %s", computeType)
	}

	slices.SortFunc(frames, func(i, j database.RuntimeFramework) int {
		if i.DriverVersion == "" {
			return -1
		}
		if j.DriverVersion == "" {
			return 1
		}
		iDriverVersion, jDriverVersion := i.DriverVersion, j.DriverVersion
		// Pre-process: semver package requires version to start with "v", so we add it uniformly
		if !strings.HasPrefix(iDriverVersion, "v") {
			iDriverVersion = fmt.Sprintf("v%s", iDriverVersion)
		}
		if !strings.HasPrefix(jDriverVersion, "v") {
			jDriverVersion = fmt.Sprintf("v%s", jDriverVersion)
		}

		// 1: a > b
		// 0: a == b
		// -1: a < b
		return semver.Compare(iDriverVersion, jDriverVersion)
	})

	return &frames[len(frames)-1], nil
}

const (
	// SpaceStatusEmpty is the init status by default
	SpaceStatusEmpty        = ""
	SpaceStatusPending      = "Pending"
	SpaceStatusBuilding     = "Building"
	SpaceStatusBuildFailed  = "BuildingFailed"
	SpaceStatusDeploying    = "Deploying"
	SpaceStatusDeployFailed = "DeployFailed"
	SpaceStatusRunning      = "Running"
	SpaceStatusRuntimeError = "RuntimeError"
	SpaceStatusStopped      = "Stopped"
	SpaceStatusSleeping     = "Sleeping"

	SpaceStatusNoAppFile   = "NoAppFile"
	RepoStatusDeleted      = "Deleted"
	SpaceStatusNoNGINXConf = "NoNGINXConf"
	ResourceUnhealthy      = "ResourceUnhealthy"
)
