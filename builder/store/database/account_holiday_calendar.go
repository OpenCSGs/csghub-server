package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/uptrace/bun"

	"opencsg.com/csghub-server/common/errorx"
)

// AccountHolidayCalendar is one public holiday of a region. Price time rules
// that exclude holidays skip the days listed here for their HolidayRegion.
type AccountHolidayCalendar struct {
	ID          int64     `bun:",pk,autoincrement" json:"id"`
	Region      string    `bun:",notnull" json:"region"`
	HolidayDate time.Time `bun:"holiday_date,type:date,notnull" json:"holiday_date"`
	Name        string    `bun:",notnull" json:"name"`
	times
}

type AccountHolidayCalendarStore interface {
	// ListByRegionYear returns the days of a region in one calendar year,
	// ordered by date.
	ListByRegionYear(ctx context.Context, region string, year int) ([]AccountHolidayCalendar, error)
	GetByID(ctx context.Context, id int64) (*AccountHolidayCalendar, error)
	Create(ctx context.Context, day AccountHolidayCalendar) (*AccountHolidayCalendar, error)
	Update(ctx context.Context, day AccountHolidayCalendar) (*AccountHolidayCalendar, error)
	Delete(ctx context.Context, id int64) error
	// ReplaceYear deletes every day of the region in the year and inserts the
	// given days in one transaction.
	ReplaceYear(ctx context.Context, region string, year int, days []AccountHolidayCalendar) error
}

type accountHolidayCalendarStoreImpl struct {
	db *DB
}

func NewAccountHolidayCalendarStore() AccountHolidayCalendarStore {
	return &accountHolidayCalendarStoreImpl{db: defaultDB}
}

func NewAccountHolidayCalendarStoreWithDB(db *DB) AccountHolidayCalendarStore {
	return &accountHolidayCalendarStoreImpl{db: db}
}

// yearBounds returns the inclusive first and last day of the year as date
// strings, so comparisons with the date column do not depend on the session
// time zone.
func yearBounds(year int) (string, string) {
	return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly),
		time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

func (s *accountHolidayCalendarStoreImpl) ListByRegionYear(ctx context.Context, region string, year int) ([]AccountHolidayCalendar, error) {
	first, last := yearBounds(year)
	var days []AccountHolidayCalendar
	err := s.db.Core.NewSelect().Model(&days).
		Where("region = ?", region).
		Where("holiday_date >= ?", first).
		Where("holiday_date <= ?", last).
		Order("holiday_date ASC").
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("region", region))
	}
	return days, nil
}

func (s *accountHolidayCalendarStoreImpl) GetByID(ctx context.Context, id int64) (*AccountHolidayCalendar, error) {
	day := &AccountHolidayCalendar{}
	err := s.db.Core.NewSelect().Model(day).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return day, nil
}

func (s *accountHolidayCalendarStoreImpl) Create(ctx context.Context, day AccountHolidayCalendar) (*AccountHolidayCalendar, error) {
	res, err := s.db.Core.NewInsert().Model(&day).Exec(ctx, &day)
	if err := assertAffectedOneRow(res, err); err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("region", day.Region))
	}
	return &day, nil
}

func (s *accountHolidayCalendarStoreImpl) Update(ctx context.Context, day AccountHolidayCalendar) (*AccountHolidayCalendar, error) {
	res, err := s.db.Core.NewUpdate().Model(&day).WherePK().Exec(ctx)
	if err := assertAffectedOneRowOrNoRows(res, err); err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", day.ID))
	}
	return &day, nil
}

func (s *accountHolidayCalendarStoreImpl) Delete(ctx context.Context, id int64) error {
	res, err := s.db.Core.NewDelete().Model((*AccountHolidayCalendar)(nil)).Where("id = ?", id).Exec(ctx)
	if err := assertAffectedOneRowOrNoRows(res, err); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return nil
}

// NewHolidayDateLoader adapts the store to the pricing holiday calendar: the
// holiday dates of a region in one year, as YYYY-MM-DD.
func NewHolidayDateLoader(store AccountHolidayCalendarStore) func(ctx context.Context, region string, year int) ([]string, error) {
	return func(ctx context.Context, region string, year int) ([]string, error) {
		days, err := store.ListByRegionYear(ctx, region, year)
		if err != nil {
			return nil, err
		}
		dates := make([]string, 0, len(days))
		for _, d := range days {
			dates = append(dates, d.HolidayDate.Format(time.DateOnly))
		}
		return dates, nil
	}
}

// assertAffectedOneRowOrNoRows reports a missing row as sql.ErrNoRows, so the
// caller maps it to not found instead of a database failure.
func assertAffectedOneRowOrNoRows(res sql.Result, err error) error {
	if err == nil && res != nil {
		if affected, rowsErr := res.RowsAffected(); rowsErr == nil && affected == 0 {
			return sql.ErrNoRows
		}
	}
	return assertAffectedOneRow(res, err)
}

func (s *accountHolidayCalendarStoreImpl) ReplaceYear(ctx context.Context, region string, year int, days []AccountHolidayCalendar) error {
	first, last := yearBounds(year)
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewDelete().Model((*AccountHolidayCalendar)(nil)).
			Where("region = ?", region).
			Where("holiday_date >= ?", first).
			Where("holiday_date <= ?", last).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("region", region))
		}
		if len(days) == 0 {
			return nil
		}
		if _, err := tx.NewInsert().Model(&days).Exec(ctx); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("region", region))
		}
		return nil
	})
}
