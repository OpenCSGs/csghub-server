package database

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// AgentTemplate represents the template for an agent
type AgentTemplate struct {
	ID                int64          `bun:",pk,autoincrement" json:"id"`
	Type              string         `bun:",notnull" json:"type"`      // Possible values: langflow, agno, code, etc.
	UserUUID          string         `bun:",notnull" json:"user_uuid"` // Associated with the corresponding field in the User table
	RepositoryID      *int64         `bun:"repository_id" json:"repository_id,omitempty"`
	Name              string         `bun:",notnull" json:"name"`         // Agent template name
	Nickname          string         `bun:",nullzero" json:"nickname"`    // Agent template display name
	Description       string         `bun:",nullzero" json:"description"` // Agent template description
	Content           string         `bun:",type:text" json:"content"`    // Used to store the complete content of the template
	Public            bool           `bun:",notnull" json:"public"`       // Whether the template is public
	IsInternal        bool           `bun:",notnull,default:false" json:"is_internal"`
	Metadata          map[string]any `bun:",type:jsonb" json:"metadata"` // Template metadata
	DeletedAt         time.Time      `bun:",soft_delete,nullzero" json:"deleted_at"`
	IsPinned          bool           `bun:",scanonly" json:"is_pinned"`       // Whether the template is pinned (from LEFT JOIN)
	PinnedAt          *time.Time     `bun:",scanonly" json:"pinned_at"`       // When the template was pinned (from LEFT JOIN)
	Recommended       bool           `bun:",scanonly" json:"recommended"`     // Admin curation badge (from agent_resource_curations LEFT JOIN)
	Unlisted          bool           `bun:",scanonly" json:"unlisted"`        // Hidden from non-owner public lists (admin list only)
	CurationWeight    int64          `bun:",scanonly" json:"curation_weight"` // Admin ordering weight (admin list only)
	NamespacePath     string         `bun:",scanonly" json:"namespace_path"`
	Owner             string         `bun:",scanonly" json:"-"` // Namespace path (code templates) or creator username
	OwnerAvatar       string         `bun:",scanonly" json:"-"` // Namespace avatar (org logo or user avatar)
	RepositoryPrivate bool           `bun:",scanonly" json:"-"`
	RepositoryPath    string         `bun:",scanonly" json:"-"`
	times
}

// AgentInstance represents an instance created from an agent template
type AgentInstance struct {
	ID                int64                       `bun:",pk,autoincrement" json:"id"`
	TemplateID        int64                       `bun:"" json:"template_id"`        // Associated with the id in the template table
	UserUUID          string                      `bun:",notnull" json:"user_uuid"`  // Associated with the corresponding field in the User table
	Type              string                      `bun:",notnull" json:"type"`       // Possible values: langflow, agno, code, etc.
	ContentID         string                      `bun:",notnull" json:"content_id"` // Used to specify the unique id of the instance resource
	PublicationState  types.AgentPublicationState `bun:",notnull,default:'deployed'" json:"publication_state"`
	DraftPublic       bool                        `bun:",notnull" json:"-"`
	Public            bool                        `bun:",notnull" json:"public"`       // Whether the instance is public
	Name              string                      `bun:",nullzero" json:"name"`        // Instance name
	Description       string                      `bun:",nullzero" json:"description"` // Instance description
	BuiltIn           bool                        `bun:",notnull" json:"built_in"`     // Whether the instance is built-in
	Metadata          map[string]any              `bun:",type:jsonb" json:"metadata"`  // Instance metadata
	DeletedAt         time.Time                   `bun:",soft_delete,nullzero" json:"deleted_at"`
	IsPinned          bool                        `bun:",scanonly" json:"is_pinned"`       // Whether the instance is pinned (from LEFT JOIN, scanonly means not used in INSERT/UPDATE)
	PinnedAt          *time.Time                  `bun:",scanonly" json:"pinned_at"`       // When the instance was pinned (from LEFT JOIN)
	Config            map[string]any              `bun:",scanonly" json:"config"`          // Per-user config from agent_user_preferences (config-instance action)
	IsShared          bool                        `bun:",scanonly" json:"is_shared"`       // Whether the instance has an agent_shares record (from EXISTS subquery)
	Recommended       bool                        `bun:",scanonly" json:"recommended"`     // Admin curation badge (from agent_resource_curations LEFT JOIN)
	Unlisted          bool                        `bun:",scanonly" json:"unlisted"`        // Hidden from non-owner public lists (admin list only)
	CurationWeight    int64                       `bun:",scanonly" json:"curation_weight"` // Admin ordering weight (admin list only)
	NamespacePath     string                      `bun:",scanonly" json:"namespace_path"`
	Kind              string                      `bun:",notnull,default:'runtime'" json:"kind"`
	Source            string                      `bun:",notnull,default:'platform'" json:"source"`
	RelayAgentID      string                      `bun:",nullzero" json:"relay_agent_id"`
	DeletionStartedAt *time.Time                  `bun:"deletion_started_at" json:"-"`
	EffectiveMode     *string                     `bun:"effective_mode" json:"effective_mode,omitempty"`
	StoragePolicy     *string                     `bun:"storage_policy" json:"storage_policy,omitempty"`
	Blueprint         map[string]any              `bun:",type:jsonb,nullzero" json:"blueprint,omitempty"`
	BlueprintSHA256   string                      `bun:",nullzero" json:"blueprint_sha256,omitempty"`
	SandboxProvider   *string                     `bun:"sandbox_provider" json:"sandbox_provider,omitempty"`
	times
}

// AgentTemplateStore provides database operations for AgentTemplate
type AgentTemplateStore interface {
	Create(ctx context.Context, template *AgentTemplate) (*AgentTemplate, error)
	FindByID(ctx context.Context, id int64) (*AgentTemplate, error)
	FindByTypeAndName(ctx context.Context, agentType, name string) ([]AgentTemplate, error)
	FindByRepositoryID(ctx context.Context, repositoryID int64) ([]AgentTemplate, error)
	ListByUserUUID(ctx context.Context, userUUID string, filter types.AgentTemplateFilter, per int, page int) ([]AgentTemplate, int, error)
	ListAccessible(ctx context.Context, userUUID string, filter types.AgentTemplateFilter, scope types.AgentTemplateRepositoryScope, per, page int) ([]AgentTemplate, int, error)
	ListPublicWithCuration(ctx context.Context, filter types.AgentCurationListFilter, per int, page int) ([]AgentTemplate, int, error)
	ListVisiblePublicOrder(ctx context.Context) ([]types.AgentCurationOrderItem, error)
	Update(ctx context.Context, template *AgentTemplate) error
	Delete(ctx context.Context, id int64) error
}

// AgentInstanceStore provides database operations for AgentInstance
type AgentInstanceStore interface {
	Create(ctx context.Context, instance *AgentInstance) (*AgentInstance, error)
	FindByID(ctx context.Context, id int64) (*AgentInstance, error)
	FindByIDWithDeleted(ctx context.Context, id int64) (*AgentInstance, error)
	FindByIDs(ctx context.Context, ids []int64) ([]AgentInstance, error)
	FindByContentID(ctx context.Context, instanceType string, contentID string) (*AgentInstance, error)
	IsInstanceExistsByContentID(ctx context.Context, instanceType string, contentID string) (bool, error)
	ListByUserUUID(ctx context.Context, userUUID string, filter types.AgentInstanceFilter, per int, page int) ([]AgentInstance, int, error)
	ListPublicWithCuration(ctx context.Context, filter types.AgentCurationListFilter, per int, page int) ([]AgentInstance, int, error)
	ListVisiblePublicOrder(ctx context.Context) ([]types.AgentCurationOrderItem, error)
	Update(ctx context.Context, instance *AgentInstance) error
	Delete(ctx context.Context, id int64) error
	CountByUserAndType(ctx context.Context, userUUID string, instanceType string) (int, error)
	IsInstanceNameExists(ctx context.Context, userUUID string, instanceName string) (bool, error)
}

// agentTemplateStoreImpl is the implementation of AgentTemplateStore
type agentTemplateStoreImpl struct {
	db *DB
}

// agentInstanceStoreImpl is the implementation of AgentInstanceStore
type agentInstanceStoreImpl struct {
	db *DB
}

// NewAgentTemplateStore creates a new AgentTemplateStore
func NewAgentTemplateStore() AgentTemplateStore {
	return &agentTemplateStoreImpl{
		db: defaultDB,
	}
}

// NewAgentTemplateStoreWithDB creates a new AgentTemplateStore with a specific DB
func NewAgentTemplateStoreWithDB(db *DB) AgentTemplateStore {
	return &agentTemplateStoreImpl{
		db: db,
	}
}

// NewAgentInstanceStore creates a new AgentInstanceStore
func NewAgentInstanceStore() AgentInstanceStore {
	return &agentInstanceStoreImpl{
		db: defaultDB,
	}
}

// NewAgentInstanceStoreWithDB creates a new AgentInstanceStore with a specific DB
func NewAgentInstanceStoreWithDB(db *DB) AgentInstanceStore {
	return &agentInstanceStoreImpl{
		db: db,
	}
}

// Create inserts a new AgentTemplate into the database
func (s *agentTemplateStoreImpl) Create(ctx context.Context, template *AgentTemplate) (*AgentTemplate, error) {
	res, err := s.db.Core.NewInsert().Model(template).Exec(ctx, template)
	if err = assertAffectedOneRow(res, err); err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"template_type": template.Type,
			"user_uuid":     template.UserUUID,
		})
	}
	return template, nil
}

// FindByID retrieves an AgentTemplate by its ID
func (s *agentTemplateStoreImpl) FindByID(ctx context.Context, id int64) (*AgentTemplate, error) {
	template := &AgentTemplate{}
	err := s.db.Core.NewSelect().Model(template).Where("id = ?", id).Scan(ctx, template)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"template_id": id,
		})
	}
	return template, nil
}

func (s *agentTemplateStoreImpl) FindByTypeAndName(ctx context.Context, agentType, name string) ([]AgentTemplate, error) {
	var templates []AgentTemplate
	err := s.db.Core.NewSelect().Model(&templates).
		Where("type = ? AND name = ?", agentType, name).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"agent_type": agentType, "name": name})
	}
	return templates, nil
}

// FindByRepositoryID returns the non-deleted templates backed by a code repository.
func (s *agentTemplateStoreImpl) FindByRepositoryID(ctx context.Context, repositoryID int64) ([]AgentTemplate, error) {
	var templates []AgentTemplate
	err := s.db.Core.NewSelect().Model(&templates).
		Where("repository_id = ?", repositoryID).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"repository_id": repositoryID})
	}
	return templates, nil
}

// applyAgentTemplateScope narrows the list to public templates or the caller's own namespace.
// Code templates take their visibility and namespace from the repository.
func applyAgentTemplateScope(query *bun.SelectQuery, userUUID, scope string, withRepo bool) *bun.SelectQuery {
	switch scope {
	case types.AgentSkillScopePublic:
		if withRepo {
			return query.Where("(at.repository_id IS NULL AND at.public = TRUE) OR (r.id IS NOT NULL AND r.private = FALSE)")
		}
		return query.Where("at.public = TRUE")
	case types.AgentSkillScopePersonal:
		if withRepo {
			return query.Where("(at.repository_id IS NULL AND at.user_uuid = ?) OR (r.id IS NOT NULL AND split_part(r.path, '/', 1) = (SELECT username FROM users WHERE uuid = ?))", userUUID, userUUID)
		}
		return query.Where("at.user_uuid = ?", userUUID)
	}
	return query
}

func (s *agentTemplateStoreImpl) applyAgentTemplateFilters(query *bun.SelectQuery, userUUID string, filter types.AgentTemplateFilter) *bun.SelectQuery {
	filter.Search = strings.TrimSpace(filter.Search)
	if filter.Search != "" {
		searchPattern := "%" + filter.Search + "%"
		query = query.Where("LOWER(at.name) LIKE LOWER(?) OR LOWER(at.description) LIKE LOWER(?)", searchPattern, searchPattern)
	}

	if filter.Type != "" {
		query = query.Where("at.type = ?", filter.Type)
	}

	if filter.Editable != nil {
		if *filter.Editable {
			query = query.Where("at.user_uuid = ?", userUUID)
		} else {
			query = query.Where("at.user_uuid != ?", userUUID)
		}
	}

	return query
}

// ListByUserUUID retrieves all AgentTemplates for a specific user
func (s *agentTemplateStoreImpl) ListByUserUUID(ctx context.Context, userUUID string, filter types.AgentTemplateFilter, per int, page int) ([]AgentTemplate, int, error) {
	return s.listTemplates(ctx, userUUID, filter, nil, per, page)
}

func (s *agentTemplateStoreImpl) ListAccessible(ctx context.Context, userUUID string, filter types.AgentTemplateFilter, scope types.AgentTemplateRepositoryScope, per, page int) ([]AgentTemplate, int, error) {
	return s.listTemplates(ctx, userUUID, filter, &scope, per, page)
}

func (s *agentTemplateStoreImpl) listTemplates(ctx context.Context, userUUID string, filter types.AgentTemplateFilter, scope *types.AgentTemplateRepositoryScope, per int, page int) ([]AgentTemplate, int, error) {
	var templates []AgentTemplate
	recommendation := "COALESCE(cur.recommended, false) AS recommended"
	if filter.Quickstart {
		recommendation = "COALESCE(quick.recommended, false) AS recommended"
	}

	// Create query with LEFT JOIN to agent_user_preferences
	query := s.db.Core.NewSelect().
		TableExpr("agent_templates AS at").
		ColumnExpr("at.*").
		ColumnExpr("(pin_pref.id IS NOT NULL) AS is_pinned").
		ColumnExpr("pin_pref.created_at AS pinned_at").
		ColumnExpr(recommendation).
		Join(`
         LEFT JOIN agent_user_preferences pin_pref
           ON pin_pref.user_uuid = ?
          AND pin_pref.action = ?
          AND pin_pref.entity_type = ?
          AND pin_pref.entity_id = CAST(at.id AS TEXT)
     `, userUUID, types.AgentUserPreferenceActionPin, types.AgentUserPreferenceEntityTypeAgentTemplate).
		Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(at.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentTemplate)).
		Where("at.deleted_at IS NULL").
		Where("at.is_internal = ?", false)
	if scope == nil {
		query.Where("at.user_uuid = ? OR (at.public = ? AND COALESCE(cur.unlisted, false) = ?)", userUUID, true, false)
	} else {
		query.Join("LEFT JOIN repositories AS r ON r.id = at.repository_id AND r.deleted_at IS NULL AND r.repository_type = ?", types.CodeRepo).
			Join("LEFT JOIN users AS creator ON creator.uuid = at.user_uuid").
			Join("LEFT JOIN users AS ns_user ON ns_user.username = split_part(r.path, '/', 1)").
			Join("LEFT JOIN organizations AS ns_org ON ns_org.path = split_part(r.path, '/', 1) AND ns_org.deleted_at IS NULL").
			ColumnExpr("COALESCE(r.private, false) AS repository_private").
			ColumnExpr("COALESCE(r.path, '') AS repository_path").
			// owner/owner_avatar describe the namespace: the repo namespace for code templates, the creator otherwise.
			ColumnExpr("COALESCE(NULLIF(split_part(r.path, '/', 1), ''), creator.username, '') AS owner").
			ColumnExpr("(CASE WHEN r.id IS NOT NULL THEN COALESCE(NULLIF(ns_org.logo, ''), ns_user.avatar, '') ELSE COALESCE(creator.avatar, '') END) AS owner_avatar")
		query.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			q.Where("at.repository_id IS NULL AND (at.user_uuid = ? OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))", userUUID)
			q.WhereOr("r.id IS NOT NULL AND r.private = FALSE AND COALESCE(cur.unlisted, false) = FALSE")
			// Readable repositories include every public one, so these access paths must
			// still hide unlisted public templates; private repositories, the template
			// creator and repository admins are unaffected by curation.
			if scope.IsAdmin {
				q.WhereOr("r.id IS NOT NULL AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = ?)", userUUID)
			} else if len(scope.ReadableIDs) > 0 {
				if len(scope.AdminIDs) > 0 {
					q.WhereOr("r.id IN (?) AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = ? OR r.id IN (?))", bun.In(scope.ReadableIDs), userUUID, bun.In(scope.AdminIDs))
				} else {
					q.WhereOr("r.id IN (?) AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = ?)", bun.In(scope.ReadableIDs), userUUID)
				}
			}
			return q
		})
		if filter.Editable != nil {
			query.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
				if *filter.Editable {
					q.Where("at.repository_id IS NULL AND at.user_uuid = ?", userUUID)
					if scope.IsAdmin {
						q.WhereOr("r.id IS NOT NULL")
					} else if len(scope.AdminIDs) > 0 {
						q.WhereOr("r.id IN (?)", bun.In(scope.AdminIDs))
					}
				} else {
					q.Where("at.repository_id IS NULL AND at.user_uuid <> ?", userUUID)
					if !scope.IsAdmin {
						if len(scope.AdminIDs) > 0 {
							q.WhereOr("r.id IS NOT NULL AND r.id NOT IN (?)", bun.In(scope.AdminIDs))
						} else {
							q.WhereOr("r.id IS NOT NULL")
						}
					}
				}
				return q
			})
		}
		filter.Editable = nil
	}

	if filter.Quickstart {
		query.Join("JOIN agent_resource_curations AS quick ON quick.entity_type = ? AND quick.entity_id = CAST(at.id AS TEXT) AND quick.unlisted = FALSE", string(types.AgentCurationEntityTypeQuickstartTemplate)).
			Where("COALESCE(cur.unlisted, false) = FALSE")
		query = applyAgentTemplateScope(query, userUUID, types.AgentSkillScopePublic, scope != nil)
	}
	query = applyAgentTemplateScope(query, userUUID, filter.Scope, scope != nil)
	query = s.applyAgentTemplateFilters(query, userUUID, filter)

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, map[string]any{
			"user_uuid": userUUID,
		})
	}

	if filter.Quickstart {
		query.OrderExpr("recommended DESC, quick.weight DESC NULLS LAST, at.updated_at DESC, at.id DESC")
	} else {
		query.OrderExpr("pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC")
	}
	err = query.
		Limit(per).
		Offset((page-1)*per).
		Scan(ctx, &templates)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, map[string]any{
			"user_uuid": userUUID,
		})
	}
	return templates, total, nil
}

// ListPublicWithCuration lists public templates with their admin curation state
// (including unlisted ones) in canonical curation order for the admin console.
func (s *agentTemplateStoreImpl) ListPublicWithCuration(ctx context.Context, filter types.AgentCurationListFilter, per int, page int) ([]AgentTemplate, int, error) {
	var templates []AgentTemplate

	query := s.db.Core.NewSelect().
		TableExpr("agent_templates AS at").
		ColumnExpr("at.*").
		// Code templates belong to the repository namespace (possibly an organization); others to the creator.
		ColumnExpr("COALESCE(NULLIF(split_part(repo.path, '/', 1), ''), owner_ns.path, '') AS namespace_path").
		Join("LEFT JOIN repositories AS repo ON repo.id = at.repository_id AND repo.deleted_at IS NULL").
		Join("LEFT JOIN users AS owner_u ON owner_u.uuid = at.user_uuid").
		Join("LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = ? AND owner_ns.deleted_at IS NULL", UserNamespace).
		ColumnExpr("COALESCE(cur.weight, 0) AS curation_weight").
		ColumnExpr("COALESCE(cur.recommended, false) AS recommended").
		ColumnExpr("COALESCE(cur.unlisted, false) AS unlisted").
		Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(at.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentTemplate)).
		Where("at.deleted_at IS NULL").
		Where("at.is_internal = ?", false).
		Where("at.public = ?", true)
	query = applyCurationTypeFilter(query, "at.type", filter.Types)

	if search := strings.TrimSpace(filter.Search); search != "" {
		searchPattern := "%" + search + "%"
		query = query.Where("LOWER(at.name) LIKE LOWER(?) OR LOWER(at.description) LIKE LOWER(?)", searchPattern, searchPattern)
	}

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}

	err = query.
		OrderExpr("recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC").
		Limit(per).
		Offset((page-1)*per).
		Scan(ctx, &templates)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return templates, total, nil
}

// ListVisiblePublicOrder returns the IDs and recommended flags of all public,
// non-deleted, listed templates in canonical curation order for the admin
// move/position algorithm.
func (s *agentTemplateStoreImpl) ListVisiblePublicOrder(ctx context.Context) ([]types.AgentCurationOrderItem, error) {
	var items []types.AgentCurationOrderItem
	err := s.db.Core.NewSelect().
		TableExpr("agent_templates AS at").
		ColumnExpr("at.id").
		ColumnExpr("COALESCE(cur.recommended, false) AS recommended").
		Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(at.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentTemplate)).
		Where("at.deleted_at IS NULL").
		Where("at.is_internal = ?", false).
		Where("at.public = ?", true).
		Where("COALESCE(cur.unlisted, false) = ?", false).
		OrderExpr("recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC").
		Scan(ctx, &items)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return items, nil
}

// Update updates an existing AgentTemplate
func (s *agentTemplateStoreImpl) Update(ctx context.Context, template *AgentTemplate) error {
	res, err := s.db.Core.NewUpdate().Model(template).Where("id = ?", template.ID).Exec(ctx)
	if err = assertAffectedOneRow(res, err); err != nil {
		return errorx.HandleDBError(err, map[string]any{
			"template_id": template.ID,
		})
	}
	return nil
}

// Delete removes an AgentTemplate from the database
// It also removes the template's admin curation row.
func (s *agentTemplateStoreImpl) Delete(ctx context.Context, id int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewDelete().
			Model((*AgentResourceCuration)(nil)).
			Where("entity_type IN (?)", bun.In([]string{string(types.AgentCurationEntityTypeAgentTemplate), string(types.AgentCurationEntityTypeQuickstartTemplate)})).
			Where("entity_id = ?", normalizeEntityID(strconv.FormatInt(id, 10))).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"template_id": id,
				"operation":   "delete_curation",
			})
		}
		res, err := tx.NewDelete().Model((*AgentTemplate)(nil)).Where("id = ?", id).Exec(ctx)
		if err = assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"template_id": id,
			})
		}
		return nil
	})
}

// Create inserts a new AgentInstance into the database
func (s *agentInstanceStoreImpl) Create(ctx context.Context, instance *AgentInstance) (*AgentInstance, error) {
	res, err := s.db.Core.NewInsert().Model(instance).Exec(ctx, instance)
	if err = assertAffectedOneRow(res, err); err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"template_id": instance.TemplateID,
			"user_uuid":   instance.UserUUID,
			"content_id":  instance.ContentID,
		})
	}
	return instance, nil
}

// FindByID retrieves an AgentInstance by its ID
func (s *agentInstanceStoreImpl) FindByID(ctx context.Context, id int64) (*AgentInstance, error) {
	instance := &AgentInstance{}
	err := s.db.Core.NewSelect().
		TableExpr("agent_instances AS ai").
		ColumnExpr("ai.*").
		ColumnExpr("(EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared").
		Where("ai.deleted_at IS NULL").
		Where("ai.id = ?", id).
		Scan(ctx, instance)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"instance_id": id,
		})
	}
	return instance, nil
}

// FindByIDWithDeleted retrieves an AgentInstance by its ID, including
// soft-deleted rows. Deletion routing needs tombstoned logical agents so
// cascade-deletion retries stay idempotent.
func (s *agentInstanceStoreImpl) FindByIDWithDeleted(ctx context.Context, id int64) (*AgentInstance, error) {
	instance := &AgentInstance{}
	err := s.db.Core.NewSelect().Model(instance).WhereAllWithDeleted().Where("id = ?", id).Scan(ctx, instance)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"instance_id": id,
		})
	}
	return instance, nil
}

// FindByIDs retrieves AgentInstances by their IDs
func (s *agentInstanceStoreImpl) FindByIDs(ctx context.Context, ids []int64) ([]AgentInstance, error) {
	instances := make([]AgentInstance, len(ids))
	err := s.db.Core.NewSelect().Model(&instances).Where("id IN (?)", bun.In(ids)).Scan(ctx, &instances)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"instance_ids": ids,
		})
	}
	return instances, nil
}

// FindByContentID retrieves an AgentInstance by its content ID
func (s *agentInstanceStoreImpl) FindByContentID(ctx context.Context, instanceType string, contentID string) (*AgentInstance, error) {
	if strings.TrimSpace(instanceType) == "" || strings.TrimSpace(contentID) == "" {
		return nil, errorx.BadRequest(errors.New("instance type and content id are required"), nil)
	}
	instance := &AgentInstance{}
	err := s.db.Core.NewSelect().
		TableExpr("agent_instances AS ai").
		ColumnExpr("ai.*").
		ColumnExpr("(EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared").
		Where("ai.deleted_at IS NULL").
		Where("ai.type = ? AND ai.content_id = ?", instanceType, contentID).
		Limit(1).
		Scan(ctx, instance)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{
			"instance_type": instanceType,
			"content_id":    contentID,
		})
	}
	return instance, nil
}

func (s *agentInstanceStoreImpl) IsInstanceExistsByContentID(ctx context.Context, instanceType string, contentID string) (bool, error) {
	if strings.TrimSpace(instanceType) == "" || strings.TrimSpace(contentID) == "" {
		return false, errorx.BadRequest(errors.New("instance type and content id are required"), nil)
	}
	exists, err := s.db.Core.NewSelect().
		Model((*AgentInstance)(nil)).
		Where("type = ? AND content_id = ?", instanceType, contentID).
		Exists(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, map[string]any{
			"instance_type": instanceType,
			"content_id":    contentID,
		})
	}

	return exists, nil
}

func (s *agentInstanceStoreImpl) applyAgentInstanceFilters(query *bun.SelectQuery, userUUID string, filter types.AgentInstanceFilter) *bun.SelectQuery {
	filter.Search = strings.TrimSpace(filter.Search)
	if filter.Search != "" {
		if filter.MergeByUpdated {
			// Match the managed catalog's literal substring search on both fields.
			pattern := "%" + escapeLikePattern(filter.Search) + "%"
			query = query.Where(`LOWER(ai.name) LIKE LOWER(?) ESCAPE '\' OR LOWER(ai.description) LIKE LOWER(?) ESCAPE '\'`, pattern, pattern)
		} else {
			searchPattern := "%" + filter.Search + "%"
			query = query.Where("LOWER(ai.name) LIKE LOWER(?) OR LOWER(ai.description) LIKE LOWER(?)", searchPattern, searchPattern)
		}
	}

	if filter.Type != "" {
		query = query.Where("ai.type = ?", filter.Type)
	}

	if filter.TemplateID != nil {
		query = query.Where("ai.template_id = ?", *filter.TemplateID)
	}

	if filter.BuiltIn != nil {
		query = query.Where("ai.built_in = ?", *filter.BuiltIn)
	}

	if filter.Public != nil {
		query = query.Where("ai.public = ?", *filter.Public)
	}

	if filter.Editable != nil {
		if *filter.Editable {
			query = query.Where("ai.user_uuid = ?", userUUID)
		} else {
			query = query.Where("ai.user_uuid != ?", userUUID)
		}
	}
	if filter.Kind != nil {
		query = query.Where("ai.kind = ?", string(*filter.Kind))
	}

	// External agents are excluded from the default listing and only surface
	// once the caller asks for a specific source or the registered view.
	switch {
	case filter.Source != nil:
		query = query.Where("ai.source = ?", string(*filter.Source))
	case filter.Registered == nil:
		query = query.Where("ai.source = ?", AgentInstanceSourcePlatform)
	}

	if filter.Registered != nil {
		if *filter.Registered {
			query = query.Where("ai.relay_agent_id IS NOT NULL AND ai.relay_agent_id <> ''")
		} else {
			query = query.Where("(ai.relay_agent_id IS NULL OR ai.relay_agent_id = '')")
		}
	}

	return query
}

func (s *agentInstanceStoreImpl) instanceCatalogQuery(userUUID string, keysOnly bool) *bun.SelectQuery {
	query := s.db.Core.NewSelect().TableExpr("agent_instances AS ai")
	if keysOnly {
		query.ColumnExpr("ai.id, ai.updated_at").
			ColumnExpr("(pin_pref.id IS NOT NULL) AS is_pinned").
			ColumnExpr("COALESCE(cur.recommended, false) AS recommended")
	} else {
		query.ColumnExpr("ai.*").
			ColumnExpr("(pin_pref.id IS NOT NULL) AS is_pinned").
			ColumnExpr("pin_pref.created_at AS pinned_at").
			ColumnExpr("config_pref.value AS config").
			ColumnExpr("(EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared").
			ColumnExpr("COALESCE(cur.recommended, false) AS recommended")
	}
	query.Join(`
        LEFT JOIN agent_user_preferences pin_pref
          ON pin_pref.user_uuid = ?
         AND pin_pref.action = ?
         AND pin_pref.entity_type = ?
         AND pin_pref.entity_id = CAST(ai.id AS TEXT)
    `, userUUID, types.AgentUserPreferenceActionPin, types.AgentUserPreferenceEntityTypeAgentInstance)
	if !keysOnly {
		query.Join(`
        LEFT JOIN agent_user_preferences config_pref
          ON config_pref.user_uuid = ?
         AND config_pref.action = ?
         AND config_pref.entity_type = ?
         AND config_pref.entity_id = CAST(ai.id AS TEXT)
    `, userUUID, types.AgentUserPreferenceActionConfigInstance, types.AgentUserPreferenceEntityTypeAgentInstance)
	}
	return query.Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(ai.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentInstance)).
		Where("ai.deleted_at IS NULL").
		Where("ai.user_uuid = ? OR (ai.public = ? AND COALESCE(cur.unlisted, false) = ?)", userUUID, true, false)
}

func (s *agentInstanceStoreImpl) ListByUserUUID(ctx context.Context, userUUID string, filter types.AgentInstanceFilter, per int, page int) ([]AgentInstance, int, error) {
	var instances []AgentInstance
	query := s.instanceCatalogQuery(userUUID, filter.CatalogKeysOffset != nil)
	query = s.applyAgentInstanceFilters(query, userUUID, filter)
	if len(filter.ExcludeImportedIDs) > 0 {
		query = query.Where("ai.id NOT IN (?)", bun.In(filter.ExcludeImportedIDs))
	}
	if filter.IncludeUndeployed {
		query = query.Where("ai.publication_state = ? OR ai.user_uuid = ?", types.AgentPublicationStateDeployed, userUUID)
	} else {
		query = query.Where("ai.publication_state = ?", types.AgentPublicationStateDeployed)
	}

	var total int
	var err error
	if filter.CatalogPageIDs != nil {
		// The key read already counted all visible instances. Repeat every
		// visibility filter so a concurrent deletion or ownership change wins.
		if len(filter.CatalogPageIDs) == 0 {
			return instances, 0, nil
		}
		query.Where("ai.id IN (?)", bun.In(filter.CatalogPageIDs))
	} else {
		total, err = query.Count(ctx)
		if err != nil {
			return nil, 0, errorx.HandleDBError(err, map[string]any{"user_uuid": userUUID})
		}
	}
	offset := (page - 1) * per
	if filter.CatalogKeysOffset != nil {
		offset = *filter.CatalogKeysOffset
	}
	order := "pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC"
	if filter.MergeByUpdated {
		// Unrecommended rows must be time-ordered for the bounded cross-service merge.
		order = "pin_pref.created_at DESC NULLS LAST, recommended DESC, CASE WHEN cur.recommended THEN cur.weight END DESC NULLS LAST, ai.updated_at DESC, ai.id DESC"
	}
	err = query.
		OrderExpr(order).
		Limit(per).
		Offset(offset).
		Scan(ctx, &instances)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, map[string]any{
			"user_uuid": userUUID,
		})
	}
	if filter.CatalogPageIDs != nil {
		total = len(instances)
	}
	return instances, total, nil
}

// ListPublicWithCuration lists public instances with their admin curation state
// (including unlisted ones) in canonical curation order for the admin console.
func (s *agentInstanceStoreImpl) ListPublicWithCuration(ctx context.Context, filter types.AgentCurationListFilter, per int, page int) ([]AgentInstance, int, error) {
	var instances []AgentInstance

	query := s.db.Core.NewSelect().
		TableExpr("agent_instances AS ai").
		ColumnExpr("ai.*").
		ColumnExpr("COALESCE(owner_ns.path, '') AS namespace_path").
		Join("LEFT JOIN users AS owner_u ON owner_u.uuid = ai.user_uuid").
		Join("LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = ? AND owner_ns.deleted_at IS NULL", UserNamespace).
		ColumnExpr("COALESCE(cur.weight, 0) AS curation_weight").
		ColumnExpr("COALESCE(cur.recommended, false) AS recommended").
		ColumnExpr("COALESCE(cur.unlisted, false) AS unlisted").
		Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(ai.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentInstance)).
		Where("ai.deleted_at IS NULL").
		Where("ai.public = ?", true).
		Where("ai.built_in = ? AND ai.source = ?", false, AgentInstanceSourcePlatform)
	query = applyCurationTypeFilter(query, "ai.type", filter.Types)

	if search := strings.TrimSpace(filter.Search); search != "" {
		searchPattern := "%" + search + "%"
		query = query.Where("LOWER(ai.name) LIKE LOWER(?) OR LOWER(ai.description) LIKE LOWER(?)", searchPattern, searchPattern)
	}

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}

	err = query.
		OrderExpr("recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC").
		Limit(per).
		Offset((page-1)*per).
		Scan(ctx, &instances)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return instances, total, nil
}

// ListVisiblePublicOrder returns the IDs and curation state of all public,
// non-deleted, listed instances in canonical curation order. It feeds the
// admin move/position algorithm, which rewrites weights densely.
func (s *agentInstanceStoreImpl) ListVisiblePublicOrder(ctx context.Context) ([]types.AgentCurationOrderItem, error) {
	var items []types.AgentCurationOrderItem
	err := s.db.Core.NewSelect().
		TableExpr("agent_instances AS ai").
		ColumnExpr("ai.id").
		ColumnExpr("COALESCE(cur.recommended, false) AS recommended").
		Join(`
        LEFT JOIN agent_resource_curations cur
          ON cur.entity_type = ?
         AND cur.entity_id = CAST(ai.id AS TEXT)
    `, string(types.AgentCurationEntityTypeAgentInstance)).
		Where("ai.deleted_at IS NULL").
		Where("ai.public = ?", true).
		Where("ai.built_in = ? AND ai.source = ?", false, AgentInstanceSourcePlatform).
		Where("COALESCE(cur.unlisted, false) = ?", false).
		OrderExpr("recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC").
		Scan(ctx, &items)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return items, nil
}

// Update saves an AgentInstance as the caller read it. It never writes the
// publication state, and matches only while the row still has the state the
// caller read, so a save cannot undo a deletion that started meanwhile: that
// is a lifecycle conflict.
func (s *agentInstanceStoreImpl) Update(ctx context.Context, instance *AgentInstance) error {
	res, err := agentInstanceUpdateQuery(s.db.Core, instance).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{
			"instance_id": instance.ID,
		})
	}
	return requireAgentInstanceUpdated(res)
}

// agentInstanceUpdateQuery updates the columns a save may change, only while
// the row still has the publication state of instance. An empty state is a
// row written before the column existed, which the column default made
// deployed.
func agentInstanceUpdateQuery(db bun.IDB, instance *AgentInstance) *bun.UpdateQuery {
	state := instance.PublicationState
	if state == "" {
		state = types.AgentPublicationStateDeployed
	}
	return db.NewUpdate().Model(instance).ExcludeColumn("publication_state", "deletion_started_at").
		Where("id = ? AND publication_state = ?", instance.ID, state)
}

func requireAgentInstanceUpdated(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed state or was deleted"), nil)
	}
	return nil
}

// Delete removes an AgentInstance from the database
// It also soft-deletes all related sessions, session histories, and tasks
func (s *agentInstanceStoreImpl) Delete(ctx context.Context, id int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// First, get all session IDs for this instance
		var sessionIDs []int64
		err := tx.NewSelect().
			Model((*AgentInstanceSession)(nil)).
			Column("id").
			Where("instance_id = ?", id).
			Scan(ctx, &sessionIDs)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"instance_id": id,
				"operation":   "get_session_ids",
			})
		}

		// Soft-delete all session histories for these sessions
		if len(sessionIDs) > 0 {
			_, err = tx.NewDelete().
				Model((*AgentInstanceSessionHistory)(nil)).
				Where("session_id IN (?)", bun.In(sessionIDs)).
				Exec(ctx)
			if err != nil {
				return errorx.HandleDBError(err, map[string]any{
					"instance_id": id,
					"operation":   "delete_session_histories",
				})
			}
		}

		// Soft-delete all sessions for this instance
		_, err = tx.NewDelete().
			Model((*AgentInstanceSession)(nil)).
			Where("instance_id = ?", id).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"instance_id": id,
				"operation":   "delete_sessions",
			})
		}

		// Soft-delete all tasks for this instance
		_, err = tx.NewDelete().
			Model((*AgentInstanceTask)(nil)).
			Where("instance_id = ?", id).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"instance_id": id,
				"operation":   "delete_tasks",
			})
		}

		// Remove the admin curation row; curation is meaningless for a deleted instance
		_, err = tx.NewDelete().
			Model((*AgentResourceCuration)(nil)).
			Where("entity_type = ?", string(types.AgentCurationEntityTypeAgentInstance)).
			Where("entity_id = ?", normalizeEntityID(strconv.FormatInt(id, 10))).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"instance_id": id,
				"operation":   "delete_curation",
			})
		}

		// Finally, soft-delete the instance itself
		res, err := tx.NewDelete().
			Model((*AgentInstance)(nil)).
			Where("id = ?", id).
			Exec(ctx)
		if err = assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, map[string]any{
				"instance_id": id,
				"operation":   "delete_instance",
			})
		}

		return nil
	})
}

// CountByUserAndType returns the count of agent instances for a specific user
// and type. Platform built-in instances are excluded so they do not consume the
// user's per-type quota.
func (s *agentInstanceStoreImpl) CountByUserAndType(ctx context.Context, userUUID string, instanceType string) (int, error) {
	count, err := s.db.Core.NewSelect().
		Model((*AgentInstance)(nil)).
		Where("user_uuid = ? AND type = ? AND kind = ? AND built_in = ? AND source = ?", userUUID, instanceType, AgentInstanceKindRuntime, false, AgentInstanceSourcePlatform).
		Where("publication_state NOT IN (?, ?)", types.AgentPublicationStateUndeployed, types.AgentPublicationStateDeleting).
		Count(ctx)
	if err != nil {
		return 0, errorx.HandleDBError(err, map[string]any{
			"user_uuid":     userUUID,
			"instance_type": instanceType,
		})
	}
	return count, nil
}

func (s *agentInstanceStoreImpl) IsInstanceNameExists(ctx context.Context, userUUID string, instanceName string) (bool, error) {
	// Best-effort per-user name check across runtime and logical instances. The
	// unique index stays per-kind, so cross-kind duplicates can still arise from
	// a concurrent creation race or exist in pre-existing data.
	exists, err := s.db.Core.NewSelect().
		Model((*AgentInstance)(nil)).
		Where("user_uuid = ? AND name = ?", userUUID, instanceName).
		Exists(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, map[string]any{
			"user_uuid":     userUUID,
			"instance_name": instanceName,
		})
	}
	return exists, nil
}
