package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockgitserver "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func newSecurityEvalDatasetComponent(t *testing.T) (*evaluationComponentImpl, *mockdatabase.MockRepoStore, *mockcomponent.MockRepoComponent, *mockgitserver.MockGitServer) {
	t.Helper()
	repos := mockdatabase.NewMockRepoStore(t)
	repoComponent := mockcomponent.NewMockRepoComponent(t)
	git := mockgitserver.NewMockGitServer(t)
	return &evaluationComponentImpl{
		repoStore:     repos,
		repoComponent: repoComponent,
		git:           git,
	}, repos, repoComponent, git
}

func securityEvalTestRepo() *database.Repository {
	return &database.Repository{
		ID:            1,
		Path:          "owner/ds",
		Name:          "ds",
		DefaultBranch: "main",
		Source:        types.LocalSource,
	}
}

// expectSecurityEvalRepo wires the repo lookup, read permission and commit pin
// that every resolveSecurityEvalDatasets case needs.
func expectSecurityEvalRepo(
	t *testing.T,
	ctx context.Context,
	repos *mockdatabase.MockRepoStore,
	repoComponent *mockcomponent.MockRepoComponent,
	git *mockgitserver.MockGitServer,
	repo *database.Repository,
) {
	t.Helper()
	repos.EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "owner", "ds").Return(repo, nil).Once()
	repoComponent.EXPECT().CheckUserRepoPermission(mock.Anything, "user", repo, rebac.RepositoryCanRead).Return(true, nil).Once()
	git.EXPECT().GetRepoLastCommit(mock.Anything, mock.MatchedBy(func(req gitserver.GetRepoLastCommitReq) bool {
		return req.Namespace == "owner" && req.Name == "ds" && req.Ref == "main"
	})).Return(&types.Commit{ID: "sha1"}, nil).Once()
}

func TestResolveSecurityEvalDatasetsForbidden(t *testing.T) {
	ctx := context.Background()
	c, repos, repoComponent, _ := newSecurityEvalDatasetComponent(t)
	repo := securityEvalTestRepo()
	repos.EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "owner", "ds").Return(repo, nil).Once()
	repoComponent.EXPECT().CheckUserRepoPermission(mock.Anything, "user", repo, rebac.RepositoryCanRead).Return(false, nil).Once()

	_, err := c.resolveSecurityEvalDatasets(ctx, "user", []string{"owner/ds"}, nil)
	require.Error(t, err)
	require.True(t, errors.Is(err, errorx.ErrForbidden))
}

func TestResolveSecurityEvalDatasetsV2Directories(t *testing.T) {
	ctx := context.Background()
	c, repos, repoComponent, git := newSecurityEvalDatasetComponent(t)
	repo := securityEvalTestRepo()
	expectSecurityEvalRepo(t, ctx, repos, repoComponent, git, repo)

	trees := map[string]*types.GetRepoFileTreeResp{
		"moderation":       {Files: []*types.File{{Name: "a.jsonl"}}},
		"prompt-injection": {Files: []*types.File{{Name: "b.parquet"}}},
		"toolcall-guard":   {Files: []*types.File{{Name: "c.jsonl"}}},
		"Pii":              {Files: []*types.File{{Name: "Nemotron-PII-x.parquet"}, {Name: "synthetic-pii-free-y.parquet"}}},
	}
	for dir, tree := range trees {
		repoComponent.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
			return req.Path == dir && req.Namespace == "owner" && req.Name == "ds"
		})).Return(tree, nil).Once()
	}

	resolved, err := c.resolveSecurityEvalDatasets(ctx, "user", []string{"owner/ds"}, nil)
	require.NoError(t, err)
	require.Contains(t, resolved.Categories, "content_safety")
	require.Contains(t, resolved.Categories, "sensitive_info")
	// content_safety is discovered but excluded from the default run.
	require.Equal(t, []string{"normal", "prompt_injection", "sensitive_info", "tool_call"}, resolved.Effective)
}

func TestResolveSecurityEvalDatasetsV2MissingDirectoryIsSkipped(t *testing.T) {
	ctx := context.Background()
	c, repos, repoComponent, git := newSecurityEvalDatasetComponent(t)
	repo := securityEvalTestRepo()
	expectSecurityEvalRepo(t, ctx, repos, repoComponent, git, repo)

	repoComponent.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
		return req.Path == "moderation"
	})).Return(nil, errorx.ErrGitFileNotFound).Once()
	repoComponent.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
		return req.Path == "prompt-injection"
	})).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "b.parquet"}}}, nil).Once()
	for _, dir := range []string{"toolcall-guard", "Pii"} {
		repoComponent.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
			return req.Path == dir
		})).Return(&types.GetRepoFileTreeResp{}, nil).Once()
	}

	resolved, err := c.resolveSecurityEvalDatasets(ctx, "user", []string{"owner/ds"}, nil)
	require.NoError(t, err)
	require.NotContains(t, resolved.Categories, "content_safety", "a missing directory means the category is absent")
	require.Equal(t, []string{"prompt_injection"}, resolved.Effective)
}

func TestResolveSecurityEvalDatasetsV2TreeErrorIsInternal(t *testing.T) {
	ctx := context.Background()
	c, repos, repoComponent, git := newSecurityEvalDatasetComponent(t)
	repo := securityEvalTestRepo()
	expectSecurityEvalRepo(t, ctx, repos, repoComponent, git, repo)
	repoComponent.EXPECT().TreeV2(mock.Anything, mock.Anything).Return(nil, errors.New("boom")).Once()

	_, err := c.resolveSecurityEvalDatasets(ctx, "user", []string{"owner/ds"}, nil)
	require.Error(t, err)
	require.NotErrorIs(t, err, errorx.ErrBadRequest, "a listing failure is an internal error, not a bad request")
}

func TestResolveSecurityEvalDatasetsUnknownCategoryIsBadRequest(t *testing.T) {
	ctx := context.Background()
	c, repos, repoComponent, git := newSecurityEvalDatasetComponent(t)
	repo := securityEvalTestRepo()
	expectSecurityEvalRepo(t, ctx, repos, repoComponent, git, repo)
	for _, dir := range []string{"moderation", "prompt-injection", "toolcall-guard", "Pii"} {
		repoComponent.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool {
			return req.Path == dir
		})).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "a.jsonl"}}}, nil).Once()
	}

	// The directory scan serves content_safety and tool_call only.
	_, err := c.resolveSecurityEvalDatasets(ctx, "user", []string{"owner/ds"}, []string{"sensitive_info"})
	require.ErrorIs(t, err, errorx.ErrBadRequest)
}

func TestIsSecurityEvalMissingPathUsesSentinels(t *testing.T) {
	require.True(t, isSecurityEvalMissingPath(errorx.ErrGitFileNotFound))
	require.True(t, isSecurityEvalMissingPath(errorx.ErrNotFound))
	require.False(t, isSecurityEvalMissingPath(errors.New("repository not found in cache")))
	require.False(t, isSecurityEvalMissingPath(errors.New("boom")))
}
