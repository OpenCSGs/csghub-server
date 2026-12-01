package deploy

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func (d *deployer) GetClusterById(ctx context.Context, clusterId string) (*types.ClusterRes, error) {
	clusterRes, err := d.clusterStore.GetClusterResources(ctx, clusterId)
	if err != nil {
		slog.Warn("failed to get cluster by id in deployer", slog.Any("cluster_id", clusterId), slog.Any("error", err))
		return &types.ClusterRes{
			ClusterID: clusterId,
			Status:    types.ClusterStatusUnavailable,
		}, nil
	}

	resources, err := d.calcResources(ctx, clusterId, clusterRes)
	if err != nil {
		return nil, err
	}

	result := types.ClusterRes{
		ClusterID:      clusterRes.ClusterID,
		Region:         clusterRes.Region,
		Zone:           clusterRes.Zone,
		Provider:       clusterRes.Provider,
		Resources:      resources,
		ResourceStatus: clusterRes.ResourceStatus,
		Status:         types.ClusterStatusRunning,
		NodeNumber:     len(resources),
		VXPUConfig:     clusterRes.VXPUConfig,
	}
	now := time.Now().Unix()
	offlineCutoff := int64(d.config.Runner.HearBeatIntervalInSec * 2)
	for _, node := range result.Resources {
		if node.Unschedulable {
			// admin disabled scheduling to this node: it contributes neither
			// capacity nor availability to the cluster totals, but it is still
			// counted so this endpoint reports the same node_disabled as the
			// usage endpoint (getClusterUsageById)
			result.NodeDisabled++
		} else {
			result.TotalCPU += node.TotalCPU                  // cpu
			result.AvailableCPU += node.AvailableCPU          // available cpu
			result.TotalMem += float64(node.TotalMem)         // mem
			result.AvailableMem += float64(node.AvailableMem) // available mem
			result.TotalGPU += node.TotalXPU                  // xpu number
			result.AvailableGPU += node.AvailableXPU          // available xpu number

			result.TotalVXPU += node.TotalVXPU               // total vxpu number
			result.UsedVXPUNum += node.UsedVXPUNum           // used vxpu number
			result.TotalVXPUMem += node.TotalVXPUMem         // total vxpu mem in MB
			result.AvailableVXPUMem += node.AvailableVXPUMem // available vxpu mem in MB
		}
		// Same heartbeat-freshness rule as the usage endpoint so both endpoints
		// report identical node_offlines; disabled nodes count as well.
		if now-node.UpdateAt > offlineCutoff {
			result.NodeOfflines++
		}
	}
	if result.TotalCPU > 0 {
		result.CPUUsage = (result.TotalCPU - result.AvailableCPU) / result.TotalCPU
	}
	if result.TotalMem > 0 {
		result.MemUsage = (result.TotalMem - result.AvailableMem) / result.TotalMem
	}
	if result.TotalGPU > 0 {
		result.GPUUsage = float64(result.TotalGPU-result.AvailableGPU) / float64(result.TotalGPU)
	}
	if result.TotalVXPU > 0 {
		result.VXPUUsage = float64(result.UsedVXPUNum) / float64(result.TotalVXPU)
	}
	if result.TotalVXPUMem > 0 {
		result.VXPUMemUsage = float64(result.TotalVXPUMem-result.AvailableVXPUMem) / float64(result.TotalVXPUMem)
	}
	return &result, err
}

func (d *deployer) CheckResourceAvailable(ctx context.Context, clusterId string, orderDetailID int64, hardWare *types.HardWare) (bool, []types.ResourceAvailableStatus, error) {
	// backward compatibility for old api
	if clusterId == "" {
		clusters, err := d.ListCluster(ctx)
		if err != nil {
			return false, nil, err
		}
		if len(clusters) == 0 {
			return false, nil, fmt.Errorf("can not list clusters")
		}
		clusterId = clusters[0].ClusterID
	}
	clusterResources, err := d.GetClusterById(ctx, clusterId)
	if err != nil {
		return false, nil, err
	}
	err = d.checkOrderDetailByID(ctx, orderDetailID)
	if err != nil {
		return false, nil, err
	}

	if clusterResources.Status == types.ClusterStatusUnavailable {
		err := fmt.Errorf("failed to check cluster available resource due to cluster %s status is %s",
			clusterId, clusterResources.Status)
		return false, nil, errorx.ClusterUnavailable(err, errorx.Ctx().
			Set("cluster ID", clusterId).
			Set("region", clusterResources.Region))
	}

	available, availableStatusList := CheckResource(clusterResources, hardWare, d.config)
	isDefaultScheduler := d.IsDefaultScheduler(clusterResources.VXPUConfig)
	if isDefaultScheduler && clusterResources.ResourceStatus == types.StatusUncertain {
		err := fmt.Errorf("resource status on cluster %s is uncertain, cannot verify resource availability. Please ensure ClusterRole permissions or ResourceQuota is configured",
			clusterId)
		return false, availableStatusList, errorx.ResourceStatusUncertain(err, errorx.Ctx().
			Set("cluster ID", clusterId).
			Set("region", clusterResources.Region))
	}

	if isDefaultScheduler && !available {
		err := fmt.Errorf("required resource on cluster %s is not enough with resource status %s",
			clusterId, clusterResources.ResourceStatus)
		return false, availableStatusList, errorx.NotEnoughResource(err, errorx.Ctx().
			Set("cluster ID", clusterId).
			Set("region", clusterResources.Region))
	}

	return true, availableStatusList, nil
}

func CheckResource(clusterResources *types.ClusterRes, hardware *types.HardWare, config *config.Config) (bool, []types.ResourceAvailableStatus) {
	if hardware == nil {
		slog.Error("hardware is empty for check resource", slog.Any("clusterResources", clusterResources))
		return false, []types.ResourceAvailableStatus{
			{
				Available: false,
				Reason:    types.UnAvailableTypeInvalidHardware,
			},
		}
	}
	if hardware.Replicas > 1 {
		return checkMultiNodeResource(clusterResources, hardware)
	} else {
		return checkSingleNodeResource(clusterResources, hardware)
	}
}

// check resource for sigle node
func checkSingleNodeResource(clusterResources *types.ClusterRes, hardware *types.HardWare) (bool, []types.ResourceAvailableStatus) {
	var availableStatusList []types.ResourceAvailableStatus
	for _, node := range clusterResources.Resources {
		availableStatus := checkNodeResource(node, hardware, clusterResources.VXPUConfig)
		availableStatusList = append(availableStatusList, availableStatus)
		if availableStatus.Available {
			// if true return, otherwise continue check next node
			return true, availableStatusList
		}
	}
	return false, availableStatusList
}

func checkMultiNodeResource(clusterResources *types.ClusterRes, hardware *types.HardWare) (bool, []types.ResourceAvailableStatus) {
	var availableStatusList []types.ResourceAvailableStatus
	ready := 0
	for _, node := range clusterResources.Resources {
		availableStatus := checkNodeResource(node, hardware, clusterResources.VXPUConfig)
		availableStatusList = append(availableStatusList, availableStatus)
		if availableStatus.Available {
			ready++
			if ready >= hardware.Replicas {
				return true, availableStatusList
			}
		}
	}
	return false, availableStatusList
}

func isCPUOnlyWorkload(hardware *types.HardWare) bool {
	if hardware == nil {
		return false
	}

	return hardware.Gpu.Num == "" &&
		hardware.Npu.Num == "" &&
		hardware.Gcu.Num == "" &&
		hardware.Mlu.Num == "" &&
		hardware.Dcu.Num == "" &&
		hardware.GPGpu.Num == "" &&
		hardware.Tpu.Num == ""
}

func isXPUNode(node types.NodeResourceInfo) bool {
	return node.HasXPU()
}

func isAllowCPUResScheduleToGPUNode(vxpuConfig map[string]string) bool {
	val, ok := vxpuConfig[types.ClusterCFGAllowCPUResScheduleToGPUNode]
	if !ok {
		return false
	}
	b, _ := strconv.ParseBool(val)
	return b
}
