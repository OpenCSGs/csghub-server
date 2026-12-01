package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

func NewInternalHandler(config *config.Config) (*InternalHandler, error) {
	uc, err := component.NewInternalComponent(config)
	if err != nil {
		return nil, err
	}
	emptyRepoPath := filepath.Join(fmt.Sprintf("%ss", string(config.RepoTemplate.EmptyRepoType)),
		config.RepoTemplate.EmptyNameSpace, config.RepoTemplate.EmptyRepoName)
	return &InternalHandler{
		internal:       uc,
		config:         config,
		temporalClient: temporal.GetClient(),
		emptyRepoPath:  emptyRepoPath,
	}, nil
}

type InternalHandler struct {
	internal       component.InternalComponent
	config         *config.Config
	temporalClient temporal.Client
	emptyRepoPath  string
}

// allowRefChanges resolves the trusted repository ID from the hook's repository
// path. A branch copied from a different repository is a user-owned branch.
func (h *InternalHandler) allowRefChanges(ctx *gin.Context, req types.GitalyAllowedReq) bool {
	var id int64
	if commitsession.HasRepositoryRefChanges(req.Changes) {
		parts := strings.Split(strings.TrimPrefix(req.GlRepository, "/"), "/")
		if len(parts) != 3 {
			httpbase.BadRequest(ctx, "invalid repository path")
			return false
		}
		var err error
		id, err = h.internal.RepositoryID(ctx.Request.Context(), types.RepositoryType(strings.TrimSuffix(parts[0], "s")), parts[1], parts[2])
		if err != nil {
			httpbase.ServerError(ctx, err)
			return false
		}
	}
	if commitsession.AllowsRefChanges(h.config.Git.CommitSessionSigningKey, id, req) {
		return true
	}
	ctx.PureJSON(http.StatusOK, gin.H{"status": false, "message": "commit session staging branch is read-only"})
	return false
}

// TODO: add prmission check
func (h *InternalHandler) Allowed(ctx *gin.Context) {
	var req types.GitalyAllowedReq
	if err := ctx.ShouldBind(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	if !h.allowRefChanges(ctx, req) {
		return
	}
	allowed, err := h.internal.Allowed(ctx.Request.Context())
	if err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.PureJSON(http.StatusOK, gin.H{
		"status":  allowed,
		"message": "allowed",
	})
}

func (h *InternalHandler) SSHAllowed(ctx *gin.Context) {
	var (
		req      types.SSHAllowedReq
		rawReq   types.GitalyAllowedReq
		repoPath string
		gitEnv   types.GitEnv
	)
	if err := ctx.ShouldBind(&rawReq); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	slog.Debug("SSHAllowed check path", slog.Any("GlRepository", rawReq.GlRepository), slog.Any("emptyRepoPath", h.emptyRepoPath))
	if rawReq.GlRepository == h.emptyRepoPath {
		ctx.PureJSON(http.StatusOK, gin.H{
			"status":  true,
			"message": "allowed",
		})
		return
	}

	if !h.allowRefChanges(ctx, rawReq) {
		return
	}
	if rawReq.Env != "" {
		err := json.Unmarshal([]byte(rawReq.Env), &gitEnv)
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
			httpbase.BadRequest(ctx, err.Error())
			return
		}
		rawReq.GitEnv = gitEnv
		if len(gitEnv.GitAlternateObjectDirectoriesRelative) != 0 || gitEnv.GitObjectDirectoryRelative != "" {
			valid, err := h.internal.CheckGitCallback(ctx.Request.Context(), rawReq)

			if !valid {
				ctx.PureJSON(http.StatusOK, gin.H{
					"status":  false,
					"message": err.Error(),
				})
				return
			}
		}
	}

	if rawReq.Protocol == "ssh" {
		if rawReq.GlRepository != "" {
			repoPath = rawReq.GlRepository
		} else {
			repoPath = rawReq.Project
		}
		req.RepoType, req.Namespace, req.Name = getRepoInfoFronClonePath(repoPath)
		req.Action = rawReq.Action
		req.Changes = rawReq.Changes
		req.KeyID = rawReq.KeyID
		req.Protocol = rawReq.Protocol
		req.CheckIP = rawReq.CheckIP

		resp, err := h.internal.SSHAllowed(ctx.Request.Context(), req)
		if err != nil {
			httpbase.ServerError(ctx, err)
			return
		}

		ctx.PureJSON(http.StatusOK, resp)
	} else {
		ctx.PureJSON(http.StatusOK, gin.H{
			"status":  true,
			"message": "allowed",
		})
	}
}

// func (h *InternalHandler) PreReceive(ctx *gin.Context) {
// 	body, _ := io.ReadAll(ctx.Request.Body)
// 	strBody := string(body)
// 	fmt.Printf(strBody)

// 	var (
// 		// req    types.SSHAllowedReq
// 		rawReq types.GitalyAllowedReq
// 	)
// 	if err := ctx.ShouldBind(&rawReq); err != nil {
// 		slog.ErrorContext(ctx.Request.Context(),"Bad request format", "error", err)
// 		httpbase.BadRequest(ctx, err.Error())
// 		return
// 	}
// 	// req.RepoType, req.Namespace, req.Name = getRepoInfoFronClonePath(rawReq.GlRepository)

// 	// resp, err := h.c.SSHAllowed(ctx, req)
// 	// if err != nil {
// 	// 	httpbase.ServerError(ctx, err)
// 	// 	return
// 	// }
// 	ctx.PureJSON(http.StatusOK, gin.H{
// 		"status":  true,
// 		"message": "allowed",
// 	})
// }

func (h *InternalHandler) LfsAuthenticate(ctx *gin.Context) {
	var req types.LfsAuthenticateReq
	if err := ctx.ShouldBind(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.RepoType, req.Namespace, req.Name = getRepoInfoFronClonePath(req.Repo)
	resp, err := h.internal.LfsAuthenticate(ctx.Request.Context(), req)
	if err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.PureJSON(http.StatusOK, resp)
}

func (h *InternalHandler) PreReceive(ctx *gin.Context) {
	ctx.PureJSON(http.StatusOK, gin.H{
		"reference_counter_increased": true,
	})
}

func (h *InternalHandler) PostReceive(ctx *gin.Context) {
	welcomeMessage := h.config.Git.WelcomeMessage
	if welcomeMessage == "" {
		welcomeMessage = "Welcome to OpenCSG!"
	}
	successResp := gin.H{
		"reference_counter_decreased": true,
		"messages": []Messages{
			{
				Message: welcomeMessage,
				Type:    "alert",
			},
		},
	}

	var req types.PostReceiveReq
	if err := ctx.ShouldBind(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	if req.GlRepository == h.emptyRepoPath {
		ctx.PureJSON(http.StatusOK, successResp)
		return
	}

	paths := strings.Split(strings.TrimPrefix(req.GlRepository, "/"), "/")
	if len(paths) != 3 {
		httpbase.BadRequest(ctx, "invalid repository path")
		return
	}
	kind := types.RepositoryType(strings.TrimSuffix(paths[0], "s"))
	var failures []error
	sessionPublish := req.Identifier == "user-"+commitsession.PublishHookUserID
	lines := strings.Split(strings.TrimRight(req.Changes, "\n"), "\n")
	if sessionPublish {
		published, err := h.publishedPackage(ctx.Request.Context(), kind, paths, lines)
		if err == nil {
			err = workflow.EnqueuePublication(ctx.Request.Context(), h.temporalClient, kind, published)
		}
		if err != nil {
			httpbase.ServerError(ctx, err)
			return
		}
		ctx.PureJSON(http.StatusOK, successResp)
		return
	}
	for _, line := range lines {
		change, valid := commitsession.ParseRefChange(line)
		if !valid {
			httpbase.BadRequest(ctx, "invalid ref update")
			return
		}
		refParts := strings.SplitN(change.Ref, "/", 3)
		if len(refParts) != 3 {
			httpbase.BadRequest(ctx, "invalid ref name")
			return
		}
		diffReq := types.GetDiffBetweenTwoCommitsReq{
			LeftCommitId:  change.OldOID,
			RightCommitId: change.NewOID,
			Namespace:     paths[1],
			Name:          paths[2],
			RepoType:      kind,
			Ref:           refParts[2],
		}
		if err := h.handlePostReceiveRef(ctx.Request.Context(), diffReq, change.Ref, len(lines) > 1); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", change.Ref, err))
		}
	}
	if err := errors.Join(failures...); err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.PureJSON(http.StatusOK, successResp)
}

func (h *InternalHandler) publishedPackage(ctx context.Context, kind types.RepositoryType, paths, lines []string) (types.PublishedPackage, error) {
	id, err := h.internal.RepositoryID(ctx, kind, paths[1], paths[2])
	if err != nil {
		return types.PublishedPackage{}, err
	}
	target, ok := commitsession.PublishedTarget(h.config.Git.CommitSessionSigningKey, kind, id, paths[1]+"/"+paths[2], lines)
	if !ok {
		return types.PublishedPackage{}, errors.New("publication refs do not match this repository")
	}
	return types.PublishedPackage{
		RepoID: id, Branch: strings.TrimPrefix(target.Ref, "refs/heads/"), BaseSHA: target.OldOID, CommitSHA: target.NewOID,
	}, nil
}

func (h *InternalHandler) handlePostReceiveRef(ctx context.Context, diffReq types.GetDiffBetweenTwoCommitsReq, originalRef string, multi bool) error {
	if strings.HasPrefix(originalRef, "refs/heads/") {
		var id int64
		if commitsession.NeedsRepositoryID(diffReq.Ref) {
			var err error
			id, err = h.internal.RepositoryID(ctx, diffReq.RepoType, diffReq.Namespace, diffReq.Name)
			if err != nil {
				return err
			}
		}
		if commitsession.IsRepositoryStagingBranch(h.config.Git.CommitSessionSigningKey, diffReq.RepoType, id, diffReq.Namespace+"/"+diffReq.Name, diffReq.Ref) {
			return nil
		}
	}
	callback, err := h.internal.GetCommitDiff(ctx, diffReq)
	if err != nil {
		slog.ErrorContext(ctx, "post receive: failed to get commit diff", slog.Any("error", err))
		if diffReq.RightCommitId == types.NoCommitID {
			// delete branch action
			return nil
		}
		return err
	}
	callback.Ref = originalRef

	//start workflow to handle push request
	workflowOptions := client.StartWorkflowOptions{
		TaskQueue: workflow.HandlePushQueueName,
		ID:        fmt.Sprintf("post-receive-%s-%s-%s-%s", diffReq.RepoType, diffReq.Namespace, diffReq.Name, diffReq.RightCommitId),
	}

	if multi {
		workflowOptions.ID += "-" + originalRef
	}
	we, err := h.temporalClient.ExecuteWorkflow(
		ctx, workflowOptions, workflow.HandlePushWorkflow, callback,
	)
	if err != nil {
		slog.ErrorContext(ctx, "failed to handle git push callback", slog.Any("error", err))
		return err
	}

	if diffReq.RepoType == types.DatasetRepo {
		h.CallDataViewer(ctx, diffReq.Namespace, diffReq.Name, diffReq.Ref)
	}

	slog.Info("start handle push workflow", slog.String("workflow_id", we.GetID()), slog.Any("req", callback))

	return nil
}

func (h *InternalHandler) CallDataViewer(ctx context.Context, namespace, name, branch string) {
	if branch == dvCom.ParquetBranch || branch == dvCom.DuckdbBranch {
		return
	}
	req := types.UpdateViewerReq{
		Namespace: namespace,
		Name:      name,
		Branch:    branch,
		RepoType:  types.DatasetRepo,
	}
	res, err := h.internal.TriggerDataviewerWorkflow(ctx, req)
	if err != nil {
		slog.ErrorContext(ctx, "fail to read dataviewer response", slog.Any("req", req), slog.Any("err", err))
		return
	}
	slog.Info("dataviewer callback response", slog.Any("req", req), slog.Any("res", res))
}

func (h *InternalHandler) GetAuthorizedKeys(ctx *gin.Context) {
	key := ctx.Query("key")
	sshKey, err := h.internal.GetAuthorizedKeys(ctx.Request.Context(), key)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get authorize keys", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.PureJSON(http.StatusOK, gin.H{
		"id":  sshKey.ID,
		"key": sshKey.Content,
	})
}

type Messages struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

func getRepoInfoFronClonePath(clonePath string) (repoType types.RepositoryType, namespace, name string) {
	repoWithoutSuffix := strings.TrimSuffix(clonePath, ".git")
	repoWithoutPrefix := strings.TrimPrefix(repoWithoutSuffix, "/")
	paths := strings.Split(repoWithoutPrefix, "/")
	repoType = types.RepositoryType(strings.TrimSuffix(paths[0], "s"))
	namespace = paths[1]
	name = paths[2]
	return
}
