package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/schema"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// UserStore persists users and loads active roles in user queries.
// Pass UserWithAdminPermissions when the caller needs administrator membership or grants.
type UserStore interface {
	// RevokeUserTokens cuts off existing JWTs and retires all personal credentials.
	RevokeUserTokens(ctx context.Context, req types.UserTokenRevocationRequest) (*types.UserTokenRevocation, error)
	// CheckTokenIdentity verifies account state and a signed issuance time against the latest cutoff.
	CheckTokenIdentity(ctx context.Context, uuid string, issuedAt int64) error
	// ChangeAccountStatus atomically records account transitions and revokes credentials on ban.
	ChangeAccountStatus(ctx context.Context, req types.ChangeUserAccountStatusReq) (*types.UserAccountStatusResult, error)
	Index(ctx context.Context, options ...types.UserQueryOption) ([]User, error)
	// SearchAdminCandidates matches administrator role recipients by username or nickname.
	SearchAdminCandidates(ctx context.Context, req types.AdminCandidateSearch) ([]types.UserChoice, int, error)
	IndexWithSearch(ctx context.Context, req types.UserListReq, options ...types.UserQueryOption) ([]User, int, error)
	// IndexAllWithSearch widens IndexWithSearch to retained soft-deleted users for administrator queries.
	IndexAllWithSearch(ctx context.Context, req types.UserListReq, options ...types.UserQueryOption) ([]User, int, error)
	// SearchByKeywordExcludingIDs searches users by name, username, or email while excluding the supplied user IDs.
	SearchByKeywordExcludingIDs(ctx context.Context, search string, excludedIDs []int64, limit int, options ...types.UserQueryOption) ([]User, error)
	FindByUsername(ctx context.Context, username string, options ...types.UserQueryOption) (User, error)
	FindByEmail(ctx context.Context, email string, options ...types.UserQueryOption) (User, error)
	// Update write the user data back to db. odlUserName should not be empty if username changed
	Update(ctx context.Context, user *User, oldUserName string) error
	// UpdateProfile writes changed profile fields and checks the exact old name for explicit renames.
	UpdateProfile(ctx context.Context, userID int64, oldUsername string, changes map[string]string) error
	// UpdateLastLogin updates only login timestamps for an active user.
	UpdateLastLogin(ctx context.Context, userID int64, loggedInAt time.Time) error
	ChangeUserName(ctx context.Context, username string, newUsername string) error
	Create(ctx context.Context, user *User, namespace *Namespace) error
	IsExist(ctx context.Context, username string) (bool, error)
	IsExistByUUID(ctx context.Context, uuid string) (bool, error)
	FindByGitAccessToken(ctx context.Context, token string, options ...types.UserQueryOption) (*User, error)
	FindByUUID(ctx context.Context, uuid string, options ...types.UserQueryOption) (*User, error)
	FindByNamespaceID(ctx context.Context, namespaceID int64) (*User, error)
	// CheckAccountIdentity checks current account state using this Store's database.
	CheckAccountIdentity(ctx context.Context, uuid string) error
	// FindActiveSessionAccount resolves the active (non-frozen) username and administrator tier
	// flags for a session subject UUID in a single query.
	FindActiveSessionAccount(ctx context.Context, uuid string) (*SessionAccount, error)
	DeleteUserAndRelations(ctx context.Context, input User, req types.CloseAccountReq) error
	CountUsers(ctx context.Context) (int, error)
	UpdateVerifyStatus(ctx context.Context, uuid string, status types.VerifyStatus) error
	UpdateLabels(ctx context.Context, uuid string, labels []string) error
	FindByUUIDs(ctx context.Context, uuids []string, options ...types.UserQueryOption) ([]*User, error)
	SoftDeleteUserAndRelations(ctx context.Context, input User, req types.CloseAccountReq) (err error)
	IndexWithDeleted(ctx context.Context, options ...types.UserQueryOption) (users []User, err error)
	FindByUsernameWithDeleted(ctx context.Context, username string, options ...types.UserQueryOption) (User, error)
	IsExistWithDeleted(ctx context.Context, username string) (bool, error)
	IsEmailExistWithDeleted(ctx context.Context, email string) (bool, error)
	IsPhoneExistWithDeleted(ctx context.Context, phoneArea, phone string) (bool, error)
	GetEmails(ctx context.Context, per, page int) ([]string, int, error)
	GetUserUUIDs(ctx context.Context, per, page int) ([]string, int, error)
	GetAdminUserUUIDs(ctx context.Context) ([]string, error)
	GetAdminEmails(ctx context.Context) ([]string, error)
	UpdatePhone(ctx context.Context, userID int64, phone string, phoneArea string) error
	IndexWithCursor(ctx context.Context, req types.UserIndexReq, options ...types.UserQueryOption) (ch chan Wrapper, err error)
	FindByID(ctx context.Context, userID int64, options ...types.UserQueryOption) (User, error)
	// FindByIDs returns active users for a set of IDs in one query.
	FindByIDs(ctx context.Context, ids []int64, options ...types.UserQueryOption) ([]User, error)
}

// Implement the UserStore interface in UserStoreImpl
type UserStoreImpl struct {
	// rebacTupleJobClient records permission changes on this Store's business transaction.
	rebacTupleJobClient         RebacTupleJobClient
	db                          *DB
	transactionCleanup          TransactionCleanup
	repositoryDeletionJobClient RepositoryDeletionJobClient
	resourceStopJobs            ResourceStopJobClient
}

// TransactionCleanup removes edition-specific user relationships inside an existing transaction.
type TransactionCleanup func(ctx context.Context, tx bun.Tx, userID int64) error

// NewUserStore creates a Store for operations that do not require permission events.
// Use the explicit job-client constructor for tuple-changing operations.
func NewUserStore() UserStore {
	return NewUserStoreWithDBAndJobClients(defaultDB, nil, nil)
}

// NewUserStoreWithDB creates a Store for operations that do not require permission events.
// Use the explicit job-client constructor for tuple-changing operations.
func NewUserStoreWithDB(db *DB) UserStore {
	return NewUserStoreWithDBAndJobClients(db, nil, nil)
}

// NewUserStoreWithDBAndDeletionJobClient creates a Store with transactional repository deletion jobs.
func NewUserStoreWithDBAndDeletionJobClient(db *DB, jobClient RepositoryDeletionJobClient) UserStore {
	return NewUserStoreWithDBCleanupAndDeletionJobClient(db, nil, jobClient)
}

// NewUserStoreWithCleanup creates a Store with an optional transactional relationship cleanup.
func NewUserStoreWithCleanup(cleanup TransactionCleanup) UserStore {
	return NewUserStoreWithDBCleanupAndDeletionJobClient(defaultDB, cleanup, nil)
}

// NewUserStoreWithDBAndCleanup creates a Store with explicit database and cleanup dependencies.
func NewUserStoreWithDBAndCleanup(db *DB, cleanup TransactionCleanup) UserStore {
	return NewUserStoreWithDBCleanupAndDeletionJobClient(db, cleanup, nil)
}

// NewUserStoreWithDBCleanupAndDeletionJobClient creates a Store with explicit transactional dependencies.
func NewUserStoreWithDBCleanupAndDeletionJobClient(db *DB, cleanup TransactionCleanup, jobClient RepositoryDeletionJobClient) UserStore {
	store := NewUserStoreWithDBAndJobClients(db, jobClient, nil).(*UserStoreImpl)
	store.transactionCleanup = cleanup
	return store
}

// NewUserStoreWithDBAndJobClients injects repository deletion and permission job producers.
func NewUserStoreWithDBAndJobClients(db *DB, deletionJobs RepositoryDeletionJobClient, tupleJobs RebacTupleJobClient) UserStore {
	return &UserStoreImpl{
		db:                          db,
		repositoryDeletionJobClient: deletionJobs,
		rebacTupleJobClient:         tupleJobs,
	}
}

// runTransactionCleanup locks the user before removing edition-specific relationships.
func (s *UserStoreImpl) runTransactionCleanup(ctx context.Context, tx bun.Tx, userID int64) error {
	if s.transactionCleanup == nil {
		return nil
	}
	var lockedUser User
	if err := tx.NewSelect().Model(&lockedUser).
		Column("id").
		WhereAllWithDeleted().
		Where("id = ?", userID).
		For("UPDATE").
		Scan(ctx); err != nil {
		return fmt.Errorf("failed to lock user %d for relationship cleanup: %w", userID, err)
	}
	if err := s.transactionCleanup(ctx, tx, userID); err != nil {
		return fmt.Errorf("failed to clean up user relationships for user %d: %w", userID, err)
	}
	return nil
}

// activeUserAdminOrganizationIDsTx discovers live admin memberships without row locks.
// The caller holds the user ReBAC lock, so membership writers cannot add new targets.
func activeUserAdminOrganizationIDsTx(ctx context.Context, tx bun.Tx, userID int64) ([]int64, error) {
	var targetOrganizationIDs []int64
	if err := tx.NewSelect().
		Model((*Member)(nil)).
		Column("member.organization_id").
		Join("JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen").
		Join("JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL").
		Where("member.user_id = ?", userID).
		Where("member.deleted_at IS NULL").
		Where("member.role IN (?, ?)", string(types.UserAdmin), "owner").
		Scan(ctx, &targetOrganizationIDs); err != nil {
		return nil, fmt.Errorf("find user administrator memberships: %w", err)
	}
	return targetOrganizationIDs, nil
}

// lockUserAdminOrganizationsTx acquires root rows before child rows in stable ID order.
// This matches hierarchy mutations and avoids holding member rows while waiting for a root.
func lockUserAdminOrganizationsTx(ctx context.Context, tx bun.Tx, organizationIDs []int64) error {
	var organizations []Organization
	if err := tx.NewSelect().Model(&organizations).WhereAllWithDeleted().
		Where("id IN (?)", bun.In(organizationIDs)).Scan(ctx); err != nil {
		return err
	}
	roots := make(map[int64]struct{})
	var childIDs []int64
	for _, organization := range organizations {
		if organization.IsHierarchical && !organization.IsRoot {
			childIDs = append(childIDs, organization.ID)
		} else {
			roots[organization.ID] = struct{}{}
		}
	}
	if len(childIDs) > 0 {
		var units []OrganizationUnit
		if err := tx.NewSelect().Model(&units).WhereAllWithDeleted().
			Where("organization_id IN (?)", bun.In(childIDs)).Scan(ctx); err != nil {
			return err
		}
		resolved := make(map[int64]bool)
		for _, unit := range units {
			if unit.RootOrganizationID != 0 {
				roots[unit.RootOrganizationID] = struct{}{}
				resolved[unit.OrganizationID] = true
			}
		}
		for _, id := range childIDs {
			if !resolved[id] {
				return fmt.Errorf("resolve organization %d root before user deletion: hierarchy mapping is missing", id)
			}
		}
	}
	rootIDs := make([]int64, 0, len(roots))
	for id := range roots {
		rootIDs = append(rootIDs, id)
	}
	slices.Sort(rootIDs)
	slices.Sort(childIDs)
	for _, ids := range [][]int64{rootIDs, childIDs} {
		if len(ids) == 0 {
			continue
		}
		var lockedIDs []int64
		query := tx.NewSelect().Model((*Organization)(nil)).Column("id").WhereAllWithDeleted().
			Where("id IN (?)", bun.In(ids)).Order("id ASC")
		if tx.Dialect().Name() == dialect.PG {
			query.For("UPDATE")
		}
		if err := query.Scan(ctx, &lockedIDs); err != nil {
			return fmt.Errorf("lock user administrator organizations: %w", err)
		}
	}
	return nil
}

// ensureUserIsNotLastOrganizationAdmin serializes administrator checks with organization writers.
// Only member rows are locked by the joined check; other administrators' user rows stay unlocked.
func (s *UserStoreImpl) ensureUserIsNotLastOrganizationAdmin(ctx context.Context, tx bun.Tx, input User) error {
	targetOrganizationIDs, err := activeUserAdminOrganizationIDsTx(ctx, tx, input.ID)
	if err != nil {
		return err
	}
	if len(targetOrganizationIDs) == 0 {
		return nil
	}
	if err := lockUserAdminOrganizationsTx(ctx, tx, targetOrganizationIDs); err != nil {
		return err
	}
	// Root/subtree deletion can finish during the wait. Recheck live memberships
	// before rejecting a user for an organization that no longer exists.
	targetOrganizationIDs, err = activeUserAdminOrganizationIDsTx(ctx, tx, input.ID)
	if err != nil {
		return err
	}
	if len(targetOrganizationIDs) == 0 {
		return nil
	}

	type organizationAdminRow struct {
		OrganizationID int64 `bun:"organization_id"`
	}
	var adminRows []organizationAdminRow
	query := tx.NewSelect().
		Model((*Member)(nil)).
		Column("member.organization_id").
		Join("JOIN users AS admin_user ON admin_user.id = member.user_id AND admin_user.deleted_at IS NULL AND NOT admin_user.login_frozen").
		Join("JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL").
		Where("member.organization_id IN (?)", bun.In(targetOrganizationIDs)).
		Where("member.deleted_at IS NULL").
		Where("member.role IN (?, ?)", string(types.UserAdmin), "owner").
		OrderExpr("member.organization_id ASC, member.user_id ASC, member.id ASC")
	if tx.Dialect().Name() == dialect.PG {
		query.For("UPDATE OF member")
	}
	if err := query.Scan(ctx, &adminRows); err != nil {
		return fmt.Errorf("lock organization administrators: %w", err)
	}

	counts := make(map[int64]int, len(targetOrganizationIDs))
	for _, row := range adminRows {
		counts[row.OrganizationID]++
	}
	seen := make(map[int64]struct{}, len(targetOrganizationIDs))
	for _, orgID := range targetOrganizationIDs {
		if _, ok := seen[orgID]; ok {
			continue
		}
		seen[orgID] = struct{}{}
		if counts[orgID] <= 1 {
			return errorx.LastOrgAdmin(
				errors.New("cannot delete the last administrator of an organization"),
				errorx.Ctx().Set("username", input.Username),
			)
		}
	}
	return nil
}

// User stores an account's profile, authoritative account state, and relationships.
type User struct {
	ID       int64  `bun:",pk,autoincrement" json:"id"`
	GitID    int64  `bun:",notnull" json:"git_id"`
	NickName string `bun:"column:name,notnull" json:"name"`
	Username string `bun:",notnull,unique" json:"username"`
	Email    string `bun:",nullzero,unique" json:"email"`
	//git password
	Password     string        `bun:",notnull" json:"-"`
	AccessTokens []AccessToken `bun:"rel:has-many,join:id=user_id"`
	// NamespaceID binds the personal namespace; zero is reserved for incomplete legacy writes.
	NamespaceID int64 `bun:",notnull,default:0" json:"-"`
	// Namespace is the personal relation; Namespaces retains the legacy creator-based collection.
	Namespace  *Namespace  `bun:"rel:belongs-to,join:namespace_id=id" json:"-"`
	Namespaces []Namespace `bun:"rel:has-many,join:id=user_id" json:"namespace"`
	// RoleAssignments contains active role memberships loaded with the user.
	RoleAssignments []UserRole `bun:"rel:has-many,join:id=user_id" json:"-"`
	// TODO:add unique index after migration
	UUID string `bun:"," json:"uuid"`
	// AccountStatus is authoritative; status history is retained for auditing only.
	AccountStatus types.AccountStatus `bun:",notnull,default:'active'" json:"account_status"`
	// StatusID identifies the effective restriction record and is nil for active accounts.
	StatusID *int64 `bun:",nullzero" json:"status_id,omitempty"`
	// user registered from default login page, from casdoor, etc. Possible values:
	//
	// - "default"
	// - "casdoor"
	RegProvider     string `bun:"," json:"reg_provider"`
	Gender          string `bun:"," json:"gender"`
	RoleMask        string `bun:"," json:"role_mask"`
	Phone           string `bun:"," json:"phone"`
	PhoneArea       string `bun:"," json:"phone_area"`
	PhoneVerified   bool   `bun:"," json:"phone_verified"`
	EmailVerified   bool   `bun:"," json:"email_verified"`
	LastLoginAt     string `bun:"," json:"last_login_at"`
	Avatar          string `bun:"," json:"avatar"`
	CompanyVerified bool   `bun:"," json:"company_verified"`
	//password for user registered without casdoor
	PasswordHash string `bun:"," json:"password_hash"`
	Homepage     string `bun:"," json:"homepage"`
	Bio          string `bun:"," json:"bio"`
	// allow user to change username once
	CanChangeUserName bool `bun:"can_change_user_name" json:"can_change_username"`

	// WechatID     string `bun:"," json:"wechat_id"`
	// GithubID     string `bun:"," json:"github_id"`
	// GitlabID     string `bun:"," json:"gitlab_id"`
	// SessionIP    string `bun:"," json:"session_ip"`
	// Nickname        string `bun:"," json:"nickname"`
	// GitToken        string `bun:"," json:"git_token"`
	// StarhubSynced   bool   `bun:"," json:"starhub_synced"`
	// GitTokenName string `bun:"," json:"git_token_name"`

	VerifyStatus types.VerifyStatus `bun:",notnull,default:'none'" json:"verify_status"` // none, pending, approved, rejected
	Labels       []string           `bun:",type:jsonb" json:"labels"`
	DeletedAt    time.Time          `bun:",soft_delete,nullzero"`
	LoginFrozen  bool               `bun:",notnull,default:false,skipupdate" json:"-"`
	RetainData   string             `bun:",nullzero" json:"retain_data"`
	Tags         []UserTag          `bun:"rel:has-many,join:id=user_id" json:"tags"`
	// MatchedTokenPermission carries the matched access_tokens.permission from FindByGitAccessToken.
	MatchedTokenPermission string `bun:"matched_token_permission,scanonly" json:"-"`

	times
}

// UserStatus records an account restriction and its revocation for auditing.
// Authentication uses User.AccountStatus rather than deriving it from this history.
type UserStatus struct {
	bun.BaseModel `bun:"table:user_status,alias:user_status"`
	ID            int64                `bun:",pk,autoincrement" json:"id"`
	UserUUID      string               `bun:",notnull" json:"user_uuid"`
	Type          types.UserStatusType `bun:",notnull" json:"type"`
	Status        bool                 `bun:",notnull" json:"status"`
	Reason        string               `bun:",notnull" json:"reason"`
	OperatorUUID  string               `bun:",notnull" json:"operator_uuid"`
	CreatedAt     time.Time            `bun:",notnull,default:current_timestamp" json:"created_at"`
	RevokedAt     *time.Time           `bun:",nullzero" json:"revoked_at,omitempty"`
	RevokeReason  string               `bun:",nullzero" json:"revoke_reason,omitempty"`
	RevokedByUUID string               `bun:",nullzero" json:"revoked_by_uuid,omitempty"`
}

// CheckAccountStatus evaluates persisted account state independently of product editions.
// Authentication callers decide whether their edition enforces this restriction.
func (u *User) CheckAccountStatus() error {
	if u == nil {
		return errorx.ErrUserNotFound
	}
	if u.AccountStatus == types.AccountStatusBanned {
		return errorx.ErrAccountBanned
	}
	return nil
}

// CheckAccountIdentity loads current state through the database injected into this Store.
// It does not cache authorization results or call the user service recursively.
// UUID is the only account identifier; an empty UUID is rejected.
func (s *UserStoreImpl) CheckAccountIdentity(ctx context.Context, uuid string) error {
	if s.db == nil {
		return fmt.Errorf("account status database is unavailable")
	}
	if uuid == "" {
		return errorx.ErrUserNotFound
	}
	u := &User{}
	if err := s.db.Core.NewSelect().Model(u).Column("account_status", "login_frozen").Where("uuid = ?", uuid).Scan(ctx); err != nil {
		return fmt.Errorf("load account status: %w", errorx.HandleDBError(err, nil))
	}
	if u.LoginFrozen {
		return errorx.ErrInvalidAuthHeader
	}
	return u.CheckAccountStatus()
}

const (
	sessionIsAdminExpr = `EXISTS (` +
		`SELECT 1 FROM user_roles AS ur ` +
		`JOIN roles AS ar ON ar.role_code = ur.role_code ` +
		`WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE` +
		`) AS is_admin`
	sessionIsSuperAdminExpr = `EXISTS (` +
		`SELECT 1 FROM user_roles AS ur ` +
		`JOIN roles AS ar ON ar.role_code = ur.role_code ` +
		`JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code ` +
		`WHERE ur.user_id = "user".id AND ur.deleted_at IS NULL AND ar.is_admin = TRUE AND arp.permission_code = ?` +
		`) AS is_super_admin`
)

// SessionAccount holds the active username and administrator tier flags for a session subject.
type SessionAccount struct {
	Username     string `bun:"username"`
	IsAdmin      bool   `bun:"is_admin"`
	IsSuperAdmin bool   `bun:"is_super_admin"`
}

// FindActiveSessionAccount resolves the active (non-frozen) username and administrator tier
// flags for a session subject UUID in a single query.
func (s *UserStoreImpl) FindActiveSessionAccount(ctx context.Context, uuid string) (*SessionAccount, error) {
	if s.db == nil {
		return nil, fmt.Errorf("user database is unavailable")
	}
	if uuid == "" {
		return nil, errorx.ErrDatabaseNoRows
	}
	var account SessionAccount
	err := s.db.Core.NewSelect().
		Model((*User)(nil)).
		Column("username").
		ColumnExpr(sessionIsAdminExpr).
		ColumnExpr(sessionIsSuperAdminExpr, string(types.AdminPermissionAll)).
		Where("uuid = ? AND NOT login_frozen", uuid).
		Scan(ctx, &account)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &account, nil
}

// ChangeAccountStatus locks the user before reading history so concurrent transitions serialize.
// Read Committed lets revocation see keys committed before the user lock was acquired.
// Bound keys are revoked and resource shutdown is queued in the same transaction as the ban.
func (s *UserStoreImpl) ChangeAccountStatus(ctx context.Context, req types.ChangeUserAccountStatusReq) (*types.UserAccountStatusResult, error) {
	if req.UserUUID == "" || req.OperatorUUID == "" || (req.AccountStatus != types.AccountStatusActive && req.AccountStatus != types.AccountStatusBanned) {
		return nil, fmt.Errorf("invalid account status transition")
	}
	var result *types.UserAccountStatusResult
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		// Take the management lock before the user row, in the same order as role revocation and deletion.
		if req.AccountStatus == types.AccountStatusBanned {
			if err := lockAdminRoleRevocation(ctx, tx); err != nil {
				return err
			}
		}
		user := &User{}
		if err := tx.NewSelect().Model(user).Column("id", "uuid", "account_status", "status_id").Where("uuid = ?", req.UserUUID).For("UPDATE").Scan(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		record, err := currentAccountBan(ctx, tx, user)
		if err != nil {
			return err
		}
		result = &types.UserAccountStatusResult{UUID: user.UUID, AccountStatus: user.AccountStatus, StatusID: user.StatusID}
		if user.AccountStatus == req.AccountStatus {
			return nil
		}
		if req.AccountStatus == types.AccountStatusBanned {
			if err := ensureOtherAccountManager(ctx, tx, user.ID); err != nil {
				return err
			}
			record = &UserStatus{UserUUID: user.UUID, Type: types.UserStatusTypeBan, Status: true, Reason: req.Reason, OperatorUUID: req.OperatorUUID}
			if _, err := tx.NewInsert().Model(record).Returning("id").Exec(ctx); err != nil {
				return fmt.Errorf("insert account ban: %w", err)
			}
			user.StatusID = &record.ID
			rev, err := revokePersonalCredentials(ctx, tx, user, req.OperatorUUID, "ban")
			if err != nil {
				return err
			}
			result.RevokedOAuthSessionIDs = rev.RevokedOAuthSessionIDs
			if err := revokeBoundOrganizationAPIKeys(ctx, tx, user.ID, 0); err != nil {
				return err
			}
		} else {
			// Reconcile accounts banned before the cutoff migration on unban.
			rev, err := revokePersonalCredentials(ctx, tx, user, req.OperatorUUID, "unban")
			if err != nil {
				return err
			}
			result.RevokedOAuthSessionIDs = rev.RevokedOAuthSessionIDs
			now := time.Now().UTC()
			if err := assertAffectedOneRow(tx.NewUpdate().Model((*UserStatus)(nil)).
				Set("status = false").Set("revoked_at = ?", now).Set("revoke_reason = ?", req.Reason).Set("revoked_by_uuid = ?", req.OperatorUUID).
				Where("id = ? AND user_uuid = ? AND type = ? AND status = true", record.ID, user.UUID, types.UserStatusTypeBan).Exec(ctx)); err != nil {
				return fmt.Errorf("revoke account ban: %w", err)
			}
			user.StatusID = nil
		}
		if err := assertAffectedOneRow(tx.NewUpdate().Model((*User)(nil)).Set("account_status = ?", req.AccountStatus).Set("status_id = ?", user.StatusID).
			Where("id = ?", user.ID).Exec(ctx)); err != nil {
			return fmt.Errorf("update account status: %w", err)
		}
		if req.AccountStatus == types.AccountStatusBanned && s.resourceStopJobs != nil {
			if err := enqueueAccountResourceStops(ctx, tx, user.UUID, record.ID, s.resourceStopJobs); err != nil {
				return fmt.Errorf("enqueue account resource stops: %w", err)
			}
		}
		result.AccountStatus = req.AccountStatus
		result.StatusID = &record.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// currentAccountBan validates the audit link under the caller's user-row lock.
// Corrupt or cross-user history is an integrity error, never an implicit unban.
func currentAccountBan(ctx context.Context, tx bun.Tx, user *User) (*UserStatus, error) {
	switch user.AccountStatus {
	case types.AccountStatusActive:
		if user.StatusID != nil {
			return nil, fmt.Errorf("active account has a restriction pointer")
		}
		exists, err := tx.NewSelect().Model((*UserStatus)(nil)).Where("user_uuid = ? AND type = ? AND status = true", user.UUID, types.UserStatusTypeBan).Exists(ctx)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, fmt.Errorf("active account has an effective ban")
		}
		return nil, nil
	case types.AccountStatusBanned:
		if user.StatusID == nil {
			return nil, fmt.Errorf("banned account has no restriction pointer")
		}
		record := &UserStatus{}
		if err := tx.NewSelect().Model(record).Where("id = ? AND user_uuid = ? AND type = ? AND status = true", *user.StatusID, user.UUID, types.UserStatusTypeBan).Scan(ctx); err != nil {
			return nil, fmt.Errorf("inconsistent account ban record: %w", err)
		}
		return record, nil
	default:
		return nil, fmt.Errorf("unsupported persisted account status %q", user.AccountStatus)
	}
}

type Wrapper struct {
	Users []User `json:"users"`
	Err   error  `json:"error"`
}

// Roles returns active role codes, including roles without administrator definitions.
// Legacy RoleMask values are not a fallback for persisted assignments.
func (u *User) Roles() []string {
	roles := make([]string, 0, len(u.RoleAssignments))
	for _, assignment := range u.RoleAssignments {
		if assignment.DeletedAt.IsZero() {
			roles = append(roles, assignment.RoleCode)
		}
	}
	return roles
}

// HasAdminRole reports active membership in any defined administrator role.
func (u *User) HasAdminRole() bool {
	if !u.DeletedAt.IsZero() {
		return false
	}
	for _, assignment := range u.RoleAssignments {
		if assignment.DeletedAt.IsZero() && assignment.Role != nil && assignment.Role.IsAdmin {
			return true
		}
	}
	return false
}

// HasSuperAdminPermission requires an active administrator role with a stored global grant.
// A role's name alone never grants global administrator access.
func (u *User) HasSuperAdminPermission() bool {
	return u.HasAdminPermission(types.AdminPermissionAll)
}

// CanAdmin reports whether the loaded active roles grant super administrator permission.
// It requires the global wildcard grant and uses the same rule as SuperAdmin responses.
func (u *User) CanAdmin() bool {
	return u.HasSuperAdminPermission()
}

// HasAdminPermission checks a requirement against preloaded role assignments and grants.
// It uses the same wildcard candidates as AdminRoleStore.HasPermission.
func (u *User) HasAdminPermission(required types.AdminPermission) bool {
	if required == types.AdminPermissionAny {
		return u.HasAdminRole()
	}
	candidates, err := adminPermissionCandidates(required)
	if err != nil || !u.DeletedAt.IsZero() {
		return false
	}
	for _, assignment := range u.RoleAssignments {
		if !assignment.DeletedAt.IsZero() || assignment.Role == nil || !assignment.Role.IsAdmin {
			continue
		}
		for _, permission := range assignment.Role.Permissions {
			if slices.Contains(candidates, string(permission.PermissionCode)) {
				return true
			}
		}
	}
	return false
}

func (u *User) SetRoles(roles []string) {
	u.RoleMask = strings.Join(roles, ",")
}

// userQueryRelations selects role codes by default and administrator grants only on request.
func userQueryRelations(options ...types.UserQueryOption) func(*bun.SelectQuery) *bun.SelectQuery {
	return func(query *bun.SelectQuery) *bun.SelectQuery {
		if slices.Contains(options, types.UserWithAdminPermissions) {
			return query.Relation("RoleAssignments.Role.Permissions")
		}
		return query.Relation("RoleAssignments")
	}
}

// Index returns active users with roles and optionally administrator grants.
func (s *UserStoreImpl) Index(ctx context.Context, options ...types.UserQueryOption) (users []User, err error) {
	err = s.db.Operator.Core.NewSelect().Model(&users).Apply(userQueryRelations(options...)).Scan(ctx)
	return users, errorx.HandleDBError(err, nil)
}

// SearchAdminCandidates projects selector fields and orders by ID for stable pagination.
func (s *UserStoreImpl) SearchAdminCandidates(ctx context.Context, req types.AdminCandidateSearch) ([]types.UserChoice, int, error) {
	choices := make([]types.UserChoice, 0)
	query := s.db.Operator.Core.NewSelect().Model((*User)(nil)).
		Column("id", "uuid", "username", "avatar").ColumnExpr("name AS nickname")
	if keyword := strings.TrimSpace(req.Search); keyword != "" {
		pattern := "%" + escapeLikePattern(strings.ToLower(keyword)) + "%"
		query.Where(`LOWER(username) LIKE ? ESCAPE '\' OR LOWER(name) LIKE ? ESCAPE '\'`, pattern, pattern)
	}
	total, err := query.Order("id ASC").Limit(req.Per).Offset((req.Page-1)*req.Per).ScanAndCount(ctx, &choices)
	return choices, total, errorx.HandleDBError(err, nil)
}

// IndexWithSearch filters and paginates active users, batch-loading role relationships for the page.
// Sorting is validated before Count or Scan, including for callers that bypass HTTP validation.
func (s *UserStoreImpl) IndexWithSearch(ctx context.Context, req types.UserListReq, options ...types.UserQueryOption) (users []User, count int, err error) {
	return s.indexUsersWithSearch(ctx, req, false, options...)
}

// IndexAllWithSearch filters and paginates all retained users, including soft-deleted users.
// It shares the list contract with IndexWithSearch and only widens the soft-delete scope.
func (s *UserStoreImpl) IndexAllWithSearch(ctx context.Context, req types.UserListReq, options ...types.UserQueryOption) (users []User, count int, err error) {
	return s.indexUsersWithSearch(ctx, req, true, options...)
}

// indexUsersWithSearch owns the shared user-list query; includeDeleted selects the soft-delete scope.
// Filters and sorting are validated before Count or Scan, including for callers that bypass HTTP validation.
func (s *UserStoreImpl) indexUsersWithSearch(ctx context.Context, req types.UserListReq, includeDeleted bool, options ...types.UserQueryOption) (users []User, count int, err error) {
	if err := req.ValidateVerifyStatus(); err != nil {
		return nil, 0, errorx.ReqParamInvalid(err, nil)
	}
	if err := req.NormalizeSort(); err != nil {
		return nil, 0, errorx.ReqParamInvalid(err, nil)
	}
	search := strings.ToLower(req.Search)
	query := s.db.Operator.Core.NewSelect().
		Model(&users).Apply(userQueryRelations(options...))
	if includeDeleted {
		query = query.WhereAllWithDeleted()
	}
	if search != "" {
		if !types.IsAdminAuthorized(ctx) {
			if req.ExactMatch {
				query.Where("LOWER(username) = ?", search)
			} else {
				query.Where("LOWER(username) LIKE ?", "%"+escapeLikePattern(search)+"%")
			}
		} else if req.ExactMatch {
			query.Where("LOWER(username) = ? OR LOWER(email) = ? OR phone = ?", strings.ToLower(search), strings.ToLower(search), search)
		} else {
			query.Where("LOWER(username) like ? OR LOWER(email) like ? OR phone like ?", fmt.Sprintf("%%%s%%", strings.ToLower(search)), fmt.Sprintf("%%%s%%", strings.ToLower(search)), fmt.Sprintf("%%%s%%", search))
		}

	}
	if req.VerifyStatus != "" {
		query.Where("verify_status = ?", req.VerifyStatus)
	}
	if len(req.Labels) != 0 {
		labelsJSON, err := json.Marshal(req.Labels)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to marshal labels: %w, %w", err, errorx.ErrInternalServerError)
		}
		query.Where("labels @> ?", string(labelsJSON))
	}
	count, err = query.Count(ctx)
	if err != nil {
		return users, count, errorx.HandleDBError(err, nil)
	}
	if req.Per <= 0 {
		req.Per = 20
	}
	if req.Page <= 0 {
		req.Page = 1
	}
	query.Order(fmt.Sprintf("%s %s", req.SortBy, req.SortOrder))
	if req.SortBy != "id" {
		// The id tiebreaker keeps LIMIT/OFFSET pages stable for rows sharing one sort value.
		query.Order(fmt.Sprintf("id %s", req.SortOrder))
	}
	query.Limit(req.Per).Offset((req.Page - 1) * req.Per)
	err = query.Scan(ctx)
	return users, count, errorx.HandleDBError(err, nil)
}

// SearchByKeywordExcludingIDs searches users by display name, username, or email.
func (s *UserStoreImpl) SearchByKeywordExcludingIDs(ctx context.Context, search string, excludedIDs []int64, limit int, options ...types.UserQueryOption) (users []User, err error) {
	if limit <= 0 {
		limit = 20
	}
	pattern := fmt.Sprintf("%%%s%%", strings.ToLower(search))
	query := s.db.Operator.Core.NewSelect().Model(&users).Apply(userQueryRelations(options...))
	if types.IsAdminAuthorized(ctx) {
		query.Where("LOWER(name) LIKE ? OR LOWER(username) LIKE ? OR LOWER(email) LIKE ?", pattern, pattern, pattern)
	} else {
		query.Where("LOWER(name) LIKE ? OR LOWER(username) LIKE ?", pattern, pattern)
	}
	if len(excludedIDs) > 0 {
		query = query.Where("id NOT IN (?)", bun.In(excludedIDs))
	}
	err = query.Order("id ASC").Limit(limit).Scan(ctx)
	return users, errorx.HandleDBError(err, nil)
}

// FindByUsername returns an active user with namespaces and role relationships.
func (s *UserStoreImpl) FindByUsername(ctx context.Context, username string, options ...types.UserQueryOption) (user User, err error) {
	user.Username = username
	err = s.db.Operator.Core.NewSelect().
		Model(&user).Relation("Namespace").Relation("Namespaces").Apply(userQueryRelations(options...)).
		Where("username = ?", username).
		Scan(ctx)
	return user, errorx.HandleDBError(err, map[string]interface{}{"username": username})
}

// FindByEmail returns an active user with role relationships by email.
func (s *UserStoreImpl) FindByEmail(ctx context.Context, email string, options ...types.UserQueryOption) (user User, err error) {
	user.Email = email
	err = s.db.Operator.Core.NewSelect().Model(&user).Apply(userQueryRelations(options...)).Where("email = ?", email).Scan(ctx)
	return user, errorx.HandleDBError(err, nil)
}

// FindByID returns an active user with role relationships by ID.
func (s *UserStoreImpl) FindByID(ctx context.Context, id int64, options ...types.UserQueryOption) (user User, err error) {
	user.ID = id
	err = s.db.Operator.Core.NewSelect().Model(&user).Apply(userQueryRelations(options...)).WherePK().Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return
}

// FindByIDs returns active users and batch-loads role relationships for a set of IDs.
func (s *UserStoreImpl) FindByIDs(ctx context.Context, ids []int64, options ...types.UserQueryOption) (users []User, err error) {
	users = make([]User, 0)
	if len(ids) == 0 {
		return users, nil
	}
	err = s.db.Operator.Core.NewSelect().Model(&users).Apply(userQueryRelations(options...)).
		Where("id IN (?)", bun.In(ids)).
		Order("id ASC").Scan(ctx)
	return users, errorx.HandleDBError(err, nil)
}

// Update persists profile changes without replacing account state or namespace bindings.
// It locks the user before the namespace, matching deletion, and keeps both changes atomic.
// Account transitions update account_status and status_id in their own transaction.
func (s *UserStoreImpl) Update(ctx context.Context, user *User, oldUserName string) (err error) {
	err = s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		err = assertAffectedOneRow(tx.NewUpdate().
			Model(user).
			ExcludeColumn("account_status", "status_id", "namespace_id").
			WherePK().
			Exec(ctx),
		)
		if err != nil {
			return fmt.Errorf("failed to change username from '%s' to '%s' in db, error:%w", oldUserName, user.Username, err)
		}
		if len(oldUserName) > 0 && oldUserName != user.Username {
			if err = assertAffectedOneRow(tx.NewUpdate().Model((*Namespace)(nil)).
				Set("path = ?", user.Username).
				Set("updated_at = now()").
				Where("id = (SELECT namespace_id FROM users WHERE id = ?)", user.ID).
				Where("user_id = ? AND namespace_type = ?", user.ID, UserNamespace).
				Exec(ctx)); err != nil {
				return fmt.Errorf("failed to change namespace from '%s' to '%s' in db, error:%w", oldUserName, user.Username, err)
			}
		}

		return nil
	})
	return errorx.HandleDBError(err, nil)
}

// UpdateProfile limits writes to supplied profile fields on active users.
// Explicit renames compare the exact old username and update only the user's active personal namespace atomically.
func (s *UserStoreImpl) UpdateProfile(ctx context.Context, userID int64, oldUsername string, changes map[string]string) error {
	if len(changes) == 0 {
		return nil
	}
	fields := make([]string, 0, len(changes))
	for field := range changes {
		switch field {
		case "username", "email", "avatar", "bio", "homepage", "name", "phone", "phone_area":
			fields = append(fields, field)
		default:
			return fmt.Errorf("unsupported profile field %q", field)
		}
	}
	slices.Sort(fields)
	newUsername, rename := changes["username"]
	if rename && (oldUsername == "" || newUsername == "" || newUsername == oldUsername) {
		return errors.New("profile rename requires distinct nonempty old and new usernames")
	}
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		query := tx.NewUpdate().Model((*User)(nil)).Where("id = ?", userID)
		for _, field := range fields {
			var value any = changes[field]
			// Preserve the email model's nullzero semantics when explicitly clearing it.
			if field == "email" && changes[field] == "" {
				value = nil
			}
			query = query.Set("? = ?", bun.Ident(field), value)
		}
		query = query.Set("updated_at = now()")
		if rename {
			query = query.Where(`username COLLATE "C" = ? COLLATE "C"`, oldUsername).
				Set("can_change_user_name = false")
		}
		if err := assertAffectedOneRow(query.Exec(ctx)); err != nil {
			return fmt.Errorf("failed to update active user profile; reload before retrying: %w", err)
		}
		if !rename {
			return nil
		}
		if err := assertAffectedOneRow(tx.NewUpdate().Model((*Namespace)(nil)).
			Set("path = ?", newUsername).
			Set("updated_at = now()").
			Where("id = (SELECT namespace_id FROM users WHERE id = ?)", userID).
			Where("user_id = ?", userID).
			Where("namespace_type = ?", "user").
			Exec(ctx)); err != nil {
			return fmt.Errorf("failed to update active personal namespace: %w", err)
		}
		return nil
	})
	return errorx.HandleDBError(err, nil)
}

// UpdateLastLogin updates only timestamps so a login cannot overwrite a concurrent profile change.
// The model's soft-delete scope excludes users deleted since the login lookup.
func (s *UserStoreImpl) UpdateLastLogin(ctx context.Context, userID int64, loggedInAt time.Time) error {
	err := assertAffectedOneRow(s.db.Operator.Core.NewUpdate().
		Model((*User)(nil)).
		Set("last_login_at = ?", loggedInAt.Format("2006-01-02 15:04:05")).
		Set("updated_at = ?", loggedInAt).
		Where("id = ?", userID).
		Exec(ctx))
	return errorx.HandleDBError(err, nil)
}

// ChangeUserName updates the user before its namespace to follow deletion's lock order.
// Namespace failures roll back both the username and the rename eligibility flag.
func (s *UserStoreImpl) ChangeUserName(ctx context.Context, username string, newUsername string) (err error) {
	err = s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		err = assertAffectedOneRow(tx.NewUpdate().
			Model((*User)(nil)).
			Where("username = ?", username).
			Set("username = ?", newUsername).
			Set("can_change_user_name = false").
			Set("updated_at = now()").
			Exec(ctx))
		if err != nil {
			return fmt.Errorf("failed to change username from '%s' to '%s' in db, error:%w", username, newUsername, err)
		}
		if err = assertAffectedOneRow(tx.NewUpdate().Model((*Namespace)(nil)).
			Set("path = ?", newUsername).
			Set("updated_at = now()").
			Where("id = (SELECT namespace_id FROM users WHERE username = ? AND deleted_at IS NULL)", newUsername).
			Where("user_id = (SELECT id FROM users WHERE username = ? AND deleted_at IS NULL)", newUsername).
			Where("namespace_type = ?", UserNamespace).
			Exec(ctx)); err != nil {
			return fmt.Errorf("failed to change namespace from '%s' to '%s' in db, error:%w", username, newUsername, err)
		}
		return nil
	})
	return errorx.HandleDBError(err, nil)
}

// Create commits the user, its namespace binding and the permission event together.
// Zero is only an intermediate namespace ID inside this transaction.
func (s *UserStoreImpl) Create(ctx context.Context, user *User, namespace *Namespace) (err error) {
	if user == nil || namespace == nil || user.NamespaceID != 0 {
		return fmt.Errorf("a new user and an unbound personal namespace are required")
	}
	err = s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err = assertAffectedOneRow(tx.NewInsert().Model(user).Exec(ctx)); err != nil {
			return err
		}
		// Check after the unique user insert: if it waited for a concurrent purge,
		// this read sees the denial committed alongside the deletion.
		if user.RegProvider != "" {
			closed, err := closedSSOSubjectQuery(tx, user.RegProvider, user.UUID).Exists(ctx)
			if err != nil {
				return err
			}
			if closed {
				return errorx.ErrForbidden
			}
		}
		namespace.UserID = user.ID
		namespace.NamespaceType = UserNamespace
		if err = assertAffectedOneRow(tx.NewInsert().Model(namespace).Exec(ctx)); err != nil {
			return err
		}
		if err = assertAffectedOneRow(tx.NewUpdate().Model((*User)(nil)).
			Set("namespace_id = ?", namespace.ID).Where("id = ? AND namespace_id = 0", user.ID).Exec(ctx)); err != nil {
			return fmt.Errorf("link personal namespace: %w", err)
		}
		return s.enqueueUserCreationTx(ctx, tx, *user, *namespace)
	})
	if err == nil {
		user.NamespaceID = namespace.ID
		user.Namespace = namespace
	}
	return errorx.HandleDBError(err, nil)
}

func (s *UserStoreImpl) IsExist(ctx context.Context, username string) (exists bool, err error) {
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model((*User)(nil)).
		Where("username =?", username).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

func (s *UserStoreImpl) IsExistWithDeleted(ctx context.Context, username string) (exists bool, err error) {
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model((*User)(nil)).
		WhereAllWithDeleted().
		Where("username =?", username).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

// IsEmailExistWithDeleted reports whether any user, including soft-deleted
// ones, already owns the email. The email column carries a unique index, so
// a taken address also breaks the local-user sync for casdoor sign-ups.
func (s *UserStoreImpl) IsEmailExistWithDeleted(ctx context.Context, email string) (exists bool, err error) {
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model((*User)(nil)).
		WhereAllWithDeleted().
		Where("email =?", email).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

// IsPhoneExistWithDeleted reports whether any user, including soft-deleted
// ones, already owns the phone area and number combination. The phone pair
// has no unique index; the check exists to keep one phone tied to a single
// account, matching casdoor's own sign-up duplicate check.
func (s *UserStoreImpl) IsPhoneExistWithDeleted(ctx context.Context, phoneArea, phone string) (exists bool, err error) {
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model((*User)(nil)).
		WhereAllWithDeleted().
		Where("phone_area =?", phoneArea).
		Where("phone =?", phone).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

func (s *UserStoreImpl) IsExistByUUID(ctx context.Context, uuid string) (exists bool, err error) {
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model((*User)(nil)).
		Where("uuid =?", uuid).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

// FindByGitAccessToken retrieves an active user, roles, and matched token permission through a current, non-deleted Git token.
func (s *UserStoreImpl) FindByGitAccessToken(ctx context.Context, token string, options ...types.UserQueryOption) (*User, error) {
	digests, err := CredentialLookupHashes(token)
	if err != nil {
		return nil, err
	}
	predicate, predicateArgs := credentialLookupPredicate("t.", digests)
	var user User
	err = s.db.Operator.Core.NewSelect().
		Model(&user).
		ColumnExpr(`"user".*`).
		ColumnExpr(`COALESCE(t.permission, '') AS matched_token_permission`).
		Apply(userQueryRelations(options...)).
		Join(`JOIN access_tokens AS t ON t.user_id = "user".id`).
		Where(`NOT "user".login_frozen`).
		Where("t.deleted_at IS NULL").
		Where(predicate+" and t.is_active = true and (t.expired_at is null or t.expired_at > CURRENT_TIMESTAMP) and t.app = 'git'", predicateArgs...).
		Scan(ctx)
	// Distinguish an invalidated local Git credential from a mirror or remote
	// token. Only the latter may continue to the separate provider gate.
	if errors.Is(err, sql.ErrNoRows) {
		known, lookupErr := s.db.Core.NewSelect().TableExpr("access_tokens AS t").
			Where(predicate, predicateArgs...).Where("t.app = 'git'").Exists(ctx)
		if lookupErr != nil {
			return nil, errorx.HandleDBError(lookupErr, nil)
		}
		if known {
			return nil, errorx.ErrInvalidAuthHeader
		}
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &user, nil
}

// FindByUUID returns an active user with namespaces and role relationships by UUID.
func (s *UserStoreImpl) FindByUUID(ctx context.Context, uuid string, options ...types.UserQueryOption) (*User, error) {
	var user User
	err := s.db.Operator.Core.NewSelect().
		Model(&user).Relation("Namespace").Relation("Namespaces").Apply(userQueryRelations(options...)).
		Where(`"user".uuid = ?`, uuid).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &user, nil
}

func (s *UserStoreImpl) GetActiveUserCount(ctx context.Context) (int, error) {
	count, err := s.db.Operator.Core.
		NewSelect().
		Model(&User{}).
		Count(ctx)
	return count, errorx.HandleDBError(err, nil)
}

// DeleteUserAndRelations protects active administrators and records permission cleanup before permanent deletion.
func (s *UserStoreImpl) DeleteUserAndRelations(ctx context.Context, input User, req types.CloseAccountReq) error {
	return s.deleteUserAndRelations(ctx, input, req, schema.QueryWithArgs{})
}

// External subject identifiers are scoped to their provider.
func closedSSODigest(provider, uuid string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(provider+"\x00"+uuid)))
}

func closedSSOSubjectQuery(db bun.IDB, provider, uuid string) *bun.SelectQuery {
	return db.NewSelect().Table("closed_sso_subjects").Where("digest = ?", closedSSODigest(provider, uuid))
}

var errClosureNotDue = errors.New("account closure retention has not expired")

func (s *UserStoreImpl) deleteUserAndRelations(ctx context.Context, input User, req types.CloseAccountReq, expiry schema.QueryWithArgs) (err error) {
	expiredOnly := !expiry.IsZero()
	exists, err := s.IsExistWithDeleted(ctx, input.Username)
	if err != nil {
		return fmt.Errorf("error checking if user exists: %v", err)
	}
	if !exists {
		return errorx.ErrDatabaseNoRows
	}

	err = s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var events []types.RebacTuple
		if err := s.collectUserDeletionTx(ctx, tx, input.ID, &events); err != nil {
			return err
		}
		if err := s.runTransactionCleanup(ctx, tx, input.ID); err != nil {
			return err
		}
		if err := s.ensureUserIsNotLastOrganizationAdmin(ctx, tx, input); err != nil {
			return err
		}
		if expiredOnly {
			var closed User
			err := tx.NewSelect().Model(&closed).Column("uuid", "reg_provider").
				WhereAllWithDeleted().Where("id = ? AND uuid = ? AND username = ?", input.ID, input.UUID, input.Username).Where("?", expiry).Scan(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return errClosureNotDue
			}
			if err != nil {
				return err
			}
			if closed.RegProvider != "" {
				_, err = tx.ExecContext(ctx, "INSERT INTO closed_sso_subjects (digest) VALUES (?) ON CONFLICT DO NOTHING", closedSSODigest(closed.RegProvider, closed.UUID))
				if err != nil {
					return err
				}
			}
		}
		if !req.Repository {
			if err := lockAndSoftDeleteUserRepositoryNamespace(ctx, tx, input.ID); err != nil {
				return err
			}
			var repoIDs []int64
			repos := tx.NewSelect().Column("id").Model(&Repository{})
			if expiredOnly {
				// Keep the locked personal namespace eligible after its soft deletion.
				owner := tx.NewSelect().Model((*Namespace)(nil)).WhereAllWithDeleted().ColumnExpr("1").
					Where(namespaceMatchesPath, bun.Safe("regexp_replace(repository.path, '/[^/]+$', '')")).
					Where("namespace.user_id = ? AND namespace.namespace_type = ?", input.ID, UserNamespace).
					Where("NOT EXISTS (SELECT 1 FROM namespaces AS active WHERE active.path = namespace.path AND active.deleted_at IS NULL)")
				repos.Where("strpos(path, '/') > 0 AND EXISTS (?)", owner).
					Order("id ASC").For("UPDATE")
			} else {
				repos.Where("user_id = ?", input.ID)
			}
			if err := repos.Scan(ctx, &repoIDs); err != nil {
				return fmt.Errorf("failed to get user repo ids: %v", err)
			}
			if _, err := deleteRepositoriesByIDs(ctx, tx, repoIDs, s.repositoryDeletionJobClient, &events); err != nil {
				return fmt.Errorf("failed to delete user repositories for user ID %d: %w", input.ID, err)
			}
		}

		// Match organization deletion's member-before-key lock order. The user
		// ReBAC lock still prevents concurrent bound-key creation and membership writes.
		if _, err := tx.NewDelete().Model(&Member{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user members for user ID %d: %v", input.ID, err)
		}
		if err := revokeBoundOrganizationAPIKeys(ctx, tx, input.ID, 0); err != nil {
			return err
		}

		// Keep the user row until repository jobs and bound-key revocation have
		// resolved its stable UUID.
		if err = assertAffectedOneRow(tx.NewDelete().Model(&input).Where("id = ?", input.ID).ForceDelete().Exec(ctx)); err != nil {
			return fmt.Errorf("failed to delete user %d: %v", input.ID, err)
		}

		if !req.Discussion {
			// Delete user's discussions
			if _, err := tx.NewDelete().Model(&Discussion{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
				return fmt.Errorf("failed to delete user discussions for user ID %d: %v", input.ID, err)
			}

			// Delete user's comments
			if _, err := tx.NewDelete().Model(&Comment{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
				return fmt.Errorf("failed to delete user discussions for user ID %d: %v", input.ID, err)
			}
		}
		// Bound organization keys are revoked by the bound user's lifecycle.
		tokens := tx.NewDelete().Model(&AccessToken{}).Where("user_id = ? AND bound_user_uuid IS NULL", input.ID)
		if expiredOnly {
			tokens.Where("NOT ("+organizationAPIKeyPredicate+")", types.AccessTokenAppAIGateway, OrgNamespace)
		}
		if _, err := tokens.ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user access tokens for user ID %d: %v", input.ID, err)
		}
		// Delete user's account_sync_quota
		if _, err := tx.NewDelete().Model(&AccountSyncQuota{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user account sync quotas for user ID %d: %v", input.ID, err)
		}
		// Delete user's ssh keys
		if _, err := tx.NewDelete().Model(&SSHKey{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user ssh keys for user ID %d: %v", input.ID, err)
		}
		// Delete user's user likes
		if _, err := tx.NewDelete().Model(&UserLike{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user likes for user ID %d: %v", input.ID, err)
		}
		// Delete user's prompt conversations
		if _, err := tx.NewDelete().Model(&PromptConversation{}).Where("user_id = ?", input.ID).ForceDelete().Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user prompt conversations for user ID %d:  %v", input.ID, err)
		}

		return enqueueRebacTuple(ctx, tx, s.rebacTupleJobClient, events...)
	})
	return errorx.HandleDBError(err, nil)
}

// lockAndSoftDeleteUserRepositoryNamespace serializes repository creation and
// ownership transfer with permanent user deletion. The tombstone is retained
// so a writer that was waiting on the namespace lock cannot create an orphan
// after the user row has been removed.
func lockAndSoftDeleteUserRepositoryNamespace(ctx context.Context, tx bun.Tx, userID int64) error {
	var namespace Namespace
	query := tx.NewSelect().Model(&namespace).WhereAllWithDeleted().
		Where("id = (SELECT namespace_id FROM users WHERE id = ?)", userID).
		Where("user_id = ? AND namespace_type = ?", userID, UserNamespace).
		Limit(1)
	if tx.Dialect().Name() == dialect.PG {
		query.For("UPDATE")
	}
	if err := query.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lock user repository namespace for user ID %d: %w", userID, err)
	}
	if !namespace.DeletedAt.IsZero() {
		return nil
	}
	if err := assertAffectedOneRow(tx.NewDelete().Model(&namespace).WherePK().Exec(ctx)); err != nil {
		return fmt.Errorf("soft-delete user repository namespace for user ID %d: %w", userID, err)
	}
	return nil
}

// CountUsers counts users whose personal namespace is not mirrored, i.e.
// users created by normal registration rather than imported via multi-sync.
// It joins the user's personal namespace (namespace_type = user) and excludes
// mirrored ones (see component/multi_sync.go createUser), so the license
// "users in subscription" metric reflects real local accounts only.
func (s *UserStoreImpl) CountUsers(ctx context.Context) (int, error) {
	var users []User
	q := s.db.Operator.Core.NewSelect().Model(&users).
		Join(fmt.Sprintf(`JOIN namespaces AS ns ON ns.user_id = "user".id AND ns.namespace_type = '%s' AND ns.deleted_at IS NULL`, UserNamespace)).
		Where("ns.mirrored = false")
	count, err := q.Count(ctx)
	if err != nil {
		return 0, errorx.HandleDBError(err, nil)
	}
	return count, nil
}

// UpdateVerifyStatus mirrors manual decisions without overwriting a newer external result.
// Locking the user before rereading the verification avoids stale cross-table snapshots.
func (s *UserStoreImpl) UpdateVerifyStatus(ctx context.Context, uuid string, status types.VerifyStatus) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var id int64
		if err := tx.NewSelect().Table("users").Column("id").Where("uuid = ?", uuid).For("UPDATE").Scan(ctx, &id); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		record := new(UserVerify)
		err := tx.NewSelect().Model(record).Where("uuid = ?", uuid).Scan(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && (record.Provider != "manual" || record.Status != status) {
			return nil
		}
		_, err = tx.NewUpdate().Table("users").Set("verify_status = ?", status).Where("uuid = ?", uuid).Exec(ctx)
		return errorx.HandleDBError(err, nil)
	})
}

func (s *UserStoreImpl) UpdateLabels(ctx context.Context, uuid string, labels []string) error {
	err := assertAffectedOneRow(s.db.Operator.Core.NewUpdate().
		Model((*User)(nil)).
		Where("uuid = ?", uuid).
		Set("labels = ?", labels).
		Exec(ctx))

	return errorx.HandleDBError(err, nil)
}

// FindByUUIDs batch-loads active users, namespaces, and role relationships for UUIDs.
func (s *UserStoreImpl) FindByUUIDs(ctx context.Context, uuids []string, options ...types.UserQueryOption) ([]*User, error) {
	var users []*User
	if len(uuids) == 0 {
		return users, nil
	}

	err := s.db.Operator.Core.NewSelect().
		Model(&users).Relation("Namespace").Relation("Namespaces").Apply(userQueryRelations(options...)).
		Where(`"user".uuid IN (?)`, bun.In(uuids)).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	return users, nil
}

// IndexWithDeleted includes deleted users while loading only active role assignments.
func (s *UserStoreImpl) IndexWithDeleted(ctx context.Context, options ...types.UserQueryOption) (users []User, err error) {
	err = s.db.Operator.Core.NewSelect().Model(&users).Apply(userQueryRelations(options...)).WhereAllWithDeleted().Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return
}

// SoftDeleteUserAndRelations protects active administrators and durably records permission removal before account closure.
func (s *UserStoreImpl) SoftDeleteUserAndRelations(ctx context.Context, input User, req types.CloseAccountReq) (err error) {
	exists, err := s.IsExist(ctx, input.Username)
	if err != nil {
		return fmt.Errorf("error checking if user exists: %w", err)
	}
	if !exists {
		return errorx.ErrDatabaseNoRows
	}
	err = s.db.Operator.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var events []types.RebacTuple
		if err := s.collectUserDeletionTx(ctx, tx, input.ID, &events); err != nil {
			return err
		}
		if err := s.runTransactionCleanup(ctx, tx, input.ID); err != nil {
			return err
		}
		if err := s.ensureUserIsNotLastOrganizationAdmin(ctx, tx, input); err != nil {
			return err
		}
		if req.Repository {
			if err := s.softDeleteUserRepositoriesTx(ctx, tx, input.ID, &events); err != nil {
				return err
			}
		}
		// Update user retained data.
		mReq, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("failed to marshal close account request: %w", err)
		}
		if err = assertAffectedOneRow(tx.NewUpdate().Model(&input).Where("id = ?", input.ID).Set("retain_data = ?", string(mReq)).Exec(ctx)); err != nil {
			return fmt.Errorf("failed to update user retain_data: %w", err)
		}

		// Delete user
		if err = assertAffectedOneRow(tx.NewDelete().Model(&input).Where("id = ?", input.ID).Exec(ctx)); err != nil {
			return fmt.Errorf("failed to delete user %d: %v", input.ID, err)
		}

		if req.Discussion {
			// Delete user's discussions
			if _, err := tx.NewDelete().Model(&Discussion{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
				return fmt.Errorf("failed to delete user discussions for user ID %d: %v", input.ID, err)
			}

			// Delete user's comments
			if _, err := tx.NewDelete().Model(&Comment{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
				return fmt.Errorf("failed to delete user discussions for user ID %d: %v", input.ID, err)
			}
		}

		// Delete user's lfs locks
		if _, err := tx.NewDelete().Model(&LfsLock{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user lfs locks for user ID %d:  %v", input.ID, err)
		}

		// Delete user's namespace
		if _, err := tx.NewDelete().Model(&Namespace{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user namespaces for user ID %d:  %v", input.ID, err)
		}

		// Acquire member rows before key rows, matching organization deletion.
		// The retained user row remains available to resolve the binding UUID.
		if _, err := tx.NewDelete().Model(&Member{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user members for user ID %d: %v", input.ID, err)
		}
		if err := revokeBoundOrganizationAPIKeys(ctx, tx, input.ID, 0); err != nil {
			return err
		}

		// Preserve organization keys whose binding belongs to a different member.
		if _, err := tx.NewDelete().Model(&AccessToken{}).Where("user_id = ? AND bound_user_uuid IS NULL", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user access tokens for user ID %d: %v", input.ID, err)
		}

		// Delete user's ssh keys
		if _, err := tx.NewDelete().Model(&SSHKey{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user ssh keys for user ID %d: %v", input.ID, err)
		}
		// Delete user's user likes
		if _, err := tx.NewDelete().Model(&UserLike{}).Where("user_id = ?", input.ID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete user likes for user ID %d: %v", input.ID, err)
		}
		return enqueueRebacTuple(ctx, tx, s.rebacTupleJobClient, events...)
	})

	return errorx.HandleDBError(err, nil)
}

// FindByUsernameWithDeleted includes deleted users while loading active role assignments.
func (s *UserStoreImpl) FindByUsernameWithDeleted(ctx context.Context, username string, options ...types.UserQueryOption) (user User, err error) {
	user.Username = username
	err = s.db.Operator.Core.NewSelect().Model(&user).Apply(userQueryRelations(options...)).WhereAllWithDeleted().Where("username = ?", username).Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return
}

// GetEmails retrieves all user emails from the database.
func (s *UserStoreImpl) GetEmails(ctx context.Context, per, page int) (emails []string, count int, err error) {
	query := s.db.Operator.Core.NewSelect().
		Model((*User)(nil)).
		Column("email").
		Where("email IS NOT NULL AND email != ''")
	count, err = query.Count(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count emails: %w", err)
	}
	query = query.Order("id ASC").Limit(per).Offset((page - 1) * per)
	err = query.Scan(ctx, &emails)
	if err != nil {
		err = errorx.HandleDBError(err, nil)
		return nil, 0, fmt.Errorf("failed to get user emails: %w", err)
	}
	return
}

func (s *UserStoreImpl) GetUserUUIDs(ctx context.Context, per, page int) (uuids []string, count int, err error) {
	query := s.db.Operator.Core.NewSelect().
		Model((*User)(nil)).
		Column("uuid").
		Where("uuid IS NOT NULL AND uuid != ''")
	count, err = query.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	query = query.Order("id ASC").Limit(per).Offset((page - 1) * per)
	err = query.Scan(ctx, &uuids)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return uuids, count, nil
}

// GetAdminUserUUIDs returns active super administrators with a nonempty UUID.
func (s *UserStoreImpl) GetAdminUserUUIDs(ctx context.Context) ([]string, error) {
	adminUUIDs := make([]string, 0)
	err := s.db.Operator.Core.NewSelect().
		Model((*User)(nil)).
		Column("uuid").
		Where("uuid IS NOT NULL AND uuid != ''").
		Where("EXISTS (?)", s.db.Operator.Core.NewSelect().Model((*UserRole)(nil)).
			ColumnExpr("1").
			Join("JOIN roles AS ar ON ar.role_code = ur.role_code").
			Where("ar.is_admin = ?", true).
			Join("JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code").
			Where("ur.user_id = ?", bun.Ident("user.id")).
			Where("arp.permission_code = ?", types.AdminPermissionAll)).
		Scan(ctx, &adminUUIDs)
	return adminUUIDs, errorx.HandleDBError(err, nil)
}

// GetAdminEmails returns active super administrators with a nonempty email.
func (s *UserStoreImpl) GetAdminEmails(ctx context.Context) ([]string, error) {
	adminEmails := make([]string, 0)
	err := s.db.Operator.Core.NewSelect().
		Model((*User)(nil)).
		Column("email").
		Where("email IS NOT NULL AND email != ''").
		Where("EXISTS (?)", s.db.Operator.Core.NewSelect().Model((*UserRole)(nil)).
			ColumnExpr("1").
			Join("JOIN roles AS ar ON ar.role_code = ur.role_code").
			Where("ar.is_admin = ?", true).
			Join("JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code").
			Where("ur.user_id = ?", bun.Ident("user.id")).
			Where("arp.permission_code = ?", types.AdminPermissionAll)).
		Scan(ctx, &adminEmails)
	return adminEmails, errorx.HandleDBError(err, nil)
}

func (s *UserStoreImpl) UpdatePhone(ctx context.Context, userID int64, phone string, phoneArea string) error {
	_, err := s.db.Operator.Core.
		NewUpdate().
		Model(&User{}).
		Set("phone = ?", phone).
		Set("phone_area = ?", phoneArea).
		Where("id = ?", userID).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// IndexWithCursor exports active users in batches with their role relationships.
func (s *UserStoreImpl) IndexWithCursor(ctx context.Context, req types.UserIndexReq, options ...types.UserQueryOption) (chan Wrapper, error) {
	batchSize := req.Per
	if batchSize == 0 {
		batchSize = 100
	}

	result := make(chan Wrapper)
	go func() {
		defer close(result)
		err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
			query := tx.Core.NewSelect().Model(&User{})
			if req.Search != "" {
				query.Where("LOWER(username) like ? OR LOWER(email) like ? OR phone like ?",
					fmt.Sprintf("%%%s%%", strings.ToLower(req.Search)),
					fmt.Sprintf("%%%s%%", strings.ToLower(req.Search)),
					fmt.Sprintf("%%%s%%", req.Search),
				)
			}

			if req.VerifyStatus != "" {
				query.Where("verify_status = ?", req.VerifyStatus)
			}

			if len(req.Labels) != 0 {
				labelsJSON, err := json.Marshal(req.Labels)
				if err != nil {
					return fmt.Errorf("failed to marshal labels: %w, %w", err, errorx.ErrInternalServerError)
				}
				query.Where("labels @> ?", string(labelsJSON))
			}
			query.Order("id ASC")

			sqlStr := query.String()
			if _, err := tx.Core.ExecContext(ctx, fmt.Sprintf("DECLARE user_cursor CURSOR WITH HOLD FOR %s", sqlStr)); err != nil {
				slog.Error("failed to declare user cursor", "error", err)
				return errorx.ErrInternalServerError
			}

			for {
				select {
				case <-ctx.Done():
					return nil
				default:
				}
				rows, err := tx.Core.QueryContext(ctx, fmt.Sprintf("FETCH FORWARD %d FROM user_cursor", batchSize))
				if err != nil {
					return err
				}

				var batch []User
				if err := s.db.BunDB.ScanRows(ctx, rows, &batch); err != nil {
					return err
				}

				if len(batch) == 0 {
					break
				}
				if err := loadUserRoleAssignments(ctx, tx.Core, batch, options...); err != nil {
					return err
				}

				result <- Wrapper{Users: batch}
			}

			if _, err := tx.Core.ExecContext(ctx, `CLOSE user_cursor`); err != nil {
				return err
			}

			return nil
		})

		if err != nil {
			slog.Error("failed to index users with cursor", "error", err)
			result <- Wrapper{Err: err}
		}
	}()

	return result, nil
}

// loadUserRoleAssignments batch-loads active roles and optional grants for raw cursor results.
func loadUserRoleAssignments(ctx context.Context, db bun.IDB, users []User, options ...types.UserQueryOption) error {
	if len(users) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(users))
	indexes := make(map[int64]int, len(users))
	for i := range users {
		ids = append(ids, users[i].ID)
		indexes[users[i].ID] = i
		users[i].RoleAssignments = nil
	}
	var assignments []UserRole
	query := db.NewSelect().Model(&assignments)
	if slices.Contains(options, types.UserWithAdminPermissions) {
		query.Relation("Role.Permissions")
	}
	if err := query.Where("ur.user_id IN (?)", bun.In(ids)).Order("ur.id ASC").Scan(ctx); err != nil {
		return fmt.Errorf("load user role assignments: %w", err)
	}
	for _, assignment := range assignments {
		index := indexes[assignment.UserID]
		users[index].RoleAssignments = append(users[index].RoleAssignments, assignment)
	}
	return nil
}

// lockUserRepositorySnapshotTx locks namespaces before repository rows, matching
// repository creation and transfer. Recheck paths after waiting rather than taking
// an additional namespace lock out of order when a concurrent transfer changed one.
func lockUserRepositorySnapshotTx(ctx context.Context, tx bun.Tx, userID int64) ([]Repository, error) {
	var namespaces []Namespace
	if err := tx.NewSelect().Model(&namespaces).Where("user_id = ?", userID).Scan(ctx); err != nil {
		return nil, err
	}
	var repositories []Repository
	if err := tx.NewSelect().Model(&repositories).Where("user_id = ?", userID).Scan(ctx); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(namespaces)+len(repositories))
	for _, ns := range namespaces {
		paths = append(paths, ns.Path)
	}
	for _, repo := range repositories {
		path, _ := repo.NamespaceAndName()
		paths = append(paths, path)
	}
	locked := make(map[string]bool, len(paths))
	for _, path := range canonicalNamespaceLockOrder(paths) {
		key := strings.ToLower(path)
		if locked[key] {
			continue
		}
		var ns Namespace
		query := tx.NewSelect().Model(&ns).WhereAllWithDeleted().
			Where("LOWER(path) = LOWER(?)", path).
			OrderExpr("deleted_at IS NULL DESC").OrderExpr("(path = ?) DESC", path).
			Order("id ASC").Limit(1)
		if tx.Dialect().Name() == dialect.PG {
			query.For("UPDATE")
		}
		if err := query.Scan(ctx); err != nil {
			return nil, fmt.Errorf("lock repository namespace %q for user deletion: %w", path, err)
		}
		locked[key] = true
	}
	query := tx.NewSelect().Model(&repositories).Where("user_id = ?", userID).Order("id ASC")
	if tx.Dialect().Name() == dialect.PG {
		query.For("UPDATE")
	}
	if err := query.Scan(ctx); err != nil {
		return nil, err
	}
	for _, repo := range repositories {
		path, _ := repo.NamespaceAndName()
		if !locked[strings.ToLower(path)] {
			return nil, fmt.Errorf("repository namespace changed concurrently during user deletion; retry the operation")
		}
	}
	return repositories, nil
}

// softDeleteUserRepositoriesTx uses one locked snapshot for SQL deletion and
// permission cleanup. Resolve ownership before the user and namespaces disappear.
// The caller must hold the user ReBAC lock and finish administrator checks first.
func (s *UserStoreImpl) softDeleteUserRepositoriesTx(ctx context.Context, tx bun.Tx, userID int64, events *[]types.RebacTuple) error {
	repositories, err := lockUserRepositorySnapshotTx(ctx, tx, userID)
	if err != nil {
		return err
	}
	if len(repositories) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(repositories))
	var relationships []rebac.Relationship
	for _, repo := range repositories {
		owner, err := repositoryOwnerTx(ctx, tx, repo)
		if err != nil {
			return err
		}
		ids = append(ids, repo.ID)
		relationships = append(relationships, repositoryOwnerDeletes(owner)...)
	}
	if _, err := tx.NewDelete().Model((*Repository)(nil)).Where("id IN (?)", bun.In(ids)).Exec(ctx); err != nil {
		return fmt.Errorf("soft-delete snapshotted user repositories: %w", err)
	}
	*events = append(*events, types.NewRebacTuple("user.repositories.delete", types.TupleOperation{Delete: true, Relationships: relationships}))
	return nil
}

// collectUserDeletionTx protects administrators and snapshots account permissions
// before their source rows disappear. Repository cleanup records its own events.
func (s *UserStoreImpl) collectUserDeletionTx(ctx context.Context, tx bun.Tx, userID int64, events *[]types.RebacTuple) error {
	// Serialize grants and memberships before administrator protection locks the user row.
	if err := lockUserRebacTx(ctx, tx, userID); err != nil {
		return err
	}
	if err := protectAdministratorFromUserDeletion(ctx, tx, userID); err != nil {
		return err
	}
	var user User
	if err := tx.NewSelect().Model(&user).WhereAllWithDeleted().Where("id = ?", userID).Scan(ctx); err != nil {
		return err
	}
	relationships := []rebac.Relationship{{Subject: rebac.UserSubject(user.UUID), Relation: rebac.RelationOwner, Object: rebac.UserObject(user.UUID)}}
	var namespaces []Namespace
	if err := tx.NewSelect().Model(&namespaces).WhereAllWithDeleted().Where("user_id = ? AND namespace_type = ?", userID, UserNamespace).Scan(ctx); err != nil {
		return err
	}
	for _, namespace := range namespaces {
		relationships = append(relationships, namespaceTuple(namespace, user.UUID))
	}
	var memberships []Member
	if err := tx.NewSelect().Model(&memberships).Relation("Organization").Where("member.user_id = ?", userID).Scan(ctx); err != nil {
		return err
	}
	for _, membership := range memberships {
		if membership.Organization == nil {
			continue
		}
		ops, err := memberTupleOperations(membership.Organization.UUID.String(), user.UUID, "")
		if err != nil {
			return err
		}
		relationships = append(relationships, ops[0].Relationships...)
	}

	if err := s.collectUserDirectGrantsTx(ctx, tx, userID, events); err != nil {
		return err
	}
	*events = append(*events, types.NewRebacTuple("user.delete", types.TupleOperation{Delete: true, Relationships: relationships}))
	return nil
}

// collectUserDirectGrantsTx deletes persisted grants and saves their immutable tuples.
func (s *UserStoreImpl) collectUserDirectGrantsTx(ctx context.Context, tx bun.Tx, userID int64, events *[]types.RebacTuple) error {
	var grants []RepositoryAuthorization
	if err := tx.NewSelect().Model(&grants).Where("subject_type = ? AND subject_id = ?", types.RepoAuthSubjectUser, userID).Scan(ctx); err != nil {
		return err
	}
	if len(grants) == 0 {
		return nil
	}
	var relationships []rebac.Relationship
	for _, grant := range grants {
		r, err := authorizationTuple(grant)
		if err != nil {
			return err
		}
		relationships = append(relationships, r)
	}
	if _, err := tx.NewDelete().Model((*RepositoryAuthorization)(nil)).Where("subject_type = ? AND subject_id = ?", types.RepoAuthSubjectUser, userID).Exec(ctx); err != nil {
		return err
	}
	*events = append(*events, types.NewRebacTuple("user.direct_grants.delete", types.TupleOperation{Delete: true, Relationships: relationships}))
	return nil
}

// enqueueUserCreationTx binds personal namespace and account ownership to creation.
func (s *UserStoreImpl) enqueueUserCreationTx(ctx context.Context, tx bun.Tx, user User, namespace Namespace) error {
	return enqueueRebacTuple(ctx, tx, s.rebacTupleJobClient, types.NewRebacTuple("user.create", types.TupleOperation{Relationships: []rebac.Relationship{
		namespaceTuple(namespace, user.UUID),
		{Subject: rebac.UserSubject(user.UUID), Relation: rebac.RelationOwner, Object: rebac.UserObject(user.UUID)},
	}}))
}

// WithResourceStopJobs attaches the transactional shutdown producer during Store construction.
func WithResourceStopJobs(store UserStore, jobs ResourceStopJobClient) UserStore {
	concrete := store.(*UserStoreImpl)
	concrete.resourceStopJobs = jobs
	return concrete
}

func (s *UserStoreImpl) FindByNamespaceID(ctx context.Context, namespaceID int64) (*User, error) {
	var user User
	err := s.db.Operator.Core.NewSelect().
		Model(&user).
		Where("namespace_id = ?", namespaceID).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("namespace_id", namespaceID))
	}
	return &user, nil
}
