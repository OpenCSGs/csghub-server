package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestTelemetryStore_Save(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTelemetry)
	ctx := context.TODO()

	store := database.NewTelemetryStoreWithDB(db)
	err := store.Save(ctx, &database.Telemetry{
		UUID: "foo",
	})
	require.Nil(t, err)

}

// sqlFixturesTelemetry shares exact SQL and columns and decodes only the selected test.
var sqlFixturesTelemetry = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestTelemetryStore_Save": {
			"default": `[
{"sql":"INSERT INTO \"telemetries\" (\"uuid\", \"recorded_at\", \"hostname\", \"version\", \"installation_type\", \"active_user_count\", \"edition\", \"license_md5\", \"license_id\", \"historical_max_users\", \"licensee\", \"license_user_count\", \"license_billable_users\", \"license_starts_at\", \"license_expires_at\", \"license_plan\", \"license_add_ons\", \"settings\", \"counts\") VALUES ('foo', '0001-01-01 00:00:00+00:00', '', '', '', 0, '', '', 0, 0, 'null', 0, 0, '0001-01-01 00:00:00+00:00', '0001-01-01 00:00:00+00:00', '', 'null', 'null', 'null')","affected":1}
]`,
		},
	},
})
