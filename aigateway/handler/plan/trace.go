package plan

import (
	"context"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// PreflightTracerName is the OpenTelemetry instrumentation scope shared by
// the preflight root span, its stage sub-spans, and execute-prepare spans.
const PreflightTracerName = "opencsg.com/csghub-server/aigateway/preflight"

// StartPreflightStage starts a child span named "aigateway.preflight.<stage>"
// under ctx and returns the derived context together with an end callback that
// records any non-nil error before ending the span.
func StartPreflightStage(ctx context.Context, stage string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	if ctx == nil {
		ctx = context.Background()
	}
	var opts []oteltrace.SpanStartOption
	if len(attrs) > 0 {
		opts = append(opts, oteltrace.WithAttributes(attrs...))
	}
	stageCtx, span := otel.Tracer(PreflightTracerName).Start(ctx, "aigateway.preflight."+stage, opts...)
	return stageCtx, func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, err.Error())
		}
		span.End()
	}
}

// WithGinStageSpan runs fn inside a "aigateway.preflight.<stage>" span attached
// to c.Request.Context() and restores the parent span on c.Request afterward
// while preserving any context values added during fn.
func WithGinStageSpan(c *gin.Context, stage string, fn func() error, attrs ...attribute.KeyValue) error {
	if c == nil || c.Request == nil {
		return fn()
	}
	parentSpan := oteltrace.SpanFromContext(c.Request.Context())
	stageCtx, end := StartPreflightStage(c.Request.Context(), stage, attrs...)
	c.Request = c.Request.WithContext(stageCtx)
	var err error
	defer func() {
		end(err)
		if c.Request != nil {
			c.Request = c.Request.WithContext(oteltrace.ContextWithSpan(c.Request.Context(), parentSpan))
		}
	}()
	err = fn()
	return err
}
