//go:build !saas

package trigger

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
)

func newUploadPublisher(*config.Config, database.RepoStore) func(context.Context, *database.Repository) (bool, error) {
	return func(context.Context, *database.Repository) (bool, error) { return false, nil }
}
