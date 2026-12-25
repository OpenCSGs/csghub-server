package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type accountDiscountStoreImpl struct {
	db *DB
}

// AccountDiscountStore persists the unified per-namespace discounts. Each user
// or organization namespace uuid has at most one active discount at any time,
// guarded by a partial unique index on target_uuid, and the validity windows
// of all its pending and active discounts must not overlap: Create and Update
// serialize on a per-target advisory lock and reject overlapping windows with
// types.ErrDiscountWindowOverlap, so at any instant at most one discount is
// effective. Unique constraint violations (code, name, one active per target)
// surface as errorx.ErrDatabaseDuplicateKey.
type AccountDiscountStore interface {
	// Create inserts a discount and generates its code No (DS-<year>-<seq>).
	// ID and UsedAmount are normalized to zero at the store boundary, so a
	// caller may hand in a previously read row as a copy/renewal template
	// without carrying its identity or accumulated savings over; Status must
	// be pending or active (types.ErrDiscountStatusInvalid otherwise). The
	// validity window of a pending or active discount must not overlap the
	// window of another pending or active discount of the same namespace.
	Create(ctx context.Context, input AccountDiscount) (*AccountDiscount, error)
	// Update applies an AccountDiscountUpdate patch: only the fields the patch
	// sets are written, so an omitted field keeps its stored value and cannot
	// be blanked by accident. It re-checks the window non-overlap rule against
	// the other pending and active discounts of the row's persisted target (the
	// row itself is excluded). Window, rate and cap validity are the caller's
	// responsibility (the handler validates them); the effect scope patch is
	// merged per dimension — an absent dimension keeps its stored value, so a
	// client that does not know newer dimensions cannot wipe them by omitting
	// them — and the merged scope is validated here, because only the merged
	// result can detect cross-dimension contradictions the patch and the
	// stored row cannot see alone. The lifecycle status is re-derived from the
	// merged window instead of being taken from the request: a pending or
	// active row becomes pending, active or expired according to that window,
	// while revoked and expired rows keep their status. All other identity and
	// accounting fields — the code No, the target, the issuer, the accumulated
	// used_amount — are never written. A missing id reports
	// errorx.ErrDatabaseNoRows.
	Update(ctx context.Context, input AccountDiscountUpdate) (*AccountDiscount, error)
	GetByID(ctx context.Context, id int64) (*AccountDiscount, error)
	// Revoke moves a pending or active discount to revoked, which releases its
	// validity window immediately. It is the only status transition exposed to
	// administrators: the other transitions follow from the window and are
	// owned by RefreshStatus. A discount that is already history reports
	// types.ErrDiscountNotRevocable, and a missing id reports
	// errorx.ErrDatabaseNoRows.
	Revoke(ctx context.Context, id int64) (*AccountDiscount, error)
	List(ctx context.Context, filter types.DiscountFilter) ([]AccountDiscount, int, error)
	ListByTargetUUID(ctx context.Context, filter types.DiscountNamespaceFilter) ([]AccountDiscount, int, error)
	// GetEffectiveByTargetUUID returns the one discount that covers the given
	// time for the namespace: a pending or active row whose inclusive validity
	// window [start_at, end_at] contains at (Unix seconds). The window
	// non-overlap rule guarantees at most one match. A namespace without such
	// a discount returns errorx.ErrDatabaseNoRows. Callers decide whether an
	// expired-window row whose lazy status refresh has not run yet is
	// acceptable; the time window is checked here regardless of the stored
	// status freshness.
	//
	// It deliberately does not filter cap-exhausted discounts: the returned row
	// carries CapAmount and UsedAmount so the caller can inspect them (see
	// AccountDiscount.Exhausted). Enforcing the cap belongs to the charging
	// path, which must accumulate the granted savings atomically; a read here
	// cannot decide whether a concurrent charge is about to consume the
	// remaining allowance.
	GetEffectiveByTargetUUID(ctx context.Context, targetUUID string, at int64) (*AccountDiscount, error)
	// GetActiveByTargetUUID returns the newest discount of the namespace whose
	// stored status is active, or errorx.ErrDatabaseNoRows when there is none.
	// It reads the status as stored, without reconciling it against the
	// validity window: callers that need "active right now" regardless of a
	// stale status use GetEffectiveByTargetUUID, and RefreshStatus (run by the
	// administration read paths) keeps the stored status current.
	GetActiveByTargetUUID(ctx context.Context, targetUUID string) (*AccountDiscount, error)
	// RefreshStatus moves pending or active discounts whose end_at has passed
	// to expired, and then pending discounts whose start_at has passed to
	// active. Expiring runs first so back-to-back windows of one namespace
	// hand over without violating the one-active-per-target unique index.
	RefreshStatus(ctx context.Context) error
}

func NewAccountDiscountStore() AccountDiscountStore {
	return &accountDiscountStoreImpl{
		db: defaultDB,
	}
}

func NewAccountDiscountStoreWithDB(db *DB) AccountDiscountStore {
	return &accountDiscountStoreImpl{
		db: db,
	}
}

// AccountDiscount is the unified discount of one user or organization
// namespace: a single rate multiplier applied to every in-scope fee entry of
// the namespace during the validity window, optionally capped on the total
// discounted savings. By default the unified discount is mutually exclusive
// with the subscription price discount (AccountPrice.Discount): a fee entry
// covered by an effective unified discount does not take the subscription
// discount. StackWithSubscription opts a discount into combining both: the
// namespace rate applies to the regular price first, then the subscription
// rate applies to that discounted amount.
type AccountDiscount struct {
	ID int64 `bun:",pk,autoincrement" json:"id"`
	// No is the store-generated discount code, unique across discounts, in the
	// DS-<year>-<6-digit seq> format mirroring the voucher number scheme.
	No string `bun:",notnull,unique" json:"no"`
	// Name is the administrator-defined discount name, unique across
	// discounts.
	Name string `bun:",notnull,unique" json:"name"`
	// TargetType is the namespace kind: user or org.
	TargetType NamespaceType `bun:",notnull" json:"target_type"`
	// TargetUUID is the namespace uuid the discount applies to.
	TargetUUID string `bun:",notnull" json:"target_uuid"`
	TargetName string `bun:",notnull" json:"target_name"`
	// Discount is the rate multiplier applied to in-scope fee entries, e.g.
	// 0.7 charges 70% of the regular price (30% off), matching the
	// AccountPrice.Discount convention. Valid range is (0, 1): a rate of 1
	// charges the list price and is not a discount.
	Discount float64 `bun:",notnull" json:"discount"`
	// StackWithSubscription keeps the subscription price discount and the
	// token plan in effect when this discount applies. The namespace rate is
	// applied to the regular price first, then the subscription rate is
	// applied to that discounted amount. When false the namespace discount
	// replaces the subscription benefit, preserving the historical behavior.
	StackWithSubscription bool `bun:",notnull,default:false" json:"stack_with_subscription"`
	// CapAmount limits the total discounted savings in cents, the unit of
	// account_statements.value, and is always positive. Once UsedAmount
	// reaches it the discount stops applying.
	CapAmount float64 `bun:",notnull,default:0" json:"cap_amount"`
	// UsedAmount is the accumulated discounted savings already granted, in
	// cents and stored positive.
	UsedAmount float64 `bun:",notnull,default:0" json:"used_amount"`
	// StartAt and EndAt bound the inclusive validity window in Unix seconds,
	// matching the account_token_plan period window convention.
	StartAt int64                `bun:",notnull" json:"start_at"` // window start, unit(second)
	EndAt   int64                `bun:",notnull" json:"end_at"`   // window end, unit(second)
	Status  types.DiscountStatus `bun:",notnull" json:"status"`
	// EffectScope declares the fee entries the discount applies to; the zero
	// value is stored as NULL and reads back as the zero scope.
	EffectScope types.DiscountEffectScope `bun:",type:jsonb,nullzero" json:"effect_scope"`
	Notes       string                    `bun:",nullzero" json:"notes"`
	// IssueUUID and IssueName record the administrator who created the discount.
	IssueUUID string `bun:",notnull" json:"issue_uuid"`
	IssueName string `bun:",notnull" json:"issue_name"`
	times
}

// Create inserts a discount and generates its code No (DS-<year>-<seq>).
//
// The input is a database model, so a caller that copies or renews a discount
// will naturally hand in a row it previously read. Fields the caller does not
// own are normalized here, at the store boundary, rather than trusted:
//   - ID is reset so the sequence assigns the identity; a carried-over primary
//     key would otherwise be inserted verbatim, colliding with the source row
//     or rewriting the sequence's position.
//   - UsedAmount is reset because a new discount has granted no savings yet; a
//     carried-over value would immediately eat into the new row's CapAmount.
//
// Status is rejected unless it is pending or active: a new row must not start
// as history, because an expired or revoked discount is silently never
// applied. Callers pick pending for a window that has not opened yet and
// active for one that already has; RefreshStatus owns the later transitions
// driven by the validity windows.
//
// Before inserting, Create reconciles the lifecycle status of every discount
// (expire ended, activate due) inside its own transaction. This releases a
// stale active slot left by an earlier discount before the one-active-per-target
// index is checked, and gives the new row a consistent status snapshot even when
// no administration read has run RefreshStatus recently.
//
// Window, rate, cap and effect scope are validated by the handler before the
// request reaches here, so the store keeps no second copy of those rules.
func (a *accountDiscountStoreImpl) Create(ctx context.Context, input AccountDiscount) (*AccountDiscount, error) {
	input.ID = 0
	input.UsedAmount = 0
	if input.Status != types.DiscountStatusPending && input.Status != types.DiscountStatusActive {
		return nil, fmt.Errorf("%w: status %q for target %s",
			types.ErrDiscountStatusInvalid, input.Status, input.TargetUUID)
	}
	err := a.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockDiscountTarget(ctx, tx, input.TargetUUID); err != nil {
			return err
		}
		// refresh in this transaction gives the created row one consistent
		// status snapshot.
		if err := expireEndedDiscounts(ctx, tx); err != nil {
			return err
		}
		if err := activateStartedDiscounts(ctx, tx); err != nil {
			return err
		}
		if err := checkDiscountWindowOverlap(ctx, tx, input, 0); err != nil {
			return err
		}
		// The code counter is global, so it needs its own lock: the target
		// lock above only serializes one namespace. Always take the target lock
		// first and this one second to keep the ordering consistent.
		if err := lockDiscountNoSequence(ctx, tx); err != nil {
			return err
		}
		no, err := genDiscountNo(ctx, tx)
		if err != nil {
			return fmt.Errorf("generate discount number: %w", err)
		}
		input.No = no
		res, err := tx.NewInsert().Model(&input).Exec(ctx, &input)
		return assertAffectedOneRow(res, err)
	})
	if err != nil {
		return nil, mapDiscountWriteError(err)
	}
	return &input, nil
}

// discountMutableColumns is the closed whitelist of columns Update writes.
//
// Writing the whole model back is not safe: account_discounts carries two
// classes of fields that are not the editor's to set.
//   - Accounting state owned by the billing path: used_amount is accumulated
//     concurrently as used_amount = used_amount + ?, so writing a stale copy
//     back rolls that accumulation back (a lost update that silently defeats
//     cap_amount enforcement).
//   - Identity and issuance facts fixed at creation: no, target_type,
//     target_uuid, target_name, issue_uuid, issue_name and status. They are
//     either immutable by contract (no) or not taken from the request (status):
//     Update appends status to this list only when it re-derives the lifecycle
//     from the merged window, so an edit can move a row between pending, active
//     and expired but can never resurrect a revoked or expired one.
//
// A whitelist rather than an omit list keeps the rule fail-closed: a column
// added later stays unwritable until deliberately listed here. updated_at is
// listed explicitly because a column-restricted update would otherwise skip
// the times hook's timestamp.
var discountMutableColumns = []string{
	"name",
	"discount",
	"stack_with_subscription",
	"cap_amount",
	"start_at",
	"end_at",
	"effect_scope",
	"notes",
	"updated_at",
}

// AccountDiscountUpdate is the patch Update applies. Every mutable field is a
// pointer so that nil means "keep the stored value": a caller can no longer
// blank the validity window or the rate by omitting it, which a whole-value
// update would have written as zero.
//
// EffectScope carries the same nil-means-keep guarantee at the scope level,
// and merges per dimension inside: an absent Scenes/Models rule (zero mode)
// or a nil ModelRates slice keeps the stored dimension, so a client that does
// not know the newer dimensions cannot wipe them by omitting them. Clearing a
// dimension is explicit — Models with mode any, an empty ModelRates slice.
type AccountDiscountUpdate struct {
	ID                    int64
	Name                  *string
	Discount              *float64
	StackWithSubscription *bool
	CapAmount             *float64
	StartAt               *int64
	EndAt                 *int64
	EffectScope           *types.DiscountEffectScope
	Notes                 *string
}

// Update applies a patch to an existing discount. Identity and accounting
// fields (no, target, used_amount, issuer) are read from the persisted row and
// never taken from the request, so an edit of the name or the validity window
// can neither rewrite the discount code nor roll back a concurrent used_amount
// accumulation. The row is locked before it is read in order to be edited, so
// two concurrent patches of different fields cannot overwrite each other with
// stale snapshots. The merged window is checked for overlap against the
// persisted target's other pending and active discounts, and it also decides the
// lifecycle status: moving an active discount out of its window releases the
// active slot instead of leaving a stale row for RefreshStatus to clean up. A
// missing id reports errorx.ErrDatabaseNoRows.
func (a *accountDiscountStoreImpl) Update(ctx context.Context, input AccountDiscountUpdate) (*AccountDiscount, error) {
	var updated AccountDiscount

	err := a.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		// The target uuid is immutable, so reading only it before the lock is
		// safe: it selects the advisory lock key and is never trusted as data
		// this update writes. The row itself is re-read below, under the lock.
		target := &AccountDiscount{}
		if err := tx.NewSelect().Model(target).
			Column("target_uuid").
			Where("id = ?", input.ID).
			Scan(ctx); err != nil {
			return err
		}

		// Serialize on the persisted target, not on a caller-supplied one.
		if err := lockDiscountTarget(ctx, tx, target.TargetUUID); err != nil {
			return err
		}

		// Re-read under a row lock: the pre-lock read must not be used for the
		// merge, because a concurrent edit may have changed the mutable fields
		// between that read and the lock. FOR UPDATE makes this transaction the
		// only writer of the row until it commits, so the patch below is applied
		// to the latest values and two edits cannot lose each other's changes.
		stored := &AccountDiscount{}
		if err := tx.NewSelect().Model(stored).Where("id = ?", input.ID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}

		updated = *stored
		if input.Name != nil {
			updated.Name = *input.Name
		}
		if input.Discount != nil {
			updated.Discount = *input.Discount
		}
		if input.StackWithSubscription != nil {
			updated.StackWithSubscription = *input.StackWithSubscription
		}
		if input.CapAmount != nil {
			updated.CapAmount = *input.CapAmount
		}
		if input.StartAt != nil {
			updated.StartAt = *input.StartAt
		}
		if input.EndAt != nil {
			updated.EndAt = *input.EndAt
		}
		// The scope patch merges per dimension instead of replacing the stored
		// scope wholesale (see DiscountEffectScope.Merge): a client that does
		// not know the newer dimensions — the current portal still submits
		// scenes only — must not wipe them by omitting them, which would
		// silently widen a model-scoped discount to every model and drop its
		// pinned rates.
		updated.EffectScope = updated.EffectScope.Merge(input.EffectScope)
		if input.Notes != nil {
			updated.Notes = *input.Notes
		}
		updated.UpdatedAt = time.Now()

		// Validate the merged scope, not the patch: the merge can combine a
		// stored dimension with an edited one (e.g. a pinned rate kept in
		// place while its model is dropped from the Models rule), and only the
		// merged result can expose that contradiction. The handler validates
		// only the dimensions the patch provides — a partial patch must pass —
		// so this is the single whole-scope enforcement point.
		if err := updated.EffectScope.Validate(); err != nil {
			return err
		}

		// Reconcile the lifecycle status with the merged window. An active
		// discount edited to a future window must stop holding the active slot
		// that uq_account_discount_target_active guards, and a pending one edited
		// into its window must take it; RefreshStatus alone would leave the row
		// in a status the billing path no longer honors (there is no periodic
		// refresh in the accounting service). Revoked and expired rows are
		// history, so the reconciliation leaves their status alone.
		columns := discountMutableColumns
		if status, ok := discountStatusForWindow(stored.Status, updated.StartAt, updated.EndAt, updated.UpdatedAt.Unix()); ok && status != stored.Status {
			updated.Status = status
			columns = append(slices.Clone(discountMutableColumns), "status")
		}

		if err := checkDiscountWindowOverlap(ctx, tx, updated, updated.ID); err != nil {
			return err
		}

		res, err := tx.NewUpdate().Model(&updated).
			Column(columns...).
			WherePK().
			Exec(ctx)
		if err != nil {
			return err
		}
		// the row exists in this transaction unless it was deleted concurrently
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	})
	if err != nil {
		return nil, mapDiscountWriteError(err)
	}
	return &updated, nil
}

// discountStatusForWindow derives the lifecycle status a pending or active
// discount must carry for its inclusive validity window, and reports whether
// the status is owned by this reconciliation. Revoked and expired rows are
// history: their status is returned unchanged with ok=false, so an edit of
// their mutable fields cannot make them effective again. Expiry uses the same
// boundary as expireEndedDiscounts: a window ending exactly now is still
// effective.
func discountStatusForWindow(current types.DiscountStatus, startAt, endAt, now int64) (types.DiscountStatus, bool) {
	if current != types.DiscountStatusPending && current != types.DiscountStatusActive {
		return current, false
	}
	switch {
	case now < startAt:
		return types.DiscountStatusPending, true
	case now > endAt:
		return types.DiscountStatusExpired, true
	default:
		return types.DiscountStatusActive, true
	}
}

// mapDiscountWriteError translates the database outcome of a discount write
// into a sentinel the transport can explain, and passes the discount
// business-rule sentinels through untouched so callers can match them with
// errors.Is.
//
// The unique violations are named deliberately: handing the raw pg error to the
// client would leak the constraint names and the conflicting key values.
func mapDiscountWriteError(err error) error {
	if err == nil {
		return nil
	}
	for _, ruleErr := range discountRuleErrors {
		if errors.Is(err, ruleErr) {
			return err
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errorx.HandleDBError(err, nil)
	}
	if msg := err.Error(); strings.Contains(msg, "duplicate key value") {
		switch {
		case strings.Contains(msg, "uq_account_discount_target_active"):
			return types.ErrDiscountActiveExists
		case strings.Contains(msg, "account_discounts_name_key"):
			return types.ErrDiscountNameExists
		case strings.Contains(msg, "account_discounts_no_key"):
			return types.ErrDiscountNoConflict
		}
	}
	return errorx.HandleDBError(err, nil)
}

// discountRuleErrors lists the sentinels that describe a rejected request
// rather than a database failure, so they reach the caller unwrapped by errorx.
// The overlap, status and scope ones can be produced by a store path: window,
// rate and cap validity stay the handler's job, but the scope is validated on
// the merged patch here because only the merged result can expose
// cross-dimension contradictions.
var discountRuleErrors = []error{
	types.ErrDiscountWindowOverlap,
	types.ErrDiscountStatusInvalid,
	types.ErrDiscountNotRevocable,
	types.ErrDiscountEffectScopeInvalid,
}

// lockDiscountTarget serializes discount creates and updates of one namespace
// until the transaction ends, so the window overlap check and the write that
// follows it cannot race across concurrent requests. It mirrors
// lockAdminRoleRevocation in builder/store/database/user_role.go, keyed on the
// target uuid instead of a global constant; a hashtext collision between two
// targets only serializes them spuriously, which is harmless.
func lockDiscountTarget(ctx context.Context, tx bun.Tx, targetUUID string) error {
	_, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext(?))", targetUUID)
	if err != nil {
		return fmt.Errorf("lock discount target %s: %w", targetUUID, err)
	}
	return nil
}

// Exhausted reports whether a positive cap has been fully consumed, so no
// further savings may be granted. It is a read-only convenience for display and
// for a caller deciding whether it is worth attempting an accumulation; the
// charging path is responsible for accumulating the granted savings atomically
// so the cap cannot be exceeded.
func (d AccountDiscount) Exhausted() bool {
	return d.CapAmount > 0 && d.UsedAmount >= d.CapAmount
}

// checkDiscountWindowOverlap enforces that the pending and active discounts of
// one namespace have pairwise non-overlapping validity windows, so at any
// instant at most one discount is effective. Both window ends are inclusive:
// sharing a single second is an overlap, and consecutive windows must leave at
// least one second between them. Rows of any other status hold no window and
// are ignored, and so is the row being updated (excludeID). The caller must
// hold the target's advisory lock so concurrent writes cannot both pass the
// check.
func checkDiscountWindowOverlap(ctx context.Context, tx bun.Tx, input AccountDiscount, excludeID int64) error {
	if input.Status != types.DiscountStatusPending && input.Status != types.DiscountStatusActive {
		return nil
	}
	var conflict AccountDiscount
	err := tx.NewSelect().Model(&conflict).
		Where("target_uuid = ?", input.TargetUUID).
		Where("status IN (?)", bun.In(types.DiscountEffectiveStatuses())).
		Where("start_at <= ?", input.EndAt).
		Where("end_at >= ?", input.StartAt).
		Where("id != ?", excludeID).
		OrderExpr("id").
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query overlapping discounts for target %s: %w", input.TargetUUID, err)
	}
	return fmt.Errorf("%w: target %s window [%d, %d] overlaps discount %d window [%d, %d]",
		types.ErrDiscountWindowOverlap, input.TargetUUID, input.StartAt, input.EndAt,
		conflict.ID, conflict.StartAt, conflict.EndAt)
}

// discountNoSeqStart is the first sequence of a discount code year.
const discountNoSeqStart = "000001"

// discountNoLockKey serializes discount code generation across namespaces
// ("CSGDSCNT"). The per-target lock cannot order it: two creates for different
// targets run concurrently, both read the same last row, and both derive the
// same code, leaving one to fail on the unique constraint.
const discountNoLockKey int64 = 0x4353474453434E54

// lockDiscountNoSequence takes the global transaction-scoped code generation
// lock. Callers must already hold the target lock, so the acquisition order is
// always target → code and concurrent creates of different targets cannot
// deadlock; they only serialize for the short read-and-insert of the counter.
func lockDiscountNoSequence(ctx context.Context, tx bun.Tx) error {
	_, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", discountNoLockKey)
	if err != nil {
		return fmt.Errorf("lock discount number generation: %w", err)
	}
	return nil
}

// genDiscountNo derives the next yearly discount code DS-<year>-<6-digit seq>,
// mirroring the voucher number scheme, with the sequence restarting each year.
//
// It must be called while holding lockDiscountNoSequence: the value is derived
// from the last committed row, so generators that are not serialized read the
// same row and produce the same code. The unique index on no stays as a
// last-resort backstop, but generation no longer relies on it.
func genDiscountNo(ctx context.Context, db bun.IDB) (string, error) {
	year := time.Now().Year()
	prefix := fmt.Sprintf("DS-%d-", year)

	var last AccountDiscount
	err := db.NewSelect().Model(&last).Order("id DESC").Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return prefix + discountNoSeqStart, nil
	}
	if err != nil {
		return "", fmt.Errorf("get last discount for generating discount number: %w", err)
	}

	parts := strings.Split(last.No, "-")
	if len(parts) < 3 {
		return prefix + discountNoSeqStart, nil
	}
	lastYear, convErr := strconv.Atoi(parts[1])
	if convErr != nil || lastYear != year {
		return prefix + discountNoSeqStart, nil
	}
	seq, convErr := strconv.Atoi(parts[2])
	if convErr != nil || seq < 1 {
		return prefix + discountNoSeqStart, nil
	}
	return prefix + fmt.Sprintf("%06d", seq+1), nil
}

// Revoke moves a pending or active discount to revoked. The row is locked for
// the status decision and the write, so a concurrent refresh or edit cannot
// interleave between them and revoke a row that has just become history.
func (a *accountDiscountStoreImpl) Revoke(ctx context.Context, id int64) (*AccountDiscount, error) {
	var updated AccountDiscount

	err := a.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		stored := &AccountDiscount{}
		if err := tx.NewSelect().Model(stored).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if stored.Status != types.DiscountStatusPending && stored.Status != types.DiscountStatusActive {
			return fmt.Errorf("%w: id %d is %s", types.ErrDiscountNotRevocable, id, stored.Status)
		}

		updated = *stored
		updated.Status = types.DiscountStatusRevoked
		updated.UpdatedAt = time.Now()

		res, err := tx.NewUpdate().Model(&updated).
			Column("status", "updated_at").
			WherePK().
			Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	})
	if err != nil {
		return nil, mapDiscountWriteError(err)
	}
	return &updated, nil
}

func (a *accountDiscountStoreImpl) GetByID(ctx context.Context, id int64) (*AccountDiscount, error) {
	discount := &AccountDiscount{}
	err := a.db.Core.NewSelect().Model(discount).Where("id = ?", id).Scan(ctx, discount)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("id", id))
	}
	return discount, nil
}

func (a *accountDiscountStoreImpl) List(ctx context.Context, filter types.DiscountFilter) ([]AccountDiscount, int, error) {
	var discounts []AccountDiscount
	q := a.db.Core.NewSelect().Model(&discounts)

	if len(filter.TargetType) > 0 {
		q = q.Where("target_type = ?", filter.TargetType)
	}
	if len(filter.Status) > 0 {
		q = q.Where("status = ?", filter.Status)
	}
	if len(strings.TrimSpace(filter.Search)) > 0 {
		searchPattern := "%" + strings.TrimSpace(filter.Search) + "%"
		q = q.Where("LOWER(no) LIKE LOWER(?) OR LOWER(name) LIKE LOWER(?) OR LOWER(target_name) LIKE LOWER(?)",
			searchPattern, searchPattern, searchPattern)
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, errorx.Ctx().Set("filter", filter))
	}

	// per and page are validated by the handler (per in (0,100], page >= 1),
	// so the store applies them as given rather than keeping a second copy of
	// the defaults and bounds.
	q = q.Limit(filter.Per).Offset((filter.Page - 1) * filter.Per)

	err = q.Order("id DESC").Scan(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, errorx.Ctx().Set("filter", filter))
	}

	return discounts, total, nil
}

func (a *accountDiscountStoreImpl) ListByTargetUUID(ctx context.Context, filter types.DiscountNamespaceFilter) ([]AccountDiscount, int, error) {
	var discounts []AccountDiscount
	q := a.db.Core.NewSelect().Model(&discounts)

	q = q.Where("target_uuid = ?", filter.TargetUUID)

	if len(filter.Status) > 0 {
		q = q.Where("status = ?", filter.Status)
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, errorx.Ctx().Set("filter", filter))
	}

	// per and page are validated by the handler (per in (0,100], page >= 1),
	// so the store applies them as given rather than keeping a second copy of
	// the defaults and bounds.
	q = q.Limit(filter.Per).Offset((filter.Page - 1) * filter.Per)

	err = q.Order("id DESC").Scan(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, errorx.Ctx().Set("filter", filter))
	}

	return discounts, total, nil
}

func (a *accountDiscountStoreImpl) GetEffectiveByTargetUUID(ctx context.Context, targetUUID string, at int64) (*AccountDiscount, error) {
	discount := &AccountDiscount{}
	err := a.db.Core.NewSelect().Model(discount).
		Where("target_uuid = ?", targetUUID).
		Where("status IN (?)", bun.In(types.DiscountEffectiveStatuses())).
		Where("start_at <= ?", at).
		Where("end_at >= ?", at).
		Order("id DESC").
		Limit(1).
		Scan(ctx, discount)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("target_uuid", targetUUID))
	}
	return discount, nil
}

func (a *accountDiscountStoreImpl) GetActiveByTargetUUID(ctx context.Context, targetUUID string) (*AccountDiscount, error) {
	discount := &AccountDiscount{}
	err := a.db.Core.NewSelect().Model(discount).
		Where("target_uuid = ?", targetUUID).
		Where("status = ?", types.DiscountStatusActive).
		Order("id DESC").
		Limit(1).
		Scan(ctx, discount)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("target_uuid", targetUUID))
	}
	return discount, nil
}

func (a *accountDiscountStoreImpl) RefreshStatus(ctx context.Context) error {
	return a.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := expireEndedDiscounts(ctx, tx); err != nil {
			return err
		}
		return activateStartedDiscounts(ctx, tx)
	})
}

// expireEndedDiscounts moves every active or pending discount whose window has
// closed to expired. It runs on the caller's transaction so RefreshStatus and
// Create can make the status refresh part of their own atomic unit. Expiring
// runs before activating so back-to-back windows of one namespace hand over
// without the outgoing row still holding the active slot.
func expireEndedDiscounts(ctx context.Context, tx bun.Tx) error {
	now := time.Now()
	nowUnix := now.Unix()

	for _, status := range types.DiscountEffectiveStatuses() {
		_, err := tx.NewUpdate().Model((*AccountDiscount)(nil)).
			Set("status = ?", types.DiscountStatusExpired).
			Set("updated_at = ?", now).
			Where("status = ?", status).
			Where("end_at < ?", nowUnix).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, errorx.Ctx().Set("refresh", status))
		}
	}
	return nil
}

// discountActivationSavepoint isolates the activation UPDATE inside the
// caller's transaction. A concurrent writer can still make the UPDATE violate
// uq_account_discount_target_active after the statement took its snapshot;
// without a savepoint that failure aborts the whole transaction, which would
// now also fail the Create that refreshes statuses before inserting.
const discountActivationSavepoint = "csghub_discount_activation_sp"

// runWithDiscountSavepoint runs fn in a savepoint and rolls the savepoint back
// when fn fails, so a recoverable statement failure cannot poison the caller's
// transaction. The savepoint is released on both paths.
func runWithDiscountSavepoint(ctx context.Context, tx bun.Tx, fn func(context.Context) error) error {
	if _, err := tx.NewRaw("SAVEPOINT " + discountActivationSavepoint).Exec(ctx); err != nil {
		return fmt.Errorf("create discount activation savepoint: %w", err)
	}
	if err := fn(ctx); err != nil {
		// Cleanup must run even if the caller's context was canceled.
		cleanupCtx := context.WithoutCancel(ctx)
		_, _ = tx.NewRaw("ROLLBACK TO SAVEPOINT " + discountActivationSavepoint).Exec(cleanupCtx)
		_, _ = tx.NewRaw("RELEASE SAVEPOINT " + discountActivationSavepoint).Exec(cleanupCtx)
		return err
	}
	if _, err := tx.NewRaw("RELEASE SAVEPOINT " + discountActivationSavepoint).Exec(ctx); err != nil {
		return fmt.Errorf("release discount activation savepoint: %w", err)
	}
	return nil
}

// activateStartedDiscounts promotes started pending discounts. At most one row
// per target is activated, and only when the target has no active discount, so
// two effective windows that the status path could not prevent never make the
// statement itself violate the unique index. A concurrent writer that wins the
// remaining race is absorbed inside a savepoint: the failed statement is rolled
// back without aborting the caller's transaction (RefreshStatus or Create), and
// the remaining candidates are picked up by the next refresh.
func activateStartedDiscounts(ctx context.Context, tx bun.Tx) error {
	now := time.Now()
	nowUnix := now.Unix()

	err := runWithDiscountSavepoint(ctx, tx, func(ctx context.Context) error {
		_, err := tx.NewRaw(`
			UPDATE account_discounts AS d
			SET status = ?, updated_at = ?
			WHERE d.id IN (
				SELECT DISTINCT ON (p.target_uuid) p.id
				FROM account_discounts AS p
				WHERE p.status = ?
				  AND p.start_at <= ?
				  AND p.end_at >= ?
				  AND NOT EXISTS (
					SELECT 1 FROM account_discounts AS a
					WHERE a.target_uuid = p.target_uuid AND a.status = ?
				  )
				ORDER BY p.target_uuid, p.end_at ASC, p.id ASC
			)`,
			string(types.DiscountStatusActive), now,
			string(types.DiscountStatusPending), nowUnix, nowUnix,
			string(types.DiscountStatusActive),
		).Exec(ctx)
		return err
	})
	if err != nil {
		mapped := mapDiscountWriteError(err)
		if errors.Is(mapped, types.ErrDiscountActiveExists) {
			// a concurrent writer activated this namespace first; the failed
			// statement was rolled back to the savepoint and the candidates are
			// picked up by the next refresh
			return nil
		}
		return mapped
	}
	return nil
}

// UpdateDiscountUsage accumulates the savings one statement granted to a
// discount, identified by its code. savings is a positive amount in the same
// unit as the statement value (cents), i.e. |regular_value| * (1 - rate).
//
// The increment is unconditional on purpose: the cap is enforced when the
// charge is priced, so by the time a statement is deducted the savings have
// already been granted and must be recorded, otherwise used_amount would drift
// below what the tenant actually received. A code that matches no row is
// reported and skipped rather than failing the deduction: the money movement
// itself is valid and must not be rolled back for a bookkeeping miss.
func UpdateDiscountUsage(ctx context.Context, tx bun.Tx, discountNo string, savings float64) error {
	if len(strings.TrimSpace(discountNo)) < 1 || savings <= 0 {
		return nil
	}

	res, err := tx.NewUpdate().Model((*AccountDiscount)(nil)).
		// bun's Set takes a raw SQL fragment, not a column name: "+=" is not
		// valid PostgreSQL, the accumulation has to be spelled out.
		Set("used_amount = used_amount + ?", savings).
		Set("updated_at = ?", time.Now()).
		Where("no = ?", discountNo).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, errorx.Ctx().Set("discount_no", discountNo))
	}
	if n, _ := res.RowsAffected(); n == 0 {
		slog.WarnContext(ctx, "discount usage not recorded: unknown discount code",
			slog.String("discount_no", discountNo), slog.Float64("savings", savings))
	}
	return nil
}
