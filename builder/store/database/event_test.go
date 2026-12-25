package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestEventStore_Save(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesEvent)
	ctx := context.TODO()

	store := database.NewEventStoreWithDB(db)
	err := store.Save(ctx, database.Event{
		Module: "m1",
	})
	require.Nil(t, err)
	event := &database.Event{}
	err = db.Core.NewSelect().Model(event).Where("module=?", "m1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "m1", event.Module)

	err = store.BatchSave(ctx, []database.Event{
		{Module: "m2"},
		{Module: "m3"},
	})
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(event).Where("module=?", "m2").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "m2", event.Module)
	err = db.Core.NewSelect().Model(event).Where("module=?", "m3").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "m3", event.Module)

}

// sqlFixturesEvent shares exact SQL and columns and decodes only the selected test.
var sqlFixturesEvent = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"eventsFields_5066baf": {"id", "module", "event_id", "value", "client_id", "client_ip", "created_at", "extension"},
	},
	Tests: map[string]map[string]string{
		"TestEventStore_Save": {
			"default": `[
{"sql":"INSERT INTO \"events\" (\"id\", \"module\", \"event_id\", \"value\", \"client_id\", \"client_ip\", \"created_at\", \"extension\") VALUES (DEFAULT, 'm1', '', '', '', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[1,{"time":"2026-11-04T17:18:42.806137Z"}]]},
{"sql":"SELECT \"event\".\"id\", \"event\".\"module\", \"event\".\"event_id\", \"event\".\"value\", \"event\".\"client_id\", \"event\".\"client_ip\", \"event\".\"created_at\", \"event\".\"extension\" FROM \"events\" AS \"event\" WHERE (module='m1')","rows":[[1,"m1","","","","",{"time":"2026-11-04T17:18:42.806137Z"},""]],"columns_ref":"eventsFields_5066baf"},
{"sql":"INSERT INTO \"events\" (\"id\", \"module\", \"event_id\", \"value\", \"client_id\", \"client_ip\", \"created_at\", \"extension\") VALUES (DEFAULT, 'm2', '', '', '', '', DEFAULT, ''), (DEFAULT, 'm3', '', '', '', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[
  [2,{"time":"2026-11-04T17:18:42.806137Z"}],
  [3,{"time":"2026-11-04T17:18:42.806137Z"}]
]},
{"sql":"SELECT \"event\".\"id\", \"event\".\"module\", \"event\".\"event_id\", \"event\".\"value\", \"event\".\"client_id\", \"event\".\"client_ip\", \"event\".\"created_at\", \"event\".\"extension\" FROM \"events\" AS \"event\" WHERE (module='m2')","rows":[[2,"m2","","","","",{"time":"2026-11-04T17:18:42.806137Z"},""]],"columns_ref":"eventsFields_5066baf"},
{"sql":"SELECT \"event\".\"id\", \"event\".\"module\", \"event\".\"event_id\", \"event\".\"value\", \"event\".\"client_id\", \"event\".\"client_ip\", \"event\".\"created_at\", \"event\".\"extension\" FROM \"events\" AS \"event\" WHERE (module='m3')","rows":[[3,"m3","","","","",{"time":"2026-11-04T17:18:42.806137Z"},""]],"columns_ref":"eventsFields_5066baf"}
]`,
		},
	},
})
