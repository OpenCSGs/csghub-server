package plan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// mockTokenPlanQuotaChecker records the request of the plan-phase quota check
// and returns a canned error.
type mockTokenPlanQuotaChecker struct {
	err        error
	called     bool
	gotNsUUID  string
	gotModelID string
}

func (m *mockTokenPlanQuotaChecker) CheckTokenPlanQuota(_ context.Context, req commontypes.TokenPlanQuotaReq) error {
	m.called = true
	m.gotNsUUID = req.NsUUID
	m.gotModelID = req.ModelID
	return m.err
}

func tokenPlanPlannerDeps(checker TokenPlanQuotaChecker) PlannerDeps {
	return PlannerDeps{
		ModelResolver:         &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/messages", "")},
		BalanceChecker:        &mockBalanceChecker{},
		ContentSafety:         &mockContentSafetyChecker{},
		TokenPlanQuotaChecker: checker,
	}
}

func tokenPlanMeta(tenantID string) *types.RequestMetadata {
	return &types.RequestMetadata{
		Protocol: string(types.ProtocolMessages),
		Task:     "messages",
		UserID:   "user1",
		Model:    "test-model",
		TenantID: tenantID,
	}
}

func TestPlan_TokenPlanQuotaExceeded(t *testing.T) {
	checker := &mockTokenPlanQuotaChecker{
		err: &types.TokenPlanQuotaExceededError{ModelID: "test-model", UsedTokens: 120, QuotaTokens: 100},
	}

	plan, err := NewPlanner(tokenPlanPlannerDeps(checker)).Plan(newTestGinContext(), tokenPlanMeta("ns-123"))

	require.Error(t, err)
	require.NotNil(t, plan)
	assert.Equal(t, types.PlanErrQuotaExceeded, plan.ErrorCode)
	assert.True(t, checker.called)
	assert.Equal(t, "ns-123", checker.gotNsUUID)
	assert.Equal(t, "test-model", checker.gotModelID)
	// The quota gate rejects before balance, so a rejected request is never
	// recorded as balance-checked.
	assert.False(t, plan.BalanceOK)
}

func TestPlan_TokenPlanQuotaInfraFailureIsInternal(t *testing.T) {
	checker := &mockTokenPlanQuotaChecker{err: errors.New("accounting unavailable")}

	plan, err := NewPlanner(tokenPlanPlannerDeps(checker)).Plan(newTestGinContext(), tokenPlanMeta("ns-123"))

	require.Error(t, err)
	require.NotNil(t, plan)
	assert.Equal(t, types.PlanErrInternal, plan.ErrorCode,
		"an accounting outage must not be reported as quota exhaustion")
}

// TestPlan_TokenPlanQuotaUsesResolvedModelID proves the lookup is keyed on the
// model the resolver canonicalized to, not the raw request string: an alias or
// legacy spelling must still enforce the canonical model's allowance.
func TestPlan_TokenPlanQuotaUsesResolvedModelID(t *testing.T) {
	checker := &mockTokenPlanQuotaChecker{}
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	resolver.target.Model.ID = "canonical-model"
	resolver.target.ModelName = "canonical-model"
	deps := PlannerDeps{
		ModelResolver:         resolver,
		BalanceChecker:        &mockBalanceChecker{},
		ContentSafety:         &mockContentSafetyChecker{},
		TokenPlanQuotaChecker: checker,
	}
	meta := tokenPlanMeta("ns-123")
	meta.Model = "legacy-alias"

	plan, err := NewPlanner(deps).Plan(newTestGinContext(), meta)

	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.True(t, checker.called)
	assert.Equal(t, "canonical-model", checker.gotModelID,
		"the quota must be looked up by the resolved model ID, not the raw request string")
}

// TestPlan_TokenPlanQuotaFallsBackToRequestedModelID covers the abnormal case
// where resolution leaves the resolved ID unset: the requested ID still gates
// the request instead of silently skipping the quota.
func TestPlan_TokenPlanQuotaFallsBackToRequestedModelID(t *testing.T) {
	checker := &mockTokenPlanQuotaChecker{}
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	resolver.target.Model.ID = ""
	deps := PlannerDeps{
		ModelResolver:         resolver,
		BalanceChecker:        &mockBalanceChecker{},
		ContentSafety:         &mockContentSafetyChecker{},
		TokenPlanQuotaChecker: checker,
	}
	meta := tokenPlanMeta("ns-123")
	meta.Model = "requested-model"

	_, err := NewPlanner(deps).Plan(newTestGinContext(), meta)

	require.NoError(t, err)
	assert.True(t, checker.called)
	assert.Equal(t, "requested-model", checker.gotModelID)
}

func TestPlan_TokenPlanQuotaSkippedWithoutTenant(t *testing.T) {
	checker := &mockTokenPlanQuotaChecker{err: errors.New("must not be called")}

	plan, err := NewPlanner(tokenPlanPlannerDeps(checker)).Plan(newTestGinContext(), tokenPlanMeta(""))

	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.False(t, checker.called, "a request without a namespace cannot be attributed to a subscription")
	assert.True(t, plan.BalanceOK)
}

type balanceCheckerFunc func(context.Context, string, *types.Model) error

func (f balanceCheckerFunc) CheckBalance(ctx context.Context, tenant string, model *types.Model) error {
	return f(ctx, tenant, model)
}

type tokenPlanQuotaCheckerFunc func(context.Context, commontypes.TokenPlanQuotaReq) error

func (f tokenPlanQuotaCheckerFunc) CheckTokenPlanQuota(ctx context.Context, req commontypes.TokenPlanQuotaReq) error {
	return f(ctx, req)
}

func TestCheckBillingOverlapsChecksAndPreservesPriority(t *testing.T) {
	balanceErr := errors.New("balance unavailable")
	quotaErr := &types.TokenPlanQuotaExceededError{}
	for _, tc := range []struct {
		name    string
		balance error
		quota   error
		want    error
		code    types.PlanErrorCategory
	}{
		{name: "success"},
		{name: "balance fails", balance: balanceErr, want: balanceErr, code: categorizePlanError(balanceErr)},
		{name: "quota fails", quota: quotaErr, want: quotaErr, code: types.PlanErrQuotaExceeded},
		{name: "both fail", balance: balanceErr, quota: quotaErr, want: quotaErr, code: types.PlanErrQuotaExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			balanceStarted, quotaStarted := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			p := &plannerImpl{
				balanceChecker: balanceCheckerFunc(func(ctx context.Context, _ string, _ *types.Model) error {
					close(balanceStarted)
					select {
					case <-quotaStarted:
						return tc.balance
					case <-ctx.Done():
						return ctx.Err()
					}
				}),
				tokenPlanQuotaChecker: tokenPlanQuotaCheckerFunc(func(ctx context.Context, _ commontypes.TokenPlanQuotaReq) error {
					select {
					case <-balanceStarted:
						close(quotaStarted)
						return tc.quota
					case <-ctx.Done():
						return ctx.Err()
					}
				}),
			}
			pl := &types.RequestPlan{ModelTarget: &types.ModelTarget{Model: &types.Model{}}}
			err := p.checkBilling(ctx, pl, &types.RequestMetadata{TenantID: "tenant"})
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, tc.code, pl.ErrorCode)
			require.Equal(t, tc.want == nil, pl.BalanceOK)
		})
	}
}

func TestCheckBillingQuotaFailureCancelsBalanceRead(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	quotaErr := &types.TokenPlanQuotaExceededError{}
	p := &plannerImpl{
		balanceChecker: balanceCheckerFunc(func(ctx context.Context, _ string, _ *types.Model) error {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		}),
		tokenPlanQuotaChecker: tokenPlanQuotaCheckerFunc(func(ctx context.Context, _ commontypes.TokenPlanQuotaReq) error {
			select {
			case <-started:
				return quotaErr
			case <-ctx.Done():
				return ctx.Err()
			}
		}),
	}
	pl := &types.RequestPlan{ModelTarget: &types.ModelTarget{Model: &types.Model{}}}
	require.ErrorIs(t, p.checkBilling(ctx, pl, &types.RequestMetadata{TenantID: "tenant"}), quotaErr)
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("quota failure did not cancel the balance read")
	}
}
