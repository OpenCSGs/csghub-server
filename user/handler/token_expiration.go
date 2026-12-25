package handler

import (
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/gin-gonic/gin"
)

// The legacy refresh route has no expiry path segment. Accept an optional
// query field or JSON field and reject ambiguous or empty values.
func refreshExpiration(c *gin.Context) (time.Time, bool, error) {
	fields := make([]string, 0, 1)
	clear := false
	keys := []string{"expired_at", "new_expired_at"}
	for _, key := range keys {
		fields = append(fields, c.Request.URL.Query()[key]...)
	}
	if c.Request.ContentLength != 0 {
		var body map[string]json.RawMessage
		// A chunked request can end before the first JSON value. Keep
		// validating the query in that case. Truncated JSON is still an error.
		if err := c.ShouldBindJSON(&body); err != nil && (c.Request.ContentLength > 0 || !errors.Is(err, io.EOF)) {
			return time.Time{}, false, err
		}
		for _, key := range keys {
			if value, ok := body[key]; ok {
				clear = string(value) == "null"
				var raw string
				if err := json.Unmarshal(value, &raw); err != nil {
					return time.Time{}, false, err
				}
				fields = append(fields, raw)
			}
		}
	}
	if len(fields) == 0 {
		return time.Time{}, false, nil
	}
	if len(fields) != 1 {
		return time.Time{}, false, errors.New("supply a single expiration")
	}
	if clear {
		return time.Time{}, true, nil
	}
	at, err := time.Parse(time.RFC3339, fields[0])
	if err != nil || at.IsZero() {
		return time.Time{}, false, errors.New("expiration must be a valid timestamp")
	}
	return at, false, nil
}
