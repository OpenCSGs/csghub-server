package common

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"opencsg.com/csghub-server/common/types"
)

func TestSplitSchedulableNodes(t *testing.T) {
	nodes := []types.Node{
		{Name: "node-1"},
		{Name: "node-2", Unschedulable: true},
		{Name: "node-3", EnableVXPU: true},
	}

	schedulable, excluded := SplitSchedulableNodes(nodes)

	require.Equal(t, []types.Node{{Name: "node-1"}, {Name: "node-3", EnableVXPU: true}}, schedulable)
	require.Equal(t, []string{"node-2"}, excluded)
}

func TestHasUnschedulableNodes(t *testing.T) {
	require.False(t, HasUnschedulableNodes(nil))
	require.False(t, HasUnschedulableNodes([]types.Node{{Name: "node-1"}}))
	require.True(t, HasUnschedulableNodes([]types.Node{{Name: "node-1", Unschedulable: true}}))
}

func TestSchedulableAffinity(t *testing.T) {
	t.Run("no node information leaves the pod unconstrained", func(t *testing.T) {
		affinity, err := SchedulableAffinity(nil)
		require.NoError(t, err)
		require.Nil(t, affinity)
	})

	t.Run("all nodes schedulable needs no constraint", func(t *testing.T) {
		affinity, err := SchedulableAffinity([]types.Node{{Name: "node-1"}, {Name: "node-2"}})
		require.NoError(t, err)
		require.Nil(t, affinity)
	})

	t.Run("all nodes disabled fails closed", func(t *testing.T) {
		affinity, err := SchedulableAffinity([]types.Node{
			{Name: "node-1", Unschedulable: true},
			{Name: "node-2", Unschedulable: true},
		})
		require.ErrorIs(t, err, ErrNoSchedulableNode)
		require.Nil(t, affinity)
	})

	t.Run("disabled nodes are excluded by hostname", func(t *testing.T) {
		affinity, err := SchedulableAffinity([]types.Node{
			{Name: "node-1"},
			{Name: "node-2", Unschedulable: true},
		})
		require.NoError(t, err)
		require.NotNil(t, affinity)
		require.NotNil(t, affinity.RequiredDuringSchedulingIgnoredDuringExecution)
		require.Len(t, affinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms, 1)

		term := affinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0]
		require.Len(t, term.MatchExpressions, 1)
		require.Equal(t, corev1.NodeSelectorRequirement{
			Key:      types.KubernetesNodeName,
			Operator: corev1.NodeSelectorOpNotIn,
			Values:   []string{"node-2"},
		}, term.MatchExpressions[0])
	})
}
