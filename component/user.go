package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type UserComponent interface {
	Datasets(ctx context.Context, req *types.UserDatasetsReq) ([]types.Dataset, int, error)
	Models(ctx context.Context, req *types.UserModelsReq) ([]types.Model, int, error)
	Codes(ctx context.Context, req *types.UserModelsReq) ([]types.Code, int, error)
	Spaces(ctx context.Context, req *types.UserSpacesReq) ([]types.Space, int, error)
	AddLikes(ctx context.Context, req *types.UserLikesRequest) error
	// user likes collection
	LikesCollection(ctx context.Context, req *types.UserCollectionReq) ([]types.Collection, int, error)
	// UserCollections get collections of owner or visible to current user
	Collections(ctx context.Context, req *types.UserCollectionReq) ([]types.Collection, int, error)
	LikeCollection(ctx context.Context, req *types.UserLikesRequest) error
	UnLikeCollection(ctx context.Context, req *types.UserLikesRequest) error
	DeleteLikes(ctx context.Context, req *types.UserLikesRequest) error
	LikesSpaces(ctx context.Context, req *types.UserCollectionReq) ([]types.Space, int, error)
	LikesCodes(ctx context.Context, req *types.UserModelsReq) ([]types.Code, int, error)
	LikesModels(ctx context.Context, req *types.UserModelsReq) ([]types.Model, int, error)
	LikesDatasets(ctx context.Context, req *types.UserDatasetsReq) ([]types.Dataset, int, error)
	ListDeploys(ctx context.Context, repoType types.RepositoryType, req *types.DeployReq) ([]types.DeployRequest, int, error)
	ListInstances(ctx context.Context, req *types.UserRepoReq) ([]types.DeployRequest, int, error)
	ListServerless(ctx context.Context, req types.DeployReq) ([]types.DeployRequest, int, error)
	CreateUserResource(ctx context.Context, req types.CreateUserResourceReq) error
	DeleteUserResource(ctx context.Context, username string, orderDetailId int64) error
	// GetUserResource
	GetUserResource(ctx context.Context, req types.GetUserResourceReq) ([]types.UserResourcesResp, int, float64, error)
	GetUserByName(ctx context.Context, userName string) (*database.User, error)
	Prompts(ctx context.Context, req *types.UserPromptsReq) ([]types.PromptRes, int, error)
	Evaluations(ctx context.Context, req *types.UserEvaluationReq) ([]types.ArgoWorkFlowRes, int, error)
	MCPServers(ctx context.Context, req *types.UserMCPsReq) ([]types.MCPServer, int, error)
	Skills(ctx context.Context, req *types.UserMCPsReq) ([]types.Skill, int, error)
	LikesMCPServers(ctx context.Context, req *types.UserMCPsReq) ([]types.MCPServer, int, error)
	ListNotebooks(ctx context.Context, req *types.DeployReq) ([]types.NotebookRes, int, error)
	ListFinetunes(ctx context.Context, req *types.UserEvaluationReq) ([]types.ArgoWorkFlowRes, int, error)
	LikesSkills(ctx context.Context, req *types.UserMCPsReq) ([]types.Skill, int, error)
	// ListDeploysByNamespace lists run deploys (e.g. inference) by owner namespace (org or user).
	ListDeploysByNamespace(ctx context.Context, req *types.OrgRunDeploysReq) ([]types.DeployRequest, int, error)
	// ListNotebooksByNamespace lists notebooks by owner namespace (org or user).
	ListNotebooksByNamespace(ctx context.Context, req *types.OrgNotebooksReq) ([]types.NotebookRes, int, error)
}

func NewUserComponent(config *config.Config) (UserComponent, error) {
	c := &userComponentImpl{}
	c.modelStore = database.NewModelStore()
	c.userStore = database.NewUserStore()
	c.datasetStore = database.NewDatasetStore()
	c.codeStore = database.NewCodeStore()
	c.spaceStore = database.NewSpaceStore()
	c.namespaceStore = database.NewNamespaceStore()
	c.collectionStore = database.NewCollectionStore()
	c.spaceResourceStore = database.NewSpaceResourceStore()
	c.userResourcesStore = database.NewUserResourcesStore()
	var err error
	c.spaceComponent, err = NewSpaceComponent(config)
	if err != nil {
		newError := fmt.Errorf("failed to create space component,error:%w", err)
		return nil, newError
	}
	c.gitServer, err = git.NewGitServer(config)
	if err != nil {
		newError := fmt.Errorf("failed to create git server,error:%w", err)
		return nil, newError
	}

	c.repoComponent, err = NewRepoComponentImpl(config)
	if err != nil {
		newError := fmt.Errorf("failed to create repo component,error:%w", err)
		return nil, newError
	}
	c.deployer = deploy.NewDeployer()
	c.userLikeStore = database.NewUserLikesStore()
	c.repoStore = database.NewRepoStore()
	c.deployTaskStore = database.NewDeployTaskStore()
	c.accountingComponent, err = NewAccountingComponent(config)
	if err != nil {
		return nil, err
	}
	c.promptStore = database.NewPromptStore()
	c.workflowStore = database.NewArgoWorkFlowStore()
	c.clusterStore = database.NewClusterInfoStore()
	c.mcpServerStore = database.NewMCPServerStore()
	c.skillStore = database.NewSkillStore()
	c.config = config
	c.presigner = initPresigner(config)
	return c, nil
}

type userComponentImpl struct {
	userStore           database.UserStore
	modelStore          database.ModelStore
	datasetStore        database.DatasetStore
	codeStore           database.CodeStore
	spaceStore          database.SpaceStore
	namespaceStore      database.NamespaceStore
	gitServer           gitserver.GitServer
	spaceComponent      SpaceComponent
	repoComponent       RepoComponent
	deployer            deploy.Deployer
	userLikeStore       database.UserLikesStore
	repoStore           database.RepoStore
	deployTaskStore     database.DeployTaskStore
	collectionStore     database.CollectionStore
	accountingComponent AccountingComponent
	spaceResourceStore  database.SpaceResourceStore
	userResourcesStore  database.UserResourcesStore
	promptStore         database.PromptStore
	workflowStore       database.ArgoWorkFlowStore
	clusterStore        database.ClusterInfoStore
	mcpServerStore      database.MCPServerStore
	skillStore          database.SkillStore
	config              *config.Config
	presigner           presignURLer
}

func (c *userComponentImpl) filteredUserRepos(ctx context.Context, repoType types.RepositoryType, owner, currentUser string, filter *types.RepoFilter, per, page int) ([]*database.Repository, int, error) {
	if filter == nil {
		return nil, 0, nil
	}
	appliedFilter := *filter
	appliedFilter.Owner = owner
	appliedFilter.Username = currentUser
	return c.repoComponent.PublicToUser(ctx, repoType, currentUser, &appliedFilter, per, page)
}

func repoIDsFromRepositories(repos []*database.Repository) []int64 {
	repoIDs := make([]int64, 0, len(repos))
	for _, repo := range repos {
		repoIDs = append(repoIDs, repo.ID)
	}
	return repoIDs
}

func (c *userComponentImpl) Datasets(ctx context.Context, req *types.UserDatasetsReq) ([]types.Dataset, int, error) {
	var resDatasets []types.Dataset
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	if req.Filter != nil {
		repos, total, err := c.filteredUserRepos(ctx, types.DatasetRepo, req.Owner, req.CurrentUser, req.Filter, req.PageSize, req.Page)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user dataset repos,error:%w", err)
		}
		if len(repos) == 0 {
			return []types.Dataset{}, total, nil
		}
		ds, err := c.datasetStore.ByRepoIDs(ctx, repoIDsFromRepositories(repos))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user datasets,error:%w", err)
		}
		datasetByRepoID := make(map[int64]database.Dataset, len(ds))
		for _, data := range ds {
			datasetByRepoID[data.RepositoryID] = data
		}
		for _, repo := range repos {
			data, ok := datasetByRepoID[repo.ID]
			if !ok {
				continue
			}
			resDatasets = append(resDatasets, types.Dataset{
				ID:           data.ID,
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  repo.Description,
				Likes:        repo.Likes,
				Downloads:    repo.DownloadCount,
				Path:         repo.Path,
				RepositoryID: data.RepositoryID,
				Private:      repo.Private,
				CreatedAt:    data.CreatedAt,
				UpdatedAt:    repo.UpdatedAt,
			})
		}
		return resDatasets, total, nil
	}

	onlyPublic := req.Owner != req.CurrentUser
	ds, total, err := c.datasetStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get user datasets,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	for _, data := range ds {
		resDatasets = append(resDatasets, types.Dataset{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resDatasets, total, nil
}

func (c *userComponentImpl) Models(ctx context.Context, req *types.UserModelsReq) ([]types.Model, int, error) {
	var resModels []types.Model
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	if req.Filter != nil {
		repos, total, err := c.filteredUserRepos(ctx, types.ModelRepo, req.Owner, req.CurrentUser, req.Filter, req.PageSize, req.Page)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user model repos,error:%w", err)
		}
		if len(repos) == 0 {
			return []types.Model{}, total, nil
		}
		ms, err := c.modelStore.ByRepoIDs(ctx, repoIDsFromRepositories(repos))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user models,error:%w", err)
		}
		modelByRepoID := make(map[int64]database.Model, len(ms))
		for _, data := range ms {
			modelByRepoID[data.RepositoryID] = data
		}
		for _, repo := range repos {
			data, ok := modelByRepoID[repo.ID]
			if !ok {
				continue
			}
			resModels = append(resModels, types.Model{
				ID:           data.ID,
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  repo.Description,
				Likes:        repo.Likes,
				Downloads:    repo.DownloadCount,
				Path:         repo.Path,
				RepositoryID: data.RepositoryID,
				Private:      repo.Private,
				CreatedAt:    data.CreatedAt,
				UpdatedAt:    repo.UpdatedAt,
			})
		}
		return resModels, total, nil
	}

	onlyPublic := req.Owner != req.CurrentUser
	ms, total, err := c.modelStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get user models,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	for _, data := range ms {
		resModels = append(resModels, types.Model{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resModels, total, nil
}

func (c *userComponentImpl) Codes(ctx context.Context, req *types.UserModelsReq) ([]types.Code, int, error) {
	var resCodes []types.Code
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	if req.Filter != nil {
		repos, total, err := c.filteredUserRepos(ctx, types.CodeRepo, req.Owner, req.CurrentUser, req.Filter, req.PageSize, req.Page)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user code repos,error:%w", err)
		}
		if len(repos) == 0 {
			return []types.Code{}, total, nil
		}
		codes, err := c.codeStore.ByRepoIDs(ctx, repoIDsFromRepositories(repos))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user codes,error:%w", err)
		}
		codeByRepoID := make(map[int64]database.Code, len(codes))
		for _, data := range codes {
			codeByRepoID[data.RepositoryID] = data
		}
		for _, repo := range repos {
			data, ok := codeByRepoID[repo.ID]
			if !ok {
				continue
			}
			resCodes = append(resCodes, types.Code{
				ID:           data.ID,
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  repo.Description,
				Likes:        repo.Likes,
				Downloads:    repo.DownloadCount,
				Path:         repo.Path,
				RepositoryID: data.RepositoryID,
				Private:      repo.Private,
				CreatedAt:    data.CreatedAt,
				UpdatedAt:    repo.UpdatedAt,
			})
		}
		return resCodes, total, nil
	}

	onlyPublic := req.Owner != req.CurrentUser
	ms, total, err := c.codeStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get user codes,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	for _, data := range ms {
		resCodes = append(resCodes, types.Code{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resCodes, total, nil
}

func (c *userComponentImpl) Spaces(ctx context.Context, req *types.UserSpacesReq) ([]types.Space, int, error) {
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	if req.Filter != nil {
		appliedFilter := *req.Filter
		appliedFilter.Owner = req.Owner
		appliedFilter.Username = req.CurrentUser
		if appliedFilter.SpaceSDK == "" {
			appliedFilter.SpaceSDK = req.SDK
		}
		spaces, total, err := c.spaceComponent.Index(ctx, &appliedFilter, req.PageSize, req.Page, false)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user spaces,error:%w", err)
		}
		var resSpaces []types.Space
		for _, space := range spaces {
			if space == nil {
				continue
			}
			resSpaces = append(resSpaces, *space)
		}
		return resSpaces, total, nil
	}

	return c.spaceComponent.UserSpaces(ctx, req)
}

func (c *userComponentImpl) AddLikes(ctx context.Context, req *types.UserLikesRequest) error {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return newError
	}
	var likesRepoIDs []int64
	likesRepoIDs = append(likesRepoIDs, req.RepoID)

	var opts []database.SelectOption
	opts = append(opts, database.Columns("id", "repository_type", "path", "user_id", "private"))

	likesRepos, err := c.repoStore.FindByIds(ctx, likesRepoIDs, opts...)
	if err != nil {
		return fmt.Errorf("failed to get likes repositories by ids, error: %w", err)
	}
	likesRepos, err = c.repoComponent.VisiableToUser(ctx, likesRepos, req.CurrentUser)
	if err != nil {
		return fmt.Errorf("failed to check likes repositories visiable to user:%s, %w", req.CurrentUser, err)
	}

	if len(likesRepos) < 1 {
		return fmt.Errorf("do not found likes repositories visiable to user:%s, %w", req.CurrentUser, err)
	}

	err = c.userLikeStore.Add(ctx, user.ID, req.RepoID)
	return err
}

// user likes collection
func (c *userComponentImpl) LikesCollection(ctx context.Context, req *types.UserSpacesReq) ([]types.Collection, int, error) {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, 0, fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}
	collections, total, err := c.collectionStore.ByUserLikes(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		newError := fmt.Errorf("failed to get collections by username,%w", err)
		return nil, 0, newError
	}

	var newCollection []types.Collection
	temporaryVariable, _ := json.Marshal(collections)
	err = json.Unmarshal(temporaryVariable, &newCollection)
	if err != nil {
		return nil, 0, err
	}

	return newCollection, total, nil
}

// UserCollections get collections of owner or visible to current user
func (c *userComponentImpl) Collections(ctx context.Context, req *types.UserCollectionReq) ([]types.Collection, int, error) {
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	onlyPublic := req.Owner != req.CurrentUser
	collections, total, err := c.collectionStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get collections by username,%w", err)
		return nil, 0, newError
	}

	var newCollection []types.Collection
	temporaryVariable, _ := json.Marshal(collections)
	err = json.Unmarshal(temporaryVariable, &newCollection)
	if err != nil {
		return nil, 0, err
	}

	return newCollection, total, nil
}

func (c *userComponentImpl) LikeCollection(ctx context.Context, req *types.UserLikesRequest) error {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return newError
	}

	collection, err := c.collectionStore.FindById(ctx, req.CollectionID)
	if err != nil {
		return fmt.Errorf("failed to get likes collection by id, error: %w", err)
	}

	if collection.Private && collection.UserID != user.ID {
		return fmt.Errorf("no permission to like this collection for user:%s", req.CurrentUser)
	}

	err = c.userLikeStore.LikeCollection(ctx, user.ID, req.CollectionID)
	return err
}

func (c *userComponentImpl) UnLikeCollection(ctx context.Context, req *types.UserLikesRequest) error {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		return newError
	}
	err = c.userLikeStore.UnLikeCollection(ctx, user.ID, req.CollectionID)
	return err
}

func (c *userComponentImpl) DeleteLikes(ctx context.Context, req *types.UserLikesRequest) error {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		return newError
	}
	err = c.userLikeStore.Delete(ctx, user.ID, req.RepoID)
	return err
}

func (c *userComponentImpl) LikesSpaces(ctx context.Context, req *types.UserCollectionReq) ([]types.Space, int, error) {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, 0, fmt.Errorf("user %s not found: %w", req.CurrentUser, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}
	return c.spaceComponent.UserLikesSpaces(ctx, req, user.ID)
}

func (c *userComponentImpl) LikesCodes(ctx context.Context, req *types.UserModelsReq) ([]types.Code, int, error) {
	var resCodes []types.Code
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}

	ms, total, err := c.codeStore.UserLikesCodes(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		newError := fmt.Errorf("failed to get user codes,error:%w", err)
		return nil, 0, newError
	}

	for _, data := range ms {
		resCodes = append(resCodes, types.Code{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resCodes, total, nil
}

func (c *userComponentImpl) LikesModels(ctx context.Context, req *types.UserModelsReq) ([]types.Model, int, error) {
	var resModels []types.Model
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}

	ms, total, err := c.modelStore.UserLikesModels(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		newError := fmt.Errorf("failed to get user models,error:%w", err)
		return nil, 0, newError
	}

	for _, data := range ms {
		resModels = append(resModels, types.Model{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resModels, total, nil
}

func (c *userComponentImpl) LikesDatasets(ctx context.Context, req *types.UserDatasetsReq) ([]types.Dataset, int, error) {
	var resDatasets []types.Dataset
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}

	ds, total, err := c.datasetStore.UserLikesDatasets(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		newError := fmt.Errorf("failed to get user datasets,error:%w", err)
		return nil, 0, newError
	}

	for _, data := range ds {
		resDatasets = append(resDatasets, types.Dataset{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resDatasets, total, nil
}

func (c *userComponentImpl) ListServerless(ctx context.Context, req types.DeployReq) ([]types.DeployRequest, int, error) {
	deploys, total, err := c.deployTaskStore.ListServerless(ctx, req)
	if err != nil {
		newError := fmt.Errorf("failed to get user serverless for %s with error:%w", req.RepoType, err)
		return nil, 0, newError
	}

	var resDeploys []types.DeployRequest
	for _, deploy := range deploys {
		repoPath := strings.TrimPrefix(deploy.GitPath, string(req.RepoType)+"s_")
		resDeploys = append(resDeploys, types.DeployRequest{
			DeployID:         deploy.ID,
			DeployName:       deploy.DeployName,
			Path:             repoPath,
			RepoID:           deploy.RepoID,
			SvcName:          deploy.SvcName,
			Status:           deployStatusCodeToString(deploy.Status),
			Hardware:         deploy.Hardware,
			Env:              deploy.Env,
			RuntimeFramework: deploy.RuntimeFramework,
			ImageID:          deploy.ImageID,
			MinReplica:       deploy.MinReplica,
			MaxReplica:       deploy.MaxReplica,
			GitPath:          deploy.GitPath,
			GitBranch:        deploy.GitBranch,
			ClusterID:        deploy.ClusterID,
			SecureLevel:      deploy.SecureLevel,
			CreatedAt:        deploy.CreatedAt,
			UpdatedAt:        deploy.UpdatedAt,
			Type:             deploy.Type,
			SKU:              deploy.SKU,
			Task:             string(deploy.Task),
		})
	}
	return resDeploys, total, nil
}

func (c *userComponentImpl) ListDeploysByNamespace(ctx context.Context, req *types.OrgRunDeploysReq) ([]types.DeployRequest, int, error) {
	if req.CurrentUser != "" {
		canRead, err := c.repoComponent.CheckCurrentUserPermission(ctx, req.CurrentUser, req.Namespace, rebac.NamespaceCanRead)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to check namespace permission: %w", err)
		}
		if !canRead {
			return nil, 0, errorx.ErrForbiddenMsg("users do not have permission to view run deploys in this namespace")
		}
	}
	deployReq := &types.DeployReq{
		PageOpts:   types.PageOpts{Page: req.Page, PageSize: req.PageSize},
		RepoType:   req.RepoType,
		DeployType: req.DeployType,
	}
	deploys, total, err := c.deployTaskStore.ListDeployByOwnerNamespace(ctx, req.Namespace, deployReq)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get namespace deploys: %w", err)
	}
	var resDeploys []types.DeployRequest
	for _, deploy := range deploys {
		d := &database.Deploy{
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
			Status:    deploy.Status,
		}
		endpoint, provider := c.repoComponent.GenerateEndpoint(ctx, d)
		repoPath := strings.TrimPrefix(deploy.GitPath, string(req.RepoType)+"s_")
		var hardware types.HardWare
		_ = json.Unmarshal([]byte(deploy.Hardware), &hardware)
		resourceType := common.ResourceType(hardware)
		tag := ""
		tags, _ := c.repoStore.TagsWithCategory(ctx, deploy.RepoID, "task")
		if len(tags) > 0 {
			tag = tags[0].Name
		}
		resDeploys = append(resDeploys, types.DeployRequest{
			DeployID:         deploy.ID,
			DeployName:       deploy.DeployName,
			Path:             repoPath,
			RepoID:           deploy.RepoID,
			SvcName:          deploy.SvcName,
			Status:           deployStatusCodeToString(deploy.Status),
			Hardware:         deploy.Hardware,
			Env:              deploy.Env,
			RuntimeFramework: deploy.RuntimeFramework,
			ImageID:          deploy.ImageID,
			MinReplica:       deploy.MinReplica,
			MaxReplica:       deploy.MaxReplica,
			GitPath:          deploy.GitPath,
			GitBranch:        deploy.GitBranch,
			ClusterID:        deploy.ClusterID,
			SecureLevel:      deploy.SecureLevel,
			CreatedAt:        deploy.CreatedAt,
			UpdatedAt:        deploy.UpdatedAt,
			Type:             deploy.Type,
			Endpoint:         endpoint,
			Provider:         provider,
			ResourceType:     string(resourceType),
			RepoTag:          tag,
			Task:             string(deploy.Task),
		})
	}
	return resDeploys, total, nil
}

func (c *userComponentImpl) GetUserByName(ctx context.Context, userName string) (*database.User, error) {
	user, err := c.userStore.FindByUsername(ctx, userName, types.UserWithAdminPermissions)
	if err != nil {
		return nil, fmt.Errorf("failed to check for the presence of the user %s,error:%w", userName, err)
	}
	return &user, nil
}

func (c *userComponentImpl) Prompts(ctx context.Context, req *types.UserPromptsReq) ([]types.PromptRes, int, error) {
	var resPrompts []types.PromptRes
	userExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	if !userExists {
		return nil, 0, fmt.Errorf("user not exists: %w", errorx.ErrNotFound)
	}

	if req.CurrentUser != "" {
		cuserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			newError := fmt.Errorf("failed to check for the presence of current user,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}

		if !cuserExists {
			return nil, 0, errors.New("current user not exists")
		}
	}

	onlyPublic := req.Owner != req.CurrentUser
	ds, total, err := c.promptStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		newError := fmt.Errorf("failed to get user prompts,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	for _, data := range ds {

		resPrompts = append(resPrompts, types.PromptRes{
			ID:           data.ID,
			Name:         data.Repository.Name,
			Nickname:     data.Repository.Nickname,
			Description:  data.Repository.Description,
			Likes:        data.Repository.Likes,
			Downloads:    data.Repository.DownloadCount,
			Path:         data.Repository.Path,
			RepositoryID: data.RepositoryID,
			Private:      data.Repository.Private,
			CreatedAt:    data.CreatedAt,
			UpdatedAt:    data.Repository.UpdatedAt,
		})
	}

	return resPrompts, total, nil
}

func (c *userComponentImpl) Evaluations(ctx context.Context, req *types.UserEvaluationReq) ([]types.ArgoWorkFlowRes, int, error) {

	_, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}

	evaluations, total, err := c.workflowStore.FindByUsernameWithTaskTypes(ctx, req.CurrentUser, evaluationTaskTypes, req.PageSize, req.Page)

	if err != nil {
		newError := fmt.Errorf("failed to get user evaluations,error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}
	ids := make([]int64, len(evaluations))
	for i := range evaluations {
		ids[i] = evaluations[i].ID
	}
	priorities := make(map[int64]int32, len(ids))
	if len(ids) > 0 {
		priorities, err = c.workflowStore.PrioritiesByIDs(ctx, ids)
		if err != nil {
			newError := fmt.Errorf("failed to get user evaluation priorities,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}
	}
	clusterRegions := make(map[string]string, len(evaluations))
	if len(evaluations) > 0 {
		clusters, err := c.clusterStore.List(ctx)
		if err != nil {
			newError := fmt.Errorf("failed to get clusters for user evaluations,error:%w", err)
			slog.Error(newError.Error())
			return nil, 0, newError
		}
		for _, cluster := range clusters {
			clusterRegions[cluster.ClusterID] = cluster.Region
		}
	}
	var res []types.ArgoWorkFlowRes
	for _, evaluation := range evaluations {
		res = append(res, types.ArgoWorkFlowRes{
			ID:            evaluation.ID,
			RepoIds:       evaluation.RepoIds,
			RepoType:      evaluation.RepoType,
			TaskName:      evaluation.TaskName,
			Username:      evaluation.Username,
			TaskId:        evaluation.TaskId,
			Status:        evaluation.Status,
			TaskType:      evaluation.TaskType,
			TaskDesc:      evaluation.TaskDesc,
			Datasets:      evaluation.Datasets,
			ResourceId:    evaluation.ResourceId,
			ResourceName:  evaluation.ResourceName,
			Reason:        evaluation.Reason,
			SubmitTime:    evaluation.SubmitTime,
			StartTime:     evaluation.StartTime,
			EndTime:       evaluation.EndTime,
			DownloadURL:   c.rewriteURLViaGateway(ctx, evaluation.DownloadURL),
			ResultURL:     c.rewriteURLViaGateway(ctx, evaluation.ResultURL),
			Image:         evaluation.Image,
			ClusterID:     evaluation.ClusterID,
			ClusterRegion: clusterRegions[evaluation.ClusterID],
			Priority:      priorities[evaluation.ID],

			RepoRevisions:    evaluation.RepoRevisions,
			DatasetRevisions: evaluation.DatasetRevisions,
			FrameworkConfig:  evaluation.FrameworkConfig,
			Hardware:         evaluation.Hardware,
		})
	}
	return res, total, nil
}

func (c *userComponentImpl) MCPServers(ctx context.Context, req *types.UserMCPsReq) ([]types.MCPServer, int, error) {
	ownerExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to check mcp owner, error: %w", err)
	}
	if !ownerExists {
		return nil, 0, fmt.Errorf("mcp owner does not exist: %w", errorx.ErrNotFound)
	}
	if len(req.CurrentUser) > 0 {
		currentUserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to check current user, error: %w", err)
		}
		if !currentUserExists {
			return nil, 0, errors.New("current user does not exist")
		}
	}

	if req.Filter != nil {
		repos, total, err := c.filteredUserRepos(ctx, types.MCPServerRepo, req.Owner, req.CurrentUser, req.Filter, req.PageSize, req.Page)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user mcp server repos, error: %w", err)
		}
		if len(repos) == 0 {
			return []types.MCPServer{}, total, nil
		}
		mcpServers, err := c.mcpServerStore.ByRepoIDs(ctx, repoIDsFromRepositories(repos))
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user mcp servers, error: %w", err)
		}
		mcpByRepoID := make(map[int64]database.MCPServer, len(mcpServers))
		for _, mcpServer := range mcpServers {
			mcpByRepoID[mcpServer.RepositoryID] = mcpServer
		}
		var resMCPs []types.MCPServer
		for _, repo := range repos {
			mcpServer, ok := mcpByRepoID[repo.ID]
			if !ok {
				continue
			}
			resMCPs = append(resMCPs, types.MCPServer{
				ID:           mcpServer.ID,
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  repo.Description,
				Likes:        repo.Likes,
				Downloads:    repo.DownloadCount,
				Path:         repo.Path,
				RepositoryID: mcpServer.RepositoryID,
				Private:      repo.Private,
				CreatedAt:    mcpServer.CreatedAt,
				UpdatedAt:    repo.UpdatedAt,
				Source:       repo.Source,
				SyncStatus:   repo.SyncStatus,
				License:      repo.License,
				GithubPath:   repo.GithubPath,
				ToolsNum:     mcpServer.ToolsNum,
				StarNum:      repo.StarCount,
			})
		}
		return resMCPs, total, nil
	}

	onlyPublic := req.Owner != req.CurrentUser
	mcpServers, total, err := c.mcpServerStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list owners %s mcp servers, error: %w", req.Owner, err)
	}
	var resMCPs []types.MCPServer

	for _, mcpServer := range mcpServers {
		resMCPs = append(resMCPs, types.MCPServer{
			ID:           mcpServer.ID,
			Name:         mcpServer.Repository.Name,
			Nickname:     mcpServer.Repository.Nickname,
			Description:  mcpServer.Repository.Description,
			Likes:        mcpServer.Repository.Likes,
			Downloads:    mcpServer.Repository.DownloadCount,
			Path:         mcpServer.Repository.Path,
			RepositoryID: mcpServer.RepositoryID,
			Private:      mcpServer.Repository.Private,
			CreatedAt:    mcpServer.CreatedAt,
			UpdatedAt:    mcpServer.Repository.UpdatedAt,
			Source:       mcpServer.Repository.Source,
			SyncStatus:   mcpServer.Repository.SyncStatus,
			License:      mcpServer.Repository.License,
			GithubPath:   mcpServer.Repository.GithubPath,
			ToolsNum:     mcpServer.ToolsNum,
			StarNum:      mcpServer.Repository.StarCount,
		})
	}

	return resMCPs, total, nil
}

func (c *userComponentImpl) Skills(ctx context.Context, req *types.UserSkillsReq) ([]types.Skill, int, error) {
	ownerExists, err := c.userStore.IsExist(ctx, req.Owner)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to check skill owner, error: %w", err)
	}
	if !ownerExists {
		return nil, 0, fmt.Errorf("skill owner does not exist: %w", errorx.ErrNotFound)
	}
	if len(req.CurrentUser) > 0 {
		currentUserExists, err := c.userStore.IsExist(ctx, req.CurrentUser)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to check current user, error: %w", err)
		}
		if !currentUserExists {
			return nil, 0, errors.New("current user does not exist")
		}
	}

	if req.Filter != nil {
		onlyPublic := req.Owner != req.CurrentUser
		repos, total, err := c.filteredUserRepos(ctx, types.SkillRepo, req.Owner, req.CurrentUser, req.Filter, req.PageSize, req.Page)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user skill repos, error: %w", err)
		}
		if len(repos) == 0 {
			return []types.Skill{}, total, nil
		}
		skills, err := c.skillStore.ByRepoIDs(ctx, repoIDsFromRepositories(repos), onlyPublic)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get filtered user skills, error: %w", err)
		}
		skillByRepoID := make(map[int64]database.Skill, len(skills))
		for _, skill := range skills {
			skillByRepoID[skill.RepositoryID] = skill
		}
		var resSkills []types.Skill
		for _, repo := range repos {
			skill, ok := skillByRepoID[repo.ID]
			if !ok {
				continue
			}
			resSkills = append(resSkills, types.Skill{
				ID:           skill.ID,
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  repo.Description,
				Likes:        repo.Likes,
				Downloads:    repo.DownloadCount,
				Path:         repo.Path,
				RepositoryID: skill.RepositoryID,
				Private:      repo.Private,
				CreatedAt:    skill.CreatedAt,
				UpdatedAt:    repo.UpdatedAt,
				Source:       repo.Source,
				SyncStatus:   repo.SyncStatus,
				License:      repo.License,
			})
		}
		return resSkills, total, nil
	}

	onlyPublic := req.Owner != req.CurrentUser
	skills, total, err := c.skillStore.ByUsername(ctx, req.Owner, req.PageSize, req.Page, onlyPublic)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list owners %s skills, error: %w", req.Owner, err)
	}
	var resSkills []types.Skill

	for _, skill := range skills {
		resSkills = append(resSkills, types.Skill{
			ID:           skill.ID,
			Name:         skill.Repository.Name,
			Nickname:     skill.Repository.Nickname,
			Description:  skill.Repository.Description,
			Likes:        skill.Repository.Likes,
			Downloads:    skill.Repository.DownloadCount,
			Path:         skill.Repository.Path,
			RepositoryID: skill.RepositoryID,
			Private:      skill.Repository.Private,
			CreatedAt:    skill.CreatedAt,
			UpdatedAt:    skill.Repository.UpdatedAt,
			Source:       skill.Repository.Source,
			SyncStatus:   skill.Repository.SyncStatus,
			License:      skill.Repository.License,
		})
	}

	return resSkills, total, nil
}

func (c *userComponentImpl) LikesMCPServers(ctx context.Context, req *types.UserMCPsReq) ([]types.MCPServer, int, error) {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get user by username %s, error: %w", req.CurrentUser, err)
	}

	mcpServers, total, err := c.mcpServerStore.UserLikes(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get user liked mcp servers, error: %w", err)
	}

	var res []types.MCPServer
	for _, mcpServer := range mcpServers {
		res = append(res, types.MCPServer{
			ID:           mcpServer.ID,
			Name:         mcpServer.Repository.Name,
			Nickname:     mcpServer.Repository.Nickname,
			Description:  mcpServer.Repository.Description,
			Likes:        mcpServer.Repository.Likes,
			Downloads:    mcpServer.Repository.DownloadCount,
			Path:         mcpServer.Repository.Path,
			RepositoryID: mcpServer.RepositoryID,
			Private:      mcpServer.Repository.Private,
			CreatedAt:    mcpServer.CreatedAt,
			UpdatedAt:    mcpServer.Repository.UpdatedAt,
			Source:       mcpServer.Repository.Source,
			SyncStatus:   mcpServer.Repository.SyncStatus,
			License:      mcpServer.Repository.License,
			GithubPath:   mcpServer.Repository.GithubPath,
			ToolsNum:     mcpServer.ToolsNum,
			StarNum:      mcpServer.Repository.StarCount,
		})
	}

	return res, total, nil
}

func (c *userComponentImpl) LikesSkills(ctx context.Context, req *types.UserMCPsReq) ([]types.Skill, int, error) {
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get user by username %s, error: %w", req.CurrentUser, err)
	}

	skills, total, err := c.skillStore.UserLikesSkills(ctx, user.ID, req.PageSize, req.Page)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get user liked skills, error: %w", err)
	}

	var res []types.Skill
	for _, skill := range skills {
		res = append(res, types.Skill{
			ID:           skill.ID,
			Name:         skill.Repository.Name,
			Nickname:     skill.Repository.Nickname,
			Description:  skill.Repository.Description,
			Likes:        skill.Repository.Likes,
			Downloads:    skill.Repository.DownloadCount,
			Path:         skill.Repository.Path,
			RepositoryID: skill.RepositoryID,
			Private:      skill.Repository.Private,
			CreatedAt:    skill.CreatedAt,
			UpdatedAt:    skill.Repository.UpdatedAt,
			Source:       skill.Repository.Source,
			SyncStatus:   skill.Repository.SyncStatus,
			License:      skill.Repository.License,
		})
	}

	return res, total, nil
}

func (c *userComponentImpl) ListFinetunes(ctx context.Context, req *types.UserEvaluationReq) ([]types.ArgoWorkFlowRes, int, error) {
	_, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		newError := fmt.Errorf("failed to check for the presence of the user, error:%w", err)
		return nil, 0, newError
	}

	evaluations, total, err := c.workflowStore.FindByUsername(ctx, req.CurrentUser, types.TaskTypeFinetune, req.PageSize, req.Page)

	if err != nil {
		newError := fmt.Errorf("failed to get user backend fintunes, error:%w", err)
		slog.Error(newError.Error())
		return nil, 0, newError
	}

	var res []types.ArgoWorkFlowRes
	for _, evaluation := range evaluations {
		res = append(res, types.ArgoWorkFlowRes{
			ID:           evaluation.ID,
			RepoIds:      evaluation.RepoIds,
			RepoType:     evaluation.RepoType,
			TaskName:     evaluation.TaskName,
			Username:     evaluation.Username,
			TaskId:       evaluation.TaskId,
			Status:       evaluation.Status,
			TaskType:     evaluation.TaskType,
			TaskDesc:     evaluation.TaskDesc,
			Datasets:     evaluation.Datasets,
			ResourceId:   evaluation.ResourceId,
			ResourceName: evaluation.ResourceName,
			Reason:       evaluation.Reason,
			SubmitTime:   evaluation.SubmitTime,
			StartTime:    evaluation.StartTime,
			EndTime:      evaluation.EndTime,
			DownloadURL:  c.rewriteURLViaGateway(ctx, evaluation.DownloadURL),
			ResultURL:    c.rewriteURLViaGateway(ctx, evaluation.ResultURL),
			Image:        evaluation.Image,
		})
	}
	return res, total, nil
}
