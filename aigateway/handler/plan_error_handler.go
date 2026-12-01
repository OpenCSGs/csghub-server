package handler

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/openaiplanerr"
	"opencsg.com/csghub-server/aigateway/types"
)

// handleOpenAIPlanError renders Plan-phase errors in the standard OpenAI
// error format ({"error": {"code":..., "message":..., "type":...}}).
// It is shared across all OpenAI-compatible protocol handlers that go
// through the three-stage pipeline (rerank, embedding, image, audio,
// ocr, speech, video, responses, chat).
//
// The frontendURL is used for the insufficient-balance message which
// includes a recharge URL.  When frontendURL is empty the recharge link
// will be relative ("/settings/recharge-payment").
func handleOpenAIPlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error, frontendURL string) {
	if handleRoutingInputPlanError(c, p, err) {
		return
	}
	openaiplanerr.Render(c, meta, p, err, frontendURL)
}
