package component

import (
	"fmt"
	"regexp"
	"strings"

	"opencsg.com/csghub-server/common/errorx"
)

// matchProtectedBranchPattern reports whether branch matches an anchored
// protected-branch pattern. '*' matches any sequence including '/', and '?'
// matches exactly one character.
func matchProtectedBranchPattern(pattern, branch string) bool {
	if pattern == branch {
		return true
	}
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return false
	}
	return re.MatchString(branch)
}

func validateProtectedBranchPattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("%w: branch pattern is required", errorx.ErrBadRequest)
	}
	if len(pattern) > 255 {
		return fmt.Errorf("%w: branch pattern is too long", errorx.ErrBadRequest)
	}
	if strings.HasPrefix(pattern, "/") {
		return fmt.Errorf("%w: branch pattern must not start with '/'", errorx.ErrBadRequest)
	}
	for _, r := range pattern {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: branch pattern contains whitespace or control characters", errorx.ErrBadRequest)
		}
	}
	return nil
}
