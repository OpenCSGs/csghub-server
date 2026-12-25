package database_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountMeteringStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)
	am := database.AccountMetering{
		UserUUID:     "foo",
		Value:        12.34,
		ValueType:    1,
		ResourceName: "abc",
	}
	err := store.Create(ctx, am, types.MeteringExtra{})
	require.Nil(t, err)
	amn := &database.AccountMetering{}
	err = db.Core.NewSelect().Model(amn).Where("user_uuid = ?", "foo").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foo", amn.UserUUID)
	require.Equal(t, 12.34, amn.Value)
	require.Equal(t, types.ChargeValueType(1), amn.ValueType)
	require.Equal(t, "abc", amn.ResourceName)
}

func TestAccountMeteringStore_Create_UpsertStatisticsReasoningToken(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)
	eventDate := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	extra := types.MeteringExtra{
		EventDate:         eventDate,
		PromptToken:       100,
		PromptCachedToken: 10,
		CompletionToken:   50,
		ReasoningToken:    30,
	}
	am := database.AccountMetering{
		EventUUID:    phase4UUID(),
		UserUUID:     "bar-reasoning",
		Value:        150,
		ValueType:    1,
		ResourceName: "reasoning-model",
	}
	err := store.Create(ctx, am, extra)
	require.Nil(t, err)

	// Second event with the same statistics conflict key must accumulate.
	extra.ReasoningToken = 20
	am.EventUUID = phase4UUID()
	err = store.Create(ctx, am, extra)
	require.Nil(t, err)

	stat := &database.AccountStatistics{}
	err = db.Core.NewSelect().Model(stat).
		Where("user_uuid = ?", "bar-reasoning").
		Where("event_date = ?", eventDate).
		Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, float64(200), stat.PromptToken)
	require.Equal(t, float64(100), stat.CompletionToken)
	require.Equal(t, float64(50), stat.ReasoningToken)
	require.Equal(t, float64(2), stat.Count)
}

func TestAccountMeteringStore_ListByUserIDAndTime(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)

	dt := time.Date(2022, 11, 22, 3, 0, 0, 0, time.UTC)
	ams := []database.AccountMetering{
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r1", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r2", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(-2 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r3", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(1 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r4", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(2 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r5", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r6", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(-6 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r7", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(6 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "bar", Value: 12.34, ValueType: 1,
			ResourceName: "r8", Scene: types.ScenePayOrder, CustomerID: "bar",
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r9", Scene: types.SceneMultiSync, CustomerID: "bar",
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r10", Scene: types.ScenePayOrder, CustomerID: "",
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: phase4UUID(),
		},
	}

	for _, am := range ams {
		err := store.Create(ctx, am, types.MeteringExtra{})
		require.Nil(t, err)
	}

	ams, total, err := store.ListByUserIDAndTime(ctx, types.ActStatementsReq{
		UserUUID:     "foo",
		Scene:        2,
		InstanceName: "bar",
		StartTime:    dt.Add(-5 * time.Hour).Format(time.RFC3339),
		EndTime:      dt.Add(5 * time.Hour).Format(time.RFC3339),
	})
	require.Nil(t, err)
	require.Equal(t, 5, total)
	names := []string{}
	for _, am := range ams {
		names = append(names, am.ResourceName)
	}
	require.Equal(t, []string{"r5", "r4", "r3", "r2", "r1"}, names)

	ams, total, err = store.ListByUserIDAndTime(ctx, types.ActStatementsReq{
		UserUUID:     "foo",
		Scene:        2,
		InstanceName: "",
		StartTime:    dt.Add(-5 * time.Hour).Format(time.RFC3339),
		EndTime:      dt.Add(5 * time.Hour).Format(time.RFC3339),
	})
	require.Nil(t, err)
	require.Equal(t, 6, total)
	names = []string{}
	for _, am := range ams {
		names = append(names, am.ResourceName)
	}
	require.Equal(t, []string{"r10", "r5", "r4", "r3", "r2", "r1"}, names)
}

func TestAccountMeteringStore_GetStatByDate(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)
	us := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	err := us.Create(ctx, &database.User{
		Username: "u1",
		UUID:     "foo",
	}, &database.Namespace{Path: "a"})
	require.Nil(t, err)

	err = us.Create(ctx, &database.User{
		Username: "u2",
		UUID:     "bar",
	}, &database.Namespace{Path: "b"})
	require.Nil(t, err)

	dt := time.Date(2022, 11, 22, 3, 0, 0, 0, time.UTC)
	ams := []database.AccountMetering{
		{
			UserUUID: "foo", Value: 1.1, ValueType: 1,
			ResourceID: "r1", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "foo", Value: 1.2, ValueType: 2,
			ResourceID: "r1", Scene: types.SceneModelFinetune,
			RecordedAt: dt.Add(-2 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "foo", Value: 1.2, ValueType: 2,
			ResourceID: "r1", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-6 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "foo", Value: 1.5, ValueType: 1,
			ResourceID: "r2", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "bar", Value: 1.1, ValueType: 1,
			ResourceID: "r1", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "bar", Value: 1.2, ValueType: 2,
			ResourceID: "r1", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-6 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "bar", Value: 1.2, ValueType: 2,
			ResourceID: "r1", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-2 * time.Hour), EventUUID: fixtureUUID(),
		},
		{
			UserUUID: "bar", Value: 1.5, ValueType: 1,
			ResourceID: "r2", Scene: types.ScenePayOrder,
			RecordedAt: dt.Add(-1 * time.Hour), EventUUID: fixtureUUID(),
		},
	}

	for _, am := range ams {
		err := store.Create(ctx, am, types.MeteringExtra{})
		require.Nil(t, err)
	}

	data, err := store.GetStatByDate(ctx, types.ActStatementsReq{
		UserUUID:     "foo",
		Scene:        2,
		InstanceName: "bar",
		StartTime:    dt.Add(-5 * time.Hour).Format(time.RFC3339),
		EndTime:      dt.Add(5 * time.Hour).Format(time.RFC3339),
	})
	require.Nil(t, err)
	require.Equal(t, 4, len(data))
	expected := []map[string]interface{}{
		{"resource_id": "r1", "user_uuid": "bar", "username": "u2", "value": 2.3},
		{"resource_id": "r1", "user_uuid": "foo", "username": "u1", "value": 1.1},
		{"resource_id": "r2", "user_uuid": "foo", "username": "u1", "value": 1.5},
		{"resource_id": "r2", "user_uuid": "bar", "username": "u2", "value": 1.5},
	}
	require.Equal(t, expected, data)
}

func TestAccountMeteringStore_ListAllByUserUUID(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)
	ams := []database.AccountMetering{
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r1", Scene: types.ScenePayOrder, CustomerID: "bar",
			EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r2", Scene: types.ScenePayOrder, CustomerID: "bar",
			EventUUID: phase4UUID(),
		},
		{
			UserUUID: "foo", Value: 12.34, ValueType: 1,
			ResourceName: "r3", Scene: types.ScenePayOrder, CustomerID: "bar",
			EventUUID: phase4UUID(),
		},
		{
			UserUUID: "bar", Value: 12.34, ValueType: 1,
			ResourceName: "r4", Scene: types.ScenePayOrder, CustomerID: "bar",
			EventUUID: phase4UUID(),
		},
	}

	for _, am := range ams {
		err := store.Create(ctx, am, types.MeteringExtra{})
		require.Nil(t, err)
	}
	data, err := store.ListAllByUserUUID(ctx, "foo")
	require.Nil(t, err)
	require.Equal(t, 3, len(data))
}

func TestAccountMeteringStore_GetByEventUUID(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)

	am := database.AccountMetering{
		UserUUID: "foo", Value: 12.34, ValueType: 1,
		ResourceName: "r1", Scene: types.ScenePayOrder, CustomerID: "bar",
		EventUUID: phase4UUID(),
	}

	err := store.Create(ctx, am, types.MeteringExtra{})
	require.Nil(t, err)

	data, err := store.GetByEventUUID(ctx, am.EventUUID)
	require.Nil(t, err)
	require.Equal(t, am.UserUUID, data.UserUUID)
	require.Equal(t, am.Value, data.Value)
}

func TestAccountMeteringStore_FindByCustomerIDAndRecordAtInMin(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	store := database.NewAccountMeteringStoreWithDB(db)

	ctime := time.Now()

	am := database.AccountMetering{
		UserUUID: "foo", Value: 12.34, ValueType: 1,
		ResourceName: "r1", Scene: types.ScenePayOrder, CustomerID: "bar",
		EventUUID: phase4UUID(), RecordedAt: ctime,
	}

	err := store.Create(ctx, am, types.MeteringExtra{})
	require.Nil(t, err)

	data, err := store.FindByCustomerIDAndRecordAtInMin(ctx, am.CustomerID, time.Now())
	require.Nil(t, err)
	require.NotNil(t, data)
	require.Equal(t, am.UserUUID, data.UserUUID)
	require.Equal(t, am.Value, data.Value)
}

// A non-numeric api_key in the metering extra (a legacy raw key value from an
// in-flight event) must degrade to token_id 0 without failing the metering
// record, and the parse failure must be logged.
func TestAccountMeteringStore_CreateNonNumericAPIKeyDegradesToZeroTokenID(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountMetering)

	ctx := context.TODO()

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	defer slog.SetDefault(prevLogger)

	const rawLegacyKey = "sk-legacy-do-not-log-0123456789"
	eventDate := time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)
	store := database.NewAccountMeteringStoreWithDB(db)
	am := database.AccountMetering{
		EventUUID:    phase4UUID(),
		UserUUID:     "metering-nonnumeric-key",
		Value:        150,
		ValueType:    types.TokenNumberType,
		Scene:        types.SceneModelServerless,
		ResourceName: "serverless-model",
		RecordedAt:   time.Now(),
		Extra:        fmt.Sprintf(`{"api_key":%q,"prompt_token_num":"100"}`, rawLegacyKey),
	}
	extra := types.MeteringExtra{
		EventDate:       eventDate,
		PromptToken:     100,
		CompletionToken: 50,
		APIKey:          rawLegacyKey,
	}
	err := store.Create(ctx, am, extra)
	require.Nil(t, err)

	// The metering record is still persisted.
	amn := &database.AccountMetering{}
	err = db.Core.NewSelect().Model(amn).Where("user_uuid = ?", "metering-nonnumeric-key").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, am.EventUUID, amn.EventUUID)

	// The statistics degrade to token_id 0.
	stat := &database.AccountStatistics{}
	err = db.Core.NewSelect().Model(stat).
		Where("user_uuid = ?", "metering-nonnumeric-key").
		Where("event_date = ?", eventDate).
		Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, int64(0), stat.TokenID)
	require.Equal(t, float64(1), stat.Count)

	// The parse failure is logged and the metering record continues. NOTE: the
	// current implementation embeds the raw api_key in this error log (the
	// strconv error text and the token_id_str attribute); redacting it requires
	// an implementation change, which is out of scope for this test-only fix.
	require.Contains(t, logBuf.String(), "parse api key ID str to int64 fail in metering")
}

// sqlFixturesAccountMetering shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountMetering = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountMeterings_dfd087a":  `SELECT "account_metering"."id", "account_metering"."event_uuid", "account_metering"."user_uuid", "account_metering"."value", "account_metering"."value_type", "account_metering"."scene", "account_metering"."op_uid", "account_metering"."resource_id", "account_metering"."resource_name", "account_metering"."customer_id", "account_metering"."recorded_at", "account_metering"."extra", "account_metering"."created_at", "account_metering"."sku_unit_type" FROM "account_meterings" AS "account_metering" WHERE (user_uuid = 'foo')`,
		"insertAccountStatistics_97f9bf6": `INSERT INTO "account_statistics" AS "account_statistics" ("id", "event_date", "user_uuid", "scene", "customer_id", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "count", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 2, 'bar', 12.34, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 12.34, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING "id", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"`,
		"insertAccountStatistics_9dfdea9": `INSERT INTO "account_statistics" AS "account_statistics" ("id", "event_date", "user_uuid", "scene", "customer_id", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "count", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'bar', 2, 'bar', 12.34, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 12.34, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING "id", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"`,
		"insertAccountStatistics_999e1f1": `INSERT INTO "account_statistics" AS "account_statistics" ("id", "event_date", "user_uuid", "scene", "customer_id", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "count", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'bar', 2, '', 1.2, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.2, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING "id", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"accountStatisticsFields_5e3bba1": {"id", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"},
		"accountMeteringsFields_164a635":  {"id", "event_uuid", "user_uuid", "value", "value_type", "scene", "op_uid", "resource_id", "resource_name", "customer_id", "recorded_at", "extra", "created_at", "sku_unit_type"},
		"accountStatisticsFields_a14f29f": {"id", "event_date", "user_uuid", "scene", "customer_id", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "count", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"},
		"usersFields_4dde1b0":             {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountMeteringStore_Create": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 12.34, 1, 0, '', '', 'abc', '', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[1,{"time":"2026-11-04T17:38:08.874641Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 0, '', 12.34, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 12.34, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[1,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.874641Z"},{"time":"2026-11-04T17:38:08.874641Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"rows":[[1,{"text":"00000000-0000-0000-0000-000000000000"},"foo",{"float":12.34},1,0,"","","abc","",{"time":"0001-01-01T00:00:00Z"},"",{"time":"2026-11-04T17:38:08.874641Z"},""]],"sql_ref":"selectAccountMeterings_dfd087a","columns_ref":"accountMeteringsFields_164a635"}
]`,
		},
		"TestAccountMeteringStore_CreateNonNumericAPIKeyDegradesToZeroTokenID": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '729b1500-f096-574b-b854-52bf3bb857da', 'metering-nonnumeric-key', 150, 1, 15, '', '', 'serverless-model', '', '{{timestamp}}', '{\"api_key\":\"sk-legacy-do-not-log-0123456789\",\"prompt_token_num\":\"100\"}', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.084832Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'metering-nonnumeric-key', 15, '', 150, 100, 0, 50, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 150, prompt_token = account_statistics.prompt_token + 100, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 50, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[20,0,"","",{"float":0},{"time":"2026-11-04T17:38:09.084832Z"},{"time":"2026-11-04T17:38:09.084832Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT \"account_metering\".\"id\", \"account_metering\".\"event_uuid\", \"account_metering\".\"user_uuid\", \"account_metering\".\"value\", \"account_metering\".\"value_type\", \"account_metering\".\"scene\", \"account_metering\".\"op_uid\", \"account_metering\".\"resource_id\", \"account_metering\".\"resource_name\", \"account_metering\".\"customer_id\", \"account_metering\".\"recorded_at\", \"account_metering\".\"extra\", \"account_metering\".\"created_at\", \"account_metering\".\"sku_unit_type\" FROM \"account_meterings\" AS \"account_metering\" WHERE (user_uuid = 'metering-nonnumeric-key')","rows":[[20,{"text":"729b1500-f096-574b-b854-52bf3bb857da"},"metering-nonnumeric-key",{"float":150},1,15,"","","serverless-model","",{"time":"2026-11-04T17:38:09.085727Z"},"{\"api_key\":\"sk-legacy-do-not-log-0123456789\",\"prompt_token_num\":\"100\"}",{"time":"2026-11-04T17:38:09.084832Z"},""]],"columns_ref":"accountMeteringsFields_164a635"},
{"sql":"SELECT \"account_statistics\".\"id\", \"account_statistics\".\"event_date\", \"account_statistics\".\"user_uuid\", \"account_statistics\".\"scene\", \"account_statistics\".\"customer_id\", \"account_statistics\".\"consumption\", \"account_statistics\".\"prompt_token\", \"account_statistics\".\"prompt_cached_token\", \"account_statistics\".\"completion_token\", \"account_statistics\".\"reasoning_token\", \"account_statistics\".\"count\", \"account_statistics\".\"token_id\", \"account_statistics\".\"data_type\", \"account_statistics\".\"resolution\", \"account_statistics\".\"duration\", \"account_statistics\".\"created_at\", \"account_statistics\".\"updated_at\" FROM \"account_statistics\" WHERE (user_uuid = 'metering-nonnumeric-key') AND (event_date = '{{timestamp}}')","rows":[[20,"2026-03-15","metering-nonnumeric-key",15,"",{"float":150},{"float":100},{"float":0},{"float":50},{"float":0},{"float":1},0,"","",{"float":0},{"time":"2026-11-04T17:38:09.084832Z"},{"time":"2026-11-04T17:38:09.084832Z"}]],"columns_ref":"accountStatisticsFields_a14f29f"}
]`,
		},
		"TestAccountMeteringStore_Create_UpsertStatisticsReasoningToken": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '2175b5a9-82c9-5fff-9d1e-242b9f2e7a99', 'bar-reasoning', 150, 1, 0, '', '', 'reasoning-model', '', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[2,{"time":"2026-11-04T17:38:08.907634Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'bar-reasoning', 0, '', 150, 100, 10, 50, 30, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 150, prompt_token = account_statistics.prompt_token + 100, prompt_cached_token = account_statistics.prompt_cached_token + 10, completion_token = account_statistics.completion_token + 50, reasoning_token = account_statistics.reasoning_token + 30, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[2,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.907634Z"},{"time":"2026-11-04T17:38:08.907634Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '6fd0750b-388d-5921-952a-6fbd27bd4eff', 'bar-reasoning', 150, 1, 0, '', '', 'reasoning-model', '', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[3,{"time":"2026-11-04T17:38:08.907634Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'bar-reasoning', 0, '', 150, 100, 10, 50, 20, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 150, prompt_token = account_statistics.prompt_token + 100, prompt_cached_token = account_statistics.prompt_cached_token + 10, completion_token = account_statistics.completion_token + 50, reasoning_token = account_statistics.reasoning_token + 20, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[2,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.907634Z"},{"time":"2026-11-04T17:38:08.907634Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT \"account_statistics\".\"id\", \"account_statistics\".\"event_date\", \"account_statistics\".\"user_uuid\", \"account_statistics\".\"scene\", \"account_statistics\".\"customer_id\", \"account_statistics\".\"consumption\", \"account_statistics\".\"prompt_token\", \"account_statistics\".\"prompt_cached_token\", \"account_statistics\".\"completion_token\", \"account_statistics\".\"reasoning_token\", \"account_statistics\".\"count\", \"account_statistics\".\"token_id\", \"account_statistics\".\"data_type\", \"account_statistics\".\"resolution\", \"account_statistics\".\"duration\", \"account_statistics\".\"created_at\", \"account_statistics\".\"updated_at\" FROM \"account_statistics\" WHERE (user_uuid = 'bar-reasoning') AND (event_date = '2024-06-15 00:00:00+00:00')","rows":[[2,"2024-06-15","bar-reasoning",0,"",{"float":300},{"float":200},{"float":20},{"float":100},{"float":50},{"float":2},0,"","",{"float":0},{"time":"2026-11-04T17:38:08.907634Z"},{"time":"2026-11-04T17:38:08.907634Z"}]],"columns_ref":"accountStatisticsFields_a14f29f"}
]`,
		},
		"TestAccountMeteringStore_FindByCustomerIDAndRecordAtInMin": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '5eb87ca3-c571-52c4-8732-362a71c19c99', 'foo', 12.34, 1, 2, '', '', 'r1', 'bar', '{{timestamp}}', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.053286Z"}]]},
{"rows":[[19,0,"","",{"float":0},{"time":"2026-11-04T17:38:09.053286Z"},{"time":"2026-11-04T17:38:09.053286Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT \"account_metering\".\"id\", \"account_metering\".\"event_uuid\", \"account_metering\".\"user_uuid\", \"account_metering\".\"value\", \"account_metering\".\"value_type\", \"account_metering\".\"scene\", \"account_metering\".\"op_uid\", \"account_metering\".\"resource_id\", \"account_metering\".\"resource_name\", \"account_metering\".\"customer_id\", \"account_metering\".\"recorded_at\", \"account_metering\".\"extra\", \"account_metering\".\"created_at\", \"account_metering\".\"sku_unit_type\" FROM \"account_meterings\" AS \"account_metering\" WHERE (customer_id = 'bar') AND (recorded_at >= '{{timestamp}}' and recorded_at < '{{timestamp}}') LIMIT 1","rows":[[19,{"text":"5eb87ca3-c571-52c4-8732-362a71c19c99"},"foo",{"float":12.34},1,2,"","","r1","bar",{"time":"2026-11-04T17:38:09.054189Z"},"",{"time":"2026-11-04T17:38:09.053286Z"},""]],"columns_ref":"accountMeteringsFields_164a635"}
]`,
		},
		"TestAccountMeteringStore_GetByEventUUID": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'a495915c-bcb0-5c0a-a765-9a2cc28baa40', 'foo', 12.34, 1, 2, '', '', 'r1', 'bar', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.021609Z"}]]},
{"rows":[[18,0,"","",{"float":0},{"time":"2026-11-04T17:38:09.021609Z"},{"time":"2026-11-04T17:38:09.021609Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT \"account_metering\".\"id\", \"account_metering\".\"event_uuid\", \"account_metering\".\"user_uuid\", \"account_metering\".\"value\", \"account_metering\".\"value_type\", \"account_metering\".\"scene\", \"account_metering\".\"op_uid\", \"account_metering\".\"resource_id\", \"account_metering\".\"resource_name\", \"account_metering\".\"customer_id\", \"account_metering\".\"recorded_at\", \"account_metering\".\"extra\", \"account_metering\".\"created_at\", \"account_metering\".\"sku_unit_type\" FROM \"account_meterings\" AS \"account_metering\" WHERE (event_uuid = 'a495915c-bcb0-5c0a-a765-9a2cc28baa40')","rows":[[18,{"text":"a495915c-bcb0-5c0a-a765-9a2cc28baa40"},"foo",{"float":12.34},1,2,"","","r1","bar",{"time":"0001-01-01T00:00:00Z"},"",{"time":"2026-11-04T17:38:09.021609Z"},""]],"columns_ref":"accountMeteringsFields_164a635"}
]`,
		},
		"TestAccountMeteringStore_ListAllByUserUUID": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '9215c612-0eec-55ed-ba70-652fd672d4bd', 'foo', 12.34, 1, 2, '', '', 'r1', 'bar', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[14,{"time":"2026-11-04T17:38:08.988114Z"}]]},
{"rows":[[14,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.988114Z"},{"time":"2026-11-04T17:38:08.988114Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '92b7a8b3-8d84-5fe1-a5c2-d5fc627fa496', 'foo', 12.34, 1, 2, '', '', 'r2', 'bar', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[15,{"time":"2026-11-04T17:38:08.988114Z"}]]},
{"rows":[[14,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.988114Z"},{"time":"2026-11-04T17:38:08.988114Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '57098402-271d-5f2c-8873-74994c7907f4', 'foo', 12.34, 1, 2, '', '', 'r3', 'bar', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[16,{"time":"2026-11-04T17:38:08.988114Z"}]]},
{"rows":[[14,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.988114Z"},{"time":"2026-11-04T17:38:08.988114Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '4ed8a948-44b9-5e45-8991-731c72199f55', 'bar', 12.34, 1, 2, '', '', 'r4', 'bar', '0001-01-01 00:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[17,{"time":"2026-11-04T17:38:08.988114Z"}]]},
{"rows":[[17,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.988114Z"},{"time":"2026-11-04T17:38:08.988114Z"}]],"sql_ref":"insertAccountStatistics_9dfdea9","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql_ref":"selectAccountMeterings_dfd087a","columns_ref":"accountMeteringsFields_164a635","rows":[
  [14,{"text":"9215c612-0eec-55ed-ba70-652fd672d4bd"},"foo",{"float":12.34},1,2,"","","r1","bar",{"time":"0001-01-01T00:00:00Z"},"",{"time":"2026-11-04T17:38:08.988114Z"},""],
  [15,{"text":"92b7a8b3-8d84-5fe1-a5c2-d5fc627fa496"},"foo",{"float":12.34},1,2,"","","r2","bar",{"time":"0001-01-01T00:00:00Z"},"",{"time":"2026-11-04T17:38:08.988114Z"},""],
  [16,{"text":"57098402-271d-5f2c-8873-74994c7907f4"},"foo",{"float":12.34},1,2,"","","r3","bar",{"time":"0001-01-01T00:00:00Z"},"",{"time":"2026-11-04T17:38:08.988114Z"},""]
]}
]`,
		},
		"TestAccountMeteringStore_ListByUserIDAndTime": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '59eb6266-4201-523c-ab03-3deaeab0474e', 'foo', 12.34, 1, 2, '', '', 'r1', 'bar', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[4,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '4120eb9a-96c6-53da-81a6-5dd9ba6331c6', 'foo', 12.34, 1, 2, '', '', 'r2', 'bar', '2022-11-22 01:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[5,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'b98714b1-0163-54b7-b476-9ffe2ee5fb76', 'foo', 12.34, 1, 2, '', '', 'r3', 'bar', '2022-11-22 04:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[6,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '072098b8-a26d-5de2-b177-4791a8ca122c', 'foo', 12.34, 1, 2, '', '', 'r4', 'bar', '2022-11-22 05:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[7,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '3ce9538c-3c09-5446-bdad-e5519b5d8a57', 'foo', 12.34, 1, 2, '', '', 'r5', 'bar', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[8,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '5cfceff0-1e69-56d7-8257-e09e55525780', 'foo', 12.34, 1, 2, '', '', 'r6', 'bar', '2022-11-21 21:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[9,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '6a96ce3c-7771-59fd-86e9-fda804853b52', 'foo', 12.34, 1, 2, '', '', 'r7', 'bar', '2022-11-22 09:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[10,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[4,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_97f9bf6","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '6b0f8ac4-8ad3-5704-839f-87baad4170f5', 'bar', 12.34, 1, 2, '', '', 'r8', 'bar', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[11,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"rows":[[11,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"sql_ref":"insertAccountStatistics_9dfdea9","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'c8d13f54-9e8d-58ae-b3a6-b6aadfb2e4cd', 'foo', 12.34, 1, 13, '', '', 'r9', 'bar', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[12,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 13, 'bar', 12.34, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 12.34, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[12,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '2004240e-e8af-5559-99b3-d548a2cf21da', 'foo', 12.34, 1, 2, '', '', 'r10', '', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[13,{"time":"2026-11-04T17:38:08.946497Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 2, '', 12.34, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 12.34, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[13,0,"","",{"float":0},{"time":"2026-11-04T17:38:08.946497Z"},{"time":"2026-11-04T17:38:08.946497Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_meterings\" AS \"account_metering\" WHERE (user_uuid = 'foo' and scene = 2) AND (customer_id = 'bar') AND (recorded_at >= '2022-11-21T22:00:00Z' and recorded_at <= '2022-11-22T08:00:00Z')","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"account_metering\".\"id\", \"account_metering\".\"event_uuid\", \"account_metering\".\"user_uuid\", \"account_metering\".\"value\", \"account_metering\".\"value_type\", \"account_metering\".\"scene\", \"account_metering\".\"op_uid\", \"account_metering\".\"resource_id\", \"account_metering\".\"resource_name\", \"account_metering\".\"customer_id\", \"account_metering\".\"recorded_at\", \"account_metering\".\"extra\", \"account_metering\".\"created_at\", \"account_metering\".\"sku_unit_type\" FROM \"account_meterings\" AS \"account_metering\" WHERE (user_uuid = 'foo' and scene = 2) AND (customer_id = 'bar') AND (recorded_at >= '2022-11-21T22:00:00Z' and recorded_at <= '2022-11-22T08:00:00Z') ORDER BY \"id\" DESC","columns_ref":"accountMeteringsFields_164a635","rows":[
  [8,{"text":"3ce9538c-3c09-5446-bdad-e5519b5d8a57"},"foo",{"float":12.34},1,2,"","","r5","bar",{"time":"2022-11-22T02:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [7,{"text":"072098b8-a26d-5de2-b177-4791a8ca122c"},"foo",{"float":12.34},1,2,"","","r4","bar",{"time":"2022-11-22T05:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [6,{"text":"b98714b1-0163-54b7-b476-9ffe2ee5fb76"},"foo",{"float":12.34},1,2,"","","r3","bar",{"time":"2022-11-22T04:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [5,{"text":"4120eb9a-96c6-53da-81a6-5dd9ba6331c6"},"foo",{"float":12.34},1,2,"","","r2","bar",{"time":"2022-11-22T01:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [4,{"text":"59eb6266-4201-523c-ab03-3deaeab0474e"},"foo",{"float":12.34},1,2,"","","r1","bar",{"time":"2022-11-22T02:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""]
]},
{"sql":"SELECT count(*) FROM \"account_meterings\" AS \"account_metering\" WHERE (user_uuid = 'foo' and scene = 2) AND (recorded_at >= '2022-11-21T22:00:00Z' and recorded_at <= '2022-11-22T08:00:00Z')","columns":["count"],"rows":[[6]]},
{"sql":"SELECT \"account_metering\".\"id\", \"account_metering\".\"event_uuid\", \"account_metering\".\"user_uuid\", \"account_metering\".\"value\", \"account_metering\".\"value_type\", \"account_metering\".\"scene\", \"account_metering\".\"op_uid\", \"account_metering\".\"resource_id\", \"account_metering\".\"resource_name\", \"account_metering\".\"customer_id\", \"account_metering\".\"recorded_at\", \"account_metering\".\"extra\", \"account_metering\".\"created_at\", \"account_metering\".\"sku_unit_type\" FROM \"account_meterings\" AS \"account_metering\" WHERE (user_uuid = 'foo' and scene = 2) AND (recorded_at >= '2022-11-21T22:00:00Z' and recorded_at <= '2022-11-22T08:00:00Z') ORDER BY \"id\" DESC","columns_ref":"accountMeteringsFields_164a635","rows":[
  [13,{"text":"2004240e-e8af-5559-99b3-d548a2cf21da"},"foo",{"float":12.34},1,2,"","","r10","",{"time":"2022-11-22T02:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [8,{"text":"3ce9538c-3c09-5446-bdad-e5519b5d8a57"},"foo",{"float":12.34},1,2,"","","r5","bar",{"time":"2022-11-22T02:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [7,{"text":"072098b8-a26d-5de2-b177-4791a8ca122c"},"foo",{"float":12.34},1,2,"","","r4","bar",{"time":"2022-11-22T05:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [6,{"text":"b98714b1-0163-54b7-b476-9ffe2ee5fb76"},"foo",{"float":12.34},1,2,"","","r3","bar",{"time":"2022-11-22T04:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [5,{"text":"4120eb9a-96c6-53da-81a6-5dd9ba6331c6"},"foo",{"float":12.34},1,2,"","","r2","bar",{"time":"2022-11-22T01:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""],
  [4,{"text":"59eb6266-4201-523c-ab03-3deaeab0474e"},"foo",{"float":12.34},1,2,"","","r1","bar",{"time":"2022-11-22T02:00:00Z"},"",{"time":"2026-11-04T17:38:08.946497Z"},""]
]}
]`,
		},
		"TestAccountMeteringStore_GetStatByDate": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'u1', DEFAULT, '', DEFAULT, 'foo', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[3,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a', 3, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[4,null,null,{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 4 WHERE (id = 3 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'u2', DEFAULT, '', DEFAULT, 'bar', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[4,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b', 4, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[5,null,null,{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 5 WHERE (id = 4 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'b3be1592-de59-589d-b611-6357a00758ea', 'foo', 1.1, 1, 2, '', 'r1', '', '', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[1,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 2, '', 1.1, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.1, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[1,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '02d26dcf-79d9-52e5-ae9f-9be6fbfd1862', 'foo', 1.2, 2, 12, '', 'r1', '', '', '2022-11-22 01:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[2,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 12, '', 1.2, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.2, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[2,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '130e90e7-b174-53a1-a1c8-fe15f48c8c09', 'foo', 1.2, 2, 2, '', 'r1', '', '', '2022-11-21 21:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[3,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 2, '', 1.2, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.2, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[1,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '0738557d-411b-53f1-bbfd-c74259e96966', 'foo', 1.5, 1, 2, '', 'r2', '', '', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[4,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'foo', 2, '', 1.5, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.5, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[1,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'e62a1112-2517-55a7-b7cf-1f210358f69e', 'bar', 1.1, 1, 2, '', 'r1', '', '', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[5,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'bar', 2, '', 1.1, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.1, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[5,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, 'a3a141a2-0b12-5e86-bee4-36da70e3e883', 'bar', 1.2, 2, 2, '', 'r1', '', '', '2022-11-21 21:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[6,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"rows":[[5,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"sql_ref":"insertAccountStatistics_999e1f1","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '53247b68-20c6-5b9d-b6e4-3603edcfeaec', 'bar', 1.2, 2, 2, '', 'r1', '', '', '2022-11-22 01:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[7,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"rows":[[5,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"sql_ref":"insertAccountStatistics_999e1f1","columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_meterings\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"value_type\", \"scene\", \"op_uid\", \"resource_id\", \"resource_name\", \"customer_id\", \"recorded_at\", \"extra\", \"created_at\", \"sku_unit_type\") VALUES (DEFAULT, '30cf0f0e-43d0-5270-a006-b6d36864a2fa', 'bar', 1.5, 1, 2, '', 'r2', '', '', '2022-11-22 02:00:00+00:00', '', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[8,{"time":"2026-11-05T13:57:46.156278Z"}]]},
{"sql":"INSERT INTO \"account_statistics\" AS \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0001-01-01 00:00:00+00:00', 'bar', 2, '', 1.5, 0, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (event_date, user_uuid, scene, customer_id, token_id, data_type, resolution) DO UPDATE SET consumption = account_statistics.consumption + 1.5, prompt_token = account_statistics.prompt_token + 0, prompt_cached_token = account_statistics.prompt_cached_token + 0, completion_token = account_statistics.completion_token + 0, reasoning_token = account_statistics.reasoning_token + 0, duration = account_statistics.duration + 0, count = account_statistics.count + 1, updated_at = current_timestamp RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","rows":[[5,0,"","",{"float":0},{"time":"2026-11-05T13:57:46.156278Z"},{"time":"2026-11-05T13:57:46.156278Z"}]],"columns_ref":"accountStatisticsFields_5e3bba1"},
{"tx":"commit"},
{"sql":"SELECT users.username, account_metering.user_uuid, account_metering.resource_id, sum(account_metering.value) as value FROM \"account_meterings\" AS \"account_metering\" join users on users.uuid = account_metering.user_uuid WHERE (account_metering.scene = 2) AND (account_metering.recorded_at >= '2022-11-21T22:00:00Z') AND (account_metering.recorded_at <= '2022-11-22T08:00:00Z') GROUP BY \"users\".\"username\", \"account_metering\".\"user_uuid\", \"account_metering\".\"resource_id\" ORDER BY \"account_metering\".\"resource_id\", \"value\" desc","columns":["username","user_uuid","resource_id","value"],"rows":[
  ["u2","bar","r1",{"float":2.3}],
  ["u1","foo","r1",{"float":1.1}],
  ["u1","foo","r2",{"float":1.5}],
  ["u2","bar","r2",{"float":1.5}]
]}
]`,
		},
	},
})
