package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var (
	accountUserSelectSQL      = mockSQLPattern(`SELECT`, `FROM "account_users" AS "account_user"`, `WHERE (user_uuid = 'foo')`, `FOR UPDATE`)
	statementDuplicateSQL     = `^SELECT .*FROM "account_statements".*event_uuid.*$`
	statementInsertSQL        = `^INSERT INTO "account_statements".*$`
	accountBalanceUpdateSQL   = mockSQLPattern(`update account_users set balance=balance - 30 where user_uuid='foo'`)
	accountUserLockMissSelect = mockSQLPattern(`SELECT`, `FROM "account_users" AS "account_user"`, `WHERE (user_uuid = 'missing')`, `FOR UPDATE`)
)

// TestAccountStatementStore_DeductBonusBalance checks that a valid deduction
// writes one negative statement with before/after snapshots and decrements
// only the non-cash balance.
func TestAccountStatementStore_DeductBonusBalance(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountStatementStoreWithDB(db)
	eventUUID := uuid.New()

	mock.ExpectBegin()
	mock.ExpectQuery(accountUserSelectSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "balance", "cash_balance"}).AddRow(1, "foo", 100.0, 40.0))
	mock.ExpectQuery(statementDuplicateSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_uuid"}))
	mock.ExpectQuery(statementInsertSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	mock.ExpectExec(accountBalanceUpdateSQL).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := store.DeductBonusBalance(context.Background(), database.AccountStatement{
		EventUUID:   eventUUID,
		UserUUID:    "foo",
		Value:       -30,
		Scene:       types.SceneAdminDeductBonus,
		OpUID:       "operator",
		PurposeDesc: "manual adjustment",
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAccountStatementStore_DeductBonusBalanceRejectsOverLimit checks that a
// deduction larger than the non-cash balance rolls back without any write.
func TestAccountStatementStore_DeductBonusBalanceRejectsOverLimit(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountStatementStoreWithDB(db)

	mock.ExpectBegin()
	mock.ExpectQuery(accountUserSelectSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "balance", "cash_balance"}).AddRow(1, "foo", 20.0, 40.0))
	mock.ExpectQuery(statementDuplicateSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_uuid"}))
	mock.ExpectRollback()

	err := store.DeductBonusBalance(context.Background(), database.AccountStatement{
		EventUUID: uuid.New(),
		UserUUID:  "foo",
		Value:     -30,
		Scene:     types.SceneAdminDeductBonus,
	})
	require.ErrorIs(t, err, errorx.ErrInsufficientBalance)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAccountStatementStore_DeductBonusBalanceMissingAccount checks that an
// unknown account is rejected instead of creating a negative balance row.
func TestAccountStatementStore_DeductBonusBalanceMissingAccount(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountStatementStoreWithDB(db)

	mock.ExpectBegin()
	mock.ExpectQuery(accountUserLockMissSelect).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "balance", "cash_balance"}))
	mock.ExpectRollback()

	err := store.DeductBonusBalance(context.Background(), database.AccountStatement{
		EventUUID: uuid.New(),
		UserUUID:  "missing",
		Value:     -30,
		Scene:     types.SceneAdminDeductBonus,
	})
	require.ErrorIs(t, err, errorx.ErrInsufficientBalance)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAccountStatementStore_DeductBonusBalanceSkipsDuplicate checks that a
// replayed event uuid commits without touching the balance twice.
func TestAccountStatementStore_DeductBonusBalanceSkipsDuplicate(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountStatementStoreWithDB(db)

	mock.ExpectBegin()
	mock.ExpectQuery(accountUserSelectSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "balance", "cash_balance"}).AddRow(1, "foo", 100.0, 40.0))
	mock.ExpectQuery(statementDuplicateSQL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_uuid"}).AddRow(9, uuid.New()))
	mock.ExpectCommit()

	err := store.DeductBonusBalance(context.Background(), database.AccountStatement{
		EventUUID: uuid.New(),
		UserUUID:  "foo",
		Value:     -30,
		Scene:     types.SceneAdminDeductBonus,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAccountStatementStore_DeductBonusBalanceRejectsNonNegativeValue checks
// the statement value guard before any transaction is opened.
func TestAccountStatementStore_DeductBonusBalanceRejectsNonNegativeValue(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAccountStatementStoreWithDB(db)

	err := store.DeductBonusBalance(context.Background(), database.AccountStatement{
		EventUUID: uuid.New(),
		UserUUID:  "foo",
		Value:     0,
		Scene:     types.SceneAdminDeductBonus,
	})
	require.ErrorContains(t, err, "must be negative")
	require.NoError(t, mock.ExpectationsWereMet())
}
