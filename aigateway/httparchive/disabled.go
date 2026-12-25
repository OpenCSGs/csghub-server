//go:build !ee && !saas

package httparchive

import (
	"context"
	"net/http"
	"opencsg.com/csghub-server/common/config"
)

func WrapTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		return http.DefaultTransport
	}
	return base
}
func Init(_ *config.Config) (func(), error) { return func() {}, nil }

func RegisterAuthHeader(_ string) {}

func WithAdaptedMessagesQuery(ctx context.Context, _ func() []byte) context.Context { return ctx }

func WithModelAttempt(req *http.Request, _ string) *http.Request { return req }

func WithObservedModelAttempt(req *http.Request, _ string, _ AttemptMetadata) *http.Request {
	return req
}

func StartExplorationLog() func() { return func() {} }
