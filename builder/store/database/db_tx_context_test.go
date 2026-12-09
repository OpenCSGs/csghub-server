package database

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

func TestRunInTxPreservesRawTransactionOperator(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = bunDB.Close() })
	db := &DB{Operator: Operator{Core: bunDB}, BunDB: bunDB}
	mock.ExpectBegin()
	mock.ExpectCommit()
	err = db.RunInTx(context.Background(), func(ctx context.Context, op Operator) error {
		// Repository operations type-assert Core to bun.Tx; auditing must not wrap it.
		_, ok := op.Core.(bun.Tx)
		require.True(t, ok)
		require.NoError(t, ctx.Err())
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
