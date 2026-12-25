package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func createTestVoucher(targetUUID string, total float64) *database.AccountVoucher {
	return &database.AccountVoucher{
		TargetType: database.UserNamespace,
		TargetUUID: targetUUID,
		TargetName: "testuser",
		Total:      total,
		BeginDate:  time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		EndDate:    time.Date(2024, 12, 31, 23, 59, 59, 0, time.UTC),
		Status:     types.VoucherStatusPending,
		Notes:      "test notes",
		IssueUUID:  "admin-uuid",
		IssueName:  "admin",
	}
}

// TestAccountVoucherStore_ListVoucherCandidates checks account Voucher Store List Voucher Candidates with isolated SQL expectations.
func TestAccountVoucherStore_ListVoucherCandidates(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesAccountVoucher)
	ctx := context.Background()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		mutate   func(*database.AccountVoucher)
		eligible bool
	}{
		{"active token", func(v *database.AccountVoucher) {}, true},
		{"started pending", func(v *database.AccountVoucher) { v.Status = types.VoucherStatusPending }, true},
		{"universal", func(v *database.AccountVoucher) { v.VoucherType = types.VoucherTypeUniversal }, true},
		{"begin boundary", func(v *database.AccountVoucher) { v.BeginDate = now }, true},
		{"future", func(v *database.AccountVoucher) { v.BeginDate = now.Add(time.Second) }, false},
		{"end boundary", func(v *database.AccountVoucher) { v.EndDate = now }, false},
		{"revoked", func(v *database.AccountVoucher) { v.Status = types.VoucherStatusRevoked }, false},
		{"expired status", func(v *database.AccountVoucher) { v.Status = types.VoucherStatusExpired }, false},
		{"exhausted", func(v *database.AccountVoucher) { v.Used = -10 }, false},
		{"positive used exhausted", func(v *database.AccountVoucher) { v.Used = 10 }, false},
		{"compute candidate", func(v *database.AccountVoucher) { v.VoucherType = types.VoucherTypeCompute }, true},
		{"unknown type candidate", func(v *database.AccountVoucher) { v.VoucherType = "future" }, true},
		{"other namespace", func(v *database.AccountVoucher) { v.TargetUUID = "other" }, false},
	}
	var expected []string
	for _, tc := range tests {
		v := createTestVoucher("voucher-perf-test", 10)
		v.VoucherNo = "perf-" + tc.name
		v.VoucherType = types.VoucherTypeToken
		v.Status = types.VoucherStatusActive
		v.BeginDate, v.EndDate = now.Add(-time.Hour), now.Add(time.Hour)
		tc.mutate(v)
		_, err := db.Core.NewInsert().Model(v).Exec(ctx)
		require.NoError(t, err)
		if tc.eligible {
			expected = append(expected, v.VoucherNo)
		}
	}
	vouchers, err := database.NewAccountVoucherStoreWithDB(db).ListVoucherCandidates(ctx, "voucher-perf-test", now)
	require.NoError(t, err)
	var actual []string
	for _, v := range vouchers {
		actual = append(actual, v.VoucherNo)
	}
	require.ElementsMatch(t, expected, actual)
}

func TestAccountVoucherStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountVoucher)

	ctx := context.TODO()

	store := database.NewAccountVoucherStoreWithDB(db)
	voucher := createTestVoucher("user-uuid-1", 100.0)

	result, err := store.Create(ctx, *voucher)
	require.Nil(t, err)
	require.NotNil(t, result)
	require.NotEmpty(t, result.VoucherNo)
	require.Equal(t, types.VoucherStatusPending, result.Status)
	require.Equal(t, "user-uuid-1", result.TargetUUID)
	require.Equal(t, 100.0, result.Total)
}

func TestAccountVoucherStore_GenVoucherNo(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountVoucher)

	ctx := context.TODO()

	store := database.NewAccountVoucherStoreWithDB(db)

	v1 := createTestVoucher("user-uuid-10", 100.0)
	created1, err := store.Create(ctx, *v1)
	require.Nil(t, err)
	require.Regexp(t, `VC-\d{4}-\d{6}`, created1.VoucherNo)

	v2 := createTestVoucher("user-uuid-10", 200.0)
	created2, err := store.Create(ctx, *v2)
	require.Nil(t, err)
	require.Regexp(t, `VC-\d{4}-\d{6}`, created2.VoucherNo)
	require.NotEqual(t, created1.VoucherNo, created2.VoucherNo)
}

// TestAccountVoucherStore_GetByID checks lookup keys, decoded fields, and missing-row errors.
func TestAccountVoucherStore_GetByID(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "voucher_no", "target_uuid", "total", "used", "status"})
		if found {
			rows.AddRow(7, "VC-2026-000007", "user-a", 100.5, 20.5, "active")
		}
		mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "account_vouchers" AS "account_voucher" WHERE (id = 7)`)).WillReturnRows(rows)
		got, err := database.NewAccountVoucherStoreWithDB(db).GetByID(context.Background(), 7)
		if !found {
			require.Error(t, err)
			require.Nil(t, got)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, int64(7), got.ID)
		require.Equal(t, "user-a", got.TargetUUID)
		require.Equal(t, 100.5, got.Total)
		require.Equal(t, types.VoucherStatusActive, got.Status)
	}
}

// TestAccountVoucherStore_GetByVoucherNo checks lookup keys, decoded fields, and missing-row errors.
func TestAccountVoucherStore_GetByVoucherNo(t *testing.T) {
	t.Parallel()
	for _, found := range []bool{true, false} {
		db, mock := newMockStoreDB(t)
		rows := sqlmock.NewRows([]string{"id", "voucher_no", "target_uuid", "total", "used", "status"})
		if found {
			rows.AddRow(7, "VC-2026-000007", "user-a", 100.5, 20.5, "active")
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "account_vouchers" AS "account_voucher" WHERE (voucher_no = 'VC-2026-000007')`,
		)).
			WillReturnRows(rows)
		got, err := database.NewAccountVoucherStoreWithDB(db).GetByVoucherNo(context.Background(), "VC-2026-000007")
		if !found {
			require.Error(t, err)
			require.Nil(t, got)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, int64(7), got.ID)
		require.Equal(t, "user-a", got.TargetUUID)
		require.Equal(t, 100.5, got.Total)
		require.Equal(t, types.VoucherStatusActive, got.Status)
	}
}

// TestAccountVoucherStore_Update checks changed amounts and notes remain scoped by primary key.
func TestAccountVoucherStore_Update(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "account_vouchers" AS "account_voucher" SET`,
		`"total" = 500`,
		`"notes" = 'updated notes'`,
		`WHERE ("account_voucher"."id" = 7)`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	got, err := database.NewAccountVoucherStoreWithDB(db).Update(context.Background(), database.AccountVoucher{ID: 7, Total: 500, Notes: "updated notes"})
	require.NoError(t, err)
	require.Equal(t, 500.0, got.Total)
	require.Equal(t, "updated notes", got.Notes)
}

// TestAccountVoucherStore_UpdateStatus checks status updates return the database snapshot.
func TestAccountVoucherStore_UpdateStatus(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`UPDATE "account_vouchers" AS "account_voucher" SET status = 'active', updated_at =`,
		`WHERE (id = 7) RETURNING *`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "total"}).AddRow(7, "active", 100.0))
	got, err := database.NewAccountVoucherStoreWithDB(db).UpdateStatus(context.Background(), 7, types.VoucherStatusActive)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	require.Equal(t, types.VoucherStatusActive, got.Status)
	require.Equal(t, 100.0, got.Total)
}

// TestAccountVoucherStore_Delete checks ID-scoped deletion and database errors.
func TestAccountVoucherStore_Delete(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		query := mock.ExpectExec(mockSQLPattern(`DELETE FROM "account_vouchers" AS "account_voucher" WHERE (id = 7)`))
		if fail {
			query.WillReturnError(errors.New("delete failed"))
		} else {
			query.WillReturnResult(sqlmock.NewResult(0, 1))
		}
		err := database.NewAccountVoucherStoreWithDB(db).Delete(context.Background(), 7)
		if fail {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestAccountVoucherStore_List checks combined filters, trimmed search, and pagination on count and data queries.
func TestAccountVoucherStore_List(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	filter := types.VoucherFilter{Type: "general", Name: "gift", BatchNo: "batch-1", TargetType: "user", Search: " Alice ", Per: 2, Page: 2}
	scope := `FROM "account_vouchers" AS "account_voucher" WHERE (voucher_type = 'general') AND (voucher_name LIKE '%gift%') AND (batch_no = 'batch-1') AND (target_type = 'user') AND (LOWER(voucher_no) LIKE LOWER('%Alice%') OR LOWER(target_name) LIKE LOWER('%Alice%'))`
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		scope+` ORDER BY "id" DESC LIMIT 2 OFFSET 2`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "target_name"}).AddRow(7, "Alice"))
	got, total, err := database.NewAccountVoucherStoreWithDB(db).List(context.Background(), filter)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, got, 1)
	require.Equal(t, "Alice", got[0].TargetName)
}

// TestAccountVoucherStore_ListWithStatusFilter checks optional status filters and pagination with the appropriate owner scope.
func TestAccountVoucherStore_ListWithStatusFilter(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"active", "expired", "pending", ""} {
		t.Run(status, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			scope := `FROM "account_vouchers" AS "account_voucher"`
			if status != "" {
				scope += ` WHERE (status = '` + status + `')`
			}
			mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				scope+` ORDER BY "id" DESC LIMIT 2`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "target_uuid", "status"}).AddRow(7, "user-a", status).AddRow(6, "user-a", status))
			got, total, err := database.NewAccountVoucherStoreWithDB(db).List(context.Background(), types.VoucherFilter{Status: types.VoucherStatus(status), Per: 2, Page: 1})
			require.NoError(t, err)
			require.Equal(t, 3, total)
			require.Len(t, got, 2)
			require.Equal(t, "user-a", got[0].TargetUUID)
			require.Equal(t, types.VoucherStatus(status), got[0].Status)
		})
	}
}

// TestAccountVoucherStore_ListByTargetUUID checks optional status filters and pagination with the appropriate owner scope.
func TestAccountVoucherStore_ListByTargetUUID(t *testing.T) {
	t.Parallel()
	for _, status := range []string{""} {
		t.Run(status, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			scope := `FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'user-a')`
			if status != "" {
				scope += ` AND (status = '` + status + `')`
			}
			mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				scope+` ORDER BY "id" DESC LIMIT 2`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "target_uuid", "status"}).AddRow(7, "user-a", status).AddRow(6, "user-a", status))
			got, total, err := database.NewAccountVoucherStoreWithDB(db).ListByTargetUUID(context.Background(), types.VoucherNamespaceFilter{TargetUUID: "user-a", Status: types.VoucherStatus(status), Per: 2, Page: 1})
			require.NoError(t, err)
			require.Equal(t, 3, total)
			require.Len(t, got, 2)
			require.Equal(t, "user-a", got[0].TargetUUID)
			require.Equal(t, types.VoucherStatus(status), got[0].Status)
		})
	}
}

// TestAccountVoucherStore_ListByTargetUUIDWithStatusFilter checks optional status filters and pagination with the appropriate owner scope.
func TestAccountVoucherStore_ListByTargetUUIDWithStatusFilter(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"active", "expired", "pending", ""} {
		t.Run(status, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			scope := `FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'user-a')`
			if status != "" {
				scope += ` AND (status = '` + status + `')`
			}
			mock.ExpectQuery(mockSQLPattern(`SELECT count(*) ` + scope)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				scope+` ORDER BY "id" DESC LIMIT 2`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "target_uuid", "status"}).AddRow(7, "user-a", status).AddRow(6, "user-a", status))
			got, total, err := database.NewAccountVoucherStoreWithDB(db).ListByTargetUUID(context.Background(), types.VoucherNamespaceFilter{TargetUUID: "user-a", Status: types.VoucherStatus(status), Per: 2, Page: 1})
			require.NoError(t, err)
			require.Equal(t, 3, total)
			require.Len(t, got, 2)
			require.Equal(t, "user-a", got[0].TargetUUID)
			require.Equal(t, types.VoucherStatus(status), got[0].Status)
		})
	}
}

// TestAccountVoucherStore_GetDashboard checks grouped aggregates remain scoped to the target owner.
func TestAccountVoucherStore_GetDashboard(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(`SELECT status, SUM(total) AS total, SUM(used) AS used, COUNT(*) AS count FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'user-a') GROUP BY "status"`)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "total", "used", "count"}).AddRow("active", 300.5, 80.5, 2).AddRow("expired", 100.0, 100.0, 1))
	got, err := database.NewAccountVoucherStoreWithDB(db).GetDashboard(context.Background(), types.VoucherDashboardReq{TargetUUID: "user-a"})
	require.NoError(t, err)
	require.Equal(t, []database.VoucherDashboardResult{{Status: types.VoucherStatusActive, Total: 300.5, Used: 80.5, Count: 2}, {Status: types.VoucherStatusExpired, Total: 100, Used: 100, Count: 1}}, got)
}

// sqlFixturesAccountVoucher shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountVoucher = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountVouchers_b0b20c6": `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" ORDER BY "id" DESC LIMIT 1`,
		"insertAccountVouchers_263330e": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-active token', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_bd44f77": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-started pending', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'pending', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_91514aa": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-universal', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'universal', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_50b55d4": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-begin boundary', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_f76e0b4": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-future', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_1fde887": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-end boundary', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_4fce779": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-revoked', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'revoked', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_b93ad45": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-expired status', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'expired', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_885bbd5": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-exhausted', 'user', 'voucher-perf-test', 'testuser', 10, -10, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_7773f15": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-positive used exhausted', 'user', 'voucher-perf-test', 'testuser', 10, 10, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_af9c3c2": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-compute candidate', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'compute', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_f665511": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-unknown type candidate', 'user', 'voucher-perf-test', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'future', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"insertAccountVouchers_13667aa": `INSERT INTO "account_vouchers" ("id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no") VALUES (DEFAULT, 'perf-other namespace', 'user', 'other', 'testuser', 10, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{"compute_limits":null,"token_limits":{"models":{"mode":"","values":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING "id", "used", "created_at", "updated_at", "voucher_name", "batch_no"`,
		"selectAccountVouchers_301633e": `SELECT "account_voucher"."id", "account_voucher"."voucher_no", "account_voucher"."target_type", "account_voucher"."target_uuid", "account_voucher"."target_name", "account_voucher"."total", "account_voucher"."used", "account_voucher"."begin_date", "account_voucher"."end_date", "account_voucher"."status", "account_voucher"."rules", "account_voucher"."notes", "account_voucher"."issue_uuid", "account_voucher"."issue_name", "account_voucher"."created_at", "account_voucher"."updated_at", "account_voucher"."voucher_type", "account_voucher"."voucher_name", "account_voucher"."batch_no" FROM "account_vouchers" AS "account_voucher" WHERE (target_uuid = 'voucher-perf-test') AND (status IN ('active', 'pending')) AND (begin_date <= '{{timestamp}}' AND end_date > '{{timestamp}}') AND ((total - ABS(used)) > 0)`,
	},
	Columns: map[string][]string{
		"accountVouchersFields_694defa": {"id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no"},
		"accountVouchersFields_ab0270d": {"id", "used", "created_at", "updated_at", "voucher_name", "batch_no"},
	},
	Tests: map[string]map[string]string{
		"TestAccountVoucherStore_Create": {
			"default": `[
{"tx":"begin"},
{"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'user-uuid-1', 'testuser', 100, DEFAULT, '2024-01-01 00:00:00+00:00', '2024-12-31 23:59:59+00:00', 'pending', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"id\", \"used\", \"created_at\", \"updated_at\", \"voucher_name\", \"batch_no\"","rows":[[19,{"float":0},{"time":"2026-11-04T17:38:11.897065Z"},{"time":"2026-11-04T17:38:11.897065Z"},"",""]],"columns_ref":"accountVouchersFields_ab0270d"},
{"tx":"commit"}
]`,
		},
		"TestAccountVoucherStore_GenVoucherNo": {
			"default": `[
{"tx":"begin"},
{"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000001', 'user', 'user-uuid-10', 'testuser', 100, DEFAULT, '2024-01-01 00:00:00+00:00', '2024-12-31 23:59:59+00:00', 'pending', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"id\", \"used\", \"created_at\", \"updated_at\", \"voucher_name\", \"batch_no\"","rows":[[20,{"float":0},{"time":"2026-11-04T17:38:11.924553Z"},{"time":"2026-11-04T17:38:11.924553Z"},"",""]],"columns_ref":"accountVouchersFields_ab0270d"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[20,"VC-2026-000001","user","user-uuid-10","testuser",{"float":100},{"float":0},{"time":"2024-01-01T00:00:00Z"},{"time":"2024-12-31T23:59:59Z"},"pending",{"text":"{\"token_limits\": {\"models\": {\"mode\": \"\", \"values\": null}}, \"compute_limits\": null}"},"test notes","admin-uuid","admin",{"time":"2026-11-04T17:38:11.924553Z"},{"time":"2026-11-04T17:38:11.924553Z"},"","",""]],"sql_ref":"selectAccountVouchers_b0b20c6","columns_ref":"accountVouchersFields_694defa"},
{"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-2026-000002', 'user', 'user-uuid-10', 'testuser', 200, DEFAULT, '2024-01-01 00:00:00+00:00', '2024-12-31 23:59:59+00:00', 'pending', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"\",\"values\":null}}}', 'test notes', 'admin-uuid', 'admin', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT) RETURNING \"id\", \"used\", \"created_at\", \"updated_at\", \"voucher_name\", \"batch_no\"","rows":[[21,{"float":0},{"time":"2026-11-04T17:38:11.924553Z"},{"time":"2026-11-04T17:38:11.924553Z"},"",""]],"columns_ref":"accountVouchersFields_ab0270d"},
{"tx":"commit"}
]`,
		},
		"TestAccountVoucherStore_ListVoucherCandidates": {
			"saas": `[
{"rows":[[28,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_263330e","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[29,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_bd44f77","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[30,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_91514aa","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[31,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_50b55d4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[32,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:01+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f76e0b4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[33,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"insertAccountVouchers_1fde887","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[34,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_4fce779","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[35,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_b93ad45","columns_ref":"accountVouchersFields_ab0270d"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[36,{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_885bbd5"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[37,{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_7773f15"},
{"rows":[[38,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_af9c3c2","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[39,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f665511","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[40,{"float":0},{"clock_offset_us":-7353},{"clock_offset_us":-7353},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_13667aa","columns_ref":"accountVouchersFields_ab0270d"},
{"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"selectAccountVouchers_301633e","columns_ref":"accountVouchersFields_694defa","rows":[
  [28,"perf-active token","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"token","",""],
  [30,"perf-universal","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"universal","",""],
  [38,"perf-compute candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"compute","",""],
  [39,"perf-unknown type candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"future","",""],
  [31,"perf-begin boundary","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T12:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"token","",""],
  [29,"perf-started pending","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"pending",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-7353},{"clock_offset_us":-7353},"token","",""]
]}
]`,
			"ee": `[
{"rows":[[28,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_263330e","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[29,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_bd44f77","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[30,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_91514aa","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[31,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_50b55d4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[32,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:01+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f76e0b4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[33,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"insertAccountVouchers_1fde887","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[34,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_4fce779","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[35,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_b93ad45","columns_ref":"accountVouchersFields_ab0270d"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[36,{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_885bbd5"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[37,{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_7773f15"},
{"rows":[[38,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_af9c3c2","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[39,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f665511","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[40,{"float":0},{"clock_offset_us":-10346},{"clock_offset_us":-10346},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_13667aa","columns_ref":"accountVouchersFields_ab0270d"},
{"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"selectAccountVouchers_301633e","columns_ref":"accountVouchersFields_694defa","rows":[
  [28,"perf-active token","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"token","",""],
  [30,"perf-universal","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"universal","",""],
  [38,"perf-compute candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"compute","",""],
  [39,"perf-unknown type candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"future","",""],
  [31,"perf-begin boundary","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T12:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"token","",""],
  [29,"perf-started pending","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"pending",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-10346},{"clock_offset_us":-10346},"token","",""]
]}
]`,
			"default": `[
{"rows":[[8,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_263330e","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[9,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_bd44f77","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[10,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_91514aa","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[11,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_50b55d4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[12,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:01+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f76e0b4","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[13,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"insertAccountVouchers_1fde887","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[14,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_4fce779","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[15,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_b93ad45","columns_ref":"accountVouchersFields_ab0270d"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[16,{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_885bbd5"},
{"columns":["id","created_at","updated_at","voucher_name","batch_no"],"rows":[[17,{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_7773f15"},
{"rows":[[18,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_af9c3c2","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[19,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_f665511","columns_ref":"accountVouchersFields_ab0270d"},
{"rows":[[20,{"float":0},{"clock_offset_us":-6622},{"clock_offset_us":-6622},"",""]],"bindings":[{"kind":"timestamp","value":"2026-11-13 11:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 13:00:00+00:00"}],"sql_ref":"insertAccountVouchers_13667aa","columns_ref":"accountVouchersFields_ab0270d"},
{"bindings":[{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 12:00:00+00:00"}],"sql_ref":"selectAccountVouchers_301633e","columns_ref":"accountVouchersFields_694defa","rows":[
  [8,"perf-active token","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"token","",""],
  [10,"perf-universal","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"universal","",""],
  [18,"perf-compute candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"compute","",""],
  [19,"perf-unknown type candidate","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"future","",""],
  [11,"perf-begin boundary","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T12:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"active",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"token","",""],
  [9,"perf-started pending","user","voucher-perf-test","testuser",{"float":10},{"float":0},{"time":"2026-11-13T11:00:00Z"},{"time":"2026-11-13T13:00:00Z"},"pending",{"bytes":"eyJ0b2tlbl9saW1pdHMiOiB7Im1vZGVscyI6IHsibW9kZSI6ICIiLCAidmFsdWVzIjogbnVsbH19LCAiY29tcHV0ZV9saW1pdHMiOiBudWxsfQ=="},"test notes","admin-uuid","admin",{"clock_offset_us":-6622},{"clock_offset_us":-6622},"token","",""]
]}
]`,
		},
	},
})
