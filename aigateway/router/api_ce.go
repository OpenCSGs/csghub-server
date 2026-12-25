//go:build !ee && !saas

package router

import (
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

func extendRoutes(_ authenticatedRouteGroups, _ middleware.MiddlewareCollection, _ *config.Config) (func(), error) {
	return nil, nil
}
