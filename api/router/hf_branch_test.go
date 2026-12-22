package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
)

func TestHFBranchRoutes(t *testing.T) {
	engine := gin.New()
	m := middleware.MiddlewareCollection{}
	m.Auth.NeedLogin = func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) }
	for _, prefix := range []string{"/csg", "/hf"} {
		createMappingRoutes(&engine.RouterGroup, prefix, m, &handler.HFDatasetHandler{}, &handler.RepoHandler{}, &handler.ModelHandler{}, &handler.UserHandler{}, &handler.GitHTTPHandler{})
		for _, repoType := range []string{"models", "datasets"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, prefix+"/api/"+repoType+"/owner/repo/branch/feature%2Fupload", nil)
			engine.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code, req.URL.Path)
		}
	}
}
