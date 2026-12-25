package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNoStoreNoReferrerMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("sets single-valued headers on early abort and overwritten downstream headers", func(t *testing.T) {
		r := gin.New()
		r.GET("/abort", NoStoreNoReferrer(), func(c *gin.Context) {
			c.AbortWithStatus(http.StatusUnauthorized)
		})
		r.GET("/overwrite", NoStoreNoReferrer(), func(c *gin.Context) {
			c.Writer.Header().Add("Cache-Control", "no-store")
			c.Writer.Header().Add("Pragma", "no-cache")
			c.Writer.Header().Add("Referrer-Policy", "no-referrer")
			c.String(http.StatusOK, "ok")
		})

		for _, tc := range []struct {
			path   string
			status int
		}{
			{path: "/abort", status: http.StatusUnauthorized},
			{path: "/overwrite", status: http.StatusOK},
		} {
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, tc.status, resp.Code)
			require.Equal(t, []string{"no-store"}, resp.Header().Values("Cache-Control"))
			require.Equal(t, []string{"no-cache"}, resp.Header().Values("Pragma"))
			require.Equal(t, []string{"no-referrer"}, resp.Header().Values("Referrer-Policy"))
		}
	})

	t.Run("NoStoreNoReferrerForPaths scopes headers to matched cleaned paths", func(t *testing.T) {
		r := gin.New()
		r.RedirectTrailingSlash = false
		r.Use(SensitiveFederationProxyNoStoreNoReferrer())
		r.Use(func(c *gin.Context) {
			if c.GetHeader("Authorization") == "Bearer invalid" {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			c.Next()
		})
		r.GET("/api/v1/federation-adapter/oauth/authorize", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.GET("/api/v1/federation-adapter/authorizations", func(c *gin.Context) { c.Status(http.StatusOK) })

		for _, reqPath := range []string{
			"/api/v1/federation-adapter/oauth/authorize",
			"/api/v1/federation-adapter/oauth/authorize/",
		} {
			req := httptest.NewRequest(http.MethodGet, reqPath, nil)
			req.Header.Set("Authorization", "Bearer invalid")
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, req)
			require.Equal(t, http.StatusUnauthorized, resp.Code)
			require.Equal(t, []string{"no-store"}, resp.Header().Values("Cache-Control"))
			require.Equal(t, []string{"no-cache"}, resp.Header().Values("Pragma"))
			require.Equal(t, []string{"no-referrer"}, resp.Header().Values("Referrer-Policy"))
		}

		otherResp := httptest.NewRecorder()
		r.ServeHTTP(otherResp, httptest.NewRequest(http.MethodGet, "/api/v1/federation-adapter/authorizations", nil))
		require.Equal(t, http.StatusOK, otherResp.Code)
		require.Empty(t, otherResp.Header().Values("Cache-Control"))
		require.Empty(t, otherResp.Header().Values("Pragma"))
		require.Empty(t, otherResp.Header().Values("Referrer-Policy"))
	})
}
