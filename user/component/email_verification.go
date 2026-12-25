package component

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/netip"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
)

const (
	emailCodeTTL         = 5 * time.Minute
	emailCodeMaxFailures = 5
)

var (
	errEmailVerificationUnavailable = errors.New("email verification is unavailable")
	errEmailCodeExpired             = errors.New("verification code expired or not available, request a new code")
	errEmailCodeInvalid             = errors.New("email verification code is invalid")
)

// Use the same audit context as other User operations. The API owns IP limits.
func emailVerificationIP(ctx context.Context) string {
	ip, _ := ctx.Value("ip_address").(string)
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	return addr.Unmap().String()
}

func auditEmailVerification(ctx context.Context, action, uid, email string, err error) {
	result := "failure"
	switch {
	case err == nil:
		result = "success"
	case errors.Is(err, errEmailCodeExpired):
		result = "expired"
	case errors.Is(err, errEmailCodeInvalid):
		result = "invalid"
	case errors.Is(err, errorx.ErrContactBlocked), errors.Is(err, errorx.ErrForbidden):
		result = "denied"
	}
	slog.InfoContext(context.WithoutCancel(ctx), "email verification",
		slog.String("action", action), slog.String("result", result),
		slog.String("uid", uid), slog.String("email_fingerprint", commonlog.CredentialFingerprint("email", email)),
		slog.String("ip", emailVerificationIP(ctx)))
}

func emailCodeKey(uid, email string) string {
	return fmt.Sprintf("email_verification_code:v2:%s:%x", uid, sha256.Sum256([]byte(email)))
}

func generateVerificationCode(reader io.Reader) (string, error) {
	n, err := rand.Int(reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// A resend replaces both the old digest and its failures before contacting
// Notification. A pending generation can never be used for verification.
const reserveEmailCode = `
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], 'pending', ARGV[1])
return redis.call('EXPIRE', KEYS[1], ARGV[2])
`

// A delayed delivery acknowledgement must not revive a superseded code.
const activateEmailCode = `
if redis.call('HGET', KEYS[1], 'pending') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'digest', ARGV[2])
return redis.call('HDEL', KEYS[1], 'pending')
`

func (c *userComponentImpl) GenerateVerificationCodeAndSendEmail(ctx context.Context, uid, email string) (err error) {
	defer func() { auditEmailVerification(ctx, "send", uid, email, err) }()
	user, err := c.userStore.FindByUUID(ctx, uid)
	if err != nil {
		return err
	}
	if user == nil {
		return errorx.ErrUserNotFound
	}
	if err := c.checkContactCodeRequestRisk(ctx, email, "", ""); err != nil {
		return err
	}

	code, err := generateVerificationCode(rand.Reader)
	if err != nil {
		return errEmailVerificationUnavailable
	}
	keys := []string{emailCodeKey(uid, email)}
	generation := rand.Text()
	reserved, err := c.cache.RunScript(ctx, reserveEmailCode, keys, generation, int(emailCodeTTL/time.Second))
	if err != nil || reserved != int64(1) {
		return errEmailVerificationUnavailable
	}
	if err := c.sendVerificationCodeEmail(ctx, email, code); err != nil {
		return errors.New("failed to send email verification code")
	}
	active, err := c.cache.RunScript(ctx, activateEmailCode, keys, generation, emailCodeDigest(code))
	if err != nil || active != int64(1) {
		return errEmailVerificationUnavailable
	}
	return nil
}

func (c *userComponentImpl) sendVerificationCodeEmail(ctx context.Context, email, code string) error {
	parameters, err := json.Marshal(types.EmailVerifyCodeNotificationReq{
		Email: email,
		Code:  code,
		TTL:   int64(emailCodeTTL / time.Minute),
	})
	if err != nil {
		return err
	}
	return c.notificationSvc.Send(ctx, &types.MessageRequest{
		Scenario:   types.MessageScenarioEmailVerifyCode,
		Parameters: string(parameters),
		Priority:   "high",
	})
}

func emailCodeDigest(code string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(code)))
}

// An invalid guess must never extend the expiry. All replicas consume the
// same failure budget, and only a single matching request can succeed.
const consumeEmailCode = `
local digest = redis.call('HGET', KEYS[1], 'digest')
if not digest then return 'expired' end
if digest == ARGV[1] then
    redis.call('DEL', KEYS[1])
    return 'verified'
end
if redis.call('HINCRBY', KEYS[1], 'failures', 1) >= tonumber(ARGV[2]) then
    redis.call('DEL', KEYS[1])
    return 'expired'
end
return 'invalid'
`

func (c *userComponentImpl) verifyEmailChange(ctx context.Context, user, operator *database.User, req *types.UpdateUserRequest) (err error) {
	email := *req.Email
	defer func() { auditEmailVerification(ctx, "verify", operator.UUID, email, err) }()
	if user.ID != operator.ID {
		return errorx.ErrForbiddenMsg("email can only be changed by the user itself")
	}
	if req.EmailVerificationCode == nil {
		return errors.New("email verification code is required")
	}
	if err := c.checkEmailAvailability(ctx, user, email); err != nil {
		return err
	}
	// A denied or unavailable contact policy must leave the code retryable.
	if err := c.checkContactUpdateRisk(ctx, email, "", ""); err != nil {
		return err
	}
	keys := []string{emailCodeKey(user.UUID, email)}
	result, err := c.cache.RunScript(ctx, consumeEmailCode, keys, emailCodeDigest(*req.EmailVerificationCode), emailCodeMaxFailures)
	if err != nil {
		return errEmailVerificationUnavailable
	}
	switch result {
	case "verified":
		return nil
	case "invalid":
		return errEmailCodeInvalid
	case "expired":
		return errEmailCodeExpired
	default:
		return errEmailVerificationUnavailable
	}
}
