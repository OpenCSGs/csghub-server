package component

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// ListProtectedBranches returns the protected-branch rules of one repository.
func (c *repoComponentImpl) ListProtectedBranches(ctx context.Context, req types.ListProtectedBranchesReq) ([]types.ProtectedBranch, error) {
	repo, err := c.findRepoForProtectedBranches(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allowed, err := c.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanRead)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to read protected branches in this repo")
	}
	rules, err := c.protectedBranchStore.ListByRepoID(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	out := make([]types.ProtectedBranch, 0, len(rules))
	for _, rule := range rules {
		out = append(out, toProtectedBranchDTO(rule))
	}
	return out, nil
}

// CreateProtectedBranch adds one protected-branch rule after validating the
// caller's admin permission and the pattern.
func (c *repoComponentImpl) CreateProtectedBranch(ctx context.Context, req types.CreateProtectedBranchReq) (*types.ProtectedBranch, error) {
	repo, err := c.findRepoForProtectedBranches(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	if err := c.requireProtectedBranchAdmin(ctx, repo, req.CurrentUser); err != nil {
		return nil, err
	}
	if err := validateProtectedBranchPattern(req.Pattern); err != nil {
		return nil, err
	}
	if _, err := c.protectedBranchStore.FindByRepoIDAndPattern(ctx, repo.ID, req.Pattern); err == nil {
		return nil, errorx.ErrAlreadyExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	created, err := c.protectedBranchStore.Create(ctx, database.ProtectedBranch{
		RepositoryID: repo.ID, Pattern: req.Pattern, AllowOwnerPush: req.AllowOwnerPush,
	})
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseDuplicateKey) {
			return nil, errorx.ErrAlreadyExists
		}
		return nil, err
	}
	dto := toProtectedBranchDTO(*created)
	return &dto, nil
}

// UpdateProtectedBranch replaces the pattern and owner-push switch of a rule
// that belongs to the named repository.
func (c *repoComponentImpl) UpdateProtectedBranch(ctx context.Context, req types.UpdateProtectedBranchReq) (*types.ProtectedBranch, error) {
	repo, err := c.findRepoForProtectedBranches(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	if err := c.requireProtectedBranchAdmin(ctx, repo, req.CurrentUser); err != nil {
		return nil, err
	}
	if err := validateProtectedBranchPattern(req.Pattern); err != nil {
		return nil, err
	}
	rule, err := c.findProtectedBranchRule(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if rule.RepositoryID != repo.ID {
		return nil, errorx.ErrNotFound
	}
	if rule.Pattern != req.Pattern {
		if _, err := c.protectedBranchStore.FindByRepoIDAndPattern(ctx, repo.ID, req.Pattern); err == nil {
			return nil, errorx.ErrAlreadyExists
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	rule.Pattern = req.Pattern
	rule.AllowOwnerPush = req.AllowOwnerPush
	updated, err := c.protectedBranchStore.Update(ctx, *rule)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseDuplicateKey) {
			return nil, errorx.ErrAlreadyExists
		}
		return nil, err
	}
	dto := toProtectedBranchDTO(*updated)
	return &dto, nil
}

// DeleteProtectedBranch removes a rule that belongs to the named repository.
func (c *repoComponentImpl) DeleteProtectedBranch(ctx context.Context, req types.DeleteProtectedBranchReq) error {
	repo, err := c.findRepoForProtectedBranches(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	if err := c.requireProtectedBranchAdmin(ctx, repo, req.CurrentUser); err != nil {
		return err
	}
	rule, err := c.findProtectedBranchRule(ctx, req.ID)
	if err != nil {
		return err
	}
	if rule.RepositoryID != repo.ID {
		return errorx.ErrNotFound
	}
	return c.protectedBranchStore.Delete(ctx, req.ID)
}

// CheckProtectedBranchPush rejects a direct write to a protected branch.
// Server-initiated operations and matching rules that explicitly allow owner
// pushes can permit a write.
func (c *repoComponentImpl) CheckProtectedBranchPush(ctx context.Context, req types.CheckProtectedBranchPushReq) error {
	if req.Internal || len(req.Branches) == 0 {
		return nil
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if repo == nil {
		return nil
	}
	return c.checkProtectedBranchWrite(ctx, repo, req)
}

// GetBranchWritePermission reports the signed-in writer's direct-commit permission.
func (c *repoComponentImpl) GetBranchWritePermission(ctx context.Context, req types.GetBranchWritePermissionReq) (*types.BranchWritePermission, error) {
	repo, err := c.findRepoForProtectedBranches(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	canWrite, err := c.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanWrite)
	if err != nil {
		return nil, err
	}
	if !canWrite {
		return nil, errorx.ErrForbidden
	}
	err = c.checkProtectedBranchWrite(ctx, repo, types.CheckProtectedBranchPushReq{
		Branches: []string{req.Branch}, Username: req.CurrentUser,
	})
	if errors.Is(err, errorx.ErrForbidden) {
		return &types.BranchWritePermission{Reason: "protected_branch"}, nil
	}
	if err != nil {
		return nil, err
	}
	return &types.BranchWritePermission{Allowed: true}, nil
}

func (c *repoComponentImpl) checkProtectedBranchWrite(ctx context.Context, repo *database.Repository, req types.CheckProtectedBranchPushReq) error {
	rules, err := c.protectedBranchStore.ListByRepoID(ctx, repo.ID)
	if err != nil {
		return err
	}
	if branch := blockedBranchDeletion(repo, rules, req.DeletedBranches); branch != "" {
		return errorx.ErrForbiddenMsg(fmt.Sprintf("branch %q cannot be deleted because it is protected or is the default branch", branch))
	}
	matched := matchingProtectedBranchRules(rules, req.Branches)
	if len(matched) == 0 {
		return nil
	}
	denied, err := c.protectedBranchDeniedRule(ctx, repo, req, matched)
	if err != nil {
		return err
	}
	if denied == nil {
		return nil
	}
	return errorx.ErrForbiddenMsg(fmt.Sprintf("branch %q is protected; direct pushes are not allowed", matchedBranchForRule(req.Branches, denied.Pattern)))
}

func blockedBranchDeletion(repo *database.Repository, rules []database.ProtectedBranch, branches []string) string {
	for _, branch := range branches {
		if branch == repo.DefaultBranch || len(matchingProtectedBranchRules(rules, []string{branch})) > 0 {
			return branch
		}
	}
	return ""
}

// matchingProtectedBranchRules includes all applicable rules, regardless of storage order.
func matchingProtectedBranchRules(rules []database.ProtectedBranch, branches []string) []database.ProtectedBranch {
	matched := make([]database.ProtectedBranch, 0, len(branches))
	for _, rule := range rules {
		for _, branch := range branches {
			if matchProtectedBranchPattern(rule.Pattern, branch) {
				matched = append(matched, rule)
				break
			}
		}
	}
	return matched
}

// protectedBranchDeniedRule returns the first matching rule the actor may not
// write through, or nil when the write is allowed.
func (c *repoComponentImpl) protectedBranchDeniedRule(ctx context.Context, repo *database.Repository, req types.CheckProtectedBranchPushReq, matched []database.ProtectedBranch) (*database.ProtectedBranch, error) {
	if req.RequireUnprotected {
		return &matched[0], nil
	}
	for i := range matched {
		if !matched[i].AllowOwnerPush {
			return &matched[i], nil
		}
	}
	user, err := c.resolveProtectedBranchActor(ctx, req)
	if err != nil {
		return nil, err
	}
	owner := false
	if user != nil {
		owner, err = c.isRepositoryOwner(ctx, repo, *user)
		if err != nil {
			return nil, err
		}
	}
	for i := range matched {
		if owner && matched[i].AllowOwnerPush {
			continue
		}
		return &matched[i], nil
	}
	return nil, nil
}

func (c *repoComponentImpl) findRepoForProtectedBranches(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*database.Repository, error) {
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrNotFound
		}
		return nil, err
	}
	if repo == nil {
		return nil, errorx.ErrNotFound
	}
	return repo, nil
}

func (c *repoComponentImpl) findProtectedBranchRule(ctx context.Context, id int64) (*database.ProtectedBranch, error) {
	rule, err := c.protectedBranchStore.FindByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrNotFound
		}
		return nil, err
	}
	return rule, nil
}

func (c *repoComponentImpl) requireProtectedBranchAdmin(ctx context.Context, repo *database.Repository, currentUser string) error {
	allowed, err := c.CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanAdmin)
	if err != nil {
		return err
	}
	if !allowed {
		return errorx.ErrForbiddenMsg("users do not have permission to manage protected branches in this repo")
	}
	return nil
}

func (c *repoComponentImpl) resolveProtectedBranchActor(ctx context.Context, req types.CheckProtectedBranchPushReq) (*database.User, error) {
	if req.UserID > 0 {
		user, err := c.userStore.FindByID(ctx, req.UserID)
		if err != nil {
			return nil, err
		}
		return &user, nil
	}
	if req.Username != "" {
		user, err := c.userStore.FindByUsername(ctx, req.Username)
		if err != nil {
			return nil, err
		}
		return &user, nil
	}
	return nil, nil
}

// isRepositoryOwner distinguishes the owning account from administrators.
func (c *repoComponentImpl) isRepositoryOwner(ctx context.Context, repo *database.Repository, user database.User) (bool, error) {
	namespace := repo.Path
	if i := strings.Index(namespace, "/"); i >= 0 {
		namespace = namespace[:i]
	}
	ns, err := c.namespaceStore.FindByPath(ctx, namespace)
	if err != nil {
		return false, err
	}
	if ns.NamespaceType == database.OrgNamespace {
		return ns.UserID > 0 && ns.UserID == user.ID, nil
	}
	decision, err := c.rebac.Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RelationOwner,
		Object:      rebac.RepositoryObject(repo.ID),
		Consistency: rebac.ConsistencyHigher,
	})
	if err != nil {
		return false, err
	}
	return decision.Allowed, nil
}

func toProtectedBranchDTO(rule database.ProtectedBranch) types.ProtectedBranch {
	return types.ProtectedBranch{
		ID: rule.ID, Pattern: rule.Pattern, AllowOwnerPush: rule.AllowOwnerPush,
		CreatedAt: rule.CreatedAt, UpdatedAt: rule.UpdatedAt,
	}
}

func matchedBranchForRule(branches []string, pattern string) string {
	for _, branch := range branches {
		if matchProtectedBranchPattern(pattern, branch) {
			return branch
		}
	}
	return pattern
}
