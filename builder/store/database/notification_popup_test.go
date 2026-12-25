package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestGetUnNotifiedMessagesExcludesMutedTypes(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "notification_user_message_views" AS "notification_user_message_view"`,
		`user_uuid = 'user-a'`,
		`is_notified = FALSE`,
		`notification_type NOT IN ('system'))`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "notification_user_message_views" AS "notification_user_message_view"`,
		`user_uuid = 'user-a'`,
		`notification_type NOT IN ('system')`,
		`LIMIT 10`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, _, err := database.NewNotificationStoreWithDB(db).GetUnNotifiedMessages(context.Background(), "user-a", 10, []string{"system"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeSettingLocksExistingRow(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "notification_settings" AS "notification_setting" WHERE (user_uuid = 'user-a') FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"user_uuid", "email_address", "is_email_notification_enabled"}).
		AddRow("user-a", "keep@example.com", true))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "notification_settings" AS "notification_setting" SET`,
		`"email_address" = 'new@example.com'`,
		`WHERE ("notification_setting"."user_uuid" = 'user-a')`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := database.NewNotificationStoreWithDB(db).MergeSetting(context.Background(), "user-a", func(setting *database.NotificationSetting, isNew bool) error {
		require.False(t, isNew)
		require.Equal(t, "keep@example.com", setting.EmailAddress)
		setting.EmailAddress = "new@example.com"
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeSettingInsertsMissingRow(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "notification_settings" AS "notification_setting" WHERE (user_uuid = 'user-a') FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}))
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "notification_settings"`,
		`VALUES ('user-a'`,
		`"updated_at"`,
	)).WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}).AddRow("user-a"))
	mock.ExpectCommit()

	err := database.NewNotificationStoreWithDB(db).MergeSetting(context.Background(), "user-a", func(setting *database.NotificationSetting, isNew bool) error {
		require.True(t, isNew)
		require.Equal(t, "user-a", setting.UserUUID)
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeSettingRetriesUniqueInsertThenUpdates(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "notification_settings" AS "notification_setting" WHERE (user_uuid = 'user-a') FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}))
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "notification_settings"`,
		`VALUES ('user-a'`,
		`"updated_at"`,
	)).WillReturnError(&pgconn.PgError{Code: "23505"})
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "notification_settings" AS "notification_setting" WHERE (user_uuid = 'user-a') FOR UPDATE`,
	)).WillReturnRows(sqlmock.NewRows([]string{"user_uuid", "email_address"}).AddRow("user-a", "keep@example.com"))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "notification_settings" AS "notification_setting" SET`,
		`"email_address" = 'new@example.com'`,
		`WHERE ("notification_setting"."user_uuid" = 'user-a')`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := database.NewNotificationStoreWithDB(db).MergeSetting(context.Background(), "user-a", func(setting *database.NotificationSetting, isNew bool) error {
		if isNew {
			return nil
		}
		setting.EmailAddress = "new@example.com"
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
