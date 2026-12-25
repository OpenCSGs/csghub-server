//go:build !saas && !ee

package router

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/runner/handler"
)

func addClusterNodeRoutes(clusterGroup *gin.RouterGroup, clusterHandler *handler.ClusterHandler) {
	// No-op for CE
}

func addJobPriorityRoutes(apiGroup *gin.RouterGroup, config *config.Config, clusterPool cluster.Pool) {
	// No-op for CE
}

func addSandboxRoutes(apiGroup *gin.RouterGroup, config *config.Config, clusterPool cluster.Pool) (func(), error) {
	// No-op for CE
	return nil, nil
}

func addBatchStatusRoute(apiGroup *gin.RouterGroup, config *config.Config, clusterPool cluster.Pool, argoHandler *handler.ArgoHandler) {
	// No-op for CE
}
