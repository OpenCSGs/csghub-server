package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestUploadFilesOnNewBranch(t *testing.T) {
	for _, tc := range []struct {
		name, branch string
		paths        []string
		ok           bool
	}{
		{"batch", "pr/files", []string{"dir/a", "b"}, true},
		{"no fallback", "", []string{"a", "b"}, false},
		{"same branch", "main", []string{"a", "b"}, false},
		{"duplicate", "pr/files", []string{"a", "a"}, false},
		{"unsafe path", "pr/files", []string{"../a", "b"}, false},
		{"missing path", "pr/files", []string{"a"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewRepoTester(t).WithHandleFunc(func(rp *RepoHandler) gin.HandlerFunc { return rp.UploadFilesOnNewBranch })
			tester.WithUser()
			tester.WithKV("repo_type", types.ModelRepo)
			buf := new(bytes.Buffer)
			w := multipart.NewWriter(buf)
			require.NoError(t, w.WriteField("branch", "main"))
			require.NoError(t, w.WriteField("new_branch", tc.branch))
			require.NoError(t, w.WriteField("message", "batch"))
			for _, p := range tc.paths {
				require.NoError(t, w.WriteField("file_path", p))
			}
			for _, data := range []string{"data", "\x00\xff"} {
				part, err := w.CreateFormFile("file", "file")
				require.NoError(t, err)
				_, err = part.Write([]byte(data))
				require.NoError(t, err)
			}
			require.NoError(t, w.Close())
			req := httptest.NewRequest(http.MethodPost, "/", buf)
			req.Header.Set("Content-Type", w.FormDataContentType())
			require.NoError(t, req.ParseMultipartForm(1024))
			tester.WithMultipartForm(req.MultipartForm)
			if tc.ok {
				tester.mocks.repo.EXPECT().CommitFiles(tester.Ctx(), types.CommitFilesReq{
					CurrentUser: "u", Namespace: "u", Name: "r", RepoType: types.ModelRepo, Revision: "main", NewBranch: "pr/files", Message: "batch",
					Files: []types.CommitFileReq{{Action: types.CommitActionCreate, Path: "dir/a", Content: "ZGF0YQ=="}, {Action: types.CommitActionCreate, Path: "b", Content: "AP8="}},
				}).Return(nil).Once()
			}
			tester.Execute()
			if tc.ok {
				tester.ResponseEq(t, http.StatusOK, tester.OKText, nil)
			} else {
				tester.ResponseEqCode(t, http.StatusBadRequest)
			}
		})
	}
}
