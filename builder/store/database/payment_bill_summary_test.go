package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestBillSummaryDBStore_ConcurrentCreateOrGetBillSummary checks the existing-row,
// insert and conflict-reselect paths without claiming to verify PG concurrency.
func TestBillSummaryDBStore_ConcurrentCreateOrGetBillSummary(t *testing.T) {
	t.Parallel()
	lookupErr := errors.New("lookup failed")
	insertErr := errors.New("insert failed")
	for _, tc := range []struct {
		name      string
		existing  bool
		conflict  bool
		insertErr error
		fetchErr  error
	}{
		{name: "existing row", existing: true},
		{name: "insert missing row"},
		{name: "conflict returns winning row", conflict: true},
		{name: "insert error", insertErr: insertErr},
		{name: "reselect error", fetchErr: lookupErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			summary := &database.BillSummaryDB{
				GatewayType: "test-gateway", Account: "test-account",
				BillDate: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
				S3Bucket: "test-bucket", S3Key: "test/key/path",
			}
			selectSQL := mockSQLPattern(`SELECT`, `FROM "payment_bill_summary" AS "pbs"`,
				`gateway_type = 'test-gateway'`, `account = 'test-account'`, `(bill_date = '2024-01-01 00:00:00+00:00')`)
			row := func() *sqlmock.Rows {
				return sqlmock.NewRows([]string{"id", "gateway_type", "account", "bill_date", "s3_bucket", "s3_key"}).
					AddRow(42, summary.GatewayType, summary.Account, summary.BillDate, "winner-bucket", "winner/key")
			}
			if tc.existing {
				mock.ExpectQuery(selectSQL).WillReturnRows(row())
			} else {
				mock.ExpectQuery(selectSQL).WillReturnRows(sqlmock.NewRows([]string{"id"}))
				insert := mock.ExpectQuery(mockSQLPattern(`INSERT INTO "payment_bill_summary"`,
					`'test-gateway'`, `'test-account'`, `'test-bucket'`, `'test/key/path'`,
					`ON CONFLICT (gateway_type, account, bill_date) DO NOTHING RETURNING id`))
				switch {
				case tc.insertErr != nil:
					insert.WillReturnError(tc.insertErr)
				case tc.conflict:
					insert.WillReturnRows(sqlmock.NewRows([]string{"id"}))
				default:
					insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
				}
				if tc.insertErr == nil {
					if tc.fetchErr != nil {
						mock.ExpectQuery(selectSQL).WillReturnError(tc.fetchErr)
					} else {
						mock.ExpectQuery(selectSQL).WillReturnRows(row())
					}
				}
			}
			actual, err := database.NewBillSummaryDBStoreWithDB(db).CreateOrGetBillSummary(context.Background(), summary)
			expectedErr := tc.insertErr
			if expectedErr == nil {
				expectedErr = tc.fetchErr
			}
			if expectedErr != nil {
				require.ErrorIs(t, err, expectedErr)
				require.Nil(t, actual)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(42), actual.ID)
			require.Equal(t, summary.BillDate, actual.BillDate)
			require.Equal(t, "winner-bucket", actual.S3Bucket)
			require.Equal(t, "winner/key", actual.S3Key)
		})
	}
}
