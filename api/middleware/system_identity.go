package middleware

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	commonutils "opencsg.com/csghub-server/common/utils/common"
)

const (
	systemDelegationKey = "middleware.systemDelegation"
	systemTargetKey     = "middleware.systemTarget"
	systemVerifiedKey   = "middleware.systemVerified"
)

type systemOperator struct {
	name string
	uuid string
}

type systemTarget struct {
	systemOperator
	invalid     bool
	fingerprint string
}

// Only the outermost platform gate owns the audit. Later gates can reject
// its decision but cannot replace the caller or the resolved operator.
type systemDecision struct {
	peer        netip.Addr
	method      string
	route       string
	fingerprint string
	operator    systemOperator
	err         error
}

// SystemIdentityBoundary opts the isolated User and Accounting listeners into
// delegation. Network policy limits which workloads can reach these listeners.
// The public development credential must never authorize acting for a user.
func SystemIdentityBoundary(cfg *config.Config) gin.HandlerFunc {
	field, ok := reflect.TypeFor[config.Config]().FieldByName("APIToken")
	enabled := ok && cfg != nil && strings.TrimSpace(cfg.APIToken) != "" &&
		strings.TrimSpace(cfg.APIToken) != field.Tag.Get("default")
	return func(c *gin.Context) {
		c.Set(systemDelegationKey, enabled)
		c.Next()
	}
}

func directSystemPeer(c *gin.Context, peer netip.Addr) bool {
	if !c.GetBool(systemDelegationKey) || !peer.IsValid() {
		return false
	}
	for key := range c.Request.Header {
		name := strings.ToLower(key)
		if strings.HasPrefix(name, "x-forwarded-") {
			return false
		}
		switch name {
		case "forwarded", "x-real-ip", "via", "true-client-ip", "cf-connecting-ip", "x-envoy-external-address":
			return false
		}
	}
	return true
}

// Strip before Gin caches the query, middleware logs it, or a proxy forwards
// it. Only the platform gate can turn this private input into an identity.
func stripSystemIdentityQuery(c *gin.Context) {
	r := c.Request
	raw := r.URL.RawQuery
	if raw == "" || !strings.ContainsAny(raw, "_%") {
		return
	}
	target, found := systemTargetFromQuery(raw)
	if !found {
		return
	}
	c.Set(systemTargetKey, target)
	r.URL.RawQuery = commonutils.StripQueryParams(raw, httpbase.CurrentUserQueryVar, httpbase.CurrentUserUUIDQueryVar)
	r.RequestURI = r.URL.RequestURI()
}

func systemTargetFromQuery(raw string) (systemTarget, bool) {
	var target systemTarget
	found := false
	// ParseQuery can discard malformed values and groups separated by ';'.
	// Match StripQueryParams and include every reserved field in wire order.
	digest := sha256.New()
	for field := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == '&' || r == ';' }) {
		rawKey, _, _ := strings.Cut(field, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			continue
		}
		canonical := strings.ToLower(strings.TrimSpace(key))
		if canonical != httpbase.CurrentUserQueryVar && canonical != httpbase.CurrentUserUUIDQueryVar {
			continue
		}
		found = true
		if key != canonical {
			target.invalid = true
		}
		// A raw field cannot contain '&', so adjacent values cannot collide.
		digest.Write([]byte(field))
		digest.Write([]byte{'&'})
	}
	if !found {
		return systemTarget{}, false
	}
	q, err := url.ParseQuery(raw)
	target.invalid = target.invalid || err != nil || len(q[httpbase.CurrentUserQueryVar]) > 1 || len(q[httpbase.CurrentUserUUIDQueryVar]) > 1
	target.name = q.Get(httpbase.CurrentUserQueryVar)
	target.uuid = q.Get(httpbase.CurrentUserUUIDQueryVar)
	target.fingerprint = fmt.Sprintf("%x", digest.Sum(nil)[:16])
	return target, true
}

// NeedAPIKey requires the same Bearer credential and identity decision used
// by Authenticator, including on routes that do not install Authenticator.
func NeedAPIKey(cfg *config.Config) gin.HandlerFunc {
	return needAPIKey(cfg, database.NewUserStore())
}

func needAPIKey(cfg *config.Config, users database.UserStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if handleSystemToken(c, cfg, users) {
			return
		}
		if c.GetHeader(types.HeaderAuthorization) == "" {
			httpbase.UnauthorizedError(c, errorx.ErrInvalidAuthHeader)
		} else {
			httpbase.UnauthorizedError(c, errorx.ErrNeedAPIKey)
		}
		c.Abort()
	}
}

// Reject ambiguous headers even when a valid platform credential occurs
// second. Report that match so its denial receives the usual audit event.
func matchSystemCredential(headers []string, cfg *config.Config) (bool, error) {
	var matched bool
	invalid := len(headers) > 1
	for _, header := range headers {
		token, bearer := strings.CutPrefix(header, types.HeaderBearerPrefix)
		if !bearer {
			continue
		}
		if strings.TrimSpace(token) == "" {
			invalid = true
			continue
		}
		if cfg != nil && subtle.ConstantTimeCompare([]byte(token), []byte(cfg.APIToken)) == 1 {
			matched = true
		}
	}
	if invalid {
		return matched, errorx.ErrInvalidAuthHeader
	}
	return matched, nil
}

// handleSystemToken owns the downstream chain for platform requests. False
// lets the caller apply its existing rules for other credential types.
func handleSystemToken(c *gin.Context, cfg *config.Config, users database.UserStore) bool {
	// Standalone gates also protect listeners without SetInfraMiddleware.
	stripSystemIdentityQuery(c)
	matched, err := matchSystemCredential(c.Request.Header.Values(types.HeaderAuthorization), cfg)
	if value, ok := c.Get(systemVerifiedKey); ok {
		decision, _ := value.(*systemDecision)
		err = decision.recheck(c, matched && err == nil)
	} else if matched {
		remote, _ := netip.ParseAddrPort(c.Request.RemoteAddr)
		value, _ := c.Get(systemTargetKey)
		target, _ := value.(systemTarget)
		decision := &systemDecision{
			peer: remote.Addr().Unmap(), method: c.Request.Method, route: c.FullPath(),
			fingerprint: target.fingerprint, err: errorx.ErrInternalServerError,
		}
		// Audit even on panic. Only credential and identity checks can change
		// the outcome, regardless of the downstream business response.
		defer decision.audit(context.WithoutCancel(c.Request.Context()))
		if err == nil {
			decision.operator, err = target.resolve(c, users, decision.peer)
		}
		decision.err = err
		if err == nil {
			httpbase.SetCurrentUser(c, decision.operator.name)
			httpbase.SetCurrentUserUUID(c, decision.operator.uuid)
			httpbase.SetAuthType(c, httpbase.AuthTypeSystemApiKey)
			c.Set(systemVerifiedKey, decision)
			bindActorService(c)
		}
	} else if err == nil {
		return false
	}
	if err != nil {
		abortAuthentication(c, err)
	} else {
		c.Next()
	}
	return true
}

func (d *systemDecision) recheck(c *gin.Context, validCredential bool) error {
	switch {
	case d == nil:
		return errorx.ErrForbidden
	case !validCredential:
		d.err = errorx.ErrInvalidAuthHeader
	case !d.operator.matches(c):
		d.err = errorx.ErrForbidden
	}
	return d.err
}

func (operator systemOperator) matches(c *gin.Context) bool {
	ctx := c.Request.Context()
	return httpbase.GetAuthType(c) == httpbase.AuthTypeSystemApiKey &&
		ctx.Value(httpbase.AuthTypeCtxVar) == string(httpbase.AuthTypeSystemApiKey) &&
		httpbase.GetCurrentUser(c) == operator.name && httpbase.GetCurrentUserUUID(c) == operator.uuid &&
		httpbase.GetCurrentUserFromContext(ctx) == operator.name && ctx.Value(httpbase.CurrentUserUUIDCtxVar) == operator.uuid
}

func hasUserIdentity(c *gin.Context) bool {
	if httpbase.GetAuthType(c) != "" || httpbase.GetCurrentUser(c) != "" || httpbase.GetCurrentUserUUID(c) != "" ||
		types.IsAdminAuthorized(c.Request.Context()) {
		return true
	}
	value, _ := c.Get(sessions.DefaultKey)
	session, ok := value.(sessions.Session)
	return ok && (session.Get(httpbase.CurrentUserCtxVar) != nil || session.Get(httpbase.CurrentUserUUIDCtxVar) != nil)
}

func validSystemIdentifier(value string) bool {
	return strings.TrimSpace(value) == value && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func (target systemTarget) resolve(c *gin.Context, users database.UserStore, peer netip.Addr) (systemOperator, error) {
	if target.invalid || hasUserIdentity(c) {
		return systemOperator{}, errorx.ErrForbidden
	}
	if target.name == "" && target.uuid == "" {
		return systemOperator{}, nil
	}
	if !directSystemPeer(c, peer) || !validSystemIdentifier(target.name) || !validSystemIdentifier(target.uuid) {
		return systemOperator{}, errorx.ErrForbidden
	}
	if users == nil {
		return systemOperator{}, errorx.ErrInternalServerError
	}
	var user *database.User
	var err error
	if target.uuid != "" {
		user, err = users.FindByUUID(c.Request.Context(), target.uuid)
	} else {
		var byName database.User
		byName, err = users.FindByUsername(c.Request.Context(), target.name)
		user = &byName
	}
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, errorx.ErrUserNotFound) {
			return systemOperator{}, errorx.ErrForbidden
		}
		return systemOperator{}, errorx.ErrInternalServerError
	}
	if user == nil || user.Username == "" || user.UUID == "" || !user.DeletedAt.IsZero() ||
		(target.name != "" && target.name != user.Username) || (target.uuid != "" && target.uuid != user.UUID) {
		return systemOperator{}, errorx.ErrForbidden
	}
	operator := systemOperator{name: user.Username, uuid: user.UUID}
	if user.LoginFrozen || user.CheckAccountStatus() != nil {
		// Record the verified target in the denial event without publishing
		// this identity to the request.
		return operator, errorx.ErrForbidden
	}
	return operator, nil
}

func (d *systemDecision) audit(ctx context.Context) {
	result := "service"
	var fingerprint string
	switch {
	case d.err != nil:
		result = "denied"
		if errors.Is(d.err, errorx.ErrInternalServerError) {
			result = "lookup_error"
		}
		if d.operator.name == "" {
			fingerprint = d.fingerprint
		}
	case d.operator.name != "":
		result = "delegated"
	}
	slog.InfoContext(ctx, "system API identity",
		"peer_ip", d.peer.String(), "method", d.method, "route", d.route, "result", result,
		"current_user", d.operator.name, "current_user_uuid", d.operator.uuid, "target_fingerprint", fingerprint)
}
