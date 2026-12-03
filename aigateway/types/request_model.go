package types

import "context"

// requestModelContextKey carries the model ID the client asked for before
// automatic routing replaced it with the serving model.
type requestModelContextKey struct{}

// WithRequestModel attaches the requested model to ctx.  The planner sets it
// once per request, before applyAutoModel rewrites the model, so that anything
// built later from the same context (most importantly the metering event) can
// attribute the usage to the model the client actually named.
func WithRequestModel(ctx context.Context, requestModel string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestModelContextKey{}, requestModel)
}

// RequestModelFromContext returns the requested model.  It is empty when the
// request did not pass through the planner.
func RequestModelFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	requestModel, _ := ctx.Value(requestModelContextKey{}).(string)
	return requestModel
}
