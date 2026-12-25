//go:build !ee && !saas

package plan

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
)

// CandidateFilteringEnabled gates request compatibility filtering for EE and SaaS.
const CandidateFilteringEnabled = false

func attachUpstreamRoutingFacts(_ *gin.Context, _ *types.RequestMetadata) {}
