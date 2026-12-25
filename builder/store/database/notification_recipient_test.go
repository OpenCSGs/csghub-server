package database_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

func TestUserStore_FindByNamespaceID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewUserStoreWithDB(db)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "users" AS "user"`,
		`namespace_id = 42`,
		`"user"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "uuid", "namespace_id"}).AddRow(int64(7), "user-uuid-7", int64(42)))

	user, err := store.FindByNamespaceID(context.Background(), 42)
	require.NoError(t, err)
	require.NotNil(t, user)
	require.Equal(t, int64(7), user.ID)
	require.Equal(t, "user-uuid-7", user.UUID)
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "users" AS "user"`,
		`namespace_id = 99`,
		`"user"."deleted_at" IS NULL`,
	)).WillReturnError(sql.ErrNoRows)

	missing, err := store.FindByNamespaceID(context.Background(), 99)
	require.Nil(t, missing)
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgStore_FindByNamespaceID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewOrgStoreWithDB(db, false)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "organizations" AS "organization"`,
		`organization.namespace_id = 55`,
		`"organization"."deleted_at" IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "path", "namespace_id"}).AddRow(int64(12), "acme", int64(55)))

	org, err := store.FindByNamespaceID(context.Background(), 55)
	require.NoError(t, err)
	require.NotNil(t, org)
	require.Equal(t, int64(12), org.ID)
	require.Equal(t, "acme", org.Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMemberStore_AdminUserUUIDsByOrganizationID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewMemberStoreWithDB(db)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT DISTINCT "u"."uuid"`,
		`FROM "members" AS "member"`,
		`JOIN users AS u ON u.id = member.user_id`,
		`member.organization_id = 12`,
		`member.role IN ('admin', 'owner')`,
		`u.deleted_at IS NULL`,
		`NOT u.login_frozen`,
		`u.account_status = 'active'`,
		`u.uuid <> ''`,
		`"member"."deleted_at" IS NULL`,
		`ORDER BY "u"."uuid" ASC`,
	)).WillReturnRows(sqlmock.NewRows([]string{"uuid"}).AddRow("admin-a").AddRow("admin-b"))

	uuids, err := store.AdminUserUUIDsByOrganizationID(context.Background(), 12)
	require.NoError(t, err)
	require.Equal(t, []string{"admin-a", "admin-b"}, uuids)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMemberStore_IsActiveMemberByUserUUID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewMemberStoreWithDB(db)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT EXISTS`,
		`FROM "members" AS "member"`,
		`JOIN users AS u ON u.id = member.user_id`,
		`member.organization_id = 12`,
		`u.uuid = 'member-uuid'`,
		`u.deleted_at IS NULL`,
		`NOT u.login_frozen`,
		`u.account_status = 'active'`,
		`"member"."deleted_at" IS NULL)`,
	)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	ok, err := store.IsActiveMemberByUserUUID(context.Background(), 12, "member-uuid")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, mock.ExpectationsWereMet())

	ok, err = store.IsActiveMemberByUserUUID(context.Background(), 12, " ")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestAccountUserStore_ClaimBalanceWarns(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountUserStoreWithDB(db)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET low_balance_warn_at = '2026-11-27 12:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1')`,
		`low_balance_warn_at IS NULL OR low_balance_warn_at = '0001-01-01 00:00:00+00:00' OR low_balance_warn_at < '2026-11-26 12:00:00+00:00'))`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))

	claimed, err := store.ClaimLowBalanceWarn(context.Background(), "org-ns-1", now, 24*time.Hour)
	require.NoError(t, err)
	require.True(t, claimed)

	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET low_balance_warn_at = '2026-11-27 12:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1')`,
		`low_balance_warn_at < '2026-11-26 12:00:00+00:00'))`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))

	claimed, err = store.ClaimLowBalanceWarn(context.Background(), "org-ns-1", now, 24*time.Hour)
	require.NoError(t, err)
	require.False(t, claimed)

	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET negative_balance_warn_at = '2026-11-27 12:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1')`,
		`negative_balance_warn_at IS NULL OR negative_balance_warn_at = '0001-01-01 00:00:00+00:00'))`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))

	claimed, err = store.ClaimNegativeBalanceWarn(context.Background(), "org-ns-1", now)
	require.NoError(t, err)
	require.True(t, claimed)

	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET negative_balance_warn_at = '2026-11-27 12:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1')`,
		`negative_balance_warn_at = '0001-01-01 00:00:00+00:00'))`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))

	claimed, err = store.ClaimNegativeBalanceWarn(context.Background(), "org-ns-1", now)
	require.NoError(t, err)
	require.False(t, claimed)

	prevWarnAt := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET low_balance_warn_at = '2026-11-01 00:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1') AND (low_balance_warn_at = '2026-11-27 12:00:00+00:00')`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.ReleaseLowBalanceWarnClaim(context.Background(), "org-ns-1", now, prevWarnAt))

	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_users" AS "account_user" SET negative_balance_warn_at = '0001-01-01 00:00:00+00:00'`,
		`WHERE (user_uuid = 'org-ns-1') AND (negative_balance_warn_at = '2026-11-27 12:00:00+00:00')`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, store.ReleaseNegativeBalanceWarnClaim(context.Background(), "org-ns-1", now))
	require.NoError(t, mock.ExpectationsWereMet())
}
