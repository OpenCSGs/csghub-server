package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

// TestSensitiveRoutesRequirePlatformAPIKey verifies the sensitive-check proxy
// cannot be reached anonymously. These handlers forward to the moderation
// service with the platform token, so the route must enforce the same gate.
func TestSensitiveRoutesRequirePlatformAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{APIToken: "test-platform-token"}
	sensitive, err := handler.NewSensitiveHandler(cfg)
	require.NoError(t, err)

	engine := gin.New()
	registerSensitiveRoutes(engine.Group("/api/v1"), middleware.NeedAPIKey(cfg), sensitive)

	for _, path := range []string{"/api/v1/sensitive/text", "/api/v1/sensitive/image"} {
		for _, tc := range []struct {
			name string
			auth string
			want int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"wrong token", "Bearer wrong-token", http.StatusUnauthorized},
			{"valid token", "Bearer test-platform-token", http.StatusOK},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"scenario":"chat_detection","text":"hello"}`))
				req.Header.Set("Content-Type", "application/json")
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)

				require.Equal(t, tc.want, rec.Code)
			})
		}
	}
}
