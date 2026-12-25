package plan

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

type stubAdmissionReleaser struct {
	released int
	lastPlan *types.RequestPlan
}

func (r *stubAdmissionReleaser) ReleaseAdmission(c *gin.Context, p *types.RequestPlan) {
	r.released++
	r.lastPlan = p
}

func admittedPlan() *types.RequestPlan {
	return &types.RequestPlan{
		Admission: &types.AdmissionDecision{
			Action: types.AdmissionAdmit,
			Lease:  &types.AdmissionLease{ModelID: "m", UpstreamID: 1, Token: "t"},
		},
	}
}

func TestOrchestrator_ReleasesAdmissionLeaseAfterExecute(t *testing.T) {
	releaser := &stubAdmissionReleaser{}
	orch := NewOrchestrator(&stubPlanner{plan: admittedPlan()}, nil, releaser)

	c, _ := gin.CreateTestContext(nil)
	orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, &stubHandler{})

	require.Equal(t, 1, releaser.released)
	require.NotNil(t, releaser.lastPlan)
	require.NotNil(t, releaser.lastPlan.Admission.Lease)
}

func TestOrchestrator_NoReleaseWithoutLease(t *testing.T) {
	releaser := &stubAdmissionReleaser{}
	orch := NewOrchestrator(&stubPlanner{plan: &types.RequestPlan{}}, nil, releaser)

	c, _ := gin.CreateTestContext(nil)
	orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, &stubHandler{})

	require.Zero(t, releaser.released)
}

func TestOrchestrator_ReleasesLeaseAcquiredDuringFallback(t *testing.T) {
	// A plan that left the Plan phase WITHOUT a lease (fail-open or
	// policy-less preferred upstream) may still acquire one during the
	// attempt loop (availability fallback). The safety net must release it:
	// otherwise the renewer would keep the lease alive forever and the
	// concurrency slot would leak.
	releaser := &stubAdmissionReleaser{}
	handler := &stubHandler{}
	orch := NewOrchestrator(&stubPlanner{plan: &types.RequestPlan{}}, nil, releaser)

	handler.executePlan = &types.RequestPlan{} // mutated in place by Execute below
	handler.executeOverride = func(p *types.RequestPlan) {
		p.Admission = &types.AdmissionDecision{
			Action: types.AdmissionAdmit,
			Lease:  &types.AdmissionLease{ModelID: "m", UpstreamID: 2, Token: "fallback"},
		}
	}

	c, _ := gin.CreateTestContext(nil)
	orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, handler)

	require.Equal(t, 1, releaser.released)
	require.NotNil(t, releaser.lastPlan)
	require.NotNil(t, releaser.lastPlan.Admission)
	require.Equal(t, "fallback", releaser.lastPlan.Admission.Lease.Token)
}

func TestOrchestrator_ReleasesAdmissionLeaseOnExecutePanic(t *testing.T) {
	releaser := &stubAdmissionReleaser{}
	handler := &stubHandler{panicInExecute: true}
	orch := NewOrchestrator(&stubPlanner{plan: admittedPlan()}, nil, releaser)

	c, _ := gin.CreateTestContext(nil)
	require.Panics(t, func() {
		orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, handler)
	})

	// The deferred safety net runs during the panic unwind: the lease must
	// be released even though Execute never returned normally.
	require.Equal(t, 1, releaser.released)
	require.NotNil(t, releaser.lastPlan)
	require.NotNil(t, releaser.lastPlan.Admission.Lease)
}

func TestOrchestrator_ReleasesLeaseOnPlanRejection(t *testing.T) {
	releaser := &stubAdmissionReleaser{}
	denied := &types.AdmissionDeniedError{Decision: &types.AdmissionDecision{
		Action: types.AdmissionReject,
		Reason: types.AdmissionReasonRPMExceeded,
	}}
	plan := &types.RequestPlan{ErrorCode: types.PlanErrCapacityExceeded}
	orch := NewOrchestrator(&stubPlanner{plan: plan, err: denied}, nil, releaser)

	c, _ := gin.CreateTestContext(nil)
	orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, &stubHandler{})

	require.Zero(t, releaser.released)

	// When the planner acquired a lease before rejecting (re-selection
	// routing failure), the safety net must still release it.
	orch = NewOrchestrator(&stubPlanner{plan: admittedPlan(), err: errors.New("routing failed")}, nil, releaser)
	orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, &stubHandler{})
	assert.Equal(t, 1, releaser.released)
	require.NotNil(t, releaser.lastPlan.Admission.Lease)
}

func TestOrchestrator_AdmissionLeaseOwnershipAfterExecute(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		cancelled   bool
		transferred bool
	}{
		{name: "success", status: http.StatusOK, transferred: true},
		{name: "upstream error", status: http.StatusBadGateway},
		{name: "client cancellation", status: http.StatusOK, cancelled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			releaser := &stubAdmissionReleaser{}
			p := admittedPlan()
			want := p.Admission.Lease
			var transferred *types.AdmissionLease
			handler := &stubHandler{executeOverride: func(p *types.RequestPlan) {
				transferred = p.TakeSuccessfulAdmissionLease(ctx, tc.status)
				if transferred != nil {
					require.Nil(t, p.TakeSuccessfulAdmissionLease(ctx, tc.status))
				}
			}}
			c, _ := gin.CreateTestContext(nil)
			orch := NewOrchestrator(&stubPlanner{plan: p}, nil, releaser)
			orch.Dispatch(c, &stubExtractor{meta: &types.RequestMetadata{}}, handler)
			if tc.transferred {
				require.Same(t, want, transferred)
				require.Zero(t, releaser.released)
				return
			}
			require.Nil(t, transferred)
			require.Equal(t, 1, releaser.released)
			require.Same(t, want, releaser.lastPlan.Admission.Lease)
		})
	}
}
