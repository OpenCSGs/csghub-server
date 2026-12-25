package database

import (
	"context"
	"fmt"
	"slices"

	"github.com/uptrace/bun"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type accountPriceStoreImpl struct {
	db *DB
}

type AcctPriceGroupKey struct {
	SkuType    types.SKUType   `json:"sku_type"`
	SkuKind    types.SKUKind   `json:"sku_kind"`
	ResourceID string          `json:"resource_id"`
	SkuStatus  types.SkuStatus `json:"sku_status"`
}

type AccountPriceStore interface {
	Create(ctx context.Context, input AccountPrice) (*AccountPrice, error)
	BatchCreate(ctx context.Context, prices []AccountPrice) ([]AccountPrice, error)
	Update(ctx context.Context, input AccountPrice) (*AccountPrice, error)
	Delete(ctx context.Context, input AccountPrice) error
	GetByID(ctx context.Context, id int64) (*AccountPrice, error)
	GetLatestByTime(ctx context.Context, req types.AcctPriceQueryReq) (*AccountPrice, error)
	ListBySkuType(ctx context.Context, req types.AcctPriceListDBReq) ([]AccountPrice, int, error)
	ListBySkuTypeAndKinds(ctx context.Context, req types.AcctPriceListByKindsReq) ([]AccountPrice, error)
	ListByIds(ctx context.Context, ids []int64) ([]*types.AcctPriceResp, error)
	ListDistinctGroupKeys(ctx context.Context, req types.AcctPriceDistinctListReq) ([]AcctPriceGroupKey, int, error)
	ListPricesByGroupKey(ctx context.Context, req types.AcctPriceGroupKeyReq) ([]AccountPrice, error)
	OffLineBySkuTypeAndResourceID(ctx context.Context, req types.AcctPriceOffLineReq) error
	CountByResourceIDs(ctx context.Context, resourceIDs []string) (int, error)
	// CountEnabledUpstreamCostByResourceIDs counts enabled SKUUpstreamCost
	// prices for the given upstream cost resource ids.
	CountEnabledUpstreamCostByResourceIDs(ctx context.Context, resourceIDs []string) (int, error)
	// ListGatewayModelPrices returns the latest enabled aigateway prices
	// (sku_type 1, kinds 4/5/7) for the given metering resource ids, one row
	// per billing tier, as materialized by the gatewayModelPricesQuery subquery (llm_config.go).
	ListGatewayModelPrices(ctx context.Context, resourceIDs []string) ([]AccountPrice, error)
	// ListGatewayModelTimePrices returns the latest enabled time-rule-bound
	// aigateway prices (sku_type 1, kinds 4/5/7) for the given metering
	// resource ids, one row per (resource, kind, time rule, tier), together
	// with their rule. Prices whose rule no longer exists are left out.
	ListGatewayModelTimePrices(ctx context.Context, resourceIDs []string) ([]GatewayModelTimePrice, error)
	// ListEnabledWithTimeRules returns every enabled price of the given sku
	// type, kinds and resource, base prices (TimeRuleID 0) and time-rule-bound
	// prices alike, newest first within each (kind, time rule). It is the
	// lookup for model API pricing, where the price that applies depends on
	// the request time; every other query only sees base prices.
	ListEnabledWithTimeRules(ctx context.Context, req types.AcctPriceListByKindsReq) ([]AccountPrice, error)
	// UpdateBaseAndRetireTimeRulePrices updates a base price and, in the same
	// transaction, disables the enabled time-rule prices of the billing tier
	// it had before the update (tier: sku_type, sku_kind, resource_id,
	// sku_unit_type, resolution), so they never outlive their base shape.
	UpdateBaseAndRetireTimeRulePrices(ctx context.Context, input AccountPrice, previous AccountPrice) (*AccountPrice, error)
	// DeleteBaseAndRetireTimeRulePrices deletes a base price and disables the
	// enabled time-rule prices of its billing tier in the same transaction.
	DeleteBaseAndRetireTimeRulePrices(ctx context.Context, base AccountPrice) error
}

func NewAccountPriceStore() AccountPriceStore {
	return &accountPriceStoreImpl{
		db: defaultDB,
	}
}

func NewAccountPriceStoreWithDB(db *DB) AccountPriceStore {
	return &accountPriceStoreImpl{
		db: db,
	}
}

type AccountPrice struct {
	ID               int64             `bun:",pk,autoincrement" json:"id"`
	SkuType          types.SKUType     `bun:",notnull" json:"sku_type"`
	SkuPrice         int64             `bun:",notnull" json:"sku_price"`
	SkuUnit          int64             `bun:",notnull" json:"sku_unit"`
	SkuDesc          string            `bun:",notnull" json:"sku_desc"`
	ResourceID       string            `bun:",notnull" json:"resource_id"`
	SkuUnitType      types.SkuUnitType `json:"sku_unit_type"`
	SkuPriceCurrency string            `json:"sku_price_currency"`
	SkuKind          types.SKUKind     `json:"sku_kind"`
	Quota            string            `json:"quota"`
	SkuPriceID       int64             `json:"sku_price_id"`
	Discount         float64           `json:"discount"` // discount rate, e.g. 0.9 means 10% discount
	UseLimitPrice    int64             `json:"use_limit_price"`
	Resolution       string            `json:"resolution"`
	SkuStatus        types.SkuStatus   `bun:",default:1" json:"sku_status"`
	SkuCachedPrice   int64             `json:"sku_cached_price"`
	// TimeRuleID binds the price to an AccountPriceTimeRule; 0 is the base
	// price that applies outside every time window.
	TimeRuleID int64 `bun:",notnull,default:0" json:"time_rule_id"`
	times
}

// baseTimeRuleID marks a price bound to no time rule. Lookups other than
// ListEnabledWithTimeRules only read base prices, so hardware, order and
// agent pricing never see time-window rows.
const baseTimeRuleID int64 = 0

// GatewayModelTimePrice is a time-rule-bound model API price joined with the
// time window it applies in.
type GatewayModelTimePrice struct {
	ResourceID       string            `bun:"resource_id"`
	SkuKind          types.SKUKind     `bun:"sku_kind"`
	SkuPrice         int64             `bun:"sku_price"`
	SkuUnit          int64             `bun:"sku_unit"`
	SkuPriceCurrency string            `bun:"sku_price_currency"`
	SkuCachedPrice   int64             `bun:"sku_cached_price"`
	SkuUnitType      types.SkuUnitType `bun:"sku_unit_type"`
	Resolution       string            `bun:"resolution"`
	SkuDesc          string            `bun:"sku_desc"`
	TimeRuleID       int64             `bun:"time_rule_id"`
	RuleName         string            `bun:"rule_name"`
	RuleTimezone     string            `bun:"rule_timezone"`
	RuleWeekdays     int16             `bun:"rule_weekdays"`
	RuleStartMinute  int16             `bun:"rule_start_minute"`
	RuleEndMinute    int16             `bun:"rule_end_minute"`
	RulePriority     int               `bun:"rule_priority"`
	// RuleExcludeHolidays and RuleHolidayRegion are the rule's holiday veto.
	RuleExcludeHolidays bool   `bun:"rule_exclude_holidays"`
	RuleHolidayRegion   string `bun:"rule_holiday_region"`
	// RuleSpans are all windows of the rule, loaded with the price; empty for
	// a rule without windows, whose legacy start and end minutes then apply.
	RuleSpans []GatewayTimeSpan `bun:"-"`
}

// GatewayTimeSpan is one window of a time rule: local minutes of the day,
// StartMinute inclusive and EndMinute exclusive.
type GatewayTimeSpan struct {
	StartMinute int16
	EndMinute   int16
}

// gatewayModelTimePricesQuery keeps the newest enabled time-rule price per
// (resource, kind, rule, unit type, resolution), mirroring the tiers of
// gatewayModelPricesQuery for base prices.
const gatewayModelTimePricesQuery = `SELECT DISTINCT ON (ap.resource_id, ap.sku_kind, ap.time_rule_id,
		COALESCE(ap.sku_unit_type, ''), COALESCE(ap.resolution, ''))
	ap.resource_id, ap.sku_kind, ap.sku_price, ap.sku_unit, ap.sku_price_currency,
	ap.sku_cached_price, ap.sku_unit_type, ap.resolution, ap.sku_desc, ap.time_rule_id,
	r.name AS rule_name, r.timezone AS rule_timezone, r.weekdays AS rule_weekdays,
	r.start_minute AS rule_start_minute, r.end_minute AS rule_end_minute, r.priority AS rule_priority,
	r.exclude_holidays AS rule_exclude_holidays, r.holiday_region AS rule_holiday_region
FROM account_prices ap
JOIN account_price_time_rules r ON r.id = ap.time_rule_id
WHERE ap.sku_type = 1
	AND ap.sku_kind IN (4, 5, 7)
	AND ap.sku_status = 1
	AND ap.time_rule_id > 0
	AND ap.resource_id IN (?)
ORDER BY ap.resource_id, ap.sku_kind, ap.time_rule_id,
	COALESCE(ap.sku_unit_type, ''), COALESCE(ap.resolution, ''), ap.created_at DESC`

type PriceResp struct {
	Prices []AccountPrice `json:"data"`
	Total  int            `json:"total"`
}

// disablePreviousPrice disables the enabled predecessor of a price being
// created. The version key includes the time rule, so a time-window price and
// the base price coexist. For upstream cost SKUs it includes resolution, so
// multimodal cost tiers (one row per resolution) coexist; text cost rows have
// empty resolution and still replace their predecessor. A time-rule price
// replaces only the previous price of its own billing tier (unit type and
// resolution, the tier key charging resolves by), so creating one multimodal
// tier does not disable the other tiers of the same rule.
func disablePreviousPrice(ctx context.Context, tx bun.Tx, p AccountPrice) error {
	q := tx.NewUpdate().Model(&AccountPrice{}).
		Where("sku_type = ?", p.SkuType).
		Where("sku_kind = ?", p.SkuKind).
		Where("resource_id = ?", p.ResourceID).
		Where("time_rule_id = ?", p.TimeRuleID).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Set("sku_status = ?", types.SkuStatusDisabled)
	if p.SkuType == types.SKUUpstreamCost || p.TimeRuleID > baseTimeRuleID {
		q = q.Where("resolution = ?", p.Resolution)
	}
	if p.TimeRuleID > baseTimeRuleID {
		q = q.Where("sku_unit_type = ?", p.SkuUnitType)
	}
	_, err := q.Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// lockPriceTimeRules takes a shared row lock on the time rules the prices are
// bound to, inside the transaction that writes them. A rule delete locks the
// rule FOR UPDATE before checking for enabled prices, so the two serialize:
// either the delete waits and then sees the new price, or the write finds the
// rule gone and fails instead of leaving a price bound to a deleted rule.
func lockPriceTimeRules(ctx context.Context, tx bun.Tx, prices ...AccountPrice) error {
	seen := map[int64]struct{}{}
	ids := []int64{}
	for _, p := range prices {
		if p.TimeRuleID <= baseTimeRuleID {
			continue
		}
		if _, ok := seen[p.TimeRuleID]; !ok {
			seen[p.TimeRuleID] = struct{}{}
			ids = append(ids, p.TimeRuleID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	var locked []int64
	err := tx.NewSelect().Model((*AccountPriceTimeRule)(nil)).Column("id").
		Where("id IN (?)", bun.In(ids)).
		Order("id ASC").
		For("SHARE").
		Scan(ctx, &locked)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	for _, id := range ids {
		if !slices.Contains(locked, id) {
			return errorx.InvalidPriceTimeRule(fmt.Errorf("time rule %d does not exist", id),
				errorx.Ctx().Set("time_rule_id", id))
		}
	}
	return nil
}

func (a *accountPriceStoreImpl) Create(ctx context.Context, input AccountPrice) (*AccountPrice, error) {
	err := a.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockPriceTimeRules(ctx, tx, input); err != nil {
			return err
		}
		err := disablePreviousPrice(ctx, tx, input)
		if err != nil {
			return err
		}

		res, err := tx.NewInsert().Model(&input).Exec(ctx, &input)
		if err := assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		return nil
	})

	if err != nil {
		return nil, err
	}

	return &input, nil
}

func (a *accountPriceStoreImpl) BatchCreate(ctx context.Context, prices []AccountPrice) ([]AccountPrice, error) {
	if len(prices) == 0 {
		return nil, nil
	}

	err := a.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockPriceTimeRules(ctx, tx, prices...); err != nil {
			return err
		}
		for _, p := range prices {
			err := disablePreviousPrice(ctx, tx, p)
			if err != nil {
				return err
			}
		}

		res, err := tx.NewInsert().Model(&prices).Exec(ctx, &prices)
		if err := assertAffectedXRows(int64(len(prices)), res, err); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return prices, nil
}

func (a *accountPriceStoreImpl) Update(ctx context.Context, input AccountPrice) (*AccountPrice, error) {
	// An enabled time-rule price must not outlive its rule; lock the rule
	// as Create does. Other updates keep the single statement.
	if input.TimeRuleID <= baseTimeRuleID || input.SkuStatus != types.SkuStatusEnabled {
		_, err := a.db.Core.NewUpdate().Model(&input).WherePK().Exec(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to update price, error: %w", err)
		}
		return &input, nil
	}
	err := a.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockPriceTimeRules(ctx, tx, input); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Model(&input).WherePK().Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to update price, error: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &input, nil
}

func (a *accountPriceStoreImpl) Delete(ctx context.Context, input AccountPrice) error {
	_, err := a.db.Core.NewDelete().Model(&input).WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete price, error: %w", err)
	}
	return nil
}

func (a *accountPriceStoreImpl) GetByID(ctx context.Context, id int64) (*AccountPrice, error) {
	price := &AccountPrice{}
	err := a.db.Core.NewSelect().Model(price).Where("id = ?", id).Scan(ctx, price)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return price, nil
}

func (a *accountPriceStoreImpl) GetLatestByTime(ctx context.Context, req types.AcctPriceQueryReq) (*AccountPrice, error) {
	price := &AccountPrice{}
	err := a.db.Core.NewSelect().Model(price).
		Where("sku_type = ?", req.SkuType).
		Where("sku_kind = ?", req.SkuKind).
		Where("resource_id = ?", req.ResourceID).
		Where("sku_unit_type IN (?)", bun.In(req.SkuUnitType)).
		Where("created_at <= ?", req.PriceTime).
		Where("time_rule_id = ?", baseTimeRuleID).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Order("created_at DESC").Limit(1).Scan(ctx, price)
	if err != nil {
		return nil, fmt.Errorf("select price by time, error: %w", err)
	}
	return price, nil
}

func (a *accountPriceStoreImpl) ListBySkuType(ctx context.Context, req types.AcctPriceListDBReq) ([]AccountPrice, int, error) {
	var result []AccountPrice
	q := a.db.Core.NewSelect().Model(&result).Where("sku_type = ?", req.SkuType)

	if req.SkuKind > 0 {
		q.Where("sku_kind = ?", req.SkuKind)
	}

	resourceIDs := []string{}
	for _, rid := range req.ResourceID {
		if rid != "" {
			resourceIDs = append(resourceIDs, rid)
		}
	}
	if len(resourceIDs) > 0 {
		q.Where("resource_id IN (?)", bun.In(resourceIDs))
	}

	if req.SkuStatus > 0 {
		q.Where("sku_status = ?", req.SkuStatus)
	}

	count, err := q.Count(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to counting recorder, error: %w", err)
	}
	sortMap := map[string]string{
		"sku_type":      "ASC",
		"sku_kind":      "ASC",
		"resource_id":   "ASC",
		"sku_unit_type": "ASC",
		"sku_status":    "ASC",
		"created_at":    "DESC",
	}

	if len(req.SortBy) > 0 && len(req.SortOrder) > 0 {
		sortMap[req.SortBy] = req.SortOrder
	}
	_, err = q.Order(fmt.Sprintf("%s %s", "sku_type", sortMap["sku_type"])).
		Order(fmt.Sprintf("%s %s", "sku_kind", sortMap["sku_kind"])).
		Order(fmt.Sprintf("%s %s", "resource_id", sortMap["resource_id"])).
		Order(fmt.Sprintf("%s %s", "sku_unit_type", sortMap["sku_unit_type"])).
		Order(fmt.Sprintf("%s %s", "sku_status", sortMap["sku_status"])).
		Order(fmt.Sprintf("%s %s", "created_at", sortMap["created_at"])).
		Limit(req.Per).Offset((req.Page-1)*req.Per).Exec(ctx, &result)
	if err != nil {
		return nil, 0, fmt.Errorf("select prices by type and kind and resource, error: %w", err)
	}
	return result, count, nil
}

func (a *accountPriceStoreImpl) ListByIds(ctx context.Context, ids []int64) ([]*types.AcctPriceResp, error) {
	var result []*AccountPrice
	if len(ids) == 0 {
		return nil, nil
	}
	err := a.db.Core.NewSelect().Model(&result).
		Where("id IN (?)", bun.In(ids)).
		Scan(ctx)

	if err != nil {
		return nil, fmt.Errorf("failed to select prices by IDs, error: %w", err)
	}
	res := make([]*types.AcctPriceResp, len(result))
	for index, price := range result {
		res[index] = &types.AcctPriceResp{
			Id:             price.ID,
			SkuType:        price.SkuType,
			SkuPrice:       price.SkuPrice,
			SkuKind:        price.SkuKind,
			SkuDesc:        price.SkuDesc,
			SkuStatus:      price.SkuStatus,
			SkuCachedPrice: price.SkuCachedPrice,
		}
	}

	return res, nil
}

func (a *accountPriceStoreImpl) ListBySkuTypeAndKinds(ctx context.Context, req types.AcctPriceListByKindsReq) ([]AccountPrice, error) {
	var result []AccountPrice
	q := a.db.Core.NewSelect().Model(&result).
		Where("sku_type = ?", req.SkuType).
		Where("sku_kind IN (?)", bun.In(req.SkuKinds)).
		Where("time_rule_id = ?", baseTimeRuleID).
		Where("sku_status = ?", types.SkuStatusEnabled)

	if req.ResourceID != "" {
		q.Where("resource_id = ?", req.ResourceID)
	}

	q = q.Order("resource_id ASC").Order("sku_kind ASC").Order("created_at DESC")

	err := q.Scan(ctx, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to select prices by sku type and kinds, error: %w", err)
	}
	return result, nil
}

func (a *accountPriceStoreImpl) ListDistinctGroupKeys(ctx context.Context, req types.AcctPriceDistinctListReq) ([]AcctPriceGroupKey, int, error) {
	var groupKeys []AcctPriceGroupKey
	subQ := a.db.Core.NewSelect().
		ColumnExpr("DISTINCT sku_type, sku_kind, resource_id, sku_status").
		Model(&AccountPrice{}).
		Where("sku_type = ?", req.SkuType)

	if req.SkuKind > 0 {
		subQ.Where("sku_kind = ?", req.SkuKind)
	}

	resourceIDs := []string{}
	for _, rid := range req.ResourceID {
		if len(rid) > 0 {
			resourceIDs = append(resourceIDs, rid)
		}
	}
	if len(resourceIDs) > 0 {
		subQ.Where("resource_id IN (?)", bun.In(resourceIDs))
	}

	subQ.Where("sku_status = ?", req.SkuStatus)

	total, err := a.db.Core.NewSelect().
		TableExpr("(?) AS sub", subQ).
		Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}

	err = subQ.Order("sku_type ASC").Order("sku_kind ASC").Order("resource_id ASC").
		Limit(req.Per).Offset((req.Page-1)*req.Per).
		Scan(ctx, &groupKeys)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}

	return groupKeys, total, nil
}

func (a *accountPriceStoreImpl) ListPricesByGroupKey(ctx context.Context, req types.AcctPriceGroupKeyReq) ([]AccountPrice, error) {
	var result []AccountPrice
	err := a.db.Core.NewSelect().Model(&result).
		Where("sku_type = ?", req.SkuType).
		Where("sku_kind = ?", req.SkuKind).
		Where("resource_id = ?", req.ResourceID).
		Where("time_rule_id = ?", baseTimeRuleID).
		Where("sku_status = ?", req.SkuStatus).
		Order("created_at DESC").
		Scan(ctx, &result)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

func (a *accountPriceStoreImpl) OffLineBySkuTypeAndResourceID(ctx context.Context, req types.AcctPriceOffLineReq) error {
	_, err := a.db.Core.NewUpdate().Model(&AccountPrice{}).
		Where("sku_type = ?", req.SkuType).
		Where("resource_id = ?", req.ResourceID).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Set("sku_status = ?", types.SkuStatusDisabled).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func (a *accountPriceStoreImpl) CountByResourceIDs(ctx context.Context, resourceIDs []string) (int, error) {
	count, err := a.db.Core.NewSelect().
		Model((*AccountPrice)(nil)).
		Where("resource_id IN (?)", bun.In(resourceIDs)).
		Count(ctx)
	return count, errorx.HandleDBError(err, nil)
}

func (a *accountPriceStoreImpl) CountEnabledUpstreamCostByResourceIDs(ctx context.Context, resourceIDs []string) (int, error) {
	if len(resourceIDs) == 0 {
		return 0, nil
	}
	count, err := a.db.Core.NewSelect().
		Model((*AccountPrice)(nil)).
		Where("sku_type = ?", types.SKUUpstreamCost).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Where("resource_id IN (?)", bun.In(resourceIDs)).
		Count(ctx)
	return count, errorx.HandleDBError(err, nil)
}

// ListGatewayModelPrices returns the latest enabled aigateway prices for the
// given metering resource ids, one row per billing tier (the tier and
// recency rules live in gatewayModelPricesQuery, declared in llm_config.go
// alongside the catalogue query that also consumes it).
func (a *accountPriceStoreImpl) ListGatewayModelPrices(ctx context.Context, resourceIDs []string) ([]AccountPrice, error) {
	if len(resourceIDs) == 0 {
		return []AccountPrice{}, nil
	}
	var prices []AccountPrice
	err := a.db.Core.NewSelect().
		TableExpr("("+gatewayModelPricesQuery+") AS vp").
		ColumnExpr("vp.*").
		Where("vp.resource_id IN (?)", bun.In(resourceIDs)).
		Scan(ctx, &prices)
	return prices, errorx.HandleDBError(err, nil)
}

func (a *accountPriceStoreImpl) ListEnabledWithTimeRules(ctx context.Context, req types.AcctPriceListByKindsReq) ([]AccountPrice, error) {
	if len(req.SkuKinds) == 0 || req.ResourceID == "" {
		return []AccountPrice{}, nil
	}
	var prices []AccountPrice
	err := a.db.Core.NewSelect().Model(&prices).
		Where("sku_type = ?", req.SkuType).
		Where("sku_kind IN (?)", bun.In(req.SkuKinds)).
		Where("resource_id = ?", req.ResourceID).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Order("sku_kind ASC").Order("time_rule_id ASC").Order("created_at DESC").
		Scan(ctx)
	return prices, errorx.HandleDBError(err, errorx.Ctx().Set("resource_id", req.ResourceID))
}

// disableTierTimeRulePrices disables the enabled time-rule prices of the
// billing tier of base.
func disableTierTimeRulePrices(ctx context.Context, tx bun.Tx, base AccountPrice) error {
	_, err := tx.NewUpdate().Model(&AccountPrice{}).
		Where("sku_type = ?", base.SkuType).
		Where("sku_kind = ?", base.SkuKind).
		Where("resource_id = ?", base.ResourceID).
		Where("sku_unit_type = ?", base.SkuUnitType).
		Where("resolution = ?", base.Resolution).
		Where("time_rule_id > ?", baseTimeRuleID).
		Where("sku_status = ?", types.SkuStatusEnabled).
		Set("sku_status = ?", types.SkuStatusDisabled).
		Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().Set("resource_id", base.ResourceID))
}

func (a *accountPriceStoreImpl) UpdateBaseAndRetireTimeRulePrices(ctx context.Context, input AccountPrice, previous AccountPrice) (*AccountPrice, error) {
	err := a.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewUpdate().Model(&input).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("failed to update price, error: %w", err)
		}
		return disableTierTimeRulePrices(ctx, tx, previous)
	})
	if err != nil {
		return nil, err
	}
	return &input, nil
}

func (a *accountPriceStoreImpl) DeleteBaseAndRetireTimeRulePrices(ctx context.Context, base AccountPrice) error {
	return a.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewDelete().Model(&AccountPrice{ID: base.ID}).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete price, error: %w", err)
		}
		return disableTierTimeRulePrices(ctx, tx, base)
	})
}

func (a *accountPriceStoreImpl) ListGatewayModelTimePrices(ctx context.Context, resourceIDs []string) ([]GatewayModelTimePrice, error) {
	if len(resourceIDs) == 0 {
		return []GatewayModelTimePrice{}, nil
	}
	var prices []GatewayModelTimePrice
	err := a.db.Core.NewRaw(gatewayModelTimePricesQuery, bun.In(resourceIDs)).Scan(ctx, &prices)
	if err != nil {
		return prices, errorx.HandleDBError(err, nil)
	}
	return a.attachGatewayTimeSpans(ctx, prices)
}

// gatewayTimeRuleSpan is one row of account_price_time_rule_windows.
type gatewayTimeRuleSpan struct {
	RuleID      int64 `bun:"rule_id"`
	StartMinute int16 `bun:"start_minute"`
	EndMinute   int16 `bun:"end_minute"`
}

// attachGatewayTimeSpans loads the windows of the rules the prices reference,
// so a multi-window rule is priced and listed the same way charging evaluates
// it.
func (a *accountPriceStoreImpl) attachGatewayTimeSpans(ctx context.Context, prices []GatewayModelTimePrice) ([]GatewayModelTimePrice, error) {
	seen := map[int64]struct{}{}
	ruleIDs := []int64{}
	for _, p := range prices {
		if _, ok := seen[p.TimeRuleID]; !ok {
			seen[p.TimeRuleID] = struct{}{}
			ruleIDs = append(ruleIDs, p.TimeRuleID)
		}
	}
	if len(ruleIDs) == 0 {
		return prices, nil
	}
	var rows []gatewayTimeRuleSpan
	err := a.db.Core.NewRaw(
		`SELECT rule_id, start_minute, end_minute FROM account_price_time_rule_windows WHERE rule_id IN (?) ORDER BY rule_id, id`,
		bun.In(ruleIDs)).Scan(ctx, &rows)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	spans := map[int64][]GatewayTimeSpan{}
	for _, r := range rows {
		spans[r.RuleID] = append(spans[r.RuleID], GatewayTimeSpan{StartMinute: r.StartMinute, EndMinute: r.EndMinute})
	}
	for i := range prices {
		prices[i].RuleSpans = spans[prices[i].TimeRuleID]
	}
	return prices, nil
}
