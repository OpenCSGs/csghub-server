package modelscope

import "testing"

func TestParseRange(t *testing.T) {
	for _, tc := range []struct {
		value      string
		start, end int64
		valid      bool
	}{{"bytes=2-5", 2, 5, true}, {"bytes=8-", 8, 9, true}, {"bytes=-3", 7, 9, true}, {"bytes=12-", 0, 0, false}, {"bytes=1-2,4-5", 0, 0, false}} {
		s, e, err := ParseRange(tc.value, 10)
		if (err == nil) != tc.valid || (tc.valid && (s != tc.start || e != tc.end)) {
			t.Errorf("%s: %d %d %v", tc.value, s, e, err)
		}
	}
}
