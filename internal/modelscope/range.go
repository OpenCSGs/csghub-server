package modelscope

import (
	"errors"
	"strconv"
	"strings"
)

// ParseRange parses one HTTP byte range and returns inclusive offsets.
func ParseRange(value string, size int64) (int64, int64, error) {
	bad := errors.New("invalid range")
	if size <= 0 || !strings.HasPrefix(value, "bytes=") {
		return 0, 0, bad
	}
	value = strings.TrimPrefix(value, "bytes=")
	if strings.Contains(value, ",") {
		return 0, 0, bad
	}
	parts := strings.Split(value, "-")
	if len(parts) != 2 {
		return 0, 0, bad
	}
	if parts[0] == "" {
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, bad
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, nil
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, bad
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return 0, 0, bad
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, nil
}
