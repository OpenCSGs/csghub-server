package router

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/moderation/handler"
)

// TestModerationBusinessRoutesRequirePlatformAPIKey verifies every moderation
// business endpoint rejects anonymous calls and accepts the shared platform token.
func TestModerationBusinessRoutesRequirePlatformAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerBusinessRoutes(engine.Group("/api/v1"), &config.Config{APIToken: "test-platform-token"},
		&handler.RepoHandler{}, &handler.SensitiveHandler{})

	paths := []string{
		"/api/v1/repo", "/api/v1/text", "/api/v1/image",
		"/api/v1/llmresp", "/api/v1/llmprompt",
		"/api/v1/media", "/api/v1/media/result",
	}
	for _, path := range paths {
		t.Run(path+"/anonymous", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
		})
		t.Run(path+"/wrong-token", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer wrong-token")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
		})
		t.Run(path+"/authorized", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer test-platform-token")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			// The gate passed and the handler rejected the malformed body, so the
			// request reached production business logic.
			require.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

// TestNewRouterRequiresAPIToken verifies the service fails closed instead of
// starting business endpoints with an empty platform token.
func TestNewRouterRequiresAPIToken(t *testing.T) {
	_, err := NewRouter(&config.Config{})
	require.ErrorContains(t, err, "non-empty APIToken")
}

// TestAuditAuthFailuresLogsRejectedRequests verifies anonymous attempts produce
// an alertable warning that identifies the path.
func TestAuditAuthFailuresLogsRejectedRequests(t *testing.T) {
	var logBuf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("", auditAuthFailures(), middleware.NeedAPIKey(&config.Config{APIToken: "k"}))
	group.POST("/api/v1/text", func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/text", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	out := logBuf.String()
	require.Contains(t, out, "moderation business request rejected")
	require.Contains(t, out, `"level":"WARN"`)
	require.Contains(t, out, `"path":"/api/v1/text"`)
}
