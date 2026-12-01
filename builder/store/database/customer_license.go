package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"opencsg.com/csghub-server/common/types"
)

// ErrAmbiguousCustomerLicense reports more than one active license row for the
// same key. Migration 20261104082332 skipped duplicates it found, so historical
// databases can still contain them; callers must refuse to pick one arbitrarily
// because ownership (user_uuid, license id) would be a guess.
var ErrAmbiguousCustomerLicense = errors.New("multiple active customer licenses share the same key")

type CustomerLicenseStore interface {
	GetCurrentForUser(ctx context.Context, userUUID, product string, now, graceStart time.Time) (*types.LicenseDownloadData, error)
	GetLatestForUser(ctx context.Context, userUUID, product string, now, graceStart time.Time) (*types.CustomerLicenseInfo, error)
	GetByKey(ctx context.Context, key string) (*types.CustomerLicenseInfo, error)
}

// usableLicenseOrderExpr sorts usable licenses first: started and inside the
// grace period, then the latest expiry, then the newest row. The two
// placeholders are `now` and the start of the grace period.
const usableLicenseOrderExpr = "(start_time <= ? AND expire_time > ?) DESC, expire_time DESC, id DESC"

type customerLicenseStore struct{ db *DB }

func NewCustomerLicenseStore() CustomerLicenseStore {
	return NewCustomerLicenseStoreWithDB(defaultDB)
}

func NewCustomerLicenseStoreWithDB(db *DB) CustomerLicenseStore {
	return &customerLicenseStore{db: db}
}

// GetCurrentForUser returns the most useful license for a user: a currently
// usable one first (started and not past the grace period), then the latest by
// expiry. Licenses that start in the future are returned when nothing is
// usable yet so they can be downloaded ahead of time.
func (s *customerLicenseStore) GetCurrentForUser(ctx context.Context, userUUID, product string, now, graceStart time.Time) (*types.LicenseDownloadData, error) {
	var license License
	err := s.db.Core.NewSelect().Model(&license).
		Where("user_uuid = ?", userUUID).Where("product = ?", product).
		Where("expire_time > ?", graceStart).
		OrderExpr(usableLicenseOrderExpr, now, graceStart).
		Limit(1).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &types.LicenseDownloadData{
		ID: license.ID, Key: license.Key, UserUUID: license.UserUUID,
		DataBody: types.DataBody{
			Company: license.Company, Email: license.Email, Product: license.Product, Edition: license.Edition,
			Version: license.Version, MaxUser: license.MaxUser, StartTime: license.StartTime, ExpireTime: license.ExpireTime, Extra: license.Extra,
		},
	}, nil
}

// GetLatestForUser returns the most useful license row for a user and product:
// a usable one first (started and inside the grace period), then the latest by
// expiry. It applies no time filter, so callers can report not_started and
// expired states.
func (s *customerLicenseStore) GetLatestForUser(ctx context.Context, userUUID, product string, now, graceStart time.Time) (*types.CustomerLicenseInfo, error) {
	var license License
	err := s.db.Core.NewSelect().Model(&license).
		Where("user_uuid = ?", userUUID).Where("product = ?", product).
		OrderExpr(usableLicenseOrderExpr, now, graceStart).
		Limit(1).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return newCustomerLicenseInfo(license), nil
}

// GetByKey looks up a license by its key. It fails with
// ErrAmbiguousCustomerLicense when more than one active row shares the key, so
// callers never attach a device activation to an arbitrarily chosen owner.
func (s *customerLicenseStore) GetByKey(ctx context.Context, key string) (*types.CustomerLicenseInfo, error) {
	var licenses []License
	err := s.db.Core.NewSelect().Model(&licenses).
		Where("key = ?", key).
		Order("id DESC").Limit(2).Scan(ctx)
	if err != nil {
		return nil, err
	}
	switch len(licenses) {
	case 0:
		return nil, sql.ErrNoRows
	case 1:
		return newCustomerLicenseInfo(licenses[0]), nil
	default:
		return nil, ErrAmbiguousCustomerLicense
	}
}

func newCustomerLicenseInfo(license License) *types.CustomerLicenseInfo {
	return &types.CustomerLicenseInfo{
		ID: license.ID, Key: license.Key, UserUUID: license.UserUUID, Product: license.Product,
		Edition: license.Edition, StartTime: license.StartTime, ExpireTime: license.ExpireTime, Issuer: license.Issuer,
	}
}
