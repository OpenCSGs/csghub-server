package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// InstanceShare stores a direct share grant for one personal private instance.
type InstanceShare struct {
	bun.BaseModel `bun:"table:instance_shares,alias:instance_share"`

	ID              int64                         `bun:",pk,autoincrement" json:"id"`
	InstanceType    types.InstanceShareType       `bun:",notnull" json:"instance_type"`
	InstanceID      int64                         `bun:",notnull" json:"instance_id"`
	OwnerUserID     int64                         `bun:",notnull" json:"owner_user_id"`
	GranteeUserID   int64                         `bun:",notnull" json:"grantee_user_id"`
	GranteeUserUUID string                        `bun:",notnull" json:"grantee_user_uuid"`
	Permission      types.InstanceSharePermission `bun:",notnull" json:"permission"`
	Status          types.InstanceShareStatus     `bun:",notnull" json:"status"`
	ExpiresAt       *time.Time                    `bun:",nullzero" json:"expires_at"`
	RevokedAt       *time.Time                    `bun:",nullzero" json:"revoked_at"`
	RevokedReason   string                        `bun:",notnull,default:''" json:"revoked_reason"`
	CreatedBy       int64                         `bun:",notnull" json:"created_by"`
	// Grantee carries the locked grantee profile loaded inside mutation transactions
	// (e.g., UpdateExpiry) so callers do not re-query users after committing.
	Grantee *User `bun:"-" json:"-"`
	times
}

// InstanceShareHistory stores an immutable audit entry for private instance share mutations.
type InstanceShareHistory struct {
	bun.BaseModel `bun:"table:instance_share_histories,alias:instance_share_history"`

	ID               int64                           `bun:",pk,autoincrement" json:"id"`
	ShareID          int64                           `bun:",notnull" json:"share_id"`
	InstanceType     types.InstanceShareType         `bun:",notnull" json:"instance_type"`
	InstanceID       int64                           `bun:",notnull" json:"instance_id"`
	GranteeUserID    int64                           `bun:",notnull" json:"grantee_user_id"`
	GranteeUsername  string                          `bun:",notnull" json:"grantee_username"`
	EventType        types.InstanceShareEventType    `bun:",notnull" json:"event_type"`
	OperatorType     types.InstanceShareOperatorType `bun:",notnull" json:"operator_type"`
	OperatorUserID   *int64                          `bun:",nullzero" json:"operator_user_id"`
	OperatorName     string                          `bun:",notnull,default:''" json:"operator_name"`
	PrevExpiresAt    *time.Time                      `bun:",nullzero" json:"prev_expires_at"`
	PrevNeverExpires bool                            `bun:",notnull,default:false" json:"prev_never_expires"`
	NextExpiresAt    *time.Time                      `bun:",nullzero" json:"next_expires_at"`
	NextNeverExpires bool                            `bun:",notnull,default:false" json:"next_never_expires"`
	ResultNote       string                          `bun:",notnull,default:''" json:"result_note"`
	CreatedAt        time.Time                       `bun:",nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// InstanceShareKey identifies one logical instance.
type InstanceShareKey struct {
	InstanceType types.InstanceShareType
	InstanceID   int64
}

func (k InstanceShareKey) valid() bool {
	return k.InstanceType.IsValid() && k.InstanceID > 0
}

// InstanceShareCreateInput groups parameters for creating an active share grant and its history entry.
// Now is optional for deterministic tests; leave zero in production so the store samples UTC time
// after acquiring the row lock.
type InstanceShareCreateInput struct {
	Share           *InstanceShare
	GranteeUsername string
	OperatorName    string
	Now             time.Time
}

// InstanceShareUpdateExpiryInput groups parameters for updating an active share grant's expiration.
// Now is optional for deterministic tests; leave zero in production so the store samples UTC time
// after acquiring the row lock.
type InstanceShareUpdateExpiryInput struct {
	ShareID        int64
	Key            InstanceShareKey
	NewExpiresAt   *time.Time
	OperatorUserID int64
	OperatorName   string
	Now            time.Time
}

// InstanceShareRevokeInput groups parameters for revoking an active share grant.
// Now is optional for deterministic tests; leave zero in production so the store samples UTC time
// after acquiring the row lock.
type InstanceShareRevokeInput struct {
	ShareID        int64
	Key            InstanceShareKey
	OperatorUserID int64
	OperatorName   string
	Now            time.Time
}

// InstanceShareStore persists private instance share grants and immutable audit history.
type InstanceShareStore interface {
	Create(ctx context.Context, input InstanceShareCreateInput) (*InstanceShare, error)
	UpdateExpiry(ctx context.Context, input InstanceShareUpdateExpiryInput) (*InstanceShare, error)
	Revoke(ctx context.Context, input InstanceShareRevokeInput) error
	FindLatestForGrantee(ctx context.Context, key InstanceShareKey, granteeUserID int64, now time.Time) (*InstanceShare, error)
	ListActive(ctx context.Context, key InstanceShareKey, per, page int, now time.Time) ([]InstanceShare, int, error)
	ListHistory(ctx context.Context, key InstanceShareKey, per, page int, now time.Time) ([]InstanceShareHistory, int, error)
	InvalidateByInstance(ctx context.Context, key InstanceShareKey, reason string, now time.Time) error
}

type instanceShareStoreImpl struct {
	db      *DB
	nowFunc func() time.Time
}

func NewInstanceShareStore() InstanceShareStore {
	return NewInstanceShareStoreWithDB(defaultDB)
}

func NewInstanceShareStoreWithDB(db *DB) InstanceShareStore {
	return NewInstanceShareStoreWithDBAndClock(db, nil)
}

// NewInstanceShareStoreWithDBAndClock constructs an InstanceShareStore with an optional clock source
// sampled after acquiring mutation row locks.
func NewInstanceShareStoreWithDBAndClock(db *DB, nowFunc func() time.Time) InstanceShareStore {
	return &instanceShareStoreImpl{db: db, nowFunc: nowFunc}
}

func (s *instanceShareStoreImpl) resolveMutationNow(inputNow time.Time) time.Time {
	if s.nowFunc != nil {
		return s.nowFunc().UTC()
	}
	if !inputNow.IsZero() {
		return inputNow.UTC()
	}
	return time.Now().UTC()
}

func (s *instanceShareStoreImpl) Create(ctx context.Context, input InstanceShareCreateInput) (*InstanceShare, error) {
	if input.Share == nil || !input.Share.InstanceType.IsValid() || input.Share.InstanceID <= 0 || input.Share.GranteeUserID <= 0 {
		return nil, errorx.ErrReqParamInvalid
	}
	key := InstanceShareKey{InstanceType: input.Share.InstanceType, InstanceID: input.Share.InstanceID}
	var created InstanceShare

	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Lock in canonical order (instance -> active share(s) -> grantee user) across Create and
		// UpdateExpiry to avoid lock-order inversion deadlocks with concurrent mutations.
		if err := lockInstanceForShareTx(ctx, tx, key, true); err != nil {
			return err
		}
		activeShares, err := lockActiveSharesForGranteeTx(ctx, tx, key, input.Share.GranteeUserID)
		if err != nil {
			return err
		}
		grantee, err := lockGranteeUserForShareTx(ctx, tx, input.Share.GranteeUserID)
		if err != nil {
			return err
		}
		// Sample time only after holding all locks so shares that expired before or while
		// waiting on the grantee user lock are settled without re-acquiring share row locks.
		now := s.resolveMutationNow(input.Now)
		expiredShares, liveShare := partitionActiveSharesByExpiry(activeShares, now)
		if liveShare != nil {
			return errorx.InstanceShareAlreadyExists(errorx.Ctx().Set("share_id", liveShare.ID))
		}
		if err := expireLockedSharesTx(ctx, tx, expiredShares, now, grantee.Username); err != nil {
			return err
		}

		created = *input.Share
		created.Status = types.InstanceShareStatusActive
		created.RevokedAt = nil
		created.RevokedReason = ""
		created.CreatedAt = now
		created.UpdatedAt = now
		if _, err := tx.NewInsert().Model(&created).Exec(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}

		opID := created.CreatedBy
		return insertShareHistoryTx(ctx, tx, &created, shareHistoryParams{
			granteeUsername:  input.GranteeUsername,
			eventType:        types.InstanceShareEventGrant,
			operatorType:     types.InstanceShareOperatorUser,
			operatorUserID:   &opID,
			operatorName:     input.OperatorName,
			nextExpiresAt:    created.ExpiresAt,
			nextNeverExpires: created.ExpiresAt == nil,
			createdAt:        now,
		})
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *instanceShareStoreImpl) UpdateExpiry(ctx context.Context, input InstanceShareUpdateExpiryInput) (*InstanceShare, error) {
	if input.ShareID <= 0 || !input.Key.valid() {
		return nil, errorx.ErrReqParamInvalid
	}
	var (
		updated        InstanceShare
		returnNotFound bool
	)

	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		current, _, err := s.loadAndLockShareForMutationTx(ctx, tx, input.ShareID, input.Key, true, input.Now)
		if err != nil {
			return err
		}
		if current.Status != types.InstanceShareStatusActive {
			// Commit any lazy expiration settlement performed by loadAndLockShareForMutationTx
			// before returning ErrInstanceShareNotFound.
			returnNotFound = true
			return nil
		}
		grantee, err := lockGranteeUserForShareTx(ctx, tx, current.GranteeUserID)
		if err != nil {
			return err
		}
		// Re-sample time after acquiring the grantee row lock: if lock wait crossed
		// expires_at, settle the already-locked share as expired and commit the expire audit
		// without re-acquiring share row locks after the user lock.
		now := s.resolveMutationNow(input.Now)
		if current.ExpiresAt != nil && !current.ExpiresAt.After(now) {
			if err := expireLockedSharesTx(ctx, tx, []InstanceShare{*current}, now, grantee.Username); err != nil {
				return err
			}
			returnNotFound = true
			return nil
		}

		if _, err := tx.NewUpdate().Model((*InstanceShare)(nil)).
			Set("expires_at = ?", input.NewExpiresAt).
			Set("updated_at = ?", now).
			Where("id = ? AND status = ?", current.ID, types.InstanceShareStatusActive).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}

		updated = *current
		updated.ExpiresAt = input.NewExpiresAt
		updated.UpdatedAt = now
		updated.Grantee = &grantee

		opID := input.OperatorUserID
		return insertShareHistoryTx(ctx, tx, current, shareHistoryParams{
			granteeUsername:  grantee.Username,
			eventType:        types.InstanceShareEventUpdateExpiry,
			operatorType:     types.InstanceShareOperatorUser,
			operatorUserID:   &opID,
			operatorName:     input.OperatorName,
			prevExpiresAt:    current.ExpiresAt,
			prevNeverExpires: current.ExpiresAt == nil,
			nextExpiresAt:    input.NewExpiresAt,
			nextNeverExpires: input.NewExpiresAt == nil,
			createdAt:        now,
		})
	})
	if err != nil {
		return nil, err
	}
	if returnNotFound {
		return nil, errorx.ErrInstanceShareNotFound
	}
	return &updated, nil
}

func (s *instanceShareStoreImpl) Revoke(ctx context.Context, input InstanceShareRevokeInput) error {
	if input.ShareID <= 0 || !input.Key.valid() {
		return errorx.ErrReqParamInvalid
	}
	var returnNotFound bool

	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		current, now, err := s.loadAndLockShareForMutationTx(ctx, tx, input.ShareID, input.Key, false, input.Now)
		if err != nil {
			return err
		}
		if current.Status == types.InstanceShareStatusRevoked {
			return nil
		}
		if current.Status != types.InstanceShareStatusActive {
			// Commit any lazy expiration settlement performed by loadAndLockShareForMutationTx
			// before returning ErrInstanceShareNotFound.
			returnNotFound = true
			return nil
		}

		res, err := tx.NewUpdate().Model((*InstanceShare)(nil)).
			Set("status = ?", types.InstanceShareStatusRevoked).
			Set("revoked_at = ?", now).
			Set("revoked_reason = ?", types.InstanceShareReasonOwnerRevoke).
			Set("updated_at = ?", now).
			Where("id = ? AND status = ?", current.ID, types.InstanceShareStatusActive).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return nil
		}

		opID := input.OperatorUserID
		return insertShareHistoryTx(ctx, tx, current, shareHistoryParams{
			eventType:        types.InstanceShareEventRevoke,
			operatorType:     types.InstanceShareOperatorUser,
			operatorUserID:   &opID,
			operatorName:     input.OperatorName,
			prevExpiresAt:    current.ExpiresAt,
			prevNeverExpires: current.ExpiresAt == nil,
			resultNote:       types.InstanceShareReasonOwnerRevoke,
			createdAt:        now,
		})
	})
	if err != nil {
		return err
	}
	if returnNotFound {
		return errorx.ErrInstanceShareNotFound
	}
	return nil
}

func (s *instanceShareStoreImpl) FindLatestForGrantee(ctx context.Context, key InstanceShareKey, granteeUserID int64, now time.Time) (*InstanceShare, error) {
	if !key.valid() || granteeUserID <= 0 {
		return nil, errorx.ErrReqParamInvalid
	}
	if err := s.settleExpiredShares(ctx, &key, granteeUserID, normalizeShareTime(now)); err != nil {
		return nil, err
	}
	var share InstanceShare
	err := s.db.Operator.Core.NewSelect().Model(&share).
		Where("instance_type = ? AND instance_id = ? AND grantee_user_id = ?", key.InstanceType, key.InstanceID, granteeUserID).
		Order("id DESC").Limit(1).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &share, nil
}

func (s *instanceShareStoreImpl) ListActive(ctx context.Context, key InstanceShareKey, per, page int, now time.Time) ([]InstanceShare, int, error) {
	if !key.valid() {
		return nil, 0, errorx.ErrReqParamInvalid
	}
	per, page = normalizeSharePagination(per, page)
	if err := s.settleExpiredShares(ctx, &key, 0, normalizeShareTime(now)); err != nil {
		return nil, 0, err
	}
	items := make([]InstanceShare, 0)
	query := s.db.Operator.Core.NewSelect().Model(&items).
		Where(`instance_type = ? AND instance_id = ? AND status = ? AND EXISTS (
			SELECT 1 FROM users WHERE users.id = instance_share.grantee_user_id AND users.deleted_at IS NULL
		)`, key.InstanceType, key.InstanceID, types.InstanceShareStatusActive)
	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	if err := query.Order("id DESC").Limit(per).Offset((page - 1) * per).Scan(ctx); err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return items, total, nil
}

func (s *instanceShareStoreImpl) ListHistory(ctx context.Context, key InstanceShareKey, per, page int, now time.Time) ([]InstanceShareHistory, int, error) {
	if !key.valid() {
		return nil, 0, errorx.ErrReqParamInvalid
	}
	per, page = normalizeSharePagination(per, page)
	if err := s.settleExpiredShares(ctx, &key, 0, normalizeShareTime(now)); err != nil {
		return nil, 0, err
	}
	items := make([]InstanceShareHistory, 0)
	query := s.db.Operator.Core.NewSelect().Model(&items).
		Where("instance_type = ? AND instance_id = ?", key.InstanceType, key.InstanceID)
	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	if err := query.Order("created_at DESC", "id DESC").Limit(per).Offset((page - 1) * per).Scan(ctx); err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return items, total, nil
}

func (s *instanceShareStoreImpl) InvalidateByInstance(ctx context.Context, key InstanceShareKey, reason string, now time.Time) error {
	if !key.valid() {
		return errorx.ErrReqParamInvalid
	}
	now = normalizeShareTime(now)
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return autoRevokeSharesTx(ctx, tx, &key, 0, reason, now)
	})
}

func (s *instanceShareStoreImpl) settleExpiredShares(ctx context.Context, key *InstanceShareKey, granteeUserID int64, now time.Time) error {
	q := applyShareScope(s.db.Operator.Core.NewSelect().Model((*InstanceShare)(nil)), key, granteeUserID).
		Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", types.InstanceShareStatusActive, now)
	exists, err := q.Exists(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if !exists {
		return nil
	}
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return settleExpiredSharesTx(ctx, tx, key, granteeUserID, now)
	})
}

func settleExpiredSharesTx(ctx context.Context, tx bun.Tx, key *InstanceShareKey, granteeUserID int64, now time.Time) error {
	return transitionActiveSharesTx(ctx, tx, shareTransitionSpec{
		key:           key,
		granteeUserID: granteeUserID,
		onlyExpiredAt: &now,
		targetStatus:  types.InstanceShareStatusExpired,
		eventType:     types.InstanceShareEventExpire,
		reason:        types.InstanceShareReasonExpired,
		useExpiryTime: true,
		now:           now,
	})
}

func autoRevokeSharesTx(ctx context.Context, tx bun.Tx, key *InstanceShareKey, granteeUserID int64, reason string, now time.Time) error {
	if err := settleExpiredSharesTx(ctx, tx, key, granteeUserID, now); err != nil {
		return err
	}
	return transitionActiveSharesTx(ctx, tx, shareTransitionSpec{
		key:           key,
		granteeUserID: granteeUserID,
		targetStatus:  types.InstanceShareStatusAutoRevoked,
		eventType:     types.InstanceShareEventAutoRevoke,
		reason:        reason,
		now:           now,
	})
}

type shareTransitionSpec struct {
	key             *InstanceShareKey
	granteeUserID   int64
	granteeUsername string
	onlyExpiredAt   *time.Time
	targetStatus    types.InstanceShareStatus
	eventType       types.InstanceShareEventType
	reason          string
	useExpiryTime   bool
	now             time.Time
}

func transitionActiveSharesTx(ctx context.Context, tx bun.Tx, spec shareTransitionSpec) error {
	var shares []InstanceShare
	q := applyShareScope(tx.NewSelect().Model(&shares), spec.key, spec.granteeUserID).
		Where("status = ?", types.InstanceShareStatusActive).
		Order("id ASC")
	if spec.onlyExpiredAt != nil {
		q = q.Where("expires_at IS NOT NULL AND expires_at <= ?", *spec.onlyExpiredAt)
	}
	if err := lockForPG(tx, q, "UPDATE").Scan(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return applyShareTransitionsTx(ctx, tx, shares, spec)
}

func expireLockedSharesTx(ctx context.Context, tx bun.Tx, shares []InstanceShare, now time.Time, granteeUsername string) error {
	if len(shares) == 0 {
		return nil
	}
	return applyShareTransitionsTx(ctx, tx, shares, shareTransitionSpec{
		granteeUsername: granteeUsername,
		targetStatus:    types.InstanceShareStatusExpired,
		eventType:       types.InstanceShareEventExpire,
		reason:          types.InstanceShareReasonExpired,
		useExpiryTime:   true,
		now:             now,
	})
}

func lockActiveSharesForGranteeTx(ctx context.Context, tx bun.Tx, key InstanceShareKey, granteeUserID int64) ([]InstanceShare, error) {
	var shares []InstanceShare
	q := applyShareScope(tx.NewSelect().Model(&shares), &key, granteeUserID).
		Where("status = ?", types.InstanceShareStatusActive).
		Order("id ASC")
	if err := lockForPG(tx, q, "UPDATE").Scan(ctx); err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return shares, nil
}

func partitionActiveSharesByExpiry(shares []InstanceShare, now time.Time) (expired []InstanceShare, live *InstanceShare) {
	for i := range shares {
		if shares[i].ExpiresAt != nil && !shares[i].ExpiresAt.After(now) {
			expired = append(expired, shares[i])
		} else if live == nil {
			live = &shares[i]
		}
	}
	return expired, live
}

func applyShareTransitionsTx(ctx context.Context, tx bun.Tx, shares []InstanceShare, spec shareTransitionSpec) error {
	for i := range shares {
		share := &shares[i]
		eventAt := spec.now
		if spec.useExpiryTime && share.ExpiresAt != nil {
			eventAt = *share.ExpiresAt
		}
		res, err := tx.NewUpdate().Model((*InstanceShare)(nil)).
			Set("status = ?", spec.targetStatus).
			Set("revoked_at = ?", eventAt).
			Set("revoked_reason = ?", spec.reason).
			Set("updated_at = ?", spec.now).
			Where("id = ? AND status = ?", share.ID, types.InstanceShareStatusActive).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			continue
		}
		if err := insertShareHistoryTx(ctx, tx, share, shareHistoryParams{
			granteeUsername:  spec.granteeUsername,
			eventType:        spec.eventType,
			operatorType:     types.InstanceShareOperatorSystem,
			operatorName:     "system",
			prevExpiresAt:    share.ExpiresAt,
			prevNeverExpires: !spec.useExpiryTime && share.ExpiresAt == nil,
			resultNote:       spec.reason,
			createdAt:        eventAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

type shareHistoryParams struct {
	granteeUsername  string
	eventType        types.InstanceShareEventType
	operatorType     types.InstanceShareOperatorType
	operatorUserID   *int64
	operatorName     string
	prevExpiresAt    *time.Time
	prevNeverExpires bool
	nextExpiresAt    *time.Time
	nextNeverExpires bool
	resultNote       string
	createdAt        time.Time
}

func insertShareHistoryTx(ctx context.Context, tx bun.Tx, share *InstanceShare, p shareHistoryParams) error {
	username := p.granteeUsername
	if username == "" {
		username = lookupUsernameTx(ctx, tx, share.GranteeUserID)
	}
	history := &InstanceShareHistory{
		ShareID:          share.ID,
		InstanceType:     share.InstanceType,
		InstanceID:       share.InstanceID,
		GranteeUserID:    share.GranteeUserID,
		GranteeUsername:  username,
		EventType:        p.eventType,
		OperatorType:     p.operatorType,
		OperatorUserID:   p.operatorUserID,
		OperatorName:     p.operatorName,
		PrevExpiresAt:    p.prevExpiresAt,
		PrevNeverExpires: p.prevNeverExpires,
		NextExpiresAt:    p.nextExpiresAt,
		NextNeverExpires: p.nextNeverExpires,
		ResultNote:       p.resultNote,
		CreatedAt:        p.createdAt,
	}
	if _, err := tx.NewInsert().Model(history).Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func (s *instanceShareStoreImpl) loadAndLockShareForMutationTx(
	ctx context.Context,
	tx bun.Tx,
	shareID int64,
	key InstanceShareKey,
	lockInstance bool,
	inputNow time.Time,
) (*InstanceShare, time.Time, error) {
	if lockInstance {
		if err := lockInstanceForShareTx(ctx, tx, key, false); err != nil {
			return nil, time.Time{}, err
		}
	}
	initial, err := selectShareForInstanceTx(ctx, tx, shareID, key, true)
	if err != nil {
		return nil, time.Time{}, err
	}
	// Sample current time only after acquiring the share row lock so transactions that
	// waited across expires_at settle the share as expired instead of extending or revoking it.
	now := s.resolveMutationNow(inputNow)
	if err := settleExpiredSharesTx(ctx, tx, &key, initial.GranteeUserID, now); err != nil {
		return nil, time.Time{}, err
	}
	current, err := selectShareForInstanceTx(ctx, tx, shareID, key, false)
	if err != nil {
		return nil, time.Time{}, err
	}
	return current, now, nil
}

func selectShareForInstanceTx(ctx context.Context, tx bun.Tx, shareID int64, key InstanceShareKey, forUpdate bool) (*InstanceShare, error) {
	var share InstanceShare
	q := tx.NewSelect().Model(&share).
		Where("id = ? AND instance_type = ? AND instance_id = ?", shareID, key.InstanceType, key.InstanceID).
		Limit(1)
	if forUpdate {
		q = lockForPG(tx, q, "UPDATE")
	}
	if err := q.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrInstanceShareNotFound
		}
		return nil, errorx.HandleDBError(err, nil)
	}
	return &share, nil
}

func lockGranteeUserForShareTx(ctx context.Context, tx bun.Tx, userID int64) (User, error) {
	var user User
	q := tx.NewSelect().Model(&user).
		Column("id", "username", "name", "avatar", "account_status").
		Where("id = ? AND deleted_at IS NULL", userID)
	// Use FOR SHARE (not FOR KEY SHARE) so PG conflicts with FOR NO KEY UPDATE on account_status.
	if err := lockForPG(tx, q, "SHARE").Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, errorx.ErrInstanceShareGranteeInvalid
		}
		return User{}, errorx.HandleDBError(err, nil)
	}
	if user.AccountStatus != types.AccountStatusActive {
		return User{}, errorx.ErrInstanceShareGranteeInvalid
	}
	return user, nil
}

func lockInstanceForShareTx(ctx context.Context, tx bun.Tx, key InstanceShareKey, requirePrivate bool) error {
	switch key.InstanceType {
	case types.InstanceShareTypeSpace:
		var repositoryID int64
		q := tx.NewSelect().Model((*Space)(nil)).Column("repository_id").Where("id = ?", key.InstanceID)
		if err := lockForPG(tx, q, "UPDATE").Scan(ctx, &repositoryID); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if !requirePrivate {
			return nil
		}
		var isPrivate bool
		repoQuery := tx.NewSelect().Table("repositories").Column("private").Where("id = ?", repositoryID)
		// Use FOR SHARE (not FOR KEY SHARE) so PG conflicts with FOR NO KEY UPDATE on repositories.private.
		if err := lockForPG(tx, repoQuery, "SHARE").Scan(ctx, &isPrivate); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if !isPrivate {
			return errorx.ErrInstanceShareRequiresPrivate
		}
		return nil
	case types.InstanceShareTypeEndpoint, types.InstanceShareTypeFinetune, types.InstanceShareTypeNotebook:
		var secureLevel int
		q := tx.NewSelect().Model((*Deploy)(nil)).Column("secure_level").
			Where("id = ? AND type = ? AND status != ?", key.InstanceID, deployTypeForShareType(key.InstanceType), deploycommon.Deleted)
		if err := lockForPG(tx, q, "UPDATE").Scan(ctx, &secureLevel); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if requirePrivate && secureLevel == types.EndpointPublic {
			return errorx.ErrInstanceShareRequiresPrivate
		}
		return nil
	default:
		return errorx.ErrReqParamInvalid
	}
}

func applyShareScope(q *bun.SelectQuery, key *InstanceShareKey, granteeUserID int64) *bun.SelectQuery {
	if key != nil {
		q = q.Where("instance_type = ? AND instance_id = ?", key.InstanceType, key.InstanceID)
	}
	if granteeUserID > 0 {
		q = q.Where("grantee_user_id = ?", granteeUserID)
	}
	return q
}

func lockForPG(tx bun.Tx, q *bun.SelectQuery, mode string) *bun.SelectQuery {
	if tx.Dialect().Name() == dialect.PG {
		return q.For(mode)
	}
	return q
}

func deployTypeForShareType(t types.InstanceShareType) int {
	switch t {
	case types.InstanceShareTypeEndpoint:
		return types.InferenceType
	case types.InstanceShareTypeFinetune:
		return types.FinetuneType
	case types.InstanceShareTypeNotebook:
		return types.NotebookType
	default:
		return -1
	}
}

func lookupUsernameTx(ctx context.Context, tx bun.Tx, userID int64) string {
	var username string
	if err := tx.NewSelect().Model((*User)(nil)).WhereAllWithDeleted().
		Column("username").Where("id = ?", userID).Limit(1).Scan(ctx, &username); err == nil {
		return username
	}
	return ""
}

func normalizeShareTime(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func normalizeSharePagination(per, page int) (int, int) {
	if per <= 0 {
		per = 20
	}
	if per > 50 {
		per = 50
	}
	if page <= 0 {
		page = 1
	}
	return per, page
}

var _ InstanceShareStore = (*instanceShareStoreImpl)(nil)
