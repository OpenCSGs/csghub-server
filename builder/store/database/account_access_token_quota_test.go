package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestAccountAccessTokenQuotaStore_Create verifies both persisted quota bounds against an explicit future period.
func TestAccountAccessTokenQuotaStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	// A fixed future period makes the input and returned rows independent of today.
	now := time.Date(2027, time.January, 31, 12, 0, 0, 0, time.UTC)
	quota := &database.AccountAccessTokenQuota{
		APIKey:      "test-api-key-123",
		QuotaType:   types.AccountingQuotaTypeMonthly,
		ValueType:   types.AccountingQuotaValueTypeFee,
		PeriodStart: now.Unix(),
		PeriodEnd:   now.Add(24 * time.Hour).Unix(),
		Usage:       0,
		Quota:       100,
	}

	err := store.Create(ctx, quota)
	require.Nil(t, err)
	require.Greater(t, quota.ID, int64(0))

	stored, err := store.GetByID(ctx, quota.ID)
	require.Nil(t, err)
	require.Equal(t, "test-api-key-123", stored.APIKey)
	require.Equal(t, types.AccountingQuotaTypeMonthly, stored.QuotaType)
	require.Equal(t, quota.PeriodStart, stored.PeriodStart)
	require.Equal(t, quota.PeriodEnd, stored.PeriodEnd)
	assertStoredQuotaCredential(t, ctx, db, quota)
}

func TestAccountAccessTokenQuotaStore_Update(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	quota := &database.AccountAccessTokenQuota{
		APIKey:    "test-api-key-update",
		QuotaType: types.AccountingQuotaTypeMonthly,
		ValueType: types.AccountingQuotaValueTypeFee,
		Usage:     0,
		Quota:     1000,
	}
	err := store.Create(ctx, quota)
	require.Nil(t, err)

	quota.APIKey = "replacement-api-key"
	quota.Usage = 500
	quota.Quota = 2000
	err = store.Update(ctx, quota)
	require.Nil(t, err)

	updated, err := store.GetByID(ctx, quota.ID)
	require.Nil(t, err)
	require.Equal(t, float64(500), updated.Usage)
	require.Equal(t, float64(2000), updated.Quota)
	require.Equal(t, "replacement-api-key", updated.APIKey)
	assertStoredQuotaCredential(t, ctx, db, quota)
}

func TestAccountAccessTokenQuotaStore_GetByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	quota := &database.AccountAccessTokenQuota{
		APIKey:    "test-api-key-get",
		QuotaType: types.AccountingQuotaTypeMonthly,
		ValueType: types.AccountingQuotaValueTypeFee,
		Usage:     100,
		Quota:     500,
	}
	err := store.Create(ctx, quota)
	require.Nil(t, err)

	found, err := store.GetByID(ctx, quota.ID)
	require.Nil(t, err)
	require.Equal(t, "test-api-key-get", found.APIKey)
}

func TestAccountAccessTokenQuotaStore_GetByID_NotFound(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	_, err := store.GetByID(ctx, 99999)
	require.NotNil(t, err)
}

func TestAccountAccessTokenQuotaStore_FindByTokenID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	tokenID := int64(700)
	quota1 := &database.AccountAccessTokenQuota{
		APIKey:    "token-700-a",
		TokenID:   tokenID,
		QuotaType: types.AccountingQuotaTypeMonthly,
		ValueType: types.AccountingQuotaValueTypeFee,
		Usage:     10,
		Quota:     50,
	}
	quota2 := &database.AccountAccessTokenQuota{
		APIKey:    "token-700-b",
		TokenID:   tokenID,
		QuotaType: types.AccountingQuotaTotal,
		ValueType: types.AccountingQuotaValueTypeFee,
		Usage:     20,
		Quota:     100,
	}
	err := store.Create(ctx, quota1)
	require.Nil(t, err)
	err = store.Create(ctx, quota2)
	require.Nil(t, err)

	quotas, err := store.FindByTokenID(ctx, tokenID)
	require.Nil(t, err)
	require.Len(t, quotas, 2)
}

func TestAccountAccessTokenQuotaStore_FindByTokenID_NotFound(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	store := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	quotas, err := store.FindByTokenID(ctx, 99999)
	require.Nil(t, err)
	require.Len(t, quotas, 0)
}

func TestUpdateAPIKeyUsage_ByTokenID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()
	atStore := database.NewAccessTokenStoreWithDB(db)
	quotaStore := database.NewAccountAccessTokenQuotaStoreWithDB(db)

	token := &database.AccessToken{
		GitID:       1234,
		Name:        "usage-token",
		Token:       "usage-token-value",
		UserID:      1,
		Application: types.AccessTokenAppAIGateway,
		NsUUID:      "usage-ns-uuid",
		IsActive:    true,
	}
	quotas := []database.AccountAccessTokenQuota{
		{
			APIKey:    token.Token,
			QuotaType: types.AccountingQuotaTypeMonthly,
			ValueType: types.AccountingQuotaValueTypeFee,
			Quota:     100.0,
		},
		{
			APIKey:    token.Token,
			QuotaType: types.AccountingQuotaTotal,
			ValueType: types.AccountingQuotaValueTypeFee,
			Quota:     500.0,
		},
	}
	err := atStore.Create(ctx, token, quotas)
	require.Nil(t, err)
	require.NotZero(t, token.ID)

	// Refresh the key value so the quota rows' api_key no longer matches the
	// statement input; token_id must still route the usage to these rows.
	newKeyValue := "usage-token-value-refreshed"
	token.Token = newKeyValue
	err = atStore.UpdateToken(ctx, token)
	require.Nil(t, err)

	statement := database.AccountStatement{
		APIKey:  "stale-key-value",
		TokenID: token.ID,
		Value:   -12.5,
	}
	err = db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return database.UpdateAPIKeyUsage(ctx, tx, statement)
	})
	require.Nil(t, err)

	savedQuotas, err := quotaStore.FindByTokenID(ctx, token.ID)
	require.Nil(t, err)
	require.Len(t, savedQuotas, 2)
	for _, quota := range savedQuotas {
		assertStoredQuotaCredential(t, ctx, db, &quota)
		require.Equal(t, newKeyValue, quota.APIKey)
		// Statement values for consumption are negative, so Usage accumulates
		// negatively; consumers apply math.Abs before comparing with Quota.
		require.Equal(t, -12.5, quota.Usage)
		require.NotNil(t, quota.LastUsedAt)
	}
}

func TestUpdateAPIKeyUsage_ZeroTokenIDNoOp(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)

	ctx := context.TODO()

	// Legacy-shaped quota row without a token_id association.
	quota := &database.AccountAccessTokenQuota{
		APIKey:    "legacy-key-value",
		QuotaType: types.AccountingQuotaTypeMonthly,
		ValueType: types.AccountingQuotaValueTypeFee,
		Quota:     100.0,
	}
	err := database.NewAccountAccessTokenQuotaStoreWithDB(db).Create(ctx, quota)
	require.Nil(t, err)

	// Statements without a token_id are ignored: token_id is the only join
	// key used to attribute usage to quota rows, so a TokenID=0 statement
	// must not update anything (including by api_key fallback).
	statement := database.AccountStatement{
		APIKey:  "legacy-key-value",
		TokenID: 0,
		Value:   -3.5,
	}
	err = db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return database.UpdateAPIKeyUsage(ctx, tx, statement)
	})
	require.Nil(t, err)

	stored, err := database.NewAccountAccessTokenQuotaStoreWithDB(db).GetByID(ctx, quota.ID)
	require.Nil(t, err)
	require.Equal(t, 0.0, stored.Usage)
	require.Nil(t, stored.LastUsedAt)
}

// TestUpdateAPIKeyUsage_PreservesRefreshedCredentials checks business outcomes and ordered SQL calls with mocks.
func TestUpdateAPIKeyUsage_PreservesRefreshedCredentials(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountAccessTokenQuota)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tokens := database.NewAccessTokenStoreWithDB(db)
	quotaStore := database.NewAccountAccessTokenQuotaStoreWithDB(db)
	token := &database.AccessToken{
		Name: "usage-concurrent-refresh", Token: "usage-old-key", UserID: 1,
		Application: types.AccessTokenAppAIGateway, TokenType: types.AccessTokenTypeBuiltIn, IsActive: true,
	}
	quotas := []database.AccountAccessTokenQuota{
		{
			APIKey: token.Token, QuotaType: types.AccountingQuotaTypeMonthly,
			ValueType: types.AccountingQuotaValueTypeFee, Usage: -7, Quota: 1000,
			PeriodStart: 1, PeriodEnd: 2, Allocation: "monthly-allocation",
		},
		{
			APIKey: token.Token, QuotaType: types.AccountingQuotaTotal,
			ValueType: types.AccountingQuotaValueTypeToken, Usage: -5, Quota: 2000,
			Allocation: "total-allocation",
		},
	}
	require.NoError(t, tokens.Create(ctx, token, quotas))

	statement := database.AccountStatement{TokenID: token.ID, APIKey: token.Token, Value: -12.5, Consumption: -17}
	token.Token = "usage-new-key"
	require.NoError(t, tokens.UpdateToken(ctx, token))
	refreshed, err := quotaStore.FindByTokenID(ctx, token.ID)
	require.NoError(t, err)
	require.Len(t, refreshed, 2)
	require.NoError(t, db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return database.UpdateAPIKeyUsage(ctx, tx, statement)
	}))

	for _, expected := range refreshed {
		actual, err := quotaStore.GetByID(ctx, expected.ID)
		require.NoError(t, err)
		require.Equal(t, token.Token, actual.APIKey)
		require.Equal(t, expected.EncryptedAPIKey, actual.EncryptedAPIKey)
		require.Equal(t, expected.CredentialVersion, actual.CredentialVersion)
		require.NotNil(t, actual.LastUsedAt)
		if actual.QuotaType == types.AccountingQuotaTypeMonthly {
			require.Equal(t, -12.5, actual.Usage)
			require.LessOrEqual(t, actual.PeriodStart, actual.LastUsedAt.Unix())
			require.GreaterOrEqual(t, actual.PeriodEnd, actual.LastUsedAt.Unix())
		} else {
			require.Equal(t, -22.0, actual.Usage)
			require.Equal(t, expected.PeriodStart, actual.PeriodStart)
			require.Equal(t, expected.PeriodEnd, actual.PeriodEnd)
		}
		// Only metering fields may differ from the post-refresh snapshot.
		preserved := *actual
		preserved.Usage = expected.Usage
		preserved.PeriodStart = expected.PeriodStart
		preserved.PeriodEnd = expected.PeriodEnd
		preserved.LastUsedAt = expected.LastUsedAt
		preserved.UpdatedAt = expected.UpdatedAt
		require.Equal(t, expected, preserved)
	}
	savedToken, err := tokens.GetByID(ctx, token.ID)
	require.NoError(t, err)
	require.Equal(t, token.Token, savedToken.Token)
}

// sqlFixturesAccountAccessTokenQuota shares exact SQL and columns and decodes only the selected test.
//
//nolint:misspell // Recorded credential ciphertext is opaque data, not prose.
var sqlFixturesAccountAccessTokenQuota = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountAccessTokenQuota_12e14b9": `SELECT "account_access_token_quota"."id", "account_access_token_quota"."api_key", "account_access_token_quota"."credential_version", "account_access_token_quota"."quota_type", "account_access_token_quota"."value_type", "account_access_token_quota"."period_start", "account_access_token_quota"."period_end", "account_access_token_quota"."usage", "account_access_token_quota"."quota", "account_access_token_quota"."last_used_at", "account_access_token_quota"."allocation", "account_access_token_quota"."token_id", "account_access_token_quota"."created_at", "account_access_token_quota"."updated_at" FROM "account_access_token_quota" WHERE (id = 10)`,
		"selectAccountAccessTokenQuota_79270ce": `SELECT "account_access_token_quota"."id", "account_access_token_quota"."api_key", "account_access_token_quota"."credential_version", "account_access_token_quota"."quota_type", "account_access_token_quota"."value_type", "account_access_token_quota"."period_start", "account_access_token_quota"."period_end", "account_access_token_quota"."usage", "account_access_token_quota"."quota", "account_access_token_quota"."last_used_at", "account_access_token_quota"."allocation", "account_access_token_quota"."token_id", "account_access_token_quota"."created_at", "account_access_token_quota"."updated_at" FROM "account_access_token_quota" WHERE (id = 11)`,
		"selectAccountAccessTokenQuota_895d088": `SELECT "account_access_token_quota"."id", "account_access_token_quota"."api_key", "account_access_token_quota"."credential_version", "account_access_token_quota"."quota_type", "account_access_token_quota"."value_type", "account_access_token_quota"."period_start", "account_access_token_quota"."period_end", "account_access_token_quota"."usage", "account_access_token_quota"."quota", "account_access_token_quota"."last_used_at", "account_access_token_quota"."allocation", "account_access_token_quota"."token_id", "account_access_token_quota"."created_at", "account_access_token_quota"."updated_at" FROM "account_access_token_quota" WHERE (token_id = 11)`,
		"selectAccountAccessTokenQuota_843bcb0": `SELECT "account_access_token_quota"."id", "account_access_token_quota"."api_key", "account_access_token_quota"."credential_version", "account_access_token_quota"."quota_type", "account_access_token_quota"."value_type", "account_access_token_quota"."period_start", "account_access_token_quota"."period_end", "account_access_token_quota"."usage", "account_access_token_quota"."quota", "account_access_token_quota"."last_used_at", "account_access_token_quota"."allocation", "account_access_token_quota"."token_id", "account_access_token_quota"."created_at", "account_access_token_quota"."updated_at" FROM "account_access_token_quota" WHERE (token_id = 96)`,
	},
	Columns: map[string][]string{
		"accountAccessTokenQuotaFields_3c228d7": {"id", "api_key", "credential_version", "quota_type", "value_type", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "token_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountAccessTokenQuotaStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', 1801396800, 1801483200, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"usage\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\"","columns":["id","usage","last_used_at","allocation","token_id","created_at","updated_at"],"rows":[[10,{"float":0},null,"",0,{"time":"2026-11-04T17:38:08.011511Z"},{"time":"2026-11-04T17:38:08.011511Z"}]]},
{"rows":[[10,"v1:6WXnKrqa6VCNHOIDEyLvhStw3UGgyu-lDNsI-ATbbjs1kNsW9eVhFXouKDU",1,"monthly","fee",1801396800,1801483200,{"float":0},{"float":100},null,"",0,{"time":"2026-11-04T17:38:08.011511Z"},{"time":"2026-11-04T17:38:08.011511Z"}]],"sql_ref":"selectAccountAccessTokenQuota_12e14b9","columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id=10)","rows":[[10,"v1:6WXnKrqa6VCNHOIDEyLvhStw3UGgyu-lDNsI-ATbbjs1kNsW9eVhFXouKDU",1,"monthly","fee",1801396800,1801483200,{"float":0},{"float":100},null,"",0,{"time":"2026-11-04T17:38:08.011511Z"},{"time":"2026-11-04T17:38:08.011511Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"rows":[[10,"v1:6WXnKrqa6VCNHOIDEyLvhStw3UGgyu-lDNsI-ATbbjs1kNsW9eVhFXouKDU",1,"monthly","fee",1801396800,1801483200,{"float":0},{"float":100},null,"",0,{"time":"2026-11-04T17:38:08.011511Z"},{"time":"2026-11-04T17:38:08.011511Z"}]],"sql_ref":"selectAccountAccessTokenQuota_12e14b9","columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestAccountAccessTokenQuotaStore_FindByTokenID": {
			"default": `[
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', DEFAULT, DEFAULT, 10, 50, DEFAULT, DEFAULT, 700, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"last_used_at\", \"allocation\", \"created_at\", \"updated_at\"","columns":["id","period_start","period_end","last_used_at","allocation","created_at","updated_at"],"rows":[[13,0,0,null,"",{"time":"2026-11-04T17:38:08.116122Z"},{"time":"2026-11-04T17:38:08.116122Z"}]]},
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'total', 'fee', DEFAULT, DEFAULT, 20, 100, DEFAULT, DEFAULT, 700, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"last_used_at\", \"allocation\", \"created_at\", \"updated_at\"","columns":["id","period_start","period_end","last_used_at","allocation","created_at","updated_at"],"rows":[[14,0,0,null,"",{"time":"2026-11-04T17:38:08.116122Z"},{"time":"2026-11-04T17:38:08.116122Z"}]]},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (token_id = 700) ORDER BY \"id\" DESC","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [14,"v1:Ygr_qGBx_pnyJ06lG9kORUbnIpHsehIUE_IrNDqffUBPZnw5HxgX",1,"total","fee",0,0,{"float":20},{"float":100},null,"",700,{"time":"2026-11-04T17:38:08.116122Z"},{"time":"2026-11-04T17:38:08.116122Z"}],
  [13,"v1:SAWGTORB-q7bn99GfUYDAH6vF-xIb8JldKNAd4gVSBszafBsLiaS",1,"monthly","fee",0,0,{"float":10},{"float":50},null,"",700,{"time":"2026-11-04T17:38:08.116122Z"},{"time":"2026-11-04T17:38:08.116122Z"}]
]}
]`,
		},
		"TestAccountAccessTokenQuotaStore_GetByID": {
			"default": `[
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', DEFAULT, DEFAULT, 100, 500, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\"","columns":["id","period_start","period_end","last_used_at","allocation","token_id","created_at","updated_at"],"rows":[[12,0,0,null,"",0,{"time":"2026-11-04T17:38:08.081524Z"},{"time":"2026-11-04T17:38:08.081524Z"}]]},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 12)","rows":[[12,"v1:ync1ykUrYz3d_Qo4kCwwitSPUSIaIG9XnlGV8tiaPe8Ue3i11mfD0C8qR-Q",1,"monthly","fee",0,0,{"float":100},{"float":500},null,"",0,{"time":"2026-11-04T17:38:08.081524Z"},{"time":"2026-11-04T17:38:08.081524Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestAccountAccessTokenQuotaStore_Update": {
			"default": `[
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', DEFAULT, DEFAULT, DEFAULT, 1000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"usage\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\"","columns":["id","period_start","period_end","usage","last_used_at","allocation","token_id","created_at","updated_at"],"rows":[[11,0,0,{"float":0},null,"",0,{"time":"2026-11-04T17:38:08.04691Z"},{"time":"2026-11-04T17:38:08.04691Z"}]]},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"api_key\" = '{{ciphertext}}', \"credential_version\" = 1, \"quota_type\" = 'monthly', \"value_type\" = 'fee', \"period_start\" = 0, \"period_end\" = 0, \"usage\" = 500, \"quota\" = 2000, \"last_used_at\" = NULL, \"allocation\" = '', \"token_id\" = 0, \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 11)","affected":1},
{"rows":[[11,"v1:pkaEpQOZD347kDStI5MU6ITLKfKK21Ac9ZpikfstpggRCck-6tIhb4ebJHjvZgk",1,"monthly","fee",0,0,{"float":500},{"float":2000},null,"",0,{"time":"2026-11-04T17:38:08.04691Z"},{"time":"2026-11-04T17:38:08.049198Z"}]],"sql_ref":"selectAccountAccessTokenQuota_79270ce","columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id=11)","rows":[[11,"v1:pkaEpQOZD347kDStI5MU6ITLKfKK21Ac9ZpikfstpggRCck-6tIhb4ebJHjvZgk",1,"monthly","fee",0,0,{"float":500},{"float":2000},null,"",0,{"time":"2026-11-04T17:38:08.04691Z"},{"time":"2026-11-04T17:38:08.049198Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"rows":[[11,"v1:pkaEpQOZD347kDStI5MU6ITLKfKK21Ac9ZpikfstpggRCck-6tIhb4ebJHjvZgk",1,"monthly","fee",0,0,{"float":500},{"float":2000},null,"",0,{"time":"2026-11-04T17:38:08.04691Z"},{"time":"2026-11-04T17:38:08.049198Z"}]],"sql_ref":"selectAccountAccessTokenQuota_79270ce","columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestAccountAccessTokenQuotaStore_FindByTokenID_NotFound": {
			"default": `[
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (token_id = 99999) ORDER BY \"id\" DESC","columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestAccountAccessTokenQuotaStore_GetByID_NotFound": {
			"default": `[
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 99999)","columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestUpdateAPIKeyUsage_ByTokenID": {
			"default": `[
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid = 'usage-ns-uuid') LIMIT 1","columns":["id","path","user_id","namespace_type","mirrored","deleted_at","uuid","created_at","updated_at"]},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql":"SELECT \"user\".\"id\" FROM \"users\" AS \"user\" WHERE (id = (SELECT user_id FROM namespaces WHERE uuid = 'usage-ns-uuid' AND namespace_type = 'user' AND deleted_at IS NULL)) AND (NOT login_frozen AND account_status <> 'banned') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE"},
{"sql":"INSERT INTO \"access_tokens\" (\"id\", \"git_id\", \"name\", \"token\", \"token_lookup_hash\", \"credential_version\", \"credential_kind\", \"user_id\", \"app\", \"permission\", \"is_active\", \"expired_at\", \"deleted_at\", \"ns_uuid\", \"token_type\", \"bound_user_uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1234, 'usage-token', '{{ciphertext}}', '1a7a77c45dcc764659587500cd8f7ec91e2965cf18cb52be96667242375f3e43', 1, 'personal-api-key', 1, 'aigateway', '', TRUE, DEFAULT, DEFAULT, 'usage-ns-uuid', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expired_at\", \"deleted_at\", \"token_type\", \"bound_user_uuid\", \"created_at\", \"updated_at\"","bindings":[{"kind":"ciphertext","value":"v1:-Iih_ANDJ_rLxWzn50zATPsJbesb04aTxhjGLWfeOdXKn_yzEWwe-el-mHR7"}],"columns":["id","expired_at","deleted_at","token_type","bound_user_uuid","created_at","updated_at"],"rows":[[11,null,null,"",null,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}]]},
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, 11, DEFAULT, DEFAULT), (DEFAULT, '{{ciphertext}}', 1, 'total', 'fee', DEFAULT, DEFAULT, DEFAULT, 500, DEFAULT, DEFAULT, 11, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"usage\", \"last_used_at\", \"allocation\", \"created_at\", \"updated_at\"","bindings":[{"kind":"ciphertext","value":"v1:bxKhdZ9QnYGIA-4v5h4fge9UZnRs6wqZVDWbuSLyf7n2vwr6N7RQfvE0eTxo"},{"kind":"ciphertext","value":"v1:CJV-MXcnHHPuCeQTwMznBWvEds1Cn7csTmuYONF2Pjy1ZMzNerziVeqUWbv6"}],"columns":["id","period_start","period_end","usage","last_used_at","allocation","created_at","updated_at"],"rows":[
  [5,0,0,{"float":0},null,"",{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}],
  [6,0,0,{"float":0},null,"",{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}]
]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET \"token\" = '{{ciphertext}}', \"token_lookup_hash\" = 'a06f40a4fd0b14d229a6b75c89da4872f26348aab4324f027a6bca1754fef04f', \"credential_version\" = 1, \"credential_kind\" = 'personal-api-key', \"expired_at\" = NULL, \"is_active\" = TRUE, \"updated_at\" = '{{timestamp}}' WHERE (updated_at = '{{timestamp}}') AND \"access_token\".\"deleted_at\" IS NULL AND (\"access_token\".\"id\" = 11)","bindings":[{"kind":"ciphertext","value":"v1:_TUyFpvkc6z_ZlUZ5RBwj3zlXrVlkBe0V1O1S5DW_emUMEQCie2GpNhrl-AXKyCaPXMtyiucAQ"},{"kind":"timestamp","value":"2026-11-05 13:57:46.059+00:00"}],"affected":1},
{"sql_ref":"selectAccountAccessTokenQuota_895d088","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [5,"v1:bxKhdZ9QnYGIA-4v5h4fge9UZnRs6wqZVDWbuSLyf7n2vwr6N7RQfvE0eTxo",1,"monthly","fee",0,0,{"float":0},{"float":100},null,"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}],
  [6,"v1:CJV-MXcnHHPuCeQTwMznBWvEds1Cn7csTmuYONF2Pjy1ZMzNerziVeqUWbv6",1,"total","fee",0,0,{"float":0},{"float":500},null,"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}]
]},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"api_key\" = '{{ciphertext}}', \"credential_version\" = 1 WHERE (\"account_access_token_quota\".\"id\" = 5)","bindings":[{"kind":"ciphertext","value":"v1:Y_qyN1fPgkJChASpy-eTfD_t1la9Dc5OuUYUIb9LPVmF-epG1uWkx2B6WMB06YYFenP8Q9CxhA"}],"affected":1},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"api_key\" = '{{ciphertext}}', \"credential_version\" = 1 WHERE (\"account_access_token_quota\".\"id\" = 6)","bindings":[{"kind":"ciphertext","value":"v1:YKSaGiCFJK9ZCOB4V7E48uV2FRpDbXfcIWxLBQCqprtkYuRk-AWBakqZxEah9_sT3eMQ-R5SZA"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectAccountAccessTokenQuota_895d088","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [5,"v1:Y_qyN1fPgkJChASpy-eTfD_t1la9Dc5OuUYUIb9LPVmF-epG1uWkx2B6WMB06YYFenP8Q9CxhA",1,"monthly","fee",0,0,{"float":0},{"float":100},null,"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}],
  [6,"v1:YKSaGiCFJK9ZCOB4V7E48uV2FRpDbXfcIWxLBQCqprtkYuRk-AWBakqZxEah9_sT3eMQ-R5SZA",1,"total","fee",0,0,{"float":0},{"float":500},null,"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.056405Z"}]
]},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -12.5, \"period_start\" = {{unix}}, \"period_end\" = {{unix}}, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 5)","bindings":[{"kind":"unix","value":"1793462400"},{"kind":"unix","value":"1796054399"},{"kind":"timestamp","value":"2026-11-05 13:57:46.060739+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.060741+00:00"}],"affected":1},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -12.5, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 6)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.060739+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.060946+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (token_id = 11) ORDER BY \"id\" DESC","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [6,"v1:YKSaGiCFJK9ZCOB4V7E48uV2FRpDbXfcIWxLBQCqprtkYuRk-AWBakqZxEah9_sT3eMQ-R5SZA",1,"total","fee",0,0,{"float":-12.5},{"float":500},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060946Z"}],
  [5,"v1:Y_qyN1fPgkJChASpy-eTfD_t1la9Dc5OuUYUIb9LPVmF-epG1uWkx2B6WMB06YYFenP8Q9CxhA",1,"monthly","fee",1793462400,1796054399,{"float":-12.5},{"float":100},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060741Z"}]
]},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id=6)","rows":[[6,"v1:YKSaGiCFJK9ZCOB4V7E48uV2FRpDbXfcIWxLBQCqprtkYuRk-AWBakqZxEah9_sT3eMQ-R5SZA",1,"total","fee",0,0,{"float":-12.5},{"float":500},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060946Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 6)","rows":[[6,"v1:YKSaGiCFJK9ZCOB4V7E48uV2FRpDbXfcIWxLBQCqprtkYuRk-AWBakqZxEah9_sT3eMQ-R5SZA",1,"total","fee",0,0,{"float":-12.5},{"float":500},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060946Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id=5)","rows":[[5,"v1:Y_qyN1fPgkJChASpy-eTfD_t1la9Dc5OuUYUIb9LPVmF-epG1uWkx2B6WMB06YYFenP8Q9CxhA",1,"monthly","fee",1793462400,1796054399,{"float":-12.5},{"float":100},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060741Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 5)","rows":[[5,"v1:Y_qyN1fPgkJChASpy-eTfD_t1la9Dc5OuUYUIb9LPVmF-epG1uWkx2B6WMB06YYFenP8Q9CxhA",1,"monthly","fee",1793462400,1796054399,{"float":-12.5},{"float":100},{"time":"2026-11-05T13:57:46.060739Z"},"",11,{"time":"2026-11-05T13:57:46.056405Z"},{"time":"2026-11-05T13:57:46.060741Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestUpdateAPIKeyUsage_ZeroTokenIDNoOp": {
			"default": `[
{"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"period_start\", \"period_end\", \"usage\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"ciphertext","value":"v1:VDRPaaCzbcM2xJWeN9VVODv-GtV4cDvbsUWvc_PUaLyESZXJE3QBUqVLL8A"}],"columns":["id","period_start","period_end","usage","last_used_at","allocation","token_id","created_at","updated_at"],"rows":[[7,0,0,{"float":0},null,"",0,{"time":"2026-11-05T13:57:46.087191Z"},{"time":"2026-11-05T13:57:46.087191Z"}]]},
{"tx":"begin"},
{"tx":"commit"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 7)","rows":[[7,"v1:VDRPaaCzbcM2xJWeN9VVODv-GtV4cDvbsUWvc_PUaLyESZXJE3QBUqVLL8A",1,"monthly","fee",0,0,{"float":0},{"float":100},null,"",0,{"time":"2026-11-05T13:57:46.087191Z"},{"time":"2026-11-05T13:57:46.087191Z"}]],"columns_ref":"accountAccessTokenQuotaFields_3c228d7"}
]`,
		},
		"TestUpdateAPIKeyUsage_PreservesRefreshedCredentials": {
			"default": `[
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql":"SELECT \"user\".\"id\" FROM \"users\" AS \"user\" WHERE (id = 1) AND (NOT login_frozen AND account_status <> 'banned') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE"},
{"columns":["id","expired_at","deleted_at","ns_uuid","bound_user_uuid","created_at","updated_at"],"rows":[[96,null,null,null,null,{"clock_offset_us":3068},{"clock_offset_us":3068}]],"sql":"INSERT INTO \"access_tokens\" (\"id\", \"git_id\", \"name\", \"token\", \"token_lookup_hash\", \"credential_version\", \"credential_kind\", \"user_id\", \"app\", \"permission\", \"is_active\", \"expired_at\", \"deleted_at\", \"ns_uuid\", \"token_type\", \"bound_user_uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'usage-concurrent-refresh', '{{ciphertext}}', 'b151d424f9bfbbf09c69e328880550836c991adc2c9d44bd42c907cf542e3fc5', 1, 'personal-api-key', 1, 'aigateway', '', TRUE, DEFAULT, DEFAULT, DEFAULT, 'builtin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expired_at\", \"deleted_at\", \"ns_uuid\", \"bound_user_uuid\", \"created_at\", \"updated_at\"","bindings":[{"kind":"ciphertext","value":"v1:DHo46aYkw5v1ngRvuzxbTyPUySLFWLJfZ_ZoYW40upQO-AGIN_6IAfw"}]},
{"columns":["id","last_used_at","created_at","updated_at","period_start","period_end"],"sql":"INSERT INTO \"account_access_token_quota\" (\"id\", \"api_key\", \"credential_version\", \"quota_type\", \"value_type\", \"period_start\", \"period_end\", \"usage\", \"quota\", \"last_used_at\", \"allocation\", \"token_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{ciphertext}}', 1, 'monthly', 'fee', 1, 2, -7, 1000, DEFAULT, 'monthly-allocation', 96, DEFAULT, DEFAULT), (DEFAULT, '{{ciphertext}}', 1, 'total', 'token', DEFAULT, DEFAULT, -5, 2000, DEFAULT, 'total-allocation', 96, DEFAULT, DEFAULT) RETURNING \"id\", \"last_used_at\", \"created_at\", \"updated_at\", \"period_start\", \"period_end\"","bindings":[{"kind":"ciphertext","value":"v1:trnZHTNvXZmsg5AVZkF_ltKkcIeF9jDqCnMqpazTudABfaSf-F0yHYY"},{"kind":"ciphertext","value":"v1:QKGQ8nHp3FrhQMJnCaXmhWPYZbXXgW0jfJmM-f-iCYxG0U2AW4lLaS4"}],"rows":[
  [2,null,{"clock_offset_us":3068},{"clock_offset_us":3068},1,2],
  [3,null,{"clock_offset_us":3068},{"clock_offset_us":3068},0,0]
]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET \"token\" = '{{ciphertext}}', \"token_lookup_hash\" = '604a23428f450528d20d8cd6dbe41e60f67de1915251e7ae4e3e154889d0c161', \"credential_version\" = 1, \"credential_kind\" = 'personal-api-key', \"expired_at\" = NULL, \"is_active\" = TRUE, \"updated_at\" = '{{timestamp}}' WHERE (updated_at = '{{timestamp}}') AND \"access_token\".\"deleted_at\" IS NULL AND (\"access_token\".\"id\" = 96)","bindings":[{"kind":"ciphertext","value":"v1:Ep9_4Iu6Ja-1pbPVF3Q5A4esNC0VOJiwIkSVEXrOhIKvu8wQRdQ0mv8"},{"kind":"timestamp","value":"2026-11-14 05:59:59.97906+00:00"}]},
{"sql_ref":"selectAccountAccessTokenQuota_843bcb0","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [2,"v1:trnZHTNvXZmsg5AVZkF_ltKkcIeF9jDqCnMqpazTudABfaSf-F0yHYY",1,"monthly","fee",1,2,{"float":-7},{"float":1000},null,"monthly-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}],
  [3,"v1:QKGQ8nHp3FrhQMJnCaXmhWPYZbXXgW0jfJmM-f-iCYxG0U2AW4lLaS4",1,"total","token",0,0,{"float":-5},{"float":2000},null,"total-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}]
]},
{"affected":1,"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"api_key\" = '{{ciphertext}}', \"credential_version\" = 1 WHERE (\"account_access_token_quota\".\"id\" = 2)","bindings":[{"kind":"ciphertext","value":"v1:fIyPkyQG4i5iQyfuwx_rR6O1EcQn9Uuks_SLIHVAkjS91nFu48aX2oI"}]},
{"affected":1,"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"api_key\" = '{{ciphertext}}', \"credential_version\" = 1 WHERE (\"account_access_token_quota\".\"id\" = 3)","bindings":[{"kind":"ciphertext","value":"v1:zpo5wtV5p79u1SNsnqPN6F3vdAMxtnUZdMBX3UvloOwK9v0ZijwjqPk"}]},
{"tx":"commit"},
{"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (token_id = 96) ORDER BY \"id\" DESC","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [3,"v1:zpo5wtV5p79u1SNsnqPN6F3vdAMxtnUZdMBX3UvloOwK9v0ZijwjqPk",1,"total","token",0,0,{"float":-5},{"float":2000},null,"total-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}],
  [2,"v1:fIyPkyQG4i5iQyfuwx_rR6O1EcQn9Uuks_SLIHVAkjS91nFu48aX2oI",1,"monthly","fee",1,2,{"float":-7},{"float":1000},null,"monthly-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}]
]},
{"tx":"begin"},
{"sql_ref":"selectAccountAccessTokenQuota_843bcb0","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [2,"v1:fIyPkyQG4i5iQyfuwx_rR6O1EcQn9Uuks_SLIHVAkjS91nFu48aX2oI",1,"monthly","fee",1,2,{"float":-7},{"float":1000},null,"monthly-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}],
  [3,"v1:zpo5wtV5p79u1SNsnqPN6F3vdAMxtnUZdMBX3UvloOwK9v0ZijwjqPk",1,"total","token",0,0,{"float":-5},{"float":2000},null,"total-allocation",96,{"clock_offset_us":3068},{"clock_offset_us":3068}]
]},
{"affected":1,"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -12.5, \"period_start\" = {{unix}}, \"period_end\" = {{unix}}, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 2)","bindings":[{"kind":"unix","value":"1793462400"},{"kind":"unix","value":"1796054399"},{"kind":"timestamp","value":"2026-11-14 05:59:59.98068+00:00"},{"kind":"timestamp","value":"2026-11-14 05:59:59.980681+00:00"}]},
{"affected":1,"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -22, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 3)","bindings":[{"kind":"timestamp","value":"2026-11-14 05:59:59.98068+00:00"},{"kind":"timestamp","value":"2026-11-14 05:59:59.980874+00:00"}]},
{"tx":"commit"},
{"rows":[[3,"v1:zpo5wtV5p79u1SNsnqPN6F3vdAMxtnUZdMBX3UvloOwK9v0ZijwjqPk",1,"total","token",0,0,{"float":-22},{"float":2000},{"time":"2026-11-14T05:59:59.98068Z"},"total-allocation",96,{"clock_offset_us":3068},{"time":"2026-11-14T05:59:59.980874Z"}]],"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 3)","columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"rows":[[2,"v1:fIyPkyQG4i5iQyfuwx_rR6O1EcQn9Uuks_SLIHVAkjS91nFu48aX2oI",1,"monthly","fee",1793462400,1796054399,{"float":-12.5},{"float":1000},{"time":"2026-11-14T05:59:59.98068Z"},"monthly-allocation",96,{"clock_offset_us":3068},{"time":"2026-11-14T05:59:59.980681Z"}]],"sql":"SELECT \"account_access_token_quota\".\"id\", \"account_access_token_quota\".\"api_key\", \"account_access_token_quota\".\"credential_version\", \"account_access_token_quota\".\"quota_type\", \"account_access_token_quota\".\"value_type\", \"account_access_token_quota\".\"period_start\", \"account_access_token_quota\".\"period_end\", \"account_access_token_quota\".\"usage\", \"account_access_token_quota\".\"quota\", \"account_access_token_quota\".\"last_used_at\", \"account_access_token_quota\".\"allocation\", \"account_access_token_quota\".\"token_id\", \"account_access_token_quota\".\"created_at\", \"account_access_token_quota\".\"updated_at\" FROM \"account_access_token_quota\" WHERE (id = 2)","columns_ref":"accountAccessTokenQuotaFields_3c228d7"},
{"columns":["id","git_id","name","token","token_lookup_hash","credential_version","credential_kind","user_id","app","permission","is_active","expired_at","deleted_at","ns_uuid","token_type","bound_user_uuid","created_at","updated_at"],"rows":[[96,0,"usage-concurrent-refresh","v1:Ep9_4Iu6Ja-1pbPVF3Q5A4esNC0VOJiwIkSVEXrOhIKvu8wQRdQ0mv8","604a23428f450528d20d8cd6dbe41e60f67de1915251e7ae4e3e154889d0c161",1,"personal-api-key",1,"aigateway","",true,null,null,null,"builtin",null,{"clock_offset_us":3068},{"time":"2026-11-14T05:59:59.97906Z"}]],"sql":"SELECT \"access_token\".\"id\", \"access_token\".\"git_id\", \"access_token\".\"name\", \"access_token\".\"token\", \"access_token\".\"token_lookup_hash\", \"access_token\".\"credential_version\", \"access_token\".\"credential_kind\", \"access_token\".\"user_id\", \"access_token\".\"app\", \"access_token\".\"permission\", \"access_token\".\"is_active\", \"access_token\".\"expired_at\", \"access_token\".\"deleted_at\", \"access_token\".\"ns_uuid\", \"access_token\".\"token_type\", \"access_token\".\"bound_user_uuid\", \"access_token\".\"created_at\", \"access_token\".\"updated_at\" FROM \"access_tokens\" AS \"access_token\" WHERE (id = 96)"}
]`,
		},
	},
})
