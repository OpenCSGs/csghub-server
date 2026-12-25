package component

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	pb "gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/dataviewer"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component/checker"
)

type internalComponentImpl struct {
	config           *config.Config
	sshKeyStore      database.SSHKeyStore
	repoStore        database.RepoStore
	shellKeys        cache.RedisClient
	namespaceStore   database.NamespaceStore
	repoComponent    RepoComponent
	gitServer        gitserver.GitServer
	dataviewer       dataviewer.DataviewerClient
	callbackCheckers []checker.GitCallbackChecker
}

type InternalComponent interface {
	ConfirmModelPush(ctx context.Context, req types.PostReceiveReq) error
	RepositoryID(ctx context.Context, kind types.RepositoryType, namespace, name string) (int64, error)
	Allowed(ctx context.Context) (bool, error)
	SSHAllowed(ctx context.Context, req types.SSHAllowedReq) (*types.SSHAllowedResp, error)
	GetAuthorizedKeys(ctx context.Context, key string) (*types.AuthorizedSSHKey, error)
	GetCommitDiff(ctx context.Context, req types.GetDiffBetweenTwoCommitsReq) (*types.GiteaCallbackPushReq, error)
	LfsAuthenticate(ctx context.Context, req types.LfsAuthenticateReq) (*types.LfsAuthenticateResp, error)
	TriggerDataviewerWorkflow(ctx context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error)
	CheckGitCallback(ctx context.Context, req types.GitalyAllowedReq) (bool, error)
	CheckProtectedBranch(ctx context.Context, req types.GitalyAllowedReq) (bool, error)
}

func NewInternalComponent(config *config.Config, shellKeys cache.RedisClient) (InternalComponent, error) {
	var err error
	c := &internalComponentImpl{}
	c.config = config
	c.sshKeyStore = database.NewSSHKeyStore()
	c.repoStore = database.NewRepoStore()
	c.repoComponent, err = NewRepoComponentImpl(config)
	if err != nil {
		return nil, fmt.Errorf("create repository component: %w", err)
	}
	c.shellKeys = shellKeys
	c.namespaceStore = database.NewNamespaceStore()
	c.dataviewer = dataviewer.NewDataviewerClient(config)
	git, err := git.NewGitServer(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create git server: %w", err)
	}
	fileSizeChecker, err := checker.NewFileSizeChecker(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create file size checker: %w", err)
	}
	lfsExistsChecker, err := checker.NewLFSExistsChecker(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create lfs exists checker: %w", err)
	}
	skillFileChecker, err := checker.NewSkillFileChecker(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create skill file checker: %w", err)
	}

	c.callbackCheckers = append(c.callbackCheckers, fileSizeChecker, lfsExistsChecker, skillFileChecker)
	c.gitServer = git
	return c, nil
}

func (c *internalComponentImpl) RepositoryID(ctx context.Context, kind types.RepositoryType, namespace, name string) (int64, error) {
	repo, err := c.repoStore.FindByPath(ctx, kind, namespace, name)
	if err != nil {
		return 0, err
	}
	if repo == nil {
		return 0, errors.New("repository not found")
	}
	return repo.ID, nil
}

func (c *internalComponentImpl) Allowed(ctx context.Context) (bool, error) {
	return true, nil
}

// SSHAllowed checks the key owner account before authorizing each SSH operation.
func (c *internalComponentImpl) SSHAllowed(ctx context.Context, req types.SSHAllowedReq) (*types.SSHAllowedResp, error) {
	namespace, err := c.namespaceStore.FindByPath(ctx, req.Namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to find namespace %s: %v", req.Namespace, err)
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, err: %v", err)
	}
	if repo == nil {
		return nil, errors.New("repo not found")
	}
	sshKey, err := c.resolveShellKey(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}
	switch req.Action {
	case "git-receive-pack":
		if c.config.IsMultiSyncReadOnlyAccount(sshKey.User.Username) {
			return nil, errorx.ErrForbidden
		}
		allowed, err := c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, sshKey.User.Username)
		if err != nil {
			return nil, errorx.ErrUnauthorized
		}
		if !allowed {
			return nil, errorx.ErrForbidden
		}
	case "git-upload-pack":
		if repo.Private {
			allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, sshKey.User.Username)
			if err != nil {
				return nil, errorx.ErrUnauthorized
			}
			if !allowed {
				return nil, errorx.ErrForbidden
			}
		}
	}
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	transfer, err := c.gitServer.PublicGitTransfer(ctx, gitserver.PublicGitTransferReq{RepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name})
	if err != nil {
		return nil, err
	}

	return &types.SSHAllowedResp{
		Success:          true,
		Message:          "allowed",
		Repo:             req.Repo,
		UserID:           strconv.FormatInt(sshKey.User.ID, 10),
		KeyType:          "ssh",
		KeyID:            sshKey.handle,
		ProjectID:        int(repo.ID),
		RootNamespaceID:  int(namespace.ID),
		GitConfigOptions: append([]string{"uploadpack.allowFilter=true", "uploadpack.allowAnySHA1InWant=true"}, transfer.GitConfigOptions...),
		Gitaly: types.Gitaly{
			Repo: pb.Repository{
				StorageName:  c.config.GitalyServer.Storage,
				RelativePath: transfer.RelativePath,
				GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
			},
			Address: c.config.GitalyServer.Address,
			Token:   c.config.GitalyServer.Token,
		},
		StatusCode: 200,
	}, nil
}

func (c *internalComponentImpl) GetCommitDiff(ctx context.Context, req types.GetDiffBetweenTwoCommitsReq) (*types.GiteaCallbackPushReq, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, err: %v", err)
	}
	if repo == nil {
		return nil, errors.New("repo not found")
	}
	diffs, err := c.gitServer.GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace:     req.Namespace,
		Name:          req.Name,
		RepoType:      req.RepoType,
		Ref:           req.Ref,
		LeftCommitId:  req.LeftCommitId,
		RightCommitId: req.RightCommitId,
		Private:       repo.Private,
		DefaultBranch: repo.DefaultBranch,
	})
	if err != nil {
		return nil, err
	}
	return diffs, nil
}

// LfsAuthenticate issues an operation-scoped credential for the current SSH key owner.
func (c *internalComponentImpl) LfsAuthenticate(ctx context.Context, req types.LfsAuthenticateReq) (*types.LfsAuthenticateResp, error) {
	key, err := c.resolveShellKey(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}
	user := key.User
	if user.Username == "" || (req.UserID != "" && req.UserID != strconv.FormatInt(user.ID, 10)) {
		return nil, errorx.ErrForbidden
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil || repo == nil {
		return nil, errorx.ErrForbidden
	}
	op := types.LFSBatchOperation(req.Operation)
	var allowed bool
	switch op {
	case types.LFSBatchDownload:
		allowed, err = c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, user.Username)
	case types.LFSBatchUpload:
		if c.config.IsMultiSyncReadOnlyAccount(user.Username) {
			return nil, errorx.ErrForbidden
		}
		allowed, err = c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, user.Username)
	}
	if err != nil || !allowed {
		return nil, errorx.ErrForbidden
	}

	scope := gitlfs.Scope{
		KeyID: key.ID, RepositoryID: repo.ID, Operation: op,
		Repository: gitlfs.RepositoryPath(req.RepoType, req.Namespace, req.Name),
	}
	token, err := gitlfs.Sign(c.config, user.UUID, scope)
	if err != nil {
		return nil, err
	}
	return &types.LfsAuthenticateResp{
		Username: user.Username, LfsToken: token, ExpiresIn: int(gitlfs.Lifetime.Seconds()),
		RepoPath: strings.TrimRight(c.config.APIServer.PublicDomain, "/") + scope.Repository,
	}, nil
}

func (c *internalComponentImpl) TriggerDataviewerWorkflow(ctx context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error) {
	res, err := c.dataviewer.TriggerWorkflow(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("fail to trigger dataviewer workflow, error: %w", err)
	}
	return res, nil
}
func (c *internalComponentImpl) CheckGitCallback(ctx context.Context, req types.GitalyAllowedReq) (bool, error) {
	for _, checker := range c.callbackCheckers {
		allowed, err := checker.Check(ctx, req)
		if !allowed {
			return false, err
		}
	}

	return true, nil
}

// CheckProtectedBranch rejects a direct push that updates a protected branch.
// Gitaly's internal actor ids mark server-initiated operations and bypass the
// rule; all other actors are resolved before the repository decision runs.
func (c *internalComponentImpl) CheckProtectedBranch(ctx context.Context, req types.GitalyAllowedReq) (bool, error) {
	if strings.TrimSpace(req.Changes) == "" {
		return true, nil
	}
	if req.Protocol == "web" && req.UserID == commitsession.InternalHookUserID {
		err := c.checkModelPush(ctx, req)
		return err == nil, err
	}
	if req.UserID == commitsession.HookUserID {
		return true, nil
	}
	parts := strings.Split(strings.TrimPrefix(req.GlRepository, "/"), "/")
	if len(parts) != 3 {
		return true, nil
	}
	repoType := types.RepositoryType(strings.TrimSuffix(parts[0], "s"))
	namespace, name := parts[1], parts[2]

	branches, deletions := changedBranches(req.Changes)
	if len(branches) == 0 {
		return true, nil
	}
	if req.Protocol != "web" {
		deletions = nil
	}
	userID, username, err := c.resolveGitalyActor(ctx, req)
	if err != nil {
		return false, err
	}
	legacyPublish := req.Protocol == "http" && req.UserID == commitsession.PublishHookUserID
	if userID == 0 && username == "" && !legacyPublish {
		return false, errorx.ErrForbiddenMsg("cannot identify the pushing user")
	}
	if err := c.repoComponent.CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: repoType, Namespace: namespace, Name: name,
		Branches: branches, DeletedBranches: deletions, Username: username, UserID: userID, RequireUnprotected: legacyPublish,
	}); err != nil {
		return false, err
	}
	err = c.checkModelPush(ctx, req)
	return err == nil, err
}

// changedBranches extracts branch updates and identifies which are deletions.
func changedBranches(changes string) (branches, deletions []string) {
	for _, line := range strings.Split(strings.TrimRight(changes, "\n"), "\n") {
		change, ok := commitsession.ParseRefChange(line)
		if !ok {
			continue
		}
		branch, ok := strings.CutPrefix(change.Ref, "refs/heads/")
		if !ok || branch == "" {
			continue
		}
		branches = append(branches, branch)
		if strings.Trim(change.NewOID, "0") == "" {
			deletions = append(deletions, branch)
		}
	}
	return branches, deletions
}

// resolveGitalyActor identifies the user behind a Gitaly hook request.
func (c *internalComponentImpl) resolveGitalyActor(ctx context.Context, req types.GitalyAllowedReq) (int64, string, error) {
	switch {
	case req.UserID != "":
		id, err := strconv.ParseInt(req.UserID, 10, 64)
		if err != nil {
			return 0, "", errorx.ErrForbiddenMsg("cannot identify the pushing user")
		}
		return id, "", nil
	case req.KeyID != "":
		key, err := c.resolveShellKey(ctx, req.KeyID)
		if err != nil {
			return 0, "", errorx.ErrForbiddenMsg("cannot identify the pushing user")
		}
		return 0, key.User.Username, nil
	case req.Username != "":
		return 0, req.Username, nil
	default:
		return 0, "", nil
	}
}
