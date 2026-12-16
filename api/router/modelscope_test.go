package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
)

func TestModelScopeRoutesCoexistWithMSHuggingFaceRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ms := r.Group("/ms")
	ms.GET("/:namespace/:name/resolve/:branch/*file_path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	ms.GET("/api/models/:namespace/:name", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	ms.POST("/api/models/:namespace/:name/commit/:revision", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	registerModelScopeRoutes(r.Group(""), &handler.ModelScopeHandler{})
	routes := make(map[string]bool)
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	require.True(t, routes["GET /ms/api/v1/models/:namespace/:name/repo/files"])
	require.True(t, routes["POST /ms/api/v1/repos/models/:namespace/:name/commit/*revision"])

	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/ms/api/models/a/b", 204}, {"POST", "/ms/api/models/a/b/commit/main", 204}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, tc.want, w.Code, tc.path)
	}
}

func TestModelScopeCreationAndDatasetUploadRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerModelScopeRoutes(r.Group(""), &handler.ModelScopeHandler{})
	routes := map[string]bool{}
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{
		"POST /ms/api/v1/models", "POST /ms/api/v1/datasets",
		"POST /ms/api/v1/repos/datasets/:namespace/:name/info/lfs/objects/batch",
		"PUT /ms/api/v1/repos/datasets/:namespace/:name/objects/:oid/:size",
		"POST /ms/api/v1/repos/datasets/:namespace/:name/commit/*revision",
	} {
		require.True(t, routes[route], route)
	}
}

func TestModelScopeCommitRouteAcceptsNestedBranch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Route matching is enough here; the handler deliberately rejects an empty body.
	registerModelScopeRoutes(r.Group(""), &handler.ModelScopeHandler{})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/ms/api/v1/repos/models/alice/repo/commit/feature/new", nil))
	require.NotEqual(t, http.StatusNotFound, w.Code)
}
