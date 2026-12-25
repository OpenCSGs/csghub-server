package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/builder/accounting"
	"opencsg.com/csghub-server/builder/analytics"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	rebacfactory "opencsg.com/csghub-server/builder/rebac/factory"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
	"opencsg.com/csghub-server/common/utils/common"
)

const GitalyRepoNotFoundErr = "rpc error: code = NotFound desc = repository does not exist"

type userComponentImpl struct {
	userStore database.UserStore
	orgStore  database.OrgStore
	nsStore   database.NamespaceStore
	repo      database.RepoStore
	ds        database.DeployTaskStore
	ams       database.AccountMeteringStore
	asqs      database.AccountSyncQuotaStore
	aus       database.AccountUserStore
	audit     database.AuditLogStore

	agentInstanceStore    database.AgentInstanceStore
	latestDeployBySvcName database.LatestDeployBySvcNameStore

	gs         gitserver.GitServer
	jwtc       JwtComponent
	tokenc     AccessTokenComponent
	userPhonec UserPhoneComponent

	classifySSOSigninError func(context.Context, *rpc.SSOUserInfo, error) error

	// casc      *casdoorsdk.Client
	// casConfig *casdoorsdk.AuthConfig
	sso    rpc.SSOInterface
	once   *sync.Once
	sfnode *snowflake.Node
	config *config.Config

	cache           cache.RedisClient
	notificationSvc rpc.NotificationSvcClient
	ts              database.TagStore
	uts             database.UserTagStore
	acctClient      accounting.AccountingClient
	analytics       analytics.Publisher
	userEdition
	// rebac synchronizes the user's personal namespace ownership tuple.
	rebac                    rebac.Authorizer
	repositoryAuthorizations database.RepositoryAuthorizationStore
	oauthStore               database.OAuthStore
}

type UserComponent interface {
	// RevokeTokens invalidates the account's credentials without suspending it.
	RevokeTokens(context.Context, types.UserTokenRevocationRequest) (*types.UserTokenRevocation, error)
	// SyncCasdoorFreeze applies a verified remote freeze through the normal ban operation.
	SyncCasdoorFreeze(context.Context, types.UserTokenRevocationRequest) (*types.CasdoorFreezeResult, error)
	// ChangeAccountStatus performs an authorized administrator account transition.
	ChangeAccountStatus(context.Context, types.ChangeUserAccountStatusReq) (*types.UserAccountStatusResult, error)
	// ChangeUserName(ctx context.Context, oldUserName, newUserName, opUser string) error
	UpdateByUUID(ctx context.Context, req *types.UpdateUserRequest) error
	// Update(ctx context.Context, req *types.UpdateUserRequest, opUser string) error
	Delete(ctx context.Context, operator, username string) error
	// GetInternal get *full* user info by username or uuid
	//
	// should only be called by other *internal* services
	GetInternal(ctx context.Context, userNameOrUUID string, useUUID bool) (*types.User, error)
	Get(ctx context.Context, userNameOrUUID, visitorName string, useUUID bool) (*types.User, error)
	CheckOperatorAndUser(ctx context.Context, operator, username string) (bool, error)
	// CheckIfUserIsLastOrgAdmin reports whether the user is the only active administrator of any organization.
	CheckIfUserIsLastOrgAdmin(ctx context.Context, userName string) (bool, error)
	CheckIfUserHasRunningOrBuildingDeployments(ctx context.Context, userName string) (bool, error)
	CheckIfUserHasBills(ctx context.Context, userName string) (bool, error)
	Index(ctx context.Context, req types.UserListReq) ([]*types.User, int, error)
	// IndexAll returns all retained users, including soft-deleted users. Admin authorization is required.
	IndexAll(ctx context.Context, req types.UserListReq) ([]*types.User, int, error)
	// SearchAdminCandidates matches administrator role recipients by username or nickname.
	SearchAdminCandidates(ctx context.Context, req types.AdminCandidateSearch) ([]types.UserChoice, int, error)
	// UserChoices returns minimal user candidates after route-level submodule authorization.
	UserChoices(ctx context.Context, req types.UserListReq) ([]types.UserChoice, int, error)
	// UserChoice resolves a voucher recipient without returning a full account profile.
	UserChoice(ctx context.Context, username string) (*types.UserChoiceDetail, error)
	Signin(ctx context.Context, code, state string) (*types.JWTClaims, string, error)
	// IsAgentCustomUISigninTarget reports whether contentID may be the target of
	// a signin redirect: a public CSGClaw agent with a custom-UI binding whose
	// host rproxy will actually serve as a custom UI (no live deploy shadows the
	// service name). Storage failures return an error so the callback fails closed.
	IsAgentCustomUISigninTarget(ctx context.Context, contentID string) (bool, error)
	// BuildSigninRedirect starts the backend-initiated SSO sign-in flow and
	// returns the URL of the SSO authorization endpoint together with the OAuth
	// state token to bind to the initiating browser. It is only supported by
	// SSO providers that mandate PKCE, e.g. Portico.
	BuildSigninRedirect(ctx context.Context, state string) (redirectURL, oauthState string, err error)
	UpdateUserLabels(ctx context.Context, req *types.UserLabelsRequest) error
	FindByUUIDs(ctx context.Context, uuids []string) ([]*types.User, error)
	SoftDelete(ctx context.Context, operator, username string, req types.CloseAccountReq) error
	// should only be called by other *internal* services (no permission check)
	GetEmailsInternal(ctx context.Context, per, page int) ([]string, int, error)
	GetUserUUIDs(ctx context.Context, per, page int) ([]string, int, error)
	// GetAdminUserUUIDs returns the UUIDs of users with administrator permissions.
	GetAdminUserUUIDs(ctx context.Context) ([]string, error)
	// GetAdminEmails returns the email addresses of users with administrator permissions.
	GetAdminEmails(ctx context.Context) ([]string, error)
	GenerateVerificationCodeAndSendEmail(ctx context.Context, uid, email string) error
	ResetUserTags(ctx context.Context, uid string, tagIDs []int64) error
	// AdminResetUserTags replaces the target user's tags on behalf of an
	// administrator: routing tags are writable here (operators manage the
	// upstream channel tiers), unlike the self-service reset. The target is
	// addressed by username or uuid (uuid lookup first, then username).
	AdminResetUserTags(ctx context.Context, identifier string, tagIDs []int64, operatorUUID, operatorName string) error
	// AdminGetUserTags lists the target user's user-scope tags for
	// administrators, routing tags included (the public profile hides them).
	// The target is addressed by username or uuid.
	AdminGetUserTags(ctx context.Context, identifier string) ([]types.RepoTag, error)
	StreamExportUsers(ctx context.Context, req types.UserIndexReq) (data chan types.UserIndexResp, err error)
	OAuthExchangeToken(ctx context.Context, req *types.OAuthExchangeTokenReq) (*types.OAuthExchangeTokenResp, error)
	VerifyFederationToken(ctx context.Context, token string) (*types.JWTClaims, string, error)
}

// NewUserComponent uses the effective edition mode for user organization lists.
func NewUserComponent(config *config.Config) (UserComponent, error) {
	tupleJobs, err := newRebacTupleJobClient()
	if err != nil {
		return nil, err
	}

	c := &userComponentImpl{classifySSOSigninError: newSSOSigninErrorClassifier(database.GetDB())}
	c.rebac, err = rebacfactory.NewAuthorizer()
	if err != nil {
		return nil, fmt.Errorf("failed to create ReBAC authorizer: %w", err)
	}
	deletionJobClient, err := newRepositoryDeletionJobClient()
	if err != nil {
		return nil, err
	}
	c.userStore = database.NewUserStoreWithDBAndJobClients(database.GetDB(), deletionJobClient, tupleJobs)
	if err := c.configureResourceStopJobs(); err != nil {
		return nil, err
	}
	c.orgStore = database.NewOrgStore(config.IsHierarchicalOrganization(), nil)
	c.nsStore = database.NewNamespaceStore()
	c.repositoryAuthorizations = database.NewRepositoryAuthorizationStore()
	c.repo = database.NewRepoStoreWithDBAndDeletionJobClient(database.GetDB(), deletionJobClient)
	c.ds = database.NewDeployTaskStore()
	c.ams = database.NewAccountMeteringStore()
	c.asqs = database.NewAccountSyncQuotaStore()
	c.aus = database.NewAccountUserStore()
	c.audit = database.NewAuditLogStore()
	c.oauthStore = database.NewOAuthStore()
	c.agentInstanceStore = database.NewAgentInstanceStore()
	c.latestDeployBySvcName = database.NewLatestDeployBySvcNameStore()
	c.tokenc, err = NewAccessTokenComponent(config)
	if err != nil {
		return nil, fmt.Errorf("fail to create access token component, error: %w", err)
	}
	c.gs, err = git.NewGitServer(config)
	if err != nil {
		newError := fmt.Errorf("failed to create git server,error:%w", err)
		return nil, newError
	}
	c.once = new(sync.Once)
	c.config = config
	c.sso, err = rpc.NewSSOClient(c.config)
	if err != nil {
		slog.Error("failed to create sso client", "error", err)
		return nil, fmt.Errorf("failed to create sso client, error: %w", err)
	}

	cache, err := cache.NewCache(context.Background(), cache.RedisConfig{
		Addr:     config.Redis.Endpoint,
		Username: config.Redis.User,
		Password: config.Redis.Password,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create redis cache, error: %w", err)
	}
	c.cache = cache
	c.jwtc = NewJwtComponentWithConfig(config, c.cache)

	c.notificationSvc = rpc.NewNotificationSvcHttpClientBuilder(fmt.Sprintf("%s:%d", config.Notification.Host, config.Notification.Port),
		rpc.AuthWithApiKey(config.APIToken)).WithRetry(3).WithDelay(time.Millisecond * 200).Build()

	c.ts = database.NewTagStore()
	c.uts = database.NewUserTagStore()

	err = c.initEdition(c.config)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize user edition, error: %w", err)
	}

	c.userPhonec, err = NewUserPhoneComponent(c.config)
	if err != nil {
		return nil, fmt.Errorf("failed to create user phone component, error: %w", err)
	}

	c.acctClient, err = accounting.NewAccountingClient(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create accounting client,error: %w", err)
	}
	c.analytics = analytics.Default()

	return c, nil
}

// // This function creates a user when user register from portal, without casdoor
// func (c *userComponentImpl) createFromPortalRegistry(ctx context.Context, req types.CreateUserRequest) (*database.User, error) {
// 	// Panic if the function has not been implemented
// 	panic("implement me later")
// }

func (c *userComponentImpl) checkUserConflictsInDB(ctx context.Context, username, email string) error {
	exists, err := c.userStore.IsExist(ctx, username)
	if err != nil {
		return fmt.Errorf("failed to check username existence: %w", err)
	}
	if exists {
		return errorx.UsernameExists(username)
	}

	// The namespace path is shared by users and organizations, so an active
	// namespace (for example an organization) also reserves the username.
	exists, err = c.nsStore.Exists(ctx, username)
	if err != nil {
		return fmt.Errorf("failed to check namespace existence: %w", err)
	}
	if exists {
		return errorx.UsernameExists(username)
	}

	// Check email existence if email is provided
	if email != "" {
		user, err := c.userStore.FindByEmail(ctx, email)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failed to check email existence: %w", err)
		}
		if user.ID > 0 {
			return errorx.EmailExists(email)
		}
	}

	return nil
}

func (c *userComponentImpl) createFromSSOUser(ctx context.Context, cu *rpc.SSOUserInfo) (*database.User, error) {
	var (
		gsUserResp        *gitserver.CreateUserResponse
		err               error
		userName          string
		email             string
		canChangeUserName bool
	)
	//wechat user need to change username later
	if cu.WeChat != "" {
		userName, err = c.genUniqueName()
		if err != nil {
			return nil, fmt.Errorf("failed to generate unique user name,error:%w", err)
		}
		canChangeUserName = true
		//set email to "", make sure not to create git user
		email = ""
	} else {
		userName = cu.Name
		canChangeUserName = false
		email = cu.Email
	}

	// Check for conflicts before proceeding
	if err := c.checkUserConflictsInDB(ctx, userName, email); err != nil {
		return nil, err
	}

	exist, err := c.nsStore.ExistsByUUID(ctx, cu.UUID)
	if err != nil {
		newError := fmt.Errorf("failed to check user uuid '%s' existence: %w", cu.UUID, err)
		return nil, newError
	}
	// use user uuid as namespace uuid by default
	newNSUUID := cu.UUID
	if exist {
		// if user uuid already exists, generate a new uuid
		newNSUUID = uuid.New().String()
	}
	namespace := &database.Namespace{
		Path:          userName,
		UUID:          newNSUUID,
		NamespaceType: database.UserNamespace,
	}
	user := &database.User{
		Username:        userName,
		NickName:        userName,
		Email:           email,
		UUID:            cu.UUID,
		RegProvider:     c.config.SSOType,
		Gender:          cu.Gender,
		Phone:           cu.Phone,
		PhoneArea:       cu.PhoneArea,
		PhoneVerified:   false,
		EmailVerified:   false,
		LastLoginAt:     cu.LastSigninTime,
		Avatar:          cu.Avatar,
		CompanyVerified: false,
		// PasswordHash:    cu.Password,
		Homepage:          cu.Homepage,
		Bio:               cu.Bio,
		CanChangeUserName: canChangeUserName,
	}
	if gsUserResp != nil {
		user.GitID = gsUserResp.GitID
		user.Password = gsUserResp.Password
	}
	err = c.userStore.Create(ctx, user, namespace)
	if err != nil {
		newError := fmt.Errorf("failed to create user in db,error:%w", err)
		return nil, newError
	}

	user.Namespaces = []database.Namespace{*namespace}
	c.afterUserCreated(user)

	return user, nil
}

// UpdateByUUID preserves profile validation and synchronizes only changed contact fields to SSO.
// Local username changes must not overwrite the independent SSO login name, including during compensation.
func (c *userComponentImpl) UpdateByUUID(ctx context.Context, req *types.UpdateUserRequest) error {
	c.lazyInit()

	if req.UUID == nil {
		return errors.New("can not update user without uuid in request")
	}
	uuid := *req.UUID
	user, err := c.userStore.FindByUUID(ctx, uuid)
	if err != nil {
		return fmt.Errorf("failed to find user by uuid in db,error:%w", err)
	}
	if user == nil {
		return errorx.ErrUserNotFound
	}
	var oldUser = *user

	if req.Avatar != nil && *req.Avatar != "" && *req.Avatar != user.Avatar {
		if err := common.ValidateImageURL(*req.Avatar); err != nil {
			return errorx.ReqParamInvalid(err, errorx.Ctx().Set("param", "avatar"))
		}
	}

	opUserName := req.OpUser
	var opUser database.User
	if user.Username != opUserName {
		//find op user by username
		opUser, err = c.userStore.FindByUsername(ctx, opUserName, types.UserWithAdminPermissions)
		if err != nil {
			return fmt.Errorf("failed to find op user by name in db,user: '%s', error:%w", opUserName, err)
		}

		if !types.IsAdminAuthorized(ctx) {
			return errorx.ErrForbidden
		}
	} else {
		opUser = *user
	}

	if req.NewUserName != nil && user.Username != *req.NewUserName {
		if can, reason := c.canChangeUserName(ctx, *user, opUser, *req.NewUserName); !can {
			return errors.New(reason)
		}
	}

	changeEmail := req.Email != nil && user.Email != *req.Email
	if changeEmail {
		if err := c.verifyEmailChange(ctx, user, &opUser, req); err != nil {
			return err
		}
	}

	// check phone
	// check whether phone needs to be updated
	needUpdatePhone := c.userPhonec.NeedPhoneChange()
	if !needUpdatePhone {
		req.Phone = nil
		req.PhoneArea = nil
	}

	var phoneArea = user.PhoneArea
	changePhone := req.Phone != nil && user.Phone != *req.Phone
	if changePhone {
		can, err := c.userPhonec.CanChangePhone(ctx, user, *req.Phone)
		if err != nil {
			return err
		}
		if !can {
			return errorx.ErrForbidChangePhone
		}
		if req.PhoneArea != nil {
			normalizedPhoneArea := common.NormalizePhoneArea(*req.PhoneArea)
			if user.PhoneArea != normalizedPhoneArea {
				phoneArea = normalizedPhoneArea
			}
		}
	}

	if err := c.ResetUserTags(ctx, uuid, req.TagIDs); err != nil {
		return fmt.Errorf("failed to reset user tags,error:%w", err)
	}

	// Synchronize only changed contact fields; a local rename never changes the SSO login name.
	shouldSyncToIAM := (changeEmail || changePhone) && c.IsSSOUser(user.RegProvider)
	if shouldSyncToIAM {
		var params = rpc.SSOUpdateUserInfo{
			UUID: uuid,
		}

		if changeEmail {
			params.Email = *req.Email
		}

		if changePhone {
			params.Phone = *req.Phone
			params.PhoneArea = phoneArea
		}

		err := c.sso.UpdateUserInfo(ctx, &params)
		if err != nil {
			return fmt.Errorf("failed to update user in sso, uuid:'%s',error:%w", user.UUID, err)
		}
	}

	changedUser := c.setChangedProps(user, req)
	if err := c.userStore.UpdateProfile(ctx, user.ID, user.Username, changedProfileFields(user, changedUser)); err != nil {
		// Restore only contact fields synchronized by this request, never the local username or unrelated fields.
		if shouldSyncToIAM {
			params := rpc.SSOUpdateUserInfo{
				UUID: uuid,
			}
			if changeEmail {
				params.Email = oldUser.Email
			}
			if changePhone {
				params.Phone = oldUser.Phone
				params.PhoneArea = oldUser.PhoneArea
			}
			err := c.sso.UpdateUserInfo(ctx, &params)
			if err != nil {
				return fmt.Errorf("failed to rollback user change in sso, uuid:'%s',error:%w", user.UUID, err)
			}
		}
		return fmt.Errorf("failed to update user in db,error:%w", err)
	}

	c.afterProfileUpdated(user, changedUser)

	return nil

}

func (c *userComponentImpl) canChangeUserName(ctx context.Context, user, opuser database.User, newUserName string) (can bool, reason string) {
	if opuser.ID != user.ID {
		return false, "user name can only be changed by the user itself"
	}
	if !user.CanChangeUserName {
		return false, "user name can only be changed once"
	}
	// check username existence in db and casdoor
	u, err := c.userStore.FindByUsername(ctx, newUserName)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return false, "failed to check new username existence in db"
		}
	}
	if u.ID > 0 {
		return false, fmt.Sprintf("new username '%s' already exists", newUserName)
	}

	// The namespace path is shared by users and organizations, so an active
	// namespace (for example an organization) also reserves the username.
	// Resolve the owner instead of a plain existence check: a case-only
	// rename lower-matches the user's own personal namespace, which the
	// exact-match lookup in FindByPath returns first.
	if ns, err := c.nsStore.FindByPath(ctx, newUserName); err == nil {
		if ns.NamespaceType != database.UserNamespace || ns.UserID != user.ID {
			return false, fmt.Sprintf("new username '%s' already exists", newUserName)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, "failed to check new username existence in namespaces"
	}

	if !c.IsSSOUser(user.RegProvider) {
		return true, ""
	}

	exist, err := c.sso.IsExistByName(ctx, newUserName)
	if err != nil {
		return false, "failed to check new username existence in casdoor"
	}
	if exist {
		return false, "user name already exists in casdoor"
	}
	return true, ""
}

func (c *userComponentImpl) checkEmailAvailability(ctx context.Context, user *database.User, email string) error {
	u, err := c.userStore.FindByEmail(ctx, email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("failed to check new email existence in db")
	}
	if u.ID > 0 {
		return errors.New("email already exists")
	}
	if !c.IsSSOUser(user.RegProvider) {
		return nil
	}
	exists, err := c.sso.IsExistByEmail(ctx, email)
	if err != nil {
		return errors.New("failed to check new email existence in casdoor")
	}
	if exists {
		return errors.New("email already exists in casdoor")
	}
	return nil
}

// Deprecated: will be removed in the future
// user registry with wechat does not have email, so git user is not created after signin
// when user set email, a git user needs to be created
// func (c *userComponentImpl) upsertGitUser(username string, nickname *string, oldEmail, newEmail string) error {
// 	var err error
// 	if nickname == nil {
// 		nickname = &username
// 	}
// 	if oldEmail == "" {
// 		// create git user
// 		gsUserReq := gitserver.CreateUserRequest{
// 			Nickname: *nickname,
// 			Username: username,
// 			Email:    newEmail,
// 		}
// 		_, err = c.gs.CreateUser(gsUserReq)
// 		if err != nil {
// 			newError := fmt.Errorf("failed to create git user '%s',error:%w", username, err)
// 			return newError
// 		}
// 	} else {
// 		// update git user
// 		err = c.gs.UpdateUserV2(gitserver.UpdateUserRequest{
// 			Nickname: nickname,
// 			Username: username,
// 			Email:    &newEmail,
// 		})
// 		if err != nil {
// 			newError := fmt.Errorf("failed to update git user '%s',error:%w", username, err)
// 			return newError
// 		}
// 	}

// 	return nil
// }

// changedProfileFields excludes unchanged fields, including echoed usernames, from profile writes.
func changedProfileFields(before, after *database.User) map[string]string {
	changes := make(map[string]string)
	for _, field := range []struct{ name, before, after string }{
		{"username", before.Username, after.Username},
		{"email", before.Email, after.Email},
		{"avatar", before.Avatar, after.Avatar},
		{"bio", before.Bio, after.Bio},
		{"homepage", before.Homepage, after.Homepage},
		{"name", before.NickName, after.NickName},
		{"phone", before.Phone, after.Phone},
		{"phone_area", before.PhoneArea, after.PhoneArea},
	} {
		if field.before != field.after {
			changes[field.name] = field.after
		}
	}
	return changes
}

// setChangedProps applies profile changes without changing legacy role assignments.
func (c *userComponentImpl) setChangedProps(oldUser *database.User, req *types.UpdateUserRequest) *database.User {
	user := *oldUser
	if req.NewUserName != nil && *req.NewUserName != oldUser.Username {
		user.CanChangeUserName = false // user name can only be changed once
		user.Username = *req.NewUserName
	}
	if req.Email != nil {
		user.Email = *req.Email
	}
	if req.Avatar != nil {
		user.Avatar = *req.Avatar
	}
	if req.Bio != nil {
		user.Bio = *req.Bio
	}
	if req.Homepage != nil {
		user.Homepage = *req.Homepage
	}
	if req.Nickname != nil {
		user.NickName = *req.Nickname
	}
	if req.Phone != nil {
		user.Phone = *req.Phone
	}
	if req.PhoneArea != nil {
		user.PhoneArea = common.NormalizePhoneArea(*req.PhoneArea) // normalize phone area
	}

	return &user
}

// Delete removes persisted user data before cleaning external relationships.
// The store revalidates administrator protection because this method also runs in asynchronous workflows.
func (c *userComponentImpl) Delete(ctx context.Context, operator, username string) error {
	var retainData types.CloseAccountReq
	user, err := c.userStore.FindByUsernameWithDeleted(ctx, username)
	if err != nil {
		newError := fmt.Errorf("failed to find user by name in db,error:%w", err)
		return newError
	}

	opUser, err := c.userStore.FindByUsername(ctx, operator)
	if err != nil {
		newError := fmt.Errorf("failed to find operator by name in db,error:%w", err)
		return newError
	}

	// TODO:delete user from git server
	slog.DebugContext(ctx, "delete user from git server", slog.String("operator", operator), slog.String("username", user.Username))

	if user.RetainData != "" {
		err = json.Unmarshal([]byte(user.RetainData), &retainData)
		if err != nil {
			return fmt.Errorf("error unmarshalling retain data: %w", err)
		}
	}

	// generate audit log
	before, err := json.Marshal(user)
	if err != nil {
		return fmt.Errorf("failed to marshal user before delete")
	}
	audit := &database.AuditLog{
		TableName:  "users",
		Action:     enum.AuditActionDeletion,
		OperatorID: opUser.UUID,
		Before:     before,
		After:      json.RawMessage("null"),
	}

	// delete user from db
	err = c.userStore.DeleteUserAndRelations(ctx, user, retainData)
	if err != nil {
		return fmt.Errorf("failed to delete user and user relations: %w", err)
	}
	c.revokeDeletedUserOAuthSessions(ctx, user.UUID, "account_deleted")

	// create audit log after delete user
	err = c.audit.Create(ctx, audit)
	if err != nil {
		return fmt.Errorf("failed to create audit log,error:%w", err)
	}

	// delete user from casdoor
	if user.UUID == "" {
		return nil
	}

	if c.IsSSOUser(user.RegProvider) {
		err = c.sso.DeleteUser(ctx, user.UUID)
		if err != nil {
			return fmt.Errorf("failed to delete user in sso: %v", err)
		}
	}

	return nil
}

// GetInternal returns full user info, including persisted account status, by username or UUID.
// Only trusted internal services may use this projection to check account restrictions.
func (c *userComponentImpl) GetInternal(ctx context.Context, userNameOrUUID string, useUUID bool) (*types.User, error) {
	var dbuser = new(database.User)
	var err error
	if useUUID {
		dbuser, err = c.userStore.FindByUUID(ctx, userNameOrUUID, types.UserWithAdminPermissions)
	} else {
		*dbuser, err = c.userStore.FindByUsername(ctx, userNameOrUUID, types.UserWithAdminPermissions)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to find user by name or uuid '%s' in db,error:%w", userNameOrUUID, err)
	}
	user, err := c.buildUserInfo(ctx, dbuser, false)
	if err != nil {
		return nil, err
	}
	user.AccountStatus = dbuser.AccountStatus
	user.LoginFrozen = dbuser.LoginFrozen
	return user, nil
}

// Get exposes a full profile to its owner or a visitor authorized by the user management route.
// It loads administrator grants only when the visitor can see the target's full profile.
// Username-based self lookups load them immediately; other full profiles are enriched by user ID.
func (c *userComponentImpl) Get(ctx context.Context, userNameOrUUID, visitorName string, useUUID bool) (*types.User, error) {
	permissionsLoaded := visitorName != "" && !useUUID && userNameOrUUID == visitorName
	var options []types.UserQueryOption
	if permissionsLoaded {
		options = append(options, types.UserWithAdminPermissions)
	}
	var dbuser = new(database.User)
	var err error
	if useUUID {
		dbuser, err = c.userStore.FindByUUID(ctx, userNameOrUUID, options...)
	} else {
		*dbuser, err = c.userStore.FindByUsername(ctx, userNameOrUUID, options...)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to find user by name or uuid  '%s' in db,error:%w", userNameOrUUID, err)
	}
	onlyBasicInfo := visitorName == "" || (visitorName != dbuser.Username && !types.IsAdminAuthorized(ctx))

	if !onlyBasicInfo && !permissionsLoaded {
		userWithPermissions, err := c.userStore.FindByID(ctx, dbuser.ID, types.UserWithAdminPermissions)
		if err != nil {
			return nil, fmt.Errorf("failed to load user %s administrator permissions: %w", dbuser.Username, err)
		}
		dbuser.RoleAssignments = userWithPermissions.RoleAssignments
	}

	return c.buildUserInfo(ctx, dbuser, onlyBasicInfo)
}

// CheckOperatorAndUser authorizes the operator and protects every active administrator account.
func (c *userComponentImpl) CheckOperatorAndUser(ctx context.Context, operator, username string) (bool, error) {
	_, err := c.userStore.FindByUsername(ctx, operator, types.UserWithAdminPermissions)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return true, fmt.Errorf("operator %s not exists, error: %w", operator, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to find operator by name in db,error:%w", err)
		return true, newError
	}

	user, err := c.userStore.FindByUsernameWithDeleted(ctx, username, types.UserWithAdminPermissions)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return true, fmt.Errorf("user %s not exists, error: %w", username, errorx.ErrNotFound)
		}
		newError := fmt.Errorf("failed to find user by name in db,error:%w", err)
		return true, newError
	}
	if !types.IsAdminAuthorized(ctx) {
		return false, errors.New("only admin user or the user can delete the user")
	}

	if user.HasAdminRole() {
		return false, errorx.ErrAdminUserCannotBeDeleted
	}
	return false, nil
}

// CheckIfUserIsLastOrgAdmin reports whether the user is the only active administrator of any organization.
func (c *userComponentImpl) CheckIfUserIsLastOrgAdmin(ctx context.Context, userName string) (bool, error) {
	// Organization creator metadata does not grant ownership or permission.
	isLastAdmin, err := c.orgStore.IsLastOrganizationAdmin(ctx, userName)
	if err != nil {
		return false, fmt.Errorf("failed to check the user's organization administrator memberships in db: %w", err)
	}
	return isLastAdmin, nil
}

func (c *userComponentImpl) CheckIfUserHasRunningOrBuildingDeployments(ctx context.Context, userName string) (bool, error) {
	user, err := c.userStore.FindByUsernameWithDeleted(ctx, userName)
	if err != nil {
		return false, fmt.Errorf("failed to find user by username in db, error: %v", err)
	}
	deploys, err := c.ds.ListAllDeployByUID(ctx, user.ID)
	if err != nil {
		return false, fmt.Errorf("failed to list all deployments for user %s in db, error:  %v", userName, err)
	}
	if len(deploys) > 0 {
		return true, nil
	}
	return false, nil
}

func (c *userComponentImpl) CheckIfUserHasBills(ctx context.Context, userName string) (bool, error) {
	user, err := c.userStore.FindByUsernameWithDeleted(ctx, userName)
	if err != nil {
		return false, fmt.Errorf("failed to find user by username in db, error: %v", err)
	}
	ams, err := c.ams.ListAllByUserUUID(ctx, user.UUID)
	if err != nil {
		return false, fmt.Errorf("failed to list all account meterings for user %s in db, error: %w", userName, err)
	}
	if len(ams) > 0 {
		return true, nil
	}

	aus, err := c.aus.ListAllByUserUUID(ctx, user.UUID)
	if err != nil {
		return false, fmt.Errorf("failed to list all account users for user %s in db, error: %w", userName, err)
	}
	if len(aus) > 0 {
		return true, nil
	}

	return false, nil
}

// repoTagFromDatabaseTag maps a stored tag row to its API representation;
// shared by the profile and administrator views so both stay in sync.
func repoTagFromDatabaseTag(tag *database.Tag) types.RepoTag {
	return types.RepoTag{
		ID:       tag.ID,
		Name:     tag.Name,
		Category: tag.Category,
		Group:    tag.Group,
		BuiltIn:  tag.BuiltIn,
		Scope:    tag.Scope,
		I18nKey:  tag.I18nKey,
	}
}

// visibleProfileTags maps a user's tag rows to the public profile
// representation. Operator-managed routing tags (user-scope low_priority /
// priority:<n>) are entitlements, not profile labels: they are hidden here so
// a user never sees the upstream channel tier they were assigned.
// Administrators read them through AdminGetUserTags instead.
func visibleProfileTags(utags []*database.Tag) []types.RepoTag {
	tags := make([]types.RepoTag, 0, len(utags))
	for _, utag := range utags {
		if utag.Scope == types.UserTagScope && types.IsUserRoutingTagName(utag.Name) {
			continue
		}
		tags = append(tags, repoTagFromDatabaseTag(utag))
	}
	return tags
}

// buildUserInfo includes loaded role assignments and administrator flags only in full user profiles.
func (c *userComponentImpl) buildUserInfo(ctx context.Context, dbuser *database.User, onlyBasicInfo bool) (*types.User, error) {
	utags, err := c.uts.GetUserTags(ctx, dbuser.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get user tags for user %s,error:%w", dbuser.Username, err)
	}
	tags := visibleProfileTags(utags)

	u := types.User{
		Username: dbuser.Username,
		Nickname: dbuser.NickName,
		Avatar:   dbuser.Avatar,
		Tags:     tags,
	}

	for _, ns := range dbuser.Namespaces {
		u.Namespaces = append(u.Namespaces, types.Namespace{
			Path: ns.Path,
			Type: string(ns.NamespaceType),
			UUID: ns.UUID,
		})
	}

	if !onlyBasicInfo {
		u.ID = dbuser.ID
		u.Email = dbuser.Email
		u.UUID = dbuser.UUID
		u.Bio = dbuser.Bio
		u.Homepage = dbuser.Homepage
		u.PhoneArea = dbuser.PhoneArea
		u.Phone = dbuser.Phone
		u.Roles = dbuser.Roles()
		u.Admin = dbuser.HasAdminRole()
		u.SuperAdmin = dbuser.HasSuperAdminPermission()
		u.VerifyStatus = string(dbuser.VerifyStatus)
		u.Labels = dbuser.Labels
		u.CreatedAt = dbuser.CreatedAt
		c.enrichProfile(ctx, &u)
	}

	dborgs, err := c.orgStore.GetUserRootOrganizations(ctx, dbuser.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get orgs for user %s,error:%w", dbuser.Username, err)
	}

	if len(dborgs) > 0 {
		for _, org := range dborgs {
			o := types.Organization{
				Name:           org.Name,
				Nickname:       org.Nickname,
				Homepage:       org.Homepage,
				Logo:           org.Logo,
				OrgType:        org.OrgType,
				Verified:       org.Verified,
				IsRoot:         org.IsRoot,
				IsHierarchical: org.IsHierarchical,
				UserID:         org.UserID,
				UUID:           org.UUID,
			}
			if !onlyBasicInfo {
				o.Role = org.Role
			}
			if org.Namespace != nil {
				o.Namespace = &types.Namespace{
					Path: org.Nickname,
					Type: string(org.Namespace.NamespaceType),
					UUID: org.Namespace.UUID,
				}
			}
			u.Orgs = append(u.Orgs, o)
		}
	}

	return &u, nil
}

// SearchAdminCandidates serves the identity-only role assignment search after route authorization.
func (c *userComponentImpl) SearchAdminCandidates(ctx context.Context, req types.AdminCandidateSearch) ([]types.UserChoice, int, error) {
	return c.userStore.SearchAdminCandidates(ctx, req)
}

// UserChoices searches active users without loading administrator grants or projecting account details.
// The calling route must independently authorize its own administrator submodule.
func (c *userComponentImpl) UserChoices(ctx context.Context, req types.UserListReq) ([]types.UserChoice, int, error) {
	users, total, err := c.userStore.IndexWithSearch(ctx, req)
	if err != nil {
		return nil, total, fmt.Errorf("failed to find user choices: %w", err)
	}
	choices := make([]types.UserChoice, 0, len(users))
	for _, user := range users {
		choices = append(choices, types.UserChoice{
			ID: user.ID, UUID: user.UUID, Username: user.Username,
			Nickname: user.NickName, Avatar: user.Avatar,
		})
	}
	return choices, total, nil
}

// UserChoice returns display identity and active personal namespaces after route-level authorization.
// It never calls Get/buildUserInfo or loads administrator permissions, even with an administrator context.
func (c *userComponentImpl) UserChoice(ctx context.Context, username string) (*types.UserChoiceDetail, error) {
	user, err := c.userStore.FindByUsername(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("find voucher user choice: %w", err)
	}
	choice := &types.UserChoiceDetail{
		UserChoice: types.UserChoice{ID: user.ID, UUID: user.UUID, Username: user.Username, Nickname: user.NickName, Avatar: user.Avatar},
		Namespaces: make([]types.NamespaceChoice, 0, len(user.Namespaces)),
	}
	for _, namespace := range user.Namespaces {
		if namespace.NamespaceType != database.UserNamespace || !namespace.DeletedAt.IsZero() {
			continue
		}
		choice.Namespaces = append(choice.Namespaces, types.NamespaceChoice{Path: namespace.Path, Type: string(namespace.NamespaceType), UUID: namespace.UUID})
	}
	return choice, nil
}

// Index returns basic profiles unless the calling route authorized access to full user profiles.
func (c *userComponentImpl) Index(ctx context.Context, req types.UserListReq) ([]*types.User, int, error) {
	var respUsers []*types.User
	fullProfile := types.IsAdminAuthorized(ctx)
	var options []types.UserQueryOption
	if fullProfile {
		options = append(options, types.UserWithAdminPermissions)
	}
	dbusers, count, err := c.userStore.IndexWithSearch(ctx, req, options...)
	if err != nil {
		newError := fmt.Errorf("failed to find user by name in db,error:%w", err)
		return nil, count, newError
	}

	for _, dbuser := range dbusers {
		if fullProfile {
			respUsers = append(respUsers, newUserFullProfile(dbuser))
			continue
		}

		respUsers = append(respUsers, &types.User{
			Username: dbuser.Username,
			Nickname: dbuser.NickName,
			Avatar:   dbuser.Avatar,
			Tags:     newUserTags(dbuser),
		})
	}

	return respUsers, count, nil
}

// IndexAll returns all retained users, including soft-deleted users.
// Admin authorization is required.
func (c *userComponentImpl) IndexAll(ctx context.Context, req types.UserListReq) ([]*types.User, int, error) {
	if !types.IsAdminAuthorized(ctx) {
		return nil, 0, errorx.ErrForbidden
	}

	dbusers, count, err := c.userStore.IndexAllWithSearch(ctx, req, types.UserWithAdminPermissions)
	if err != nil {
		return nil, count, fmt.Errorf("failed to find all users in db, error: %w", err)
	}

	respUsers := make([]*types.User, 0, len(dbusers))
	for _, dbuser := range dbusers {
		respUsers = append(respUsers, newUserFullProfile(dbuser))
	}

	return respUsers, count, nil
}

// newUserTags projects the preloaded user tags shared by every user-list response.
func newUserTags(dbuser database.User) []types.RepoTag {
	var tags []types.RepoTag
	for _, utag := range dbuser.Tags {
		tags = append(tags, types.RepoTag{
			ID:       utag.ID,
			Name:     utag.Tag.Name,
			Category: utag.Tag.Category,
			Group:    utag.Tag.Group,
			BuiltIn:  utag.Tag.BuiltIn,
			Scope:    utag.Tag.Scope,
			I18nKey:  utag.Tag.I18nKey,
		})
	}
	return tags
}

// newUserFullProfile maps a database user with preloaded roles and grants to the full
// administrator profile. Index and IndexAll share it so both list projections stay
// identical; DeletedAt is only populated by IndexAll's soft-delete-aware scope.
func newUserFullProfile(dbuser database.User) *types.User {
	// Administrator selectors need the numeric ID accepted by role-assignment APIs.
	user := &types.User{
		ID:            dbuser.ID,
		Username:      dbuser.Username,
		Nickname:      dbuser.NickName,
		Avatar:        dbuser.Avatar,
		Email:         dbuser.Email,
		UUID:          dbuser.UUID,
		Bio:           dbuser.Bio,
		Homepage:      dbuser.Homepage,
		Phone:         dbuser.Phone,
		PhoneArea:     dbuser.PhoneArea,
		Roles:         dbuser.Roles(),
		Admin:         dbuser.HasAdminRole(),
		SuperAdmin:    dbuser.HasSuperAdminPermission(),
		VerifyStatus:  string(dbuser.VerifyStatus),
		AccountStatus: dbuser.AccountStatus,
		Labels:        dbuser.Labels,
		LastLoginAt:   dbuser.LastLoginAt,
		CreatedAt:     dbuser.CreatedAt,
		Tags:          newUserTags(dbuser),
	}
	if !dbuser.DeletedAt.IsZero() {
		deletedAt := dbuser.DeletedAt
		user.DeletedAt = &deletedAt
	}
	return user
}

// Signin exchanges the OAuth callback code for a Casdoor access token and then
// issues a local JWT for the mapped user.
func (c *userComponentImpl) Signin(ctx context.Context, code, state string) (*types.JWTClaims, string, error) {
	c.lazyInit()

	casToken, err := c.sso.GetOAuthToken(ctx, code, state)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get token from casdoor,error:%w", err)
	}
	// claims, err := c.casc.ParseJwtToken(casToken.AccessToken)
	// if err != nil {
	// 	return nil, "", fmt.Errorf("failed to parse token from casdoor,error:%w", err)
	// }

	cu, err := c.sso.GetUserInfo(ctx, casToken.AccessToken)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get user info from casdoor,error:%w", err)
	}

	dbu, err := c.ensureLocalUserFromSSO(ctx, cu)
	if err != nil {
		return nil, "", c.signinError(ctx, cu, err)
	}

	claims, signed, err := c.generateLocalJWT(ctx, dbu)
	if err != nil {
		return nil, "", c.signinError(ctx, cu, err)
	}
	return claims, signed, nil
}

func (c *userComponentImpl) signinError(ctx context.Context, user *rpc.SSOUserInfo, err error) error {
	if c.classifySSOSigninError != nil {
		return c.classifySSOSigninError(ctx, user, err)
	}
	return err
}

// BuildSigninRedirect starts the backend-initiated SSO sign-in flow and
// returns the URL of the SSO authorization endpoint together with the OAuth
// state token to bind to the initiating browser.
func (c *userComponentImpl) BuildSigninRedirect(ctx context.Context, state string) (string, string, error) {
	c.lazyInit()

	redirectURL, oauthState, err := c.sso.BuildAuthorizationURL(ctx, state)
	if err != nil {
		return "", "", fmt.Errorf("failed to build sso signin redirect,error:%w", err)
	}

	return redirectURL, oauthState, nil
}

// ensureLocalUserFromSSO makes sure a local user exists for the given SSO
// identity and returns the mapped database user.
func (c *userComponentImpl) ensureLocalUserFromSSO(ctx context.Context, cu *rpc.SSOUserInfo) (*database.User, error) {
	exists, err := c.userStore.IsExistByUUID(ctx, cu.UUID)
	if err != nil {
		return nil, fmt.Errorf("failed to check user existence by name in db,error:%w", err)
	}

	var dbu *database.User
	if !exists {
		dbu, err = c.createFromSSOUser(ctx, cu)
		if err != nil {
			return nil, fmt.Errorf("failed to create user,error:%w", err)
		}
		c.createDefaultGitTokenAsync(dbu.Username)
		c.afterSSOUserCreated(dbu)
		c.captureSignupSuccess(dbu)
	} else {
		// get user from db for username, as casdoor may have different username
		dbu, err = c.userStore.FindByUUID(ctx, cu.UUID)
		if err != nil {
			return nil, fmt.Errorf("failed to find user by uuid in db, uuid:%s, error:%w", cu.UUID, err)
		}
		// An external subject is only unique within its own issuer, so a local
		// account must not be reused across identity sources. Refuse to bind a
		// login from one provider to an account created by a different one.
		if dbu.RegProvider != cu.RegProvider {
			return nil, fmt.Errorf("user uuid '%s' is already bound to provider '%s', refusing cross-source bind from provider '%s'", cu.UUID, dbu.RegProvider, cu.RegProvider)
		}
		c.updateUserLastLoginAsync(ctx, dbu)
		c.afterSSOUserLogin(dbu)
	}

	return dbu, nil
}

// generateLocalJWT issues a local JWT for the specified user UUID.
func (c *userComponentImpl) generateLocalJWT(ctx context.Context, dbu *database.User) (*types.JWTClaims, string, error) {
	hubToken, signed, err := c.jwtc.GenerateLoginToken(ctx, types.CreateJWTReq{
		UUID: dbu.UUID,
	})
	if err != nil {
		return nil, "", fmt.Errorf("failed to generate jwt token,error:%w", err)
	}

	return hubToken, signed, nil
}

// createDefaultGitTokenAsync creates the default git access token for a newly
// created SSO user in a background goroutine.
func (c *userComponentImpl) createDefaultGitTokenAsync(username string) {
	if c.config.IsMultiSyncReadOnlyAccount(username) {
		return
	}
	go func(userName string) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
		defer cancel()
		_, err := c.tokenc.Create(ctx, &types.CreateUserTokenRequest{
			Username:    userName,
			TokenName:   uuid.NewString(),
			Application: types.AccessTokenAppGit,
		})
		if err != nil {
			slog.ErrorContext(ctx, "failed to create git user access token", "error", err, "username", userName)
		}
	}(username)
}

// updateUserLastLoginAsync refreshes the last login time for an existing SSO
// user without blocking the request path or writing back a stale user snapshot.
func (c *userComponentImpl) updateUserLastLoginAsync(ctx context.Context, user *database.User) {
	go func(userID int64, username string) {
		updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second*5)
		defer cancel()
		err := c.userStore.UpdateLastLogin(updateCtx, userID, time.Now())
		if err != nil {
			slog.ErrorContext(ctx, "failed to update user login time", "error", err, "username", username)
		}
	}(user.ID, user.Username)
}

func (c *userComponentImpl) genUniqueName() (string, error) {
	c.lazyInit()

	if c.sfnode == nil {
		return "", fmt.Errorf("user component sfnode is nil, %w", errorx.ErrInternalServerError)
	}
	id := c.sfnode.Generate().Base36()
	return "user_" + id, nil
}

func (c *userComponentImpl) lazyInit() {
	c.once.Do(func() {
		var err error
		c.sfnode, err = snowflake.NewNode(1)
		if err != nil {
			slog.Error("failed to create snowflake node", "error", err)
		}
	})
}

// UpdateUserLabels requires the user management route to authorize the label change.
func (c *userComponentImpl) UpdateUserLabels(ctx context.Context, req *types.UserLabelsRequest) error {
	if !types.IsAdminAuthorized(ctx) {
		return fmt.Errorf("permission denied: cannot modify user labels. username: %s", req.OpUser)
	}
	err := c.userStore.UpdateLabels(ctx, req.UUID, req.Labels)
	if err != nil {
		newError := fmt.Errorf("failed to update user labels '%s',error:%w", req.UUID, err)
		return newError
	}

	return nil
}

func (c *userComponentImpl) FindByUUIDs(ctx context.Context, uuids []string) ([]*types.User, error) {
	usersRes := make([]*types.User, 0)

	dbUsers, err := c.userStore.FindByUUIDs(ctx, uuids)
	if err != nil {
		return usersRes, fmt.Errorf("failed find user by uuids, error:%w", err)
	}
	if len(dbUsers) == 0 {
		return usersRes, nil
	}
	for _, dbuser := range dbUsers {
		if dbuser != nil {
			u := &types.User{
				ID:       dbuser.ID,
				Username: dbuser.Username,
				UUID:     dbuser.UUID,
			}
			for _, ns := range dbuser.Namespaces {
				u.Namespaces = append(u.Namespaces, types.Namespace{
					Path: ns.Path,
					Type: string(ns.NamespaceType),
					UUID: ns.UUID,
				})
			}
			usersRes = append(usersRes, u)
		}
	}
	return usersRes, nil
}

func (c *userComponentImpl) SoftDelete(ctx context.Context, operator, username string, req types.CloseAccountReq) error {
	if operator != username {
		return fmt.Errorf("invalid request")
	}

	user, err := c.userStore.FindByUsername(ctx, username)
	if err != nil {
		return fmt.Errorf("failed to find user by name in db,error:%w", err)
	}
	before, err := json.Marshal(user)
	if err != nil {
		return fmt.Errorf("failed to marshal user before delete")
	}
	audit := &database.AuditLog{
		TableName:  "users",
		Action:     enum.AuditActionSoftDeletion,
		OperatorID: user.UUID,
		Before:     before,
	}

	err = c.userStore.SoftDeleteUserAndRelations(ctx, user, req)
	if err != nil {
		return fmt.Errorf("failed to delete user in db,error:%w", err)
	}
	c.revokeDeletedUserOAuthSessions(ctx, user.UUID, "account_deleted")

	after, err := c.userStore.FindByUsernameWithDeleted(ctx, username)
	if err != nil {
		return fmt.Errorf("failed to find user by name in db,error:%w", err)
	}
	afterBytes, err := json.Marshal(after)
	if err != nil {
		return fmt.Errorf("failed to marshal user after delete")
	}
	audit.After = afterBytes

	err = c.audit.Create(ctx, audit)
	if err != nil {
		return fmt.Errorf("failed to create audit log,error:%w", err)
	}

	return nil
}

func (c *userComponentImpl) GetEmailsInternal(ctx context.Context, per, page int) ([]string, int, error) {
	emails, count, err := c.userStore.GetEmails(ctx, per, page)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get all user emails,error:%w", err)
	}
	return emails, count, nil
}

func (c *userComponentImpl) GetUserUUIDs(ctx context.Context, per, page int) ([]string, int, error) {
	userUUIDs, total, err := c.userStore.GetUserUUIDs(ctx, per, page)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get user uuids,error:%w", err)
	}

	return userUUIDs, total, nil
}

// GetAdminUserUUIDs returns the UUIDs of users with administrator permissions.
func (c *userComponentImpl) GetAdminUserUUIDs(ctx context.Context) ([]string, error) {
	adminUUIDs, err := c.userStore.GetAdminUserUUIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get admin user uuids,error:%w", err)
	}
	return adminUUIDs, nil
}

// GetAdminEmails returns the email addresses of users with administrator permissions.
func (c *userComponentImpl) GetAdminEmails(ctx context.Context) ([]string, error) {
	adminEmails, err := c.userStore.GetAdminEmails(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get admin emails,error:%w", err)
	}
	return adminEmails, nil
}

func (c *userComponentImpl) IsSSOUser(regProvider string) bool {
	if regProvider == "" {
		return false
	}
	return regProvider == c.config.SSOType
}

// findUserByIdentifier resolves the admin user API's {identifier} path
// parameter. The admin console sends either a username or a uuid without a
// marker for which, so the uuid lookup runs first and a miss falls back to
// the username lookup. Missing in both surfaces as ErrUserNotFound (404);
// other store errors propagate.
func (c *userComponentImpl) findUserByIdentifier(ctx context.Context, identifier string) (*database.User, error) {
	user, err := c.userStore.FindByUUID(ctx, identifier)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, errorx.ErrDatabaseNoRows) {
		return nil, err
	}
	userByName, err := c.userStore.FindByUsername(ctx, identifier)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, errorx.ErrUserNotFound
		}
		return nil, err
	}
	return &userByName, nil
}

// ErrInvalidUserTagIDs reports tag ids that do not exist or are not
// user-scope tags; the handler renders it as a 400.
var ErrInvalidUserTagIDs = errors.New("invalid user tag ids")

// normalizeUserTagIDs validates and deduplicates ids, preserving the caller's
// order: the existence check compares counts, so a repeated id would
// otherwise be reported as a missing tag. Non-positive ids are rejected
// rather than dropped — the write is a replacement, so silently discarding a
// placeholder like [0] would turn a client bug into "clear every user-scope
// tag" and lift the user's channel isolation with a 200.
func normalizeUserTagIDs(tagIDs []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(tagIDs))
	ids := make([]int64, 0, len(tagIDs))
	for _, id := range tagIDs {
		if id <= 0 {
			return nil, fmt.Errorf("%w: non-positive id %d", ErrInvalidUserTagIDs, id)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

// AdminResetUserTags replaces the target user's user-scope tags on behalf of
// an administrator. operator is the acting administrator's uuid; it is
// recorded on the audit_logs row for the change.
func (c *userComponentImpl) AdminResetUserTags(ctx context.Context, identifier string, tagIDs []int64, operatorUUID, operatorName string) error {
	user, err := c.findUserByIdentifier(ctx, identifier)
	if err != nil {
		return err
	}
	ids, err := normalizeUserTagIDs(tagIDs)
	if err != nil {
		return err
	}
	// The admin surface only lists user-scope tags: reject other scopes
	// instead of writing a tag the dialog can never display.
	if err := c.ts.CheckTagIDsExistInScope(ctx, ids, types.UserTagScope, ""); err != nil {
		if errors.Is(err, database.ErrTagIDsNotFoundInScope) {
			return fmt.Errorf("%w: %v", ErrInvalidUserTagIDs, err)
		}
		return err
	}
	// The store writes one aggregate audit record atomically with the
	// replacement and returns the replaced user-scope set (read in the same
	// transaction and lock). audit_logs.user_name is the ACTING user by
	// convention (see the audit query hook): the target is identified by
	// UserUUID/ResourceID while the before/after images carry the tags.
	before, err := c.uts.ResetUserTagsAsOperator(ctx, database.UserTagOperatorResetRequest{
		UserID:     user.ID,
		TagIDs:     ids,
		OperatorID: operatorUUID,
		UserUUID:   user.UUID,
		UserName:   operatorName,
	})
	if err != nil {
		return err
	}
	beforeNames := make([]string, 0, len(before))
	for _, tag := range before {
		beforeNames = append(beforeNames, tag.Name)
	}
	slog.InfoContext(ctx, "admin replaced user tags",
		slog.String("operator_uuid", operatorUUID),
		slog.String("operator", operatorName),
		slog.String("target_user_uuid", user.UUID),
		slog.String("target_username", user.Username),
		slog.Any("before_tag_names", beforeNames),
		slog.Any("requested_tag_ids", ids))
	publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
		Kind:     types.AuthCacheInvalidateUserTags,
		UserUUID: user.UUID,
	})
	return nil
}

// AdminGetUserTags lists the user-scope tags of the target user for
// administrator views. Unlike the public profile (visibleProfileTags), the
// operator-managed routing tags are included: administrators manage the
// upstream channel tiers.
func (c *userComponentImpl) AdminGetUserTags(ctx context.Context, identifier string) ([]types.RepoTag, error) {
	user, err := c.findUserByIdentifier(ctx, identifier)
	if err != nil {
		return nil, err
	}
	utags, err := c.uts.GetUserTags(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get user tags for user %s,error:%w", user.Username, err)
	}
	tags := make([]types.RepoTag, 0, len(utags))
	for _, utag := range utags {
		if utag.Scope != types.UserTagScope {
			continue
		}
		tags = append(tags, repoTagFromDatabaseTag(utag))
	}
	return tags, nil
}

func (c *userComponentImpl) ResetUserTags(ctx context.Context, uid string, tagIDs []int64) error {
	user, err := c.userStore.FindByUUID(ctx, uid)
	if err != nil {
		return err
	}
	if user == nil {
		return errorx.ErrUserNotFound
	}

	if err := c.ts.CheckTagIDsExist(ctx, tagIDs); err != nil {
		return err
	}

	if err := c.uts.ResetUserTags(ctx, user.ID, tagIDs); err != nil {
		return err
	}
	return nil
}

// StreamExportUsers exports full user profiles with their loaded role assignments and administrator flags.
func (c *userComponentImpl) StreamExportUsers(ctx context.Context, req types.UserIndexReq) (data chan types.UserIndexResp, err error) {
	data = make(chan types.UserIndexResp)

	ch, err := c.userStore.IndexWithCursor(ctx, req, types.UserWithAdminPermissions)
	if err != nil {
		slog.ErrorContext(ctx, "failed to query users by cursor",
			slog.Any("req", req),
			slog.Any("error", err),
		)
		return data, errorx.ErrInternalServerError
	}

	go func() {
		defer close(data)
		for wrapper := range ch {
			if wrapper.Err != nil {
				slog.ErrorContext(ctx, "failed to query users by cursor",
					slog.Any("req", req),
					slog.Any("error", wrapper.Err),
				)
				data <- types.UserIndexResp{Error: wrapper.Err}
				return
			}
			for _, originalUser := range wrapper.Users {
				var tags []types.RepoTag
				for _, utag := range originalUser.Tags {
					tags = append(tags, types.RepoTag{
						ID:       utag.ID,
						Name:     utag.Tag.Name,
						Category: utag.Tag.Category,
						Group:    utag.Tag.Group,
						BuiltIn:  utag.Tag.BuiltIn,
						Scope:    utag.Tag.Scope,
						I18nKey:  utag.Tag.I18nKey,
					})
				}
				exportUser := &types.User{
					Username:     originalUser.Username,
					Nickname:     originalUser.NickName,
					Avatar:       originalUser.Avatar,
					Tags:         tags,
					Email:        originalUser.Email,
					UUID:         originalUser.UUID,
					Bio:          originalUser.Bio,
					Homepage:     originalUser.Homepage,
					Phone:        originalUser.Phone,
					PhoneArea:    originalUser.PhoneArea,
					Roles:        originalUser.Roles(),
					Admin:        originalUser.HasAdminRole(),
					SuperAdmin:   originalUser.HasSuperAdminPermission(),
					VerifyStatus: string(originalUser.VerifyStatus),
					Labels:       originalUser.Labels,
					LastLoginAt:  originalUser.LastLoginAt,
					CreatedAt:    originalUser.CreatedAt,
				}

				select {
				case <-ctx.Done():
					slog.InfoContext(ctx, "stream export canceled while writing data", slog.String("reason", ctx.Err().Error()))
					data <- types.UserIndexResp{Error: ctx.Err()}
					return
				case data <- types.UserIndexResp{Users: []*types.User{exportUser}}:
				}
			}
		}

	}()

	slog.InfoContext(ctx, "stream export completed successfully")
	return data, nil
}

func (c *userComponentImpl) VerifyFederationToken(ctx context.Context, token string) (*types.JWTClaims, string, error) {
	cu, err := c.sso.GetUserInfo(ctx, token)
	if err != nil {
		slog.WarnContext(ctx, "failed to get user info from sso",
			slog.Any("error", err),
		)
		if errors.Is(err, errorx.ErrInvalidJWT) {
			return nil, "", err
		}
		return nil, "", errorx.UserNotFound(err, errorx.Ctx().Set("operation", "verify federation token"))
	}
	if cu == nil || cu.UUID == "" {
		return nil, "", errorx.InvalidJWT(errors.New("federation user identity is missing"), nil)
	}

	user, err := c.userStore.FindByUUID(ctx, cu.UUID)
	if err != nil {
		slog.WarnContext(ctx, "failed to check user existence by uuid in db",
			slog.Any("uuid", cu.UUID),
			slog.Any("error", err),
		)
		return nil, "", errorx.UserNotFound(err, errorx.Ctx().Set("uuid", cu.UUID))
	}
	if user == nil {
		slog.WarnContext(ctx, "user not found in db",
			slog.Any("uuid", cu.UUID),
		)
		return nil, "", errorx.UserNotFound(err, errorx.Ctx().Set("uuid", cu.UUID))
	}
	if cu.RegProvider == "" || user.RegProvider != cu.RegProvider {
		slog.WarnContext(ctx, "user reg_provider mismatch in federation token verification",
			slog.String("uuid", cu.UUID),
			slog.String("expected_provider", cu.RegProvider),
			slog.String("actual_provider", user.RegProvider),
		)
		return nil, "", errorx.Forbidden(
			fmt.Errorf("user uuid '%s' is already bound to provider '%s', refusing cross-source bind from provider '%s'", cu.UUID, user.RegProvider, cu.RegProvider),
			errorx.Ctx().Set("uuid", cu.UUID),
		)
	}

	return c.generateLocalJWT(ctx, user)
}
