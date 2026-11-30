package database

import (
	"context"
	"fmt"
	"time"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type LicenseStore interface {
	List(ctx context.Context, req types.QueryLicenseReq) ([]License, int, error)
	Create(ctx context.Context, input License) error
	GetByID(ctx context.Context, id int64) (*License, error)
	Update(ctx context.Context, input License) error
	GetLatestActive(ctx context.Context) (*License, error)
	GetNextUpcoming(ctx context.Context) (*License, error)
	GetLatestActivePlatform(ctx context.Context) (*License, error)
	GetNextUpcomingPlatform(ctx context.Context) (*License, error)
	Delete(ctx context.Context, input License) error
}

type licenseStoreImpl struct {
	db *DB
}

type License struct {
	ID         int64     `bun:",pk,autoincrement" json:"id"`
	Key        string    `bun:",notnull" json:"key"`
	Company    string    `bun:",notnull" json:"company"`
	Email      string    `bun:",notnull" json:"email"`
	Product    string    `bun:",notnull" json:"product"`
	Edition    string    `bun:",notnull" json:"edition"`
	Version    string    `bun:",nullzero" json:"version"`
	Status     string    `bun:",nullzero" json:"status"`
	MaxUser    int       `bun:",notnull" json:"max_user"`
	StartTime  time.Time `bun:",notnull" json:"start_time"`
	ExpireTime time.Time `bun:",notnull" json:"expire_time"`
	Extra      string    `bun:",nullzero" json:"extra"`
	Remark     string    `bun:",nullzero" json:"remark"`
	UserUUID   string    `bun:",notnull" json:"user_uuid"`
	Issuer     string    `bun:",nullzero" json:"issuer"`
	DeletedAt  time.Time `bun:",soft_delete,nullzero" json:"-"`
	times
}

func NewLicenseStore() LicenseStore {
	return &licenseStoreImpl{db: defaultDB}
}

func NewLicenseStoreWithDB(db *DB) LicenseStore {
	return &licenseStoreImpl{db: db}
}

func (s *licenseStoreImpl) List(ctx context.Context, req types.QueryLicenseReq) ([]License, int, error) {
	var licenses []License
	query := s.db.Operator.Core.NewSelect().Model(&licenses)

	if req.Product != "" {
		query = query.Where("product = ?", req.Product)
	}

	if req.Edition != "" {
		query = query.Where("edition  = ?", req.Edition)
	}

	if req.Search != "" {
		// Issue #2495: remark is not shown in the admin license list, so
		// matching it (e.g. "pp" matching "approve" in a remark) is confusing.
		// Narrow search to the visible columns company and email only.
		query = query.Where("company LIKE ? OR email LIKE ?",
			fmt.Sprintf("%%%s%%", req.Search),
			fmt.Sprintf("%%%s%%", req.Search))
	}

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("count license with error: %w", err)
	}

	query = query.Order("id DESC").Limit(req.Per).Offset((req.Page - 1) * req.Per)

	err = query.Scan(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("select license with error: %w", err)
	}

	return licenses, total, nil
}

// Create implements LicenseStoreInterface.
func (s *licenseStoreImpl) Create(ctx context.Context, input License) error {
	_, err := s.db.Operator.Core.NewInsert().Model(&input).Exec(ctx)
	if err != nil {
		// Keep the duplicate-key signal identifiable so callers can answer with
		// a conflict instead of leaking the raw database error.
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

// GetByID implements LicenseStoreInterface.
func (s *licenseStoreImpl) GetByID(ctx context.Context, id int64) (*License, error) {
	var license License
	err := s.db.Operator.Core.NewSelect().Model(&license).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select license by id %d with error: %w", id, err)
	}
	return &license, nil
}

func (s *licenseStoreImpl) Update(ctx context.Context, input License) error {
	_, err := s.db.Core.NewUpdate().Model(&input).WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("update license with error: %w", err)
	}
	return nil
}

func (s *licenseStoreImpl) Delete(ctx context.Context, input License) error {
	res, err := s.db.Operator.Core.NewDelete().Model(&input).WherePK().Exec(ctx)
	if err := assertAffectedOneRow(res, err); err != nil {
		return fmt.Errorf("delete license failed,error:%w", err)
	}
	return nil
}

func (s *licenseStoreImpl) GetLatestActive(ctx context.Context) (*License, error) {
	return s.getLatestActive(ctx, false)
}

// GetLatestActivePlatform excludes customer product licenses from platform authorization.
func (s *licenseStoreImpl) GetLatestActivePlatform(ctx context.Context) (*License, error) {
	return s.getLatestActive(ctx, true)
}

func (s *licenseStoreImpl) getLatestActive(ctx context.Context, platformOnly bool) (*License, error) {
	var license License
	query := s.db.Operator.Core.NewSelect().Model(&license).
		Where("start_time <= NOW() AND expire_time >= NOW()").
		Order("id DESC").
		Limit(1)
	if platformOnly {
		query = query.Where("product = ?", types.LicenseProductCSGHub)
	}
	err := query.Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select latest active license with error: %w", err)
	}
	return &license, nil
}

func (s *licenseStoreImpl) GetNextUpcoming(ctx context.Context) (*License, error) {
	return s.getNextUpcoming(ctx, false)
}

func (s *licenseStoreImpl) GetNextUpcomingPlatform(ctx context.Context) (*License, error) {
	return s.getNextUpcoming(ctx, true)
}

func (s *licenseStoreImpl) getNextUpcoming(ctx context.Context, platformOnly bool) (*License, error) {
	var license License
	query := s.db.Operator.Core.NewSelect().Model(&license).
		Where("start_time > NOW() AND expire_time >= NOW()").
		Order("start_time ASC", "id DESC").
		Limit(1)
	if platformOnly {
		query = query.Where("product = ?", types.LicenseProductCSGHub)
	}
	err := query.Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select next upcoming license with error: %w", err)
	}
	return &license, nil
}
