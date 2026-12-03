//go:build !ee && !saas

package realtime

import (
	"github.com/gin-gonic/gin"
)

// recordSessionError is a no-op in CE builds: request-level metrics with
// error classification are an EE/SaaS feature.
func recordSessionError(c *gin.Context, errorType, message string) {}
