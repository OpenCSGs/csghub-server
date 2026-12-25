package database

import (
	"context"
	"time"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type AccountSubscriptionBillStore interface {
	GetByID(ctx context.Context, id int64) (*AccountSubscriptionBill, error)
	// GetPaidByUserAt returns the paid bill whose period covers at. It resolves
	// the period a usage event belongs to, which the subscription row cannot do
	// because it only keeps the latest period.
	GetPaidByUserAt(ctx context.Context, userUUID string, skuType types.SKUType, at time.Time) (*AccountSubscriptionBill, error)
	List(ctx context.Context, req *types.SubscriptionBillListReq) (*SubBillListResult, error)
}

type SubBillListResult struct {
	Data            []AccountSubscriptionBill `json:"data"`
	Total           int                       `json:"total"`
	PaidTotalAmount float64                   `json:"paid_total_amount"`
}

type accountSubscriptionBillStoreImpl struct {
	db *DB
}

func NewAccountSubscriptionBillStore() AccountSubscriptionBillStore {
	return &accountSubscriptionBillStoreImpl{
		db: defaultDB,
	}
}

func NewAccountSubscriptionBillWithDB(db *DB) AccountSubscriptionBillStore {
	return &accountSubscriptionBillStoreImpl{
		db: db,
	}
}

type AccountSubscriptionBill struct {
	ID          int64                `bun:",pk,autoincrement" json:"id"`
	SubID       int64                `bun:",notnull" json:"sub_id"`
	EventUUID   string               `bun:",notnull,unique" json:"event_uuid"`
	UserUUID    string               `bun:",notnull" json:"user_uuid"`
	AmountPaid  float64              `bun:",notnull" json:"amount_paid"`
	Status      types.BillingStatus  `bun:",notnull" json:"status"`
	Reason      types.BillingReasion `bun:",notnull" json:"reason"`
	PeriodStart time.Time            `bun:",notnull" json:"period_start"`
	PeriodEnd   time.Time            `bun:",notnull" json:"period_end"`
	PriceID     int64                `bun:",notnull" json:"price_id"`
	ResourceID  string               `bun:",notnull" json:"resource_id"`
	Explain     string               `bun:",nullzero" json:"explain"`
	SkuType     types.SKUType        `bun:",notnull" json:"sku_type"`
	Discount    float64              `bun:",nullzero" json:"discount"`
	times
}

func (s *accountSubscriptionBillStoreImpl) GetByID(ctx context.Context, id int64) (*AccountSubscriptionBill, error) {
	var bill AccountSubscriptionBill
	if err := s.db.Operator.Core.NewSelect().Model(&bill).Where("id = ?", id).Scan(ctx); err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &bill, nil
}

// GetPaidByUserAt selects the effective paid bill of the period that covers at.
// Bills are append-only per period, so an event delayed across a renewal still
// finds the period it happened in instead of the subscription's latest bill.
// The lookup spans every subscription of the user, so it also finds a period
// that belongs to a subscription that was later canceled and replaced.
// Scheduled downgrade bills are marked paid but do not take effect until the
// next renewal, so they must not shadow the current bill. An upgrade only
// takes effect immediately when it charged a positive fee gap; its creation
// time separates pre-upgrade usage from usage after activation. Other
// zero-fee plan changes take effect at renewal and must not shadow the current
// bill.
func (s *accountSubscriptionBillStoreImpl) GetPaidByUserAt(ctx context.Context, userUUID string, skuType types.SKUType, at time.Time) (*AccountSubscriptionBill, error) {
	var bill AccountSubscriptionBill
	err := s.db.Operator.Core.NewSelect().Model(&bill).
		Where("user_uuid = ?", userUUID).
		Where("sku_type = ?", skuType).
		Where("status = ?", types.BillingStatusPaid).
		Where("reason != ?", types.BillingReasionSubscriptionDowngrade).
		Where("(reason != ? OR (amount_paid > 0 AND created_at <= ?))", types.BillingReasionSubscriptionUpgrade, at).
		Where("period_start <= ?", at).
		Where("period_end > ?", at).
		Order("id desc").
		Limit(1).
		Scan(ctx, &bill)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().
			Set("user_uuid", userUUID).
			Set("sku_type", skuType).
			Set("at", at))
	}
	return &bill, nil
}

func (s *accountSubscriptionBillStoreImpl) List(ctx context.Context, req *types.SubscriptionBillListReq) (*SubBillListResult, error) {
	type SumResult struct {
		PaidTotalAmount float64 `bun:"paid_total_amount"`
	}

	var bills []AccountSubscriptionBill
	var sumResult SumResult

	q := s.db.Operator.Core.NewSelect().Model(&bills).
		Where("created_at >= ?", req.StartTime).
		Where("created_at <= ?", req.EndTime)

	sumQuery := s.db.Operator.Core.NewSelect().Model((*AccountSubscriptionBill)(nil)).
		ColumnExpr("COALESCE(SUM(amount_paid), 0) as paid_total_amount").
		Where("created_at >= ?", req.StartTime).
		Where("created_at <= ?", req.EndTime)

	if len(req.QueryUserUUID) > 0 {
		q = q.Where("user_uuid = ?", req.QueryUserUUID)
		sumQuery = sumQuery.Where("user_uuid = ?", req.QueryUserUUID)
	}

	if len(req.Status) > 0 {
		q = q.Where("status = ?", req.Status)
		sumQuery = sumQuery.Where("status = ?", req.Status)
	}

	if req.SkuType > 0 {
		q = q.Where("sku_type = ?", req.SkuType)
		sumQuery = sumQuery.Where("sku_type = ?", req.SkuType)
	}

	count, err := q.Count(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	err = sumQuery.Scan(ctx, &sumResult)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	_, err = q.Order("id DESC").Limit(req.Per).Offset((req.Page-1)*req.Per).Exec(ctx, &bills)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	result := &SubBillListResult{
		Data:            bills,
		Total:           count,
		PaidTotalAmount: sumResult.PaidTotalAmount,
	}

	return result, nil

}
