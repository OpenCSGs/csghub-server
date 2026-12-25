package component

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	mockgit "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/moderation/workflow/common"
)

func TestRepoRevisionChangedPaths(t *testing.T) {
	git := mockgit.NewMockGitServer(t)
	c := repoComponentImpl{git: git}
	m := &database.ModerationSnapshot{RepoID: 7, Branch: "main", Revision: "head"}
	base := database.ModerationBaseline{Branch: "main", Revision: "previous"}
	diff := &types.GiteaCallbackPushReq{HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "head"}, Commits: []types.GiteaCallbackPushReq_Commit{
		{Added: []string{"new.md"}, Removed: []string{"old.md", "gone.md"}, Modified: []string{"readme.md"}},
		{Modified: []string{"readme.md"}},
	}}
	git.EXPECT().GetDiffBetweenTwoCommits(mock.Anything, gitserver.GetDiffBetweenTwoCommitsReq{ExpectedRepoID: 7, LeftCommitId: "previous", RightCommitId: "head", RequireComplete: true}).Return(diff, nil).Once()
	expected := []*types.File{{Path: "new.md", Type: "file", SHA: "1"}, {Path: "readme.md", Type: "file", SHA: "2"}}
	git.EXPECT().GetFilesByRevisionAndPaths(mock.Anything, gitserver.GetFilesByRevisionAndPathsReq{Revision: "head", Paths: []string{"new.md", "readme.md"}, TreeMetadata: true}).Return(expected, nil).Once()
	files, err := c.revisionFiles(t.Context(), types.RepoModerationRequest{Mode: "incremental"}, base, m)
	require.NoError(t, err)
	require.Equal(t, expected, files)
	require.Equal(t, []string{"old.md", "gone.md"}, m.Removed)
	require.False(t, m.Full)
}

func TestRepoRevisionFallback(t *testing.T) {
	for _, tc := range []struct{ name, mode, base string }{
		{"initial", "incremental", ""}, {"manual", "full", "head"}, {"legacy", "", "previous"}, {"partial metadata", "incremental", "previous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git := mockgit.NewMockGitServer(t)
			c := repoComponentImpl{git: git}
			if tc.name == "partial metadata" {
				diff := &types.GiteaCallbackPushReq{HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "head"}, Commits: []types.GiteaCallbackPushReq_Commit{{Added: []string{"missing"}}}}
				git.EXPECT().GetDiffBetweenTwoCommits(mock.Anything, mock.Anything).Return(diff, nil).Once()
				git.EXPECT().GetFilesByRevisionAndPaths(mock.Anything, mock.Anything).Return(nil, nil).Once()
			}
			req := types.GetTreeRequest{Ref: "head", Recursive: true, RequireComplete: true, Limit: types.MaxFileTreeSize}
			git.EXPECT().GetTree(mock.Anything, req).Return(&types.GetRepoFileTreeResp{Cursor: "next", Files: []*types.File{{Path: "dir", Type: "dir"}}}, nil).Once()
			req.Cursor = "next"
			git.EXPECT().GetTree(mock.Anything, req).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Path: "dir/file", Type: "file", SHA: "blob"}}}, nil).Once()
			m := &database.ModerationSnapshot{Branch: "main", Revision: "head"}
			files, err := c.revisionFiles(t.Context(), types.RepoModerationRequest{Mode: tc.mode}, database.ModerationBaseline{Branch: "main", Revision: tc.base}, m)
			require.NoError(t, err)
			require.True(t, m.Full)
			require.Len(t, files, 1)
		})
	}
}

func TestRepoRevisionPinnedReader(t *testing.T) {
	git := mockgit.NewMockGitServer(t)
	file := &database.RepositoryFile{Path: "file.md", Repository: &database.Repository{Path: "ns/name", DefaultBranch: "main"}}
	git.EXPECT().GetRepoFileReader(mock.Anything, gitserver.GetRepoInfoByPathReq{Namespace: "ns", Name: "name", Path: "file.md", Ref: "head"}).Return(io.NopCloser(strings.NewReader("ok")), 2, nil).Once()
	reader := NewRepoFileContentReader(t.Context(), file, git)
	reader.revision = "head"
	defer reader.Close()
	b, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, "ok", string(b))
}

func TestRepoRevisionDeletionClearsLastFailure(t *testing.T) {
	raw, sql, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(raw, pgdialect.New())
	defer db.Close()
	store := database.NewRepoModerationStore(&database.DB{Operator: database.Operator{Core: db}})
	git := mockgit.NewMockGitServer(t)
	repo := &database.Repository{ID: 7, Path: "ns/name", DefaultBranch: "main", SensitiveCheckStatus: types.SensitiveCheckFail}
	git.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: 7, Namespace: "ns", Name: "name", Ref: "main"}).Return(&types.Branch{Name: "main", Commit: types.RepoBranchCommit{ID: "head"}}, nil).Twice()
	diff := &types.GiteaCallbackPushReq{HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "head"}, Commits: []types.GiteaCallbackPushReq_Commit{{Removed: []string{"blocked.md"}}}}
	git.EXPECT().GetDiffBetweenTwoCommits(mock.Anything, mock.Anything).Return(diff, nil).Once()
	sql.ExpectBegin()
	sql.ExpectQuery("SELECT r.id .*s.generation=2 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	sql.ExpectQuery("SELECT .*repository_files.*path IN .*'blocked.md'").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
	sql.ExpectExec("DELETE FROM repository_file_checks .*42").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectExec("DELETE FROM repository_files .*42").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectQuery("SELECT DISTINCT .*").WillReturnRows(sqlmock.NewRows([]string{"status"}))
	sql.ExpectExec("UPDATE repository_sensitive_check_states .*last_checked_sha='head'").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectExec("UPDATE repositories SET sensitive_check_status = 1").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectCommit()
	c := repoComponentImpl{git: git, revisions: store, syncAgentTemplateSensitiveCheck: func(context.Context, *database.Repository) error { return nil }}
	err = c.reviewRevision(t.Context(), repo, common.RepoRevision{RepoID: 7, Generation: 2, BaseBranch: "main", BaseRevision: "old", Request: types.RepoModerationRequest{Mode: "incremental", Branch: "main", CommitSHA: "head"}})
	require.NoError(t, err)
	require.Equal(t, types.SensitiveCheckPass, repo.SensitiveCheckStatus)
	require.NoError(t, sql.ExpectationsWereMet())
}

func TestRepoRevisionIncompleteBaselineRebuild(t *testing.T) {
	raw, sql, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(raw, pgdialect.New())
	defer db.Close()
	git := mockgit.NewMockGitServer(t)
	c := repoComponentImpl{git: git, revisions: database.NewRepoModerationStore(&database.DB{Operator: database.Operator{Core: db}})}
	repo := &database.Repository{ID: 1, Path: "ns/name", DefaultBranch: "main"}
	job := common.RepoRevision{RepoID: 1, Generation: 2, BaseBranch: "main", BaseRevision: "head", Request: types.RepoModerationRequest{Mode: "incremental", Branch: "main"}}
	git.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: 1, Namespace: "ns", Name: "name", Ref: "main"}).Return(&types.Branch{Name: "main", Commit: types.RepoBranchCommit{ID: "head"}}, nil).Times(3)
	git.EXPECT().GetTree(mock.Anything, mock.Anything).Return(&types.GetRepoFileTreeResp{}, nil).Once()
	lock := func() {
		sql.ExpectBegin()
		sql.ExpectQuery("SELECT r.id .*s.generation=2 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	}
	lock()
	sql.ExpectQuery("SELECT DISTINCT .*").WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(0))
	sql.ExpectRollback()
	lock()
	sql.ExpectQuery("SELECT .*repository_files.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	sql.ExpectExec("DELETE FROM repository_file_checks .*11").WillReturnResult(sqlmock.NewResult(0, 0))
	sql.ExpectExec("DELETE FROM repository_files .*11").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectQuery("SELECT DISTINCT .*").WillReturnRows(sqlmock.NewRows([]string{"status"}))
	sql.ExpectExec("UPDATE repository_sensitive_check_states .*last_checked_sha='head'").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectExec("UPDATE repositories SET sensitive_check_status = 1").WillReturnResult(sqlmock.NewResult(0, 1))
	sql.ExpectCommit()
	status, err := c.runRevision(t.Context(), repo, job, revisionSnapshot(job))
	require.NoError(t, err)
	require.Equal(t, types.SensitiveCheckPass, status)
	require.NoError(t, sql.ExpectationsWereMet())
}

func TestRepoRevisionModerationHead(t *testing.T) {
	repo := &database.Repository{ID: 9, Path: "ns/name", DefaultBranch: "main", RepositoryType: types.ModelRepo}
	expectedReq := gitserver.GetBranchReq{ExpectedRepoID: 9, Namespace: "ns", Name: "name", RepoType: types.ModelRepo, Ref: "main"}

	t.Run("resolves default branch via branch API with expected repo ID", func(t *testing.T) {
		git := mockgit.NewMockGitServer(t)
		git.EXPECT().GetRepoBranchByName(mock.Anything, expectedReq).Return(&types.Branch{
			Name:   "main",
			Commit: types.RepoBranchCommit{ID: "branch-head-sha"},
		}, nil).Once()
		c := repoComponentImpl{git: git}
		head, err := c.moderationHead(t.Context(), repo)
		require.NoError(t, err)
		require.Equal(t, "branch-head-sha", head)
	})

	for _, tc := range []struct {
		name   string
		branch *types.Branch
	}{
		{name: "missing branch", branch: nil},
		{name: "mismatched branch name", branch: &types.Branch{Name: "tags/main", Commit: types.RepoBranchCommit{ID: "tag-sha"}}},
		{name: "empty commit ID", branch: &types.Branch{Name: "main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git := mockgit.NewMockGitServer(t)
			git.EXPECT().GetRepoBranchByName(mock.Anything, expectedReq).Return(tc.branch, nil).Once()
			c := repoComponentImpl{git: git}
			_, err := c.moderationHead(t.Context(), repo)
			require.Error(t, err)
		})
	}
}
