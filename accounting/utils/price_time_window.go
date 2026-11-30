package utils

import (
	"fmt"
	"sync"
	"time"
)

const minutesPerDay = 24 * 60

// PriceTimeWindow is the recurring weekly window of a price time rule.
//
// Weekdays is a bitmask (bit0 = Sunday ... bit6 = Saturday). StartMinute is
// inclusive and EndMinute exclusive, both in minutes of the local day of
// Timezone; an empty Timezone uses the caller's default location. A window
// whose EndMinute is before its StartMinute crosses midnight and belongs to
// the weekday it starts on: 22:00 Friday to 08:00 Saturday is a Friday window.
type PriceTimeWindow struct {
	Timezone    string
	Weekdays    int16
	StartMinute int16
	EndMinute   int16
}

// Contains reports whether at falls inside the window. It returns an error
// for an unknown timezone or bounds outside a day, so a misconfigured rule
// is never silently treated as matching.
func (w PriceTimeWindow) Contains(at time.Time, defaultLoc *time.Location) (bool, error) {
	if err := w.validateMinutes(); err != nil {
		return false, err
	}
	loc, err := windowLocation(w.Timezone, defaultLoc)
	if err != nil {
		return false, err
	}
	local := at.In(loc)
	minute := int16(local.Hour()*60 + local.Minute())
	day := local.Weekday()

	if w.StartMinute < w.EndMinute {
		return w.onDay(day) && minute >= w.StartMinute && minute < w.EndMinute, nil
	}
	// crosses midnight: the evening part belongs to today, the early-morning
	// part to the window that started yesterday
	if minute >= w.StartMinute {
		return w.onDay(day), nil
	}
	if minute < w.EndMinute {
		return w.onDay((day + 6) % 7), nil
	}
	return false, nil
}

// Validate reports whether the window can be stored: a non-empty weekday
// mask, minutes within a day, a non-empty span and a known timezone.
func (w PriceTimeWindow) Validate() error {
	if w.Weekdays < 1 || w.Weekdays > 127 {
		return fmt.Errorf("weekdays mask %d must be between 1 and 127", w.Weekdays)
	}
	if err := w.validateMinutes(); err != nil {
		return err
	}
	if w.StartMinute == w.EndMinute {
		return fmt.Errorf("start minute and end minute must differ")
	}
	_, err := windowLocation(w.Timezone, time.UTC)
	return err
}

func (w PriceTimeWindow) validateMinutes() error {
	if w.StartMinute < 0 || w.StartMinute >= minutesPerDay || w.EndMinute < 0 || w.EndMinute > minutesPerDay {
		return fmt.Errorf("invalid price time window minutes [%d, %d)", w.StartMinute, w.EndMinute)
	}
	return nil
}

func (w PriceTimeWindow) onDay(day time.Weekday) bool {
	return w.Weekdays&(1<<uint(day)) != 0
}

var windowLocations sync.Map // timezone name -> *time.Location

func windowLocation(name string, defaultLoc *time.Location) (*time.Location, error) {
	if name == "" {
		if defaultLoc == nil {
			return time.Local, nil
		}
		return defaultLoc, nil
	}
	if loc, ok := windowLocations.Load(name); ok {
		return loc.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("invalid price time window timezone %q: %w", name, err)
	}
	windowLocations.Store(name, loc)
	return loc, nil
}
