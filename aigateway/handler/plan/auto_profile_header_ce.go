//go:build !ee && !saas

package plan

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
)

func prepareAutoProfileHeader(c *gin.Context, meta *types.RequestMetadata, _ bool) (string, error) {
	c.Request.Header.Del(types.HeaderRouterAutoProfile)
	meta.Headers.Del(types.HeaderRouterAutoProfile)
	return "", nil
}
