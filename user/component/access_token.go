package component

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"opencsg.com/csghub-server/builder/accounting"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	rebacfactory "opencsg.com/csghub-server/builder/rebac/factory"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/cryptox"
)

var ErrUserNotFound = errors.New("user not found, please login first")

type AccessTokenComponent interface {
	Create(ctx context.Context, req *types.CreateUserTokenRequest) (*database.AccessToken, error)
	Delete(ctx context.Context, req *types.DeleteUserTokenRequest) error
	Check(ctx context.Context, req *types.CheckAccessTokenReq) (types.CheckAccessTokenResp, error)
	GetTokens(ctx context.Context, req *types.GetAccessTokenRequest) ([]types.CheckAccessTokenResp, error)
	RefreshToken(ctx context.Context, req *types.RefreshTokenReq) (types.CheckAccessTokenResp, error)
	GetOrCreateFirstAvaiToken(ctx context.Context, userName, app, tokenName string) (string, error)
	// GetOrCreateFirstUsableTokenInNs resolves the raw value of the first
	// usable (active, unexpired) token scoped to req.NSUUID, minting
	// tokenName in that namespace when none exists. This is a
	// credential-resolution path for machine consumers: unlike the
	// GetTokens list API the result is the real secret, never a masked
	// display value.
	GetOrCreateFirstUsableTokenInNs(ctx context.Context, req *types.GetAccessTokenRequest, tokenName string) (string, error)
	Update(ctx context.Context, req *types.UpdateAPIKeyRequest) (*types.CheckAccessTokenResp, error)
	SetActive(ctx context.Context, req *types.UpdateAPIKeyStatusRequest) (*types.CheckAccessTokenResp, error)
	GetAPIKeyQuotas(ctx context.Context, apiKey string) ([]database.AccountAccessTokenQuota, error)
	GetOrCreateBuiltinAPIKey(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error)
	// GetPlaygroundBuiltinKey resolves the built-in AI Gateway key for a
	// server-side playground request (personal namespace or an organization the
	// caller belongs to). Internal, server-to-server only: the raw bearer is
	// returned to the API service and never reaches a browser.
	GetPlaygroundBuiltinKey(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error)
	// GetBuiltinAPIKeyDisplay reads an existing builtin key as a masked projection.
	GetBuiltinAPIKeyDisplay(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error)
}

// NewAccessTokenComponent creates the shared credential component and personal token manager.
func NewAccessTokenComponent(config *config.Config) (*accessTokenComponentImpl, error) {
	var err error
	ac, err := accounting.NewAccountingClient(config)
	if err != nil {
		return nil, fmt.Errorf("fail to create accounting clent,error:%w", err)
	}
	c := &accessTokenComponentImpl{}
	c.ts = database.NewAccessTokenStore()
	c.personal = database.NewPersonalAccessTokenStore()
	c.us = database.NewUserStore()
	c.nsStore = database.NewNamespaceStore()
	c.rebac, err = rebacfactory.NewAuthorizer()
	if err != nil {
		return nil, fmt.Errorf("failed to create ReBAC authorizer: %w", err)
	}
	c.orgStore = database.NewOrgStore(config.IsHierarchicalOrganization(), nil)
	c.gs, err = git.NewGitServer(config)
	if err != nil {
		return nil, fmt.Errorf("fail to create git server,error:%w", err)
	}
	c.acctClient = ac
	c.config = config
	c.mc, err = NewMemberComponent(config)
	c.tokenQuotaStore = database.NewAccountAccessTokenQuotaStore()
	c.accountBillStore = database.NewAccountBillStore()
	c.cache = sharedAuthCacheInvalidationClient(config)
	if err != nil {
		return nil, fmt.Errorf("fail to create member component,error:%w", err)
	}
	return c, nil
}

type accessTokenComponentImpl struct {
	ts               database.AccessTokenStore
	personal         database.PersonalAccessTokenStore
	us               database.UserStore
	nsStore          database.NamespaceStore
	orgStore         database.OrgStore
	gs               gitserver.GitServer
	acctClient       accounting.AccountingClient
	config           *config.Config
	mc               MemberComponent
	tokenQuotaStore  database.AccountAccessTokenQuotaStore
	accountBillStore database.AccountBillStore
	cache            cache.RedisClient
	// rebac checks namespace permissions for namespace-scoped API keys.
	rebac rebac.Authorizer
}

// Create accepts a permanent credential or a future deadline.
func (c *accessTokenComponentImpl) Create(ctx context.Context, req *types.CreateUserTokenRequest) (*database.AccessToken, error) {
	if err := validateTokenExpiration(req.ExpiredAt); err != nil {
		return nil, err
	}
	user, err := c.authorizeTokenCreation(ctx, req)
	if err != nil {
		return nil, err
	}
	token := &database.AccessToken{
		Name: req.TokenName, UserID: user.ID, Application: req.Application,
		Permission: req.Permission, IsActive: true, ExpiredAt: req.ExpiredAt,
	}
	if req.Application != types.AccessTokenAppGit {
		token.NsUUID = req.NSUUID
	}
	var quotas []*database.AccountAccessTokenQuota
	if req.Application == types.AccessTokenAppAIGateway {
		token.Token, err = generateOrgAPIKey("gk", 32)
		if err != nil {
			return nil, fmt.Errorf("failed to generate api key, error:%w", err)
		}
		token.TokenType = types.AccessTokenTypeOwner
		token.BoundUserUUID = req.BoundUserUUID
		quotas, err = c.buildNewAccessTokenQuotas(token, req)
		if err != nil {
			return nil, fmt.Errorf("failed to build API key quotas, error: %w", err)
		}
	} else {
		token.Token = c.genUnique()
	}

	err = c.createUserToken(ctx, token, user, quotas)
	if err != nil {
		return nil, fmt.Errorf("failed to create database user access token,error:%w", err)
	}

	if req.Application == types.AccessTokenAppMirror {
		quota, err := c.acctClient.GetQuotaByID(req.Username)
		if err != nil {
			return nil, fmt.Errorf("failed to get quota by username,error:%w", err)
		}
		if quota == nil {
			_, err := c.acctClient.CreateOrUpdateQuota(req.Username, types.AcctQuotaReq{
				RepoCountLimit: c.config.MultiSync.DefaultRepoCountLimit,
				SpeedLimit:     c.config.MultiSync.DefaultSpeedLimit,
				TrafficLimit:   c.config.MultiSync.DefaultTrafficLimit,
			})
			if err != nil {
				return nil, fmt.Errorf("failed to create quota for new mirror token,error:%w", err)
			}
		}
	}

	return token, nil
}

// authorizeTokenCreation checks the issuer and any name constraints that
// are not enforced under a store transaction.
func (c *accessTokenComponentImpl) authorizeTokenCreation(ctx context.Context, req *types.CreateUserTokenRequest) (database.User, error) {
	// Reject unsupported bindings before authorization or any credential writes.
	if err := c.validateMemberBinding(req.BoundUserUUID); err != nil {
		return database.User{}, err
	}
	if c.config.IsMultiSyncReadOnlyAccount(req.Username) && req.Application != types.AccessTokenAppMirror {
		return database.User{}, errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
	}
	var (
		exist bool
		err   error
		user  database.User
	)

	if len(req.NSUUID) > 0 {
		// api keys as namespace scoped
		var namespaceType database.NamespaceType
		user, namespaceType, err = c.validateNamespacePermission(ctx, req)
		if err != nil {
			return database.User{}, fmt.Errorf("failed to check namespace %s permission, error:%w", req.NSUUID, err)
		}
		// Organization custom key names are checked under the store transaction lock.
		if req.Application != types.AccessTokenAppAIGateway || namespaceType != database.OrgNamespace {
			exist, err = c.ts.IsExistByUUID(ctx, req.NSUUID, req.TokenName, string(req.Application))
		}
	} else {
		// support origin token create
		user, err = c.us.FindByUsername(ctx, req.Username)
		if err != nil {
			return database.User{}, fmt.Errorf("failed to find user, error:%w", err)
		}
		// Git names and the cap are checked together under the owner lock on insert.
		if req.Application != types.AccessTokenAppGit {
			exist, err = c.ts.IsExist(ctx, req.Username, req.TokenName, string(req.Application))
		}
	}

	if err != nil {
		return database.User{}, fmt.Errorf("failed to check if token exists,error:%w", err)
	}
	if c.config.IsMultiSyncReadOnlyAccount(user.Username) && req.Application != types.AccessTokenAppMirror {
		return database.User{}, errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
	}

	if exist {
		return database.User{}, fmt.Errorf("token name duplicated, token_name:%s, app:%s", req.TokenName, req.Application)
	}
	return user, nil
}

func (c *accessTokenComponentImpl) genUnique() string {
	// TODO:change
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}

// Delete revokes a namespace key idempotently or removes a legacy personal token.
func (c *accessTokenComponentImpl) Delete(ctx context.Context, req *types.DeleteUserTokenRequest) error {
	if req.NSUUID != "" {
		token, err := c.findNamespaceAPIKey(ctx, req.ID, req.NSUUID)
		if err != nil {
			return err
		}
		if token.TokenType == types.AccessTokenTypeBuiltIn {
			return errorx.ErrUnauthorized
		}
		if _, _, err := c.validateNamespacePermission(ctx, req); err != nil {
			return err
		}
		if err := c.ts.DeleteByID(ctx, req.ID); err != nil {
			return err
		}
		publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
			Kind:    types.AuthCacheInvalidateTokenID,
			TokenID: req.ID,
		})
		return nil
	}

	// Preserve the legacy username and token-name lookup.
	exist, err := c.us.IsExist(ctx, req.Username)
	if !exist {
		return fmt.Errorf("user does not exists,error:%w", err)
	}
	exist, err = c.ts.IsExist(ctx, req.Username, req.TokenName, string(req.Application))
	if err != nil {
		return fmt.Errorf("failed to check if token exists,error:%w", err)
	}
	if !exist {
		return errorx.ErrNotFound
	}
	var deletedTokenID int64
	if req.Application == types.AccessTokenAppAIGateway && c.cache != nil {
		if existing, lookupErr := c.ts.FindByTokenName(ctx, req.Username, req.TokenName, string(req.Application)); lookupErr == nil && existing != nil {
			deletedTokenID = existing.ID
		}
	}
	if err := c.ts.Delete(ctx, req.Username, req.TokenName, string(req.Application)); err != nil {
		return fmt.Errorf("failed to delete database user access token,error,error:%w", err)
	}
	if deletedTokenID > 0 {
		publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
			Kind:    types.AuthCacheInvalidateTokenID,
			TokenID: deletedTokenID,
		})
	}
	return nil
}

// findNamespaceAPIKey includes revoked rows so authorized retries can validate
// the original namespace and key type.
func (c *accessTokenComponentImpl) findNamespaceAPIKey(ctx context.Context, id int64, namespaceUUID string) (*database.AccessToken, error) {
	token, err := c.ts.GetByID(ctx, id)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return nil, errorx.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find API key by ID: %w", err)
	}
	if token.NsUUID != namespaceUUID || token.Application != types.AccessTokenAppAIGateway {
		return nil, errorx.ErrNotFound
	}
	return token, nil
}

// Check verifies a retained token and the account or organization that authorizes its use.
func (c *accessTokenComponentImpl) Check(ctx context.Context, req *types.CheckAccessTokenReq) (types.CheckAccessTokenResp, error) {
	var resp types.CheckAccessTokenResp
	t, err := c.ts.FindByToken(ctx, req.Token, req.Application)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return resp, errorx.ErrNotFound
		}
		return resp, err
	}

	user, organizationKey, err := c.checkTokenAccount(ctx, t)
	if err != nil {
		return resp, err
	}
	resp.OrganizationKey = organizationKey

	resp.ID = t.ID
	resp.Token = t.Token
	resp.TokenName = t.Name
	resp.Application = t.Application
	resp.Permission = t.Permission
	resp.Username = user.Username
	resp.UserUUID = user.UUID
	resp.ExpireAt = t.ExpiredAt
	resp.NSUUID = t.NsUUID
	resp.CreatedAt = t.CreatedAt
	resp.UpdatedAt = t.UpdatedAt
	resp.TokenType = string(t.TokenType)
	resp.IsActive = t.IsActive
	resp.BoundUserUUID = t.BoundUserUUID
	if req.IncludeQuotas && t.Application == types.AccessTokenAppAIGateway {
		quotas, loaded, err := c.loadAccessTokenQuotas(ctx, t.ID)
		if err != nil {
			return types.CheckAccessTokenResp{}, err
		}
		resp.Quotas = quotas
		resp.QuotasLoaded = loaded
	}
	return resp, nil
}

func (c *accessTokenComponentImpl) GetTokens(ctx context.Context, req *types.GetAccessTokenRequest) ([]types.CheckAccessTokenResp, error) {
	if req.NSUUID != "" {
		tokens, _, err := c.listNamespaceTokens(ctx, req)
		return tokens, err
	}
	tokens, err := c.ts.FindByUser(ctx, req.Username, string(req.Application))
	if err != nil {
		return nil, err
	}
	return c.describeAccessTokens(ctx, tokens, false), nil
}

// ListNamespaceAPIKeys returns masked keys and the creation policy for their authorized namespace.
func (c *accessTokenComponentImpl) ListNamespaceAPIKeys(ctx context.Context, req *types.GetAccessTokenRequest) (*types.NamespaceAPIKeyList, error) {
	if req == nil || req.NSUUID == "" || req.Application != types.AccessTokenAppAIGateway {
		return nil, fmt.Errorf("namespace API key list requires a namespace and the AI gateway application")
	}
	keys, namespaceType, err := c.listNamespaceTokens(ctx, req)
	if err != nil {
		return nil, err
	}
	limit, err := c.namespaceAPIKeyLimit(namespaceType)
	if err != nil {
		return nil, err
	}
	return &types.NamespaceAPIKeyList{Tokens: keys, Limit: limit}, nil
}

func (c *accessTokenComponentImpl) listNamespaceTokens(ctx context.Context, req *types.GetAccessTokenRequest) ([]types.CheckAccessTokenResp, database.NamespaceType, error) {
	user, namespaceType, err := c.validateNamespacePermission(ctx, &types.CreateUserTokenRequest{
		Username:    req.Username,
		OpUUID:      req.OpUUID,
		NSUUID:      req.NSUUID,
		Application: req.Application,
	})
	if err != nil {
		return nil, "", fmt.Errorf("failed to check namespace %s permission, error:%w", req.NSUUID, err)
	}
	if _, err := c.checkOrCreateBuiltinAPIKey(ctx, req, user); err != nil {
		return nil, "", err
	}
	tokens, err := c.ts.FindByNsUUID(ctx, req.NSUUID, string(req.Application))
	if err != nil {
		return nil, "", err
	}
	return c.describeAccessTokens(ctx, tokens, true), namespaceType, nil
}

// describeAccessTokens projects listed credentials with their display metadata and quotas.
func (c *accessTokenComponentImpl) describeAccessTokens(ctx context.Context, tokens []database.AccessToken, namespaceScoped bool) []types.CheckAccessTokenResp {
	var descriptions []types.CheckAccessTokenResp
	for _, t := range tokens {
		var resp types.CheckAccessTokenResp
		resp.ID = t.ID
		if namespaceScoped {
			resp.Token = maskToken(t.Token)
			resp.BoundUserUUID = t.BoundUserUUID
			if t.BoundUserUUID != "" && t.BoundUser != nil {
				resp.BoundUserName = t.BoundUser.NickName
				resp.BoundUserUsername = t.BoundUser.Username
			}
		} else {
			resp.Token = t.Token
		}
		resp.TokenName = t.Name
		resp.Application = t.Application
		resp.Permission = t.Permission
		if t.User != nil {
			resp.Username = t.User.Username
			resp.UserUUID = t.User.UUID
		}
		resp.ExpireAt = t.ExpiredAt
		resp.NSUUID = t.NsUUID
		resp.CreatedAt = t.CreatedAt
		resp.UpdatedAt = t.UpdatedAt
		resp.TokenType = string(t.TokenType)
		resp.IsActive = t.IsActive

		quotas, err := c.tokenQuotaStore.FindByTokenID(ctx, t.ID)
		if err != nil {
			slog.ErrorContext(ctx, "failed to find access token quota for tokenID",
				slog.Any("tokenID", t.ID), slog.Any("error", err))
		} else {
			for _, q := range quotas {
				resp.Quotas = append(resp.Quotas, types.AccountAccessTokenQuotaResp{
					ID:             q.ID,
					QuotaType:      q.QuotaType,
					QuotaValueType: q.ValueType,
					Usage:          q.Usage,
					Quota:          q.Quota,
					PeriodStart:    q.PeriodStart,
					PeriodEnd:      q.PeriodEnd,
					Allocation:     q.Allocation,
					LastUsedAt:     q.LastUsedAt,
				})
			}
		}
		descriptions = append(descriptions, resp)
	}
	return descriptions
}

// RefreshToken rotates the selected legacy credential using its application's policy.
func (c *accessTokenComponentImpl) RefreshToken(ctx context.Context, refreshReq *types.RefreshTokenReq) (types.CheckAccessTokenResp, error) {
	if err := validateTokenExpiration(refreshReq.NewExpiredAt); err != nil {
		return types.CheckAccessTokenResp{}, err
	}
	if refreshReq.NSUUID == "" && refreshReq.App == string(types.AccessTokenAppGit) {
		return c.refreshActivePersonalToken(ctx, refreshReq)
	}
	source, err := c.rotationSource(ctx, refreshReq)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return types.CheckAccessTokenResp{}, errorx.ErrNotFound
		}
		return types.CheckAccessTokenResp{}, err
	}
	expiry := refreshReq.NewExpiredAt
	if expiry.IsZero() && !refreshReq.ClearExpiration && source.ExpiredAt.After(time.Now()) {
		expiry = source.ExpiredAt
	}
	var secret string
	if source.Application == types.AccessTokenAppAIGateway {
		secret, err = generateOrgAPIKey("gk", 32)
		if err != nil {
			return types.CheckAccessTokenResp{}, fmt.Errorf("generate replacement API key: %w", err)
		}
	} else {
		secret = c.genUnique()
	}

	replacement := source
	if refreshReq.NSUUID != "" {
		replacement.Token = secret
		replacement.ExpiredAt = expiry
		err = c.ts.UpdateToken(ctx, replacement)
	} else {
		replacement, err = c.ts.Refresh(ctx, source, secret, expiry)
	}
	if err != nil {
		return types.CheckAccessTokenResp{}, fmt.Errorf("replace access token: %w", err)
	}
	if source.Application == types.AccessTokenAppAIGateway {
		// A legacy refresh creates a new row. Invalidate the original ID.
		publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
			Kind: types.AuthCacheInvalidateTokenID, TokenID: source.ID,
		})
	}
	return refreshedAccessToken(replacement), nil
}

// rotationSource keeps legacy application rotation separate from authorized
// namespace rotation, even when the caller originally created the key.
func (c *accessTokenComponentImpl) rotationSource(ctx context.Context, req *types.RefreshTokenReq) (*database.AccessToken, error) {
	if req.NSUUID == "" {
		token, err := c.ts.FindByTokenName(ctx, req.Username, req.TokenName, req.App)
		if err != nil {
			return nil, err
		}
		if token.NsUUID != "" {
			return nil, errorx.ErrNotFound
		}
		return token, nil
	}
	user, scope, err := c.validateNamespacePermission(ctx, &types.CreateUserTokenRequest{
		Username: req.Username, OpUUID: req.OpUUID, NSUUID: req.NSUUID,
	})
	if err != nil {
		return nil, err
	}
	token, err := c.ts.FindBuiltinByNsUUID(ctx, req.NSUUID, req.App)
	if err != nil {
		return nil, err
	}
	if scope == database.OrgNamespace && token.TokenType == types.AccessTokenTypeBuiltIn {
		token.UserID = user.ID
		token.User = &user
	}
	return token, nil
}

// refreshedAccessToken preserves the response fields used by legacy refresh callers.
func refreshedAccessToken(newToken *database.AccessToken) types.CheckAccessTokenResp {
	var resp types.CheckAccessTokenResp
	resp.ID = newToken.ID
	resp.Token = newToken.Token
	resp.TokenName = newToken.Name
	resp.Application = newToken.Application
	resp.Permission = newToken.Permission
	if newToken.User != nil {
		resp.Username = newToken.User.Username
		resp.UserUUID = newToken.User.UUID
	}
	resp.ExpireAt = newToken.ExpiredAt
	resp.TokenType = string(newToken.TokenType)
	resp.NSUUID = newToken.NsUUID
	resp.CreatedAt = newToken.CreatedAt
	resp.UpdatedAt = newToken.UpdatedAt
	resp.IsActive = newToken.IsActive

	return resp
}

// GetOrCreateFirstAvaiToken reuses a usable token or creates one for the caller.
func (c *accessTokenComponentImpl) GetOrCreateFirstAvaiToken(ctx context.Context, userName, app, tokenName string) (string, error) {
	if c.config.IsMultiSyncReadOnlyAccount(userName) && types.AccessTokenApp(app) != types.AccessTokenAppMirror {
		return "", errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
	}
	if types.AccessTokenApp(app) == types.AccessTokenAppStarship && (tokenName == "codesouler-vscode" || tokenName == "codesouler-jetbrains") {
		return c.resolveIDEToken(ctx, userName, tokenName)
	}
	tokenReq := &types.GetAccessTokenRequest{
		Username:    userName,
		Application: types.AccessTokenApp(app),
	}

	tokens, err := c.GetTokens(ctx, tokenReq)
	if err != nil {
		return "", fmt.Errorf("failed to select user %s access %s tokens, error:%w", userName, app, err)
	}
	for _, token := range tokens {
		if token.ExpireAt.IsZero() || token.ExpireAt.After(time.Now()) {
			return token.Token, nil
		}
	}

	req := types.CreateUserTokenRequest{
		Username:    userName,
		TokenName:   tokenName,
		Application: types.AccessTokenApp(app),
		Permission:  "",
	}

	token, err := c.Create(ctx, &req)
	if req.Application == types.AccessTokenAppGit &&
		(errors.Is(err, errorx.ErrAccessTokenNameExists) || errors.Is(err, errorx.ErrAccessTokenLimitReached)) {
		return c.resolveGitTokenAfterCreationConflict(ctx, req, err)
	}
	if err != nil {
		return "", fmt.Errorf("failed to create user %s access %s token, error:%w", userName, app, err)
	}

	return token.Token, nil
}

// GetOrCreateFirstUsableTokenInNs implements the credential-resolution
// contract declared on the interface: raw value, namespace-scoped, usable
// only. It deliberately bypasses GetTokens, which masks the token value
// for display whenever NSUUID is set (the list API is for humans; this
// path is for the egress credential injection).
func (c *accessTokenComponentImpl) GetOrCreateFirstUsableTokenInNs(ctx context.Context, req *types.GetAccessTokenRequest, tokenName string) (string, error) {
	if req == nil || req.NSUUID == "" {
		return "", fmt.Errorf("namespace UUID is required for scoped credential resolution")
	}
	if c.config.IsMultiSyncReadOnlyAccount(req.Username) && req.Application != types.AccessTokenAppMirror {
		return "", errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
	}
	tokens, err := c.ts.FindByNsUUID(ctx, req.NSUUID, string(req.Application))
	if err != nil {
		return "", fmt.Errorf("failed to select tokens in namespace %s, error: %w", req.NSUUID, err)
	}
	// A stale record carrying the fallback name blocks Create's duplicate
	// check (IsExistByUUID matches expired and disabled records too), so
	// the refresh happens in place instead: fresh secret and active status.
	var staleReserved *database.AccessToken
	for i := range tokens {
		t := &tokens[i]
		if !t.IsActive || (!t.ExpiredAt.IsZero() && !t.ExpiredAt.After(time.Now())) {
			if t.Name == tokenName && staleReserved == nil {
				staleReserved = t
			}
			continue
		}
		return t.Token, nil
	}
	if staleReserved != nil {
		return c.refreshReservedToken(ctx, req, staleReserved)
	}
	created, err := c.Create(ctx, &types.CreateUserTokenRequest{
		Username:    req.Username,
		NSUUID:      req.NSUUID,
		TokenName:   tokenName,
		Application: req.Application,
		Permission:  "",
	})
	if err != nil {
		return "", fmt.Errorf("failed to create token %s in namespace %s, error: %w", tokenName, req.NSUUID, err)
	}
	return created.Token, nil
}

// refreshReservedToken revives a stale record carrying the resolver's
// fallback name: a fresh secret and the active flag back
// on, persisted in place so later resolutions find it usable under the
// same scoped query (name and namespace never change).
func (c *accessTokenComponentImpl) refreshReservedToken(ctx context.Context, req *types.GetAccessTokenRequest, stale *database.AccessToken) (string, error) {
	keyValue, err := generateOrgAPIKey("gk", 32)
	if err != nil {
		return "", fmt.Errorf("failed to generate replacement credential, error: %w", err)
	}
	stale.Token = keyValue
	if !stale.ExpiredAt.After(time.Now()) {
		stale.ExpiredAt = time.Time{}
	}
	stale.IsActive = true
	if err := c.ts.UpdateToken(ctx, stale); err != nil {
		return "", fmt.Errorf("failed to refresh token %s in namespace %s, error: %w", stale.Name, req.NSUUID, err)
	}
	publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
		Kind:    types.AuthCacheInvalidateTokenID,
		TokenID: stale.ID,
	})
	return stale.Token, nil
}

// createUserToken applies personal and edition-specific limits and persists the token with its quotas.
func (c *accessTokenComponentImpl) createUserToken(ctx context.Context, newToken *database.AccessToken, user database.User, quotas []*database.AccountAccessTokenQuota) error {
	if err := c.setAccessTokenCreationLimit(ctx, newToken, user); err != nil {
		return err
	}
	if newToken.Application == types.AccessTokenAppGit && newToken.NsUUID == "" {
		newToken.CreationLimit = &c.config.User.PersonalAccessTokenLimit
	}
	// Convert slice of pointers to slice of values for the store.
	var quotaValues []database.AccountAccessTokenQuota
	if len(quotas) > 0 {
		for _, q := range quotas {
			if q != nil {
				quotaValues = append(quotaValues, *q)
			}
		}
	}
	err := c.ts.Create(ctx, newToken, quotaValues)
	if err != nil {
		return fmt.Errorf("failed to create user %s new %s token, error: %w", user.Username, newToken.Application, err)
	}

	return nil
}

// validateNamespacePermission authorizes the caller and returns the resolved namespace type.
func (c *accessTokenComponentImpl) validateNamespacePermission(ctx context.Context, req *types.CreateUserTokenRequest) (database.User, database.NamespaceType, error) {
	// Validate that the UUID is a valid namespace UUID
	ns, err := c.nsStore.FindByUUID(ctx, req.NSUUID)
	if err != nil {
		return database.User{}, "", fmt.Errorf("failed to find namespace by uuid, uuid: %s, error: %w", req.NSUUID, err)
	}

	user, err := c.us.FindByUsername(ctx, req.Username, types.UserWithAdminPermissions)
	if err != nil {
		return database.User{}, "", fmt.Errorf("failed to find user by username: %s error: %w", req.Username, err)
	}

	// Check if the current user can administer the namespace, including personal namespaces.
	if c.rebac == nil {
		return database.User{}, "", fmt.Errorf("ReBAC authorizer is required")
	}
	decision, err := c.rebac.Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.NamespaceCanAdmin,
		Object:      rebac.NamespaceObject(ns.UUID),
		Consistency: rebac.ConsistencyHigher,
	})
	if err != nil {
		return database.User{}, "", fmt.Errorf("failed to check namespace admin permission, namespace: %s, user: %s, error: %w", ns.Path, req.Username, err)
	}
	if !decision.Allowed {
		return database.User{}, "", errorx.ErrForbiddenMsg("current user does not have permission to manage API keys in this namespace")
	}

	return user, ns.NamespaceType, nil
}

// orgMembershipForBuiltinKey reports whether user is an active member of the
// organization owning namespace nsUUID. Missing/non-organization namespaces and
// absent membership are a refusal; infrastructure failures are returned so the
// caller can surface a 500/502 instead of telling a valid member they are
// forbidden.
func (c *accessTokenComponentImpl) orgMembershipForBuiltinKey(ctx context.Context, nsUUID string, user database.User) (bool, error) {
	if c.mc == nil || nsUUID == "" || user.Username == "" {
		return false, nil
	}
	ns, err := c.nsStore.FindByUUID(ctx, nsUUID)
	if err != nil {
		if isBuiltinKeyLookupMiss(err) {
			return false, nil
		}
		return false, fmt.Errorf("find organization namespace %q for membership check: %w", nsUUID, err)
	}
	if ns.NamespaceType != database.OrgNamespace {
		return false, nil
	}
	role, err := c.mc.GetMemberRole(ctx, ns.Path, user.Username)
	if err != nil {
		slog.WarnContext(ctx, "failed to check org membership for builtin api key access",
			slog.String("namespace", ns.Path), slog.String("username", user.Username), slog.Any("error", err))
		return false, fmt.Errorf("check organization membership for %q: %w", user.Username, err)
	}
	return role != "", nil
}

func generateOrgAPIKey(prefix string, length int) (string, error) {
	randomBytes := make([]byte, length)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", fmt.Errorf("failed to generate api key random bytes: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(randomBytes)
	hash := crc32.ChecksumIEEE(randomBytes)
	checksum := fmt.Sprintf("%08x", hash)

	var keyParts []string
	keyParts = append(keyParts, prefix)
	keyParts = append(keyParts, encoded)
	keyParts = append(keyParts, checksum)

	rawKey := strings.Join(keyParts, "_")
	return rawKey, nil
}

// Update edits a live namespace API key and its quotas.
func (c *accessTokenComponentImpl) Update(ctx context.Context, req *types.UpdateAPIKeyRequest) (*types.CheckAccessTokenResp, error) {
	if req.ExpiredAt != nil {
		if err := validateTokenExpiration(*req.ExpiredAt); err != nil {
			return nil, err
		}
	}
	token, err := c.findNamespaceAPIKey(ctx, req.ID, req.NSUUID)
	if err != nil {
		return nil, err
	}

	checkReq := &types.CreateUserTokenRequest{
		Username: req.CurrentUser,
		OpUUID:   req.OpUUID,
		NSUUID:   req.NSUUID,
	}

	// Validate org namespace and admin permission
	_, _, err = c.validateNamespacePermission(ctx, checkReq)
	if err != nil {
		return nil, err
	}

	if !token.DeletedAt.IsZero() {
		return nil, errorx.ErrNotFound
	}
	if !token.IsActive {
		return nil, errorx.ErrAPIKeyEditConflict
	}

	if token.TokenType != types.AccessTokenTypeBuiltIn {
		// Update fields except built-in token type
		if req.KeyName != nil {
			token.Name = *req.KeyName
		}
		if req.ClearExpiration {
			token.ExpiredAt = time.Time{}
			token.ClearExpiration = true
		} else if req.ExpiredAt != nil {
			token.ExpiredAt = *req.ExpiredAt
		}
	}

	quotaPtrs, err := c.updateAccessTokenQuotas(ctx, token, req.Quotas)
	if err != nil {
		return nil, fmt.Errorf("failed to update API key quotas, error: %w", err)
	}

	result, err := c.ts.UpdateTokenAndQuotas(ctx, token, quotaPtrs)
	if err != nil {
		return nil, fmt.Errorf("failed to update token, error: %w", err)
	}
	publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
		Kind:    types.AuthCacheInvalidateTokenID,
		TokenID: result.ID,
	})

	quotas, err := c.tokenQuotaStore.FindByTokenID(ctx, result.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to find token quotas, error: %w", err)
	}

	resp := types.CheckAccessTokenResp{
		ID:          result.ID,
		Token:       maskToken(result.Token),
		TokenName:   result.Name,
		Application: result.Application,
		ExpireAt:    result.ExpiredAt,
		NSUUID:      result.NsUUID,
		CreatedAt:   result.CreatedAt,
		UpdatedAt:   result.UpdatedAt,
		TokenType:   string(result.TokenType),
		IsActive:    result.IsActive,
	}
	for _, q := range quotas {
		resp.Quotas = append(resp.Quotas, types.AccountAccessTokenQuotaResp{
			ID:             q.ID,
			QuotaType:      q.QuotaType,
			QuotaValueType: q.ValueType,
			Usage:          q.Usage,
			Quota:          q.Quota,
			PeriodStart:    q.PeriodStart,
			PeriodEnd:      q.PeriodEnd,
			Allocation:     q.Allocation,
			LastUsedAt:     q.LastUsedAt,
		})
	}

	return &resp, nil
}

// SetActive changes a custom key's state. A revoked key can only be disabled.
func (c *accessTokenComponentImpl) SetActive(ctx context.Context, req *types.UpdateAPIKeyStatusRequest) (*types.CheckAccessTokenResp, error) {
	token, err := c.findNamespaceAPIKey(ctx, req.ID, req.NSUUID)
	if err != nil {
		return nil, err
	}
	if token.TokenType == types.AccessTokenTypeBuiltIn {
		return nil, errorx.ErrUnauthorized
	}

	checkReq := &types.CreateUserTokenRequest{
		Username: req.CurrentUser,
		OpUUID:   req.OpUUID,
		NSUUID:   req.NSUUID,
	}
	// Validate org namespace and admin permission
	if _, _, err = c.validateNamespacePermission(ctx, checkReq); err != nil {
		return nil, err
	}

	state, err := c.ts.SetActiveByID(ctx, req.ID, *req.IsActive)
	if err != nil {
		return nil, fmt.Errorf("failed to change api key active state, error: %w", err)
	}
	publishAuthCacheInvalidation(ctx, c.cache, types.AuthCacheInvalidationEvent{
		Kind:    types.AuthCacheInvalidateTokenID,
		TokenID: token.ID,
	})

	updatedAt := token.UpdatedAt
	if !state.UpdatedAt.IsZero() {
		updatedAt = state.UpdatedAt
	}

	resp := &types.CheckAccessTokenResp{
		ID:          token.ID,
		Token:       maskToken(token.Token),
		TokenName:   token.Name,
		Application: token.Application,
		ExpireAt:    token.ExpiredAt,
		NSUUID:      token.NsUUID,
		CreatedAt:   token.CreatedAt,
		UpdatedAt:   updatedAt,
		TokenType:   string(token.TokenType),
		IsActive:    state.IsActive,
	}
	return resp, nil
}

func maskToken(token string) string {
	return cryptox.MaskCredential(token)
}

func (c *accessTokenComponentImpl) GetOrCreateBuiltinAPIKey(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error) {
	checkReq := &types.CreateUserTokenRequest{
		Username: req.Username,
		OpUUID:   req.OpUUID,
		NSUUID:   req.NSUUID,
	}

	// Validate org namespace and admin permission.
	user, _, err := c.validateNamespacePermission(ctx, checkReq)
	if err != nil {
		return nil, err
	}

	defaultToken, err := c.checkOrCreateBuiltinAPIKey(ctx, req, user)
	if err != nil {
		return nil, err
	}

	return builtinAPIKeyResponse(defaultToken), nil
}

// GetPlaygroundBuiltinKey resolves the built-in AI Gateway key for a
// server-side playground request. It is an internal, server-to-server entry:
// the raw bearer is returned only to the API service, which injects it into the
// proxied inference request, so the key never reaches a browser (issue 3929).
//
// The selected scope is the caller's own personal namespace by default, or an
// organization namespace they are an active member of. Membership is checked on
// every request, so a removed member loses access immediately even though the
// shared key itself stays valid.
func (c *accessTokenComponentImpl) GetPlaygroundBuiltinKey(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error) {
	forbidden := errorx.ErrForbiddenMsg("current user cannot use the selected namespace")

	// The authenticated UUID is the stable identity: usernames can be renamed and
	// reassigned, so the key must never be resolved from the username alone.
	// A missing UUID, missing user or mismatched user fails closed.
	authUUID := strings.TrimSpace(req.OpUUID)
	if authUUID == "" {
		return nil, forbidden
	}
	user, err := c.us.FindByUUID(ctx, authUUID)
	if err != nil {
		if isBuiltinKeyLookupMiss(err) {
			return nil, forbidden
		}
		return nil, fmt.Errorf("find playground key user %q: %w", authUUID, err)
	}
	if user == nil || user.UUID == "" || user.UUID != authUUID {
		return nil, forbidden
	}

	var nsUUID string
	switch strings.ToLower(strings.TrimSpace(req.NamespaceType)) {
	case "", "user":
		// A user selection can only mean the caller themselves. Find the
		// personal namespace on the user row (which also contains organizations
		// the user created) and require type=user plus ownership, so a renamed
		// username or a forged uuid cannot widen the scope.
		for i := range user.Namespaces {
			ns := &user.Namespaces[i]
			if ns.NamespaceType == database.UserNamespace && ns.UserID == user.ID {
				nsUUID = ns.UUID
				break
			}
		}
		if nsUUID == "" {
			return nil, forbidden
		}
	case "organization":
		nsUUID = strings.TrimSpace(req.NSUUID)
		if nsUUID == "" {
			return nil, forbidden
		}
		// orgMembershipForBuiltinKey rejects personal namespaces and
		// non-members, and re-checks the organization membership in the
		// database for every request. Infrastructure failures propagate so the
		// API service can answer 502 instead of a misleading 403.
		allowed, membershipErr := c.orgMembershipForBuiltinKey(ctx, nsUUID, *user)
		if membershipErr != nil {
			return nil, fmt.Errorf("check playground organization membership: %w", membershipErr)
		}
		if !allowed {
			return nil, forbidden
		}
	default:
		return nil, forbidden
	}

	token, err := c.checkOrCreateBuiltinAPIKey(ctx, &types.GetAccessTokenRequest{
		Username:    user.Username,
		OpUUID:      req.OpUUID,
		NSUUID:      nsUUID,
		Application: types.AccessTokenAppAIGateway,
	}, *user)
	if err != nil {
		return nil, fmt.Errorf("get or create playground builtin key: %w", err)
	}
	return builtinAPIKeyResponse(token), nil
}

// isBuiltinKeyLookupMiss reports the errors that mean "no such row" for the
// namespace/user lookups feeding the playground key resolution.
func isBuiltinKeyLookupMiss(err error) bool {
	return errors.Is(err, errorx.ErrNotFound) ||
		errors.Is(err, errorx.ErrDatabaseNoRows) ||
		errors.Is(err, sql.ErrNoRows)
}

// GetBuiltinAPIKeyDisplay applies the existing namespace authorization and never
// creates a credential. Missing keys return an empty display response.
func (c *accessTokenComponentImpl) GetBuiltinAPIKeyDisplay(ctx context.Context, req *types.GetAccessTokenRequest) (*types.CheckAccessTokenResp, error) {
	checkReq := &types.CreateUserTokenRequest{Username: req.Username, OpUUID: req.OpUUID, NSUUID: req.NSUUID}
	if _, _, err := c.validateNamespacePermission(ctx, checkReq); err != nil {
		return nil, err
	}
	token, err := c.ts.FindBuiltinByNsUUID(ctx, req.NSUUID, string(types.AccessTokenAppAIGateway))
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, nil
	}
	resp := builtinAPIKeyResponse(token)
	resp.Token = maskToken(token.Token)
	return resp, nil
}

// builtinAPIKeyResponse preserves the builtin response fields for both read paths.
func builtinAPIKeyResponse(token *database.AccessToken) *types.CheckAccessTokenResp {
	return &types.CheckAccessTokenResp{
		ID:          token.ID,
		Token:       token.Token,
		TokenName:   token.Name,
		Application: token.Application,
		NSUUID:      token.NsUUID,
		ExpireAt:    token.ExpiredAt,
		CreatedAt:   token.CreatedAt,
		UpdatedAt:   token.UpdatedAt,
		TokenType:   string(token.TokenType),
		IsActive:    token.IsActive,
	}
}

func (c *accessTokenComponentImpl) checkOrCreateBuiltinAPIKey(ctx context.Context, req *types.GetAccessTokenRequest, user database.User) (*database.AccessToken, error) {
	if c.config.IsMultiSyncReadOnlyAccount(user.Username) || (req != nil && c.config.IsMultiSyncReadOnlyAccount(req.Username)) {
		return nil, errorx.ErrForbiddenMsg("multi-sync read-only account cannot create API keys")
	}
	// Try to find existing builtin API key
	token, err := c.ts.FindBuiltinByNsUUID(ctx, req.NSUUID, string(types.AccessTokenAppAIGateway))
	if err != nil && !isBuiltinKeyLookupMiss(err) {
		return nil, err
	}
	if token != nil {
		if !token.ExpiredAt.IsZero() && !token.ExpiredAt.After(time.Now()) {
			if _, err := c.refreshReservedToken(ctx, req, token); err != nil {
				return nil, err
			}
		}
		return token, nil
	}

	keyValue, err := generateOrgAPIKey("gk", 32)
	if err != nil {
		return nil, fmt.Errorf("failed to generate builtin api key, error: %w", err)
	}

	newToken := &database.AccessToken{
		Name:        string(types.AccessTokenTypeBuiltIn),
		Token:       keyValue,
		Application: types.AccessTokenAppAIGateway,
		NsUUID:      req.NSUUID,
		IsActive:    true,
		UserID:      user.ID,
		TokenType:   types.AccessTokenTypeBuiltIn,
	}
	quotas, err := c.buildNewAccessTokenQuotas(newToken, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build API key quota, error: %w", err)
	}
	var quotaValues []database.AccountAccessTokenQuota
	if len(quotas) > 0 {
		for _, q := range quotas {
			if q != nil {
				quotaValues = append(quotaValues, *q)
			}
		}
	}
	err = c.ts.Create(ctx, newToken, quotaValues)
	if errors.Is(err, errorx.ErrAPIKeyEditConflict) {
		return c.concurrentBuiltin(ctx, req.NSUUID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create builtin api key, error: %w", err)
	}

	return newToken, nil
}

// A concurrent creator owns the only persisted secret and quota set. Never
// return the discarded candidate or silently provision again on a read error.
func (c *accessTokenComponentImpl) concurrentBuiltin(ctx context.Context, namespace string) (*database.AccessToken, error) {
	key, err := c.ts.FindBuiltinByNsUUID(ctx, namespace, string(types.AccessTokenAppAIGateway))
	if err != nil {
		return nil, err
	}
	if key == nil || !key.IsActive || !key.DeletedAt.IsZero() || key.Token == "" || key.NsUUID != namespace ||
		key.Application != types.AccessTokenAppAIGateway || key.TokenType != types.AccessTokenTypeBuiltIn ||
		(!key.ExpiredAt.IsZero() && !key.ExpiredAt.After(time.Now())) {
		return nil, errorx.ErrAPIKeyEditConflict
	}
	return key, nil
}
