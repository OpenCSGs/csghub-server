package plan

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/handler/protocol"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/common/errorx"
	commonType "opencsg.com/csghub-server/common/types"
)

// --- Mock implementations ---

type mockModelResolver struct {
	target *types.ModelTarget
	err    error
	// resolveCalls counts resolution invocations (re-plan assertions).
	resolveCalls int
}

func (m *mockModelResolver) ResolveModelTarget(ctx context.Context, nsUUID, modelID string, headers http.Header, opts ResolveOptions) (*types.ModelTarget, error) {
	m.resolveCalls++
	return m.target, m.err
}

// resolutionCalls exposes the resolution invocation count.
func (m *mockModelResolver) resolutionCalls() int { return m.resolveCalls }

type mockBalanceChecker struct {
	err error
}

func (m *mockBalanceChecker) CheckBalance(ctx context.Context, nsUUID string, model *types.Model) error {
	return m.err
}

type mockContentSafetyChecker struct {
	called      bool
	isSensitive bool
	message     string
	err         error
}

func (m *mockContentSafetyChecker) Check(ctx context.Context, req ContentSafetyCheckRequest) (bool, string, error) {
	m.called = true
	// Mirror the real adapter: non-token tasks skip safety entirely.
	switch req.Task {
	case "chat", "responses", "messages":
	default:
		return false, "", nil
	}
	return m.isSensitive, m.message, m.err
}

// codedErrStub is a minimal CodedError implementation for categorizePlanError tests.
type codedErrStub struct {
	code string
}

func (e *codedErrStub) Error() string          { return e.code }
func (e *codedErrStub) ModelErrorCode() string { return e.code }

func makeResolvedTarget(targetURL, upstreamProtocol string) *types.ModelTarget {
	return &types.ModelTarget{
		Model: &types.Model{
			BaseModel:         types.BaseModel{ID: "test-model"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		},
		Upstream: commonType.UpstreamConfig{
			URL:      targetURL,
			Provider: "test",
		},
		Target:    targetURL,
		ModelName: "test-model",
	}
}

type promptTextProvider struct {
	text  string
	calls int
}

func (p *promptTextProvider) PromptText() string {
	p.calls++
	return p.text
}

// stubMetricsEnricher records the last SetModelTarget call for assertions.
type stubMetricsEnricher struct {
	called       bool
	requestModel string
	modelID      string
	target       *types.ModelTarget
	isStream     bool
}

func (s *stubMetricsEnricher) SetRequestModel(_ *gin.Context, requestModel string) {
	s.requestModel = requestModel
}

func (s *stubMetricsEnricher) SetModelTarget(c *gin.Context, modelID string, target *types.ModelTarget, isStream bool) {
	s.called = true
	s.modelID = modelID
	s.target = target
	s.isStream = isStream
}

// newTestGinContext creates a minimal gin.Context suitable for calling
// Planner.Plan in unit tests.
func newTestGinContext() *gin.Context {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/", nil)
	return c
}

// --- categorizePlanError tests ---

func TestCategorizePlanError_Nil(t *testing.T) {
	assert.Equal(t, types.PlanErrUnknown, categorizePlanError(nil))
}

func TestCategorizePlanError_ModelNotFound(t *testing.T) {
	err := &codedErrStub{code: "model_not_found"}
	assert.Equal(t, types.PlanErrModelNotFound, categorizePlanError(err))
}

func TestCategorizePlanError_ModelNotRunning(t *testing.T) {
	err := &codedErrStub{code: "model_not_running"}
	assert.Equal(t, types.PlanErrModelNotFound, categorizePlanError(err))
}

func TestCategorizePlanError_ModelUnavailable(t *testing.T) {
	err := &codedErrStub{code: "model_unavailable"}
	assert.Equal(t, types.PlanErrModelUnavailable, categorizePlanError(err))
}

func TestCategorizePlanError_RequiredUpstreamUnavailable(t *testing.T) {
	err := &codedErrStub{code: "required_upstream_unavailable"}
	assert.Equal(t, types.PlanErrModelUnavailable, categorizePlanError(err))
}

func TestCategorizePlanError_InsufficientBalance(t *testing.T) {
	err := errorx.ErrInsufficientBalance
	assert.Equal(t, types.PlanErrInsufficientBalance, categorizePlanError(err))
}

func TestCategorizePlanError_WrappedInsufficientBalance(t *testing.T) {
	err := errors.Join(errorx.ErrInsufficientBalance, errors.New("extra"))
	assert.Equal(t, types.PlanErrInsufficientBalance, categorizePlanError(err))
}

func TestCategorizePlanError_UnknownError(t *testing.T) {
	err := errors.New("some random error")
	assert.Equal(t, types.PlanErrUnknown, categorizePlanError(err))
}

func TestCategorizePlanError_UnknownCodedError(t *testing.T) {
	err := &codedErrStub{code: "some_other_code"}
	assert.Equal(t, types.PlanErrUnknown, categorizePlanError(err))
}

func TestCategorizePlanError_WrappedCodedError(t *testing.T) {
	inner := &codedErrStub{code: "model_not_found"}
	wrapped := errors.Join(inner, errors.New("additional context"))
	assert.Equal(t, types.PlanErrModelNotFound, categorizePlanError(wrapped))
}

// --- Plan orchestration tests ---

func TestPlan_Success_Native(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolMessages),
		Task:       "messages",
		UserID:     "user1",
		Model:      "test-model",
		TenantID:   "ns-123",
		ParsedBody: &promptTextProvider{text: "hello"},
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	require.NotNil(t, plan)

	assert.NotNil(t, plan.ModelTarget)
	assert.Equal(t, "test-model", plan.ModelTarget.ModelName)
	assert.True(t, plan.BalanceOK)
	assert.Nil(t, plan.Safety)
}

func TestPlan_Success_NoPromptText_SkipsSafety(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{isSensitive: true, message: "blocked"},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolMessages),
		Task:       "messages",
		UserID:     "user1",
		Model:      "test-model",
		TenantID:   "ns-123",
		ParsedBody: nil,
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.Nil(t, plan.Safety)
}

func TestPlan_NeedSensitiveCheckFalse_SkipsPromptTextExtraction(t *testing.T) {
	target := makeResolvedTarget("http://upstream/v1/responses", "")
	target.Model.NeedSensitiveCheck = false

	safety := &mockContentSafetyChecker{isSensitive: true, message: "should not be called"}
	promptProvider := &promptTextProvider{text: "large sensitive payload"}

	p := NewPlanner(PlannerDeps{
		ModelResolver:  &mockModelResolver{target: target},
		BalanceChecker: &mockBalanceChecker{},
		ContentSafety:  safety,
	})

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolResponses),
		Task:       "responses",
		UserID:     "user1",
		Model:      "test-model",
		TenantID:   "ns-123",
		ParsedBody: promptProvider,
	}

	pl, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	require.NotNil(t, pl)
	assert.Nil(t, pl.Safety)
	assert.Zero(t, promptProvider.calls, "PromptText() must not be invoked when NeedSensitiveCheck is false")
	assert.False(t, safety.called, "ContentSafety.Check must not be invoked when NeedSensitiveCheck is false")
}

func TestPlan_Sensitive_Flagged(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{isSensitive: true, message: "blocked content"},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolMessages),
		Task:       "messages",
		UserID:     "user1",
		Model:      "test-model",
		TenantID:   "ns-123",
		ParsedBody: &promptTextProvider{text: "sensitive text"},
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	require.NotNil(t, plan)

	assert.Equal(t, types.PlanErrSensitive, plan.ErrorCode)
	require.NotNil(t, plan.Safety)
	assert.True(t, plan.Safety.IsSensitive)
	assert.Equal(t, "blocked content", plan.Safety.Message)
	assert.Equal(t, types.InputSafetyVerdictBlock, plan.InputSafetyVerdict)
}

type mockDetailedContentSafetyChecker struct {
	verdict types.InputSafetyVerdict
	message string
	err     error
}

func (m *mockDetailedContentSafetyChecker) Check(_ context.Context, _ ContentSafetyCheckRequest) (bool, string, error) {
	return m.verdict == types.InputSafetyVerdictBlock, m.message, m.err
}

func (m *mockDetailedContentSafetyChecker) CheckDetailed(_ context.Context, _ ContentSafetyCheckRequest) (types.InputSafetyVerdict, string, error) {
	return m.verdict, m.message, m.err
}

func TestPlan_InputSafetyVerdictPropagation(t *testing.T) {
	cases := []struct {
		name         string
		prompt       string
		checker      ContentSafetyChecker
		wantVerdict  types.InputSafetyVerdict
		wantErr      bool
		wantSafetyOK bool
	}{
		{
			name:        "empty prompt marks not_required",
			prompt:      "",
			checker:     &mockDetailedContentSafetyChecker{verdict: types.InputSafetyVerdictAllow},
			wantVerdict: types.InputSafetyVerdictNotRequired,
		},
		{
			name:        "explicit allow propagates allow",
			prompt:      "hello",
			checker:     &mockDetailedContentSafetyChecker{verdict: types.InputSafetyVerdictAllow},
			wantVerdict: types.InputSafetyVerdictAllow,
		},
		{
			name:        "async pending propagates pending",
			prompt:      "hello",
			checker:     &mockDetailedContentSafetyChecker{verdict: types.InputSafetyVerdictPending},
			wantVerdict: types.InputSafetyVerdictPending,
		},
		{
			name:        "not required from policy propagates not_required",
			prompt:      "hello",
			checker:     &mockDetailedContentSafetyChecker{verdict: types.InputSafetyVerdictNotRequired},
			wantVerdict: types.InputSafetyVerdictNotRequired,
		},
		{
			name:        "sync error propagates unavailable without blocking plan",
			prompt:      "hello",
			checker:     &mockDetailedContentSafetyChecker{verdict: types.InputSafetyVerdictUnavailable, err: errors.New("rpc down")},
			wantVerdict: types.InputSafetyVerdictUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPlanner(PlannerDeps{
				ModelResolver:  &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
				BalanceChecker: &mockBalanceChecker{},
				ContentSafety:  tc.checker,
			})
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolMessages),
				Task:       "messages",
				UserID:     "user1",
				Model:      "test-model",
				TenantID:   "ns-123",
				ParsedBody: &promptTextProvider{text: tc.prompt},
			}
			pl, err := p.Plan(newTestGinContext(), meta)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Nil(t, pl.Safety)
			}
			require.NotNil(t, pl)
			assert.Equal(t, tc.wantVerdict, pl.InputSafetyVerdict)
		})
	}
}

func TestPlan_SafetyCheckError_DoesNotBlock(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{err: errors.New("moderation unavailable")},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolMessages),
		Task:       "messages",
		UserID:     "user1",
		Model:      "test-model",
		TenantID:   "ns-123",
		ParsedBody: &promptTextProvider{text: "hello"},
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.Nil(t, plan.Safety)
	assert.Equal(t, types.InputSafetyVerdictUnavailable, plan.InputSafetyVerdict)
	assert.True(t, plan.BalanceOK)
}

func TestPlan_ModelNotFound(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{err: &codedErrStub{code: "model_not_found"}},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		UserID:   "user1",
		Model:    "unknown",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelNotFound, plan.ErrorCode)
	assert.Nil(t, plan.ModelTarget)
}

func TestPlan_ModelNilResolution(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: nil, err: nil},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		UserID:   "user1",
		Model:    "unknown",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelNotFound, plan.ErrorCode)
}

func TestPlan_ModelUnavailable(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{err: &codedErrStub{code: "model_unavailable"}},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		UserID:   "user1",
		Model:    "test-model",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelUnavailable, plan.ErrorCode)
}

func TestPlan_InsufficientBalance(t *testing.T) {
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:   &mockBalanceChecker{err: errorx.ErrInsufficientBalance},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		UserID:   "user1",
		Model:    "test-model",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	assert.Equal(t, types.PlanErrInsufficientBalance, plan.ErrorCode)
	assert.NotNil(t, plan.ModelTarget)
	assert.False(t, plan.BalanceOK)
}

func TestPlan_Disabled_ReturnsError(t *testing.T) {
	// Responses → Messages has no adapter (AdapterNone), so routing resolves
	// to "disabled".  The Planner should return an error with PlanErrDisabled
	// and NOT check balance/quota/safety.
	target := &types.ModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
		},
		Upstream: commonType.UpstreamConfig{
			URL:      "http://upstream/v1/messages",
			Provider: "test",
		},
		Target:    "http://upstream/v1/messages",
		ModelName: "test-model",
	}

	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: target},
		BalanceChecker:   &mockBalanceChecker{err: errors.New("balance should not be checked")},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolResponses),
		Task:     "responses",
		UserID:   "user1",
		Model:    "test-model",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	assert.Equal(t, types.PlanErrDisabled, plan.ErrorCode)
	// Balance check should not have been called
	assert.False(t, plan.BalanceOK)
}

// TestPlan_ChatFallback_RewritesBackendURL verifies that when the client
// protocol is Chat and the upstream is configured as /responses or /messages,
// the Planner does NOT reject the request.  Instead it resolves to native
// mode and sets BackendURL to the /v1/chat/completions path so the proxy
// forwards to the chat completions endpoint.
func TestPlan_ChatFallback_RewritesBackendURL(t *testing.T) {
	tests := []struct {
		name        string
		upstreamURL string
	}{
		{name: "chat to responses", upstreamURL: "http://upstream/v1/responses"},
		{name: "chat to messages", upstreamURL: "http://upstream/v1/messages"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := &types.ModelTarget{
				Model: &types.Model{
					BaseModel: types.BaseModel{ID: "test-model"},
				},
				Upstream: commonType.UpstreamConfig{
					URL:      tt.upstreamURL,
					Provider: "test",
				},
				Target:    tt.upstreamURL,
				ModelName: "test-model",
			}

			p := NewPlanner(PlannerDeps{
				ModelResolver:    &mockModelResolver{target: target},
				BalanceChecker:   &mockBalanceChecker{},
				ContentSafety:    &mockContentSafetyChecker{},
				AdmissionChecker: nil,
				MetricsEnricher:  nil,
			})

			meta := &types.RequestMetadata{
				Protocol: string(types.ProtocolChat),
				Task:     "chat",
				UserID:   "user1",
				Model:    "test-model",
				TenantID: "ns-123",
			}

			plan, err := p.Plan(newTestGinContext(), meta)
			require.NoError(t, err)
			assert.NotEqual(t, types.PlanErrDisabled, plan.ErrorCode)
			assert.Equal(t, "native", plan.RouteMode)
			assert.Equal(t, "http://upstream/v1/chat/completions", plan.BackendURL)
			assert.True(t, plan.BalanceOK)
		})
	}
}

func TestPlan_BackendURLFallback(t *testing.T) {
	target := makeResolvedTarget("http://upstream/v1/messages", "")
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: target},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		Task:     "messages",
		UserID:   "user1",
		Model:    "test-model",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.NotEmpty(t, plan.BackendURL)
}

func TestPlan_RoutingFieldsPopulated(t *testing.T) {
	target := makeResolvedTarget("http://upstream/v1/chat/completions", "")
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: target},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil, // admissionChecker: nil skips admission in these tests
		MetricsEnricher:  nil,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		Task:     "messages",
		UserID:   "user1",
		Model:    "test-model",
		TenantID: "ns-123",
	}

	plan, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)

	// Messages protocol with a chat upstream → adapter mode
	assert.Equal(t, string(protocol.ModeAdapter), plan.RouteMode)
	assert.NotEmpty(t, plan.AdapterKind)
	assert.NotEmpty(t, plan.UpstreamProtocol)
}

// TestPlan_NonTokenTask_SkipsSafety verifies that non-token
// tasks (e.g. "rerank", "text-to-image") skip the content-safety check,
// since it is only meaningful for token-generating protocols.
// --- MetricsEnricher tests ---

func TestPlan_MetricsEnricher_CalledOnSuccess(t *testing.T) {
	enricher := &stubMetricsEnricher{}
	target := makeResolvedTarget("http://upstream/v1/messages", "")
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{target: target},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil,
		MetricsEnricher:  enricher,
	})

	meta := &types.RequestMetadata{
		Protocol:  string(types.ProtocolMessages),
		Task:      "messages",
		UserID:    "user1",
		Model:     "test-model",
		TenantID:  "ns-123",
		Streaming: true,
	}

	_, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.True(t, enricher.called)
	assert.Equal(t, "test-model", enricher.modelID)
	assert.Equal(t, target, enricher.target)
	assert.True(t, enricher.isStream)
}

// TestPlan_MetricsEnricher_ResponseStreaming covers responses that stream by
// format (speech stream_format="audio") without the protocol stream flag.
func TestPlan_MetricsEnricher_ResponseStreaming(t *testing.T) {
	enricher := &stubMetricsEnricher{}
	target := makeResolvedTarget("http://upstream/v1/messages", "")
	p := NewPlanner(PlannerDeps{
		ModelResolver:   &mockModelResolver{target: target},
		BalanceChecker:  &mockBalanceChecker{},
		ContentSafety:   &mockContentSafetyChecker{},
		MetricsEnricher: enricher,
	})

	meta := &types.RequestMetadata{
		Protocol:          string(types.ProtocolMessages),
		Task:              "messages",
		UserID:            "user1",
		Model:             "test-model",
		TenantID:          "ns-123",
		Streaming:         false,
		ResponseStreaming: true,
	}

	_, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.True(t, enricher.called)
	assert.True(t, enricher.isStream)
}

func TestPlan_MetricsEnricher_CalledOnResolveError(t *testing.T) {
	enricher := &stubMetricsEnricher{}
	p := NewPlanner(PlannerDeps{
		ModelResolver:    &mockModelResolver{err: &codedErrStub{code: "model_not_found"}},
		BalanceChecker:   &mockBalanceChecker{},
		ContentSafety:    &mockContentSafetyChecker{},
		AdmissionChecker: nil,
		MetricsEnricher:  enricher,
	})

	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		UserID:   "user1",
		Model:    "unknown",
		TenantID: "ns-123",
	}

	_, err := p.Plan(newTestGinContext(), meta)
	require.Error(t, err)
	// MetricsEnricher is called before error checking, so it runs even on
	// resolution failure.  The target is nil; the enricher falls back to
	// the requested model ID.
	assert.True(t, enricher.called)
	assert.Equal(t, "unknown", enricher.modelID)
	assert.Nil(t, enricher.target)
}

func TestEdgeProtocolRoutingUsesDeclaredOperation(t *testing.T) {
	const generation = "http://relay.example/edge/nodes/n1/v1/images/generations"
	const edit = "http://relay.example/edge/nodes/n1/v1/images/edits"
	target := &types.ModelTarget{
		Model:  &types.Model{Endpoint: generation},
		Target: generation,
		Upstream: commonType.UpstreamConfig{
			Source: commonType.UpstreamSourceLite, URL: generation,
			SupportedEndpoints: map[commonType.ApiFormat]string{
				commonType.ApiFormatEdgeImageGenerations: generation,
				commonType.ApiFormatEdgeImageEdits:       edit,
			},
		},
	}
	result := &types.RequestPlan{}
	err := applyProtocolRouting(result, &types.RequestMetadata{EdgeFormat: commonType.ApiFormatEdgeImageEdits}, target)
	require.NoError(t, err)
	require.Equal(t, edit, result.BackendURL)
	require.Equal(t, edit, target.Target)
	require.Equal(t, edit, target.Model.Endpoint)

	err = applyProtocolRouting(result, &types.RequestMetadata{EdgeFormat: commonType.ApiFormatChat}, target)
	require.Error(t, err)
	require.Equal(t, types.PlanErrDisabled, result.ErrorCode)
}
