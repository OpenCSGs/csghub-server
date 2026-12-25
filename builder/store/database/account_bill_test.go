package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountBillStore_List(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountBill)
	ctx := context.TODO()

	dt := time.Date(2022, 11, 22, 3, 0, 0, 0, time.UTC)

	bills := []database.AccountBill{
		{
			// included
			UserUUID: "foo", Value: 3, Consumption: 4, RegularValue: -4,
			BillDate: dt.Add(-3 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder, ReasoningToken: 1,
		},
		{
			// not included, date
			UserUUID: "foo", Value: 4, Consumption: 5,
			BillDate: dt.Add(6 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder,
		},
		{
			// included
			UserUUID: "foo", Value: 5, Consumption: 6, RegularValue: -6,
			BillDate: dt.Add(-1 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder, ReasoningToken: 2,
		},
		{
			// not included, date
			UserUUID: "foo", Value: 10, Consumption: 11,
			BillDate: dt.Add(-6 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder,
		},
		{
			// included
			UserUUID: "foo", Value: 20, Consumption: 21, RegularValue: -25,
			BillDate: dt.Add(2 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder, ReasoningToken: 3,
		},
		{
			// included
			UserUUID: "foo", Value: 20, Consumption: 21, RegularValue: -25,
			BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
			Scene: types.ScenePayOrder, ReasoningToken: 4,
		},
		{
			// not included, scene
			UserUUID: "foo", Value: 30, Consumption: 31,
			BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
			Scene: types.SceneMultiSync,
		},
		{
			// not included, uuid
			UserUUID: "bar", Value: 6, Consumption: 7,
			BillDate: dt, CustomerID: "c1", Scene: types.ScenePayOrder,
		},
		{
			// not included, uuid
			UserUUID: "bar", Value: 7, Consumption: 8,
			BillDate: dt.Add(1 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.ScenePayOrder,
		},
	}

	_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
	require.Nil(t, err)

	store := database.NewAccountBillStoreWithDB(db)
	res, err := store.ListByUserIDAndDate(ctx, types.AcctBillsReq{
		TargetUUID: "foo",
		Scene:      2, // ScenePayOrder
		StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
		EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
		Per:        20,
		Page:       1,
	})
	require.Nil(t, err)
	require.Equal(t, 2, len(res.Data))
	// CreatedAt is populated by min(created_at) from DB, so only check aggregate fields
	require.Equal(t, float64(31), res.Data[0].Consumption)
	require.Equal(t, "c1", res.Data[0].InstanceName)
	require.Equal(t, float64(28), res.Data[0].Value)
	require.Equal(t, float64(-35), res.Data[0].RegularValue)
	require.Equal(t, float64(6), res.Data[0].ReasoningToken)
	require.Equal(t, float64(21), res.Data[1].Consumption)
	require.Equal(t, "c2", res.Data[1].InstanceName)
	require.Equal(t, float64(20), res.Data[1].Value)
	require.Equal(t, float64(-25), res.Data[1].RegularValue)
	require.Equal(t, float64(4), res.Data[1].ReasoningToken)
	require.Equal(t, float64(10), res.TotalReasoningToken)
	require.Equal(t, float64(-60), res.TotalRegularValue)

}

func TestAccountBillStore_ListWithDeployJoin(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountBill)
	ctx := context.TODO()

	dt := time.Date(2022, 11, 22, 3, 0, 0, 0, time.UTC)

	deploys := []database.Deploy{
		{
			SvcName:   "c2",
			SpaceID:   1,
			Status:    1,
			GitPath:   "path",
			GitBranch: "main",
			Template:  "tpl",
			Hardware:  "hw",
			UserID:    1,
		},
		{
			SvcName:   "c1",
			SpaceID:   2,
			Status:    1,
			GitPath:   "path",
			GitBranch: "main",
			Template:  "tpl",
			Hardware:  "hw",
			UserID:    2,
		},
	}
	_, err := db.Operator.Core.NewInsert().Model(&deploys).Exec(ctx)
	require.Nil(t, err)

	// Give deploys distinct created_at values so d.created_at DESC is deterministic
	_, err = db.Operator.Core.NewUpdate().
		Model((*database.Deploy)(nil)).
		Set("created_at = ?", dt.Add(2*24*time.Hour)).
		Where("svc_name = 'c2'").
		Exec(ctx)
	require.Nil(t, err)
	_, err = db.Operator.Core.NewUpdate().
		Model((*database.Deploy)(nil)).
		Set("created_at = ?", dt.Add(1*24*time.Hour)).
		Where("svc_name = 'c1'").
		Exec(ctx)
	require.Nil(t, err)

	bills := []database.AccountBill{
		{
			UserUUID: "foo", Value: 3, Consumption: 4,
			BillDate: dt.Add(-3 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.SceneSpace,
		},
		{
			UserUUID: "foo", Value: 5, Consumption: 6,
			BillDate: dt.Add(-1 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.SceneSpace,
		},
		{
			UserUUID: "foo", Value: 20, Consumption: 21,
			BillDate: dt.Add(2 * 24 * time.Hour), CustomerID: "c1",
			Scene: types.SceneSpace,
		},
		{
			UserUUID: "foo", Value: 20, Consumption: 21,
			BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
			Scene: types.SceneSpace,
		},
	}
	_, err = db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
	require.Nil(t, err)

	store := database.NewAccountBillStoreWithDB(db)
	res, err := store.ListByUserIDAndDate(ctx, types.AcctBillsReq{
		TargetUUID: "foo",
		Scene:      types.SceneSpace,
		StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
		EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
		Per:        20,
		Page:       1,
	})
	require.Nil(t, err)
	require.Equal(t, 2, len(res.Data))
	// c2 deploy has later created_at, so d.created_at DESC puts c2 first
	require.Equal(t, "c2", res.Data[0].InstanceName)
	require.Equal(t, float64(21), res.Data[0].Consumption)
	require.Equal(t, float64(20), res.Data[0].Value)
	require.Equal(t, "c1", res.Data[1].InstanceName)
	require.Equal(t, float64(31), res.Data[1].Consumption)
	require.Equal(t, float64(28), res.Data[1].Value)

}

// TestAccountBillStore_ListBillsDetailByUserID owns setup and SQL expectations for each selected scenario.
func TestAccountBillStore_ListBillsDetailByUserID(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountBill.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountBill)
		ctx := context.TODO()

		dt := time.Date(2022, 11, 22, 3, 0, 0, 0, time.UTC)
		bills := []database.AccountBill{
			{
				UserUUID: "foo", Value: 3, Consumption: 4,
				BillDate: dt.Add(-3 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 10, CompletionToken: 20,
			},
			{
				UserUUID: "foo", Value: 4, Consumption: 5,
				BillDate: dt.Add(6 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 15, CompletionToken: 25,
			},
			{
				UserUUID: "foo", Value: 5, Consumption: 6,
				BillDate: dt.Add(-1 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 30, CompletionToken: 40,
			},
			{
				UserUUID: "foo", Value: 10, Consumption: 11,
				BillDate: dt.Add(-6 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 50, CompletionToken: 60,
			},
			{
				UserUUID: "foo", Value: 20, Consumption: 21,
				BillDate: dt.Add(2 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 70, CompletionToken: 80,
			},
			{
				UserUUID: "foo", Value: 20, Consumption: 21,
				BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
				Scene: types.ScenePayOrder, PromptToken: 90, CompletionToken: 100,
			},
			{
				UserUUID: "foo", Value: 30, Consumption: 31,
				BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
				Scene: types.SceneMultiSync, PromptToken: 110, CompletionToken: 120,
			},
			{
				UserUUID: "bar", Value: 6, Consumption: 7,
				BillDate: dt, CustomerID: "c1", Scene: types.ScenePayOrder,
				PromptToken: 130, CompletionToken: 140,
			},
			{
				UserUUID: "bar", Value: 7, Consumption: 8,
				BillDate: dt.Add(1 * 24 * time.Hour), CustomerID: "c1",
				Scene: types.ScenePayOrder, PromptToken: 150, CompletionToken: 160,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountBillStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list all bills detail without instance name filter", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.ScenePayOrder),
				StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 4, len(res.Data))
			require.Equal(t, 4, res.Total)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list bills detail with instance name filter", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID:   "foo",
				Scene:        int(types.ScenePayOrder),
				StartDate:    dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:      dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				InstanceName: "c1",
				Per:          20,
				Page:         1,
			})
			require.Nil(t, err)
			require.Equal(t, 3, len(res.Data))
			require.Equal(t, 3, res.Total)
			for _, bill := range res.Data {
				require.Equal(t, "c1", bill.CustomerID)
			}
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list bills detail with pagination", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.ScenePayOrder),
				StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				Per:        2,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))
			require.Equal(t, 4, res.Total)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list bills detail with page 2", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.ScenePayOrder),
				StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				Per:        2,
				Page:       2,
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))
			require.Equal(t, 4, res.Total)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list bills detail with different scene", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.SceneMultiSync),
				StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(res.Data))
			require.Equal(t, 1, res.Total)
			require.Equal(t, types.SceneMultiSync, res.Data[0].Scene)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list bills detail with different user", Run: func() {
			res, err := store.ListBillsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "bar",
				Scene:      int(types.ScenePayOrder),
				StartDate:  dt.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(5 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))
			require.Equal(t, 2, res.Total)
		}})
		return fixtureCases
	})
}

// TestAccountBillStore_SumValueByAPIKey owns setup and SQL expectations for each selected scenario.
func TestAccountBillStore_SumValueByAPIKey(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountBill.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountBill)
		ctx := context.TODO()

		dt := time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC)
		bills := []database.AccountBill{
			{
				UserUUID: "user1", Value: 10, Consumption: 20,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 20, Consumption: 30,
				BillDate: dt.Add(1 * 24 * time.Hour), CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 30, Consumption: 40,
				BillDate: dt.Add(2 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 5, Consumption: 10,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 2,
			},
			{
				UserUUID: "user1", Value: 100, Consumption: 200,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.ScenePayOrder,
				TokenID: 1,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountBillStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum all values for api key 1", Run: func() {
			result, err := store.SumValueByAPIKey(ctx, 1)
			require.Nil(t, err)
			require.Equal(t, float64(60), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum all values for api key 2", Run: func() {
			result, err := store.SumValueByAPIKey(ctx, 2)
			require.Nil(t, err)
			require.Equal(t, float64(5), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum values for non-existent api key", Run: func() {
			result, err := store.SumValueByAPIKey(ctx, 3)
			require.Nil(t, err)
			require.Equal(t, float64(0), result)
		}})
		return fixtureCases
	})
}

// TestAccountBillStore_SumValueByAPIKeyBetween owns setup and SQL expectations for each selected scenario.
func TestAccountBillStore_SumValueByAPIKeyBetween(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountBill.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountBill)
		ctx := context.TODO()

		dt := time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC)
		bills := []database.AccountBill{
			{
				UserUUID: "user1", Value: 10, Consumption: 20,
				BillDate: dt.Add(-5 * 24 * time.Hour), CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 20, Consumption: 30,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 30, Consumption: 40,
				BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 40, Consumption: 50,
				BillDate: dt.Add(5 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 50, Consumption: 60,
				BillDate: dt.Add(10 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Value: 100, Consumption: 200,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.ScenePayOrder,
				TokenID: 1,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountBillStoreWithDB(db)

		startDate := dt.Add(-1 * 24 * time.Hour)
		endDate := dt.Add(5 * 24 * time.Hour)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum values within date range", Run: func() {
			result, err := store.SumValueByAPIKeyBetween(ctx, 1, startDate, endDate)
			require.Nil(t, err)
			require.Equal(t, float64(90), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum values for different api key", Run: func() {
			result, err := store.SumValueByAPIKeyBetween(ctx, 2, startDate, endDate)
			require.Nil(t, err)
			require.Equal(t, float64(0), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum values in range", Run: func() {
			inRangeStart := dt.Add(-3 * 24 * time.Hour)
			inRangeEnd := dt.Add(3 * 24 * time.Hour)
			result, err := store.SumValueByAPIKeyBetween(ctx, 1, inRangeStart, inRangeEnd)
			require.Nil(t, err)
			require.Equal(t, float64(50), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum values for different api key#01", Run: func() {
			result, err := store.SumValueByAPIKeyBetween(ctx, 2, startDate, endDate)
			require.Nil(t, err)
			require.Equal(t, float64(0), result)
		}})
		return fixtureCases
	})
}

// TestAccountBillStore_SumConsumptionByAPIKey owns setup and SQL expectations for each selected scenario.
func TestAccountBillStore_SumConsumptionByAPIKey(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountBill.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountBill)
		ctx := context.TODO()

		dt := time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC)
		bills := []database.AccountBill{
			{
				UserUUID: "user1", Consumption: 20,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 30,
				BillDate: dt.Add(1 * 24 * time.Hour), CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 40,
				BillDate: dt.Add(2 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 10,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 2,
			},
			{
				UserUUID: "user1", Consumption: 200,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.ScenePayOrder,
				TokenID: 1,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountBillStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum all consumption for api key 1", Run: func() {
			result, err := store.SumConsumptionByAPIKey(ctx, 1)
			require.Nil(t, err)
			require.Equal(t, float64(90), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum all consumption for api key 2", Run: func() {
			result, err := store.SumConsumptionByAPIKey(ctx, 2)
			require.Nil(t, err)
			require.Equal(t, float64(10), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum consumption for non-existent api key", Run: func() {
			result, err := store.SumConsumptionByAPIKey(ctx, 3)
			require.Nil(t, err)
			require.Equal(t, float64(0), result)
		}})
		return fixtureCases
	})
}

// TestAccountBillStore_SumConsumptionByAPIKeyBetween owns setup and SQL expectations for each selected scenario.
func TestAccountBillStore_SumConsumptionByAPIKeyBetween(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountBill.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountBill)
		ctx := context.TODO()

		dt := time.Date(2024, 3, 15, 0, 0, 0, 0, time.UTC)
		bills := []database.AccountBill{
			{
				UserUUID: "user1", Consumption: 20,
				BillDate: dt.Add(-5 * 24 * time.Hour), CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 30,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 40,
				BillDate: dt.Add(3 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 50,
				BillDate: dt.Add(5 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 60,
				BillDate: dt.Add(10 * 24 * time.Hour), CustomerID: "c2",
				Scene:   types.SceneModelServerless,
				TokenID: 1,
			},
			{
				UserUUID: "user1", Consumption: 200,
				BillDate: dt, CustomerID: "c1",
				Scene:   types.ScenePayOrder,
				TokenID: 1,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&bills).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountBillStoreWithDB(db)

		startDate := dt.Add(-1 * 24 * time.Hour)
		endDate := dt.Add(5 * 24 * time.Hour)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum consumption within date range", Run: func() {
			result, err := store.SumConsumptionByAPIKeyBetween(ctx, 1, startDate, endDate)
			require.Nil(t, err)
			require.Equal(t, float64(120), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum consumption for different api key", Run: func() {
			result, err := store.SumConsumptionByAPIKeyBetween(ctx, 2, startDate, endDate)
			require.Nil(t, err)
			require.Equal(t, float64(0), result)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "sum consumption in range", Run: func() {
			inRangeStart := dt.Add(-3 * 24 * time.Hour)
			inRangeEnd := dt.Add(3 * 24 * time.Hour)
			result, err := store.SumConsumptionByAPIKeyBetween(ctx, 1, inRangeStart, inRangeEnd)
			require.Nil(t, err)
			require.Equal(t, float64(70), result)
		}})
		return fixtureCases
	})
}

// sqlFixturesAccountBill shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountBill = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountBills_a5ea30f": `SELECT count(*) FROM "account_bills" AS "account_bill" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0)`,
		"selectAccountBills_798f630": `SELECT SUM(value) AS total_value FROM "account_bills" WHERE (token_id = 2) AND (scene = 15) AND (bill_date >= '2024-03-14 00:00:00+00:00' AND bill_date <= '2024-03-20 00:00:00+00:00')`,
	},
	Columns: map[string][]string{
		"accountBillsFields_e4a3908": {"id", "api_key", "count", "token_id", "data_type", "resolution", "duration", "voucher_no", "voucher_value", "cash_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
		"accountBillsFields_51eebcc": {"total_value", "total_consumption", "total_prompt_token", "total_prompt_cached_token", "total_completion_token", "total_reasoning_token", "total_voucher_value", "total_cash_value", "total_duration", "total_count"},
		"accountBillsFields_29edef3": {"instance_name", "data_type", "resolution", "unit_type", "value", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "voucher_value", "cash_value", "duration", "count", "created_at"},
		"accountBillsFields_dfb9e33": {"id", "bill_date", "user_uuid", "scene", "customer_id", "value", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "count", "token_id", "data_type", "resolution", "duration", "voucher_no", "voucher_value", "cash_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
		"accountBillsFields_bb048c5": {"id", "api_key", "count", "data_type", "resolution", "duration", "voucher_no", "voucher_value", "cash_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountBillStore_List": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 0, 0, 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, -4, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 0, 0, 0, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, -6, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 0, 0, 0, 3, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, -25, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 0, 0, 0, 4, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, -25, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"created_at\", \"updated_at\", \"regular_value\"","columns_ref":"accountBillsFields_e4a3908","rows":[[1,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[2,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[3,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[4,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[5,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[6,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[7,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[8,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}],[9,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.490413Z"},{"time":"2026-11-04T17:18:36.490413Z"}]]},
{"sql":"WITH _count_wrapper AS (SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, min(created_at) as created_at FROM \"account_bills\" AS \"account_bill\" WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 2) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\") SELECT count(*) FROM _count_wrapper","columns":["count"],"rows":[[2]]},
{"sql":"WITH \"grouped_items\" AS (SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, min(created_at) as created_at FROM \"account_bills\" AS \"account_bill\" WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 2) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\") SELECT SUM(value) AS total_value, SUM(consumption) as total_consumption, SUM(prompt_token) as total_prompt_token, SUM(prompt_cached_token) as total_prompt_cached_token, SUM(completion_token) as total_completion_token, SUM(reasoning_token) as total_reasoning_token, SUM(voucher_value) as total_voucher_value, SUM(cash_value) as total_cash_value, SUM(regular_value) as total_regular_value, SUM(duration) as total_duration, SUM(count) as total_count FROM grouped_items","rows":[[{"float":48},{"float":52},{"float":0},{"float":0},{"float":0},{"float":10},{"float":0},{"float":0},{"float":0},{"float":0},{"float":-60}]],"columns":["total_value","total_consumption","total_prompt_token","total_prompt_cached_token","total_completion_token","total_reasoning_token","total_voucher_value","total_cash_value","total_duration","total_count","total_regular_value"]},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, min(created_at) as created_at FROM \"account_bills\" AS \"account_bill\" WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 2) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\" ORDER BY \"created_at\" DESC NULLS LAST, \"customer_id\" LIMIT 20","rows":[["c1","","","",{"float":28},{"float":31},{"float":0},{"float":0},{"float":0},{"float":6},{"float":0},{"float":0},{"float":0},{"float":0},{"time":"2026-11-04T17:18:36.490413Z"},{"float":-35}],["c2","","","",{"float":20},{"float":21},{"float":0},{"float":0},{"float":0},{"float":4},{"float":0},{"float":0},{"float":0},{"float":0},{"time":"2026-11-04T17:18:36.490413Z"},{"float":-25}]],"columns":["instance_name","data_type","resolution","unit_type","value","consumption","prompt_token","prompt_cached_token","completion_token","reasoning_token","voucher_value","cash_value","duration","count","created_at","regular_value"]}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_all_bills_detail_without_instance_name_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountBills_a5ea30f"},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 20","columns_ref":"accountBillsFields_dfb9e33","rows":[[18,"2022-11-24","foo",2,"c1",{"float":20},{"float":21},{"float":70},{"float":0},{"float":80},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"2022-11-21","foo",2,"c1",{"float":5},{"float":6},{"float":30},{"float":0},{"float":40},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[14,"2022-11-19","foo",2,"c1",{"float":3},{"float":4},{"float":10},{"float":0},{"float":20},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"2022-11-25","foo",2,"c2",{"float":20},{"float":21},{"float":90},{"float":0},{"float":100},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_bills_detail_with_instance_name_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"sql":"SELECT count(*) FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (customer_id = 'c1') AND (unit_type = '') AND (token_id = 0) AND (period_id = 0)","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (customer_id = 'c1') AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 20","columns_ref":"accountBillsFields_dfb9e33","rows":[[18,"2022-11-24","foo",2,"c1",{"float":20},{"float":21},{"float":70},{"float":0},{"float":80},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"2022-11-21","foo",2,"c1",{"float":5},{"float":6},{"float":30},{"float":0},{"float":40},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[14,"2022-11-19","foo",2,"c1",{"float":3},{"float":4},{"float":10},{"float":0},{"float":20},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_bills_detail_with_pagination": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountBills_a5ea30f"},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 2","columns_ref":"accountBillsFields_dfb9e33","rows":[[18,"2022-11-24","foo",2,"c1",{"float":20},{"float":21},{"float":70},{"float":0},{"float":80},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"2022-11-21","foo",2,"c1",{"float":5},{"float":6},{"float":30},{"float":0},{"float":40},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_bills_detail_with_page_2": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountBills_a5ea30f"},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 2 OFFSET 2","columns_ref":"accountBillsFields_dfb9e33","rows":[[14,"2022-11-19","foo",2,"c1",{"float":3},{"float":4},{"float":10},{"float":0},{"float":20},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"2022-11-25","foo",2,"c2",{"float":20},{"float":21},{"float":90},{"float":0},{"float":100},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_bills_detail_with_different_scene": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"sql":"SELECT count(*) FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 13) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'foo' and scene = 13) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 20","rows":[[20,"2022-11-25","foo",13,"c2",{"float":30},{"float":31},{"float":110},{"float":0},{"float":120},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]],"columns_ref":"accountBillsFields_dfb9e33"}
]`,
		},
		"TestAccountBillStore_ListBillsDetailByUserID/list_bills_detail_with_different_user": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 2, 'c1', 3, 4, 10, 0, 20, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-28 03:00:00+00:00', 'foo', 2, 'c1', 4, 5, 15, 0, 25, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 2, 'c1', 5, 6, 30, 0, 40, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-16 03:00:00+00:00', 'foo', 2, 'c1', 10, 11, 50, 0, 60, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 2, 'c1', 20, 21, 70, 0, 80, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 2, 'c2', 20, 21, 90, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 13, 'c2', 30, 31, 110, 0, 120, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-22 03:00:00+00:00', 'bar', 2, 'c1', 6, 7, 130, 0, 140, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-23 03:00:00+00:00', 'bar', 2, 'c1', 7, 8, 150, 0, 160, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[[14,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[15,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[16,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[17,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[18,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[19,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[20,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[22,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]},
{"sql":"SELECT count(*) FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'bar' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (bill_date >= '2022-11-17T03:00:00Z' and bill_date <= '2022-11-27T03:00:00Z' and user_uuid = 'bar' and scene = 2) AND (unit_type = '') AND (token_id = 0) AND (period_id = 0) ORDER BY \"customer_id\", \"bill_date\" DESC LIMIT 20","columns_ref":"accountBillsFields_dfb9e33","rows":[[22,"2022-11-23","bar",2,"c1",{"float":7},{"float":8},{"float":150},{"float":0},{"float":160},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}],[21,"2022-11-22","bar",2,"c1",{"float":6},{"float":7},{"float":130},{"float":0},{"float":140},{"float":0},"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.571699Z"},{"time":"2026-11-04T17:18:36.571699Z"}]]}
]`,
		},
		"TestAccountBillStore_ListWithDeployJoin": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 1, 'path', 'main', DEFAULT, DEFAULT, 'tpl', 'hw', DEFAULT, '', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'c2', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 2, 1, 'path', 'main', DEFAULT, DEFAULT, 'tpl', 'hw', DEFAULT, '', 2, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'c1', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","columns":["id","env","secret","image_id","runtime_framework","annotation","task","variables","message","reason","node_affinity","pd","volume_mounts","readiness_probe","status_update_at","created_at","updated_at"],"rows":[
  [1,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}],
  [2,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}]
]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET created_at = '2022-11-24 03:00:00+00:00' WHERE (svc_name = 'c2')","affected":1},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET created_at = '2022-11-23 03:00:00+00:00' WHERE (svc_name = 'c1')","affected":1},
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2022-11-19 03:00:00+00:00', 'foo', 11, 'c1', 3, 4, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-21 03:00:00+00:00', 'foo', 11, 'c1', 5, 6, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-24 03:00:00+00:00', 'foo', 11, 'c1', 20, 21, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2022-11-25 03:00:00+00:00', 'foo', 11, 'c2', 20, 21, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_e4a3908","rows":[
  [10,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}],
  [11,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}],
  [12,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}],
  [13,"",{"float":0},0,"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.530942Z"},{"time":"2026-11-04T17:18:36.530942Z"}]
]},
{"sql":"WITH _count_wrapper AS (SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_bills\" AS \"account_bill\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 11) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\", \"d\".\"created_at\") SELECT count(*) FROM _count_wrapper","columns":["count"],"rows":[[2]]},
{"sql":"WITH \"grouped_items\" AS (SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_bills\" AS \"account_bill\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 11) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\", \"d\".\"created_at\") SELECT SUM(value) AS total_value, SUM(consumption) as total_consumption, SUM(prompt_token) as total_prompt_token, SUM(prompt_cached_token) as total_prompt_cached_token, SUM(completion_token) as total_completion_token, SUM(reasoning_token) as total_reasoning_token, SUM(voucher_value) as total_voucher_value, SUM(cash_value) as total_cash_value, SUM(regular_value) as total_regular_value, SUM(duration) as total_duration, SUM(count) as total_count FROM grouped_items","rows":[[{"float":48},{"float":52},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0}]],"columns_ref":"accountBillsFields_51eebcc"},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, unit_type, sum(value) as value, sum(regular_value) as regular_value, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(voucher_value) as voucher_value, sum(cash_value) as cash_value, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_bills\" AS \"account_bill\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_bill.bill_date >= '2022-11-17T03:00:00Z' and account_bill.bill_date <= '2022-11-27T03:00:00Z') AND (account_bill.user_uuid = 'foo') AND (account_bill.scene = 11) AND (account_bill.period_id = 0) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"unit_type\", \"d\".\"created_at\" ORDER BY \"d\".\"created_at\" DESC NULLS LAST, \"customer_id\" LIMIT 20","columns_ref":"accountBillsFields_29edef3","rows":[
  ["c2","","","",{"float":20},{"float":21},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"time":"2022-11-24T03:00:00Z"}],
  ["c1","","","",{"float":28},{"float":31},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"time":"2022-11-23T03:00:00Z"}]
]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKey/sum_all_consumption_for_api_key_1": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[34,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[35,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[36,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[37,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[38,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15)","columns":["total_consumption"],"rows":[[{"float":90}]]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKey/sum_all_consumption_for_api_key_2": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[34,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[35,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[36,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[37,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[38,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 2) AND (scene = 15)","columns":["total_consumption"],"rows":[[{"float":10}]]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKey/sum_consumption_for_non-existent_api_key": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[34,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[35,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[36,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[37,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}],[38,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.696417Z"},{"time":"2026-11-04T17:18:36.696417Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 3) AND (scene = 15)","columns":["total_consumption"],"rows":[[null]]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKeyBetween/sum_consumption_within_date_range": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 0, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 0, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[39,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[40,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[41,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[42,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[43,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[44,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15) AND (bill_date >= '2024-03-14 00:00:00+00:00' AND bill_date <= '2024-03-20 00:00:00+00:00')","columns":["total_consumption"],"rows":[[{"float":120}]]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKeyBetween/sum_consumption_for_different_api_key": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 0, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 0, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[39,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[40,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[41,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[42,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[43,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[44,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 2) AND (scene = 15) AND (bill_date >= '2024-03-14 00:00:00+00:00' AND bill_date <= '2024-03-20 00:00:00+00:00')","columns":["total_consumption"],"rows":[[null]]}
]`,
		},
		"TestAccountBillStore_SumConsumptionByAPIKeyBetween/sum_consumption_in_range": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 0, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 0, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 0, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 0, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 0, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 0, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[39,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[40,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[41,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[42,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[43,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}],[44,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.734366Z"},{"time":"2026-11-04T17:18:36.734366Z"}]]},
{"sql":"SELECT SUM(consumption) AS total_consumption FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15) AND (bill_date >= '2024-03-12 00:00:00+00:00' AND bill_date <= '2024-03-18 00:00:00+00:00')","columns":["total_consumption"],"rows":[[{"float":70}]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKey/sum_all_values_for_api_key_1": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 5, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[23,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[24,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[25,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[26,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[27,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}]]},
{"sql":"SELECT SUM(value) AS total_value FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15)","columns":["total_value"],"rows":[[{"float":60}]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKey/sum_all_values_for_api_key_2": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 5, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[23,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[24,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[25,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[26,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[27,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}]]},
{"sql":"SELECT SUM(value) AS total_value FROM \"account_bills\" WHERE (token_id = 2) AND (scene = 15)","columns":["total_value"],"rows":[[{"float":5}]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKey/sum_values_for_non-existent_api_key": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-16 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-17 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 5, 10, 0, 0, 0, 0, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[23,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[24,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[25,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[26,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}],[27,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.610715Z"},{"time":"2026-11-04T17:18:36.610715Z"}]]},
{"sql":"SELECT SUM(value) AS total_value FROM \"account_bills\" WHERE (token_id = 3) AND (scene = 15)","columns":["total_value"],"rows":[[null]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKeyBetween/sum_values_within_date_range": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 40, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 50, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[28,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[29,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[30,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[31,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[32,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[33,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}]]},
{"sql":"SELECT SUM(value) AS total_value FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15) AND (bill_date >= '2024-03-14 00:00:00+00:00' AND bill_date <= '2024-03-20 00:00:00+00:00')","columns":["total_value"],"rows":[[{"float":90}]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKeyBetween/sum_values_for_different_api_key": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 40, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 50, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[28,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[29,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[30,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[31,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[32,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[33,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}]]},
{"columns":["total_value"],"rows":[[null]],"sql_ref":"selectAccountBills_798f630"}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKeyBetween/sum_values_in_range": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 40, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 50, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[28,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[29,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[30,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[31,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[32,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[33,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}]]},
{"sql":"SELECT SUM(value) AS total_value FROM \"account_bills\" WHERE (token_id = 1) AND (scene = 15) AND (bill_date >= '2024-03-12 00:00:00+00:00' AND bill_date <= '2024-03-18 00:00:00+00:00')","columns":["total_value"],"rows":[[{"float":50}]]}
]`,
		},
		"TestAccountBillStore_SumValueByAPIKeyBetween/sum_values_for_different_api_key#01": {
			"default": `[
{"sql":"INSERT INTO \"account_bills\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-03-10 00:00:00+00:00', 'user1', 15, 'c1', 10, 20, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 15, 'c1', 20, 30, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-18 00:00:00+00:00', 'user1', 15, 'c2', 30, 40, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-20 00:00:00+00:00', 'user1', 15, 'c2', 40, 50, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-25 00:00:00+00:00', 'user1', 15, 'c2', 50, 60, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-03-15 00:00:00+00:00', 'user1', 2, 'c1', 100, 200, 0, 0, 0, 0, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"api_key\", \"count\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","columns_ref":"accountBillsFields_bb048c5","rows":[[28,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[29,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[30,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[31,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[32,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}],[33,"",{"float":0},"","",{"float":0},"",{"float":0},{"float":0},"","","",0,{"time":"2026-11-04T17:18:36.657923Z"},{"time":"2026-11-04T17:18:36.657923Z"}]]},
{"columns":["total_value"],"rows":[[null]],"sql_ref":"selectAccountBills_798f630"}
]`,
		},
	},
})
