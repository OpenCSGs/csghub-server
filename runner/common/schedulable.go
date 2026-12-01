package common

import (
	"errors"

	corev1 "k8s.io/api/core/v1"
	"opencsg.com/csghub-server/common/types"
)

// ErrNoSchedulableNode is returned when the API server supplied a non-empty
// node list but every node has been disabled for scheduling. Callers must fail
// closed instead of silently scheduling the workload anywhere.
var ErrNoSchedulableNode = errors.New("no schedulable node in cluster")

// SplitSchedulableNodes partitions the requested nodes into the ones that may
// receive a workload and the names an admin disabled for scheduling.
func SplitSchedulableNodes(nodes []types.Node) (schedulable []types.Node, excluded []string) {
	schedulable = make([]types.Node, 0, len(nodes))
	for _, node := range nodes {
		if node.Unschedulable {
			excluded = append(excluded, node.Name)
			continue
		}
		schedulable = append(schedulable, node)
	}
	return schedulable, excluded
}

// HasUnschedulableNodes reports whether any requested node is admin-disabled.
func HasUnschedulableNodes(nodes []types.Node) bool {
	for _, node := range nodes {
		if node.Unschedulable {
			return true
		}
	}
	return false
}

// SchedulableAffinity builds a required node affinity that keeps workloads off
// admin-disabled nodes.
//
// It returns (nil, nil) when no node information was supplied, preserving the
// behavior of callers that intentionally leave the target node unconstrained
// (for example finetune transfer pods or older API servers). When the caller
// supplied nodes but all of them are disabled it returns ErrNoSchedulableNode.
func SchedulableAffinity(nodes []types.Node) (*corev1.NodeAffinity, error) {
	if len(nodes) == 0 {
		return nil, nil
	}

	schedulable, excluded := SplitSchedulableNodes(nodes)
	if len(schedulable) == 0 {
		return nil, ErrNoSchedulableNode
	}
	if len(excluded) == 0 {
		return nil, nil
	}

	return &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						{
							Key:      types.KubernetesNodeName,
							Operator: corev1.NodeSelectorOpNotIn,
							Values:   excluded,
						},
					},
				},
			},
		},
	}, nil
}
