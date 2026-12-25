package database_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestAccountAccessTokenRateStore_Create checks inserted rate values and generated ID mapping.
func TestAccountAccessTokenRateStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(`INSERT INTO "account_access_token_rates" ("id", "token_id", "access_time", "token") VALUES (DEFAULT, 9001, 1760000000, 120) RETURNING "id"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	rate := &database.AccountAccessTokenRate{TokenID: 9001, AccessTime: 1760000000, Token: 120}
	require.NoError(t, database.NewAccountAccessTokenRateStoreWithDB(db).Create(context.Background(), rate))
	require.Equal(t, int64(7), rate.ID)
}

// TestAccountAccessTokenRateStore_GetStatByTokenID checks inclusive windows, empty aggregates, and token isolation in SQL.
func TestAccountAccessTokenRateStore_GetStatByTokenID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		token, since int64
		count        int
		sum          int64
	}{{9100, 1760000060, 3, 120}, {9100, 2000000000, 0, 0}, {987654321, 0, 0, 0}} {
		t.Run(fmt.Sprint(tc.token, "/", tc.since), func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			mock.ExpectQuery(mockSQLPattern(fmt.Sprintf(`SELECT count(*) as count, coalesce(sum(token), 0) as token_sum FROM "account_access_token_rates" AS "account_access_token_rate" WHERE (token_id = %d) AND (access_time >= %d)`, tc.token, tc.since))).
				WillReturnRows(sqlmock.NewRows([]string{"count", "token_sum"}).AddRow(tc.count, tc.sum))
			got, err := database.NewAccountAccessTokenRateStoreWithDB(db).GetStatByTokenID(context.Background(), &database.AccountAccessTokenRate{TokenID: tc.token, AccessTime: tc.since})
			require.NoError(t, err)
			require.Equal(t, tc.count, got.Count)
			require.Equal(t, tc.sum, got.TokenSum)
		})
	}
}

// TestAccountAccessTokenRateStore_DeleteOldByTokenID checks inclusive cutoff and accepts empty deletions.
func TestAccountAccessTokenRateStore_DeleteOldByTokenID(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{2, 0} {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(`DELETE FROM "account_access_token_rates" AS "account_access_token_rate" WHERE (token_id = 9300) AND (access_time <= 1760000060)`)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		require.NoError(t, database.NewAccountAccessTokenRateStoreWithDB(db).DeleteOldByTokenID(context.Background(), &database.AccountAccessTokenRate{TokenID: 9300, AccessTime: 1760000060}))
	}
}
