package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	commontypes "opencsg.com/csghub-server/common/types"
)

// AgentSubstrateActor records one Agent Substrate actor that CSGHub created or adopted.
// Status is read live from Substrate; this row only keeps identity, ownership and pricing.
type AgentSubstrateActor struct {
	CallerService      string     `bun:",notnull,default:'direct'" json:"-"`
	RequestKeyHash     string     `bun:",nullzero" json:"-"`
	RequestFingerprint string     `bun:",nullzero" json:"-"`
	ID                 int64      `bun:",pk,autoincrement" json:"id"`
	ClusterID          string     `bun:",notnull" json:"cluster_id"`
	Atespace           string     `bun:",notnull" json:"atespace"`
	ActorName          string     `bun:",notnull" json:"actor_name"`
	ActorUID           string     `bun:"actor_uid,notnull" json:"actor_uid"`
	TemplateRef        string     `bun:",notnull" json:"template_ref"`
	CreateID           string     `bun:",notnull" json:"create_id"`
	Owner              string     `bun:",notnull" json:"owner"`
	CredentialOwner    string     `bun:"credential_owner,notnull" json:"credential_owner"`
	ResourceID         *int64     `bun:"resource_id" json:"resource_id,omitempty"`
	DeletedAt          *time.Time `bun:"deleted_at" json:"deleted_at,omitempty"`
	CleanupClaimedAt   *time.Time `bun:"cleanup_claimed_at" json:"cleanup_claimed_at,omitempty"`
	times
}

type AgentSubstrateActorStore interface {
	Create(ctx context.Context, actor *AgentSubstrateActor) error
	// CreatePending records a pending actor create intent (ActorUID == "",
	// keyed by CreateID) before calling Runner so crashes can be reconciled.
	CreatePending(ctx context.Context, actor *AgentSubstrateActor) error
	// FinalizePending transitions a pending actor row to a live recorded actor
	// once Runner returns the created UID and atespace. It fails when cleanup
	// has claimed the row.
	FinalizePending(ctx context.Context, id int64, atespace, actorUID string) error
	// BeginPendingCreateAttempt marks a new Runner attempt on a pending row so
	// cleanup waits for its grace period. It fails when the row was claimed for
	// cleanup, finalized or deleted.
	BeginPendingCreateAttempt(ctx context.Context, id int64) error
	// ListPendingCreatesBefore returns unfinalized pending creates whose last
	// attempt started at or before before for abandoned-create reconciliation.
	ListPendingCreatesBefore(ctx context.Context, before time.Time, limit int) ([]AgentSubstrateActor, error)
	// ClaimPendingCleanup atomically claims a stale pending create for cleanup,
	// fencing retries and finalization until the claim is released or expires.
	ClaimPendingCleanup(ctx context.Context, id int64, before time.Time) (bool, error)
	// ReleasePendingCleanupClaim releases a cleanup claim after a failed
	// attempt so a later sweep can retry it.
	ReleasePendingCleanupClaim(ctx context.Context, id int64) error
	FindLiveByName(ctx context.Context, actorName string) (*AgentSubstrateActor, error)
	FindLiveByAtespaceAndName(ctx context.Context, atespace, actorName string) (*AgentSubstrateActor, error)
	FindByUID(ctx context.Context, actorUID string) (*AgentSubstrateActor, error)
	FindByRequestKey(ctx context.Context, owner, caller, hash string) (*AgentSubstrateActor, error)
	UpdateTemplate(ctx context.Context, id int64, templateRef string, resourceID *int64) error
	UpdateCredentialOwner(ctx context.Context, id int64, credentialOwner string) error
	MarkDeleted(ctx context.Context, id int64) error
	ListLive(ctx context.Context, clusterID string) ([]AgentSubstrateActor, error)
	ListLiveByOwner(ctx context.Context, owner string) ([]AgentSubstrateActor, error)
}

type agentSubstrateActorStoreImpl struct {
	db *DB
}

func NewAgentSubstrateActorStore() AgentSubstrateActorStore {
	return &agentSubstrateActorStoreImpl{db: defaultDB}
}

func NewAgentSubstrateActorStoreWithDB(db *DB) AgentSubstrateActorStore {
	return &agentSubstrateActorStoreImpl{db: db}
}

func (s *agentSubstrateActorStoreImpl) Create(ctx context.Context, actor *AgentSubstrateActor) error {
	if actor == nil || actor.ClusterID == "" || actor.ActorName == "" || actor.ActorUID == "" || actor.Owner == "" {
		return errors.New("agent substrate actor requires cluster, name, uid and owner")
	}
	if _, err := s.db.Core.NewInsert().Model(actor).Returning("*").Exec(ctx); err != nil {
		return fmt.Errorf("create agent substrate actor %s: %w", actor.ActorName, err)
	}
	return nil
}

func (s *agentSubstrateActorStoreImpl) CreatePending(ctx context.Context, actor *AgentSubstrateActor) error {
	if actor == nil || actor.ClusterID == "" || actor.ActorName == "" || actor.CreateID == "" || actor.Owner == "" {
		return errors.New("pending agent substrate actor requires cluster, name, create_id and owner")
	}
	if actor.ActorUID != "" {
		return errors.New("pending agent substrate actor must not have an actor_uid")
	}
	if _, err := s.db.Core.NewInsert().Model(actor).Returning("*").Exec(ctx); err != nil {
		return fmt.Errorf("create pending agent substrate actor %s: %w", actor.ActorName, err)
	}
	return nil
}

func (s *agentSubstrateActorStoreImpl) FinalizePending(ctx context.Context, id int64, atespace, actorUID string) error {
	if id <= 0 || actorUID == "" {
		return errors.New("finalize pending agent substrate actor requires positive id and actor_uid")
	}
	result, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("atespace = ?", atespace).
		Set("actor_uid = ?", actorUID).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("actor_uid = ''").
		Where("deleted_at IS NULL").
		Where("cleanup_claimed_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("finalize pending agent substrate actor %d: %w", id, err)
	}
	return requireSubstrateActorRow(result, id)
}

func (s *agentSubstrateActorStoreImpl) BeginPendingCreateAttempt(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("begin pending agent substrate actor attempt requires positive id")
	}
	result, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("actor_uid = ''").
		Where("deleted_at IS NULL").
		Where("cleanup_claimed_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("begin pending agent substrate actor %d attempt: %w", id, err)
	}
	return requireSubstrateActorRow(result, id)
}

func (s *agentSubstrateActorStoreImpl) ListPendingCreatesBefore(ctx context.Context, before time.Time, limit int) ([]AgentSubstrateActor, error) {
	if limit <= 0 {
		return []AgentSubstrateActor{}, nil
	}
	actors := make([]AgentSubstrateActor, 0)
	err := s.db.Core.NewSelect().Model(&actors).
		Where("actor_uid = ''").
		Where("deleted_at IS NULL").
		Where("create_id <> ''").
		Where("updated_at <= ?", before).
		OrderExpr("id ASC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending agent substrate actor creates: %w", err)
	}
	return actors, nil
}

func (s *agentSubstrateActorStoreImpl) ClaimPendingCleanup(ctx context.Context, id int64, before time.Time) (bool, error) {
	if id <= 0 {
		return false, errors.New("claim pending agent substrate actor cleanup requires positive id")
	}
	result, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("cleanup_claimed_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("actor_uid = ''").
		Where("deleted_at IS NULL").
		Where("updated_at <= ?", before).
		Where("cleanup_claimed_at IS NULL OR cleanup_claimed_at <= ?", before).
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("claim pending agent substrate actor %d cleanup: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (s *agentSubstrateActorStoreImpl) ReleasePendingCleanupClaim(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("release pending agent substrate actor cleanup claim requires positive id")
	}
	_, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("cleanup_claimed_at = NULL").
		Where("id = ?", id).
		Where("actor_uid = ''").
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("release pending agent substrate actor %d cleanup claim: %w", id, err)
	}
	return nil
}

// FindLiveByName returns sql.ErrNoRows when no undeleted row holds the name.
func (s *agentSubstrateActorStoreImpl) FindLiveByName(ctx context.Context, actorName string) (*AgentSubstrateActor, error) {
	var actor AgentSubstrateActor
	err := s.db.Core.NewSelect().Model(&actor).
		Where("actor_name = ?", actorName).
		Where("deleted_at IS NULL").
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &actor, nil
}

// FindLiveByAtespaceAndName returns the live row for actorName in atespace.
// Legacy rows backfilled before atespace was recorded carry atespace == ” and
// remain matchable when no row explicitly matches atespace; rows with a
// different non-empty atespace never match.
func (s *agentSubstrateActorStoreImpl) FindLiveByAtespaceAndName(ctx context.Context, atespace, actorName string) (*AgentSubstrateActor, error) {
	if actorName == "" {
		return nil, sql.ErrNoRows
	}
	var actor AgentSubstrateActor
	q := s.db.Core.NewSelect().Model(&actor).
		Where("actor_name = ?", actorName).
		Where("deleted_at IS NULL")
	if atespace != "" {
		q = q.Where("(atespace = ? OR atespace = '')", atespace).
			OrderExpr("(atespace = ?) DESC", atespace)
	}
	if err := q.Limit(1).Scan(ctx); err != nil {
		return nil, err
	}
	if actor.CredentialOwner == "" {
		resolved, err := s.resolveAllocationPublisherCredentialOwner(ctx, &actor)
		if err != nil {
			return nil, err
		}
		if resolved != "" {
			actor.CredentialOwner = resolved
			// Best-effort lazy repair for rows inserted by pre-upgrade writers
			// after the column migration already ran.
			_, _ = s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
				Set("credential_owner = ?", resolved).
				Set("updated_at = CURRENT_TIMESTAMP").
				Where("id = ?", actor.ID).
				Where("deleted_at IS NULL").
				Where("credential_owner = ''").
				Exec(ctx)
		}
	}
	return &actor, nil
}

func (s *agentSubstrateActorStoreImpl) resolveAllocationPublisherCredentialOwner(ctx context.Context, actor *AgentSubstrateActor) (string, error) {
	var publisherUUID string
	err := s.db.Core.NewSelect().
		ColumnExpr("li.user_uuid").
		TableExpr("agent_allocations AS alloc").
		Join("JOIN agent_instances AS li ON li.id = alloc.logical_instance_id").
		Where("(alloc.runtime_ref = ? OR (alloc.resource_key = ? AND alloc.resource_released_at IS NULL))", actor.ActorUID, actor.ActorName).
		Where("COALESCE(li.metadata->>'credential_mode', '') <> 'user'").
		Where("COALESCE(li.user_uuid, '') <> ''").
		OrderExpr("(alloc.runtime_ref = ?) DESC", actor.ActorUID).
		Limit(1).
		Scan(ctx, &publisherUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve publisher credential owner for actor %s: %w", actor.ActorName, err)
	}
	return publisherUUID, nil
}

// FindByUID returns the row for the uid, deleted or not; callers check DeletedAt.
// It returns sql.ErrNoRows when the uid was never recorded.
func (s *agentSubstrateActorStoreImpl) FindByUID(ctx context.Context, actorUID string) (*AgentSubstrateActor, error) {
	if actorUID == "" {
		return nil, sql.ErrNoRows
	}
	var actor AgentSubstrateActor
	err := s.db.Core.NewSelect().Model(&actor).
		Where("actor_uid = ?", actorUID).
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &actor, nil
}

func (s *agentSubstrateActorStoreImpl) UpdateTemplate(ctx context.Context, id int64, templateRef string, resourceID *int64) error {
	result, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("template_ref = ?", templateRef).
		Set("resource_id = ?", resourceID).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("update agent substrate actor %d template: %w", id, err)
	}
	return requireSubstrateActorRow(result, id)
}

func (s *agentSubstrateActorStoreImpl) UpdateCredentialOwner(ctx context.Context, id int64, credentialOwner string) error {
	result, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("credential_owner = ?", credentialOwner).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("update agent substrate actor %d credential owner: %w", id, err)
	}
	return requireSubstrateActorRow(result, id)
}

// MarkDeleted is idempotent: a row that is already deleted keeps its first deleted_at.
func (s *agentSubstrateActorStoreImpl) MarkDeleted(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("deleted_at = CURRENT_TIMESTAMP").
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("deleted_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("mark agent substrate actor %d deleted: %w", id, err)
	}
	return nil
}

func (s *agentSubstrateActorStoreImpl) ListLive(ctx context.Context, clusterID string) ([]AgentSubstrateActor, error) {
	var actors []AgentSubstrateActor
	err := s.db.Core.NewSelect().Model(&actors).
		Where("cluster_id = ?", clusterID).
		Where("actor_uid <> ''").
		Where("deleted_at IS NULL").
		OrderExpr("id ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list live agent substrate actors in cluster %s: %w", clusterID, err)
	}
	return actors, nil
}

func (s *agentSubstrateActorStoreImpl) ListLiveByOwner(ctx context.Context, owner string) ([]AgentSubstrateActor, error) {
	var actors []AgentSubstrateActor
	err := s.db.Core.NewSelect().Model(&actors).
		Where("owner = ?", owner).
		Where("actor_uid <> ''").
		Where("deleted_at IS NULL").
		OrderExpr("id ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list live agent substrate actors of owner: %w", err)
	}
	return actors, nil
}

func requireSubstrateActorRow(result sql.Result, id int64) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("agent substrate actor %d: %w", id, sql.ErrNoRows)
	}
	return nil
}

// ActorRef returns the reference the runner calls are fenced with.
func (a *AgentSubstrateActor) ActorRef() commontypes.AgentSubstrateActorRef {
	return commontypes.AgentSubstrateActorRef{
		ClusterID: a.ClusterID, ActorName: a.ActorName, UID: a.ActorUID,
		TemplateRef: a.TemplateRef, CreateID: a.CreateID,
	}
}

// FindByRequestKey includes pending and retired attempts. Deletion never frees a key.
func (s *agentSubstrateActorStoreImpl) FindByRequestKey(ctx context.Context, owner, caller, hash string) (*AgentSubstrateActor, error) {
	if owner == "" || caller == "" || hash == "" {
		return nil, sql.ErrNoRows
	}
	var row AgentSubstrateActor
	err := s.db.Core.NewSelect().Model(&row).Where("owner = ?", owner).Where("caller_service = ?", caller).Where("request_key_hash = ?", hash).Limit(1).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &row, nil
}
