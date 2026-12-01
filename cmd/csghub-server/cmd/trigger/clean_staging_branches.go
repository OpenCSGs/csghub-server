package trigger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/config"
)

const (
	// stagingBranchCleanupUser is the identity used for system-initiated branch deletion.
	stagingBranchCleanupUser = "csghub-server"
	stagingBranchCleanupMail = "csghub-server@opencsg.com"
)

var (
	stagingBranchTTL    int
	stagingBranchDryRun bool
	stagingRepoPaths    []string
)

func init() {
	cleanStagingBranchesCmd.Flags().IntVar(&stagingBranchTTL, "ttl", 0,
		"delete staging branches older than this many seconds (defaults to the configured commit session TTL)")
	cleanStagingBranchesCmd.Flags().BoolVar(&stagingBranchDryRun, "dry-run", false,
		"only report staging branches that would be deleted")
	cleanStagingBranchesCmd.Flags().StringSliceVar(&stagingRepoPaths, "repos", nil,
		"paths of repositories to clean, path in format '[repo_type]/[owner]/[repo_name]'")
}

var cleanStagingBranchesCmd = &cobra.Command{
	Use:   "clean-staging-branches",
	Short: "delete expired commit session staging branches",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		if err := commitsession.ValidateKey(cfg.Git.CommitSessionSigningKey); err != nil {
			return err
		}

		ttl := stagingBranchTTL
		if ttl <= 0 {
			ttl = cfg.Git.CommitSessionTTL
		}
		if ttl <= 0 {
			ttl = int((24 * time.Hour).Seconds())
		}

		ctx := cmd.Context()
		repos, selectionErr := stagingCleanupRepos(ctx)
		cleaner := stagingBranchCleaner{
			git: gs,
			key: cfg.Git.CommitSessionSigningKey, ttl: time.Duration(ttl) * time.Second,
			now: time.Now(), dryRun: stagingBranchDryRun,
		}
		deleted, cleanupErr := cleaner.clean(ctx, repos)
		slog.Info("commit session staging branch cleanup finished", "deleted", deleted, "repos", len(repos), "ttl_seconds", ttl)
		return errors.Join(selectionErr, cleanupErr)
	},
}

type stagingBranchCleaner struct {
	git    gitserver.GitServer
	key    string
	ttl    time.Duration
	now    time.Time
	dryRun bool
}

func (c stagingBranchCleaner) clean(ctx context.Context, repos []*database.Repository) (int, error) {
	var failures []error
	total := 0
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		deleted, err := c.cleanRepository(ctx, repo)
		total += deleted
		if err != nil {
			failures = append(failures, fmt.Errorf("clean %s/%s: %w", repo.RepositoryType, repo.Path, err))
		}
	}
	return total, errors.Join(failures...)
}

func (c stagingBranchCleaner) cleanRepository(ctx context.Context, repo *database.Repository) (int, error) {
	namespace, name, ok := strings.Cut(repo.Path, "/")
	if !ok || namespace == "" || name == "" {
		return 0, fmt.Errorf("invalid repository path %q", repo.Path)
	}
	branches, err := c.git.GetRepoBranches(ctx, gitserver.GetBranchesReq{
		ExpectedRepoID: repo.ID,
		Namespace:      namespace, Name: name, RepoType: repo.RepositoryType,
	})
	if err != nil {
		return 0, fmt.Errorf("list branches: %w", err)
	}
	var failures []error
	deleted := 0
	for _, branch := range branches {
		if !commitsession.ExpiredRepositoryBranch(c.key, repo.RepositoryType, repo.ID, repo.Path, branch.Name, c.now, c.ttl) {
			continue
		}
		if c.dryRun {
			slog.Info("staging branch would be deleted", "path", repo.Path, "branch", branch.Name)
			continue
		}
		if branch.Commit.ID == "" {
			failures = append(failures, fmt.Errorf("missing tip for %s", branch.Name))
			continue
		}
		err := c.git.DeleteRepoBranch(ctx, gitserver.DeleteBranchReq{
			ExpectedRepoID: repo.ID, ExpectedOldOID: branch.Commit.ID,
			CommitSession: true, Namespace: namespace, Name: name, Ref: branch.Name,
			RepoType: repo.RepositoryType, Username: stagingBranchCleanupUser, Email: stagingBranchCleanupMail,
		})
		if errors.Is(err, gitserver.ErrBranchUpdateConflict) {
			slog.Info("skipping staging branch changed during cleanup", "path", repo.Path, "branch", branch.Name)
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("delete %s: %w", branch.Name, err))
			continue
		}
		deleted++
		slog.Info("deleted staging branch", "path", repo.Path, "branch", branch.Name)
	}
	return deleted, errors.Join(failures...)
}

// stagingCleanupRepos returns the repositories to scan, either the ones
// selected with --repos or every repository in the database.
func stagingCleanupRepos(ctx context.Context) ([]*database.Repository, error) {
	if len(stagingRepoPaths) == 0 {
		repos, err := rs.All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list repositories: %w", err)
		}
		return repos, nil
	}

	var failures []error
	repos := make([]*database.Repository, 0, len(stagingRepoPaths))
	for _, repoPath := range stagingRepoPaths {
		parts := strings.Split(repoPath, "/")
		if len(parts) != 3 {
			failures = append(failures, fmt.Errorf("invalid repository path %q", repoPath))
			continue
		}
		repo, err := rs.Find(ctx, parts[1], parts[0], parts[2])
		if err != nil {
			failures = append(failures, fmt.Errorf("find repository %q: %w", repoPath, err))
			continue
		}
		repos = append(repos, repo)
	}
	return repos, errors.Join(failures...)
}
