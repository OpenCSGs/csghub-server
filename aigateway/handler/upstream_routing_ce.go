//go:build !ee && !saas

package handler

import (
	"context"

	common "opencsg.com/csghub-server/common/types"
)

func (h *OpenAIHandlerImpl) pickUpstreamForRequest(_ context.Context, input endpointTargetResolveInput, session string, candidates []common.UpstreamConfig) (common.UpstreamConfig, error) {
	return h.sessionRouter.PickUpstream(input.Model.ID, session, candidates, input.Model.RoutingPolicy)
}
