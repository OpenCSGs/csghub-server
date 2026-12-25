package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// TestActivityLogStore_BatchCreateAndFind owns setup and SQL expectations for each selected scenario.
func TestActivityLogStore_BatchCreateAndFind(t *testing.T) {
	t.Parallel()
	sqlFixturesActivityLog.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesActivityLog)
		store := database.NewActivityLogStoreWithDB(db)

		ctx := context.Background()
		now := time.Now().Truncate(time.Second)

		logs := []database.ActivityLog{
			{UserUUID: "uuid1", Username: "user1", Action: "create", ResourceType: "models", ResourceName: "ns/model1", IPAddress: "1.1.1.1", OperationTime: now.Add(-1 * time.Hour)},
			{UserUUID: "uuid2", Username: "user2", Action: "update", ResourceType: "datasets", ResourceName: "ns/ds1", IPAddress: "2.2.2.2", OperationTime: now},
			{UserUUID: "uuid1", Username: "user1", Action: "delete", ResourceType: "models", ResourceName: "ns/model2", IPAddress: "1.1.1.1", OperationTime: now.Add(1 * time.Hour)},
		}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "BatchCreate", Run: func() {
			err := store.BatchCreate(ctx, logs)
			require.NoError(t, err)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "FindByTimeAfter_all", Run: func() {
			results, total, err := store.FindByTimeAfter(ctx, now.Add(-2*time.Hour), 10, 1)
			require.NoError(t, err)
			assert.Equal(t, 3, total)
			assert.Len(t, results, 3)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "FindByTimeAfter_filter", Run: func() {
			results, total, err := store.FindByTimeAfter(ctx, now.Add(-30*time.Minute), 10, 1)
			require.NoError(t, err)
			assert.Equal(t, 2, total)
			assert.Len(t, results, 2)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "FindByTimeAfter_pagination", Run: func() {
			results, total, err := store.FindByTimeAfter(ctx, now.Add(-2*time.Hour), 1, 1)
			require.NoError(t, err)
			assert.Equal(t, 3, total)
			assert.Len(t, results, 1)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "FindByTimeAfter_empty", Run: func() {
			results, _, err := store.FindByTimeAfter(ctx, now.Add(2*time.Hour), 10, 1)
			require.NoError(t, err)
			assert.Empty(t, results)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "BatchCreate_empty", Run: func() {
			err := store.BatchCreate(ctx, nil)
			require.NoError(t, err)
		}})
		return fixtureCases
	})
}

// sqlFixturesActivityLog shares exact SQL and columns and decodes only the selected test.
var sqlFixturesActivityLog = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectActivityLogs_e9afcfb": `SELECT count(*) FROM "activity_logs" AS "activity_log" WHERE (operation_time > '{{timestamp}}')`,
		"selectActivityLogs_5a26fca": `SELECT "activity_log"."id", "activity_log"."user_uuid", "activity_log"."username", "activity_log"."auth_type", "activity_log"."action", "activity_log"."resource_type", "activity_log"."resource_id", "activity_log"."resource_name", "activity_log"."ip_address", "activity_log"."user_agent", "activity_log"."operation_time", "activity_log"."created_at", "activity_log"."updated_at" FROM "activity_logs" AS "activity_log" WHERE (operation_time > '{{timestamp}}') ORDER BY "operation_time" DESC LIMIT 10`,
	},
	Columns: map[string][]string{
		"activityLogsFields_c59598b": {"id", "user_uuid", "username", "auth_type", "action", "resource_type", "resource_id", "resource_name", "ip_address", "user_agent", "operation_time", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestActivityLogStore_BatchCreateAndFind/BatchCreate": {
			"default": `[
{"sql":"INSERT INTO \"activity_logs\" (\"id\", \"user_uuid\", \"username\", \"auth_type\", \"action\", \"resource_type\", \"resource_id\", \"resource_name\", \"ip_address\", \"user_agent\", \"operation_time\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'uuid1', 'user1', '', 'create', 'models', 0, 'ns/model1', '1.1.1.1', '', '{{timestamp}}', DEFAULT, DEFAULT), (DEFAULT, 'uuid2', 'user2', '', 'update', 'datasets', 0, 'ns/ds1', '2.2.2.2', '', '{{timestamp}}', DEFAULT, DEFAULT), (DEFAULT, 'uuid1', 'user1', '', 'delete', 'models', 0, 'ns/model2', '1.1.1.1', '', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}],[2,{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}],[3,{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}]]}
]`,
		},
		"TestActivityLogStore_BatchCreateAndFind/FindByTimeAfter_all": {
			"default": `[
{"columns":["count"],"rows":[[3]],"sql_ref":"selectActivityLogs_e9afcfb"},
{"sql_ref":"selectActivityLogs_5a26fca","columns_ref":"activityLogsFields_c59598b","rows":[[3,"uuid1","user1","","delete","models",0,"ns/model2","1.1.1.1","",{"time":"2026-11-04T18:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}],[2,"uuid2","user2","","update","datasets",0,"ns/ds1","2.2.2.2","",{"time":"2026-11-04T17:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}],[1,"uuid1","user1","","create","models",0,"ns/model1","1.1.1.1","",{"time":"2026-11-04T16:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}]]}
]`,
		},
		"TestActivityLogStore_BatchCreateAndFind/FindByTimeAfter_filter": {
			"default": `[
{"columns":["count"],"rows":[[2]],"sql_ref":"selectActivityLogs_e9afcfb"},
{"sql_ref":"selectActivityLogs_5a26fca","columns_ref":"activityLogsFields_c59598b","rows":[[3,"uuid1","user1","","delete","models",0,"ns/model2","1.1.1.1","",{"time":"2026-11-04T18:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}],[2,"uuid2","user2","","update","datasets",0,"ns/ds1","2.2.2.2","",{"time":"2026-11-04T17:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}]]}
]`,
		},
		"TestActivityLogStore_BatchCreateAndFind/FindByTimeAfter_pagination": {
			"default": `[
{"columns":["count"],"rows":[[3]],"sql_ref":"selectActivityLogs_e9afcfb"},
{"sql":"SELECT \"activity_log\".\"id\", \"activity_log\".\"user_uuid\", \"activity_log\".\"username\", \"activity_log\".\"auth_type\", \"activity_log\".\"action\", \"activity_log\".\"resource_type\", \"activity_log\".\"resource_id\", \"activity_log\".\"resource_name\", \"activity_log\".\"ip_address\", \"activity_log\".\"user_agent\", \"activity_log\".\"operation_time\", \"activity_log\".\"created_at\", \"activity_log\".\"updated_at\" FROM \"activity_logs\" AS \"activity_log\" WHERE (operation_time > '{{timestamp}}') ORDER BY \"operation_time\" DESC LIMIT 1","rows":[[3,"uuid1","user1","","delete","models",0,"ns/model2","1.1.1.1","",{"time":"2026-11-04T18:18:38Z"},{"time":"2026-11-04T17:18:38.595186Z"},{"time":"2026-11-04T17:18:38.595186Z"}]],"columns_ref":"activityLogsFields_c59598b"}
]`,
		},
		"TestActivityLogStore_BatchCreateAndFind/FindByTimeAfter_empty": {
			"default": `[
{"columns":["count"],"rows":[[0]],"sql_ref":"selectActivityLogs_e9afcfb"},
{"sql_ref":"selectActivityLogs_5a26fca","columns_ref":"activityLogsFields_c59598b"}
]`,
		},
		"TestActivityLogStore_BatchCreateAndFind/BatchCreate_empty": {
			"default": `[

]`,
		},
	},
})
