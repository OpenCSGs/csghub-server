package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
)

// TestUserAndPersonalTokenUpdateRoutes verifies that both PUT routes register
// and token edits check the username independently of the token ID.
func TestUserAndPersonalTokenUpdateRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(ctx *gin.Context) { httpbase.SetCurrentUser(ctx, "alice") })
	addUserUpdateRoutes(r.Group("/api/v1/user"), func(ctx *gin.Context) {
		require.Equal(t, "42", ctx.Param("id"))
		ctx.Status(http.StatusNoContent)
	}, func(ctx *gin.Context) {
		require.Equal(t, "alice", ctx.Param("id"))
		require.Equal(t, "17", ctx.Param("token_id"))
		ctx.Status(http.StatusNoContent)
	})
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/v1/user/42", http.StatusNoContent},
		{"/api/v1/user/alice/access-tokens/17", http.StatusNoContent},
		{"/api/v1/user/bob/access-tokens/17", http.StatusUnauthorized},
	} {
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodPut, tc.path, nil))
		require.Equal(t, tc.code, response.Code, tc.path)
	}
}
