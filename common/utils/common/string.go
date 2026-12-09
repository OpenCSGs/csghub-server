package common

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"opencsg.com/csghub-server/common/errorx"
)

func JsonStrToMap(jsonStr string) (map[string]string, error) {
	var resMap map[string]string
	if len(strings.TrimSpace(jsonStr)) == 0 {
		return map[string]string{}, nil
	}
	err := json.Unmarshal([]byte(jsonStr), &resMap)
	if err != nil {
		err = errorx.InternalServerError(err, nil)
	}
	return resMap, err
}

// TruncString return a substring if the input string is larger than limit size, truncated string ends with "..."
func TruncString(s string, limit int) string {
	if len(s) <= limit {
		return s
	}

	s1 := []byte(s[:limit])
	s1[limit-1] = '.'
	s1[limit-2] = '.'
	s1[limit-3] = '.'
	return string(s1)
}

func TruncStringByRune(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}

	// Reserve 3 runes for "..."
	if limit <= 3 {
		return string(runes[:limit])
	}

	return string(runes[:limit-3]) + "..."
}

func MD5Hash(s string) string {
	hash := md5.New()
	hash.Write([]byte(s))
	hashBytes := hash.Sum(nil)

	return hex.EncodeToString(hashBytes)
}

func SHA256(s string) string {
	hash := sha256.New()
	hash.Write([]byte(s))
	hashBytes := hash.Sum(nil)
	return hex.EncodeToString(hashBytes)
}

func SafeDeref(p *string) string {
	if p != nil {
		return *p
	}
	return ""
}

// AllocStringPtr returns a pointer to a heap-allocated copy of the string
// This ensures the string has a stable lifetime and can be safely stored in structs
func AllocStringPtr(s string) *string {
	// Allocate on heap explicitly to ensure stable lifetime
	ptr := new(string)
	*ptr = s
	return ptr
}

// DedupeNonEmptyStrings trims whitespace and removes empty or duplicate entries while preserving order.
func DedupeNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}
