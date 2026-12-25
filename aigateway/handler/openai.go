package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"opencsg.com/csghub-server/aigateway/component/pii"
	"opencsg.com/csghub-server/aigateway/component/router"

	"github.com/gin-gonic/gin"
	"github.com/openai/openai-go/v3"
	"opencsg.com/csghub-server/aigateway/component"
	audioadapter "opencsg.com/csghub-server/aigateway/component/adapter/audio"
	ocradapter "opencsg.com/csghub-server/aigateway/component/adapter/ocr"
	"opencsg.com/csghub-server/aigateway/component/adapter/text2image"
	"opencsg.com/csghub-server/aigateway/component/adapter/text2video"
	"opencsg.com/csghub-server/aigateway/component/availability"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/handler/protocol"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonType "opencsg.com/csghub-server/common/types"
	apicomp "opencsg.com/csghub-server/component"
)

// OpenAIHandler defines the interface for handling OpenAI compatible APIs
type OpenAIHandler interface {
	// List available models
	ListModels(c *gin.Context)
	// Get model details
	GetModel(c *gin.Context)
	// Get embedding for a text
	Embedding(c *gin.Context)
	// Rerank documents against a query for a text-ranking model
	Rerank(c *gin.Context)
	// Get a video generation
	GetVideo(c *gin.Context)
	// Download generated video content
	GetVideoContent(c *gin.Context)
	// List available voices of a text-to-speech model
	ListVoices(c *gin.Context)
	// Upload a voice sample for voice cloning
	UploadVoice(c *gin.Context)
	// Update an uploaded voice sample by name
	UpdateVoice(c *gin.Context)
	// Delete an uploaded voice sample by name
	DeleteVoice(c *gin.Context)
	// Set chat attempt failure reporter
	SetChatAttemptFailureReporter(reporter ChatAttemptFailureReporter)
	// Shutdown releases handler-owned resources.
	Shutdown(ctx context.Context) error
}

func NewOpenAIHandlerFromConfig(config *config.Config) (*OpenAIHandlerImpl, error) {
	modelService, err := component.NewOpenAIComponentFromConfig(config)
	if err != nil {
		return nil, err
	}
	repoComp, err := apicomp.NewRepoComponent(config)
	if err != nil {
		return nil, err
	}
	var modSvcClient rpc.ModerationSvcClient
	var cacheClient cache.RedisClient
	if startGatewayPolicy == nil && config.SensitiveCheck.Enable {
		modSvcClient = rpc.NewModerationSvcHttpClient(fmt.Sprintf("%s:%d", config.Moderation.Host, config.Moderation.Port), config.APIToken)
		cacheClient, err = cache.NewCache(context.Background(), cache.RedisConfigFromAppConfig(config))
		if err != nil {
			return nil, err
		}
	}
	securityEvents := securityevents.NewWriter(securityevents.Config{
		Enabled:       config.AIGateway.SecurityEvents.Enabled,
		BufferSize:    config.AIGateway.SecurityEvents.BufferSize,
		RetentionDays: config.AIGateway.SecurityEvents.RetentionDays,
		ReliableQPS:   config.AIGateway.SecurityEvents.ReliableQPS,
		SyncTimeout:   time.Duration(config.AIGateway.SecurityEvents.SyncTimeoutMS) * time.Millisecond,
	})
	modComponent := component.NewModerationImplWithClient(config, modSvcClient, cacheClient)
	setModerationSecurityEvents(modComponent, securityEvents)
	clusterComp, err := apicomp.NewClusterComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster component, error: %w", err)
	}
	storage, _ := component.NewStorage(config)
	whitelistRule := database.NewRepositoryFileCheckRuleStore()
	aiGenerationStore := database.NewAIGenerationStore()
	handler := newOpenAIHandler(openAIHandlerDeps{
		modelService:        modelService,
		repoComp:            repoComp,
		modComponent:        modComponent,
		clusterComp:         clusterComp,
		tokenCounterFactory: token.NewCounterFactory(),
		t2iRegistry:         text2image.NewRegistry(),
		t2vRegistry:         text2video.NewRegistry(),
		audioRegistry:       audioadapter.NewRegistry(),
		config:              config,
		storage:             storage,
		whitelistRule:       whitelistRule,
		aiGenerationStore:   aiGenerationStore,
		securityEvents:      securityEvents,
	})

	if startGatewayPolicy != nil {
		if err := startGatewayPolicy(handler, config); err != nil {
			return nil, fmt.Errorf("initialize gateway moderation: %w", err)
		}
	}

	handler.configureUpstreamLoadRouter(config)

	// Build the token plan quota checker once here so every protocol handler
	// built from this instance shares it. Nil in editions without token plans,
	// where the Planner skips the check.
	handler.tokenPlanQuotaChecker = newTokenPlanQuotaChecker()

	if config.AIGateway.EnableLLMTrace && config.Instrumentation.OTLPEndpoint != "" {
		llmTracer, traceErr := llmtrace.NewSigilTracer(llmtrace.SigilConfig{
			ContentCapture:       config.AIGateway.LLMTraceContentCapture,
			MaxContentLength:     config.AIGateway.LLMTraceMaxContentLength,
			MaxInputUserMessages: config.AIGateway.LLMTraceMaxInputUserMessages,
			ToolDefinitionsMode:  config.AIGateway.LLMTraceToolDefinitionsMode,
		})
		if traceErr != nil {
			slog.Warn("failed to create llm tracer", slog.Any("error", traceErr))
		} else {
			handler.llmTracer = llmTracer
		}
	}

	availabilityManager, avErr := availability.NewAvailabilityManagerFromConfig(config)
	if avErr != nil {
		slog.Warn("failed to initialize availability manager", "error", avErr)
		return handler, nil
	}
	if startErr := availabilityManager.Start(context.Background()); startErr != nil {
		slog.Warn("failed to start availability manager", "error", startErr)
	} else {
		handler.availabilityManager = availabilityManager
		if starter, ok := modelService.(interface {
			StartInferenceModelCache(time.Duration, component.InferenceAvailability)
		}); ok {
			if live, ok := availabilityManager.(component.InferenceAvailability); ok {
				starter.StartInferenceModelCache(time.Duration(config.AIGateway.InferenceModelCacheTTLSeconds)*time.Second, live)
			}
		}
		// The admission reservation queue consults live circuit state while
		// a request waits: an upstream that opens its circuit cancels the
		// queued ticket and triggers a bounded planner re-route.
		modelService.SetCapacityAdmissionAvailabilitySource(availabilityManager)
	}
	return handler, nil
}

// openAIHandlerDeps bundles the constructor inputs of newOpenAIHandler as a
// named, handler-layer-owned struct, so the signature stays stable as
// gateway capabilities grow instead of accumulating positional parameters.
// Edition-sensitive wiring (the PII rule source, for example) is assembled
// by its own helper and never lands here.
type openAIHandlerDeps struct {
	modelService        component.OpenAIComponent
	repoComp            apicomp.RepoComponent
	modComponent        component.Moderation
	clusterComp         apicomp.ClusterComponent
	tokenCounterFactory token.CounterFactory
	t2iRegistry         *text2image.Registry
	t2vRegistry         *text2video.Registry
	audioRegistry       *audioadapter.Registry
	config              *config.Config
	storage             types.Storage
	whitelistRule       database.RepositoryFileCheckRuleStore
	aiGenerationStore   database.AIGenerationStore
	securityEvents      securityevents.Writer
}

func newOpenAIHandler(deps openAIHandlerDeps) *OpenAIHandlerImpl {
	return &OpenAIHandlerImpl{
		openaiComponent:            deps.modelService,
		repoComp:                   deps.repoComp,
		modComponent:               deps.modComponent,
		clusterComp:                deps.clusterComp,
		tokenCounterFactory:        deps.tokenCounterFactory,
		t2iRegistry:                deps.t2iRegistry,
		t2vRegistry:                deps.t2vRegistry,
		audioRegistry:              deps.audioRegistry,
		config:                     deps.config,
		storage:                    deps.storage,
		whitelistRule:              deps.whitelistRule,
		aiGenerationStore:          deps.aiGenerationStore,
		securityEvents:             deps.securityEvents,
		sensitivePolicy:            component.NewSensitivePolicy(deps.modComponent, deps.whitelistRule),
		piiMasker:                  newPIIMasker(deps.config),
		ocrRegistry:                ocradapter.NewRegistry(),
		llmLogPublisher:            component.NewLLMLogPublisher(deps.config.AIGateway.EnableLLMLogCompress),
		sessionRouter:              router.NewSessionRouter(),
		chatAttemptFailureReporter: noopChatAttemptFailureReporter{},
	}
}

// setModerationSecurityEvents wires the security-event sink into the
// moderation component so asynchronous prompt verdicts, which land after the
// request returned, can still be recorded. The setter stays off the Moderation
// interface to keep CE, tests and the generated mock unchanged.
func setModerationSecurityEvents(mod component.Moderation, writer securityevents.Writer) {
	if mod == nil || writer == nil {
		return
	}
	if setter, ok := mod.(interface {
		SetSecurityEventsWriter(securityevents.Writer)
	}); ok {
		setter.SetSecurityEventsWriter(writer)
	}
}

func (h *OpenAIHandlerImpl) Shutdown(ctx context.Context) error {
	if h == nil {
		return nil
	}
	if h.policyRuntime.stop != nil {
		h.policyRuntime.stop()
	}
	var shutdownErrors []error
	if sampler, ok := h.sessionRouter.(interface{ Shutdown(context.Context) error }); ok {
		shutdownErrors = append(shutdownErrors, sampler.Shutdown(ctx))
	}
	if comp, ok := h.openaiComponent.(interface{ ShutdownAutoRouteCache() }); ok {
		comp.ShutdownAutoRouteCache()
	}
	if comp, ok := h.openaiComponent.(interface{ StopInferenceModelCache() }); ok {
		comp.StopInferenceModelCache()
	}
	if comp, ok := h.openaiComponent.(interface{ ShutdownCapacityAdmission() }); ok {
		comp.ShutdownCapacityAdmission()
	}
	if h.availabilityManager != nil {
		shutdownErrors = append(shutdownErrors, h.availabilityManager.Stop())
	}
	if h.llmTracer != nil {
		shutdownErrors = append(shutdownErrors, h.llmTracer.Shutdown(ctx))
	}
	if h.securityEvents != nil {
		h.securityEvents.Close()
	}
	return errors.Join(shutdownErrors...)
}

func (h *OpenAIHandlerImpl) UpstreamLoadAtStart(ctx context.Context, model string, id int64) *types.UpstreamLoadAtStart {
	if sampler, ok := h.sessionRouter.(interface {
		UpstreamLoadAtStart(context.Context, string, int64) *types.UpstreamLoadAtStart
	}); ok {
		return sampler.UpstreamLoadAtStart(ctx, model, id)
	}
	return nil
}

func (h *OpenAIHandlerImpl) handleProxyError(c *gin.Context, isStream bool, err error) {
	if h.handleAdmissionDenied(c, isStream, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), "failed to create reverse proxy",
		slog.Any("error", err))
	SetMetricsError(c, "proxy_error", err.Error())
	var rewriteErr *types.ReasoningRewriteError
	if errors.As(err, &rewriteErr) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{Code: types.ErrCodeInternalServer, Type: types.ErrTypeAPI, Message: err.Error()}})
		return
	}
	httpbase.ServerError(c, err)
}

// OpenAIHandlerImpl implements the OpenAIHandler interface
type OpenAIHandlerImpl struct {
	policyRuntime              gatewayPolicyRuntime
	openaiComponent            component.OpenAIComponent
	repoComp                   apicomp.RepoComponent
	modComponent               component.Moderation
	clusterComp                apicomp.ClusterComponent
	tokenCounterFactory        token.CounterFactory
	t2iRegistry                *text2image.Registry
	t2vRegistry                *text2video.Registry
	audioRegistry              *audioadapter.Registry
	ocrRegistry                *ocradapter.Registry
	config                     *config.Config
	storage                    types.Storage
	whitelistRule              database.RepositoryFileCheckRuleStore
	aiGenerationStore          database.AIGenerationStore
	sensitivePolicy            component.SensitivePolicy
	piiMasker                  pii.PIIMasker
	llmLogPublisher            component.LLMLogPublisher
	sessionRouter              router.SessionRouter
	availabilityManager        availability.AvailabilityManager
	chatAttemptFailureReporter ChatAttemptFailureReporter
	llmTracer                  llmtrace.LLMTracer
	responsesIDMapper          *responsespkg.IDMapper
	responsesIDMapperOnce      sync.Once
	responsesIDMapperErr       error
	// tokenPlanQuotaChecker enforces a tenant's token plan allowance before
	// inference. Nil when the edition or configuration has no accounting
	// service, in which case the Planner skips the check.
	tokenPlanQuotaChecker plan.TokenPlanQuotaChecker
	// securityEvents persists content-safety verdicts for security
	// evaluation. Nil in tests and CE, where recording is a no-op.
	securityEvents securityevents.Writer
}

// ListModels godoc
// @Summary      List available models
// @Description  Returns a list of available models, supports fuzzy search by model_id query parameter and filtering by llm_types, task, and associated CSGHub model repository
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        model_id query string false "Model ID for fuzzy search"
// @Param        llm_types query []string false "Filter by LLM types" Enums(external_llm, serverless, inference)
// @Param        task query string false "Filter by task (e.g., text-generation, text-to-image, image-to-image)"
// @Param        has_associated_model query bool false "Filter by whether models are linked to a CSGHub model repository"
// @Param        namespace_type query string false "Namespace kind picked by a JWT/token caller" Enums(user, organization)
// @Param        namespace_uuid query string false "Organization namespace uuid picked by the caller; validated against the caller's memberships"
// @Param        per query int false "Models per page, must be provided with page (max 100)"
// @Param        page query int false "Page number, must be provided with per (1-based)"
// @Success      200  {object}  types.ModelList "OK"
// @Failure      400  {object}  error "Invalid llm_types, has_associated_model, or pagination parameter"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/models [get]
func (h *OpenAIHandlerImpl) ListModels(c *gin.Context) {
	h.listModels(c, modelCallerWithSelectedNamespace(c))
}

// modelCallerWithSelectedNamespace derives the whitelist caller and attaches
// the namespace a personal JWT/token caller explicitly picked, if any. The
// selection only affects personal identities; API-key and platform identities
// carry a fixed namespace and anonymous callers have nothing to validate
// against. Validation happens once in the component.
func modelCallerWithSelectedNamespace(c *gin.Context) *commonType.GatewayWhitelistCaller {
	caller := plan.ModelCallerFromGin(c)
	caller.SelectedNamespaceType = strings.TrimSpace(c.Query("namespace_type"))
	caller.SelectedNamespaceUUID = strings.TrimSpace(c.Query("namespace_uuid"))
	return caller
}

func (h *OpenAIHandlerImpl) listModels(c *gin.Context, caller *commonType.GatewayWhitelistCaller) {
	currentUser := httpbase.GetCurrentUser(c)
	// Administrator catalogue entries (e.g. the saas token-plan model picker)
	// are authorized by the admin middleware rather than by a namespace
	// grant: they keep the full catalogue, otherwise whitelist models would
	// silently disappear from subscription administration.
	if commonType.IsAdminAuthorized(c.Request.Context()) {
		caller.Bypass = true
	}
	// Validate llm_types parameter
	llmTypes := c.QueryArray("llm_types")
	for _, llmType := range llmTypes {
		if strings.TrimSpace(llmType) == "" {
			continue
		}
		if !isValidListModelsLLMType(llmType) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": types.Error{
					Code:    types.ErrCodeInvalidRequest,
					Message: invalidLLMTypesErrorMessage(),
					Type:    types.ErrTypeInvalidRequest,
				}})
			return
		}
	}

	var hasAssociatedModel *bool
	if hasAssociatedModelQuery := c.Query("has_associated_model"); hasAssociatedModelQuery != "" {
		parsed, parseErr := strconv.ParseBool(hasAssociatedModelQuery)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": types.Error{
					Code:    types.ErrCodeInvalidRequest,
					Message: invalidHasAssociatedModelErrorMessage(),
					Type:    types.ErrTypeInvalidRequest,
				}})
			return
		}
		hasAssociatedModel = &parsed
	}

	per, page, paginationErr := parseListModelsPagination(c)
	if paginationErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": *paginationErr,
		})
		return
	}

	resp, err := h.openaiComponent.ListModels(c.Request.Context(), types.ListModelsReq{
		ModelID:            c.Query("model_id"),
		LLMTypes:           llmTypes,
		Task:               c.Query("task"),
		HasAssociatedModel: hasAssociatedModel,
		Per:                per,
		Page:               page,
		ModelScope:         types.ParseModelScope(httpbase.GetAPIKeyModelScope(c)),
		Caller:             caller,
	})
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "failed to get available models", "error", err.Error(), "current_user", currentUser)
		writeModelLookupError(c, err, "Failed to retrieve models")
		return
	}

	c.PureJSON(http.StatusOK, resp)
}

func writeModelLookupError(c *gin.Context, err error, message string) {
	status := http.StatusInternalServerError
	apiError := types.Error{Code: types.ErrCodeInternalServer, Message: message, Type: types.ErrTypeServer}
	if errorx.IsDependencyTimeout(err) {
		status = http.StatusServiceUnavailable
		apiError = types.Error{Code: types.ErrCodeModelUnavailable, Message: message, Type: types.ErrTypeServiceUnavailable}
	}
	c.JSON(status, gin.H{"error": apiError})
}

func isValidListModelsLLMType(llmType string) bool {
	switch strings.ToLower(strings.TrimSpace(llmType)) {
	case commonType.ProviderTypeExternalLLM, commonType.ProviderTypeServerless, commonType.ProviderTypeInference:
		return true
	default:
		return false
	}
}

func invalidLLMTypesErrorMessage() string {
	return fmt.Sprintf("Invalid llm_types parameter. Allowed values: %s, %s, %s", commonType.ProviderTypeExternalLLM, commonType.ProviderTypeServerless, commonType.ProviderTypeInference)
}

func invalidHasAssociatedModelErrorMessage() string {
	return "Invalid has_associated_model parameter. Allowed values: true, false"
}

func parseListModelsPagination(c *gin.Context) (int, int, *types.Error) {
	perValue, hasPer := c.GetQuery("per")
	pageValue, hasPage := c.GetQuery("page")
	if hasPer != hasPage {
		return 0, 0, &types.Error{
			Code:    types.ErrCodeInvalidRequest,
			Message: "per and page must be provided together",
			Type:    types.ErrTypeInvalidRequest,
		}
	}
	if !hasPer {
		return 0, 0, nil
	}

	per, perErr := strconv.Atoi(perValue)
	page, pageErr := strconv.Atoi(pageValue)
	if perErr != nil || pageErr != nil || per <= 0 || page <= 0 {
		return 0, 0, &types.Error{
			Code:    types.ErrCodeInvalidRequest,
			Message: "Invalid pagination parameter. per and page must be positive integers",
			Type:    types.ErrTypeInvalidRequest,
		}
	}
	return per, page, nil
}

// GetModel godoc
// @Security     ApiKey
// @Summary      Get model details
// @Description  Returns information about a specific model
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        model path string true "Model ID"
// @Param        namespace_type query string false "Namespace kind picked by a JWT/token caller" Enums(user, organization)
// @Param        namespace_uuid query string false "Organization namespace uuid picked by the caller; validated against the caller's memberships"
// @Success      200  {object}  types.Model "OK"
// @Failure      404  {object}  error "Model not found"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/models/{model} [get]
func (h *OpenAIHandlerImpl) GetModel(c *gin.Context) {
	modelID := c.Param("model")
	modelID = strings.TrimPrefix(modelID, "/")
	if modelID == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": types.Error{
				Code:    types.ErrCodeModelNotFound,
				Message: "model id can not be empty",
				Type:    types.ErrTypeInvalidRequest,
			}})
		return
	}

	model, err := h.openaiComponent.GetModelByID(c.Request.Context(), &types.GetModelByIDReq{
		Caller:            modelCallerWithSelectedNamespace(c),
		ModelID:           modelID,
		IncludeTimePrices: true,
	})
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "failed to get model by id",
			slog.String("model_id", modelID), slog.Any("error", err))
		writeModelLookupError(c, err, "Failed to retrieve model")
		return
	}
	if model == nil {
		// OpenAI reports an unknown model with 404 model_not_found.
		c.JSON(http.StatusNotFound, gin.H{
			"error": types.Error{
				Code:    types.ErrCodeModelNotFound,
				Message: fmt.Sprintf("model '%s' not found", modelID),
				Type:    types.ErrTypeInvalidRequest,
			}})
		return
	}

	// A model outside the API key's model scope is reported as unknown, the
	// same way a nonexistent one is, so the two are indistinguishable.
	if scope := types.ParseModelScope(httpbase.GetAPIKeyModelScope(c)); len(scope) > 0 && !types.ModelInScope(scope, model.ID) {
		c.JSON(http.StatusNotFound, gin.H{
			"error": types.Error{
				Code:    types.ErrCodeModelNotFound,
				Message: fmt.Sprintf("model '%s' not found", modelID),
				Type:    types.ErrTypeInvalidRequest,
			}})
		return
	}

	// The model catalogue is public, but a caller whose user tags restrict
	// their upstream tier cannot use this model: report the same 403 as the
	// inference path instead of hiding or pretending it does not exist.
	if denyUpstreamPriorityIfUnreachable(c, model) {
		return
	}

	c.PureJSON(http.StatusOK, model)
}

// denyUpstreamPriorityIfUnreachable writes the 403 upstream_priority_denied
// response when the caller's channel priority admits none of the model's
// enabled upstreams (i.e. every enabled upstream sits on a higher tier). It
// returns true when the response was written. Models without any enabled
// upstream are not a priority problem and pass through.
func denyUpstreamPriorityIfUnreachable(c *gin.Context, model *types.Model) bool {
	priority := callerUserPriority(plan.ModelCallerFromGin(c))
	if priority == commonType.UnrestrictedUpstreamPriority {
		return false
	}
	enabled := make([]commonType.UpstreamConfig, 0, len(model.Upstreams))
	for _, upstream := range model.Upstreams {
		if upstream.Enabled {
			enabled = append(enabled, upstream)
		}
	}
	if len(enabled) == 0 || len(router.EligibleUpstreamsForPriority(enabled, priority)) > 0 {
		return false
	}
	c.JSON(http.StatusForbidden, gin.H{
		"error": types.Error{
			Code:    types.ErrCodeUpstreamPriorityDenied,
			Message: fmt.Sprintf("caller priority does not admit any upstream of model '%s'", model.ID),
			Type:    types.ErrTypePermission,
		}})
	return true
}

var _ openai.ChatCompletion
var _ openai.ChatCompletionChunk

type chatPostProcessInput struct {
	NSUUID          string
	TokenID         int64
	Model           *types.Model
	TargetModelName string
	TokenCounter    token.Counter
	Usage           *token.Usage
	LogCapture      component.LLMLogRecorder
	Trace           chatTracePostProcessInput
	StatusCode      int
	// AdmissionLease finalizes the capacity admission lease with the real
	// usage (release + TPM correction). Idempotent with the Orchestrator's
	// safety-net release.
	AdmissionLease *types.AdmissionLease
}

type chatContext struct {
	tokenCounter   token.ChatTokenCounter
	logCapture     component.LLMLogRecorder
	responseWriter CommonResponseWriter
	baseHeaders    http.Header
}

// sensitiveModeration returns the moderation component that must run this
// model's response-side and multimodal checks, or nil when the model is not
// enrolled in sensitive checking. The gate is the same for every protocol
// (model-level NeedSensitiveCheck plus the namespace/provider whitelist), so
// a model with the check disabled never reaches the moderation service from
// any endpoint. A whitelist lookup failure skips the check, matching the
// planner's fail-open handling of check errors.
func (h *OpenAIHandlerImpl) sensitiveModeration(ctx context.Context, model *types.Model, provider string) component.Moderation {
	if h == nil {
		return nil
	}
	policy := h.policyFor(ctx)
	if policy.moderation == nil || policy.sensitive == nil {
		return nil
	}
	shouldCheck, err := policy.sensitive.ShouldCheckSensitive(ctx, model, provider)
	if err != nil {
		slog.WarnContext(ctx, "sensitive policy check error, skipping sensitive check", slog.Any("error", err))
		return nil
	}
	if !shouldCheck {
		return nil
	}
	return policy.moderation
}

func (h *OpenAIHandlerImpl) setupChatContext(
	ctx context.Context,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	modComponent component.Moderation,
	ginWriter gin.ResponseWriter,
	traceID string,
	nsUUID string,
	securityEvent securityEventMeta,
) *chatContext {
	tokenCounter := h.tokenCounterFactory.NewChat(token.CreateParam{
		Endpoint: modelTarget.Target,
		Host:     modelTarget.Host,
		Model:    modelTarget.ModelName,
		ImageID:  modelTarget.Model.ImageID,
		Provider: modelTarget.Model.Provider,
	})

	// Edge-served requests carry a remote caller's content to a community
	// node; the gateway never captures it for training logs.
	var logCapture component.LLMLogRecorder
	var err error
	if !modelTarget.Model.ServedByEdgeNode() {
		logCapture, err = component.NewLLMLogRecorder(
			traceID,
			modelTarget.ModelName,
			nsUUID,
			commonType.LLMLogRequest{
				Messages: chatReq.Messages,
				Tools:    chatReq.Tools,
				Stream:   chatReq.Stream,
			},
			map[string]any{
				"source":   "aigateway",
				"api":      "/v1/chat/completions",
				"stream":   chatReq.Stream,
				"provider": modelTarget.Model.Provider,
				"svc_name": modelTarget.Model.SvcName,
			},
		)
	}
	if err != nil {
		slog.WarnContext(ctx, "failed to initialize llmlog training capture", slog.Any("error", err))
	}

	responseWriter := NewResponseWriterWrapper(ChatWriterParams{
		InternalWriter:      ginWriter,
		Stream:              chatReq.Stream,
		ModerationComponent: modComponent,
		TokenCounter:        tokenCounter,
		Recorder:            logCapture,
		RequestCtx:          ctx,
		SecurityEvent:       securityEvent,
	})

	return &chatContext{
		tokenCounter:   tokenCounter,
		logCapture:     logCapture,
		responseWriter: responseWriter,
	}
}

type chatFallbackState struct {
	handler            *OpenAIHandlerImpl
	c                  *gin.Context
	chatCtx            *chatContext
	modelTarget        *resolvedModelTarget
	primaryGateTarget  *resolvedModelTarget
	lastResponseTarget *resolvedModelTarget
	chatReq            *types.ChatCompletionRequest
	username           string
	modelID            string
	plan               *types.RequestPlan
	clientProtocol     types.Protocol
}

func (s *chatFallbackState) baseHeaders() http.Header {
	if s.chatCtx == nil {
		return nil
	}
	return s.chatCtx.baseHeaders
}

func (h *OpenAIHandlerImpl) newChatFallbackState(
	c *gin.Context,
	chatCtx *chatContext,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	username string,
	modelID string,
	p *types.RequestPlan,
	clientProtocol types.Protocol,
) *chatFallbackState {
	return &chatFallbackState{
		handler:            h,
		c:                  c,
		chatCtx:            chatCtx,
		modelTarget:        modelTarget,
		primaryGateTarget:  cloneResolvedModelTarget(modelTarget),
		lastResponseTarget: cloneResolvedModelTarget(modelTarget),
		chatReq:            chatReq,
		username:           username,
		modelID:            modelID,
		plan:               p,
		clientProtocol:     clientProtocol,
	}
}

func (h *OpenAIHandlerImpl) executeChatWithFallback(
	c *gin.Context,
	chatCtx *chatContext,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	primaryWriter *chatRetryResponseWriter,
	username string,
	modelID string,
	p *types.RequestPlan,
	clientProtocol types.Protocol,
) (*chatRetryResponseWriter, error) {
	state := h.newChatFallbackState(c, chatCtx, modelTarget, chatReq, username, modelID, p, clientProtocol)
	return state.executeWithPrimaryWriter(primaryWriter)
}

func (s *chatFallbackState) executeWithPrimaryWriter(primaryWriter *chatRetryResponseWriter) (*chatRetryResponseWriter, error) {
	ctx := s.c.Request.Context()
	primaryStatusCode := primaryWriter.StatusCode()
	primaryStreamStarted := primaryWriter.StreamStarted()
	primaryRetryable := canRetrySameModelAttempt(ctx, s.plan, primaryStatusCode, primaryStreamStarted, primaryWriter.Committed())

	s.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
		UpstreamID:     s.modelTarget.Upstream.ID,
		Phase:          chatAttemptPhasePrimary,
		RequestModelID: s.modelID,
		ModelName:      s.modelTarget.ModelName,
		Provider:       s.modelTarget.Model.Provider,
		Endpoint:       s.modelTarget.Upstream.URL,
		Target:         s.modelTarget.Target,
		StatusCode:     primaryStatusCode,
		Retryable:      primaryRetryable,
		Model:          s.modelTarget.Model,
	})

	hasFallbacks := !s.plan.IsBound() && len(s.modelTarget.AttemptTargets) > 0
	if !primaryRetryable || !hasFallbacks {
		return s.finishOrTryAnotherModelWithError(primaryWriter)
	}

	slog.InfoContext(ctx, "retry chat request with fallback endpoint",
		slog.String("model_id", s.modelID),
		slog.String("user_name", s.username),
		slog.Int("available_fallback_attempts", len(s.modelTarget.AttemptTargets)),
		slog.String("first_fallback_endpoint", s.modelTarget.AttemptTargets[0].URL),
		slog.String("retry_reason", chatRetryReason(primaryStatusCode)),
		slog.Int("status_code", primaryStatusCode))

	retryWriter, retryErr := s.retryCurrentModelUpstreams(s.modelTarget)
	if retryErr != nil {
		if types.IsAdmissionDenied(retryErr) || isReasoningRewriteError(retryErr) {
			return nil, retryErr
		}
		slog.ErrorContext(ctx, "fallback chat retry failed", slog.Any("error", retryErr))
		if !canRetryWithAnotherModel(ctx, s.plan, primaryStatusCode, primaryStreamStarted, primaryWriter.Committed()) {
			s.restoreLastTargetAndMetrics(primaryWriter)
			if replayErr := primaryWriter.ReplayBufferedResponse(); replayErr != nil {
				slog.WarnContext(ctx, "failed to replay buffered fallback response after retry error", slog.Any("error", replayErr))
			}
			return primaryWriter, nil
		}
		return s.finishOrTryAnotherModelWithError(primaryWriter)
	}
	if retryWriter == nil {
		return s.finishOrTryAnotherModelWithError(primaryWriter)
	}
	s.lastResponseTarget = cloneResolvedModelTarget(s.modelTarget)
	return s.finishOrTryAnotherModelWithError(retryWriter)
}

// executeChatFallbackAfterPrimaryError continues through same-model
// AttemptTargets and Auto-routed Alternates when the primary attempt fails
// before producing an HTTP response (e.g. proxy construction or rewrite error).
func (h *OpenAIHandlerImpl) executeChatFallbackAfterPrimaryError(
	c *gin.Context,
	chatCtx *chatContext,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	primaryErr error,
	username string,
	modelID string,
	p *types.RequestPlan,
	clientProtocol types.Protocol,
) (*chatRetryResponseWriter, error) {
	state := h.newChatFallbackState(c, chatCtx, modelTarget, chatReq, username, modelID, p, clientProtocol)
	state.lastResponseTarget = nil
	return state.executeAfterPrimaryError(primaryErr)
}

func (s *chatFallbackState) executeAfterPrimaryError(primaryErr error) (*chatRetryResponseWriter, error) {
	ctx := s.c.Request.Context()
	if !isReasoningRewriteError(primaryErr) {
		s.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
			UpstreamID:     s.modelTarget.Upstream.ID,
			Phase:          chatAttemptPhasePrimary,
			RequestModelID: s.modelID,
			ModelName:      s.modelTarget.ModelName,
			Provider:       s.modelTarget.Model.Provider,
			Endpoint:       s.modelTarget.Upstream.URL,
			Target:         s.modelTarget.Target,
			StatusCode:     http.StatusBadGateway,
			Retryable:      true,
			Model:          s.modelTarget.Model,
		})
	}

	lastErr := primaryErr
	if !s.plan.IsBound() && len(s.modelTarget.AttemptTargets) > 0 && !clientCanceledAttempt(ctx, 0) {
		retryWriter, retryErr := s.retryCurrentModelUpstreams(s.modelTarget)
		if retryErr != nil {
			if types.IsAdmissionDenied(retryErr) || isReasoningRewriteError(retryErr) {
				return nil, retryErr
			}
			lastErr = retryErr
		} else if retryWriter != nil {
			s.lastResponseTarget = cloneResolvedModelTarget(s.modelTarget)
			return s.finishOrTryAnotherModelWithError(retryWriter)
		}
	}
	return s.tryAlternateModelsAfterProxyError(lastErr)
}

// chatFailureDeferredToAnotherModel reports whether a failed attempt must
// stay buffered because the request still has a ranked model that could
// serve it.  Committing the failure here would send the client a response
// the gateway is about to replace.
func chatFailureDeferredToAnotherModel(ctx context.Context, p *types.RequestPlan, writer *chatRetryResponseWriter) bool {
	if writer == nil {
		return false
	}
	return canRetryWithAnotherModel(ctx, p, writer.StatusCode(), writer.StreamStarted(), writer.Committed())
}

// finishOrTryAnotherModel walks the models the ranking service held in
// reserve when every upstream of the current model has failed.  Automatic
// routing hides which model serves a turn, so a model that cannot serve it
// is the gateway's to route around rather than an answer to return.
//
// It returns the writer holding the response the client is given, having
// replayed whatever was still buffered.  The model target is mutated in
// place, so everything the caller derives from it afterwards — usage
// metering above all — is attributed to the model that actually served
// the request.
func (h *OpenAIHandlerImpl) finishOrTryAnotherModel(
	c *gin.Context,
	chatCtx *chatContext,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	writer *chatRetryResponseWriter,
	username string,
	p *types.RequestPlan,
	clientProtocol types.Protocol,
) *chatRetryResponseWriter {
	state := h.newChatFallbackState(c, chatCtx, modelTarget, chatReq, username, "", p, clientProtocol)
	return state.finishOrTryAnotherModel(writer)
}

func (s *chatFallbackState) finishOrTryAnotherModel(writer *chatRetryResponseWriter) *chatRetryResponseWriter {
	finalWriter, _ := s.finishOrTryAnotherModelWithError(writer)
	return finalWriter
}

func (s *chatFallbackState) finishOrTryAnotherModelWithError(writer *chatRetryResponseWriter) (*chatRetryResponseWriter, error) {
	ctx := s.c.Request.Context()
	for chatFailureDeferredToAnotherModel(ctx, s.plan, writer) {
		alternate := s.plan.TakeAutoRouteAlternate()
		if alternate == nil {
			break
		}
		candidateTarget, ok := s.prepareAlternateCandidate(alternate, writer.StatusCode())
		if !ok {
			continue
		}
		next, attemptErr := s.runAlternateModelAttempts(candidateTarget, alternate)
		if attemptErr != nil {
			if isReasoningRewriteError(attemptErr) {
				return nil, attemptErr
			}
			if types.IsAdmissionDenied(attemptErr) {
				break
			}
		}
		if next != nil {
			*s.modelTarget = *candidateTarget
			s.lastResponseTarget = cloneResolvedModelTarget(candidateTarget)
			writer = next
		}
	}
	s.restoreLastTargetAndMetrics(writer)
	if replayErr := writer.ReplayBufferedResponse(); replayErr != nil {
		slog.WarnContext(ctx, "failed to replay buffered response", slog.Any("error", replayErr))
	}
	return writer, nil
}

func (s *chatFallbackState) tryAlternateModelsAfterProxyError(lastErr error) (*chatRetryResponseWriter, error) {
	ctx := s.c.Request.Context()
	for !s.plan.IsBound() && !clientCanceledAttempt(ctx, 0) && s.plan.AutoRouteAlternatesRemaining() > 0 {
		alternate := s.plan.TakeAutoRouteAlternate()
		if alternate == nil {
			break
		}
		candidateTarget, ok := s.prepareAlternateCandidate(alternate, 0)
		if !ok {
			continue
		}
		next, attemptErr := s.runAlternateModelAttempts(candidateTarget, alternate)
		if attemptErr != nil {
			if types.IsAdmissionDenied(attemptErr) || isReasoningRewriteError(attemptErr) {
				return nil, attemptErr
			}
			lastErr = attemptErr
		}
		if next != nil {
			*s.modelTarget = *candidateTarget
			s.lastResponseTarget = cloneResolvedModelTarget(candidateTarget)
			return s.finishOrTryAnotherModelWithError(next)
		}
	}
	return nil, lastErr
}

func (s *chatFallbackState) prepareAlternateCandidate(alternate *types.AutoRouteCandidate, failedStatus int) (*resolvedModelTarget, bool) {
	ctx := s.c.Request.Context()
	failedModel := s.modelTarget.Model.ID
	candidateTarget := cloneResolvedModelTarget(s.primaryGateTarget)
	if candidateTarget == nil {
		candidateTarget = cloneResolvedModelTarget(s.modelTarget)
	}
	if err := s.handler.applyChatAlternateModel(s.c, s.chatCtx, candidateTarget, s.chatReq, alternate.ModelID, s.plan, s.clientProtocol); err != nil {
		slog.WarnContext(ctx, "automatic routing could not use the next ranked model",
			slog.String("failed_model", failedModel),
			slog.String("next_model", alternate.ModelID),
			slog.Any("error", err))
		return nil, false
	}
	slog.InfoContext(ctx, "retry chat request with the next ranked model",
		slog.String("failed_model", failedModel),
		slog.Int("failed_status", failedStatus),
		slog.String("next_model", alternate.ModelID),
		slog.Int("next_rank", alternate.Rank),
		slog.String("user_name", s.username),
		slog.Int("remaining_alternates", s.plan.AutoRouteAlternatesRemaining()))
	return candidateTarget, true
}

func (s *chatFallbackState) restoreLastTargetAndMetrics(writer *chatRetryResponseWriter) {
	if s.lastResponseTarget != nil {
		*s.modelTarget = *s.lastResponseTarget
		s.chatReq.Model = s.modelTarget.ModelName
		if s.chatCtx != nil {
			updateChatAttemptRuntime(s.chatCtx.tokenCounter, s.chatCtx.logCapture, s.modelTarget)
		}
	}
	if writer != nil && writer.Buffered() {
		SetMetricsModelTarget(SetMetricsModelParams{C: s.c, ModelTarget: s.modelTarget, IsStream: s.chatReq.Stream})
	}
}

// runAlternateModelAttempts executes the primary upstream and any same-model
// AttemptTargets of one Auto alternate model.
func (s *chatFallbackState) runAlternateModelAttempts(candidateTarget *resolvedModelTarget, alternate *types.AutoRouteCandidate) (*chatRetryResponseWriter, error) {
	ctx := s.c.Request.Context()
	next, err := s.handler.executeChatProxyAttempt(s.c, s.chatCtx.responseWriter, candidateTarget, s.chatReq, s.plan)
	if err != nil {
		if types.IsAdmissionDenied(err) || isReasoningRewriteError(err) {
			return nil, err
		}
		recordAutoRouteFallback(ctx, alternate)
		if !isReasoningRewriteError(err) {
			s.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
				UpstreamID:     candidateTarget.Upstream.ID,
				Phase:          chatAttemptPhaseFallback,
				RequestModelID: alternate.ModelID,
				ModelName:      candidateTarget.ModelName,
				Provider:       candidateTarget.Model.Provider,
				Endpoint:       candidateTarget.Upstream.URL,
				Target:         candidateTarget.Target,
				StatusCode:     http.StatusBadGateway,
				Retryable:      true,
				Model:          candidateTarget.Model,
			})
		}
		slog.ErrorContext(ctx, "chat attempt against the next ranked model failed",
			slog.String("model", alternate.ModelID), slog.Any("error", err))
		if len(candidateTarget.AttemptTargets) > 0 && !clientCanceledAttempt(ctx, 0) {
			return s.retryCurrentModelUpstreams(candidateTarget)
		}
		return nil, err
	}

	// Keep the request's routing decision aligned with the model that
	// served this turn. Billing uses modelTarget below to identify the
	// concrete model; the routing decision is not persisted in metering.
	recordAutoRouteFallback(ctx, alternate)
	retryable := canRetrySameModelAttempt(ctx, s.plan, next.StatusCode(), next.StreamStarted(), next.Committed())
	s.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
		UpstreamID:     candidateTarget.Upstream.ID,
		Phase:          chatAttemptPhaseFallback,
		RequestModelID: alternate.ModelID,
		ModelName:      candidateTarget.ModelName,
		Provider:       candidateTarget.Model.Provider,
		Endpoint:       candidateTarget.Upstream.URL,
		Target:         candidateTarget.Target,
		StatusCode:     next.StatusCode(),
		Retryable:      retryable,
		Model:          candidateTarget.Model,
	})
	if retryable && len(candidateTarget.AttemptTargets) > 0 {
		retried, retryErr := s.retryCurrentModelUpstreams(candidateTarget)
		if retryErr != nil {
			if types.IsAdmissionDenied(retryErr) || isReasoningRewriteError(retryErr) {
				return nil, retryErr
			}
			slog.ErrorContext(ctx, "fallback chat retry failed on the next ranked model", slog.Any("error", retryErr))
			return next, nil
		}
		if retried != nil {
			return retried, nil
		}
	}
	return next, nil
}

func (s *chatFallbackState) retryCurrentModelUpstreams(target *resolvedModelTarget) (*chatRetryResponseWriter, error) {
	return s.handler.retryChatWithFallbackReq(chatSameModelRetryReq{
		c:            s.c,
		writer:       s.chatCtx.responseWriter,
		modelTarget:  target,
		chatReq:      s.chatReq,
		tokenCounter: s.chatCtx.tokenCounter,
		logCapture:   s.chatCtx.logCapture,
		plan:         s.plan,
		baseHeaders:  s.baseHeaders(),
	})
}

// applyChatAlternateModel repoints an in-flight request at another model:
// its target, upstream, auth headers, endpoint compatibility and the
// per-attempt runtime the token counter and log capture carry.  It mirrors
// applyChatFallbackTarget, which does the same for another upstream of the
// same model.
//
// The plan phase decided balance, content safety and protocol routing
// against the model it resolved, and those decisions do not automatically
// hold for another one.  Rather than re-running the plan here, which would
// mean a second moderation round trip and a second admission pass inside
// an attempt, an alternate that would need a decision this request has not
// made is refused: protocol routing is recomputed because it is a pure
// function of the target, and the two policy gates are required to be
// already satisfied. A per-model token plan quota is checked again for the
// alternate. The effect is that fallback is skipped when the alternate is
// ineligible.
func (h *OpenAIHandlerImpl) applyChatAlternateModel(
	c *gin.Context,
	chatCtx *chatContext,
	modelTarget *resolvedModelTarget,
	chatReq *types.ChatCompletionRequest,
	modelID string,
	p *types.RequestPlan,
	clientProtocol types.Protocol,
) error {
	if decision := types.AutoRouteDecisionFromContext(c.Request.Context()); decision != nil && decision.SupportsReasoningProtocol != nil {
		// This execution path already has a Chat body, including adapted Responses.
		clientProtocol = types.ProtocolChat
	}
	var baseHeaders http.Header
	if chatCtx != nil {
		baseHeaders = chatCtx.baseHeaders
	}
	resolved, err := h.resolveAlternateModelTarget(alternateModelResolveReq{
		C:              c,
		ModelID:        modelID,
		PrimaryTarget:  modelTarget,
		Plan:           p,
		ClientProtocol: clientProtocol,
		Headers:        baseHeaders,
	})
	if err != nil {
		return err
	}
	backendURL, err := chatAlternateBackendURL(resolved, clientProtocol)
	if err != nil {
		return err
	}
	*modelTarget = *resolved
	*modelTarget = *withBackendURL(modelTarget, backendURL)
	applyChatCompletionsEndpointCompatibility(c.Request.Context(), modelTarget)
	chatReq.Model = modelTarget.ModelName
	if chatReq.Stream && len(chatReq.RawBody) > 0 {
		chatReq.ForceStreamUsage = !strings.Contains(modelTarget.Model.ImageID, "vllm-cpu")
	}
	restoreRequestHeaders(c, baseHeaders)
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(c.Request.Context(), "invalid auth head for the next ranked model",
			slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}
	updateChatAttemptRuntime(chatCtx.tokenCounter, chatCtx.logCapture, modelTarget)
	return nil
}

// recordAutoRouteFallback repoints the routing decision this request carries
// at the model that is now serving it, keeping its rank and benchmark
// identifier together with the model they belong to. Fallbacks counts the
// ranked models that failed before this one.
func recordAutoRouteFallback(ctx context.Context, alternate *types.AutoRouteCandidate) {
	decision := types.AutoRouteDecisionFromContext(ctx)
	if decision == nil || alternate == nil {
		return
	}
	decision.ModelID = alternate.ModelID
	decision.BenchmarkID = alternate.BenchmarkID
	decision.Rank = alternate.Rank
	decision.Fallbacks++
}

// chatAlternateSatisfiesPlanGates refuses an alternate whose use would rest
// on a plan-phase decision this request never made for it.
//
//   - A primary that skips the balance check leaves no decision that can be
//     extended to an alternate. Eligible alternates are checked again above.
//   - Content safety is decided twice for a request, and both decisions are
//     made before the first attempt: the plan phase checks the prompt, and
//     the handler enables stream-time output moderation. Both were made for
//     the primary model, so an alternate enrolled in checking is usable
//     only when the primary was enrolled too — otherwise output moderation
//     is switched off for a model that requires it — and only behind the
//     same provider, since the whitelist targets are built from it.
func chatAlternateSatisfiesPlanGates(alternate, primary *resolvedModelTarget, p *types.RequestPlan) error {
	if !alternate.Model.SkipBalance() && (p == nil || !p.BalanceOK) {
		return fmt.Errorf("model %q needs a balance check this request has not made", alternate.Model.ID)
	}
	if alternate.Model.NeedSensitiveCheck {
		if !primary.Model.NeedSensitiveCheck {
			return fmt.Errorf("model %q is enrolled in content-safety checking, which this request did not enable", alternate.Model.ID)
		}
		if alternate.Upstream.Provider != primary.Upstream.Provider {
			return fmt.Errorf("model %q needs a content-safety check against provider %q, which this request has not made",
				alternate.Model.ID, alternate.Upstream.Provider)
		}
	}
	return nil
}

// chatAlternateBackendURL recomputes protocol routing for the alternate.
// The plan's BackendURL belongs to the model it resolved, so reusing it
// would send this protocol's body to an upstream that may not speak it;
// a protocol the alternate does not serve at all is refused outright.
func chatAlternateBackendURL(alternate *resolvedModelTarget, clientProtocol types.Protocol) (string, error) {
	if strings.TrimSpace(string(clientProtocol)) == "" {
		clientProtocol = types.ProtocolChat
	}
	decision, err := protocol.ResolveRouting(clientProtocol, protocol.RoutingTarget{
		ModelID:            alternate.Model.ID,
		Target:             alternate.Target,
		CSGHubHosted:       alternate.Model.SvcName != "",
		RuntimeFramework:   alternate.Model.RuntimeFramework,
		ImageID:            alternate.Model.ImageID,
		ProtocolOverride:   alternate.Upstream.MetadataProtocol(),
		SupportedEndpoints: alternate.Upstream.SupportedEndpoints,
		IsFullURL:          alternate.Upstream.IsFullURL,
	})
	if err != nil {
		return "", err
	}
	if decision.Mode == protocol.ModeDisabled {
		return "", fmt.Errorf("protocol %s is not available for model %q", clientProtocol, alternate.Model.ID)
	}
	if decision.BackendURL == "" {
		return alternate.Target, nil
	}
	return decision.BackendURL, nil
}

// preComputeUsage synchronously calls counter.Usage() with a short timeout
// so the resulting *Usage pointer can be shared between the sync metrics path
// and the async post-process goroutine, avoiding duplicate computation.
// Returns nil if the counter is nil or the call fails/times out.
func preComputeUsage(ctx context.Context, counter token.Counter) *token.Usage {
	if counter == nil {
		return nil
	}
	usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	usage, err := counter.Usage(usageCtx)
	if err != nil {
		slog.DebugContext(usageCtx, "pre-compute token usage failed", slog.Any("error", err))
		return nil
	}
	return usage
}

func (h *OpenAIHandlerImpl) runChatPostProcessAsync(ctx context.Context, input chatPostProcessInput) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in chat post-process", slog.Any("panic", r))
				finalizeAdmissionLease(context.WithoutCancel(ctx), h, input.AdmissionLease, nil)
				if input.Trace.Recorder != nil {
					input.Trace.Recorder.End()
				}
			}
		}()

		usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		// Use the pre-computed usage from the sync path when available;
		// fall back to a fresh counter.Usage() call only when the sync
		// pre-compute failed (nil).
		usage := input.Usage
		if usage == nil && input.TokenCounter != nil {
			var usageErr error
			usage, usageErr = input.TokenCounter.Usage(usageCtx)
			if usageErr != nil {
				slog.ErrorContext(usageCtx, "failed to get chat token usage", slog.Any("error", usageErr))
			}
		}
		if input.Trace.Recorder != nil {
			provider := ""
			if input.Model != nil {
				provider = input.Model.Provider
			}
			var inputMsgs, outputMsgs []types.GenerationMessage
			var traceInfo commonType.LLMLogTraceInfo
			if input.LogCapture != nil {
				in, out := input.LogCapture.Messages()
				inputMsgs = llmlogMessagesToGenerationMessages(in)
				outputMsgs = llmlogMessagesToGenerationMessages(out)
				traceInfo = input.LogCapture.TraceInfo()
			}
			recordChatTraceCompletion(input.Trace, provider, input.TargetModelName, usage, inputMsgs, outputMsgs, traceInfo)
			input.Trace.Recorder.End()
		}

		if input.AdmissionLease != nil {
			lease := input.AdmissionLease
			input.AdmissionLease = nil
			finalizeAdmissionLease(context.WithoutCancel(ctx), h, lease, usage)
		}

		if usage != nil && isSuccessfulStatus(input.StatusCode) {
			if err := h.openaiComponent.RecordUsageFromTokenUsage(usageCtx, input.NSUUID, input.Model, input.TargetModelName, usage, input.TokenID); err != nil {
				slog.ErrorContext(usageCtx, "failed to record token usage", slog.Any("error", err))
			}
		}

		if h.config.AIGateway.EnableLLMLog && input.LogCapture != nil && h.llmLogPublisher != nil && !input.Model.ServedByEdgeNode() {
			record, recordErr := input.LogCapture.Record()
			if recordErr != nil {
				slog.ErrorContext(usageCtx, "failed to build llmlog training record", slog.Any("error", recordErr))
				return
			}
			payload, marshalErr := json.Marshal(record)
			if marshalErr != nil {
				slog.ErrorContext(usageCtx, "failed to marshal llmlog training record", slog.Any("error", marshalErr))
				return
			}
			if publishErr := h.llmLogPublisher.PublishTrainingLog(payload); publishErr != nil {
				slog.ErrorContext(usageCtx, "failed to publish llmlog training record", slog.Any("error", publishErr))
			}
		}
	}()
}

func (h *OpenAIHandlerImpl) executeChatProxyAttempt(c *gin.Context, w CommonResponseWriter, modelTarget *resolvedModelTarget, chatReq *types.ChatCompletionRequest, p *types.RequestPlan) (*chatRetryResponseWriter, error) {
	proto := types.ProtocolChat
	if p != nil && p.ClientProtocol != "" {
		proto = types.Protocol(p.ClientProtocol)
	}
	return h.executeChatProxyAttemptWithOptions(c, w, modelTarget, chatReq, p, retryBufferOptions{
		bufferRetryable:    !p.IsBound(),
		bufferClientErrors: !p.IsBound() && p.AutoRouteAlternatesRemaining() > 0,
		protocol:           proto,
	})
}

func (h *OpenAIHandlerImpl) executeChatProxyAttemptWithOptions(c *gin.Context, w types.HTTPResponseWriter, modelTarget *resolvedModelTarget, chatReq *types.ChatCompletionRequest, p *types.RequestPlan, bufferOpts retryBufferOptions) (*chatRetryResponseWriter, error) {
	// Capacity admission: reuse the plan-phase lease on the primary
	// upstream, or rotate to a pinned lease for a fallback upstream.
	if err := ensureAdmissionForAttempt(c.Request.Context(), h, p, modelTarget); err != nil {
		endExecutePrepare(c, "admission_denied")
		return nil, err
	}
	body, err := marshalChatRequestBody(chatReq, modelTarget.ModelName)
	if err != nil {
		endExecutePrepare(c, types.ErrCodeInvalidRequest)
		return nil, err
	}
	// Only a request that asked the gateway to choose its model is capped:
	// it cannot know which model will serve the turn, so an oversized
	// max_tokens it could not have sized is the gateway's to correct. A
	// request that named its model is left to the caller, who can size the
	// field against the model they picked.
	if p != nil && p.AutoRoute != nil {
		body = types.CapMaxTokens(body, modelTarget.ModelName)
	}
	if decision := types.AutoRouteDecisionFromContext(c.Request.Context()); decision != nil && decision.RewriteReasoning != nil {
		body, err = decision.RewriteReasoning(modelTarget.Upstream.ID, "chat", body)
		if err != nil {
			endExecutePrepare(c, "reasoning_rewrite_error")
			return nil, err
		}
	}
	proxyToAPI := resolveProxyPathFromModelEndpoint(modelTarget.Model.Endpoint, modelTarget.ModelName)
	// The final attempt can differ from the originally planned target after a
	// retry. Keep the request-level event aligned with the attempted upstream.
	SetMetricsModelTarget(SetMetricsModelParams{C: c, ModelTarget: modelTarget, IsStream: chatReq.Stream})
	observation := component.ObserveRouteCall(c.Request.Context(), types.RouteCallTarget{Model: modelTarget.Model.ID, UpstreamID: modelTarget.Upstream.ID, Protocol: "chat"}, body)
	options := []proxy.ReverseProxyOption{proxy.WithResponseModifier(observation.Modify)}
	probeNonce := c.GetString(chatStreamEndNonceContextKey)
	if observation.Enabled() || probeNonce != "" {
		options = append(options, proxy.WithoutAcceptEncoding())
	}
	var probeEnd *chatProbeStreamEnd
	if chatReq.Stream && probeNonce != "" {
		probeEnd = &chatProbeStreamEnd{}
		options = append(options, proxy.WithResponseModifier(probeEnd.prepare))
	}
	rp, err := newArchiveProxy(modelTarget.Target, options...)
	if err != nil {
		endExecutePrepare(c, "upstream_proxy_init_error")
		observation.Finish(err)
		return nil, err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	retryWriter := newChatRetryResponseWriterWithOptions(w, bufferOpts)
	if chatReq.Stream && c.GetBool(chatRouteMetadataContextKey) {
		retryWriter.routedModel = modelTarget.Model.ID
	}
	endExecutePrepare(c, "")
	proxyErr := rp.(proxy.ErrorReportingReverseProxy).ServeHTTPWithError(retryWriter, httparchive.WithObservedModelAttempt(c.Request, modelTarget.Model.ID, observation.ArchiveAttempt), proxyToAPI, modelTarget.Host)
	normalizeProxyAttemptWriter(c.Request.Context(), retryWriter, proxyErr)
	if probeEnd != nil {
		probeEnd.write(c, probeNonce, retryWriter, proxyErr)
	}
	observation.Finish(proxyErr)
	return retryWriter, nil
}

type chatSameModelRetryReq struct {
	c            *gin.Context
	writer       CommonResponseWriter
	modelTarget  *resolvedModelTarget
	chatReq      *types.ChatCompletionRequest
	tokenCounter token.ChatTokenCounter
	logCapture   component.LLMLogRecorder
	plan         *types.RequestPlan
	baseHeaders  http.Header
}

func (h *OpenAIHandlerImpl) retryChatWithFallback(c *gin.Context, w CommonResponseWriter, modelTarget *resolvedModelTarget, chatReq *types.ChatCompletionRequest, tokenCounter token.ChatTokenCounter, logCapture component.LLMLogRecorder, p *types.RequestPlan) (*chatRetryResponseWriter, error) {
	return h.retryChatWithFallbackReq(chatSameModelRetryReq{
		c:            c,
		writer:       w,
		modelTarget:  modelTarget,
		chatReq:      chatReq,
		tokenCounter: tokenCounter,
		logCapture:   logCapture,
		plan:         p,
	})
}

func (h *OpenAIHandlerImpl) resolveChatFallbackTargets(ctx context.Context, modelTarget *resolvedModelTarget, p *types.RequestPlan) ([]commonType.UpstreamConfig, string) {
	fallbackTargets := modelTarget.AttemptTargets
	clientProtocol := ""
	if p != nil {
		clientProtocol = p.ClientProtocol
	}
	if decision := types.AutoRouteDecisionFromContext(ctx); decision != nil && decision.SupportsReasoningProtocol != nil {
		clientProtocol = string(types.ProtocolChat)
		// A pinned request can only retry its original upstream.
		if len(fallbackTargets) != 1 || fallbackTargets[0].ID != modelTarget.Upstream.ID {
			fallbackTargets = buildChatAttemptTargets(modelTarget.Upstream,
				chatReasoningFallbacks(modelTarget.Model.Upstreams, decision.SupportsReasoningProtocol),
				h.chatMaxFallbackAttempts())
		}
	}
	return fallbackTargets, clientProtocol
}

func (h *OpenAIHandlerImpl) retryChatWithFallbackReq(req chatSameModelRetryReq) (*chatRetryResponseWriter, error) {
	ctx := req.c.Request.Context()
	if req.plan.IsBound() || clientCanceledAttempt(ctx, 0) || len(req.modelTarget.AttemptTargets) < 1 {
		return nil, nil
	}
	fallbackTargets, clientProtocol := h.resolveChatFallbackTargets(ctx, req.modelTarget, req.plan)
	var (
		lastWriter *chatRetryResponseWriter
		lastTarget *resolvedModelTarget
		lastErr    error
	)
	for idx, fallbackTarget := range fallbackTargets {
		if clientCanceledAttempt(ctx, 0) {
			break
		}
		restoreRequestHeaders(req.c, req.baseHeaders)
		applyChatFallbackTarget(chatFallbackAttempt{
			ctx:            ctx,
			req:            req.c.Request,
			modelTarget:    req.modelTarget,
			upstream:       fallbackTarget,
			clientProtocol: clientProtocol,
			tokenCounter:   req.tokenCounter,
			logCapture:     req.logCapture,
		})
		slog.DebugContext(ctx, "retrying chat request with fallback endpoint",
			slog.String("model_id", req.modelTarget.Model.ID),
			slog.String("retry_endpoint", req.modelTarget.Model.Endpoint),
			slog.String("retry_model_name", req.modelTarget.ModelName))
		retryWriter, err := h.executeChatProxyAttempt(req.c, req.writer, req.modelTarget, req.chatReq, req.plan)
		if err != nil {
			if types.IsAdmissionDenied(err) || isReasoningRewriteError(err) {
				return nil, err
			}
			lastErr = err
			if !isReasoningRewriteError(err) {
				h.reportChatAttemptResult(ctx, chatAttemptReportParams{
					UpstreamID:      req.modelTarget.Upstream.ID,
					Phase:           chatAttemptPhaseFallback,
					ModelName:       req.modelTarget.ModelName,
					Provider:        req.modelTarget.Model.Provider,
					Endpoint:        req.modelTarget.Upstream.URL,
					Target:          req.modelTarget.Target,
					StatusCode:      http.StatusBadGateway,
					Retryable:       true,
					FallbackAttempt: idx + 1,
					Model:           req.modelTarget.Model,
				})
			}
			slog.WarnContext(ctx, "fallback chat attempt failed before upstream response, continuing",
				slog.String("model_id", req.modelTarget.Model.ID),
				slog.Int64("upstream_id", req.modelTarget.Upstream.ID),
				slog.Any("error", err))
			continue
		}
		lastWriter = retryWriter
		lastTarget = cloneResolvedModelTarget(req.modelTarget)
		retryable := canRetrySameModelAttempt(ctx, req.plan, retryWriter.StatusCode(), retryWriter.StreamStarted(), retryWriter.Committed())
		h.reportChatAttemptResult(ctx, chatAttemptReportParams{
			UpstreamID:      req.modelTarget.Upstream.ID,
			Phase:           chatAttemptPhaseFallback,
			ModelName:       req.modelTarget.ModelName,
			Provider:        req.modelTarget.Model.Provider,
			Endpoint:        req.modelTarget.Upstream.URL,
			Target:          req.modelTarget.Target,
			StatusCode:      retryWriter.StatusCode(),
			Retryable:       retryable,
			FallbackAttempt: idx + 1,
			Model:           req.modelTarget.Model,
		})
		if !retryable {
			break
		}
	}
	if lastWriter == nil {
		return nil, lastErr
	}
	if lastTarget != nil {
		*req.modelTarget = *lastTarget
		updateChatAttemptRuntime(req.tokenCounter, req.logCapture, req.modelTarget)
	}
	if chatFailureDeferredToAnotherModel(ctx, req.plan, lastWriter) {
		return lastWriter, nil
	}
	if lastWriter.Buffered() {
		SetMetricsModelTarget(SetMetricsModelParams{C: req.c, ModelTarget: req.modelTarget, IsStream: req.chatReq.Stream})
	}
	return lastWriter, lastWriter.ReplayBufferedResponse()
}

// Chat retries send a Chat body even when the incoming request used Responses.
func chatReasoningFallbacks(targets []commonType.UpstreamConfig, supports func(int64, string) bool) []commonType.UpstreamConfig {
	eligible := make([]commonType.UpstreamConfig, 0, len(targets))
	for _, target := range targets {
		if supports(target.ID, string(types.ProtocolChat)) {
			eligible = append(eligible, target)
		}
	}
	return eligible
}

func resolveFailureEventModelID(requestModelID string, model *types.Model) string {
	if trimmed := strings.TrimSpace(requestModelID); trimmed != "" {
		return trimmed
	}
	if model == nil {
		return ""
	}
	return strings.TrimSpace(model.ID)
}

// retryWriterStatusCode safely extracts the status code from a chatRetryResponseWriter.
// Returns 0 if the writer is nil (e.g., when an error occurs before any response is written).
func retryWriterStatusCode(w *chatRetryResponseWriter) int {
	if w != nil {
		return w.statusCode
	}
	return 0
}

// retryWriterTTFTMs safely computes TTFT (Time To First Token) in milliseconds.
// Returns 0 for non-streaming requests, a nil writer, or a zero firstWriteAt.
// A non-streaming response is written in one shot after the upstream finished,
// so its first write measures the whole latency rather than the first token
// and must not be reported as TTFT.
func retryWriterTTFTMs(w *chatRetryResponseWriter, startTime time.Time, stream bool) int64 {
	if !stream || w == nil {
		return 0
	}
	firstWriteAt := w.firstWriteAt
	if firstWriteAt.IsZero() {
		return 0
	}
	return firstWriteAt.Sub(startTime).Milliseconds()
}
