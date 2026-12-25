package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

// ResponsesHandlerImpl extends OpenAIHandlerImpl to serve the /v1/responses
// endpoint through the three-stage pipeline (Extract → Plan → Execute).
// It embeds *OpenAIHandlerImpl so all shared infrastructure is reused,
// and adds the responses-specific pipeline handler + Orchestrator wiring.
type ResponsesHandlerImpl struct {
	*OpenAIHandlerImpl
	responsesPipeline *responsesPipelineHandler
	orchestrator      *plan.Orchestrator
}

// NewResponsesHandler creates a ResponsesHandlerImpl from an existing
// OpenAIHandlerImpl.
func NewResponsesHandler(openai *OpenAIHandlerImpl) *ResponsesHandlerImpl {
	h := &ResponsesHandlerImpl{
		OpenAIHandlerImpl: openai,
		responsesPipeline: &responsesPipelineHandler{handler: openai},
	}

	h.orchestrator = newOrchestrator(openai)

	return h
}

// Responses handles POST /v1/responses.
// @Security     ApiKey
// @Summary      Create a model response
// @Description  Sends an OpenAI-compatible Responses API request to the backend model and returns the response. Streams Server-Sent Events when `stream: true`.
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        request body types.ResponsesRequest true "Responses request"
// @Success      200  {object}  types.ResponsesResponse "OK"
// @Success      200  {object}  string "Server-Sent Events stream when stream=true"
// @Failure      400  {object}  error "Bad request or unsupported feature"
// @Failure      402  {object}  error "Insufficient balance or usage limit exceeded"
// @Failure      404  {object}  error "Model not found"
// @Failure      500  {object}  error "Internal server error"
// @Failure      502  {object}  error "Upstream returned an invalid response"
// @Router       /v1/responses [post]
func (h *ResponsesHandlerImpl) Responses(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.responsesPipeline, h.responsesPipeline)
}

// responsesPipelineHandler implements plan.MetadataExtractor and
// plan.ProtocolHandler for the /v1/responses endpoint.  It moves the
// shared admission logic (model resolution with RequiredUpstreamID,
// balance, usage limit, content safety) into the Planner, keeping only
// the protocol-specific Execute logic (Responses-specific routing,
// native/adapter dispatch, trace + capture setup) in this handler.
type responsesPipelineHandler struct {
	handler *OpenAIHandlerImpl
}

// Ensure responsesPipelineHandler implements both interfaces.
var (
	_ plan.MetadataExtractor = (*responsesPipelineHandler)(nil)
	_ plan.ProtocolHandler   = (*responsesPipelineHandler)(nil)
)

// responsesParsedBody carries the parsed request plus protocol-specific
// fields that the Execute phase needs but the Planner does not.
type responsesParsedBody struct {
	Req                  *types.ResponsesRequest
	PublicModelID        string
	PublicPreviousRespID string
	UpstreamResponseID   string
	Owner                string
}

// PromptText satisfies types.PromptTextProvider so the Planner can extract
// prompt text for input content-safety checking.
func (b *responsesParsedBody) PromptText() string {
	if b == nil || b.Req == nil {
		return ""
	}
	return b.Req.PromptText()
}

// HasMultimodalContent implements types.MultimodalContentProvider so the
// capacity admission adapter sees through this wrapper to the request's
// multimodal content (image/audio parts skip the text-based TPM estimate).
func (b *responsesParsedBody) HasMultimodalContent() bool {
	if b == nil || b.Req == nil {
		return false
	}
	return b.Req.HasMultimodalContent()
}

// AutoRouteContext satisfies types.AutoRouteContextProvider so the Planner
// can describe the turn to the model ranking service.
func (b *responsesParsedBody) AutoRouteContext() types.AutoRouteInput {
	if b == nil || b.Req == nil {
		return types.AutoRouteInput{}
	}
	input := b.Req.AutoRouteContext()
	// The Responses pipeline resolves hosted runtimes itself, so the
	// capability that decides whether replayed reasoning can be forwarded
	// comes from that resolver rather than from the generic protocol matrix.
	// Only this protocol can carry an input item array, so no other handler
	// sets the predicate.
	input.UpstreamRejectsReasoningInput = func(model types.Model, upstream commontypes.UpstreamConfig) bool {
		return responsespkg.RejectsReasoningInput(responsesRoutingTarget(model, upstream))
	}
	return input
}

// UpstreamCandidateFilter checks adapter compatibility and native reasoning
// replay with the same routing target that Execute uses.
func (b *responsesParsedBody) UpstreamCandidateFilter() types.UpstreamCandidateFilter {
	req := b.Req
	encryptedReplay := hasEncryptedResponsesInput(req.Input)
	var requestErr error
	if err := validateResponsesAdapterRequest(req); err != nil {
		requestErr = &responsesAdapterRejection{Stage: "validation", Err: err}
	}
	// Model names affect conversion eligibility through developer-instruction
	// merging. Cache the verdict once per merge behavior. Upstream-specific
	// reasoning checks still run separately.
	adapterInputErrors := make(map[bool]error, 2)
	checkAdapterInput := func(ctx context.Context, modelName string) error {
		mergeDeveloperInstructions := requiresMergedDeveloperInstructions(modelName)
		if err, checked := adapterInputErrors[mergeDeveloperInstructions]; checked {
			return err
		}
		_, _, err := responsesChatRequestForAdapter(ctx, req, modelName)
		if err != nil {
			err = &responsesAdapterRejection{Stage: "conversion", Err: err}
		}
		adapterInputErrors[mergeDeveloperInstructions] = err
		return err
	}
	return func(ctx context.Context, model types.Model, upstream commontypes.UpstreamConfig) error {
		target := responsesExecutionTarget(&resolvedModelTarget{Model: &model, Upstream: upstream, Target: upstream.URL})
		decision, err := responsespkg.ResolveRouting(target)
		if err != nil {
			return err
		}
		switch decision.Mode {
		case responsespkg.ResponsesModeNative:
			if encryptedReplay && responsespkg.RejectsReasoningInput(target) {
				return unsupportedResponsesFeature("input.encrypted_content")
			}
			return nil
		case responsespkg.ResponsesModeChatAdapter:
			if requestErr != nil {
				return requestErr
			}
			if err := checkAdapterInput(ctx, resolveEndpointModelName(model.ID, upstream)); err != nil {
				return err
			}
			// The reasoning adapter configuration comes from the target's
			// upstream metadata, so that check must stay per candidate.
			if err := applyResponsesChatAdapterReasoning(ctx, req, &types.ChatCompletionRequest{}, upstream.Metadata); err != nil {
				return &responsesAdapterRejection{Stage: "conversion", Err: err}
			}
			return nil
		default:
			return unsupportedResponsesFeature("responses")
		}
	}
}

func hasEncryptedResponsesInput(raw json.RawMessage) bool {
	var items []struct {
		EncryptedContent string `json:"encrypted_content"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return false
	}
	for _, item := range items {
		if item.EncryptedContent != "" {
			return true
		}
	}
	return false
}

// responsesRoutingTarget describes one upstream of a model to the Responses
// router. Hosted identity comes from the upstream rather than the model: a
// single llm_config may hold a hosted deploy together with admin-added external
// upstreams, and the model-level deploy snapshot describes only the hosted one.
// Rows synced before the upstream source column existed are stored as
// "external", so the per-upstream deploy snapshot is the reliable signal there.
func responsesRoutingTarget(model types.Model, upstream commontypes.UpstreamConfig) responsespkg.RoutingTarget {
	hosted := upstream.Source == commontypes.UpstreamSourceCSGHubDeploy ||
		(upstream.Source == "" && model.SvcName != "")
	runtimeFramework, imageID := model.RuntimeFramework, model.ImageID
	if upstream.Metadata != nil && upstream.Metadata.InternalModelInfo != nil {
		info := upstream.Metadata.InternalModelInfo
		hosted = true
		runtimeFramework, imageID = info.RuntimeFramework, info.ImageID
	}
	return responsespkg.RoutingTarget{
		ModelID:            model.ID,
		Target:             upstream.URL,
		CSGHubHosted:       hosted,
		RuntimeFramework:   runtimeFramework,
		ImageID:            imageID,
		SupportedEndpoints: upstream.SupportedEndpoints,
		IsFullURL:          upstream.IsFullURL,
	}
}

// responsesExecutionTarget describes the upstream of the current attempt to the
// Responses router. It shares the per-upstream identity used to filter auto
// candidates, so a candidate that survived filtering is forwarded with the same
// hosted identity, while the URL stays the one the Planner resolved for this
// attempt.
func responsesExecutionTarget(mt *resolvedModelTarget) responsespkg.RoutingTarget {
	target := responsesRoutingTarget(*mt.Model, mt.Upstream)
	target.Target = mt.Target
	// Compatibility: before the identity moved per upstream, an external
	// upstream of a hosted model that declared no protocol was resolved through
	// the model's hosted runtime, which reaches the standard Responses path.
	// Keep that resolution for those existing configurations; an explicit
	// declaration still takes precedence.
	if !target.CSGHubHosted && mt.Model.SvcName != "" && !mt.Upstream.HasProtocolDeclaration() {
		target.CSGHubHosted = true
		target.RuntimeFramework, target.ImageID = mt.Model.RuntimeFramework, mt.Model.ImageID
	}
	return target
}

// --- Phase 1: Extract ---

func (h *responsesPipelineHandler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)
	owner := responsesOwnerBinding(c)
	// Resolve the security-evaluation identity before the control headers are
	// stripped: the Planner must see the same request id the chat path uses.
	plan.ResolveSecurityEvalState(c)

	req := &types.ResponsesRequest{RetainRoutingBody: h.handler.retainAutoRoutingBody, RetainNativeBody: true}
	if err := c.BindJSON(req); err != nil {
		writeResponsesError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, types.ErrTypeInvalidRequest, err.Error())
		return nil, err
	}
	if err := req.Validate(); err != nil {
		writeResponsesError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, types.ErrTypeInvalidRequest, err.Error())
		return nil, err
	}

	publicModelID := req.Model
	publicPreviousResponseID := req.PreviousResponseID

	// Resolve previous_response_id → RequiredUpstreamID + upstream ID.
	// This must happen before model resolution because RequiredUpstreamID
	// pins the upstream selection.
	var requiredUpstreamID int64
	var upstreamResponseID string
	if publicPreviousResponseID != "" {
		route, ok := h.handler.resolvePreviousResponseRoute(c, publicPreviousResponseID, owner)
		if !ok {
			return nil, fmt.Errorf("failed to resolve previous_response_id")
		}
		requiredUpstreamID = route.RequiredUpstreamID
		upstreamResponseID = route.UpstreamResponseID
	}
	if upstreamResponseID != "" {
		req.PreviousResponseID = upstreamResponseID
	}

	// The evaluation control headers are gateway metadata; the upstream must
	// never see them (a chained gateway would re-record, strict upstreams may
	// reject unknown headers).
	plan.StripSecurityEvalHeaders(c)

	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolResponses),
		Task:          "responses",
		Model:         publicModelID,
		TenantID:      nsUUID,
		UserID:        username,
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Streaming:     req.Stream,
		Headers:       c.Request.Header,
		ParsedBody: &responsesParsedBody{
			Req:                  req,
			PublicModelID:        publicModelID,
			PublicPreviousRespID: publicPreviousResponseID,
			UpstreamResponseID:   upstreamResponseID,
			Owner:                owner,
		},
		RequiredUpstreamID: requiredUpstreamID,
	}, nil
}

// --- Phase 3: Execute ---

func (h *responsesPipelineHandler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	pb := meta.ParsedBody.(*responsesParsedBody)
	req := pb.Req
	// Planning has consumed the routing snapshot; do not retain it during streaming.
	req.RawBody = nil

	// Record resolved model on the preflight span, end it, and obtain the
	// post-preflight request context whose active span is restored to the
	// pre-preflight parent.
	_ = plan.FinishPreflight(c, pb.PublicModelID, p.ModelTarget)

	return h.executeResponsesWithFallback(c, meta, pb, p)
}

// --- Error handling ---

func (h *responsesPipelineHandler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	// Record preflight error if the span is still open.
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	// A chat-adapter incompatibility detected while filtering upstream
	// candidates is the same rejection executeAdapterResponses renders: keep
	// the client contract identical (raw error text, no plan wrapper prefix)
	// and record the gateway-originated metrics/log evidence here, because the
	// execution path is never reached.
	var adapterRejection *responsesAdapterRejection
	if errors.As(err, &adapterRejection) {
		// Resolution failed, so the plan carries no model target; fall back to
		// the requested model to keep the log attributable.
		modelName := ""
		if p != nil && p.ModelTarget != nil {
			modelName = p.ModelTarget.ModelName
		}
		if modelName == "" && meta != nil {
			modelName = meta.Model
		}
		recordResponsesAdapterRequestError(c, modelName, adapterRejection.Stage, adapterRejection.Err)
		// Keep the plan path's historical code: candidate-filter rejections
		// have always been rendered as unsupported_feature. The adapter's own
		// classification would turn conversion errors without the
		// "unsupported_feature:" prefix (for example duplicated tool names)
		// into invalid_request_error, a public contract change this
		// observability fix must not introduce.
		writeResponsesError(c, http.StatusBadRequest, types.ErrCodeUnsupportedFeature, types.ErrTypeInvalidRequest, adapterRejection.Err.Error())
		return
	}

	// Responses has a special sensitive-content response: it returns a
	// 200 OK with a canned blocked message instead of an error JSON.
	if p != nil && p.ErrorCode == types.PlanErrSensitive {
		// Build a synthetic CheckResult for the Responses sensitive handler.
		blockedResult := &rpc.CheckResult{
			IsSensitive: true,
			Reason:      "",
		}
		if p.Safety != nil && p.Safety.Message != "" {
			blockedResult.Reason = p.Safety.Message
		}
		responsespkg.HandleSensitiveResponse(c, meta.Streaming, blockedResult)
		return
	}

	// Preserve the old error contract for previous_response_id route
	// failures: when the required upstream is no longer available, the
	// legacy code returned 400 response_route_unavailable (not the generic
	// 503 model_unavailable that handleOpenAIPlanError would render).
	if p != nil && p.ErrorCode == types.PlanErrModelUnavailable {
		var ce plan.CodedError
		if errors.As(err, &ce) && ce.ModelErrorCode() == types.ErrCodeRequiredUpstreamUnavailable {
			writeResponsesError(c, http.StatusBadRequest, types.ErrCodeResponseRouteUnavailable, types.ErrTypeInvalidRequest,
				"previous_response_id was created by an upstream that is no longer available")
			return
		}
	}

	// For all other error categories, use the standard OpenAI error format.
	frontendURL := ""
	if h.handler.config != nil {
		frontendURL = h.handler.config.Frontend.URL
	}
	handleOpenAIPlanError(c, meta, p, err, frontendURL)
}
