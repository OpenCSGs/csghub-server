package middleware

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

// LicenseActiveChecker reports whether the current edition/deployment has an active license.
// It returns nil when active (or when license checks do not apply),
// errorx.ErrLicenseFeatureDisabled when inactive, or an error on lookup failure.
type LicenseActiveChecker func(ctx context.Context) error

// CheckLicenseStrict returns a Gin middleware that rejects inactive licenses with
// 403 Forbidden (Cache-Control: no-store) and license lookup failures with 500.
func CheckLicenseStrict(cfg *config.Config) gin.HandlerFunc {
	return RequireActiveLicense(NewLicenseActiveChecker(cfg))
}

// RequireActiveLicense adapts a LicenseActiveChecker into a strict Gin middleware.
func RequireActiveLicense(check LicenseActiveChecker) gin.HandlerFunc {
	if check == nil {
		return func(c *gin.Context) {
			c.Next()
		}
	}
	return func(c *gin.Context) {
		err := check(c.Request.Context())
		if err == nil {
			c.Next()
			return
		}
		if errors.Is(err, errorx.ErrLicenseFeatureDisabled) {
			c.Header("Cache-Control", "no-store")
			httpbase.ForbiddenError(c, errorx.ErrLicenseFeatureDisabled)
			c.Abort()
			return
		}
		httpbase.ServerError(c, err)
		c.Abort()
	}
}
