package common

import "strings"

// VideoResolution describes a standard video tier. Presets leave Ratio unset.
type VideoResolution struct {
	Tier       int64
	Resolution string
	Ratio      string
}

// The nominal pixel dimensions can differ from both the tier and the
// simplified aspect ratio, even within one tier across model generations.
var videoDimensions = map[[2]int64]VideoResolution{
	{854, 480}: {480, "480p", "16:9"}, {864, 496}: {480, "480p", "16:9"},
	{752, 560}: {480, "480p", "4:3"}, {640, 640}: {480, "480p", "1:1"},
	{560, 752}: {480, "480p", "3:4"}, {480, 854}: {480, "480p", "9:16"},
	{496, 864}: {480, "480p", "9:16"}, {992, 432}: {480, "480p", "21:9"},
	{1280, 720}: {720, "720p", "16:9"}, {1112, 834}: {720, "720p", "4:3"},
	{960, 960}: {720, "720p", "1:1"}, {834, 1112}: {720, "720p", "3:4"},
	{720, 1280}: {720, "720p", "9:16"}, {1470, 630}: {720, "720p", "21:9"},
	{1920, 1080}: {1080, "1080p", "16:9"}, {1664, 1248}: {1080, "1080p", "4:3"},
	{1440, 1440}: {1080, "1080p", "1:1"}, {1248, 1664}: {1080, "1080p", "3:4"},
	{1080, 1920}: {1080, "1080p", "9:16"}, {2206, 946}: {1080, "1080p", "21:9"},
	{3840, 2160}: {2160, "4k", "16:9"}, {3326, 2494}: {2160, "4k", "4:3"},
	{2880, 2880}: {2160, "4k", "1:1"}, {2494, 3326}: {2160, "4k", "3:4"},
	{2160, 3840}: {2160, "4k", "9:16"}, {4398, 1886}: {2160, "4k", "21:9"},
}

// ParseVideoResolution recognizes native presets and standard WxH sizes.
func ParseVideoResolution(size string) (VideoResolution, bool) {
	s := strings.ToLower(strings.TrimSpace(size))
	switch s {
	case "480p":
		return VideoResolution{Tier: 480, Resolution: s}, true
	case "720p":
		return VideoResolution{Tier: 720, Resolution: s}, true
	case "1080p":
		return VideoResolution{Tier: 1080, Resolution: s}, true
	case "4k":
		return VideoResolution{Tier: 2160, Resolution: s}, true
	}
	w, h, ok := parseResolutionWxHPair(s)
	if !ok || w <= 0 || h <= 0 {
		return VideoResolution{}, false
	}
	if spec, ok := videoDimensions[[2]int64{w, h}]; ok {
		return spec, true
	}
	// Keep older exact-ratio requests such as 640x480 and 720x720.
	tier := min(w, h)
	preset, ok := map[int64]string{480: "480p", 720: "720p", 1080: "1080p"}[tier]
	if !ok {
		return VideoResolution{}, false
	}
	for _, r := range []struct {
		w, h  int64
		ratio string
	}{{16, 9, "16:9"}, {4, 3, "4:3"}, {1, 1, "1:1"}, {3, 4, "3:4"}, {9, 16, "9:16"}} {
		if w%r.w == 0 && h%r.h == 0 && w/r.w == h/r.h {
			return VideoResolution{tier, preset, r.ratio}, true
		}
	}
	return VideoResolution{}, false
}

// ParseVideoTier also accepts numeric price boundaries and preserves the
// previous long-edge behavior for other providers' non-standard sizes.
func ParseVideoTier(size string) (int64, bool) {
	if spec, ok := ParseVideoResolution(size); ok {
		return spec.Tier, true
	}
	if w, h, ok := parseResolutionWxHPair(strings.TrimSpace(size)); ok {
		return max(w, h), w > 0 && h > 0
	}
	return ParseResolutionMaxSide(size)
}
