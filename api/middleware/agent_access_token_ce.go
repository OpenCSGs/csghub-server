//go:build !saas && !ee

package middleware

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

// authenticateAgentAccessToken rejects agent access tokens in CE because agent tokens are an EE/SaaS feature.
func authenticateAgentAccessToken(_ *gin.Context, _ *config.Config, _ authenticatorDependencies, _ string) (bool, error) {
	return false, errorx.ErrInvalidAuthHeader
}
