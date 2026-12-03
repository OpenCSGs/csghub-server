package database

import (
	"context"
	"strings"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// AgentSkillFilter for list filtering
type AgentSkillFilter struct {
	Search  string
	BuiltIn *bool  // nil = all, true = built-in only, false = user-created only
	Scope   string // "", all, public or personal; combined with BuiltIn using AND
}

// agentSkillBuiltInExpr matches skills carrying the agentichub-skills tag.
const agentSkillBuiltInExpr = `EXISTS (SELECT 1 FROM repository_tags rt JOIN tags t ON rt.tag_id = t.id AND t.name = ? AND t.scope = ? WHERE rt.repository_id = s.repository_id AND rt.count > 0)`

func applyAgentSkillBuiltInFilter(query *bun.SelectQuery, builtIn bool) *bun.SelectQuery {
	if builtIn {
		return query.Where(agentSkillBuiltInExpr, types.AgentichubSkillsTagName, types.SkillTagScope)
	}
	return query.Where("NOT "+agentSkillBuiltInExpr, types.AgentichubSkillsTagName, types.SkillTagScope)
}

// applyAgentSkillScope narrows the query to public skills or the user's own namespace.
func applyAgentSkillScope(query *bun.SelectQuery, username, scope string) *bun.SelectQuery {
	switch scope {
	case types.AgentSkillScopePublic:
		return query.Where("r.private = false")
	case types.AgentSkillScopePersonal:
		return query.Where("split_part(r.path, '/', 1) = ?", username)
	}
	return query
}

type AgentSkillStore interface {
	// ListForAgent returns skills for the agent UI: user-created + platform (agentichub-skills), with pin ordering
	ListForAgent(ctx context.Context, userUUID string, username string, filter AgentSkillFilter, per, page int) ([]types.AgentSkillListItem, int, error)
	ListAccessible(ctx context.Context, userUUID, username string, filter AgentSkillFilter, scope RepositoryAccessScope, per, page int) ([]types.AgentSkillListItem, int, error)
}

type agentSkillStoreImpl struct {
	db *DB
}

func NewAgentSkillStore() AgentSkillStore {
	return &agentSkillStoreImpl{db: defaultDB}
}

func NewAgentSkillStoreWithDB(db *DB) AgentSkillStore {
	return &agentSkillStoreImpl{db: db}
}

// applyAgentSkillFilter applies filter conditions to the query
func applyAgentSkillFilter(query *bun.SelectQuery, username string, filter AgentSkillFilter) *bun.SelectQuery {
	// Add search filter if provided
	search := strings.TrimSpace(filter.Search)
	if search != "" {
		searchPattern := "%" + search + "%"
		query = query.Where("(LOWER(r.name) LIKE LOWER(?) OR LOWER(COALESCE(r.description, '')) LIKE LOWER(?))", searchPattern, searchPattern)
	}

	query = applyAgentSkillScope(query, username, filter.Scope)

	// Visible skills: any public skill or the user's own
	query = query.Where("r.private = false OR split_part(r.path, '/', 1) = ?", username)

	// built_in filter: skills carrying the agentichub-skills tag
	if filter.BuiltIn != nil {
		query = applyAgentSkillBuiltInFilter(query, *filter.BuiltIn)
	}

	return query
}

// ListForAgent returns user-created skills (with or without agentichub-skills tag) and platform skills (with agentichub-skills tag) for the agent UI
func (s *agentSkillStoreImpl) ListForAgent(ctx context.Context, userUUID string, username string, filter AgentSkillFilter, per, page int) ([]types.AgentSkillListItem, int, error) {
	return s.list(ctx, userUUID, username, filter, nil, per, page)
}

// ListAccessible returns curated public skills and skills readable by the user.
func (s *agentSkillStoreImpl) ListAccessible(ctx context.Context, userUUID, username string, filter AgentSkillFilter, scope RepositoryAccessScope, per, page int) ([]types.AgentSkillListItem, int, error) {
	return s.list(ctx, userUUID, username, filter, &scope, per, page)
}

func (s *agentSkillStoreImpl) list(ctx context.Context, userUUID, username string, filter AgentSkillFilter, scope *RepositoryAccessScope, per, page int) ([]types.AgentSkillListItem, int, error) {
	var skills []types.AgentSkillListItem

	// Build the base query with pin join (select from existing "skills" table)
	query := s.db.Operator.Core.NewSelect().
		TableExpr("skills AS s").
		ColumnExpr("s.id AS id, s.created_at AS created_at, s.updated_at AS updated_at").
		ColumnExpr("r.id AS repository_id").
		ColumnExpr("(pin_pref.id IS NOT NULL) AS is_pinned").
		ColumnExpr("pin_pref.created_at AS pinned_at").
		ColumnExpr("("+agentSkillBuiltInExpr+") AS built_in", types.AgentichubSkillsTagName, types.SkillTagScope).
		ColumnExpr("r.path AS path").
		ColumnExpr("r.default_branch AS default_branch").
		ColumnExpr("r.name AS name").
		ColumnExpr("r.description AS description").
		ColumnExpr("r.private AS private").
		ColumnExpr("(NOT r.private) AS public").
		// owner/owner_avatar describe the repository namespace (user or organization), not the creator.
		ColumnExpr("split_part(r.path, '/', 1) AS owner").
		ColumnExpr("COALESCE(NULLIF(o.logo, ''), u.avatar, '') AS owner_avatar").
		Join("LEFT JOIN repositories AS r ON s.repository_id = r.id").
		Join("LEFT JOIN users AS u ON u.username = split_part(r.path, '/', 1)").
		Join("LEFT JOIN organizations AS o ON o.path = split_part(r.path, '/', 1) AND o.deleted_at IS NULL").
		Join(`
			LEFT JOIN agent_user_preferences pin_pref
			ON pin_pref.user_uuid = ?
			AND pin_pref.action = ?
			AND pin_pref.entity_type = ?
			AND pin_pref.entity_id = CAST(s.id AS TEXT)
		`, userUUID, types.AgentUserPreferenceActionPin, types.AgentUserPreferenceEntityTypeAgentSkill).
		Where("r.id IS NOT NULL AND r.deleted_at IS NULL").
		Where("(COALESCE(r.sync_status, '') = '' OR r.sync_status = ?)", types.SyncStatusCompleted).
		Where("r.repository_type = ?", types.SkillRepo)

	// Apply filters
	query = applyAgentSkillCuration(query, username)
	if scope == nil {
		query = applyAgentSkillFilter(query, username, filter)
	} else {
		query = applyAccessibleAgentSkillFilter(query, username, filter, *scope)
	}

	// Order: pinned first (by pin time desc), then by updated_at desc
	query = orderAgentSkillCuration(query)

	// Get total count
	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err,
			errorx.Ctx().
				Set("user_uuid", userUUID).
				Set("username", username),
		)
	}

	// Apply pagination
	query = query.Limit(per).Offset((page - 1) * per)

	// Execute query
	err = query.Scan(ctx, &skills)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err,
			errorx.Ctx().
				Set("user_uuid", userUUID).
				Set("username", username),
		)
	}

	return skills, total, nil
}

func applyAccessibleAgentSkillFilter(query *bun.SelectQuery, username string, filter AgentSkillFilter, scope RepositoryAccessScope) *bun.SelectQuery {
	search := strings.TrimSpace(filter.Search)
	if search != "" {
		pattern := "%" + search + "%"
		query.Where("(LOWER(r.name) LIKE LOWER(?) OR LOWER(COALESCE(r.description, '')) LIKE LOWER(?))", pattern, pattern)
	}
	query = applyAgentSkillScope(query, username, filter.Scope)
	if filter.BuiltIn != nil {
		query = applyAgentSkillBuiltInFilter(query, *filter.BuiltIn)
	}
	if scope.Mode == RepositoryAccessAdmin {
		return query
	}
	return query.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		q = q.Where("r.private = false")
		if len(scope.ReadableRepositoryIDs) > 0 {
			q = q.WhereOr("r.id IN (?)", bun.In(scope.ReadableRepositoryIDs))
		}
		return q
	})
}
