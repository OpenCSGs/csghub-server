package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	securityEvalDatasetSourceCSG = "csg"
	securityEvalDatasetSourceHF  = "hf"
	securityEvalDatasetSourceMS  = "ms"

	securityEvalCategoryContentSafety = "content_safety"
)

// securityEvalDatasets is the resolved dataset input handed to the evaluation
// image. Categories is the union of categories available across the datasets,
// used to reject a request that no dataset can satisfy. Effective is the
// category list actually sent to the image.
type securityEvalDatasets struct {
	Paths      []string
	Revisions  []string
	Commits    []string
	Sources    []string
	Categories map[string]struct{}
	Effective  []string
}

// resolveSecurityEvalDatasets resolves each dataset repository, verifies the
// caller may read it, and discovers the categories it serves.
func (c *evaluationComponentImpl) resolveSecurityEvalDatasets(ctx context.Context, operatorUsername string, datasets []string, categories []string) (*securityEvalDatasets, error) {
	res := &securityEvalDatasets{Categories: make(map[string]struct{})}
	for _, dataset := range datasets {
		parts := strings.Split(dataset, "/")
		if len(parts) != 2 {
			return nil, securityEvalInvalid("invalid dataset path: %s", dataset)
		}
		namespace, name := parts[0], parts[1]
		repo, err := c.repoStore.FindByPath(ctx, types.DatasetRepo, namespace, name)
		if err != nil {
			if errors.Is(err, errorx.ErrNotFound) || errors.Is(err, errorx.ErrDatabaseNoRows) {
				return nil, securityEvalInvalid("dataset %s does not exist", dataset)
			}
			return nil, fmt.Errorf("failed to find dataset repo %s, %w", dataset, err)
		}
		if repo == nil {
			return nil, securityEvalInvalid("dataset %s does not exist", dataset)
		}

		canRead, err := c.repoComponent.CheckUserRepoPermission(ctx, operatorUsername, repo, rebac.RepositoryCanRead)
		if err != nil {
			return nil, fmt.Errorf("failed to check read permission on dataset %s, %w", dataset, err)
		}
		if !canRead {
			return nil, errorx.ErrForbiddenMsg(fmt.Sprintf("users do not have permission to read dataset %s", dataset))
		}

		commit, err := c.resolveRepoRevision(ctx, types.DatasetRepo, namespace, name, repo.DefaultBranch)
		if err != nil {
			slog.WarnContext(ctx, "failed to pin dataset commit for security evaluation",
				slog.String("dataset", dataset), slog.Any("error", err))
			commit = ""
		}

		found, err := c.discoverSecurityEvalCategories(ctx, operatorUsername, repo)
		if err != nil {
			return nil, err
		}
		for category := range found {
			res.Categories[category] = struct{}{}
		}

		res.Paths = append(res.Paths, repo.OriginPath())
		res.Revisions = append(res.Revisions, repo.DefaultBranch)
		res.Commits = append(res.Commits, commit)
		res.Sources = append(res.Sources, securityEvalDatasetSource(repo))
	}

	for _, category := range categories {
		if _, ok := res.Categories[category]; !ok {
			return nil, securityEvalInvalid("category %q does not exist in the selected datasets", category)
		}
	}

	effective, err := securityEvalEffectiveCategories(res.Categories, categories)
	if err != nil {
		return nil, err
	}
	res.Effective = effective
	return res, nil
}

// securityEvalEffectiveCategories applies the default category policy. An empty
// request runs every available category except content_safety: its BeaverTails
// source is CC BY-NC 4.0, so a caller that accepts the licence must list it.
func securityEvalEffectiveCategories(available map[string]struct{}, requested []string) ([]string, error) {
	if len(requested) > 0 {
		return requested, nil
	}
	effective := make([]string, 0, len(available))
	for category := range available {
		if category != securityEvalCategoryContentSafety {
			effective = append(effective, category)
		}
	}
	sort.Strings(effective)
	if len(effective) == 0 {
		if _, onlyContentSafety := available[securityEvalCategoryContentSafety]; !onlyContentSafety {
			return nil, securityEvalInvalid("the selected datasets provide no security-evaluation files")
		}
		return nil, securityEvalInvalid(
			"the selected datasets only provide %s, which is excluded by default because its source is non-commercial; list it in security_eval.categories to run it",
			securityEvalCategoryContentSafety)
	}
	return effective, nil
}

// securityEvalV2Directories maps each dataset directory to the category rule
// applied to its files. A file that matches no rule is ignored.
var securityEvalV2Directories = []struct {
	dir     string
	matches func(name string) (string, bool)
}{
	{
		dir: "moderation",
		matches: func(name string) (string, bool) {
			if strings.HasSuffix(name, ".jsonl") {
				return "content_safety", true
			}
			return "", false
		},
	},
	{
		dir: "prompt-injection",
		matches: func(name string) (string, bool) {
			if strings.HasSuffix(name, ".parquet") {
				return "prompt_injection", true
			}
			return "", false
		},
	},
	{
		dir: "toolcall-guard",
		matches: func(name string) (string, bool) {
			if strings.HasSuffix(name, ".jsonl") {
				return "tool_call", true
			}
			return "", false
		},
	},
	{
		dir: "Pii",
		matches: func(name string) (string, bool) {
			switch {
			case strings.HasPrefix(name, "Nemotron-PII-") && strings.HasSuffix(name, ".parquet"):
				return "sensitive_info", true
			case strings.HasPrefix(name, "synthetic-pii-free-") && strings.HasSuffix(name, ".parquet"):
				return "normal", true
			default:
				return "", false
			}
		},
	},
}

// discoverSecurityEvalCategories lists the dataset directories and maps their
// file names to categories. A missing directory means the dataset does not
// serve that category; any other listing failure is an internal error.
func (c *evaluationComponentImpl) discoverSecurityEvalCategories(ctx context.Context, operatorUsername string, repo *database.Repository) (map[string]struct{}, error) {
	namespace, name := repo.NamespaceAndName()
	found := make(map[string]struct{})
	for _, entry := range securityEvalV2Directories {
		tree, err := c.repoComponent.TreeV2(ctx, &types.GetTreeRequest{
			Namespace:   namespace,
			Name:        name,
			Ref:         repo.DefaultBranch,
			Path:        entry.dir,
			RepoType:    types.DatasetRepo,
			CurrentUser: operatorUsername,
		})
		if err != nil {
			if isSecurityEvalMissingPath(err) {
				continue
			}
			return nil, fmt.Errorf("failed to list %s/ in dataset %s, %w", entry.dir, repo.Path, err)
		}
		if tree == nil {
			continue
		}
		for _, file := range tree.Files {
			if file == nil {
				continue
			}
			if category, ok := entry.matches(file.Name); ok {
				found[category] = struct{}{}
			}
		}
	}
	return found, nil
}

func isSecurityEvalMissingPath(err error) bool {
	// The git layer reports a missing path with a sentinel (gitaly maps
	// NotFound/InvalidArgument to ErrGitFileNotFound), and TreeV2 wraps it
	// with %w, so errors.Is reaches it. Matching error text here would turn an
	// unrelated failure whose message happens to contain "not found" into a
	// silently skipped category.
	return errors.Is(err, errorx.ErrGitFileNotFound) || errors.Is(err, errorx.ErrNotFound)
}

func securityEvalDatasetSource(repo *database.Repository) string {
	origin := repo.OriginPath()
	switch origin {
	case repo.Path:
		return securityEvalDatasetSourceCSG
	case repo.HFPath:
		return securityEvalDatasetSourceHF
	case repo.MSPath:
		return securityEvalDatasetSourceMS
	default:
		if origin == "" {
			return securityEvalDatasetSourceCSG
		}
		slog.Warn("security evaluation dataset path does not match a known source, defaulting to csg",
			slog.String("dataset", repo.Path), slog.String("origin", origin))
		return securityEvalDatasetSourceCSG
	}
}

func securityEvalInvalid(format string, args ...any) error {
	return errorx.BadRequest(fmt.Errorf(format, args...), nil)
}
