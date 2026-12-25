package database_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountStatementDailySummaryStore_UpsertSummary(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// seed one day of raw statements for two users / skus, plus a next-day row
	seed := []database.AccountStatement{
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 10, Consumption: 1, CreatedAt: day.Add(1 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 20, Consumption: 2, CreatedAt: day.Add(2 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 2, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 5, Consumption: 0.5, CreatedAt: day.Add(3 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-b", SkuID: 1, Scene: types.SceneSpace, CustomerID: "inst-2", Value: 7, Consumption: 3, CreatedAt: day.Add(4 * time.Hour)},
		// next day row, must be excluded from the day summary
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 100, Consumption: 100, CreatedAt: day.AddDate(0, 0, 1).Add(1 * time.Hour)},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	// 3 groups for `day`: (user-a,sku1,inf,inst1),(user-a,sku2,inf,inst1),(user-b,sku1,space,inst2)
	require.Equal(t, int64(3), rows)

	// verify the aggregated values
	var summaries []database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &summaries)
	require.Nil(t, err)
	require.Len(t, summaries, 3)

	byKey := map[string]database.AccountStatementDailySummary{}
	for _, s := range summaries {
		byKey[s.UserUUID+"|"+strconv.FormatInt(s.SkuID, 10)+"|"+strconv.Itoa(int(s.Scene))+"|"+s.CustomerID] = s
	}

	a1 := byKey["user-a|1|"+strconv.Itoa(int(types.SceneModelInference))+"|inst-1"]
	require.Equal(t, 30.0, a1.TotalValue)
	require.Equal(t, 3.0, a1.TotalConsumption)
	require.Equal(t, int64(2), a1.TotalCount)

	a2 := byKey["user-a|2|"+strconv.Itoa(int(types.SceneModelInference))+"|inst-1"]
	require.Equal(t, 5.0, a2.TotalValue)
	require.Equal(t, int64(1), a2.TotalCount)

	b1 := byKey["user-b|1|"+strconv.Itoa(int(types.SceneSpace))+"|inst-2"]
	require.Equal(t, 7.0, b1.TotalValue)

	// re-run must be idempotent (upsert overwrites, no duplicate rows)
	rows2, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	require.Equal(t, int64(3), rows2)

	var count int
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).
		ColumnExpr("COUNT(*)").Scan(ctx, &count)
	require.Nil(t, err)
	require.Equal(t, 3, count)
}

func TestAccountStatementDailySummaryStore_UpsertSummary_NullDimensionsIdempotent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// historical data with REAL NULL sku_id and NULL customer_id (pre-sku-era rows).
	// A plain unique index treats NULL != NULL, so without COALESCE normalization
	// the ON CONFLICT would not match and re-runs would insert duplicate rows.
	for _, v := range []float64{-10, -20} {
		_, err := db.Core.ExecContext(ctx, `INSERT INTO account_statements
		  (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at)
		  VALUES (?, ?, NULL, ?, NULL, ?, ?, ?)`,
			fixtureUUID(), "user-a", int(types.SceneModelInference), v, 1.0, day.Add(time.Hour))
		require.Nil(t, err)
	}

	// first run
	_, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)

	// re-run must be idempotent: COALESCE normalizes NULL dims to 0/'', so the
	// unique index matches and the row is overwritten (not duplicated).
	_, err = store.UpsertSummary(ctx, day)
	require.Nil(t, err)

	var count int
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).
		ColumnExpr("COUNT(*)").Scan(ctx, &count)
	require.Nil(t, err)
	require.Equal(t, 1, count, "re-run must not insert duplicate rows for NULL-dimension groups")

	var sum database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &sum)
	require.Nil(t, err)
	require.Equal(t, -30.0, sum.TotalValue, "re-run must not double the total")
	require.Equal(t, int64(0), sum.SkuID, "NULL sku_id normalized to 0")
	require.Equal(t, "", sum.CustomerID, "NULL customer_id normalized to empty string")
}

func TestAccountStatementDailySummaryStore_UpsertSummary_MixedNullAndZeroDimensions(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// old data mixes real NULL, 0, and '' for the same logical group.
	// GROUP BY on raw columns splits them into multiple groups, but COALESCE
	// in SELECT maps them to the same normalized key — so the INSERT would try
	// to upsert the same unique row twice in one statement (SQLSTATE 21000)
	// unless GROUP BY also normalizes with COALESCE.
	rows := []struct {
		skuID      any
		customerID any
		value      float64
	}{
		{nil, nil, -10}, // NULL, NULL
		{0, "", -20},    // zero, empty
		{nil, "", -30},  // NULL, empty
		{0, nil, -40},   // zero, NULL
	}
	for _, r := range rows {
		_, err := db.Core.ExecContext(ctx, `INSERT INTO account_statements
		  (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at)
		  VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			fixtureUUID(), "user-a", r.skuID, int(types.SceneModelInference), r.customerID, r.value, 1.0, day.Add(time.Hour))
		require.Nil(t, err)
	}

	// must not error with "ON CONFLICT DO UPDATE command cannot affect row a second time"
	_, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)

	var count int
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).
		ColumnExpr("COUNT(*)").Scan(ctx, &count)
	require.Nil(t, err)
	require.Equal(t, 1, count, "all NULL/0/'' variants collapse into one normalized group")

	var sum database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &sum)
	require.Nil(t, err)
	require.Equal(t, -100.0, sum.TotalValue) // -10-20-30-40
}

func TestAccountStatementDailySummaryStore_UpsertSummary_ExcludesChargeScenes(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// seed: one consumption row (negative value) + one recharge row (positive value)
	// recharge scenes (ScenePortalCharge/SceneCashCharge) must be excluded from the rollup
	seed := []database.AccountStatement{
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: -10, Consumption: 1, CreatedAt: day.Add(1 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.ScenePortalCharge, CustomerID: "", Value: 100, Consumption: 0, CreatedAt: day.Add(2 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneCashCharge, CustomerID: "", Value: 50, Consumption: 0, CreatedAt: day.Add(3 * time.Hour)},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	// only the consumption group lands; the two recharge rows are excluded
	require.Equal(t, int64(1), rows)

	var summaries []database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &summaries)
	require.Nil(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, types.SceneModelInference, summaries[0].Scene)
	require.Equal(t, -10.0, summaries[0].TotalValue) // recharge 100+50 not summed in
}

func TestAccountStatementDailySummaryStore_UpsertSummary_ExcludesNonConsumptionScenes(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// seed: one real compute consumption row + one scene 97 administrative
	// deduction + one scene 98 expired-present adjustment (both negative, no
	// compute SKU). Balance adjustments are not consumption, so neither rolls up.
	seed := []database.AccountStatement{
		{EventUUID: fixtureUUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: -10, Consumption: 1, CreatedAt: day.Add(1 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", Scene: types.SceneAdminDeductBonus, Value: -500, CreatedAt: day.Add(2 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", Scene: types.SceneExpiredNewUserPresent, Value: -300, CreatedAt: day.Add(3 * time.Hour)},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	// only the compute group lands; neither adjustment row ever enters the summary
	require.Equal(t, int64(1), rows)

	var summaries []database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &summaries)
	require.Nil(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, types.SceneModelInference, summaries[0].Scene)

	// the compute consumption report must not contain either adjustment either
	results, total, err := store.ListByUserAndSku(ctx, types.ActStatementsReq{
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, results, 1)
	require.Equal(t, types.SceneModelInference, results[0].Scene)
	for _, r := range results {
		require.NotEqual(t, types.SceneAdminDeductBonus, r.Scene)
		require.NotEqual(t, types.SceneExpiredNewUserPresent, r.Scene)
	}
}

func TestAccountStatementDailySummaryStore_ListByUserAndSku(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	jul1 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	jul15 := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
	aug1 := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	// seed summary rows across two months for two users
	seed := []database.AccountStatementDailySummary{
		{BillDate: jul1, UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 10, TotalConsumption: 1, TotalCount: 1, MinID: 100, MinCreatedAt: jul1},
		{BillDate: jul15, UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 20, TotalConsumption: 2, TotalCount: 1, MinID: 200, MinCreatedAt: jul15},
		{BillDate: aug1, UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 999, TotalConsumption: 999, TotalCount: 1, MinID: 300, MinCreatedAt: aug1},
		{BillDate: jul1, UserUUID: "user-b", SkuID: 1, Scene: types.SceneSpace, CustomerID: "inst-2", TotalValue: 5, TotalConsumption: 0.5, TotalCount: 1, MinID: 400, MinCreatedAt: jul1},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	// query July for all users (bill_date range maps month start..end+1day)
	results, total, err := store.ListByUserAndSku(ctx, types.ActStatementsReq{
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	// groups in July: (user-a,sku1,inf,inst1) and (user-b,sku1,space,inst2)
	require.Equal(t, 2, total)
	require.Len(t, results, 2)

	// the user-a July group should sum the two July daily rows
	var aGroup *database.UserSkuStatement
	for i := range results {
		if results[i].UserUUID == "user-a" {
			aGroup = &results[i]
		}
	}
	require.NotNil(t, aGroup)
	require.Equal(t, 30.0, aGroup.TotalValue)
	require.Equal(t, 3.0, aGroup.TotalConsumption)
	require.Equal(t, int64(100), aGroup.ID) // MIN(min_id)

	// filter by user-a only
	results, total, err = store.ListByUserAndSku(ctx, types.ActStatementsReq{
		UserUUID:  "user-a",
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, results, 1)
	require.Equal(t, "user-a", results[0].UserUUID)
	require.Equal(t, 30.0, results[0].TotalValue)
}

func TestAccountStatementDailySummaryStore_ListByUserAndSku_FiltersAndPaging(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	jul1 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	// 3 distinct groups in July for the same user, different scenes/instances
	seed := []database.AccountStatementDailySummary{
		{BillDate: jul1, UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 10, TotalCount: 1, MinID: 10, MinCreatedAt: jul1},
		{BillDate: jul1, UserUUID: "user-a", SkuID: 1, Scene: types.SceneSpace, CustomerID: "inst-2", TotalValue: 20, TotalCount: 1, MinID: 20, MinCreatedAt: jul1},
		{BillDate: jul1, UserUUID: "user-a", SkuID: 2, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 30, TotalCount: 1, MinID: 30, MinCreatedAt: jul1},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	// filter by scene -> only the SceneSpace group
	results, total, err := store.ListByUserAndSku(ctx, types.ActStatementsReq{
		Scene:     types.SceneSpace,
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, results, 1)
	require.Equal(t, types.SceneSpace, results[0].Scene)

	// filter by instance -> only inst-2 groups
	results, total, err = store.ListByUserAndSku(ctx, types.ActStatementsReq{
		InstanceName: "inst-2",
		StartTime:    "2026-07-01",
		EndTime:      "2026-08-01",
		Per:          10,
		Page:         1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, results, 1)
	require.Equal(t, "inst-2", results[0].CustomerID)

	// paging: per=2 page=1 -> 2 rows, total still 3
	results, total, err = store.ListByUserAndSku(ctx, types.ActStatementsReq{
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       2,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Len(t, results, 2)

	// paging: per=2 page=2 -> 1 row
	results, total, err = store.ListByUserAndSku(ctx, types.ActStatementsReq{
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       2,
		Page:      2,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Len(t, results, 1)
}

func TestAccountStatementDailySummaryStore_ListByUserAndSku_ExcludesApiScenes(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	ctx := context.TODO()

	store := database.NewAccountStatementDailySummaryStoreWithDB(db)

	jul1 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	// one compute scene + the two API (serverless token) scenes the consumption
	// report must exclude
	seed := []database.AccountStatementDailySummary{
		{BillDate: jul1, UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", TotalValue: 10, TotalCount: 1, MinID: 10, MinCreatedAt: jul1},
		{BillDate: jul1, UserUUID: "user-a", SkuID: 2, Scene: types.SceneModelServerless, CustomerID: "inst-2", TotalValue: 20, TotalCount: 1, MinID: 20, MinCreatedAt: jul1},
		{BillDate: jul1, UserUUID: "user-a", SkuID: 3, Scene: types.SceneMultiModalServerless, CustomerID: "inst-3", TotalValue: 30, TotalCount: 1, MinID: 30, MinCreatedAt: jul1},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	// no scene filter -> API scenes (15/16) excluded, only the compute scene remains
	results, total, err := store.ListByUserAndSku(ctx, types.ActStatementsReq{
		StartTime: "2026-07-01",
		EndTime:   "2026-08-01",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, results, 1)
	require.Equal(t, types.SceneModelInference, results[0].Scene)
	require.Equal(t, 10.0, results[0].TotalValue)
}

func TestAccountStatementDailySummaryStore_UpsertSummaryAndCheckpoint(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)

	ctx := context.TODO()

	summaryStore := database.NewAccountStatementDailySummaryStoreWithDB(db)
	cpStore := database.NewCronCheckpointStoreWithDB(db)

	day := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)

	// seed one day of raw statements
	seed := []database.AccountStatement{
		{EventUUID: phase4UUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 10, Consumption: 1, CreatedAt: day.Add(1 * time.Hour)},
		{EventUUID: phase4UUID(), UserUUID: "user-a", SkuID: 1, Scene: types.SceneModelInference, CustomerID: "inst-1", Value: 20, Consumption: 2, CreatedAt: day.Add(2 * time.Hour)},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	// checkpoint should be empty before first run
	last, err := cpStore.GetLastDate(ctx, "statement_daily_summary")
	require.Nil(t, err)
	require.True(t, last.IsZero())

	// run: data + checkpoint in one tx
	rows, err := summaryStore.UpsertSummaryAndCheckpoint(ctx, day, "statement_daily_summary")
	require.Nil(t, err)
	require.Equal(t, int64(1), rows)

	// checkpoint now recorded as the processed day
	last, err = cpStore.GetLastDate(ctx, "statement_daily_summary")
	require.Nil(t, err)
	require.Equal(t, day.Format("2006-01-02"), last.Format("2006-01-02"))

	// summary data was written
	var summaries []database.AccountStatementDailySummary
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).Scan(ctx, &summaries)
	require.Nil(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, 30.0, summaries[0].TotalValue)

	// re-run is idempotent: data overwrites same value, checkpoint unchanged
	rows2, err := summaryStore.UpsertSummaryAndCheckpoint(ctx, day, "statement_daily_summary")
	require.Nil(t, err)
	require.Equal(t, int64(1), rows2)

	var count int
	err = db.Core.NewSelect().Model((*database.AccountStatementDailySummary)(nil)).
		ColumnExpr("COUNT(*)").Scan(ctx, &count)
	require.Nil(t, err)
	require.Equal(t, 1, count)
}

func TestCronCheckpointStore_GetSave(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementDailySummary)
	ctx := context.TODO()

	store := database.NewCronCheckpointStoreWithDB(db)

	// empty -> zero time
	last, err := store.GetLastDate(ctx, "some-job")
	require.Nil(t, err)
	require.True(t, last.IsZero())

	// save
	d := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	err = store.SaveLastDate(ctx, "some-job", d)
	require.Nil(t, err)
	last, err = store.GetLastDate(ctx, "some-job")
	require.Nil(t, err)
	require.Equal(t, d.Format("2006-01-02"), last.Format("2006-01-02"))

	// upsert (update existing)
	d2 := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	err = store.SaveLastDate(ctx, "some-job", d2)
	require.Nil(t, err)
	last, err = store.GetLastDate(ctx, "some-job")
	require.Nil(t, err)
	require.Equal(t, d2.Format("2006-01-02"), last.Format("2006-01-02"))

	var count int
	err = db.Core.NewSelect().Model((*database.CronCheckpoint)(nil)).
		ColumnExpr("COUNT(*)").Scan(ctx, &count)
	require.Nil(t, err)
	require.Equal(t, 1, count) // no duplicate rows
}

// sqlFixturesAccountStatementDailySummary shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountStatementDailySummary = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountStatementDailySummaries_9a51b36": `SELECT "id", "user_uuid", "sku_id", "scene", "customer_id", "created_at", "total_value", "total_consumption", COUNT(*) OVER() AS total_count FROM (SELECT "account_statement_daily_summary"."user_uuid", "account_statement_daily_summary"."sku_id", "account_statement_daily_summary"."scene", "account_statement_daily_summary"."customer_id", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM "account_statement_daily_summaries" AS "account_statement_daily_summary" WHERE (scene NOT IN (15, 16)) AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY "user_uuid", "sku_id", "scene", "customer_id") AS grouped LIMIT 10`,
		"insertAccountStatementDailySummaries_52d0dd2": `INSERT INTO "account_statement_daily_summaries" ("id", "bill_date", "user_uuid", "sku_id", "scene", "customer_id", "total_value", "total_consumption", "total_count", "min_id", "min_created_at", "created_at", "updated_at") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 1, 10, 'inst-1', 10, DEFAULT, 1, 10, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING "id", "total_consumption", "created_at", "updated_at"`,
		"insertStatement_17e55ad":                      `INSERT INTO account_statement_daily_summaries (bill_date, user_uuid, sku_id, scene, customer_id, total_value, total_consumption, total_count, min_id, min_created_at) SELECT '2026-07-13 00:00:00+00:00'::date AS bill_date, user_uuid, COALESCE(sku_id, 0) AS sku_id, scene, COALESCE(customer_id, '') AS customer_id, SUM(value) AS total_value, SUM(consumption) AS total_consumption, COUNT(*) AS total_count, MIN(id) AS min_id, MIN(created_at) AS min_created_at FROM account_statements WHERE created_at >= '2026-07-13 00:00:00+00:00' AND created_at < '2026-07-14 00:00:00+00:00' AND scene NOT IN (1, 3, 97, 98) GROUP BY user_uuid, COALESCE(sku_id, 0), scene, COALESCE(customer_id, '') ON CONFLICT (bill_date, user_uuid, sku_id, scene, customer_id) DO UPDATE SET total_value = EXCLUDED.total_value, total_consumption = EXCLUDED.total_consumption, total_count = EXCLUDED.total_count, min_id = EXCLUDED.min_id, min_created_at = EXCLUDED.min_created_at, updated_at = current_timestamp;`,
		"selectAccountStatementDailySummaries_1837490": `SELECT "account_statement_daily_summary"."id", "account_statement_daily_summary"."bill_date", "account_statement_daily_summary"."user_uuid", "account_statement_daily_summary"."sku_id", "account_statement_daily_summary"."scene", "account_statement_daily_summary"."customer_id", "account_statement_daily_summary"."total_value", "account_statement_daily_summary"."total_consumption", "account_statement_daily_summary"."total_count", "account_statement_daily_summary"."min_id", "account_statement_daily_summary"."min_created_at", "account_statement_daily_summary"."created_at", "account_statement_daily_summary"."updated_at" FROM "account_statement_daily_summaries" AS "account_statement_daily_summary"`,
		"selectAccountStatementDailySummaries_04e4110": `SELECT COUNT(*) FROM "account_statement_daily_summaries" AS "account_statement_daily_summary"`,
		"selectCronCheckpoints_676856c":                `SELECT "cron_checkpoint"."job_name", "cron_checkpoint"."last_date", "cron_checkpoint"."created_at", "cron_checkpoint"."updated_at" FROM "cron_checkpoints" AS "cron_checkpoint" WHERE (job_name = 'some-job')`,
		"selectCronCheckpoints_eab39c9":                `SELECT "cron_checkpoint"."job_name", "cron_checkpoint"."last_date", "cron_checkpoint"."created_at", "cron_checkpoint"."updated_at" FROM "cron_checkpoints" AS "cron_checkpoint" WHERE (job_name = 'statement_daily_summary')`,
		"insertStatement_f651843":                      `INSERT INTO account_statement_daily_summaries (bill_date, user_uuid, sku_id, scene, customer_id, total_value, total_consumption, total_count, min_id, min_created_at) SELECT '{{timestamp}}'::date AS bill_date, user_uuid, COALESCE(sku_id, 0) AS sku_id, scene, COALESCE(customer_id, '') AS customer_id, SUM(value) AS total_value, SUM(consumption) AS total_consumption, COUNT(*) AS total_count, MIN(id) AS min_id, MIN(created_at) AS min_created_at FROM account_statements WHERE created_at >= '{{timestamp}}' AND created_at < '{{timestamp}}' AND scene NOT IN (1, 3, 97, 98) GROUP BY user_uuid, COALESCE(sku_id, 0), scene, COALESCE(customer_id, '') ON CONFLICT (bill_date, user_uuid, sku_id, scene, customer_id) DO UPDATE SET total_value = EXCLUDED.total_value, total_consumption = EXCLUDED.total_consumption, total_count = EXCLUDED.total_count, min_id = EXCLUDED.min_id, min_created_at = EXCLUDED.min_created_at, updated_at = current_timestamp;`,
		"insertCronCheckpoints_aecd368":                `INSERT INTO "cron_checkpoints" AS "cron_checkpoint" ("job_name", "last_date", "created_at", "updated_at") VALUES ('statement_daily_summary', '{{timestamp}}', DEFAULT, DEFAULT) ON CONFLICT (job_name) DO UPDATE SET last_date = EXCLUDED.last_date, updated_at = current_timestamp RETURNING "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"accountStatementDailySummariesFields_50f7a31": {"id", "user_uuid", "sku_id", "scene", "customer_id", "created_at", "total_value", "total_consumption", "total_count"},
		"accountStatementsFields_b01547d":              {"id", "op_uid", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementDailySummariesFields_7bccd14": {"id", "bill_date", "user_uuid", "sku_id", "scene", "customer_id", "total_value", "total_consumption", "total_count", "min_id", "min_created_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountStatementDailySummaryStore_ListByUserAndSku": {
			"default": `[
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 1, 10, 'inst-1', 10, 1, 1, 100, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:18:37.475941Z"},{"time":"2026-11-04T17:18:37.475941Z"}]]},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-15 00:00:00+00:00', 'user-a', 1, 10, 'inst-1', 20, 2, 1, 200, '2026-07-15 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:18:37.475941Z"},{"time":"2026-11-04T17:18:37.475941Z"}]]},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-08-01 00:00:00+00:00', 'user-a', 1, 10, 'inst-1', 999, 999, 1, 300, '2026-08-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:18:37.475941Z"},{"time":"2026-11-04T17:18:37.475941Z"}]]},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-b', 1, 11, 'inst-2', 5, 0.5, 1, 400, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[14,{"time":"2026-11-04T17:18:37.475941Z"},{"time":"2026-11-04T17:18:37.475941Z"}]]},
{"sql_ref":"selectAccountStatementDailySummaries_9a51b36","columns_ref":"accountStatementDailySummariesFields_50f7a31","rows":[
  [100,"user-a",1,10,"inst-1",{"time":"2026-07-01T00:00:00Z"},{"float":30},{"float":3},2],
  [400,"user-b",1,11,"inst-2",{"time":"2026-07-01T00:00:00Z"},{"float":5},{"float":0.5},2]
]},
{"sql":"SELECT \"id\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"created_at\", \"total_value\", \"total_consumption\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_statement_daily_summary\".\"user_uuid\", \"account_statement_daily_summary\".\"sku_id\", \"account_statement_daily_summary\".\"scene\", \"account_statement_daily_summary\".\"customer_id\", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM \"account_statement_daily_summaries\" AS \"account_statement_daily_summary\" WHERE (user_uuid = 'user-a') AND (scene NOT IN (15, 16)) AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\") AS grouped LIMIT 10","rows":[[100,"user-a",1,10,"inst-1",{"time":"2026-07-01T00:00:00Z"},{"float":30},{"float":3},1]],"columns_ref":"accountStatementDailySummariesFields_50f7a31"}
]`,
		},
		"TestAccountStatementDailySummaryStore_ListByUserAndSku_ExcludesApiScenes": {
			"default": `[
{"columns":["id","total_consumption","created_at","updated_at"],"rows":[[18,null,{"time":"2026-11-04T17:18:37.547581Z"},{"time":"2026-11-04T17:18:37.547581Z"}]],"sql_ref":"insertAccountStatementDailySummaries_52d0dd2"},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 2, 15, 'inst-2', 20, DEFAULT, 1, 20, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"total_consumption\", \"created_at\", \"updated_at\"","columns":["id","total_consumption","created_at","updated_at"],"rows":[[19,null,{"time":"2026-11-04T17:18:37.547581Z"},{"time":"2026-11-04T17:18:37.547581Z"}]]},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 3, 16, 'inst-3', 30, DEFAULT, 1, 30, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"total_consumption\", \"created_at\", \"updated_at\"","columns":["id","total_consumption","created_at","updated_at"],"rows":[[20,null,{"time":"2026-11-04T17:18:37.547581Z"},{"time":"2026-11-04T17:18:37.547581Z"}]]},
{"rows":[[10,"user-a",1,10,"inst-1",{"time":"2026-07-01T00:00:00Z"},{"float":10},null,1]],"sql_ref":"selectAccountStatementDailySummaries_9a51b36","columns_ref":"accountStatementDailySummariesFields_50f7a31"}
]`,
		},
		"TestAccountStatementDailySummaryStore_ListByUserAndSku_FiltersAndPaging": {
			"default": `[
{"columns":["id","total_consumption","created_at","updated_at"],"rows":[[15,null,{"time":"2026-11-04T17:18:37.510043Z"},{"time":"2026-11-04T17:18:37.510043Z"}]],"sql_ref":"insertAccountStatementDailySummaries_52d0dd2"},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 1, 11, 'inst-2', 20, DEFAULT, 1, 20, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"total_consumption\", \"created_at\", \"updated_at\"","columns":["id","total_consumption","created_at","updated_at"],"rows":[[16,null,{"time":"2026-11-04T17:18:37.510043Z"},{"time":"2026-11-04T17:18:37.510043Z"}]]},
{"sql":"INSERT INTO \"account_statement_daily_summaries\" (\"id\", \"bill_date\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"total_value\", \"total_consumption\", \"total_count\", \"min_id\", \"min_created_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2026-07-01 00:00:00+00:00', 'user-a', 2, 10, 'inst-1', 30, DEFAULT, 1, 30, '2026-07-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"total_consumption\", \"created_at\", \"updated_at\"","columns":["id","total_consumption","created_at","updated_at"],"rows":[[17,null,{"time":"2026-11-04T17:18:37.510043Z"},{"time":"2026-11-04T17:18:37.510043Z"}]]},
{"sql":"SELECT \"id\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"created_at\", \"total_value\", \"total_consumption\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_statement_daily_summary\".\"user_uuid\", \"account_statement_daily_summary\".\"sku_id\", \"account_statement_daily_summary\".\"scene\", \"account_statement_daily_summary\".\"customer_id\", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM \"account_statement_daily_summaries\" AS \"account_statement_daily_summary\" WHERE (scene = 11) AND (scene NOT IN (15, 16)) AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\") AS grouped LIMIT 10","rows":[[20,"user-a",1,11,"inst-2",{"time":"2026-07-01T00:00:00Z"},{"float":20},null,1]],"columns_ref":"accountStatementDailySummariesFields_50f7a31"},
{"sql":"SELECT \"id\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"created_at\", \"total_value\", \"total_consumption\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_statement_daily_summary\".\"user_uuid\", \"account_statement_daily_summary\".\"sku_id\", \"account_statement_daily_summary\".\"scene\", \"account_statement_daily_summary\".\"customer_id\", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM \"account_statement_daily_summaries\" AS \"account_statement_daily_summary\" WHERE (scene NOT IN (15, 16)) AND (customer_id = 'inst-2') AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\") AS grouped LIMIT 10","rows":[[20,"user-a",1,11,"inst-2",{"time":"2026-07-01T00:00:00Z"},{"float":20},null,1]],"columns_ref":"accountStatementDailySummariesFields_50f7a31"},
{"sql":"SELECT \"id\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"created_at\", \"total_value\", \"total_consumption\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_statement_daily_summary\".\"user_uuid\", \"account_statement_daily_summary\".\"sku_id\", \"account_statement_daily_summary\".\"scene\", \"account_statement_daily_summary\".\"customer_id\", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM \"account_statement_daily_summaries\" AS \"account_statement_daily_summary\" WHERE (scene NOT IN (15, 16)) AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\") AS grouped LIMIT 2","columns_ref":"accountStatementDailySummariesFields_50f7a31","rows":[
  [10,"user-a",1,10,"inst-1",{"time":"2026-07-01T00:00:00Z"},{"float":10},null,3],
  [20,"user-a",1,11,"inst-2",{"time":"2026-07-01T00:00:00Z"},{"float":20},null,3]
]},
{"sql":"SELECT \"id\", \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\", \"created_at\", \"total_value\", \"total_consumption\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_statement_daily_summary\".\"user_uuid\", \"account_statement_daily_summary\".\"sku_id\", \"account_statement_daily_summary\".\"scene\", \"account_statement_daily_summary\".\"customer_id\", MIN(min_id) AS id, MIN(min_created_at) AS created_at, SUM(total_value) AS total_value, SUM(total_consumption) AS total_consumption FROM \"account_statement_daily_summaries\" AS \"account_statement_daily_summary\" WHERE (scene NOT IN (15, 16)) AND (bill_date >= '2026-07-01' AND bill_date < '2026-08-01') GROUP BY \"user_uuid\", \"sku_id\", \"scene\", \"customer_id\") AS grouped LIMIT 2 OFFSET 2","rows":[[30,"user-a",2,10,"inst-1",{"time":"2026-07-01T00:00:00Z"},{"float":30},null,3]],"columns_ref":"accountStatementDailySummariesFields_50f7a31"}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummary": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'f87b9791-aaa8-5d3b-8cc0-bf5afa71eb4c', 'user-a', 10, 10, DEFAULT, '2026-07-13 01:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 1, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[4,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'b86b5f3f-8635-5d40-ac88-c71f9e4f5692', 'user-a', 20, 10, DEFAULT, '2026-07-13 02:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 2, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[5,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'f3556636-47cf-5175-8be0-74d995acb36c', 'user-a', 5, 10, DEFAULT, '2026-07-13 03:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 0.5, 0, '', '', 2, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[6,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '92d0205a-25b2-5482-9d69-c0566f2f115d', 'user-b', 7, 11, DEFAULT, '2026-07-13 04:00:00+00:00', 'inst-2', '0001-01-01 00:00:00+00:00', 0, '', 3, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[7,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '9e90d92f-7c6c-50e2-bdb2-57d4c994bb98', 'user-a', 100, 10, DEFAULT, '2026-07-14 01:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 100, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[8,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"affected":3,"sql_ref":"insertStatement_17e55ad"},
{"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14","rows":[
  [1,"2026-07-13","user-a",1,10,"inst-1",{"float":30},{"float":3},2,4,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:18:37.325219Z"},{"time":"2026-11-04T17:18:37.325219Z"}],
  [2,"2026-07-13","user-a",2,10,"inst-1",{"float":5},{"float":0.5},1,6,{"time":"2026-07-13T03:00:00Z"},{"time":"2026-11-04T17:18:37.325219Z"},{"time":"2026-11-04T17:18:37.325219Z"}],
  [3,"2026-07-13","user-b",1,11,"inst-2",{"float":7},{"float":3},1,7,{"time":"2026-07-13T04:00:00Z"},{"time":"2026-11-04T17:18:37.325219Z"},{"time":"2026-11-04T17:18:37.325219Z"}]
]},
{"affected":3,"sql_ref":"insertStatement_17e55ad"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAccountStatementDailySummaries_04e4110"}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummary_ExcludesChargeScenes": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '29b22206-ca11-5994-8c97-9b527df54246', 'user-a', -10, 10, DEFAULT, '2026-07-13 01:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 1, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[15,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'e9ad40de-863a-5070-b8e2-a15cbbdb06e1', 'user-a', 100, 1, DEFAULT, '2026-07-13 02:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[16,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'c3a08434-ee19-51d9-b24a-f6328d1f7c33', 'user-a', 50, 3, DEFAULT, '2026-07-13 03:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[17,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"affected":1,"sql_ref":"insertStatement_17e55ad"},
{"rows":[[10,"2026-07-13","user-a",1,10,"inst-1",{"float":-10},{"float":1},1,15,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:18:37.438121Z"},{"time":"2026-11-04T17:18:37.438121Z"}]],"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14"}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummary_ExcludesNonConsumptionScenes": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'ec9e900f-c1ad-539d-9012-1dab8595f4c0', 'user-a', -10, 10, DEFAULT, '2026-07-13 01:00:00+00:00', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 1, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[21,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '35f4de59-aaf9-575c-8da0-800680dec7da', 'user-a', -500, 97, DEFAULT, '2026-07-13 02:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[22,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '2043c5b5-42d7-5322-aaf9-cf1f359ac03b', 'user-a', -300, 98, DEFAULT, '2026-07-13 03:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[23,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"affected":1,"sql_ref":"insertStatement_17e55ad"},
{"rows":[[21,"2026-07-13","user-a",1,10,"inst-1",{"float":-10},{"float":1},1,21,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:18:37.438121Z"},{"time":"2026-11-04T17:18:37.438121Z"}]],"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14"},
{"rows":[[21,"user-a",1,10,"inst-1",{"time":"2026-07-13T01:00:00Z"},{"float":-10},{"float":1},1]],"sql_ref":"selectAccountStatementDailySummaries_9a51b36","columns_ref":"accountStatementDailySummariesFields_50f7a31"}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummary_MixedNullAndZeroDimensions": {
			"default": `[
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('b2d2a54d-7032-5f7e-ad92-1de225632b6c', 'user-a', NULL, 10, NULL, -10, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('c0e0020b-0877-5622-b5dc-deea6cbd3ae2', 'user-a', 0, 10, '', -20, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('1925615a-9227-5851-b484-297c1f3c434e', 'user-a', NULL, 10, '', -30, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('e1c65afd-3962-5527-9a82-39bb2c07fea4', 'user-a', 0, 10, NULL, -40, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"affected":1,"sql_ref":"insertStatement_17e55ad"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountStatementDailySummaries_04e4110"},
{"rows":[[9,"2026-07-13","user-a",0,10,"",{"float":-100},{"float":4},4,11,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:18:37.401368Z"},{"time":"2026-11-04T17:18:37.401368Z"}]],"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14"}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummary_NullDimensionsIdempotent": {
			"default": `[
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('9984e4ec-aedd-550a-96a1-4d23cec6a6e8', 'user-a', NULL, 10, NULL, -10, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"sql":"INSERT INTO account_statements (event_uuid, user_uuid, sku_id, scene, customer_id, value, consumption, created_at) VALUES ('fc84fc7b-49de-548e-8a65-df0ef70ea63e', 'user-a', NULL, 10, NULL, -20, 1, '2026-07-13 01:00:00+00:00')","affected":1},
{"affected":1,"sql_ref":"insertStatement_17e55ad"},
{"affected":1,"sql_ref":"insertStatement_17e55ad"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountStatementDailySummaries_04e4110"},
{"rows":[[7,"2026-07-13","user-a",0,10,"",{"float":-30},{"float":2},2,9,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:18:37.361929Z"},{"time":"2026-11-04T17:18:37.361929Z"}]],"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14"}
]`,
		},
		"TestCronCheckpointStore_GetSave": {
			"default": `[
{"columns":["job_name","last_date","created_at","updated_at"],"sql_ref":"selectCronCheckpoints_676856c"},
{"sql":"INSERT INTO \"cron_checkpoints\" AS \"cron_checkpoint\" (\"job_name\", \"last_date\", \"created_at\", \"updated_at\") VALUES ('some-job', '2026-07-13 00:00:00+00:00', DEFAULT, DEFAULT) ON CONFLICT (job_name) DO UPDATE SET last_date = EXCLUDED.last_date, updated_at = current_timestamp RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:37.584877Z"},{"time":"2026-11-04T17:18:37.584877Z"}]]},
{"columns":["job_name","last_date","created_at","updated_at"],"rows":[["some-job","2026-07-13",{"time":"2026-11-04T17:18:37.584877Z"},{"time":"2026-11-04T17:18:37.584877Z"}]],"sql_ref":"selectCronCheckpoints_676856c"},
{"sql":"INSERT INTO \"cron_checkpoints\" AS \"cron_checkpoint\" (\"job_name\", \"last_date\", \"created_at\", \"updated_at\") VALUES ('some-job', '2026-07-14 00:00:00+00:00', DEFAULT, DEFAULT) ON CONFLICT (job_name) DO UPDATE SET last_date = EXCLUDED.last_date, updated_at = current_timestamp RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:37.584877Z"},{"time":"2026-11-04T17:18:37.584877Z"}]]},
{"columns":["job_name","last_date","created_at","updated_at"],"rows":[["some-job","2026-07-14",{"time":"2026-11-04T17:18:37.584877Z"},{"time":"2026-11-04T17:18:37.584877Z"}]],"sql_ref":"selectCronCheckpoints_676856c"},
{"sql":"SELECT COUNT(*) FROM \"cron_checkpoints\" AS \"cron_checkpoint\"","columns":["count"],"rows":[[1]]}
]`,
		},
		"TestAccountStatementDailySummaryStore_UpsertSummaryAndCheckpoint": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'eb6f1c73-c5fd-594d-a92c-7a5fc0d03f77', 'user-a', 10, 10, DEFAULT, '{{timestamp}}', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 1, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[18,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '653aebe9-fd89-5aa4-a1f4-4ed696734246', 'user-a', 20, 10, DEFAULT, '{{timestamp}}', 'inst-1', '0001-01-01 00:00:00+00:00', 0, '', 2, 0, '', '', 1, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[19,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_b01547d"},
{"columns":["job_name","last_date","created_at","updated_at"],"sql_ref":"selectCronCheckpoints_eab39c9"},
{"tx":"begin"},
{"affected":1,"sql_ref":"insertStatement_f651843"},
{"columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:09.90494Z"},{"time":"2026-11-04T17:38:09.90494Z"}]],"sql_ref":"insertCronCheckpoints_aecd368"},
{"tx":"commit"},
{"columns":["job_name","last_date","created_at","updated_at"],"rows":[["statement_daily_summary","2026-07-13",{"time":"2026-11-04T17:38:09.90494Z"},{"time":"2026-11-04T17:38:09.90494Z"}]],"sql_ref":"selectCronCheckpoints_eab39c9"},
{"rows":[[1,"2026-07-13","user-a",1,10,"inst-1",{"float":30},{"float":3},2,18,{"time":"2026-07-13T01:00:00Z"},{"time":"2026-11-04T17:38:09.90494Z"},{"time":"2026-11-04T17:38:09.90494Z"}]],"sql_ref":"selectAccountStatementDailySummaries_1837490","columns_ref":"accountStatementDailySummariesFields_7bccd14"},
{"tx":"begin"},
{"affected":1,"sql_ref":"insertStatement_f651843"},
{"columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:09.90494Z"},{"time":"2026-11-04T17:38:09.90494Z"}]],"sql_ref":"insertCronCheckpoints_aecd368"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountStatementDailySummaries_04e4110"}
]`,
		},
	},
})
