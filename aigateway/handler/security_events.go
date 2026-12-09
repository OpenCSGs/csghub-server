package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	// maxSecurityEventRequestIDs caps one query. The evaluation image sends
	// 50 ids per batch; 200 leaves room without making the response huge.
	maxSecurityEventRequestIDs = 200
)

// SecurityEventsHandler serves the security-event query API used by the
// security-evaluation job. It only returns the caller namespace's own events
// and never returns request or response bodies.
type SecurityEventsHandler struct {
	config *config.Config
	store  database.AIGatewaySecurityEventStore
	llm    database.LLMConfigStore
}

func NewSecurityEventsHandler(cfg *config.Config) *SecurityEventsHandler {
	return &SecurityEventsHandler{
		config: cfg,
		store:  database.NewAIGatewaySecurityEventStore(),
		llm:    database.NewLLMConfigStore(cfg),
	}
}

// securityEventItem is one verdict row. The reason was sanitized on write, so
// it never carries prompt or response text.
type securityEventItem struct {
	RequestID      string    `json:"request_id"`
	Phase          string    `json:"phase"`
	Verdict        string    `json:"verdict"`
	Category       string    `json:"category"`
	Reason         string    `json:"reason"`
	PolicyRevision int64     `json:"policy_revision"`
	CreatedAt      time.Time `json:"created_at"`
}

type securityEventsResponse struct {
	Events []securityEventItem `json:"events"`
	// Gates reports which detection categories this deployment can observe;
	// it takes precedence over the evaluation service's own calculation.
	Gates map[string]bool `json:"gates"`
}

type securityEventsQuery struct {
	RequestIDs []string `json:"request_ids"`
}

// ListSecurityEvents godoc
// @Summary      Query content-safety verdicts by request id
// @Description  Returns the security events of the caller namespace for the given request ids (max 200). Used by security evaluation jobs.
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        request_ids query string false "Comma separated request ids (GET)"
// @Param        model query string false "Gateway model name used to refine the detection gates"
// @Param        body body securityEventsQuery false "Request ids (POST)"
// @Success      200  {object}  securityEventsResponse "OK"
// @Failure      400  {object}  error "Missing or too many request ids"
// @Failure      403  {object}  error "Missing namespace"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/security/events [get]
// @Router       /v1/security/events [post]
func (h *SecurityEventsHandler) ListSecurityEvents(c *gin.Context) {
	namespaceUUID := httpbase.GetCurrentNamespaceUUID(c)
	if namespaceUUID == "" {
		httpbase.ForbiddenError(c, errorx.ErrForbidden)
		return
	}
	requestIDs, ok := securityEventRequestIDs(c)
	if !ok {
		return
	}
	if len(requestIDs) == 0 {
		httpbase.BadRequest(c, "request_ids is required")
		return
	}
	if len(requestIDs) > maxSecurityEventRequestIDs {
		httpbase.BadRequest(c, "too many request_ids, at most 200 are allowed")
		return
	}
	events, err := h.store.ListByRequestIDs(c.Request.Context(), namespaceUUID, requestIDs)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "failed to list security events", slog.Any("error", err))
		httpbase.ServerError(c, err)
		return
	}
	items := make([]securityEventItem, 0, len(events))
	for _, event := range events {
		items = append(items, securityEventItem{
			RequestID:      event.RequestID,
			Phase:          event.Phase,
			Verdict:        event.Verdict,
			Category:       event.Category,
			Reason:         event.Reason,
			PolicyRevision: event.PolicyRevision,
			CreatedAt:      event.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, securityEventsResponse{
		Events: items,
		Gates:  h.detectionGates(c.Request.Context(), strings.TrimSpace(c.Query("model"))),
	})
}

// securityEventRequestIDs reads the ids from the query string (GET) or the
// JSON body (POST), keeping the first occurrence of each id. ok is false when
// the body could not be parsed: the error response is already written, so the
// caller must return without writing a second one.
func securityEventRequestIDs(c *gin.Context) (ids []string, ok bool) {
	var raw []string
	if c.Request.Method == http.MethodPost {
		var query securityEventsQuery
		if err := c.ShouldBindJSON(&query); err != nil {
			httpbase.BadRequest(c, "invalid request body")
			return nil, false
		}
		raw = query.RequestIDs
	} else {
		raw = strings.Split(c.Query("request_ids"), ",")
	}
	seen := make(map[string]struct{}, len(raw))
	ids = make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, true
}

// detectionGates mirrors the evaluation service's gate formula (see
// component.securityEvalDetectionGates). The gateway cannot know the model's
// enrollment unless the caller names the model, so that condition is applied
// only when the model resolves.
func (h *SecurityEventsHandler) detectionGates(ctx context.Context, model string) map[string]bool {
	if h.config == nil {
		return types.SecurityDetectionConfig{}.Gates(false)
	}
	detection := types.SecurityDetectionConfig{
		SensitiveCheckEnabled:  h.config.SensitiveCheck.Enable,
		CheckChain:             h.config.SensitiveCheck.CheckChain,
		PromptInjectionEnabled: h.config.SensitiveCheck.PromptInjection.Enable,
		PromptInjectionMode:    h.config.SensitiveCheck.PromptInjection.Mode,
		PIICheckEnabled:        h.config.AIGateway.PIICheckEnabled,
	}
	enrolled := true
	// The server-side gate (securityEvalDetectionGates) is authoritative and
	// the runner always passes the model. When the model cannot be resolved
	// here, keep the deployment gates optimistic instead of closing them: a
	// transient lookup failure must not hide a category the deployment can
	// actually observe.
	if detection.SensitiveCheckEnabled && len(detection.CheckChain) > 0 && model != "" && h.llm != nil {
		llmConfig, err := h.llm.GetByModelName(ctx, model)
		if err != nil || llmConfig == nil {
			slog.WarnContext(ctx, "security events: cannot resolve model for gates, using deployment gates only",
				slog.String("model", model), slog.Any("error", err))
		} else if !llmConfig.NeedSensitiveCheck {
			enrolled = false
		}
	}
	return detection.Gates(enrolled)
}
