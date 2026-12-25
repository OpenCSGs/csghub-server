package utils

import (
	"fmt"
	"time"
)

// MaxPriceTimeSpans bounds how many spans one price time rule may hold.
const MaxPriceTimeSpans = 10

// TimeSpan is one range of local minutes of the day: StartMinute is inclusive,
// EndMinute exclusive. EndMinute before StartMinute crosses midnight.
type TimeSpan struct {
	StartMinute int16
	EndMinute   int16
}

// PriceTimeWindows is the weekly schedule of a price time rule: one weekday
// mask shared by one or more spans of the day.
type PriceTimeWindows struct {
	Timezone string
	Weekdays int16
	Spans    []TimeSpan
}

// MatchDates returns the local dates a match at `at` is attributed to, one per
// span that contains at. A span that crosses midnight belongs to the weekday it
// starts on, so its early-morning part is attributed to the previous date.
// An empty result means no span is active at `at`.
func (w PriceTimeWindows) MatchDates(at time.Time, defaultLoc *time.Location) ([]string, error) {
	loc, err := windowLocation(w.Timezone, defaultLoc)
	if err != nil {
		return nil, err
	}
	local := at.In(loc)
	minute := int16(local.Hour()*60 + local.Minute())
	day := local.Weekday()
	dates := []string{}
	for _, s := range w.Spans {
		span := PriceTimeWindow{Weekdays: w.Weekdays, StartMinute: s.StartMinute, EndMinute: s.EndMinute}
		if err := span.Validate(); err != nil {
			return nil, err
		}
		if s.StartMinute < s.EndMinute {
			if span.onDay(day) && minute >= s.StartMinute && minute < s.EndMinute {
				dates = append(dates, local.Format(time.DateOnly))
			}
			continue
		}
		if minute >= s.StartMinute && span.onDay(day) {
			dates = append(dates, local.Format(time.DateOnly))
		} else if minute < s.EndMinute && span.onDay((day+6)%7) {
			dates = append(dates, local.AddDate(0, 0, -1).Format(time.DateOnly))
		}
	}
	return dates, nil
}

// Validate reports whether the schedule can be stored: a non-empty weekday
// mask, between one and MaxPriceTimeSpans spans, each a valid non-empty span,
// and a known timezone.
func (w PriceTimeWindows) Validate() error {
	if w.Weekdays < 1 || w.Weekdays > 127 {
		return fmt.Errorf("weekdays mask %d must be between 1 and 127", w.Weekdays)
	}
	if len(w.Spans) < 1 || len(w.Spans) > MaxPriceTimeSpans {
		return fmt.Errorf("a price time rule needs between 1 and %d windows, got %d", MaxPriceTimeSpans, len(w.Spans))
	}
	for _, s := range w.Spans {
		span := PriceTimeWindow{Weekdays: w.Weekdays, StartMinute: s.StartMinute, EndMinute: s.EndMinute}
		if err := span.Validate(); err != nil {
			return err
		}
	}
	_, err := windowLocation(w.Timezone, time.UTC)
	return err
}
