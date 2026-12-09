package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestQueryTimeoutIncludesPoolWait(t *testing.T) {
	db, err := NewDB(context.Background(), DBConfig{
		Dialect: DialectSQLite, DSN: ":memory:", DisableAuditHook: true, QueryTimeout: 50 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.BunDB.SetMaxOpenConns(1)
	conn, err := db.BunDB.DB.Conn(context.Background())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var value int
	start := time.Now()
	err = db.Core.NewRaw("SELECT 1").Scan(ctx, &value)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 750*time.Millisecond)
	require.NoError(t, conn.Close())

	require.NoError(t, db.Core.NewRaw("SELECT 1").Scan(ctx, &value))
	require.Equal(t, 1, value)
}

func TestQueryTimeoutPreservesTransactionContext(t *testing.T) {
	ctx := context.Background()
	db, err := NewDB(ctx, DBConfig{
		Dialect: DialectSQLite, DSN: ":memory:", DisableAuditHook: true, QueryTimeout: time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		_, err := tx.Core.NewRaw("CREATE TABLE example (id INTEGER)").Exec(ctx)
		return err
	}))
}
