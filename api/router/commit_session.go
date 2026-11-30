package router

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

type commitSessionHandler interface {
	CreateCommitSession(*gin.Context)
	CommitSessionBatch(*gin.Context)
	FinalizeCommitSession(*gin.Context)
	AbortCommitSession(*gin.Context)
}

// Gin matches URL.Path after percent decoding. Keep the escaped branch in a
// single segment so a branch ending in "/batch" cannot select the batch action.
func registerCommitSessionRoutes(group *gin.RouterGroup, auth gin.HandlerFunc, h commitSessionHandler) {
	routes := group.Group("/:namespace/:name/commit_session", auth)
	prefixSegments := strings.Count(routes.BasePath(), "/")
	routes.POST("/*operation", func(c *gin.Context) {
		path := strings.TrimPrefix(c.Request.URL.EscapedPath(), "/")
		for range prefixSegments {
			_, path, _ = strings.Cut(path, "/")
		}
		// An encoded separator earlier in the URL changes the decoded segment
		// count. Reject it rather than dispatching another branch or action.
		tail, err := url.PathUnescape(path)
		if err != nil || "/"+tail != c.Param("operation") {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		branch, action, hasAction := strings.Cut(path, "/")
		revision, _ := url.PathUnescape(branch)
		if revision == "" || (hasAction && action == "") {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.AddParam("revision", revision)
		action, _ = url.PathUnescape(action)
		switch action {
		case "":
			h.CreateCommitSession(c)
		case "batch":
			h.CommitSessionBatch(c)
		case "finalize":
			h.FinalizeCommitSession(c)
		case "abort":
			h.AbortCommitSession(c)
		default:
			c.AbortWithStatus(http.StatusNotFound)
		}
	})
}
