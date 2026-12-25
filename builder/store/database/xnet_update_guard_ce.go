//go:build !ee && !saas

package database

import (
	"context"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

// CE keeps the previous XNet enable behavior unchanged.
func checkModelXnetUpdateReady(_ context.Context, _ bun.IDB, _, _ *Repository, _ *types.ModelXnetEnableOptions) error {
	return nil
}

// CE has no XNet enable validation before the repository update.
func (s *repoStoreImpl) VerifyModelXnetUpdateReady(_ context.Context, _ int64) error {
	return nil
}
