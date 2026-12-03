package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// isHFTreeNotFound reports whether err means the requested revision or path is absent.
//
// The recursive branch reports both a missing path and a missing revision as
// git-file-not-found. The non-recursive branch reports a missing path the same way, but
// reports a missing revision as git-commit-not-found, because gitaly fails while listing
// the last commits of the tree.
func isHFTreeNotFound(err error) bool {
	return errors.Is(err, errorx.ErrGitFileNotFound) || errors.Is(err, errorx.ErrGitCommitNotFound)
}

// hfTreeNotFound responds with an HF-compatible 404 for a missing revision or path.
//
// huggingface_hub only maps a 404 to EntryNotFoundError when the X-Error-Code header is
// set; without it the client raises a generic HfHubHTTPError, which datasets does not
// catch when it probes optional directories such as data/. That is why a missing path
// has to be reported as 404 instead of 500.
//
// A missing revision is a different case: the Hub answers RevisionNotFound with an
// "Invalid rev id" message, so clients can tell a wrong revision from a wrong path.
func hfTreeNotFound(ctx *gin.Context, path, ref string) {
	path = convertFilePathFromRoute(path)
	slog.DebugContext(ctx.Request.Context(), "hf tree not found",
		slog.String("ref", ref), slog.String("path", path))

	// An absent root tree means the revision itself does not exist, which the Hub
	// reports as RevisionNotFound. An empty repository is reported the same way, while
	// the Hub answers 200 with an empty list there; that deviation is accepted.
	if path == "" {
		hfNotFound(ctx, "RevisionNotFound", fmt.Sprintf("Invalid rev id: %s", ref))
		return
	}
	hfNotFound(ctx, "EntryNotFound", fmt.Sprintf("%s does not exist on %q", path, ref))
}

func hfNotFound(ctx *gin.Context, code, msg string) {
	ctx.Header("X-Error-Code", code)
	ctx.Header("X-Error-Message", msg)
	ctx.PureJSON(http.StatusNotFound, types.HFErrorRes{Error: msg})
}
