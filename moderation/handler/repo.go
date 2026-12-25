package handler

import (
	"encoding/hex"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/moderation/component"
)

type RepoHandler struct {
	rc component.RepoComponent
}

func NewRepoHandler(config *config.Config) (*RepoHandler, error) {
	c, err := component.NewRepoComponent(config)
	if err != nil {
		return nil, err
	}

	return &RepoHandler{
		rc: c,
	}, nil
}

func (h *RepoHandler) FullCheck(c *gin.Context) {
	type request types.RepoModerationRequest
	var req request
	// binding request and check error
	if err := c.BindJSON(&req); err != nil {
		slog.ErrorContext(c.Request.Context(), "invalid request for full check", slog.Any("error", err))
		httpbase.BadRequest(c, err.Error())
		return
	}

	if !validRepoCheck(types.RepoModerationRequest(req)) {
		httpbase.BadRequest(c, "invalid moderation mode, branch or commit SHA")
		return
	}
	result, err := h.rc.RepoFullCheck(c.Request.Context(), component.RepoFullCheckRequest(req))
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "Failed to repo full check", slog.String("namespace", req.Namespace),
			slog.String("name", req.Name), "error", err)
		httpbase.ServerError(c, err)
		return
	}
	httpbase.OK(c, result)
}

func validRepoCheck(req types.RepoModerationRequest) bool {
	switch req.Mode {
	case "", "full":
		return req.Branch == "" && req.CommitSHA == ""
	case "incremental":
		if req.Branch == "" || (len(req.CommitSHA) != 40 && len(req.CommitSHA) != 64) || strings.Trim(req.CommitSHA, "0") == "" {
			return false
		}
		_, err := hex.DecodeString(req.CommitSHA)
		return err == nil
	}
	return false
}
