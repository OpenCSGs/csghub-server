package httpbase

import (
	"context"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	CurrentUserCtxVar            = "currentUser"
	CurrentUserUUIDCtxVar        = "currentUserUUID"
	CurrentAgentIDCtxVar         = "currentAgentID"
	CustomUIAgentContentIDCtxVar = "customUIAgentContentID"
	CurrentJWTSessionIDCtxVar    = "currentJWTSessionID"
	CurrentOAuthClientIDCtxVar   = "currentOAuthClientID"
	CurrentOAuthScopeCtxVar      = "currentOAuthScope"
	CurrentOAuthSessionIDCtxVar  = "currentOAuthSessionID"
	CurrentNamespaceUUIDVar      = "currentNamespaceUUID"
	AccessTokenCtxVar            = "accessToken"
	AuthTypeCtxVar               = "authType"
	CurrentUserQueryVar          = "current_user"
	CurrentUserUUIDQueryVar      = "current_user_uuid"
	HeaderLanguageKey            = "Accept-Language"
	AccessTokenNameCtxVar        = "accessTokenName"
	IPctxVar                     = "ip_address"
	APIKeyModelScopeCtxVar       = "ApiKeyModelScope"
	APIKeyPriorityScopeCtxVar    = "ApiKeyPriorityScope"
	APIKeyQuotasCtxVar           = "ApiKeyQuotas"
	AccessTokenIDCtxVar          = "accessTokenID"
	AccessTokenTypeCtxVar        = "accessTokenType"
	AccessTokenPermissionCtxVar  = "accessTokenPermission"
	MultiSyncReadOnlyCtxVar      = "multiSyncReadOnly"
	// CurrentUserPriorityCtxVar carries the authenticated user's upstream
	// channel priority, resolved by the gateway user-tags middleware. It is
	// set only for restricted users (those carrying a routing tag); a
	// missing value means unrestricted.
	CurrentUserPriorityCtxVar = "currentUserPriority"
)

type AuthType string

const (
	AuthTypeSystemApiKey     AuthType = "ApiKey"
	AuthTypeJwt              AuthType = "JWT"
	AuthTypeAgentJwt         AuthType = "AgentJWT"
	AuthTypeAgentAccessToken AuthType = "AgentAccessToken"
	AuthTypeCustomUIAgentJwt AuthType = "CustomUIAgentJWT"
	AuthTypeAccessToken      AuthType = "AccessToken"
	AuthTypeMultiSyncToken   AuthType = "MultiSyncToken"
	AuthTypeUserOrgApiKey    AuthType = "UserOrgApiKey"
	AuthTypeGitAccessToken   AuthType = "GitAccessToken"
	AuthTypeOAuthAccessToken AuthType = "OAuthAccessToken"
)

// GetCurrentUser returns the current user name from the context.
//
// user name could be previously set by parsing query string or jwt token
func GetCurrentUser(ctx *gin.Context) string {
	return ctx.GetString(CurrentUserCtxVar)
}

// SetCurrentUser preserves the authenticated username in both transport and request contexts.
func SetCurrentUser(ctx *gin.Context, user string) {
	setAuditContextValue(ctx, CurrentUserCtxVar, user)
}

// GetCurrentUserFromContext reads the authenticated username from the request
// context. Components that only receive context.Context use it to attribute
// internal calls to the originating user in audit logs.
func GetCurrentUserFromContext(ctx context.Context) string {
	user, _ := ctx.Value(CurrentUserCtxVar).(string)
	return user
}

func GetAccessToken(ctx *gin.Context) string {
	return ctx.GetString(AccessTokenCtxVar)
}

// SetAccessToken preserves the authenticated token in both contexts for existing audit consumers.
func SetAccessToken(ctx *gin.Context, token string) {
	setAuditContextValue(ctx, AccessTokenCtxVar, token)
}

func GetAuthType(ctx *gin.Context) AuthType {
	return AuthType(ctx.GetString(AuthTypeCtxVar))
}

// SetAuthType preserves the authentication method in both transport and request contexts.
func SetAuthType(ctx *gin.Context, t AuthType) {
	setAuditContextValue(ctx, AuthTypeCtxVar, string(t))
}

func GetCurrentUserUUID(ctx *gin.Context) string {
	return ctx.GetString(CurrentUserUUIDCtxVar)
}

// SetCurrentUserUUID preserves the authenticated operator UUID in both contexts.
func SetCurrentUserUUID(ctx *gin.Context, userUUID string) {
	setAuditContextValue(ctx, CurrentUserUUIDCtxVar, userUUID)
}

func GetCurrentAgentID(ctx *gin.Context) string {
	return ctx.GetString(CurrentAgentIDCtxVar)
}

// SetCurrentAgentID preserves the authenticated external agent ID in both contexts.
func SetCurrentAgentID(ctx *gin.Context, agentID string) {
	setAuditContextValue(ctx, CurrentAgentIDCtxVar, agentID)
}

// GetCustomUIAgentContentID returns the agent content ID bound to a verified
// Custom UI scoped agent JWT, or empty for all other auth types.
func GetCustomUIAgentContentID(ctx *gin.Context) string {
	return ctx.GetString(CustomUIAgentContentIDCtxVar)
}

// SetCustomUIAgentContentID records the agent content ID bound to a verified
// Custom UI scoped agent JWT in both Gin and request contexts.
func SetCustomUIAgentContentID(ctx *gin.Context, agentContentID string) {
	setAuditContextValue(ctx, CustomUIAgentContentIDCtxVar, agentContentID)
}

func GetCurrentJWTSessionID(ctx *gin.Context) string {
	return ctx.GetString(CurrentJWTSessionIDCtxVar)
}

func SetCurrentJWTSessionID(ctx *gin.Context, sessionID string) {
	ctx.Set(CurrentJWTSessionIDCtxVar, sessionID)
}

func GetCurrentNamespaceUUID(ctx *gin.Context) string {
	return ctx.GetString(CurrentNamespaceUUIDVar)
}

func SetCurrentNamespaceUUID(ctx *gin.Context, namespaceUUID string) {
	ctx.Set(CurrentNamespaceUUIDVar, namespaceUUID)
}

func GetCurrentUserLanguage(ctx *gin.Context) string {
	return ctx.GetHeader(HeaderLanguageKey)
}

func GetCurrentTokenName(ctx *gin.Context) string {
	return ctx.GetString(AccessTokenNameCtxVar)
}

func SetCurrentTokenName(ctx *gin.Context, name string) {
	ctx.Set(AccessTokenNameCtxVar, name)
}

// SetIPAddress preserves the resolved client IP in both contexts for audit attribution.
func SetIPAddress(ctx *gin.Context, ip string) {
	setAuditContextValue(ctx, IPctxVar, ip)
}

// setAuditContextValue keeps existing Gin readers and request-context audit readers consistent.
// String keys preserve the audit hook's existing contract; a missing request still permits Gin-only use.
// Deriving from the current request context retains authorization, tracing and cancellation.
func setAuditContextValue(ctx *gin.Context, key, value string) {
	ctx.Set(key, value)
	if ctx.Request != nil {
		ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), key, value))
	}
}

func GetIPAddress(ctx *gin.Context) string {
	return ctx.GetString(IPctxVar)
}

func SetAPIKeyModelScope(ctx *gin.Context, scope string) {
	ctx.Set(APIKeyModelScopeCtxVar, scope)
}

func GetAPIKeyModelScope(ctx *gin.Context) string {
	return ctx.GetString(APIKeyModelScopeCtxVar)
}

func SetAPIKeyPriorityScope(ctx *gin.Context, scope string) {
	ctx.Set(APIKeyPriorityScopeCtxVar, scope)
}

func GetAPIKeyPriorityScope(ctx *gin.Context) string {
	return ctx.GetString(APIKeyPriorityScopeCtxVar)
}

// SetAPIKeyQuotas stores preloaded API key quota records resolved during
// authentication so downstream quota/scope middlewares avoid a redundant RPC.
func SetAPIKeyQuotas(ctx *gin.Context, quotas any) {
	ctx.Set(APIKeyQuotasCtxVar, quotas)
}

// GetAPIKeyQuotas returns preloaded API key quota records if authentication
// attached them to the request context. The boolean distinguishes "loaded and
// empty" from "not loaded".
func GetAPIKeyQuotas(ctx *gin.Context) (any, bool) {
	return ctx.Get(APIKeyQuotasCtxVar)
}

func GetCurrentTokenID(ctx *gin.Context) int64 {
	return ctx.GetInt64(AccessTokenIDCtxVar)
}

func SetCurrentTokenID(ctx *gin.Context, id int64) {
	ctx.Set(AccessTokenIDCtxVar, id)
}

// GetCurrentTokenType returns the verified token's type ("builtin" or "owner").
// Empty means the identity did not carry a token type (JWT sessions, for
// example). Callers must treat empty as untrusted.
func GetCurrentTokenType(ctx *gin.Context) string {
	return ctx.GetString(AccessTokenTypeCtxVar)
}

func SetCurrentTokenType(ctx *gin.Context, tokenType string) {
	ctx.Set(AccessTokenTypeCtxVar, tokenType)
}

// SetCurrentUserPriority preserves the authenticated user's upstream channel
// priority in the gin context. It is set only for restricted users; 0 is a
// meaningful tier (the low-priority channel), so presence carries the
// "restricted" bit.
func SetCurrentUserPriority(ctx *gin.Context, priority int) {
	ctx.Set(CurrentUserPriorityCtxVar, priority)
}

// GetCurrentUserPriority returns the authenticated user's channel priority,
// or nil when the user is unrestricted (no routing tag resolved).
func GetCurrentUserPriority(ctx *gin.Context) *int {
	value, ok := ctx.Get(CurrentUserPriorityCtxVar)
	if !ok {
		return nil
	}
	priority, ok := value.(int)
	if !ok {
		return nil
	}
	return &priority
}

// GetCurrentTokenPermission returns the verified access token permission scope (for example "read" or "write").
// An empty string preserves legacy full-permission semantics.
func GetCurrentTokenPermission(ctx *gin.Context) string {
	return ctx.GetString(AccessTokenPermissionCtxVar)
}

// SetCurrentTokenPermission records the verified access token permission scope on the request context.
func SetCurrentTokenPermission(ctx *gin.Context, permission string) {
	ctx.Set(AccessTokenPermissionCtxVar, permission)
}

// IsReadOnlyTokenPermission reports whether a token permission explicitly scopes the credential to read-only.
// Empty permissions retain legacy full-permission behavior for backward compatibility.
func IsReadOnlyTokenPermission(permission string) bool {
	return strings.EqualFold(strings.TrimSpace(permission), "read")
}

// SetMultiSyncReadOnly marks the request context as belonging to a configured read-only multi-sync account.
func SetMultiSyncReadOnly(ctx *gin.Context, readOnly bool) {
	ctx.Set(MultiSyncReadOnlyCtxVar, readOnly)
}

// GetMultiSyncReadOnly reports whether authentication marked this request as a read-only multi-sync account.
func GetMultiSyncReadOnly(ctx *gin.Context) bool {
	return ctx.GetBool(MultiSyncReadOnlyCtxVar)
}

func SetCurrentOAuthClientID(ctx *gin.Context, clientID string) {
	ctx.Set(CurrentOAuthClientIDCtxVar, clientID)
}

func GetCurrentOAuthClientID(ctx *gin.Context) string {
	return ctx.GetString(CurrentOAuthClientIDCtxVar)
}

func SetCurrentOAuthScope(ctx *gin.Context, scope string) {
	ctx.Set(CurrentOAuthScopeCtxVar, scope)
}

func GetCurrentOAuthScope(ctx *gin.Context) string {
	return ctx.GetString(CurrentOAuthScopeCtxVar)
}

func SetCurrentOAuthSessionID(ctx *gin.Context, sessionID string) {
	ctx.Set(CurrentOAuthSessionIDCtxVar, sessionID)
}

func GetCurrentOAuthSessionID(ctx *gin.Context) string {
	return ctx.GetString(CurrentOAuthSessionIDCtxVar)
}
