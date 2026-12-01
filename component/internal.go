package component

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	pb "gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/dataviewer"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component/checker"
)

type internalComponentImpl struct {
	config           *config.Config
	sshKeyStore      database.SSHKeyStore
	repoStore        database.RepoStore
	tokenStore       database.AccessTokenStore
	namespaceStore   database.NamespaceStore
	repoComponent    RepoComponent
	gitServer        gitserver.GitServer
	dataviewer       dataviewer.DataviewerClient
	callbackCheckers []checker.GitCallbackChecker
}

type InternalComponent interface {
	RepositoryID(ctx context.Context, kind types.RepositoryType, namespace, name string) (int64, error)
	Allowed(ctx context.Context) (bool, error)
	SSHAllowed(ctx context.Context, req types.SSHAllowedReq) (*types.SSHAllowedResp, error)
	GetAuthorizedKeys(ctx context.Context, key string) (*database.SSHKey, error)
	GetCommitDiff(ctx context.Context, req types.GetDiffBetweenTwoCommitsReq) (*types.GiteaCallbackPushReq, error)
	LfsAuthenticate(ctx context.Context, req types.LfsAuthenticateReq) (*types.LfsAuthenticateResp, error)
	TriggerDataviewerWorkflow(ctx context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error)
	CheckGitCallback(ctx context.Context, req types.GitalyAllowedReq) (bool, error)
}

func NewInternalComponent(config *config.Config) (InternalComponent, error) {
	var err error
	c := &internalComponentImpl{}
	c.config = config
	c.sshKeyStore = database.NewSSHKeyStore()
	c.repoStore = database.NewRepoStore()
	c.repoComponent, err = NewRepoComponentImpl(config)
	c.tokenStore = database.NewAccessTokenStore()
	c.namespaceStore = database.NewNamespaceStore()
	c.dataviewer = dataviewer.NewDataviewerClient(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create data viewer client, error:%w", err)
	}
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
	keyId, err := strconv.ParseInt(req.KeyID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse key ID, err: %v", err)
	}
	sshKey, err := c.sshKeyStore.FindByID(ctx, keyId)
	if err != nil {
		return nil, fmt.Errorf("failed to find ssh key by id, err: %v", err)
	}
	if err := checkUserAccountStatus(sshKey.User); err != nil {
		return nil, err
	}
	switch req.Action {
	case "git-receive-pack":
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
		KeyID:            int(sshKey.ID),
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

// GetAuthorizedKeys resolves an SSH key only while its owner account is allowed.
func (c *internalComponentImpl) GetAuthorizedKeys(ctx context.Context, key string) (*database.SSHKey, error) {
	fingerprint, err := common.CalculateAuthorizedSSHKeyFingerprint(key)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate authorized keys fingerprint, error: %v", err)
	}
	sshKey, err := c.sshKeyStore.FindByFingerpringSHA256(ctx, fingerprint)
	if err != nil {
		return nil, fmt.Errorf("failed to get authorized keys, error: %v", err)
	}
	if err := checkUserAccountStatus(sshKey.User); err != nil {
		return nil, err
	}
	return sshKey, nil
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

// LfsAuthenticate checks the SSH key owner before issuing LFS credentials.
func (c *internalComponentImpl) LfsAuthenticate(ctx context.Context, req types.LfsAuthenticateReq) (*types.LfsAuthenticateResp, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, err: %v", err)
	}
	if repo == nil {
		return nil, errors.New("repo not found")
	}
	keyId, err := strconv.ParseInt(req.KeyID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse key ID, err: %v", err)
	}
	sshKey, err := c.sshKeyStore.FindByID(ctx, keyId)
	if err != nil {
		return nil, fmt.Errorf("failed to find ssh key by id, err: %v", err)
	}
	if err := checkUserAccountStatus(sshKey.User); err != nil {
		return nil, err
	}
	if repo.Private {
		allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, sshKey.User.Username)
		if err != nil {
			return nil, errorx.ErrUnauthorized
		}
		if !allowed {
			return nil, errorx.ErrForbidden
		}
	}
	token, err := c.tokenStore.GetUserGitToken(ctx, sshKey.User.Username)
	if err != nil {
		return nil, fmt.Errorf("failed to find git token by username, err: %v", err)
	}
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	return &types.LfsAuthenticateResp{
		Username: sshKey.User.Username,
		LfsToken: token.Token,
		RepoPath: c.config.APIServer.PublicDomain + "/" + filepath.Join(repoType, req.Namespace, req.Name+".git"),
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
