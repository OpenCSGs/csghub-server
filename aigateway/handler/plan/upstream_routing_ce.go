//go:build !ee && !saas

package plan

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
)

func attachUpstreamRoutingFacts(_ *gin.Context, _ *types.RequestMetadata) {}
