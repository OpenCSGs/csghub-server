package component

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func newSeedSpace(t *testing.T, sdk string) (*testSpaceWithMocks, types.CreateSpaceReq) {
	t.Helper()
	ctx := t.Context()
	sc := initializeTestSpaceComponent(ctx, t)
	req := types.CreateSpaceReq{
		Sdk: sdk, ResourceID: 1,
		CreateRepoReq: types.CreateRepoReq{Namespace: "team", Name: "demo", Username: "owner"},
	}
	sc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SpaceResource{ID: 1}, nil).Once()
	sc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, mock.Anything, mock.Anything).Return(&types.CheckExclusiveResp{}, nil).Once()
	if sdk == types.DOCKER.Name {
		req.Template = "ChatUI"
		sc.templateStore = sc.mocks.stores.SpaceTemplateMock()
		sc.mocks.stores.SpaceTemplateMock().EXPECT().FindByName(ctx, sdk, req.Template).Return(&database.SpaceTemplate{Path: "model_chatui"}, nil).Once()
	}
	return sc, req
}

func commitSpaceSeed(t *testing.T, sc *testSpaceWithMocks, req types.CreateSpaceReq, extra []types.SpaceSeedFile) map[string]string {
	t.Helper()
	ctx := t.Context()
	sc.mocks.components.repo.EXPECT().CreateRepo(ctx, mock.Anything).Return(nil, &database.Repository{ID: 1}, nil, nil).Once()
	sc.mocks.stores.SpaceMock().EXPECT().CreateAndUpdateRepoPath(ctx, mock.Anything, "team/demo").Return(&database.Space{ID: 1}, nil).Once()
	files := make(map[string]string)
	sc.mocks.gitServer.EXPECT().CommitFiles(ctx, mock.Anything).Run(func(_ context.Context, commit gitserver.CommitFilesReq) {
		for _, f := range commit.Files {
			require.NotContains(t, files, f.Path)
			content, err := base64.StdEncoding.DecodeString(f.Content)
			require.NoError(t, err)
			files[f.Path] = string(content)
		}
	}).Return(nil).Once()
	done := make(chan struct{})
	sc.mocks.components.repo.EXPECT().SendAssetManagementMsg(mock.Anything, mock.Anything).Run(func(context.Context, types.RepoNotificationReq) {
		close(done)
	}).Return(nil).Once()
	_, err := sc.CreateWithFiles(ctx, req, extra)
	require.NoError(t, err)
	<-done
	return files
}

func TestSpaceChatUISeedWithoutBuildPolicy(t *testing.T) {
	t.Chdir("..")
	template, err := os.ReadFile("docker/spaces/templates/model_chatui/Dockerfile")
	require.NoError(t, err)
	sc, req := newSeedSpace(t, types.DOCKER.Name)
	files := commitSpaceSeed(t, sc, req, nil)
	require.Equal(t, string(template), files["Dockerfile"])
	require.NotContains(t, files["Dockerfile"], "{{BASE}}")
	require.NotEmpty(t, files["serve-cpu.sh"])
}

func TestSpaceChatUISeedUserDockerfile(t *testing.T) {
	t.Chdir("..")
	sc, req := newSeedSpace(t, types.DOCKER.Name)
	const body = "FROM {{BASE}}\n# user supplied\n"
	files := commitSpaceSeed(t, sc, req, []types.SpaceSeedFile{{Path: "Dockerfile", Content: []byte(body)}})
	require.Equal(t, body, files["Dockerfile"])
	require.NotEmpty(t, files["serve-cpu.sh"])
}

func TestSpaceTemplateSeedOtherSDKs(t *testing.T) {
	t.Chdir("..")
	for _, sdk := range []string{types.MCPSERVER.Name, types.NGINX.Name} {
		t.Run(sdk, func(t *testing.T) {
			sc, req := newSeedSpace(t, sdk)
			files := commitSpaceSeed(t, sc, req, nil)
			dir := filepath.Join("docker/spaces/templates", sdk)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.NotEmpty(t, entries)
			for _, entry := range entries {
				raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
				require.NoError(t, err)
				require.Equal(t, string(raw), files[entry.Name()])
			}
			require.NotContains(t, files, "Dockerfile")
		})
	}
}

func TestSpaceChatUISeedTemplatePath(t *testing.T) {
	t.Chdir(t.TempDir())
	sc := initializeTestSpaceComponent(t.Context(), t)
	require.NoError(t, os.MkdirAll("docker/spaces/templates/model_chatui", 0700))
	for _, name := range []string{"model_chatui/", "./model_chatui", "other/../model_chatui"} {
		_, err := sc.genTemplateCommitFiles(name, nil)
		require.ErrorContains(t, err, "missing ChatUI Dockerfile")
	}
	files, err := sc.genTemplateCommitFiles("./model_chatui/", []types.SpaceSeedFile{{Path: "Dockerfile"}})
	require.NoError(t, err)
	require.Empty(t, files)
}
