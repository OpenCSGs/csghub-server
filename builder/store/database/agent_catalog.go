package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	BeginSubstrateRuntimeDeletion(ctx context.Context, id int64, ownerUUID string) error
	ListStaleSubstrateRuntimeDeletions(ctx context.Context, attemptedBefore time.Time, limit int) ([]AgentInstance, error)
	ClaimSubstrateRuntimeDeletion(ctx context.Context, id int64, attemptedBefore, attemptedAt time.Time) (bool, error)
	FinishSubstrateCreate(ctx context.Context, instance *AgentInstance) error
	AbandonSubstrateCreate(ctx context.Context, id int64) error
	ListStaleSubstrateCreates(ctx context.Context, afterID int64, startedBefore time.Time, limit int) ([]AgentInstance, error)
	ClaimRuntimeDraft(ctx context.Context, id int64, ownerUUID string, expectedUpdatedAt time.Time) error
	FinishRuntimeDraft(ctx context.Context, instance *AgentInstance) error
	// FailRuntimeDraft ends a draft run that did not finish. A definite failure
	// returns the draft to undeployed with draftProvider and without a
	// Substrate reference; an uncertain one leaves it for reconciliation.
	FailRuntimeDraft(ctx context.Context, id int64, ownerUUID string, uncertain bool, draftProvider *string) error
	RecordSubstrateDraftCreate(ctx context.Context, id int64, ownerUUID, contentID string, ref map[string]any) error
	ReturnSubstrateDraft(ctx context.Context, id int64, draftProvider *string) error
	ListSubstrateDraftReconciliations(ctx context.Context, afterID int64, startedBefore time.Time, limit int) ([]AgentInstance, error)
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
		Set("public = ?", instance.DraftPublic).Set("metadata = ?", instance.Metadata).Set("sandbox_provider = ?", instance.SandboxProvider).Set("updated_at = CURRENT_TIMESTAMP").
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

func (s *agentCatalogStoreImpl) FailRuntimeDraft(ctx context.Context, id int64, ownerUUID string, uncertain bool, draftProvider *string) error {
	query := s.db.Core.NewUpdate().Model((*AgentInstance)(nil))
	if uncertain {
		query = query.Set("publication_state = ?", types.AgentPublicationStateNeedsReconciliation)
	} else {
		query = query.Set("publication_state = ?", types.AgentPublicationStateUndeployed).
			Set("metadata = metadata - ?", types.AgentSubstrateMetadataKey).Set("sandbox_provider = ?", draftProvider)
	}
	result, err := query.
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

// BeginSubstrateRuntimeDeletion marks a deployed runtime agent on Agent
// Substrate as deleting, so its sandbox cleanup can be retried before the row
// is soft-deleted. The row becomes private in the same update, because only a
// deployed row may be public (agent_instances_unpublished_private_check). A
// row that is already deleting matches again: a repeated
// delete resumes the cleanup. updated_at records the latest attempt, which the
// sweeper uses to skip rows a caller is still cleaning up.
func (s *agentCatalogStoreImpl) BeginSubstrateRuntimeDeletion(ctx context.Context, id int64, ownerUUID string) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("publication_state = ?", types.AgentPublicationStateDeleting).Set("public = ?", false).Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND kind = ? AND sandbox_provider = ? AND publication_state IN (?, ?) AND deleted_at IS NULL",
			id, ownerUUID, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate),
			types.AgentPublicationStateDeployed, types.AgentPublicationStateDeleting).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "begin_runtime_deletion", "instance_id": id})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent changed or is not deployed"), nil)
	}
	return nil
}

// ListStaleSubstrateRuntimeDeletions lists runtime agents on Agent Substrate
// whose cleanup was last attempted before attemptedBefore and still has a
// recorded actor to clean up, least recently attempted first.
func (s *agentCatalogStoreImpl) ListStaleSubstrateRuntimeDeletions(ctx context.Context, attemptedBefore time.Time, limit int) ([]AgentInstance, error) {
	var rows []AgentInstance
	err := s.db.Core.NewSelect().Model(&rows).
		Where("kind = ? AND sandbox_provider = ? AND publication_state = ? AND updated_at < ?",
			AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate), types.AgentPublicationStateDeleting, attemptedBefore).
		Where("metadata -> ? IS NOT NULL", types.AgentSubstrateMetadataKey).
		Order("updated_at ASC", "id ASC").Limit(limit).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_runtime_deletions"})
	}
	return rows, nil
}

// ClaimSubstrateRuntimeDeletion records a cleanup attempt on a deleting row
// before it starts, which moves the row behind the ones not attempted yet. It
// reports false when the row was finished or attempted by someone else since
// it was listed with attemptedBefore. The caller passes attemptedAt so that
// both times come from one clock.
func (s *agentCatalogStoreImpl) ClaimSubstrateRuntimeDeletion(ctx context.Context, id int64, attemptedBefore, attemptedAt time.Time) (bool, error) {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("updated_at = ?", attemptedAt).
		Where("id = ? AND kind = ? AND sandbox_provider = ? AND publication_state = ? AND updated_at < ? AND deleted_at IS NULL",
			id, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate), types.AgentPublicationStateDeleting, attemptedBefore).Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, map[string]any{"operation": "claim_runtime_deletion", "instance_id": id})
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// substratePendingCreateCondition matches a row whose Agent Substrate
// reference has a create ID and no uid: the create was recorded but its
// actor's uid never was.
const substratePendingCreateCondition = "COALESCE(metadata -> ? ->> 'uid', '') = '' AND COALESCE(metadata -> ? ->> 'create_id', '') <> ''"

// substrateDraftRunCondition matches a pending Agent Substrate create that a
// draft run recorded on its draft row.
const substrateDraftRunCondition = "COALESCE(metadata -> ? ->> 'draft_run', '') = 'true'"

// RecordSubstrateDraftCreate records a draft run's Agent Substrate create on
// the draft row before the runner is called: the reference without a uid,
// and the provider. It matches only the claimed (deploying) draft with the
// name.
func (s *agentCatalogStoreImpl) RecordSubstrateDraftCreate(ctx context.Context, id int64, ownerUUID, contentID string, ref map[string]any) error {
	encoded, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("encode agent substrate reference: %w", err)
	}
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), ?, ?::jsonb)", "{"+types.AgentSubstrateMetadataKey+"}", string(encoded)).
		Set("sandbox_provider = ?", string(types.AgentSandboxProviderAgentSubstrate)).Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND kind = ? AND content_id = ? AND publication_state = ? AND deleted_at IS NULL",
			id, ownerUUID, AgentInstanceKindRuntime, contentID, types.AgentPublicationStateDeploying).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "record_substrate_draft_create", "instance_id": id})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("runtime deployment state changed"), nil)
	}
	return nil
}

// ReturnSubstrateDraft returns a draft whose recorded Agent Substrate create
// was cleaned up to undeployed, with draftProvider and without the reference.
// It matches only a draft run's pending create that is still deploying or
// waiting for reconciliation.
func (s *agentCatalogStoreImpl) ReturnSubstrateDraft(ctx context.Context, id int64, draftProvider *string) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("publication_state = ?", types.AgentPublicationStateUndeployed).
		Set("metadata = metadata - ?", types.AgentSubstrateMetadataKey).Set("sandbox_provider = ?", draftProvider).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND kind = ? AND sandbox_provider = ? AND publication_state IN (?, ?) AND deleted_at IS NULL",
			id, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate),
			types.AgentPublicationStateDeploying, types.AgentPublicationStateNeedsReconciliation).
		Where(substratePendingCreateCondition, types.AgentSubstrateMetadataKey, types.AgentSubstrateMetadataKey).
		Where(substrateDraftRunCondition, types.AgentSubstrateMetadataKey).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "return_substrate_draft", "instance_id": id})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("draft run already finished"), nil)
	}
	return nil
}

// ListSubstrateDraftReconciliations lists drafts waiting for reconciliation
// since before startedBefore because the cleanup of their run's Agent
// Substrate create failed, in id order after afterID.
func (s *agentCatalogStoreImpl) ListSubstrateDraftReconciliations(ctx context.Context, afterID int64, startedBefore time.Time, limit int) ([]AgentInstance, error) {
	var rows []AgentInstance
	err := s.db.Core.NewSelect().Model(&rows).
		Where("id > ? AND kind = ? AND sandbox_provider = ? AND publication_state = ? AND updated_at < ?",
			afterID, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate), types.AgentPublicationStateNeedsReconciliation, startedBefore).
		Where(substratePendingCreateCondition, types.AgentSubstrateMetadataKey, types.AgentSubstrateMetadataKey).
		Where(substrateDraftRunCondition, types.AgentSubstrateMetadataKey).
		Order("id ASC").Limit(limit).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_substrate_draft_reconciliations"})
	}
	return rows, nil
}

// FinishSubstrateCreate saves a created agent onto the row its Agent
// Substrate create recorded before it called the runner, and marks it
// deployed. It matches only while that row is still deploying, so a create
// the sweeper has abandoned meanwhile is a lifecycle conflict.
func (s *agentCatalogStoreImpl) FinishSubstrateCreate(ctx context.Context, instance *AgentInstance) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("name = ?", instance.Name).Set("description = ?", instance.Description).
		Set("public = ?", instance.Public).Set("metadata = ?", instance.Metadata).
		Set("template_id = ?", instance.TemplateID).Set("built_in = ?", instance.BuiltIn).
		Set("effective_mode = ?", instance.EffectiveMode).Set("storage_policy = ?", instance.StoragePolicy).
		Set("publication_state = ?", types.AgentPublicationStateDeployed).Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND user_uuid = ? AND kind = ? AND sandbox_provider = ? AND publication_state = ? AND deleted_at IS NULL",
			instance.ID, instance.UserUUID, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate),
			types.AgentPublicationStateDeploying).Exec(ctx)
	if err != nil {
		if agentInstanceNameConflict(err) {
			return errorx.InstanceNameAlreadyExists(err, errorx.Ctx().Set("instance_name", instance.Name))
		}
		return errorx.HandleDBError(err, map[string]any{"operation": "finish_substrate_create", "instance_id": instance.ID})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent create was abandoned"), nil)
	}
	return nil
}

// AbandonSubstrateCreate marks a recorded Agent Substrate create that did not
// finish as deleting, so its cleanup runs, and is retried, like a deleting
// agent's. It matches only a deploying row without an actor uid, so a create
// that finished meanwhile is a lifecycle conflict. The row gives up the
// agent's name (set to NULL, which the live-name unique index skips), so the
// owner can create the agent again while the row waits for its cleanup, and no
// other agent's name can block the update. The content ID stays for cleanup.
func (s *agentCatalogStoreImpl) AbandonSubstrateCreate(ctx context.Context, id int64) error {
	res, err := s.db.Core.NewUpdate().Model((*AgentInstance)(nil)).
		Set("publication_state = ?", types.AgentPublicationStateDeleting).Set("name = NULL").Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ? AND kind = ? AND sandbox_provider = ? AND publication_state = ? AND deleted_at IS NULL",
			id, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate), types.AgentPublicationStateDeploying).
		Where(substratePendingCreateCondition, types.AgentSubstrateMetadataKey, types.AgentSubstrateMetadataKey).
		Where("NOT ("+substrateDraftRunCondition+")", types.AgentSubstrateMetadataKey).Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, map[string]any{"operation": "abandon_substrate_create", "instance_id": id})
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorx.AgentAllocationLifecycleConflict(errors.New("agent create already finished"), nil)
	}
	return nil
}

// ListStaleSubstrateCreates lists recorded Agent Substrate creates that have
// been deploying since before startedBefore without an actor uid, in id
// order after afterID.
func (s *agentCatalogStoreImpl) ListStaleSubstrateCreates(ctx context.Context, afterID int64, startedBefore time.Time, limit int) ([]AgentInstance, error) {
	var rows []AgentInstance
	err := s.db.Core.NewSelect().Model(&rows).
		Where("id > ? AND kind = ? AND sandbox_provider = ? AND publication_state = ? AND updated_at < ?",
			afterID, AgentInstanceKindRuntime, string(types.AgentSandboxProviderAgentSubstrate), types.AgentPublicationStateDeploying, startedBefore).
		Where(substratePendingCreateCondition, types.AgentSubstrateMetadataKey, types.AgentSubstrateMetadataKey).
		Order("id ASC").Limit(limit).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_substrate_creates"})
	}
	return rows, nil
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
		Set("metadata = ?", instance.Metadata).Set("sandbox_provider = ?", instance.SandboxProvider).Set("updated_at = CURRENT_TIMESTAMP").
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
