package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type AccountSubscriptionUsageStore interface {
	GetByBillID(ctx context.Context, billID int64, userUUID string, skuType types.SKUType) ([]AccountSubscriptionUsage, error)
	GetByBillMonth(ctx context.Context, billMonth string, userUUID string, skuType types.SKUType) ([]AccountSubscriptionUsage, error)
	Create(ctx context.Context, input *AccountSubscriptionUsage) (*AccountSubscriptionUsage, error)
}

type accountSubscriptionUsageStoreImpl struct {
	db *DB
}

func NewAccountSubscriptionUsageStore() AccountSubscriptionUsageStore {
	return &accountSubscriptionUsageStoreImpl{
		db: defaultDB,
	}
}

func NewAccountSubscriptionUsageWithDB(db *DB) AccountSubscriptionUsageStore {
	return &accountSubscriptionUsageStoreImpl{
		db: db,
	}
}

type AccountSubscriptionUsage struct {
	ID           int64                 `bun:",pk,autoincrement" json:"id"`
	UserUUID     string                `bun:",notnull" json:"user_uuid"`
	ResourceID   string                `bun:",notnull" json:"resource_id"`
	ResourceName string                `bun:",notnull" json:"resource_name"`
	CustomerID   string                `bun:",notnull" json:"customer_id"`
	Used         float64               `bun:",notnull" json:"used"`        // consumed amount, historical meaning
	Quota        float64               `bun:",notnull" json:"quota"`       // quota granted by the subscription
	Savings      float64               `bun:",notnull" json:"savings"`     // amount the subscription price discount granted
	BillID       int64                 `bun:",nullzero" json:"bill_id"`    // for pro or team ver
	BillMonth    string                `bun:",nullzero" json:"bill_month"` // historical YYYY-MM key; new writes use bill_id
	ValueType    types.ChargeValueType `bun:",notnull" json:"value_type"`
	SkuType      types.SKUType         `bun:",notnull" json:"sku_type"`
	times
}

func (a *accountSubscriptionUsageStoreImpl) Create(ctx context.Context, input *AccountSubscriptionUsage) (*AccountSubscriptionUsage, error) {
	res, err := a.db.Core.NewInsert().Model(input).Exec(ctx, input)
	if err := assertAffectedOneRow(res, err); err != nil {
		return nil, fmt.Errorf("failed to insert subscription usage, error: %w", err)
	}
	return input, nil
}

func (a *accountSubscriptionUsageStoreImpl) GetByBillID(ctx context.Context, billID int64, userUUID string, skuType types.SKUType) ([]AccountSubscriptionUsage, error) {
	var usages []AccountSubscriptionUsage
	err := a.db.Operator.Core.NewSelect().Model(&usages).
		Where("bill_id = ? AND user_uuid = ? AND sku_type = ?", billID, userUUID, skuType).
		Scan(ctx, &usages)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return usages, nil
}

func (a *accountSubscriptionUsageStoreImpl) GetByBillMonth(ctx context.Context, billMonth string, userUUID string, skuType types.SKUType) ([]AccountSubscriptionUsage, error) {
	var usages []AccountSubscriptionUsage
	err := a.db.Operator.Core.NewSelect().Model(&usages).
		Where("bill_month = ? AND user_uuid = ? AND sku_type = ?", billMonth, userUUID, skuType).
		Scan(ctx, &usages)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return usages, nil
}

// UpdateSubscriptionUsage accumulates one charge on the usage row of its
// subscription bill. Used keeps its historical meaning, the amount the charge
// consumed, while Savings accumulates the amount the subscription price
// discount granted; the two are recorded apart so savings are never reported
// as consumed quota. A subscription bill identifies the subscription period
// that granted the benefit, so usage is always keyed by bill id; the monthly
// (free-version) write path no longer exists.
func UpdateSubscriptionUsage(ctx context.Context, tx bun.Tx, input AccountStatement, skuType types.SKUType, savings float64) error {
	var usage AccountSubscriptionUsage

	// A CSGHub subscription consumes the fee the user actually paid; other
	// products (legacy starship rows) consumed the regular price.
	consumed := input.RegularValue
	if skuType == types.SKUCSGHub {
		consumed = input.Value
	}

	usageErr := tx.NewSelect().Model(&usage).
		Where("bill_id = ?", input.SubBillID).
		Where("user_uuid = ?", input.UserUUID).
		Where("resource_id = ?", input.ResourceID).
		Where("resource_name = ?", input.ResourceName).
		Where("customer_id = ?", input.CustomerID).
		Where("sku_type = ?", skuType).
		Where("value_type = ?", input.ValueType).
		Scan(ctx, &usage)

	if usageErr != nil && !errors.Is(usageErr, sql.ErrNoRows) {
		return errorx.HandleDBError(usageErr, errorx.Ctx().Set("query_sub_usage_user_uuid", input.UserUUID))
	}

	if usageErr == nil {
		usage.Used += consumed
		usage.Savings += savings
		usage.ValueType = input.ValueType
		// Only this automatic consumption write is suppressed; manual corrections
		// to the same table still produce audit events.
		res, err := tx.NewUpdate().Model(&usage).WherePK().Exec(WithAuditSuppressed(ctx))
		err = assertAffectedOneRow(res, err)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("update_sub_usage_user_uuid", input.UserUUID))
		}
		return nil
	}

	usage = AccountSubscriptionUsage{
		UserUUID:     input.UserUUID,
		ResourceID:   input.ResourceID,
		ResourceName: input.ResourceName,
		CustomerID:   input.CustomerID,
		Used:         consumed,
		Quota:        input.Quota,
		Savings:      savings,
		BillID:       input.SubBillID,
		ValueType:    input.ValueType,
		SkuType:      skuType,
	}
	res, err := tx.NewInsert().Model(&usage).Exec(ctx)
	if err := assertAffectedOneRow(res, err); err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("insert_sub_usage_user_uuid", input.UserUUID))
	}
	return nil
}
