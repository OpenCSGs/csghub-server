package errorx

import (
	stdcontext "context"
	"errors"
	"strings"
)

// IsDependencyTimeout recognizes application deadlines and PostgreSQL statement timeouts.
func IsDependencyTimeout(err error) bool {
	if errors.Is(err, stdcontext.DeadlineExceeded) {
		return true
	}
	var pgErr interface {
		error
		SQLState() string
	}
	return errors.As(err, &pgErr) && pgErr.SQLState() == "57014" && strings.Contains(pgErr.Error(), "statement timeout")
}
