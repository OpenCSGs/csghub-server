//go:build !ee && !saas

package plan

import (
	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/aigateway/types"
)

func routingInputCategory(code string) types.PlanErrorCategory { return types.PlanErrUnknown }

func stripRoutingWeightsHeader(c *gin.Context) {}
