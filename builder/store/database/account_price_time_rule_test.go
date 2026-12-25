package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func newNightRule(name string) database.AccountPriceTimeRule {
	return database.AccountPriceTimeRule{
		Name:        name,
		Timezone:    "Asia/Shanghai",
		Weekdays:    127,
		StartMinute: 22 * 60,
		EndMinute:   8 * 60,
		Priority:    1,
	}
}

// The disabling UPDATE of each create is keyed by time_rule_id, so a
// time-rule price and the base price of the same tier coexist.
func TestAccountPriceStore_Create_TimeRulePriceCoexistsWithBase(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)

	base, err := store.Create(ctx, database.AccountPrice{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuDesc: "base", SkuPrice: 10, SkuUnit: 1, SkuStatus: types.SkuStatusEnabled,
	})
	require.Nil(t, err)
	require.Equal(t, int64(10), base.ID)
	require.Equal(t, int64(0), base.TimeRuleID)

	offPeak, err := store.Create(ctx, database.AccountPrice{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuDesc: "off-peak", SkuPrice: 5, SkuUnit: 1, SkuStatus: types.SkuStatusEnabled,
		TimeRuleID: 7,
	})
	require.Nil(t, err)
	require.Equal(t, int64(11), offPeak.ID)
	require.Equal(t, int64(7), offPeak.TimeRuleID)
}

// Lookups other than ListEnabledWithTimeRules filter time_rule_id = 0, so
// hardware, order and agent pricing never see time-rule prices.
func TestAccountPriceStore_BaseLookupsIgnoreTimeRulePrices(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)

	latest, err := store.GetLatestByTime(ctx, types.AcctPriceQueryReq{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: []string{string(types.UnitToken)}, PriceTime: time.Now(),
	})
	require.Nil(t, err)
	require.Equal(t, "base", latest.SkuDesc)

	byKinds, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
		SkuType: types.SKUCSGHub, SkuKinds: []types.SKUKind{types.SKUPromptToken}, ResourceID: "r",
	})
	require.Nil(t, err)
	require.Len(t, byKinds, 1)
	require.Equal(t, int64(0), byKinds[0].TimeRuleID)

	byGroup, err := store.ListPricesByGroupKey(ctx, types.AcctPriceGroupKeyReq{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r", SkuStatus: types.SkuStatusEnabled,
	})
	require.Nil(t, err)
	require.Len(t, byGroup, 1)
	require.Equal(t, "base", byGroup[0].SkuDesc)

	gateway, err := store.ListGatewayModelPrices(ctx, []string{"r"})
	require.Nil(t, err)
	require.Len(t, gateway, 1)
	require.Equal(t, int64(10), gateway[0].SkuPrice)
}

func TestAccountPriceStore_ListEnabledWithTimeRules(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)

	got, err := store.ListEnabledWithTimeRules(ctx, types.AcctPriceListByKindsReq{
		SkuType:    types.SKUCSGHub,
		SkuKinds:   []types.SKUKind{types.SKUPromptToken, types.SKUCompletionToken},
		ResourceID: "r",
	})
	require.Nil(t, err)
	descs := make([]string, 0, len(got))
	for _, p := range got {
		descs = append(descs, p.SkuDesc)
	}
	require.Equal(t, []string{"prompt-base", "prompt-night", "completion-night"}, descs)
	require.Equal(t, int64(1), got[1].TimeRuleID)

	// no kinds or no resource: no query
	empty, err := store.ListEnabledWithTimeRules(ctx, types.AcctPriceListByKindsReq{SkuType: types.SKUCSGHub, ResourceID: "r"})
	require.Nil(t, err)
	require.Empty(t, empty)
}

func TestAccountPriceStore_ListGatewayModelTimePrices(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)

	got, err := store.ListGatewayModelTimePrices(ctx, []string{"r"})
	require.Nil(t, err)
	require.Len(t, got, 1)
	require.Equal(t, database.GatewayModelTimePrice{
		ResourceID: "r", SkuKind: types.SKUPromptToken, SkuPrice: 2, SkuUnit: 1_000_000,
		SkuPriceCurrency: "CNY", SkuCachedPrice: -1, SkuUnitType: types.UnitToken, SkuDesc: "new",
		TimeRuleID: 1, RuleName: "night", RuleTimezone: "Asia/Shanghai", RuleWeekdays: 127,
		RuleStartMinute: 1320, RuleEndMinute: 480, RulePriority: 1,
		RuleSpans: []database.GatewayTimeSpan{{StartMinute: 1320, EndMinute: 480}},
	}, got[0])

	// no resource ids: no query
	empty, err := store.ListGatewayModelTimePrices(ctx, nil)
	require.Nil(t, err)
	require.Empty(t, empty)
}

func TestAccountPriceTimeRuleStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceTimeRuleStoreWithDB(db)

	created, err := store.Create(ctx, newNightRule("night"))
	require.Nil(t, err)
	require.Equal(t, int64(3), created.ID)

	got, err := store.GetByID(ctx, created.ID)
	require.Nil(t, err)
	require.Equal(t, "night", got.Name)
	require.Equal(t, int16(1320), got.StartMinute)
	require.Equal(t, int16(480), got.EndMinute)

	got.Description = "weekday nights"
	got.Weekdays = 62 // Monday..Friday
	_, err = store.Update(ctx, *got)
	require.Nil(t, err)
	got, err = store.GetByID(ctx, created.ID)
	require.Nil(t, err)
	require.Equal(t, "weekday nights", got.Description)
	require.Equal(t, int16(62), got.Weekdays)

	_, err = store.Create(ctx, newNightRule("night"))
	require.True(t, errors.Is(err, errorx.ErrDatabaseDuplicateKey), "rule names are unique")

	err = store.Delete(ctx, created.ID)
	require.Nil(t, err)
	_, err = store.GetByID(ctx, created.ID)
	require.True(t, errors.Is(err, errorx.ErrDatabaseNoRows))

	err = store.Delete(ctx, created.ID)
	require.True(t, errors.Is(err, errorx.ErrDatabaseNoRows))
}

func TestAccountPriceTimeRuleStore_DeleteRejectsRuleInUse(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	ruleStore := database.NewAccountPriceTimeRuleStoreWithDB(db)
	priceStore := database.NewAccountPriceStoreWithDB(db)

	rule, err := ruleStore.Create(ctx, newNightRule("night"))
	require.Nil(t, err)

	price, err := priceStore.Create(ctx, database.AccountPrice{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuDesc: "off-peak", SkuPrice: 5, SkuUnit: 1,
		SkuStatus: types.SkuStatusEnabled, TimeRuleID: rule.ID,
	})
	require.Nil(t, err)

	err = ruleStore.Delete(ctx, rule.ID)
	require.True(t, errors.Is(err, errorx.ErrPriceTimeRuleInUse))

	// a disabled price no longer pins the rule
	price.SkuStatus = types.SkuStatusDisabled
	_, err = priceStore.Update(ctx, *price)
	require.Nil(t, err)
	err = ruleStore.Delete(ctx, rule.ID)
	require.Nil(t, err)
}

// A time-rule price replaces only its own tier: creating the 2048 tier of a
// rule leaves the 1024 tier of the same rule enabled. Base multimodal prices
// keep group versioning (a new base version replaces every tier of the kind;
// the admin UI saves a base group by batch), so per-tier coexistence applies
// to time-rule prices only.
func TestAccountPriceStore_TimeRuleMultiModalTiersVersionPerTier(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)

	for _, tier := range []struct {
		resolution, desc string
		price, id        int64
	}{{"1024", "1K", 30, 21}, {"2048", "2K", 60, 22}} {
		created, err := store.Create(ctx, database.AccountPrice{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUCompletionMultiModal, ResourceID: "r",
			SkuUnitType: types.UnitCount, SkuDesc: tier.desc, SkuPrice: tier.price, SkuUnit: 1,
			Resolution: tier.resolution, SkuStatus: types.SkuStatusEnabled, TimeRuleID: 7,
		})
		require.Nil(t, err)
		require.Equal(t, tier.id, created.ID)
	}
}

// A price bound to a rule that no longer exists is rejected inside the write
// transaction, after which nothing is disabled or inserted.
func TestAccountPriceStore_CreateFailsWhenTimeRuleMissing(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	store := database.NewAccountPriceStoreWithDB(db)

	_, err := store.Create(context.TODO(), database.AccountPrice{
		SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuPrice: 5, SkuUnit: 1, SkuStatus: types.SkuStatusEnabled, TimeRuleID: 7,
	})
	require.True(t, errors.Is(err, errorx.ErrInvalidPriceTimeRule))
}

// A batch locks every rule it binds, once each, and fails as a whole when one
// is missing.
func TestAccountPriceStore_BatchCreateLocksEveryRule(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	store := database.NewAccountPriceStoreWithDB(db)
	price := func(ruleID int64) database.AccountPrice {
		return database.AccountPrice{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
			SkuUnitType: types.UnitToken, SkuPrice: 5, SkuUnit: 1, SkuStatus: types.SkuStatusEnabled, TimeRuleID: ruleID,
		}
	}

	_, err := store.BatchCreate(context.TODO(), []database.AccountPrice{price(7), price(0), price(3), price(7)})
	require.True(t, errors.Is(err, errorx.ErrInvalidPriceTimeRule))
}

// Enabling a time-rule price locks its rule like a create; it fails once the
// rule is gone.
func TestAccountPriceStore_UpdateEnabledTimeRulePriceLocksRule(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceStoreWithDB(db)
	price := database.AccountPrice{
		ID: 11, SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuDesc: "off-peak", SkuPrice: 5, SkuUnit: 1,
		SkuStatus: types.SkuStatusEnabled, TimeRuleID: 3,
	}

	_, err := store.Update(ctx, price)
	require.Nil(t, err)

	_, err = store.Update(ctx, price)
	require.True(t, errors.Is(err, errorx.ErrInvalidPriceTimeRule))
}

// Taking a base price offline disables the time-rule prices of its tier in
// the same transaction.
func TestAccountPriceStore_UpdateBaseAndRetireTimeRulePrices(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	store := database.NewAccountPriceStoreWithDB(db)
	previous := database.AccountPrice{
		ID: 10, SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuUnit: 1000000, SkuDesc: "base", SkuPrice: 100,
		SkuPriceCurrency: "CNY", SkuStatus: types.SkuStatusEnabled,
	}
	updated := previous
	updated.SkuStatus = types.SkuStatusDisabled

	res, err := store.UpdateBaseAndRetireTimeRulePrices(context.TODO(), updated, previous)
	require.Nil(t, err)
	require.Equal(t, types.SkuStatusDisabled, res.SkuStatus)
}

// Deleting a base price disables the time-rule prices of its tier in the
// same transaction.
func TestAccountPriceStore_DeleteBaseAndRetireTimeRulePrices(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	store := database.NewAccountPriceStoreWithDB(db)

	err := store.DeleteBaseAndRetireTimeRulePrices(context.TODO(), database.AccountPrice{
		ID: 10, SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r",
		SkuUnitType: types.UnitToken, SkuStatus: types.SkuStatusEnabled,
	})
	require.Nil(t, err)
}

func TestAccountPriceTimeRuleStore_ListAndListByIDs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPriceTimeRule)
	ctx := context.TODO()
	store := database.NewAccountPriceTimeRuleStoreWithDB(db)

	page, total, err := store.List(ctx, 2, 1)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Len(t, page, 2)
	require.Equal(t, "a", page[0].Name)

	page, total, err = store.List(ctx, 2, 2)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Len(t, page, 1)
	require.Equal(t, "c", page[0].Name)
	require.Len(t, page[0].Windows, 2)
	require.Equal(t, int16(540), page[0].Windows[1].StartMinute)
	require.Equal(t, int16(720), page[0].Windows[1].EndMinute)

	byIDs, err := store.ListByIDs(ctx, []int64{3, 1})
	require.Nil(t, err)
	require.Len(t, byIDs, 2)
	require.Equal(t, "a", byIDs[0].Name)
	require.Equal(t, "c", byIDs[1].Name)
	require.Len(t, byIDs[1].Windows, 2)

	empty, err := store.ListByIDs(ctx, nil)
	require.Nil(t, err)
	require.Empty(t, empty)
}

// sqlFixturesAccountPriceTimeRule replays the SQL contract of the price time
// rule store and the time-rule-aware price store queries.
var sqlFixturesAccountPriceTimeRule = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestAccountPriceStore_Create_TimeRulePriceCoexistsWithBase": {
			"default": `[
{"tx": "begin"},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (time_rule_id = 0) AND (sku_status = 1)", "affected": 1},
{"sql": "INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 10, 1, 'base', 'r', 'token', '', 4, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"", "columns": ["id", "time_rule_id", "created_at", "updated_at"], "rows": [[10, 0, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"tx": "commit"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (7)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[7]]},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (time_rule_id = 7) AND (sku_status = 1) AND (resolution = '') AND (sku_unit_type = 'token')", "affected": 0},
{"sql": "INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 5, 1, 'off-peak', 'r', 'token', '', 4, '', 0, 0, 0, '', 1, 0, 7, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[11, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"tx": "commit"}
]`,
		},
		"TestAccountPriceStore_BaseLookupsIgnoreTimeRulePrices": {
			"default": `[
{"sql": "SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (sku_unit_type IN ('token')) AND (created_at <= '{{timestamp}}') AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"created_at\" DESC LIMIT 1", "columns": ["id", "sku_type", "sku_kind", "resource_id", "sku_desc", "sku_price", "sku_unit", "sku_status", "time_rule_id", "created_at", "updated_at"], "rows": [[10, 1, 4, "r", "base", 10, 1, 1, 0, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (4)) AND (time_rule_id = 0) AND (sku_status = 1) AND (resource_id = 'r') ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC", "columns": ["id", "sku_type", "sku_kind", "resource_id", "sku_desc", "sku_price", "sku_unit", "sku_status", "time_rule_id", "created_at", "updated_at"], "rows": [[10, 1, 4, "r", "base", 10, 1, 1, 0, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"created_at\" DESC", "columns": ["id", "sku_type", "sku_kind", "resource_id", "sku_desc", "sku_price", "sku_unit", "sku_status", "time_rule_id", "created_at", "updated_at"], "rows": [[10, 1, 4, "r", "base", 10, 1, 1, 0, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT vp.* FROM ((SELECT DISTINCT ON (resource_id, sku_kind) resource_id, sku_kind, sku_price, sku_unit, sku_price_currency, sku_cached_price, sku_unit_type, resolution, sku_desc FROM account_prices WHERE sku_type = 1 AND sku_kind IN (4, 5) AND sku_status = 1 AND time_rule_id = 0 ORDER BY resource_id, sku_kind, created_at DESC) UNION ALL (SELECT DISTINCT ON (resource_id, COALESCE(sku_unit_type, ''), COALESCE(resolution, '')) resource_id, sku_kind, sku_price, sku_unit, sku_price_currency, sku_cached_price, sku_unit_type, resolution, sku_desc FROM account_prices WHERE sku_type = 1 AND sku_kind = 7 AND sku_status = 1 AND time_rule_id = 0 ORDER BY resource_id, COALESCE(sku_unit_type, ''), COALESCE(resolution, ''), created_at DESC)) AS vp WHERE (vp.resource_id IN ('r'))", "columns": ["resource_id", "sku_kind", "sku_price", "sku_unit"], "rows": [["r", 4, 10, 1]]}
]`,
		},
		"TestAccountPriceStore_ListEnabledWithTimeRules": {
			"default": `[
{"sql": "SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (4, 5)) AND (resource_id = 'r') AND (sku_status = 1) ORDER BY \"sku_kind\" ASC, \"time_rule_id\" ASC, \"created_at\" DESC", "columns": ["id", "sku_type", "sku_kind", "resource_id", "sku_desc", "sku_price", "sku_unit", "sku_status", "time_rule_id", "created_at", "updated_at"], "rows": [[1, 1, 4, "r", "prompt-base", 10, 1, 1, 0, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}], [2, 1, 4, "r", "prompt-night", 5, 1, 1, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}], [3, 1, 5, "r", "completion-night", 20, 1, 1, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]}
]`,
		},
		"TestAccountPriceStore_ListGatewayModelTimePrices": {
			"default": `[
{"sql": "SELECT DISTINCT ON (ap.resource_id, ap.sku_kind, ap.time_rule_id, COALESCE(ap.sku_unit_type, ''), COALESCE(ap.resolution, '')) ap.resource_id, ap.sku_kind, ap.sku_price, ap.sku_unit, ap.sku_price_currency, ap.sku_cached_price, ap.sku_unit_type, ap.resolution, ap.sku_desc, ap.time_rule_id, r.name AS rule_name, r.timezone AS rule_timezone, r.weekdays AS rule_weekdays, r.start_minute AS rule_start_minute, r.end_minute AS rule_end_minute, r.priority AS rule_priority, r.exclude_holidays AS rule_exclude_holidays, r.holiday_region AS rule_holiday_region FROM account_prices ap JOIN account_price_time_rules r ON r.id = ap.time_rule_id WHERE ap.sku_type = 1 AND ap.sku_kind IN (4, 5, 7) AND ap.sku_status = 1 AND ap.time_rule_id > 0 AND ap.resource_id IN ('r') ORDER BY ap.resource_id, ap.sku_kind, ap.time_rule_id, COALESCE(ap.sku_unit_type, ''), COALESCE(ap.resolution, ''), ap.created_at DESC", "columns": ["resource_id", "sku_kind", "sku_price", "sku_unit", "sku_price_currency", "sku_cached_price", "sku_unit_type", "resolution", "sku_desc", "time_rule_id", "rule_name", "rule_timezone", "rule_weekdays", "rule_start_minute", "rule_end_minute", "rule_priority", "rule_exclude_holidays", "rule_holiday_region"], "rows": [["r", 4, 2, 1000000, "CNY", -1, "token", "", "new", 1, "night", "Asia/Shanghai", 127, 1320, 480, 1, false, ""]]},
{"sql": "SELECT rule_id, start_minute, end_minute FROM account_price_time_rule_windows WHERE rule_id IN (1) ORDER BY rule_id, id", "columns": ["rule_id", "start_minute", "end_minute"], "rows": [[1, 1320, 480]]}
]`,
		},
		"TestAccountPriceTimeRuleStore_CRUD": {
			"default": `[
{"tx": "begin"},
{"sql": "INSERT INTO \"account_price_time_rules\" (\"id\", \"name\", \"description\", \"timezone\", \"weekdays\", \"start_minute\", \"end_minute\", \"exclude_holidays\", \"holiday_region\", \"priority\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'night', '', 'Asia/Shanghai', 127, 1320, 480, FALSE, '', 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[3, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "INSERT INTO \"account_price_time_rule_windows\" (\"id\", \"rule_id\", \"start_minute\", \"end_minute\") VALUES (DEFAULT, 3, 1320, 480) RETURNING \"id\"", "columns": ["id"], "rows": [[11]]},
{"tx": "commit"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3)", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": [[3, "night", "", "Asia/Shanghai", 127, 1320, 480, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price_time_rule_window\".\"id\", \"account_price_time_rule_window\".\"rule_id\", \"account_price_time_rule_window\".\"start_minute\", \"account_price_time_rule_window\".\"end_minute\" FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id IN (3)) ORDER BY \"id\" ASC", "columns": ["id", "rule_id", "start_minute", "end_minute"], "rows": [[11, 3, 1320, 480]]},
{"tx": "begin"},
{"sql": "UPDATE \"account_price_time_rules\" AS \"account_price_time_rule\" SET \"name\" = 'night', \"description\" = 'weekday nights', \"timezone\" = 'Asia/Shanghai', \"weekdays\" = 62, \"start_minute\" = 1320, \"end_minute\" = 480, \"exclude_holidays\" = FALSE, \"holiday_region\" = '', \"priority\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_price_time_rule\".\"id\" = 3)", "affected": 1},
{"sql": "DELETE FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id = 3)", "affected": 1},
{"sql": "INSERT INTO \"account_price_time_rule_windows\" (\"id\", \"rule_id\", \"start_minute\", \"end_minute\") VALUES (DEFAULT, 3, 1320, 480) RETURNING \"id\"", "columns": ["id"], "rows": [[12]]},
{"tx": "commit"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3)", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": [[3, "night", "weekday nights", "Asia/Shanghai", 62, 1320, 480, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price_time_rule_window\".\"id\", \"account_price_time_rule_window\".\"rule_id\", \"account_price_time_rule_window\".\"start_minute\", \"account_price_time_rule_window\".\"end_minute\" FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id IN (3)) ORDER BY \"id\" ASC", "columns": ["id", "rule_id", "start_minute", "end_minute"], "rows": [[12, 3, 1320, 480]]},
{"tx": "begin"},
{"sql": "INSERT INTO \"account_price_time_rules\" (\"id\", \"name\", \"description\", \"timezone\", \"weekdays\", \"start_minute\", \"end_minute\", \"exclude_holidays\", \"holiday_region\", \"priority\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'night', '', 'Asia/Shanghai', 127, 1320, 480, FALSE, '', 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "pg_error": {"S": "ERROR", "C": "23505", "M": "duplicate key value violates unique constraint \"idx_account_price_time_rules_name\"", "t": "account_price_time_rules", "n": "idx_account_price_time_rules_name"}},
{"tx": "rollback"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3) FOR UPDATE", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": [[3, "night", "", "Asia/Shanghai", 127, 1320, 480, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT EXISTS (SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (time_rule_id = 3) AND (sku_status = 1))", "columns": ["exists"], "rows": [[false]]},
{"sql": "DELETE FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (\"account_price_time_rule\".\"id\" = 3)", "affected": 1},
{"tx": "commit"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3)", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": []},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3) FOR UPDATE", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": []},
{"tx": "rollback"}
]`,
		},
		"TestAccountPriceTimeRuleStore_DeleteRejectsRuleInUse": {
			"default": `[
{"tx": "begin"},
{"sql": "INSERT INTO \"account_price_time_rules\" (\"id\", \"name\", \"description\", \"timezone\", \"weekdays\", \"start_minute\", \"end_minute\", \"exclude_holidays\", \"holiday_region\", \"priority\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'night', '', 'Asia/Shanghai', 127, 1320, 480, FALSE, '', 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[3, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "INSERT INTO \"account_price_time_rule_windows\" (\"id\", \"rule_id\", \"start_minute\", \"end_minute\") VALUES (DEFAULT, 3, 1320, 480) RETURNING \"id\"", "columns": ["id"], "rows": [[12]]},
{"tx": "commit"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (3)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[3]]},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (time_rule_id = 3) AND (sku_status = 1) AND (resolution = '') AND (sku_unit_type = 'token')", "affected": 0},
{"sql": "INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 5, 1, 'off-peak', 'r', 'token', '', 4, '', 0, 0, 0, '', 1, 0, 3, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[11, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"tx": "commit"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3) FOR UPDATE", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": [[3, "night", "", "Asia/Shanghai", 127, 1320, 480, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT EXISTS (SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (time_rule_id = 3) AND (sku_status = 1))", "columns": ["exists"], "rows": [[true]]},
{"tx": "rollback"},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET \"sku_type\" = 1, \"sku_price\" = 5, \"sku_unit\" = 1, \"sku_desc\" = 'off-peak', \"resource_id\" = 'r', \"sku_unit_type\" = 'token', \"sku_price_currency\" = '', \"sku_kind\" = 4, \"quota\" = '', \"sku_price_id\" = 0, \"discount\" = 0, \"use_limit_price\" = 0, \"resolution\" = '', \"sku_status\" = 9, \"sku_cached_price\" = 0, \"time_rule_id\" = 3, \"updated_at\" = '{{timestamp}}' WHERE (\"account_price\".\"id\" = 11)", "affected": 1},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id = 3) FOR UPDATE", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "priority", "created_at", "updated_at"], "rows": [[3, "night", "", "Asia/Shanghai", 127, 1320, 480, 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT EXISTS (SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (time_rule_id = 3) AND (sku_status = 1))", "columns": ["exists"], "rows": [[false]]},
{"sql": "DELETE FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (\"account_price_time_rule\".\"id\" = 3)", "affected": 1},
{"tx": "commit"}
]`,
		},
		"TestAccountPriceStore_TimeRuleMultiModalTiersVersionPerTier": {
			"default": `[
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (7)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[7]]},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 7) AND (resource_id = 'r') AND (time_rule_id = 7) AND (sku_status = 1) AND (resolution = '1024') AND (sku_unit_type = 'count')", "affected": 0},
{"sql": "INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 30, 1, '1K', 'r', 'count', '', 7, '', 0, 0, 0, '1024', 1, 0, 7, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[21, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"tx": "commit"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (7)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[7]]},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 7) AND (resource_id = 'r') AND (time_rule_id = 7) AND (sku_status = 1) AND (resolution = '2048') AND (sku_unit_type = 'count')", "affected": 0},
{"sql": "INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 60, 1, '2K', 'r', 'count', '', 7, '', 0, 0, 0, '2048', 1, 0, 7, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"", "columns": ["id", "created_at", "updated_at"], "rows": [[22, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"tx": "commit"}
]`,
		},
		"TestAccountPriceStore_CreateFailsWhenTimeRuleMissing": {
			"default": `[
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (7)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": []},
{"tx": "rollback"}
]`,
		},
		"TestAccountPriceStore_BatchCreateLocksEveryRule": {
			"default": `[
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (3, 7)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[7]]},
{"tx": "rollback"}
]`,
		},
		"TestAccountPriceStore_UpdateEnabledTimeRulePriceLocksRule": {
			"default": `[
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (3)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": [[3]]},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET \"sku_type\" = 1, \"sku_price\" = 5, \"sku_unit\" = 1, \"sku_desc\" = 'off-peak', \"resource_id\" = 'r', \"sku_unit_type\" = 'token', \"sku_price_currency\" = '', \"sku_kind\" = 4, \"quota\" = '', \"sku_price_id\" = 0, \"discount\" = 0, \"use_limit_price\" = 0, \"resolution\" = '', \"sku_status\" = 1, \"sku_cached_price\" = 0, \"time_rule_id\" = 3, \"updated_at\" = '{{timestamp}}' WHERE (\"account_price\".\"id\" = 11)", "affected": 1},
{"tx": "commit"},
{"tx": "begin"},
{"sql": "SELECT \"account_price_time_rule\".\"id\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (3)) ORDER BY \"id\" ASC FOR SHARE", "columns": ["id"], "rows": []},
{"tx": "rollback"}
]`,
		},
		"TestAccountPriceStore_UpdateBaseAndRetireTimeRulePrices": {
			"default": `[
{"tx": "begin"},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET \"sku_type\" = 1, \"sku_price\" = 100, \"sku_unit\" = 1000000, \"sku_desc\" = 'base', \"resource_id\" = 'r', \"sku_unit_type\" = 'token', \"sku_price_currency\" = 'CNY', \"sku_kind\" = 4, \"quota\" = '', \"sku_price_id\" = 0, \"discount\" = 0, \"use_limit_price\" = 0, \"resolution\" = '', \"sku_status\" = 9, \"sku_cached_price\" = 0, \"time_rule_id\" = 0, \"updated_at\" = '{{timestamp}}' WHERE (\"account_price\".\"id\" = 10)", "affected": 1},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (sku_unit_type = 'token') AND (resolution = '') AND (time_rule_id > 0) AND (sku_status = 1)", "affected": 2},
{"tx": "commit"}
]`,
		},
		"TestAccountPriceStore_DeleteBaseAndRetireTimeRulePrices": {
			"default": `[
{"tx": "begin"},
{"sql": "DELETE FROM \"account_prices\" AS \"account_price\" WHERE (\"account_price\".\"id\" = 10)", "affected": 1},
{"sql": "UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r') AND (sku_unit_type = 'token') AND (resolution = '') AND (time_rule_id > 0) AND (sku_status = 1)", "affected": 2},
{"tx": "commit"}
]`,
		},
		"TestAccountPriceTimeRuleStore_ListAndListByIDs": {
			"default": `[
{"sql": "SELECT count(*) FROM \"account_price_time_rules\" AS \"account_price_time_rule\"", "columns": ["count"], "rows": [[3]], "unordered": true},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" ORDER BY \"id\" ASC LIMIT 2", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "exclude_holidays", "holiday_region", "priority", "created_at", "updated_at"], "rows": [[1, "a", "", "Asia/Shanghai", 127, 1320, 480, false, "", 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}], [2, "b", "", "Asia/Shanghai", 127, 1320, 480, false, "", 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price_time_rule_window\".\"id\", \"account_price_time_rule_window\".\"rule_id\", \"account_price_time_rule_window\".\"start_minute\", \"account_price_time_rule_window\".\"end_minute\" FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id IN (1, 2)) ORDER BY \"id\" ASC", "columns": ["id", "rule_id", "start_minute", "end_minute"], "rows": [[10, 1, 1320, 480], [11, 2, 1320, 480]]},
{"sql": "SELECT count(*) FROM \"account_price_time_rules\" AS \"account_price_time_rule\"", "columns": ["count"], "rows": [[3]]},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" ORDER BY \"id\" ASC LIMIT 2 OFFSET 2", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "exclude_holidays", "holiday_region", "priority", "created_at", "updated_at"], "rows": [[3, "c", "", "Asia/Shanghai", 127, 1320, 480, false, "", 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price_time_rule_window\".\"id\", \"account_price_time_rule_window\".\"rule_id\", \"account_price_time_rule_window\".\"start_minute\", \"account_price_time_rule_window\".\"end_minute\" FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id IN (3)) ORDER BY \"id\" ASC", "columns": ["id", "rule_id", "start_minute", "end_minute"], "rows": [[12, 3, 1320, 480], [13, 3, 540, 720]]},
{"sql": "SELECT \"account_price_time_rule\".\"id\", \"account_price_time_rule\".\"name\", \"account_price_time_rule\".\"description\", \"account_price_time_rule\".\"timezone\", \"account_price_time_rule\".\"weekdays\", \"account_price_time_rule\".\"start_minute\", \"account_price_time_rule\".\"end_minute\", \"account_price_time_rule\".\"exclude_holidays\", \"account_price_time_rule\".\"holiday_region\", \"account_price_time_rule\".\"priority\", \"account_price_time_rule\".\"created_at\", \"account_price_time_rule\".\"updated_at\" FROM \"account_price_time_rules\" AS \"account_price_time_rule\" WHERE (id IN (3, 1)) ORDER BY \"id\" ASC", "columns": ["id", "name", "description", "timezone", "weekdays", "start_minute", "end_minute", "exclude_holidays", "holiday_region", "priority", "created_at", "updated_at"], "rows": [[1, "a", "", "Asia/Shanghai", 127, 1320, 480, false, "", 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}], [3, "c", "", "Asia/Shanghai", 127, 1320, 480, false, "", 1, {"time": "2026-11-14T00:00:00Z"}, {"time": "2026-11-14T00:00:00Z"}]]},
{"sql": "SELECT \"account_price_time_rule_window\".\"id\", \"account_price_time_rule_window\".\"rule_id\", \"account_price_time_rule_window\".\"start_minute\", \"account_price_time_rule_window\".\"end_minute\" FROM \"account_price_time_rule_windows\" AS \"account_price_time_rule_window\" WHERE (rule_id IN (1, 3)) ORDER BY \"id\" ASC", "columns": ["id", "rule_id", "start_minute", "end_minute"], "rows": [[10, 1, 1320, 480], [12, 3, 1320, 480], [13, 3, 540, 720]]}
]`,
		},
	},
})
