package database

import (
	"context"

	"github.com/uptrace/bun"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// AccountPriceTimeRule is a reusable time window that model API prices can be
// bound to through AccountPrice.TimeRuleID, e.g. an off-peak window.
//
// Weekdays is a bitmask (bit0 = Sunday ... bit6 = Saturday) shared by all
// windows. Each window is an AccountPriceTimeRuleWindow in Windows: StartMinute
// is inclusive and EndMinute exclusive, both in minutes of the local day of
// Timezone (empty means the application timezone). EndMinute < StartMinute
// means a window crosses midnight and belongs to the weekday it starts on.
// StartMinute and EndMinute mirror the first window for older clients.
// ExcludeHolidays skips the public holidays of HolidayRegion.
type AccountPriceTimeRule struct {
	ID              int64                        `bun:",pk,autoincrement" json:"id"`
	Name            string                       `bun:",notnull" json:"name"`
	Description     string                       `bun:",notnull" json:"description"`
	Timezone        string                       `bun:",notnull" json:"timezone"`
	Weekdays        int16                        `bun:",notnull" json:"weekdays"`
	StartMinute     int16                        `bun:",notnull" json:"start_minute"`
	EndMinute       int16                        `bun:",notnull" json:"end_minute"`
	ExcludeHolidays bool                         `bun:",notnull" json:"exclude_holidays"`
	HolidayRegion   string                       `bun:",notnull" json:"holiday_region"`
	Priority        int                          `bun:",notnull" json:"priority"`
	Windows         []AccountPriceTimeRuleWindow `bun:"-" json:"windows"`
	times
}

// AccountPriceTimeRuleWindow is one span of the day of a price time rule.
type AccountPriceTimeRuleWindow struct {
	ID          int64 `bun:",pk,autoincrement" json:"id"`
	RuleID      int64 `bun:",notnull" json:"rule_id"`
	StartMinute int16 `bun:",notnull" json:"start_minute"`
	EndMinute   int16 `bun:",notnull" json:"end_minute"`
}

type AccountPriceTimeRuleStore interface {
	Create(ctx context.Context, rule AccountPriceTimeRule) (*AccountPriceTimeRule, error)
	Update(ctx context.Context, rule AccountPriceTimeRule) (*AccountPriceTimeRule, error)
	// Delete removes the rule only while no enabled price references it; it
	// returns errorx.ErrPriceTimeRuleInUse when one does and a database
	// no-rows error when the rule does not exist.
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*AccountPriceTimeRule, error)
	ListByIDs(ctx context.Context, ids []int64) ([]AccountPriceTimeRule, error)
	List(ctx context.Context, per, page int) ([]AccountPriceTimeRule, int, error)
}

type accountPriceTimeRuleStoreImpl struct {
	db *DB
}

func NewAccountPriceTimeRuleStore() AccountPriceTimeRuleStore {
	return &accountPriceTimeRuleStoreImpl{db: defaultDB}
}

func NewAccountPriceTimeRuleStoreWithDB(db *DB) AccountPriceTimeRuleStore {
	return &accountPriceTimeRuleStoreImpl{db: db}
}

func (s *accountPriceTimeRuleStoreImpl) Create(ctx context.Context, rule AccountPriceTimeRule) (*AccountPriceTimeRule, error) {
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewInsert().Model(&rule).Exec(ctx, &rule)
		if err := assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("name", rule.Name))
		}
		return insertTimeRuleWindows(ctx, tx, &rule)
	})
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *accountPriceTimeRuleStoreImpl) Update(ctx context.Context, rule AccountPriceTimeRule) (*AccountPriceTimeRule, error) {
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewUpdate().Model(&rule).WherePK().Exec(ctx)
		if err := assertAffectedOneRow(res, err); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", rule.ID))
		}
		if _, err := tx.NewDelete().Model((*AccountPriceTimeRuleWindow)(nil)).
			Where("rule_id = ?", rule.ID).Exec(ctx); err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", rule.ID))
		}
		return insertTimeRuleWindows(ctx, tx, &rule)
	})
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *accountPriceTimeRuleStoreImpl) Delete(ctx context.Context, id int64) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Lock the rule so a concurrent delete cannot race the in-use check.
		rule := &AccountPriceTimeRule{}
		err := tx.NewSelect().Model(rule).Where("id = ?", id).For("UPDATE").Scan(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		inUse, err := tx.NewSelect().Model((*AccountPrice)(nil)).
			Where("time_rule_id = ?", id).
			Where("sku_status = ?", types.SkuStatusEnabled).
			Exists(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
		}
		if inUse {
			return errorx.ErrPriceTimeRuleInUse
		}
		_, err = tx.NewDelete().Model(rule).WherePK().Exec(ctx)
		return errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	})
}

func (s *accountPriceTimeRuleStoreImpl) GetByID(ctx context.Context, id int64) (*AccountPriceTimeRule, error) {
	rule := &AccountPriceTimeRule{}
	err := s.db.Core.NewSelect().Model(rule).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	rules := []AccountPriceTimeRule{*rule}
	if err := loadTimeRuleWindows(ctx, s.db.Core, rules); err != nil {
		return nil, err
	}
	rule.Windows = rules[0].Windows
	return rule, nil
}

func (s *accountPriceTimeRuleStoreImpl) ListByIDs(ctx context.Context, ids []int64) ([]AccountPriceTimeRule, error) {
	if len(ids) == 0 {
		return []AccountPriceTimeRule{}, nil
	}
	var rules []AccountPriceTimeRule
	err := s.db.Core.NewSelect().Model(&rules).Where("id IN (?)", bun.In(ids)).Order("id ASC").Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	if err := loadTimeRuleWindows(ctx, s.db.Core, rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func (s *accountPriceTimeRuleStoreImpl) List(ctx context.Context, per, page int) ([]AccountPriceTimeRule, int, error) {
	var rules []AccountPriceTimeRule
	q := s.db.Core.NewSelect().Model(&rules).Order("id ASC")
	if per > 0 && page > 0 {
		q = q.Limit(per).Offset((page - 1) * per)
	}
	total, err := q.ScanAndCount(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	if err := loadTimeRuleWindows(ctx, s.db.Core, rules); err != nil {
		return nil, 0, err
	}
	return rules, total, nil
}

// insertTimeRuleWindows writes the rule's windows under its ID. A rule without
// windows gets its legacy start/end pair as the single window, so every rule
// has at least one window row.
func insertTimeRuleWindows(ctx context.Context, db bun.IDB, rule *AccountPriceTimeRule) error {
	if len(rule.Windows) == 0 {
		rule.Windows = []AccountPriceTimeRuleWindow{{StartMinute: rule.StartMinute, EndMinute: rule.EndMinute}}
	}
	for i := range rule.Windows {
		rule.Windows[i].ID = 0
		rule.Windows[i].RuleID = rule.ID
	}
	_, err := db.NewInsert().Model(&rule.Windows).Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().Set("id", rule.ID))
}

// loadTimeRuleWindows attaches each rule's windows in creation order.
func loadTimeRuleWindows(ctx context.Context, db bun.IDB, rules []AccountPriceTimeRule) error {
	if len(rules) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rules))
	for _, r := range rules {
		ids = append(ids, r.ID)
	}
	var windows []AccountPriceTimeRuleWindow
	err := db.NewSelect().Model(&windows).Where("rule_id IN (?)", bun.In(ids)).Order("id ASC").Scan(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	byRule := make(map[int64][]AccountPriceTimeRuleWindow, len(rules))
	for _, w := range windows {
		byRule[w.RuleID] = append(byRule[w.RuleID], w)
	}
	for i := range rules {
		rules[i].Windows = byRule[rules[i].ID]
	}
	return nil
}
