package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

var (
	// ErrEdgeMonthSettled is returned when the month already has an active
	// settlement.
	ErrEdgeMonthSettled = errors.New("this month is already settled")
	// ErrEdgeNothingToSettle is returned when the owner earned nothing that
	// month.
	ErrEdgeNothingToSettle = errors.New("nothing was earned this month")
	// ErrEdgeSettlementNotActive is returned when revoking a settlement that
	// was already revoked.
	ErrEdgeSettlementNotActive = errors.New("settlement is not active")
)

// edgeMonthExpr is the business month (UTC+8) of a usage row; it matches the
// month bounds MonthlyEarnings is queried with. On the UTC-pinned connection,
// casting first interprets zone-less timestamps as UTC and leaves legacy
// timestamptz instants unchanged before converting to the business month.
const edgeMonthExpr = `to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM')`

// EdgeMonthTotals is one owner's usage in one business month. Amount and
// OwnerAmount are rounded once, from the month's sums, to whole cents.
type EdgeMonthTotals struct {
	OwnerUUID        string `bun:"owner_uuid"`
	OwnerUsername    string `bun:"owner_username"`
	Month            string `bun:"month"`
	Requests         int64  `bun:"requests"`
	PromptTokens     int64  `bun:"prompt_tokens"`
	CompletionTokens int64  `bun:"completion_tokens"`
	Amount           int64  `bun:"amount"`
	OwnerAmount      int64  `bun:"owner_amount"`
	Currency         string `bun:"currency"`
}

// EdgeServingSettlement records that an owner's closed month was paid, or
// that such a record was revoked (see migration edge_serving_settlements).
type EdgeServingSettlement struct {
	bun.BaseModel `bun:"table:edge_serving_settlements"`

	ID                int64                      `bun:",pk,autoincrement" json:"id"`
	OwnerUUID         string                     `bun:",notnull" json:"owner_uuid"`
	OwnerUsername     string                     `bun:",notnull" json:"owner_username"`
	Month             string                     `bun:",notnull" json:"month"`
	Requests          int64                      `bun:",notnull" json:"requests"`
	Amount            int64                      `bun:",notnull" json:"amount"`
	OwnerAmount       int64                      `bun:",notnull" json:"owner_amount"`
	PlatformAmount    int64                      `bun:",notnull" json:"platform_amount"`
	Currency          string                     `bun:",notnull" json:"currency"`
	Status            types.EdgeSettlementStatus `bun:",notnull" json:"status"`
	Reference         string                     `bun:",notnull" json:"reference"`
	Note              string                     `bun:",notnull" json:"note"`
	SettledByUUID     string                     `bun:",notnull" json:"settled_by_uuid"`
	SettledByUsername string                     `bun:",notnull" json:"settled_by_username"`
	SettledAt         time.Time                  `bun:",nullzero,notnull,default:current_timestamp" json:"settled_at"`
	RevokedByUUID     string                     `bun:",notnull" json:"revoked_by_uuid"`
	RevokedByUsername string                     `bun:",notnull" json:"revoked_by_username"`
	RevokedAt         *time.Time                 `bun:",nullzero" json:"revoked_at"`
	RevokeReason      string                     `bun:",notnull" json:"revoke_reason"`
	CreatedAt         time.Time                  `bun:",nullzero,notnull,skipupdate,default:current_timestamp" json:"created_at"`
	UpdatedAt         time.Time                  `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// EdgeServingPayee is where an owner asks to be paid.
type EdgeServingPayee struct {
	bun.BaseModel `bun:"table:edge_serving_payees"`

	OwnerUUID string    `bun:",pk" json:"owner_uuid"`
	PayeeNote string    `bun:",notnull" json:"payee_note"`
	UpdatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// EdgeSettlementFilter narrows settlement queries; empty fields match all.
type EdgeSettlementFilter struct {
	OwnerUUID  string
	Month      string
	ActiveOnly bool
}

type EdgeSettlementStore interface {
	// MonthTotals sums usage per owner and month; ownerUUID and month narrow
	// it (empty matches all).
	MonthTotals(ctx context.Context, ownerUUID, month string) ([]EdgeMonthTotals, error)
	// Settle records an owner's closed month as paid with the month's totals
	// read under a per-owner-month lock, so two administrators cannot settle
	// it twice and the frozen amount is the one the month adds up to.
	Settle(ctx context.Context, s *EdgeServingSettlement) error
	// Revoke takes back an active settlement; the record stays as history.
	Revoke(ctx context.Context, id int64, byUUID, byUsername, reason string, at time.Time) (*EdgeServingSettlement, error)
	ListSettlements(ctx context.Context, f EdgeSettlementFilter) ([]EdgeServingSettlement, error)
	Payees(ctx context.Context, ownerUUIDs []string) (map[string]EdgeServingPayee, error)
	SetPayee(ctx context.Context, ownerUUID, note string) (*EdgeServingPayee, error)
}

type edgeSettlementStoreImpl struct {
	db *DB
}

func NewEdgeSettlementStore() EdgeSettlementStore {
	return &edgeSettlementStoreImpl{db: defaultDB}
}

func NewEdgeSettlementStoreWithDB(db *DB) EdgeSettlementStore {
	return &edgeSettlementStoreImpl{db: db}
}

func (s *edgeSettlementStoreImpl) MonthTotals(ctx context.Context, ownerUUID, month string) ([]EdgeMonthTotals, error) {
	return edgeMonthTotals(ctx, s.db.Core, ownerUUID, month)
}

func edgeMonthTotals(ctx context.Context, db bun.IDB, ownerUUID, month string) ([]EdgeMonthTotals, error) {
	var rows []EdgeMonthTotals
	q := db.NewSelect().
		TableExpr("edge_serving_usages AS u").
		Join("LEFT JOIN edge_serving_applications AS a ON a.id = u.application_id").
		ColumnExpr("u.owner_uuid AS owner_uuid").
		ColumnExpr("COALESCE(MAX(a.owner_username), '') AS owner_username").
		ColumnExpr(edgeMonthExpr + " AS month").
		ColumnExpr("COUNT(*) AS requests").
		ColumnExpr("COALESCE(SUM(u.prompt_tokens), 0) AS prompt_tokens").
		ColumnExpr("COALESCE(SUM(u.completion_tokens), 0) AS completion_tokens").
		// numeric rounds half away from zero; double precision rounding is
		// platform dependent.
		ColumnExpr("ROUND(SUM(u.amount)::numeric)::bigint AS amount").
		ColumnExpr("ROUND(SUM(u.owner_earning)::numeric)::bigint AS owner_amount").
		ColumnExpr("MAX(u.currency) AS currency").
		GroupExpr("u.owner_uuid, " + edgeMonthExpr).
		OrderExpr("month DESC, owner_amount DESC")
	if ownerUUID != "" {
		q.Where("u.owner_uuid = ?", ownerUUID)
	}
	if month != "" {
		q.Where(edgeMonthExpr+" = ?", month)
	}
	if err := q.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("sum edge usage by month: %w", err)
	}
	return rows, nil
}

func (s *edgeSettlementStoreImpl) Settle(ctx context.Context, st *EdgeServingSettlement) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewRaw("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "edge-settlement:"+st.OwnerUUID+":"+st.Month).Exec(ctx); err != nil {
			return fmt.Errorf("lock edge settlement: %w", err)
		}
		exists, err := tx.NewSelect().Model((*EdgeServingSettlement)(nil)).
			Where("owner_uuid = ? AND month = ? AND status = ?", st.OwnerUUID, st.Month, types.EdgeSettlementActive).
			Exists(ctx)
		if err != nil {
			return fmt.Errorf("check edge settlement: %w", err)
		}
		if exists {
			return ErrEdgeMonthSettled
		}
		totals, err := edgeMonthTotals(ctx, tx, st.OwnerUUID, st.Month)
		if err != nil {
			return err
		}
		if len(totals) == 0 || totals[0].OwnerAmount <= 0 {
			return ErrEdgeNothingToSettle
		}
		t := totals[0]
		st.OwnerUsername = t.OwnerUsername
		st.Requests = t.Requests
		st.Amount = t.Amount
		st.OwnerAmount = t.OwnerAmount
		st.PlatformAmount = t.Amount - t.OwnerAmount
		st.Currency = t.Currency
		st.Status = types.EdgeSettlementActive
		if _, err := tx.NewInsert().Model(st).Returning("*").Exec(ctx); err != nil {
			return fmt.Errorf("create edge settlement: %w", err)
		}
		return nil
	})
}

func (s *edgeSettlementStoreImpl) Revoke(ctx context.Context, id int64, byUUID, byUsername, reason string, at time.Time) (*EdgeServingSettlement, error) {
	var st EdgeServingSettlement
	res, err := s.db.Core.NewUpdate().Model(&st).
		Set("status = ?", types.EdgeSettlementRevoked).
		Set("revoked_by_uuid = ?", byUUID).
		Set("revoked_by_username = ?", byUsername).
		Set("revoked_at = ?", at).
		Set("revoke_reason = ?", reason).
		Set("updated_at = ?", at).
		Where("id = ? AND status = ?", id, types.EdgeSettlementActive).
		Returning("*").
		Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("revoke edge settlement %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrEdgeSettlementNotActive
	}
	return &st, nil
}

func (s *edgeSettlementStoreImpl) ListSettlements(ctx context.Context, f EdgeSettlementFilter) ([]EdgeServingSettlement, error) {
	var rows []EdgeServingSettlement
	q := s.db.Core.NewSelect().Model(&rows)
	if f.OwnerUUID != "" {
		q.Where("owner_uuid = ?", f.OwnerUUID)
	}
	if f.Month != "" {
		q.Where("month = ?", f.Month)
	}
	if f.ActiveOnly {
		q.Where("status = ?", types.EdgeSettlementActive)
	}
	if err := q.Order("id DESC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list edge settlements: %w", err)
	}
	return rows, nil
}

func (s *edgeSettlementStoreImpl) Payees(ctx context.Context, ownerUUIDs []string) (map[string]EdgeServingPayee, error) {
	out := make(map[string]EdgeServingPayee, len(ownerUUIDs))
	if len(ownerUUIDs) == 0 {
		return out, nil
	}
	var rows []EdgeServingPayee
	if err := s.db.Core.NewSelect().Model(&rows).Where("owner_uuid IN (?)", bun.In(ownerUUIDs)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("list edge payees: %w", err)
	}
	for _, r := range rows {
		out[r.OwnerUUID] = r
	}
	return out, nil
}

func (s *edgeSettlementStoreImpl) SetPayee(ctx context.Context, ownerUUID, note string) (*EdgeServingPayee, error) {
	p := &EdgeServingPayee{OwnerUUID: ownerUUID, PayeeNote: note, UpdatedAt: time.Now()}
	_, err := s.db.Core.NewInsert().Model(p).
		On("CONFLICT (owner_uuid) DO UPDATE").
		Set("payee_note = EXCLUDED.payee_note").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("save edge payee: %w", err)
	}
	return p, nil
}
