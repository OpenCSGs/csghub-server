//go:build !ee && !saas

package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"opencsg.com/csghub-server/common/config"
)

func TestGetResourcesInCluster(t *testing.T) {
	node1 := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1",
			Labels: map[string]string{
				"nvidia.com/gpu":                 "true",
				"aliyun.accelerator/nvidia_name": "T4",
			},
		},
		Status: v1.NodeStatus{
			Conditions: []v1.NodeCondition{
				{Type: v1.NodeReady, Status: v1.ConditionTrue},
			},
			Capacity: v1.ResourceList{
				v1.ResourceCPU:    resource.MustParse("4"),
				v1.ResourceMemory: resource.MustParse("16Gi"),
				"nvidia.com/gpu":  resource.MustParse("2"),
			},
			Allocatable: v1.ResourceList{
				v1.ResourceCPU:    resource.MustParse("3"),
				v1.ResourceMemory: resource.MustParse("14Gi"),
				"nvidia.com/gpu":  resource.MustParse("2"),
			},
		},
	}

	node2 := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node2",
		},
		Status: v1.NodeStatus{
			Conditions: []v1.NodeCondition{
				{Type: v1.NodeReady, Status: v1.ConditionFalse},
			},
		},
	}

	pod1 := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "pod1",
		},
		Spec: v1.PodSpec{
			NodeName: "node1",
			Containers: []v1.Container{
				{
					Resources: v1.ResourceRequirements{
						Requests: v1.ResourceList{
							v1.ResourceCPU:    resource.MustParse("1"),
							v1.ResourceMemory: resource.MustParse("2Gi"),
							"nvidia.com/gpu":  resource.MustParse("1"),
						},
					},
				},
			},
		},
		Status: v1.PodStatus{
			Phase: v1.PodRunning,
		},
	}

	pod2 := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "pod2",
		},
		Spec: v1.PodSpec{
			NodeName: "node1",
		},
		Status: v1.PodStatus{
			Phase: v1.PodSucceeded,
		},
	}

	clientset := fake.NewClientset(node1, node2, pod1, pod2)

	cluster := &Cluster{
		Client: clientset,
	}

	config := &config.Config{}

	resources, err := cluster.GetResourcesInCluster(context.TODO(), config)
	assert.NoError(t, err)
	assert.Len(t, resources, 2)
	assert.Contains(t, resources, "node1")
	assert.Contains(t, resources, "node2")

	node1Resources := resources["node1"]
	assert.Equal(t, 4.0, node1Resources.TotalCPU)
	assert.Equal(t, 2.0, node1Resources.AvailableCPU)
	assert.InDelta(t, 16.0, node1Resources.TotalMem, 0.1)
	assert.InDelta(t, 12.0, node1Resources.AvailableMem, 0.1)
	assert.Equal(t, int64(2), node1Resources.TotalXPU)
	assert.Equal(t, int64(1), node1Resources.AvailableXPU)
	assert.Equal(t, "T4", node1Resources.XPUModel)
	assert.Equal(t, "nvidia", node1Resources.GPUVendor)
}

func TestGetResourcesInCluster_SkipTerminatingPods(t *testing.T) {
	node1 := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1",
		},
		Status: v1.NodeStatus{
			Conditions: []v1.NodeCondition{
				{Type: v1.NodeReady, Status: v1.ConditionTrue},
			},
			Capacity: v1.ResourceList{
				v1.ResourceCPU:    resource.MustParse("4"),
				v1.ResourceMemory: resource.MustParse("16Gi"),
			},
			Allocatable: v1.ResourceList{
				v1.ResourceCPU:    resource.MustParse("3"),
				v1.ResourceMemory: resource.MustParse("14Gi"),
			},
		},
	}

	runningPod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "pod-running",
		},
		Spec: v1.PodSpec{
			NodeName: "node1",
			Containers: []v1.Container{
				{
					Resources: v1.ResourceRequirements{
						Requests: v1.ResourceList{
							v1.ResourceCPU:    resource.MustParse("1"),
							v1.ResourceMemory: resource.MustParse("2Gi"),
						},
					},
				},
			},
		},
		Status: v1.PodStatus{
			Phase: v1.PodRunning,
		},
	}

	terminatingPod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "pod-terminating",
			DeletionTimestamp: &metav1.Time{
				Time: time.Now(),
			},
		},
		Spec: v1.PodSpec{
			NodeName: "node1",
			Containers: []v1.Container{
				{
					Resources: v1.ResourceRequirements{
						Requests: v1.ResourceList{
							v1.ResourceCPU:    resource.MustParse("1"),
							v1.ResourceMemory: resource.MustParse("2Gi"),
						},
					},
				},
			},
		},
		Status: v1.PodStatus{
			Phase: v1.PodRunning,
		},
	}

	clientset := fake.NewClientset(node1, runningPod, terminatingPod)

	cluster := &Cluster{
		Client: clientset,
	}

	resources, err := cluster.GetResourcesInCluster(context.TODO(), &config.Config{})
	assert.NoError(t, err)
	assert.Len(t, resources, 1)

	node1Resources := resources["node1"]
	// terminating pod requests must not be deducted from available resources:
	// allocatable 3 - running 1 = 2, the terminating 1 is already released
	assert.Equal(t, 2.0, node1Resources.AvailableCPU)
	assert.InDelta(t, 12.0, node1Resources.AvailableMem, 0.1)
}
