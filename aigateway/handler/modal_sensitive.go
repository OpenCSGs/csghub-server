package handler

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/types"
)

// modalPromptCheckInput carries the per-protocol inputs of the shared media
// prompt check. The image, video and speech pipelines differ only in the
// prompt text and the moderation-failure message prefix.
type modalPromptCheckInput struct {
	// Ctx is the request context; it may carry the modal trace context.
	Ctx context.Context
	// Response renders the protocol error response when the check fails or
	// blocks the prompt.
	Response *gin.Context
	// Recorder finalizes the modal trace on a check failure; may be nil.
	Recorder llmtrace.GenerationRecorder
	// Model decides whether the request is enrolled in sensitive checking.
	Model *types.Model
	// Provider feeds the namespace/provider whitelist targets.
	Provider string
	// Prompt is the text to check.
	Prompt string
	// AccountID identifies the caller on the moderation request.
	AccountID string
	// ErrorLabel prefixes the moderation-failure message, for example
	// "failed to check video prompts: ".
	ErrorLabel string
}

// checkModalPromptSensitive runs the prompt sensitive-content check shared by
// the image, image-edit, video and speech pipelines. The check is gated by the
// model-level enrollment (need_sensitive_check plus namespace/provider
// whitelist) shared with the text protocols, so a model with the check
// disabled never reaches the moderation service.
//
// It returns true when the request has already been answered — either the
// moderation call failed or the prompt was flagged — and the caller must stop.
func (h *OpenAIHandlerImpl) checkModalPromptSensitive(input modalPromptCheckInput) bool {
	mod := h.sensitiveModeration(input.Ctx, input.Model, input.Provider)
	if mod == nil {
		return false
	}
	result, err := mod.CheckImagePrompts(input.Ctx, input.Prompt, input.AccountID)
	if err != nil {
		finishModalGenerationTraceWithError(input.Recorder, err, types.TraceErrUpstreamUnavailable)
		input.Response.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeModeration, Message: input.ErrorLabel + err.Error(), Type: types.ErrTypeServer,
		}})
		return true
	}
	if result != nil && result.IsSensitive {
		finishModalGenerationTraceWithError(input.Recorder, ErrSensitiveContent, types.TraceErrSensitivePrompt)
		input.Response.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeContentPolicyViolation, Message: types.MsgSensitiveContent, Type: types.ErrTypeInvalidRequest,
		}})
		return true
	}
	return false
}
