package database_test

import (
	"context"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
	"testing"
	"time"
)

func TestInvitationStorePendingCursor(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesInvitationCursor)

	ctx := context.Background()
	store := database.NewInvitationStoreWithDB(db)
	inviter := phase4UUID().String()
	require.NoError(t, store.CreateInvitation(ctx, inviter, "cursor-test"))
	for range 2 {
		_, err := store.CreateInvitationActivity(ctx, types.CreateInvitationActivityReq{InviterUUID: inviter, InviteCode: "cursor-test", InviteeUUID: phase4UUID().String(), InviteeName: "invitee", RegisterAt: time.Now()})
		require.NoError(t, err)
	}

	first, total, err := store.ListInvitationActivities(ctx, types.InvitationActivityFilter{
		Page: 1, Per: 1, InviterStatus: types.InvitationActivityStatusPending, OrderByID: true,
	})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, first, 1)
	_, err = db.Core.NewUpdate().Model((*database.InvitationActivity)(nil)).
		Set("inviter_status = ?", types.InvitationActivityStatusAwarded).
		Where("id = ?", first[0].ID).Exec(ctx)
	require.NoError(t, err)
	second, total, err := store.ListInvitationActivities(ctx, types.InvitationActivityFilter{
		Page: 1, Per: 1, InviterStatus: types.InvitationActivityStatusPending,
		BeforeID: first[0].ID, OrderByID: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, second, 1)
	require.Less(t, second[0].ID, first[0].ID)
}

// sqlFixturesInvitationCursor shares exact SQL and columns and decodes only the selected test.
var sqlFixturesInvitationCursor = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectInvitations_0728c68": `SELECT "invitation"."id", "invitation"."invite_code", "invitation"."user_uuid", "invitation"."invites", "invitation"."total_credit", "invitation"."pending_credit", "invitation"."created_at", "invitation"."updated_at" FROM "invitations" AS "invitation" WHERE (user_uuid = '2584a5dc-54b0-529d-87ff-bbe805ac33f0') FOR UPDATE NOWAIT`,
		"updateInvitations_2d38917": `UPDATE "invitations" AS "invitation" SET invites = invites + 1, pending_credit = pending_credit + 0, updated_at = now() WHERE (id = 1)`,
	},
	Columns: map[string][]string{
		"invitationActivitiesFields_1bb2be2": {"id", "invite_code", "inviter_uuid", "inviter_name", "invitee_uuid", "invitee_name", "register_at", "inviter_credit_amount", "invitee_credit_amount", "inviter_status", "invitee_status", "award_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestInvitationStorePendingCursor": {
			"default": `[
{"sql":"INSERT INTO \"invitations\" (\"id\", \"invite_code\", \"user_uuid\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cursor-test', '2584a5dc-54b0-529d-87ff-bbe805ac33f0', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"invites\", \"total_credit\", \"pending_credit\", \"created_at\", \"updated_at\"","columns":["id","invites","total_credit","pending_credit","created_at","updated_at"],"rows":[[1,0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]]},
{"tx":"begin"},
{"columns":["id","invite_code","user_uuid","invites","total_credit","pending_credit","created_at","updated_at"],"rows":[[1,"cursor-test","2584a5dc-54b0-529d-87ff-bbe805ac33f0",0,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]],"sql_ref":"selectInvitations_0728c68"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cursor-test', '2584a5dc-54b0-529d-87ff-bbe805ac33f0', '', '6a063757-e195-5e62-b458-a78adbac5e8e', 'invitee', '{{timestamp}}', 0, 0, 'pending', 'pending', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]]},
{"affected":1,"sql_ref":"updateInvitations_2d38917"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","invite_code","user_uuid","invites","total_credit","pending_credit","created_at","updated_at"],"rows":[[1,"cursor-test","2584a5dc-54b0-529d-87ff-bbe805ac33f0",1,{"float":0},{"float":0},{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]],"sql_ref":"selectInvitations_0728c68"},
{"sql":"SELECT \"account_activity\".\"id\", \"account_activity\".\"act_id\", \"account_activity\".\"act_code\", \"account_activity\".\"act_name\", \"account_activity\".\"status\", \"account_activity\".\"begin_at\", \"account_activity\".\"end_at\", \"account_activity\".\"description\", \"account_activity\".\"voucher_value\", \"account_activity\".\"valid_duration\", \"account_activity\".\"voucher_token_value\", \"account_activity\".\"voucher_compute_value\", \"account_activity\".\"valid_duration_month\", \"account_activity\".\"csglite_month\", \"account_activity\".\"max_rewards_count_per_user\", \"account_activity\".\"reward_release_day\" FROM \"account_activities\" AS \"account_activity\" WHERE (act_id = 1004)","columns":["id","act_id","act_code","act_name","status","begin_at","end_at","description","voucher_value","valid_duration","voucher_token_value","voucher_compute_value","valid_duration_month","csglite_month","max_rewards_count_per_user","reward_release_day"],"rows":[[1,1004,"inviter_credit","Inviter Credit","active",null,null,null,0,0,0,0,0,0,0,0]]},
{"sql":"INSERT INTO \"invitation_activities\" (\"id\", \"invite_code\", \"inviter_uuid\", \"inviter_name\", \"invitee_uuid\", \"invitee_name\", \"register_at\", \"inviter_credit_amount\", \"invitee_credit_amount\", \"inviter_status\", \"invitee_status\", \"award_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cursor-test', '2584a5dc-54b0-529d-87ff-bbe805ac33f0', '', 'd8c65c2b-b717-56d0-9e7a-af09e9ab5c2a', 'invitee', '{{timestamp}}', 0, 0, 'pending', 'pending', '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]]},
{"affected":1,"sql_ref":"updateInvitations_2d38917"},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (inviter_status = 'pending')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (inviter_status = 'pending') ORDER BY \"id\" DESC LIMIT 1","rows":[[2,"cursor-test","2584a5dc-54b0-529d-87ff-bbe805ac33f0","","d8c65c2b-b717-56d0-9e7a-af09e9ab5c2a","invitee",{"time":"2026-11-04T17:38:15.410403Z"},{"float":0},{"float":0},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"},
{"sql":"UPDATE \"invitation_activities\" AS \"invitation_activity\" SET inviter_status = 'awarded' WHERE (id = 2)","affected":1},
{"sql":"SELECT count(*) FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id < 2) AND (inviter_status = 'pending')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"invitation_activity\".\"id\", \"invitation_activity\".\"invite_code\", \"invitation_activity\".\"inviter_uuid\", \"invitation_activity\".\"inviter_name\", \"invitation_activity\".\"invitee_uuid\", \"invitation_activity\".\"invitee_name\", \"invitation_activity\".\"register_at\", \"invitation_activity\".\"inviter_credit_amount\", \"invitation_activity\".\"invitee_credit_amount\", \"invitation_activity\".\"inviter_status\", \"invitation_activity\".\"invitee_status\", \"invitation_activity\".\"award_at\", \"invitation_activity\".\"created_at\", \"invitation_activity\".\"updated_at\" FROM \"invitation_activities\" AS \"invitation_activity\" WHERE (id < 2) AND (inviter_status = 'pending') ORDER BY \"id\" DESC LIMIT 1","rows":[[1,"cursor-test","2584a5dc-54b0-529d-87ff-bbe805ac33f0","","6a063757-e195-5e62-b458-a78adbac5e8e","invitee",{"time":"2026-11-04T17:38:15.409083Z"},{"float":0},{"float":0},{"text":"pending"},{"text":"awarded"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:15.407454Z"},{"time":"2026-11-04T17:38:15.407454Z"}]],"columns_ref":"invitationActivitiesFields_1bb2be2"}
]`,
		},
	},
})
