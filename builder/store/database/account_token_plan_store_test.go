package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

const tokenPlanDay = int64(24 * 60 * 60)

func TestAccountTokenPlanStore_GetActiveInstanceByNsUUID_FiltersEndedPeriod(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	now := time.Now().Unix()
	instances := []database.AccountTokenPlanInstance{
		{ID: 1, NsUUID: "ns-1", EndAt: now - 100, Status: types.SubscriptionStatusActive},
		{ID: 2, NsUUID: "ns-1", EndAt: now + 100, Status: types.SubscriptionStatusActive},
		{ID: 3, NsUUID: "ns-2", EndAt: now + 100, Status: types.SubscriptionStatusActive},
		{ID: 4, NsUUID: "ns-1", EndAt: now + 100, Status: types.SubscriptionStatusExpired},
		{ID: 5, NsUUID: "ns-1", PlanID: 3, EndAt: 0, Status: types.SubscriptionStatusActive},
	}
	for i := range instances {
		_, err := db.Core.NewInsert().Model(&instances[i]).Exec(ctx, &instances[i])
		require.NoError(t, err)
	}

	// The instance without end time is renewed by the reconciliation, so it needs
	// a plan version to bind and an account to charge. The free plan keeps the
	// renewal away from the account balance.
	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  3,
		Version: 1,
	}
	_, err := db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: "ns-1"}).Exec(ctx)
	require.NoError(t, err)

	// The active instance with a future end time is not reconciled, so it needs
	// its own current period to satisfy the latest-period lookup.
	_, err = db.Core.NewInsert().Model(&database.AccountTokenPlanInstancePeriod{
		InstanceID:    2,
		PlanVersionID: version.ID,
		PeriodNo:      1,
		StartAt:       now - 100,
		EndAt:         now + 100,
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCreate,
	}).Exec(ctx)
	require.NoError(t, err)

	store := database.NewAccountTokenPlanStoreWithDB(db)
	result, err := store.GetActiveInstanceByNsUUID(ctx, types.AcctTokenPlanNSGetReq{
		NsUUID:      "ns-1",
		RequestTime: time.Now(),
		EventUUID:   fixtureUUID(),
	})
	require.NoError(t, err)
	require.Len(t, result, 2)
	require.Equal(t, int64(5), result[0].ID)
	require.Equal(t, int64(2), result[1].ID)

	var endedInstance database.AccountTokenPlanInstance
	err = db.Core.NewSelect().Model(&endedInstance).Where("id = ?", 1).Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, types.SubscriptionStatusCanceled, endedInstance.Status)
}

func TestAccountTokenPlanStore_GetActiveInstanceByNsUUID_LoadsLatestPeriodUsages(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	// Use the same clock as the fixture so the paid period never expires with wall time.
	now := time.Date(2026, time.November, 4, 17, 38, 11, 0, time.UTC).Unix()
	nsUUID := "ns-usage-" + phase4UUID().String()
	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             21,
		FirstPlanVersionID: 1,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})

	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  21,
		Version: 1,
	}
	_, err := db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)

	period := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    instance.ID,
		PlanVersionID: version.ID,
		PeriodNo:      1,
		StartAt:       now - tokenPlanDay,
		EndAt:         now + 10*tokenPlanDay,
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCreate,
	})

	modelQuota := database.AccountTokenPlanPeriodModelQuota{
		PeriodID:          period.ID,
		ModelID:           "model-a",
		TaskType:          "text-generation",
		QuotaTokens:       1000,
		UsedTokens:        100,
		QuotaRequestCount: 10,
		UsedRequestCount:  1,
	}
	_, err = db.Core.NewInsert().Model(&modelQuota).Exec(ctx)
	require.NoError(t, err)

	keyQuota := database.AccountTokenPlanPeriodKeyQuota{
		PeriodID:          period.ID,
		TokenID:           7,
		ModelID:           "model-a",
		TaskType:          "text-generation",
		QuotaTokens:       500,
		UsedTokens:        50,
		QuotaRequestCount: 5,
		UsedRequestCount:  1,
	}
	_, err = db.Core.NewInsert().Model(&keyQuota).Exec(ctx)
	require.NoError(t, err)

	store := database.NewAccountTokenPlanStoreWithDB(db)
	result, err := store.GetActiveInstanceByNsUUID(ctx, types.AcctTokenPlanNSGetReq{
		NsUUID:      nsUUID,
		RequestTime: time.Unix(now, 0),
		EventUUID:   phase4UUID(),
	})
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.NotNil(t, result[0].LatestPeriod)
	require.Len(t, result[0].LatestPeriod.ModelsUsage, 1)
	require.Equal(t, int64(100), result[0].LatestPeriod.ModelsUsage[0].UsedTokens)
	require.Len(t, result[0].LatestPeriod.APIKeysUsage, 1)
	require.Equal(t, int64(50), result[0].LatestPeriod.APIKeysUsage[0].UsedTokens)
}

func TestAccountTokenPlanStore_RenewsPeriodInGlobalTimeZone(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	shanghai := time.FixedZone("CST", 8*60*60)
	prevTz := config.GetGlobalTimeZone()
	config.SetGlobalTimeZone(shanghai)
	t.Cleanup(func() { config.SetGlobalTimeZone(prevTz) })

	nsUUID := "ns-tz-" + phase4UUID().String()
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: nsUUID}).Exec(ctx)
	require.NoError(t, err)

	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  31,
		Version: 1,
	}
	_, err = db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)

	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             31,
		FirstPlanVersionID: version.ID,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})

	prevStart := time.Date(2026, 3, 1, 0, 30, 0, 0, shanghai)
	prevEnd := time.Date(2026, 4, 1, 0, 30, 0, 0, shanghai)
	insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    instance.ID,
		PlanVersionID: version.ID,
		PeriodNo:      1,
		StartAt:       prevStart.Unix(),
		EndAt:         prevEnd.Unix(),
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCreate,
	})

	store := database.NewAccountTokenPlanStoreWithDB(db)
	_, err = store.GetActiveInstanceByNsUUID(ctx, types.AcctTokenPlanNSGetReq{
		NsUUID:      nsUUID,
		RequestTime: prevEnd.Add(time.Minute),
		EventUUID:   phase4UUID(),
	})
	require.NoError(t, err)

	var renewed database.AccountTokenPlanInstancePeriod
	err = db.Core.NewSelect().Model(&renewed).
		Where("instance_id = ?", instance.ID).
		Order("period_no DESC").Limit(1).
		Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(2), renewed.PeriodNo)
	require.Equal(t, prevEnd.Unix(), renewed.StartAt)

	wantEnd := time.Date(2026, 5, 1, 0, 30, 0, 0, shanghai)
	require.Equal(t, wantEnd.Unix(), renewed.EndAt)
}

func TestAccountTokenPlanStore_AutoScanNonBalanceFailureDoesNotAdvancePeriod(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	nsUUID := "ns-deduct-failed-" + fixtureUUID().String()
	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PriceAmount:   100,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  410,
		Version: 1,
	}
	_, err := db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)

	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})

	prevEnd := time.Now().Add(-time.Hour)
	insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    instance.ID,
		PlanVersionID: version.ID,
		PeriodNo:      1,
		StartAt:       prevEnd.Add(-30 * 24 * time.Hour).Unix(),
		EndAt:         prevEnd.Unix(),
		Amount:        100,
		Status:        types.BillingStatusUnpaid,
		Reason:        types.BillingReasonDeductFailed,
	})

	store := database.NewAccountTokenPlanStoreWithDB(db)
	requestTime := prevEnd.Add(time.Minute)
	result, err := store.GetActiveInstanceByNsUUID(ctx, types.AcctTokenPlanNSGetReq{
		NsUUID:      nsUUID,
		RequestTime: requestTime,
		EventUUID:   fixtureUUID(),
	})
	require.NoError(t, err)
	require.Empty(t, result)

	var storedInstance database.AccountTokenPlanInstance
	err = db.Core.NewSelect().Model(&storedInstance).Where("id = ?", instance.ID).Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, types.SubscriptionStatusExpired, storedInstance.Status)
	require.Equal(t, requestTime.Unix(), storedInstance.ExpiredAt)

	var periods []database.AccountTokenPlanInstancePeriod
	err = db.Core.NewSelect().Model(&periods).Where("instance_id = ?", instance.ID).Order("period_no ASC").Scan(ctx)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	require.Equal(t, int64(1), periods[0].PeriodNo)
	require.Equal(t, types.BillingReasonDeductFailed, periods[0].Reason)
}

func TestAccountTokenPlanStore_Summary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	newPlan := func(code, subjectType string, status types.TokenPlanStatus) database.AccountTokenPlan {
		return database.AccountTokenPlan{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:    code,
				PlanName:    code,
				SubjectType: database.NamespaceType(subjectType),
				Status:      status,
				CreatedBy:   "tester",
				Quotas:      []types.AccountTokenPlanModelQuota{},
				NsUUIDs:     []string{},
			},
		}
	}

	plans := []database.AccountTokenPlan{
		newPlan("summary-user-draft-1", string(database.UserNamespace), types.TokenPlanStatusDraft),
		newPlan("summary-user-draft-2", string(database.UserNamespace), types.TokenPlanStatusDraft),
		newPlan("summary-org-published", string(database.OrgNamespace), types.TokenPlanStatusPublished),
		newPlan("summary-blank-disabled", "", types.TokenPlanStatusDisabled),
	}
	deleted := newPlan("summary-deleted", string(database.UserNamespace), types.TokenPlanStatusDraft)
	deleted.DeletedAt = time.Now()
	plans = append(plans, deleted)

	for i := range plans {
		_, err := db.Core.NewInsert().Model(&plans[i]).Exec(ctx, &plans[i])
		require.NoError(t, err)
	}

	store := database.NewAccountTokenPlanStoreWithDB(db)
	res, err := store.Summary(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []types.AcctTokenPlanSummaryItem{
		{Status: types.TokenPlanStatusDraft, SubjectType: string(database.UserNamespace), Count: 2},
		{Status: types.TokenPlanStatusPublished, SubjectType: string(database.OrgNamespace), Count: 1},
		{Status: types.TokenPlanStatusDisabled, SubjectType: "", Count: 1},
	}, res)
}

func TestAccountTokenPlanStore_SummaryNsBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	newPlan := func(code, subjectType string, status types.TokenPlanStatus, nsUUIDs []string) database.AccountTokenPlan {
		return database.AccountTokenPlan{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:    code,
				PlanName:    code,
				SubjectType: database.NamespaceType(subjectType),
				Status:      status,
				CreatedBy:   "tester",
				Quotas:      []types.AccountTokenPlanModelQuota{},
				NsUUIDs:     nsUUIDs,
			},
		}
	}

	plans := []database.AccountTokenPlan{
		newPlan("ns-bound-user-draft", string(database.UserNamespace), types.TokenPlanStatusDraft, []string{"ns-1"}),
		newPlan("ns-bound-user-published", string(database.UserNamespace), types.TokenPlanStatusPublished, []string{"ns-1"}),
		newPlan("ns-unbound-user", string(database.UserNamespace), types.TokenPlanStatusDraft, []string{}),
		newPlan("ns-bound-org-published", string(database.OrgNamespace), types.TokenPlanStatusPublished, []string{"ns-2", "ns-3"}),
		newPlan("ns-unbound-org", string(database.OrgNamespace), types.TokenPlanStatusPublished, []string{}),
	}
	deleted := newPlan("ns-bound-deleted", string(database.UserNamespace), types.TokenPlanStatusDraft, []string{"ns-4"})
	deleted.DeletedAt = time.Now()
	plans = append(plans, deleted)

	for i := range plans {
		_, err := db.Core.NewInsert().Model(&plans[i]).Exec(ctx, &plans[i])
		require.NoError(t, err)
	}

	store := database.NewAccountTokenPlanStoreWithDB(db)
	res, err := store.SummaryNsBound(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []types.AcctTokenPlanNsBoundCount{
		{Status: types.TokenPlanStatusDraft, SubjectType: string(database.UserNamespace), Count: 1},
		{Status: types.TokenPlanStatusPublished, SubjectType: string(database.UserNamespace), Count: 1},
		{Status: types.TokenPlanStatusPublished, SubjectType: string(database.OrgNamespace), Count: 1},
	}, res)
}

func TestAccountTokenPlanStore_SummaryActiveSubscriptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	newPlan := func(code, subjectType string) database.AccountTokenPlan {
		return database.AccountTokenPlan{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:    code,
				PlanName:    code,
				SubjectType: database.NamespaceType(subjectType),
				CreatedBy:   "tester",
				Quotas:      []types.AccountTokenPlanModelQuota{},
				NsUUIDs:     []string{},
			},
		}
	}
	plans := []database.AccountTokenPlan{
		newPlan("active-sub-user", string(database.UserNamespace)),
		newPlan("active-sub-org", string(database.OrgNamespace)),
	}
	for i := range plans {
		_, err := db.Core.NewInsert().Model(&plans[i]).Exec(ctx, &plans[i])
		require.NoError(t, err)
	}

	newInstance := func(planID int64, status types.SubscriptionStatus) database.AccountTokenPlanInstance {
		return database.AccountTokenPlanInstance{
			NsUUID:             "ns-" + fixtureUUID().String(),
			PlanID:             planID,
			FirstPlanVersionID: 1,
			Status:             status,
			CreatedBy:          "tester",
		}
	}
	instances := []database.AccountTokenPlanInstance{
		newInstance(plans[0].ID, types.SubscriptionStatusActive),
		newInstance(plans[0].ID, types.SubscriptionStatusActive),
		newInstance(plans[0].ID, types.SubscriptionStatusCanceled),
		newInstance(plans[1].ID, types.SubscriptionStatusActive),
	}
	for i := range instances {
		_, err := db.Core.NewInsert().Model(&instances[i]).Exec(ctx, &instances[i])
		require.NoError(t, err)
	}

	store := database.NewAccountTokenPlanStoreWithDB(db)
	res, err := store.SummaryActiveSubscriptions(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []types.AcctTokenPlanActiveSubCount{
		{SubjectType: string(database.UserNamespace), Count: 2},
		{SubjectType: string(database.OrgNamespace), Count: 1},
	}, res)
}

func TestAccountTokenPlanStore_List_FillsActiveSubscriptionCounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	newPlan := func(code string) database.AccountTokenPlan {
		return database.AccountTokenPlan{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:  code,
				PlanName:  code,
				CreatedBy: "tester",
				Quotas:    []types.AccountTokenPlanModelQuota{},
				NsUUIDs:   []string{},
			},
		}
	}
	plans := []database.AccountTokenPlan{
		newPlan("list-active-plans-1"),
		newPlan("list-active-plans-2"),
	}
	for i := range plans {
		_, err := db.Core.NewInsert().Model(&plans[i]).Exec(ctx, &plans[i])
		require.NoError(t, err)
	}

	newInstance := func(planID int64, status types.SubscriptionStatus) database.AccountTokenPlanInstance {
		return database.AccountTokenPlanInstance{
			NsUUID:    "ns-" + fixtureUUID().String(),
			PlanID:    planID,
			Status:    status,
			CreatedBy: "tester",
		}
	}
	instances := []database.AccountTokenPlanInstance{
		newInstance(plans[0].ID, types.SubscriptionStatusActive),
		newInstance(plans[0].ID, types.SubscriptionStatusActive),
		newInstance(plans[0].ID, types.SubscriptionStatusCanceled),
		newInstance(plans[1].ID, types.SubscriptionStatusActive),
	}
	for i := range instances {
		_, err := db.Core.NewInsert().Model(&instances[i]).Exec(ctx, &instances[i])
		require.NoError(t, err)
	}

	store := database.NewAccountTokenPlanStoreWithDB(db)
	got, total, err := store.List(ctx, types.AcctTokenPlanListReq{Per: 20, Page: 1})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, got, 2)

	counts := map[int64]int64{}
	for _, plan := range got {
		counts[plan.ID] = plan.ActiveSubscriptionCount
	}
	require.Equal(t, int64(2), counts[plans[0].ID])
	require.Equal(t, int64(1), counts[plans[1].ID])
}

// TestAccountTokenPlanStore_CancelInstance owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_CancelInstance(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

		store := database.NewAccountTokenPlanStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "end at the end of the current period without refund", Run: func() {
			now := time.Now().Unix()
			nsUUID := "ns-cancel-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             nsUUID,
				PlanID:             11,
				FirstPlanVersionID: 1,
				OveragePolicy:      types.OveragePolicyPayAsYouGo,
				StartAt:            now - 40*tokenPlanDay,
				PeriodCount:        2,
				Status:             types.SubscriptionStatusActive,
				CreatedBy:          "tester",
			})
			// the first period already ended, the second one is the current period
			insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID, PlanVersionID: 1, PeriodNo: 1,
				StartAt: now - 40*tokenPlanDay, EndAt: now - 10*tokenPlanDay,
				Status: types.BillingStatusPaid, Reason: types.BillingReasonSubscriptionCreate,
			})
			currentEnd := now + 20*tokenPlanDay
			insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID, PlanVersionID: 1, PeriodNo: 2,
				StartAt: now - 10*tokenPlanDay, EndAt: currentEnd,
				Status: types.BillingStatusPaid, Reason: types.BillingReasonSubscriptionCycle,
			})

			canceled, err := store.CancelInstance(ctx, types.AcctTokenPlanCancelReq{
				NsUUID: nsUUID, PlanID: 11, InstanceID: instance.ID,
			})
			require.NoError(t, err)
			require.Equal(t, currentEnd, canceled.EndAt)

			var stored database.AccountTokenPlanInstance
			err = db.Core.NewSelect().Model(&stored).Where("id = ?", instance.ID).Scan(ctx)
			require.NoError(t, err)
			require.Equal(t, currentEnd, stored.EndAt)
			// the instance still serves the quota of the paid period
			require.Equal(t, types.SubscriptionStatusActive, stored.Status)

			statementCount, err := db.Core.NewSelect().Model((*database.AccountStatement)(nil)).
				Where("user_uuid = ?", nsUUID).Count(ctx)
			require.NoError(t, err)
			require.Equal(t, 0, statementCount)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "cancel an instance whose period already ended", Run: func() {
			now := time.Now().Unix()
			nsUUID := "ns-cancel-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             nsUUID,
				PlanID:             12,
				FirstPlanVersionID: 1,
				Status:             types.SubscriptionStatusActive,
				CreatedBy:          "tester",
			})
			insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID, PlanVersionID: 1, PeriodNo: 1,
				StartAt: now - 30*tokenPlanDay, EndAt: now - tokenPlanDay,
				Status: types.BillingStatusPaid, Reason: types.BillingReasonSubscriptionCreate,
			})

			canceled, err := store.CancelInstance(ctx, types.AcctTokenPlanCancelReq{
				NsUUID: nsUUID, PlanID: 12, InstanceID: instance.ID,
			})
			require.NoError(t, err)
			require.Equal(t, now-tokenPlanDay, canceled.EndAt)

			// the cancellation takes effect on the next reconciliation
			result, err := store.GetActiveInstanceByNsUUID(ctx, types.AcctTokenPlanNSGetReq{
				NsUUID: nsUUID, RequestTime: time.Now(), EventUUID: fixtureUUID(),
			})
			require.NoError(t, err)
			require.Empty(t, result)

			var stored database.AccountTokenPlanInstance
			err = db.Core.NewSelect().Model(&stored).Where("id = ?", instance.ID).Scan(ctx)
			require.NoError(t, err)
			require.Equal(t, types.SubscriptionStatusCanceled, stored.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "reject an instance that does not match the namespace and plan", Run: func() {
			nsUUID := "ns-cancel-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             nsUUID,
				PlanID:             13,
				FirstPlanVersionID: 1,
				Status:             types.SubscriptionStatusActive,
				CreatedBy:          "tester",
			})

			_, err := store.CancelInstance(ctx, types.AcctTokenPlanCancelReq{
				NsUUID: nsUUID, PlanID: 14, InstanceID: instance.ID,
			})
			require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)

			_, err = store.CancelInstance(ctx, types.AcctTokenPlanCancelReq{
				NsUUID: "ns-other-" + fixtureUUID().String(), PlanID: 13, InstanceID: instance.ID,
			})
			require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "no-op an instance that is not active", Run: func() {
			nsUUID := "ns-cancel-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             nsUUID,
				PlanID:             15,
				FirstPlanVersionID: 1,
				Status:             types.SubscriptionStatusCanceled,
				CreatedBy:          "tester",
			})

			canceled, err := store.CancelInstance(ctx, types.AcctTokenPlanCancelReq{
				NsUUID: nsUUID, PlanID: 15, InstanceID: instance.ID,
			})
			require.NoError(t, err)
			require.Equal(t, types.SubscriptionStatusCanceled, canceled.Status)
		}})

		return fixtureCases
	})
}

func TestAccountTokenPlanStore_ListInstancesByNsUUID(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	nsUUID := "ns-history-" + phase4UUID().String()
	first := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsUUID, PlanID: 31, Status: types.SubscriptionStatusCanceled, CreatedBy: "tester",
	})
	middle := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsUUID, PlanID: 32, Status: types.SubscriptionStatusActive, CreatedBy: "tester",
	})
	latest := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsUUID, PlanID: 33, Status: types.SubscriptionStatusExpired, CreatedBy: "tester",
	})
	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: "ns-history-" + phase4UUID().String(), PlanID: 34, Status: types.SubscriptionStatusActive, CreatedBy: "tester",
	})

	page1, total, err := store.ListInstancesByNsUUID(ctx, types.AcctTokenPlanHistoryReq{
		NsUUID: nsUUID, Per: 2, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, page1, 2)
	require.Equal(t, latest.ID, page1[0].ID)
	require.Equal(t, middle.ID, page1[1].ID)

	page2, total, err := store.ListInstancesByNsUUID(ctx, types.AcctTokenPlanHistoryReq{
		NsUUID: nsUUID, Per: 2, Page: 2,
	})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, page2, 1)
	require.Equal(t, first.ID, page2[0].ID)
}

func TestAccountTokenPlanStore_ListPeriodsForNS(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PlanCode:      "periods-plan",
			PlanName:      "Periods Plan",
			PriceAmount:   1200,
			Currency:      types.DEFAULT_CURRENCY,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  51,
		Version: 1,
	}
	_, err := db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)

	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Unix()
	nsUUID := "ns-periods-" + phase4UUID().String()
	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base,
		EndAt:              base + 90*tokenPlanDay,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})
	otherInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             "ns-periods-" + phase4UUID().String(),
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base,
		EndAt:              base + 30*tokenPlanDay,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})

	newPeriod := func(instanceID int64, periodNo, startAt int64) database.AccountTokenPlanInstancePeriod {
		return insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
			InstanceID:    instanceID,
			PlanVersionID: version.ID,
			PeriodNo:      periodNo,
			StartAt:       startAt,
			EndAt:         startAt + 30*tokenPlanDay,
			Amount:        1200,
			CostAmount:    10.5,
			Status:        types.BillingStatusPaid,
			Reason:        types.BillingReasonSubscriptionCycle,
		})
	}
	first := newPeriod(instance.ID, 1, base)
	second := newPeriod(instance.ID, 2, base+30*tokenPlanDay)
	third := newPeriod(instance.ID, 3, base+60*tokenPlanDay)
	newPeriod(otherInstance.ID, 1, base)

	page1, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: nsUUID, Per: 2, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 3, page1.Total)
	require.Equal(t, int64(3600), page1.TotalAmount)
	require.Zero(t, page1.TotalCost)
	require.Len(t, page1.Periods, 2)
	require.Equal(t, third.ID, page1.Periods[0].ID)
	require.Equal(t, second.ID, page1.Periods[1].ID)
	require.NotNil(t, page1.Periods[0].PlanVersion)
	require.Equal(t, version.ID, page1.Periods[0].PlanVersion.ID)
	require.Equal(t, "periods-plan", page1.Periods[0].PlanVersion.PlanCode)

	page2, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: nsUUID, Per: 2, Page: 2,
	})
	require.NoError(t, err)
	require.Equal(t, 3, page2.Total)
	require.Equal(t, int64(3600), page2.TotalAmount)
	require.Len(t, page2.Periods, 1)
	require.Equal(t, first.ID, page2.Periods[0].ID)

	// StartAt is inclusive and EndAt is exclusive.
	filtered, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID:  nsUUID,
		StartAt: base + 30*tokenPlanDay,
		EndAt:   base + 60*tokenPlanDay,
		Per:     20,
		Page:    1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, filtered.Total)
	require.Equal(t, int64(1200), filtered.TotalAmount)
	require.Zero(t, filtered.TotalCost)
	require.Len(t, filtered.Periods, 1)
	require.Equal(t, second.ID, filtered.Periods[0].ID)

	// A namespace only sees the periods of its own instances.
	other, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: otherInstance.NsUUID, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, other.Total)
	require.Equal(t, int64(1200), other.TotalAmount)
	require.Len(t, other.Periods, 1)
	require.Equal(t, otherInstance.ID, other.Periods[0].InstanceID)

	// A missing plan version snapshot does not hide the period: the period is
	// still returned, only without plan information.
	missingVersionInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             "ns-periods-" + phase4UUID().String(),
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base,
		EndAt:              base + 30*tokenPlanDay,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})
	missingVersionPeriod := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    missingVersionInstance.ID,
		PlanVersionID: 1 << 62, // far beyond any id inserted by tests
		PeriodNo:      1,
		StartAt:       base,
		EndAt:         base + 30*tokenPlanDay,
		Amount:        1200,
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCycle,
	})

	orphaned, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: missingVersionInstance.NsUUID, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, orphaned.Total)
	require.Equal(t, int64(1200), orphaned.TotalAmount)
	require.Len(t, orphaned.Periods, 1)
	require.Equal(t, missingVersionPeriod.ID, orphaned.Periods[0].ID)
	require.Nil(t, orphaned.Periods[0].PlanVersion)

	// History does not depend on the instance lifecycle state: periods of
	// canceled and expired instances are still listed.
	closedNsUUID := "ns-periods-" + phase4UUID().String()
	canceledInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             closedNsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base,
		EndAt:              base + 30*tokenPlanDay,
		Status:             types.SubscriptionStatusCanceled,
		CreatedBy:          "tester",
	})
	expiredInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             closedNsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base + 30*tokenPlanDay,
		EndAt:              base + 60*tokenPlanDay,
		Status:             types.SubscriptionStatusExpired,
		CreatedBy:          "tester",
	})
	canceledPeriod := newPeriod(canceledInstance.ID, 1, base)
	expiredPeriod := newPeriod(expiredInstance.ID, 1, base+30*tokenPlanDay)

	closed, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: closedNsUUID, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 2, closed.Total)
	require.Equal(t, int64(2400), closed.TotalAmount)
	require.Len(t, closed.Periods, 2)
	require.Equal(t, expiredPeriod.ID, closed.Periods[0].ID)
	require.Equal(t, canceledPeriod.ID, closed.Periods[1].ID)

	// The status filter narrows both the page and the summed amount.
	statusNsUUID := "ns-periods-" + phase4UUID().String()
	statusInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             statusNsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		StartAt:            base,
		EndAt:              base + 60*tokenPlanDay,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})
	paidStatusPeriod := newPeriod(statusInstance.ID, 1, base)
	unpaidStatusPeriod := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    statusInstance.ID,
		PlanVersionID: version.ID,
		PeriodNo:      2,
		StartAt:       base + 30*tokenPlanDay,
		EndAt:         base + 60*tokenPlanDay,
		Amount:        500,
		Status:        types.BillingStatusUnpaid,
		Reason:        types.BillingReasonSubscriptionCycle,
	})

	allStatuses, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: statusNsUUID, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 2, allStatuses.Total)
	require.Equal(t, int64(1700), allStatuses.TotalAmount)

	paidOnly, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: statusNsUUID, Status: types.BillingStatusPaid, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, paidOnly.Total)
	require.Equal(t, int64(1200), paidOnly.TotalAmount)
	require.Len(t, paidOnly.Periods, 1)
	require.Equal(t, paidStatusPeriod.ID, paidOnly.Periods[0].ID)

	unpaidOnly, err := store.ListPeriodsForNS(ctx, types.AcctTokenPlanPeriodsFilter{
		NsUUID: statusNsUUID, Status: types.BillingStatusUnpaid, Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, unpaidOnly.Total)
	require.Equal(t, int64(500), unpaidOnly.TotalAmount)
	require.Len(t, unpaidOnly.Periods, 1)
	require.Equal(t, unpaidStatusPeriod.ID, unpaidOnly.Periods[0].ID)
}

// TestAccountTokenPlanStore_ListPeriodsForInstance owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_ListPeriodsForInstance(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

		store := database.NewAccountTokenPlanStoreWithDB(db)

		version := database.AccountTokenPlanVersion{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:      "instance-periods-plan",
				PlanName:      "Instance Periods Plan",
				PriceAmount:   1200,
				Currency:      types.DEFAULT_CURRENCY,
				BillingPeriod: 1,
				PeriodUnit:    types.UnitMonth,
			},
			PlanID:  61,
			Version: 1,
		}
		_, err := db.Core.NewInsert().Model(&version).Exec(ctx, &version)
		require.NoError(t, err)

		base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Unix()
		newInstance := func() database.AccountTokenPlanInstance {
			return insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             "ns-instance-periods-" + phase4UUID().String(),
				PlanID:             version.PlanID,
				FirstPlanVersionID: version.ID,
				StartAt:            base,
				EndAt:              base + 90*tokenPlanDay,
				Status:             types.SubscriptionStatusActive,
				CreatedBy:          "tester",
			})
		}
		instance := newInstance()
		otherInstance := newInstance()

		newPeriod := func(instanceID, periodNo, startAt, amount int64, cost float64, status types.BillingStatus) database.AccountTokenPlanInstancePeriod {
			return insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID:    instanceID,
				PlanVersionID: version.ID,
				PeriodNo:      periodNo,
				StartAt:       startAt,
				EndAt:         startAt + 30*tokenPlanDay,
				Amount:        amount,
				CostAmount:    cost,
				Status:        status,
				Reason:        types.BillingReasonSubscriptionCycle,
			})
		}
		first := newPeriod(instance.ID, 1, base, 1200, 300.5, types.BillingStatusPaid)
		second := newPeriod(instance.ID, 2, base+30*tokenPlanDay, 1200, 400.25, types.BillingStatusPaid)
		third := newPeriod(instance.ID, 3, base+60*tokenPlanDay, 500, 100.75, types.BillingStatusUnpaid)
		newPeriod(otherInstance.ID, 1, base, 1200, 50, types.BillingStatusPaid)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Lists one instance's periods highest period first", Run: func() {
			page1, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: instance.ID, Per: 2, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 3, page1.Total)
			require.Equal(t, int64(2900), page1.TotalAmount)
			require.InDelta(t, 801.5, page1.TotalCost, 1e-9)
			require.Len(t, page1.Periods, 2)
			require.Equal(t, third.ID, page1.Periods[0].ID)
			require.Equal(t, second.ID, page1.Periods[1].ID)
			require.NotNil(t, page1.Periods[0].PlanVersion)
			require.Equal(t, version.ID, page1.Periods[0].PlanVersion.ID)
			require.Equal(t, "instance-periods-plan", page1.Periods[0].PlanVersion.PlanCode)

			page2, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: instance.ID, Per: 2, Page: 2,
			})
			require.NoError(t, err)
			require.Equal(t, 3, page2.Total)
			require.Equal(t, int64(2900), page2.TotalAmount)
			require.InDelta(t, 801.5, page2.TotalCost, 1e-9)
			require.Len(t, page2.Periods, 1)
			require.Equal(t, first.ID, page2.Periods[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Date range bounds the period start time", Run: func() {
			// StartAt is inclusive and EndAt is exclusive.
			filtered, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: instance.ID,
				StartAt:    base + 30*tokenPlanDay,
				EndAt:      base + 60*tokenPlanDay,
				Per:        20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, filtered.Total)
			require.Equal(t, int64(1200), filtered.TotalAmount)
			require.InDelta(t, 400.25, filtered.TotalCost, 1e-9)
			require.Len(t, filtered.Periods, 1)
			require.Equal(t, second.ID, filtered.Periods[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Status filter narrows the page and the totals", Run: func() {
			paidOnly, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: instance.ID, Status: types.BillingStatusPaid, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, paidOnly.Total)
			require.Equal(t, int64(2400), paidOnly.TotalAmount)
			require.InDelta(t, 700.75, paidOnly.TotalCost, 1e-9)
			require.Len(t, paidOnly.Periods, 2)
			require.Equal(t, second.ID, paidOnly.Periods[0].ID)
			require.Equal(t, first.ID, paidOnly.Periods[1].ID)

			unpaidOnly, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: instance.ID, Status: types.BillingStatusUnpaid, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, unpaidOnly.Total)
			require.Equal(t, int64(500), unpaidOnly.TotalAmount)
			require.InDelta(t, 100.75, unpaidOnly.TotalCost, 1e-9)
			require.Len(t, unpaidOnly.Periods, 1)
			require.Equal(t, third.ID, unpaidOnly.Periods[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Only the requested instance's periods are returned", Run: func() {
			other, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: otherInstance.ID, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, other.Total)
			require.Equal(t, int64(1200), other.TotalAmount)
			require.InDelta(t, 50.0, other.TotalCost, 1e-9)
			require.Len(t, other.Periods, 1)
			require.Equal(t, otherInstance.ID, other.Periods[0].InstanceID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Unknown instance yields an empty result", Run: func() {
			empty, err := store.ListPeriodsForInstance(ctx, types.AcctTokenPlanInstancePeriodsFilter{
				InstanceID: 1 << 62, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, empty.Total)
			require.Equal(t, int64(0), empty.TotalAmount)
			require.Zero(t, empty.TotalCost)
			require.Empty(t, empty.Periods)
		}})
		return fixtureCases
	})
}

// TestAccountTokenPlanStore_UpdateInstanceOveragePolicy owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_UpdateInstanceOveragePolicy(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

		store := database.NewAccountTokenPlanStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "updates the active instance overage policy", Run: func() {
			now := time.Now().Unix()
			nsUUID := "ns-update-" + phase4UUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:             nsUUID,
				PlanID:             21,
				FirstPlanVersionID: 1,
				OveragePolicy:      types.OveragePolicyPayAsYouGo,
				StartAt:            now,
				EndAt:              now + tokenPlanDay,
				Status:             types.SubscriptionStatusActive,
				CreatedBy:          "tester",
			})

			updated, err := store.UpdateInstanceOveragePolicy(ctx, types.AcctTokenPlanUpdateNSReq{
				OveragePolicy: types.OveragePolicyReject,
				NsUUID:        nsUUID,
				RequestTime:   time.Now(),
				EventUUID:     phase4UUID(),
				CurrentUser:   "tester",
			})
			require.NoError(t, err)
			require.Equal(t, types.OveragePolicyReject, updated.OveragePolicy)

			var stored database.AccountTokenPlanInstance
			err = db.Core.NewSelect().Model(&stored).Where("id = ?", instance.ID).Scan(ctx)
			require.NoError(t, err)
			require.Equal(t, types.OveragePolicyReject, stored.OveragePolicy)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "rejects a namespace without an active instance", Run: func() {
			_, err := store.UpdateInstanceOveragePolicy(ctx, types.AcctTokenPlanUpdateNSReq{
				OveragePolicy: types.OveragePolicyReject,
				NsUUID:        "ns-update-" + phase4UUID().String(),
				RequestTime:   time.Now(),
				EventUUID:     phase4UUID(),
			})
			require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
		}})

		return fixtureCases
	})
}

func TestAccountTokenPlanStore_ListActiveTokenPlanNamespaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	nsActiveA := "ns-active-" + fixtureUUID().String()
	nsActiveB := "ns-active-" + fixtureUUID().String()
	nsCanceled := "ns-canceled-" + fixtureUUID().String()
	nsExpired := "ns-expired-" + fixtureUUID().String()

	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsActiveA, PlanID: 41, Status: types.SubscriptionStatusActive, CreatedBy: "tester",
	})
	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsActiveA, PlanID: 42, Status: types.SubscriptionStatusActive, CreatedBy: "tester",
	})
	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsActiveB, PlanID: 43, Status: types.SubscriptionStatusActive, CreatedBy: "tester",
	})
	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsCanceled, PlanID: 44, Status: types.SubscriptionStatusCanceled, CreatedBy: "tester",
	})
	insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID: nsExpired, PlanID: 45, Status: types.SubscriptionStatusExpired, CreatedBy: "tester",
	})

	store := database.NewAccountTokenPlanStoreWithDB(db)
	namespaces, err := store.ListActiveTokenPlanNamespaces(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{nsActiveA, nsActiveB}, namespaces)
}

func TestAccountTokenPlanStore_UpgradeInstance(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	now := time.Now()
	nsUUID := "ns-upgrade-" + fixtureUUID().String()
	eventUUID := fixtureUUID()

	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: nsUUID, Balance: 5000,
	}).Exec(ctx)
	require.NoError(t, err)

	oldPlan := database.AccountTokenPlan{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PlanCode:      "plan-current-" + fixtureUUID().String(),
			PlanName:      "Current Plan",
			PriceAmount:   1000,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
			Status:        types.TokenPlanStatusPublished,
			CreatedBy:     "tester",
		},
	}
	_, err = db.Core.NewInsert().Model(&oldPlan).Exec(ctx, &oldPlan)
	require.NoError(t, err)

	oldInstance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             oldPlan.ID,
		FirstPlanVersionID: 1,
		OveragePolicy:      types.OveragePolicyPayAsYouGo,
		StartAt:            now.Add(-10 * 24 * time.Hour).Unix(),
		PeriodCount:        1,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})
	oldPeriod := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    oldInstance.ID,
		PlanVersionID: 1,
		PeriodNo:      1,
		StartAt:       now.Add(-10 * 24 * time.Hour).Unix(),
		EndAt:         now.Add(10 * 24 * time.Hour).Unix(),
		Amount:        1000,
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCreate,
	})
	for _, quota := range []database.AccountTokenPlanPeriodModelQuota{
		{PeriodID: oldPeriod.ID, ModelID: "m1", QuotaTokens: 1000, UsedTokens: 500},
		{PeriodID: oldPeriod.ID, ModelID: "m2", QuotaTokens: 1000, UsedTokens: 0},
	} {
		_, err = db.Core.NewInsert().Model(&quota).Exec(ctx, &quota)
		require.NoError(t, err)
	}

	targetPlan := database.AccountTokenPlan{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PlanCode:      "plan-upgrade-" + fixtureUUID().String(),
			PlanName:      "Upgrade Plan",
			PriceAmount:   2000,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
			Status:        types.TokenPlanStatusPublished,
			CreatedBy:     "tester",
			Quotas: []types.AccountTokenPlanModelQuota{
				{ModelID: "new-model", QuotaTokens: 5000},
			},
		},
	}
	_, err = db.Core.NewInsert().Model(&targetPlan).Exec(ctx, &targetPlan)
	require.NoError(t, err)

	targetVersion := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PlanCode:      targetPlan.PlanCode,
			PlanName:      targetPlan.PlanName,
			PriceAmount:   2000,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
			Status:        types.TokenPlanStatusPublished,
			CreatedBy:     "tester",
			Quotas: []types.AccountTokenPlanModelQuota{
				{ModelID: "new-model", QuotaTokens: 5000},
			},
		},
		PlanID:  targetPlan.ID,
		Version: 1,
	}
	_, err = db.Core.NewInsert().Model(&targetVersion).Exec(ctx, &targetVersion)
	require.NoError(t, err)

	upgraded, err := store.UpgradeInstance(ctx, types.AcctTokenPlanUpgradeReq{
		NsUUID:        nsUUID,
		InstanceID:    oldInstance.ID,
		PlanID:        targetPlan.ID,
		OveragePolicy: types.OveragePolicyReject,
		CurrentUser:   "tester",
		RequestTime:   now,
		EventUUID:     eventUUID,
	})
	require.NoError(t, err)
	require.Equal(t, targetPlan.ID, upgraded.PlanID)
	require.Equal(t, types.SubscriptionStatusActive, upgraded.Status)
	require.Equal(t, int64(1), upgraded.PeriodCount)
	require.NotNil(t, upgraded.LatestPeriod)
	require.Equal(t, int64(1250), upgraded.LatestPeriod.Amount)
	require.Equal(t, types.BillingReasionSubscriptionUpgrade, upgraded.LatestPeriod.Reason)

	var storedOld database.AccountTokenPlanInstance
	err = db.Core.NewSelect().Model(&storedOld).Where("id = ?", oldInstance.ID).Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, types.SubscriptionStatusCanceled, storedOld.Status)
	require.Equal(t, now.Unix(), storedOld.ExpiredAt)

	var storedOldPeriod database.AccountTokenPlanInstancePeriod
	err = db.Core.NewSelect().Model(&storedOldPeriod).Where("id = ?", oldPeriod.ID).Scan(ctx)
	require.NoError(t, err)

	var stmt database.AccountStatement
	err = db.Core.NewSelect().Model(&stmt).
		Where("user_uuid = ?", nsUUID).
		Where("scene = ?", types.SceneTokenPlan).
		Where("token_plan_period_id = ?", upgraded.LatestPeriod.ID).
		Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, float64(-1250), stmt.Value)
}

// TestAccountTokenPlanStore_GetActiveSubscription owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_GetActiveSubscription(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)
		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		store := database.NewAccountTokenPlanStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "no active subscription", Run: func() {
			sub, err := store.GetActiveSubscription(ctx, "ns-no-subscription-"+fixtureUUID().String())
			require.NoError(t, err)
			require.Nil(t, sub)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "returns the active instance policy", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-active-" + fixtureUUID().String(),
				PlanID:        61,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})

			sub, err := store.GetActiveSubscription(ctx, instance.NsUUID)
			require.NoError(t, err)
			require.NotNil(t, sub)
			require.Equal(t, instance.ID, sub.InstanceID)
			require.Equal(t, types.OveragePolicyReject, sub.OveragePolicy)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "ignores inactive instances", Run: func() {
			nsUUID := "ns-inactive-" + fixtureUUID().String()
			active := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        nsUUID,
				PlanID:        62,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})
			// Inserted after the active one, so an unfiltered newest-first lookup
			// would return the expired instance instead.
			insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        nsUUID,
				PlanID:        63,
				OveragePolicy: types.OveragePolicyPayAsYouGo,
				Status:        types.SubscriptionStatusExpired,
				CreatedBy:     "tester",
			})

			sub, err := store.GetActiveSubscription(ctx, nsUUID)
			require.NoError(t, err)
			require.NotNil(t, sub)
			require.Equal(t, active.ID, sub.InstanceID)
			require.Equal(t, types.OveragePolicyReject, sub.OveragePolicy)
		}})

		return fixtureCases
	})
}

// TestAccountTokenPlanStore_GetLatestPeriodModelQuota owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_GetLatestPeriodModelQuota(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)
		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		store := database.NewAccountTokenPlanStoreWithDB(db)
		now := time.Date(2026, time.November, 4, 17, 18, 38, 0, time.UTC).Unix()

		insertPeriod := func(t *testing.T, instanceID, periodNo, startAt, endAt int64) database.AccountTokenPlanInstancePeriod {
			return insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instanceID,
				PeriodNo:   periodNo,
				StartAt:    startAt,
				EndAt:      endAt,
				Status:     types.BillingStatusPaid,
				Reason:     types.BillingReasonSubscriptionCycle,
			})
		}
		insertQuota := func(t *testing.T, periodID int64, modelID string, usedTokens, quotaTokens int64) {
			_, err := db.Core.NewInsert().Model(&database.AccountTokenPlanPeriodModelQuota{
				PeriodID:    periodID,
				ModelID:     modelID,
				TaskType:    "text-generation",
				QuotaTokens: quotaTokens,
				UsedTokens:  usedTokens,
			}).Exec(ctx)
			require.NoError(t, err)
		}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "no period yet", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-no-period-" + fixtureUUID().String(),
				PlanID:        71,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})

			got, err := store.GetLatestPeriodModelQuota(ctx, instance.ID, "model-a")
			require.NoError(t, err)
			require.Nil(t, got)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "model not covered", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-not-covered-" + fixtureUUID().String(),
				PlanID:        72,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})
			period := insertPeriod(t, instance.ID, 1, now-tokenPlanDay, now+tokenPlanDay)
			insertQuota(t, period.ID, "model-a", 0, 1000)

			got, err := store.GetLatestPeriodModelQuota(ctx, instance.ID, "model-b")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, period.ID, got.PeriodID)
			require.Nil(t, got.Quota)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "returns the latest period model quota", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-quota-" + fixtureUUID().String(),
				PlanID:        73,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})
			period := insertPeriod(t, instance.ID, 1, now-tokenPlanDay, now+10*tokenPlanDay)
			_, err := db.Core.NewInsert().Model(&database.AccountTokenPlanPeriodModelQuota{
				PeriodID:          period.ID,
				ModelID:           "model-a",
				TaskType:          "text-generation",
				QuotaTokens:       1000,
				UsedTokens:        120,
				QuotaRequestCount: 10,
				UsedRequestCount:  5,
			}).Exec(ctx)
			require.NoError(t, err)

			got, err := store.GetLatestPeriodModelQuota(ctx, instance.ID, "model-a")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, period.ID, got.PeriodID)
			require.Equal(t, period.StartAt, got.StartAt)
			require.Equal(t, period.EndAt, got.EndAt)
			require.NotNil(t, got.Quota)
			require.Equal(t, "model-a", got.Quota.ModelID)
			require.Equal(t, int64(120), got.Quota.UsedTokens)
			require.Equal(t, int64(1000), got.Quota.QuotaTokens)
			require.Equal(t, int64(5), got.Quota.UsedRequestCount)
			require.Equal(t, int64(10), got.Quota.QuotaRequestCount)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "uses the latest period", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-latest-period-" + fixtureUUID().String(),
				PlanID:        74,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})
			older := insertPeriod(t, instance.ID, 1, now-20*tokenPlanDay, now-10*tokenPlanDay)
			newer := insertPeriod(t, instance.ID, 2, now-10*tokenPlanDay, now+20*tokenPlanDay)
			insertQuota(t, older.ID, "model-a", 10, 1000)
			insertQuota(t, newer.ID, "model-a", 900, 1000)

			got, err := store.GetLatestPeriodModelQuota(ctx, instance.ID, "model-a")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, newer.ID, got.PeriodID)
			require.NotNil(t, got.Quota)
			require.Equal(t, int64(900), got.Quota.UsedTokens)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "latest period without a quota does not fall back to an older period", Run: func() {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:        "ns-latest-uncovered-" + fixtureUUID().String(),
				PlanID:        75,
				OveragePolicy: types.OveragePolicyReject,
				Status:        types.SubscriptionStatusActive,
				CreatedBy:     "tester",
			})
			older := insertPeriod(t, instance.ID, 1, now-20*tokenPlanDay, now-10*tokenPlanDay)
			newer := insertPeriod(t, instance.ID, 2, now-10*tokenPlanDay, now+20*tokenPlanDay)
			// The model was covered in the previous period but not in the current
			// one; the lookup must return the current period with no quota.
			insertQuota(t, older.ID, "model-a", 900, 1000)
			insertQuota(t, newer.ID, "model-b", 0, 1000)

			got, err := store.GetLatestPeriodModelQuota(ctx, instance.ID, "model-a")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, newer.ID, got.PeriodID)
			require.Nil(t, got.Quota)
		}})

		return fixtureCases
	})
}

// TestAccountTokenPlanStore_GetPeriodByEvent owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_GetPeriodByEvent(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

		store := database.NewAccountTokenPlanStoreWithDB(db)
		now := time.Now()

		getPeriod := func(nsUUID string, eventTime time.Time) (*database.AccountTokenPlanInstancePeriod, error) {
			return store.GetPeriodByEvent(ctx, types.AcctTokenPlanNSEventReq{
				NsUUID: nsUUID,
				// reconcile as of "now" and select the covering period by the
				// event time, so a late event still rolls the subscription forward
				// and is attributed to its historical period
				RequestTime: time.Now(),
				EventTime:   eventTime,
				EventUUID:   fixtureUUID(),
				CurrentUser: "tester",
			})
		}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "namespace without subscription has no coverage", Run: func() {
			got, err := getPeriod("ns-event-none-"+fixtureUUID().String(), now)
			require.NoError(t, err)
			require.Nil(t, got)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "paid period covering the event time is returned", Run: func() {
			nsUUID := "ns-event-cover-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    51,
				Status:    types.SubscriptionStatusActive,
				CreatedBy: "tester",
			})
			want := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID,
				PeriodNo:   1,
				StartAt:    now.Add(-24 * time.Hour).Unix(),
				EndAt:      now.Add(24 * time.Hour).Unix(),
				Status:     types.BillingStatusPaid,
				Reason:     types.BillingReasonSubscriptionCreate,
			})

			got, err := getPeriod(nsUUID, now)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, want.ID, got.ID)
			require.Equal(t, types.BillingStatusPaid, got.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "period start boundary is inclusive", Run: func() {
			nsUUID := "ns-event-start-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    52,
				Status:    types.SubscriptionStatusActive,
				CreatedBy: "tester",
			})
			start := now.Add(-time.Hour).Truncate(time.Second)
			want := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID,
				PeriodNo:   1,
				StartAt:    start.Unix(),
				EndAt:      start.Add(48 * time.Hour).Unix(),
				Status:     types.BillingStatusPaid,
				Reason:     types.BillingReasonSubscriptionCreate,
			})

			got, err := getPeriod(nsUUID, start)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, want.ID, got.ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "unpaid period still covers its window and the retry failure does not fail the lookup", Run: func() {
			nsUUID := "ns-event-unpaid-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    53,
				Status:    types.SubscriptionStatusActive,
				CreatedBy: "tester",
			})
			want := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID,
				PeriodNo:   1,
				StartAt:    now.Add(-24 * time.Hour).Unix(),
				EndAt:      now.Add(24 * time.Hour).Unix(),
				Amount:     100,
				Status:     types.BillingStatusUnpaid,
				Reason:     types.BillingReasonDeductFailed,
			})

			// the reconcile retries the failed fee deduction (which fails again
			// without an account) but with auto-scan semantics that must not fail
			// the lookup, and the window match ignores the unpaid status
			got, err := getPeriod(nsUUID, now)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, want.ID, got.ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "period that has not started grants no coverage", Run: func() {
			nsUUID := "ns-event-future-" + fixtureUUID().String()
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    54,
				Status:    types.SubscriptionStatusActive,
				CreatedBy: "tester",
			})
			insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID,
				PeriodNo:   1,
				StartAt:    now.Add(time.Hour).Unix(),
				EndAt:      now.Add(48 * time.Hour).Unix(),
				Status:     types.BillingStatusPaid,
				Reason:     types.BillingReasonSubscriptionCreate,
			})

			got, err := getPeriod(nsUUID, now)
			require.NoError(t, err)
			require.Nil(t, got)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "canceled subscription keeps coverage until the window ends", Run: func() {
			nsUUID := "ns-event-canceled-" + fixtureUUID().String()
			end := now.Add(24 * time.Hour).Truncate(time.Second)
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    55,
				EndAt:     end.Unix(),
				Status:    types.SubscriptionStatusCanceled,
				CreatedBy: "tester",
			})
			want := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: instance.ID,
				PeriodNo:   1,
				StartAt:    now.Add(-24 * time.Hour).Unix(),
				EndAt:      end.Unix(),
				Status:     types.BillingStatusPaid,
				Reason:     types.BillingReasonSubscriptionCreate,
			})

			got, err := getPeriod(nsUUID, now)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, want.ID, got.ID)

			// the period end boundary is exclusive: coverage died with the window
			got, err = getPeriod(nsUUID, end)
			require.NoError(t, err)
			require.Nil(t, got)
		}})

		return fixtureCases
	})
}

func TestAccountTokenPlanStore_GetPeriodByEvent_RollsEndedPeriodBeforeSelecting(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	now := time.Now()
	nsUUID := "ns-event-roll-" + fixtureUUID().String()
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: nsUUID}).Exec(ctx)
	require.NoError(t, err)

	// free plan: the renewal period fee is zero, so the rolled period is paid
	version := database.AccountTokenPlanVersion{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
		},
		PlanID:  520,
		Version: 1,
	}
	_, err = db.Core.NewInsert().Model(&version).Exec(ctx, &version)
	require.NoError(t, err)

	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:             nsUUID,
		PlanID:             version.PlanID,
		FirstPlanVersionID: version.ID,
		Status:             types.SubscriptionStatusActive,
		CreatedBy:          "tester",
	})

	prevStart := now.Add(-31 * 24 * time.Hour)
	prevEnd := now.Add(-time.Minute)
	insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID:    instance.ID,
		PlanVersionID: version.ID,
		PeriodNo:      1,
		StartAt:       prevStart.Unix(),
		EndAt:         prevEnd.Unix(),
		Status:        types.BillingStatusPaid,
		Reason:        types.BillingReasonSubscriptionCreate,
	})

	store := database.NewAccountTokenPlanStoreWithDB(db)
	// an event arriving just after the period window closed must not lose
	// coverage: the lookup reconciles first, chaining a renewal period from the
	// previous window end, and that rolled period then covers the event
	got, err := store.GetPeriodByEvent(ctx, types.AcctTokenPlanNSEventReq{
		NsUUID:      nsUUID,
		RequestTime: now,
		EventTime:   now,
		EventUUID:   fixtureUUID(),
		CurrentUser: "tester",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, int64(2), got.PeriodNo)
	require.Equal(t, prevEnd.Unix(), got.StartAt)
	require.Equal(t, types.BillingStatusPaid, got.Status)
}

func TestAccountTokenPlanStore_GetPeriodByEvent_NewestPeriodWinsOnOverlap(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	now := time.Now()
	nsUUID := "ns-event-overlap-" + phase4UUID().String()

	// an upgrade leaves the previous canceled instance's paid period window
	// overlapping the new instance's first period
	prev := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:    nsUUID,
		PlanID:    530,
		EndAt:     now.Add(24 * time.Hour).Unix(),
		Status:    types.SubscriptionStatusCanceled,
		CreatedBy: "tester",
	})
	insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID: prev.ID,
		PeriodNo:   1,
		StartAt:    now.Add(-24 * time.Hour).Unix(),
		EndAt:      now.Add(24 * time.Hour).Unix(),
		Status:     types.BillingStatusPaid,
		Reason:     types.BillingReasonSubscriptionCreate,
	})

	next := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:    nsUUID,
		PlanID:    531,
		Status:    types.SubscriptionStatusActive,
		CreatedBy: "tester",
	})
	want := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID: next.ID,
		PeriodNo:   1,
		StartAt:    now.Add(-time.Hour).Unix(),
		EndAt:      now.Add(23 * time.Hour).Unix(),
		Status:     types.BillingStatusPaid,
		Reason:     types.BillingReasonSubscriptionCreate,
	})

	store := database.NewAccountTokenPlanStoreWithDB(db)
	got, err := store.GetPeriodByEvent(ctx, types.AcctTokenPlanNSEventReq{
		NsUUID:      nsUUID,
		RequestTime: now,
		EventTime:   now,
		EventUUID:   phase4UUID(),
		CurrentUser: "tester",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, want.ID, got.ID)
}

func insertTokenPlanInstance(ctx context.Context, t *testing.T, db *database.DB,
	instance database.AccountTokenPlanInstance) database.AccountTokenPlanInstance {
	t.Helper()

	_, err := db.Core.NewInsert().Model(&instance).Exec(ctx, &instance)
	require.NoError(t, err)
	return instance
}

// insertTokenPlan inserts a plan with an explicit id so a test can bind
// instances, which only reference a plan by id, to a known plan code regardless
// of the ids earlier tests in this package have already consumed. Pass
// autoIncrementPlanID to let the database assign the id.
func insertTokenPlan(ctx context.Context, t *testing.T, db *database.DB,
	id int64, planCode, planName string, priceAmount int64) database.AccountTokenPlan {
	t.Helper()

	plan := database.AccountTokenPlan{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			ID:            id,
			PlanCode:      planCode,
			PlanName:      planName,
			PriceAmount:   priceAmount,
			Currency:      types.DEFAULT_CURRENCY,
			BillingPeriod: 1,
			PeriodUnit:    types.UnitMonth,
			CreatedBy:     "user-1",
			Quotas:        []types.AccountTokenPlanModelQuota{},
			NsUUIDs:       []string{},
		},
	}
	_, err := db.Core.NewInsert().Model(&plan).Exec(ctx, &plan)
	require.NoError(t, err)
	return plan
}

// autoIncrementPlanID lets insertTokenPlan leave the plan id to the database.
const autoIncrementPlanID int64 = 0

func insertTokenPlanPeriod(ctx context.Context, t *testing.T, db *database.DB,
	period database.AccountTokenPlanInstancePeriod) database.AccountTokenPlanInstancePeriod {
	t.Helper()

	_, err := db.Core.NewInsert().Model(&period).Exec(ctx, &period)
	require.NoError(t, err)
	return period
}

func TestAccountTokenPlanStore_GetByPlanName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	plans := []database.AccountTokenPlan{
		{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:  "gbpn-001",
				PlanName:  "Basic Plan",
				CreatedBy: "tester",
				Quotas:    []types.AccountTokenPlanModelQuota{},
				NsUUIDs:   []string{},
			},
		},
		{
			AccountTokenPlanCommon: database.AccountTokenPlanCommon{
				PlanCode:  "gbpn-002",
				PlanName:  "Deleted Plan",
				CreatedBy: "tester",
				Quotas:    []types.AccountTokenPlanModelQuota{},
				NsUUIDs:   []string{},
			},
			DeletedAt: time.Now(),
		},
	}
	for i := range plans {
		_, err := db.Core.NewInsert().Model(&plans[i]).Exec(ctx, &plans[i])
		require.NoError(t, err)
	}

	store := database.NewAccountTokenPlanStoreWithDB(db)

	found, err := store.GetByPlanName(ctx, "Basic Plan")
	require.NoError(t, err)
	require.Equal(t, "gbpn-001", found.PlanCode)

	// Soft-deleted plans are excluded from the duplicate-name check so a deleted
	// plan name can be reused.
	_, err = store.GetByPlanName(ctx, "Deleted Plan")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)

	_, err = store.GetByPlanName(ctx, "Missing Plan")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
}

// testTokenPlan builds a minimal token plan row for store tests.
func testTokenPlan(code, name string) database.AccountTokenPlan {
	return database.AccountTokenPlan{
		AccountTokenPlanCommon: database.AccountTokenPlanCommon{
			PlanCode:  code,
			PlanName:  name,
			CreatedBy: "tester",
			Quotas:    []types.AccountTokenPlanModelQuota{},
			NsUUIDs:   []string{},
		},
	}
}

func TestAccountTokenPlanStore_CreateRejectsDuplicateName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	first, err := store.Create(ctx, testTokenPlan("dup-name-1", "shared-name"))
	require.NoError(t, err)
	require.NotZero(t, first.ID)

	_, err = store.Create(ctx, testTokenPlan("dup-name-2", "shared-name"))
	require.ErrorIs(t, err, errorx.ErrTokenPlanNameDuplicate)

	// A soft-deleted plan no longer reserves its name.
	require.NoError(t, store.Delete(ctx, first.ID))
	reused, err := store.Create(ctx, testTokenPlan("dup-name-3", "shared-name"))
	require.NoError(t, err)
	require.NotZero(t, reused.ID)
}

func TestAccountTokenPlanStore_UpdateRejectsDuplicateName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	_, err := store.Create(ctx, testTokenPlan("upd-name-1", "name-one"))
	require.NoError(t, err)
	second, err := store.Create(ctx, testTokenPlan("upd-name-2", "name-two"))
	require.NoError(t, err)

	// Keeping the current name never conflicts with the plan itself.
	second.PlanName = "name-two"
	second.PriceAmount = 100
	_, err = store.Update(ctx, *second)
	require.NoError(t, err)

	// Taking another active plan's name is rejected.
	second.PlanName = "name-one"
	_, err = store.Update(ctx, *second)
	require.ErrorIs(t, err, errorx.ErrTokenPlanNameDuplicate)
}

// TestAccountTokenPlanStore_CreateRechecksClaimedName rejects a name already claimed by another active plan.
func TestAccountTokenPlanStore_CreateRechecksClaimedName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realDB := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(realDB)
	base := time.Now().UnixNano()
	name := fmt.Sprintf("concurrent-create-%d", base)

	_, err := store.Create(ctx, testTokenPlan("create-first", name))
	require.NoError(t, err)
	_, err = store.Create(ctx, testTokenPlan("create-second", name))
	require.ErrorIs(t, err, errorx.ErrTokenPlanNameDuplicate)

	count, err := realDB.Core.NewSelect().Model((*database.AccountTokenPlan)(nil)).Where("plan_name = ?", name).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

// TestAccountTokenPlanStore_UpdateRechecksClaimedName rejects renaming a plan to an already claimed name.
func TestAccountTokenPlanStore_UpdateRechecksClaimedName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realDB := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(realDB)
	base := time.Now().UnixNano()
	target := fmt.Sprintf("concurrent-rename-%d", base)

	plans := make([]*database.AccountTokenPlan, 2)
	for i := range plans {
		created, err := store.Create(ctx, testTokenPlan(
			fmt.Sprintf("cr-%d-%d", base, i),
			fmt.Sprintf("rename-src-%d-%d", base, i),
		))
		require.NoError(t, err)
		plans[i] = created
	}

	for i, plan := range plans {
		updated := *plan
		updated.PlanName = target
		_, err := store.Update(ctx, updated)
		if i == 0 {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errorx.ErrTokenPlanNameDuplicate)
		}
	}

	count, err := realDB.Core.NewSelect().Model((*database.AccountTokenPlan)(nil)).Where("plan_name = ?", target).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

// TestAccountTokenPlanStore_ListInstances owns setup and SQL expectations for each selected scenario.
func TestAccountTokenPlanStore_ListInstances(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountTokenPlanStore.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

		store := database.NewAccountTokenPlanStoreWithDB(db)

		base := time.Now().Add(-30 * 24 * time.Hour).Truncate(time.Second)
		// created_at defaults to the transaction timestamp, which is identical for
		// every row inserted in one transaction, so it is set explicitly to give the
		// date range filter distinct bounds to work with.
		newInstance := func(nsUUID string, planID int64, status types.SubscriptionStatus, createdAt time.Time) database.AccountTokenPlanInstance {
			instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
				NsUUID:    nsUUID,
				PlanID:    planID,
				Status:    status,
				StartAt:   createdAt.Unix(),
				EndAt:     createdAt.Add(24 * time.Hour).Unix(),
				CreatedBy: "user-1",
			})
			_, err := db.Core.NewUpdate().
				Model((*database.AccountTokenPlanInstance)(nil)).
				Set("created_at = ?", createdAt).
				Where("id = ?", instance.ID).
				Exec(ctx)
			require.NoError(t, err)
			return instance
		}
		older := newInstance("ns-1", 1, types.SubscriptionStatusActive, base)
		middle := newInstance("ns-1", 2, types.SubscriptionStatusExpired, base.Add(24*time.Hour))
		newer := newInstance("ns-2", 1, types.SubscriptionStatusCanceled, base.Add(48*time.Hour))
		other := newInstance("ns-3", 3, types.SubscriptionStatusClosed, base.Add(72*time.Hour))

		olderCreatedAt := base
		middleCreatedAt := base.Add(24 * time.Hour)
		newerCreatedAt := base.Add(48 * time.Hour)

		// The plan code lives on the plan table while instances only reference a plan
		// by id, so the plans those instances point at are inserted under the ids
		// they already use to give the plan_code filter something to resolve.
		insertTokenPlan(ctx, t, db, 1, "basic", "Basic", 1000)
		insertTokenPlan(ctx, t, db, 2, "pro", "Pro", 5000)
		insertTokenPlan(ctx, t, db, 3, "legacy", "Legacy", 100)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "No filter lists every instance newest first", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{Per: 20, Page: 1})
			require.NoError(t, err)
			require.Equal(t, 4, totalsValue.Total)
			require.Equal(t, []int64{other.ID, newer.ID, middle.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filters by several namespaces", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-1", "ns-2"}, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 3, totalsValue.Total)
			require.Equal(t, []int64{newer.ID, middle.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filters by status", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				Status: ptr(types.SubscriptionStatusActive), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Len(t, instances, 1)
			require.Equal(t, older.ID, instances[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filters by plan id", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanID: ptr(int64(1)), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, totalsValue.Total)
			require.Equal(t, []int64{newer.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filters by plan code", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("basic"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, totalsValue.Total)
			require.Equal(t, []int64{newer.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code matches a substring of the code", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("asi"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, totalsValue.Total)
			require.Equal(t, []int64{newer.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code ignores case", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("BASIC"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, totalsValue.Total)
			require.Equal(t, []int64{newer.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code wildcard characters stay literal", Run: func() {
			// A bare "%" would match every plan if it were not escaped, so it must
			// find nothing instead.
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("%"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, totalsValue.Total)
			require.Empty(t, instances)

			instances, totalsValue, err = store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("_"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, totalsValue.Total)
			require.Empty(t, instances)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code matches several plans sharing a fragment", Run: func() {
			// "e" is a substring of both "basic" and "legacy", so the filter has to
			// resolve to the plans of both and return every instance of either.
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("egac"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Equal(t, []int64{other.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code filters on a single plan", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("pro"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Equal(t, []int64{middle.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Unknown plan code matches nothing", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				PlanCode: ptr("missing"), Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, totalsValue.Total)
			require.Empty(t, instances)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Plan code combines with other filters", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs:  &[]string{"ns-1"},
				PlanCode: ptr("basic"),
				Per:      20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Equal(t, []int64{older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filters by creation date range", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				CreatedAtStart: ptr(middleCreatedAt.Unix()),
				CreatedAtEnd:   ptr(newerCreatedAt.Unix()),
				Per:            20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Equal(t, middle.ID, instances[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Creation start is inclusive and end is exclusive", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				CreatedAtStart: ptr(olderCreatedAt.Unix()),
				CreatedAtEnd:   ptr(newerCreatedAt.Unix()),
				Per:            20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 2, totalsValue.Total)
			require.Equal(t, []int64{middle.ID, older.ID}, instanceIDs(instances))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Combines every filter", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs:        &[]string{"ns-1"},
				Status:         ptr(types.SubscriptionStatusExpired),
				PlanID:         ptr(int64(2)),
				CreatedAtStart: ptr(middleCreatedAt.Unix()),
				Per:            20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 1, totalsValue.Total)
			require.Equal(t, middle.ID, instances[0].ID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Paginates while total covers every match", Run: func() {
			firstPage, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{Per: 2, Page: 1})
			require.NoError(t, err)
			require.Equal(t, 4, totalsValue.Total)
			require.Equal(t, []int64{other.ID, newer.ID}, instanceIDs(firstPage))

			secondPage, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{Per: 2, Page: 2})
			require.NoError(t, err)
			require.Equal(t, 4, totalsValue.Total)
			require.Equal(t, []int64{middle.ID, older.ID}, instanceIDs(secondPage))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Fills namespace path and latest plan version", Run: func() {
			_, err := db.Core.NewInsert().Model(&database.Namespace{
				Path: "ns-one", UUID: "ns-1", UserID: 1, NamespaceType: database.UserNamespace,
			}).Exec(ctx)
			require.NoError(t, err)

			version := database.AccountTokenPlanVersion{
				AccountTokenPlanCommon: database.AccountTokenPlanCommon{
					PlanCode: "basic", PlanName: "Basic", PriceAmount: 1000,
					Currency: types.DEFAULT_CURRENCY, BillingPeriod: 1, PeriodUnit: types.UnitMonth,
				},
				PlanID: middle.PlanID, Version: 2,
			}
			_, err = db.Core.NewInsert().Model(&version).Exec(ctx, &version)
			require.NoError(t, err)
			require.NotZero(t, version.ID)
			versionID := version.ID

			first := insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: middle.ID, PlanVersionID: 1, PeriodNo: 1,
				StartAt: base.Unix(), EndAt: base.Add(24 * time.Hour).Unix(),
			})
			insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
				InstanceID: middle.ID, PlanVersionID: versionID, PeriodNo: 2,
				StartAt: base.Add(24 * time.Hour).Unix(), EndAt: base.Add(48 * time.Hour).Unix(),
			})
			require.NotZero(t, first.ID)

			instances, _, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-1"}, Per: 20, Page: 1,
			})
			require.NoError(t, err)

			var found *database.AccountTokenPlanInstance
			for i := range instances {
				if instances[i].ID == middle.ID {
					found = &instances[i]
				}
			}
			require.NotNil(t, found)
			require.Equal(t, "ns-one", found.NamespacePath)
			require.NotNil(t, found.LatestPlanVersion)
			require.Equal(t, versionID, found.LatestPlanVersion.ID)
			require.Equal(t, int64(2), found.LatestPlanVersion.Version)
			require.Equal(t, "Basic", found.LatestPlanVersion.PlanName)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Keeps display fields nil when nothing resolves", Run: func() {
			instances, _, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-unknown"}, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Empty(t, instances)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Explicitly empty namespace list matches nothing", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{}, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, totalsValue.Total)
			require.Empty(t, instances)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Sums period amount and cost per instance and across the filter", Run: func() {
			newPeriod := func(instanceID int64, periodNo int, amount, cost float64) {
				insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
					InstanceID:    instanceID,
					PlanVersionID: 1,
					PeriodNo:      int64(periodNo),
					StartAt:       base.Add(time.Duration(periodNo) * 24 * time.Hour).Unix(),
					EndAt:         base.Add(time.Duration(periodNo+1) * 24 * time.Hour).Unix(),
					Amount:        int64(amount),
					CostAmount:    cost,
				})
			}
			// older has 1000 + 2000 cents paid for 300 + 700 cents of cost.
			newPeriod(older.ID, 11, 1000, 300)
			newPeriod(older.ID, 12, 2000, 700)
			// middle has a single 500 cent period costing 125 cents.
			newPeriod(middle.ID, 11, 500, 125)

			instances, totals, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-1"}, Per: 20, Page: 1,
			})
			require.NoError(t, err)

			byID := map[int64]database.AccountTokenPlanInstance{}
			for i := range instances {
				byID[instances[i].ID] = instances[i]
			}
			require.Len(t, byID, 2)
			require.InDelta(t, 3000.0, byID[older.ID].TotalAmount, 1e-8)
			require.InDelta(t, 1000.0, byID[older.ID].TotalCost, 1e-8)
			require.InDelta(t, 500.0, byID[middle.ID].TotalAmount, 1e-8)
			require.InDelta(t, 125.0, byID[middle.ID].TotalCost, 1e-8)

			// Total counts the two matching instances, not their three periods.
			require.Equal(t, 2, totals.Total)
			require.InDelta(t, 3500.0, totals.TotalAmount, 1e-8)
			require.InDelta(t, 1125.0, totals.TotalCost, 1e-8)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Totals cover every match beyond the returned page", Run: func() {
			// Four dedicated instances under their own namespace keep this test
			// independent of the periods other subtests add to the shared fixtures.
			pageIDs := make([]int64, 0, 4)
			for i := 0; i < 4; i++ {
				nsUUID := fmt.Sprintf("ns-page-%d", i)
				inst := newInstance(nsUUID, 1, types.SubscriptionStatusActive, base.Add(time.Duration(i)*24*time.Hour))
				pageIDs = append(pageIDs, inst.ID)
				// Plan version 0 keeps the period unique against periods other
				// subtests attach to the same shared fixtures.
				insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
					InstanceID:    inst.ID,
					PlanVersionID: 0,
					PeriodNo:      1,
					StartAt:       base.Unix(),
					EndAt:         base.Add(24 * time.Hour).Unix(),
					Amount:        100,
					CostAmount:    25,
				})
			}

			req := types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-page-0", "ns-page-1", "ns-page-2", "ns-page-3"},
				Per:     2, Page: 1,
			}
			firstPage, totals, err := store.ListInstances(ctx, req)
			require.NoError(t, err)
			require.Len(t, firstPage, 2)
			require.Equal(t, 4, totals.Total)
			// All four instances contribute 100 cents each, even though only two are
			// on the returned page.
			require.InDelta(t, 400.0, totals.TotalAmount, 1e-8)
			require.InDelta(t, 100.0, totals.TotalCost, 1e-8)

			req.Page = 2
			secondPage, totals, err := store.ListInstances(ctx, req)
			require.NoError(t, err)
			require.Len(t, secondPage, 2)
			require.Equal(t, 4, totals.Total)
			// The sums stay the same on the second page.
			require.InDelta(t, 400.0, totals.TotalAmount, 1e-8)
			require.InDelta(t, 100.0, totals.TotalCost, 1e-8)
			require.ElementsMatch(t, pageIDs, []int64{firstPage[0].ID, firstPage[1].ID, secondPage[0].ID, secondPage[1].ID})
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Unknown filter matches nothing", Run: func() {
			instances, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
				NsUUIDs: &[]string{"ns-missing"}, Per: 20, Page: 1,
			})
			require.NoError(t, err)
			require.Equal(t, 0, totalsValue.Total)
			require.Empty(t, instances)
		}})
		return fixtureCases
	})
}

func TestAccountTokenPlanStore_ListInstances_ExclusiveEndBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	location := config.GetGlobalTimeZone()
	lastOctober := time.Date(2026, 10, 31, 23, 59, 59, 0, location)
	firstNovember := time.Date(2026, 11, 1, 0, 0, 0, 0, location)

	insertTokenPlan(ctx, t, db, 1, "boundary", "Boundary", 1000)
	newInstance := func(createdAt time.Time) database.AccountTokenPlanInstance {
		instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
			NsUUID:    "ns-boundary",
			PlanID:    1,
			Status:    types.SubscriptionStatusActive,
			StartAt:   createdAt.Unix(),
			EndAt:     createdAt.Add(24 * time.Hour).Unix(),
			CreatedBy: "user-1",
		})
		_, err := db.Core.NewUpdate().
			Model((*database.AccountTokenPlanInstance)(nil)).
			Set("created_at = ?", createdAt).
			Where("id = ?", instance.ID).
			Exec(ctx)
		require.NoError(t, err)
		return instance
	}

	lastOctoberInstance := newInstance(lastOctober)
	newInstance(firstNovember)

	instances, totals, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
		CreatedAtStart: ptr(time.Date(2026, 10, 31, 0, 0, 0, 0, location).Unix()),
		CreatedAtEnd:   ptr(firstNovember.Unix()),
		Per:            20,
		Page:           1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, totals.Total)
	require.Equal(t, []int64{lastOctoberInstance.ID}, instanceIDs(instances))
}

// TestAccountTokenPlanStore_ListInstancesByPlanCodeTotals checks that a plan code
// filter narrows the summed amount and cost to the instances of that plan, not
// just the count and the page. It builds its own plans, instances and periods so
// the sums stay independent of the shared fixtures of the listing test.
func TestAccountTokenPlanStore_ListInstancesByPlanCodeTotals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	base := time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Second)
	basicPlan := insertTokenPlan(ctx, t, db, autoIncrementPlanID, "totals-basic", "Totals Basic", 1000)
	proPlan := insertTokenPlan(ctx, t, db, autoIncrementPlanID, "totals-pro", "Totals Pro", 5000)

	newInstanceWithPeriod := func(nsUUID string, planID, amount, cost int64) database.AccountTokenPlanInstance {
		instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
			NsUUID: nsUUID, PlanID: planID, Status: types.SubscriptionStatusActive,
			StartAt: base.Unix(), EndAt: base.Add(24 * time.Hour).Unix(), CreatedBy: "user-1",
		})
		insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
			InstanceID: instance.ID, PlanVersionID: 0, PeriodNo: 1,
			StartAt: base.Unix(), EndAt: base.Add(24 * time.Hour).Unix(),
			Amount: amount, CostAmount: float64(cost),
		})
		return instance
	}

	// Two instances of the basic plan and one of the pro plan, so a filter on
	// either code has to sum a different subset.
	newInstanceWithPeriod("ns-totals-1", basicPlan.ID, 100, 10)
	newInstanceWithPeriod("ns-totals-2", basicPlan.ID, 200, 20)
	newInstanceWithPeriod("ns-totals-3", proPlan.ID, 400, 40)

	_, totalsValue, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
		PlanCode: ptr("totals-basic"), Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 2, totalsValue.Total)
	require.InDelta(t, 300.0, totalsValue.TotalAmount, 1e-8)
	require.InDelta(t, 30.0, totalsValue.TotalCost, 1e-8)

	_, totalsValue, err = store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
		PlanCode: ptr("totals-pro"), Per: 20, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, totalsValue.Total)
	require.InDelta(t, 400.0, totalsValue.TotalAmount, 1e-8)
	require.InDelta(t, 40.0, totalsValue.TotalCost, 1e-8)

	_, totalsValue, err = store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{Per: 20, Page: 1})
	require.NoError(t, err)
	require.Equal(t, 3, totalsValue.Total)
	require.InDelta(t, 700.0, totalsValue.TotalAmount, 1e-8)
	require.InDelta(t, 70.0, totalsValue.TotalCost, 1e-8)
}

func TestAccountTokenPlanStore_ListInstancesByPlanCodeIncludesDeletedPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenPlanStore)

	store := database.NewAccountTokenPlanStoreWithDB(db)

	base := time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Second)
	plan := insertTokenPlan(ctx, t, db, autoIncrementPlanID, "review-basic", "Review Basic", 1000)
	instance := insertTokenPlanInstance(ctx, t, db, database.AccountTokenPlanInstance{
		NsUUID:    "ns-deleted-plan",
		PlanID:    plan.ID,
		Status:    types.SubscriptionStatusClosed,
		StartAt:   base.Unix(),
		EndAt:     base.Add(24 * time.Hour).Unix(),
		CreatedBy: "user-1",
	})
	insertTokenPlanPeriod(ctx, t, db, database.AccountTokenPlanInstancePeriod{
		InstanceID: instance.ID,
		PeriodNo:   1,
		StartAt:    base.Unix(),
		EndAt:      base.Add(24 * time.Hour).Unix(),
		Amount:     100,
		CostAmount: 10,
	})

	require.NoError(t, store.Delete(ctx, plan.ID))
	_, err := store.GetByID(ctx, plan.ID)
	require.Error(t, err, "the plan must be soft deleted for this regression test")

	byID, byIDTotals, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
		PlanID: ptr(plan.ID),
		Status: ptr(types.SubscriptionStatusClosed),
		Per:    20,
		Page:   1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, byIDTotals.Total)
	require.Equal(t, []int64{instance.ID}, instanceIDs(byID))
	require.InDelta(t, 100.0, byIDTotals.TotalAmount, 1e-8)
	require.InDelta(t, 10.0, byIDTotals.TotalCost, 1e-8)

	byCode, byCodeTotals, err := store.ListInstances(ctx, types.AcctTokenPlanInstanceListReq{
		PlanCode: ptr("review-basic"),
		Status:   ptr(types.SubscriptionStatusClosed),
		Per:      20,
		Page:     1,
	})
	require.NoError(t, err)
	require.Equal(t, byIDTotals, byCodeTotals)
	require.Equal(t, instanceIDs(byID), instanceIDs(byCode))
}

func instanceIDs(instances []database.AccountTokenPlanInstance) []int64 {
	ids := make([]int64, 0, len(instances))
	for i := range instances {
		ids = append(ids, instances[i].ID)
	}
	return ids
}

// ptr returns a pointer to v, used to build the optional filters of the
// token plan instance listing request.
func ptr[T any](v T) *T {
	return &v
}

// sqlFixturesAccountTokenPlanStore shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountTokenPlanStore = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectStatement_50317fe":                             `SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:shared-name', 0))`,
		"selectAccountTokenPlans_06edfd9":                     `SELECT EXISTS (SELECT "account_token_plan"."id", "account_token_plan"."plan_code", "account_token_plan"."plan_name", "account_token_plan"."description", "account_token_plan"."details", "account_token_plan"."subject_type", "account_token_plan"."price_amount", "account_token_plan"."currency", "account_token_plan"."billing_period", "account_token_plan"."period_unit", "account_token_plan"."status", "account_token_plan"."created_by", "account_token_plan"."published_at", "account_token_plan"."disabled_at", "account_token_plan"."quotas", "account_token_plan"."ns_uuids", "account_token_plan"."created_at", "account_token_plan"."updated_at", "account_token_plan"."latest_version_id", "account_token_plan"."deleted_at" FROM "account_token_plans" AS "account_token_plan" WHERE (plan_name = 'shared-name') AND "account_token_plan"."deleted_at" IS NULL)`,
		"selectAccountTokenPlanInstances_e97d92f":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-usage-0dba84ad-83e7-58d8-925a-de1b92d69699') AND (status = 'active') ORDER BY "id" DESC`,
		"selectAccountTokenPlanInstancePeriods_a07c030":       `SELECT "account_token_plan_instance_period"."id", "account_token_plan_instance_period"."instance_id", "account_token_plan_instance_period"."plan_version_id", "account_token_plan_instance_period"."period_no", "account_token_plan_instance_period"."start_at", "account_token_plan_instance_period"."end_at", "account_token_plan_instance_period"."event_id", "account_token_plan_instance_period"."amount", "account_token_plan_instance_period"."status", "account_token_plan_instance_period"."reason", "account_token_plan_instance_period"."retry_count", "account_token_plan_instance_period"."retry_at", "account_token_plan_instance_period"."created_at", "account_token_plan_instance_period"."updated_at", "account_token_plan_instance_period"."cost_amount" FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id = 1) ORDER BY "period_no" DESC LIMIT 1`,
		"selectAccountTokenPlanInstancePeriods_f2152c5":       `SELECT "account_token_plan_instance_period"."id", "account_token_plan_instance_period"."instance_id", "account_token_plan_instance_period"."plan_version_id", "account_token_plan_instance_period"."period_no", "account_token_plan_instance_period"."start_at", "account_token_plan_instance_period"."end_at", "account_token_plan_instance_period"."event_id", "account_token_plan_instance_period"."amount", "account_token_plan_instance_period"."status", "account_token_plan_instance_period"."reason", "account_token_plan_instance_period"."retry_count", "account_token_plan_instance_period"."retry_at", "account_token_plan_instance_period"."created_at", "account_token_plan_instance_period"."updated_at", "account_token_plan_instance_period"."cost_amount" FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id = 6) ORDER BY "period_no" DESC LIMIT 1`,
		"selectAccountTokenPlanInstances_f0bbc58":             `SELECT count(*) FROM "account_token_plan_instances" AS "account_token_plan_instance"`,
		"selectAccountTokenPlanInstances_ed88c82":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" ORDER BY "id" DESC LIMIT 20`,
		"selectAccountTokenPlanInstances_dcd605a":             `SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT "account_token_plan_instance"."id" FROM "account_token_plan_instances" AS "account_token_plan_instance"))`,
		"selectNamespaces_5c560b4":                            `SELECT "namespace"."uuid", "namespace"."path" FROM "namespaces" AS "namespace" WHERE (uuid IN ('ns-2', 'ns-1')) AND "namespace"."deleted_at" IS NULL`,
		"selectNamespaces_517806a":                            `SELECT "namespace"."uuid", "namespace"."path" FROM "namespaces" AS "namespace" WHERE (uuid IN ('ns-1')) AND "namespace"."deleted_at" IS NULL`,
		"selectAccountTokenPlanInstancePeriods_15e5662":       `SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (31)) ORDER BY instance_id ASC, id DESC`,
		"selectAccountTokenPlanInstancePeriods_e76155e":       `SELECT "account_token_plan_instance_period"."instance_id", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (31)) GROUP BY "instance_id"`,
		"selectAccountTokenPlanInstancePeriods_7011a4a":       `SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (33, 31)) ORDER BY instance_id ASC, id DESC`,
		"selectAccountTokenPlanInstancePeriods_07103a3":       `SELECT "account_token_plan_instance_period"."instance_id", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (33, 31)) GROUP BY "instance_id"`,
		"selectAccountTokenPlanInstances_fd31a81":             `SELECT count(*) FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (plan_id IN (SELECT "account_token_plan"."id" FROM "account_token_plans" AS "account_token_plan" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\')))`,
		"selectAccountTokenPlanInstances_7fe9371":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (plan_id IN (SELECT "account_token_plan"."id" FROM "account_token_plans" AS "account_token_plan" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\'))) ORDER BY "id" DESC LIMIT 20`,
		"selectAccountTokenPlanInstances_7cab02d":             `SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT "account_token_plan_instance"."id" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (plan_id IN (SELECT "account_token_plan"."id" FROM "account_token_plans" AS "account_token_plan" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\')))))`,
		"selectAccountTokenPlanInstancePeriods_739036b":       `SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (32)) ORDER BY instance_id ASC, id DESC`,
		"selectAccountTokenPlanInstancePeriods_d4fb96e":       `SELECT "account_token_plan_instance_period"."instance_id", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (32)) GROUP BY "instance_id"`,
		"selectAccountTokenPlanInstances_032f7e0":             `SELECT count(*) FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (created_at >= '{{timestamp}}') AND (created_at < '{{timestamp}}')`,
		"selectAccountTokenPlanInstances_80048e9":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (created_at >= '{{timestamp}}') AND (created_at < '{{timestamp}}') ORDER BY "id" DESC LIMIT 20`,
		"selectAccountTokenPlanInstances_83cf6e4":             `SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT "account_token_plan_instance"."id" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (created_at >= '{{timestamp}}') AND (created_at < '{{timestamp}}')))`,
		"selectAccountTokenPlanInstancePeriods_9ea4d82":       `SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (32, 31)) ORDER BY instance_id ASC, id DESC`,
		"selectAccountTokenPlanInstancePeriods_6556ce1":       `SELECT "account_token_plan_instance_period"."instance_id", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (32, 31)) GROUP BY "instance_id"`,
		"selectAccountTokenPlanInstances_578f354":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid IN ('ns-1')) ORDER BY "id" DESC LIMIT 20`,
		"selectAccountTokenPlanInstances_86c9cfc":             `SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT "account_token_plan_instance"."id" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid IN ('ns-1'))))`,
		"selectAccountTokenPlanInstances_aee26c9":             `SELECT count(*) FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid IN ('ns-page-0', 'ns-page-1', 'ns-page-2', 'ns-page-3'))`,
		"selectAccountTokenPlanInstances_c72852e":             `SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT "account_token_plan_instance"."id" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid IN ('ns-page-0', 'ns-page-1', 'ns-page-2', 'ns-page-3'))))`,
		"selectAccountTokenPlanInstances_ab29cce":             `SELECT count(*) FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c')`,
		"selectNamespaces_96dbd2a":                            `SELECT "namespace"."uuid", "namespace"."path" FROM "namespaces" AS "namespace" WHERE (uuid IN ('ns-deleted-plan')) AND "namespace"."deleted_at" IS NULL`,
		"selectAccountTokenPlanInstancePeriods_b1e471c":       `SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (44)) ORDER BY instance_id ASC, id DESC`,
		"selectAccountTokenPlanInstancePeriods_d23e233":       `SELECT "account_token_plan_instance_period"."instance_id", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id IN (44)) GROUP BY "instance_id"`,
		"insertAccountTokenPlanInstances_83f0a08":             `INSERT INTO "account_token_plan_instances" ("id", "ns_uuid", "plan_id", "first_plan_version_id", "overage_policy", "start_at", "end_at", "period_count", "status", "expired_at", "created_by", "created_at", "updated_at") VALUES (DEFAULT, 'ns-boundary', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING "id", "overage_policy", "period_count", "expired_at", "created_at", "updated_at"`,
		"selectStatement_ca93c87":                             `SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18)`,
		"selectAccountTokenPlanVersions_48adae3":              `SELECT "account_token_plan_version"."id", "account_token_plan_version"."plan_code", "account_token_plan_version"."plan_name", "account_token_plan_version"."description", "account_token_plan_version"."details", "account_token_plan_version"."subject_type", "account_token_plan_version"."price_amount", "account_token_plan_version"."currency", "account_token_plan_version"."billing_period", "account_token_plan_version"."period_unit", "account_token_plan_version"."status", "account_token_plan_version"."created_by", "account_token_plan_version"."published_at", "account_token_plan_version"."disabled_at", "account_token_plan_version"."quotas", "account_token_plan_version"."ns_uuids", "account_token_plan_version"."created_at", "account_token_plan_version"."updated_at", "account_token_plan_version"."plan_id", "account_token_plan_version"."version" FROM "account_token_plan_versions" AS "account_token_plan_version" WHERE (id IN (6))`,
		"selectStatement_2ac9b18":                             `SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c')`,
		"selectStatement_33aa963":                             `SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c')`,
		"selectAccountTokenPlanVersions_c0375a2":              `SELECT "account_token_plan_version"."id", "account_token_plan_version"."plan_code", "account_token_plan_version"."plan_name", "account_token_plan_version"."description", "account_token_plan_version"."details", "account_token_plan_version"."subject_type", "account_token_plan_version"."price_amount", "account_token_plan_version"."currency", "account_token_plan_version"."billing_period", "account_token_plan_version"."period_unit", "account_token_plan_version"."status", "account_token_plan_version"."created_by", "account_token_plan_version"."published_at", "account_token_plan_version"."disabled_at", "account_token_plan_version"."quotas", "account_token_plan_version"."ns_uuids", "account_token_plan_version"."created_at", "account_token_plan_version"."updated_at", "account_token_plan_version"."plan_id", "account_token_plan_version"."version" FROM "account_token_plan_versions" AS "account_token_plan_version" WHERE (id IN (5))`,
		"selectAccountTokenPlanInstances_5158dc5":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c') AND (status = 'active') ORDER BY "id" DESC`,
		"selectAccountTokenPlanInstancePeriods_7fc2c44":       `SELECT "account_token_plan_instance_period"."id", "account_token_plan_instance_period"."instance_id", "account_token_plan_instance_period"."plan_version_id", "account_token_plan_instance_period"."period_no", "account_token_plan_instance_period"."start_at", "account_token_plan_instance_period"."end_at", "account_token_plan_instance_period"."event_id", "account_token_plan_instance_period"."amount", "account_token_plan_instance_period"."status", "account_token_plan_instance_period"."reason", "account_token_plan_instance_period"."retry_count", "account_token_plan_instance_period"."retry_at", "account_token_plan_instance_period"."created_at", "account_token_plan_instance_period"."updated_at", "account_token_plan_instance_period"."cost_amount" FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id = 2) ORDER BY "period_no" DESC LIMIT 1`,
		"updateAccountTokenPlanInstances_2059c71":             `UPDATE "account_token_plan_instances" AS "account_token_plan_instance" SET "ns_uuid" = 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', "plan_id" = 31, "first_plan_version_id" = 3, "overage_policy" = '', "start_at" = 0, "end_at" = 0, "period_count" = 1, "status" = 'active', "expired_at" = NULL, "created_by" = 'tester', "updated_at" = '{{timestamp}}' WHERE ("account_token_plan_instance"."id" = 2) RETURNING *`,
		"selectAccountTokenPlanInstancePeriods_220ee71":       `SELECT "account_token_plan_instance_period"."id", "account_token_plan_instance_period"."instance_id", "account_token_plan_instance_period"."plan_version_id", "account_token_plan_instance_period"."period_no", "account_token_plan_instance_period"."start_at", "account_token_plan_instance_period"."end_at", "account_token_plan_instance_period"."event_id", "account_token_plan_instance_period"."amount", "account_token_plan_instance_period"."status", "account_token_plan_instance_period"."reason", "account_token_plan_instance_period"."retry_count", "account_token_plan_instance_period"."retry_at", "account_token_plan_instance_period"."created_at", "account_token_plan_instance_period"."updated_at", "account_token_plan_instance_period"."cost_amount" FROM "account_token_plan_instance_periods" AS "account_token_plan_instance_period" WHERE (instance_id = 2) ORDER BY "id" DESC LIMIT 1`,
		"selectAccountTokenPlanVersions_c2ec9ff":              `SELECT "account_token_plan_version"."id", "account_token_plan_version"."plan_code", "account_token_plan_version"."plan_name", "account_token_plan_version"."description", "account_token_plan_version"."details", "account_token_plan_version"."subject_type", "account_token_plan_version"."price_amount", "account_token_plan_version"."currency", "account_token_plan_version"."billing_period", "account_token_plan_version"."period_unit", "account_token_plan_version"."status", "account_token_plan_version"."created_by", "account_token_plan_version"."published_at", "account_token_plan_version"."disabled_at", "account_token_plan_version"."quotas", "account_token_plan_version"."ns_uuids", "account_token_plan_version"."created_at", "account_token_plan_version"."updated_at", "account_token_plan_version"."plan_id", "account_token_plan_version"."version" FROM "account_token_plan_versions" AS "account_token_plan_version" WHERE (id = 3)`,
		"selectAccountTokenPlans_d0e6b48":                     `SELECT "account_token_plan"."id", "account_token_plan"."plan_code", "account_token_plan"."plan_name", "account_token_plan"."description", "account_token_plan"."details", "account_token_plan"."subject_type", "account_token_plan"."price_amount", "account_token_plan"."currency", "account_token_plan"."billing_period", "account_token_plan"."period_unit", "account_token_plan"."status", "account_token_plan"."created_by", "account_token_plan"."published_at", "account_token_plan"."disabled_at", "account_token_plan"."quotas", "account_token_plan"."ns_uuids", "account_token_plan"."created_at", "account_token_plan"."updated_at", "account_token_plan"."latest_version_id", "account_token_plan"."deleted_at" FROM "account_token_plans" AS "account_token_plan" WHERE (id = 6) AND "account_token_plan"."deleted_at" IS NULL FOR UPDATE`,
		"selectAccountTokenPlanInstances_cb56507":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9') AND (status = 'active') ORDER BY "id" DESC`,
		"selectAccountTokenPlanInstances_a923d26":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (id = 1)`,
		"insertAccountTokenPlanInstancePeriods_f705213":       `INSERT INTO "account_token_plan_instance_periods" ("id", "instance_id", "plan_version_id", "period_no", "start_at", "end_at", "event_id", "amount", "status", "reason", "retry_count", "retry_at", "created_at", "updated_at", "cost_amount") VALUES (DEFAULT, 2, 1, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "event_id", "amount", "retry_count", "retry_at", "created_at", "updated_at", "cost_amount"`,
		"selectAccountTokenPlanInstances_1d4c1ee":             `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-1') AND (status = 'active') ORDER BY "id" DESC`,
		"updateAccountTokenPlanInstances_d3170d5":             `UPDATE "account_token_plan_instances" AS "account_token_plan_instance" SET "ns_uuid" = 'ns-1', "plan_id" = 3, "first_plan_version_id" = 1, "overage_policy" = '', "start_at" = 0, "end_at" = 0, "period_count" = 1, "status" = 'active', "expired_at" = NULL, "created_by" = '', "updated_at" = '{{timestamp}}' WHERE ("account_token_plan_instance"."id" = 5) RETURNING *`,
		"selectAccountTokenPlanVersions_2b63321":              `SELECT "account_token_plan_version"."id", "account_token_plan_version"."plan_code", "account_token_plan_version"."plan_name", "account_token_plan_version"."description", "account_token_plan_version"."details", "account_token_plan_version"."subject_type", "account_token_plan_version"."price_amount", "account_token_plan_version"."currency", "account_token_plan_version"."billing_period", "account_token_plan_version"."period_unit", "account_token_plan_version"."status", "account_token_plan_version"."created_by", "account_token_plan_version"."published_at", "account_token_plan_version"."disabled_at", "account_token_plan_version"."quotas", "account_token_plan_version"."ns_uuids", "account_token_plan_version"."created_at", "account_token_plan_version"."updated_at", "account_token_plan_version"."plan_id", "account_token_plan_version"."version" FROM "account_token_plan_versions" AS "account_token_plan_version" WHERE (id = 1)`,
		"updateAccountTokenPlanInstances_b3cd8d9":             `UPDATE "account_token_plan_instances" AS "account_token_plan_instance" SET "ns_uuid" = 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', "plan_id" = 520, "first_plan_version_id" = 4, "overage_policy" = '', "start_at" = 0, "end_at" = 0, "period_count" = 1, "status" = 'active', "expired_at" = NULL, "created_by" = 'tester', "updated_at" = '{{timestamp}}' WHERE ("account_token_plan_instance"."id" = 13) RETURNING *`,
		"selectAccountTokenPlanVersions_b7c94b1":              `SELECT "account_token_plan_version"."id", "account_token_plan_version"."plan_code", "account_token_plan_version"."plan_name", "account_token_plan_version"."description", "account_token_plan_version"."details", "account_token_plan_version"."subject_type", "account_token_plan_version"."price_amount", "account_token_plan_version"."currency", "account_token_plan_version"."billing_period", "account_token_plan_version"."period_unit", "account_token_plan_version"."status", "account_token_plan_version"."created_by", "account_token_plan_version"."published_at", "account_token_plan_version"."disabled_at", "account_token_plan_version"."quotas", "account_token_plan_version"."ns_uuids", "account_token_plan_version"."created_at", "account_token_plan_version"."updated_at", "account_token_plan_version"."plan_id", "account_token_plan_version"."version" FROM "account_token_plan_versions" AS "account_token_plan_version" WHERE (plan_id = 2) ORDER BY "version" DESC LIMIT 1`,
		"updateAccountTokenPlanInstances_be54d22":             `UPDATE "account_token_plan_instances" AS "account_token_plan_instance" SET "ns_uuid" = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', "plan_id" = 2, "first_plan_version_id" = 3, "overage_policy" = 'reject', "start_at" = {{unix}}, "end_at" = 0, "period_count" = 1, "status" = 'active', "expired_at" = NULL, "created_by" = 'tester', "updated_at" = '{{timestamp}}' WHERE ("account_token_plan_instance"."id" = 7) RETURNING *`,
		"selectStatement_4bfe6ed":                             `SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:concurrent-create-{{unixnano}}', 0))`,
		"selectAccountTokenPlans_2eaf589":                     `SELECT EXISTS (SELECT "account_token_plan"."id", "account_token_plan"."plan_code", "account_token_plan"."plan_name", "account_token_plan"."description", "account_token_plan"."details", "account_token_plan"."subject_type", "account_token_plan"."price_amount", "account_token_plan"."currency", "account_token_plan"."billing_period", "account_token_plan"."period_unit", "account_token_plan"."status", "account_token_plan"."created_by", "account_token_plan"."published_at", "account_token_plan"."disabled_at", "account_token_plan"."quotas", "account_token_plan"."ns_uuids", "account_token_plan"."created_at", "account_token_plan"."updated_at", "account_token_plan"."latest_version_id", "account_token_plan"."deleted_at" FROM "account_token_plans" AS "account_token_plan" WHERE (plan_name = 'concurrent-create-{{unixnano}}') AND "account_token_plan"."deleted_at" IS NULL)`,
		"selectStatement_472f507":                             `SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:concurrent-rename-{{unixnano}}', 0))`,
		"selectAccountTokenPlanInstances_14926b0_case0f270a4": `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93') AND (status = 'active') ORDER BY "id" DESC`,
		"selectAccountTokenPlanInstances_ab7c286_case8ae2fba": `SELECT "account_token_plan_instance"."id", "account_token_plan_instance"."ns_uuid", "account_token_plan_instance"."plan_id", "account_token_plan_instance"."first_plan_version_id", "account_token_plan_instance"."overage_policy", "account_token_plan_instance"."start_at", "account_token_plan_instance"."end_at", "account_token_plan_instance"."period_count", "account_token_plan_instance"."status", "account_token_plan_instance"."expired_at", "account_token_plan_instance"."created_by", "account_token_plan_instance"."created_at", "account_token_plan_instance"."updated_at" FROM "account_token_plan_instances" AS "account_token_plan_instance" WHERE (ns_uuid = 'ns-event-canceled-dfeb46c2-9116-532b-82ea-2cbe53b43c5e') AND (status = 'active') ORDER BY "id" DESC`,
		"selectStatement_318f43a_case7c77922":                 `SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-canceled-dfeb46c2-9116-532b-82ea-2cbe53b43c5e') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1`,
		"selectStatement_4d2a8da_case6e9d649":                 `SELECT pg_advisory_xact_lock(hashtextextended('ns-event-canceled-dfeb46c2-9116-532b-82ea-2cbe53b43c5e', 0))`,
	},
	Columns: map[string][]string{
		"accountTokenPlansFields_9af7306":                {"id", "description", "details", "subject_type", "price_amount", "currency", "billing_period", "period_unit", "status", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountTokenPlanInstancesFields_7dc254e":        {"id", "overage_policy", "period_count", "expired_at", "created_at", "updated_at"},
		"accountTokenPlanVersionsFields_52b9304":         {"id", "description", "details", "subject_type", "price_amount", "currency", "status", "published_at", "disabled_at", "quotas", "ns_uuids", "created_at", "updated_at"},
		"accountTokenPlanInstancePeriodsFields_a7b1b42":  {"id", "event_id", "amount", "retry_count", "retry_at", "created_at", "updated_at", "cost_amount"},
		"accountTokenPlanInstancesFields_e1b0ca1":        {"id", "ns_uuid", "plan_id", "first_plan_version_id", "overage_policy", "start_at", "end_at", "period_count", "status", "expired_at", "created_by", "created_at", "updated_at"},
		"accountTokenPlanInstancePeriodsFields_5e887e5":  {"id", "instance_id", "plan_version_id", "period_no", "start_at", "end_at", "event_id", "amount", "status", "reason", "retry_count", "retry_at", "created_at", "updated_at", "cost_amount"},
		"accountTokenPlanPeriodModelQuotaFields_a6566ee": {"id", "period_id", "model_id", "task_type", "quota_tokens", "used_tokens", "quota_request_count", "used_request_count", "latest_used_at", "created_at", "updated_at"},
		"accountTokenPlanPeriodKeyQuotaFields_f087f93":   {"id", "period_id", "token_id", "model_id", "task_type", "quota_tokens", "used_tokens", "quota_request_count", "used_request_count", "remark", "latest_used_at", "created_at", "updated_at"},
		"accountTokenPlanVersionsFields_38740bd":         {"id", "plan_code", "plan_name", "description", "details", "subject_type", "price_amount", "currency", "billing_period", "period_unit", "status", "created_by", "published_at", "disabled_at", "quotas", "ns_uuids", "created_at", "updated_at", "plan_id", "version"},
		"accountTokenPlansFields_cf7d17b":                {"description", "details", "subject_type", "status", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountTokenPlanVersionsFields_aee6645":         {"id", "description", "details", "subject_type", "status", "published_at", "disabled_at", "quotas", "ns_uuids", "created_at", "updated_at"},
		"accountTokenPlanInstancePeriodsFields_f14612a":  {"id", "event_id", "status", "reason", "retry_count", "retry_at", "created_at", "updated_at"},
		"accountTokenPlansFields_f6d4ee4":                {"id", "description", "details", "subject_type", "status", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountTokenPlansFields_9aa6900":                {"id", "plan_code", "plan_name", "description", "details", "subject_type", "price_amount", "currency", "billing_period", "period_unit", "status", "created_by", "published_at", "disabled_at", "quotas", "ns_uuids", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountUsersFields_15bec48":                     {"id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountUsersFields_20bcd5c":                     {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountStatementsFields_8d5934b":                {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_f97444b":                {"id", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev"},
		"statementFields_e60580c":                        {"period_id", "start_at", "end_at", "quota_id", "quota_model_id", "quota_task_type", "quota_tokens", "used_tokens", "quota_request_count", "used_request_count", "quota_created_at", "quota_updated_at"},
		"accountTokenPlansFields_4bde9b6":                {"id", "description", "details", "price_amount", "currency", "billing_period", "period_unit", "status", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountTokenPlansFields_bdfe4c6":                {"id", "description", "details", "price_amount", "currency", "billing_period", "period_unit", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id", "deleted_at"},
		"accountTokenPlansFields_e4ef270":                {"id", "description", "details", "price_amount", "currency", "billing_period", "period_unit", "status", "published_at", "disabled_at", "created_at", "updated_at", "latest_version_id"},
	},
	Tests: map[string]map[string]string{
		"TestAccountTokenPlanStore_CreateRejectsDuplicateName": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_50317fe"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAccountTokenPlans_06edfd9"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'dup-name-1', 'shared-name', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[3,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:38:11.639204Z"},{"time":"2026-11-04T17:38:11.639204Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_50317fe"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAccountTokenPlans_06edfd9"},
{"tx":"rollback"},
{"sql":"UPDATE \"account_token_plans\" AS \"account_token_plan\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 3) AND \"account_token_plan\".\"deleted_at\" IS NULL","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_50317fe"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAccountTokenPlans_06edfd9"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'dup-name-3', 'shared-name', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[4,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:38:11.639204Z"},{"time":"2026-11-04T17:38:11.639204Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetActiveInstanceByNsUUID_LoadsLatestPeriodUsages": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-usage-0dba84ad-83e7-58d8-925a-de1b92d69699', 21, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[1,"",0,null,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 21, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[2,null,null,"",0,"CNY",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"columns_ref":"accountTokenPlanVersionsFields_52b9304"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 1, 2, 1, 1793727491, 1794677891, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[3,null,0,0,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'model-a', 'text-generation', 1000, 100, 10, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","latest_used_at","created_at","updated_at"],"rows":[[27,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_period_key_quota\" (\"id\", \"period_id\", \"token_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"remark\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 7, 'model-a', 'text-generation', 500, 50, 5, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","remark","latest_used_at","created_at","updated_at"],"rows":[[31,null,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-usage-0dba84ad-83e7-58d8-925a-de1b92d69699', 0))","affected":1},
{"rows":[[1,"ns-usage-0dba84ad-83e7-58d8-925a-de1b92d69699",21,1,"",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"sql_ref":"selectAccountTokenPlanInstances_e97d92f","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[3,1,2,1,1793727491,1794677891,null,0,"paid","subscription_create",0,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_a07c030","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"rows":[[1,"ns-usage-0dba84ad-83e7-58d8-925a-de1b92d69699",21,1,"",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"sql_ref":"selectAccountTokenPlanInstances_e97d92f","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 1) ORDER BY \"id\" DESC LIMIT 1","rows":[[3,1,2,1,1793727491,1794677891,null,0,"paid","subscription_create",0,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 3) ORDER BY \"id\" ASC","rows":[[27,3,"model-a","text-generation",1000,100,10,1,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"SELECT \"account_token_plan_period_key_quota\".\"id\", \"account_token_plan_period_key_quota\".\"period_id\", \"account_token_plan_period_key_quota\".\"token_id\", \"account_token_plan_period_key_quota\".\"model_id\", \"account_token_plan_period_key_quota\".\"task_type\", \"account_token_plan_period_key_quota\".\"quota_tokens\", \"account_token_plan_period_key_quota\".\"used_tokens\", \"account_token_plan_period_key_quota\".\"quota_request_count\", \"account_token_plan_period_key_quota\".\"used_request_count\", \"account_token_plan_period_key_quota\".\"remark\", \"account_token_plan_period_key_quota\".\"latest_used_at\", \"account_token_plan_period_key_quota\".\"created_at\", \"account_token_plan_period_key_quota\".\"updated_at\" FROM \"account_token_plan_period_key_quota\" WHERE (period_id = 3) ORDER BY \"id\" ASC","rows":[[31,3,7,"model-a","text-generation",500,50,5,1,null,0,{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"}]],"columns_ref":"accountTokenPlanPeriodKeyQuotaFields_f087f93"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (id = 2)","rows":[[2,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.188051Z"},{"time":"2026-11-04T17:38:11.188051Z"},21,1]],"columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent_NewestPeriodWinsOnOverlap": {
			"default": `[
{"rows":[[5,"",0,null,{"clock_offset_us":-11531},{"clock_offset_us":-11531}]],"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d', 530, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1794670823"}],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"rows":[[3,null,0,0,0,{"clock_offset_us":-11531},{"clock_offset_us":-11531},{"float":0}]],"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 5, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1794498023"},{"kind":"unix","value":"1794670823"}],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"rows":[[6,"",0,null,{"clock_offset_us":-11531},{"clock_offset_us":-11531}]],"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d', 531, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"rows":[[4,null,0,0,0,{"clock_offset_us":-11531},{"clock_offset_us":-11531},{"float":0}]],"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 6, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1794580823"},{"kind":"unix","value":"1794667223"}],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d', 0))"},
{"rows":[[6,"ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d",531,0,"",0,0,0,"active",null,"tester",{"clock_offset_us":-11531},{"clock_offset_us":-11531}]],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[4,6,0,1,1794580823,1794667223,null,0,"paid","subscription_create",0,0,{"clock_offset_us":-11531},{"clock_offset_us":-11531},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_f2152c5","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"rows":[[4,6,0,1,1794580823,1794667223,null,0,"paid","subscription_create",0,0,{"clock_offset_us":-11531},{"clock_offset_us":-11531},{"float":0}]],"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-overlap-781cedf6-aae6-5089-9cd9-9ab08998b35d') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1794584423"},{"kind":"unix","value":"1794584423"}],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/No_filter_lists_every_instance_newest_first": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountTokenPlanInstances_f0bbc58"},
{"sql_ref":"selectAccountTokenPlanInstances_ed88c82","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[34,"ns-3",3,0,"",1791481091,1791567491,0,"closed",null,"user-1",{"time":"2026-10-08T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-3', 'ns-2', 'ns-1')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34, 33, 32, 31)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34, 33, 32, 31)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_dcd605a"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Filters_by_several_namespaces": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1', 'ns-2'))","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1', 'ns-2')) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_5c560b4"},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (33, 32, 31)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (33, 32, 31)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1', 'ns-2'))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Filters_by_status": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'active')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'active') ORDER BY \"id\" DESC LIMIT 20","rows":[[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_15e5662"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_e76155e"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'active')))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Filters_by_plan_id": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id = 1)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id = 1) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_5c560b4"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_7011a4a"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_07103a3"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id = 1)))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Filters_by_plan_code": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountTokenPlanInstances_fd31a81"},
{"sql_ref":"selectAccountTokenPlanInstances_7fe9371","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_5c560b4"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_7011a4a"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_07103a3"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_7cab02d"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_matches_a_substring_of_the_code": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%asi%' ESCAPE '\\')))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%asi%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_5c560b4"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_7011a4a"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_07103a3"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%asi%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_ignores_case": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountTokenPlanInstances_fd31a81"},
{"sql_ref":"selectAccountTokenPlanInstances_7fe9371","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_5c560b4"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_7011a4a"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_07103a3"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_7cab02d"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_wildcard_characters_stay_literal": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\%%' ESCAPE '\\')))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\%%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\%%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\_%' ESCAPE '\\')))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\_%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%\\_%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_matches_several_plans_sharing_a_fragment": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%egac%' ESCAPE '\\')))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%egac%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","rows":[[34,"ns-3",3,0,"",1791481091,1791567491,0,"closed",null,"user-1",{"time":"2026-10-08T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-3')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%egac%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_filters_on_a_single_plan": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%pro%' ESCAPE '\\')))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%pro%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_739036b"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_d4fb96e"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%pro%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Unknown_plan_code_matches_nothing": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%missing%' ESCAPE '\\')))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%missing%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%missing%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Plan_code_combines_with_other_filters": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\\')))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","rows":[[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_15e5662"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_e76155e"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%basic%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Filters_by_creation_date_range": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountTokenPlanInstances_032f7e0"},
{"rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"sql_ref":"selectAccountTokenPlanInstances_80048e9","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_739036b"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_d4fb96e"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_83cf6e4"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Creation_start_is_inclusive_and_end_is_exclusive": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountTokenPlanInstances_032f7e0"},
{"sql_ref":"selectAccountTokenPlanInstances_80048e9","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_9ea4d82"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_6556ce1"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_83cf6e4"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Combines_every_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (status = 'expired') AND (plan_id = 2) AND (created_at >= '{{timestamp}}')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (status = 'expired') AND (plan_id = 2) AND (created_at >= '{{timestamp}}') ORDER BY \"id\" DESC LIMIT 20","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_739036b"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_d4fb96e"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1')) AND (status = 'expired') AND (plan_id = 2) AND (created_at >= '{{timestamp}}')))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Paginates_while_total_covers_every_match": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountTokenPlanInstances_f0bbc58"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" ORDER BY \"id\" DESC LIMIT 2","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[34,"ns-3",3,0,"",1791481091,1791567491,0,"closed",null,"user-1",{"time":"2026-10-08T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[33,"ns-2",1,0,"",1791394691,1791481091,0,"canceled",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-3', 'ns-2')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34, 33)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (34, 33)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_dcd605a"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountTokenPlanInstances_f0bbc58"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_9ea4d82"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_6556ce1"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_dcd605a"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Fills_namespace_path_and_latest_plan_version": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-one', 1, 'user', FALSE, DEFAULT, 'ns-1', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 2, 2) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[9,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 32, 1, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","columns":["id","event_id","amount","status","reason","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[34,null,0,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},{"float":0}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 32, 9, 2, {{unix}}, {{unix}}, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","columns":["id","event_id","amount","status","reason","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[35,null,0,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},{"float":0}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1'))","columns":["count"],"rows":[[2]]},
{"sql_ref":"selectAccountTokenPlanInstances_578f354","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"rows":[["ns-1","ns-one"]],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"rows":[[32,35,9]],"sql_ref":"selectAccountTokenPlanInstancePeriods_9ea4d82"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (id IN (9))","rows":[[9,"basic","Basic",null,null,"",1000,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},2,2]],"columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"columns":["instance_id","amount","cost_amount"],"rows":[[32,{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_6556ce1"},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_86c9cfc"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Keeps_display_fields_nil_when_nothing_resolves": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-unknown'))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-unknown')) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-unknown'))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Explicitly_empty_namespace_list_matches_nothing": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (1 = 0)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (1 = 0) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (1 = 0)))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Sums_period_amount_and_cost_per_instance_and_across_the_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 31, 1, 11, {{unix}}, {{unix}}, DEFAULT, 1000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[36,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 31, 1, 12, {{unix}}, {{unix}}, DEFAULT, 2000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 700) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[37,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 32, 1, 11, {{unix}}, {{unix}}, DEFAULT, 500, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 125) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[38,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-1'))","columns":["count"],"rows":[[2]]},
{"sql_ref":"selectAccountTokenPlanInstances_578f354","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[32,"ns-1",2,0,"",1791308291,1791394691,0,"expired",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[31,"ns-1",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"columns":["uuid","path"],"rows":[["ns-1","ns-one"]],"sql_ref":"selectNamespaces_517806a"},
{"columns":["instance_id","id","plan_version_id"],"sql_ref":"selectAccountTokenPlanInstancePeriods_9ea4d82","rows":[[31,37,1],[32,38,1]]},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (id IN (1))","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"columns":["instance_id","amount","cost_amount"],"sql_ref":"selectAccountTokenPlanInstancePeriods_6556ce1","rows":[[31,{"text":"3000"},{"float":1000}],[32,{"text":"500"},{"float":125}]]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"3500"},{"float":1125}]],"sql_ref":"selectAccountTokenPlanInstances_86c9cfc"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Totals_cover_every_match_beyond_the_returned_page": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-page-0', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[35,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 35)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 35, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 25) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[39,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-page-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[36,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 36)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 36, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 25) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[40,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-page-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[37,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 37)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 37, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 25) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[41,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-page-3', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[38,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 38)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 38, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 25) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[42,null,"","",0,0,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"tx":"begin"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountTokenPlanInstances_aee26c9"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-page-0', 'ns-page-1', 'ns-page-2', 'ns-page-3')) ORDER BY \"id\" DESC LIMIT 2","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[38,"ns-page-3",1,0,"",1791481091,1791567491,0,"active",null,"user-1",{"time":"2026-10-08T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[37,"ns-page-2",1,0,"",1791394691,1791481091,0,"active",null,"user-1",{"time":"2026-10-07T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-page-3', 'ns-page-2')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (38, 37)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"],"rows":[[37,41,0],[38,42,0]]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (38, 37)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"],"rows":[[37,{"text":"100"},{"float":25}],[38,{"text":"100"},{"float":25}]]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"400"},{"float":100}]],"sql_ref":"selectAccountTokenPlanInstances_c72852e"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectAccountTokenPlanInstances_aee26c9"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-page-0', 'ns-page-1', 'ns-page-2', 'ns-page-3')) ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[[36,"ns-page-1",1,0,"",1791308291,1791394691,0,"active",null,"user-1",{"time":"2026-10-06T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}],[35,"ns-page-0",1,0,"",1791221891,1791308291,0,"active",null,"user-1",{"time":"2026-10-05T17:38:11Z"},{"time":"2026-11-04T17:38:11.706217Z"}]]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-page-1', 'ns-page-0')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (36, 35)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"],"rows":[[35,39,0],[36,40,0]]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (36, 35)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"],"rows":[[35,{"text":"100"},{"float":25}],[36,{"text":"100"},{"float":25}]]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"400"},{"float":100}]],"sql_ref":"selectAccountTokenPlanInstances_c72852e"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances/Unknown_filter_matches_nothing": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[31,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 31)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1', 2, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[32,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 32)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-2', 1, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[33,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 33)","affected":1},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-3', 3, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[34,"",0,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 34)","affected":1},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'basic', 'Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (2, 'pro', 'Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (3, 'legacy', 'Legacy', DEFAULT, DEFAULT, DEFAULT, 100, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.706217Z"},{"time":"2026-11-04T17:38:11.706217Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-missing'))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-missing')) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid IN ('ns-missing'))))","columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstancesByNsUUID": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c', 31, 0, DEFAULT, 0, 0, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[8,"",0,null,{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c', 32, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[9,"",0,null,{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c', 33, 0, DEFAULT, 0, 0, DEFAULT, 'expired', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[10,"",0,null,{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-history-bb80b97f-d1e8-53f7-86bc-3b87a848c1ff', 34, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[11,"",0,null,{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"tx":"begin"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAccountTokenPlanInstances_ab29cce"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c') ORDER BY \"id\" DESC LIMIT 2","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[
  [10,"ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c",33,0,"",0,0,0,"expired",null,"tester",{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}],
  [9,"ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c",32,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]
]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 10) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 9) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAccountTokenPlanInstances_ab29cce"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c') ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","rows":[[8,"ns-history-ba0e906b-8ec0-5420-906f-c8f024bc821c",31,0,"",0,0,0,"canceled",null,"tester",{"time":"2026-11-04T17:38:11.333491Z"},{"time":"2026-11-04T17:38:11.333491Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 8) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstancesByPlanCodeIncludesDeletedPlan": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'review-basic', 'Review Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[9,null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.835402Z"},{"time":"2026-11-04T17:38:11.835402Z"},0,null]],"columns_ref":"accountTokenPlansFields_f6d4ee4"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-deleted-plan', 9, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'closed', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[44,"",0,null,{"time":"2026-11-04T17:38:11.835402Z"},{"time":"2026-11-04T17:38:11.835402Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 44, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[46,null,"","",0,0,{"time":"2026-11-04T17:38:11.835402Z"},{"time":"2026-11-04T17:38:11.835402Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"UPDATE \"account_token_plans\" AS \"account_token_plan\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 9) AND \"account_token_plan\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (id = 9) AND \"account_token_plan\".\"deleted_at\" IS NULL","columns_ref":"accountTokenPlansFields_9aa6900"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id = 9)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id = 9) ORDER BY \"id\" DESC LIMIT 20","rows":[[44,"ns-deleted-plan",9,0,"",1792949891,1793036291,0,"closed",null,"user-1",{"time":"2026-11-04T17:38:11.835402Z"},{"time":"2026-11-04T17:38:11.835402Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_96dbd2a"},
{"columns":["instance_id","id","plan_version_id"],"rows":[[44,46,0]],"sql_ref":"selectAccountTokenPlanInstancePeriods_b1e471c"},
{"columns":["instance_id","amount","cost_amount"],"rows":[[44,{"text":"100"},{"float":10}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_d23e233"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id = 9)))","columns":["amount","cost_amount"],"rows":[[{"text":"100"},{"float":10}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%review-basic%' ESCAPE '\\')))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%review-basic%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","rows":[[44,"ns-deleted-plan",9,0,"",1792949891,1793036291,0,"closed",null,"user-1",{"time":"2026-11-04T17:38:11.835402Z"},{"time":"2026-11-04T17:38:11.835402Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"columns":["uuid","path"],"sql_ref":"selectNamespaces_96dbd2a"},
{"columns":["instance_id","id","plan_version_id"],"rows":[[44,46,0]],"sql_ref":"selectAccountTokenPlanInstancePeriods_b1e471c"},
{"columns":["instance_id","amount","cost_amount"],"rows":[[44,{"text":"100"},{"float":10}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_d23e233"},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'closed') AND (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%review-basic%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"100"},{"float":10}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstancesByPlanCodeTotals": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'totals-basic', 'Totals Basic', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[7,null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"},0,null]],"columns_ref":"accountTokenPlansFields_f6d4ee4"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'totals-pro', 'Totals Pro', DEFAULT, DEFAULT, DEFAULT, 5000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[8,null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"},0,null]],"columns_ref":"accountTokenPlansFields_f6d4ee4"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-totals-1', 7, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[41,"",0,null,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 41, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[43,null,"","",0,0,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-totals-2', 7, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[42,"",0,null,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 42, 0, 1, {{unix}}, {{unix}}, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 20) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[44,null,"","",0,0,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-totals-3', 8, 0, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'user-1', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[43,"",0,null,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 43, 0, 1, {{unix}}, {{unix}}, DEFAULT, 400, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 40) RETURNING \"id\", \"event_id\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","rows":[[45,null,"","",0,0,{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_f14612a"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-basic%' ESCAPE '\\')))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-basic%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[
  [42,"ns-totals-2",7,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}],
  [41,"ns-totals-1",7,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]
]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-totals-2', 'ns-totals-1')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (42, 41)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"],"rows":[
  [41,43,0],
  [42,44,0]
]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (42, 41)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"],"rows":[
  [41,{"text":"100"},{"float":10}],
  [42,{"text":"200"},{"float":20}]
]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-basic%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"300"},{"float":30}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-pro%' ESCAPE '\\')))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-pro%' ESCAPE '\\'))) ORDER BY \"id\" DESC LIMIT 20","rows":[[43,"ns-totals-3",8,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-totals-3')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (43)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"],"rows":[[43,45,0]]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (43)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"],"rows":[[43,{"text":"400"},{"float":40}]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS amount, COALESCE(SUM(p.cost_amount), 0) AS cost_amount FROM account_token_plan_instance_periods AS p WHERE (p.instance_id IN (SELECT \"account_token_plan_instance\".\"id\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (plan_id IN (SELECT \"account_token_plan\".\"id\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (LOWER(plan_code) LIKE '%totals-pro%' ESCAPE '\\')))))","columns":["amount","cost_amount"],"rows":[[{"text":"400"},{"float":40}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAccountTokenPlanInstances_f0bbc58"},
{"sql_ref":"selectAccountTokenPlanInstances_ed88c82","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[
  [43,"ns-totals-3",8,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}],
  [42,"ns-totals-2",7,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}],
  [41,"ns-totals-1",7,0,"",1792949891,1793036291,0,"active",null,"user-1",{"time":"2026-11-04T17:38:11.802348Z"},{"time":"2026-11-04T17:38:11.802348Z"}]
]},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-totals-3', 'ns-totals-2', 'ns-totals-1')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (43, 42, 41)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"],"rows":[
  [41,43,0],
  [42,44,0],
  [43,45,0]
]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (43, 42, 41)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"],"rows":[
  [41,{"text":"100"},{"float":10}],
  [42,{"text":"200"},{"float":20}],
  [43,{"text":"400"},{"float":40}]
]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"700"},{"float":70}]],"sql_ref":"selectAccountTokenPlanInstances_dcd605a"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListInstances_ExclusiveEndBoundary": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (1, 'boundary', 'Boundary', DEFAULT, DEFAULT, DEFAULT, 1000, 'CNY', 1, 'month', DEFAULT, 'user-1', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[null,null,"",0,null,null,{"time":"2026-11-04T17:38:11.772829Z"},{"time":"2026-11-04T17:38:11.772829Z"},0,null]],"columns_ref":"accountTokenPlansFields_cf7d17b"},
{"rows":[[39,"",0,null,{"time":"2026-11-04T17:38:11.772829Z"},{"time":"2026-11-04T17:38:11.772829Z"}]],"sql_ref":"insertAccountTokenPlanInstances_83f0a08","columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 39)","affected":1},
{"rows":[[40,"",0,null,{"time":"2026-11-04T17:38:11.772829Z"},{"time":"2026-11-04T17:38:11.772829Z"}]],"sql_ref":"insertAccountTokenPlanInstances_83f0a08","columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET created_at = '{{timestamp}}' WHERE (id = 40)","affected":1},
{"tx":"begin"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountTokenPlanInstances_032f7e0"},
{"rows":[[39,"ns-boundary",1,0,"",1793462399,1793548799,0,"active",null,"user-1",{"time":"2026-10-31T15:59:59Z"},{"time":"2026-11-04T17:38:11.772829Z"}]],"sql_ref":"selectAccountTokenPlanInstances_80048e9","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"namespace\".\"uuid\", \"namespace\".\"path\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid IN ('ns-boundary')) AND \"namespace\".\"deleted_at\" IS NULL","columns":["uuid","path"]},
{"sql":"SELECT DISTINCT ON (instance_id) instance_id, id, plan_version_id FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (39)) ORDER BY instance_id ASC, id DESC","columns":["instance_id","id","plan_version_id"]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"instance_id\", COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id IN (39)) GROUP BY \"instance_id\"","columns":["instance_id","amount","cost_amount"]},
{"columns":["amount","cost_amount"],"rows":[[{"text":"0"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstances_83cf6e4"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForInstance/Lists_one_instance's_periods_highest_period_first": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'instance-periods-plan', 'Instance Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 61, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[6,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-a76b3e41-8119-5a55-8c3c-024350263875', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[18,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-22831f9b-0cf4-5d49-8eba-e394876e0912', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[19,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[19,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 400.25) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[20,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 3, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100.75) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[21,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[22,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18)","columns":["count"],"rows":[[3]]},
{"columns":["total_amount","total_cost"],"rows":[[{"text":"2900"},{"float":801.5}]],"sql_ref":"selectStatement_ca93c87"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) ORDER BY p.period_no DESC, p.id DESC LIMIT 2","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5","rows":[[21,18,6,3,1795996800,1798588800,null,500,"unpaid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":100.75}],[20,18,6,2,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":400.25}]]},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18)","columns":["count"],"rows":[[3]]},
{"columns":["total_amount","total_cost"],"rows":[[{"text":"2900"},{"float":801.5}]],"sql_ref":"selectStatement_ca93c87"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) ORDER BY p.period_no DESC, p.id DESC LIMIT 2 OFFSET 2","rows":[[19,18,6,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":300.5}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForInstance/Date_range_bounds_the_period_start_time": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'instance-periods-plan', 'Instance Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 61, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[6,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-34bfe862-48de-54d8-a053-d9ce6021f616', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[18,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-5a515103-e54c-564c-ab9b-ef75cbd0c065', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[19,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[19,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 400.25) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[20,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 3, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100.75) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[21,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[22,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}})","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}})","columns":["total_amount","total_cost"],"rows":[[{"text":"1200"},{"float":400.25}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}}) ORDER BY p.period_no DESC, p.id DESC LIMIT 20","rows":[[20,18,6,2,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":400.25}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForInstance/Status_filter_narrows_the_page_and_the_totals": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'instance-periods-plan', 'Instance Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 61, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[6,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-e1e0b85c-5401-591e-a65f-0a159357db37', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[18,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-617146c1-d766-5bb2-8a05-d19206db8c25', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[19,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[19,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 400.25) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[20,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 3, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100.75) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[21,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[22,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'paid')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'paid')","columns":["total_amount","total_cost"],"rows":[[{"text":"2400"},{"float":700.75}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'paid') ORDER BY p.period_no DESC, p.id DESC LIMIT 20","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5","rows":[[20,18,6,2,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":400.25}],[19,18,6,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":300.5}]]},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'unpaid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'unpaid')","columns":["total_amount","total_cost"],"rows":[[{"text":"500"},{"float":100.75}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 18) AND (p.status = 'unpaid') ORDER BY p.period_no DESC, p.id DESC LIMIT 20","rows":[[21,18,6,3,1795996800,1798588800,null,500,"unpaid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":100.75}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForInstance/Only_the_requested_instance's_periods_are_returned": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'instance-periods-plan', 'Instance Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 61, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[6,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-d89c844f-2b80-5a15-ab02-3c07f1789902', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[18,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-08483652-e4d2-565b-8f92-56f3c8c905f6', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[19,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[19,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 400.25) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[20,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 3, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100.75) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[21,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[22,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 19)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 19)","columns":["total_amount","total_cost"],"rows":[[{"text":"1200"},{"float":50}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 19) ORDER BY p.period_no DESC, p.id DESC LIMIT 20","rows":[[22,19,6,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},{"float":50}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[6,"instance-periods-plan","Instance Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"},61,1]],"sql_ref":"selectAccountTokenPlanVersions_48adae3","columns_ref":"accountTokenPlanVersionsFields_38740bd"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForInstance/Unknown_instance_yields_an_empty_result": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'instance-periods-plan', 'Instance Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 61, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[6,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-1ff0e607-cc60-5d44-af4e-c7496251e325', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[18,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-instance-periods-4b299dad-06db-5f36-bec4-c8083b9dcd40', 61, 6, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[19,"",0,null,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 300.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[19,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 400.25) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[20,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 6, 3, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100.75) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[21,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 6, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[22,null,0,0,{"time":"2026-11-04T17:38:11.417917Z"},{"time":"2026-11-04T17:38:11.417917Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 4611686018427387904)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount, COALESCE(SUM(p.cost_amount), 0) AS total_cost FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 4611686018427387904)","columns":["total_amount","total_cost"],"rows":[[{"text":"0"},{"float":0}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p WHERE (p.instance_id = 4611686018427387904) ORDER BY p.period_no DESC, p.id DESC LIMIT 20","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_ListPeriodsForNS": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'periods-plan', 'Periods Plan', DEFAULT, DEFAULT, DEFAULT, 1200, 'CNY', 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 51, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[5,null,null,"",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanVersionsFields_aee6645"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[12,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-e4762d62-932f-5030-bc4c-1d2576d62c64', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[13,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 12, 5, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[10,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 12, 5, 2, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[11,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 12, 5, 3, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[12,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 13, 5, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[13,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"tx":"begin"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_2ac9b18"},
{"columns":["total_amount"],"rows":[[{"text":"3600"}]],"sql_ref":"selectStatement_33aa963"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c') ORDER BY p.start_at DESC, p.id DESC LIMIT 2","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5","rows":[
  [12,12,5,3,1795996800,1798588800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}],
  [11,12,5,2,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]
]},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_2ac9b18"},
{"columns":["total_amount"],"rows":[[{"text":"3600"}]],"sql_ref":"selectStatement_33aa963"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c') ORDER BY p.start_at DESC, p.id DESC LIMIT 2 OFFSET 2","rows":[[10,12,5,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c') AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}})","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c') AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}})","columns":["total_amount"],"rows":[[{"text":"1200"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-20299b13-9139-5bcd-95b7-58454bedd89c') AND (p.start_at >= {{unix}}) AND (p.start_at < {{unix}}) ORDER BY p.start_at DESC, p.id DESC LIMIT 20","rows":[[11,12,5,2,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-e4762d62-932f-5030-bc4c-1d2576d62c64')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-e4762d62-932f-5030-bc4c-1d2576d62c64')","columns":["total_amount"],"rows":[[{"text":"1200"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-e4762d62-932f-5030-bc4c-1d2576d62c64') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","rows":[[13,13,5,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-a24ab9aa-fc24-5f4d-a407-df8f133bf331', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[14,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 14, 4611686018427387904, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[14,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":0}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-a24ab9aa-fc24-5f4d-a407-df8f133bf331')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-a24ab9aa-fc24-5f4d-a407-df8f133bf331')","columns":["total_amount"],"rows":[[{"text":"1200"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-a24ab9aa-fc24-5f4d-a407-df8f133bf331') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","rows":[[14,14,4611686018427387904,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (id IN (4611686018427387904))","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-f15c160e-9c85-5fa6-ae81-bcd7151300a3', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[15,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-f15c160e-9c85-5fa6-ae81-bcd7151300a3', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'expired', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[16,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 15, 5, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[15,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 16, 5, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[16,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-f15c160e-9c85-5fa6-ae81-bcd7151300a3')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-f15c160e-9c85-5fa6-ae81-bcd7151300a3')","columns":["total_amount"],"rows":[[{"text":"2400"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-f15c160e-9c85-5fa6-ae81-bcd7151300a3') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5","rows":[
  [16,16,5,1,1793404800,1795996800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}],
  [15,15,5,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]
]},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744', 51, 5, DEFAULT, {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[17,"",0,null,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 17, 5, 1, {{unix}}, {{unix}}, DEFAULT, 1200, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10.5) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at"],"rows":[[17,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 17, 5, 2, {{unix}}, {{unix}}, DEFAULT, 500, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","columns":["id","event_id","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[18,null,0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":0}]]},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744')","columns":["total_amount"],"rows":[[{"text":"1700"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5","rows":[
  [18,17,5,2,1793404800,1795996800,null,500,"unpaid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":0}],
  [17,17,5,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]
]},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'paid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'paid')","columns":["total_amount"],"rows":[[{"text":"1200"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'paid') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","rows":[[17,17,5,1,1790812800,1793404800,null,1200,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":10.5}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"begin"},
{"sql":"SELECT count(*) FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'unpaid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(p.amount), 0) AS total_amount FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'unpaid')","columns":["total_amount"],"rows":[[{"text":"500"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-periods-73ffd17b-ad3e-5664-bda9-a68a8506f744') AND (p.status = 'unpaid') ORDER BY p.start_at DESC, p.id DESC LIMIT 20","rows":[[18,17,5,2,1793404800,1795996800,null,500,"unpaid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"rows":[[5,"periods-plan","Periods Plan",null,null,"",1200,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.371341Z"},{"time":"2026-11-04T17:38:11.371341Z"},51,1]],"sql_ref":"selectAccountTokenPlanVersions_c0375a2","columns_ref":"accountTokenPlanVersionsFields_38740bd"}
]`,
		},
		"TestAccountTokenPlanStore_RenewsPeriodInGlobalTimeZone": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[86,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 31, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[3,null,null,"",0,"CNY",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"}]],"columns_ref":"accountTokenPlanVersionsFields_52b9304"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', 31, 3, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[2,"",0,null,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 2, 3, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[4,null,0,0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', 0))","affected":1},
{"rows":[[2,"ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c",31,3,"",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"}]],"sql_ref":"selectAccountTokenPlanInstances_5158dc5","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[4,2,3,1,1772296200,1774974600,null,0,"paid","subscription_create",0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_7fc2c44","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (plan_id = 31) ORDER BY \"version\" DESC LIMIT 1","rows":[[3,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"},31,1]],"columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 2, 3, 2, {{unix}}, {{unix}}, '4dda8ab5-5a15-5089-8679-bd1d5f22ff92', DEFAULT, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING *","rows":[[5,2,3,2,1774974600,1777566600,"4dda8ab5-5a15-5089-8679-bd1d5f22ff92",0,"unpaid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"rows":[[2,"ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c",31,3,"",0,0,1,"active",null,"tester",{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.228728Z"}]],"sql_ref":"updateAccountTokenPlanInstances_2059c71","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c') FOR UPDATE","rows":[[86,"ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '4dda8ab5-5a15-5089-8679-bd1d5f22ff92')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '4dda8ab5-5a15-5089-8679-bd1d5f22ff92', 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', 0, 23, 'ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c', '{{timestamp}}', '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 5, {{unix}}, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"discount_no\", \"namespace_discount\"","rows":[[94,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null]],"columns_ref":"accountStatementsFields_f97444b"},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 2, \"plan_version_id\" = 3, \"period_no\" = 2, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = '4dda8ab5-5a15-5089-8679-bd1d5f22ff92', \"amount\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_cycle', \"retry_count\" = 0, \"retry_at\" = 0, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 5) RETURNING *","rows":[[5,2,3,2,1774974600,1777566600,"4dda8ab5-5a15-5089-8679-bd1d5f22ff92",0,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.230179Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"rows":[[2,"ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c",31,3,"",0,0,1,"active",null,"tester",{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.230421Z"}]],"sql_ref":"updateAccountTokenPlanInstances_2059c71","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[2,"ns-tz-148c0cc0-85c8-5717-86ec-05a89184257c",31,3,"",0,0,1,"active",null,"tester",{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.230421Z"}]],"sql_ref":"selectAccountTokenPlanInstances_5158dc5","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[5,2,3,2,1774974600,1777566600,"4dda8ab5-5a15-5089-8679-bd1d5f22ff92",0,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.230179Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_220ee71","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 5) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"SELECT \"account_token_plan_period_key_quota\".\"id\", \"account_token_plan_period_key_quota\".\"period_id\", \"account_token_plan_period_key_quota\".\"token_id\", \"account_token_plan_period_key_quota\".\"model_id\", \"account_token_plan_period_key_quota\".\"task_type\", \"account_token_plan_period_key_quota\".\"quota_tokens\", \"account_token_plan_period_key_quota\".\"used_tokens\", \"account_token_plan_period_key_quota\".\"quota_request_count\", \"account_token_plan_period_key_quota\".\"used_request_count\", \"account_token_plan_period_key_quota\".\"remark\", \"account_token_plan_period_key_quota\".\"latest_used_at\", \"account_token_plan_period_key_quota\".\"created_at\", \"account_token_plan_period_key_quota\".\"updated_at\" FROM \"account_token_plan_period_key_quota\" WHERE (period_id = 5) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodKeyQuotaFields_f087f93"},
{"rows":[[3,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.224408Z"},31,1]],"sql_ref":"selectAccountTokenPlanVersions_c2ec9ff","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"commit"},
{"rows":[[5,2,3,2,1774974600,1777566600,"4dda8ab5-5a15-5089-8679-bd1d5f22ff92",0,"paid","subscription_cycle",0,0,{"time":"2026-11-04T17:38:11.224408Z"},{"time":"2026-11-04T17:38:11.230179Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_7fc2c44","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"}
]`,
		},
		"TestAccountTokenPlanStore_UpdateInstanceOveragePolicy/updates_the_active_instance_overage_policy": {
			"default": `[
{"columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[4,0,null,{"clock_offset_us":-10855},{"clock_offset_us":-10855}]],"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8', 21, 1, 'pay_as_you_go', {{unix}}, {{unix}}, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1794584423"},{"kind":"unix","value":"1794670823"}]},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8', 0))"},
{"rows":[[4,"ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8",21,1,"pay_as_you_go",1794584423,1794670823,0,"active",null,"tester",{"clock_offset_us":-10855},{"clock_offset_us":-10855}]],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[4,"ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8",21,1,"pay_as_you_go",1794584423,1794670823,0,"active",null,"tester",{"clock_offset_us":-10855},{"clock_offset_us":-10855}]],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8') AND (status = 'active') ORDER BY \"id\" DESC LIMIT 1 FOR UPDATE","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[4,"ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8",21,1,"reject",1794584423,1794670823,0,"active",null,"tester",{"clock_offset_us":-10855},{"time":"2026-11-13T15:40:23.764444Z"}]],"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8', \"plan_id\" = 21, \"first_plan_version_id\" = 1, \"overage_policy\" = 'reject', \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"period_count\" = 0, \"status\" = 'active', \"expired_at\" = NULL, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 4) RETURNING *","bindings":[{"kind":"unix","value":"1794584423"},{"kind":"unix","value":"1794670823"},{"kind":"timestamp","value":"2026-11-13 15:40:23.764444+00:00"}],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"},
{"rows":[[4,"ns-update-015b9721-96d1-5f5b-bc03-56b2955e6eb8",21,1,"reject",1794584423,1794670823,0,"active",null,"tester",{"clock_offset_us":-10855},{"time":"2026-11-13T15:40:23.764444Z"}]],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 4)","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_UpdateInstanceOveragePolicy/rejects_a_namespace_without_an_active_instance": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-update-63f713f6-0dc2-5373-a877-8fbf3516f9ab', 0))"},
{"rows":[],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-update-63f713f6-0dc2-5373-a877-8fbf3516f9ab') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[],"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-update-63f713f6-0dc2-5373-a877-8fbf3516f9ab') AND (status = 'active') ORDER BY \"id\" DESC LIMIT 1 FOR UPDATE","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"rollback"}
]`,
		},
		"TestAccountTokenPlanStore_UpdateRejectsDuplicateName": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:name-one', 0))","affected":1},
{"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'name-one') AND \"account_token_plan\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'upd-name-1', 'name-one', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[5,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:38:11.671325Z"},{"time":"2026-11-04T17:38:11.671325Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:name-two', 0))","affected":1},
{"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'name-two') AND \"account_token_plan\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'upd-name-2', 'name-two', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[6,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:38:11.671325Z"},{"time":"2026-11-04T17:38:11.671325Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[6,"upd-name-2","name-two",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.671325Z"},{"time":"2026-11-04T17:38:11.671325Z"},0,null]],"sql_ref":"selectAccountTokenPlans_d0e6b48","columns_ref":"accountTokenPlansFields_9aa6900"},
{"sql":"UPDATE \"account_token_plans\" AS \"account_token_plan\" SET \"plan_code\" = 'upd-name-2', \"plan_name\" = 'name-two', \"description\" = NULL, \"details\" = NULL, \"subject_type\" = '', \"price_amount\" = 100, \"currency\" = 'CNY', \"billing_period\" = 1, \"period_unit\" = 'month', \"status\" = 0, \"created_by\" = 'tester', \"published_at\" = NULL, \"disabled_at\" = NULL, \"quotas\" = '[]', \"ns_uuids\" = '[]', \"updated_at\" = '{{timestamp}}', \"latest_version_id\" = 0, \"deleted_at\" = NULL WHERE \"account_token_plan\".\"deleted_at\" IS NULL AND (\"account_token_plan\".\"id\" = 6) RETURNING *","rows":[[6,"upd-name-2","name-two",null,null,"",100,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.671325Z"},{"time":"2026-11-04T17:38:11.675246Z"},0,null]],"columns_ref":"accountTokenPlansFields_9aa6900"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[6,"upd-name-2","name-two",null,null,"",100,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:38:11.671325Z"},{"time":"2026-11-04T17:38:11.675246Z"},0,null]],"sql_ref":"selectAccountTokenPlans_d0e6b48","columns_ref":"accountTokenPlansFields_9aa6900"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:name-one', 0))","affected":1},
{"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'name-one') AND (id <> 6) AND \"account_token_plan\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"tx":"rollback"}
]`,
		},
		"TestAccountTokenPlanStore_GetActiveSubscription/no_active_subscription": {
			"default": `[
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-no-subscription-233c2115-a76c-5eee-980a-e2262371c624') AND (status = 'active') ORDER BY \"id\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_GetActiveSubscription/returns_the_active_instance_policy": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-active-49c91bb2-c2dc-5e3a-bcc9-23864beb35e4', 61, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[14,0,null,{"time":"2026-11-04T17:18:38.301571Z"},{"time":"2026-11-04T17:18:38.301571Z"}]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-active-49c91bb2-c2dc-5e3a-bcc9-23864beb35e4') AND (status = 'active') ORDER BY \"id\" DESC LIMIT 1","rows":[[14,"ns-active-49c91bb2-c2dc-5e3a-bcc9-23864beb35e4",61,0,"reject",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:18:38.301571Z"},{"time":"2026-11-04T17:18:38.301571Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_GetActiveSubscription/ignores_inactive_instances": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-inactive-8afd78a0-52bc-5755-9c87-2c9379462e8f', 62, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[15,0,null,{"time":"2026-11-04T17:18:38.301571Z"},{"time":"2026-11-04T17:18:38.301571Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-inactive-8afd78a0-52bc-5755-9c87-2c9379462e8f', 63, 0, 'pay_as_you_go', 0, 0, DEFAULT, 'expired', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[16,0,null,{"time":"2026-11-04T17:18:38.301571Z"},{"time":"2026-11-04T17:18:38.301571Z"}]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-inactive-8afd78a0-52bc-5755-9c87-2c9379462e8f') AND (status = 'active') ORDER BY \"id\" DESC LIMIT 1","rows":[[15,"ns-inactive-8afd78a0-52bc-5755-9c87-2c9379462e8f",62,0,"reject",0,0,0,"active",null,"tester",{"time":"2026-11-04T17:18:38.301571Z"},{"time":"2026-11-04T17:18:38.301571Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_GetByPlanName": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'gbpn-001', 'Basic Plan', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[16,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.375818Z"},{"time":"2026-11-04T17:18:38.375818Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'gbpn-002', 'Deleted Plan', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\"","columns":["id","description","details","subject_type","price_amount","currency","billing_period","period_unit","status","published_at","disabled_at","created_at","updated_at","latest_version_id"],"rows":[[17,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.375818Z"},{"time":"2026-11-04T17:18:38.375818Z"},0]]},
{"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'Basic Plan') AND \"account_token_plan\".\"deleted_at\" IS NULL","rows":[[16,"gbpn-001","Basic Plan",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:18:38.375818Z"},{"time":"2026-11-04T17:18:38.375818Z"},0,null]],"columns_ref":"accountTokenPlansFields_9aa6900"},
{"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'Deleted Plan') AND \"account_token_plan\".\"deleted_at\" IS NULL","columns_ref":"accountTokenPlansFields_9aa6900"},
{"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'Missing Plan') AND \"account_token_plan\".\"deleted_at\" IS NULL","columns_ref":"accountTokenPlansFields_9aa6900"}
]`,
		},
		"TestAccountTokenPlanStore_GetLatestPeriodModelQuota/no_period_yet": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-no-period-485671e4-5857-5f4d-aae0-5e3aa27be449', 71, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[17,0,null,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"SELECT p.id AS period_id, p.start_at, p.end_at, q.id AS quota_id, q.model_id AS quota_model_id, q.task_type AS quota_task_type, q.quota_tokens, q.used_tokens, q.quota_request_count, q.used_request_count, q.created_at AS quota_created_at, q.updated_at AS quota_updated_at FROM account_token_plan_instance_periods AS p LEFT JOIN account_token_plan_period_model_quota AS q ON q.period_id = p.id AND q.model_id = 'model-a' WHERE (p.instance_id = 17) ORDER BY p.id DESC LIMIT 1","columns_ref":"statementFields_e60580c"}
]`,
		},
		"TestAccountTokenPlanStore_GetLatestPeriodModelQuota/model_not_covered": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-not-covered-0dc8881e-e6c0-5a07-926a-fbb9e89a9345', 72, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[18,0,null,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 18, 0, 1, 1793726318, 1793899118, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[1,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'model-a', 'text-generation', 1000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","used_tokens","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[1,0,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"SELECT p.id AS period_id, p.start_at, p.end_at, q.id AS quota_id, q.model_id AS quota_model_id, q.task_type AS quota_task_type, q.quota_tokens, q.used_tokens, q.quota_request_count, q.used_request_count, q.created_at AS quota_created_at, q.updated_at AS quota_updated_at FROM account_token_plan_instance_periods AS p LEFT JOIN account_token_plan_period_model_quota AS q ON q.period_id = p.id AND q.model_id = 'model-b' WHERE (p.instance_id = 18) ORDER BY p.id DESC LIMIT 1","rows":[[1,1793726318,1793899118,null,null,null,null,null,null,null,null,null]],"columns_ref":"statementFields_e60580c"}
]`,
		},
		"TestAccountTokenPlanStore_GetLatestPeriodModelQuota/returns_the_latest_period_model_quota": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-quota-51094556-d2df-5c05-8508-218a8d764e15', 73, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[19,0,null,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 19, 0, 1, 1793726318, 1794676718, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[2,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'model-a', 'text-generation', 1000, 120, 10, 5, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","latest_used_at","created_at","updated_at"],"rows":[[2,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"SELECT p.id AS period_id, p.start_at, p.end_at, q.id AS quota_id, q.model_id AS quota_model_id, q.task_type AS quota_task_type, q.quota_tokens, q.used_tokens, q.quota_request_count, q.used_request_count, q.created_at AS quota_created_at, q.updated_at AS quota_updated_at FROM account_token_plan_instance_periods AS p LEFT JOIN account_token_plan_period_model_quota AS q ON q.period_id = p.id AND q.model_id = 'model-a' WHERE (p.instance_id = 19) ORDER BY p.id DESC LIMIT 1","rows":[[2,1793726318,1794676718,2,"model-a","text-generation",1000,120,10,5,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]],"columns_ref":"statementFields_e60580c"}
]`,
		},
		"TestAccountTokenPlanStore_GetLatestPeriodModelQuota/uses_the_latest_period": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-latest-period-5feb9177-59a8-508b-9b0a-487b95eef6c9', 74, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[20,0,null,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 20, 0, 1, 1792084718, 1792948718, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[3,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 20, 0, 2, 1792948718, 1795540718, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[4,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'model-a', 'text-generation', 1000, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[3,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, 'model-a', 'text-generation', 1000, 900, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[4,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"SELECT p.id AS period_id, p.start_at, p.end_at, q.id AS quota_id, q.model_id AS quota_model_id, q.task_type AS quota_task_type, q.quota_tokens, q.used_tokens, q.quota_request_count, q.used_request_count, q.created_at AS quota_created_at, q.updated_at AS quota_updated_at FROM account_token_plan_instance_periods AS p LEFT JOIN account_token_plan_period_model_quota AS q ON q.period_id = p.id AND q.model_id = 'model-a' WHERE (p.instance_id = 20) ORDER BY p.id DESC LIMIT 1","rows":[[4,1792948718,1795540718,4,"model-a","text-generation",1000,900,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]],"columns_ref":"statementFields_e60580c"}
]`,
		},
		"TestAccountTokenPlanStore_GetLatestPeriodModelQuota/latest_period_without_a_quota_does_not_fall_back_to_an_older_period": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-latest-uncovered-0944d07e-9d98-561d-9484-8f1889f68715', 75, 0, 'reject', 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["id","period_count","expired_at","created_at","updated_at"],"rows":[[21,0,null,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 21, 0, 1, 1792084718, 1792948718, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[5,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 21, 0, 2, 1792948718, 1795540718, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","rows":[[6,null,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 'model-a', 'text-generation', 1000, 900, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[5,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 'model-b', 'text-generation', 1000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","used_tokens","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[6,0,0,0,0,{"time":"2026-11-04T17:18:38.336454Z"},{"time":"2026-11-04T17:18:38.336454Z"}]]},
{"sql":"SELECT p.id AS period_id, p.start_at, p.end_at, q.id AS quota_id, q.model_id AS quota_model_id, q.task_type AS quota_task_type, q.quota_tokens, q.used_tokens, q.quota_request_count, q.used_request_count, q.created_at AS quota_created_at, q.updated_at AS quota_updated_at FROM account_token_plan_instance_periods AS p LEFT JOIN account_token_plan_period_model_quota AS q ON q.period_id = p.id AND q.model_id = 'model-a' WHERE (p.instance_id = 21) ORDER BY p.id DESC LIMIT 1","rows":[[6,1792948718,1795540718,null,null,null,null,null,null,null,null,null]],"columns_ref":"statementFields_e60580c"}
]`,
		},
		"TestAccountTokenPlanStore_ListActiveTokenPlanNamespaces": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-active-d1c950dd-6f47-53c5-9179-26669ab69ae9', 41, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[9,"",0,null,{"time":"2026-11-04T17:18:38.26676Z"},{"time":"2026-11-04T17:18:38.26676Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-active-d1c950dd-6f47-53c5-9179-26669ab69ae9', 42, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[10,"",0,null,{"time":"2026-11-04T17:18:38.26676Z"},{"time":"2026-11-04T17:18:38.26676Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-active-887b138a-0745-52cf-a4fc-cd037ee1cbe1', 43, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[11,"",0,null,{"time":"2026-11-04T17:18:38.26676Z"},{"time":"2026-11-04T17:18:38.26676Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-canceled-066eb687-6326-58c4-b3b1-1a6916f1d6de', 44, 0, DEFAULT, 0, 0, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[12,"",0,null,{"time":"2026-11-04T17:18:38.26676Z"},{"time":"2026-11-04T17:18:38.26676Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-expired-9ab2d29b-9aaf-5fd0-93b6-fa076a607cae', 45, 0, DEFAULT, 0, 0, DEFAULT, 'expired', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[13,"",0,null,{"time":"2026-11-04T17:18:38.26676Z"},{"time":"2026-11-04T17:18:38.26676Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"SELECT \"account_token_plan_instance\".\"ns_uuid\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (status = 'active') GROUP BY \"ns_uuid\" ORDER BY \"ns_uuid\" ASC","columns":["ns_uuid"],"rows":[
  ["ns-active-887b138a-0745-52cf-a4fc-cd037ee1cbe1"],
  ["ns-active-d1c950dd-6f47-53c5-9179-26669ab69ae9"]
]}
]`,
		},
		"TestAccountTokenPlanStore_List_FillsActiveSubscriptionCounts": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'list-active-plans-1', 'list-active-plans-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[14,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'list-active-plans-2', 'list-active-plans-2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[15,null,null,"",0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"},0,null]],"columns_ref":"accountTokenPlansFields_9af7306"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-baeed798-d4d0-5794-a0ed-83e81fad1997', 14, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[5,"",0,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-b95bc578-cb85-580e-bcb6-b273b17db5a4', 14, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[6,"",0,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-1a01bacb-c5a6-55b5-8048-f19b495fcd88', 14, 0, DEFAULT, 0, 0, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[7,"",0,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-02f7786f-2fcc-5003-940c-c5fbe8cfff06', 15, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[8,"",0,null,{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"SELECT count(*) FROM \"account_token_plans\" AS \"account_token_plan\" WHERE \"account_token_plan\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE \"account_token_plan\".\"deleted_at\" IS NULL ORDER BY \"created_at\" DESC LIMIT 20","columns_ref":"accountTokenPlansFields_9aa6900","rows":[
  [14,"list-active-plans-1","list-active-plans-1",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"},0,null],
  [15,"list-active-plans-2","list-active-plans-2",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-04T17:18:38.230527Z"},{"time":"2026-11-04T17:18:38.230527Z"},0,null]
]},
{"sql":"SELECT \"i\".\"plan_id\", COUNT(*) AS count FROM account_token_plan_instances AS i WHERE (i.status = 'active') AND (i.plan_id IN (14, 15)) GROUP BY \"i\".\"plan_id\"","columns":["plan_id","count"],"rows":[
  [14,2],
  [15,1]
]}
]`,
		},
		"TestAccountTokenPlanStore_Summary": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'summary-user-draft-1', 'summary-user-draft-1', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[1,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.123917Z"},{"time":"2026-11-04T17:18:38.123917Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'summary-user-draft-2', 'summary-user-draft-2', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[2,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.123917Z"},{"time":"2026-11-04T17:18:38.123917Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'summary-org-published', 'summary-org-published', DEFAULT, DEFAULT, 'organization', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 9, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[3,null,null,0,"CNY",1,"month",null,null,{"time":"2026-11-04T17:18:38.123917Z"},{"time":"2026-11-04T17:18:38.123917Z"},0,null]],"columns_ref":"accountTokenPlansFields_bdfe4c6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'summary-blank-disabled', 'summary-blank-disabled', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 4, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","columns":["id","description","details","subject_type","price_amount","currency","billing_period","period_unit","published_at","disabled_at","created_at","updated_at","latest_version_id","deleted_at"],"rows":[[4,null,null,"",0,"CNY",1,"month",null,null,{"time":"2026-11-04T17:18:38.123917Z"},{"time":"2026-11-04T17:18:38.123917Z"},0,null]]},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'summary-deleted', 'summary-deleted', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\"","rows":[[5,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.123917Z"},{"time":"2026-11-04T17:18:38.123917Z"},0]],"columns_ref":"accountTokenPlansFields_e4ef270"},
{"sql":"SELECT \"account_token_plan\".\"status\", \"account_token_plan\".\"subject_type\", COUNT(*) AS count FROM \"account_token_plans\" AS \"account_token_plan\" WHERE \"account_token_plan\".\"deleted_at\" IS NULL GROUP BY \"status\", \"subject_type\" ORDER BY \"status\" ASC, \"subject_type\" ASC","columns":["status","subject_type","count"],"rows":[
  [0,"user",2],
  [4,"",1],
  [9,"organization",1]
]}
]`,
		},
		"TestAccountTokenPlanStore_SummaryActiveSubscriptions": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'active-sub-user', 'active-sub-user', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[12,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'active-sub-org', 'active-sub-org', DEFAULT, DEFAULT, 'organization', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[13,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-b4947408-f508-5d19-9db2-37f7f8cee1d9', 12, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[1,"",0,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-b17ab35c-1ea5-5655-81e7-4cf375f37389', 12, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[2,"",0,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-7e4f73af-0826-556b-8028-27c2fb3fbe8c', 12, 1, DEFAULT, 0, 0, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[3,"",0,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-4d77772e-d1ec-5ce7-94c7-23d78208bfd6', 13, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[4,"",0,null,{"time":"2026-11-04T17:18:38.195989Z"},{"time":"2026-11-04T17:18:38.195989Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"SELECT p.subject_type AS subject_type, COUNT(*) AS count FROM account_token_plan_instances AS i JOIN account_token_plans AS p ON p.id = i.plan_id WHERE (i.status = 'active') GROUP BY \"p\".\"subject_type\" ORDER BY \"p\".\"subject_type\" ASC","columns":["subject_type","count"],"rows":[
  ["organization",1],
  ["user",2]
]}
]`,
		},
		"TestAccountTokenPlanStore_SummaryNsBound": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-bound-user-draft', 'ns-bound-user-draft', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[\"ns-1\"]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[6,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-bound-user-published', 'ns-bound-user-published', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 9, 'tester', DEFAULT, DEFAULT, '[]', '[\"ns-1\"]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[7,null,null,0,"CNY",1,"month",null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0,null]],"columns_ref":"accountTokenPlansFields_bdfe4c6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-unbound-user', 'ns-unbound-user', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[8,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0,null]],"columns_ref":"accountTokenPlansFields_4bde9b6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-bound-org-published', 'ns-bound-org-published', DEFAULT, DEFAULT, 'organization', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 9, 'tester', DEFAULT, DEFAULT, '[]', '[\"ns-2\",\"ns-3\"]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[9,null,null,0,"CNY",1,"month",null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0,null]],"columns_ref":"accountTokenPlansFields_bdfe4c6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-unbound-org', 'ns-unbound-org', DEFAULT, DEFAULT, 'organization', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 9, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","rows":[[10,null,null,0,"CNY",1,"month",null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0,null]],"columns_ref":"accountTokenPlansFields_bdfe4c6"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'ns-bound-deleted', 'ns-bound-deleted', DEFAULT, DEFAULT, 'user', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[\"ns-4\"]', DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"description\", \"details\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\"","rows":[[11,null,null,0,"CNY",1,"month",0,null,null,{"time":"2026-11-04T17:18:38.161695Z"},{"time":"2026-11-04T17:18:38.161695Z"},0]],"columns_ref":"accountTokenPlansFields_e4ef270"},
{"sql":"SELECT \"account_token_plan\".\"status\", \"account_token_plan\".\"subject_type\", COUNT(*) AS count FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (jsonb_array_length(ns_uuids) > 0) AND \"account_token_plan\".\"deleted_at\" IS NULL GROUP BY \"status\", \"subject_type\" ORDER BY \"status\" ASC, \"subject_type\" ASC","columns":["status","subject_type","count"],"rows":[
  [0,"user",1],
  [9,"organization",1],
  [9,"user",1]
]}
]`,
		},
		"TestAccountTokenPlanStore_AutoScanNonBalanceFailureDoesNotAdvancePeriod": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, '', '', DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 410, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"currency\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","columns":["id","description","details","subject_type","currency","status","published_at","disabled_at","quotas","ns_uuids","created_at","updated_at"],"rows":[[2,null,null,"","CNY",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9', 410, 2, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[1,"",0,null,{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 1, 2, 1, {{unix}}, {{unix}}, DEFAULT, 100, 'unpaid', 'deduct_failed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1791291486"},{"kind":"unix","value":"1793883486"}],"columns":["id","event_id","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[3,null,0,0,{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"},{"float":0}]]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9', 0))","affected":1},
{"rows":[[1,"ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9",410,2,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"}]],"sql_ref":"selectAccountTokenPlanInstances_cb56507","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[3,1,2,1,1791291486,1793883486,null,100,"unpaid","deduct_failed",0,0,{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_a07c030","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9', \"plan_id\" = 410, \"first_plan_version_id\" = 2, \"overage_policy\" = '', \"start_at\" = 0, \"end_at\" = 0, \"period_count\" = 0, \"status\" = 'expired', \"expired_at\" = {{unix}}, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 1) RETURNING *","bindings":[{"kind":"unix","value":"1793883546"},{"kind":"timestamp","value":"2026-11-05 13:58:06.821823+00:00"}],"rows":[[1,"ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9",410,2,"",0,0,0,"expired",1793883546,"tester",{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.821823Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql_ref":"selectAccountTokenPlanInstances_cb56507","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"},
{"rows":[[1,"ns-deduct-failed-fad722d1-312c-5884-ab85-031ed6512ca9",410,2,"",0,0,0,"expired",1793883546,"tester",{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.821823Z"}]],"sql_ref":"selectAccountTokenPlanInstances_a923d26","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 1) ORDER BY \"period_no\" ASC","rows":[[3,1,2,1,1791291486,1793883486,null,100,"unpaid","deduct_failed",0,0,{"time":"2026-11-05T13:58:06.817746Z"},{"time":"2026-11-05T13:58:06.817746Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"}
]`,
		},
		"TestAccountTokenPlanStore_CancelInstance/end_at_the_end_of_the_current_period_without_refund": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7', 11, 1, 'pay_as_you_go', {{unix}}, 0, 2, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1790431086"}],"columns":["id","expired_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]]},
{"bindings":[{"kind":"unix","value":"1790431086"},{"kind":"unix","value":"1793023086"}],"rows":[[4,null,0,0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"sql_ref":"insertAccountTokenPlanInstancePeriods_f705213","columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 2, 1, 2, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793023086"},{"kind":"unix","value":"1795615086"}],"rows":[[5,null,0,0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[2,"ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7",11,1,"pay_as_you_go",1790431086,0,2,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[5,2,1,2,1793023086,1795615086,null,0,"paid","subscription_cycle",0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_7fc2c44","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 2) AND (ns_uuid = 'ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7') AND (plan_id = 11) FOR UPDATE","rows":[[2,"ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7",11,1,"pay_as_you_go",1790431086,0,2,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[5,2,1,2,1793023086,1795615086,null,0,"paid","subscription_cycle",0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_220ee71","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7', \"plan_id\" = 11, \"first_plan_version_id\" = 1, \"overage_policy\" = 'pay_as_you_go', \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"period_count\" = 2, \"status\" = 'active', \"expired_at\" = NULL, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 2) RETURNING *","bindings":[{"kind":"unix","value":"1790431086"},{"kind":"unix","value":"1795615086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.858356+00:00"}],"rows":[[2,"ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7",11,1,"pay_as_you_go",1790431086,1795615086,2,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.858356Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 2)","rows":[[2,"ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7",11,1,"pay_as_you_go",1790431086,1795615086,2,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.858356Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'ns-cancel-b45a7359-089f-5b77-9e62-9490e64937a7')","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountTokenPlanStore_CancelInstance/cancel_an_instance_whose_period_already_ended": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93', 12, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[3,"",0,null,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 3, 1, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1791295086"},{"kind":"unix","value":"1793800686"}],"rows":[[6,null,0,0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93', 0))","affected":1},
{"rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"sql_ref":"selectAccountTokenPlanInstances_14926b0_case0f270a4","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 3) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[6,3,1,1,1791295086,1793800686,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 3) AND (ns_uuid = 'ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93') AND (plan_id = 12) FOR UPDATE","rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 3) ORDER BY \"id\" DESC LIMIT 1","rows":[[6,3,1,1,1791295086,1793800686,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93', \"plan_id\" = 12, \"first_plan_version_id\" = 1, \"overage_policy\" = '', \"start_at\" = 0, \"end_at\" = {{unix}}, \"period_count\" = 0, \"status\" = 'active', \"expired_at\" = NULL, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 3) RETURNING *","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"timestamp","value":"2026-11-05 13:58:06.863185+00:00"}],"rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,1793800686,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.863185Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93', 0))","affected":1},
{"rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,1793800686,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.863185Z"}]],"sql_ref":"selectAccountTokenPlanInstances_14926b0_case0f270a4","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93', \"plan_id\" = 12, \"first_plan_version_id\" = 1, \"overage_policy\" = '', \"start_at\" = 0, \"end_at\" = {{unix}}, \"period_count\" = 0, \"status\" = 'canceled', \"expired_at\" = {{unix}}, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 3) RETURNING *","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.864129+00:00"}],"rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,1793800686,0,"canceled",1793887086,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.864129Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql_ref":"selectAccountTokenPlanInstances_14926b0_case0f270a4","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 3)","rows":[[3,"ns-cancel-e4455b2f-b413-5881-a7b1-2f9e16b49f93",12,1,"",0,1793800686,0,"canceled",1793887086,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.864129Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_CancelInstance/reject_an_instance_that_does_not_match_the_namespace_and_plan": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-cancel-958ad51e-3138-5e04-a0df-227674922cd2', 13, 1, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[4,"",0,null,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-cancel-958ad51e-3138-5e04-a0df-227674922cd2', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-cancel-958ad51e-3138-5e04-a0df-227674922cd2') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[4,"ns-cancel-958ad51e-3138-5e04-a0df-227674922cd2",13,1,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 4) ORDER BY \"period_no\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (plan_id = 13) ORDER BY \"version\" DESC LIMIT 1","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_logs\" (\"id\", \"current_user\", \"action\", \"target\", \"data_prev\", \"data_next\", \"explain\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'token_plan_build_period', 'instance: 4', DEFAULT, DEFAULT, 'BuildInstancePeriod 4 error: sql: no rows in result set', DEFAULT, DEFAULT) RETURNING *","columns":["id","current_user","action","target","data_prev","data_next","explain","created_at","updated_at"],"rows":[[1,"","token_plan_build_period","instance: 4",null,null,"BuildInstancePeriod 4 error: sql: no rows in result set",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]]},
{"tx":"rollback"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-other-b6f9f9ca-cdc6-58bd-ab84-c8b080d269f3', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-other-b6f9f9ca-cdc6-58bd-ab84-c8b080d269f3') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 4) AND (ns_uuid = 'ns-other-b6f9f9ca-cdc6-58bd-ab84-c8b080d269f3') AND (plan_id = 13) FOR UPDATE","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"rollback"}
]`,
		},
		"TestAccountTokenPlanStore_CancelInstance/no-op_an_instance_that_is_not_active": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-cancel-6ec1ac8a-c538-51b6-86ee-febfb604fde8', 15, 1, DEFAULT, 0, 0, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[5,"",0,null,{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-cancel-6ec1ac8a-c538-51b6-86ee-febfb604fde8', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-cancel-6ec1ac8a-c538-51b6-86ee-febfb604fde8') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 5) AND (ns_uuid = 'ns-cancel-6ec1ac8a-c538-51b6-86ee-febfb604fde8') AND (plan_id = 15) FOR UPDATE","rows":[[5,"ns-cancel-6ec1ac8a-c538-51b6-86ee-febfb604fde8",15,1,"",0,0,0,"canceled",null,"tester",{"time":"2026-11-05T13:58:06.853737Z"},{"time":"2026-11-05T13:58:06.853737Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetActiveInstanceByNsUUID_FiltersEndedPeriod": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (1, 'ns-1', 0, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'active', DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793886986"}],"columns":["overage_policy","period_count","expired_at","created_at","updated_at"],"rows":[["",0,null,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (2, 'ns-1', 0, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'active', DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793887186"}],"columns":["overage_policy","period_count","expired_at","created_at","updated_at"],"rows":[["",0,null,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (3, 'ns-2', 0, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'active', DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793887186"}],"columns":["overage_policy","period_count","expired_at","created_at","updated_at"],"rows":[["",0,null,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (4, 'ns-1', 0, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'expired', DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793887186"}],"columns":["overage_policy","period_count","expired_at","created_at","updated_at"],"rows":[["",0,null,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (5, 'ns-1', 3, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","columns":["overage_policy","period_count","expired_at","created_at","updated_at"],"rows":[["",0,null,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 3, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[1,null,null,"",0,"CNY",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]],"columns_ref":"accountTokenPlanVersionsFields_52b9304"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'ns-1', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[21,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"bindings":[{"kind":"unix","value":"1793886986"},{"kind":"unix","value":"1793887186"}],"rows":[[1,null,0,0,0,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},{"float":0}]],"sql_ref":"insertAccountTokenPlanInstancePeriods_f705213","columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-1', 0))","affected":1},
{"sql_ref":"selectAccountTokenPlanInstances_1d4c1ee","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[
  [5,"ns-1",3,0,"",0,0,0,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}],
  [2,"ns-1",0,0,"",0,1793887186,0,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}],
  [1,"ns-1",0,0,"",0,1793886986,0,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]
]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 5) ORDER BY \"period_no\" DESC LIMIT 1","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (plan_id = 3) ORDER BY \"version\" DESC LIMIT 1","rows":[[1,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},3,1]],"columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 5, 1, 1, {{unix}}, {{unix}}, '28a8b052-e899-50c0-aec0-1300eed442f9', DEFAULT, 'unpaid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1796479086"}],"rows":[[2,5,1,1,1793887086,1796479086,"28a8b052-e899-50c0-aec0-1300eed442f9",0,"unpaid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.775512+00:00"}],"rows":[[5,"ns-1",3,1,"",0,0,1,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.775512Z"}]],"sql_ref":"updateAccountTokenPlanInstances_d3170d5","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'ns-1') FOR UPDATE","rows":[[21,"ns-1",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '28a8b052-e899-50c0-aec0-1300eed442f9')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '28a8b052-e899-50c0-aec0-1300eed442f9', 'ns-1', 0, 23, 'ns-1', '{{timestamp}}', '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 2, {{unix}}, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.775931+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.772805+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.772805+00:00"},{"kind":"unix","value":"1793887086"}],"rows":[[22,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null]],"columns_ref":"accountStatementsFields_f97444b"},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 5, \"plan_version_id\" = 1, \"period_no\" = 1, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = '28a8b052-e899-50c0-aec0-1300eed442f9', \"amount\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"retry_count\" = 0, \"retry_at\" = 0, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 2) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1796479086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.778419+00:00"}],"rows":[[2,5,1,1,1793887086,1796479086,"28a8b052-e899-50c0-aec0-1300eed442f9",0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.778419Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.778739+00:00"}],"rows":[[5,"ns-1",3,1,"",0,0,1,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.778739Z"}]],"sql_ref":"updateAccountTokenPlanInstances_d3170d5","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-1', \"plan_id\" = 0, \"first_plan_version_id\" = 0, \"overage_policy\" = '', \"start_at\" = 0, \"end_at\" = {{unix}}, \"period_count\" = 0, \"status\" = 'canceled', \"expired_at\" = {{unix}}, \"created_by\" = '', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 1) RETURNING *","bindings":[{"kind":"unix","value":"1793886986"},{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.779051+00:00"}],"rows":[[1,"ns-1",0,0,"",0,1793886986,0,"canceled",1793887086,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.779051Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql_ref":"selectAccountTokenPlanInstances_1d4c1ee","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1","rows":[
  [5,"ns-1",3,1,"",0,0,1,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.778739Z"}],
  [2,"ns-1",0,0,"",0,1793887186,0,"active",null,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"}]
]},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 5) ORDER BY \"id\" DESC LIMIT 1","rows":[[2,5,1,1,1793887086,1796479086,"28a8b052-e899-50c0-aec0-1300eed442f9",0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.778419Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 2) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"SELECT \"account_token_plan_period_key_quota\".\"id\", \"account_token_plan_period_key_quota\".\"period_id\", \"account_token_plan_period_key_quota\".\"token_id\", \"account_token_plan_period_key_quota\".\"model_id\", \"account_token_plan_period_key_quota\".\"task_type\", \"account_token_plan_period_key_quota\".\"quota_tokens\", \"account_token_plan_period_key_quota\".\"used_tokens\", \"account_token_plan_period_key_quota\".\"quota_request_count\", \"account_token_plan_period_key_quota\".\"used_request_count\", \"account_token_plan_period_key_quota\".\"remark\", \"account_token_plan_period_key_quota\".\"latest_used_at\", \"account_token_plan_period_key_quota\".\"created_at\", \"account_token_plan_period_key_quota\".\"updated_at\" FROM \"account_token_plan_period_key_quota\" WHERE (period_id = 2) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodKeyQuotaFields_f087f93"},
{"rows":[[1,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},3,1]],"sql_ref":"selectAccountTokenPlanVersions_2b63321","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"rows":[[1,2,1,1,1793886986,1793887186,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_220ee71","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 1) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"SELECT \"account_token_plan_period_key_quota\".\"id\", \"account_token_plan_period_key_quota\".\"period_id\", \"account_token_plan_period_key_quota\".\"token_id\", \"account_token_plan_period_key_quota\".\"model_id\", \"account_token_plan_period_key_quota\".\"task_type\", \"account_token_plan_period_key_quota\".\"quota_tokens\", \"account_token_plan_period_key_quota\".\"used_tokens\", \"account_token_plan_period_key_quota\".\"quota_request_count\", \"account_token_plan_period_key_quota\".\"used_request_count\", \"account_token_plan_period_key_quota\".\"remark\", \"account_token_plan_period_key_quota\".\"latest_used_at\", \"account_token_plan_period_key_quota\".\"created_at\", \"account_token_plan_period_key_quota\".\"updated_at\" FROM \"account_token_plan_period_key_quota\" WHERE (period_id = 1) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodKeyQuotaFields_f087f93"},
{"rows":[[1,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.767389Z"},3,1]],"sql_ref":"selectAccountTokenPlanVersions_2b63321","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"commit"},
{"rows":[[1,"ns-1",0,0,"",0,1793886986,0,"canceled",1793887086,"",{"time":"2026-11-05T13:58:06.767389Z"},{"time":"2026-11-05T13:58:06.779051Z"}]],"sql_ref":"selectAccountTokenPlanInstances_a923d26","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/namespace_without_subscription_has_no_coverage": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-none-7f9c0fd2-e846-539d-a45c-775a38f426e5', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-none-7f9c0fd2-e846-539d-a45c-775a38f426e5') AND (status = 'active') ORDER BY \"id\" DESC","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-none-7f9c0fd2-e846-539d-a45c-775a38f426e5') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/paid_period_covering_the_event_time_is_returned": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-cover-2656d3d3-23c1-5619-8a4f-a9ac99c460f1', 51, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[8,"",0,null,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 8, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"unix","value":"1793973486"}],"rows":[[9,null,0,0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-cover-2656d3d3-23c1-5619-8a4f-a9ac99c460f1', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-cover-2656d3d3-23c1-5619-8a4f-a9ac99c460f1') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[8,"ns-event-cover-2656d3d3-23c1-5619-8a4f-a9ac99c460f1",51,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 8) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[9,8,0,1,1793800686,1793973486,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-cover-2656d3d3-23c1-5619-8a4f-a9ac99c460f1') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"rows":[[9,8,0,1,1793800686,1793973486,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/period_start_boundary_is_inclusive": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-start-2947ef25-21fc-5782-bf67-c07b3aa08bd5', 52, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[9,"",0,null,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 9, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793883486"},{"kind":"unix","value":"1794056286"}],"rows":[[10,null,0,0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-start-2947ef25-21fc-5782-bf67-c07b3aa08bd5', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-start-2947ef25-21fc-5782-bf67-c07b3aa08bd5') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[9,"ns-event-start-2947ef25-21fc-5782-bf67-c07b3aa08bd5",52,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 9) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[10,9,0,1,1793883486,1794056286,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-start-2947ef25-21fc-5782-bf67-c07b3aa08bd5') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793883486"},{"kind":"unix","value":"1793883486"}],"rows":[[10,9,0,1,1793883486,1794056286,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/unpaid_period_still_covers_its_window_and_the_retry_failure_does_not_fail_the_lookup": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1', 53, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[10,"",0,null,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 10, 0, 1, {{unix}}, {{unix}}, DEFAULT, 100, 'unpaid', 'deduct_failed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"unix","value":"1793973486"}],"columns":["id","event_id","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[11,null,0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[10,"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1",53,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 10) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[11,10,0,1,1793800686,1793973486,null,100,"unpaid","deduct_failed",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 10, \"plan_version_id\" = 0, \"period_no\" = 1, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = NULL, \"amount\" = 100, \"status\" = 'unpaid', \"reason\" = 'deduct_failed', \"retry_count\" = 1, \"retry_at\" = {{unix}}, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 11) RETURNING *","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"unix","value":"1793973486"},{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.952164+00:00"}],"rows":[[11,10,0,1,1793800686,1793973486,null,100,"unpaid","deduct_failed",1,1793887086,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.952164Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1', \"plan_id\" = 53, \"first_plan_version_id\" = 0, \"overage_policy\" = '', \"start_at\" = 0, \"end_at\" = 0, \"period_count\" = 0, \"status\" = 'active', \"expired_at\" = NULL, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 10) RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.952414+00:00"}],"rows":[[10,"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1",53,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.952414Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"INSERT INTO \"account_token_plan_logs\" (\"id\", \"current_user\", \"action\", \"target\", \"data_prev\", \"data_next\", \"explain\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tester', 'token_plan_build_period', 'instance: 10', DEFAULT, '{\"id\":0,\"event_uuid\":\"30a51407-a42d-58cb-8f7a-2eb2d331a03d\",\"user_uuid\":\"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1\",\"value\":-100,\"scene\":23,\"op_uid\":\"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1\",\"created_at\":\"{{timestamp}}\",\"customer_id\":\"\",\"event_date\":\"{{timestamp}}\",\"price\":100,\"price_unit\":\"\",\"consumption\":0,\"value_type\":0,\"resource_id\":\"\",\"resource_name\":\"\",\"sku_id\":0,\"recorded_at\":\"{{timestamp}}\",\"sku_unit\":0,\"sku_unit_type\":\"\",\"sku_price_currency\":\"\",\"balance_type\":\"\",\"balance_value\":0,\"is_cancel\":false,\"event_value\":-100,\"Present\":null,\"quota\":0,\"sub_bill_id\":0,\"discount\":0,\"regular_value\":0,\"prompt_token\":0,\"prompt_cached_token\":0,\"completion_token\":0,\"reasoning_token\":0,\"api_key\":\"\",\"token_id\":0,\"purpose\":\"\",\"purpose_desc\":\"\",\"data_type\":\"\",\"resolution\":\"\",\"duration\":0,\"voucher_no\":\"\",\"cost_amount\":0,\"cost_prompt_sku_id\":null,\"cost_completion_sku_id\":null,\"provider\":\"\",\"upstream_id\":0,\"request_model\":\"\",\"balance_value_prev\":0,\"token_plan_period_id\":11,\"recorded_at_unix\":{{unix}},\"discount_no\":\"\",\"namespace_discount\":0}', 'DeductAccountFee: failed to get account user: sql: no rows in result set for period_no 1, period 11 of instance 10', DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-05T21:58:06.951846+08:00"},{"kind":"timestamp","value":"2026-11-05T21:58:06.951133+08:00"},{"kind":"timestamp","value":"2026-11-05T21:58:06.951133+08:00"},{"kind":"unix","value":"1793887086"}],"columns":["id","current_user","action","target","data_prev","data_next","explain","created_at","updated_at"],"rows":[[3,"tester","token_plan_build_period","instance: 10",null,"{\"id\":0,\"event_uuid\":\"30a51407-a42d-58cb-8f7a-2eb2d331a03d\",\"user_uuid\":\"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1\",\"value\":-100,\"scene\":23,\"op_uid\":\"ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1\",\"created_at\":\"2026-11-05T21:58:06.951846+08:00\",\"customer_id\":\"\",\"event_date\":\"2026-11-05T21:58:06.951133+08:00\",\"price\":100,\"price_unit\":\"\",\"consumption\":0,\"value_type\":0,\"resource_id\":\"\",\"resource_name\":\"\",\"sku_id\":0,\"recorded_at\":\"2026-11-05T21:58:06.951133+08:00\",\"sku_unit\":0,\"sku_unit_type\":\"\",\"sku_price_currency\":\"\",\"balance_type\":\"\",\"balance_value\":0,\"is_cancel\":false,\"event_value\":-100,\"Present\":null,\"quota\":0,\"sub_bill_id\":0,\"discount\":0,\"regular_value\":0,\"prompt_token\":0,\"prompt_cached_token\":0,\"completion_token\":0,\"reasoning_token\":0,\"api_key\":\"\",\"token_id\":0,\"purpose\":\"\",\"purpose_desc\":\"\",\"data_type\":\"\",\"resolution\":\"\",\"duration\":0,\"voucher_no\":\"\",\"cost_amount\":0,\"cost_prompt_sku_id\":null,\"cost_completion_sku_id\":null,\"provider\":\"\",\"upstream_id\":0,\"request_model\":\"\",\"balance_value_prev\":0,\"token_plan_period_id\":11,\"recorded_at_unix\":1793887086}","DeductAccountFee: failed to get account user: sql: no rows in result set for period_no 1, period 11 of instance 10",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]]},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-unpaid-edd6ccd6-d630-5407-8fe9-f061c2f5f7c1') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"rows":[[11,10,0,1,1793800686,1793973486,null,100,"unpaid","deduct_failed",1,1793887086,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.952164Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/period_that_has_not_started_grants_no_coverage": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-future-25c6f44d-f64b-567c-aeed-470eb35cdff8', 54, 0, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[11,"",0,null,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 11, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793890686"},{"kind":"unix","value":"1794059886"}],"rows":[[12,null,0,0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-future-25c6f44d-f64b-567c-aeed-470eb35cdff8', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-future-25c6f44d-f64b-567c-aeed-470eb35cdff8') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[11,"ns-event-future-25c6f44d-f64b-567c-aeed-470eb35cdff8",54,0,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 11) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[12,11,0,1,1793890686,1794059886,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-future-25c6f44d-f64b-567c-aeed-470eb35cdff8') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent/canceled_subscription_keeps_coverage_until_the_window_ends": {
			"default": `[
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-canceled-dfeb46c2-9116-532b-82ea-2cbe53b43c5e', 55, 0, DEFAULT, 0, {{unix}}, DEFAULT, 'canceled', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793973486"}],"rows":[[12,"",0,null,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 12, 0, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793800686"},{"kind":"unix","value":"1793973486"}],"rows":[[13,null,0,0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_4d2a8da_case6e9d649"},
{"sql_ref":"selectAccountTokenPlanInstances_ab7c286_case8ae2fba","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"rows":[[13,12,0,1,1793800686,1793973486,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.944056Z"},{"time":"2026-11-05T13:58:06.944056Z"},{"float":0}]],"sql_ref":"selectStatement_318f43a_case7c77922","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_4d2a8da_case6e9d649"},
{"sql_ref":"selectAccountTokenPlanInstances_ab7c286_case8ae2fba","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"bindings":[{"kind":"unix","value":"1793973486"},{"kind":"unix","value":"1793973486"}],"sql_ref":"selectStatement_318f43a_case7c77922","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_GetPeriodByEvent_RollsEndedPeriodBeforeSelecting": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[23,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 1, 'month', DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 520, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"status\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\"","rows":[[4,null,null,"",0,"CNY",0,null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"}]],"columns_ref":"accountTokenPlanVersionsFields_52b9304"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', 520, 4, DEFAULT, 0, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"overage_policy\", \"period_count\", \"expired_at\", \"created_at\", \"updated_at\"","rows":[[13,"",0,null,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"}]],"columns_ref":"accountTokenPlanInstancesFields_7dc254e"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 13, 4, 1, {{unix}}, {{unix}}, DEFAULT, DEFAULT, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"amount\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1791208686"},{"kind":"unix","value":"1793887026"}],"rows":[[14,null,0,0,0,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_a7b1b42"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[13,"ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753",520,4,"",0,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 13) ORDER BY \"period_no\" DESC LIMIT 1","rows":[[14,13,4,1,1791208686,1793887026,null,0,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_version\".\"id\", \"account_token_plan_version\".\"plan_code\", \"account_token_plan_version\".\"plan_name\", \"account_token_plan_version\".\"description\", \"account_token_plan_version\".\"details\", \"account_token_plan_version\".\"subject_type\", \"account_token_plan_version\".\"price_amount\", \"account_token_plan_version\".\"currency\", \"account_token_plan_version\".\"billing_period\", \"account_token_plan_version\".\"period_unit\", \"account_token_plan_version\".\"status\", \"account_token_plan_version\".\"created_by\", \"account_token_plan_version\".\"published_at\", \"account_token_plan_version\".\"disabled_at\", \"account_token_plan_version\".\"quotas\", \"account_token_plan_version\".\"ns_uuids\", \"account_token_plan_version\".\"created_at\", \"account_token_plan_version\".\"updated_at\", \"account_token_plan_version\".\"plan_id\", \"account_token_plan_version\".\"version\" FROM \"account_token_plan_versions\" AS \"account_token_plan_version\" WHERE (plan_id = 520) ORDER BY \"version\" DESC LIMIT 1","rows":[[4,"","",null,null,"",0,"CNY",1,"month",0,"",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"},520,1]],"columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 13, 4, 2, {{unix}}, {{unix}}, 'df83019d-c6e3-5bf7-84e6-b408abde055e', DEFAULT, 'unpaid', 'subscription_cycle', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"unix","value":"1793887026"},{"kind":"unix","value":"1796479026"}],"rows":[[15,13,4,2,1793887026,1796479026,"df83019d-c6e3-5bf7-84e6-b408abde055e",0,"unpaid","subscription_cycle",0,0,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.985503Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.990577+00:00"}],"rows":[[13,"ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753",520,4,"",0,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.990577Z"}]],"sql_ref":"updateAccountTokenPlanInstances_b3cd8d9","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753') FOR UPDATE","rows":[[23,"ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'df83019d-c6e3-5bf7-84e6-b408abde055e')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'df83019d-c6e3-5bf7-84e6-b408abde055e', 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', 0, 23, 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753', '{{timestamp}}', '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 15, {{unix}}, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.990853+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.986639+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.986639+00:00"},{"kind":"unix","value":"1793887086"}],"rows":[[24,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null]],"columns_ref":"accountStatementsFields_f97444b"},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 13, \"plan_version_id\" = 4, \"period_no\" = 2, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = 'df83019d-c6e3-5bf7-84e6-b408abde055e', \"amount\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_cycle', \"retry_count\" = 0, \"retry_at\" = 0, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 15) RETURNING *","bindings":[{"kind":"unix","value":"1793887026"},{"kind":"unix","value":"1796479026"},{"kind":"timestamp","value":"2026-11-05 13:58:06.993593+00:00"}],"rows":[[15,13,4,2,1793887026,1796479026,"df83019d-c6e3-5bf7-84e6-b408abde055e",0,"paid","subscription_cycle",0,0,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.993593Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:06.994153+00:00"}],"rows":[[13,"ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753",520,4,"",0,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.994153Z"}]],"sql_ref":"updateAccountTokenPlanInstances_b3cd8d9","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT p.* FROM account_token_plan_instance_periods AS p JOIN account_token_plan_instances AS i ON i.id = p.instance_id WHERE (i.ns_uuid = 'ns-event-roll-13be6e96-7ce0-5772-8592-36f3db35b753') AND (p.start_at <= {{unix}}) AND (p.end_at > {{unix}}) ORDER BY p.id DESC LIMIT 1","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1793887086"}],"rows":[[15,13,4,2,1793887026,1796479026,"df83019d-c6e3-5bf7-84e6-b408abde055e",0,"paid","subscription_cycle",0,0,{"time":"2026-11-05T13:58:06.985503Z"},{"time":"2026-11-05T13:58:06.993593Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"tx":"commit"}
]`,
		},
		"TestAccountTokenPlanStore_UpgradeInstance": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', 5000, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[22,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'plan-current-22f9f6f6-9a3b-5007-bdd4-5865931c89d3', 'Current Plan', DEFAULT, DEFAULT, DEFAULT, 1000, DEFAULT, 1, 'month', 9, 'tester', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"currency\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","columns":["id","description","details","subject_type","currency","published_at","disabled_at","quotas","ns_uuids","created_at","updated_at","latest_version_id","deleted_at"],"rows":[[1,null,null,"","CNY",null,null,{"text":"[]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},0,null]]},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', 1, 1, 'pay_as_you_go', {{unix}}, 0, 1, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING \"id\", \"expired_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793023086"}],"columns":["id","expired_at","created_at","updated_at"],"rows":[[6,null,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 6, 1, 1, {{unix}}, {{unix}}, DEFAULT, 1000, 'paid', 'subscription_create', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"event_id\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\"","bindings":[{"kind":"unix","value":"1793023086"},{"kind":"unix","value":"1794751086"}],"columns":["id","event_id","retry_count","retry_at","created_at","updated_at","cost_amount"],"rows":[[7,null,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},{"float":0}]]},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 7, 'm1', '', 1000, 500, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[2,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]]},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 7, 'm2', '', 1000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","used_tokens","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[3,0,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]]},
{"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'plan-upgrade-0c785adc-c56b-5831-89cd-58c82f89f423', 'Upgrade Plan', DEFAULT, DEFAULT, DEFAULT, 2000, DEFAULT, 1, 'month', 9, 'tester', DEFAULT, DEFAULT, '[{\"model_id\":\"new-model\",\"task_type\":\"\",\"quota_tokens\":5000,\"quota_request_count\":0,\"weight\":0}]', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"currency\", \"published_at\", \"disabled_at\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","columns":["id","description","details","subject_type","currency","published_at","disabled_at","ns_uuids","created_at","updated_at","latest_version_id","deleted_at"],"rows":[[2,null,null,"","CNY",null,null,{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},0,null]]},
{"sql":"INSERT INTO \"account_token_plan_versions\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"plan_id\", \"version\") VALUES (DEFAULT, 'plan-upgrade-0c785adc-c56b-5831-89cd-58c82f89f423', 'Upgrade Plan', DEFAULT, DEFAULT, DEFAULT, 2000, DEFAULT, 1, 'month', 9, 'tester', DEFAULT, DEFAULT, '[{\"model_id\":\"new-model\",\"task_type\":\"\",\"quota_tokens\":5000,\"quota_request_count\":0,\"weight\":0}]', DEFAULT, DEFAULT, DEFAULT, 2, 1) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"currency\", \"published_at\", \"disabled_at\", \"ns_uuids\", \"created_at\", \"updated_at\"","columns":["id","description","details","subject_type","currency","published_at","disabled_at","ns_uuids","created_at","updated_at"],"rows":[[3,null,null,"","CNY",null,null,{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', 0))","affected":1},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d') AND (status = 'active') ORDER BY \"id\" DESC","rows":[[6,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",1,1,"pay_as_you_go",1793023086,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[7,6,1,1,1793023086,1794751086,null,1000,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_f2152c5","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 6) AND (ns_uuid = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d') AND (status = 'active') FOR UPDATE","rows":[[6,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",1,1,"pay_as_you_go",1793023086,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[7,6,1,1,1793023086,1794751086,null,1000,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},{"float":0}]],"sql_ref":"selectAccountTokenPlanInstancePeriods_f2152c5","columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"rows":[[3,"plan-upgrade-0c785adc-c56b-5831-89cd-58c82f89f423","Upgrade Plan",null,null,"",2000,"CNY",1,"month",9,"tester",null,null,{"text":"[{\"weight\": 0, \"model_id\": \"new-model\", \"task_type\": \"\", \"quota_tokens\": 5000, \"quota_request_count\": 0}]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},2,1]],"sql_ref":"selectAccountTokenPlanVersions_b7c94b1","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 7) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee","rows":[
  [2,7,"m1","",1000,500,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}],
  [3,7,"m2","",1000,0,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]
]},
{"sql":"UPDATE \"account_token_plan_instances\" AS \"account_token_plan_instance\" SET \"ns_uuid\" = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', \"plan_id\" = 1, \"first_plan_version_id\" = 1, \"overage_policy\" = 'pay_as_you_go', \"start_at\" = {{unix}}, \"end_at\" = 0, \"period_count\" = 1, \"status\" = 'canceled', \"expired_at\" = {{unix}}, \"created_by\" = 'tester', \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_instance\".\"id\" = 6) RETURNING *","bindings":[{"kind":"unix","value":"1793023086"},{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.9063+00:00"}],"rows":[[6,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",1,1,"pay_as_you_go",1793023086,0,1,"canceled",1793887086,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.9063Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"INSERT INTO \"account_token_plan_instances\" (\"id\", \"ns_uuid\", \"plan_id\", \"first_plan_version_id\", \"overage_policy\", \"start_at\", \"end_at\", \"period_count\", \"status\", \"expired_at\", \"created_by\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', 2, 3, 'reject', {{unix}}, 0, DEFAULT, 'active', DEFAULT, 'tester', DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"}],"rows":[[7,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",2,3,"reject",1793887086,0,0,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"rows":[[3,"plan-upgrade-0c785adc-c56b-5831-89cd-58c82f89f423","Upgrade Plan",null,null,"",2000,"CNY",1,"month",9,"tester",null,null,{"text":"[{\"weight\": 0, \"model_id\": \"new-model\", \"task_type\": \"\", \"quota_tokens\": 5000, \"quota_request_count\": 0}]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},2,1]],"sql_ref":"selectAccountTokenPlanVersions_b7c94b1","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"sql":"INSERT INTO \"account_token_plan_instance_periods\" (\"id\", \"instance_id\", \"plan_version_id\", \"period_no\", \"start_at\", \"end_at\", \"event_id\", \"amount\", \"status\", \"reason\", \"retry_count\", \"retry_at\", \"created_at\", \"updated_at\", \"cost_amount\") VALUES (DEFAULT, 7, 3, 1, {{unix}}, {{unix}}, '{{uuid4}}', 2000, 'unpaid', 'subscription_upgrade', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1796479086"},{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"}],"rows":[[8,7,3,1,1793887086,1796479086,"08ed88a6-670c-4b69-9a7c-6f0980efe664",2000,"unpaid","subscription_upgrade",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.907579+00:00"}],"rows":[[7,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",2,3,"reject",1793887086,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.907579Z"}]],"sql_ref":"updateAccountTokenPlanInstances_be54d22","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 'new-model', '', 5000, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING *","rows":[[4,8,"new-model","",5000,0,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]],"columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 7, \"plan_version_id\" = 3, \"period_no\" = 1, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = '{{uuid4}}', \"amount\" = 1250, \"status\" = 'unpaid', \"reason\" = 'subscription_upgrade', \"retry_count\" = 0, \"retry_at\" = 0, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 8) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1796479086"},{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"},{"kind":"timestamp","value":"2026-11-05 13:58:06.908076+00:00"}],"rows":[[8,7,3,1,1793887086,1796479086,"08ed88a6-670c-4b69-9a7c-6f0980efe664",1250,"unpaid","subscription_upgrade",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.908076Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d') FOR UPDATE","rows":[[22,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",{"float":5000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '{{uuid4}}')","bindings":[{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"}],"columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"update account_users set balance=balance + -1250 where user_uuid='ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '{{uuid4}}', 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', -1250, 23, 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d', '{{timestamp}}', '', '{{timestamp}}', 1250, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', 'balance', 3750, FALSE, -1250, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 5000, 8, {{unix}}, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"},{"kind":"timestamp","value":"2026-11-05 13:58:06.908303+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.900832+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:06.900832+00:00"},{"kind":"unix","value":"1793887086"}],"columns":["id","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id"],"rows":[[23,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0]]},
{"sql":"UPDATE \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" SET \"instance_id\" = 7, \"plan_version_id\" = 3, \"period_no\" = 1, \"start_at\" = {{unix}}, \"end_at\" = {{unix}}, \"event_id\" = '{{uuid4}}', \"amount\" = 1250, \"status\" = 'paid', \"reason\" = 'subscription_upgrade', \"retry_count\" = 0, \"retry_at\" = 0, \"updated_at\" = '{{timestamp}}', \"cost_amount\" = 0 WHERE (\"account_token_plan_instance_period\".\"id\" = 8) RETURNING *","bindings":[{"kind":"unix","value":"1793887086"},{"kind":"unix","value":"1796479086"},{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"},{"kind":"timestamp","value":"2026-11-05 13:58:06.909963+00:00"}],"rows":[[8,7,3,1,1793887086,1796479086,"08ed88a6-670c-4b69-9a7c-6f0980efe664",1250,"paid","subscription_upgrade",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.909963Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"bindings":[{"kind":"unix","value":"1793887086"},{"kind":"timestamp","value":"2026-11-05 13:58:06.910169+00:00"}],"rows":[[7,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",2,3,"reject",1793887086,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.910169Z"}]],"sql_ref":"updateAccountTokenPlanInstances_be54d22","columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"INSERT INTO \"account_token_plan_logs\" (\"id\", \"current_user\", \"action\", \"target\", \"data_prev\", \"data_next\", \"explain\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tester', 'token_plan_upgrade', 'instance: 6', 'pre period 7 with amount 1000 consumedRate 0.250000 unused fee 750, target version 3 with amount 2000, new period 8 with amount 1250', '{\"id\":0,\"event_uuid\":\"{{uuid4}}\",\"user_uuid\":\"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d\",\"value\":-1250,\"scene\":23,\"op_uid\":\"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d\",\"created_at\":\"{{timestamp}}\",\"customer_id\":\"\",\"event_date\":\"{{timestamp}}\",\"price\":1250,\"price_unit\":\"\",\"consumption\":0,\"value_type\":0,\"resource_id\":\"\",\"resource_name\":\"\",\"sku_id\":0,\"recorded_at\":\"{{timestamp}}\",\"sku_unit\":0,\"sku_unit_type\":\"\",\"sku_price_currency\":\"\",\"balance_type\":\"\",\"balance_value\":0,\"is_cancel\":false,\"event_value\":-1250,\"Present\":null,\"quota\":0,\"sub_bill_id\":0,\"discount\":0,\"regular_value\":0,\"prompt_token\":0,\"prompt_cached_token\":0,\"completion_token\":0,\"reasoning_token\":0,\"api_key\":\"\",\"token_id\":0,\"purpose\":\"\",\"purpose_desc\":\"\",\"data_type\":\"\",\"resolution\":\"\",\"duration\":0,\"voucher_no\":\"\",\"cost_amount\":0,\"cost_prompt_sku_id\":null,\"cost_completion_sku_id\":null,\"provider\":\"\",\"upstream_id\":0,\"request_model\":\"\",\"balance_value_prev\":0,\"token_plan_period_id\":8,\"recorded_at_unix\":{{unix}},\"discount_no\":\"\",\"namespace_discount\":0}', 'DeductAccountFee: paid for period_no 1, period 8 of instance 7', DEFAULT, DEFAULT) RETURNING *","bindings":[{"kind":"uuid4","value":"08ed88a6-670c-4b69-9a7c-6f0980efe664"},{"kind":"timestamp","value":"2026-11-05T21:58:06.908303+08:00"},{"kind":"timestamp","value":"2026-11-05T21:58:06.900832+08:00"},{"kind":"timestamp","value":"2026-11-05T21:58:06.900832+08:00"},{"kind":"unix","value":"1793887086"}],"columns":["id","current_user","action","target","data_prev","data_next","explain","created_at","updated_at"],"rows":[[2,"tester","token_plan_upgrade","instance: 6","pre period 7 with amount 1000 consumedRate 0.250000 unused fee 750, target version 3 with amount 2000, new period 8 with amount 1250","{\"id\":0,\"event_uuid\":\"08ed88a6-670c-4b69-9a7c-6f0980efe664\",\"user_uuid\":\"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d\",\"value\":-1250,\"scene\":23,\"op_uid\":\"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d\",\"created_at\":\"2026-11-05T21:58:06.908303+08:00\",\"customer_id\":\"\",\"event_date\":\"2026-11-05T21:58:06.900832+08:00\",\"price\":1250,\"price_unit\":\"\",\"consumption\":0,\"value_type\":0,\"resource_id\":\"\",\"resource_name\":\"\",\"sku_id\":0,\"recorded_at\":\"2026-11-05T21:58:06.900832+08:00\",\"sku_unit\":0,\"sku_unit_type\":\"\",\"sku_price_currency\":\"\",\"balance_type\":\"\",\"balance_value\":0,\"is_cancel\":false,\"event_value\":-1250,\"Present\":null,\"quota\":0,\"sub_bill_id\":0,\"discount\":0,\"regular_value\":0,\"prompt_token\":0,\"prompt_cached_token\":0,\"completion_token\":0,\"reasoning_token\":0,\"api_key\":\"\",\"token_id\":0,\"purpose\":\"\",\"purpose_desc\":\"\",\"data_type\":\"\",\"resolution\":\"\",\"duration\":0,\"voucher_no\":\"\",\"cost_amount\":0,\"cost_prompt_sku_id\":null,\"cost_completion_sku_id\":null,\"provider\":\"\",\"upstream_id\":0,\"request_model\":\"\",\"balance_value_prev\":0,\"token_plan_period_id\":8,\"recorded_at_unix\":1793887086}","DeductAccountFee: paid for period_no 1, period 8 of instance 7",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]]},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (ns_uuid = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d') AND (plan_id = 2) AND (status = 'active') ORDER BY \"id\" DESC","rows":[[7,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",2,3,"reject",1793887086,0,1,"active",null,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.910169Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (instance_id = 7) ORDER BY \"id\" DESC LIMIT 1","rows":[[8,7,3,1,1793887086,1796479086,"08ed88a6-670c-4b69-9a7c-6f0980efe664",1250,"paid","subscription_upgrade",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.909963Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 8) ORDER BY \"id\" ASC","rows":[[4,8,"new-model","",5000,0,0,0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"}]],"columns_ref":"accountTokenPlanPeriodModelQuotaFields_a6566ee"},
{"sql":"SELECT \"account_token_plan_period_key_quota\".\"id\", \"account_token_plan_period_key_quota\".\"period_id\", \"account_token_plan_period_key_quota\".\"token_id\", \"account_token_plan_period_key_quota\".\"model_id\", \"account_token_plan_period_key_quota\".\"task_type\", \"account_token_plan_period_key_quota\".\"quota_tokens\", \"account_token_plan_period_key_quota\".\"used_tokens\", \"account_token_plan_period_key_quota\".\"quota_request_count\", \"account_token_plan_period_key_quota\".\"used_request_count\", \"account_token_plan_period_key_quota\".\"remark\", \"account_token_plan_period_key_quota\".\"latest_used_at\", \"account_token_plan_period_key_quota\".\"created_at\", \"account_token_plan_period_key_quota\".\"updated_at\" FROM \"account_token_plan_period_key_quota\" WHERE (period_id = 8) ORDER BY \"id\" ASC","columns_ref":"accountTokenPlanPeriodKeyQuotaFields_f087f93"},
{"rows":[[3,"plan-upgrade-0c785adc-c56b-5831-89cd-58c82f89f423","Upgrade Plan",null,null,"",2000,"CNY",1,"month",9,"tester",null,null,{"text":"[{\"weight\": 0, \"model_id\": \"new-model\", \"task_type\": \"\", \"quota_tokens\": 5000, \"quota_request_count\": 0}]"},{"text":"[]"},{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},2,1]],"sql_ref":"selectAccountTokenPlanVersions_c2ec9ff","columns_ref":"accountTokenPlanVersionsFields_38740bd"},
{"tx":"commit"},
{"sql":"SELECT \"account_token_plan_instance\".\"id\", \"account_token_plan_instance\".\"ns_uuid\", \"account_token_plan_instance\".\"plan_id\", \"account_token_plan_instance\".\"first_plan_version_id\", \"account_token_plan_instance\".\"overage_policy\", \"account_token_plan_instance\".\"start_at\", \"account_token_plan_instance\".\"end_at\", \"account_token_plan_instance\".\"period_count\", \"account_token_plan_instance\".\"status\", \"account_token_plan_instance\".\"expired_at\", \"account_token_plan_instance\".\"created_by\", \"account_token_plan_instance\".\"created_at\", \"account_token_plan_instance\".\"updated_at\" FROM \"account_token_plan_instances\" AS \"account_token_plan_instance\" WHERE (id = 6)","rows":[[6,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",1,1,"pay_as_you_go",1793023086,0,1,"canceled",1793887086,"tester",{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.9063Z"}]],"columns_ref":"accountTokenPlanInstancesFields_e1b0ca1"},
{"sql":"SELECT \"account_token_plan_instance_period\".\"id\", \"account_token_plan_instance_period\".\"instance_id\", \"account_token_plan_instance_period\".\"plan_version_id\", \"account_token_plan_instance_period\".\"period_no\", \"account_token_plan_instance_period\".\"start_at\", \"account_token_plan_instance_period\".\"end_at\", \"account_token_plan_instance_period\".\"event_id\", \"account_token_plan_instance_period\".\"amount\", \"account_token_plan_instance_period\".\"status\", \"account_token_plan_instance_period\".\"reason\", \"account_token_plan_instance_period\".\"retry_count\", \"account_token_plan_instance_period\".\"retry_at\", \"account_token_plan_instance_period\".\"created_at\", \"account_token_plan_instance_period\".\"updated_at\", \"account_token_plan_instance_period\".\"cost_amount\" FROM \"account_token_plan_instance_periods\" AS \"account_token_plan_instance_period\" WHERE (id = 7)","rows":[[7,6,1,1,1793023086,1794751086,null,1000,"paid","subscription_create",0,0,{"time":"2026-11-05T13:58:06.899689Z"},{"time":"2026-11-05T13:58:06.899689Z"},{"float":0}]],"columns_ref":"accountTokenPlanInstancePeriodsFields_5e887e5"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d') AND (scene = 23) AND (token_plan_period_id = 8)","rows":[[23,{"text":"08ed88a6-670c-4b69-9a7c-6f0980efe664"},"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",{"float":-1250},23,"ns-upgrade-11cc5c85-cb7c-5558-9a63-06c40309830d",{"time":"2026-11-05T13:58:06.908303Z"},"","2026-11-05",{"float":1250},"",{"float":0},0,"","",0,{"time":"2026-11-05T13:58:06.900832Z"},0,"","","balance",{"float":3750},false,{"float":-1250},null,null,{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,{"float":5000},8,1793887086]],"columns_ref":"accountStatementsFields_8d5934b"}
]`,
		},
		"TestAccountTokenPlanStore_CreateRechecksClaimedName": {
			"default": `[
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"1794636000109520000"}],"sql_ref":"selectStatement_4bfe6ed"},
{"columns":["exists"],"rows":[[false]],"bindings":[{"kind":"unixnano","value":"1794636000109520000"}],"sql_ref":"selectAccountTokenPlans_2eaf589"},
{"rows":[[1,null,null,"",0,"CNY",1,"month",0,null,null,{"clock_offset_us":3035},{"clock_offset_us":3035},0,null]],"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'create-first', 'concurrent-create-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","bindings":[{"kind":"unixnano","value":"1794636000109520000"}],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"1794636000109520000"}],"sql_ref":"selectStatement_4bfe6ed"},
{"columns":["exists"],"rows":[[true]],"bindings":[{"kind":"unixnano","value":"1794636000109520000"}],"sql_ref":"selectAccountTokenPlans_2eaf589"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'concurrent-create-{{unixnano}}') AND \"account_token_plan\".\"deleted_at\" IS NULL","bindings":[{"kind":"unixnano","value":"1794636000109520000"}]}
]`,
		},
		"TestAccountTokenPlanStore_UpdateRechecksClaimedName": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:rename-src-{{unixnano}}-0', 0))","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'rename-src-{{unixnano}}-0') AND \"account_token_plan\".\"deleted_at\" IS NULL)","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"rows":[[2,null,null,"",0,"CNY",1,"month",0,null,null,{"clock_offset_us":3076},{"clock_offset_us":3076},0,null]],"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'cr-{{unixnano}}-0', 'rename-src-{{unixnano}}-0', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","bindings":[{"kind":"unixnano","value":"1794636000118507000"},{"kind":"unixnano","value":"1794636000118507000"}],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('account_token_plan_name:rename-src-{{unixnano}}-1', 0))","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'rename-src-{{unixnano}}-1') AND \"account_token_plan\".\"deleted_at\" IS NULL)","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"rows":[[3,null,null,"",0,"CNY",1,"month",0,null,null,{"clock_offset_us":3076},{"clock_offset_us":3076},0,null]],"sql":"INSERT INTO \"account_token_plans\" (\"id\", \"plan_code\", \"plan_name\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"created_by\", \"published_at\", \"disabled_at\", \"quotas\", \"ns_uuids\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\") VALUES (DEFAULT, 'cr-{{unixnano}}-1', 'rename-src-{{unixnano}}-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'tester', DEFAULT, DEFAULT, '[]', '[]', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"details\", \"subject_type\", \"price_amount\", \"currency\", \"billing_period\", \"period_unit\", \"status\", \"published_at\", \"disabled_at\", \"created_at\", \"updated_at\", \"latest_version_id\", \"deleted_at\"","bindings":[{"kind":"unixnano","value":"1794636000118507000"},{"kind":"unixnano","value":"1794636000118507000"}],"columns_ref":"accountTokenPlansFields_9af7306"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[2,"cr-1794636000118507000-0","rename-src-1794636000118507000-0",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"bytes":"W10="},{"bytes":"W10="},{"clock_offset_us":3076},{"clock_offset_us":3076},0,null]],"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (id = 2) AND \"account_token_plan\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"accountTokenPlansFields_9aa6900"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"1794636000118507000"}],"sql_ref":"selectStatement_472f507"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'concurrent-rename-{{unixnano}}') AND (id <> 2) AND \"account_token_plan\".\"deleted_at\" IS NULL)","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"rows":[[2,"cr-1794636000118507000-0","concurrent-rename-1794636000118507000",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"bytes":"W10="},{"bytes":"W10="},{"clock_offset_us":3076},{"time":"2026-11-14T06:00:00.127269Z"},0,null]],"sql":"UPDATE \"account_token_plans\" AS \"account_token_plan\" SET \"plan_code\" = 'cr-{{unixnano}}-0', \"plan_name\" = 'concurrent-rename-{{unixnano}}', \"description\" = NULL, \"details\" = NULL, \"subject_type\" = '', \"price_amount\" = 0, \"currency\" = 'CNY', \"billing_period\" = 1, \"period_unit\" = 'month', \"status\" = 0, \"created_by\" = 'tester', \"published_at\" = NULL, \"disabled_at\" = NULL, \"quotas\" = '[]', \"ns_uuids\" = '[]', \"updated_at\" = '{{timestamp}}', \"latest_version_id\" = 0, \"deleted_at\" = NULL WHERE \"account_token_plan\".\"deleted_at\" IS NULL AND (\"account_token_plan\".\"id\" = 2) RETURNING *","bindings":[{"kind":"unixnano","value":"1794636000118507000"},{"kind":"unixnano","value":"1794636000118507000"},{"kind":"timestamp","value":"2026-11-14 06:00:00.127269+00:00"}],"columns_ref":"accountTokenPlansFields_9aa6900"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"cr-1794636000118507000-1","rename-src-1794636000118507000-1",null,null,"",0,"CNY",1,"month",0,"tester",null,null,{"bytes":"W10="},{"bytes":"W10="},{"clock_offset_us":3076},{"clock_offset_us":3076},0,null]],"sql":"SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (id = 3) AND \"account_token_plan\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"accountTokenPlansFields_9aa6900"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"1794636000118507000"}],"sql_ref":"selectStatement_472f507"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"account_token_plan\".\"id\", \"account_token_plan\".\"plan_code\", \"account_token_plan\".\"plan_name\", \"account_token_plan\".\"description\", \"account_token_plan\".\"details\", \"account_token_plan\".\"subject_type\", \"account_token_plan\".\"price_amount\", \"account_token_plan\".\"currency\", \"account_token_plan\".\"billing_period\", \"account_token_plan\".\"period_unit\", \"account_token_plan\".\"status\", \"account_token_plan\".\"created_by\", \"account_token_plan\".\"published_at\", \"account_token_plan\".\"disabled_at\", \"account_token_plan\".\"quotas\", \"account_token_plan\".\"ns_uuids\", \"account_token_plan\".\"created_at\", \"account_token_plan\".\"updated_at\", \"account_token_plan\".\"latest_version_id\", \"account_token_plan\".\"deleted_at\" FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'concurrent-rename-{{unixnano}}') AND (id <> 3) AND \"account_token_plan\".\"deleted_at\" IS NULL)","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_token_plans\" AS \"account_token_plan\" WHERE (plan_name = 'concurrent-rename-{{unixnano}}') AND \"account_token_plan\".\"deleted_at\" IS NULL","bindings":[{"kind":"unixnano","value":"1794636000118507000"}]}
]`,
		},
	},
})
