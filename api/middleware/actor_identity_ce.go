//go:build !ee && !saas

package middleware

import (
	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/common/config"
)

// InstallActorIdentityBoundary does nothing in CE, which has no Actor routes.
func InstallActorIdentityBoundary(_ *gin.Engine, _ *config.Config) error {
	return nil
}

func bindActorService(_ *gin.Context) {}
