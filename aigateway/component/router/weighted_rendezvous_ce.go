//go:build !ee && !saas

package router

import (
	"sync"

	commontypes "opencsg.com/csghub-server/common/types"
)

type sessionRouterImpl struct {
	rrCounters sync.Map // map[string]*atomic.Uint64
}

// DefaultRoutingPolicy preserves CE's existing routing policy behavior.
func DefaultRoutingPolicy(policy commontypes.RoutingPolicy) commontypes.RoutingPolicy {
	return policy
}

// ValidateRoutingPolicy leaves edition-specific load controls inert in CE.
func ValidateRoutingPolicy(_ commontypes.RoutingPolicy) error { return nil }

func defaultRoutingStrategy(candidateCount int, sessionKey string) string {
	if candidateCount > 1 && sessionKey != "" {
		return RoutingStrategySessionHash
	}
	return RoutingStrategySingle
}

func (r *sessionRouterImpl) pickByWeightedRendezvous(_, _ string, upstreams []commontypes.UpstreamConfig) (commontypes.UpstreamConfig, error) {
	// Preserve CE's existing fallback for strategies it does not implement.
	return upstreams[0], nil
}
