// Package scantest provides in-memory Space scan records for workflow tests.
package scantest

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
)

const Commit = "0123456789abcdef0123456789abcdef01234567"
const Digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type Fixture struct {
	DB    *database.DB
	Store *database.SecurityScanStore
}

// NewWithoutPlugins leaves plugin installation to the caller.
func NewWithoutPlugins(t *testing.T) *Fixture {
	t.Helper()
	testutil.UseSQLFixtureCredentials(t)
	database.EnableSQLFixtureMasterKeyForTest()
	// The first NewDB loads credential settings and also resets the global
	// timezone. Keep the fixture from changing unrelated calendar tests.
	defer config.SetGlobalTimeZone(config.GetGlobalTimeZone())
	db, err := database.NewDB(t.Context(), database.DBConfig{Dialect: database.DialectSQLite, DSN: "file:" + uuid.NewString() + "?mode=memory&cache=shared", DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, model := range []any{
		(*database.SecurityScanPluginInstance)(nil), (*database.SecurityScanRun)(nil), (*database.SecurityScanFile)(nil), (*database.SecurityScanJob)(nil),
		(*database.SecurityScanFinding)(nil), (*database.SecurityScanAction)(nil), (*database.SecurityScanCoverage)(nil),
		(*database.SecurityScanRunPolicy)(nil), (*database.SpaceDeployRelease)(nil), (*database.SpaceSecurityAdmissionAudit)(nil),
	} {
		_, err = db.Core.NewCreateTable().Model(model).Exec(t.Context())
		require.NoError(t, err)
	}
	return &Fixture{DB: db, Store: database.NewSecurityScanStoreWithDB(db)}
}
