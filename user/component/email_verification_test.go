package component

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
)

// Shared profile tests isolate the existing SSO and compensation behavior.
func mockVerifiedEmail(t *testing.T, uid string) cache.RedisClient {
	t.Helper()
	rc := mockcache.NewMockRedisClient(t)
	rc.EXPECT().RunScript(mock.Anything, consumeEmailCode, []string{emailCodeKey(uid, "new@example.com")}, emailCodeDigest("123456"), 5).Return("verified", nil).Once()
	return rc
}

func TestGenerateVerificationCode(t *testing.T) {
	for _, tc := range []struct {
		input []byte
		want  string
	}{
		{[]byte{0, 0, 0}, "000000"},
		{[]byte{0x0f, 0x42, 0x3f}, "999999"},
		// Reject one million, then draw seven without modulo bias.
		{[]byte{0x0f, 0x42, 0x40, 0, 0, 7}, "000007"},
	} {
		got, err := generateVerificationCode(bytes.NewReader(tc.input))
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	got, err := generateVerificationCode(bytes.NewReader(nil))
	require.ErrorIs(t, err, io.EOF)
	require.Empty(t, got)
}

const verificationEmail = "new@example.com"

type emailVerificationFixture struct {
	component     *userComponentImpl
	user          database.User
	notifications *mockrpc.MockNotificationSvcClient
	server        *miniredis.Miniredis
}

func newEmailVerificationFixture(t *testing.T) *emailVerificationFixture {
	t.Helper()
	f := &emailVerificationFixture{
		user:          database.User{ID: 1, Username: "owner", UUID: "uid-1", Email: "old@example.com"},
		notifications: mockrpc.NewMockNotificationSvcClient(t),
		server:        miniredis.RunT(t),
	}
	client := redis.NewClient(&redis.Options{Addr: f.server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().FindByUUID(mock.Anything, f.user.UUID).Return(&f.user, nil).Maybe()
	users.EXPECT().FindByEmail(mock.Anything, mock.Anything).Return(database.User{}, sql.ErrNoRows).Maybe()
	f.component = &userComponentImpl{
		userStore:       users,
		cache:           cache.NewCacheWithClient(t.Context(), client),
		notificationSvc: f.notifications,
		once:            &sync.Once{},
	}
	return f
}

func (f *emailVerificationFixture) send(t *testing.T, ctx context.Context) string {
	t.Helper()
	var payload types.EmailVerifyCodeNotificationReq
	f.notifications.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ context.Context, req *types.MessageRequest) {
		require.Equal(t, types.MessageScenarioEmailVerifyCode, req.Scenario)
		require.NoError(t, json.Unmarshal([]byte(req.Parameters), &payload))
	}).Return(nil).Once()
	require.NoError(t, f.component.GenerateVerificationCodeAndSendEmail(ctx, f.user.UUID, verificationEmail))
	require.Equal(t, verificationEmail, payload.Email)
	require.Regexp(t, "^[0-9]{6}$", payload.Code)
	require.EqualValues(t, 5, payload.TTL)
	return payload.Code
}

func (f *emailVerificationFixture) verify(ctx context.Context, code string) error {
	email := verificationEmail
	return f.component.verifyEmailChange(ctx, &f.user, &f.user, &types.UpdateUserRequest{Email: &email, EmailVerificationCode: &code})
}

func TestEmailVerificationFailureBudgetAndResend(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := t.Context()
	key := emailCodeKey(f.user.UUID, verificationEmail)
	code := f.send(t, ctx)
	require.Equal(t, 5*time.Minute, f.server.TTL(key))
	f.server.FastForward(time.Minute)
	for range 4 {
		require.ErrorIs(t, f.verify(ctx, "wrong"), errEmailCodeInvalid)
	}
	require.Equal(t, 4*time.Minute, f.server.TTL(key))
	require.ErrorIs(t, f.verify(ctx, "wrong"), errEmailCodeExpired)
	require.False(t, f.server.Exists(key))
	require.ErrorIs(t, f.verify(ctx, code), errEmailCodeExpired)
	f.send(t, ctx)
	for range 4 {
		require.ErrorIs(t, f.verify(ctx, "wrong"), errEmailCodeInvalid)
	}
	fresh := f.send(t, ctx)
	for range 4 {
		require.ErrorIs(t, f.verify(ctx, "wrong"), errEmailCodeInvalid)
	}
	require.NoError(t, f.verify(ctx, fresh))
	require.ErrorIs(t, f.verify(ctx, fresh), errEmailCodeExpired)
}

func TestEmailVerificationBindingAndExpiration(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := t.Context()
	code := f.send(t, ctx)
	other := database.User{ID: 2, UUID: "uid-2"}
	email := verificationEmail
	req := &types.UpdateUserRequest{Email: &email, EmailVerificationCode: &code}
	require.ErrorIs(t, f.component.verifyEmailChange(ctx, &f.user, &other, req), errorx.ErrForbidden)
	require.ErrorIs(t, f.component.verifyEmailChange(ctx, &other, &other, req), errEmailCodeExpired)
	email = "another@example.com"
	require.ErrorIs(t, f.component.verifyEmailChange(ctx, &f.user, &f.user, req), errEmailCodeExpired)
	require.NoError(t, f.verify(ctx, code))
	fresh := f.send(t, ctx)
	f.server.FastForward(5 * time.Minute)
	require.ErrorIs(t, f.verify(ctx, fresh), errEmailCodeExpired)
}

func TestEmailVerificationConflictDoesNotConsumeCode(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := t.Context()
	code := f.send(t, ctx)
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().FindByEmail(ctx, verificationEmail).Return(database.User{ID: 2}, nil).Once()
	users.EXPECT().FindByEmail(ctx, verificationEmail).Return(database.User{}, sql.ErrNoRows).Twice()
	sso := mockrpc.NewMockSSOInterface(t)
	sso.EXPECT().IsExistByEmail(ctx, verificationEmail).Return(true, nil).Once()
	sso.EXPECT().IsExistByEmail(ctx, verificationEmail).Return(false, nil).Once()
	f.user.RegProvider = "casdoor"
	f.component.config = &config.Config{SSOType: "casdoor"}
	f.component.userStore, f.component.sso = users, sso
	require.EqualError(t, f.verify(ctx, code), "email already exists")
	require.EqualError(t, f.verify(ctx, code), "email already exists in casdoor")
	require.NoError(t, f.verify(ctx, code))
}

func TestEmailVerificationConcurrentConsumption(t *testing.T) {
	for _, correct := range []bool{true, false} {
		f := newEmailVerificationFixture(t)
		ctx := t.Context()
		code := f.send(t, ctx)
		guess := code
		if !correct {
			guess = "wrong"
		}
		results := make(chan error, 12)
		for range cap(results) {
			go func() { results <- f.verify(ctx, guess) }()
		}
		counts := make(map[error]int)
		for range cap(results) {
			counts[<-results]++
		}
		if correct {
			require.Equal(t, map[error]int{nil: 1, errEmailCodeExpired: 11}, counts)
		} else {
			require.Equal(t, map[error]int{errEmailCodeInvalid: 4, errEmailCodeExpired: 8}, counts)
			require.ErrorIs(t, f.verify(ctx, code), errEmailCodeExpired)
		}
	}
}

func TestEmailVerificationPendingAndSupersededSend(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := t.Context()
	var fresh string
	f.notifications.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ context.Context, req *types.MessageRequest) {
		var pending types.EmailVerifyCodeNotificationReq
		require.NoError(t, json.Unmarshal([]byte(req.Parameters), &pending))
		require.ErrorIs(t, f.verify(ctx, pending.Code), errEmailCodeExpired)
		fresh = f.send(t, ctx)
	}).Return(nil).Once()
	require.ErrorIs(t, f.component.GenerateVerificationCodeAndSendEmail(ctx, f.user.UUID, verificationEmail), errEmailVerificationUnavailable)
	require.NoError(t, f.verify(ctx, fresh))
}

func TestEmailVerificationRedisFailure(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := t.Context()
	code := f.send(t, ctx)
	f.server.SetError("ERR unavailable")
	require.ErrorIs(t, f.verify(ctx, code), errEmailVerificationUnavailable)
	require.ErrorIs(t, f.component.GenerateVerificationCodeAndSendEmail(ctx, f.user.UUID, verificationEmail), errEmailVerificationUnavailable)
	f.server.SetError("")
	require.NoError(t, f.verify(ctx, code))
}

func TestEmailVerificationAudit(t *testing.T) {
	f := newEmailVerificationFixture(t)
	ctx := context.WithValue(t.Context(), "ip_address", "192.0.2.7")
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	var failed types.EmailVerifyCodeNotificationReq
	f.notifications.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ context.Context, req *types.MessageRequest) {
		require.NoError(t, json.Unmarshal([]byte(req.Parameters), &failed))
	}).Return(errors.New("private transport detail")).Once()
	require.Error(t, f.component.GenerateVerificationCodeAndSendEmail(ctx, f.user.UUID, verificationEmail))
	require.ErrorIs(t, f.verify(ctx, failed.Code), errEmailCodeExpired)
	code := f.send(t, ctx)
	other := database.User{ID: 2, UUID: "uid-2"}
	email := verificationEmail
	req := &types.UpdateUserRequest{Email: &email, EmailVerificationCode: &code}
	err := f.component.verifyEmailChange(ctx, &f.user, &other, req)
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.ErrorContains(t, err, "email can only be changed by the user itself")
	require.ErrorIs(t, f.verify(ctx, "bad-guess"), errEmailCodeInvalid)
	require.NoError(t, f.verify(ctx, code))

	for _, private := range []string{verificationEmail, "bad-guess", "private transport detail", `"` + failed.Code + `"`, `"` + code + `"`} {
		require.NotContains(t, output.String(), private)
	}
	var actions []string
	decoder := json.NewDecoder(&output)
	for decoder.More() {
		var record map[string]any
		require.NoError(t, decoder.Decode(&record))
		if record["msg"] != "email verification" {
			continue
		}
		require.NotEmpty(t, record["time"])
		if record["result"] == "denied" {
			require.Equal(t, other.UUID, record["uid"])
		} else {
			require.Equal(t, f.user.UUID, record["uid"])
		}
		require.Equal(t, commonlog.CredentialFingerprint("email", verificationEmail), record["email_fingerprint"])
		require.Equal(t, "192.0.2.7", record["ip"])
		actions = append(actions, record["action"].(string)+" "+record["result"].(string))
	}
	require.Equal(t, []string{"send failure", "verify expired", "send success", "verify denied", "verify invalid", "verify success"}, actions)
}
