package router

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

// TestMetricsRouteRequiresPlatformAPIKey verifies the production metrics route
// rejects anonymous and wrong-token scrapes, accepts the platform token, and
// emits an alertable warning for rejected requests.
func TestMetricsRouteRequiresPlatformAPIKey(t *testing.T) {
	var logBuf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerMetricsRoute(engine, middleware.NeedAPIKey(&config.Config{APIToken: "metrics-token"}))

	for _, tc := range []struct {
		name, auth string
		want       int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"wrong token", "Bearer wrong-token", http.StatusUnauthorized},
		{"valid token", "Bearer metrics-token", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code)
			if tc.want == http.StatusOK {
				require.Contains(t, rec.Body.String(), "go_")
			}
		})
	}

	out := logBuf.String()
	require.Contains(t, out, "metrics request rejected")
	require.Contains(t, out, `"level":"WARN"`)
	require.Contains(t, out, `"path":"/metrics"`)
}
