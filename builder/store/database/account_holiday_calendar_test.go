package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

// ListByRegionYear bounds the year with date strings, so the comparison does
// not depend on the session time zone.
func TestAccountHolidayCalendarStore_ListByRegionYear(t *testing.T) {
	db, mock := newMockStoreDB(t)
	store := database.NewAccountHolidayCalendarStoreWithDB(db)

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM "account_holiday_calendars"`,
		`(region = 'CN')`, `(holiday_date >= '2026-01-01')`, `(holiday_date <= '2026-12-31')`,
		`ORDER BY "holiday_date" ASC`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "region", "holiday_date", "name", "created_at", "updated_at"}).
		AddRow(1, "CN", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), "国庆节", time.Now(), time.Now()))

	days, err := store.ListByRegionYear(context.Background(), "CN", 2026)
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, "国庆节", days[0].Name)
	require.Equal(t, "2026-10-01", days[0].HolidayDate.Format(time.DateOnly))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ReplaceYear clears the region's days of the year and writes the new ones in
// one transaction, so a failed insert keeps the previous calendar.
func TestAccountHolidayCalendarStore_ReplaceYear(t *testing.T) {
	t.Run("deletes the year and inserts the new days", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewAccountHolidayCalendarStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "account_holiday_calendars"`,
			`(region = 'CN')`, `(holiday_date >= '2026-01-01')`, `(holiday_date <= '2026-12-31')`,
		)).WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "account_holiday_calendars"`, `'CN'`, `'2026-10-01 00:00:00+00:00'`, `'国庆节'`, `RETURNING "id", "created_at", "updated_at"`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).
			AddRow(1, time.Now(), time.Now()))
		mock.ExpectCommit()

		err := store.ReplaceYear(context.Background(), "CN", 2026, []database.AccountHolidayCalendar{
			{Region: "CN", HolidayDate: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Name: "国庆节"},
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an empty list only clears the year", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewAccountHolidayCalendarStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(mockSQLPattern(
			`DELETE FROM "account_holiday_calendars"`,
			`(region = 'CN')`, `(holiday_date >= '2026-01-01')`, `(holiday_date <= '2026-12-31')`,
		)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		require.NoError(t, store.ReplaceYear(context.Background(), "CN", 2026, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAccountHolidayCalendarStore_DeleteMissingRowIsNotFound(t *testing.T) {
	db, mock := newMockStoreDB(t)
	store := database.NewAccountHolidayCalendarStoreWithDB(db)

	mock.ExpectExec(mockSQLPattern(`DELETE FROM "account_holiday_calendars"`, `(id = 9)`)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := store.Delete(context.Background(), 9)
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
}
