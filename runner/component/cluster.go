package component

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	rcommon "opencsg.com/csghub-server/runner/common"
)

type clusterComponentImpl struct {
	cfg          *config.Config
	clusterStore database.ClusterInfoStore
	clusterPool  cluster.Pool
	reportMu     sync.Mutex
	// reportStates tracks fast resource report coalescing per cluster so a
	// burst of stop triggers causes at most one running report plus one
	// queued re-run instead of one full collection per trigger.
	reportStates map[string]*fastReportState
}

type ClusterComponent interface {
	ByClusterID(ctx context.Context, clusterId string) (clusterInfo database.ClusterInfo, err error)
	GetResourceByID(ctx context.Context, clusterId string) (types.ResourceStatus, map[string]types.NodeResourceInfo, error)
	LabelNode(ctx context.Context, req *types.NodeLabel) error
	TriggerReport(clusterId string, reason string)
}

// ClusterResourceReporter pushes a fresh cluster resource snapshot to the
// server right after capacity is freed (service stop/purge), instead of
// waiting for the next periodic heartbeat.
type ClusterResourceReporter interface {
	// TriggerReport asks for an immediate resource snapshot push for one
	// cluster. It is asynchronous and safe to call from request handlers.
	// reason is only used for logging and log-based analysis, e.g.
	// "stop_service" or "purge_service".
	TriggerReport(clusterId string, reason string)
}

// fastReportTimeout bounds one fast resource report independently of the
// heartbeat interval, so tuning HearBeatIntervalInSec never starves the
// report budget. The deadline is propagated into the Kubernetes collection
// requests (Nodes/Pods/ResourceQuota), so a stuck List releases the report
// slot when it expires instead of holding it indefinitely.
// Package-level var so tests can shorten it.
var fastReportTimeout = 30 * time.Second

// fastReportRescanDelay is the delayed re-collection window after a fast
// report. Some deletions cascade asynchronously: PD pods are removed by the
// LWS owner-ref GC only after the workset delete call returns, so the first
// snapshot can still count those pods as running. One delayed rescan (same
// coalescing, no rescan of its own) catches up with the cascade.
// Package-level var so tests can shorten it.
var fastReportRescanDelay = 3 * time.Second

// fastReportState is the per-cluster coalescing state of fast resource reports.
type fastReportState struct {
	inflight bool
	pending  bool
	// pending request fields: a coalesced user trigger must keep its delayed
	// rescan follow-up even when it queues behind an in-flight rescan
	pendingReason         string
	pendingScheduleRescan bool
}

func NewClusterComponent(config *config.Config, clusterPool cluster.Pool) ClusterComponent {
	sc := &clusterComponentImpl{
		cfg:          config,
		clusterStore: database.NewClusterInfoStore(),
		clusterPool:  clusterPool,
		reportStates: make(map[string]*fastReportState),
	}
	go sc.initCluster()
	go sc.heartBeat()
	return sc
}

// InitCluster init cluster
func (s *clusterComponentImpl) initCluster() {
	// send cluster event
	clusters := s.clusterPool.GetAllCluster()
	for _, c := range clusters {
		if c.ConnectMode == types.ConnectModeInCluster {
			go func(c *cluster.Cluster) {
				data := types.ClusterEvent{
					ClusterID:        c.ID,
					ClusterConfig:    types.DefaultClusterCongfig,
					Region:           c.Region,
					StorageClass:     c.StorageClass,
					Mode:             c.ConnectMode,
					NetworkInterface: c.NetworkInterface,
				}
				event := &types.WebHookSendEvent{
					WebHookHeader: types.WebHookHeader{
						EventType: types.RunnerClusterCreate,
						EventTime: time.Now().Unix(),
						ClusterID: c.ID,
						DataType:  types.WebHookDataTypeObject,
					},
					Data: data,
				}
				err := rcommon.Push(s.cfg.Runner.WebHookEndpoint, s.cfg.APIToken, event)
				if err != nil {
					slog.Error("failed to push cluster create event during start runner", slog.Any("error", err), slog.Any("event", event))
				}
			}(c)
		}

		// watch cluster configmap change
		go func(c *cluster.Cluster) {
			watcher := &clusterWatcher{
				cluster: c,
				env:     s.cfg,
			}
			configmapWatch, err := rcommon.NewConfigmapWatcher(
				watcher.cluster.Client,
				watcher,
				s.cfg)
			if err != nil {
				slog.Error("failed to create configmap watcher", slog.String("cluster", c.CID), slog.Any("error", err))
				return
			}
			slog.Info("start watching configmap",
				slog.String("cluster", c.CID), slog.Any("cluster_mode", c.ConnectMode),
				slog.String("namespace", s.cfg.Runner.RunnerNamespace),
				slog.String("configmap_name", s.cfg.Runner.WatchConfigmapName))
			configmapWatch.Watch(context.Background())
		}(c)
	}
}

func (c *clusterComponentImpl) ByClusterID(ctx context.Context, clusterId string) (clusterInfo database.ClusterInfo, err error) {
	return c.clusterStore.ByClusterID(ctx, clusterId)
}

func (c *clusterComponentImpl) GetResourceByID(ctx context.Context, clusterId string) (types.ResourceStatus, map[string]types.NodeResourceInfo, error) {
	client, err := c.clusterPool.GetClusterByID(ctx, clusterId)
	if err != nil {
		return "", nil, fmt.Errorf("failed to find cluster, error: %w", err)
	}
	return client.GetResourceAvailability(ctx, c.cfg)
}

func (c *clusterComponentImpl) heartBeat() {
	for {
		startTime := time.Now().Unix()
		clusters := c.clusterPool.GetAllCluster()
		if len(clusters) > 0 {
			c.pushHeartBeatEvent()
		}
		escapedTime := time.Now().Unix() - startTime
		sleepTime := int64(c.cfg.Runner.HearBeatIntervalInSec) - escapedTime
		sleepTime = int64(math.Max(1, float64(sleepTime)))
		time.Sleep(time.Duration(sleepTime) * time.Second)
	}
}

func (c *clusterComponentImpl) pushHeartBeatEvent() {
	ctx, cancel := context.WithTimeout(context.Background(),
		time.Duration(c.cfg.Runner.HearBeatIntervalInSec)*time.Second)
	defer cancel()

	clusterResArray := c.collectAllClusters(ctx)

	event := &types.WebHookSendEvent{
		WebHookHeader: types.WebHookHeader{
			EventType: types.RunnerHeartbeat,
			EventTime: time.Now().Unix(),
			DataType:  types.WebHookDataTypeArray,
			Reason:    types.HeartbeatReasonPeriodic,
		},
		Data: clusterResArray,
	}

	err := rcommon.Push(c.cfg.Runner.WebHookEndpoint, c.cfg.APIToken, event)
	slog.InfoContext(ctx, "push cluster heart beat event", slog.Any("len(clusters)", len(clusterResArray)))
	if err != nil {
		slog.Error("failed to report cluster heartbeat resource event",
			slog.Any("error", err),
			slog.Any("event", event),
			slog.Any("HearBeatIntervalInSec", c.cfg.Runner.HearBeatIntervalInSec))
	} else {
		go rcommon.PushCachedFailedEvents(c.cfg.Runner.WebHookEndpoint, c.cfg.APIToken)
	}
	slog.DebugContext(ctx, "heartbeat_event_sent", slog.Any("event_body", event.Data))
}

// TriggerReport pushes a fresh resource snapshot for one cluster immediately
// instead of waiting for the next periodic heartbeat. Reports are coalesced
// per cluster: while one report is running, further triggers only mark a
// pending re-run, so a burst of stop calls causes at most one running and one
// queued report. The periodic heartbeat remains the backstop if a report is
// lost (runner restart, push failure).
func (c *clusterComponentImpl) TriggerReport(clusterId string, reason string) {
	c.triggerReport(clusterId, reason, true)
}

// triggerReport coalesces report requests per cluster. scheduleRescan marks a
// user-triggered report that must be followed by one delayed rescan (see
// fastReportRescanDelay); rescan requests themselves never schedule another
// one, which keeps the follow-up chain finite.
func (c *clusterComponentImpl) triggerReport(clusterId string, reason string, scheduleRescan bool) {
	c.reportMu.Lock()
	state := c.reportStates[clusterId]
	if state == nil {
		state = &fastReportState{}
		c.reportStates[clusterId] = state
	}
	if state.inflight {
		if !state.pending || scheduleRescan {
			// user triggers replace a queued rescan-only request so their own
			// rescan follow-up is not lost
			state.pending = true
			state.pendingReason = reason
			state.pendingScheduleRescan = scheduleRescan
			slog.Info("fast resource report queued, another report is in flight",
				slog.String("cluster_id", clusterId),
				slog.String("reason", reason))
		}
		c.reportMu.Unlock()
		return
	}
	state.inflight = true
	c.reportMu.Unlock()

	slog.Info("fast resource report triggered",
		slog.String("cluster_id", clusterId),
		slog.String("reason", reason))
	go c.runFastReport(clusterId, reason, scheduleRescan)
}

func (c *clusterComponentImpl) runFastReport(clusterId string, reason string, scheduleRescan bool) {
	defer func() {
		c.reportMu.Lock()
		state := c.reportStates[clusterId]
		rerun := false
		rerunReason := reason
		rerunRescan := scheduleRescan
		if state != nil {
			rerun = state.pending
			if rerun {
				rerunReason = state.pendingReason
				rerunRescan = state.pendingScheduleRescan
			}
			state.pending = false
			state.pendingReason = ""
			state.pendingScheduleRescan = false
			if rerun {
				// keep inflight=true so triggers arriving during the re-run
				// keep coalescing into the queued slot
				state.inflight = true
			} else {
				state.inflight = false
			}
		}
		c.reportMu.Unlock()
		if rerun {
			go c.runFastReport(clusterId, rerunReason, rerunRescan)
		}
	}()

	start := time.Now()
	// detached context: the request context of the caller may already be
	// cancelled when this goroutine runs. The deadline is also what bounds
	// the Kubernetes List calls inside the collection, so a stuck request
	// cannot hold this report slot forever.
	ctx, cancel := context.WithTimeout(context.Background(), fastReportTimeout)
	defer cancel()

	clusterRes, err := c.collectResourceByID(ctx, clusterId)
	if err != nil {
		slog.Error("fast resource report failed to collect cluster resource",
			slog.String("cluster_id", clusterId),
			slog.String("reason", reason),
			slog.Any("error", err))
		return
	}

	// reuse the heartbeat event type so the server-side executor and the
	// cluster_nodes upsert path stay unchanged; the Reason header tells the
	// two report kinds apart in logs on both sides
	event := &types.WebHookSendEvent{
		WebHookHeader: types.WebHookHeader{
			EventType: types.RunnerHeartbeat,
			EventTime: time.Now().Unix(),
			DataType:  types.WebHookDataTypeArray,
			Reason:    reason,
		},
		Data: []*types.ClusterRes{clusterRes},
	}

	err = rcommon.Push(c.cfg.Runner.WebHookEndpoint, c.cfg.APIToken, event)
	if err != nil {
		slog.Error("fast resource report failed to push event",
			slog.String("cluster_id", clusterId),
			slog.String("reason", reason),
			slog.Any("error", err))
		return
	}
	slog.Info("fast resource report sent",
		slog.String("cluster_id", clusterId),
		slog.String("reason", reason),
		slog.Int("node_number", len(clusterRes.Resources)),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	go rcommon.PushCachedFailedEvents(c.cfg.Runner.WebHookEndpoint, c.cfg.APIToken)

	if scheduleRescan {
		// one delayed rescan catches up with asynchronous delete cascades
		// (e.g. PD pods removed by LWS owner-ref GC after the delete call
		// returned); it goes through the same coalescing and reports with
		// reason "<reason>_rescan" so both sides can tell it from the first
		// push in logs
		time.AfterFunc(fastReportRescanDelay, func() {
			rescanReason := reason + "_rescan"
			slog.Info("delayed resource rescan triggered",
				slog.String("cluster_id", clusterId),
				slog.String("reason", rescanReason))
			c.triggerReport(clusterId, rescanReason, false)
		})
	}
}

func (c *clusterComponentImpl) collectAllClusters(ctx context.Context) []*types.ClusterRes {
	clusters := c.clusterPool.GetAllCluster()
	clusterResArray := []*types.ClusterRes{}
	for _, cluster := range clusters {
		clusterInfo, err := c.collectResourceByID(ctx, cluster.ID)
		if err != nil {
			slog.ErrorContext(ctx, "failed to collect cluster resource by clusterId %s, error: %w", cluster.ID, err)
			continue
		}
		clusterResArray = append(clusterResArray, clusterInfo)
	}
	return clusterResArray
}

func (c *clusterComponentImpl) collectResourceByID(ctx context.Context, clusterId string) (*types.ClusterRes, error) {
	cInfo, err := c.ByClusterID(ctx, clusterId)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster by clusterId %s, error: %w", clusterId, err)
	}
	clusterInfo := types.ClusterRes{}
	clusterInfo.Region = cInfo.Region
	clusterInfo.Zone = cInfo.Zone
	clusterInfo.Provider = cInfo.Provider
	clusterInfo.ClusterID = cInfo.ClusterID
	clusterInfo.StorageClass = cInfo.StorageClass
	clusterInfo.Enable = cInfo.Enable
	// Resolve the pool entry once: resources come from its client and the
	// Substrate capability from its connect mode.
	poolCluster, err := c.clusterPool.GetClusterByID(ctx, clusterId)
	if err != nil {
		return nil, fmt.Errorf("failed to collect cluster physical resource by clusterId %s, error: failed to find cluster, error: %w", clusterId, err)
	}
	availabilityStatus, resourceAvaliable, err := poolCluster.GetResourceAvailability(ctx, c.cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to collect cluster physical resource by clusterId %s, error: %w", clusterId, err)
	}
	for _, v := range resourceAvaliable {
		clusterInfo.Resources = append(clusterInfo.Resources, v)
	}
	clusterInfo.ResourceStatus = availabilityStatus
	clusterInfo.VXPUConfig = map[string]string{
		types.ClusterCFGKubeSchedulerKey:             c.cfg.Runner.KubeScheduler,
		types.ClusterCFGVolcanoQueueKey:              c.cfg.Runner.Volcano.Queue,
		types.ClusterCFGVGPUNodeResourceNameKey:      c.cfg.Runner.VGPUNodeResourceName,
		types.ClusterCFGVGPUPodResourceNameKey:       c.cfg.Runner.VGPUPodResourceName,
		types.ClusterCFGVGPUResourceReqKey:           c.cfg.Runner.VGPUResourceReqKey,
		types.ClusterCFGVGPUMemoryReqKey:             c.cfg.Runner.VGPUMemoryReqKey,
		types.ClusterCFGVGPUMemoryScalingFactor:      fmt.Sprintf("%d", c.cfg.Runner.VGPUMemoryScalingFactor),
		types.ClusterCFGAllowCPUResScheduleToGPUNode: strconv.FormatBool(c.cfg.Cluster.AllowCPUResScheduleToGPUNode),
		types.ClusterCFGSubstrateEnabledKey:          strconv.FormatBool(substrateAvailable(c.cfg, poolCluster.ConnectMode)),
	}
	return &clusterInfo, nil
}
