package executors

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"opencsg.com/csghub-server/builder/prometheus"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

type HeartbeatExecutor interface {
	UpdateClusterStatus(ctx context.Context, eventData []*types.ClusterRes) error
}

type heartbeatExecutorImpl struct {
	cfg          *config.Config
	clusterStore database.ClusterInfoStore
}

var _ HeartbeatExecutor = (*heartbeatExecutorImpl)(nil)
var _ WebHookExecutor = (*heartbeatExecutorImpl)(nil)

func NewHeartbeatExecutor(config *config.Config) (HeartbeatExecutor, error) {
	executor := &heartbeatExecutorImpl{
		cfg:          config,
		clusterStore: database.NewClusterInfoStore(),
	}
	// register the heartbeat executor for webhook callback func ProcessEvent
	err := RegisterWebHookExecutor(types.RunnerHeartbeat, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register heartbeat executor: %w", err)
	}
	return executor, nil
}

func (h *heartbeatExecutorImpl) ProcessEvent(ctx context.Context, event *types.WebHookRecvEvent) error {
	slog.Info("heartbeat_event_received",
		slog.Any("event_body_len", len(event.Data)),
		slog.String("reason", event.Reason))

	eventData := []*types.ClusterRes{}

	err := json.Unmarshal(event.Data, &eventData)
	if err != nil {
		return fmt.Errorf("failed to unmarshal webhook heartbeat event error: %w", err)
	}

	err = h.UpdateClusterStatus(ctx, eventData)
	if err != nil {
		return err
	}
	// marks the point where the reported resources are visible to deploy
	// pre-checks, correlatable with the runner-side "fast resource report
	// sent" log by the reason field
	slog.Info("cluster resources updated by heartbeat event",
		slog.String("reason", event.Reason),
		slog.Int("cluster_number", len(eventData)))
	return nil
}

func (h *heartbeatExecutorImpl) UpdateClusterStatus(ctx context.Context, eventData []*types.ClusterRes) error {
	slog.DebugContext(ctx, "heartbeat_event_received", slog.Any("event_body", eventData))
	cutoffTime := time.Now().Add(-time.Duration(h.cfg.Runner.HearBeatIntervalInSec*2) * time.Second)
	// update cluster status in database
	err := h.clusterStore.BatchUpdateStatus(ctx, eventData, cutoffTime)
	if err != nil {
		return fmt.Errorf("failed to batch update cluster in heartbeat event error: %w", err)
	}

	for _, cluster := range eventData {
		prometheus.ClusterHeartbeatLastTimestamp.WithLabelValues(cluster.ClusterID, cluster.Region).SetToCurrentTime()
	}
	return nil
}
