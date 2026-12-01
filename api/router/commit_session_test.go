package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type sessionRouteProbe struct{}

func (sessionRouteProbe) CreateCommitSession(c *gin.Context) {
	c.String(200, "create "+c.Param("revision"))
}

func (sessionRouteProbe) CommitSessionBatch(c *gin.Context) {
	c.String(200, "batch "+c.Param("revision"))
}

func (sessionRouteProbe) FinalizeCommitSession(c *gin.Context) {
	c.String(200, "finalize "+c.Param("revision"))
}

func (sessionRouteProbe) AbortCommitSession(c *gin.Context) {
	c.String(200, "abort "+c.Param("revision"))
}

func TestCommitSessionRoutes(t *testing.T) {
	r := gin.New()
	registerCommitSessionRoutes(r.Group("/api/v1/models"), func(c *gin.Context) { c.Header("X-Auth", "checked") }, sessionRouteProbe{})
	for _, tt := range []struct{ path, want string }{
		{"main", "create main"},
		{"main/batch", "batch main"},
		{"main/%62atch", "batch main"},
		{"feature%2Fbatch", "create feature/batch"},
		{"feature%2Fbatch/batch", "batch feature/batch"},
		{"feature%2Fbatch/finalize", "finalize feature/batch"},
		{"feature%2Fbatch/abort", "abort feature/batch"},
		{"a%252Fb/abort", "abort a%2Fb"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/models/org/repo/commit_session/"+tt.path, nil))
			require.Equal(t, 200, w.Code)
			require.Equal(t, tt.want, w.Body.String())
			require.Equal(t, "checked", w.Header().Get("X-Auth"))
		})
	}

	for _, path := range []string{
		"/api/v1/models/org/repo/commit_session/main/unknown",
		"/api/v1/models/org%2Frepo/commit_session/feature/batch",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		require.Equal(t, http.StatusNotFound, w.Code, path)
	}
}
