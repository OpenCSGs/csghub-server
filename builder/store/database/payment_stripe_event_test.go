package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestPaymentStripeEventStore_CURD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPaymentStripeEvent)
	ctx := context.TODO()

	store := database.NewPaymentStripeEventStoreWithDB(db)

	event := database.PaymentStripeEvent{
		EventID:   "event_1234567890",
		EventType: "charge.succeeded",
		EventBody: `{"id": "event_1234567890", "type": "charge.succeeded"}`,
	}

	res, err := store.Create(ctx, event)
	require.Nil(t, err)
	require.Equal(t, event.EventID, res.EventID)

	res, err = store.Get(ctx, event.EventID)
	require.Nil(t, err)
	require.Equal(t, event.EventID, res.EventID)
	require.Equal(t, event.EventType, res.EventType)
	require.Equal(t, event.EventBody, res.EventBody)

}

// sqlFixturesPaymentStripeEvent shares exact SQL and columns and decodes only the selected test.
var sqlFixturesPaymentStripeEvent = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestPaymentStripeEventStore_CURD": {
			"default": `[
{"sql":"INSERT INTO \"payment_stripe_events\" (\"id\", \"event_id\", \"event_type\", \"created_at\", \"updated_at\", \"event_body\") VALUES (DEFAULT, 'event_1234567890', 'charge.succeeded', DEFAULT, DEFAULT, '{\"id\": \"event_1234567890\", \"type\": \"charge.succeeded\"}') RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:45.519124Z"},{"time":"2026-11-04T17:18:45.519124Z"}]]},
{"sql":"SELECT \"payment_stripe_event\".\"id\", \"payment_stripe_event\".\"event_id\", \"payment_stripe_event\".\"event_type\", \"payment_stripe_event\".\"created_at\", \"payment_stripe_event\".\"updated_at\", \"payment_stripe_event\".\"event_body\" FROM \"payment_stripe_events\" AS \"payment_stripe_event\" WHERE (event_id = 'event_1234567890')","columns":["id","event_id","event_type","created_at","updated_at","event_body"],"rows":[[1,"event_1234567890","charge.succeeded",{"time":"2026-11-04T17:18:45.519124Z"},{"time":"2026-11-04T17:18:45.519124Z"},"{\"id\": \"event_1234567890\", \"type\": \"charge.succeeded\"}"]]}
]`,
		},
	},
})
