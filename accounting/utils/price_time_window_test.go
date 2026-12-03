package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPriceTimeWindow_Contains(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// 2026-11-13 is a Friday
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 11, day, hour, minute, 0, 0, shanghai)
	}
	const everyDay int16 = 127
	const weekdays int16 = 0b0111110 // Monday..Friday
	const weekend int16 = 0b1000001  // Sunday, Saturday

	night := PriceTimeWindow{Weekdays: everyDay, StartMinute: 22 * 60, EndMinute: 8 * 60}
	daytime := PriceTimeWindow{Weekdays: everyDay, StartMinute: 9 * 60, EndMinute: 18 * 60}
	allDay := PriceTimeWindow{Weekdays: weekend, StartMinute: 0, EndMinute: minutesPerDay}
	weekdayNight := PriceTimeWindow{Weekdays: weekdays, StartMinute: 22 * 60, EndMinute: 8 * 60}

	cases := []struct {
		name   string
		window PriceTimeWindow
		at     time.Time
		want   bool
	}{
		{"same-day window start is inclusive", daytime, at(13, 9, 0), true},
		{"same-day window end is exclusive", daytime, at(13, 18, 0), false},
		{"same-day window before start", daytime, at(13, 8, 59), false},
		{"night window evening part", night, at(13, 22, 0), true},
		{"night window early-morning part", night, at(14, 7, 59), true},
		{"night window end is exclusive", night, at(14, 8, 0), false},
		{"night window midday", night, at(13, 12, 0), false},
		{"all-day window on enabled day", allDay, at(14, 23, 59), true},
		{"all-day window on disabled day", allDay, at(13, 12, 0), false},
		// Friday 23:00 starts a Friday window; Saturday 07:00 still belongs to it
		{"weekday night Friday evening", weekdayNight, at(13, 23, 0), true},
		{"weekday night Saturday morning belongs to Friday", weekdayNight, at(14, 7, 0), true},
		// Saturday 23:00 starts a Saturday window, which is not enabled
		{"weekday night Saturday evening", weekdayNight, at(14, 23, 0), false},
		// Monday 07:00 belongs to the Sunday window, which is not enabled
		{"weekday night Monday morning belongs to Sunday", weekdayNight, at(16, 7, 0), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.window.Contains(c.at, shanghai)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func TestPriceTimeWindow_ContainsUsesWindowTimezone(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// 14:30 UTC is 22:30 in Shanghai
	at := time.Date(2026, 11, 13, 14, 30, 0, 0, time.UTC)
	night := PriceTimeWindow{Weekdays: 127, StartMinute: 22 * 60, EndMinute: 8 * 60}

	got, err := night.Contains(at, shanghai)
	require.NoError(t, err)
	require.True(t, got, "empty timezone uses the default location")

	night.Timezone = "UTC"
	got, err = night.Contains(at, shanghai)
	require.NoError(t, err)
	require.False(t, got, "explicit timezone overrides the default location")
}

func TestPriceTimeWindow_ContainsRejectsInvalidWindow(t *testing.T) {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

	_, err := PriceTimeWindow{Weekdays: 127, Timezone: "Mars/Olympus", StartMinute: 0, EndMinute: 60}.Contains(at, time.UTC)
	require.Error(t, err)

	_, err = PriceTimeWindow{Weekdays: 127, StartMinute: 1440, EndMinute: 60}.Contains(at, time.UTC)
	require.Error(t, err)

	_, err = PriceTimeWindow{Weekdays: 127, StartMinute: 0, EndMinute: 1441}.Contains(at, time.UTC)
	require.Error(t, err)
}

func TestPriceTimeWindow_Validate(t *testing.T) {
	valid := PriceTimeWindow{Timezone: "Asia/Shanghai", Weekdays: 127, StartMinute: 22 * 60, EndMinute: 8 * 60}
	require.NoError(t, valid.Validate())

	allDay := PriceTimeWindow{Weekdays: 1, StartMinute: 0, EndMinute: minutesPerDay}
	require.NoError(t, allDay.Validate(), "empty timezone uses the application timezone")

	cases := map[string]PriceTimeWindow{
		"empty weekday mask":   {Weekdays: 0, StartMinute: 0, EndMinute: 60},
		"weekday mask too big": {Weekdays: 128, StartMinute: 0, EndMinute: 60},
		"empty span":           {Weekdays: 127, StartMinute: 60, EndMinute: 60},
		"start out of day":     {Weekdays: 127, StartMinute: 1440, EndMinute: 60},
		"end out of day":       {Weekdays: 127, StartMinute: 0, EndMinute: 1441},
		"unknown timezone":     {Weekdays: 127, Timezone: "Mars/Olympus", StartMinute: 0, EndMinute: 60},
	}
	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			require.Error(t, w.Validate())
		})
	}
}
