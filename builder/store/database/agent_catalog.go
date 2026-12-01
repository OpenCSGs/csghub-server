package database

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type UpdateLogicalAgentInput struct {
	LogicalInstanceID   int64
	OwnerUUID           string
	Name                *string
	Description         *string
	Metadata            *map[string]any
	Public              *bool
	ResolvedIdleTimeout *int
	// RelayAgentID persists the CSGRelay agent id reported for this logical
	// agent. Nil leaves the stored value unchanged.
	RelayAgentID *string
	// Blueprint swaps the published definition in the same write as Metadata. It is rejected
	// unless the agent is deployed and unchanged since the definition was resolved.
	Blueprint *LogicalBlueprintUpdate
}

// LogicalBlueprintUpdate is a re-resolved definition for a deployed logical agent.
type LogicalBlueprintUpdate struct {
	Blueprint     map[string]any
	SHA256        string
	StoragePolicy string
	// ExpectedUpdatedAt is the row version the definition was resolved from.
	ExpectedUpdatedAt time.Time
}

type AgentCatalogStore interface {
	CreateLogicalAgent(ctx context.Context, instance *AgentInstance) (*AgentInstance, error)
	UpdateLogical(ctx context.Context, input UpdateLogicalAgentInput) (*AgentInstance, error)
	PublishLogical(ctx context.Context, instance *AgentInstance, expectedUpdatedAt time.Time) error
	UpdateDraft(ctx context.Context, instance *AgentInstance, expectedUpdatedAt time.Time) error
	BeginDraftDeletion(ctx context.Context, id int64, ownerUUID string) error
	ClaimRuntimeDraft(ctx context.Context, id int64, ownerUUID string, expectedUpdatedAt time.Time) error
	FinishRuntimeDraft(ctx context.Context, instance *AgentInstance) error
	FailRuntimeDraft(ctx context.Context, id int64, ownerUUID string, uncertain bool) error
}

func (s *agentCatalogStoreImpl) ClaimRuntimeDraft(ctx context.Context, id int64, ownerUUID string, expectedUpdatedAt time.Time) error {
	result, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).Set("publication_state = ?", types.AgentPublicationStateDeploying).
		Where("id = ? AND user_uuid = ? AND kind = ? AND publication_state = ? AND updated_at = ? AND deleted_at IS NULL", id, ownerUUID, AgentInstanceKindRuntime, types.AgentPublicationStateUndeployed, expectedUpdatedAt).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed or deployment is in progress"), nil)
	}
	return nil
}

func (s *agentCatalogStoreImpl) FinishRuntimeDraft(ctx context.Context, instance *AgentInstance) error {
	result, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).Set("publication_state = ?", types.AgentPublicationStateDeployed).
		Set("public = ?", instance.DraftPublic).Set("metadata = ?", instance.Metadata).Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND kind = ? AND publication_state = ? AND deleted_at IS NULL", instance.ID, instance.UserUUID, AgentInstanceKindRuntime, types.AgentPublicationStateDeploying).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("runtime deployment state changed"), nil)
	}
	return nil
}

func (s *agentCatalogStoreImpl) FailRuntimeDraft(ctx context.Context, id int64, ownerUUID string, uncertain bool) error {
	state := types.AgentPublicationStateUndeployed
	if uncertain {
		state = types.AgentPublicationStateNeedsReconciliation
	}
	result, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).Set("publication_state = ?", state).
		Where("id = ? AND user_uuid = ? AND kind = ? AND publication_state = ? AND deleted_at IS NULL", id, ownerUUID, AgentInstanceKindRuntime, types.AgentPublicationStateDeploying).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("runtime deployment state changed"), nil)
	}
	return nil
}

func (s *agentCatalogStoreImpl) BeginDraftDeletion(ctx context.Context, id int64, ownerUUID string) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).Set("publication_state = ?", types.AgentPublicationStateDeleting).
		Where("id = ? AND user_uuid = ? AND kind IN (?, ?) AND publication_state IN (?, ?) AND deleted_at IS NULL", id, ownerUUID, AgentInstanceKindLogical, AgentInstanceKindRuntime, types.AgentPublicationStateUndeployed, types.AgentPublicationStateDeleting).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "delete_logical_draft", "instance_id": id})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed or is already deployed"), nil)
	}
	return nil
}

// UpdateDraft persists editable draft fields only when the owner and revision still match.
func (s *agentCatalogStoreImpl) UpdateDraft(ctx context.Context, instance *AgentInstance, expectedUpdatedAt time.Time) error {
	res, err := s.db.Core.NewUpdate().Model(instance).
		Set("name = ?", instance.Name).Set("description = ?", instance.Description).
		Set("metadata = ?", instance.Metadata).Set("draft_public = ?", instance.DraftPublic).Set("kind = ?", instance.Kind).Set("content_id = ?", instance.ContentID).
		Set("effective_mode = ?", instance.EffectiveMode).Set("storage_policy = ?", instance.StoragePolicy).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND publication_state = ? AND updated_at = ? AND deleted_at IS NULL", instance.ID, instance.UserUUID, types.AgentPublicationStateUndeployed, expectedUpdatedAt).Exec(ctx)
	if err != nil {
		if agentInstanceNameConflict(err) {
			return errorx.InstanceNameAlreadyExists(err, errorx.Ctx().Set("instance_name", instance.Name))
		}
		return errorx.HandleDBError(err, map[string]any{"operation": "update_logical_draft", "instance_id": instance.ID})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed or is already deployed"), nil)
	}
	return nil
}

func (s *agentCatalogStoreImpl) PublishLogical(ctx context.Context, instance *AgentInstance, expectedUpdatedAt time.Time) error {
	result, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("publication_state = ?", types.AgentPublicationStateDeployed).Set("public = ?", instance.DraftPublic).
		Set("blueprint = ?", instance.Blueprint).
		Set("blueprint_sha256 = ?", instance.BlueprintSHA256).
		Set("effective_mode = ?", instance.EffectiveMode).Set("storage_policy = ?", instance.StoragePolicy).
		Set("metadata = ?", instance.Metadata).Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND kind = ? AND publication_state = ? AND updated_at = ? AND deleted_at IS NULL", instance.ID, instance.UserUUID, AgentInstanceKindLogical, types.AgentPublicationStateUndeployed, expectedUpdatedAt).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed or is already deployed"), nil)
	}
	return nil
}

type agentCatalogStoreImpl struct {
	db *DB
}

func NewAgentCatalogStore() AgentCatalogStore {
	return &agentCatalogStoreImpl{db: defaultDB}
}

func NewAgentCatalogStoreWithDB(db *DB) AgentCatalogStore {
	return &agentCatalogStoreImpl{db: db}
}

func (s *agentCatalogStoreImpl) CreateLogicalAgent(ctx context.Context, instance *AgentInstance) (*AgentInstance, error) {
	if _, err := s.db.Core.NewInsert().Model(instance).Exec(ctx); err != nil {
		// Classify the owner/kind/name uniqueness violation here so callers get an
		// identifiable agent-domain error instead of matching on index names.
		if agentInstanceNameConflict(err) {
			return nil, errorx.InstanceNameAlreadyExists(err, errorx.Ctx().Set("instance_name", instance.Name))
		}
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "create_logical_instance"})
	}
	return instance, nil
}

// agentInstanceNameConflict reports whether err is a violation of the live
// owner/kind/name uniqueness guarantee for agent instances.
func agentInstanceNameConflict(err error) bool {
	var pgErr pgdriver.Error
	return errors.As(err, &pgErr) &&
		pgErr.Field('C') == "23505" &&
		pgErr.Field('n') == "agent_instances_live_owner_kind_name"
}

func (s *agentCatalogStoreImpl) UpdateLogical(ctx context.Context, input UpdateLogicalAgentInput) (*AgentInstance, error) {
	result := new(AgentInstance)
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		logical, err := lockLogicalAgent(ctx, tx, input.LogicalInstanceID, input.OwnerUUID)
		if err != nil {
			return err
		}
		if err := checkAgentPolicyUpdate(ctx, tx, logical, input.Metadata); err != nil {
			return err
		}
		query := tx.NewUpdate().Model(logical)
		if update := input.Blueprint; update != nil {
			if logical.PublicationState != types.AgentPublicationStateDeployed || !logical.UpdatedAt.Equal(update.ExpectedUpdatedAt) {
				return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed while its definition was being updated"), nil)
			}
			query = query.Set("blueprint = ?", update.Blueprint).Set("blueprint_sha256 = ?", update.SHA256).
				Set("storage_policy = ?", update.StoragePolicy)
		}
		if input.Name != nil {
			query = query.Set("name = ?", *input.Name)
		}
		if input.Description != nil {
			query = query.Set("description = ?", *input.Description)
		}
		if input.Metadata != nil {
			query = query.Set("metadata = ?", *input.Metadata)
		}
		if input.Public != nil {
			query = query.Set("public = ?", *input.Public)
		}
		if input.RelayAgentID != nil {
			query = query.Set("relay_agent_id = ?", *input.RelayAgentID)
		}
		if err := query.WherePK().Returning("*").Scan(ctx, result); err != nil {
			return err
		}
		return updateLogicalAgentDeployTimeouts(ctx, tx, input.LogicalInstanceID, input.ResolvedIdleTimeout)
	})
	if err != nil && !errors.Is(err, errorx.ErrForbidden) && !errors.Is(err, errorx.ErrBadRequest) && !errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict) {
		err = errorx.HandleDBError(err, map[string]any{"operation": "update_logical_instance", "instance_id": input.LogicalInstanceID})
	}
	return result, err
}

func lockLogicalAgent(ctx context.Context, tx bun.Tx, logicalInstanceID int64, ownerUUID string) (*AgentInstance, error) {
	logical := new(AgentInstance)
	if err := tx.NewSelect().Model(logical).Where("id = ?", logicalInstanceID).For("UPDATE").Scan(ctx); err != nil {
		return nil, err
	}
	if logical.UserUUID != ownerUUID {
		return nil, errorx.ErrForbidden
	}
	if logical.Kind != AgentInstanceKindLogical {
		return nil, errorx.BadRequest(errors.New("operation requires a logical agent"), nil)
	}
	if logical.DeletionStartedAt != nil {
		return nil, errorx.BadRequest(errors.New("logical agent deletion is in progress"), nil)
	}
	return logical, nil
}
