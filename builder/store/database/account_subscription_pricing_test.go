package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestSubscriptionCharge(t *testing.T) {
	for _, tc := range []struct {
		name     string
		skuType  types.SKUType
		discount float64
		want     float64
	}{
		{"csglite discount", types.SKUCSGLite, 0.8, 3121},
		{"csglite rounds half fen up", types.SKUCSGLite, 0.5, 1951},
		{"csglite full price", types.SKUCSGLite, 1, 3901},
		{"csglite unspecified discount", types.SKUCSGLite, 0, 3901},
		{"csghub usage discount does not reduce subscription price", types.SKUCSGHub, 0.8, 3901},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, subscriptionCharge(&AccountPrice{SkuType: tc.skuType, SkuPrice: 3901, Discount: tc.discount}))
		})
	}
}

func TestSubscriptionFeeGapUsesProductPricing(t *testing.T) {
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	sub := &AccountSubscription{LastPeriodStart: start, LastPeriodEnd: end}
	store := &accountSubscriptionStoreImpl{}
	for _, tc := range []struct {
		name string
		sku  types.SKUType
		want float64
	}{
		{"csglite uses discounted prices", types.SKUCSGLite, 600},
		{"csghub retains list prices", types.SKUCSGHub, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pre := AccountPrice{SkuType: tc.sku, SkuPrice: 1000, Discount: 0.8}
			post := &AccountPrice{SkuType: tc.sku, SkuPrice: 2000, Discount: 0.7}
			gap, err := store.calculateFeeGap(pre, post, start, sub, end)
			require.NoError(t, err)
			require.Equal(t, tc.want, gap)
		})
	}
	pre := AccountPrice{SkuType: types.SKUCSGLite, SkuPrice: 2000, Discount: 0.5}
	post := &AccountPrice{SkuType: types.SKUCSGLite, SkuPrice: 2000, Discount: 0.8}
	gap, err := store.calculateFeeGap(pre, post, start.Add(end.Sub(start)/2), sub, end)
	require.NoError(t, err)
	require.Equal(t, float64(300), gap, "plan changes compare discounted prices even when list prices match")
}

// TestSubscriptionPeriodEndTimeCalendarBoundaries verifies explicit month-end and leap-year contracts.
func TestSubscriptionPeriodEndTimeCalendarBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		start  string
		months int64
		end    string
	}{
		{"quarter ending in February", "2026-11-30", 3, "2027-02-28"},
		{"January month end", "2027-01-31", 1, "2027-02-28"},
		{"leap February", "2028-01-31", 1, "2028-02-29"},
		{"thirty day target", "2027-05-31", 1, "2027-06-30"},
		{"year boundary", "2026-12-31", 3, "2027-03-31"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, err := time.Parse(time.DateOnly, tc.start)
			require.NoError(t, err)
			want, err := time.Parse(time.DateOnly, tc.end)
			require.NoError(t, err)
			// Keep a non-midnight time so clamping cannot silently discard the time of day.
			start = start.Add(12*time.Hour + 34*time.Minute + 56*time.Second)
			want = want.Add(12*time.Hour + 34*time.Minute + 56*time.Second)
			got, err := calculatePeriodEndTime(start, &AccountPrice{SkuUnit: tc.months, SkuUnitType: types.UnitMonth}, start, 0)
			require.NoError(t, err)
			require.True(t, want.Equal(got), "period end: got %s, want %s", got, want)
		})
	}
}

// Existing subscriptions can have UTC and local timestamps in the same row
// while the historical migration is being resumed.
func TestSubscriptionPeriodEndTimeMixedTimestampTypes(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	previous := config.GetGlobalTimeZone()
	config.SetGlobalTimeZone(loc)
	t.Cleanup(func() { config.SetGlobalTimeZone(previous) })
	price := &AccountPrice{SkuUnit: 1, SkuUnitType: types.UnitMonth}
	for _, tc := range []struct {
		name, start, current, want string
	}{
		{"first of month", "2026-03-01 01:00", "2026-05-01 01:00", "2026-06-01 01:00"},
		{"leap day", "2028-01-31 01:00", "2028-01-31 01:00", "2028-02-29 01:00"},
		{"restore day after February", "2028-01-31 01:00", "2028-02-29 01:00", "2028-03-31 01:00"},
		{"month gap across year", "2026-12-01 01:00", "2027-01-01 01:00", "2027-02-01 01:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(s string) time.Time {
				t.Helper()
				v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
				require.NoError(t, err)
				return v
			}
			start, current, want := parse(tc.start), parse(tc.current), parse(tc.want)
			for _, anchor := range []time.Time{start, start.UTC()} {
				for _, period := range []time.Time{current, current.UTC()} {
					got, err := calculatePeriodEndTime(period, price, anchor, monthDiff(anchor, period))
					require.NoError(t, err)
					require.True(t, want.Equal(got), "anchor %v, period %v: got %v, want %v", anchor, period, got, want)
				}
			}
		})
	}
}
