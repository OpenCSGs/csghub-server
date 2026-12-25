package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

type countTokensHandler struct {
	messages plan.ProtocolHandler
}

// CountTokens forwards Anthropic token counting for models that declare it.
func (h *AnthropicHandlerImpl) CountTokens(c *gin.Context) {
	handler := countTokensHandler{messages: h.messagesHandler}
	h.orchestrator.Dispatch(c, handler, handler)
}

func (h countTokensHandler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	var fields map[string]json.RawMessage
	var model string
	err := c.ShouldBindJSON(&fields)
	if err == nil {
		err = json.Unmarshal(fields["model"], &model)
	}
	if err != nil || model == "" {
		writeCountTokensError(c, http.StatusBadRequest, "invalid_request_error", "request must include a model")
		return nil, errors.New("missing or invalid count_tokens model")
	}
	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolMessages),
		Task:          "count_tokens",
		Model:         model,
		TenantID:      httpbase.GetCurrentNamespaceUUID(c),
		UserID:        httpbase.GetCurrentUser(c),
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Headers:       c.Request.Header,
		ParsedBody:    fields,
	}, nil
}

func (h countTokensHandler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	target := p.ModelTarget
	if target.Upstream.Source != commontypes.UpstreamSourceLite {
		writeCountTokensError(c, http.StatusBadRequest, "invalid_request_error", "model does not serve token counting")
		return nil
	}
	fields := meta.ParsedBody.(map[string]json.RawMessage)
	model, err := json.Marshal(target.ModelName)
	if err != nil {
		return err
	}
	fields["model"] = model
	body, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	if err = applyModelAuthHeadersToRequest(c.Request, target.Model); err != nil {
		httpbase.ServerError(c, err)
		return err
	}
	rp, err := newArchiveProxy(p.BackendURL)
	if err != nil {
		httpbase.ServerError(c, err)
		return err
	}
	rp.ServeHTTP(c.Writer, c.Request, resolveProxyPathFromModelEndpoint(p.BackendURL, target.ModelName), target.Host)
	return nil
}

func (h countTokensHandler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	h.messages.HandlePlanError(c, meta, p, err)
}

func writeCountTokensError(c *gin.Context, status int, errorType, message string) {
	c.JSON(status, gin.H{"type": "error", "error": gin.H{"type": errorType, "message": message}})
}
