package component

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var (
	// ErrCommitSessionInvalid reports a malformed, tampered, or mismatched session token.
	ErrCommitSessionInvalid = errors.New("invalid commit session")
	// ErrCommitSessionExpired reports an expired session token.
	ErrCommitSessionExpired = errors.New("commit session expired")
	// ErrCommitSessionConflict reports a concurrent update of the staging or target branch.
	ErrCommitSessionConflict = errors.New("commit session conflict")
	// ErrCommitSessionEmptyRepo reports that a session was started on a branch without commits.
	ErrCommitSessionEmptyRepo = errors.New("commit sessions require a non-empty branch")
)

const defaultCommitSessionTTL = 24 * time.Hour

type commitSessionPayload struct {
	RepoID        int64                `json:"repo_id,omitempty"`
	RepoType      types.RepositoryType `json:"repo_type"`
	Namespace     string               `json:"namespace"`
	Name          string               `json:"name"`
	Revision      string               `json:"revision"`
	StagingBranch string               `json:"staging_branch"`
	BaseSha       string               `json:"base_sha"`
	Username      string               `json:"username"`
	ExpiresAt     int64                `json:"expires_at"`
}

type commitSessionIdentity struct {
	RepoType    types.RepositoryType
	Namespace   string
	Name        string
	Revision    string
	CurrentUser string
}

func (c *repoComponentImpl) commitSessionTTL() time.Duration {
	ttl := c.config.Git.CommitSessionTTL
	if ttl <= 0 {
		return defaultCommitSessionTTL
	}
	return time.Duration(ttl) * time.Second
}

func (c *repoComponentImpl) signCommitSession(encoded string) (string, error) {
	key := c.config.Git.CommitSessionSigningKey
	if err := commitsession.ValidateKey(key); err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(encoded))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (c *repoComponentImpl) newCommitSessionToken(payload commitSessionPayload) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal commit session: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	signature, err := c.signCommitSession(encoded)
	if err != nil {
		return "", err
	}
	return encoded + "." + signature, nil
}

func (c *repoComponentImpl) parseCommitSessionToken(token string) (*commitSessionPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, ErrCommitSessionInvalid
	}

	expected, err := c.signCommitSession(parts[0])
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(parts[1])) != 1 {
		return nil, ErrCommitSessionInvalid
	}

	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrCommitSessionInvalid
	}
	var payload commitSessionPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, ErrCommitSessionInvalid
	}
	if time.Now().Unix() > payload.ExpiresAt {
		return nil, ErrCommitSessionExpired
	}
	return &payload, nil
}

func (c *repoComponentImpl) validateCommitSession(token string, identity commitSessionIdentity, repoID int64) (*commitSessionPayload, error) {
	payload, err := c.parseCommitSessionToken(token)
	if err != nil {
		return nil, err
	}
	if payload.RepoType != identity.RepoType ||
		(payload.RepoID != 0 && payload.RepoID != repoID) ||
		payload.Namespace != identity.Namespace || payload.Name != identity.Name ||
		payload.Revision != identity.Revision ||
		payload.Username != identity.CurrentUser ||
		!strings.HasPrefix(payload.StagingBranch, types.CommitSessionStagingBranchPrefix) {
		return nil, ErrCommitSessionInvalid
	}
	return payload, nil
}

func (c *repoComponentImpl) findWritableRepo(ctx context.Context, repoType types.RepositoryType, namespace, name, currentUser string) (*database.Repository, error) {
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, err: %w", err)
	}
	if repo == nil {
		return nil, errors.New("repo not found")
	}

	permission, err := c.CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite)
	if err != nil {
		return nil, fmt.Errorf("failed to get user repo permission, error: %w", err)
	}
	if !permission {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to commit to this repo")
	}
	return repo, nil
}

// loadCommitSession resolves write permission and validates the session token
// against the request identity.
func (c *repoComponentImpl) loadCommitSession(ctx context.Context, identity commitSessionIdentity, token string) (*database.Repository, *commitSessionPayload, error) {
	repo, err := c.findWritableRepo(ctx, identity.RepoType, identity.Namespace, identity.Name, identity.CurrentUser)
	if err != nil {
		return nil, nil, err
	}
	payload, err := c.validateCommitSession(token, identity, repo.ID)
	if err != nil {
		return nil, nil, err
	}
	return repo, payload, nil
}

func (c *repoComponentImpl) branchTip(ctx context.Context, req gitserver.GetBranchReq) (string, error) {
	b, err := c.git.GetRepoBranchByName(ctx, req)
	if err != nil {
		return "", err
	}
	if b == nil || b.Commit.ID == "" {
		return "", nil
	}
	return b.Commit.ID, nil
}

// CreateCommitSession starts a batched commit session on the given branch.
func (c *repoComponentImpl) CreateCommitSession(ctx context.Context, req types.CreateCommitSessionReq) (*types.CreateCommitSessionResp, error) {
	repo, err := c.findWritableRepo(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		return nil, err
	}
	if err := c.CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
		Branches: []string{req.Revision}, Username: req.CurrentUser,
	}); err != nil {
		return nil, err
	}

	if commitsession.IsRepositoryStagingBranch(c.config.Git.CommitSessionSigningKey, req.RepoType, repo.ID, repo.Path, req.Revision) {
		return nil, ErrCommitSessionInvalid
	}
	baseSha, err := c.branchTip(ctx, gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: req.Revision})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve target branch, err: %w", err)
	}
	if baseSha == "" {
		return nil, ErrCommitSessionEmptyRepo
	}

	expiresAt := time.Now().Add(c.commitSessionTTL())
	payload := commitSessionPayload{
		RepoID:        repo.ID,
		RepoType:      req.RepoType,
		Namespace:     req.Namespace,
		Name:          req.Name,
		Revision:      req.Revision,
		StagingBranch: commitsession.NewRepositoryBranch(c.config.Git.CommitSessionSigningKey, req.RepoType, repo.ID, time.Now()),
		BaseSha:       baseSha,
		Username:      req.CurrentUser,
		ExpiresAt:     expiresAt.Unix(),
	}
	token, err := c.newCommitSessionToken(payload)
	if err != nil {
		return nil, err
	}

	if err := c.git.CreateBranch(ctx, gitserver.CreateBranchReq{
		ExpectedRepoID: repo.ID,
		RepoType:       req.RepoType,
		Namespace:      req.Namespace,
		Name:           req.Name,
		BranchName:     payload.StagingBranch,
		CommitID:       baseSha,
	}); err != nil {
		return nil, err
	}

	return &types.CreateCommitSessionResp{
		SessionID:     token,
		StagingBranch: payload.StagingBranch,
		BaseSha:       baseSha,
		ExpiresAt:     expiresAt.UTC().Format(time.RFC3339),
	}, nil
}

// CommitSessionBatch appends one batch of file actions to the staging branch.
func (c *repoComponentImpl) CommitSessionBatch(ctx context.Context, req types.CommitSessionBatchReq) (*types.CommitSessionBatchResp, error) {
	repo, payload, err := c.loadCommitSession(ctx, commitSessionIdentity{
		RepoType:    req.RepoType,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Revision:    req.Revision,
		CurrentUser: req.CurrentUser,
	}, req.SessionID)
	if err != nil {
		return nil, err
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("failed to find user, err: %w", err)
	}

	stagingTip, err := c.branchTip(ctx, gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: payload.StagingBranch})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve staging branch, err: %w", err)
	}

	if stagingTip == "" || stagingTip != req.ExpectedOldSha {
		return nil, ErrCommitSessionConflict
	}
	// Batches can only be published while the target still points to the base.
	targetTip, err := c.branchTip(ctx, gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: req.Revision})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve target branch: %w", err)
	}
	if targetTip != payload.BaseSha {
		return nil, ErrCommitSessionConflict
	}

	message := req.Message
	if message == "" {
		message = "commit session batch"
	}
	commit := gitserver.CommitFilesReq{
		RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
		Revision: payload.StagingBranch, StartSha: stagingTip, CommitSession: true,
		Username: user.Username, Email: user.Email, Message: message,
	}
	commit.Files, err = c.prepareFileActions(ctx, repo, commit, req.Files)
	if err != nil {
		return nil, err
	}
	newTip, err := c.git.CommitFilesWithResult(ctx, commit)
	if errors.Is(err, gitserver.ErrBranchUpdateConflict) {
		return nil, ErrCommitSessionConflict
	}
	if err != nil {
		return nil, err
	}
	return &types.CommitSessionBatchResp{CommitSha: newTip}, nil
}

// FinalizeCommitSession collapses the staging branch into one commit on the
// target branch and records the result until the session expires.
func (c *repoComponentImpl) FinalizeCommitSession(ctx context.Context, req types.FinalizeCommitSessionReq) (*types.FinalizeCommitSessionResp, error) {
	repo, payload, err := c.loadCommitSession(ctx, commitSessionIdentity{
		RepoType:    req.RepoType,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Revision:    req.Revision,
		CurrentUser: req.CurrentUser,
	}, req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := c.CheckProtectedBranchPush(ctx, types.CheckProtectedBranchPushReq{
		RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
		Branches: []string{req.Revision}, Username: req.CurrentUser,
	}); err != nil {
		return nil, err
	}

	sha, err := c.publishCommitSession(ctx, repo, payload, req)
	if err != nil {
		return nil, err
	}
	return &types.FinalizeCommitSessionResp{CommitSha: sha, RepoID: repo.ID, BaseSHA: payload.BaseSha}, nil
}

func (c *repoComponentImpl) publishCommitSession(ctx context.Context, repo *database.Repository, payload *commitSessionPayload, req types.FinalizeCommitSessionReq) (string, error) {
	staging := gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: payload.StagingBranch}
	receipt := staging
	receipt.Ref = commitsession.ResultBranch(c.config.Git.CommitSessionSigningKey, req.RepoType, repo.ID, repo.Path, staging.Ref)
	stagingTip, err := c.branchTip(ctx, staging)
	if err != nil {
		return "", fmt.Errorf("failed to resolve staging branch, err: %w", err)
	}
	if stagingTip == "" {
		return c.publishedResult(ctx, receipt, fmt.Errorf("%w: session is closed", ErrCommitSessionInvalid))
	}
	if stagingTip == payload.BaseSha {
		return "", fmt.Errorf("%w: session has no staged commits", ErrCommitSessionInvalid)
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return "", fmt.Errorf("failed to find user: %w", err)
	}
	message := req.Message
	if message == "" {
		message = "commit session"
	}
	squashSha, err := c.git.SquashCommit(ctx, gitserver.SquashCommitReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		RepoType:  req.RepoType,
		Username:  user.Username,
		Email:     user.Email,
		StartSha:  payload.BaseSha,
		EndSha:    stagingTip,
		Message:   message,
	})
	if err != nil {
		return "", fmt.Errorf("failed to squash commit session, err: %w", err)
	}

	err = c.git.FFBranch(ctx, gitserver.FFBranchReq{
		UserID:    user.ID,
		Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
		Username: user.Username, Email: user.Email, Branch: req.Revision,
		CommitID: squashSha, ExpectedOldOid: payload.BaseSha,
		StagingBranch: payload.StagingBranch, StagingTip: stagingTip, ResultBranch: receipt.Ref,
	})
	if err != nil {
		// A concurrent finalize or a lost reply can leave a valid receipt.
		if errors.Is(err, gitserver.ErrBranchUpdateConflict) {
			err = ErrCommitSessionConflict
		}
		return c.publishedResult(ctx, receipt, err)
	}
	return squashSha, nil
}

// publishedResult resolves both a finalize retry and an ambiguous publication error.
func (c *repoComponentImpl) publishedResult(ctx context.Context, receipt gitserver.GetBranchReq, missing error) (string, error) {
	sha, err := c.branchTip(ctx, receipt)
	if err != nil {
		return "", err
	}
	if sha == "" {
		return "", missing
	}
	return sha, nil
}

// AbortCommitSession deletes the staging branch of a session.
func (c *repoComponentImpl) AbortCommitSession(ctx context.Context, req types.AbortCommitSessionReq) error {
	repo, payload, err := c.loadCommitSession(ctx, commitSessionIdentity{
		RepoType:    req.RepoType,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Revision:    req.Revision,
		CurrentUser: req.CurrentUser,
	}, req.SessionID)
	if err != nil {
		return err
	}

	stagingTip, err := c.branchTip(ctx, gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: payload.StagingBranch})
	if err != nil {
		return fmt.Errorf("failed to resolve staging branch, err: %w", err)
	}
	if stagingTip == "" {
		return nil
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return fmt.Errorf("failed to find user, err: %w", err)
	}

	err = c.git.DeleteRepoBranch(ctx, gitserver.DeleteBranchReq{
		ExpectedRepoID: repo.ID, ExpectedOldOID: stagingTip,
		CommitSession: true,
		Namespace:     req.Namespace,
		Name:          req.Name,
		RepoType:      req.RepoType,
		Ref:           payload.StagingBranch,
		Username:      user.Username,
		Email:         user.Email,
	})
	if errors.Is(err, gitserver.ErrBranchUpdateConflict) {
		// Another abort or finalize may already have consumed staging.
		tip, readErr := c.branchTip(ctx, gitserver.GetBranchReq{RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID, Ref: payload.StagingBranch})
		if readErr != nil || tip == "" {
			return readErr
		}
		return ErrCommitSessionConflict
	}
	return err
}
