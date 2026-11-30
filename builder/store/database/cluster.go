package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

type clusterInfoStoreImpl struct {
	db *DB
}

type ClusterInfoStore interface {
	Add(ctx context.Context, clusterConfig string, region string, mode types.ClusterMode) (*ClusterInfo, error)
	AddByClusterID(ctx context.Context, clusterId string, region string) (*ClusterInfo, error)
	Update(ctx context.Context, clusterInfo ClusterInfo) error
	UpdateByClusterID(ctx context.Context, cluster types.ClusterEvent) error
	ByClusterID(ctx context.Context, clusterId string) (clusterInfo ClusterInfo, err error)
	ByClusterConfig(ctx context.Context, clusterConfig string) (clusterInfo ClusterInfo, err error)
	List(ctx context.Context) ([]ClusterInfo, error)
	BatchUpdateStatus(ctx context.Context, statusEvent []*types.ClusterRes, cutoffTime time.Time) error
	GetClusterResources(ctx context.Context, clusterID string) (*types.ClusterRes, error)
	FindNodeByClusterID(ctx context.Context, clusterID string) ([]ClusterNode, error)
	FindSchedulableNodesByClusterID(ctx context.Context, clusterID string) ([]ClusterNode, error)
	ListAllNodes(ctx context.Context) ([]ClusterNodeWithRegion, error)
	GetNodeByID(ctx context.Context, id int64) (*ClusterNodeWithRegion, error)
	UpdateNode(ctx context.Context, id int64, enableVXPU bool) (*ClusterNode, error)
	UpdateNodeSchedulable(ctx context.Context, id int64, schedulable bool) (*ClusterNode, error)
	UpdateNodeExclusive(ctx context.Context, id int64, exclusive bool) error
	GetClusterNodeByID(ctx context.Context, id int64) (*ClusterNode, error)
	AddNodeOwnership(ctx context.Context, ownership ClusterNodeOwnership) error
	DeleteNodeOwnership(ctx context.Context, clusterNodeID int64) error
	DeleteClusterNodeByID(ctx context.Context, id int64) error
	GetNodeOwnership(ctx context.Context, clusterNodeID int64) (*ClusterNodeOwnership, error)
	GetNodeOwnershipByNameSpace(ctx context.Context, nameSpace string) ([]ClusterNodeOwnership, error)
	UpdateNodeOwnership(ctx context.Context, ownership ClusterNodeOwnership) error
	GetNodesByIDs(ctx context.Context, ids []int64) ([]ClusterNodeWithRegion, error)
	ExecuteInTx(ctx context.Context, fn func(ctx context.Context, store ClusterInfoStore) error) error
}

func NewClusterInfoStore() ClusterInfoStore {
	return &clusterInfoStoreImpl{
		db: defaultDB,
	}
}

func NewClusterInfoStoreWithDB(db *DB) ClusterInfoStore {
	return &clusterInfoStoreImpl{
		db: db,
	}
}

type ClusterInfo struct {
	ClusterID          string               `bun:",pk" json:"cluster_id"`
	ClusterConfig      string               `bun:",notnull" json:"cluster_config"`
	StorageClass       string               `bun:"," json:"storage_class"`
	Region             string               `bun:"," json:"region"`
	Zone               string               `bun:"," json:"zone"`     //cn-beijing
	Provider           string               `bun:"," json:"provider"` //ali
	Enable             bool                 `bun:",notnull" json:"enable"`
	Status             types.ClusterStatus  `bun:"," json:"status"`                  //running, unavailable
	RunnerEndpoint     string               `bun:"endpoint," json:"runner_endpoint"` //runner in k8s api endpoint
	NetworkInterface   string               `bun:"," json:"network_interface"`       //used for multi-host, e.g., eth0
	Mode               types.ClusterMode    `bun:"," json:"mode"`                    //used for multi-host, e.g., host, bridge
	AppEndpoint        string               `bun:"," json:"app_endpoint"`            //runner app endpoint
	ResourceStatus     types.ResourceStatus `bun:"," json:"resource_status"`
	VXPUConfig         map[string]string    `bun:",type:jsonb,nullzero" json:"vxpu_config"`
	SpaceResourceCount int                  `bun:",scanonly" json:"space_resource_count"`
	times
}

type ClusterNode struct {
	ID          int64               `bun:",pk,autoincrement" json:"id"`
	ClusterID   string              `bun:",notnull" json:"cluster_id"`
	Name        string              `bun:",notnull" json:"name"`
	Status      string              `bun:",nullzero" json:"status"`
	Labels      map[string]string   `bun:",type:jsonb,nullzero" json:"labels"`
	EnableVXPU  bool                `bun:",default:false" json:"enable_vxpu"`
	ComputeCard string              `bun:",nullzero" json:"compute_card"`
	Hardware    types.NodeHardware  `bun:",type:jsonb,nullzero" json:"hardware"`
	Processes   []types.ProcessInfo `bun:",type:jsonb,nullzero" json:"processes"`
	Exclusive   bool                `bun:",default:false" json:"exclusive"`
	XPUType     string              `bun:",nullzero" json:"xpu_type"`
	// Schedulable is the admin intent for scheduling deploy/workflow workloads
	// to this node. It is written only by the admin API and must survive the
	// heartbeat upsert in BatchUpdateStatus, which never touches this column.
	// The notnull+default:true tags make bun omit the zero value on INSERT so
	// heartbeat-discovered nodes get the DB default (schedulable).
	Schedulable bool `bun:",notnull,default:true" json:"schedulable"`
	times
}

// ToSchedulingNode converts the stored node into the scheduling descriptor sent
// to the runner. Unschedulable mirrors the inverse of the persisted Schedulable
// flag, which the runner uses to keep workloads off admin-disabled nodes.
func (n ClusterNode) ToSchedulingNode() types.Node {
	return types.Node{
		Name:          n.Name,
		EnableVXPU:    n.EnableVXPU,
		HasXPU:        n.Hardware.HasXPU() || n.EnableVXPU,
		Unschedulable: !n.Schedulable,
	}
}

type ClusterNodeOwnership struct {
	ID            int64  `bun:",pk,autoincrement" json:"id"`
	ClusterNodeID int64  `bun:",notnull" json:"cluster_node_id"`
	ClusterID     string `bun:",notnull" json:"cluster_id"`
	Namespace     string `bun:",notnull" json:"namespace"`
	times
}

type ClusterNodeWithRegion struct {
	ClusterNode
	ClusterRegion  string                `json:"cluster_region"`
	TaskRunningNum int                   `json:"task_running_num"`
	ExclusiveOwner *types.ExclusiveOwner `json:"execlusive_owner"`
}

func (r *clusterInfoStoreImpl) Add(ctx context.Context, clusterConfig string, region string, mode types.ClusterMode) (*ClusterInfo, error) {
	cluster := ClusterInfo{}

	q := r.db.Operator.Core.NewSelect().Model(&cluster).Where(
		"cluster_config = ?", clusterConfig)
	// For backward compatibility: when mode is ConnectModeKubeConfig, also match NULL mode (old data)
	if mode == types.ConnectModeKubeConfig {
		q = q.Where("(mode = ? OR mode IS NULL OR mode = '')", mode)
	} else if mode != "" {
		q = q.Where("mode = ?", mode)
	} else {
		q = q.Where("mode IS NULL OR mode = ''")
	}
	err := q.Scan(ctx)

	if errors.Is(err, sql.ErrNoRows) {
		cluster = ClusterInfo{
			ClusterID:     uuid.New().String(),
			ClusterConfig: clusterConfig,
			Region:        region,
			Enable:        true,
			Mode:          mode,
		}
		_, err = r.db.Operator.Core.NewInsert().Model(&cluster).Exec(ctx)
		if err != nil {
			return nil, err
		}
	}
	return &cluster, err
}

func (r *clusterInfoStoreImpl) AddByClusterID(ctx context.Context, clusterID string, region string) (*ClusterInfo, error) {
	cluster, err := r.ByClusterID(ctx, clusterID)
	if errors.Is(err, sql.ErrNoRows) {
		cluster = ClusterInfo{
			ClusterID:     clusterID,
			ClusterConfig: types.DefaultClusterCongfig,
			Region:        region,
			Enable:        true,
		}
		_, err = r.db.Operator.Core.NewInsert().Model(&cluster).Exec(ctx)
		if err != nil {
			return nil, err
		}
	}
	return &cluster, err
}

// Update checks and updates the cluster using the same transaction connection.
func (r *clusterInfoStoreImpl) Update(ctx context.Context, clusterInfo ClusterInfo) error {
	err := r.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := clusterByConfig(ctx, tx, clusterInfo.ClusterConfig)
		if err == nil {
			return assertAffectedOneRow(tx.NewUpdate().Model(&clusterInfo).WherePK().Exec(ctx))
		}
		return nil
	})
	return err
}

// UpdateByClusterID reads and persists the event within one transaction.
func (r *clusterInfoStoreImpl) UpdateByClusterID(ctx context.Context, event types.ClusterEvent) error {
	event2clusterFunc := func(event types.ClusterEvent, clusterInfo *ClusterInfo) {
		clusterInfo.Region = event.Region
		clusterInfo.ClusterConfig = event.ClusterConfig
		clusterInfo.Zone = event.Zone
		clusterInfo.Provider = event.Provider
		clusterInfo.RunnerEndpoint = event.Endpoint
		clusterInfo.StorageClass = event.StorageClass
		clusterInfo.NetworkInterface = event.NetworkInterface
		clusterInfo.Mode = event.Mode
		clusterInfo.AppEndpoint = event.AppEndpoint
	}

	err := r.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		clusterInfo, err := clusterByID(ctx, tx, event.ClusterID)
		if err == nil {
			clusterInfo.Region = event.Region
			clusterInfo.ClusterConfig = event.ClusterConfig
			clusterInfo.Zone = event.Zone
			clusterInfo.Provider = event.Provider
			clusterInfo.RunnerEndpoint = event.Endpoint
			clusterInfo.StorageClass = event.StorageClass
			clusterInfo.NetworkInterface = event.NetworkInterface
			clusterInfo.Mode = event.Mode
			clusterInfo.AppEndpoint = event.AppEndpoint
			return assertAffectedOneRow(tx.NewUpdate().Model(&clusterInfo).WherePK().Exec(ctx))
		} else if errors.Is(err, sql.ErrNoRows) {
			clusterInfo = ClusterInfo{}
			clusterInfo.ClusterID = event.ClusterID
			clusterInfo.Enable = true
			event2clusterFunc(event, &clusterInfo)
			_, err = tx.NewInsert().Model(&clusterInfo).Exec(ctx)
			return err
		}
		return err
	})

	return err
}

// ByClusterID looks up a cluster on the store's configured connection.
func (s *clusterInfoStoreImpl) ByClusterID(ctx context.Context, clusterId string) (ClusterInfo, error) {
	return clusterByID(ctx, s.db.Operator.Core, clusterId)
}

// clusterByID preserves lookup behavior for both pooled and transactional callers.
func clusterByID(ctx context.Context, core bun.IDB, clusterID string) (clusterInfo ClusterInfo, err error) {
	clusterInfo.ClusterID = clusterID
	err = core.NewSelect().Model(&clusterInfo).Where("cluster_id = ?", clusterID).Scan(ctx)
	return
}

// ByClusterConfig looks up a cluster using its configured connection string.
func (s *clusterInfoStoreImpl) ByClusterConfig(ctx context.Context, clusterConfig string) (ClusterInfo, error) {
	return clusterByConfig(ctx, s.db.Operator.Core, clusterConfig)
}

// clusterByConfig permits transaction callers to reuse their active connection.
func clusterByConfig(ctx context.Context, core bun.IDB, clusterConfig string) (clusterInfo ClusterInfo, err error) {
	clusterInfo.ClusterConfig = clusterConfig
	err = core.NewSelect().Model(&clusterInfo).Where("cluster_config = ?", clusterConfig).Scan(ctx)
	return
}

func (s *clusterInfoStoreImpl) List(ctx context.Context) ([]ClusterInfo, error) {
	var result []ClusterInfo
	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("ci.*, COUNT(sr.id) AS space_resource_count").
		TableExpr("cluster_infos AS ci").
		Join("LEFT JOIN space_resources sr ON sr.cluster_id = ci.cluster_id").
		Group("ci.cluster_id").
		Order("ci.region").
		Scan(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *clusterInfoStoreImpl) BatchUpdateStatus(ctx context.Context, statusEvent []*types.ClusterRes, cutoffTime time.Time) error {
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {

		for _, cluster := range statusEvent {
			_, err := tx.NewUpdate().Model(&ClusterInfo{}).
				Set("Status = ?", types.ClusterStatusRunning).
				Set("resource_status = ?", cluster.ResourceStatus).
				Set("vxpu_config = ?", cluster.VXPUConfig).
				Set("updated_at = now()").
				Where("cluster_id = ?", cluster.ClusterID).
				Exec(ctx)

			if err != nil {
				return errorx.HandleDBError(err, nil)
			}

			for _, nodeRes := range cluster.Resources {
				node := ClusterNode{
					ClusterID:   cluster.ClusterID,
					Name:        nodeRes.NodeName,
					Status:      nodeRes.NodeStatus,
					Labels:      nodeRes.Labels,
					Hardware:    nodeRes.NodeHardware,
					Processes:   nodeRes.Processes,
					ComputeCard: "",
					XPUType:     nodeRes.NodeHardware.XPUType,
				}

				if nodeRes.NodeHardware.TotalXPU > 0 {
					node.ComputeCard = fmt.Sprintf("%d x %s %s %s",
						nodeRes.NodeHardware.TotalXPU,
						nodeRes.NodeHardware.GPUVendor,
						nodeRes.NodeHardware.XPUModel,
						nodeRes.NodeHardware.XPUMem)
				}

				_, err := tx.NewInsert().Model(&node).
					On("CONFLICT (cluster_id, name) DO UPDATE").
					Set("status = EXCLUDED.status").
					Set("labels = EXCLUDED.labels").
					Set("hardware = EXCLUDED.hardware").
					Set("processes = EXCLUDED.processes").
					Set("compute_card = EXCLUDED.compute_card").
					Set("xpu_type = EXCLUDED.xpu_type").
					Set("updated_at = now()").
					Exec(ctx)

				if err != nil {
					return errorx.HandleDBError(err, nil)
				}
			}

			if len(cluster.Resources) > 0 {
				err = s.updateServiceClusterNodes(ctx, tx, cluster)
				if err != nil {
					return errorx.HandleDBError(err, nil)
				}
			}
		}

		// Update nodes that haven't received heartbeat for more than timeoutSeconds to Offline
		_, err := tx.NewUpdate().Model(&ClusterNode{}).
			Set("status = ?", types.NodeStatusOffline).
			Where("updated_at < ?", cutoffTime).
			Where("status != ?", types.NodeStatusOffline).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}

		err = s.updateClusterStatusIfAllNodesOffline(ctx, tx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}

		return nil
	})

	return err
}

func (s *clusterInfoStoreImpl) updateClusterStatusIfAllNodesOffline(ctx context.Context, tx bun.Tx) error {
	// Find clusters where all nodes are offline using a single SQL query
	// Subquery logic:
	// 1. GROUP BY cluster_id to get per-cluster aggregation
	// 2. COUNT(*) > 0 ensures cluster has at least one node
	// 3. COUNT(*) = SUM(CASE WHEN status = 'Offline' THEN 1 ELSE 0 END) means all nodes are offline
	offlineStatus := string(types.NodeStatusOffline)
	_, err := tx.NewUpdate().Model(&ClusterInfo{}).
		Set("Status = ?", types.ClusterStatusUnavailable).
		Set("updated_at = now()").
		Where("cluster_id IN ("+
			"SELECT cn.cluster_id "+
			"FROM cluster_nodes cn "+
			"GROUP BY cn.cluster_id "+
			"HAVING COUNT(*) > 0 "+
			"AND COUNT(*) = SUM(CASE WHEN cn.status = '"+offlineStatus+"' THEN 1 ELSE 0 END)"+
			")").
		Where("Status != ?", types.ClusterStatusUnavailable).
		Exec(ctx)
	return err
}

func (s *clusterInfoStoreImpl) updateServiceClusterNodes(ctx context.Context, tx bun.Tx, cluster *types.ClusterRes) error {
	deployNodes := make(map[string]string)
	argoWFNodes := make(map[string]string)

	for _, nodeRes := range cluster.Resources {
		for _, process := range nodeRes.Processes {
			if len(process.DeployID) < 1 || len(process.ClusterNode) < 1 {
				continue
			}
			if len(process.SvcName) > 0 {
				// svcName is unique in a cluster, so we just use svcName as the key.
				nodes := deployNodes[process.SvcName]
				if slices.Contains(strings.Split(nodes, ","), process.ClusterNode) {
					continue
				}
				if len(nodes) > 0 {
					nodes += ","
				}
				nodes += process.ClusterNode
				deployNodes[process.SvcName] = nodes
			}
			if len(process.WorkflowName) > 0 {
				// workflowName is unique in a cluster, so we can use it as the key directly.
				nodes := argoWFNodes[process.WorkflowName]
				if slices.Contains(strings.Split(nodes, ","), process.ClusterNode) {
					continue
				}
				if len(nodes) > 0 {
					nodes += ","
				}
				nodes += process.ClusterNode
				argoWFNodes[process.WorkflowName] = nodes
			}
		}
	}

	for svcName, nodes := range deployNodes {
		_, err := tx.NewUpdate().Model(&Deploy{}).
			Set("cluster_node = ?", nodes).
			Where("svc_name = ?", svcName).Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}
	}

	for wfName, nodes := range argoWFNodes {
		_, err := tx.NewUpdate().Model(&ArgoWorkflow{}).
			Set("cluster_node = ?", nodes).
			Where("task_id = ?", wfName).Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}
	}

	return nil
}

func (s *clusterInfoStoreImpl) GetClusterResources(ctx context.Context, clusterID string) (*types.ClusterRes, error) {
	clusterInfo, err := s.ByClusterID(ctx, clusterID)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	var clusterNodes []ClusterNode
	err = s.db.Operator.Core.NewSelect().Model(&clusterNodes).Where("cluster_id = ?", clusterID).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	resources := make([]types.NodeResourceInfo, 0, len(clusterNodes))

	for _, node := range clusterNodes {
		resources = append(resources, types.NodeResourceInfo{
			NodeName:      node.Name,
			NodeStatus:    node.Status,
			NodeHardware:  node.Hardware,
			Processes:     node.Processes,
			EnableVXPU:    node.EnableVXPU,
			UpdateAt:      node.UpdatedAt.Unix(),
			Unschedulable: !node.Schedulable,
		})
	}

	return &types.ClusterRes{
		ClusterID:      clusterInfo.ClusterID,
		Status:         clusterInfo.Status,
		Region:         clusterInfo.Region,
		Zone:           clusterInfo.Zone,
		Provider:       clusterInfo.Provider,
		StorageClass:   clusterInfo.StorageClass,
		ResourceStatus: types.ResourceStatus(clusterInfo.ResourceStatus),
		Enable:         clusterInfo.Enable,
		NodeNumber:     len(resources),
		Resources:      resources,
		LastUpdateTime: clusterInfo.UpdatedAt.Unix(),
		VXPUConfig:     clusterInfo.VXPUConfig,
	}, nil
}

func (s *clusterInfoStoreImpl) FindNodeByClusterID(ctx context.Context, clusterID string) ([]ClusterNode, error) {
	var result []ClusterNode
	err := s.db.Operator.Core.NewSelect().Model(&result).Where("cluster_id = ?", clusterID).Scan(ctx, &result)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

// FindSchedulableNodesByClusterID returns only nodes an admin has not disabled
// for scheduling. Deploy/workflow submitters use it to build the node list
// sent to the runner, whose node-affinity generation must never include a
// disabled node.
func (s *clusterInfoStoreImpl) FindSchedulableNodesByClusterID(ctx context.Context, clusterID string) ([]ClusterNode, error) {
	var result []ClusterNode
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("cluster_id = ?", clusterID).
		Where("schedulable = ?", true).
		Scan(ctx, &result)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

func (s *clusterInfoStoreImpl) ListAllNodes(ctx context.Context) ([]ClusterNodeWithRegion, error) {
	var result []ClusterNodeWithRegion
	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("cn.*, ci.region as cluster_region").
		TableExpr("cluster_nodes as cn").
		Join("JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id").
		Where("ci.enable = ?", true).
		Order("cn.cluster_id").
		Order("cn.name").
		Scan(ctx, &result)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

func (s *clusterInfoStoreImpl) GetNodeByID(ctx context.Context, id int64) (*ClusterNodeWithRegion, error) {
	node := &ClusterNodeWithRegion{}
	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("cn.*, ci.region as cluster_region").
		TableExpr("cluster_nodes as cn").
		Join("JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id").
		Where("cn.id = ?", id).
		Scan(ctx, node)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return node, nil
}

func (s *clusterInfoStoreImpl) UpdateNode(ctx context.Context, id int64, enableVXPU bool) (*ClusterNode, error) {
	node := &ClusterNode{ID: id}
	err := s.db.Operator.Core.NewSelect().Model(node).WherePK().Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}

	// Column-scoped update: only touch enable_vxpu so a concurrent admin
	// toggle (e.g. schedulable) or heartbeat write landing between the read
	// above and this write is never clobbered by a stale full-model write-back.
	_, err = s.db.Operator.Core.NewUpdate().Model(&ClusterNode{}).
		Set("enable_vxpu = ?", enableVXPU).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	node.EnableVXPU = enableVXPU
	return node, nil
}

func (s *clusterInfoStoreImpl) UpdateNodeSchedulable(ctx context.Context, id int64, schedulable bool) (*ClusterNode, error) {
	node := &ClusterNode{ID: id}
	err := s.db.Operator.Core.NewSelect().Model(node).WherePK().Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}

	// Column-scoped update: only touch schedulable so concurrent heartbeat
	// writes to status/hardware/processes are never clobbered. updated_at is
	// deliberately NOT refreshed: it is the heartbeat freshness signal used by
	// the offline scan in BatchUpdateStatus and the NodeOfflines usage count,
	// and an admin toggle must not mask a truly offline node for a heartbeat
	// window.
	_, err = s.db.Operator.Core.NewUpdate().Model(&ClusterNode{}).
		Set("schedulable = ?", schedulable).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	node.Schedulable = schedulable
	return node, nil
}

func (s *clusterInfoStoreImpl) GetClusterNodeByID(ctx context.Context, id int64) (*ClusterNode, error) {
	var node ClusterNode
	err := s.db.Operator.Core.NewSelect().Model(&node).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &node, nil
}

// UpdateNodeExclusive toggles the exclusive flag with a column-scoped update.
// It replaces the former full-model write-back (UpdateClusterNodeByNode), whose
// caller-supplied struct was read before the slow LabelNode RPC: a concurrent
// admin change landing in between — e.g. disabling scheduling — was silently
// reverted by the stale write-back. Column-scoped updates make that
// interleaving safe and never clobber heartbeat-owned columns.
func (s *clusterInfoStoreImpl) UpdateNodeExclusive(ctx context.Context, id int64, exclusive bool) error {
	_, err := s.db.Operator.Core.NewUpdate().Model(&ClusterNode{}).
		Set("exclusive = ?", exclusive).
		Where("id = ?", id).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *clusterInfoStoreImpl) AddNodeOwnership(ctx context.Context, ownership ClusterNodeOwnership) error {
	_, err := s.db.Operator.Core.NewInsert().Model(&ownership).Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *clusterInfoStoreImpl) DeleteNodeOwnership(ctx context.Context, clusterNodeID int64) error {
	_, err := s.db.Operator.Core.NewDelete().Model(&ClusterNodeOwnership{}).Where("cluster_node_id = ?", clusterNodeID).Exec(ctx)
	return errorx.HandleDBError(err, nil)
}
func (s *clusterInfoStoreImpl) DeleteClusterNodeByID(ctx context.Context, id int64) error {
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var node ClusterNode
		err := tx.NewSelect().Model(&node).Where("id = ?", id).Scan(ctx)
		if err != nil {
			return err
		}
		clusterID := node.ClusterID
		_, err = tx.NewDelete().Model(&ClusterNodeOwnership{}).Where("cluster_node_id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}

		_, err = tx.NewDelete().Model(&ClusterNode{}).Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}

		count, err := tx.NewSelect().Model(&ClusterNode{}).Where("cluster_id = ?", clusterID).Count(ctx)
		if err != nil {
			return err
		}
		if count < 1 {
			_, err = tx.NewDelete().Model(&ClusterInfo{}).Where("cluster_id = ?", clusterID).Exec(ctx)
			if err != nil {
				return err
			}
			_, err = tx.NewDelete().Model(&SpaceResource{}).Where("cluster_id = ?", clusterID).Exec(ctx)
			if err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func (s *clusterInfoStoreImpl) GetNodeOwnership(ctx context.Context, clusterNodeID int64) (*ClusterNodeOwnership, error) {
	var ownership ClusterNodeOwnership
	err := s.db.Operator.Core.NewSelect().Model(&ownership).Where("cluster_node_id = ?", clusterNodeID).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}
	return &ownership, nil
}

func (s *clusterInfoStoreImpl) GetNodeOwnershipByNameSpace(ctx context.Context, nameSpace string) ([]ClusterNodeOwnership, error) {
	var ownerships []ClusterNodeOwnership
	query := s.db.Operator.Core.NewSelect().Model(&ownerships)
	query.Where("namespace = ?", nameSpace)
	err := query.Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return ownerships, nil
}

func (s *clusterInfoStoreImpl) UpdateNodeOwnership(ctx context.Context, ownership ClusterNodeOwnership) error {
	_, err := s.db.Operator.Core.NewUpdate().Model(&ownership).WherePK().Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *clusterInfoStoreImpl) GetNodesByIDs(ctx context.Context, ids []int64) ([]ClusterNodeWithRegion, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var result []ClusterNodeWithRegion
	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("cn.*, ci.region as cluster_region").
		TableExpr("cluster_nodes as cn").
		Join("JOIN cluster_infos ci ON ci.cluster_id = cn.cluster_id").
		Where("cn.id IN (?)", bun.In(ids)).
		Scan(ctx, &result)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

func (s *clusterInfoStoreImpl) ExecuteInTx(ctx context.Context, fn func(ctx context.Context, store ClusterInfoStore) error) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		txStore := &clusterInfoStoreImpl{
			db: &DB{
				Operator: tx,
				BunDB:    s.db.BunDB,
			},
		}
		return fn(ctx, txStore)
	})
}
