package handler

import (
	"context"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/common/config"
	"sync/atomic"
)

type gatewayPolicy struct {
	moderation component.Moderation
	sensitive  component.SensitivePolicy
}
type gatewayPolicyKey struct{}
type gatewayPolicyRuntime struct {
	state atomic.Pointer[gatewayPolicy]
	stop  context.CancelFunc
}

var startGatewayPolicy func(*OpenAIHandlerImpl, *config.Config) error

func (h *OpenAIHandlerImpl) policyFor(ctx context.Context) gatewayPolicy {
	if state, ok := ctx.Value(gatewayPolicyKey{}).(*gatewayPolicy); ok {
		return *state
	}
	if state := h.policyRuntime.state.Load(); state != nil {
		return *state
	}
	return gatewayPolicy{h.modComponent, h.sensitivePolicy}
}

// PinPolicy makes the planner, response wrapper and asynchronous checks for a
// request share one policy and its stream/session cache across a reload.
func (h *OpenAIHandlerImpl) PinPolicy(c *gin.Context) {
	if s := h.policyRuntime.state.Load(); s != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), gatewayPolicyKey{}, s))
	}
	c.Next()
}
