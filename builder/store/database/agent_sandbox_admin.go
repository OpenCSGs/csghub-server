package database

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// AgentSandboxAdminStore serves the admin sandbox panel. It stays separate
// from the agent runtime stores: the panel needs global, cross-user reads
// (all live and recently deleted actors, batch user/resource lookups), while
// the runtime paths stay owner-scoped.
type AgentSandboxAdminStore interface {
	ListLiveActors(ctx context.Context) ([]AgentSubstrateActor, error)
	ListDeletedActorsSince(ctx context.Context, since time.Time) ([]AgentSubstrateActor, error)
	FindLiveActorByID(ctx context.Context, id int64) (*AgentSubstrateActor, error)
	ListActiveAllocationsByRuntimeRefs(ctx context.Context, refs []string) ([]AgentAllocation, error)
	ListActiveAllocationsByResourceKeys(ctx context.Context, keys []string) ([]AgentAllocation, error)
	// ListInstancesByContentIDs includes soft-deleted rows: a deleted instance
	// whose actor is still running is exactly what the panel reports as
	// pending cleanup.
	ListInstancesByContentIDs(ctx context.Context, contentIDs []string) ([]AgentInstance, error)
	ListInstancesByIDs(ctx context.Context, ids []int64) ([]AgentInstance, error)
	ListUsersByUUIDs(ctx context.Context, uuids []string) ([]User, error)
	ListSpaceResourcesByIDs(ctx context.Context, ids []int64) ([]SpaceResource, error)
	// MarkDeleted retires a recorded actor row after the runner deleted it.
	MarkDeleted(ctx context.Context, id int64) error
}

type agentSandboxAdminStoreImpl struct {
	db *DB
}

// NewAgentSandboxAdminStore returns the admin sandbox read store.
func NewAgentSandboxAdminStore() AgentSandboxAdminStore {
	return &agentSandboxAdminStoreImpl{db: defaultDB}
}

func NewAgentSandboxAdminStoreWithDB(db *DB) AgentSandboxAdminStore {
	return &agentSandboxAdminStoreImpl{db: db}
}

func (s *agentSandboxAdminStoreImpl) ListLiveActors(ctx context.Context) ([]AgentSubstrateActor, error) {
	rows := make([]AgentSubstrateActor, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Where("actor_uid <> ''").
		Where("deleted_at IS NULL").
		OrderExpr("created_at DESC, id DESC").
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListDeletedActorsSince(ctx context.Context, since time.Time) ([]AgentSubstrateActor, error) {
	rows := make([]AgentSubstrateActor, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Where("deleted_at IS NOT NULL").
		Where("deleted_at >= ?", since).
		OrderExpr("deleted_at DESC").
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) FindLiveActorByID(ctx context.Context, id int64) (*AgentSubstrateActor, error) {
	row := new(AgentSubstrateActor)
	err := s.db.Core.NewSelect().Model(row).
		Where("id = ?", id).
		Where("actor_uid <> ''").
		Where("deleted_at IS NULL").
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (s *agentSandboxAdminStoreImpl) ListActiveAllocationsByRuntimeRefs(ctx context.Context, refs []string) ([]AgentAllocation, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	rows := make([]AgentAllocation, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Where("runtime_ref IN (?)", bun.In(refs)).
		Where("binding_ended_at IS NULL").
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListActiveAllocationsByResourceKeys(ctx context.Context, keys []string) ([]AgentAllocation, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows := make([]AgentAllocation, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Where("resource_key IN (?)", bun.In(keys)).
		Where("binding_ended_at IS NULL").
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListInstancesByContentIDs(ctx context.Context, contentIDs []string) ([]AgentInstance, error) {
	if len(contentIDs) == 0 {
		return nil, nil
	}
	rows := make([]AgentInstance, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		WhereAllWithDeleted().
		Where("content_id IN (?)", bun.In(contentIDs)).
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListInstancesByIDs(ctx context.Context, ids []int64) ([]AgentInstance, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows := make([]AgentInstance, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		WhereAllWithDeleted().
		Where("id IN (?)", bun.In(ids)).
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListUsersByUUIDs(ctx context.Context, uuids []string) ([]User, error) {
	if len(uuids) == 0 {
		return nil, nil
	}
	rows := make([]User, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Column("id", "uuid", "username", "name").
		Where("uuid IN (?)", bun.In(uuids)).
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) ListSpaceResourcesByIDs(ctx context.Context, ids []int64) ([]SpaceResource, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows := make([]SpaceResource, 0)
	err := s.db.Core.NewSelect().Model(&rows).
		Where("id IN (?)", bun.In(ids)).
		Scan(ctx)
	return rows, err
}

func (s *agentSandboxAdminStoreImpl) MarkDeleted(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewUpdate().Model((*AgentSubstrateActor)(nil)).
		Set("deleted_at = CURRENT_TIMESTAMP").
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("id = ?", id).
		Where("deleted_at IS NULL").
		Exec(ctx)
	return err
}
