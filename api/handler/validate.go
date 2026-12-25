package handler

import (
	"regexp"

	"github.com/go-playground/validator/v10"
)

var (
	Validate             *validator.Validate = validator.New()
	logLabelValuePattern                     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,252}$`)
)

func isValidLogLabelValue(value string) bool {
	return logLabelValuePattern.MatchString(value)
}
