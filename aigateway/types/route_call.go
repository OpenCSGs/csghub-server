package types

import "context"

type RouteCallTarget struct {
	Model      string
	UpstreamID int64
	Protocol   string
}
type routeCallTargetKey struct{}

func WithRouteCallTarget(ctx context.Context, target RouteCallTarget) context.Context {
	return context.WithValue(ctx, routeCallTargetKey{}, target)
}
func RouteCallTargetFromContext(ctx context.Context) RouteCallTarget {
	value, _ := ctx.Value(routeCallTargetKey{}).(RouteCallTarget)
	return value
}

// UpstreamLoadAtStart is a fresh observation of the gateway's busiest
// configured capacity dimension immediately before an upstream attempt.
type UpstreamLoadAtStart struct {
	Dimension string `json:"dimension"`
	Current   int64  `json:"current"`
	Limit     int64  `json:"limit"`
	Queued    bool   `json:"queued"`
}

type UpstreamLoadLookup func(ctx context.Context, model string, upstreamID int64) *UpstreamLoadAtStart
