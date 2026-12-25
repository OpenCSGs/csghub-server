package plan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

type testOTelPreflightStarter struct{}

func (testOTelPreflightStarter) StartTrace(ctx context.Context, _, _, _ string) (context.Context, PreflightTracer) {
	traceCtx, span := otel.Tracer(PreflightTracerName).Start(ctx, "aigateway.request.preflight")
	return traceCtx, &testOTelPreflightTracer{span: span}
}

type testOTelPreflightTracer struct {
	span oteltrace.Span
}

func (t *testOTelPreflightTracer) RecordError(error, string)                 { t.span.End() }
func (t *testOTelPreflightTracer) SetTargetModel(string, *types.ModelTarget) {}
func (t *testOTelPreflightTracer) End()                                      { t.span.End() }

type traceNoopQuotaChecker struct{}

func (traceNoopQuotaChecker) CheckTokenPlanQuota(context.Context, commontypes.TokenPlanQuotaReq) error {
	return nil
}

type traceNoopRateLimiter struct{}

func (traceNoopRateLimiter) CheckUserRateLimit(context.Context, *types.RequestMetadata, *types.ModelTarget) error {
	return nil
}

type traceAllowAdmissionChecker struct{}

func (traceAllowAdmissionChecker) CheckAdmission(context.Context, *types.RequestMetadata, *types.ModelTarget) (*types.AdmissionOutcome, error) {
	return &types.AdmissionOutcome{
		Decision: &types.AdmissionDecision{Action: types.AdmissionAdmit},
	}, nil
}

func TestOrchestratorAndPlanner_PreflightSubSpansAttachToPreflightSpan(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	httpCtx, httpSpan := otel.Tracer("test.http").Start(context.Background(), "POST /v1/responses")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(httpCtx)

	model := &types.Model{
		BaseModel:          types.BaseModel{ID: "demo-model", OwnedBy: "openai"},
		NeedSensitiveCheck: true,
	}
	target := &types.ModelTarget{
		Model: model,
		Upstream: commontypes.UpstreamConfig{
			ID:                 1,
			URL:                "http://127.0.0.1:9099/v1/responses",
			IsFullURL:          true,
			Provider:           "openai",
			SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatResponses: ""},
		},
		Target:    "http://127.0.0.1:9099/v1/responses",
		ModelName: "demo-model",
	}

	planner := NewPlanner(PlannerDeps{
		ModelResolver:         &mockModelResolver{target: target},
		BalanceChecker:        &mockBalanceChecker{},
		TokenPlanQuotaChecker: traceNoopQuotaChecker{},
		UserRateLimitChecker:  traceNoopRateLimiter{},
		AdmissionChecker:      traceAllowAdmissionChecker{},
		ContentSafety:         &mockContentSafetyChecker{},
	})

	orch := NewOrchestrator(planner, testOTelPreflightStarter{})
	extractor := &stubExtractor{
		meta: &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "demo-model",
			TenantID:   "tenant-1",
			UserID:     "user-1",
			ParsedBody: &promptTextProvider{text: "hello world"},
		},
	}
	handler := &stubHandler{
		executeOverride: func(pl *types.RequestPlan) {
			execCtx := FinishPreflight(c, "demo-model", pl.ModelTarget)
			// After FinishPreflight, request context values are preserved
			// and the active span is restored to the HTTP root span so Execute spans
			// become siblings of aigateway.request.preflight.
			require.Equal(t, "demo-model", types.RequestModelFromContext(execCtx))
			_, execSpan := otel.Tracer(PreflightTracerName).Start(execCtx, "aigateway.execute.prepare")
			execSpan.End()
		},
	}
	orch.Dispatch(c, extractor, handler)
	httpSpan.End()
	require.True(t, handler.executed)

	spans := exporter.GetSpans()
	byName := make(map[string]tracetest.SpanStub, len(spans))
	for _, sp := range spans {
		byName[sp.Name] = sp
	}

	httpRoot, ok := byName["POST /v1/responses"]
	require.True(t, ok, "missing root http span")
	root, ok := byName["aigateway.request.preflight"]
	require.True(t, ok, "missing root preflight span")
	require.Equal(t, httpRoot.SpanContext.SpanID(), root.Parent.SpanID())

	execPrepare, ok := byName["aigateway.execute.prepare"]
	require.True(t, ok, "missing execute prepare span")
	require.Equal(t, httpRoot.SpanContext.TraceID(), execPrepare.SpanContext.TraceID())
	require.Equal(t, httpRoot.SpanContext.SpanID(), execPrepare.Parent.SpanID(), "execute.prepare must be a sibling of aigateway.request.preflight under the HTTP span")

	expectedStages := []string{
		"aigateway.preflight.extract",
		"aigateway.preflight.upstream_routing_facts",
		"aigateway.preflight.resolve_model",
		"aigateway.preflight.token_plan_quota",
		"aigateway.preflight.balance_check",
		"aigateway.preflight.user_rate_limit",
		"aigateway.preflight.capacity_admission",
		"aigateway.preflight.content_safety",
	}
	for _, stage := range expectedStages {
		sp, exists := byName[stage]
		require.True(t, exists, "missing preflight sub-span %s (got %v)", stage, byName)
		require.Equal(t, root.SpanContext.TraceID(), sp.SpanContext.TraceID(), "sub-span %s trace ID mismatch", stage)
		require.Equal(t, root.SpanContext.SpanID(), sp.Parent.SpanID(), "sub-span %s must be a direct child of aigateway.request.preflight", stage)
	}
}

func TestWithGinStageSpan_PreservesContextValuesAndRestoresParentSpan(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	type testKey struct{}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	parentCtx, parentSpan := otel.Tracer(PreflightTracerName).Start(context.Background(), "aigateway.request.preflight")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(parentCtx)

	err := WithGinStageSpan(c, "extract", func() error {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), testKey{}, "kept"))
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "kept", c.Request.Context().Value(testKey{}))
	require.Equal(t, parentSpan.SpanContext().SpanID(), oteltrace.SpanFromContext(c.Request.Context()).SpanContext().SpanID())
	parentSpan.End()
}

type traceAutoModelSelector struct {
	autoID   string
	decision *types.AutoRouteDecision
}

func (s *traceAutoModelSelector) AutoModelID() string { return s.autoID }

func (s *traceAutoModelSelector) ResolveAutoModel(ctx context.Context, _ types.AutoRouteRequest) (*types.AutoRouteDecision, error) {
	_, sp := otel.Tracer("test.autoroute").Start(ctx, "auto_model.rpc")
	sp.End()
	return s.decision, nil
}

type traceSpanModelResolver struct {
	target *types.ModelTarget
}

func (r *traceSpanModelResolver) ResolveModelTarget(ctx context.Context, _, _ string, _ http.Header, _ ResolveOptions) (*types.ModelTarget, error) {
	_, sp := otel.Tracer("test.resolver").Start(ctx, "aigateway.preflight.pick_upstream")
	sp.End()
	return r.target, nil
}

func TestOrchestratorAndPlanner_RankedAutoRoutingEmitsPreflightStageSpans(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	httpCtx, httpSpan := otel.Tracer("test.http").Start(context.Background(), "POST /v1/responses")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(httpCtx)

	model := &types.Model{
		BaseModel:          types.BaseModel{ID: "ranked-model-1", OwnedBy: "openai"},
		NeedSensitiveCheck: true,
	}
	target := &types.ModelTarget{
		Model: model,
		Upstream: commontypes.UpstreamConfig{
			ID:                 1,
			URL:                "http://127.0.0.1:9099/v1/responses",
			IsFullURL:          true,
			Provider:           "openai",
			SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatResponses: ""},
		},
		Target:    "http://127.0.0.1:9099/v1/responses",
		ModelName: "ranked-model-1",
	}

	planner := NewPlanner(PlannerDeps{
		AutoModelSelector: &traceAutoModelSelector{
			autoID: "auto",
			decision: &types.AutoRouteDecision{
				ModelID: "ranked-model-1",
				RankedCandidates: []types.AutoRouteCandidate{
					{ModelID: "ranked-model-1", Rank: 1},
					{ModelID: "ranked-model-2", Rank: 2},
				},
			},
		},
		ModelResolver:         &traceSpanModelResolver{target: target},
		BalanceChecker:        &mockBalanceChecker{},
		TokenPlanQuotaChecker: traceNoopQuotaChecker{},
		UserRateLimitChecker:  traceNoopRateLimiter{},
		AdmissionChecker:      traceAllowAdmissionChecker{},
		ContentSafety:         &mockContentSafetyChecker{},
	})

	orch := NewOrchestrator(planner, testOTelPreflightStarter{})
	extractor := &stubExtractor{
		meta: &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "auto",
			TenantID:   "tenant-1",
			UserID:     "user-1",
			ParsedBody: &promptTextProvider{text: "hello auto"},
		},
	}
	handler := &stubHandler{
		executeOverride: func(pl *types.RequestPlan) {
			execCtx := FinishPreflight(c, "auto", pl.ModelTarget)
			require.Equal(t, "auto", types.RequestModelFromContext(execCtx))
			require.NotNil(t, types.AutoRouteDecisionFromContext(execCtx))
		},
	}
	orch.Dispatch(c, extractor, handler)
	httpSpan.End()
	require.True(t, handler.executed)

	byName := make(map[string]tracetest.SpanStub)
	counts := make(map[string]int)
	for _, sp := range exporter.GetSpans() {
		byName[sp.Name] = sp
		counts[sp.Name]++
	}

	root, ok := byName["aigateway.request.preflight"]
	require.True(t, ok, "missing root preflight span")

	expectedStages := []string{
		"aigateway.preflight.extract",
		"aigateway.preflight.auto_model",
		"aigateway.preflight.upstream_routing_facts",
		"aigateway.preflight.resolve_model",
		"aigateway.preflight.token_plan_quota",
		"aigateway.preflight.balance_check",
		"aigateway.preflight.user_rate_limit",
		"aigateway.preflight.capacity_admission",
		"aigateway.preflight.content_safety",
	}
	for _, stage := range expectedStages {
		sp, exists := byName[stage]
		require.True(t, exists, "missing preflight sub-span %s (got %v)", stage, counts)
		require.Equal(t, 1, counts[stage], "expected exactly one %s span", stage)
		require.Equal(t, root.SpanContext.TraceID(), sp.SpanContext.TraceID())
		require.Equal(t, root.SpanContext.SpanID(), sp.Parent.SpanID(), "sub-span %s must be a direct child of aigateway.request.preflight", stage)
	}

	// Verify child spans attach to their respective stage spans.
	autoRPC, ok := byName["auto_model.rpc"]
	require.True(t, ok)
	require.Equal(t, byName["aigateway.preflight.auto_model"].SpanContext.SpanID(), autoRPC.Parent.SpanID())

	pickUpstream, ok := byName["aigateway.preflight.pick_upstream"]
	require.True(t, ok)
	require.Equal(t, byName["aigateway.preflight.resolve_model"].SpanContext.SpanID(), pickUpstream.Parent.SpanID())
}
