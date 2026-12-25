package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPriceTimeWindows_MatchDates(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// 2026-11-13 is a Friday
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 11, day, hour, minute, 0, 0, shanghai)
	}
	const weekdays int16 = 0b0111110 // Monday..Friday
	const everyDay int16 = 127

	peak := PriceTimeWindows{Weekdays: weekdays, Spans: []TimeSpan{
		{StartMinute: 9 * 60, EndMinute: 12 * 60},
		{StartMinute: 14 * 60, EndMinute: 18 * 60},
	}}

	cases := []struct {
		name   string
		window PriceTimeWindows
		at     time.Time
		want   []string
	}{
		{"first span matches", peak, at(13, 10, 0), []string{"2026-11-13"}},
		{"second span matches", peak, at(13, 15, 0), []string{"2026-11-13"}},
		{"between spans does not match", peak, at(13, 13, 0), []string{}},
		{"span end is exclusive", peak, at(13, 12, 0), []string{}},
		{"disabled weekday does not match", peak, at(14, 10, 0), []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.window.MatchDates(c.at, shanghai)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}

	t.Run("cross-midnight span is attributed to its start day", func(t *testing.T) {
		night := PriceTimeWindows{Weekdays: weekdays, Spans: []TimeSpan{{StartMinute: 22 * 60, EndMinute: 8 * 60}}}
		// Friday 23:00 belongs to Friday; Saturday 07:00 belongs to Friday too.
		got, err := night.MatchDates(at(13, 23, 0), shanghai)
		require.NoError(t, err)
		require.Equal(t, []string{"2026-11-13"}, got)
		got, err = night.MatchDates(at(14, 7, 0), shanghai)
		require.NoError(t, err)
		require.Equal(t, []string{"2026-11-13"}, got)
	})

	t.Run("overlapping spans report every attributed date", func(t *testing.T) {
		overlap := PriceTimeWindows{Weekdays: everyDay, Spans: []TimeSpan{
			{StartMinute: 22 * 60, EndMinute: 8 * 60},
			{StartMinute: 0, EndMinute: 24 * 60},
		}}
		got, err := overlap.MatchDates(at(14, 7, 0), shanghai)
		require.NoError(t, err)
		require.Equal(t, []string{"2026-11-13", "2026-11-14"}, got)
	})

	t.Run("unknown timezone is an error", func(t *testing.T) {
		_, err := PriceTimeWindows{Timezone: "Mars/Olympus", Weekdays: everyDay,
			Spans: []TimeSpan{{StartMinute: 0, EndMinute: 60}}}.MatchDates(at(13, 0, 30), time.UTC)
		require.Error(t, err)
	})
}

func TestPriceTimeWindows_Validate(t *testing.T) {
	valid := PriceTimeWindows{Timezone: "Asia/Shanghai", Weekdays: 127, Spans: []TimeSpan{{StartMinute: 0, EndMinute: 60}}}
	require.NoError(t, valid.Validate())

	atLimit := make([]TimeSpan, MaxPriceTimeSpans)
	for i := range atLimit {
		atLimit[i] = TimeSpan{StartMinute: int16(i * 60), EndMinute: int16(i*60 + 30)}
	}
	require.NoError(t, PriceTimeWindows{Timezone: "Asia/Shanghai", Weekdays: 127, Spans: atLimit}.Validate(), "exactly the maximum of windows is accepted")

	tooMany := make([]TimeSpan, MaxPriceTimeSpans+1)
	for i := range tooMany {
		tooMany[i] = TimeSpan{StartMinute: 0, EndMinute: 60}
	}
	cases := map[string]PriceTimeWindows{
		"no weekdays":      {Weekdays: 0, Spans: valid.Spans},
		"no spans":         {Weekdays: 127},
		"too many spans":   {Weekdays: 127, Spans: tooMany},
		"empty span":       {Weekdays: 127, Spans: []TimeSpan{{StartMinute: 60, EndMinute: 60}}},
		"span out of day":  {Weekdays: 127, Spans: []TimeSpan{{StartMinute: 0, EndMinute: 1441}}},
		"unknown timezone": {Timezone: "Mars/Olympus", Weekdays: 127, Spans: valid.Spans},
		"one bad span mid": {Weekdays: 127, Spans: []TimeSpan{{StartMinute: 0, EndMinute: 60}, {StartMinute: 5, EndMinute: 5}}},
	}
	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			require.Error(t, w.Validate())
		})
	}
}
