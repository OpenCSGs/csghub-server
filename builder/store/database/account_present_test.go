package database_test

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountPresentStore_AddPresent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: "foo",
		Balance:  5,
	}).Exec(ctx)
	require.Nil(t, err)

	err = store.AddPresent(ctx, database.AccountPresent{
		UserUUID: "foo",
		Value:    123,
	}, database.AccountStatement{
		UserUUID: "foo",
		Value:    123,
	})
	require.Nil(t, err)

	present := &database.AccountPresent{}
	stat := &database.AccountStatement{}
	auser := &database.AccountUser{}

	err = db.Core.NewSelect().Model(present).Where("user_uuid=?", "foo").Scan(ctx)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(stat).Where("user_uuid=?", "foo").Scan(ctx)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(auser).Where("user_uuid=?", "foo").Scan(ctx)
	require.Nil(t, err)

	require.Equal(t, float64(123), present.Value)
	require.Equal(t, float64(123), stat.Value)
	require.Equal(t, float64(128), auser.Balance)
}

func TestAccountPresentStore_FindPresentByUserAndActivity(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()

	ps := []database.AccountPresent{
		{UserUUID: "foo", ActivityID: 1, Value: 1},
		{UserUUID: "foo", ActivityID: 2, Value: 2},
		{UserUUID: "bar", ActivityID: 1, Value: 3},
		{UserUUID: "foo", ActivityID: 3, Value: 4},
	}

	for _, p := range ps {
		_, err := db.Core.NewInsert().Model(&p).Exec(ctx)
		require.Nil(t, err)
	}

	store := database.NewAccountPresentStoreWithDB(db)
	p, err := store.FindPresentByUserAndActivity(ctx, "foo", 1, "")
	require.Nil(t, err)
	require.Equal(t, float64(1), p.Value)

}

func TestAccountPresentStore_ListExpiredPresentsByActivityID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	activityID := int64(1)

	// Create test presents with different statuses and expiration times
	now := time.Now()
	expiredTime := now.Add(-1 * time.Hour) // 1 hour ago
	futureTime := now.Add(1 * time.Hour)   // 1 hour from now

	presents := []database.AccountPresent{
		{
			EventUUID:       fixtureUUID(),
			UserUUID:        "user1",
			ActivityID:      activityID,
			Value:           100,
			OpUID:           "op1",
			OpDesc:          "test",
			ParticipantUUID: "participant1",
			ExpireAt:        expiredTime,
			Status:          types.AccountPresentStatusInit,
		},
		{
			EventUUID:       fixtureUUID(),
			UserUUID:        "user2",
			ActivityID:      activityID,
			Value:           200,
			OpUID:           "op2",
			OpDesc:          "test",
			ParticipantUUID: "participant2",
			ExpireAt:        expiredTime,
			Status:          types.AccountPresentStatusInit,
		},
		{
			EventUUID:       fixtureUUID(),
			UserUUID:        "user3",
			ActivityID:      activityID,
			Value:           300,
			OpUID:           "op3",
			OpDesc:          "test",
			ParticipantUUID: "participant3",
			ExpireAt:        futureTime, // Not expired
			Status:          types.AccountPresentStatusUsed,
		},
		{
			EventUUID:       fixtureUUID(),
			UserUUID:        "user4",
			ActivityID:      activityID,
			Value:           400,
			OpUID:           "op4",
			OpDesc:          "test",
			ParticipantUUID: "participant4",
			ExpireAt:        expiredTime,
			Status:          types.AccountPresentStatusInit, // Not used
		},
		{
			EventUUID:       fixtureUUID(),
			UserUUID:        "user5",
			ActivityID:      activityID,
			Value:           500,
			OpUID:           "op5",
			OpDesc:          "test",
			ParticipantUUID: "participant5",
			ExpireAt:        time.Time{}, // No expiration
			Status:          types.AccountPresentStatusUsed,
		},
	}

	// Insert test data
	for _, present := range presents {
		_, err := db.Core.NewInsert().Model(&present).Exec(ctx)
		require.Nil(t, err)
	}

	// Test: List expired presents by activity ID
	expiredPresents, err := store.ListExpiredPresentsByActivityID(ctx, activityID)
	require.Nil(t, err)
	require.Len(t, expiredPresents, 3) // Only 3 presents should be returned

	// Verify the returned presents are the expired and init ones
	userUUIDs := make(map[string]bool)
	for _, present := range expiredPresents {
		userUUIDs[present.UserUUID] = true
		require.Equal(t, activityID, present.ActivityID)
		require.Equal(t, types.AccountPresentStatusInit, present.Status)
		require.False(t, present.ExpireAt.IsZero())
		require.True(t, present.ExpireAt.Before(now))
	}
	require.True(t, userUUIDs["user1"])
	require.True(t, userUUIDs["user2"])
	require.True(t, userUUIDs["user4"])

	// Test: List expired presents for non-existent activity
	emptyPresents, err := store.ListExpiredPresentsByActivityID(ctx, 999)
	require.Nil(t, err)
	require.Len(t, emptyPresents, 0)
}

func TestAccountPresentStore_HasConsumptionActivity(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	userUUID := "test-user"
	startAt := time.Now().Add(-24 * time.Hour) // 24 hours ago

	// Create test account user
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: userUUID,
		Balance:  1000,
	}).Exec(ctx)
	require.Nil(t, err)

	// Test: No consumption activity initially
	hasActivity, err := store.HasConsumptionActivity(ctx, userUUID, startAt)
	require.Nil(t, err)
	require.False(t, hasActivity)

	// Create consumption statements
	statements := []database.AccountStatement{
		{
			EventUUID: fixtureUUID(),
			UserUUID:  userUUID,
			Value:     100,
			Scene:     types.ScenePayOrder,
			OpUID:     "op1",
		},
		{
			EventUUID: fixtureUUID(),
			UserUUID:  userUUID,
			Value:     200,
			Scene:     types.SceneModelInference,
			OpUID:     "op2",
		},
		{
			EventUUID: fixtureUUID(),
			UserUUID:  userUUID,
			Value:     50,
			Scene:     types.ScenePortalCharge, // Non-consumption scene
			OpUID:     "op3",
		},
	}

	// Insert statements
	for _, statement := range statements {
		_, err := db.Core.NewInsert().Model(&statement).Exec(ctx)
		require.Nil(t, err)
	}

	// Test: Has consumption activity after inserting consumption statements
	hasActivity, err = store.HasConsumptionActivity(ctx, userUUID, startAt)
	require.Nil(t, err)
	require.True(t, hasActivity)

	// Test: No consumption activity when looking at a time range before the statements
	oldStartAt := time.Now().Add(-48 * time.Hour) // 48 hours ago
	hasActivity, err = store.HasConsumptionActivity(ctx, userUUID, oldStartAt)
	require.Nil(t, err)
	require.True(t, hasActivity) // Still true because statements are within this range

	// Test: No consumption activity for different user
	hasActivity, err = store.HasConsumptionActivity(ctx, "different-user", startAt)
	require.Nil(t, err)
	require.False(t, hasActivity)
}

func TestAccountPresentStore_DeductPresent(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	userUUID := "test-user"
	eventUUID := phase4UUID()

	// Create test account user
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: userUUID,
		Balance:  1000,
	}).Exec(ctx)
	require.Nil(t, err)

	// Create test present
	present := database.AccountPresent{
		EventUUID:       eventUUID,
		UserUUID:        userUUID,
		ActivityID:      1,
		Value:           100,
		OpUID:           "op1",
		OpDesc:          "test present",
		ParticipantUUID: "participant1",
		Status:          types.AccountPresentStatusUsed,
	}
	_, err = db.Core.NewInsert().Model(&present).Exec(ctx)
	require.Nil(t, err)

	// Create corresponding statement
	statement := database.AccountStatement{
		EventUUID: eventUUID,
		UserUUID:  userUUID,
		Value:     100,
		Scene:     types.ScenePortalCharge,
		OpUID:     "op1",
		IsCancel:  false,
	}
	_, err = db.Core.NewInsert().Model(&statement).Exec(ctx)
	require.Nil(t, err)

	// Test: Deduct present successfully
	err = store.CancelPresent(ctx, eventUUID)
	require.Nil(t, err)

	// Verify present status is updated to canceled
	var updatedPresent database.AccountPresent
	err = db.Core.NewSelect().Model(&updatedPresent).Where("event_uuid = ?", eventUUID).Scan(ctx, &updatedPresent)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusCanceled, updatedPresent.Status)

	// Verify statement is marked as canceled
	var updatedStatement database.AccountStatement
	err = db.Core.NewSelect().Model(&updatedStatement).Where("event_uuid = ?", eventUUID).Scan(ctx, &updatedStatement)
	require.Nil(t, err)
	require.True(t, updatedStatement.IsCancel)

	// Verify user balance is reduced
	var updatedUser database.AccountUser
	err = db.Core.NewSelect().Model(&updatedUser).Where("user_uuid = ?", userUUID).Scan(ctx, &updatedUser)
	require.Nil(t, err)
	require.Equal(t, float64(900), updatedUser.Balance) // 1000 - 100

	// Test: Deduct non-existent present
	nonExistentUUID := phase4UUID()
	err = store.CancelPresent(ctx, nonExistentUUID)
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "get account present")
}

func TestAccountPresentStore_MarkPresentAsUsed(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	userUUID := "test-user"
	eventUUID := fixtureUUID()

	// Create test account user
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: userUUID,
		Balance:  1000,
	}).Exec(ctx)
	require.Nil(t, err)

	// Create test present with initial status
	present := database.AccountPresent{
		EventUUID:       eventUUID,
		UserUUID:        userUUID,
		ActivityID:      1,
		Value:           100,
		OpUID:           "op1",
		OpDesc:          "test present",
		ParticipantUUID: "participant1",
		Status:          types.AccountPresentStatusInit,
	}
	_, err = db.Core.NewInsert().Model(&present).Exec(ctx)
	require.Nil(t, err)

	// Test: Mark present as used successfully
	err = store.MarkPresentAsUsed(ctx, eventUUID)
	require.Nil(t, err)

	// Verify present status is updated to used
	var updatedPresent database.AccountPresent
	err = db.Core.NewSelect().Model(&updatedPresent).Where("event_uuid = ?", eventUUID).Scan(ctx, &updatedPresent)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusUsed, updatedPresent.Status)
	require.Equal(t, eventUUID, updatedPresent.EventUUID)
	require.Equal(t, userUUID, updatedPresent.UserUUID)
	require.Equal(t, float64(100), updatedPresent.Value)

	// Test: Mark non-existent present as used
	nonExistentUUID := fixtureUUID()
	err = store.MarkPresentAsUsed(ctx, nonExistentUUID)
	require.Nil(t, err) // The method doesn't check if the record exists, it just updates

	// Test: Mark present as used when it's already used (should still work)
	err = store.MarkPresentAsUsed(ctx, eventUUID)
	require.Nil(t, err)

	// Verify status remains used
	err = db.Core.NewSelect().Model(&updatedPresent).Where("event_uuid = ?", eventUUID).Scan(ctx, &updatedPresent)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusUsed, updatedPresent.Status)
}

func TestAccountPresentStore_MarkPresentAsUsed_MultiplePresents(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	userUUID := "test-user"
	eventUUID1 := fixtureUUID()
	eventUUID2 := fixtureUUID()

	// Create test account user
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: userUUID,
		Balance:  1000,
	}).Exec(ctx)
	require.Nil(t, err)

	// Create multiple test presents
	presents := []database.AccountPresent{
		{
			EventUUID:       eventUUID1,
			UserUUID:        userUUID,
			ActivityID:      1,
			Value:           100,
			OpUID:           "op1",
			OpDesc:          "test present 1",
			ParticipantUUID: "participant1",
			Status:          types.AccountPresentStatusInit,
		},
		{
			EventUUID:       eventUUID2,
			UserUUID:        userUUID,
			ActivityID:      2,
			Value:           200,
			OpUID:           "op2",
			OpDesc:          "test present 2",
			ParticipantUUID: "participant2",
			Status:          types.AccountPresentStatusInit,
		},
	}

	// Insert presents
	for _, present := range presents {
		_, err = db.Core.NewInsert().Model(&present).Exec(ctx)
		require.Nil(t, err)
	}

	// Test: Mark only the first present as used
	err = store.MarkPresentAsUsed(ctx, eventUUID1)
	require.Nil(t, err)

	// Verify only the first present is updated
	var updatedPresent1 database.AccountPresent
	err = db.Core.NewSelect().Model(&updatedPresent1).Where("event_uuid = ?", eventUUID1).Scan(ctx, &updatedPresent1)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusUsed, updatedPresent1.Status)

	var updatedPresent2 database.AccountPresent
	err = db.Core.NewSelect().Model(&updatedPresent2).Where("event_uuid = ?", eventUUID2).Scan(ctx, &updatedPresent2)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusInit, updatedPresent2.Status) // Should remain unchanged

	// Test: Mark the second present as used
	err = store.MarkPresentAsUsed(ctx, eventUUID2)
	require.Nil(t, err)

	// Verify both presents are now used
	err = db.Core.NewSelect().Model(&updatedPresent1).Where("event_uuid = ?", eventUUID1).Scan(ctx, &updatedPresent1)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusUsed, updatedPresent1.Status)

	err = db.Core.NewSelect().Model(&updatedPresent2).Where("event_uuid = ?", eventUUID2).Scan(ctx, &updatedPresent2)
	require.Nil(t, err)
	require.Equal(t, types.AccountPresentStatusUsed, updatedPresent2.Status)
}

func TestAccountPresentStore_ListAutoExpirePresents(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountPresentStoreWithDB(db)
	activityID := int64(1005)
	now := time.Date(2026, time.November, 4, 17, 18, 37, 150808000, time.UTC)
	grantedStart := now.Add(-45 * 24 * time.Hour)
	grantedEnd := now.Add(-35 * 24 * time.Hour) // exclusive
	validDays := 30

	seedPresent := func(userUUID string, actID int64, value float64, status types.AccountPresentStatus, expireAt, grantedAt time.Time) int64 {
		present := database.AccountPresent{
			EventUUID:  fixtureUUID(),
			UserUUID:   userUUID,
			ActivityID: actID,
			Value:      value,
			OpUID:      "op",
			OpDesc:     "test",
			Status:     status,
			ExpireAt:   expireAt,
		}
		present.CreatedAt = grantedAt
		_, err := db.Core.NewInsert().Model(&present).Exec(ctx)
		require.Nil(t, err)
		return present.ID
	}

	grantedLongAgo := now.Add(-40 * 24 * time.Hour)
	hitID := seedPresent("u-hit", activityID, 5000, types.AccountPresentStatusInit, time.Time{}, grantedLongAgo)
	seedPresent("u-hit", 1003, 9900, types.AccountPresentStatusInit, time.Time{}, grantedLongAgo) // other activity
	seedPresent("u-fresh", activityID, 5000, types.AccountPresentStatusInit, time.Time{}, now.Add(-24*time.Hour))
	seedPresent("u-too-old", activityID, 5000, types.AccountPresentStatusInit, time.Time{}, now.Add(-400*24*time.Hour))
	seedPresent("u-processed", activityID, 5000, types.AccountPresentStatusInit, now.Add(-24*time.Hour), grantedLongAgo) // expire_at already backfilled
	seedPresent("u-used", activityID, 5000, types.AccountPresentStatusUsed, time.Time{}, grantedLongAgo)

	presents, err := store.ListAutoExpirePresents(ctx, activityID, grantedStart, grantedEnd, validDays, 0, 0)
	require.Nil(t, err)
	require.Len(t, presents, 1)
	require.Equal(t, hitID, presents[0].ID)
	require.Equal(t, "u-hit", presents[0].UserUUID)
	require.Equal(t, activityID, presents[0].ActivityID)
	require.Equal(t, float64(5000), presents[0].Value)

	require.WithinDuration(t, grantedLongAgo, presents[0].CreatedAt, time.Second)
	require.Equal(t, time.Duration(validDays)*24*time.Hour, presents[0].ExpireAt.Sub(presents[0].CreatedAt))

	// presents of an activity without the per-user unique index are returned
	// row by row, without aggregation.
	firstID := seedPresent("u-multi", 7, 100, types.AccountPresentStatusInit, time.Time{}, grantedLongAgo)
	secondID := seedPresent("u-multi", 7, 200, types.AccountPresentStatusInit, time.Time{}, grantedLongAgo)
	multi, err := store.ListAutoExpirePresents(ctx, 7, grantedStart, grantedEnd, validDays, 0, 0)
	require.Nil(t, err)
	require.Len(t, multi, 2)
	require.Equal(t, firstID, multi[0].ID)
	require.Equal(t, secondID, multi[1].ID)
	require.Equal(t, float64(100), multi[0].Value)
	require.Equal(t, float64(200), multi[1].Value)

	// Keyset pagination advances strictly by ID without OFFSET.
	firstPage, err := store.ListAutoExpirePresents(ctx, 7, grantedStart, grantedEnd, validDays, 0, 1)
	require.Nil(t, err)
	require.Len(t, firstPage, 1)
	require.Equal(t, firstID, firstPage[0].ID)

	secondPage, err := store.ListAutoExpirePresents(ctx, 7, grantedStart, grantedEnd, validDays, firstPage[0].ID, 1)
	require.Nil(t, err)
	require.Len(t, secondPage, 1)
	require.Equal(t, secondID, secondPage[0].ID)

	lastPage, err := store.ListAutoExpirePresents(ctx, 7, grantedStart, grantedEnd, validDays, secondPage[0].ID, 1)
	require.Nil(t, err)
	require.Empty(t, lastPage)
}

// TestAccountPresentStore_DeductExpiredPresentBalance owns setup and SQL expectations for each selected scenario.
func TestAccountPresentStore_DeductExpiredPresentBalance(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountPresent.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

		ctx := context.TODO()

		store := database.NewAccountPresentStoreWithDB(db)
		const activityID = int64(1005)
		const presentValue = 5000.0
		expireAt := time.Now().Add(-24 * time.Hour)

		seedPresent := func(userUUID string, actID int64, status types.AccountPresentStatus) int64 {
			present := database.AccountPresent{
				EventUUID:  phase4UUID(),
				UserUUID:   userUUID,
				ActivityID: actID,
				Value:      presentValue,
				OpUID:      "op",
				OpDesc:     "test",
				Status:     status,
			}
			_, err := db.Core.NewInsert().Model(&present).Exec(ctx)
			require.Nil(t, err)
			return present.ID
		}

		newStatement := func(userUUID string) database.AccountStatement {
			return database.AccountStatement{
				EventUUID:  phase4UUID(),
				UserUUID:   userUUID,
				Scene:      types.SceneExpiredNewUserPresent,
				OpUID:      "system",
				EventDate:  time.Now().In(config.GetGlobalTimeZone()),
				RecordedAt: time.Now().UTC(),
			}
		}

		getBalance := func(userUUID string) float64 {
			var accountUser database.AccountUser
			err := db.Core.NewSelect().Model(&accountUser).Where("user_uuid = ?", userUUID).Scan(ctx)
			require.Nil(t, err)
			return accountUser.Balance
		}

		statementCount := func(userUUID string) int {
			count, err := db.Core.NewSelect().Model((*database.AccountStatement)(nil)).
				Where("user_uuid = ? AND scene = ?", userUUID, types.SceneExpiredNewUserPresent).Count(ctx)
			require.Nil(t, err)
			return count
		}

		assertExpireAtBackfilled := func(userUUID string, actID int64, backfilled bool) {
			var present database.AccountPresent
			err := db.Core.NewSelect().Model(&present).
				Where("user_uuid = ? AND activity_id = ?", userUUID, actID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, backfilled, !present.ExpireAt.IsZero())
			if backfilled {
				require.Equal(t, types.AccountPresentStatusCanceled, present.Status)
			}
		}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "balance above present value deducts the present value", Run: func() {
			userUUID := "deduct-partial"
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 8000}).Exec(ctx)
			require.Nil(t, err)
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)
			otherID := seedPresent(userUUID, 7, types.AccountPresentStatusInit) // other activity must stay untouched

			deducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, presentValue, deducted)
			require.Equal(t, float64(3000), getBalance(userUUID))
			require.Equal(t, 1, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
			assertExpireAtBackfilled(userUUID, 7, false)

			var untouchedPresent database.AccountPresent
			err = db.Core.NewSelect().Model(&untouchedPresent).Where("id = ?", otherID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.AccountPresentStatusInit, untouchedPresent.Status)

			var stmt database.AccountStatement
			err = db.Core.NewSelect().Model(&stmt).
				Where("user_uuid = ? AND scene = ?", userUUID, types.SceneExpiredNewUserPresent).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, -presentValue, stmt.Value)
			require.Equal(t, -presentValue, stmt.RegularValue)
			require.Equal(t, float64(8000), stmt.BalanceValuePrev)
			require.Equal(t, float64(3000), stmt.BalanceValue)
			require.Equal(t, types.ChargeBalance, stmt.BalanceType)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "balance below present value deducts the balance to zero", Run: func() {
			userUUID := "deduct-to-zero"
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 3000}).Exec(ctx)
			require.Nil(t, err)
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)

			deducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, float64(3000), deducted)
			require.Equal(t, float64(0), getBalance(userUUID))
			require.Equal(t, 1, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "zero balance user is skipped but marked processed", Run: func() {
			userUUID := "deduct-zero-balance"
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 0}).Exec(ctx)
			require.Nil(t, err)
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)

			deducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, float64(0), deducted)
			require.Equal(t, float64(0), getBalance(userUUID))
			require.Equal(t, 0, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "negative balance user is not deducted", Run: func() {
			userUUID := "deduct-negative-balance"
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: -100}).Exec(ctx)
			require.Nil(t, err)
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)

			deducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, float64(0), deducted)
			require.Equal(t, float64(-100), getBalance(userUUID))
			require.Equal(t, 0, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "missing account user only marks presents processed", Run: func() {
			userUUID := "deduct-missing-account"
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)

			deducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, float64(0), deducted)
			require.Equal(t, 0, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "already processed present is skipped without deduction", Run: func() {
			userUUID := "deduct-already-processed"
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 8000}).Exec(ctx)
			require.Nil(t, err)
			hitID := seedPresent(userUUID, activityID, types.AccountPresentStatusInit)

			firstDeducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.Nil(t, err)
			require.Equal(t, presentValue, firstDeducted)
			require.Equal(t, float64(3000), getBalance(userUUID))
			require.Equal(t, 1, statementCount(userUUID))

			secondDeducted, err := store.DeductExpiredPresentBalance(ctx, database.AutoExpirePresent{
				ID:         hitID,
				UserUUID:   userUUID,
				ActivityID: activityID,
				Value:      presentValue,
				ExpireAt:   expireAt,
			}, newStatement(userUUID))
			require.ErrorIs(t, err, database.ErrAutoExpirePresentAlreadyProcessed)
			require.Zero(t, secondDeducted)
			require.Equal(t, float64(3000), getBalance(userUUID))
			require.Equal(t, 1, statementCount(userUUID))
			assertExpireAtBackfilled(userUUID, activityID, true)
		}})
		return fixtureCases
	})
}

// newNewUserPresentGift accepts optional dependencies for deterministic SQL mock fixtures.
func newNewUserPresentGift(userUUID string, activityID int64, voucherValue float64, beginDate, endDate time.Time, options ...storeFixtureOptions) database.NewUserPresentGift {
	fixture := selectStoreFixtureOptions(options)
	eventUUID := fixture.uuid()
	return database.NewUserPresentGift{
		Present: database.AccountPresent{
			EventUUID:  eventUUID,
			UserUUID:   userUUID,
			ActivityID: activityID,
			Value:      voucherValue * 2,
			// the component records gift presents as already canceled so the
			// legacy auto-expire scan never deducts their value from balance
			Status:   types.AccountPresentStatusCanceled,
			ExpireAt: time.Now(),
			OpUID:    "op-user",
			OpDesc:   "new user registration gift",
		},
		Vouchers: []database.AccountVoucher{
			{
				TargetType:  database.UserNamespace,
				TargetUUID:  userUUID,
				TargetName:  "new-user",
				Total:       voucherValue,
				BeginDate:   beginDate,
				EndDate:     endDate,
				Status:      types.VoucherStatusActive,
				Notes:       "new user registration gift",
				IssueUUID:   "system",
				IssueName:   "system",
				VoucherType: types.VoucherTypeCompute,
				VoucherName: "compute gift",
				BatchNo:     eventUUID.String(),
			},
			{
				TargetType:  database.UserNamespace,
				TargetUUID:  userUUID,
				TargetName:  "new-user",
				Total:       voucherValue,
				BeginDate:   beginDate,
				EndDate:     endDate,
				Status:      types.VoucherStatusActive,
				Notes:       "new user registration gift",
				IssueUUID:   "system",
				IssueName:   "system",
				VoucherType: types.VoucherTypeToken,
				VoucherName: "token gift",
				BatchNo:     eventUUID.String(),
			},
		},
		PlanResourceID: database.CSGLiteMonthlyResourceID,
		License: &types.SubscriptionLicenseTemplate{
			Company: "new-user",
			Email:   "new-user@example.com",
			Product: types.LicenseProductCSGLite,
			Edition: "Enterprise",
			MaxUser: 1,
		},
	}
}

// seedNewUserPresentActivity inserts an active activity whose grant window
// contains now, so the new user present tests can request it. The per-type
// voucher values are the server-side amounts the store applies to each gifted
// voucher, and valid_duration_month bounds their validity window.
func seedNewUserPresentActivity(t *testing.T, ctx context.Context, db *database.DB, activityID int64) {
	t.Helper()
	now := time.Now()
	_, err := db.Core.NewInsert().Model(&database.AccountActivity{
		ActID:               activityID,
		ActCode:             fmt.Sprintf("test_activity_%d", activityID),
		ActName:             fmt.Sprintf("Test Activity %d", activityID),
		Status:              types.ActivityStatusActive,
		BeginAt:             now.Add(-time.Hour),
		EndAt:               now.Add(24 * time.Hour),
		VoucherValue:        100,
		VoucherTokenValue:   100,
		VoucherComputeValue: 100,
		ValidDurationMonth:  1,
		// csglite_month is the only source of the gifted subscription length,
		// so the fixture must configure it for the grant to include one.
		CsgliteMonth: 1,
	}).Exec(ctx)
	require.NoError(t, err)
}

// TestAccountPresentStore_SendNewUserPresent checks the complete grant and voucher window across virtual midnight.
func TestAccountPresentStore_SendNewUserPresent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Advance only this test's virtual clock; no wall-clock waiting is involved.
		time.Sleep(time.Until(time.Date(2026, time.November, 30, 23, 59, 59, 0, config.GetGlobalTimeZone())))
		db := tests.InitSQLMockDB(t, sqlFixturesAccountPresent)
		ctx := context.TODO()
		store := database.NewAccountPresentStoreWithDB(db)

		userUUID := "new-user-gift"
		activityID := int64(9101)
		seedNewUserPresentActivity(t, ctx, db, activityID)

		_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 77}).Exec(ctx)
		require.Nil(t, err)

		// the caller-provided amount and validity dates must be ignored: the
		// activity configuration is the only source of truth for the present and
		// voucher amounts, and for the voucher validity window
		callerBeginDate := time.Date(2020, 1, 1, 8, 0, 0, 0, time.UTC)
		callerEndDate := callerBeginDate.AddDate(0, 1, 0)

		// the store derives the voucher window from the grant time and the
		// activity's valid_duration_month (one month in seedNewUserPresentActivity)
		now := time.Now()
		wantBeginDate := database.NormalizeBeginDate(now)
		wantEndDate := database.NormalizeEndDate(now.AddDate(0, 1, 0))

		awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 999, callerBeginDate, callerEndDate))
		require.Nil(t, err)
		require.True(t, awarded)
		// Assertions run after midnight while retaining the actual grant day.
		time.Sleep(2 * time.Second)
		require.False(t, database.NormalizeBeginDate(now).Equal(database.NormalizeBeginDate(time.Now())))

		var present database.AccountPresent
		require.Nil(t, db.Core.NewSelect().Model(&present).Where("user_uuid = ? and activity_id = ?", userUUID, activityID).Scan(ctx))
		require.Equal(t, float64(200), present.Value)
		require.Equal(t, types.AccountPresentStatusCanceled, present.Status)
		require.False(t, present.ExpireAt.IsZero())
		require.WithinDuration(t, time.Now(), present.ExpireAt, time.Minute)

		// the gift must not touch the account balance: it grants vouchers instead
		// of balance, so no account statement is written
		var account database.AccountUser
		require.Nil(t, db.Core.NewSelect().Model(&account).Where("user_uuid = ?", userUUID).Scan(ctx))
		require.Equal(t, float64(77), account.Balance)

		// the canceled/expired record stays out of the legacy auto-expire scan
		autoExpirePresents, err := store.ListAutoExpirePresents(ctx, activityID, now.Add(-2*time.Hour), now.AddDate(0, 2, 0), 0, 0, 100)
		require.Nil(t, err)
		require.Empty(t, autoExpirePresents)

		var vouchers []database.AccountVoucher
		require.Nil(t, db.Core.NewSelect().Model(&vouchers).Where("target_uuid = ?", userUUID).Order("id").Scan(ctx))
		require.Len(t, vouchers, 2)
		require.NotEmpty(t, vouchers[0].VoucherNo)
		require.NotEqual(t, vouchers[0].VoucherNo, vouchers[1].VoucherNo)
		require.Equal(t, types.VoucherTypeCompute, vouchers[0].VoucherType)
		require.Equal(t, types.VoucherTypeToken, vouchers[1].VoucherType)
		for _, voucher := range vouchers {
			require.Equal(t, float64(100), voucher.Total)
			require.Equal(t, types.VoucherStatusActive, voucher.Status)
			require.Equal(t, present.EventUUID.String(), voucher.BatchNo)
			require.WithinDuration(t, wantBeginDate, voucher.BeginDate, time.Minute)
			require.WithinDuration(t, wantEndDate, voucher.EndDate, time.Minute)
		}

		var sub database.AccountSubscription
		require.Nil(t, db.Core.NewSelect().Model(&sub).Where("user_uuid = ? and sku_type = ?", userUUID, types.SKUCSGLite).Scan(ctx))
		require.Equal(t, types.SubscriptionStatusActive, sub.Status)
		require.Equal(t, database.CSGLiteMonthlyResourceID, sub.ResourceID)
		require.NotZero(t, sub.PriceID)
		require.Zero(t, sub.NextPriceID)
		require.Empty(t, sub.NextResourceID)
		require.Zero(t, sub.AmountPaidTotal)
		require.Equal(t, int64(1), sub.AmountPaidCount)
		require.WithinDuration(t, time.Now(), sub.LastPeriodStart, time.Minute)
		require.WithinDuration(t, time.Now().AddDate(0, 1, 0), sub.LastPeriodEnd, 72*time.Hour)

		var bill database.AccountSubscriptionBill
		require.Nil(t, db.Core.NewSelect().Model(&bill).Where("sub_id = ?", sub.ID).Scan(ctx))
		require.Equal(t, sub.LastBillID, bill.ID)
		require.Equal(t, float64(0), bill.AmountPaid)
		require.Equal(t, types.BillingStatusPaid, bill.Status)
		require.Equal(t, types.BillingReasonSubscriptionCreate, bill.Reason)
		require.Equal(t, present.EventUUID.String(), bill.EventUUID)
		require.Equal(t, database.CSGLiteMonthlyResourceID, bill.ResourceID)
		require.WithinDuration(t, sub.LastPeriodEnd, bill.PeriodEnd, time.Second)

		// the gifted month issues the same CSGLite license a paid month does, so
		// the customer can download and activate it during the trial
		var license database.License
		licenseKey := fmt.Sprintf("subscription:%d:%d", types.SKUCSGLite, sub.ID)
		require.Nil(t, db.Core.NewSelect().Model(&license).Where("key = ?", licenseKey).Scan(ctx))
		require.Equal(t, userUUID, license.UserUUID)
		require.Equal(t, "new-user", license.Company)
		require.Equal(t, "new-user@example.com", license.Email)
		require.Equal(t, string(types.LicenseProductCSGLite), license.Product)
		require.Equal(t, "Enterprise", license.Edition)
		require.Equal(t, 1, license.MaxUser)
		require.Equal(t, "subscription", license.Issuer)
		require.WithinDuration(t, sub.LastPeriodStart, license.StartTime, time.Second)
		require.WithinDuration(t, sub.LastPeriodEnd, license.ExpireTime, time.Second)

		// a repeated send for the same user and activity is skipped untouched
		awarded, err = store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 100, callerBeginDate, callerEndDate))
		require.Nil(t, err)
		require.False(t, awarded)

		presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Equal(t, 1, presentCount)
		statementCount, err := db.Core.NewSelect().Model((*database.AccountStatement)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Zero(t, statementCount, "a gift grants vouchers, not balance, so it writes no statement")
		voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Equal(t, 2, voucherCount)
		subCount, err := db.Core.NewSelect().Model((*database.AccountSubscription)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Equal(t, 1, subCount)
		billCount, err := db.Core.NewSelect().Model((*database.AccountSubscriptionBill)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Equal(t, 1, billCount)
		licenseCount, err := db.Core.NewSelect().Model((*database.License)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
		require.Nil(t, err)
		require.Equal(t, 1, licenseCount)
		require.Equal(t, float64(77), account.Balance)
	})
}

// TestAccountPresentStore_SendNewUserPresentUsesActivityVoucherConfig proves the
// store fills every voucher from the activity's per-type value instead of using
// one shared amount: a zero compute value skips the compute voucher entirely
// while the token voucher carries the token value, the present total is the sum
// of the granted vouchers, and valid_duration_month bounds the window.
func TestAccountPresentStore_SendNewUserPresentUsesActivityVoucherConfig(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "new-user-gift-voucher-config"
	activityID := int64(9108)
	now := time.Now()
	_, err := db.Core.NewInsert().Model(&database.AccountActivity{
		ActID:               activityID,
		ActCode:             fmt.Sprintf("test_activity_%d", activityID),
		ActName:             fmt.Sprintf("Test Activity %d", activityID),
		Status:              types.ActivityStatusActive,
		BeginAt:             now.Add(-time.Hour),
		EndAt:               now.Add(24 * time.Hour),
		VoucherValue:        300,
		VoucherTokenValue:   300,
		VoucherComputeValue: 0,
		ValidDurationMonth:  2,
		CsgliteMonth:        1,
	}).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.NoError(t, err)

	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 999, now, now.AddDate(0, 1, 0)))
	require.NoError(t, err)
	require.True(t, awarded)

	var present database.AccountPresent
	require.NoError(t, db.Core.NewSelect().Model(&present).
		Where("user_uuid = ? and activity_id = ?", userUUID, activityID).
		Scan(ctx))
	require.Equal(t, float64(300), present.Value, "the present total is the sum of the granted vouchers")

	var vouchers []database.AccountVoucher
	require.NoError(t, db.Core.NewSelect().Model(&vouchers).
		Where("target_uuid = ?", userUUID).
		Order("id").
		Scan(ctx))
	require.Len(t, vouchers, 1, "the compute voucher carries a zero value and must be skipped")
	require.Equal(t, types.VoucherTypeToken, vouchers[0].VoucherType)
	require.Equal(t, float64(300), vouchers[0].Total)
	require.WithinDuration(t, database.NormalizeBeginDate(now), vouchers[0].BeginDate, time.Minute)
	require.WithinDuration(t, database.NormalizeEndDate(now.AddDate(0, 2, 0)), vouchers[0].EndDate, time.Minute)
}

// TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveVoucherValue
// proves the grant is refused when the activity has no per-type voucher value to
// hand out, even if the legacy voucher_value column is still positive.
func TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveVoucherValue(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "new-user-zero-voucher"
	activityID := int64(9106)
	now := time.Now()
	_, err := db.Core.NewInsert().Model(&database.AccountActivity{
		ActID:               activityID,
		ActCode:             fmt.Sprintf("test_activity_%d", activityID),
		ActName:             fmt.Sprintf("Test Activity %d", activityID),
		Status:              types.ActivityStatusActive,
		BeginAt:             now.Add(-time.Hour),
		EndAt:               now.Add(24 * time.Hour),
		VoucherValue:        100,
		VoucherTokenValue:   0,
		VoucherComputeValue: 0,
		ValidDurationMonth:  1,
	}).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.NoError(t, err)

	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
	require.ErrorIs(t, err, database.ErrActivityNotGrantable)
	require.False(t, awarded)

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, voucherCount)
}

// TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveValidDuration
// proves the grant is refused when the activity does not configure a positive
// validity window, instead of granting vouchers that expire the same day.
func TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveValidDuration(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "new-user-zero-valid-duration"
	activityID := int64(9109)
	now := time.Now()
	_, err := db.Core.NewInsert().Model(&database.AccountActivity{
		ActID:               activityID,
		ActCode:             fmt.Sprintf("test_activity_%d", activityID),
		ActName:             fmt.Sprintf("Test Activity %d", activityID),
		Status:              types.ActivityStatusActive,
		BeginAt:             now.Add(-time.Hour),
		EndAt:               now.Add(24 * time.Hour),
		VoucherValue:        100,
		VoucherTokenValue:   100,
		VoucherComputeValue: 100,
		ValidDurationMonth:  0,
	}).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.NoError(t, err)

	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
	require.ErrorIs(t, err, database.ErrActivityNotGrantable)
	require.False(t, awarded)

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, voucherCount)
}

func TestAccountPresentStore_SendNewUserPresentMissingAccount(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "missing-account-user"
	now := time.Now()
	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, 9102, 100, now, now.AddDate(0, 1, 0)))
	require.Error(t, err)
	require.False(t, awarded)

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, voucherCount)
}

// TestAccountPresentStore_SendNewUserPresentIsIdempotent checks business outcomes and ordered SQL calls with mocks.
func TestAccountPresentStore_SendNewUserPresentIsIdempotent(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	ctx := context.Background()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := fixtureUUID().String()
	activityID := int64(9103)
	seedNewUserPresentActivity(t, ctx, db, activityID)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 5}).Exec(ctx)
	require.NoError(t, err)

	for i := 0; i < 2; i++ {
		now := time.Now()
		awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
		require.NoError(t, err)
		require.Equal(t, i == 0, awarded)
	}

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, voucherCount)
	subCount, err := db.Core.NewSelect().Model((*database.AccountSubscription)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, subCount)
}

func TestAccountPresentStore_SendNewUserPresentSkipsInactiveSubscription(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "gift-with-inactive-sub"
	seedNewUserPresentActivity(t, ctx, db, 9105)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.Nil(t, err)

	// an already ended CSGLite subscription still occupies the unique
	// (user_uuid, sku_type) row, so the gift must skip it instead of failing
	inactiveSub := database.AccountSubscription{
		UserUUID:        userUUID,
		SkuType:         types.SKUCSGLite,
		PriceID:         1,
		ResourceID:      database.CSGLiteMonthlyResourceID,
		Status:          types.SubscriptionStatusExpired,
		ActionUser:      userUUID,
		StartAt:         time.Now().AddDate(0, -2, 0),
		LastBillID:      987655,
		LastPeriodStart: time.Now().AddDate(0, -2, 0),
		LastPeriodEnd:   time.Now().AddDate(0, -1, 0),
		AmountPaidTotal: 3900,
		AmountPaidCount: 1,
	}
	_, err = db.Core.NewInsert().Model(&inactiveSub).Exec(ctx)
	require.Nil(t, err)

	now := time.Now()
	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, 9105, 100, now, now.AddDate(0, 1, 0)))
	require.Nil(t, err)
	require.True(t, awarded, "the present and vouchers are granted even when the subscription part is skipped")

	subCount, err := db.Core.NewSelect().Model((*database.AccountSubscription)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, subCount)
	var sub database.AccountSubscription
	require.Nil(t, db.Core.NewSelect().Model(&sub).Where("user_uuid = ?", userUUID).Scan(ctx))
	require.Equal(t, inactiveSub.ID, sub.ID)
	require.Equal(t, types.SubscriptionStatusExpired, sub.Status)
	require.Equal(t, int64(987655), sub.LastBillID)

	billCount, err := db.Core.NewSelect().Model((*database.AccountSubscriptionBill)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, billCount)

	// no gifted subscription means no gifted license either; a paid license
	// must not be shadowed
	licenseCount, err := db.Core.NewSelect().Model((*database.License)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, licenseCount)

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 2, voucherCount)
}

func TestAccountPresentStore_SendNewUserPresentKeepsLiveSubscription(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "gift-with-live-sub"
	seedNewUserPresentActivity(t, ctx, db, 9104)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.Nil(t, err)

	// a live paid CSGLite subscription that the gift must not shadow
	liveSub := database.AccountSubscription{
		UserUUID:        userUUID,
		SkuType:         types.SKUCSGLite,
		PriceID:         1,
		ResourceID:      database.CSGLiteMonthlyResourceID,
		Status:          types.SubscriptionStatusActive,
		ActionUser:      userUUID,
		StartAt:         time.Now(),
		LastBillID:      987654,
		LastPeriodStart: time.Now(),
		LastPeriodEnd:   time.Now().AddDate(0, 1, 0),
		AmountPaidTotal: 3900,
		AmountPaidCount: 1,
	}
	_, err = db.Core.NewInsert().Model(&liveSub).Exec(ctx)
	require.Nil(t, err)

	now := time.Now()
	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, 9104, 100, now, now.AddDate(0, 1, 0)))
	require.Nil(t, err)
	require.True(t, awarded, "the present and vouchers are granted even without a new subscription")

	subCount, err := db.Core.NewSelect().Model((*database.AccountSubscription)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, subCount)
	var sub database.AccountSubscription
	require.Nil(t, db.Core.NewSelect().Model(&sub).Where("user_uuid = ?", userUUID).Scan(ctx))
	require.Equal(t, liveSub.ID, sub.ID)
	require.Equal(t, float64(3900), sub.AmountPaidTotal)

	billCount, err := db.Core.NewSelect().Model((*database.AccountSubscriptionBill)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, billCount)

	// no gifted subscription means no gifted license either; a paid license
	// must not be shadowed
	licenseCount, err := db.Core.NewSelect().Model((*database.License)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, licenseCount)

	presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, presentCount)
	voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
	require.Nil(t, err)
	require.Equal(t, 2, voucherCount)
}

// TestAccountPresentStore_SendNewUserPresentActivityWindow owns setup and SQL expectations for each selected scenario.
func TestAccountPresentStore_SendNewUserPresentActivityWindow(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountPresent.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
		db := newFixtureStoreDB(t, sqlFixturesAccountPresent)

		ctx := context.TODO()
		store := database.NewAccountPresentStoreWithDB(db)
		now := time.Now()

		insertActivity := func(actID int64, status types.ActivityStatus, beginAt, endAt time.Time) {
			_, err := db.Core.NewInsert().Model(&database.AccountActivity{
				ActID:               actID,
				ActCode:             fmt.Sprintf("window_activity_%d", actID),
				ActName:             fmt.Sprintf("Window Activity %d", actID),
				Status:              status,
				BeginAt:             beginAt,
				EndAt:               endAt,
				VoucherValue:        100,
				VoucherTokenValue:   100,
				VoucherComputeValue: 100,
				ValidDurationMonth:  1,
				// the grant only includes the CSGLite month when the activity
				// configures it, so every window case is configured with one
				CsgliteMonth: 1,
			}).Exec(ctx)
			require.NoError(t, err)
		}
		insertUser := func(userUUID string) {
			_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
			require.NoError(t, err)
		}

		cases := []struct {
			name    string
			actID   int64
			status  types.ActivityStatus
			beginAt time.Time
			endAt   time.Time
			wantErr bool
		}{
			{"missing activity", 9200, types.ActivityStatusActive, now.Add(-time.Hour), now.Add(time.Hour), true},
			{"inactive activity", 9201, types.ActivityStatusExpired, now.Add(-time.Hour), now.Add(time.Hour), true},
			{"zero begin time is an open lower bound", 9202, types.ActivityStatusActive, time.Time{}, now.Add(time.Hour), false},
			{"begin time in the future", 9203, types.ActivityStatusActive, now.Add(time.Hour), now.Add(2 * time.Hour), true},
			{"zero end time is an open upper bound", 9204, types.ActivityStatusActive, now.Add(-time.Hour), time.Time{}, false},
			{"ended activity", 9205, types.ActivityStatusActive, now.Add(-2 * time.Hour), now.Add(-time.Hour), true},
			{"inside the window", 9206, types.ActivityStatusActive, now.Add(-time.Hour), now.Add(time.Hour), false},
		}

		for _, tc := range cases {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				if tc.actID != 9200 {
					insertActivity(tc.actID, tc.status, tc.beginAt, tc.endAt)
				}
				userUUID := fixtureUUID().String()
				insertUser(userUUID)

				awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, tc.actID, 100, now, now.AddDate(0, 1, 0), fixtureOptions))
				if tc.wantErr {
					require.ErrorIs(t, err, database.ErrActivityNotGrantable)
					require.False(t, awarded)
				} else {
					require.NoError(t, err)
					require.True(t, awarded)
				}

				presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).Where("user_uuid = ?", userUUID).Count(ctx)
				require.NoError(t, err)
				voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).Where("target_uuid = ?", userUUID).Count(ctx)
				require.NoError(t, err)
				if tc.wantErr {
					require.Zero(t, presentCount)
					require.Zero(t, voucherCount)
					return
				}
				require.Equal(t, 1, presentCount)
				require.Equal(t, 2, voucherCount)
			}})
		}

		return fixtureCases
	})
}

// TestAccountPresentStore_SendNewUserPresentUsesSubscriptionGuard checks business outcomes and ordered SQL calls with mocks.
func TestAccountPresentStore_SendNewUserPresentUsesSubscriptionGuard(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := fixtureUUID().String()
	activityID := int64(9107)
	seedNewUserPresentActivity(t, ctx, db, activityID)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.NoError(t, err)

	now := time.Now()
	awarded, err := store.SendNewUserPresent(ctx, newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
	require.NoError(t, err)
	require.True(t, awarded)
	// The subscription guard must reuse the same (user, sku) identity.
	subs := []database.AccountSubscription{}
	require.NoError(t, db.Core.NewSelect().Model(&subs).
		Where("user_uuid = ?", userUUID).
		Where("sku_type = ?", types.SKUCSGLite).
		Scan(ctx))
	require.Len(t, subs, 1)
}

func TestAccountPresentStore_ListPresentsActivityParticipantFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	_, err := db.Core.NewInsert().Model(&database.AccountUser{UserUUID: "foo", Balance: 0}).Exec(ctx)
	require.NoError(t, err)
	for _, p := range []database.AccountPresent{
		{UserUUID: "foo", ActivityID: 1004, ParticipantUUID: "invitee-1", Value: 1},
		{UserUUID: "foo", ActivityID: 1004, ParticipantUUID: "invitee-2", Value: 1},
		{UserUUID: "foo", ActivityID: 1001, ParticipantUUID: "invitee-1", Value: 1},
	} {
		_, err := db.Core.NewInsert().Model(&p).Exec(ctx)
		require.NoError(t, err)
	}

	presents, total, err := store.ListPresents(ctx, database.PresentFilter{
		UserUUID: "foo", ActivityID: 1004, ParticipantUUID: "invitee-1",
	})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, presents, 1)
	require.Equal(t, "invitee-1", presents[0].ParticipantUUID)
}

// sqlFixturesAccountPresent shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountPresent = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"updateAccountPresents_91df7ee":          `UPDATE "account_presents" AS "account_present" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 12 AND status = 0 AND expire_at IS NULL)`,
		"selectAccountUsers_f70f144":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'deduct-already-processed')`,
		"selectAccountStatements_b401886":        `SELECT count(*) FROM "account_statements" AS "account_statement" WHERE (user_uuid = 'deduct-already-processed' AND scene = 98)`,
		"insertAccountUsers_0a92e16":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'test-user', 1000, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectAccountPresents_28d077e":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (event_uuid = 'dfdb9476-f582-52c3-a149-5be14c9911a9')`,
		"selectAccountVouchers_b0b20c6":          `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" ORDER BY "id" DESC LIMIT 1`,
		"selectAccountStatements_12660fe":        `SELECT count(*) FROM "account_statements" AS "account_statement" WHERE (user_uuid = 'test-user') AND (created_at >= '{{timestamp}}') AND (scene in (2, 4, 10, 11, 12, 14, 15, 20, 22))`,
		"updateAccountPresents_95e1c58":          `UPDATE "account_presents" AS "account_present" SET status = 1 WHERE (event_uuid = 'a60bde3d-6d08-5528-bac4-3cfb469e6702')`,
		"selectAccountPresents_e154093":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (event_uuid = 'a60bde3d-6d08-5528-bac4-3cfb469e6702')`,
		"selectAccountPresents_37decb6":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (event_uuid = '7871add7-b5c1-5de3-aeae-458a5ae3de51')`,
		"selectAccountPresents_312ca64":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (event_uuid = '05bf5725-8cde-584f-9c39-b419aaec1325')`,
		"selectAccountActivities_df3ca31":        `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 9200)`,
		"selectAccountActivities_aa2c3cf":        `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 9201)`,
		"selectAccountPrices_1a7e74e":            `SELECT "account_price"."id", "account_price"."sku_type", "account_price"."sku_price", "account_price"."sku_unit", "account_price"."sku_desc", "account_price"."resource_id", "account_price"."sku_unit_type", "account_price"."sku_price_currency", "account_price"."sku_kind", "account_price"."quota", "account_price"."sku_price_id", "account_price"."discount", "account_price"."use_limit_price", "account_price"."resolution", "account_price"."sku_status", "account_price"."sku_cached_price", "account_price"."time_rule_id", "account_price"."created_at", "account_price"."updated_at" FROM "account_prices" AS "account_price" WHERE (sku_type = 4) AND (sku_kind = 2) AND (resource_id = 'csglite_sub_bymonth') AND (sku_unit_type = 'month') AND (sku_status = 1) AND (sku_price > 0) AND (sku_unit > 0) ORDER BY "created_at" desc LIMIT 1`,
		"selectAccountSubscriptionBills_2d9600d": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 4)`,
		"selectLicenses_a6bf3e6":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:8') AND "license"."deleted_at" IS NULL FOR UPDATE`,
		"selectAccountSubscriptionBills_6377a96": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 5)`,
		"insertAccountActivities_17f927e":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9200, 'test_activity_mixed_-1000', 'Mixed Sign Activity', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 3000, DEFAULT, -1000, 3000, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "csglite_month", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_102eff7":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-mixed--1000', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_789ebec":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-mixed--1000', 0))`,
		"selectAccountUsers_987a759":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-mixed--1000') FOR UPDATE`,
		"selectAccountPresents_3f477bc":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-mixed--1000' and activity_id = 9200) LIMIT 1`,
		"selectAccountPresents_dc78042":          `SELECT count(*) FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-mixed--1000')`,
		"selectAccountVouchers_cfd3fea":          `SELECT count(*) FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-mixed--1000')`,
		"selectAccountStatements_08522ac":        `SELECT count(*) FROM "account_statements" AS "account_statement" WHERE (user_uuid = 'new-user-mixed--1000')`,
		"insertAccountActivities_d85458e":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9201, 'test_activity_token_only', 'Token Only Activity', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 3000, DEFAULT, 3000, DEFAULT, 1, 1, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "voucher_compute_value", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_41f934a":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-token-only', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_bcd5352":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-token-only', 0))`,
		"selectAccountUsers_5a9879e":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-token-only') FOR UPDATE`,
		"selectAccountPresents_5af56e1":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-token-only' and activity_id = 9201) LIMIT 1`,
		"insertAccountPresents_83fe135":          `INSERT INTO "account_presents" ("id", "event_uuid", "user_uuid", "activity_id", "value", "op_uid", "op_desc", "participant_uuid", "expire_at", "status", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'new-user-token-only', 9201, 3000, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectAccountSubscriptions_00d2d6f":     `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'new-user-token-only') AND (sku_type = 4) LIMIT 1`,
		"insertAccountSubscriptionBills_79f6bd8": `INSERT INTO "account_subscription_bills" ("id", "sub_id", "event_uuid", "user_uuid", "amount_paid", "status", "reason", "period_start", "period_end", "price_id", "resource_id", "explain", "sku_type", "discount", "created_at", "updated_at") VALUES (DEFAULT, 0, '{{uuid4}}', 'new-user-token-only', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertAccountSubscriptions_766452e":     `INSERT INTO "account_subscriptions" ("id", "user_uuid", "sku_type", "price_id", "resource_id", "status", "action_user", "start_at", "end_at", "last_bill_id", "last_period_start", "last_period_end", "amount_paid_total", "amount_paid_count", "next_price_id", "next_resource_id", "created_at", "updated_at") VALUES (DEFAULT, 'new-user-token-only', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 10, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "end_at", "next_price_id", "next_resource_id", "created_at", "updated_at"`,
		"updateAccountSubscriptionBills_6c0cdb3": `UPDATE "account_subscription_bills" AS "account_subscription_bill" SET "sub_id" = 8, "event_uuid" = '{{uuid4}}', "user_uuid" = 'new-user-token-only', "amount_paid" = 0, "status" = 'paid', "reason" = 'subscription_create', "period_start" = '{{timestamp}}', "period_end" = '{{timestamp}}', "price_id" = 1, "resource_id" = 'csglite_sub_bymonth', "explain" = 'new user registration gift', "sku_type" = 4, "discount" = 1, "updated_at" = '{{timestamp}}' WHERE ("account_subscription_bill"."id" = 10)`,
		"selectAccountSubscriptionBills_89e79d8": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 10)`,
		"insertLicenses_0b09fe5":                 `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'subscription:4:8', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-token-only', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "remark", "deleted_at", "created_at", "updated_at"`,
		"insertAccountVouchers_4cc8674":          `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'new-user-token-only', 'new-user', 3000, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING "id", "used", "created_at", "updated_at"`,
		"selectAccountPresents_5afc3fa":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-token-only' and activity_id = 9201)`,
		"selectAccountVouchers_0e45326":          `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-token-only')`,
		"insertAccountActivities_8f699fb":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9101, 'test_activity_9101', 'Test Activity 9101', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_296a7e2":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-gift', 77, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_c343135":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-gift', 0))`,
		"selectAccountUsers_f54b0af":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-gift') FOR UPDATE`,
		"selectAccountPresents_d01ea1b":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-gift' and activity_id = 9101) LIMIT 1`,
		"selectAccountActivities_a74452f":        `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 9101)`,
		"insertAccountPresents_11ef86b":          `INSERT INTO "account_presents" ("id", "event_uuid", "user_uuid", "activity_id", "value", "op_uid", "op_desc", "participant_uuid", "expire_at", "status", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'new-user-gift', 9101, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectAccountSubscriptions_7d986d3":     `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'new-user-gift') AND (sku_type = 4) LIMIT 1`,
		"insertAccountSubscriptionBills_51548b0": `INSERT INTO "account_subscription_bills" ("id", "sub_id", "event_uuid", "user_uuid", "amount_paid", "status", "reason", "period_start", "period_end", "price_id", "resource_id", "explain", "sku_type", "discount", "created_at", "updated_at") VALUES (DEFAULT, 0, '{{uuid4}}', 'new-user-gift', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertAccountSubscriptions_efd00de":     `INSERT INTO "account_subscriptions" ("id", "user_uuid", "sku_type", "price_id", "resource_id", "status", "action_user", "start_at", "end_at", "last_bill_id", "last_period_start", "last_period_end", "amount_paid_total", "amount_paid_count", "next_price_id", "next_resource_id", "created_at", "updated_at") VALUES (DEFAULT, 'new-user-gift', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 8, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "end_at", "next_price_id", "next_resource_id", "created_at", "updated_at"`,
		"updateAccountSubscriptionBills_f546526": `UPDATE "account_subscription_bills" AS "account_subscription_bill" SET "sub_id" = 6, "event_uuid" = '{{uuid4}}', "user_uuid" = 'new-user-gift', "amount_paid" = 0, "status" = 'paid', "reason" = 'subscription_create', "period_start" = '{{timestamp}}', "period_end" = '{{timestamp}}', "price_id" = 1, "resource_id" = 'csglite_sub_bymonth', "explain" = 'new user registration gift', "sku_type" = 4, "discount" = 1, "updated_at" = '{{timestamp}}' WHERE ("account_subscription_bill"."id" = 8)`,
		"selectAccountSubscriptionBills_3a03839": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 8)`,
		"selectLicenses_b40185f":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:6') AND "license"."deleted_at" IS NULL FOR UPDATE`,
		"insertLicenses_5c70bf9":                 `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'subscription:4:6', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-gift', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "remark", "deleted_at", "created_at", "updated_at"`,
		"insertAccountVouchers_dbaceff":          `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'new-user-gift', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '{{uuid4}}') RETURNING "id", "used", "created_at", "updated_at"`,
		"insertAccountVouchers_0108d06":          `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'VC-2026-000002', 'user', 'new-user-gift', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING "id", "used", "created_at", "updated_at"`,
		"selectAccountPresents_ef03aac":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-gift' and activity_id = 9101)`,
		"selectAccountUsers_f597c6f":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-gift')`,
		"selectStatement_19d88a1":                `SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 9101) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '{{timestamp}}') AND (created_at < '{{timestamp}}') AND (created_at <= '{{timestamp}}') ORDER BY "id" LIMIT 100`,
		"selectAccountVouchers_5629a4d":          `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-gift') ORDER BY "id"`,
		"selectAccountSubscriptions_1212708":     `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'new-user-gift' and sku_type = 4)`,
		"selectAccountSubscriptionBills_068a7c3": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (sub_id = 6)`,
		"selectLicenses_1f5835d":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:6') AND "license"."deleted_at" IS NULL`,
		"selectAccountPresents_0ddc242":          `SELECT count(*) FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-gift')`,
		"selectAccountStatements_a7eb013":        `SELECT count(*) FROM "account_statements" AS "account_statement" WHERE (user_uuid = 'new-user-gift')`,
		"selectAccountVouchers_f637845":          `SELECT count(*) FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-gift')`,
		"selectAccountSubscriptions_815fc28":     `SELECT count(*) FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'new-user-gift')`,
		"selectAccountSubscriptionBills_88f100c": `SELECT count(*) FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (user_uuid = 'new-user-gift')`,
		"selectLicenses_c34ca3d":                 `SELECT count(*) FROM "licenses" AS "license" WHERE (user_uuid = 'new-user-gift') AND "license"."deleted_at" IS NULL`,
		"selectAccountSubscriptionBills_7a2be4c": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 3)`,
		"selectLicenses_518b639":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:2') AND "license"."deleted_at" IS NULL FOR UPDATE`,
		"insertAccountActivities_60d7b3e":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9200, 'test_activity_mixed_3000', 'Mixed Sign Activity', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 3000, DEFAULT, 3000, -1000, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "csglite_month", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_968bc7c":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-mixed-3000', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_2bbc5a8":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-mixed-3000', 0))`,
		"selectAccountUsers_7a57b12":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-mixed-3000') FOR UPDATE`,
		"selectAccountPresents_6a1e030":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-mixed-3000' and activity_id = 9200) LIMIT 1`,
		"selectAccountPresents_8b29fc0":          `SELECT count(*) FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-mixed-3000')`,
		"selectAccountVouchers_e597334":          `SELECT count(*) FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-mixed-3000')`,
		"selectAccountStatements_a2732ba":        `SELECT count(*) FROM "account_statements" AS "account_statement" WHERE (user_uuid = 'new-user-mixed-3000')`,
		"insertAccountActivities_3001b00":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9108, 'test_activity_9108', 'Test Activity 9108', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 300, DEFAULT, 300, DEFAULT, 2, 1, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "voucher_compute_value", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_5d7b5a5":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-gift-voucher-config', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_b7e7c2c":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-gift-voucher-config', 0))`,
		"selectAccountUsers_599bedb":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-gift-voucher-config') FOR UPDATE`,
		"selectAccountPresents_467178c":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-gift-voucher-config' and activity_id = 9108) LIMIT 1`,
		"selectAccountActivities_b5d6995":        `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 9108)`,
		"insertAccountPresents_656530c":          `INSERT INTO "account_presents" ("id", "event_uuid", "user_uuid", "activity_id", "value", "op_uid", "op_desc", "participant_uuid", "expire_at", "status", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'new-user-gift-voucher-config', 9108, 300, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectAccountSubscriptions_5bb824f":     `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'new-user-gift-voucher-config') AND (sku_type = 4) LIMIT 1`,
		"insertAccountSubscriptionBills_d524140": `INSERT INTO "account_subscription_bills" ("id", "sub_id", "event_uuid", "user_uuid", "amount_paid", "status", "reason", "period_start", "period_end", "price_id", "resource_id", "explain", "sku_type", "discount", "created_at", "updated_at") VALUES (DEFAULT, 0, '{{uuid4}}', 'new-user-gift-voucher-config', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertAccountSubscriptions_497c657":     `INSERT INTO "account_subscriptions" ("id", "user_uuid", "sku_type", "price_id", "resource_id", "status", "action_user", "start_at", "end_at", "last_bill_id", "last_period_start", "last_period_end", "amount_paid_total", "amount_paid_count", "next_price_id", "next_resource_id", "created_at", "updated_at") VALUES (DEFAULT, 'new-user-gift-voucher-config', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 9, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "end_at", "next_price_id", "next_resource_id", "created_at", "updated_at"`,
		"updateAccountSubscriptionBills_ddebee1": `UPDATE "account_subscription_bills" AS "account_subscription_bill" SET "sub_id" = 7, "event_uuid" = '{{uuid4}}', "user_uuid" = 'new-user-gift-voucher-config', "amount_paid" = 0, "status" = 'paid', "reason" = 'subscription_create', "period_start" = '{{timestamp}}', "period_end" = '{{timestamp}}', "price_id" = 1, "resource_id" = 'csglite_sub_bymonth', "explain" = 'new user registration gift', "sku_type" = 4, "discount" = 1, "updated_at" = '{{timestamp}}' WHERE ("account_subscription_bill"."id" = 9)`,
		"selectAccountSubscriptionBills_83b59cd": `SELECT "account_subscription_bill"."id", "account_subscription_bill"."sub_id", "account_subscription_bill"."event_uuid", "account_subscription_bill"."user_uuid", "account_subscription_bill"."amount_paid", "account_subscription_bill"."status", "account_subscription_bill"."reason", "account_subscription_bill"."period_start", "account_subscription_bill"."period_end", "account_subscription_bill"."price_id", "account_subscription_bill"."resource_id", "account_subscription_bill"."explain", "account_subscription_bill"."sku_type", "account_subscription_bill"."discount", "account_subscription_bill"."created_at", "account_subscription_bill"."updated_at" FROM "account_subscription_bills" AS "account_subscription_bill" WHERE (id = 9)`,
		"selectLicenses_ea6493c":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:7') AND "license"."deleted_at" IS NULL FOR UPDATE`,
		"insertLicenses_825b3fe":                 `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'subscription:4:7', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-gift-voucher-config', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "remark", "deleted_at", "created_at", "updated_at"`,
		"insertAccountVouchers_3a01cf1":          `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'new-user-gift-voucher-config', 'new-user', 300, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING "id", "used", "created_at", "updated_at"`,
		"selectAccountPresents_5fe34c6":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-gift-voucher-config' and activity_id = 9108)`,
		"selectAccountVouchers_4ec89fd":          `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-gift-voucher-config') ORDER BY "id"`,
		"selectLicenses_e842602":                 `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = 'subscription:4:3') AND "license"."deleted_at" IS NULL FOR UPDATE`,
		"insertAccountActivities_431a0eb":        `INSERT INTO "account_activities" ("id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day") VALUES (DEFAULT, 9109, 'test_activity_9109', 'Test Activity 9109', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "valid_duration", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day"`,
		"insertAccountUsers_c843283":             `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'new-user-zero-valid-duration', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectStatement_03fce21":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-zero-valid-duration', 0))`,
		"selectAccountUsers_a7e3bd0":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'new-user-zero-valid-duration') FOR UPDATE`,
		"selectAccountPresents_1e1dfbc":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-zero-valid-duration' and activity_id = 9109) LIMIT 1`,
		"selectAccountActivities_7619ff9":        `SELECT "account_activity"."id", "account_activity"."act_id", "account_activity"."act_code", "account_activity"."act_name", "account_activity"."status", "account_activity"."begin_at", "account_activity"."end_at", "account_activity"."description", "account_activity"."voucher_value", "account_activity"."valid_duration", "account_activity"."voucher_token_value", "account_activity"."voucher_compute_value", "account_activity"."valid_duration_month", "account_activity"."csglite_month", "account_activity"."max_rewards_count_per_user", "account_activity"."reward_release_day" FROM "account_activities" AS "account_activity" WHERE (act_id = 9109)`,
		"selectAccountPresents_288cff1":          `SELECT count(*) FROM "account_presents" AS "account_present" WHERE (user_uuid = 'new-user-zero-valid-duration')`,
		"selectAccountVouchers_36e2ada":          `SELECT count(*) FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'new-user-zero-valid-duration')`,
		"selectStatement_742a567":                `SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:709877b4-bb45-5015-afec-c8dff68ea5e2', 0))`,
		"selectAccountUsers_e8445a1":             `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2') FOR UPDATE`,
		"selectAccountPresents_add5de3":          `SELECT "account_present"."id", "account_present"."event_uuid", "account_present"."user_uuid", "account_present"."activity_id", "account_present"."value", "account_present"."op_uid", "account_present"."op_desc", "account_present"."participant_uuid", "account_present"."expire_at", "account_present"."status", "account_present"."created_at", "account_present"."updated_at" FROM "account_presents" AS "account_present" WHERE (user_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2' and activity_id = 9103) LIMIT 1`,
	},
	Columns: map[string][]string{
		"accountUsersFields_15bec48":             {"id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountPresentsFields_4bc7f46":          {"id", "expire_at", "status", "created_at", "updated_at"},
		"accountUsersFields_20bcd5c":             {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountPresentsFields_496857d":          {"id", "event_uuid", "user_uuid", "activity_id", "value", "op_uid", "op_desc", "participant_uuid", "expire_at", "status", "created_at", "updated_at"},
		"accountStatementsFields_8d5934b":        {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_5339485":        {"id", "created_at", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_c0ace00":        {"id", "created_at", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountSubscriptionsFields_14ac16d":     {"id", "end_at", "next_price_id", "next_resource_id", "created_at", "updated_at"},
		"accountActivitiesFields_d81965d":        {"id", "act_id", "act_code", "act_name", "status", "begin_at", "end_at", "description", "voucher_value", "valid_duration", "voucher_token_value", "voucher_compute_value", "valid_duration_month", "csglite_month", "max_rewards_count_per_user", "reward_release_day"},
		"accountSubscriptionsFields_7dcb678":     {"id", "user_uuid", "sku_type", "price_id", "resource_id", "status", "action_user", "start_at", "end_at", "last_bill_id", "last_period_start", "last_period_end", "amount_paid_total", "amount_paid_count", "next_price_id", "next_resource_id", "created_at", "updated_at"},
		"accountVouchersFields_694defa":          {"id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no"},
		"statementFields_41497ce":                {"id", "user_uuid", "activity_id", "value", "created_at"},
		"accountPricesFields_a3a9d9b":            {"id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "created_at", "updated_at"},
		"accountSubscriptionBillsFields_d2d8e72": {"id", "sub_id", "event_uuid", "user_uuid", "amount_paid", "status", "reason", "period_start", "period_end", "price_id", "resource_id", "explain", "sku_type", "discount", "created_at", "updated_at"},
		"licensesFields_c216326":                 {"id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at"},
		"licensesFields_c0f6485":                 {"id", "version", "status", "extra", "remark", "deleted_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountPresentStore_AddPresent": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'foo', 5, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[7,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 0, 123, '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[4,null,0,{"time":"2026-11-04T17:38:09.178197Z"},{"time":"2026-11-04T17:38:09.178197Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 123, 0, DEFAULT, DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","created_at","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[7,null,{"time":"2026-11-04T17:38:09.178197Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'foo') FOR UPDATE NOWAIT","rows":[[7,"foo",{"float":5},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"update account_users set balance=balance + 123 where user_uuid='foo'","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid='foo')","rows":[[4,{"text":"00000000-0000-0000-0000-000000000000"},"foo",0,{"float":123},"","","",null,0,{"time":"2026-11-04T17:38:09.178197Z"},{"time":"2026-11-04T17:38:09.178197Z"}]],"columns_ref":"accountPresentsFields_496857d"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid='foo')","rows":[[7,{"text":"00000000-0000-0000-0000-000000000000"},"foo",{"float":123},0,null,{"time":"2026-11-04T17:38:09.178197Z"},"","0001-01-01",{"float":0},"",{"float":0},0,"","",0,{"time":"0001-01-01T00:00:00Z"},0,"","","",{"float":0},false,{"float":0},null,null,{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid='foo')","rows":[[7,"foo",{"float":128},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/balance_above_present_value_deducts_the_present_value": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'deduct-partial', 8000, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[9,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fdcad8d0-da27-5a9e-99c7-361e49962a33', 'deduct-partial', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[6,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '52f46275-1b40-57d7-82ef-c83c19bfd4a5', 'deduct-partial', 7, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[7,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 6 AND status = 0 AND expire_at IS NULL)","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-partial') FOR UPDATE","rows":[[9,"deduct-partial",{"float":8000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'ceefa1ff-288c-53c5-b1d2-7b210bfd8b72', 'deduct-partial', -5000, 98, 'system', DEFAULT, '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', 'balance', 3000, FALSE, 0, DEFAULT, DEFAULT, 0, -5000, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 8000, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[9,{"time":"2026-11-04T17:38:09.244659Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_5339485"},
{"sql":"update account_users set balance=balance - 5000 where user_uuid='deduct-partial'","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-partial')","rows":[[9,"deduct-partial",{"float":3000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-partial' AND scene = 98)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-partial' AND activity_id = 1005)","rows":[[6,{"text":"fdcad8d0-da27-5a9e-99c7-361e49962a33"},"deduct-partial",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-partial' AND activity_id = 7)","rows":[[7,{"text":"52f46275-1b40-57d7-82ef-c83c19bfd4a5"},"deduct-partial",7,{"float":5000},"op","test","",null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (id = 7)","rows":[[7,{"text":"52f46275-1b40-57d7-82ef-c83c19bfd4a5"},"deduct-partial",7,{"float":5000},"op","test","",null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-partial' AND scene = 98)","rows":[[9,{"text":"ceefa1ff-288c-53c5-b1d2-7b210bfd8b72"},"deduct-partial",{"float":-5000},98,"system",{"time":"2026-11-04T17:38:09.244659Z"},"","2026-11-04",{"float":0},"",{"float":0},0,"","",0,{"time":"2026-11-04T17:38:09.246952Z"},0,"","","balance",{"float":3000},false,{"float":0},null,null,{"float":0},{"float":-5000},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,{"float":8000},null,null]],"columns_ref":"accountStatementsFields_8d5934b"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/balance_below_present_value_deducts_the_balance_to_zero": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'deduct-to-zero', 3000, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[10,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd8772159-5e71-571f-a680-4f53fcf457bf', 'deduct-to-zero', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[8,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 8 AND status = 0 AND expire_at IS NULL)","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-to-zero') FOR UPDATE","rows":[[10,"deduct-to-zero",{"float":3000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '44b6a96e-56bd-5acc-9880-8eb3a45ed74b', 'deduct-to-zero', -3000, 98, 'system', DEFAULT, '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', 'balance', 0, FALSE, 0, DEFAULT, DEFAULT, 0, -3000, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 3000, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[10,{"time":"2026-11-04T17:38:09.244659Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_5339485"},
{"sql":"update account_users set balance=balance - 3000 where user_uuid='deduct-to-zero'","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-to-zero')","rows":[[10,"deduct-to-zero",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-to-zero' AND scene = 98)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-to-zero' AND activity_id = 1005)","rows":[[8,{"text":"d8772159-5e71-571f-a680-4f53fcf457bf"},"deduct-to-zero",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/zero_balance_user_is_skipped_but_marked_processed": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'deduct-zero-balance', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[11,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd363998d-9c28-57bf-8bec-f0d75fe52de2', 'deduct-zero-balance', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[9,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 9 AND status = 0 AND expire_at IS NULL)","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-zero-balance') FOR UPDATE","rows":[[11,"deduct-zero-balance",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"commit"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-zero-balance')","rows":[[11,"deduct-zero-balance",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-zero-balance' AND scene = 98)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-zero-balance' AND activity_id = 1005)","rows":[[9,{"text":"d363998d-9c28-57bf-8bec-f0d75fe52de2"},"deduct-zero-balance",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/negative_balance_user_is_not_deducted": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'deduct-negative-balance', -100, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[12,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b1194b9f-3cab-5724-9048-62aee97a896f', 'deduct-negative-balance', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[10,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 10 AND status = 0 AND expire_at IS NULL)","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-negative-balance') FOR UPDATE","rows":[[12,"deduct-negative-balance",{"float":-100},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"commit"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-negative-balance')","rows":[[12,"deduct-negative-balance",{"float":-100},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-negative-balance' AND scene = 98)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-negative-balance' AND activity_id = 1005)","rows":[[10,{"text":"b1194b9f-3cab-5724-9048-62aee97a896f"},"deduct-negative-balance",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/missing_account_user_only_marks_presents_processed": {
			"default": `[
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '123e911f-4133-5e2e-8df2-7a729a5fc5ef', 'deduct-missing-account', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[11,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2, expire_at = '{{timestamp}}' WHERE (id = 11 AND status = 0 AND expire_at IS NULL)","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-missing-account') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'deduct-missing-account' AND scene = 98)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-missing-account' AND activity_id = 1005)","rows":[[11,{"text":"123e911f-4133-5e2e-8df2-7a729a5fc5ef"},"deduct-missing-account",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_DeductExpiredPresentBalance/already_processed_present_is_skipped_without_deduction": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'deduct-already-processed', 8000, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[13,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'e0a8f0c4-e49d-5286-a5b3-65e0a520cbc3', 'deduct-already-processed', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[12,null,0,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateAccountPresents_91df7ee"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'deduct-already-processed') FOR UPDATE","rows":[[13,"deduct-already-processed",{"float":8000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'c4939b52-cfe0-5db1-9b7a-4f9d0b271604', 'deduct-already-processed', -5000, 98, 'system', DEFAULT, '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', '', 'balance', 3000, FALSE, 0, DEFAULT, DEFAULT, 0, -5000, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 8000, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[11,{"time":"2026-11-04T17:38:09.244659Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_5339485"},
{"sql":"update account_users set balance=balance - 5000 where user_uuid='deduct-already-processed'","affected":1},
{"tx":"commit"},
{"rows":[[13,"deduct-already-processed",{"float":3000},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f70f144","columns_ref":"accountUsersFields_20bcd5c"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountStatements_b401886"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPresents_91df7ee"},
{"tx":"rollback"},
{"rows":[[13,"deduct-already-processed",{"float":3000},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f70f144","columns_ref":"accountUsersFields_20bcd5c"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountStatements_b401886"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'deduct-already-processed' AND activity_id = 1005)","rows":[[12,{"text":"e0a8f0c4-e49d-5286-a5b3-65e0a520cbc3"},"deduct-already-processed",1005,{"float":5000},"op","test","",{"time":"2026-11-03T17:38:09.245534Z"},2,{"time":"2026-11-04T17:38:09.244659Z"},{"time":"2026-11-04T17:38:09.244659Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_DeductPresent": {
			"default": `[
{"rows":[[8,{"float":0},null,null]],"sql_ref":"insertAccountUsers_0a92e16","columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'dfdb9476-f582-52c3-a149-5be14c9911a9', 'test-user', 1, 100, 'op1', 'test present', 'participant1', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"created_at\", \"updated_at\"","columns":["id","expire_at","created_at","updated_at"],"rows":[[5,null,{"time":"2026-11-04T17:38:09.212847Z"},{"time":"2026-11-04T17:38:09.212847Z"}]]},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'dfdb9476-f582-52c3-a149-5be14c9911a9', 'test-user', 100, 1, 'op1', DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[8,{"time":"2026-11-04T17:38:09.212847Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_c0ace00"},
{"tx":"begin"},
{"rows":[[5,{"text":"dfdb9476-f582-52c3-a149-5be14c9911a9"},"test-user",1,{"float":100},"op1","test present","participant1",null,1,{"time":"2026-11-04T17:38:09.212847Z"},{"time":"2026-11-04T17:38:09.212847Z"}]],"sql_ref":"selectAccountPresents_28d077e","columns_ref":"accountPresentsFields_496857d"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 2 WHERE (event_uuid = 'dfdb9476-f582-52c3-a149-5be14c9911a9')","affected":1},
{"sql":"UPDATE \"account_statements\" AS \"account_statement\" SET is_cancel = TRUE WHERE (event_uuid = 'dfdb9476-f582-52c3-a149-5be14c9911a9')","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'test-user') FOR UPDATE NOWAIT","rows":[[8,"test-user",{"float":1000},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"update account_users set balance=balance - 100 where user_uuid='test-user'","affected":1},
{"tx":"commit"},
{"rows":[[5,{"text":"dfdb9476-f582-52c3-a149-5be14c9911a9"},"test-user",1,{"float":100},"op1","test present","participant1",null,2,{"time":"2026-11-04T17:38:09.212847Z"},{"time":"2026-11-04T17:38:09.212847Z"}]],"sql_ref":"selectAccountPresents_28d077e","columns_ref":"accountPresentsFields_496857d"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'dfdb9476-f582-52c3-a149-5be14c9911a9')","rows":[[8,{"text":"dfdb9476-f582-52c3-a149-5be14c9911a9"},"test-user",{"float":100},1,"op1",{"time":"2026-11-04T17:38:09.212847Z"},"","0001-01-01",{"float":0},"",{"float":0},0,"","",0,{"time":"0001-01-01T00:00:00Z"},0,"","","",{"float":0},true,{"float":0},null,null,{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'test-user')","rows":[[8,"test-user",{"float":900},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"begin"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (event_uuid = 'f996fc8e-7fdd-5d4a-a187-8615ac3b439a')","columns_ref":"accountPresentsFields_496857d"},
{"tx":"rollback"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentKeepsLiveSubscription": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[17,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9104, 'test_activity_9104', 'Test Activity 9104', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.700054+00:00"},{"kind":"timestamp","value":"2026-11-14 15:40:23.700054+00:00"}]},
{"rows":[[13,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'gift-with-live-sub', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"rows":[[7,null,null,null,{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'gift-with-live-sub', 4, 1, 'csglite_sub_bymonth', 'active', 'gift-with-live-sub', '{{timestamp}}', DEFAULT, 987654, '{{timestamp}}', '{{timestamp}}', 3900, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.709844+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.709844+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23.709844+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:gift-with-live-sub', 0))"},
{"rows":[[13,"gift-with-live-sub",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'gift-with-live-sub') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'gift-with-live-sub' and activity_id = 9104) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[17,9104,"test_activity_9104","Test Activity 9104","active",{"time":"2026-11-13T14:40:23.700054Z"},{"time":"2026-11-14T15:40:23.700054Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9104)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[7,{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'gift-with-live-sub', 9104, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"397b41b4-f90b-4af0-8527-6b73300fa523"},{"kind":"timestamp","value":"2026-11-13 15:40:23.710864+00:00"}]},
{"rows":[[7,"gift-with-live-sub",4,1,"csglite_sub_bymonth","active","gift-with-live-sub",{"time":"2026-11-13T15:40:23.709844Z"},null,987654,{"time":"2026-11-13T15:40:23.709844Z"},{"time":"2026-12-13T15:40:23.709844Z"},{"float":3900},1,null,null,{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-live-sub') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[13,{"float":0},{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'gift-with-live-sub', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"},{"kind":"uuid4","value":"397b41b4-f90b-4af0-8527-6b73300fa523"}]},
{"rows":[[13,"VC-2026-000001","user","gift-with-live-sub","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-15287},{"clock_offset_us":-15287},"compute","compute gift","397b41b4-f90b-4af0-8527-6b73300fa523"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[14,{"float":0},{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', 'gift-with-live-sub', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"},{"kind":"uuid4","value":"397b41b4-f90b-4af0-8527-6b73300fa523"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-live-sub')"},
{"rows":[[7,"gift-with-live-sub",4,1,"csglite_sub_bymonth","active","gift-with-live-sub",{"time":"2026-11-13T15:40:23.709844Z"},null,987654,{"time":"2026-11-13T15:40:23.709844Z"},{"time":"2026-12-13T15:40:23.709844Z"},{"float":3900},1,null,null,{"clock_offset_us":-15287},{"clock_offset_us":-15287}]],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-live-sub')","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (user_uuid = 'gift-with-live-sub')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (user_uuid = 'gift-with-live-sub') AND \"license\".\"deleted_at\" IS NULL"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'gift-with-live-sub')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'gift-with-live-sub')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentMissingAccount": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:missing-account-user', 0))","affected":1},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'missing-account-user') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"rollback"},
{"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'missing-account-user')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'missing-account-user')","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveVoucherValue": {
			"default": `[
{"columns":["id","description","valid_duration","voucher_token_value","voucher_compute_value","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[15,null,null,0,0,0,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9106, 'test_activity_9106', 'Test Activity 9106', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.628845+00:00"},{"kind":"timestamp","value":"2026-11-14 15:40:23.628845+00:00"}]},
{"rows":[[11,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'new-user-zero-voucher', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:new-user-zero-voucher', 0))"},
{"rows":[[11,"new-user-zero-voucher",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'new-user-zero-voucher') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'new-user-zero-voucher' and activity_id = 9106) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[15,9106,"test_activity_9106","Test Activity 9106","active",{"time":"2026-11-13T14:40:23.628845Z"},{"time":"2026-11-14T15:40:23.628845Z"},null,100,null,0,0,1,0,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9106)","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'new-user-zero-voucher')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'new-user-zero-voucher')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentSkipsInactiveSubscription": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[16,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9105, 'test_activity_9105', 'Test Activity 9105', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.653455+00:00"},{"kind":"timestamp","value":"2026-11-14 15:40:23.653455+00:00"}]},
{"rows":[[12,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'gift-with-inactive-sub', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"rows":[[6,null,null,null,{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'gift-with-inactive-sub', 4, 1, 'csglite_sub_bymonth', 'expired', 'gift-with-inactive-sub', '{{timestamp}}', DEFAULT, 987655, '{{timestamp}}', '{{timestamp}}', 3900, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-09-13 15:40:23.686384+00:00"},{"kind":"timestamp","value":"2026-09-13 15:40:23.686385+00:00"},{"kind":"timestamp","value":"2026-10-13 15:40:23.686385+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:gift-with-inactive-sub', 0))"},
{"rows":[[12,"gift-with-inactive-sub",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'gift-with-inactive-sub') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'gift-with-inactive-sub' and activity_id = 9105) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[16,9105,"test_activity_9105","Test Activity 9105","active",{"time":"2026-11-13T14:40:23.653455Z"},{"time":"2026-11-14T15:40:23.653455Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9105)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', 'gift-with-inactive-sub', 9105, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"fa0660fd-a661-44fe-b13a-be3f4f5b2e9c"},{"kind":"timestamp","value":"2026-11-13 15:40:23.686958+00:00"}]},
{"rows":[[6,"gift-with-inactive-sub",4,1,"csglite_sub_bymonth","expired","gift-with-inactive-sub",{"time":"2026-09-13T15:40:23.686384Z"},null,987655,{"time":"2026-09-13T15:40:23.686385Z"},{"time":"2026-10-13T15:40:23.686385Z"},{"float":3900},1,null,null,{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-inactive-sub') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[11,{"float":0},{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'gift-with-inactive-sub', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"},{"kind":"uuid4","value":"fa0660fd-a661-44fe-b13a-be3f4f5b2e9c"}]},
{"rows":[[11,"VC-2026-000001","user","gift-with-inactive-sub","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-23523},{"clock_offset_us":-23523},"compute","compute gift","fa0660fd-a661-44fe-b13a-be3f4f5b2e9c"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[12,{"float":0},{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', 'gift-with-inactive-sub', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"},{"kind":"uuid4","value":"fa0660fd-a661-44fe-b13a-be3f4f5b2e9c"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-inactive-sub')"},
{"rows":[[6,"gift-with-inactive-sub",4,1,"csglite_sub_bymonth","expired","gift-with-inactive-sub",{"time":"2026-09-13T15:40:23.686384Z"},null,987655,{"time":"2026-09-13T15:40:23.686385Z"},{"time":"2026-10-13T15:40:23.686385Z"},{"float":3900},1,null,null,{"clock_offset_us":-23523},{"clock_offset_us":-23523}]],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'gift-with-inactive-sub')","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (user_uuid = 'gift-with-inactive-sub')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (user_uuid = 'gift-with-inactive-sub') AND \"license\".\"deleted_at\" IS NULL"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'gift-with-inactive-sub')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'gift-with-inactive-sub')"}
]`,
		},
		"TestAccountPresentStore_FindPresentByUserAndActivity": {
			"default": `[
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 1, 1, '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[1,null,0,{"time":"2026-11-04T17:18:36.958215Z"},{"time":"2026-11-04T17:18:36.958215Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 2, 2, '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[2,null,0,{"time":"2026-11-04T17:18:36.958215Z"},{"time":"2026-11-04T17:18:36.958215Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'bar', 1, 3, '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[3,null,0,{"time":"2026-11-04T17:18:36.958215Z"},{"time":"2026-11-04T17:18:36.958215Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 3, 4, '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[4,null,0,{"time":"2026-11-04T17:18:36.958215Z"},{"time":"2026-11-04T17:18:36.958215Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'foo' and activity_id = 1) LIMIT 1","rows":[[1,{"text":"00000000-0000-0000-0000-000000000000"},"foo",1,{"float":1},"","","",null,0,{"time":"2026-11-04T17:18:36.958215Z"},{"time":"2026-11-04T17:18:36.958215Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_HasConsumptionActivity": {
			"default": `[
{"rows":[[1,{"float":0},null,null]],"sql_ref":"insertAccountUsers_0a92e16","columns_ref":"accountUsersFields_15bec48"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_12660fe"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'b0105f85-0ea8-59ff-8d51-2e820c07f6f8', 'test-user', 100, 2, 'op1', DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[1,{"time":"2026-11-04T17:18:37.030716Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_c0ace00"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '73e3a6e4-2eac-5a0d-86a9-2c599badcd8d', 'test-user', 200, 10, 'op2', DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[2,{"time":"2026-11-04T17:18:37.030716Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_c0ace00"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '1e541bea-9dc1-5f92-aadc-22e01ff90c80', 'test-user', 50, 1, 'op3', DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[3,{"time":"2026-11-04T17:18:37.030716Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_c0ace00"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountStatements_12660fe"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountStatements_12660fe"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'different-user') AND (created_at >= '{{timestamp}}') AND (scene in (2, 4, 10, 11, 12, 14, 15, 20, 22))","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountPresentStore_ListAutoExpirePresents": {
			"default": `[
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3b2a407c-1f27-5b52-8dd8-e167f76b0862', 'u-hit', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[13,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3fa66931-15a2-5c94-a0e8-b7cbd608472d', 'u-hit', 1003, 9900, 'op', 'test', '', DEFAULT, DEFAULT, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[14,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2d08c7da-938e-5971-b323-cba302a91101', 'u-fresh', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, '2026-11-03 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[15,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4522b659-cda4-5716-a91f-bfeae97a6b34', 'u-too-old', 1005, 5000, 'op', 'test', '', DEFAULT, DEFAULT, '2025-09-30 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[16,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '37496f9c-324a-52c5-afea-0de96dd6ead2', 'u-processed', 1005, 5000, 'op', 'test', '', '2026-11-03 17:18:37.150808+00:00', DEFAULT, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"status\", \"updated_at\"","columns":["id","status","updated_at"],"rows":[[17,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '85306ae5-f7d4-5002-ab7a-f5ec2778df17', 'u-used', 1005, 5000, 'op', 'test', '', DEFAULT, 1, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"updated_at\"","columns":["id","expire_at","updated_at"],"rows":[[18,null,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 1005) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '2026-09-20 17:18:37.150808+00:00') AND (created_at < '2026-09-30 17:18:37.150808+00:00') AND (created_at <= '{{timestamp}}') ORDER BY \"id\"","rows":[[13,"u-hit",1005,{"float":5000},{"time":"2026-09-25T17:18:37.150808Z"}]],"columns_ref":"statementFields_41497ce"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3c363e21-1680-551d-8bef-bf0a25ca627e', 'u-multi', 7, 100, 'op', 'test', '', DEFAULT, DEFAULT, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[19,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '06fe25ed-6944-5e2a-a951-86582fe9144a', 'u-multi', 7, 200, 'op', 'test', '', DEFAULT, DEFAULT, '2026-09-25 17:18:37.150808+00:00', DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"updated_at\"","columns":["id","expire_at","status","updated_at"],"rows":[[20,null,0,{"time":"2026-11-04T17:18:37.149962Z"}]]},
{"sql":"SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 7) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '2026-09-20 17:18:37.150808+00:00') AND (created_at < '2026-09-30 17:18:37.150808+00:00') AND (created_at <= '{{timestamp}}') ORDER BY \"id\"","columns_ref":"statementFields_41497ce","rows":[[19,"u-multi",7,{"float":100},{"time":"2026-09-25T17:18:37.150808Z"}],[20,"u-multi",7,{"float":200},{"time":"2026-09-25T17:18:37.150808Z"}]]},
{"sql":"SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 7) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '2026-09-20 17:18:37.150808+00:00') AND (created_at < '2026-09-30 17:18:37.150808+00:00') AND (created_at <= '{{timestamp}}') ORDER BY \"id\" LIMIT 1","rows":[[19,"u-multi",7,{"float":100},{"time":"2026-09-25T17:18:37.150808Z"}]],"columns_ref":"statementFields_41497ce"},
{"sql":"SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 7) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '2026-09-20 17:18:37.150808+00:00') AND (created_at < '2026-09-30 17:18:37.150808+00:00') AND (created_at <= '{{timestamp}}') AND (id > 19) ORDER BY \"id\" LIMIT 1","rows":[[20,"u-multi",7,{"float":200},{"time":"2026-09-25T17:18:37.150808Z"}]],"columns_ref":"statementFields_41497ce"},
{"sql":"SELECT id, user_uuid, activity_id, value, created_at FROM account_presents WHERE (activity_id = 7) AND (status = 0) AND (expire_at IS NULL) AND (created_at >= '2026-09-20 17:18:37.150808+00:00') AND (created_at < '2026-09-30 17:18:37.150808+00:00') AND (created_at <= '{{timestamp}}') AND (id > 20) ORDER BY \"id\" LIMIT 1","columns_ref":"statementFields_41497ce"}
]`,
		},
		"TestAccountPresentStore_ListExpiredPresentsByActivityID": {
			"default": `[
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c37aebb6-fc93-5be2-8f71-d090e5aa2f0b', 'user1', 1, 100, 'op1', 'test', 'participant1', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"status\", \"created_at\", \"updated_at\"","columns":["id","status","created_at","updated_at"],"rows":[[5,0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '61a3d2b0-1f75-50d7-a548-05accafd1cae', 'user2', 1, 200, 'op2', 'test', 'participant2', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"status\", \"created_at\", \"updated_at\"","columns":["id","status","created_at","updated_at"],"rows":[[6,0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '176eefd5-138d-55fa-996f-26051159ee77', 'user3', 1, 300, 'op3', 'test', 'participant3', '{{timestamp}}', 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '937fc49c-7055-5f10-922f-fca7b8e1a5a9', 'user4', 1, 400, 'op4', 'test', 'participant4', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"status\", \"created_at\", \"updated_at\"","columns":["id","status","created_at","updated_at"],"rows":[[8,0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b6b77328-6640-5f30-8b9d-351981b7129d', 'user5', 1, 500, 'op5', 'test', 'participant5', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"created_at\", \"updated_at\"","columns":["id","expire_at","created_at","updated_at"],"rows":[[9,null,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (activity_id = 1) AND (status = 0) AND (expire_at < '{{timestamp}}') AND (expire_at is not null)","columns_ref":"accountPresentsFields_496857d","rows":[[5,{"text":"c37aebb6-fc93-5be2-8f71-d090e5aa2f0b"},"user1",1,{"float":100},"op1","test","participant1",{"time":"2026-11-04T16:18:36.995009Z"},0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}],[6,{"text":"61a3d2b0-1f75-50d7-a548-05accafd1cae"},"user2",1,{"float":200},"op2","test","participant2",{"time":"2026-11-04T16:18:36.995009Z"},0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}],[8,{"text":"937fc49c-7055-5f10-922f-fca7b8e1a5a9"},"user4",1,{"float":400},"op4","test","participant4",{"time":"2026-11-04T16:18:36.995009Z"},0,{"time":"2026-11-04T17:18:36.994178Z"},{"time":"2026-11-04T17:18:36.994178Z"}]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (activity_id = 999) AND (status = 0) AND (expire_at < '{{timestamp}}') AND (expire_at is not null)","columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_ListPresentsActivityParticipantFilter": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'foo', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[4,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 1004, 1, '', '', 'invitee-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[21,null,0,{"time":"2026-11-04T17:18:37.185308Z"},{"time":"2026-11-04T17:18:37.185308Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 1004, 1, '', '', 'invitee-2', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[22,null,0,{"time":"2026-11-04T17:18:37.185308Z"},{"time":"2026-11-04T17:18:37.185308Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'foo', 1001, 1, '', '', 'invitee-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[23,null,0,{"time":"2026-11-04T17:18:37.185308Z"},{"time":"2026-11-04T17:18:37.185308Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'foo') AND (activity_id = 1004) AND (participant_uuid = 'invitee-1')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'foo') AND (activity_id = 1004) AND (participant_uuid = 'invitee-1') ORDER BY \"created_at\" DESC","rows":[[21,{"text":"00000000-0000-0000-0000-000000000000"},"foo",1004,{"float":1},"","","invitee-1",null,0,{"time":"2026-11-04T17:18:37.185308Z"},{"time":"2026-11-04T17:18:37.185308Z"}]],"columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_MarkPresentAsUsed": {
			"default": `[
{"rows":[[2,{"float":0},null,null]],"sql_ref":"insertAccountUsers_0a92e16","columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a60bde3d-6d08-5528-bac4-3cfb469e6702', 'test-user', 1, 100, 'op1', 'test present', 'participant1', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[10,null,0,{"time":"2026-11-04T17:18:37.068348Z"},{"time":"2026-11-04T17:18:37.068348Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"affected":1,"sql_ref":"updateAccountPresents_95e1c58"},
{"rows":[[10,{"text":"a60bde3d-6d08-5528-bac4-3cfb469e6702"},"test-user",1,{"float":100},"op1","test present","participant1",null,1,{"time":"2026-11-04T17:18:37.068348Z"},{"time":"2026-11-04T17:18:37.068348Z"}]],"sql_ref":"selectAccountPresents_e154093","columns_ref":"accountPresentsFields_496857d"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 1 WHERE (event_uuid = '42aa7012-b1fc-59af-8f4c-2d028d55d8d4')","affected":0},
{"affected":1,"sql_ref":"updateAccountPresents_95e1c58"},
{"rows":[[10,{"text":"a60bde3d-6d08-5528-bac4-3cfb469e6702"},"test-user",1,{"float":100},"op1","test present","participant1",null,1,{"time":"2026-11-04T17:18:37.068348Z"},{"time":"2026-11-04T17:18:37.068348Z"}]],"sql_ref":"selectAccountPresents_e154093","columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_MarkPresentAsUsed_MultiplePresents": {
			"default": `[
{"rows":[[3,{"float":0},null,null]],"sql_ref":"insertAccountUsers_0a92e16","columns_ref":"accountUsersFields_15bec48"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '7871add7-b5c1-5de3-aeae-458a5ae3de51', 'test-user', 1, 100, 'op1', 'test present 1', 'participant1', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[11,null,0,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '05bf5725-8cde-584f-9c39-b419aaec1325', 'test-user', 2, 200, 'op2', 'test present 2', 'participant2', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"expire_at\", \"status\", \"created_at\", \"updated_at\"","rows":[[12,null,0,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"columns_ref":"accountPresentsFields_4bc7f46"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 1 WHERE (event_uuid = '7871add7-b5c1-5de3-aeae-458a5ae3de51')","affected":1},
{"rows":[[11,{"text":"7871add7-b5c1-5de3-aeae-458a5ae3de51"},"test-user",1,{"float":100},"op1","test present 1","participant1",null,1,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"sql_ref":"selectAccountPresents_37decb6","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[12,{"text":"05bf5725-8cde-584f-9c39-b419aaec1325"},"test-user",2,{"float":200},"op2","test present 2","participant2",null,0,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"sql_ref":"selectAccountPresents_312ca64","columns_ref":"accountPresentsFields_496857d"},
{"sql":"UPDATE \"account_presents\" AS \"account_present\" SET status = 1 WHERE (event_uuid = '05bf5725-8cde-584f-9c39-b419aaec1325')","affected":1},
{"rows":[[11,{"text":"7871add7-b5c1-5de3-aeae-458a5ae3de51"},"test-user",1,{"float":100},"op1","test present 1","participant1",null,1,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"sql_ref":"selectAccountPresents_37decb6","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[12,{"text":"05bf5725-8cde-584f-9c39-b419aaec1325"},"test-user",2,{"float":200},"op2","test present 2","participant2",null,1,{"time":"2026-11-04T17:18:37.106697Z"},{"time":"2026-11-04T17:18:37.106697Z"}]],"sql_ref":"selectAccountPresents_312ca64","columns_ref":"accountPresentsFields_496857d"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/missing_activity": {
			"default": `[
{"rows":[[14,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'f8930ea9-e5d9-515b-82e8-371b1ea10765', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:f8930ea9-e5d9-515b-82e8-371b1ea10765', 0))"},
{"rows":[[14,"f8930ea9-e5d9-515b-82e8-371b1ea10765",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'f8930ea9-e5d9-515b-82e8-371b1ea10765') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'f8930ea9-e5d9-515b-82e8-371b1ea10765' and activity_id = 9200) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'f8930ea9-e5d9-515b-82e8-371b1ea10765')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'f8930ea9-e5d9-515b-82e8-371b1ea10765')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/inactive_activity": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[18,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9201, 'window_activity_9201', 'Window Activity 9201', 'expired', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.717641+00:00"},{"kind":"timestamp","value":"2026-11-13 16:40:23.717641+00:00"}]},
{"rows":[[15,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '53a7e6eb-15d9-5990-8bcb-ea6a60428f29', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:53a7e6eb-15d9-5990-8bcb-ea6a60428f29', 0))"},
{"rows":[[15,"53a7e6eb-15d9-5990-8bcb-ea6a60428f29",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = '53a7e6eb-15d9-5990-8bcb-ea6a60428f29') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '53a7e6eb-15d9-5990-8bcb-ea6a60428f29' and activity_id = 9201) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[18,9201,"window_activity_9201","Window Activity 9201","expired",{"time":"2026-11-13T14:40:23.717641Z"},{"time":"2026-11-13T16:40:23.717641Z"},null,100,null,100,100,1,1,0,0]],"sql_ref":"selectAccountActivities_aa2c3cf","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '53a7e6eb-15d9-5990-8bcb-ea6a60428f29')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = '53a7e6eb-15d9-5990-8bcb-ea6a60428f29')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/zero_begin_time_is_an_open_lower_bound": {
			"default": `[
{"columns":["id","begin_at","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[19,null,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9202, 'window_activity_9202', 'Window Activity 9202', 'active', DEFAULT, '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"begin_at\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:40:23.717641+00:00"}]},
{"rows":[[16,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:408d5db0-8962-5ff0-a696-84a58ef8bbcd', 0))"},
{"rows":[[16,"408d5db0-8962-5ff0-a696-84a58ef8bbcd",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = '408d5db0-8962-5ff0-a696-84a58ef8bbcd') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '408d5db0-8962-5ff0-a696-84a58ef8bbcd' and activity_id = 9202) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[19,9202,"window_activity_9202","Window Activity 9202","active",null,{"time":"2026-11-13T16:40:23.717641Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9202)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3e8d2664-1631-57fe-bc03-c973c31b3c9f', '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 9202, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.732412+00:00"}]},
{"rows":[],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '408d5db0-8962-5ff0-a696-84a58ef8bbcd') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-286744964},{"clock_offset_us":-286744964}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '3e8d2664-1631-57fe-bc03-c973c31b3c9f', '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.735599+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}]},
{"rows":[[8,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 4, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.735599+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.735599+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 8, \"event_uuid\" = '3e8d2664-1631-57fe-bc03-c973c31b3c9f', \"user_uuid\" = '408d5db0-8962-5ff0-a696-84a58ef8bbcd', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 4)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.735599+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.73637+00:00"}]},
{"rows":[[4,8,"3e8d2664-1631-57fe-bc03-c973c31b3c9f","408d5db0-8962-5ff0-a696-84a58ef8bbcd",{"float":0},"paid","subscription_create",{"time":"2026-11-13T15:40:23.735599Z"},{"time":"2026-12-13T15:40:23Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-34433},{"time":"2026-11-13T15:40:23.73637Z"}]],"sql_ref":"selectAccountSubscriptionBills_2d9600d","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_a6bf3e6","columns_ref":"licensesFields_c216326"},
{"rows":[[10,null,null,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:8', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.735599+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[15,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '3e8d2664-1631-57fe-bc03-c973c31b3c9f') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"rows":[[15,"VC-2026-000001","user","408d5db0-8962-5ff0-a696-84a58ef8bbcd","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-34433},{"clock_offset_us":-34433},"compute","compute gift","3e8d2664-1631-57fe-bc03-c973c31b3c9f"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[16,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', '408d5db0-8962-5ff0-a696-84a58ef8bbcd', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '3e8d2664-1631-57fe-bc03-c973c31b3c9f') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '408d5db0-8962-5ff0-a696-84a58ef8bbcd')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = '408d5db0-8962-5ff0-a696-84a58ef8bbcd')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/begin_time_in_the_future": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[20,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9203, 'window_activity_9203', 'Window Activity 9203', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:40:23.717641+00:00"},{"kind":"timestamp","value":"2026-11-13 17:40:23.717641+00:00"}]},
{"rows":[[17,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2', 0))"},
{"rows":[[17,"fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2' and activity_id = 9203) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[20,9203,"window_activity_9203","Window Activity 9203","active",{"time":"2026-11-13T16:40:23.717641Z"},{"time":"2026-11-13T17:40:23.717641Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9203)","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'fae05ca5-54aa-5ef1-8cfa-47ed74a7e5a2')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/zero_end_time_is_an_open_upper_bound": {
			"default": `[
{"columns":["id","end_at","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[21,null,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9204, 'window_activity_9204', 'Window Activity 9204', 'active', '{{timestamp}}', DEFAULT, DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.717641+00:00"}]},
{"rows":[[18,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '9562dc25-f5d0-5620-8097-647d2cfea2c0', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:9562dc25-f5d0-5620-8097-647d2cfea2c0', 0))"},
{"rows":[[18,"9562dc25-f5d0-5620-8097-647d2cfea2c0",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = '9562dc25-f5d0-5620-8097-647d2cfea2c0') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '9562dc25-f5d0-5620-8097-647d2cfea2c0' and activity_id = 9204) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[21,9204,"window_activity_9204","Window Activity 9204","active",{"time":"2026-11-13T14:40:23.717641Z"},null,null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9204)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b2e1efe5-f146-54d7-8b67-59456bc07d24', '9562dc25-f5d0-5620-8097-647d2cfea2c0', 9204, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.740669+00:00"}]},
{"rows":[],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '9562dc25-f5d0-5620-8097-647d2cfea2c0') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-286744964},{"clock_offset_us":-286744964}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'b2e1efe5-f146-54d7-8b67-59456bc07d24', '9562dc25-f5d0-5620-8097-647d2cfea2c0', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.742489+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}]},
{"rows":[[9,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '9562dc25-f5d0-5620-8097-647d2cfea2c0', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 5, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.742489+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.742489+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 9, \"event_uuid\" = 'b2e1efe5-f146-54d7-8b67-59456bc07d24', \"user_uuid\" = '9562dc25-f5d0-5620-8097-647d2cfea2c0', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 5)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.742489+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.743289+00:00"}]},
{"rows":[[5,9,"b2e1efe5-f146-54d7-8b67-59456bc07d24","9562dc25-f5d0-5620-8097-647d2cfea2c0",{"float":0},"paid","subscription_create",{"time":"2026-11-13T15:40:23.742489Z"},{"time":"2026-12-13T15:40:23Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-34433},{"time":"2026-11-13T15:40:23.743289Z"}]],"sql_ref":"selectAccountSubscriptionBills_6377a96","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (key = 'subscription:4:9') AND \"license\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"licensesFields_c216326"},
{"rows":[[11,null,null,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:9', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '9562dc25-f5d0-5620-8097-647d2cfea2c0', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.742489+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[[16,"VC-2026-000002","user","4a012263-a389-5d51-8405-80a0070f861a","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-34433},{"clock_offset_us":-34433},"token","token gift","ccdc45bb-550c-5116-ba4f-acfee5e08785"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[17,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000003', 'user', '9562dc25-f5d0-5620-8097-647d2cfea2c0', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', 'b2e1efe5-f146-54d7-8b67-59456bc07d24') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"rows":[[17,"VC-2026-000003","user","9562dc25-f5d0-5620-8097-647d2cfea2c0","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-34433},{"clock_offset_us":-34433},"compute","compute gift","b2e1efe5-f146-54d7-8b67-59456bc07d24"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[18,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000004', 'user', '9562dc25-f5d0-5620-8097-647d2cfea2c0', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', 'b2e1efe5-f146-54d7-8b67-59456bc07d24') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '9562dc25-f5d0-5620-8097-647d2cfea2c0')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = '9562dc25-f5d0-5620-8097-647d2cfea2c0')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/ended_activity": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[22,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9205, 'window_activity_9205', 'Window Activity 9205', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 13:40:23.717641+00:00"},{"kind":"timestamp","value":"2026-11-13 14:40:23.717641+00:00"}]},
{"rows":[[19,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014', 0))"},
{"rows":[[19,"cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014' and activity_id = 9205) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[22,9205,"window_activity_9205","Window Activity 9205","active",{"time":"2026-11-13T13:40:23.717641Z"},{"time":"2026-11-13T14:40:23.717641Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9205)","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = 'cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014')"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'cf5eddea-ec8c-5cd2-b3cc-ffae2d5be014')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentActivityWindow/inside_the_window": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[23,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9206, 'window_activity_9206', 'Window Activity 9206', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-13 14:40:23.717641+00:00"},{"kind":"timestamp","value":"2026-11-13 16:40:23.717641+00:00"}]},
{"rows":[[20,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '7225ad17-2c2b-52d5-b752-327398333c35', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:7225ad17-2c2b-52d5-b752-327398333c35', 0))"},
{"rows":[[20,"7225ad17-2c2b-52d5-b752-327398333c35",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = '7225ad17-2c2b-52d5-b752-327398333c35') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '7225ad17-2c2b-52d5-b752-327398333c35' and activity_id = 9206) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[23,9206,"window_activity_9206","Window Activity 9206","active",{"time":"2026-11-13T14:40:23.717641Z"},{"time":"2026-11-13T16:40:23.717641Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9206)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3e69ee1c-67cd-5682-8c95-88595cc0bedd', '7225ad17-2c2b-52d5-b752-327398333c35', 9206, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.748543+00:00"}]},
{"rows":[],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '7225ad17-2c2b-52d5-b752-327398333c35') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-286744964},{"clock_offset_us":-286744964}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '3e69ee1c-67cd-5682-8c95-88595cc0bedd', '7225ad17-2c2b-52d5-b752-327398333c35', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.750711+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}]},
{"rows":[[10,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '7225ad17-2c2b-52d5-b752-327398333c35', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 6, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.750711+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.750711+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 10, \"event_uuid\" = '3e69ee1c-67cd-5682-8c95-88595cc0bedd', \"user_uuid\" = '7225ad17-2c2b-52d5-b752-327398333c35', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 6)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.750711+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"},{"kind":"timestamp","value":"2026-11-13 15:40:23.751095+00:00"}]},
{"rows":[[6,10,"3e69ee1c-67cd-5682-8c95-88595cc0bedd","7225ad17-2c2b-52d5-b752-327398333c35",{"float":0},"paid","subscription_create",{"time":"2026-11-13T15:40:23.750711Z"},{"time":"2026-12-13T15:40:23Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-34433},{"time":"2026-11-13T15:40:23.751095Z"}]],"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (id = 6)","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (key = 'subscription:4:10') AND \"license\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"licensesFields_c216326"},
{"rows":[[12,null,null,null,null,null,{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:10', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '7225ad17-2c2b-52d5-b752-327398333c35', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.750711+00:00"},{"kind":"timestamp","value":"2026-12-13 15:40:23+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[[18,"VC-2026-000004","user","991ff834-fff9-5fbe-9a0d-5caec32b8d1f","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-34433},{"clock_offset_us":-34433},"token","token gift","aa2e09ec-e1b1-526d-ba8a-db9a3ee18999"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[19,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000005', 'user', '7225ad17-2c2b-52d5-b752-327398333c35', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '3e69ee1c-67cd-5682-8c95-88595cc0bedd') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"rows":[[19,"VC-2026-000005","user","7225ad17-2c2b-52d5-b752-327398333c35","new-user",{"float":100},{"float":0},{"time":"2026-11-12T16:00:00Z"},{"time":"2026-12-13T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-34433},{"clock_offset_us":-34433},"compute","compute gift","3e69ee1c-67cd-5682-8c95-88595cc0bedd"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[20,{"float":0},{"clock_offset_us":-34433},{"clock_offset_us":-34433}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000006', 'user', '7225ad17-2c2b-52d5-b752-327398333c35', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '3e69ee1c-67cd-5682-8c95-88595cc0bedd') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-12 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-13 15:59:59+00:00"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '7225ad17-2c2b-52d5-b752-327398333c35')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = '7225ad17-2c2b-52d5-b752-327398333c35')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentRejectsMixedSignVoucherValues/negative_token_and_positive_compute": {
			"ee": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[16,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.904073+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.904073+00:00"}],"sql_ref":"insertAccountActivities_17f927e"},
{"rows":[[19,{"float":0},null,null]],"sql_ref":"insertAccountUsers_102eff7","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_789ebec"},
{"rows":[[19,"new-user-mixed--1000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_987a759","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_3f477bc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[16,9200,"test_activity_mixed_-1000","Mixed Sign Activity","active",{"time":"2026-11-13T15:49:03.904073Z"},{"time":"2026-11-14T16:49:03.904073Z"},null,3000,null,-1000,3000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_dc78042"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_cfd3fea"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_08522ac"}
]`,
			"saas": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[16,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.123828+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.123828+00:00"}],"sql_ref":"insertAccountActivities_17f927e"},
{"rows":[[26,{"float":0},null,null]],"sql_ref":"insertAccountUsers_102eff7","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_789ebec"},
{"rows":[[26,"new-user-mixed--1000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_987a759","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_3f477bc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[16,9200,"test_activity_mixed_-1000","Mixed Sign Activity","active",{"time":"2026-11-13T15:56:19.123828Z"},{"time":"2026-11-14T16:56:19.123828Z"},null,3000,null,-1000,3000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_dc78042"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_cfd3fea"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_08522ac"}
]`,
			"default": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[10,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.918914+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.918914+00:00"}],"sql_ref":"insertAccountActivities_17f927e"},
{"rows":[[9,{"float":0},null,null]],"sql_ref":"insertAccountUsers_102eff7","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_789ebec"},
{"rows":[[9,"new-user-mixed--1000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_987a759","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_3f477bc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[10,9200,"test_activity_mixed_-1000","Mixed Sign Activity","active",{"time":"2026-11-13T15:54:03.918914Z"},{"time":"2026-11-14T16:54:03.918914Z"},null,3000,null,-1000,3000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_dc78042"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_cfd3fea"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_08522ac"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentGiftTotalMatchesIssuedVouchers": {
			"saas": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[17,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.134229+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.134229+00:00"}],"sql_ref":"insertAccountActivities_d85458e"},
{"rows":[[27,{"float":0},null,null]],"sql_ref":"insertAccountUsers_41f934a","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bcd5352"},
{"rows":[[27,"new-user-token-only",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_5a9879e","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_5af56e1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[17,9201,"test_activity_token_only","Token Only Activity","active",{"time":"2026-11-13T15:56:19.134229Z"},{"time":"2026-11-14T16:56:19.134229Z"},null,3000,null,3000,0,1,1,0,0]],"sql_ref":"selectAccountActivities_aa2c3cf","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[12,{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"bindings":[{"kind":"uuid4","value":"d1d1920d-7c4f-40cb-8bd5-c04f50c730f9"},{"kind":"timestamp","value":"2026-11-13 16:56:19.141328+00:00"}],"sql_ref":"insertAccountPresents_83fe135"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_00d2d6f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-267266167},{"clock_offset_us":-267266167}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"bindings":[{"kind":"uuid4","value":"d1d1920d-7c4f-40cb-8bd5-c04f50c730f9"},{"kind":"timestamp","value":"2026-11-13 16:56:19.144545+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptionBills_79f6bd8"},
{"rows":[[8,null,null,null,{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.144545+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.144545+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptions_766452e","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"d1d1920d-7c4f-40cb-8bd5-c04f50c730f9"},{"kind":"timestamp","value":"2026-11-13 16:56:19.144545+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.145026+00:00"}],"sql_ref":"updateAccountSubscriptionBills_6c0cdb3"},
{"rows":[[10,8,"d1d1920d-7c4f-40cb-8bd5-c04f50c730f9","new-user-token-only",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:56:19.144545Z"},{"time":"2026-12-13T16:56:19Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-12157},{"time":"2026-11-13T16:56:19.145026Z"}]],"sql_ref":"selectAccountSubscriptionBills_89e79d8","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_a6bf3e6","columns_ref":"licensesFields_c216326"},
{"rows":[[16,null,null,null,null,null,{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.144545+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertLicenses_0b09fe5","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[27,{"float":0},{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"d1d1920d-7c4f-40cb-8bd5-c04f50c730f9"}],"sql_ref":"insertAccountVouchers_4cc8674"},
{"tx":"commit"},
{"rows":[[12,{"bytes":"ZDFkMTkyMGQtN2M0Zi00MGNiLThiZDUtYzA0ZjUwYzczMGY5"},"new-user-token-only",9201,{"float":3000},"op-user","new user registration gift","",{"time":"2026-11-13T16:56:19.141328Z"},2,{"clock_offset_us":-12157},{"clock_offset_us":-12157}]],"sql_ref":"selectAccountPresents_5afc3fa","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[27,"VC-2026-000001","user","new-user-token-only","new-user",{"float":3000},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-12157},{"clock_offset_us":-12157},"token","token gift","d1d1920d-7c4f-40cb-8bd5-c04f50c730f9"]],"sql_ref":"selectAccountVouchers_0e45326","columns_ref":"accountVouchersFields_694defa"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'new-user-token-only')","columns":["count"],"rows":[[0]]}
]`,
			"ee": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[17,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.915226+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.915226+00:00"}],"sql_ref":"insertAccountActivities_d85458e"},
{"rows":[[20,{"float":0},null,null]],"sql_ref":"insertAccountUsers_41f934a","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bcd5352"},
{"rows":[[20,"new-user-token-only",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_5a9879e","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_5af56e1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[17,9201,"test_activity_token_only","Token Only Activity","active",{"time":"2026-11-13T15:49:03.915226Z"},{"time":"2026-11-14T16:49:03.915226Z"},null,3000,null,3000,0,1,1,0,0]],"sql_ref":"selectAccountActivities_aa2c3cf","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[12,{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"bindings":[{"kind":"uuid4","value":"61defcde-6549-4241-b7e3-cda8c4571f37"},{"kind":"timestamp","value":"2026-11-13 16:49:03.9224+00:00"}],"sql_ref":"insertAccountPresents_83fe135"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_00d2d6f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-370598709},{"clock_offset_us":-370598709}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"bindings":[{"kind":"uuid4","value":"61defcde-6549-4241-b7e3-cda8c4571f37"},{"kind":"timestamp","value":"2026-11-13 16:49:03.925037+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_79f6bd8"},
{"rows":[[8,null,null,null,{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.925037+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.925037+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptions_766452e","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"61defcde-6549-4241-b7e3-cda8c4571f37"},{"kind":"timestamp","value":"2026-11-13 16:49:03.925037+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.925533+00:00"}],"sql_ref":"updateAccountSubscriptionBills_6c0cdb3"},
{"rows":[[10,8,"61defcde-6549-4241-b7e3-cda8c4571f37","new-user-token-only",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:49:03.925037Z"},{"time":"2026-12-13T16:49:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-13594},{"time":"2026-11-13T16:49:03.925533Z"}]],"sql_ref":"selectAccountSubscriptionBills_89e79d8","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_a6bf3e6","columns_ref":"licensesFields_c216326"},
{"rows":[[16,null,null,null,null,null,{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.925037+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertLicenses_0b09fe5","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[27,{"float":0},{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"61defcde-6549-4241-b7e3-cda8c4571f37"}],"sql_ref":"insertAccountVouchers_4cc8674"},
{"tx":"commit"},
{"rows":[[12,{"bytes":"NjFkZWZjZGUtNjU0OS00MjQxLWI3ZTMtY2RhOGM0NTcxZjM3"},"new-user-token-only",9201,{"float":3000},"op-user","new user registration gift","",{"time":"2026-11-13T16:49:03.9224Z"},2,{"clock_offset_us":-13594},{"clock_offset_us":-13594}]],"sql_ref":"selectAccountPresents_5afc3fa","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[27,"VC-2026-000001","user","new-user-token-only","new-user",{"float":3000},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-13594},{"clock_offset_us":-13594},"token","token gift","61defcde-6549-4241-b7e3-cda8c4571f37"]],"sql_ref":"selectAccountVouchers_0e45326","columns_ref":"accountVouchersFields_694defa"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'new-user-token-only')","columns":["count"],"rows":[[0]]}
]`,
			"default": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[11,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.929+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.929+00:00"}],"sql_ref":"insertAccountActivities_d85458e"},
{"rows":[[10,{"float":0},null,null]],"sql_ref":"insertAccountUsers_41f934a","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bcd5352"},
{"rows":[[10,"new-user-token-only",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_5a9879e","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_5af56e1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[11,9201,"test_activity_token_only","Token Only Activity","active",{"time":"2026-11-13T15:54:03.929Z"},{"time":"2026-11-14T16:54:03.929Z"},null,3000,null,3000,0,1,1,0,0]],"sql_ref":"selectAccountActivities_aa2c3cf","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"bindings":[{"kind":"uuid4","value":"1d803aad-a553-4c38-9f28-b66311f06268"},{"kind":"timestamp","value":"2026-11-13 16:54:03.935895+00:00"}],"sql_ref":"insertAccountPresents_83fe135"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_00d2d6f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-132057671},{"clock_offset_us":-132057671}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"bindings":[{"kind":"uuid4","value":"1d803aad-a553-4c38-9f28-b66311f06268"},{"kind":"timestamp","value":"2026-11-13 16:54:03.938526+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_79f6bd8"},
{"rows":[[4,null,null,null,{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'new-user-token-only', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 5, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.938526+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.938526+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 4, \"event_uuid\" = '{{uuid4}}', \"user_uuid\" = 'new-user-token-only', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 5)","bindings":[{"kind":"uuid4","value":"1d803aad-a553-4c38-9f28-b66311f06268"},{"kind":"timestamp","value":"2026-11-13 16:54:03.938526+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.93899+00:00"}]},
{"rows":[[5,4,"1d803aad-a553-4c38-9f28-b66311f06268","new-user-token-only",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:54:03.938526Z"},{"time":"2026-12-13T16:54:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-9037},{"time":"2026-11-13T16:54:03.93899Z"}]],"sql_ref":"selectAccountSubscriptionBills_6377a96","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (key = 'subscription:4:4') AND \"license\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"licensesFields_c216326"},
{"rows":[[4,null,null,null,null,null,{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:4', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-token-only', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.938526+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[7,{"float":0},{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"1d803aad-a553-4c38-9f28-b66311f06268"}],"sql_ref":"insertAccountVouchers_4cc8674"},
{"tx":"commit"},
{"rows":[[6,{"bytes":"MWQ4MDNhYWQtYTU1My00YzM4LTlmMjgtYjY2MzExZjA2MjY4"},"new-user-token-only",9201,{"float":3000},"op-user","new user registration gift","",{"time":"2026-11-13T16:54:03.935895Z"},2,{"clock_offset_us":-9037},{"clock_offset_us":-9037}]],"sql_ref":"selectAccountPresents_5afc3fa","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[7,"VC-2026-000001","user","new-user-token-only","new-user",{"float":3000},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-9037},{"clock_offset_us":-9037},"token","token gift","1d803aad-a553-4c38-9f28-b66311f06268"]],"sql_ref":"selectAccountVouchers_0e45326","columns_ref":"accountVouchersFields_694defa"},
{"sql":"SELECT count(*) FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'new-user-token-only')","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresent": {
			"saas": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[12,null,null,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.074592+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.074592+00:00"}],"sql_ref":"insertAccountActivities_8f699fb"},
{"rows":[[22,{"float":0},null,null]],"sql_ref":"insertAccountUsers_296a7e2","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[22,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[12,9101,"test_activity_9101","Test Activity 9101","active",{"time":"2026-11-13T15:56:19.074592Z"},{"time":"2026-11-14T16:56:19.074592Z"},null,100,null,100,100,1,1,0,0]],"sql_ref":"selectAccountActivities_a74452f","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"uuid4","value":"025bc96a-5bca-4de2-b23b-3d94f536059a"},{"kind":"timestamp","value":"2026-11-13 16:56:19.08137+00:00"}],"sql_ref":"insertAccountPresents_11ef86b"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_7d986d3","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-267207153},{"clock_offset_us":-267207153}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"uuid4","value":"025bc96a-5bca-4de2-b23b-3d94f536059a"},{"kind":"timestamp","value":"2026-11-13 16:56:19.084171+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptionBills_51548b0"},
{"rows":[[6,null,null,null,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.084171+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.084171+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptions_efd00de","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"025bc96a-5bca-4de2-b23b-3d94f536059a"},{"kind":"timestamp","value":"2026-11-13 16:56:19.084171+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.084614+00:00"}],"sql_ref":"updateAccountSubscriptionBills_f546526"},
{"rows":[[8,6,"025bc96a-5bca-4de2-b23b-3d94f536059a","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:56:19.084171Z"},{"time":"2026-12-13T16:56:19Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-13019},{"time":"2026-11-13T16:56:19.084614Z"}]],"sql_ref":"selectAccountSubscriptionBills_3a03839","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_b40185f","columns_ref":"licensesFields_c216326"},
{"rows":[[14,null,null,null,null,null,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.084171+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertLicenses_5c70bf9","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[24,{"float":0},{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"025bc96a-5bca-4de2-b23b-3d94f536059a"}],"sql_ref":"insertAccountVouchers_dbaceff"},
{"rows":[[24,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-13019},{"clock_offset_us":-13019},"compute","compute gift","025bc96a-5bca-4de2-b23b-3d94f536059a"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[25,{"float":0},{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"025bc96a-5bca-4de2-b23b-3d94f536059a"}],"sql_ref":"insertAccountVouchers_0108d06"},
{"tx":"commit"},
{"rows":[[10,{"bytes":"MDI1YmM5NmEtNWJjYS00ZGUyLWIyM2ItM2Q5NGY1MzYwNTlh"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:56:19.08137Z"},2,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"sql_ref":"selectAccountPresents_ef03aac","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[22,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f597c6f","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 14:56:19.081355+00:00"},{"kind":"timestamp","value":"2027-01-13 16:56:19.081355+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.087151+00:00"}],"sql_ref":"selectStatement_19d88a1","columns_ref":"statementFields_41497ce"},
{"sql_ref":"selectAccountVouchers_5629a4d","columns_ref":"accountVouchersFields_694defa","rows":[[24,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-13019},{"clock_offset_us":-13019},"compute","compute gift","025bc96a-5bca-4de2-b23b-3d94f536059a"],[25,"VC-2026-000002","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-13019},{"clock_offset_us":-13019},"token","token gift","025bc96a-5bca-4de2-b23b-3d94f536059a"]]},
{"rows":[[6,"new-user-gift",4,1,"csglite_sub_bymonth","active","op-user",{"time":"2026-11-13T16:56:19.084171Z"},null,8,{"time":"2026-11-13T16:56:19.084171Z"},{"time":"2026-12-13T16:56:19Z"},{"float":0},1,null,null,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"sql_ref":"selectAccountSubscriptions_1212708","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[8,6,"025bc96a-5bca-4de2-b23b-3d94f536059a","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:56:19.084171Z"},{"time":"2026-12-13T16:56:19Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-13019},{"time":"2026-11-13T16:56:19.084614Z"}]],"sql_ref":"selectAccountSubscriptionBills_068a7c3","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[[14,"subscription:4:6","new-user","new-user@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T16:56:19.084171Z"},{"time":"2026-12-13T16:56:19Z"},null,null,"new-user-gift","subscription",null,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"sql_ref":"selectLicenses_1f5835d","columns_ref":"licensesFields_c216326"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[22,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[10,{"bytes":"MDI1YmM5NmEtNWJjYS00ZGUyLWIyM2ItM2Q5NGY1MzYwNTlh"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:56:19.08137Z"},2,{"clock_offset_us":-13019},{"clock_offset_us":-13019}]],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountPresents_0ddc242"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a7eb013"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountVouchers_f637845"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptions_815fc28"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptionBills_88f100c"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLicenses_c34ca3d"}
]`,
			"ee": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[12,null,null,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.840419+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.840419+00:00"}],"sql_ref":"insertAccountActivities_8f699fb"},
{"rows":[[15,{"float":0},null,null]],"sql_ref":"insertAccountUsers_296a7e2","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[15,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[12,9101,"test_activity_9101","Test Activity 9101","active",{"time":"2026-11-13T15:49:03.840419Z"},{"time":"2026-11-14T16:49:03.840419Z"},null,100,null,100,100,1,1,0,0]],"sql_ref":"selectAccountActivities_a74452f","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"uuid4","value":"e46cc481-acb8-4e94-adf8-5977bd0c8919"},{"kind":"timestamp","value":"2026-11-13 16:49:03.849682+00:00"}],"sql_ref":"insertAccountPresents_11ef86b"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_7d986d3","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-370528950},{"clock_offset_us":-370528950}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"uuid4","value":"e46cc481-acb8-4e94-adf8-5977bd0c8919"},{"kind":"timestamp","value":"2026-11-13 16:49:03.852649+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_51548b0"},
{"rows":[[6,null,null,null,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.852649+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.852649+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptions_efd00de","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"e46cc481-acb8-4e94-adf8-5977bd0c8919"},{"kind":"timestamp","value":"2026-11-13 16:49:03.852649+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.853162+00:00"}],"sql_ref":"updateAccountSubscriptionBills_f546526"},
{"rows":[[8,6,"e46cc481-acb8-4e94-adf8-5977bd0c8919","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:49:03.852649Z"},{"time":"2026-12-13T16:49:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-17119},{"time":"2026-11-13T16:49:03.853162Z"}]],"sql_ref":"selectAccountSubscriptionBills_3a03839","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_b40185f","columns_ref":"licensesFields_c216326"},
{"rows":[[14,null,null,null,null,null,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.852649+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertLicenses_5c70bf9","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[24,{"float":0},{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"e46cc481-acb8-4e94-adf8-5977bd0c8919"}],"sql_ref":"insertAccountVouchers_dbaceff"},
{"rows":[[24,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-17119},{"clock_offset_us":-17119},"compute","compute gift","e46cc481-acb8-4e94-adf8-5977bd0c8919"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[25,{"float":0},{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"e46cc481-acb8-4e94-adf8-5977bd0c8919"}],"sql_ref":"insertAccountVouchers_0108d06"},
{"tx":"commit"},
{"rows":[[10,{"bytes":"ZTQ2Y2M0ODEtYWNiOC00ZTk0LWFkZjgtNTk3N2JkMGM4OTE5"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:49:03.849682Z"},2,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"sql_ref":"selectAccountPresents_ef03aac","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[15,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f597c6f","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 14:49:03.849667+00:00"},{"kind":"timestamp","value":"2027-01-13 16:49:03.849667+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.855849+00:00"}],"sql_ref":"selectStatement_19d88a1","columns_ref":"statementFields_41497ce"},
{"sql_ref":"selectAccountVouchers_5629a4d","columns_ref":"accountVouchersFields_694defa","rows":[[24,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-17119},{"clock_offset_us":-17119},"compute","compute gift","e46cc481-acb8-4e94-adf8-5977bd0c8919"],[25,"VC-2026-000002","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-17119},{"clock_offset_us":-17119},"token","token gift","e46cc481-acb8-4e94-adf8-5977bd0c8919"]]},
{"rows":[[6,"new-user-gift",4,1,"csglite_sub_bymonth","active","op-user",{"time":"2026-11-13T16:49:03.852649Z"},null,8,{"time":"2026-11-13T16:49:03.852649Z"},{"time":"2026-12-13T16:49:03Z"},{"float":0},1,null,null,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"sql_ref":"selectAccountSubscriptions_1212708","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[8,6,"e46cc481-acb8-4e94-adf8-5977bd0c8919","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:49:03.852649Z"},{"time":"2026-12-13T16:49:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-17119},{"time":"2026-11-13T16:49:03.853162Z"}]],"sql_ref":"selectAccountSubscriptionBills_068a7c3","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[[14,"subscription:4:6","new-user","new-user@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T16:49:03.852649Z"},{"time":"2026-12-13T16:49:03Z"},null,null,"new-user-gift","subscription",null,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"sql_ref":"selectLicenses_1f5835d","columns_ref":"licensesFields_c216326"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[15,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[10,{"bytes":"ZTQ2Y2M0ODEtYWNiOC00ZTk0LWFkZjgtNTk3N2JkMGM4OTE5"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:49:03.849682Z"},2,{"clock_offset_us":-17119},{"clock_offset_us":-17119}]],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountPresents_0ddc242"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a7eb013"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountVouchers_f637845"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptions_815fc28"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptionBills_88f100c"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLicenses_c34ca3d"}
]`,
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[6,null,null,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.868864+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.868864+00:00"}],"sql_ref":"insertAccountActivities_8f699fb"},
{"rows":[[5,{"float":0},null,null]],"sql_ref":"insertAccountUsers_296a7e2","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[5,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[6,9101,"test_activity_9101","Test Activity 9101","active",{"time":"2026-11-13T15:54:03.868864Z"},{"time":"2026-11-14T16:54:03.868864Z"},null,100,null,100,100,1,1,0,0]],"sql_ref":"selectAccountActivities_a74452f","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"bindings":[{"kind":"uuid4","value":"1388114e-5855-4bf7-b6a0-d668868b47e9"},{"kind":"timestamp","value":"2026-11-13 16:54:03.876211+00:00"}],"sql_ref":"insertAccountPresents_11ef86b"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_7d986d3","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-132001409},{"clock_offset_us":-132001409}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"bindings":[{"kind":"uuid4","value":"1388114e-5855-4bf7-b6a0-d668868b47e9"},{"kind":"timestamp","value":"2026-11-13 16:54:03.878879+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_51548b0"},
{"rows":[[2,null,null,null,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'new-user-gift', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 3, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.878879+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.878879+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 2, \"event_uuid\" = '{{uuid4}}', \"user_uuid\" = 'new-user-gift', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 3)","bindings":[{"kind":"uuid4","value":"1388114e-5855-4bf7-b6a0-d668868b47e9"},{"kind":"timestamp","value":"2026-11-13 16:54:03.878879+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.879373+00:00"}]},
{"rows":[[3,2,"1388114e-5855-4bf7-b6a0-d668868b47e9","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:54:03.878879Z"},{"time":"2026-12-13T16:54:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-12941},{"time":"2026-11-13T16:54:03.879373Z"}]],"sql_ref":"selectAccountSubscriptionBills_7a2be4c","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_518b639","columns_ref":"licensesFields_c216326"},
{"rows":[[2,null,null,null,null,null,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:2', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-gift', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.878879+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[4,{"float":0},{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"1388114e-5855-4bf7-b6a0-d668868b47e9"}],"sql_ref":"insertAccountVouchers_dbaceff"},
{"rows":[[4,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-12941},{"clock_offset_us":-12941},"compute","compute gift","1388114e-5855-4bf7-b6a0-d668868b47e9"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[5,{"float":0},{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"1388114e-5855-4bf7-b6a0-d668868b47e9"}],"sql_ref":"insertAccountVouchers_0108d06"},
{"tx":"commit"},
{"rows":[[4,{"bytes":"MTM4ODExNGUtNTg1NS00YmY3LWI2YTAtZDY2ODg2OGI0N2U5"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:54:03.876211Z"},2,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql_ref":"selectAccountPresents_ef03aac","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[5,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f597c6f","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 14:54:03.876198+00:00"},{"kind":"timestamp","value":"2027-01-13 16:54:03.876198+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.882028+00:00"}],"sql_ref":"selectStatement_19d88a1","columns_ref":"statementFields_41497ce"},
{"sql_ref":"selectAccountVouchers_5629a4d","columns_ref":"accountVouchersFields_694defa","rows":[[4,"VC-2026-000001","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-12941},{"clock_offset_us":-12941},"compute","compute gift","1388114e-5855-4bf7-b6a0-d668868b47e9"],[5,"VC-2026-000002","user","new-user-gift","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-12941},{"clock_offset_us":-12941},"token","token gift","1388114e-5855-4bf7-b6a0-d668868b47e9"]]},
{"rows":[[2,"new-user-gift",4,1,"csglite_sub_bymonth","active","op-user",{"time":"2026-11-13T16:54:03.878879Z"},null,3,{"time":"2026-11-13T16:54:03.878879Z"},{"time":"2026-12-13T16:54:03Z"},{"float":0},1,null,null,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql_ref":"selectAccountSubscriptions_1212708","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[3,2,"1388114e-5855-4bf7-b6a0-d668868b47e9","new-user-gift",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:54:03.878879Z"},{"time":"2026-12-13T16:54:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-12941},{"time":"2026-11-13T16:54:03.879373Z"}]],"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (sub_id = 2)","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[[2,"subscription:4:2","new-user","new-user@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T16:54:03.878879Z"},{"time":"2026-12-13T16:54:03Z"},null,null,"new-user-gift","subscription",null,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (key = 'subscription:4:2') AND \"license\".\"deleted_at\" IS NULL","columns_ref":"licensesFields_c216326"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_c343135"},
{"rows":[[5,"new-user-gift",{"float":77},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_f54b0af","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[4,{"bytes":"MTM4ODExNGUtNTg1NS00YmY3LWI2YTAtZDY2ODg2OGI0N2U5"},"new-user-gift",9101,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-13T16:54:03.876211Z"},2,{"clock_offset_us":-12941},{"clock_offset_us":-12941}]],"sql_ref":"selectAccountPresents_d01ea1b","columns_ref":"accountPresentsFields_496857d"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountPresents_0ddc242"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a7eb013"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountVouchers_f637845"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptions_815fc28"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAccountSubscriptionBills_88f100c"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLicenses_c34ca3d"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentRejectsMixedSignVoucherValues/positive_token_and_negative_compute": {
			"saas": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[15,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.113883+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.113883+00:00"}],"sql_ref":"insertAccountActivities_60d7b3e"},
{"rows":[[25,{"float":0},null,null]],"sql_ref":"insertAccountUsers_968bc7c","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_2bbc5a8"},
{"rows":[[25,"new-user-mixed-3000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_7a57b12","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_6a1e030","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[15,9200,"test_activity_mixed_3000","Mixed Sign Activity","active",{"time":"2026-11-13T15:56:19.113883Z"},{"time":"2026-11-14T16:56:19.113883Z"},null,3000,null,3000,-1000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_8b29fc0"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_e597334"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a2732ba"}
]`,
			"ee": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[15,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.892075+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.892075+00:00"}],"sql_ref":"insertAccountActivities_60d7b3e"},
{"rows":[[18,{"float":0},null,null]],"sql_ref":"insertAccountUsers_968bc7c","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_2bbc5a8"},
{"rows":[[18,"new-user-mixed-3000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_7a57b12","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_6a1e030","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[15,9200,"test_activity_mixed_3000","Mixed Sign Activity","active",{"time":"2026-11-13T15:49:03.892075Z"},{"time":"2026-11-14T16:49:03.892075Z"},null,3000,null,3000,-1000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_8b29fc0"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_e597334"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a2732ba"}
]`,
			"default": `[
{"columns":["id","description","valid_duration","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[9,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.908374+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.908374+00:00"}],"sql_ref":"insertAccountActivities_60d7b3e"},
{"rows":[[8,{"float":0},null,null]],"sql_ref":"insertAccountUsers_968bc7c","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_2bbc5a8"},
{"rows":[[8,"new-user-mixed-3000",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_7a57b12","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_6a1e030","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[9,9200,"test_activity_mixed_3000","Mixed Sign Activity","active",{"time":"2026-11-13T15:54:03.908374Z"},{"time":"2026-11-14T16:54:03.908374Z"},null,3000,null,3000,-1000,1,0,0,0]],"sql_ref":"selectAccountActivities_df3ca31","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_8b29fc0"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_e597334"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountStatements_a2732ba"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentUsesActivityVoucherConfig": {
			"saas": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[13,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.091492+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.091492+00:00"}],"sql_ref":"insertAccountActivities_3001b00"},
{"rows":[[23,{"float":0},null,null]],"sql_ref":"insertAccountUsers_5d7b5a5","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b7e7c2c"},
{"rows":[[23,"new-user-gift-voucher-config",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_599bedb","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_467178c","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[13,9108,"test_activity_9108","Test Activity 9108","active",{"time":"2026-11-13T15:56:19.091492Z"},{"time":"2026-11-14T16:56:19.091492Z"},null,300,null,300,0,2,1,0,0]],"sql_ref":"selectAccountActivities_b5d6995","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"bindings":[{"kind":"uuid4","value":"5582bfaa-322c-4c0d-9cf1-0f52197fa3fb"},{"kind":"timestamp","value":"2026-11-13 16:56:19.098273+00:00"}],"sql_ref":"insertAccountPresents_656530c"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_5bb824f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-267220120},{"clock_offset_us":-267220120}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"bindings":[{"kind":"uuid4","value":"5582bfaa-322c-4c0d-9cf1-0f52197fa3fb"},{"kind":"timestamp","value":"2026-11-13 16:56:19.100874+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptionBills_d524140"},
{"rows":[[7,null,null,null,{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.100874+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.100874+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertAccountSubscriptions_497c657","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"5582bfaa-322c-4c0d-9cf1-0f52197fa3fb"},{"kind":"timestamp","value":"2026-11-13 16:56:19.100874+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.101408+00:00"}],"sql_ref":"updateAccountSubscriptionBills_ddebee1"},
{"rows":[[9,7,"5582bfaa-322c-4c0d-9cf1-0f52197fa3fb","new-user-gift-voucher-config",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:56:19.100874Z"},{"time":"2026-12-13T16:56:19Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-8972},{"time":"2026-11-13T16:56:19.101408Z"}]],"sql_ref":"selectAccountSubscriptionBills_83b59cd","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_ea6493c","columns_ref":"licensesFields_c216326"},
{"rows":[[15,null,null,null,null,null,{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.100874+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19+00:00"}],"sql_ref":"insertLicenses_825b3fe","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[26,{"float":0},{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2027-01-14 15:59:59+00:00"},{"kind":"uuid4","value":"5582bfaa-322c-4c0d-9cf1-0f52197fa3fb"}],"sql_ref":"insertAccountVouchers_3a01cf1"},
{"tx":"commit"},
{"rows":[[11,{"bytes":"NTU4MmJmYWEtMzIyYy00YzBkLTljZjEtMGY1MjE5N2ZhM2Zi"},"new-user-gift-voucher-config",9108,{"float":300},"op-user","new user registration gift","",{"time":"2026-11-13T16:56:19.098273Z"},2,{"clock_offset_us":-8972},{"clock_offset_us":-8972}]],"sql_ref":"selectAccountPresents_5fe34c6","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[26,"VC-2026-000001","user","new-user-gift-voucher-config","new-user",{"float":300},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2027-01-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-8972},{"clock_offset_us":-8972},"token","token gift","5582bfaa-322c-4c0d-9cf1-0f52197fa3fb"]],"sql_ref":"selectAccountVouchers_4ec89fd","columns_ref":"accountVouchersFields_694defa"}
]`,
			"ee": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[13,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.866267+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.866267+00:00"}],"sql_ref":"insertAccountActivities_3001b00"},
{"rows":[[16,{"float":0},null,null]],"sql_ref":"insertAccountUsers_5d7b5a5","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b7e7c2c"},
{"rows":[[16,"new-user-gift-voucher-config",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_599bedb","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_467178c","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[13,9108,"test_activity_9108","Test Activity 9108","active",{"time":"2026-11-13T15:49:03.866267Z"},{"time":"2026-11-14T16:49:03.866267Z"},null,300,null,300,0,2,1,0,0]],"sql_ref":"selectAccountActivities_b5d6995","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"bindings":[{"kind":"uuid4","value":"fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6"},{"kind":"timestamp","value":"2026-11-13 16:49:03.874491+00:00"}],"sql_ref":"insertAccountPresents_656530c"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_5bb824f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-370550702},{"clock_offset_us":-370550702}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"bindings":[{"kind":"uuid4","value":"fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6"},{"kind":"timestamp","value":"2026-11-13 16:49:03.877366+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_d524140"},
{"rows":[[7,null,null,null,{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.877366+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.877366+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertAccountSubscriptions_497c657","columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"bindings":[{"kind":"uuid4","value":"fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6"},{"kind":"timestamp","value":"2026-11-13 16:49:03.877366+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:03.877836+00:00"}],"sql_ref":"updateAccountSubscriptionBills_ddebee1"},
{"rows":[[9,7,"fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6","new-user-gift-voucher-config",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:49:03.877366Z"},{"time":"2026-12-13T16:49:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-13698},{"time":"2026-11-13T16:49:03.877836Z"}]],"sql_ref":"selectAccountSubscriptionBills_83b59cd","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_ea6493c","columns_ref":"licensesFields_c216326"},
{"rows":[[15,null,null,null,null,null,{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:03.877366+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:03+00:00"}],"sql_ref":"insertLicenses_825b3fe","columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[26,{"float":0},{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2027-01-14 15:59:59+00:00"},{"kind":"uuid4","value":"fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6"}],"sql_ref":"insertAccountVouchers_3a01cf1"},
{"tx":"commit"},
{"rows":[[11,{"bytes":"ZmE0OWIwZDAtNzQ5Zi00Y2U1LTg1YTktMTZhNWQzNmJiNGQ2"},"new-user-gift-voucher-config",9108,{"float":300},"op-user","new user registration gift","",{"time":"2026-11-13T16:49:03.874491Z"},2,{"clock_offset_us":-13698},{"clock_offset_us":-13698}]],"sql_ref":"selectAccountPresents_5fe34c6","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[26,"VC-2026-000001","user","new-user-gift-voucher-config","new-user",{"float":300},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2027-01-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-13698},{"clock_offset_us":-13698},"token","token gift","fa49b0d0-749f-4ce5-85a9-16a5d36bb4d6"]],"sql_ref":"selectAccountVouchers_4ec89fd","columns_ref":"accountVouchersFields_694defa"}
]`,
			"default": `[
{"columns":["id","description","valid_duration","voucher_compute_value","max_rewards_count_per_user","reward_release_day"],"rows":[[7,null,null,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.885747+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.885747+00:00"}],"sql_ref":"insertAccountActivities_3001b00"},
{"rows":[[6,{"float":0},null,null]],"sql_ref":"insertAccountUsers_5d7b5a5","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b7e7c2c"},
{"rows":[[6,"new-user-gift-voucher-config",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_599bedb","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_467178c","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[7,9108,"test_activity_9108","Test Activity 9108","active",{"time":"2026-11-13T15:54:03.885747Z"},{"time":"2026-11-14T16:54:03.885747Z"},null,300,null,300,0,2,1,0,0]],"sql_ref":"selectAccountActivities_b5d6995","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"bindings":[{"kind":"uuid4","value":"c849490e-5a4a-4a89-8627-cba2971c4308"},{"kind":"timestamp","value":"2026-11-13 16:54:03.892722+00:00"}],"sql_ref":"insertAccountPresents_656530c"},
{"rows":[],"sql_ref":"selectAccountSubscriptions_5bb824f","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-132014298},{"clock_offset_us":-132014298}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"bindings":[{"kind":"uuid4","value":"c849490e-5a4a-4a89-8627-cba2971c4308"},{"kind":"timestamp","value":"2026-11-13 16:54:03.89537+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"sql_ref":"insertAccountSubscriptionBills_d524140"},
{"rows":[[3,null,null,null,{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'new-user-gift-voucher-config', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 4, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.89537+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.89537+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 3, \"event_uuid\" = '{{uuid4}}', \"user_uuid\" = 'new-user-gift-voucher-config', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 4)","bindings":[{"kind":"uuid4","value":"c849490e-5a4a-4a89-8627-cba2971c4308"},{"kind":"timestamp","value":"2026-11-13 16:54:03.89537+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.89588+00:00"}]},
{"rows":[[4,3,"c849490e-5a4a-4a89-8627-cba2971c4308","new-user-gift-voucher-config",{"float":0},"paid","subscription_create",{"time":"2026-11-13T16:54:03.89537Z"},{"time":"2026-12-13T16:54:03Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":-8963},{"time":"2026-11-13T16:54:03.89588Z"}]],"sql_ref":"selectAccountSubscriptionBills_2d9600d","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_e842602","columns_ref":"licensesFields_c216326"},
{"rows":[[3,null,null,null,null,null,{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:3', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'new-user-gift-voucher-config', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:03.89537+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:03+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[6,{"float":0},{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2027-01-14 15:59:59+00:00"},{"kind":"uuid4","value":"c849490e-5a4a-4a89-8627-cba2971c4308"}],"sql_ref":"insertAccountVouchers_3a01cf1"},
{"tx":"commit"},
{"rows":[[5,{"bytes":"Yzg0OTQ5MGUtNWE0YS00YTg5LTg2MjctY2JhMjk3MWM0MzA4"},"new-user-gift-voucher-config",9108,{"float":300},"op-user","new user registration gift","",{"time":"2026-11-13T16:54:03.892722Z"},2,{"clock_offset_us":-8963},{"clock_offset_us":-8963}]],"sql_ref":"selectAccountPresents_5fe34c6","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[6,"VC-2026-000001","user","new-user-gift-voucher-config","new-user",{"float":300},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2027-01-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":-8963},{"clock_offset_us":-8963},"token","token gift","c849490e-5a4a-4a89-8627-cba2971c4308"]],"sql_ref":"selectAccountVouchers_4ec89fd","columns_ref":"accountVouchersFields_694defa"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentRejectsNonPositiveValidDuration": {
			"saas": `[
{"columns":["id","description","valid_duration","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[14,null,null,0,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:56:19.104431+00:00"},{"kind":"timestamp","value":"2026-11-14 16:56:19.104431+00:00"}],"sql_ref":"insertAccountActivities_431a0eb"},
{"rows":[[24,{"float":0},null,null]],"sql_ref":"insertAccountUsers_c843283","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_03fce21"},
{"rows":[[24,"new-user-zero-valid-duration",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_a7e3bd0","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_1e1dfbc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[14,9109,"test_activity_9109","Test Activity 9109","active",{"time":"2026-11-13T15:56:19.104431Z"},{"time":"2026-11-14T16:56:19.104431Z"},null,100,null,100,100,0,0,0,0]],"sql_ref":"selectAccountActivities_7619ff9","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_288cff1"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_36e2ada"}
]`,
			"ee": `[
{"columns":["id","description","valid_duration","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[14,null,null,0,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:49:03.881311+00:00"},{"kind":"timestamp","value":"2026-11-14 16:49:03.881311+00:00"}],"sql_ref":"insertAccountActivities_431a0eb"},
{"rows":[[17,{"float":0},null,null]],"sql_ref":"insertAccountUsers_c843283","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_03fce21"},
{"rows":[[17,"new-user-zero-valid-duration",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_a7e3bd0","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_1e1dfbc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[14,9109,"test_activity_9109","Test Activity 9109","active",{"time":"2026-11-13T15:49:03.881311Z"},{"time":"2026-11-14T16:49:03.881311Z"},null,100,null,100,100,0,0,0,0]],"sql_ref":"selectAccountActivities_7619ff9","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_288cff1"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_36e2ada"}
]`,
			"default": `[
{"columns":["id","description","valid_duration","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[8,null,null,0,0,0,0]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:54:03.898563+00:00"},{"kind":"timestamp","value":"2026-11-14 16:54:03.898563+00:00"}],"sql_ref":"insertAccountActivities_431a0eb"},
{"rows":[[7,{"float":0},null,null]],"sql_ref":"insertAccountUsers_c843283","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_03fce21"},
{"rows":[[7,"new-user-zero-valid-duration",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_a7e3bd0","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_1e1dfbc","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[8,9109,"test_activity_9109","Test Activity 9109","active",{"time":"2026-11-13T15:54:03.898563Z"},{"time":"2026-11-14T16:54:03.898563Z"},null,100,null,100,100,0,0,0,0]],"sql_ref":"selectAccountActivities_7619ff9","columns_ref":"accountActivitiesFields_d81965d"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountPresents_288cff1"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAccountVouchers_36e2ada"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentIsIdempotent": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[6,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9103, 'test_activity_9103', 'Test Activity 9103', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-14 05:00:00.009512+00:00"},{"kind":"timestamp","value":"2026-11-15 06:00:00.009512+00:00"}]},
{"rows":[[4,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '709877b4-bb45-5015-afec-c8dff68ea5e2', 5, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_742a567"},
{"rows":[[4,"709877b4-bb45-5015-afec-c8dff68ea5e2",{"float":5},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_e8445a1","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql_ref":"selectAccountPresents_add5de3","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[6,9103,"test_activity_9103","Test Activity 9103","active",{"time":"2026-11-14T05:00:00.009512Z"},{"time":"2026-11-15T06:00:00.009512Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9103)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', '709877b4-bb45-5015-afec-c8dff68ea5e2', 9103, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"8c982303-0ab4-46a6-831b-6e8aa8f0ea10"},{"kind":"timestamp","value":"2026-11-14 06:00:00.016557+00:00"}]},
{"rows":[],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-532477299},{"clock_offset_us":-532477299}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '{{uuid4}}', '709877b4-bb45-5015-afec-c8dff68ea5e2', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"8c982303-0ab4-46a6-831b-6e8aa8f0ea10"},{"kind":"timestamp","value":"2026-11-14 06:00:00.019009+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}]},
{"rows":[[2,null,null,null,{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '709877b4-bb45-5015-afec-c8dff68ea5e2', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 2, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.019009+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.019009+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 2, \"event_uuid\" = '{{uuid4}}', \"user_uuid\" = '709877b4-bb45-5015-afec-c8dff68ea5e2', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 2)","bindings":[{"kind":"uuid4","value":"8c982303-0ab4-46a6-831b-6e8aa8f0ea10"},{"kind":"timestamp","value":"2026-11-14 06:00:00.019009+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.019503+00:00"}]},
{"rows":[[2,2,"8c982303-0ab4-46a6-831b-6e8aa8f0ea10","709877b4-bb45-5015-afec-c8dff68ea5e2",{"float":0},"paid","subscription_create",{"time":"2026-11-14T06:00:00.019009Z"},{"time":"2026-12-14T06:00:00Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":3303},{"time":"2026-11-14T06:00:00.019503Z"}]],"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (id = 2)","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_518b639","columns_ref":"licensesFields_c216326"},
{"rows":[[2,null,null,null,null,null,{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:2', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '709877b4-bb45-5015-afec-c8dff68ea5e2', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.019009+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[3,{"float":0},{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', '709877b4-bb45-5015-afec-c8dff68ea5e2', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"8c982303-0ab4-46a6-831b-6e8aa8f0ea10"}]},
{"rows":[[3,"VC-2026-000001","user","709877b4-bb45-5015-afec-c8dff68ea5e2","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":3303},{"clock_offset_us":3303},"compute","compute gift","8c982303-0ab4-46a6-831b-6e8aa8f0ea10"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[4,{"float":0},{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', '709877b4-bb45-5015-afec-c8dff68ea5e2', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"8c982303-0ab4-46a6-831b-6e8aa8f0ea10"}]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_742a567"},
{"rows":[[4,"709877b4-bb45-5015-afec-c8dff68ea5e2",{"float":5},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_e8445a1","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[2,{"bytes":"OGM5ODIzMDMtMGFiNC00NmE2LTgzMWItNmU4YWE4ZjBlYTEw"},"709877b4-bb45-5015-afec-c8dff68ea5e2",9103,{"float":200},"op-user","new user registration gift","",{"time":"2026-11-14T06:00:00.016557Z"},2,{"clock_offset_us":3303},{"clock_offset_us":3303}]],"sql_ref":"selectAccountPresents_add5de3","columns_ref":"accountPresentsFields_496857d"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2')"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2')"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '709877b4-bb45-5015-afec-c8dff68ea5e2')"}
]`,
		},
		"TestAccountPresentStore_SendNewUserPresentUsesSubscriptionGuard": {
			"default": `[
{"columns":["id","description","valid_duration","max_rewards_count_per_user","reward_release_day"],"rows":[[7,null,null,0,0]],"sql":"INSERT INTO \"account_activities\" (\"id\", \"act_id\", \"act_code\", \"act_name\", \"status\", \"begin_at\", \"end_at\", \"description\", \"voucher_value\", \"valid_duration\", \"voucher_token_value\", \"voucher_compute_value\", \"valid_duration_month\", \"csglite_month\", \"max_rewards_count_per_user\", \"reward_release_day\") VALUES (DEFAULT, 9107, 'test_activity_9107', 'Test Activity 9107', 'active', '{{timestamp}}', '{{timestamp}}', DEFAULT, 100, DEFAULT, 100, 100, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"valid_duration\", \"max_rewards_count_per_user\", \"reward_release_day\"","bindings":[{"kind":"timestamp","value":"2026-11-14 05:00:00.023623+00:00"},{"kind":"timestamp","value":"2026-11-15 06:00:00.023623+00:00"}]},
{"rows":[[5,{"float":0},null,null]],"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('subscription:4:1c8f3cb6-1f3c-59ac-a516-0789456e1371', 0))"},
{"rows":[[5,"1c8f3cb6-1f3c-59ac-a516-0789456e1371",{"float":10},{"float":0},{"float":0},null,null]],"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = '1c8f3cb6-1f3c-59ac-a516-0789456e1371') FOR UPDATE","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[],"sql":"SELECT \"account_present\".\"id\", \"account_present\".\"event_uuid\", \"account_present\".\"user_uuid\", \"account_present\".\"activity_id\", \"account_present\".\"value\", \"account_present\".\"op_uid\", \"account_present\".\"op_desc\", \"account_present\".\"participant_uuid\", \"account_present\".\"expire_at\", \"account_present\".\"status\", \"account_present\".\"created_at\", \"account_present\".\"updated_at\" FROM \"account_presents\" AS \"account_present\" WHERE (user_uuid = '1c8f3cb6-1f3c-59ac-a516-0789456e1371' and activity_id = 9107) LIMIT 1","columns_ref":"accountPresentsFields_496857d"},
{"rows":[[7,9107,"test_activity_9107","Test Activity 9107","active",{"time":"2026-11-14T05:00:00.023623Z"},{"time":"2026-11-15T06:00:00.023623Z"},null,100,null,100,100,1,1,0,0]],"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 9107)","columns_ref":"accountActivitiesFields_d81965d"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"account_presents\" (\"id\", \"event_uuid\", \"user_uuid\", \"activity_id\", \"value\", \"op_uid\", \"op_desc\", \"participant_uuid\", \"expire_at\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{uuid4}}', '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 9107, 200, 'op-user', 'new user registration gift', '', '{{timestamp}}', 2, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"41fb73a2-e804-4cc1-953b-768bb7207738"},{"kind":"timestamp","value":"2026-11-14 06:00:00.031126+00:00"}]},
{"rows":[],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '1c8f3cb6-1f3c-59ac-a516-0789456e1371') AND (sku_type = 4) LIMIT 1","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,4,3900,1,"CSGLite 企业版月付订阅","csglite_sub_bymonth","month","CNY",2,"",null,{"float":1},0,"",1,-1,{"clock_offset_us":-532491387},{"clock_offset_us":-532491387}]],"sql_ref":"selectAccountPrices_1a7e74e","columns_ref":"accountPricesFields_a3a9d9b"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '{{uuid4}}', '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 0, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 1, 'csglite_sub_bymonth', 'new user registration gift', 4, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"41fb73a2-e804-4cc1-953b-768bb7207738"},{"kind":"timestamp","value":"2026-11-14 06:00:00.033348+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}]},
{"rows":[[3,null,null,null,{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 4, 1, 'csglite_sub_bymonth', 'active', 'op-user', '{{timestamp}}', DEFAULT, 3, '{{timestamp}}', '{{timestamp}}', 0, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.033348+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.033348+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}],"columns_ref":"accountSubscriptionsFields_14ac16d"},
{"affected":1,"sql":"UPDATE \"account_subscription_bills\" AS \"account_subscription_bill\" SET \"sub_id\" = 3, \"event_uuid\" = '{{uuid4}}', \"user_uuid\" = '1c8f3cb6-1f3c-59ac-a516-0789456e1371', \"amount_paid\" = 0, \"status\" = 'paid', \"reason\" = 'subscription_create', \"period_start\" = '{{timestamp}}', \"period_end\" = '{{timestamp}}', \"price_id\" = 1, \"resource_id\" = 'csglite_sub_bymonth', \"explain\" = 'new user registration gift', \"sku_type\" = 4, \"discount\" = 1, \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription_bill\".\"id\" = 3)","bindings":[{"kind":"uuid4","value":"41fb73a2-e804-4cc1-953b-768bb7207738"},{"kind":"timestamp","value":"2026-11-14 06:00:00.033348+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.033768+00:00"}]},
{"rows":[[3,3,"41fb73a2-e804-4cc1-953b-768bb7207738","1c8f3cb6-1f3c-59ac-a516-0789456e1371",{"float":0},"paid","subscription_create",{"time":"2026-11-14T06:00:00.033348Z"},{"time":"2026-12-14T06:00:00Z"},1,"csglite_sub_bymonth","new user registration gift",4,{"float":1},{"clock_offset_us":3902},{"time":"2026-11-14T06:00:00.033768Z"}]],"sql_ref":"selectAccountSubscriptionBills_7a2be4c","columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"rows":[],"sql_ref":"selectLicenses_e842602","columns_ref":"licensesFields_c216326"},
{"rows":[[3,null,null,null,null,null,{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'subscription:4:3', 'new-user', 'new-user@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 'subscription', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.033348+00:00"},{"kind":"timestamp","value":"2026-12-14 06:00:00+00:00"}],"columns_ref":"licensesFields_c0f6485"},
{"rows":[],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[5,{"float":0},{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'compute', 'compute gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"41fb73a2-e804-4cc1-953b-768bb7207738"}]},
{"rows":[[5,"VC-2026-000001","user","1c8f3cb6-1f3c-59ac-a516-0789456e1371","new-user",{"float":100},{"float":0},{"time":"2026-11-13T16:00:00Z"},{"time":"2026-12-14T15:59:59Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"new user registration gift","system","system",{"clock_offset_us":3902},{"clock_offset_us":3902},"compute","compute gift","41fb73a2-e804-4cc1-953b-768bb7207738"]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"columns":["id","used","created_at","updated_at"],"rows":[[6,{"float":0},{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', '1c8f3cb6-1f3c-59ac-a516-0789456e1371', 'new-user', 100, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'new user registration gift', 'system', 'system', DEFAULT, DEFAULT, 'token', 'token gift', '{{uuid4}}') RETURNING \"id\", \"used\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:00:00+00:00"},{"kind":"timestamp","value":"2026-12-14 15:59:59+00:00"},{"kind":"uuid4","value":"41fb73a2-e804-4cc1-953b-768bb7207738"}]},
{"tx":"commit"},
{"rows":[[3,"1c8f3cb6-1f3c-59ac-a516-0789456e1371",4,1,"csglite_sub_bymonth","active","op-user",{"time":"2026-11-14T06:00:00.033348Z"},null,3,{"time":"2026-11-14T06:00:00.033348Z"},{"time":"2026-12-14T06:00:00Z"},{"float":0},1,null,null,{"clock_offset_us":3902},{"clock_offset_us":3902}]],"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = '1c8f3cb6-1f3c-59ac-a516-0789456e1371') AND (sku_type = 4)","columns_ref":"accountSubscriptionsFields_7dcb678"}
]`,
		}},
})

// TestAccountPresentStore_SendNewUserPresentRejectsMixedSignVoucherValues
// covers a mixed-sign activity configuration (one positive type, one negative).
// The grant must be refused: issuing only the positive voucher while recording
// the sum of both would make the present and audit totals differ from the
// vouchers actually handed out.
func TestAccountPresentStore_SendNewUserPresentRejectsMixedSignVoucherValues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		tokenValue int64
		compValue  int64
	}{
		{name: "positive token and negative compute", tokenValue: 3000, compValue: -1000},
		{name: "negative token and positive compute", tokenValue: -1000, compValue: 3000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := tests.InitSQLMockDB(t, sqlFixturesAccountPresent)
			ctx := context.TODO()
			store := database.NewAccountPresentStoreWithDB(db)

			userUUID := fmt.Sprintf("new-user-mixed-%d", tc.tokenValue)
			activityID := int64(9200)
			now := time.Now()
			_, err := db.Core.NewInsert().Model(&database.AccountActivity{
				ActID:               activityID,
				ActCode:             fmt.Sprintf("test_activity_mixed_%d", tc.tokenValue),
				ActName:             "Mixed Sign Activity",
				Status:              types.ActivityStatusActive,
				BeginAt:             now.Add(-time.Hour),
				EndAt:               now.Add(24 * time.Hour),
				VoucherValue:        3000,
				VoucherTokenValue:   tc.tokenValue,
				VoucherComputeValue: tc.compValue,
				ValidDurationMonth:  1,
			}).Exec(ctx)
			require.NoError(t, err)
			_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
			require.NoError(t, err)

			awarded, err := store.SendNewUserPresent(ctx,
				newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
			require.ErrorIs(t, err, database.ErrActivityNotGrantable)
			require.False(t, awarded)

			// nothing may be written: no present, no voucher, no statement
			presentCount, err := db.Core.NewSelect().Model((*database.AccountPresent)(nil)).
				Where("user_uuid = ?", userUUID).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, presentCount)

			voucherCount, err := db.Core.NewSelect().Model((*database.AccountVoucher)(nil)).
				Where("target_uuid = ?", userUUID).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, voucherCount)

			statementCount, err := db.Core.NewSelect().Model((*database.AccountStatement)(nil)).
				Where("user_uuid = ?", userUUID).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, statementCount)
		})
	}
}

// TestAccountPresentStore_SendNewUserPresentGiftTotalMatchesIssuedVouchers
// pins the invariant the mixed-sign configuration used to break: the present
// total carries exactly the face value of the vouchers that were inserted,
// including when one type is configured as zero.
func TestAccountPresentStore_SendNewUserPresentGiftTotalMatchesIssuedVouchers(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesAccountPresent)
	ctx := context.TODO()
	store := database.NewAccountPresentStoreWithDB(db)

	userUUID := "new-user-token-only"
	activityID := int64(9201)
	now := time.Now()
	_, err := db.Core.NewInsert().Model(&database.AccountActivity{
		ActID:               activityID,
		ActCode:             "test_activity_token_only",
		ActName:             "Token Only Activity",
		Status:              types.ActivityStatusActive,
		BeginAt:             now.Add(-time.Hour),
		EndAt:               now.Add(24 * time.Hour),
		VoucherValue:        3000,
		VoucherTokenValue:   3000,
		VoucherComputeValue: 0,
		ValidDurationMonth:  1,
		CsgliteMonth:        1,
	}).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountUser{UserUUID: userUUID, Balance: 10}).Exec(ctx)
	require.NoError(t, err)

	awarded, err := store.SendNewUserPresent(ctx,
		newNewUserPresentGift(userUUID, activityID, 100, now, now.AddDate(0, 1, 0)))
	require.NoError(t, err)
	require.True(t, awarded)

	var present database.AccountPresent
	require.NoError(t, db.Core.NewSelect().Model(&present).
		Where("user_uuid = ? and activity_id = ?", userUUID, activityID).Scan(ctx))

	var vouchers []database.AccountVoucher
	require.NoError(t, db.Core.NewSelect().Model(&vouchers).
		Where("target_uuid = ?", userUUID).Scan(ctx))

	issuedTotal := 0.0
	for _, v := range vouchers {
		require.Positive(t, v.Total, "a zero-valued voucher must not be inserted")
		issuedTotal += v.Total
	}
	require.Equal(t, issuedTotal, present.Value,
		"the recorded gift total must equal the sum of the issued vouchers")

	statementCount, err := db.Core.NewSelect().Model((*database.AccountStatement)(nil)).
		Where("user_uuid = ?", userUUID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, statementCount, "a gift grants vouchers, not balance, so it writes no statement")
}
