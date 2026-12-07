package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component"
)

func TestHFCreateBranch(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		code int
	}{
		{"created", nil, http.StatusOK},
		{"exists", errorx.ErrAlreadyExists, http.StatusConflict},
		{"forbidden", errorx.ErrForbidden, http.StatusForbidden},
		{"bad name", component.ErrInvalidHFBranch, http.StatusBadRequest},
		{"missing starting point", errorx.ErrGitCommitNotFound, http.StatusNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := mockcomponent.NewMockRepoComponent(t)
			repo.EXPECT().CreateHFBranch(mock.Anything, types.HFCreateBranchReq{
				RepoType: types.DatasetRepo, Namespace: "org", Name: "repo", CurrentUser: "user",
				Branch: "feature/upload", StartingPoint: "v1",
			}).Return(tt.err).Once()
			h := &RepoHandler{c: repo}
			r := gin.New()
			r.POST("/:namespace/:name/branch/*branchName", func(c *gin.Context) {
				httpbase.SetCurrentUser(c, "user")
				common.SetRepoTypeContext(c, types.DatasetRepo)
			}, h.HFCreateBranch)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/org/repo/branch/feature%2Fupload", strings.NewReader(`{"startingPoint":"v1"}`))
			r.ServeHTTP(w, req)
			require.Equal(t, tt.code, w.Code)
			if tt.err == nil {
				require.JSONEq(t, `{"ref":"refs/heads/feature/upload"}`, w.Body.String())
			}
			if tt.code == http.StatusNotFound {
				require.Equal(t, "RevisionNotFound", w.Header().Get("X-Error-Code"))
			}
		})
	}
}
