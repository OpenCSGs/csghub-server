package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestCreateNotificationMessageForUsers(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesNotification)

	ns := database.NewNotificationStoreWithDB(db)

	notification := &database.NotificationMessage{
		MsgUUID:          "test_uuid_1",
		SenderUUID:       "test_sender",
		NotificationType: "test_type",
		Title:            "test_title",
		Summary:          "test_summary",
		Content:          "test_content",
		ActionURL:        "test_url",
		Priority:         1,
	}

	err := ns.CreateNotificationMessageForUsers(context.TODO(), notification, []string{"test_user_1", "test_user_2"})
	require.Nil(t, err)

	notificationMessages, total, err := ns.ListNotificationMessages(context.TODO(), database.ListNotificationsParams{
		UserUUID:         "test_user_1",
		NotificationType: "test_type",
		TitleKeyword:     "test_title",
		Page:             1,
		PageSize:         10,
		UnreadOnly:       false,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(notificationMessages))

	notificationMessages, total, err = ns.ListNotificationMessages(context.TODO(), database.ListNotificationsParams{
		UserUUID:         "test_user_2",
		NotificationType: "test_type",
		TitleKeyword:     "test_title",
		Page:             1,
		PageSize:         10,
		UnreadOnly:       false,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(notificationMessages))
}

// TestListNotifications checks message filters, ordering, pagination, JSON decoding, and empty pages.
func TestListNotifications(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		unread bool
		total  int
	}{{"all", false, 3}, {"unread", true, 1}, {"empty", false, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			parts := []string{`FROM "notification_user_message_views" AS "notification_user_message_view" WHERE (user_uuid = 'user-a') AND (expire_at > `, `) AND (notification_type ='system') AND (title ILIKE '%release%')`}
			if tc.unread {
				parts = append(parts, ` AND (read_at IS NULL OR read_at = '0001-01-01 00:00:00')`)
			}
			mock.ExpectQuery(mockSQLPattern(append([]string{"SELECT count(*) "}, parts...)...)).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.total))
			if tc.total > 0 {
				selectParts := append([]string{"SELECT"}, parts...)
				selectParts = append(selectParts, ` ORDER BY "priority" DESC, "created_at" DESC LIMIT 2 OFFSET 2`)
				mock.ExpectQuery(mockSQLPattern(selectParts...)).
					WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "title", "payload"}).AddRow(7, "user-a", "release", `{"version":"v1"}`))
			}
			got, total, err := database.NewNotificationStoreWithDB(db).ListNotificationMessages(context.Background(), database.ListNotificationsParams{UserUUID: "user-a", NotificationType: "system", TitleKeyword: "release", UnreadOnly: tc.unread, Page: 2, PageSize: 2})
			require.NoError(t, err)
			require.Equal(t, tc.total, total)
			if tc.total == 0 {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			require.Equal(t, "user-a", got[0].UserUUID)
			require.Equal(t, "v1", got[0].Payload["version"])
		})
	}
}

// TestGetSetting checks user lookup, duration/JSON mapping, and missing settings.
func TestGetSetting(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"user_uuid", "sub_notification_type", "email_address", "message_ttl", "is_email_notification_enabled"})
		if found {
			rows.AddRow("user-a", `["system"]`, "test@example.com", int64(24*time.Hour), true)
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "notification_settings" AS "notification_setting" WHERE (user_uuid = 'user-a')`,
		)).
			WillReturnRows(rows)
		got, err := database.NewNotificationStoreWithDB(db).GetSetting(context.Background(), "user-a")
		require.NoError(t, err)
		if !found {
			require.Nil(t, got)
			continue
		}
		require.Equal(t, []string{"system"}, got.SubNotificationType)
		require.Equal(t, 24*time.Hour, got.MessageTTL)
		require.True(t, got.IsEmailNotificationEnabled)
	}
}

// TestUpdateSetting checks user primary-key scope and affected-row validation.
func TestUpdateSetting(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{1, 0} {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "notification_settings" AS "notification_setting" SET`,
			`"is_email_notification_enabled" = FALSE`,
			`"email_address" = 'test@example.com'`,
			`WHERE ("notification_setting"."user_uuid" = 'user-a')`,
		)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		err := database.NewNotificationStoreWithDB(db).UpdateSetting(context.Background(), &database.NotificationSetting{UserUUID: "user-a", EmailAddress: "test@example.com"})
		if affected == 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestCreateSetting checks subscription serialization and insert error propagation.
func TestCreateSetting(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "notification_settings"`,
			`VALUES ('user-a', '["system"]', TRUE, 'test@example.com'`,
			`RETURNING`,
			`"updated_at"`,
		))
		if fail {
			query.WillReturnError(errors.New("insert failed"))
		} else {
			query.WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}).AddRow("user-a"))
		}
		err := database.NewNotificationStoreWithDB(db).CreateSetting(context.Background(), &database.NotificationSetting{UserUUID: "user-a", SubNotificationType: []string{"system"}, IsEmailNotificationEnabled: true, EmailAddress: "test@example.com", MessageTTL: 24 * time.Hour})
		if fail {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestGetUnreadCount checks user, unread, and expiration predicates on the aggregate.
func TestGetUnreadCount(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "notification_user_messages" AS "notification_user_message" WHERE (user_uuid = 'user-a') AND (read_at IS NULL OR read_at = '0001-01-01 00:00:00') AND (expire_at > `,
		`)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	got, err := database.NewNotificationStoreWithDB(db).GetUnreadCount(context.Background(), "user-a")
	require.NoError(t, err)
	require.Equal(t, int64(3), got)
}

// TestMarkAsRead checks owner-scoped mutations and propagates database failures.
func TestMarkAsRead(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(
			`UPDATE "notification_user_messages" AS "notification_user_message" SET read_at = `,
			` WHERE (user_uuid ='user-a') AND (id IN (7, 8))`,
		))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).MarkAsRead(context.Background(), "user-a", []int64{7, 8})
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestMarkAsUnread checks owner-scoped mutations and propagates database failures.
func TestMarkAsUnread(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(`UPDATE "notification_user_messages" AS "notification_user_message" SET read_at = NULL WHERE (user_uuid ='user-a') AND (id IN (7, 8))`))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).MarkAsUnread(context.Background(), "user-a", []int64{7, 8})
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestMarkAllAsRead checks owner-scoped mutations and propagates database failures.
func TestMarkAllAsRead(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(
			`UPDATE "notification_user_messages" AS "notification_user_message" SET read_at = `,
			` WHERE (user_uuid ='user-a') AND (read_at IS NULL OR read_at = '0001-01-01 00:00:00') AND (expire_at > `,
			`)`,
		))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).MarkAllAsRead(context.Background(), "user-a")
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestMarkAllAsUnread checks owner-scoped mutations and propagates database failures.
func TestMarkAllAsUnread(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(
			`UPDATE "notification_user_messages" AS "notification_user_message" SET read_at = NULL WHERE (user_uuid ='user-a') AND (read_at IS NOT NULL AND read_at != '0001-01-01 00:00:00') AND (expire_at > `,
			`)`,
		))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).MarkAllAsUnread(context.Background(), "user-a")
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestDeleteNotifications checks owner-scoped mutations and propagates database failures.
func TestDeleteNotifications(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(`DELETE FROM "notification_user_messages" AS "notification_user_message" WHERE (user_uuid ='user-a') AND (id IN (7, 8))`))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).DeleteNotifications(context.Background(), "user-a", []int64{7, 8})
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestDeleteAllNotifications checks owner-scoped mutations and propagates database failures.
func TestDeleteAllNotifications(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "notification_user_messages" AS "notification_user_message" WHERE (user_uuid ='user-a') AND (expire_at > `,
			`)`,
		))
		failure := errors.New("write failed")
		if fail {
			query.WillReturnError(failure)
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 2))
		}
		err := database.NewNotificationStoreWithDB(db).DeleteAllNotifications(context.Background(), "user-a")
		if fail {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
}

// sqlFixturesNotification shares exact SQL and columns and decodes only the selected test.
var sqlFixturesNotification = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"notificationSettingsFields_06e50bc":         {"user_uuid", "sub_notification_type", "is_email_notification_enabled", "email_address", "message_ttl", "is_sms_notification_enabled", "phone_number", "do_not_disturb_start", "do_not_disturb_end", "do_not_disturb_start_time", "do_not_disturb_end_time", "is_do_not_disturb_enabled", "reminder_style", "popup_mutes", "created_at", "updated_at"},
		"notificationUserMessageViewsFields_aab9c05": {"id", "msg_uuid", "notification_type", "sender_uuid", "summary", "title", "content", "template", "payload", "action_url", "priority", "user_uuid", "read_at", "is_notified", "expire_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestCreateNotificationMessageForUsers": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"notification_messages\" AS \"notification_message\" (\"id\", \"msg_uuid\", \"group_id\", \"notification_type\", \"sender_uuid\", \"summary\", \"title\", \"content\", \"template\", \"payload\", \"action_url\", \"priority\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test_uuid_1', '', 'test_type', 'test_sender', 'test_summary', 'test_title', 'test_content', '', 'null', 'test_url', 1, DEFAULT, DEFAULT) ON CONFLICT (msg_uuid) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:18.107901Z"},{"time":"2026-11-04T17:38:18.107901Z"}]]},
{"sql":"SELECT \"notification_setting\".\"user_uuid\", \"notification_setting\".\"sub_notification_type\", \"notification_setting\".\"is_email_notification_enabled\", \"notification_setting\".\"email_address\", \"notification_setting\".\"message_ttl\", \"notification_setting\".\"is_sms_notification_enabled\", \"notification_setting\".\"phone_number\", \"notification_setting\".\"do_not_disturb_start\", \"notification_setting\".\"do_not_disturb_end\", \"notification_setting\".\"do_not_disturb_start_time\", \"notification_setting\".\"do_not_disturb_end_time\", \"notification_setting\".\"is_do_not_disturb_enabled\", \"notification_setting\".\"reminder_style\", \"notification_setting\".\"popup_mutes\", \"notification_setting\".\"created_at\", \"notification_setting\".\"updated_at\" FROM \"notification_settings\" AS \"notification_setting\" WHERE (user_uuid = 'test_user_1')","columns_ref":"notificationSettingsFields_06e50bc"},
{"sql":"INSERT INTO \"notification_user_messages\" AS \"notification_user_message\" (\"id\", \"msg_uuid\", \"user_uuid\", \"read_at\", \"is_notified\", \"expire_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test_uuid_1', 'test_user_1', '0001-01-01 00:00:00+00:00', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT) ON CONFLICT (msg_uuid, user_uuid) DO NOTHING RETURNING \"id\", \"is_notified\", \"created_at\", \"updated_at\"","columns":["id","is_notified","created_at","updated_at"],"rows":[[1,false,{"time":"2026-11-04T17:38:18.107901Z"},{"time":"2026-11-04T17:38:18.107901Z"}]]},
{"sql":"SELECT \"notification_setting\".\"user_uuid\", \"notification_setting\".\"sub_notification_type\", \"notification_setting\".\"is_email_notification_enabled\", \"notification_setting\".\"email_address\", \"notification_setting\".\"message_ttl\", \"notification_setting\".\"is_sms_notification_enabled\", \"notification_setting\".\"phone_number\", \"notification_setting\".\"do_not_disturb_start\", \"notification_setting\".\"do_not_disturb_end\", \"notification_setting\".\"do_not_disturb_start_time\", \"notification_setting\".\"do_not_disturb_end_time\", \"notification_setting\".\"is_do_not_disturb_enabled\", \"notification_setting\".\"reminder_style\", \"notification_setting\".\"popup_mutes\", \"notification_setting\".\"created_at\", \"notification_setting\".\"updated_at\" FROM \"notification_settings\" AS \"notification_setting\" WHERE (user_uuid = 'test_user_2')","columns_ref":"notificationSettingsFields_06e50bc"},
{"sql":"INSERT INTO \"notification_user_messages\" AS \"notification_user_message\" (\"id\", \"msg_uuid\", \"user_uuid\", \"read_at\", \"is_notified\", \"expire_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test_uuid_1', 'test_user_2', '0001-01-01 00:00:00+00:00', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT) ON CONFLICT (msg_uuid, user_uuid) DO NOTHING RETURNING \"id\", \"is_notified\", \"created_at\", \"updated_at\"","columns":["id","is_notified","created_at","updated_at"],"rows":[[2,false,{"time":"2026-11-04T17:38:18.107901Z"},{"time":"2026-11-04T17:38:18.107901Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"notification_user_message_views\" AS \"notification_user_message_view\" WHERE (user_uuid = 'test_user_1') AND (expire_at > '{{timestamp}}') AND (notification_type ='test_type') AND (title ILIKE '%test_title%')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"notification_user_message_view\".\"id\", \"notification_user_message_view\".\"msg_uuid\", \"notification_user_message_view\".\"notification_type\", \"notification_user_message_view\".\"sender_uuid\", \"notification_user_message_view\".\"summary\", \"notification_user_message_view\".\"title\", \"notification_user_message_view\".\"content\", \"notification_user_message_view\".\"template\", \"notification_user_message_view\".\"payload\", \"notification_user_message_view\".\"action_url\", \"notification_user_message_view\".\"priority\", \"notification_user_message_view\".\"user_uuid\", \"notification_user_message_view\".\"read_at\", \"notification_user_message_view\".\"is_notified\", \"notification_user_message_view\".\"expire_at\", \"notification_user_message_view\".\"created_at\", \"notification_user_message_view\".\"updated_at\" FROM \"notification_user_message_views\" AS \"notification_user_message_view\" WHERE (user_uuid = 'test_user_1') AND (expire_at > '{{timestamp}}') AND (notification_type ='test_type') AND (title ILIKE '%test_title%') ORDER BY \"priority\" DESC, \"created_at\" DESC LIMIT 10","rows":[[1,"test_uuid_1","test_type","test_sender","test_summary","test_title","test_content","",{"text":"null"},"test_url",1,"test_user_1",{"time":"0001-01-01T00:00:00Z"},false,{"time":"2026-11-11T17:38:18.110191Z"},{"time":"2026-11-04T17:38:18.107901Z"},{"time":"2026-11-04T17:38:18.107901Z"}]],"columns_ref":"notificationUserMessageViewsFields_aab9c05"},
{"sql":"SELECT count(*) FROM \"notification_user_message_views\" AS \"notification_user_message_view\" WHERE (user_uuid = 'test_user_2') AND (expire_at > '{{timestamp}}') AND (notification_type ='test_type') AND (title ILIKE '%test_title%')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"notification_user_message_view\".\"id\", \"notification_user_message_view\".\"msg_uuid\", \"notification_user_message_view\".\"notification_type\", \"notification_user_message_view\".\"sender_uuid\", \"notification_user_message_view\".\"summary\", \"notification_user_message_view\".\"title\", \"notification_user_message_view\".\"content\", \"notification_user_message_view\".\"template\", \"notification_user_message_view\".\"payload\", \"notification_user_message_view\".\"action_url\", \"notification_user_message_view\".\"priority\", \"notification_user_message_view\".\"user_uuid\", \"notification_user_message_view\".\"read_at\", \"notification_user_message_view\".\"is_notified\", \"notification_user_message_view\".\"expire_at\", \"notification_user_message_view\".\"created_at\", \"notification_user_message_view\".\"updated_at\" FROM \"notification_user_message_views\" AS \"notification_user_message_view\" WHERE (user_uuid = 'test_user_2') AND (expire_at > '{{timestamp}}') AND (notification_type ='test_type') AND (title ILIKE '%test_title%') ORDER BY \"priority\" DESC, \"created_at\" DESC LIMIT 10","rows":[[2,"test_uuid_1","test_type","test_sender","test_summary","test_title","test_content","",{"text":"null"},"test_url",1,"test_user_2",{"time":"0001-01-01T00:00:00Z"},false,{"time":"2026-11-11T17:38:18.110697Z"},{"time":"2026-11-04T17:38:18.107901Z"},{"time":"2026-11-04T17:38:18.107901Z"}]],"columns_ref":"notificationUserMessageViewsFields_aab9c05"}
]`,
		},
	},
})
