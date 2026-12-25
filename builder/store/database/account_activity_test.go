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

// TestAccountActivityStore_GetByActID checks the store distinguishes a seeded
// activity from a missing one with isolated SQL expectations.
func TestAccountActivityStore_GetByActID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountActivity)
	store := database.NewAccountActivityStoreWithDB(db)
	ctx := context.Background()

	activity, err := store.GetByActID(ctx, types.InviterCredit.ID)
	require.NoError(t, err)
	require.NotNil(t, activity)
	require.Equal(t, types.InviterCredit.ID, activity.ActID)
	require.Equal(t, "inviter_credit", activity.ActCode)

	activity, err = store.GetByActID(ctx, 999999)
	require.NoError(t, err)
	require.Nil(t, activity)
}

func TestIsActivityGrantable(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	active := func() *database.AccountActivity {
		return &database.AccountActivity{ActID: types.InviterCredit.ID, Status: types.ActivityStatusActive}
	}

	t.Run("active without a window", func(t *testing.T) {
		require.NoError(t, database.IsActivityGrantable(active(), now))
	})

	t.Run("active inside the window", func(t *testing.T) {
		activity := active()
		activity.BeginAt = now.Add(-time.Hour)
		activity.EndAt = now.Add(time.Hour)
		require.NoError(t, database.IsActivityGrantable(activity, now))
	})

	t.Run("missing activity", func(t *testing.T) {
		err := database.IsActivityGrantable(nil, now)
		require.ErrorIs(t, err, database.ErrActivityNotGrantable)
		require.ErrorContains(t, err, "not found")
	})

	t.Run("inactive activity", func(t *testing.T) {
		activity := active()
		activity.Status = types.ActivityStatusExpired
		err := database.IsActivityGrantable(activity, now)
		require.ErrorIs(t, err, database.ErrActivityNotGrantable)
		require.ErrorContains(t, err, "expired")
	})

	t.Run("before the begin bound", func(t *testing.T) {
		activity := active()
		activity.BeginAt = now.Add(time.Hour)
		err := database.IsActivityGrantable(activity, now)
		require.ErrorIs(t, err, database.ErrActivityNotGrantable)
		require.ErrorContains(t, err, "begins at")
	})

	t.Run("after the end bound", func(t *testing.T) {
		activity := active()
		activity.EndAt = now.Add(-time.Hour)
		err := database.IsActivityGrantable(activity, now)
		require.ErrorIs(t, err, database.ErrActivityNotGrantable)
		require.ErrorContains(t, err, "ended at")
	})
}

// sqlFixturesAccountActivity shares the activity projection and decodes only the selected test.
var sqlFixturesAccountActivity = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountActivities_by_inviter": `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 1004)`,
		"selectAccountActivities_by_missing": `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 999999)`,
	},
	Columns: map[string][]string{
		"accountActivitiesFields": {"id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day"},
	},
	Tests: map[string]map[string]string{
		"TestAccountActivityStore_GetByActID": {
			"default": `[
{"sql_ref":"selectAccountActivities_by_inviter","columns_ref":"accountActivitiesFields","rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql_ref":"selectAccountActivities_by_missing","columns_ref":"accountActivitiesFields","rows":[]}
]`,
		},
	},
})
