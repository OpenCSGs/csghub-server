package handler

import (
	"context"
	"log/slog"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/realtime"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

// realtimeHandlerBridge adapts OpenAIHandlerImpl to the realtime.Handler
// dependency interfaces.  It delegates usage recording and metrics recording
// to the existing handler infrastructure, mirroring messagesHandlerBridge.
type realtimeHandlerBridge struct {
	handler *OpenAIHandlerImpl
}

// newRealtimeHandlerBridge creates a bridge from an OpenAIHandlerImpl.
func newRealtimeHandlerBridge(h *OpenAIHandlerImpl) *realtimeHandlerBridge {
	return &realtimeHandlerBridge{handler: h}
}

// toRealtimeDeps converts the bridge into the Deps struct expected by
// realtime.New.
func (b *realtimeHandlerBridge) toRealtimeDeps() realtime.Deps {
	return realtime.Deps{
		CheckBalance: func(ctx context.Context, tenantID string, model *types.Model) error {
			return b.handler.openaiComponent.CheckBalance(ctx, tenantID, model)
		},
		UsageRecorder: b,
		// Incremental TPM feedback: the single TokenUsage commit path shared
		// with every other protocol.  The narrow assertion keeps the
		// component interface untouched; builds/mocks without the method
		// simply skip mid-session TPM feedback (the session-total commit
		// below still feeds it).
		RateLimitCommitter: b,
		// The shared OpenAI Plan-error mapping: realtime rejections carry
		// the same status codes and error shapes as every other
		// OpenAI-compatible protocol (quota 429, user rate limit 429 with
		// Retry-After, upstream priority 403, ...).
		RenderPlanError: func(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
			frontendURL := ""
			if b.handler.config != nil {
				frontendURL = b.handler.config.Frontend.URL
			}
			handleOpenAIPlanError(c, meta, p, err, frontendURL)
		},
		// The shared moderation gate (model enrollment minus
		// namespace/provider whitelist exemption).
		RequiresModeration: func(ctx context.Context, model *types.Model, provider string) (bool, error) {
			if b.handler.sensitivePolicy == nil {
				return model != nil && model.NeedSensitiveCheck, nil
			}
			return b.handler.sensitivePolicy.ShouldCheckSensitive(ctx, model, provider)
		},
		MetricsRecorder: b,
	}
}

// Ensure the bridge satisfies the incremental TPM committer.
var _ realtime.SessionUsageCommitter = (*realtimeHandlerBridge)(nil)

// CommitUsage forwards the incremental token delta to the user rate-limit
// window when the component exposes it (EE/SaaS); CE is a no-op method on
// the concrete component already.
func (b *realtimeHandlerBridge) CommitUsage(ctx context.Context, nsUUID string, model *types.Model, usage *token.Usage) {
	if committer, ok := b.handler.openaiComponent.(interface {
		CommitUserRateLimitUsage(ctx context.Context, nsUUID string, model *types.Model, usage *token.Usage)
	}); ok {
		committer.CommitUserRateLimitUsage(ctx, nsUUID, model, usage)
	}
}

// --- UsageRecorder ---

// usageRecorderWithoutRateLimit re-records the session-total usage WITHOUT
// re-committing the TPM window: the realtime session already committed every
// response's token increment during the session, so the settlement path must
// not charge the same tokens to the TPM counter again.
type usageRecorderWithoutRateLimit interface {
	RecordUsageFromTokenUsageSkipRateLimit(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error
}

func (b *realtimeHandlerBridge) RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	if recorder, ok := b.handler.openaiComponent.(usageRecorderWithoutRateLimit); ok {
		return recorder.RecordUsageFromTokenUsageSkipRateLimit(ctx, nsUUID, model, targetModelName, usage, tokenID)
	}
	// Fallback (test doubles / older components): the standard path also
	// commits the TPM window — warn because the realtime settlement already
	// did that, so the TPM counter would be charged twice.
	slog.WarnContext(ctx, "realtime usage settlement is falling back to the rate-limit-committing usage path",
		slog.String("target_model", targetModelName))
	return b.handler.openaiComponent.RecordUsageFromTokenUsage(ctx, nsUUID, model, targetModelName, usage, tokenID)
}

// --- MetricsRecorder ---

func (b *realtimeHandlerBridge) RecordTokenUsage(c *gin.Context, inputTokens, outputTokens, cachedPromptTokens int64) {
	if inputTokens == 0 && outputTokens == 0 {
		return
	}
	usage := &token.Usage{
		PromptTokens:       inputTokens,
		CompletionTokens:   outputTokens,
		TotalTokens:        inputTokens + outputTokens,
		CachedPromptTokens: cachedPromptTokens,
	}
	RecordMetrics(RecordMetricsParams{
		C:     c,
		Ctx:   c.Request.Context(),
		Usage: usage,
	})
}
