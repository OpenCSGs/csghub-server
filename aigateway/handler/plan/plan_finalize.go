package plan

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
)

// finalizePlan runs the post-Plan housekeeping shared by every Plan outcome
// (admitted, rejected, timed out, disconnected): it records the queue wait
// accumulated by the Planner onto the request metrics, and — when an
// admission releaser is configured and the Planner produced a plan —
// returns the admission-lease release safety net for the caller to defer
// (nil when there is nothing to release).
//
// The returned closure reads the lease from the plan at DEFER EXECUTION
// time, not registration time: a lease acquired later (e.g. the
// availability fallback re-acquiring a pinned lease in the attempt loop
// after a fail-open Plan) must be released too, otherwise the renewer would
// keep it alive forever. Execute blocks until the response is fully
// written, so the deferred release runs after the upstream attempt
// finished. A successful protocol handler can take the lease from the plan
// for its usage worker; only leases still owned by the plan are released.
func (o *Orchestrator) finalizePlan(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) func() {
	recordAdmissionQueueMetrics(c, meta)
	if o.admissionReleaser == nil || p == nil {
		return nil
	}
	return func() {
		if p.Admission != nil && p.Admission.Lease != nil {
			o.admissionReleaser.ReleaseAdmission(c, p)
		}
	}
}
