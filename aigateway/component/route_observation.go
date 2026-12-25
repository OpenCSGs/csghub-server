package component

import (
	"net/http"

	"opencsg.com/csghub-server/aigateway/httparchive"
)

// RouteCallObservation is inert when feedback is disabled or no rank was used.
type RouteCallObservation struct {
	ArchiveAttempt       httparchive.AttemptMetadata
	modify               func(*http.Response) error
	finish               func(error)
	shareResponsesStream func() func([]byte) map[string]any
}

func (o *RouteCallObservation) Enabled() bool { return o.finish != nil }

func (o *RouteCallObservation) Modify(response *http.Response) error {
	if o.modify != nil {
		return o.modify(response)
	}
	return nil
}
func (o *RouteCallObservation) Finish(err error) {
	if o.finish != nil {
		o.finish(err)
	}
}

// ShareResponsesStream enables reuse of upstream SSE objects by the native
// writer. The returned function transfers ownership of a parsed object, if
// available. Calls occur in the proxy's sequential response copy loop.
func (o *RouteCallObservation) ShareResponsesStream() func([]byte) map[string]any {
	if o.shareResponsesStream == nil {
		return nil
	}
	return o.shareResponsesStream()
}
