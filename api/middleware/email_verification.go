package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
)

// EmailVerificationLimiter shares one IP budget across all profile update
// routes and API replicas. User retains the per-challenge failure budget.
type EmailVerificationLimiter struct {
	Redis cache.RedisClient
}

const emailVerificationPerMinute = 30

const countEmailVerification = `
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('EXPIRE', KEYS[1], 60) end
return n
`

// Check runs after authentication and before forwarding the original body.
// As with the other API limits, the ingress must replace untrusted IP headers.
func (l EmailVerificationLimiter) Check(c *gin.Context) {
	if c.Request.Body == nil || c.Request.Body == http.NoBody {
		return
	}
	email, err := profileVerificationEmail(c)
	if err != nil {
		c.Abort()
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			c.PureJSON(http.StatusRequestEntityTooLarge, httpbase.R{Msg: "profile update exceeds 1 MiB"})
			return
		}
		httpbase.BadRequest(c, "invalid profile update")
		return
	}
	if email == nil {
		return
	}

	ip := "unknown"
	if addr, err := netip.ParseAddr(httpbase.GetIPAddress(c)); err == nil {
		ip = addr.Unmap().String()
	}
	ctx := c.Request.Context()
	var count int64
	if l.Redis != nil {
		raw, err := l.Redis.RunScript(ctx, countEmailVerification, []string{"email_verification_ip:" + ip})
		if err == nil {
			count, _ = raw.(int64)
		}
	}
	if count >= 1 && count <= emailVerificationPerMinute {
		return
	}
	c.Abort()
	result := "failure"
	if count > emailVerificationPerMinute {
		result = "throttled"
		httpbase.TooManyReqError(c, errors.New("too many email verification attempts, try again later"))
	} else {
		httpbase.ServerError(c, errors.New("email verification is unavailable"))
	}
	slog.WarnContext(ctx, "email verification", "action", "verify", "result", result,
		"uid", httpbase.GetCurrentUserUUID(c), "ip", ip,
		"email_fingerprint", commonlog.CredentialFingerprint("email", *email))
}

// Inspect the first JSON object just as User's ShouldBindJSON does, without
// duplicating its validation. Preserve the original bytes for the proxy.
func profileVerificationEmail(c *gin.Context) (*string, error) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	var req *types.UpdateUserRequest
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errors.New("empty profile update")
	}
	if req.EmailVerificationCode == nil {
		return nil, nil
	}
	return req.Email, nil
}
