package router

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/builder/instrumentation"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component/reporter"
	"opencsg.com/csghub-server/runner/component"
	"opencsg.com/csghub-server/runner/handler"
)

// NewHttpServer builds the runner HTTP server. The returned cleanup function (non-nil in
// ee/saas builds) must be registered on the graceful server via
// httpbase.GracefulServer.RegisterOnShutdown so server-lifetime background goroutines
// (e.g. the SandboxV2 informer and idle sweeper) exit on shutdown. It is nil for CE.
func NewHttpServer(ctx context.Context, config *config.Config) (*gin.Engine, func(), error) {
	r := gin.New()
	middleware.SetInfraMiddleware(r, config, instrumentation.Runner)

	needAPIKey := middleware.NeedAPIKey(config)
	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")

	clusterPool, err := cluster.NewClusterPool(config)
	if err != nil {
		slog.Error("failed to build cluster pool by auto detect environment", slog.Any("error", err))
		return nil, nil, fmt.Errorf("failed to build cluster pool by auto detect environment error: %w", err)
	}
	logReporter, err := reporter.NewAndStartLogCollector(ctx, config, types.ClientTypeRunner)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to start logReporter error: %w", err)
	}
	// build the cluster component once and share it: it owns the periodic
	// heartbeat loop and the fast resource reports triggered by service
	// stop/purge, so both handlers must use the same instance
	clusterComponent := component.NewClusterComponent(config, clusterPool)
	// runner apis
	k8sHandler, err := handler.NewK8sHandler(config, clusterPool, logReporter, clusterComponent)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build NewK8sHandler error: %w", err)
	}
	apiGroup := r.Group("/api/v1", needAPIKey)
	service := apiGroup.Group("/service")
	{
		service.POST("/:service/run", k8sHandler.RunService)
		service.PUT("/:service/update", k8sHandler.UpdateService)
		service.POST("/:service/stop", k8sHandler.StopService)
		service.GET("/:service/status", k8sHandler.ServiceStatus)
		service.GET("/:service/logs", k8sHandler.ServiceLogs)
		service.GET("/:service/logs/:pod_name", k8sHandler.ServiceLogsByPod)
		service.GET("/:service/info", k8sHandler.GetServiceInfo)
		service.GET("/:service/get", k8sHandler.GetServiceByName)
		service.GET("/:service/replica", k8sHandler.GetReplica)
		service.DELETE("/:service/purge", k8sHandler.PurgeService)
		service.PUT("/:service/versions/traffic", k8sHandler.SetVersionsTraffic)
		service.POST("/:service/versions", k8sHandler.CreateRevisions)
		service.GET("/:service/versions", k8sHandler.ListKsvcVersions)
		service.DELETE("/:service/versions/:commit_id", k8sHandler.DeleteKsvcVersion)
	}

	// cluster api
	clusterHandler, err := handler.NewClusterHandler(config, clusterComponent)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build NewClusterHandler error: %w", err)
	}
	cluster := apiGroup.Group("/cluster")
	{
		cluster.GET("/:id", clusterHandler.GetClusterInfoByID)
		addClusterNodeRoutes(cluster, clusterHandler)
	}
	addJobPriorityRoutes(apiGroup, config, clusterPool)

	// argo for evaluation
	argoHandler, err := handler.NewArgoHandler(config, clusterPool, logReporter)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build NewArgoHandler error: %w", err)
	}
	workflows := apiGroup.Group("/workflows")
	{
		workflows.POST("", argoHandler.CreateWorkflow)
		workflows.GET("", argoHandler.ListWorkflows)
		workflows.DELETE("/:id", argoHandler.DeleteWorkflow)
		workflows.GET("/:id", argoHandler.GetWorkflow)
	}

	// dataflow
	dataflowHandler, err := handler.NewDataflowHandler(config, clusterPool)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build NewDataflowHandler error: %w", err)
	}
	dataflowGroup := apiGroup.Group("/dataflow/jobs")
	{
		dataflowGroup.POST("", dataflowHandler.CreateDataflowWorkflow)
		dataflowGroup.GET("/:task_id", dataflowHandler.GetDataflowStatus)
		dataflowGroup.DELETE("/:task_id", dataflowHandler.DeleteDataflowWorkflow)
	}

	// image builder
	imagebuilderHandler, err := handler.NewImagebuilderHandler(ctx, config, clusterPool, logReporter)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build NewImagebuilderHandler error: %w", err)
	}
	imagebuilderGroup := apiGroup.Group("/imagebuilder")
	{
		imagebuilderGroup.POST("/builder", imagebuilderHandler.Build)
		imagebuilderGroup.PUT("/stop", imagebuilderHandler.Stop)
	}

	// sandbox
	sandboxCleanup, err := addSandboxRoutes(apiGroup, config, clusterPool)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to add sandbox routes error: %w", err)
	}

	// batch status
	addBatchStatusRoute(apiGroup, config, clusterPool, argoHandler)

	return r, sandboxCleanup, nil
}
