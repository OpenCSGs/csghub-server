//go:build !ee && !saas

package middleware

import (
	"context"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/common/config"
)

func NewLicenseActiveChecker(_ *config.Config) LicenseActiveChecker {
	return func(context.Context) error {
		return nil
	}
}

func CheckLicense(_ *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
	}
}
