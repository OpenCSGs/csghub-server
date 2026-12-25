package handler

import (
	"context"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/handler/realtime"
	_ "opencsg.com/csghub-server/aigateway/types"
)

// RealtimeHandlerImpl extends OpenAIHandlerImpl to serve the OpenAI Realtime
// API (/v1/realtime).  It embeds *OpenAIHandlerImpl so it inherits all shared
// infrastructure (model resolution, balance, sensitive policy, metrics, usage
// recording) without duplicating it, and adds the realtime-specific handler +
// Orchestrator wiring.
type RealtimeHandlerImpl struct {
	*OpenAIHandlerImpl
	realtimeHandler *realtime.Handler
	orchestrator    *plan.Orchestrator
}

// NewRealtimeHandler creates a RealtimeHandlerImpl from an existing
// OpenAIHandlerImpl.
func NewRealtimeHandler(openai *OpenAIHandlerImpl) *RealtimeHandlerImpl {
	h := &RealtimeHandlerImpl{OpenAIHandlerImpl: openai}

	bridge := newRealtimeHandlerBridge(openai)
	h.realtimeHandler = realtime.New(bridge.toRealtimeDeps())

	h.orchestrator = newOrchestrator(openai)

	return h
}

// Realtime handles GET /v1/realtime (OpenAI Realtime WebSocket API).
// @Summary      OpenAI Realtime API (WebSocket)
// @Description  Open a bidirectional WebSocket realtime session. Without an intent the session talks to a speech-to-speech (omni) model. With ?intent=transcription it is a transcription-only session: the client appends PCM audio chunks and receives partial and final transcript events, following the OpenAI Realtime transcription contract. The model is selected with the ?model= query parameter. The connection is authenticated with the standard API key (Authorization: Bearer).
// @Tags         AIGateway
// @Param        model   query  string  true   "Model ID to use for the session"
// @Param        intent  query  string  false  "Set to transcription for a transcription-only (streaming ASR) session"
// @Success      101  {string}  string  "Switching Protocols (WebSocket upgrade)"
// @Failure      400  {object}  types.Error
// @Failure      402  {object}  types.Error
// @Failure      404  {object}  types.Error
// @Failure      429  {object}  types.Error
// @Failure      500  {object}  types.Error
// @Failure      503  {object}  types.Error
// @Router       /v1/realtime [get]
func (h *RealtimeHandlerImpl) Realtime(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.realtimeHandler, h.realtimeHandler)
}

// Transcription serves the explicit transcription aliases of the Realtime API.
func (h *RealtimeHandlerImpl) Transcription(c *gin.Context) {
	query := c.Request.URL.Query()
	query.Set("intent", realtime.IntentTranscription)
	c.Request.URL.RawQuery = query.Encode()
	h.Realtime(c)
}

// Shutdown closes realtime sessions and waits for their metering publishes.
func (h *RealtimeHandlerImpl) Shutdown(ctx context.Context) error {
	return h.realtimeHandler.Shutdown(ctx)
}
