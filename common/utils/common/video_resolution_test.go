package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVideoResolutionMatrix(t *testing.T) {
	for _, tt := range []struct {
		tier   int64
		preset string
		sizes  []string
	}{
		{480, "480p", []string{"854x480", "752x560", "640x640", "560x752", "480x854", "992x432"}},
		{480, "480p", []string{"864x496", "640x480", "480x480", "480x640", "496x864"}},
		{720, "720p", []string{"1280x720", "1112x834", "960x960", "834x1112", "720x1280", "1470x630"}},
		{1080, "1080p", []string{"1920x1080", "1664x1248", "1440x1440", "1248x1664", "1080x1920", "2206x946"}},
		{2160, "4k", []string{"3840x2160", "3326x2494", "2880x2880", "2494x3326", "2160x3840", "4398x1886"}},
	} {
		ratios := []string{"16:9", "4:3", "1:1", "3:4", "9:16", "21:9"}
		for i, size := range tt.sizes {
			got, ok := ParseVideoResolution(size)
			require.True(t, ok, size)
			require.Equal(t, VideoResolution{tt.tier, tt.preset, ratios[i]}, got, size)
		}
		got, ok := ParseVideoResolution(tt.preset)
		require.True(t, ok)
		require.Equal(t, VideoResolution{Tier: tt.tier, Resolution: tt.preset}, got)
	}
	for size, tier := range map[string]int64{"480P": 480, "720P": 720, "720": 720, "1080P": 1080, "4K": 2160, "2160": 2160, " 720 × 1280 ": 720, "832x480": 832, "1344x768": 1344, "768P": 768} {
		got, ok := ParseVideoTier(size)
		require.True(t, ok, size)
		require.Equal(t, tier, got, size)
	}
	for _, bad := range []string{"", "0", "0x720", "720x0", "720x-1", "720xx1280", "720x9223372036854775808", "-480P", "4kk"} {
		_, ok := ParseVideoTier(bad)
		require.False(t, ok, bad)
	}
	for _, other := range []string{"1024x1792", "832x480", "1344x768", "768P", "2K", "720", "720x1281"} {
		_, ok := ParseVideoResolution(other)
		require.False(t, ok, other)
	}
	n, ok := ParseResolutionMaxSide("2048x1024")
	require.True(t, ok)
	require.Equal(t, int64(2048), n)
}
