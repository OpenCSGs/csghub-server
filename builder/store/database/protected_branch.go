package database

import (
	"context"
	"fmt"
	"time"

	"opencsg.com/csghub-server/common/errorx"
)

// ProtectedBranch is one branch pattern whose direct updates are restricted.
type ProtectedBranch struct {
	ID             int64  `bun:",pk,autoincrement" json:"id"`
	RepositoryID   int64  `bun:",notnull,unique:idx_protected_branch_repo_pattern" json:"repository_id"`
	Pattern        string `bun:",notnull,unique:idx_protected_branch_repo_pattern" json:"pattern"`
	AllowOwnerPush bool   `bun:",notnull,default:false" json:"allow_owner_push"`
	times
}

type ProtectedBranchStore interface {
	Create(ctx context.Context, branch ProtectedBranch) (*ProtectedBranch, error)
	Update(ctx context.Context, branch ProtectedBranch) (*ProtectedBranch, error)
	Delete(ctx context.Context, id int64) error
	FindByID(ctx context.Context, id int64) (*ProtectedBranch, error)
	ListByRepoID(ctx context.Context, repoID int64) ([]ProtectedBranch, error)
	FindByRepoIDAndPattern(ctx context.Context, repoID int64, pattern string) (*ProtectedBranch, error)
}

type protectedBranchStoreImpl struct {
	db *DB
}

func NewProtectedBranchStore() ProtectedBranchStore {
	return &protectedBranchStoreImpl{db: defaultDB}
}

func NewProtectedBranchStoreWithDB(db *DB) ProtectedBranchStore {
	return &protectedBranchStoreImpl{db: db}
}

func (s *protectedBranchStoreImpl) Create(ctx context.Context, branch ProtectedBranch) (*ProtectedBranch, error) {
	now := time.Now()
	branch.CreatedAt = now
	branch.UpdatedAt = now
	_, err := s.db.Core.NewInsert().Model(&branch).Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &branch, nil
}

func (s *protectedBranchStoreImpl) Update(ctx context.Context, branch ProtectedBranch) (*ProtectedBranch, error) {
	_, err := s.db.Core.NewUpdate().Model(&branch).WherePK().Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &branch, nil
}

func (s *protectedBranchStoreImpl) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewDelete().Model((*ProtectedBranch)(nil)).Where("id = ?", id).Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *protectedBranchStoreImpl) FindByID(ctx context.Context, id int64) (*ProtectedBranch, error) {
	var branch ProtectedBranch
	err := s.db.Core.NewSelect().Model(&branch).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &branch, nil
}

func (s *protectedBranchStoreImpl) ListByRepoID(ctx context.Context, repoID int64) ([]ProtectedBranch, error) {
	var branches []ProtectedBranch
	err := s.db.Core.NewSelect().Model(&branches).
		Where("repository_id = ?", repoID).Order("id ASC").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list protected branches: %w", err)
	}
	return branches, nil
}

func (s *protectedBranchStoreImpl) FindByRepoIDAndPattern(ctx context.Context, repoID int64, pattern string) (*ProtectedBranch, error) {
	var branch ProtectedBranch
	err := s.db.Core.NewSelect().Model(&branch).
		Where("repository_id = ?", repoID).Where("pattern = ?", pattern).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &branch, nil
}
