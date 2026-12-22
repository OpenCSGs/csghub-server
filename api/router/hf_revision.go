package router

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// hfRevisionParam preserves a URL-encoded slash in revisions at the end of an HF route.
func hfRevisionParam(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		revision := strings.TrimPrefix(c.Param(name+"Path"), "/")
		if revision == "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.AddParam(name, revision)
	}
}
