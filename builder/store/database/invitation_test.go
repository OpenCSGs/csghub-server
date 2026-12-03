package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestInvitationStore_CreateInvitationActivity owns setup and SQL expectations for each selected scenario.
func TestInvitationStore_CreateInvitationActivity(t *testing.T) {
	sqlFixturesInvitation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesInvitation)

		store := database.NewInvitationStoreWithDB(db)

		ctx := context.Background()
		inviterUUID := phase4UUID().String()
		inviteeUUID := phase4UUID().String()
		inviteCode := "TEST123"
		now := time.Now()

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success", Run: func() {
			// Create invitation first
			err := store.CreateInvitation(ctx, inviterUUID, inviteCode)
			require.NoError(t, err)

			// Create invitation activity
			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         inviteeUUID,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				AwardAt:             now,
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Verify invitation activity was created
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, activity)
			require.Equal(t, inviterUUID, activity.InviterUUID)
			require.Equal(t, inviteeUUID, activity.InviteeUUID)
			require.Equal(t, "Test Invitee", activity.InviteeName)
			require.Equal(t, 100.0, activity.InviterCreditAmount)
			require.Equal(t, 50.0, activity.InviteeCreditAmount)
			require.Equal(t, types.InvitationActivityStatusPending, activity.InviterStatus)
			require.Equal(t, types.InvitationActivityStatusAwarded, activity.InviteeStatus)

			// Verify invitation was updated
			invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
			require.NoError(t, err)
			require.NotNil(t, invitation)
			require.Equal(t, int64(1), invitation.Invites)
			require.Equal(t, 100.0, invitation.PendingCredit)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "inviter not found", Run: func() {
			nonExistentInviter := phase4UUID().String()
			req := types.CreateInvitationActivityReq{
				InviterUUID:         nonExistentInviter,
				InviteCode:          inviteCode,
				InviteeUUID:         phase4UUID().String(),
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				AwardAt:             now,
			}

			_, err := store.CreateInvitationActivity(ctx, req)
			require.Error(t, err)
		}})

		return fixtureCases
	})
}

// TestInvitationStore_UpdateInviteeStatus owns setup and SQL expectations for each selected scenario.
func TestInvitationStore_UpdateInviteeStatus(t *testing.T) {
	sqlFixturesInvitation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesInvitation)

		store := database.NewInvitationStoreWithDB(db)

		ctx := context.Background()
		inviterUUID := phase4UUID().String()
		inviteeUUID := phase4UUID().String()
		inviteCode := "TEST123"
		now := time.Now()

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success", Run: func() {
			// Create invitation and activity
			err := store.CreateInvitation(ctx, inviterUUID, inviteCode)
			require.NoError(t, err)

			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         inviteeUUID,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				AwardAt:             time.Time{}, // No award time initially
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Update invitee status to failed
			err = store.UpdateInviteeStatus(ctx, inviteeUUID, types.InvitationActivityStatusFailed)
			require.NoError(t, err)

			// Verify status was updated
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, activity)
			require.Equal(t, types.InvitationActivityStatusFailed, activity.InviteeStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "inviter reward closed", Run: func() {
			require.NoError(t, store.CreateInvitation(ctx, inviterUUID, inviteCode))
			// The inviter activity is closed while the invitee activity still
			// grants, so the row starts with inviter_status=no_activity and
			// invitee_status=awarded. A failed invitee award must still be
			// recorded even though no inviter reward is pending.
			_, err := store.CreateInvitationActivity(ctx, types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         inviteeUUID,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				SkipInviterReward:   true,
			})
			require.NoError(t, err)

			require.NoError(t, store.UpdateInviteeStatus(ctx, inviteeUUID, types.InvitationActivityStatusFailed))

			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, activity)
			require.Equal(t, types.InvitationActivityStatusNoActivity, activity.InviterStatus)
			require.Equal(t, types.InvitationActivityStatusFailed, activity.InviteeStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "invitee not found", Run: func() {
			nonExistentUUID := phase4UUID().String()
			err := store.UpdateInviteeStatus(ctx, nonExistentUUID, types.InvitationActivityStatusFailed)
			require.NoError(t, err)
		}})

		return fixtureCases
	})
}

// TestInvitationStore_AwardCreditToInviter owns setup and SQL expectations for each selected scenario.
func TestInvitationStore_AwardCreditToInviter(t *testing.T) {
	sqlFixturesInvitation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesInvitation)

		store := database.NewInvitationStoreWithDB(db)

		ctx := context.Background()
		inviterUUID := phase4UUID().String()
		inviteeUUID := phase4UUID().String()
		inviteCode := "TEST123"
		now := time.Now()

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success", Run: func() {
			// Create invitation and activity
			err := store.CreateInvitation(ctx, inviterUUID, inviteCode)
			require.NoError(t, err)

			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         inviteeUUID,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				AwardAt:             time.Time{}, // No award time initially
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Get activity ID
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, activity)

			// Award credit to inviter
			err = store.AwardCreditToInviter(ctx, activity.ID)
			require.NoError(t, err)

			// Verify activity was updated
			updatedActivity, err := store.GetInvitationActivityByID(ctx, activity.ID)
			require.NoError(t, err)
			require.NotNil(t, updatedActivity)
			require.Equal(t, types.InvitationActivityStatusAwarded, updatedActivity.InviterStatus)
			require.False(t, updatedActivity.AwardAt.IsZero())

			// Verify invitation was updated
			invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
			require.NoError(t, err)
			require.NotNil(t, invitation)
			require.Equal(t, float64(0), invitation.PendingCredit) // Should be 0 after award
			require.Equal(t, 100.0, invitation.TotalCredit)        // Should be moved to total
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "activity not found", Run: func() {
			nonExistentID := int64(99999)
			err := store.AwardCreditToInviter(ctx, nonExistentID)
			require.NoError(t, err)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "already awarded", Run: func() {
			// Create another invitation and activity
			inviterUUID2 := phase4UUID().String()
			inviteeUUID2 := phase4UUID().String()
			inviteCode2 := "TEST456"

			err := store.CreateInvitation(ctx, inviterUUID2, inviteCode2)
			require.NoError(t, err)

			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID2,
				InviteCode:          inviteCode2,
				InviteeUUID:         inviteeUUID2,
				InviteeName:         "Test Invitee 2",
				RegisterAt:          now,
				InviterCreditAmount: 200.0,
				InviteeCreditAmount: 100.0,
				AwardAt:             now, // Already has award time
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Get activity ID
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID2)
			require.NoError(t, err)
			require.NotNil(t, activity)

			// Try to award credit again
			err = store.AwardCreditToInviter(ctx, activity.ID)
			require.NoError(t, err)
		}})

		return fixtureCases
	})
}

// TestInvitationStore_ExpireStaleInviterAward owns setup and SQL expectations for each selected scenario.
func TestInvitationStore_ExpireStaleInviterAward(t *testing.T) {
	sqlFixturesInvitation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesInvitation)

		store := database.NewInvitationStoreWithDB(db)

		ctx := context.Background()
		inviterUUID := phase4UUID().String()
		inviteeUUID := phase4UUID().String()
		inviteCode := "TEST123"
		now := time.Now()

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success", Run: func() {
			// Create invitation and activity
			err := store.CreateInvitation(ctx, inviterUUID, inviteCode)
			require.NoError(t, err)

			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         inviteeUUID,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
				AwardAt:             time.Time{}, // No award time initially
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Get activity ID
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, activity)

			// Expire the pending award
			err = store.ExpireStaleInviterAward(ctx, activity.ID)
			require.NoError(t, err)

			// Verify activity was updated
			updatedActivity, err := store.GetInvitationActivityByID(ctx, activity.ID)
			require.NoError(t, err)
			require.NotNil(t, updatedActivity)
			require.Equal(t, types.InvitationActivityStatusExpired, updatedActivity.InviterStatus)

			// Verify pending credit was released
			invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
			require.NoError(t, err)
			require.NotNil(t, invitation)
			require.Equal(t, float64(0), invitation.PendingCredit)
			require.Equal(t, float64(0), invitation.TotalCredit)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "activity not found", Run: func() {
			nonExistentID := int64(99999)
			err := store.ExpireStaleInviterAward(ctx, nonExistentID)
			require.NoError(t, err)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "already awarded is a no-op", Run: func() {
			// Create another invitation and activity
			inviterUUID2 := phase4UUID().String()
			inviteeUUID2 := phase4UUID().String()
			inviteCode2 := "TEST456"

			err := store.CreateInvitation(ctx, inviterUUID2, inviteCode2)
			require.NoError(t, err)

			req := types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID2,
				InviteCode:          inviteCode2,
				InviteeUUID:         inviteeUUID2,
				InviteeName:         "Test Invitee 2",
				RegisterAt:          now,
				InviterCreditAmount: 200.0,
				InviteeCreditAmount: 100.0,
				AwardAt:             time.Time{}, // No award time
			}

			_, err = store.CreateInvitationActivity(ctx, req)
			require.NoError(t, err)

			// Get activity ID
			activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID2)
			require.NoError(t, err)
			require.NotNil(t, activity)

			// Award first, then expiry must not change anything
			err = store.AwardCreditToInviter(ctx, activity.ID)
			require.NoError(t, err)
			err = store.ExpireStaleInviterAward(ctx, activity.ID)
			require.NoError(t, err)

			updatedActivity, err := store.GetInvitationActivityByID(ctx, activity.ID)
			require.NoError(t, err)
			require.NotNil(t, updatedActivity)
			require.Equal(t, types.InvitationActivityStatusAwarded, updatedActivity.InviterStatus)

			invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID2)
			require.NoError(t, err)
			require.NotNil(t, invitation)
			require.Equal(t, float64(0), invitation.PendingCredit)
			require.Equal(t, 200.0, invitation.TotalCredit)
		}})

		return fixtureCases
	})
}

// TestInvitationStore_ConcurrentMixedOperations checks independent award and status contracts.
func TestInvitationStore_ConcurrentMixedOperations(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesInvitation)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	store := database.NewInvitationStoreWithDB(db)

	ctx := context.Background()
	inviterUUID1 := fixtureUUID().String()
	inviterUUID2 := fixtureUUID().String()
	inviteeUUID1 := fixtureUUID().String()
	inviteeUUID2 := fixtureUUID().String()
	inviteCode1 := "TEST123"
	inviteCode2 := "TEST456"
	now := time.Now()

	// Create two invitations
	err := store.CreateInvitation(ctx, inviterUUID1, inviteCode1)
	require.NoError(t, err)
	err = store.CreateInvitation(ctx, inviterUUID2, inviteCode2)
	require.NoError(t, err)

	// Create activities for both invitations
	req1 := types.CreateInvitationActivityReq{
		InviterUUID:         inviterUUID1,
		InviteCode:          inviteCode1,
		InviteeUUID:         inviteeUUID1,
		InviteeName:         "Test Invitee 1",
		RegisterAt:          now,
		InviterCreditAmount: 100.0,
		InviteeCreditAmount: 50.0,
		AwardAt:             time.Time{},
	}

	req2 := types.CreateInvitationActivityReq{
		InviterUUID:         inviterUUID2,
		InviteCode:          inviteCode2,
		InviteeUUID:         inviteeUUID2,
		InviteeName:         "Test Invitee 2",
		RegisterAt:          now,
		InviterCreditAmount: 200.0,
		InviteeCreditAmount: 100.0,
		AwardAt:             time.Time{},
	}

	_, err = store.CreateInvitationActivity(ctx, req1)
	require.NoError(t, err)
	_, err = store.CreateInvitationActivity(ctx, req2)
	require.NoError(t, err)

	// Get activity IDs
	activity1, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID1)
	require.NoError(t, err)
	require.NotNil(t, activity1)

	activity2, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID2)
	require.NoError(t, err)
	require.NotNil(t, activity2)

	// Verify every operation deterministically instead of accepting partial race success.
	// The invitee outcome is independent of the inviter award timing: a failed
	// invitee reward is recorded before and after the inviter award is applied.
	require.NoError(t, store.UpdateInviteeStatus(ctx, inviteeUUID1, types.InvitationActivityStatusFailed))
	require.NoError(t, store.AwardCreditToInviter(ctx, activity1.ID))
	require.NoError(t, store.AwardCreditToInviter(ctx, activity2.ID))
	require.NoError(t, store.UpdateInviteeStatus(ctx, inviteeUUID2, types.InvitationActivityStatusFailed))

	// Verify both activities were processed correctly
	updatedActivity1, err := store.GetInvitationActivityByID(ctx, activity1.ID)
	require.NoError(t, err)
	require.NotNil(t, updatedActivity1)
	require.Equal(t, types.InvitationActivityStatusAwarded, updatedActivity1.InviterStatus)
	require.Equal(t, types.InvitationActivityStatusFailed, updatedActivity1.InviteeStatus)

	updatedActivity2, err := store.GetInvitationActivityByID(ctx, activity2.ID)
	require.NoError(t, err)
	require.NotNil(t, updatedActivity2)
	require.Equal(t, types.InvitationActivityStatusAwarded, updatedActivity2.InviterStatus)
	require.Equal(t, types.InvitationActivityStatusFailed, updatedActivity2.InviteeStatus)

	// Verify the full inviter credit transfer.
	invitation1, err := store.GetInvitationByUserUUID(ctx, inviterUUID1)
	require.NoError(t, err)
	require.NotNil(t, invitation1)
	require.Zero(t, invitation1.PendingCredit)
	require.Equal(t, 100.0, invitation1.TotalCredit)

	invitation2, err := store.GetInvitationByUserUUID(ctx, inviterUUID2)
	require.NoError(t, err)
	require.NotNil(t, invitation2)
	require.Zero(t, invitation2.PendingCredit)
	require.Equal(t, 200.0, invitation2.TotalCredit)
}

// TestInvitationStore_AwardMultipleActivitiesOnceEach checks business outcomes and ordered SQL calls with mocks.
func TestInvitationStore_AwardMultipleActivitiesOnceEach(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesInvitation)
	store := database.NewInvitationStoreWithDB(db)

	ctx := context.Background()
	inviterUUID := fixtureUUID().String()
	inviteCode := "TEST123"
	now := time.Now()

	// Create invitation with sufficient pending credit
	err := store.CreateInvitation(ctx, inviterUUID, inviteCode)
	require.NoError(t, err)

	// Add some pending credit to the invitation by directly updating the database
	// This ensures we have enough credit for multiple activities
	_, err = db.Core.NewUpdate().Model((*database.Invitation)(nil)).
		Where("user_uuid = ?", inviterUUID).
		Set("pending_credit = ?", 1000.0).
		Exec(ctx)
	require.NoError(t, err)

	// Create multiple activities for the same inviter
	// All activities share one inviter balance.
	const numActivities = 3
	var activityIDs []int64

	for i := 0; i < numActivities; i++ {
		inviteeUUID := fixtureUUID().String()
		req := types.CreateInvitationActivityReq{
			InviterUUID:         inviterUUID,
			InviteCode:          inviteCode,
			InviteeUUID:         inviteeUUID,
			InviteeName:         fmt.Sprintf("Test Invitee %d", i),
			RegisterAt:          now,
			InviterCreditAmount: 100.0,
			InviteeCreditAmount: 50.0,
			AwardAt:             time.Time{}, // No award time initially
		}

		_, err = store.CreateInvitationActivity(ctx, req)
		require.NoError(t, err)

		// Get activity ID
		activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
		require.NoError(t, err)
		require.NotNil(t, activity)
		activityIDs = append(activityIDs, activity.ID)
	}

	for _, id := range activityIDs {
		require.NoError(t, store.AwardCreditToInviter(ctx, id))
		require.NoError(t, store.AwardCreditToInviter(ctx, id))
	}
	// Verify the invitation was updated correctly
	invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
	require.NoError(t, err)
	require.NotNil(t, invitation)
	require.Equal(t, 300.0, invitation.TotalCredit)
	require.Equal(t, 1000.0, invitation.PendingCredit)
}

// TestInvitationStore_CreateInvitation checks invitation insert values and affected-row validation.
func TestInvitationStore_CreateInvitation(t *testing.T) {
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id"})
		if found {
			rows.AddRow(7)
		}
		mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "invitations"`,
			`VALUES (DEFAULT, 'TEST123', 'user-a'`,
			`RETURNING "id", "invites", "total_credit", "pending_credit", "created_at", "updated_at"`,
		)).
			WillReturnRows(rows)
		err := database.NewInvitationStoreWithDB(db).CreateInvitation(context.Background(), "user-a", "TEST123")
		if found {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}

// TestInvitationStore_GetInvitationByUserUUID checks lookup keys and nil results for unknown invitations.
func TestInvitationStore_GetInvitationByUserUUID(t *testing.T) {
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "user_uuid", "invite_code", "invites", "total_credit", "pending_credit"})
		if found {
			rows.AddRow(7, "user-a", "TEST123", 3, 20.5, 10.5)
		}
		mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "invitations" AS "invitation" WHERE (user_uuid = 'user-a')`)).WillReturnRows(rows)
		got, err := database.NewInvitationStoreWithDB(db).GetInvitationByUserUUID(context.Background(), "user-a")
		require.NoError(t, err)
		if !found {
			require.Nil(t, got)
			continue
		}
		require.Equal(t, "user-a", got.UserUUID)
		require.Equal(t, "TEST123", got.InviteCode)
		require.Equal(t, 20.5, got.TotalCredit)
		require.Equal(t, 10.5, got.PendingCredit)
	}
}

// TestInvitationStore_GetInvitationByInviteCode checks lookup keys and nil results for unknown invitations.
func TestInvitationStore_GetInvitationByInviteCode(t *testing.T) {
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "user_uuid", "invite_code", "invites", "total_credit", "pending_credit"})
		if found {
			rows.AddRow(7, "user-a", "TEST123", 3, 20.5, 10.5)
		}
		mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "invitations" AS "invitation" WHERE (invite_code = 'TEST123')`)).WillReturnRows(rows)
		got, err := database.NewInvitationStoreWithDB(db).GetInvitationByInviteCode(context.Background(), "TEST123")
		require.NoError(t, err)
		if !found {
			require.Nil(t, got)
			continue
		}
		require.Equal(t, "user-a", got.UserUUID)
		require.Equal(t, "TEST123", got.InviteCode)
		require.Equal(t, 20.5, got.TotalCredit)
		require.Equal(t, 10.5, got.PendingCredit)
	}
}

// TestInvitationStore_GetInvitationActivityByID checks activity lookup and nullable missing results.
func TestInvitationStore_GetInvitationActivityByID(t *testing.T) {
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "inviter_uuid", "invitee_uuid", "inviter_status", "invitee_status"})
		if found {
			rows.AddRow(7, "user-a", "invitee-a", "pending", "awarded")
		}
		mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "invitation_activities" AS "invitation_activity" WHERE (id = 7)`)).WillReturnRows(rows)
		got, err := database.NewInvitationStoreWithDB(db).GetInvitationActivityByID(context.Background(), 7)
		require.NoError(t, err)
		if !found {
			require.Nil(t, got)
			continue
		}
		require.Equal(t, int64(7), got.ID)
		require.Equal(t, "invitee-a", got.InviteeUUID)
		require.Equal(t, types.InvitationActivityStatusAwarded, got.InviteeStatus)
	}
}

// TestInvitationStore_GetInvitationActivityByInviteeUUID checks activity lookup and nullable missing results.
func TestInvitationStore_GetInvitationActivityByInviteeUUID(t *testing.T) {
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "inviter_uuid", "invitee_uuid", "inviter_status", "invitee_status"})
		if found {
			rows.AddRow(7, "user-a", "invitee-a", "pending", "awarded")
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "invitation_activities" AS "invitation_activity" WHERE (invitee_uuid = 'invitee-a') LIMIT 1`,
		)).
			WillReturnRows(rows)
		got, err := database.NewInvitationStoreWithDB(db).GetInvitationActivityByInviteeUUID(context.Background(), "invitee-a")
		require.NoError(t, err)
		if !found {
			require.Nil(t, got)
			continue
		}
		require.Equal(t, int64(7), got.ID)
		require.Equal(t, "invitee-a", got.InviteeUUID)
		require.Equal(t, types.InvitationActivityStatusAwarded, got.InviteeStatus)
	}
}

// TestInvitationStore_ListInvitationActivities checks optional filters, cursor, sort mode, and pagination.
func TestInvitationStore_ListInvitationActivities(t *testing.T) {
	for _, filtered := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		req := types.InvitationActivityFilter{Per: 2, Page: 2}
		scope := `FROM "invitation_activities" AS "invitation_activity"`
		order := ` ORDER BY "created_at" DESC LIMIT 2 OFFSET 2`
		if filtered {
			req.BeforeID = 100
			req.OrderByID = true
			req.InviterUUID = "user-a"
			req.InviterStatus = types.InvitationActivityStatusPending
			req.InviteeStatus = types.InvitationActivityStatusAwarded
			req.StartDate = "2026-01-01"
			req.EndDate = "2026-01-31"
			scope += ` WHERE (id < 100) AND (inviter_uuid = 'user-a') AND (inviter_status = 'pending') AND (invitee_status = 'awarded') AND (created_at >= '2026-01-01') AND (created_at <= '2026-01-31')`
			order = ` ORDER BY "id" DESC LIMIT 2 OFFSET 2`
		}
		mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
		mock.ExpectQuery(mockSQLPattern("SELECT", scope+order)).WillReturnRows(sqlmock.NewRows([]string{"id", "inviter_uuid"}).AddRow(7, "user-a"))
		got, total, err := database.NewInvitationStoreWithDB(db).ListInvitationActivities(context.Background(), req)
		require.NoError(t, err)
		require.Equal(t, 3, total)
		require.Len(t, got, 1)
		require.Equal(t, "user-a", got[0].InviterUUID)
	}
}

// TestInvitationStore_CreateInvitationActivityInviterRewardLimit proves the
// inviter activity's max_rewards_count_per_user caps only the inviter reward:
// the invitation above the limit is still recorded and only the inviter
// reward is skipped, while the invitee reward stays granted.
func TestInvitationStore_CreateInvitationActivityInviterRewardLimit(t *testing.T) {
	sqlFixturesInvitation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesInvitation)
		store := database.NewInvitationStoreWithDB(db)
		ctx := context.Background()
		now := time.Now()
		inviterUUID := phase4UUID().String()
		inviteeUUID := phase4UUID().String()
		secondInviteeUUID := phase4UUID().String()
		inviteCode := "LIMIT123"

		create := func(invitee string) (types.CreateInvitationActivityResult, error) {
			return store.CreateInvitationActivity(ctx, types.CreateInvitationActivityReq{
				InviterUUID:         inviterUUID,
				InviteCode:          inviteCode,
				InviteeUUID:         invitee,
				InviteeName:         "Test Invitee",
				RegisterAt:          now,
				InviterCreditAmount: 100.0,
				InviteeCreditAmount: 50.0,
			})
		}

		var fixtureCases []testutil.SQLFixtureCase
		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "limit reached", Run: func() {
			require.NoError(t, store.CreateInvitation(ctx, inviterUUID, inviteCode))

			first, err := create(inviteeUUID)
			require.NoError(t, err)
			require.False(t, first.InviterRewardLimitReached)

			// The second invitation is recorded without an inviter reward
			// because the inviter already holds the maximum number of
			// rewards; the caller is told so explicitly.
			second, err := create(secondInviteeUUID)
			require.NoError(t, err)
			require.True(t, second.InviterRewardLimitReached)

			invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
			require.NoError(t, err)
			require.NotNil(t, invitation)
			require.Equal(t, int64(2), invitation.Invites)
			require.Equal(t, 100.0, invitation.PendingCredit)

			capped, err := store.GetInvitationActivityByInviteeUUID(ctx, secondInviteeUUID)
			require.NoError(t, err)
			require.NotNil(t, capped)
			require.Equal(t, types.InvitationActivityStatusLimitReached, capped.InviterStatus)
			require.Equal(t, types.InvitationActivityStatusAwarded, capped.InviteeStatus)
		}})
		return fixtureCases
	})
}

// TestInvitationStore_CreateInvitationActivitySkipsClosedRewards proves a
// closed activity records the invitation for statistics but creates no pending
// credit and no releasable reward.
func TestInvitationStore_CreateInvitationActivitySkipsClosedRewards(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesInvitation)
	store := database.NewInvitationStoreWithDB(db)
	ctx := context.Background()
	now := time.Now()
	inviterUUID := fixtureUUID().String()
	inviteeUUID := fixtureUUID().String()
	inviteCode := "CLOSED1"

	require.NoError(t, store.CreateInvitation(ctx, inviterUUID, inviteCode))
	createResult, err := store.CreateInvitationActivity(ctx, types.CreateInvitationActivityReq{
		InviterUUID:         inviterUUID,
		InviteCode:          inviteCode,
		InviteeUUID:         inviteeUUID,
		InviteeName:         "Test Invitee",
		RegisterAt:          now,
		InviterCreditAmount: 100.0,
		InviteeCreditAmount: 50.0,
		SkipInviterReward:   true,
		SkipInviteeReward:   true,
	})
	require.NoError(t, err)
	require.False(t, createResult.InviterRewardLimitReached)

	activity, err := store.GetInvitationActivityByInviteeUUID(ctx, inviteeUUID)
	require.NoError(t, err)
	require.NotNil(t, activity)
	require.Equal(t, types.InvitationActivityStatusNoActivity, activity.InviterStatus)
	require.Equal(t, types.InvitationActivityStatusNoActivity, activity.InviteeStatus)

	invitation, err := store.GetInvitationByUserUUID(ctx, inviterUUID)
	require.NoError(t, err)
	require.NotNil(t, invitation)
	require.Equal(t, int64(1), invitation.Invites)
	require.Zero(t, invitation.PendingCredit)
}

// sqlFixturesInvitation shares exact SQL and columns and decodes only the selected test.
var sqlFixturesInvitation = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectInvitationActivities_d2006a1":    `SELECT "invitation_activity"."id", "invitation_activity"."invite_code", "invitation_activity"."inviter_uuid", "invitation_activity"."inviter_name", "invitation_activity"."invitee_uuid", "invitation_activity"."invitee_name", "invitation_activity"."register_at", "invitation_activity"."inviter_credit_amount", "invitation_activity"."invitee_credit_amount", "invitation_activity"."inviter_status", "invitation_activity"."invitee_status", "invitation_activity"."award_at", "invitation_activity"."created_at", "invitation_activity"."updated_at" FROM "invitation_activities" AS "invitation_activity" WHERE (id = 99999) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT`,
		"selectInvitationActivities_68d4c0c":    `SELECT "invitation_activity"."id", "invitation_activity"."invite_code", "invitation_activity"."inviter_uuid", "invitation_activity"."inviter_name", "invitation_activity"."invitee_uuid", "invitation_activity"."invitee_name", "invitation_activity"."register_at", "invitation_activity"."inviter_credit_amount", "invitation_activity"."invitee_credit_amount", "invitation_activity"."inviter_status", "invitation_activity"."invitee_status", "invitation_activity"."award_at", "invitation_activity"."created_at", "invitation_activity"."updated_at" FROM "invitation_activities" AS "invitation_activity" WHERE (id = 8) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT`,
		"updateInvitations_923278b":             `UPDATE "invitations" AS "invitation" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 3)`,
		"selectInvitations_39fe068":             `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = '4c30a2b6-3c65-5ab2-bccb-422f94fff433') FOR UPDATE NOWAIT`,
		"selectInvitations_8546e19":             `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = '06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6') FOR UPDATE NOWAIT`,
		"selectInvitationActivities_8df0db5":    `SELECT "invitation_activity"."id", "invitation_activity"."invite_code", "invitation_activity"."inviter_uuid", "invitation_activity"."inviter_name", "invitation_activity"."invitee_uuid", "invitation_activity"."invitee_name", "invitation_activity"."register_at", "invitation_activity"."inviter_credit_amount", "invitation_activity"."invitee_credit_amount", "invitation_activity"."inviter_status", "invitation_activity"."invitee_status", "invitation_activity"."award_at", "invitation_activity"."created_at", "invitation_activity"."updated_at" FROM "invitation_activities" AS "invitation_activity" WHERE (id = 3) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT`,
		"updateInvitationActivities_c20ddaa":    `UPDATE "invitation_activities" AS "invitation_activity" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 3)`,
		"selectInvitations_edc6201":             `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = '73f7b874-c870-504c-bc01-c7f0e86de537') FOR UPDATE NOWAIT`,
		"updateInvitations_e84c9ef":             `UPDATE "invitations" AS "invitation" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 1)`,
		"selectInvitationActivities_ae277f0":    `SELECT "invitation_activity"."id", "invitation_activity"."invite_code", "invitation_activity"."inviter_uuid", "invitation_activity"."inviter_name", "invitation_activity"."invitee_uuid", "invitation_activity"."invitee_name", "invitation_activity"."register_at", "invitation_activity"."inviter_credit_amount", "invitation_activity"."invitee_credit_amount", "invitation_activity"."inviter_status", "invitation_activity"."invitee_status", "invitation_activity"."award_at", "invitation_activity"."created_at", "invitation_activity"."updated_at" FROM "invitation_activities" AS "invitation_activity" WHERE (id = 1) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT`,
		"updateInvitations_cab14bc":             `UPDATE "invitations" AS "invitation" SET pending_credit = pending_credit - 100, total_credit = total_credit + 100, updated_at = now() WHERE (id = 1)`,
		"selectInvitationActivities_0d04d2d":    `SELECT "invitation_activity"."id", "invitation_activity"."invite_code", "invitation_activity"."inviter_uuid", "invitation_activity"."inviter_name", "invitation_activity"."invitee_uuid", "invitation_activity"."invitee_name", "invitation_activity"."register_at", "invitation_activity"."inviter_credit_amount", "invitation_activity"."invitee_credit_amount", "invitation_activity"."inviter_status", "invitation_activity"."invitee_status", "invitation_activity"."award_at", "invitation_activity"."created_at", "invitation_activity"."updated_at" FROM "invitation_activities" AS "invitation_activity" WHERE (id = 2) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT`,
		"selectInvitations_42192e5_casec21aad9": `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = '6687436e-7cf1-57a6-9dd0-94a2a2fa6108') FOR UPDATE NOWAIT`,
		"selectInvitations_715b54f_case91cb9d4": `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = 'e5624108-69eb-56d5-b6aa-35799722abda') FOR UPDATE NOWAIT`,
		"selectInvitations_da65144_caseed1d715": `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = 'aa7db1ae-231a-5b23-ad0d-826421dc5177') FOR UPDATE NOWAIT`,
	},
	Columns: map[string][]string{
		"invitationsFields_be0eeef":          {"id", "invites", "total_credit", "pending_credit", "created_at", "updated_at"},
		"invitationsFields_d54a1a7":          {"id", "invite_code", "user_uuid", "invites", "total_credit", "pending_credit", "created_at", "updated_at"},
		"invitationActivitiesFields_1bb2be2": {"id", "invite_code", "inviter_uuid", "inviter_name", "invitee_uuid", "invitee_name", "register_at", "inviter_credit_amount", "invitee_credit_amount", "inviter_status", "invitee_status", "award_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestInvitationStore_AwardCreditToInviter/success": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '6687436e-7cf1-57a6-9dd0-94a2a2fa6108', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[4,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"rows":[[4,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"sql_ref":"selectInvitations_42192e5_casec21aad9","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '6687436e-7cf1-57a6-9dd0-94a2a2fa6108', '', '2931692f-e5a9-542d-ac62-cd461f5f85c6', 'Test Invitee', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 4)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '2931692f-e5a9-542d-ac62-cd461f5f85c6') LIMIT 1","rows":[[5,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108","","2931692f-e5a9-542d-ac62-cd461f5f85c6","Test Invitee",{"time":"2026-11-04T17:38:15.514415Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 5) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT","rows":[[5,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108","","2931692f-e5a9-542d-ac62-cd461f5f85c6","Test Invitee",{"time":"2026-11-04T17:38:15.514415Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 5)","affected":1},
{"rows":[[4,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108",1,{"float":0},{"float":100},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"sql_ref":"selectInvitations_42192e5_casec21aad9","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = pending_credit - 100, total_credit = total_credit + 100, updated_at = now() WHERE (id = 4)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 5)","rows":[[5,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108","","2931692f-e5a9-542d-ac62-cd461f5f85c6","Test Invitee",{"time":"2026-11-04T17:38:15.514415Z"},{"float":100},{"float":50},{"text":"awarded"},{"text":"awarded"},{"time":"2026-11-04T17:38:15.51822Z"},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '6687436e-7cf1-57a6-9dd0-94a2a2fa6108')","rows":[[4,"TEST123","6687436e-7cf1-57a6-9dd0-94a2a2fa6108",1,{"float":100},{"float":0},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_AwardCreditToInviter/activity_not_found": {
			"default": `[
{"tx":"begin"},
{"sql_ref":"selectInvitationActivities_d2006a1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"}
]`,
		},
		"TestInvitationStore_AwardCreditToInviter/already_awarded": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', '5ec6e2ce-7e33-5341-a277-fefbbc21a54f', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[5,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '5ec6e2ce-7e33-5341-a277-fefbbc21a54f') FOR UPDATE NOWAIT","rows":[[5,"TEST456","5ec6e2ce-7e33-5341-a277-fefbbc21a54f",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', '5ec6e2ce-7e33-5341-a277-fefbbc21a54f', '', '143e5d13-2b35-5de1-a387-349ea43c40ce', 'Test Invitee 2', '{{timestamp}}', 200, 100, 'pending', 'awarded', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 200, updated_at = now() WHERE (id = 5)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '143e5d13-2b35-5de1-a387-349ea43c40ce') LIMIT 1","rows":[[6,"TEST456","5ec6e2ce-7e33-5341-a277-fefbbc21a54f","","143e5d13-2b35-5de1-a387-349ea43c40ce","Test Invitee 2",{"time":"2026-11-04T17:38:15.514415Z"},{"float":200},{"float":100},{"text":"pending"},{"text":"awarded"},{"time":"2026-11-04T17:38:15.514415Z"},{"time":"2026-11-04T17:38:15.513888Z"},{"time":"2026-11-04T17:38:15.513888Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 6) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"}
]`,
		},
		"TestInvitationStore_CreateInvitationActivity/success": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '5292cfc4-c3b4-584f-9d8a-af16ad54ddba', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[2,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '5292cfc4-c3b4-584f-9d8a-af16ad54ddba') FOR UPDATE NOWAIT","rows":[[2,"TEST123","5292cfc4-c3b4-584f-9d8a-af16ad54ddba",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]],"columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '5292cfc4-c3b4-584f-9d8a-af16ad54ddba', '', 'a909b3ab-8b1f-5ab4-a13b-cbe513b20a16', 'Test Invitee', '{{timestamp}}', 100, 50, 'pending', 'awarded', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 2)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'a909b3ab-8b1f-5ab4-a13b-cbe513b20a16') LIMIT 1","rows":[[3,"TEST123","5292cfc4-c3b4-584f-9d8a-af16ad54ddba","","a909b3ab-8b1f-5ab4-a13b-cbe513b20a16","Test Invitee",{"time":"2026-11-04T17:38:15.441471Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"2026-11-04T17:38:15.441471Z"},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '5292cfc4-c3b4-584f-9d8a-af16ad54ddba')","rows":[[2,"TEST123","5292cfc4-c3b4-584f-9d8a-af16ad54ddba",1,{"float":0},{"float":100},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]],"columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_CreateInvitationActivity/inviter_not_found": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '04dfe8ec-f1cc-5161-a064-01a7e29ae1ab') FOR UPDATE NOWAIT","columns_ref":"invitationsFields_d54a1a7"},
{"tx":"rollback"}
]`,
		},
		"TestInvitationStore_ExpireStaleInviterAward/success": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', 'e5624108-69eb-56d5-b6aa-35799722abda', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[6,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"rows":[[6,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"sql_ref":"selectInvitations_715b54f_case91cb9d4","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', 'e5624108-69eb-56d5-b6aa-35799722abda', '', 'fd423180-d211-5068-8867-ef0ac0224d29', 'Test Invitee', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 6)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'fd423180-d211-5068-8867-ef0ac0224d29') LIMIT 1","rows":[[7,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda","","fd423180-d211-5068-8867-ef0ac0224d29","Test Invitee",{"time":"2026-11-04T17:38:15.552928Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 7) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT","rows":[[7,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda","","fd423180-d211-5068-8867-ef0ac0224d29","Test Invitee",{"time":"2026-11-04T17:38:15.552928Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'expired', updated_at = now() WHERE (id = 7)","affected":1},
{"rows":[[6,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda",1,{"float":0},{"float":100},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"sql_ref":"selectInvitations_715b54f_case91cb9d4","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = pending_credit - 100, updated_at = now() WHERE (id = 6)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 7)","rows":[[7,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda","","fd423180-d211-5068-8867-ef0ac0224d29","Test Invitee",{"time":"2026-11-04T17:38:15.552928Z"},{"float":100},{"float":50},{"text":"expired"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'e5624108-69eb-56d5-b6aa-35799722abda')","rows":[[6,"TEST123","e5624108-69eb-56d5-b6aa-35799722abda",1,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_ExpireStaleInviterAward/activity_not_found": {
			"default": `[
{"tx":"begin"},
{"sql_ref":"selectInvitationActivities_d2006a1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"}
]`,
		},
		"TestInvitationStore_ExpireStaleInviterAward/already_awarded_is_a_no-op": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', 'aa7db1ae-231a-5b23-ad0d-826421dc5177', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[7,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"rows":[[7,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"sql_ref":"selectInvitations_da65144_caseed1d715","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', 'aa7db1ae-231a-5b23-ad0d-826421dc5177', '', 'e19a1885-0d9e-5231-9977-9ef1b74b9bb2', 'Test Invitee 2', '{{timestamp}}', 200, 100, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 200, updated_at = now() WHERE (id = 7)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'e19a1885-0d9e-5231-9977-9ef1b74b9bb2') LIMIT 1","rows":[[8,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177","","e19a1885-0d9e-5231-9977-9ef1b74b9bb2","Test Invitee 2",{"time":"2026-11-04T17:38:15.552928Z"},{"float":200},{"float":100},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"rows":[[8,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177","","e19a1885-0d9e-5231-9977-9ef1b74b9bb2","Test Invitee 2",{"time":"2026-11-04T17:38:15.552928Z"},{"float":200},{"float":100},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"sql_ref":"selectInvitationActivities_68d4c0c","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 8)","affected":1},
{"rows":[[7,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177",1,{"float":0},{"float":200},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"sql_ref":"selectInvitations_da65144_caseed1d715","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = pending_credit - 200, total_credit = total_credit + 200, updated_at = now() WHERE (id = 7)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectInvitationActivities_68d4c0c","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 8)","rows":[[8,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177","","e19a1885-0d9e-5231-9977-9ef1b74b9bb2","Test Invitee 2",{"time":"2026-11-04T17:38:15.552928Z"},{"float":200},{"float":100},{"text":"awarded"},{"text":"awarded"},{"time":"2026-11-04T17:38:15.560042Z"},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'aa7db1ae-231a-5b23-ad0d-826421dc5177')","rows":[[7,"TEST456","aa7db1ae-231a-5b23-ad0d-826421dc5177",1,{"float":200},{"float":0},{"time":"2026-11-04T17:38:15.552308Z"},{"time":"2026-11-04T17:38:15.552308Z"}]],"columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_UpdateInviteeStatus/success": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '69eabbfa-5b32-5c1f-bb37-5c649159af04', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[3,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '69eabbfa-5b32-5c1f-bb37-5c649159af04') FOR UPDATE NOWAIT","rows":[[3,"TEST123","69eabbfa-5b32-5c1f-bb37-5c649159af04",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '69eabbfa-5b32-5c1f-bb37-5c649159af04', '', 'b1247573-0e22-5922-926d-4b968bb5d591', 'Test Invitee', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]]},
{"affected":1,"sql_ref":"updateInvitations_923278b"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'b1247573-0e22-5922-926d-4b968bb5d591')","rows":[[4,"TEST123","69eabbfa-5b32-5c1f-bb37-5c649159af04","","b1247573-0e22-5922-926d-4b968bb5d591","Test Invitee",{"time":"2026-11-04T17:38:15.476515Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET invitee_status = 'failed', updated_at = now() WHERE (id = 4)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'b1247573-0e22-5922-926d-4b968bb5d591') LIMIT 1","rows":[[4,"TEST123","69eabbfa-5b32-5c1f-bb37-5c649159af04","","b1247573-0e22-5922-926d-4b968bb5d591","Test Invitee",{"time":"2026-11-04T17:38:15.476515Z"},{"float":100},{"float":50},{"text":"pending"},{"text":"failed"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"}
]`,
		},
		"TestInvitationStore_UpdateInviteeStatus/invitee_not_found": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'f95ca7ae-93dc-54f9-b9af-769373b56fe8')","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"}
]`,
		},
		"TestInvitationStore_ConcurrentMixedOperations": {
			"default": `[
{"rows":[[3,0,{"float":0},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '4c30a2b6-3c65-5ab2-bccb-422f94fff433', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns_ref":"invitationsFields_be0eeef"},
{"rows":[[4,0,{"float":0},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', '06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433",0,{"float":0},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql_ref":"selectInvitations_39fe068","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '4c30a2b6-3c65-5ab2-bccb-422f94fff433', '', 'f80f7acf-d8e9-5178-b131-7e6b30b7f805', 'Test Invitee 1', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 05:30:57.166857+00:00"}]},
{"affected":1,"sql_ref":"updateInvitations_923278b"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6",0,{"float":0},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql_ref":"selectInvitations_8546e19","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST456', '06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6', '', 'b676e3e2-4472-5d47-8fd2-594060e5d1c7', 'Test Invitee 2', '{{timestamp}}', 200, 100, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 05:30:57.166857+00:00"}]},
{"affected":1,"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 200, updated_at = now() WHERE (id = 4)"},
{"tx":"commit"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433","","f80f7acf-d8e9-5178-b131-7e6b30b7f805","Test Invitee 1",{"time":"2026-11-14T05:30:57.166857Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'f80f7acf-d8e9-5178-b131-7e6b30b7f805') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6","","b676e3e2-4472-5d47-8fd2-594060e5d1c7","Test Invitee 2",{"time":"2026-11-14T05:30:57.166857Z"},{"float":200},{"float":100},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'b676e3e2-4472-5d47-8fd2-594060e5d1c7') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433","","f80f7acf-d8e9-5178-b131-7e6b30b7f805","Test Invitee 1",{"time":"2026-11-14T05:30:57.166857Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'f80f7acf-d8e9-5178-b131-7e6b30b7f805')","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET invitee_status = 'failed', updated_at = now() WHERE (id = 3)"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433","","f80f7acf-d8e9-5178-b131-7e6b30b7f805","Test Invitee 1",{"time":"2026-11-14T05:30:57.166857Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"ZmFpbGVk"},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql_ref":"selectInvitationActivities_8df0db5","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 05:30:57.184025+00:00"}],"sql_ref":"updateInvitationActivities_c20ddaa"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433",1,{"float":0},{"float":100},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql_ref":"selectInvitations_39fe068","columns_ref":"invitationsFields_d54a1a7"},
{"affected":1,"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = pending_credit - 100, total_credit = total_credit + 100, updated_at = now() WHERE (id = 3)"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6","","b676e3e2-4472-5d47-8fd2-594060e5d1c7","Test Invitee 2",{"time":"2026-11-14T05:30:57.166857Z"},{"float":200},{"float":100},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 4) AND (inviter_status = 'pending') AND (award_at IS NULL or award_at = '0001-01-01 00:00:00') FOR UPDATE NOWAIT","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 4)","bindings":[{"kind":"timestamp","value":"2026-11-14 05:30:57.185166+00:00"}]},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6",1,{"float":0},{"float":200},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql_ref":"selectInvitations_8546e19","columns_ref":"invitationsFields_d54a1a7"},
{"affected":1,"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = pending_credit - 200, total_credit = total_credit + 200, updated_at = now() WHERE (id = 4)"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6","","b676e3e2-4472-5d47-8fd2-594060e5d1c7","Test Invitee 2",{"time":"2026-11-14T05:30:57.166857Z"},{"float":200},{"float":100},{"bytes":"YXdhcmRlZA=="},{"bytes":"YXdhcmRlZA=="},{"time":"2026-11-14T05:30:57.185166Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = 'b676e3e2-4472-5d47-8fd2-594060e5d1c7')","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET invitee_status = 'failed', updated_at = now() WHERE (id = 4)","affected":1},
{"tx":"commit"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433","","f80f7acf-d8e9-5178-b131-7e6b30b7f805","Test Invitee 1",{"time":"2026-11-14T05:30:57.166857Z"},{"float":100},{"float":50},{"bytes":"YXdhcmRlZA=="},{"bytes":"ZmFpbGVk"},{"time":"2026-11-14T05:30:57.184025Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 3)","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6","","b676e3e2-4472-5d47-8fd2-594060e5d1c7","Test Invitee 2",{"time":"2026-11-14T05:30:57.166857Z"},{"float":200},{"float":100},{"bytes":"YXdhcmRlZA=="},{"bytes":"ZmFpbGVk"},{"time":"2026-11-14T05:30:57.185166Z"},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id = 4)","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"rows":[[3,"TEST123","4c30a2b6-3c65-5ab2-bccb-422f94fff433",1,{"float":100},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '4c30a2b6-3c65-5ab2-bccb-422f94fff433')","columns_ref":"invitationsFields_d54a1a7"},
{"rows":[[4,"TEST456","06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6",1,{"float":200},{"float":0},{"clock_offset_us":6374},{"clock_offset_us":6374}]],"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '06486b7b-9d4a-5abb-a4ec-20a9cd3a97e6')","columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_AwardMultipleActivitiesOnceEach": {
			"default": `[
{"rows":[[1,0,{"float":0},{"float":0},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '73f7b874-c870-504c-bc01-c7f0e86de537', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns_ref":"invitationsFields_be0eeef"},
{"affected":1,"sql":"UPDATE \"invitations\" AS \"invitation\" SET pending_credit = 1000 WHERE (user_uuid = '73f7b874-c870-504c-bc01-c7f0e86de537')"},
{"tx":"begin"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",0,{"float":0},{"float":1000},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '73f7b874-c870-504c-bc01-c7f0e86de537', '', '6ee018e5-f57a-5fed-8e04-250a9d3550d7', 'Test Invitee 0', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.292449+00:00"}]},
{"affected":1,"sql_ref":"updateInvitations_e84c9ef"},
{"tx":"commit"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","6ee018e5-f57a-5fed-8e04-250a9d3550d7","Test Invitee 0",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '6ee018e5-f57a-5fed-8e04-250a9d3550d7') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",1,{"float":0},{"float":1100},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '73f7b874-c870-504c-bc01-c7f0e86de537', '', '5b04f23e-0eb1-5372-af17-5145b89d4495', 'Test Invitee 1', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.292449+00:00"}]},
{"affected":1,"sql_ref":"updateInvitations_e84c9ef"},
{"tx":"commit"},
{"rows":[[2,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","5b04f23e-0eb1-5372-af17-5145b89d4495","Test Invitee 1",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '5b04f23e-0eb1-5372-af17-5145b89d4495') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",2,{"float":0},{"float":1200},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '73f7b874-c870-504c-bc01-c7f0e86de537', '', '8eb4d7d4-ac80-51bd-bdca-78841e0ef31b', 'Test Invitee 2', '{{timestamp}}', 100, 50, 'pending', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.292449+00:00"}]},
{"affected":1,"sql_ref":"updateInvitations_e84c9ef"},
{"tx":"commit"},
{"rows":[[3,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","8eb4d7d4-ac80-51bd-bdca-78841e0ef31b","Test Invitee 2",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '8eb4d7d4-ac80-51bd-bdca-78841e0ef31b') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"begin"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","6ee018e5-f57a-5fed-8e04-250a9d3550d7","Test Invitee 0",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitationActivities_ae277f0","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.303492+00:00"}]},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",3,{"float":0},{"float":1300},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"affected":1,"sql_ref":"updateInvitations_cab14bc"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[],"sql_ref":"selectInvitationActivities_ae277f0","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[2,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","5b04f23e-0eb1-5372-af17-5145b89d4495","Test Invitee 1",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitationActivities_0d04d2d","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded', award_at = '{{timestamp}}', updated_at = now() WHERE (id = 2)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.305016+00:00"}]},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",3,{"float":100},{"float":1200},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"affected":1,"sql_ref":"updateInvitations_cab14bc"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[],"sql_ref":"selectInvitationActivities_0d04d2d","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537","","8eb4d7d4-ac80-51bd-bdca-78841e0ef31b","Test Invitee 2",{"time":"2026-11-14T06:00:00.292449Z"},{"float":100},{"float":50},{"bytes":"cGVuZGluZw=="},{"bytes":"YXdhcmRlZA=="},{"time":"0001-01-01T00:00:00Z"},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitationActivities_8df0db5","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.306313+00:00"}],"sql_ref":"updateInvitationActivities_c20ddaa"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",3,{"float":200},{"float":1100},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql_ref":"selectInvitations_edc6201","columns_ref":"invitationsFields_d54a1a7"},
{"affected":1,"sql_ref":"updateInvitations_cab14bc"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[],"sql_ref":"selectInvitationActivities_8df0db5","columns_ref":"invitationActivitiesFields_1bb2be2"},
{"tx":"commit"},
{"rows":[[1,"TEST123","73f7b874-c870-504c-bc01-c7f0e86de537",3,{"float":300},{"float":1000},{"clock_offset_us":3419},{"clock_offset_us":3419}]],"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '73f7b874-c870-504c-bc01-c7f0e86de537')","columns_ref":"invitationsFields_d54a1a7"}
]`,
		},
		"TestInvitationStore_CreateInvitationActivityInviterRewardLimit/limit_reached": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'LIMIT123', 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns_ref":"invitationsFields_be0eeef","rows":[[1,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a') FOR UPDATE NOWAIT","columns_ref":"invitationsFields_d54a1a7","rows":[[1,"LIMIT123","f35d8e6e-3f67-5a9d-9259-f676f0b32c3a",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,1,0]]},
{"sql":"SELECT count(*) FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (inviter_uuid = 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a') AND (inviter_status IN ('pending', 'awarded'))","columns":["count"],"rows":[[0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'LIMIT123', 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a', '', '9f5b670c-efaa-5620-b07b-a934435e053a', 'Test Invitee', '{{timestamp}}', 100, 50, 'pending', 'awarded', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 100, updated_at = now() WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a') FOR UPDATE NOWAIT","columns_ref":"invitationsFields_d54a1a7","rows":[[1,"LIMIT123","f35d8e6e-3f67-5a9d-9259-f676f0b32c3a",1,{"float":0},{"float":100},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,1,0]]},
{"sql":"SELECT count(*) FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (inviter_uuid = 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a') AND (inviter_status IN ('pending', 'awarded'))","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'LIMIT123', 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a', '', '842cb9b7-9629-590e-9784-9a03b75a6c55', 'Test Invitee', '{{timestamp}}', 0, 50, 'limit_reached', 'awarded', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 0, updated_at = now() WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'f35d8e6e-3f67-5a9d-9259-f676f0b32c3a')","columns_ref":"invitationsFields_d54a1a7","rows":[[1,"LIMIT123","f35d8e6e-3f67-5a9d-9259-f676f0b32c3a",2,{"float":0},{"float":100},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '842cb9b7-9629-590e-9784-9a03b75a6c55') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2","rows":[[3,"LIMIT123","f35d8e6e-3f67-5a9d-9259-f676f0b32c3a","","842cb9b7-9629-590e-9784-9a03b75a6c55","Test Invitee",{"time":"2026-11-04T17:38:15.440873Z"},{"float":0},{"float":50},{"text":"limit_reached"},{"text":"awarded"},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]}
]`,
		},
		"TestInvitationStore_CreateInvitationActivitySkipsClosedRewards": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'CLOSED1', 'a8d612cc-667f-5e69-b8c5-a75a2618c316', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns_ref":"invitationsFields_be0eeef","rows":[[1,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'a8d612cc-667f-5e69-b8c5-a75a2618c316') FOR UPDATE NOWAIT","columns_ref":"invitationsFields_d54a1a7","rows":[[1,"CLOSED1","a8d612cc-667f-5e69-b8c5-a75a2618c316",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'CLOSED1', 'a8d612cc-667f-5e69-b8c5-a75a2618c316', '', '1dc723ff-af63-5bde-b7be-f3f9ec764ed5', 'Test Invitee', '{{timestamp}}', 0, 50, 'no_activity', 'no_activity', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 0, updated_at = now() WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '1dc723ff-af63-5bde-b7be-f3f9ec764ed5') LIMIT 1","columns_ref":"invitationActivitiesFields_1bb2be2","rows":[[2,"CLOSED1","a8d612cc-667f-5e69-b8c5-a75a2618c316","","1dc723ff-af63-5bde-b7be-f3f9ec764ed5","Test Invitee",{"time":"2026-11-04T17:38:15.440873Z"},{"float":0},{"float":50},{"text":"no_activity"},{"text":"no_activity"},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = 'a8d612cc-667f-5e69-b8c5-a75a2618c316')","columns_ref":"invitationsFields_d54a1a7","rows":[[1,"CLOSED1","a8d612cc-667f-5e69-b8c5-a75a2618c316",1,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.440873Z"},{"time":"2026-11-04T17:38:15.440873Z"}]]}
]`,
		},
		"TestInvitationStore_UpdateInviteeStatus/inviter_reward_closed": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '99f28904-8477-572e-84c6-c43994fc0c54', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","rows":[[3,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationsFields_be0eeef"},
{"tx":"begin"},
{"sql":"SELECT \"invitation\".\"id\", \"invitation\".\"invite_code\", \"invitation\".\"user_uuid\", \"invitation\".\"invites\", \"invitation\".\"total_credit\", \"invitation\".\"pending_credit\", \"invitation\".\"created_at\", \"invitation\".\"updated_at\" FROM \"invitations\" AS \"invitation\" WHERE (user_uuid = '99f28904-8477-572e-84c6-c43994fc0c54') FOR UPDATE NOWAIT","rows":[[3,"TEST123","99f28904-8477-572e-84c6-c43994fc0c54",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationsFields_d54a1a7"},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TEST123', '99f28904-8477-572e-84c6-c43994fc0c54', '', '2aef00ed-9d15-5c72-8380-7f39e62425f7', 'Test Invitee', '{{timestamp}}', 0, 50, 'no_activity', 'awarded', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]]},
{"sql":"UPDATE \"invitations\" AS \"invitation\" SET invites = invites + 1, pending_credit = pending_credit + 0, updated_at = now() WHERE (id = 3)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '2aef00ed-9d15-5c72-8380-7f39e62425f7')","rows":[[4,"TEST123","99f28904-8477-572e-84c6-c43994fc0c54","","2aef00ed-9d15-5c72-8380-7f39e62425f7","Test Invitee",{"time":"2026-11-04T17:38:15.476515Z"},{"float":0},{"float":50},{"text":"no_activity"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET invitee_status = 'failed', updated_at = now() WHERE (id = 4)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (invitee_uuid = '2aef00ed-9d15-5c72-8380-7f39e62425f7') LIMIT 1","rows":[[4,"TEST123","99f28904-8477-572e-84c6-c43994fc0c54","","2aef00ed-9d15-5c72-8380-7f39e62425f7","Test Invitee",{"time":"2026-11-04T17:38:15.476515Z"},{"float":0},{"float":50},{"text":"no_activity"},{"text":"failed"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.475886Z"},{"time":"2026-11-04T17:38:15.475886Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"}
]`,
		},
	},
})
