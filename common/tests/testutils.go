package tests

import (
	"context"
	"testing"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// CheckZhparser reports extension availability from the supplied connection.
func CheckZhparser(ctx context.Context, db *bun.DB, driver string) (bool, error) {
	if driver != "pg" {
		return false, nil
	}
	var count int
	err := db.NewRaw("SELECT COUNT(*) FROM pg_extension WHERE extname = 'zhparser'").
		Scan(ctx, &count)
	if err != nil {
		return false, err
	}

	if count > 0 {
		return true, nil
	}
	return false, nil
}

// InitSQLMockDB adapts the shared Bun SQL contract to the Store database wrapper.
// Fixture cleanup owns the connection; callers must not close it separately.
func InitSQLMockDB(t *testing.T, fixtures *testutil.SQLFixtures) *database.DB {
	t.Helper()
	database.EnableSQLFixtureMasterKeyForTest()
	db := fixtures.NewBunDB(t)
	db.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	return &database.DB{Operator: database.Operator{Core: db}, BunDB: db}
}
