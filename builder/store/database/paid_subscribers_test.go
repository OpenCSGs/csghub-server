package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/common/types"
)

func newPaidSubscriberTestStore(t *testing.T) *Operator {
	t.Helper()
	db, err := sql.Open(sqliteshim.ShimName, ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	core := bun.NewDB(db, sqlitedialect.New())
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	_, err = db.Exec(`CREATE TABLE users (uuid TEXT, username TEXT, email TEXT, phone TEXT, phone_area TEXT, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, deleted_at TIMESTAMP);
        CREATE TABLE account_subscription_bills (id INTEGER PRIMARY KEY, user_uuid TEXT, event_uuid TEXT, sku_type INTEGER, status TEXT, amount_paid REAL, resource_id TEXT, period_start TIMESTAMP DEFAULT CURRENT_TIMESTAMP, period_end TIMESTAMP DEFAULT CURRENT_TIMESTAMP, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);`)
	require.NoError(t, err)
	return &Operator{Core: core}
}

func TestListPaidSubscribers(t *testing.T) {
	ctx := context.Background()
	op := newPaidSubscriberTestStore(t)
	_, err := op.Core.ExecContext(ctx, `INSERT INTO users (uuid, username, email) VALUES ('a','alice','alice@example.org'),('b','bob',NULL),('c','gift',NULL),('d','deleted',NULL);
        UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE uuid = 'd';
        INSERT INTO account_subscription_bills (user_uuid, sku_type, status, amount_paid, resource_id) VALUES
        ('a',4,'paid',100,'monthly'), ('b',4,'paid',90,'monthly'), ('a',4,'paid',225,'quarterly'),
        ('a',4,'unpaid',500,'yearly'), ('a',1,'paid',800,'other'), ('a',4,'paid',0,'gift'),
        ('c',4,'paid',0,'gift'), ('d',4,'paid',100,'monthly'), ('org',4,'paid',100,'monthly'), ('a',4,'paid',60,'quarterly');
        UPDATE account_subscription_bills SET created_at = '2026-11-15 12:00:00+00:00';
        UPDATE account_subscription_bills SET created_at = '2026-11-01 00:00:00+00:00' WHERE id = 1;
        INSERT INTO account_subscription_bills (user_uuid, sku_type, status, amount_paid, resource_id, created_at) VALUES
        ('a',4,'paid',1000,'older','2026-10-31 23:59:59+00:00'),
        ('a',4,'paid',1000,'future','2026-12-01 00:00:00+00:00');`)
	require.NoError(t, err)
	period := types.PaidSubscriberPeriod{
		StartTime: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		EndTime:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	page := types.PageOpts{Page: 1, PageSize: 1}
	rows, total, err := op.ListPaidSubscribers(ctx, types.SKUCSGLite, page, period)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, rows, 1)
	require.Equal(t, "alice", rows[0].Username)
	require.Equal(t, "alice@example.org", rows[0].Email)
	require.Equal(t, "quarterly", rows[0].ResourceID)
	require.Equal(t, 385.0, rows[0].SettledAmount)
	page.Page = 2
	rows, total, err = op.ListPaidSubscribers(ctx, types.SKUCSGLite, page, period)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, rows, 1)
	require.Equal(t, "b", rows[0].UserUUID)
	require.Empty(t, rows[0].Email)
	require.Equal(t, 90.0, rows[0].SettledAmount)
	page.Page = 3
	rows, total, err = op.ListPaidSubscribers(ctx, types.SKUCSGLite, page, period)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Empty(t, rows)
}
