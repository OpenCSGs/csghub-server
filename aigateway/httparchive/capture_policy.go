package httparchive

import "context"

type withoutCaptureKey struct{}

// WithoutCapture excludes an exchange from HTTP archiving while preserving its transport.
func WithoutCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutCaptureKey{}, true)
}
