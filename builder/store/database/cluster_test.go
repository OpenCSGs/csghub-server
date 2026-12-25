package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestClusterStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	_, err := store.Add(ctx, "foo", "bar", types.ConnectModeKubeConfig)
	require.Nil(t, err)

	cfg := &database.ClusterInfo{}
	err = db.Core.NewSelect().Model(cfg).Where("cluster_config=?", "foo").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "bar", cfg.Region)

	// already exist, do nothing
	_, err = store.Add(ctx, "foo", "bar2", types.ConnectModeKubeConfig)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(cfg).Where("cluster_config=?", "foo").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "bar", cfg.Region)

	err = db.Core.NewSelect().Model(cfg).Where("cluster_config=?", "foo").Scan(ctx)
	require.Nil(t, err)
	err = store.Update(ctx, database.ClusterInfo{
		ClusterID:     cfg.ClusterID,
		ClusterConfig: "foo",
		Region:        "bar3",
	})
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(cfg).Where("cluster_config=?", "foo").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "bar3", cfg.Region)

	dbCluster := &database.ClusterInfo{}
	err = db.Core.NewSelect().Model(dbCluster).Limit(1).Scan(ctx)
	require.Nil(t, err)
	info, err := store.ByClusterID(ctx, dbCluster.ClusterID)
	require.Nil(t, err)
	require.Equal(t, "bar3", info.Region)

	infos, err := store.List(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, len(infos))
	require.Equal(t, "bar3", infos[0].Region)

}

func TestClusterStore_BatchUpdateStatus(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cls1, err := store.Add(ctx, "foo", "region1", types.ConnectModeKubeConfig)
	require.Nil(t, err)

	cls2, err := store.Add(ctx, "bar", "region2", types.ConnectModeKubeConfig)
	require.Nil(t, err)

	deployStore := database.NewDeployTaskStoreWithDB(db)

	err = deployStore.CreateDeploy(ctx, &database.Deploy{
		ClusterID:  cls1.ClusterID,
		DeployName: "deploy-1",
		SvcName:    "svc-1",
	})
	require.Nil(t, err)

	err = deployStore.CreateDeploy(ctx, &database.Deploy{
		ClusterID:  cls2.ClusterID,
		DeployName: "deploy-2",
		SvcName:    "svc-2",
	})
	require.Nil(t, err)

	workflowStore := database.NewArgoWorkFlowStoreWithDB(db)
	_, err = workflowStore.CreateWorkFlow(ctx, database.ArgoWorkflow{
		ClusterID: cls2.ClusterID,
		TaskId:    "workflow-1",
	})
	require.Nil(t, err)

	statusEvent := []*types.ClusterRes{
		{
			ClusterID: cls1.ClusterID,
			Status:    types.ClusterStatusRunning,
			Resources: []types.NodeResourceInfo{
				{
					Processes: []types.ProcessInfo{
						{
							DeployID:     "deploy-1",
							SvcName:      "svc-1",
							WorkflowName: "",
							ClusterNode:  "node-1",
						},
						{
							DeployID:     "deploy-2",
							SvcName:      "svc-2",
							WorkflowName: "",
							ClusterNode:  "node-1",
						},
					},
				},
				{
					Processes: []types.ProcessInfo{
						{
							DeployID:     "deploy-2",
							SvcName:      "svc-2",
							WorkflowName: "",
							ClusterNode:  "node-2",
						},
					},
				},
			},
		},
		{
			ClusterID: cls2.ClusterID,
			Status:    types.ClusterStatusUnavailable,
			Resources: []types.NodeResourceInfo{
				{
					Processes: []types.ProcessInfo{
						{
							DeployID:     "workflow-1",
							SvcName:      "",
							WorkflowName: "workflow-1",
							ClusterNode:  "node-3",
						},
					},
				},
			},
		},
	}

	err = store.BatchUpdateStatus(ctx, statusEvent, time.Now())
	require.Nil(t, err)

	c1, err := store.ByClusterID(ctx, cls1.ClusterID)
	require.Nil(t, err)
	require.Equal(t, types.ClusterStatusRunning, c1.Status)

	c2, err := store.ByClusterID(ctx, cls2.ClusterID)
	require.Nil(t, err)
	require.Equal(t, types.ClusterStatusRunning, c2.Status)

	deploy1, err := deployStore.GetDeployBySvcName(ctx, "svc-1")
	require.Nil(t, err)
	require.Equal(t, "node-1", deploy1.ClusterNode)

	deploy2, err := deployStore.GetDeployBySvcName(ctx, "svc-2")
	require.Nil(t, err)
	require.Equal(t, "node-1,node-2", deploy2.ClusterNode)

	workflow1, err := workflowStore.FindByTaskID(ctx, "workflow-1")
	require.Nil(t, err)
	require.Equal(t, "node-3", workflow1.ClusterNode)
}

func TestClusterStore_UpdateByClusterID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	// Insert new cluster
	clusterInfo1 := types.ClusterEvent{
		ClusterID: "cluster-1",
		Region:    "region-a",
		Zone:      "zone-a",
	}
	err := store.UpdateByClusterID(ctx, clusterInfo1)
	require.NoError(t, err)

	// Verify insertion
	persistedCluster1, err := store.ByClusterID(ctx, "cluster-1")
	require.NoError(t, err)
	require.Equal(t, "region-a", persistedCluster1.Region)
	require.Equal(t, "zone-a", persistedCluster1.Zone)
	require.True(t, persistedCluster1.Enable)

	// Update existing cluster
	clusterInfo2 := types.ClusterEvent{
		ClusterID: "cluster-1",
		Region:    "region-b",
		Zone:      "zone-b",
	}
	err = store.UpdateByClusterID(ctx, clusterInfo2)
	require.NoError(t, err)

	// Verify update
	persistedCluster2, err := store.ByClusterID(ctx, "cluster-1")
	require.NoError(t, err)
	require.Equal(t, "region-b", persistedCluster2.Region)
	require.Equal(t, "zone-b", persistedCluster2.Zone)
	require.True(t, persistedCluster2.Enable)
}

func TestClusterStore_BatchUpdateStatus_OfflineTimeout(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	// Create a cluster
	cluster, err := store.Add(ctx, "test-config", "test-region", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	// Create a node with "Ready" status
	node := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "test-node",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err)
	require.NotZero(t, node.ID)

	// Manually set the node's updated_at to more than 240 seconds ago
	oldTime := time.Now().Add(-250 * time.Second)
	_, err = db.Core.NewUpdate().Model(&database.ClusterNode{}).
		Set("updated_at = ?", oldTime).
		Where("id = ?", node.ID).
		Exec(ctx)
	require.NoError(t, err)

	// Call BatchUpdateStatus (which should trigger the offline timeout logic)
	// Even with empty status event, the timeout logic should run
	statusEvent := []*types.ClusterRes{
		{
			ClusterID: cluster.ClusterID,
			Status:    types.ClusterStatusRunning,
			Resources: []types.NodeResourceInfo{},
		},
	}
	err = store.BatchUpdateStatus(ctx, statusEvent, time.Now())
	require.NoError(t, err)

	// Verify the node status is updated to "Offline"
	updatedNode, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.Equal(t, string(types.NodeStatusOffline), updatedNode.Status)
}

func TestClusterStore_BatchUpdateStatus_AllNodesOffline(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := store.Add(ctx, "test-config", "test-region", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	_, err = db.Core.NewUpdate().Model(&database.ClusterInfo{}).
		Set("status = ?", types.ClusterStatusRunning).
		Where("cluster_id = ?", cluster.ClusterID).
		Exec(ctx)
	require.NoError(t, err)

	node1 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-1",
		Status:    "Ready",
	}
	node2 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-2",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node1).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(node2).Exec(ctx)
	require.NoError(t, err)

	oldTime := time.Now().Add(-250 * time.Second)
	_, err = db.Core.NewUpdate().Model(&database.ClusterNode{}).
		Set("updated_at = ?", oldTime).
		Where("cluster_id = ?", cluster.ClusterID).
		Exec(ctx)
	require.NoError(t, err)

	statusEvent := []*types.ClusterRes{}
	err = store.BatchUpdateStatus(ctx, statusEvent, time.Now())
	require.NoError(t, err)

	nodes, err := store.FindNodeByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	for _, node := range nodes {
		require.Equal(t, string(types.NodeStatusOffline), node.Status)
	}

	updatedCluster, err := store.ByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Equal(t, types.ClusterStatusUnavailable, updatedCluster.Status)
}

func TestClusterStore_BatchUpdateStatus_PartialNodesOffline(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := store.Add(ctx, "test-config2", "test-region2", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	_, err = db.Core.NewUpdate().Model(&database.ClusterInfo{}).
		Set("status = ?", types.ClusterStatusRunning).
		Where("cluster_id = ?", cluster.ClusterID).
		Exec(ctx)
	require.NoError(t, err)

	node1 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-1",
		Status:    "Ready",
	}
	node2 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-2",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node1).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(node2).Exec(ctx)
	require.NoError(t, err)

	oldTime := time.Now().Add(-250 * time.Second)
	_, err = db.Core.NewUpdate().Model(&database.ClusterNode{}).
		Set("updated_at = ?", oldTime).
		Where("id = ?", node1.ID).
		Exec(ctx)
	require.NoError(t, err)

	cutoffTime := time.Now().Add(-100 * time.Second)
	statusEvent := []*types.ClusterRes{}
	err = store.BatchUpdateStatus(ctx, statusEvent, cutoffTime)
	require.NoError(t, err)

	nodes, err := store.FindNodeByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 2)

	offlineCount := 0
	readyCount := 0
	for _, node := range nodes {
		if node.Status == string(types.NodeStatusOffline) {
			offlineCount++
		} else {
			readyCount++
		}
	}
	require.Equal(t, 1, offlineCount, "Should have exactly 1 offline node")
	require.Equal(t, 1, readyCount, "Should have exactly 1 ready node")

	updatedCluster, err := store.ByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Equal(t, types.ClusterStatusRunning, updatedCluster.Status)
}

func TestClusterStore_ListAllNodes(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	nodes, err := store.ListAllNodes(ctx)
	require.NoError(t, err)
	require.Empty(t, nodes)

	cluster1, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "5360915e-597f-4dd8-8e23-57d14d760c2f", ClusterConfig: "config-1", Region: "region-1", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	cluster2, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "2a9eb0fc-bd21-450a-96a9-08c9c6208118", ClusterConfig: "config-2", Region: "region-2", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	_, err = db.Core.NewUpdate().Model(&database.ClusterInfo{}).Set("status = ?", types.ClusterStatusRunning).Where("cluster_id = ?", cluster1.ClusterID).Exec(ctx)
	require.NoError(t, err)

	_, err = db.Core.NewUpdate().Model(&database.ClusterInfo{}).Set("status = ?", types.ClusterStatusUnavailable).Where("cluster_id = ?", cluster2.ClusterID).Exec(ctx)
	require.NoError(t, err)

	node1 := &database.ClusterNode{
		ClusterID: cluster1.ClusterID,
		Name:      "node-1",
		Status:    "Ready",
		Labels:    map[string]string{"zone": "a"},
		Hardware: types.NodeHardware{
			TotalXPU:  4,
			GPUVendor: "NVIDIA",
			XPUModel:  "A100",
			XPUMem:    "40GB",
		},
	}
	_, err = db.Core.NewInsert().Model(node1).Exec(ctx)
	require.NoError(t, err)

	node2 := &database.ClusterNode{
		ClusterID: cluster1.ClusterID,
		Name:      "node-2",
		Status:    "Ready",
		Labels:    map[string]string{"zone": "b"},
		Hardware: types.NodeHardware{
			TotalXPU:  2,
			GPUVendor: "NVIDIA",
			XPUModel:  "V100",
			XPUMem:    "32GB",
		},
	}
	_, err = db.Core.NewInsert().Model(node2).Exec(ctx)
	require.NoError(t, err)

	node3 := &database.ClusterNode{
		ClusterID: cluster2.ClusterID,
		Name:      "node-3",
		Status:    "NotReady",
		Labels:    map[string]string{"zone": "c"},
		Hardware: types.NodeHardware{
			TotalXPU: 0,
		},
	}
	_, err = db.Core.NewInsert().Model(node3).Exec(ctx)
	require.NoError(t, err)

	nodes, err = store.ListAllNodes(ctx)
	require.NoError(t, err)
	require.Len(t, nodes, 3)

	nodeRegions := make(map[string]string)
	for _, node := range nodes {
		nodeRegions[node.ClusterID] = node.ClusterRegion
	}
	require.Equal(t, "region-1", nodeRegions[cluster1.ClusterID])
	require.Equal(t, "region-2", nodeRegions[cluster2.ClusterID])
}

func TestClusterStore_GetNodeByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	// Test getting non-existent node
	node, err := store.GetNodeByID(ctx, 99999)
	require.NoError(t, err)
	require.Nil(t, node)

	// Create a cluster
	cluster, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "e9fa1c6b-3715-4d8d-9db5-0c5491202b2e", ClusterConfig: "test-config", Region: "test-region", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	// Insert a node
	testNode := &database.ClusterNode{
		ClusterID:   cluster.ClusterID,
		Name:        "test-node",
		Status:      "Ready",
		Labels:      map[string]string{"zone": "a", "env": "test"},
		EnableVXPU:  true,
		ComputeCard: "2 x NVIDIA A100 40GB",
		Hardware: types.NodeHardware{
			TotalCPU:     32,
			AvailableCPU: 28,
			TotalMem:     256,
			AvailableMem: 200,
			XPUModel:     "A100",
			TotalXPU:     2,
			AvailableXPU: 1,
			GPUVendor:    "NVIDIA",
			XPUMem:       "40GB",
		},
	}
	_, err = db.Core.NewInsert().Model(testNode).Exec(ctx)
	require.NoError(t, err)
	require.NotZero(t, testNode.ID)

	// Get node by ID
	node, err = store.GetNodeByID(ctx, testNode.ID)
	require.NoError(t, err)
	require.NotNil(t, node)

	// Verify node data
	require.Equal(t, testNode.ID, node.ID)
	require.Equal(t, testNode.ClusterID, node.ClusterID)
	require.Equal(t, testNode.Name, node.Name)
	require.Equal(t, testNode.Status, node.Status)
	require.Equal(t, testNode.Labels, node.Labels)
	require.Equal(t, testNode.EnableVXPU, node.EnableVXPU)
	require.Equal(t, testNode.ComputeCard, node.ComputeCard)
	require.Equal(t, "test-region", node.ClusterRegion)

	// Verify hardware
	require.Equal(t, testNode.Hardware.TotalCPU, node.Hardware.TotalCPU)
	require.Equal(t, testNode.Hardware.AvailableCPU, node.Hardware.AvailableCPU)
	require.Equal(t, testNode.Hardware.TotalMem, node.Hardware.TotalMem)
	require.Equal(t, testNode.Hardware.AvailableMem, node.Hardware.AvailableMem)
	require.Equal(t, testNode.Hardware.XPUModel, node.Hardware.XPUModel)
	require.Equal(t, testNode.Hardware.TotalXPU, node.Hardware.TotalXPU)
	require.Equal(t, testNode.Hardware.AvailableXPU, node.Hardware.AvailableXPU)
	require.Equal(t, testNode.Hardware.GPUVendor, node.Hardware.GPUVendor)
	require.Equal(t, testNode.Hardware.XPUMem, node.Hardware.XPUMem)
}

func TestClusterStore_UpdateNode(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	node, err := store.UpdateNode(ctx, 99999, true)
	require.NoError(t, err)
	require.Nil(t, node)

	cluster, err := store.Add(ctx, "test-config", "test-region", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	testNode := &database.ClusterNode{
		ClusterID:  cluster.ClusterID,
		Name:       "test-node",
		Status:     "Ready",
		EnableVXPU: false,
		Hardware: types.NodeHardware{
			TotalCPU:     32,
			AvailableCPU: 28,
			TotalMem:     256,
			AvailableMem: 200,
			XPUModel:     "A100",
			TotalXPU:     2,
			AvailableXPU: 1,
			GPUVendor:    "NVIDIA",
			XPUMem:       "40GB",
		},
	}
	_, err = db.Core.NewInsert().Model(testNode).Exec(ctx)
	require.NoError(t, err)
	require.NotZero(t, testNode.ID)

	updatedNode, err := store.UpdateNode(ctx, testNode.ID, true)
	require.NoError(t, err)
	require.NotNil(t, updatedNode)
	require.Equal(t, testNode.ID, updatedNode.ID)
	require.True(t, updatedNode.EnableVXPU)
	require.Equal(t, "test-node", updatedNode.Name)
}

func TestClusterStore_ClusterNodeOperations(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	// 1. Create a cluster
	cluster, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "d37065ff-6480-489b-97f6-5c4af5d63a16", ClusterConfig: "config-1", Region: "region-1", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	// 2. Create a cluster node directly in DB
	node := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-1",
		Status:    "Ready",
		Exclusive: false,
	}
	_, err = db.Core.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err)
	require.NotZero(t, node.ID)

	// 3. Test GetClusterNodeByID
	fetchedNode, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.Equal(t, node.Name, fetchedNode.Name)
	require.Equal(t, node.ClusterID, fetchedNode.ClusterID)
	require.False(t, fetchedNode.Exclusive)

	// 4. Test UpdateNodeExclusive
	err = store.UpdateNodeExclusive(ctx, node.ID, true)
	require.NoError(t, err)

	updatedNode, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.True(t, updatedNode.Exclusive)

	// 5. Test AddNodeOwnership
	ownership := database.ClusterNodeOwnership{
		ClusterNodeID: node.ID,
		ClusterID:     cluster.ClusterID,
		Namespace:     "ns-1",
	}
	err = store.AddNodeOwnership(ctx, ownership)
	require.NoError(t, err)

	// 6. Test GetNodeOwnership
	fetchedOwnership, err := store.GetNodeOwnership(ctx, node.ID)
	require.NoError(t, err)
	require.NotNil(t, fetchedOwnership)
	require.Equal(t, ownership.Namespace, fetchedOwnership.Namespace)
	require.Equal(t, ownership.ClusterNodeID, fetchedOwnership.ClusterNodeID)

	// 7. Test DeleteNodeOwnership
	err = store.DeleteNodeOwnership(ctx, node.ID)
	require.NoError(t, err)

	deletedOwnership, err := store.GetNodeOwnership(ctx, node.ID)
	require.NoError(t, err)
	require.Nil(t, deletedOwnership)
}

func TestClusterStore_DeleteClusterNodeByID_NotLastNode(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "0d4fbd37-192f-4384-b41b-fd42437e1184", ClusterConfig: "config-delete-not-last", Region: "region-1", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	node1 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-1",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node1).Exec(ctx)
	require.NoError(t, err)

	node2 := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-2",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node2).Exec(ctx)
	require.NoError(t, err)

	ownership := database.ClusterNodeOwnership{
		ClusterNodeID: node1.ID,
		ClusterID:     cluster.ClusterID,
		Namespace:     "ns-1",
	}
	err = store.AddNodeOwnership(ctx, ownership)
	require.NoError(t, err)

	sr := &database.SpaceResource{
		Name:      "resource-1",
		Resources: "{}",
		ClusterID: cluster.ClusterID,
	}
	_, err = db.Core.NewInsert().Model(sr).Exec(ctx)
	require.NoError(t, err)

	err = store.DeleteClusterNodeByID(ctx, node1.ID)
	require.NoError(t, err)

	_, err = store.GetClusterNodeByID(ctx, node1.ID)
	require.Error(t, err)

	fetchedOwnership, err := store.GetNodeOwnership(ctx, node1.ID)
	require.NoError(t, err)
	require.Nil(t, fetchedOwnership)

	nodes, err := store.FindNodeByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	require.Equal(t, node2.ID, nodes[0].ID)

	existingCluster, err := store.ByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Equal(t, cluster.ClusterID, existingCluster.ClusterID)

	var remainingSR []database.SpaceResource
	err = db.Core.NewSelect().Model(&remainingSR).Where("cluster_id = ?", cluster.ClusterID).Scan(ctx)
	require.NoError(t, err)
	require.Len(t, remainingSR, 1)
}

func TestClusterStore_DeleteClusterNodeByID_LastNode(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := store.Add(ctx, "config-delete-last", "region-1", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	node := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "node-only",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err)

	ownership := database.ClusterNodeOwnership{
		ClusterNodeID: node.ID,
		ClusterID:     cluster.ClusterID,
		Namespace:     "ns-1",
	}
	err = store.AddNodeOwnership(ctx, ownership)
	require.NoError(t, err)

	sr := &database.SpaceResource{
		Name:      "resource-1",
		Resources: "{}",
		ClusterID: cluster.ClusterID,
	}
	_, err = db.Core.NewInsert().Model(sr).Exec(ctx)
	require.NoError(t, err)

	err = store.DeleteClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)

	_, err = store.GetClusterNodeByID(ctx, node.ID)
	require.Error(t, err)

	fetchedOwnership, err := store.GetNodeOwnership(ctx, node.ID)
	require.NoError(t, err)
	require.Nil(t, fetchedOwnership)

	nodes, err := store.FindNodeByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 0)

	_, err = store.ByClusterID(ctx, cluster.ClusterID)
	require.Error(t, err)

	var remainingSR []database.SpaceResource
	err = db.Core.NewSelect().Model(&remainingSR).Where("cluster_id = ?", cluster.ClusterID).Scan(ctx)
	require.NoError(t, err)
	require.Len(t, remainingSR, 0)
}

func TestClusterStore_DeleteClusterNodeByID_NonExistentNode(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	err := store.DeleteClusterNodeByID(ctx, 99999)
	require.Error(t, err)
}

func TestClusterStore_UpdateNodeSchedulable(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "63a38f20-903e-4382-8bc5-e0cb39e6b1c3", ClusterConfig: "sched-config", Region: "sched-region", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	// Heartbeat-style inserts omit the zero-valued schedulable field so the
	// DB default (true) applies to newly discovered nodes.
	node := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "sched-node",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err)
	require.NotZero(t, node.ID)

	inserted, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.True(t, inserted.Schedulable)

	// Admin disables scheduling on the node.
	updated, err := store.UpdateNodeSchedulable(ctx, node.ID, false)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.False(t, updated.Schedulable)

	fromDB, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.False(t, fromDB.Schedulable)

	// A heartbeat upsert must not resurrect the admin flag.
	err = store.BatchUpdateStatus(ctx, []*types.ClusterRes{
		{
			ClusterID: cluster.ClusterID,
			Status:    types.ClusterStatusRunning,
			Resources: []types.NodeResourceInfo{
				{NodeName: "sched-node", NodeStatus: "Ready"},
			},
		},
	}, time.Now().Add(-time.Hour))
	require.NoError(t, err)

	fromDB, err = store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.False(t, fromDB.Schedulable)
	require.Equal(t, "Ready", fromDB.Status)

	// Admin re-enables scheduling.
	updated, err = store.UpdateNodeSchedulable(ctx, node.ID, true)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.True(t, updated.Schedulable)

	// Regression (P2-3): the admin toggle must not refresh the heartbeat
	// timestamp. Age updated_at beyond the offline cutoff, toggle the flag,
	// and verify the timestamp is untouched and the offline scan still marks
	// the node Offline. If the toggle refreshed updated_at, the node would
	// survive this cutoff and the offline detection would be masked.
	oldTime := time.Now().Add(-250 * time.Second)
	_, err = db.Core.NewUpdate().Model(&database.ClusterNode{}).
		Set("updated_at = ?", oldTime).
		Where("id = ?", node.ID).
		Exec(ctx)
	require.NoError(t, err)

	_, err = store.UpdateNodeSchedulable(ctx, node.ID, false)
	require.NoError(t, err)

	stale, err := store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.WithinDuration(t, oldTime, stale.UpdatedAt, 5*time.Second)

	err = store.BatchUpdateStatus(ctx, []*types.ClusterRes{
		{
			ClusterID: cluster.ClusterID,
			Status:    types.ClusterStatusRunning,
			Resources: []types.NodeResourceInfo{},
		},
	}, time.Now().Add(-60*time.Second))
	require.NoError(t, err)

	stale, err = store.GetClusterNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.Equal(t, string(types.NodeStatusOffline), stale.Status)
	require.False(t, stale.Schedulable)

	// Unknown node returns (nil, nil), mirroring UpdateNode.
	updated, err = store.UpdateNodeSchedulable(ctx, 123456789, false)
	require.NoError(t, err)
	require.Nil(t, updated)
}

func TestClusterStore_FindSchedulableNodesByClusterID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := store.Add(ctx, "sched-filter-config", "sched-filter-region", types.ConnectModeKubeConfig)
	require.NoError(t, err)

	for _, name := range []string{"node-a", "node-b", "node-c"} {
		_, err = db.Core.NewInsert().Model(&database.ClusterNode{
			ClusterID: cluster.ClusterID,
			Name:      name,
			Status:    "Ready",
		}).Exec(ctx)
		require.NoError(t, err)
	}

	// A different valid UUID must not retrieve this cluster's recorded nodes.
	_, err = store.FindSchedulableNodesByClusterID(ctx, "11111111-1111-4111-8111-111111111111")
	require.ErrorContains(t, err, "uuid4 identifier changed")
	nodes, err := store.FindSchedulableNodesByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 3)
	for _, node := range nodes {
		require.Equal(t, cluster.ClusterID, node.ClusterID)
	}

	// Disable one node: the filtered query drops it while the unfiltered
	// query still returns every node.
	target := nodes[1]
	_, err = store.UpdateNodeSchedulable(ctx, target.ID, false)
	require.NoError(t, err)

	nodes, err = store.FindSchedulableNodesByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, nodes, 2)
	for _, n := range nodes {
		require.NotEqual(t, target.Name, n.Name)
	}

	all, err := store.FindNodeByClusterID(ctx, cluster.ClusterID)
	require.NoError(t, err)
	require.Len(t, all, 3)

	// GetClusterResources exposes the flag for the availability gate.
	res, err := store.GetClusterResources(ctx, cluster.ClusterID)
	require.NoError(t, err)
	disabledSeen := 0
	for _, r := range res.Resources {
		if r.NodeName == target.Name {
			require.True(t, r.Unschedulable)
			disabledSeen++
		} else {
			require.False(t, r.Unschedulable)
		}
	}
	require.Equal(t, 1, disabledSeen)
}

// Regression (review P1): the admin scheduling toggle must survive interleaved
// VXPU/exclusive config updates. The former full-model write-backs persisted a
// struct read before the toggle landed — the exclusive path even reads the node
// before the slow LabelNode RPC — so a disable that committed in between was
// silently reverted to schedulable=true. The column-scoped updates must write
// only their own column, and, like UpdateNodeSchedulable, must not refresh
// updated_at (the heartbeat freshness signal).
func TestClusterStore_SchedulableSurvivesInterleavedConfigUpdates(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCluster)

	ctx := context.TODO()

	store := database.NewClusterInfoStoreWithDB(db)

	cluster, err := insertClusterFixture(ctx, db, database.ClusterInfo{ClusterID: "736e4b53-b53b-4f45-9e94-f139358230c6", ClusterConfig: "sched-race-config", Region: "sched-race-region", Mode: types.ConnectModeKubeConfig, Enable: true})
	require.NoError(t, err)

	node := &database.ClusterNode{
		ClusterID: cluster.ClusterID,
		Name:      "race-node",
		Status:    "Ready",
	}
	_, err = db.Core.NewInsert().Model(node).Exec(ctx)
	require.NoError(t, err)
	nodeID := node.ID

	// Age updated_at so any accidental refresh by the config updates is caught.
	oldTime := time.Now().Add(-250 * time.Second)
	_, err = db.Core.NewUpdate().Model(&database.ClusterNode{}).
		Set("updated_at = ?", oldTime).
		Where("id = ?", nodeID).
		Exec(ctx)
	require.NoError(t, err)

	// Simulate a config-update flow that read the node before the toggle lands
	// (e.g. SetClusterNodeAccessMode reads the node, then calls the runner).
	staleNode, err := store.GetClusterNodeByID(ctx, nodeID)
	require.NoError(t, err)
	require.True(t, staleNode.Schedulable)

	// Admin disables scheduling while that flow is in flight.
	_, err = store.UpdateNodeSchedulable(ctx, nodeID, false)
	require.NoError(t, err)

	// The in-flight VXPU toggle commits afterwards: it must write enable_vxpu
	// only and leave the scheduling flag (and updated_at) untouched.
	updated, err := store.UpdateNode(ctx, nodeID, true)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.True(t, updated.EnableVXPU)
	require.False(t, updated.Schedulable)

	fromDB, err := store.GetClusterNodeByID(ctx, nodeID)
	require.NoError(t, err)
	require.True(t, fromDB.EnableVXPU)
	require.False(t, fromDB.Schedulable, "vxpu toggle must not resurrect the scheduling flag")
	require.WithinDuration(t, oldTime, fromDB.UpdatedAt, 5*time.Second)

	// The exclusive toggle commits next: exclusive column only.
	require.NoError(t, store.UpdateNodeExclusive(ctx, nodeID, true))

	fromDB, err = store.GetClusterNodeByID(ctx, nodeID)
	require.NoError(t, err)
	require.True(t, fromDB.Exclusive)
	require.False(t, fromDB.Schedulable, "exclusive toggle must not resurrect the scheduling flag")
	require.WithinDuration(t, oldTime, fromDB.UpdatedAt, 5*time.Second)

	// Disabling exclusive mode keeps the scheduling flag as well.
	require.NoError(t, store.UpdateNodeExclusive(ctx, nodeID, false))

	fromDB, err = store.GetClusterNodeByID(ctx, nodeID)
	require.NoError(t, err)
	require.False(t, fromDB.Exclusive)
	require.False(t, fromDB.Schedulable)
	require.WithinDuration(t, oldTime, fromDB.UpdatedAt, 5*time.Second)
}

func TestClusterNode_ToSchedulingNode(t *testing.T) {
	t.Parallel()
	t.Run("schedulable node", func(t *testing.T) {
		node := database.ClusterNode{
			Name:        "node-1",
			EnableVXPU:  true,
			Schedulable: true,
			Hardware:    types.NodeHardware{},
		}

		got := node.ToSchedulingNode()

		require.Equal(t, types.Node{
			Name:          "node-1",
			EnableVXPU:    true,
			HasXPU:        true,
			Unschedulable: false,
		}, got)
	})

	t.Run("admin disabled node", func(t *testing.T) {
		node := database.ClusterNode{
			Name:        "node-2",
			Schedulable: false,
			Hardware:    types.NodeHardware{},
		}

		got := node.ToSchedulingNode()

		require.Equal(t, types.Node{
			Name:          "node-2",
			Unschedulable: true,
		}, got)
	})
}

// insertClusterFixture writes a fixed cluster for tests of node operations.
func insertClusterFixture(ctx context.Context, db *database.DB, cluster database.ClusterInfo) (*database.ClusterInfo, error) {
	_, err := db.Core.NewInsert().Model(&cluster).Exec(ctx)
	return &cluster, err
}

// sqlFixturesCluster shares exact SQL and columns and decodes only the selected test.
var sqlFixturesCluster = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectClusterInfos_e4c444f":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_config = 'test-config') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))`,
		"insertClusterInfos_6dfd742":          `INSERT INTO "cluster_infos" ("cluster_id", "cluster_config", "storage_class", "region", "zone", "provider", "enable", "status", "endpoint", "network_interface", "mode", "app_endpoint", "resource_status", "vxpu_config", "created_at", "updated_at") VALUES ('{{uuid4}}', 'test-config', '', 'test-region', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING "vxpu_config", "created_at", "updated_at"`,
		"insertClusterNodes_17b69f1":          `INSERT INTO "cluster_nodes" ("id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'node-1', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{"total_cpu":0,"available_cpu":0,"total_mem":0,"available_mem":0,"xpu_model":"","total_xpu":0,"available_xpu":0,"gpu_vendor":"","xpu_capacity_label":"","reserved_xpu":0,"xpu_mem":"","vxpus":null,"total_vxpu":0,"used_vxpu_num":0,"total_vxpu_mem":0,"available_vxpu_mem":0,"xpu_type":"","migs":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "labels", "enable_vxpu", "compute_card", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"`,
		"insertClusterNodes_c303232":          `INSERT INTO "cluster_nodes" ("id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'node-2', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{"total_cpu":0,"available_cpu":0,"total_mem":0,"available_mem":0,"xpu_model":"","total_xpu":0,"available_xpu":0,"gpu_vendor":"","xpu_capacity_label":"","reserved_xpu":0,"xpu_mem":"","vxpus":null,"total_vxpu":0,"used_vxpu_num":0,"total_vxpu_mem":0,"available_vxpu_mem":0,"xpu_type":"","migs":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "labels", "enable_vxpu", "compute_card", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"`,
		"updateClusterNodes_9c3733a":          `UPDATE "cluster_nodes" AS "cluster_node" SET status = 'Offline' WHERE (updated_at < '{{timestamp}}') AND (status != 'Offline')`,
		"updateClusterInfos_4ff1609":          `UPDATE "cluster_infos" AS "cluster_info" SET Status = 'Unavailable', updated_at = now() WHERE (cluster_id IN (SELECT cn.cluster_id FROM cluster_nodes cn GROUP BY cn.cluster_id HAVING COUNT(*) > 0 AND COUNT(*) = SUM(CASE WHEN cn.status = 'Offline' THEN 1 ELSE 0 END))) AND (Status != 'Unavailable')`,
		"selectClusterNodes_33c4b46":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (cluster_id = '{{uuid4}}')`,
		"selectClusterInfos_9efd85a":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_id = '{{uuid4}}')`,
		"updateClusterInfos_7e0c3b3":          `UPDATE "cluster_infos" AS "cluster_info" SET Status = 'Running', resource_status = '', vxpu_config = 'null', updated_at = now() WHERE (cluster_id = '{{uuid4}}')`,
		"selectClusterInfos_4da4053":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_config = 'foo') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))`,
		"selectClusterInfos_b2ea34a":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_config='foo')`,
		"selectClusterNodes_c5e0991":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (id = 14)`,
		"selectClusterNodeOwnerships_5fcdde7": `SELECT "cluster_node_ownership"."id", "cluster_node_ownership"."cluster_node_id", "cluster_node_ownership"."cluster_id", "cluster_node_ownership"."namespace", "cluster_node_ownership"."created_at", "cluster_node_ownership"."updated_at" FROM "cluster_node_ownerships" AS "cluster_node_ownership" WHERE (cluster_node_id = 14)`,
		"selectClusterNodes_fac998a":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (id = 17)`,
		"selectClusterNodes_0d55e49":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (id = 15)`,
		"selectClusterNodes_e4f6548":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (cluster_id = '{{uuid4}}') AND (schedulable = TRUE)`,
		"selectStatement_d98bc72":             `SELECT cn.*, ci.region as cluster_region FROM cluster_nodes as cn JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id WHERE (ci.enable = TRUE) ORDER BY "cn"."cluster_id", "cn"."name"`,
		"selectClusterNodes_f1ecdc9":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (id = 23)`,
		"selectClusterNodes_e34ca3e":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE ("cluster_node"."id" = 23)`,
		"selectClusterInfos_5d5ffca":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_id = 'cluster-1')`,
		"selectClusterNodes_a685cff":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE (id = 18)`,
		"selectClusterNodes_5b85073":          `SELECT "cluster_node"."id", "cluster_node"."cluster_id", "cluster_node"."name", "cluster_node"."status", "cluster_node"."labels", "cluster_node"."enable_vxpu", "cluster_node"."compute_card", "cluster_node"."hardware", "cluster_node"."processes", "cluster_node"."exclusive", "cluster_node"."xpu_type", "cluster_node"."schedulable", "cluster_node"."created_at", "cluster_node"."updated_at" FROM "cluster_nodes" AS "cluster_node" WHERE ("cluster_node"."id" = 18)`,
		"updateClusterInfos_94b8be3":          `UPDATE "cluster_infos" AS "cluster_info" SET Status = 'Running', resource_status = '', vxpu_config = 'null', updated_at = now() WHERE (cluster_id = '63a38f20-903e-4382-8bc5-e0cb39e6b1c3')`,
		"insertClusterInfos_656e9a1":          `INSERT INTO "cluster_infos" ("cluster_id", "cluster_config", "storage_class", "region", "zone", "provider", "enable", "status", "endpoint", "network_interface", "mode", "app_endpoint", "resource_status", "vxpu_config", "created_at", "updated_at") VALUES ('{{uuid4}}', 'foo', '', 'region1', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING "vxpu_config", "created_at", "updated_at"`,
		"selectClusterInfos_7d99b7c":          `SELECT "cluster_info"."cluster_id", "cluster_info"."cluster_config", "cluster_info"."storage_class", "cluster_info"."region", "cluster_info"."zone", "cluster_info"."provider", "cluster_info"."enable", "cluster_info"."status", "cluster_info"."endpoint", "cluster_info"."network_interface", "cluster_info"."mode", "cluster_info"."app_endpoint", "cluster_info"."resource_status", "cluster_info"."vxpu_config", "cluster_info"."created_at", "cluster_info"."updated_at" FROM "cluster_infos" AS "cluster_info" WHERE (cluster_config = 'bar') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))`,
		"insertClusterInfos_52265f0":          `INSERT INTO "cluster_infos" ("cluster_id", "cluster_config", "storage_class", "region", "zone", "provider", "enable", "status", "endpoint", "network_interface", "mode", "app_endpoint", "resource_status", "vxpu_config", "created_at", "updated_at") VALUES ('{{uuid4}}', 'bar', '', 'region2', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING "vxpu_config", "created_at", "updated_at"`,
		"insertDeploys_5353774":               `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-1', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'svc-1', '', '{{uuid4}}', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeploys_7634a30":               `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-2', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'svc-2', '', '{{uuid4}}', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertArgoWorkflows_6f7f7aa":         `INSERT INTO "argo_workflows" AS "argo_workflow" ("id", "username", "user_uuid", "task_name", "task_id", "task_type", "cluster_id", "namespace", "repo_ids", "repo_type", "task_desc", "status", "reason", "image", "datasets", "resource_id", "resource_name", "status_update_at", "submit_time", "start_time", "end_time", "result_url", "download_url", "failures_url", "cluster_node", "queue_name", "dag_tasks", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware") VALUES (DEFAULT, '', '', '', 'workflow-1', '', '{{uuid4}}', '', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING "id", "resource_id", "status_update_at", "submit_time", "start_time", "end_time", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"`,
		"insertClusterNodes_3a3615e":          `INSERT INTO "cluster_nodes" AS "cluster_node" ("id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{"total_cpu":0,"available_cpu":0,"total_mem":0,"available_mem":0,"xpu_model":"","total_xpu":0,"available_xpu":0,"gpu_vendor":"","xpu_capacity_label":"","reserved_xpu":0,"xpu_mem":"","vxpus":null,"total_vxpu":0,"used_vxpu_num":0,"total_vxpu_mem":0,"available_vxpu_mem":0,"xpu_type":"","migs":null}', '[{"pod_name":"","deploy_id":"deploy-1","svc_name":"svc-1","vxpus":null,"workflow_name":"","cluster_node":"node-1"},{"pod_name":"","deploy_id":"deploy-2","svc_name":"svc-2","vxpus":null,"workflow_name":"","cluster_node":"node-1"}]', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (cluster_id, name) DO UPDATE SET status = EXCLUDED.status, labels = EXCLUDED.labels, hardware = EXCLUDED.hardware, processes = EXCLUDED.processes, compute_card = EXCLUDED.compute_card, xpu_type = EXCLUDED.xpu_type, updated_at = now() RETURNING "id", "status", "labels", "enable_vxpu", "compute_card", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"`,
		"insertClusterNodes_2f981f2":          `INSERT INTO "cluster_nodes" AS "cluster_node" ("id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{"total_cpu":0,"available_cpu":0,"total_mem":0,"available_mem":0,"xpu_model":"","total_xpu":0,"available_xpu":0,"gpu_vendor":"","xpu_capacity_label":"","reserved_xpu":0,"xpu_mem":"","vxpus":null,"total_vxpu":0,"used_vxpu_num":0,"total_vxpu_mem":0,"available_vxpu_mem":0,"xpu_type":"","migs":null}', '[{"pod_name":"","deploy_id":"deploy-2","svc_name":"svc-2","vxpus":null,"workflow_name":"","cluster_node":"node-2"}]', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (cluster_id, name) DO UPDATE SET status = EXCLUDED.status, labels = EXCLUDED.labels, hardware = EXCLUDED.hardware, processes = EXCLUDED.processes, compute_card = EXCLUDED.compute_card, xpu_type = EXCLUDED.xpu_type, updated_at = now() RETURNING "id", "status", "labels", "enable_vxpu", "compute_card", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"`,
		"updateDeploys_8008a91":               `UPDATE "deploys" AS "deploy" SET cluster_node = 'node-1' WHERE (svc_name = 'svc-1')`,
		"updateDeploys_4c614a9":               `UPDATE "deploys" AS "deploy" SET cluster_node = 'node-1,node-2' WHERE (svc_name = 'svc-2')`,
		"insertClusterNodes_0792aff":          `INSERT INTO "cluster_nodes" AS "cluster_node" ("id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{"total_cpu":0,"available_cpu":0,"total_mem":0,"available_mem":0,"xpu_model":"","total_xpu":0,"available_xpu":0,"gpu_vendor":"","xpu_capacity_label":"","reserved_xpu":0,"xpu_mem":"","vxpus":null,"total_vxpu":0,"used_vxpu_num":0,"total_vxpu_mem":0,"available_vxpu_mem":0,"xpu_type":"","migs":null}', '[{"pod_name":"","deploy_id":"workflow-1","svc_name":"","vxpus":null,"workflow_name":"workflow-1","cluster_node":"node-3"}]', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (cluster_id, name) DO UPDATE SET status = EXCLUDED.status, labels = EXCLUDED.labels, hardware = EXCLUDED.hardware, processes = EXCLUDED.processes, compute_card = EXCLUDED.compute_card, xpu_type = EXCLUDED.xpu_type, updated_at = now() RETURNING "id", "status", "labels", "enable_vxpu", "compute_card", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"`,
		"updateArgoWorkflows_2943ec3":         `UPDATE "argo_workflows" AS "argo_workflow" SET cluster_node = 'node-3' WHERE (task_id = 'workflow-1') AND "argo_workflow"."deleted_at" IS NULL`,
		"selectDeploys_c544577":               `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'svc-1')`,
		"selectDeploys_57cabd8":               `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'svc-2')`,
		"selectArgoWorkflows_317878f":         `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" WHERE (task_id = 'workflow-1')`,
		"selectUsers_4b8d5e2":                 `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (id = 0) FOR SHARE`,
		"selectNamespaces_23005c1":            `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (namespace_type = 'user') AND (user_id = 0) AND "namespace"."deleted_at" IS NOT NULL)`,
	},
	Columns: map[string][]string{
		"clusterInfosFields_40950d1":  {"cluster_id", "cluster_config", "storage_class", "region", "zone", "provider", "enable", "status", "endpoint", "network_interface", "mode", "app_endpoint", "resource_status", "vxpu_config", "created_at", "updated_at"},
		"clusterNodesFields_fc767c4":  {"id", "labels", "enable_vxpu", "compute_card", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"},
		"clusterNodesFields_648bbb3":  {"id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"},
		"statementFields_5aa88f9":     {"id", "cluster_id", "name", "status", "labels", "enable_vxpu", "compute_card", "hardware", "processes", "exclusive", "created_at", "updated_at", "xpu_type", "schedulable", "cluster_region"},
		"clusterNodesFields_a34627c":  {"id", "enable_vxpu", "compute_card", "processes", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"},
		"deploysFields_37cd377":       {"id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"argoWorkflowsFields_a141dce": {"id", "resource_id", "status_update_at", "submit_time", "start_time", "end_time", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"},
		"clusterNodesFields_a6baba1":  {"id", "status", "labels", "enable_vxpu", "compute_card", "exclusive", "xpu_type", "schedulable", "created_at", "updated_at"},
		"deploysFields_d81a837":       {"id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at"},
		"argoWorkflowsFields_7ad1e1b": {"id", "username", "user_uuid", "task_name", "task_id", "task_type", "cluster_id", "namespace", "repo_ids", "repo_type", "task_desc", "status", "reason", "image", "datasets", "resource_id", "resource_name", "status_update_at", "submit_time", "start_time", "end_time", "result_url", "download_url", "failures_url", "cluster_node", "queue_name", "dag_tasks", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"},
	},
	Tests: map[string]map[string]string{
		"TestClusterStore_BatchUpdateStatus_AllNodesOffline": {
			"default": `[
{"sql_ref":"selectClusterInfos_e4c444f","columns_ref":"clusterInfosFields_40950d1"},
{"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:38:14.001147Z"}]],"sql_ref":"insertClusterInfos_6dfd742","bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET status = 'Running' WHERE (cluster_id = '{{uuid4}}')","affected":1,"bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]},
{"rows":[[5,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:38:14.001147Z"}]],"sql_ref":"insertClusterNodes_17b69f1","columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]},
{"rows":[[6,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:38:14.001147Z"}]],"sql_ref":"insertClusterNodes_c303232","columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET updated_at = '{{timestamp}}' WHERE (cluster_id = '{{uuid4}}')","affected":2,"bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":1}]},
{"tx":"begin"},
{"affected":2,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":1,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"sql_ref":"selectClusterNodes_33c4b46","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [5,"f24e7311-a65c-433a-96c5-b53aeda104ed","node-1","Offline",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:34:04.004128Z"}],
  [6,"f24e7311-a65c-433a-96c5-b53aeda104ed","node-2","Offline",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:34:04.004128Z"}]
],"bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]},
{"rows":[["f24e7311-a65c-433a-96c5-b53aeda104ed","test-config","","test-region","","",true,"Unavailable","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:14.001147Z"},{"time":"2026-11-04T17:38:14.001147Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1","bindings":[{"kind":"uuid4","value":"f24e7311-a65c-433a-96c5-b53aeda104ed","slot":0}]}
]`,
		},
		"TestClusterStore_BatchUpdateStatus_OfflineTimeout": {
			"default": `[
{"sql_ref":"selectClusterInfos_e4c444f","columns_ref":"clusterInfosFields_40950d1"},
{"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:13.961472Z"},{"time":"2026-11-04T17:38:13.961472Z"}]],"sql_ref":"insertClusterInfos_6dfd742","bindings":[{"kind":"uuid4","value":"361cf889-2513-460b-8666-4a159f2a3c2c","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'test-node', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[4,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:13.961472Z"},{"time":"2026-11-04T17:38:13.961472Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"361cf889-2513-460b-8666-4a159f2a3c2c","slot":0}]},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET updated_at = '{{timestamp}}' WHERE (id = 4)","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3","bindings":[{"kind":"uuid4","value":"361cf889-2513-460b-8666-4a159f2a3c2c","slot":0}]},
{"affected":1,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":1,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (id = 4)","rows":[[4,"361cf889-2513-460b-8666-4a159f2a3c2c","test-node","Offline",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:13.961472Z"},{"time":"2026-11-04T17:34:03.964019Z"}]],"columns_ref":"clusterNodesFields_648bbb3"}
]`,
		},
		"TestClusterStore_BatchUpdateStatus_PartialNodesOffline": {
			"default": `[
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_config = 'test-config2') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('{{uuid4}}', 'test-config2', '', 'test-region2', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:38:14.039227Z"}]],"bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET status = 'Running' WHERE (cluster_id = '{{uuid4}}')","affected":1,"bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]},
{"rows":[[7,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:38:14.039227Z"}]],"sql_ref":"insertClusterNodes_17b69f1","columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]},
{"rows":[[8,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:38:14.039227Z"}]],"sql_ref":"insertClusterNodes_c303232","columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET updated_at = '{{timestamp}}' WHERE (id = 7)","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":0,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"sql_ref":"selectClusterNodes_33c4b46","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [7,"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","node-1","Offline",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:34:04.042241Z"}],
  [8,"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","node-2","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:38:14.039227Z"}]
],"bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]},
{"rows":[["f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","test-config2","","test-region2","","",true,"Running","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:14.039227Z"},{"time":"2026-11-04T17:38:14.039227Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1","bindings":[{"kind":"uuid4","value":"f7b462e1-4ae7-4319-b9b2-7c0aea83a01e","slot":0}]}
]`,
		},
		"TestClusterStore_CRUD": {
			"default": `[
{"sql_ref":"selectClusterInfos_4da4053","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('{{uuid4}}', 'foo', '', 'bar', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"bindings":[{"kind":"uuid4","value":"77862980-3961-455c-a072-ae2927fea2fd","slot":0}]},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"sql_ref":"selectClusterInfos_b2ea34a","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"sql_ref":"selectClusterInfos_4da4053","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"sql_ref":"selectClusterInfos_b2ea34a","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"sql_ref":"selectClusterInfos_b2ea34a","columns_ref":"clusterInfosFields_40950d1"},
{"tx":"begin"},
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_config = 'foo')","rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.831925Z"}]],"columns_ref":"clusterInfosFields_40950d1"},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET \"cluster_config\" = 'foo', \"storage_class\" = '', \"region\" = 'bar3', \"zone\" = '', \"provider\" = '', \"enable\" = FALSE, \"status\" = '', \"endpoint\" = '', \"network_interface\" = '', \"mode\" = '', \"app_endpoint\" = '', \"resource_status\" = '', \"vxpu_config\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (\"cluster_info\".\"cluster_id\" = '{{uuid4}}')","affected":1,"bindings":[{"kind":"uuid4","value":"77862980-3961-455c-a072-ae2927fea2fd","slot":1}]},
{"tx":"commit"},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar3","","",false,"","","","","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.835683Z"}]],"sql_ref":"selectClusterInfos_b2ea34a","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" LIMIT 1","rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar3","","",false,"","","","","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.835683Z"}]],"columns_ref":"clusterInfosFields_40950d1"},
{"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","","bar3","","",false,"","","","","","",null,{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.835683Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1","bindings":[{"kind":"uuid4","value":"77862980-3961-455c-a072-ae2927fea2fd","slot":0}]},
{"sql":"SELECT ci.*, COUNT(sr.id) AS space_resource_count FROM cluster_infos AS ci LEFT JOIN space_resources sr ON sr.cluster_id = ci.cluster_id GROUP BY \"ci\".\"cluster_id\" ORDER BY \"ci\".\"region\"","columns":["cluster_id","cluster_config","region","zone","provider","enable","storage_class","network_interface","endpoint","status","mode","created_at","updated_at","app_endpoint","resource_status","vxpu_config","space_resource_count"],"rows":[["77862980-3961-455c-a072-ae2927fea2fd","foo","bar3","","",false,"","","","","",{"time":"2026-11-04T17:38:13.831925Z"},{"time":"2026-11-04T17:38:13.835683Z"},"","",null,0]]}
]`,
		},
		"TestClusterStore_ClusterNodeOperations": {
			"default": `[
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('d37065ff-6480-489b-97f6-5c4af5d63a16', 'config-1', '', 'region-1', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd37065ff-6480-489b-97f6-5c4af5d63a16', 'node-1', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[14,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"rows":[[14,"d37065ff-6480-489b-97f6-5c4af5d63a16","node-1","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]],"sql_ref":"selectClusterNodes_c5e0991","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET exclusive = TRUE WHERE (id = 14)","affected":1},
{"rows":[[14,"d37065ff-6480-489b-97f6-5c4af5d63a16","node-1","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,true,null,true,{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]],"sql_ref":"selectClusterNodes_c5e0991","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"INSERT INTO \"cluster_node_ownerships\" (\"id\", \"cluster_node_id\", \"cluster_id\", \"namespace\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 14, 'd37065ff-6480-489b-97f6-5c4af5d63a16', 'ns-1', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]]},
{"columns":["id","cluster_node_id","cluster_id","namespace","created_at","updated_at"],"rows":[[1,14,"d37065ff-6480-489b-97f6-5c4af5d63a16","ns-1",{"time":"2026-11-04T17:38:14.193113Z"},{"time":"2026-11-04T17:38:14.193113Z"}]],"sql_ref":"selectClusterNodeOwnerships_5fcdde7"},
{"sql":"DELETE FROM \"cluster_node_ownerships\" AS \"cluster_node_ownership\" WHERE (cluster_node_id = 14)","affected":1},
{"columns":["id","cluster_node_id","cluster_id","namespace","created_at","updated_at"],"sql_ref":"selectClusterNodeOwnerships_5fcdde7"}
]`,
		},
		"TestClusterStore_DeleteClusterNodeByID_LastNode": {
			"default": `[
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_config = 'config-delete-last') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('{{uuid4}}', 'config-delete-last', '', 'region-1', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.26479Z"},{"time":"2026-11-04T17:38:14.26479Z"}]],"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'node-only', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[17,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.26479Z"},{"time":"2026-11-04T17:38:14.26479Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"INSERT INTO \"cluster_node_ownerships\" (\"id\", \"cluster_node_id\", \"cluster_id\", \"namespace\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 17, '{{uuid4}}', 'ns-1', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:14.26479Z"},{"time":"2026-11-04T17:38:14.26479Z"}]],"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"INSERT INTO \"space_resources\" (\"id\", \"name\", \"resources\", \"cluster_id\", \"scenarios\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'resource-1', '{}', '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"scenarios\", \"created_at\", \"updated_at\"","columns":["id","scenarios","created_at","updated_at"],"rows":[[5,0,{"time":"2026-11-04T17:38:14.26479Z"},{"time":"2026-11-04T17:38:14.26479Z"}]],"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"tx":"begin"},
{"rows":[[17,"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","node-only","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.26479Z"},{"time":"2026-11-04T17:38:14.26479Z"}]],"sql_ref":"selectClusterNodes_fac998a","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"DELETE FROM \"cluster_node_ownerships\" AS \"cluster_node_ownership\" WHERE (cluster_node_id = 17)","affected":1},
{"sql":"DELETE FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (id = 17)","affected":1},
{"sql":"SELECT count(*) FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (cluster_id = '{{uuid4}}')","columns":["count"],"rows":[[0]],"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"DELETE FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_id = '{{uuid4}}')","affected":1,"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"DELETE FROM \"space_resources\" AS \"space_resource\" WHERE (cluster_id = '{{uuid4}}')","affected":1,"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"tx":"commit"},
{"sql_ref":"selectClusterNodes_fac998a","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"SELECT \"cluster_node_ownership\".\"id\", \"cluster_node_ownership\".\"cluster_node_id\", \"cluster_node_ownership\".\"cluster_id\", \"cluster_node_ownership\".\"namespace\", \"cluster_node_ownership\".\"created_at\", \"cluster_node_ownership\".\"updated_at\" FROM \"cluster_node_ownerships\" AS \"cluster_node_ownership\" WHERE (cluster_node_id = 17)","columns":["id","cluster_node_id","cluster_id","namespace","created_at","updated_at"]},
{"sql_ref":"selectClusterNodes_33c4b46","columns_ref":"clusterNodesFields_648bbb3","bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1","bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]},
{"sql":"SELECT \"space_resource\".\"id\", \"space_resource\".\"name\", \"space_resource\".\"resources\", \"space_resource\".\"cluster_id\", \"space_resource\".\"scenarios\", \"space_resource\".\"created_at\", \"space_resource\".\"updated_at\" FROM \"space_resources\" AS \"space_resource\" WHERE (cluster_id = '{{uuid4}}')","columns":["id","name","resources","cluster_id","scenarios","created_at","updated_at"],"bindings":[{"kind":"uuid4","value":"d4cca02c-fea3-4c75-bc1d-7995c3dc0bf9","slot":0}]}
]`,
		},
		"TestClusterStore_DeleteClusterNodeByID_NonExistentNode": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (id = 99999)","columns_ref":"clusterNodesFields_648bbb3"},
{"tx":"rollback"}
]`,
		},
		"TestClusterStore_DeleteClusterNodeByID_NotLastNode": {
			"default": `[
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('0d4fbd37-192f-4384-b41b-fd42437e1184', 'config-delete-not-last', '', 'region-1', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0d4fbd37-192f-4384-b41b-fd42437e1184', 'node-1', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[15,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0d4fbd37-192f-4384-b41b-fd42437e1184', 'node-2', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[16,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"sql":"INSERT INTO \"cluster_node_ownerships\" (\"id\", \"cluster_node_id\", \"cluster_id\", \"namespace\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 15, '0d4fbd37-192f-4384-b41b-fd42437e1184', 'ns-1', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]]},
{"sql":"INSERT INTO \"space_resources\" (\"id\", \"name\", \"resources\", \"cluster_id\", \"scenarios\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'resource-1', '{}', '0d4fbd37-192f-4384-b41b-fd42437e1184', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"scenarios\", \"created_at\", \"updated_at\"","columns":["id","scenarios","created_at","updated_at"],"rows":[[4,0,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]]},
{"tx":"begin"},
{"rows":[[15,"0d4fbd37-192f-4384-b41b-fd42437e1184","node-1","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]],"sql_ref":"selectClusterNodes_0d55e49","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"DELETE FROM \"cluster_node_ownerships\" AS \"cluster_node_ownership\" WHERE (cluster_node_id = 15)","affected":1},
{"sql":"DELETE FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (id = 15)","affected":1},
{"sql":"SELECT count(*) FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (cluster_id = '0d4fbd37-192f-4384-b41b-fd42437e1184')","columns":["count"],"rows":[[1]]},
{"tx":"commit"},
{"sql_ref":"selectClusterNodes_0d55e49","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"SELECT \"cluster_node_ownership\".\"id\", \"cluster_node_ownership\".\"cluster_node_id\", \"cluster_node_ownership\".\"cluster_id\", \"cluster_node_ownership\".\"namespace\", \"cluster_node_ownership\".\"created_at\", \"cluster_node_ownership\".\"updated_at\" FROM \"cluster_node_ownerships\" AS \"cluster_node_ownership\" WHERE (cluster_node_id = 15)","columns":["id","cluster_node_id","cluster_id","namespace","created_at","updated_at"]},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (cluster_id = '0d4fbd37-192f-4384-b41b-fd42437e1184')","rows":[[16,"0d4fbd37-192f-4384-b41b-fd42437e1184","node-2","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]],"columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_id = '0d4fbd37-192f-4384-b41b-fd42437e1184')","rows":[["0d4fbd37-192f-4384-b41b-fd42437e1184","config-delete-not-last","","region-1","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]],"columns_ref":"clusterInfosFields_40950d1"},
{"sql":"SELECT \"space_resource\".\"id\", \"space_resource\".\"name\", \"space_resource\".\"resources\", \"space_resource\".\"cluster_id\", \"space_resource\".\"scenarios\", \"space_resource\".\"created_at\", \"space_resource\".\"updated_at\" FROM \"space_resources\" AS \"space_resource\" WHERE (cluster_id = '0d4fbd37-192f-4384-b41b-fd42437e1184')","columns":["id","name","resources","cluster_id","scenarios","created_at","updated_at"],"rows":[[4,"resource-1","{}","0d4fbd37-192f-4384-b41b-fd42437e1184",0,{"time":"2026-11-04T17:38:14.227547Z"},{"time":"2026-11-04T17:38:14.227547Z"}]]}
]`,
		},
		"TestClusterStore_FindSchedulableNodesByClusterID": {
			"default": `[
{"sql":"SELECT \"cluster_info\".\"cluster_id\", \"cluster_info\".\"cluster_config\", \"cluster_info\".\"storage_class\", \"cluster_info\".\"region\", \"cluster_info\".\"zone\", \"cluster_info\".\"provider\", \"cluster_info\".\"enable\", \"cluster_info\".\"status\", \"cluster_info\".\"endpoint\", \"cluster_info\".\"network_interface\", \"cluster_info\".\"mode\", \"cluster_info\".\"app_endpoint\", \"cluster_info\".\"resource_status\", \"cluster_info\".\"vxpu_config\", \"cluster_info\".\"created_at\", \"cluster_info\".\"updated_at\" FROM \"cluster_infos\" AS \"cluster_info\" WHERE (cluster_config = 'sched-filter-config') AND ((mode = 'kubeconfig' OR mode IS NULL OR mode = ''))","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('{{uuid4}}', 'sched-filter-config', '', 'sched-filter-region', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'node-a', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[20,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'node-b', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[21,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'node-c', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[22,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql_ref":"selectClusterNodes_e4f6548","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [20,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-a","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [21,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-b","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [22,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-c","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]
],"bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (\"cluster_node\".\"id\" = 21)","rows":[[21,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-b","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET schedulable = FALSE WHERE (id = 21)","affected":1},
{"sql_ref":"selectClusterNodes_e4f6548","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [20,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-a","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [22,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-c","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]
],"bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql_ref":"selectClusterNodes_33c4b46","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [20,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-a","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [21,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-b","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [22,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-c","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]
],"bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"rows":[["aee15b0d-747e-4aac-b8d0-2da2ae1828c7","sched-filter-config","","sched-filter-region","","",true,"","","","kubeconfig","","",null,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1","bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]},
{"sql_ref":"selectClusterNodes_33c4b46","columns_ref":"clusterNodesFields_648bbb3","rows":[
  [20,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-a","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [21,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-b","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}],
  [22,"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","node-c","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.371667Z"},{"time":"2026-11-04T17:38:14.371667Z"}]
],"bindings":[{"kind":"uuid4","value":"aee15b0d-747e-4aac-b8d0-2da2ae1828c7","slot":0}]}
]`,
		},
		"TestClusterStore_GetNodeByID": {
			"default": `[
{"sql":"SELECT cn.*, ci.region as cluster_region FROM cluster_nodes as cn JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id WHERE (cn.id = 99999)","columns_ref":"statementFields_5aa88f9"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('e9fa1c6b-3715-4d8d-9db5-0c5491202b2e', 'test-config', '', 'test-region', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.120861Z"},{"time":"2026-11-04T17:38:14.120861Z"}]]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'e9fa1c6b-3715-4d8d-9db5-0c5491202b2e', 'test-node', 'Ready', '{\"env\":\"test\",\"zone\":\"a\"}', TRUE, '2 x NVIDIA A100 40GB', '{\"total_cpu\":32,\"available_cpu\":28,\"total_mem\":256,\"available_mem\":200,\"xpu_model\":\"A100\",\"total_xpu\":2,\"available_xpu\":1,\"gpu_vendor\":\"NVIDIA\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"40GB\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","columns":["id","processes","exclusive","xpu_type","schedulable","created_at","updated_at"],"rows":[[12,null,false,null,true,{"time":"2026-11-04T17:38:14.120861Z"},{"time":"2026-11-04T17:38:14.120861Z"}]]},
{"sql":"SELECT cn.*, ci.region as cluster_region FROM cluster_nodes as cn JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id WHERE (cn.id = 12)","rows":[[12,"e9fa1c6b-3715-4d8d-9db5-0c5491202b2e","test-node","Ready",{"text":"{\"env\": \"test\", \"zone\": \"a\"}"},true,"2 x NVIDIA A100 40GB",{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"40GB\", \"xpu_type\": \"\", \"total_cpu\": 32, \"total_mem\": 256, \"total_xpu\": 2, \"xpu_model\": \"A100\", \"gpu_vendor\": \"NVIDIA\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 28, \"available_mem\": 200, \"available_xpu\": 1, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,{"time":"2026-11-04T17:38:14.120861Z"},{"time":"2026-11-04T17:38:14.120861Z"},null,true,"test-region"]],"columns_ref":"statementFields_5aa88f9"}
]`,
		},
		"TestClusterStore_ListAllNodes": {
			"default": `[
{"sql_ref":"selectStatement_d98bc72","columns_ref":"statementFields_5aa88f9"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('5360915e-597f-4dd8-8e23-57d14d760c2f', 'config-1', '', 'region-1', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"}]]},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('2a9eb0fc-bd21-450a-96a9-08c9c6208118', 'config-2', '', 'region-2', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"}]]},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET status = 'Running' WHERE (cluster_id = '5360915e-597f-4dd8-8e23-57d14d760c2f')","affected":1},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET status = 'Unavailable' WHERE (cluster_id = '2a9eb0fc-bd21-450a-96a9-08c9c6208118')","affected":1},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '5360915e-597f-4dd8-8e23-57d14d760c2f', 'node-1', 'Ready', '{\"zone\":\"a\"}', DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"A100\",\"total_xpu\":4,\"available_xpu\":0,\"gpu_vendor\":\"NVIDIA\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"40GB\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[9,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"}]],"columns_ref":"clusterNodesFields_a34627c"},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '5360915e-597f-4dd8-8e23-57d14d760c2f', 'node-2', 'Ready', '{\"zone\":\"b\"}', DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"V100\",\"total_xpu\":2,\"available_xpu\":0,\"gpu_vendor\":\"NVIDIA\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"32GB\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[10,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"}]],"columns_ref":"clusterNodesFields_a34627c"},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2a9eb0fc-bd21-450a-96a9-08c9c6208118', 'node-3', 'NotReady', '{\"zone\":\"c\"}', DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[11,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"}]],"columns_ref":"clusterNodesFields_a34627c"},
{"sql_ref":"selectStatement_d98bc72","columns_ref":"statementFields_5aa88f9","rows":[
  [11,"2a9eb0fc-bd21-450a-96a9-08c9c6208118","node-3","NotReady",{"text":"{\"zone\": \"c\"}"},false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"},null,true,"region-2"],
  [9,"5360915e-597f-4dd8-8e23-57d14d760c2f","node-1","Ready",{"text":"{\"zone\": \"a\"}"},false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"40GB\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 4, \"xpu_model\": \"A100\", \"gpu_vendor\": \"NVIDIA\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"},null,true,"region-1"],
  [10,"5360915e-597f-4dd8-8e23-57d14d760c2f","node-2","Ready",{"text":"{\"zone\": \"b\"}"},false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"32GB\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 2, \"xpu_model\": \"V100\", \"gpu_vendor\": \"NVIDIA\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,{"time":"2026-11-04T17:38:14.080234Z"},{"time":"2026-11-04T17:38:14.080234Z"},null,true,"region-1"]
]}
]`,
		},
		"TestClusterStore_SchedulableSurvivesInterleavedConfigUpdates": {
			"default": `[
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('736e4b53-b53b-4f45-9e94-f139358230c6', 'sched-race-config', '', 'sched-race-region', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"clock_offset_us":34044},{"clock_offset_us":34044}]]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '736e4b53-b53b-4f45-9e94-f139358230c6', 'race-node', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[23,null,false,null,null,false,null,true,{"clock_offset_us":34044},{"clock_offset_us":34044}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET updated_at = '{{timestamp}}' WHERE (id = 23)","affected":1},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_f1ecdc9","columns_ref":"clusterNodesFields_648bbb3"},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_e34ca3e","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET schedulable = FALSE WHERE (id = 23)","affected":1},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_e34ca3e","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET enable_vxpu = TRUE WHERE (id = 23)","affected":1},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,true,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_f1ecdc9","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET exclusive = TRUE WHERE (id = 23)","affected":1},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,true,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,true,null,false,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_f1ecdc9","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET exclusive = FALSE WHERE (id = 23)","affected":1},
{"rows":[[23,"736e4b53-b53b-4f45-9e94-f139358230c6","race-node","Ready",null,true,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":34044},{"clock_offset_us":-249963629}]],"sql_ref":"selectClusterNodes_f1ecdc9","columns_ref":"clusterNodesFields_648bbb3"}
]`,
		},
		"TestClusterStore_UpdateByClusterID": {
			"default": `[
{"tx":"begin"},
{"sql_ref":"selectClusterInfos_5d5ffca","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('cluster-1', '', '', 'region-a', 'zone-a', '', TRUE, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:13.925267Z"},{"time":"2026-11-04T17:38:13.925267Z"}]]},
{"tx":"commit"},
{"rows":[["cluster-1","","","region-a","zone-a","",true,"","","","","","",null,{"time":"2026-11-04T17:38:13.925267Z"},{"time":"2026-11-04T17:38:13.925267Z"}]],"sql_ref":"selectClusterInfos_5d5ffca","columns_ref":"clusterInfosFields_40950d1"},
{"tx":"begin"},
{"rows":[["cluster-1","","","region-a","zone-a","",true,"","","","","","",null,{"time":"2026-11-04T17:38:13.925267Z"},{"time":"2026-11-04T17:38:13.925267Z"}]],"sql_ref":"selectClusterInfos_5d5ffca","columns_ref":"clusterInfosFields_40950d1"},
{"sql":"UPDATE \"cluster_infos\" AS \"cluster_info\" SET \"cluster_config\" = '', \"storage_class\" = '', \"region\" = 'region-b', \"zone\" = 'zone-b', \"provider\" = '', \"enable\" = TRUE, \"status\" = '', \"endpoint\" = '', \"network_interface\" = '', \"mode\" = '', \"app_endpoint\" = '', \"resource_status\" = '', \"vxpu_config\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (\"cluster_info\".\"cluster_id\" = 'cluster-1')","affected":1},
{"tx":"commit"},
{"rows":[["cluster-1","","","region-b","zone-b","",true,"","","","","","",null,{"time":"2026-11-04T17:38:13.925267Z"},{"time":"2026-11-04T17:38:13.928232Z"}]],"sql_ref":"selectClusterInfos_5d5ffca","columns_ref":"clusterInfosFields_40950d1"}
]`,
		},
		"TestClusterStore_UpdateNode": {
			"default": `[
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (\"cluster_node\".\"id\" = 99999)","columns_ref":"clusterNodesFields_648bbb3"},
{"sql_ref":"selectClusterInfos_e4c444f","columns_ref":"clusterInfosFields_40950d1"},
{"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:14.155646Z"},{"time":"2026-11-04T17:38:14.155646Z"}]],"sql_ref":"insertClusterInfos_6dfd742","bindings":[{"kind":"uuid4","value":"0bb19b75-7148-4cca-a57f-d7c17393342f","slot":0}]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'test-node', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":32,\"available_cpu\":28,\"total_mem\":256,\"available_mem\":200,\"xpu_model\":\"A100\",\"total_xpu\":2,\"available_xpu\":1,\"gpu_vendor\":\"NVIDIA\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"40GB\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[13,null,false,null,null,false,null,true,{"time":"2026-11-04T17:38:14.155646Z"},{"time":"2026-11-04T17:38:14.155646Z"}]],"columns_ref":"clusterNodesFields_fc767c4","bindings":[{"kind":"uuid4","value":"0bb19b75-7148-4cca-a57f-d7c17393342f","slot":0}]},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (\"cluster_node\".\"id\" = 13)","rows":[[13,"0bb19b75-7148-4cca-a57f-d7c17393342f","test-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"40GB\", \"xpu_type\": \"\", \"total_cpu\": 32, \"total_mem\": 256, \"total_xpu\": 2, \"xpu_model\": \"A100\", \"gpu_vendor\": \"NVIDIA\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 28, \"available_mem\": 200, \"available_xpu\": 1, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"time":"2026-11-04T17:38:14.155646Z"},{"time":"2026-11-04T17:38:14.155646Z"}]],"columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET enable_vxpu = TRUE WHERE (id = 13)","affected":1}
]`,
		},
		"TestClusterStore_UpdateNodeSchedulable": {
			"default": `[
{"sql":"INSERT INTO \"cluster_infos\" (\"cluster_id\", \"cluster_config\", \"storage_class\", \"region\", \"zone\", \"provider\", \"enable\", \"status\", \"endpoint\", \"network_interface\", \"mode\", \"app_endpoint\", \"resource_status\", \"vxpu_config\", \"created_at\", \"updated_at\") VALUES ('63a38f20-903e-4382-8bc5-e0cb39e6b1c3', 'sched-config', '', 'sched-region', '', '', TRUE, '', '', '', 'kubeconfig', '', '', DEFAULT, DEFAULT, DEFAULT) RETURNING \"vxpu_config\", \"created_at\", \"updated_at\"","columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"clock_offset_us":29109},{"clock_offset_us":29109}]]},
{"sql":"INSERT INTO \"cluster_nodes\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '63a38f20-903e-4382-8bc5-e0cb39e6b1c3', 'sched-node', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[18,null,false,null,null,false,null,true,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"sql_ref":"selectClusterNodes_a685cff","columns_ref":"clusterNodesFields_648bbb3"},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"sql_ref":"selectClusterNodes_5b85073","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET schedulable = FALSE WHERE (id = 18)","affected":1},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"sql_ref":"selectClusterNodes_a685cff","columns_ref":"clusterNodesFields_648bbb3"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateClusterInfos_94b8be3"},
{"sql":"INSERT INTO \"cluster_nodes\" AS \"cluster_node\" (\"id\", \"cluster_id\", \"name\", \"status\", \"labels\", \"enable_vxpu\", \"compute_card\", \"hardware\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '63a38f20-903e-4382-8bc5-e0cb39e6b1c3', 'sched-node', 'Ready', DEFAULT, DEFAULT, DEFAULT, '{\"total_cpu\":0,\"available_cpu\":0,\"total_mem\":0,\"available_mem\":0,\"xpu_model\":\"\",\"total_xpu\":0,\"available_xpu\":0,\"gpu_vendor\":\"\",\"xpu_capacity_label\":\"\",\"reserved_xpu\":0,\"xpu_mem\":\"\",\"vxpus\":null,\"total_vxpu\":0,\"used_vxpu_num\":0,\"total_vxpu_mem\":0,\"available_vxpu_mem\":0,\"xpu_type\":\"\",\"migs\":null}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (cluster_id, name) DO UPDATE SET status = EXCLUDED.status, labels = EXCLUDED.labels, hardware = EXCLUDED.hardware, processes = EXCLUDED.processes, compute_card = EXCLUDED.compute_card, xpu_type = EXCLUDED.xpu_type, updated_at = now() RETURNING \"id\", \"labels\", \"enable_vxpu\", \"compute_card\", \"processes\", \"exclusive\", \"xpu_type\", \"schedulable\", \"created_at\", \"updated_at\"","rows":[[18,null,false,null,null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"columns_ref":"clusterNodesFields_fc767c4"},
{"affected":0,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":0,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"sql_ref":"selectClusterNodes_a685cff","columns_ref":"clusterNodesFields_648bbb3"},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":29109}]],"sql_ref":"selectClusterNodes_5b85073","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET schedulable = TRUE WHERE (id = 18)","affected":1},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET updated_at = '{{timestamp}}' WHERE (id = 18)","affected":1},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,true,{"clock_offset_us":29109},{"clock_offset_us":-249965199}]],"sql_ref":"selectClusterNodes_5b85073","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"UPDATE \"cluster_nodes\" AS \"cluster_node\" SET schedulable = FALSE WHERE (id = 18)","affected":1},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Ready",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":-249965199}]],"sql_ref":"selectClusterNodes_a685cff","columns_ref":"clusterNodesFields_648bbb3"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateClusterInfos_94b8be3"},
{"affected":1,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":1,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"rows":[[18,"63a38f20-903e-4382-8bc5-e0cb39e6b1c3","sched-node","Offline",null,false,null,{"text":"{\"migs\": null, \"vxpus\": null, \"xpu_mem\": \"\", \"xpu_type\": \"\", \"total_cpu\": 0, \"total_mem\": 0, \"total_xpu\": 0, \"xpu_model\": \"\", \"gpu_vendor\": \"\", \"total_vxpu\": 0, \"reserved_xpu\": 0, \"available_cpu\": 0, \"available_mem\": 0, \"available_xpu\": 0, \"used_vxpu_num\": 0, \"total_vxpu_mem\": 0, \"available_vxpu_mem\": 0, \"xpu_capacity_label\": \"\"}"},null,false,null,false,{"clock_offset_us":29109},{"clock_offset_us":-249965199}]],"sql_ref":"selectClusterNodes_a685cff","columns_ref":"clusterNodesFields_648bbb3"},
{"sql":"SELECT \"cluster_node\".\"id\", \"cluster_node\".\"cluster_id\", \"cluster_node\".\"name\", \"cluster_node\".\"status\", \"cluster_node\".\"labels\", \"cluster_node\".\"enable_vxpu\", \"cluster_node\".\"compute_card\", \"cluster_node\".\"hardware\", \"cluster_node\".\"processes\", \"cluster_node\".\"exclusive\", \"cluster_node\".\"xpu_type\", \"cluster_node\".\"schedulable\", \"cluster_node\".\"created_at\", \"cluster_node\".\"updated_at\" FROM \"cluster_nodes\" AS \"cluster_node\" WHERE (\"cluster_node\".\"id\" = 123456789)","columns_ref":"clusterNodesFields_648bbb3"}
]`,
		},
		"TestClusterStore_BatchUpdateStatus": {
			"default": `[
{"sql_ref":"selectClusterInfos_4da4053","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertClusterInfos_656e9a1"},
{"sql_ref":"selectClusterInfos_7d99b7c","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertClusterInfos_52265f0"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"rows":[[11,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertDeploys_5353774","columns_ref":"deploysFields_37cd377"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"rows":[[12,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertDeploys_7634a30","columns_ref":"deploysFields_37cd377"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"rows":[[6,null,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},null,null,null,null,null,null,null]],"sql_ref":"insertArgoWorkflows_6f7f7aa","columns_ref":"argoWorkflowsFields_a141dce"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertClusterNodes_3a3615e","columns_ref":"clusterNodesFields_a6baba1"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertClusterNodes_2f981f2","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_8008a91"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_4c614a9"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"rows":[[3,null,null,false,null,false,null,true,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"insertClusterNodes_0792aff","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"sql_ref":"updateArgoWorkflows_2943ec3"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.571822+00:00"}],"affected":0,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":0,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"bindings":[{"kind":"uuid4","value":"da419865-f4c8-4020-91b2-912f28435ef6"}],"rows":[["da419865-f4c8-4020-91b2-912f28435ef6","foo","","region1","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"21b1ce43-7ffe-481f-9d49-431ec03e3cc7"}],"rows":[["21b1ce43-7ffe-481f-9d49-431ec03e3cc7","bar","","region2","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[[11,0,0,"","",null,null,"","",null,"deploy-1",0,0,0,null,0,null,0,0,"svc-1","","da419865-f4c8-4020-91b2-912f28435ef6",0,0,null,"","",0,"",null,null,null,"node-1","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"selectDeploys_c544577","columns_ref":"deploysFields_d81a837"},
{"rows":[[12,0,0,"","",null,null,"","",null,"deploy-2",0,0,0,null,0,null,0,0,"svc-2","","21b1ce43-7ffe-481f-9d49-431ec03e3cc7",0,0,null,"","",0,"",null,null,null,"node-1,node-2","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"}]],"sql_ref":"selectDeploys_57cabd8","columns_ref":"deploysFields_d81a837"},
{"rows":[[6,"","","","workflow-1","","21b1ce43-7ffe-481f-9d49-431ec03e3cc7","",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-05T13:58:20.567252Z"},{"time":"2026-11-05T13:58:20.567252Z"},null,null,"","","","node-3","","",null,null,null,null,null]],"sql_ref":"selectArgoWorkflows_317878f","columns_ref":"argoWorkflowsFields_7ad1e1b"}
]`,
			"ee": `[
{"sql_ref":"selectClusterInfos_4da4053","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertClusterInfos_656e9a1"},
{"sql_ref":"selectClusterInfos_7d99b7c","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertClusterInfos_52265f0"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"rows":[[27,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertDeploys_5353774","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"rows":[[28,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertDeploys_7634a30","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"rows":[[6,null,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},null,null,null,null,null,null,null]],"sql_ref":"insertArgoWorkflows_6f7f7aa","columns_ref":"argoWorkflowsFields_a141dce"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertClusterNodes_3a3615e","columns_ref":"clusterNodesFields_a6baba1"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertClusterNodes_2f981f2","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_8008a91"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_4c614a9"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"rows":[[3,null,null,false,null,false,null,true,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"insertClusterNodes_0792aff","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"sql_ref":"updateArgoWorkflows_2943ec3"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:59:44.957654+00:00"}],"affected":0,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":0,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"bindings":[{"kind":"uuid4","value":"16f5ceb2-6fdc-49d3-a08a-eb8e96314058"}],"rows":[["16f5ceb2-6fdc-49d3-a08a-eb8e96314058","foo","","region1","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"15e024aa-da95-437f-befd-309e5b434194"}],"rows":[["15e024aa-da95-437f-befd-309e5b434194","bar","","region2","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[[27,0,0,"","",null,null,"","",null,"deploy-1",0,0,0,null,0,null,0,0,"svc-1","","16f5ceb2-6fdc-49d3-a08a-eb8e96314058",0,0,null,"","",0,"",null,null,null,"node-1","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"selectDeploys_c544577","columns_ref":"deploysFields_d81a837"},
{"rows":[[28,0,0,"","",null,null,"","",null,"deploy-2",0,0,0,null,0,null,0,0,"svc-2","","15e024aa-da95-437f-befd-309e5b434194",0,0,null,"","",0,"",null,null,null,"node-1,node-2","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"}]],"sql_ref":"selectDeploys_57cabd8","columns_ref":"deploysFields_d81a837"},
{"rows":[[6,"","","","workflow-1","","15e024aa-da95-437f-befd-309e5b434194","",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-05T13:59:44.951542Z"},{"time":"2026-11-05T13:59:44.951542Z"},null,null,"","","","node-3","","",null,null,null,null,null]],"sql_ref":"selectArgoWorkflows_317878f","columns_ref":"argoWorkflowsFields_7ad1e1b"}
]`,
			"saas": `[
{"sql_ref":"selectClusterInfos_4da4053","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertClusterInfos_656e9a1"},
{"sql_ref":"selectClusterInfos_7d99b7c","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"columns":["vxpu_config","created_at","updated_at"],"rows":[[null,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertClusterInfos_52265f0"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"rows":[[27,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertDeploys_5353774","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"rows":[[28,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertDeploys_7634a30","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"rows":[[6,null,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},null,null,null,null,null,null,null]],"sql_ref":"insertArgoWorkflows_6f7f7aa","columns_ref":"argoWorkflowsFields_a141dce"},
{"tx":"begin"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertClusterNodes_3a3615e","columns_ref":"clusterNodesFields_a6baba1"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"rows":[[1,null,null,false,null,false,null,true,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertClusterNodes_2f981f2","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_4c614a9"},
{"affected":1,"group":"cluster-service-nodes","sql_ref":"updateDeploys_8008a91"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"affected":1,"sql_ref":"updateClusterInfos_7e0c3b3"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"rows":[[3,null,null,false,null,false,null,true,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"insertClusterNodes_0792aff","columns_ref":"clusterNodesFields_a6baba1"},
{"affected":1,"sql_ref":"updateArgoWorkflows_2943ec3"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 14:01:12.352802+00:00"}],"affected":0,"sql_ref":"updateClusterNodes_9c3733a"},
{"affected":0,"sql_ref":"updateClusterInfos_4ff1609"},
{"tx":"commit"},
{"bindings":[{"kind":"uuid4","value":"0c0207b9-91f0-4878-ac8d-c72c7c8fde8d"}],"rows":[["0c0207b9-91f0-4878-ac8d-c72c7c8fde8d","foo","","region1","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"bindings":[{"kind":"uuid4","value":"4be80ddf-5de6-4e37-bcc2-80438b1a28f5"}],"rows":[["4be80ddf-5de6-4e37-bcc2-80438b1a28f5","bar","","region2","","",true,"Running","","","kubeconfig","","",{"text":"null"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"selectClusterInfos_9efd85a","columns_ref":"clusterInfosFields_40950d1"},
{"rows":[[27,0,0,"","",null,null,"","",null,"deploy-1",0,0,0,null,0,null,0,0,"svc-1","","0c0207b9-91f0-4878-ac8d-c72c7c8fde8d",0,0,null,"","",0,"",null,null,null,"node-1","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"selectDeploys_c544577","columns_ref":"deploysFields_d81a837"},
{"rows":[[28,0,0,"","",null,null,"","",null,"deploy-2",0,0,0,null,0,null,0,0,"svc-2","","4be80ddf-5de6-4e37-bcc2-80438b1a28f5",0,0,null,"","",0,"",null,null,null,"node-1,node-2","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"}]],"sql_ref":"selectDeploys_57cabd8","columns_ref":"deploysFields_d81a837"},
{"rows":[[6,"","","","workflow-1","","4be80ddf-5de6-4e37-bcc2-80438b1a28f5","",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-05T14:01:12.346074Z"},{"time":"2026-11-05T14:01:12.346074Z"},null,null,"","","","node-3","","",null,null,null,null,null]],"sql_ref":"selectArgoWorkflows_317878f","columns_ref":"argoWorkflowsFields_7ad1e1b"}
]`,
		},
	},
})
