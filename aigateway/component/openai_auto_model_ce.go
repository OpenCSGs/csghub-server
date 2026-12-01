//go:build !ee && !saas

package component

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/aigateway/types"
)

func (m *openaiComponentImpl) AutoModelID() string { return "" }

func (m *openaiComponentImpl) ResolveAutoModel(context.Context, types.AutoRouteRequest) (*types.AutoRouteDecision, error) {
	return nil, fmt.Errorf("automatic model routing is not available in CE")
}

func (m *openaiComponentImpl) autoModels(context.Context) []types.Model { return nil }
