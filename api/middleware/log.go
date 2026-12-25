package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	commonlog "opencsg.com/csghub-server/common/log"
	commonutils "opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/common/utils/trace"
)

func Log() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if ctx.Request.URL.Path == "/healthz" {
			ctx.Next()
			return
		}

		startTime := time.Now()
		_ = trace.GetOrGenTraceID(ctx)

		// Default to 500 so that panics (which skip the assignment after
		// ctx.Next()) are logged with the correct status. Normal requests
		// overwrite this below once ctx.Next() returns successfully.
		status := http.StatusInternalServerError

		// Use defer to guarantee the log is always emitted, even when:
		//   1. The handler panics (e.g. broken pipe on a disconnected client)
		//      — without defer, the code after ctx.Next() is skipped entirely.
		//   2. The request context is canceled by client disconnection
		//      — slog handlers backed by OTel batch processors may silently
		//        drop records that carry a canceled context.
		defer func() {
			latency := time.Since(startTime).Milliseconds()

			// A hijacked (WebSocket) connection reports its own outcome: the
			// peer closing the socket is the normal end of the session, not a
			// client-aborted HTTP request.
			if upgradedStatus, ok := httpbase.GetUpgradedHTTPStatus(ctx); ok {
				status = upgradedStatus
			} else if ctx.Request.Context().Err() == context.Canceled {
				// If the client disconnected (timeout or explicit cancel),
				// override the logged status to 499.
				status = commonutils.StatusClientClosedRequest
			}

			// Derive a non-canceled context for the log call.
			// context.WithoutCancel preserves all values (trace ID, span, etc.)
			// but removes the cancellation signal, preventing downstream slog
			// handlers (especially OTel's BatchProcessor) from dropping the
			// record.
			logCtx := ctx.Request.Context()
			if logCtx.Err() != nil {
				logCtx = context.WithoutCancel(logCtx)
			}

			attrs := []slog.Attr{
				slog.String("ip", ctx.ClientIP()),
				slog.String("method", ctx.Request.Method),
				slog.String("start_time", startTime.Format(time.RFC3339)),
				slog.Int("latency(ms)", int(latency)),
				slog.Int("status", status),
				slog.String("current_user", httpbase.GetCurrentUser(ctx)),
				slog.Any("auth_type", httpbase.GetAuthType(ctx)),
				slog.String("url", commonlog.SafeURLString(ctx.Request.URL.RequestURI())),
				slog.String("full_path", ctx.FullPath()),
			}
			if origin, rejected := RejectedCORSOrigin(ctx); rejected {
				attrs = append(attrs,
					slog.String("origin", origin),
					slog.String("error_type", CORSOriginDenied),
					slog.String("request_id", trace.GetTraceIDInGinContext(ctx)),
				)
			}
			slog.LogAttrs(logCtx, slog.LevelInfo, "http request", attrs...)
		}()

		ctx.Next()

		// Only reached when ctx.Next() completes without panicking.
		// Overwrite the default 500 with the actual response status.
		status = ctx.Writer.Status()
	}
}

// DeprecatedRoute logs the matched route template and returns 410 Gone (RFC 9110 §15.5.11).
func DeprecatedRoute(ctx *gin.Context) {
	slog.InfoContext(ctx.Request.Context(), "deprecated API requested", "method", ctx.Request.Method, "route", ctx.FullPath())
	ctx.AbortWithStatus(http.StatusGone)
}
