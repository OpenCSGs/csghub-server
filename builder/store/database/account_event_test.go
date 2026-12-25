package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAccountEventStore_CreateGet(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountEvent)

	ctx := context.TODO()

	as := database.NewAccountEventStoreWithDB(db)

	uid := phase4UUID()
	err := as.Create(ctx, database.AccountEvent{
		EventUUID: uid,
		EventBody: map[string]string{
			"a": "b",
			"c": "d",
		},
		Duplicated: false,
	})
	require.Nil(t, err)

	event, err := as.GetByEventID(ctx, uid)
	require.Nil(t, err)

	require.Equal(t, "b", event.EventBody["a"])
	require.Equal(t, "d", event.EventBody["c"])
	require.False(t, event.Duplicated)
}

// sqlFixturesAccountEvent shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountEvent = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertAccountEvents_5b5f20d": `INSERT INTO "account_events" ("event_uuid", "event_body", "duplicated", "created_at") VALUES ('9250fcf0-9cbe-50f1-92fe-9250cf113582', '"a"=>"b","c"=>"d"', FALSE, DEFAULT) RETURNING "created_at"`,
		"selectAccountEvents_c2dd4c2": `SELECT "account_event"."event_uuid", "account_event"."event_body", "account_event"."duplicated", "account_event"."created_at" FROM "account_events" AS "account_event" WHERE (event_uuid = '9250fcf0-9cbe-50f1-92fe-9250cf113582')`,
	},
	Tests: map[string]map[string]string{
		"TestAccountEventStore_CreateGet": {
			"default": `[
{"alternates":["INSERT INTO \"account_events\" (\"event_uuid\", \"event_body\", \"duplicated\", \"created_at\") VALUES ('9250fcf0-9cbe-50f1-92fe-9250cf113582', '\"c\"=>\"d\",\"a\"=>\"b\"', FALSE, DEFAULT) RETURNING \"created_at\""],"columns":["created_at"],"rows":[[{"time":"2026-11-04T17:38:08.185011Z"}]],"sql_ref":"insertAccountEvents_5b5f20d"},
{"columns":["event_uuid","event_body","duplicated","created_at"],"rows":[[{"text":"9250fcf0-9cbe-50f1-92fe-9250cf113582"},{"text":"\"a\"=>\"b\", \"c\"=>\"d\""},false,{"time":"2026-11-04T17:38:08.185011Z"}]],"sql_ref":"selectAccountEvents_c2dd4c2"}
]`,
			"saas": `[
{"tx":"begin"},
{"alternates":["INSERT INTO \"account_events\" (\"event_uuid\", \"event_body\", \"duplicated\", \"created_at\") VALUES ('9250fcf0-9cbe-50f1-92fe-9250cf113582', '\"c\"=>\"d\",\"a\"=>\"b\"', FALSE, DEFAULT) RETURNING \"created_at\""],"columns":["created_at"],"rows":[[{"time":"2026-11-04T17:39:02.616658Z"}]],"sql_ref":"insertAccountEvents_5b5f20d"},
{"tx":"commit"},
{"columns":["event_uuid","event_body","duplicated","created_at"],"rows":[[{"text":"9250fcf0-9cbe-50f1-92fe-9250cf113582"},{"text":"\"a\"=>\"b\", \"c\"=>\"d\""},false,{"time":"2026-11-04T17:39:02.616658Z"}]],"sql_ref":"selectAccountEvents_c2dd4c2"}
]`,
		},
	},
})
