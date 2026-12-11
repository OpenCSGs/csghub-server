package handler

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

func TestHFCreateRepoNamespaceAndVisibility(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      any
		repoType  types.RepositoryType
		namespace string
		private   bool
		createErr error
		want      int
	}{
		{
			name: "organization model", body: map[string]any{"name": "demo", "organization": "team", "visibility": "private"},
			repoType: types.ModelRepo, namespace: "team", private: true, want: http.StatusOK,
		},
		{
			name: "organization dataset", body: map[string]any{"name": "demo", "type": "dataset", "organization": "team", "visibility": "public"},
			repoType: types.DatasetRepo, namespace: "team", want: http.StatusOK,
		},
		{
			name: "personal with legacy private setting", body: map[string]any{"name": "demo", "organization": nil, "namespace": "other", "private": true},
			repoType: types.ModelRepo, namespace: "u", private: true, want: http.StatusOK,
		},
		{
			name: "organization denies creation", body: map[string]any{"name": "demo", "type": "dataset", "organization": "restricted"},
			repoType: types.DatasetRepo, namespace: "restricted", createErr: errorx.ErrForbidden, want: http.StatusForbidden,
		},
		{
			name: "organization repo already exists", body: map[string]any{"name": "demo", "organization": "team"},
			repoType: types.ModelRepo, namespace: "team", createErr: errorx.ErrRepoAlreadyExist, want: http.StatusConflict,
		},
		{
			name: "unsupported visibility", body: map[string]any{"name": "demo", "organization": "team", "visibility": "protected"},
			want: http.StatusBadRequest,
		},
		{
			name: "conflicting visibility", body: map[string]any{"name": "demo", "organization": "team", "visibility": "public", "private": true},
			want: http.StatusBadRequest,
		},
		{name: "null request", body: nil, want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewRepoTester(t).WithHandleFunc(func(h *RepoHandler) gin.HandlerFunc { return h.CreateRepo })
			tester.WithUser()
			repoPath := tc.namespace + "/demo"
			ctx := common.GinContextToStdContext(tester.Gctx())
			req := types.CreateRepoReq{
				Username: "u", Namespace: tc.namespace, RepoType: tc.repoType, Name: "demo", Private: tc.private,
			}
			switch tc.repoType {
			case types.ModelRepo:
				tester.mocks.model.EXPECT().Create(ctx, &types.CreateModelReq{CreateRepoReq: req}).
					Return(&types.Model{URL: repoPath}, tc.createErr).Once()
			case types.DatasetRepo:
				tester.mocks.dataset.EXPECT().Create(ctx, &types.CreateDatasetReq{CreateRepoReq: req}).
					Return(&types.Dataset{URL: repoPath}, tc.createErr).Once()
			}
			tester.WithBody(t, tc.body)
			tester.Execute()
			require.Equal(t, tc.want, tester.Response().Code, tester.Response().Body.String())
			if tc.want == http.StatusOK || tc.want == http.StatusConflict {
				require.Contains(t, tester.Response().Body.String(), `"url":"`+repoPath+`"`)
			}
		})
	}
}
