//go:build !ee && !saas

package text2video

const seedanceOptionsEnabled = false

func seedanceOptionsFor(_ CreateRequestInput) (seedanceOptions, error) {
	return seedanceOptions{}, &RequestValidationError{Message: "selected model does not support seedance options"}
}
