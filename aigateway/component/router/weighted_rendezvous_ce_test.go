//go:build !ee && !saas

package router

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestWeightedRendezvousUsesCEFallback(t *testing.T) {
	router := NewSessionRouter()
	upstreams := []commontypes.UpstreamConfig{
		{ID: 1, URL: "http://a", Weight: 1},
		{ID: 2, URL: "http://b", Weight: 100},
	}
	for _, strategy := range []string{RoutingStrategyWeightedRendezvous, "unknown_strategy"} {
		for i := range 100 {
			selected, err := router.PickUpstream("model", fmt.Sprint(i), upstreams, commontypes.RoutingPolicy{Strategy: strategy})
			require.NoError(t, err)
			require.EqualValues(t, 1, selected.ID)
		}
	}
}

func TestDefaultRoutingPolicy(t *testing.T) {
	policy := commontypes.RoutingPolicy{SessionHeader: "X-Session", HashReplicas: 42}
	require.Equal(t, policy, DefaultRoutingPolicy(policy))
	require.Equal(t, commontypes.RoutingPolicy{}, DefaultRoutingPolicy(commontypes.RoutingPolicy{}))
}
