package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	mock_rpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mock_db "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func TestAuthQuotaCache_VerifyAccessToken_CacheHitAndIsolation(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	lastUsed := clk.Now()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_test_key").Return(&types.CheckAccessTokenResp{
		ID:           101,
		Token:        "gk_test_key",
		TokenName:    "my-key",
		Application:  types.AccessTokenAppAIGateway,
		Username:     "alice",
		UserUUID:     "user-alice",
		NSUUID:       "ns-alice",
		QuotasLoaded: true,
		Quotas: []types.AccountAccessTokenQuotaResp{
			{
				ID:             1,
				QuotaType:      types.AccountingQuotaTypeScope,
				QuotaValueType: types.AccountingQuotaValueTypeModel,
				Allocation:     "Qwen/Qwen2.5-7B",
				LastUsedAt:     &lastUsed,
			},
		},
	}, nil).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    10 * time.Second,
		JitterRatio: -1,
		Now:         clk.Now,
	})
	defer c.Close()

	resp1, err := c.VerifyAccessToken(context.Background(), "gk_test_key")
	require.NoError(t, err)
	require.True(t, resp1.QuotasLoaded)
	require.Len(t, resp1.Quotas, 1)
	require.Equal(t, "Qwen/Qwen2.5-7B", resp1.Quotas[0].Allocation)

	// Mutate caller's returned copy; cached snapshot must stay uncorrupted.
	resp1.Quotas[0].Allocation = "tampered-model"
	resp1.Username = "tampered-user"

	resp2, err := c.VerifyAccessToken(context.Background(), "gk_test_key")
	require.NoError(t, err)
	require.Equal(t, "alice", resp2.Username)
	require.Equal(t, "Qwen/Qwen2.5-7B", resp2.Quotas[0].Allocation)
}

func TestAuthQuotaCache_VerifyAccessToken_UsageQuotaShortTTL(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	// Finite Daily Fee quota -> must use UsageQuotaTTL (2s), not TokenTTL (10s).
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_daily").Return(&types.CheckAccessTokenResp{
		ID:           201,
		Application:  types.AccessTokenAppAIGateway,
		UserUUID:     "user-1",
		QuotasLoaded: true,
		Quotas: []types.AccountAccessTokenQuotaResp{
			{
				ID:             10,
				QuotaType:      types.AccountingQuotaTypeDaily,
				QuotaValueType: types.AccountingQuotaValueTypeFee,
				Usage:          100,
				Quota:          1000,
			},
		},
	}, nil).Twice()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:      10 * time.Second,
		UsageQuotaTTL: 2 * time.Second,
		JitterRatio:   -1,
		Now:           clk.Now,
	})
	defer c.Close()

	_, err := c.VerifyAccessToken(context.Background(), "gk_daily")
	require.NoError(t, err)

	clk.Advance(1500 * time.Millisecond)
	_, err = c.VerifyAccessToken(context.Background(), "gk_daily")
	require.NoError(t, err)

	// Advancing past UsageQuotaTTL (2s) triggers a fresh RPC.
	clk.Advance(600 * time.Millisecond)
	_, err = c.VerifyAccessToken(context.Background(), "gk_daily")
	require.NoError(t, err)
}

func TestAuthQuotaCache_VerifyAccessToken_ExpireAtClamping(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	expireAt := clk.Now().Add(3 * time.Second)
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_expiring").Return(&types.CheckAccessTokenResp{
		ID:           301,
		Application:  types.AccessTokenAppAIGateway,
		UserUUID:     "user-1",
		ExpireAt:     expireAt,
		QuotasLoaded: true,
	}, nil).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_expiring").Return(nil, errorx.ErrNotFound).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    10 * time.Second,
		JitterRatio: -1,
		Now:         clk.Now,
	})
	defer c.Close()

	_, err := c.VerifyAccessToken(context.Background(), "gk_expiring")
	require.NoError(t, err)

	// Advance past token's ExpireAt (3s), even though TokenTTL is 10s.
	clk.Advance(3 * time.Second)
	_, err = c.VerifyAccessToken(context.Background(), "gk_expiring")
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

func TestAuthQuotaCache_VerifyAccessToken_ErrorsAndNonGatewayNotCached(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_banned").Return(nil, errorx.ErrAccountBanned).Twice()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "csghub_pat").Return(&types.CheckAccessTokenResp{
		ID:          401,
		Application: types.AccessTokenAppCSGHub,
		UserUUID:    "user-pat",
	}, nil).Twice()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    10 * time.Second,
		JitterRatio: -1,
		Now:         clk.Now,
	})
	defer c.Close()

	for range 2 {
		_, err := c.VerifyAccessToken(context.Background(), "gk_banned")
		require.ErrorIs(t, err, errorx.ErrAccountBanned)
	}
	for range 2 {
		resp, err := c.VerifyAccessToken(context.Background(), "csghub_pat")
		require.NoError(t, err)
		require.Equal(t, types.AccessTokenAppCSGHub, resp.Application)
	}
}

// VerifyAccessToken selects on Done after it has joined the shared flight.
type quotaWaiterContext struct {
	context.Context
	joined chan struct{}
	once   sync.Once
}

func (c *quotaWaiterContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.joined) })
	return c.Context.Done()
}

// fakeTokenVerifier is an in-process double for the token RPC. A duplicate call
// is a counted observation instead of a FailNow from a background goroutine:
// singleflight answers such an exit with errGoexit and never delivers a result,
// which would block every waiter until its own deadline.
type fakeTokenVerifier struct {
	rpc.UserSvcClient

	entered chan struct{}
	release chan struct{}

	mu     sync.Mutex
	tokens []string
}

func (f *fakeTokenVerifier) VerifyByAccessTokenWithQuotas(ctx context.Context, token string) (*types.CheckAccessTokenResp, error) {
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	call := len(f.tokens)
	f.mu.Unlock()
	if call == 1 {
		if f.entered != nil {
			close(f.entered)
		}
		if f.release != nil {
			<-f.release
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("shared singleflight context unexpectedly canceled: %w", err)
	}
	return &types.CheckAccessTokenResp{
		ID:           501,
		Application:  types.AccessTokenAppAIGateway,
		UserUUID:     "user-sf",
		QuotasLoaded: true,
	}, nil
}

// calls returns the tokens the double received, so the test can assert both the
// call count and the exact shared-flight key without touching testify's mock
// from a background goroutine.
func (f *fakeTokenVerifier) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}

// goexitTokenVerifier abandons its shared flight: the function never returns,
// which is what testify does when a mock is called without an expectation from
// a non-test goroutine.
type goexitTokenVerifier struct {
	rpc.UserSvcClient
}

func (goexitTokenVerifier) VerifyByAccessTokenWithQuotas(context.Context, string) (*types.CheckAccessTokenResp, error) {
	runtime.Goexit()
	return nil, nil
}

func TestAuthQuotaCache_SingleflightAndCallerCancel(t *testing.T) {
	verifier := &fakeTokenVerifier{entered: make(chan struct{}), release: make(chan struct{})}

	// Register the release and the caller cancel before anything can block, so
	// every failure path still unblocks the fake and ends the caller goroutine.
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(verifier.release) }) }
	defer unblock()
	// Waiters call assert on t. If a require ends the test before the flight is
	// released, a waiter must not report after the test has completed; release
	// the fake and join every waiter at cleanup instead.
	var wg sync.WaitGroup
	t.Cleanup(func() {
		unblock()
		wg.Wait()
	})

	c := NewAuthQuotaCache(verifier, mock_db.NewMockUserTagStore(t), AuthQuotaCacheOptions{
		TokenTTL:      10 * time.Second,
		LookupTimeout: 30 * time.Second,
		JitterRatio:   -1,
	})
	defer c.Close()

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() {
		_, err := c.VerifyAccessToken(ctx1, "gk_sf")
		errCh1 <- err
	}()

	// A bounded wait turns a lookup that never reaches the verifier into a
	// readable failure instead of a package timeout.
	select {
	case <-verifier.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the shared lookup never reached the verifier")
	}

	const waiters = 10
	for range waiters {
		wg.Add(1)
		// A bounded waiter turns an abandoned or misdelivered flight into a
		// readable failure instead of a package timeout.
		waiterCtx, cancelWaiter := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancelWaiter()
		waiter := &quotaWaiterContext{Context: waiterCtx, joined: make(chan struct{})}
		go func() {
			defer wg.Done()
			resp, err := c.VerifyAccessToken(waiter, "gk_sf")
			assert.NoError(t, err)
			assert.NotNil(t, resp)
			if resp != nil {
				assert.Equal(t, int64(501), resp.ID)
			}
		}()
		select {
		case <-waiter.joined:
		case <-waiterCtx.Done():
			unblock()
			wg.Wait()
			t.Fatal("waiter did not join the shared lookup")
		}
	}

	// Cancel caller 1 while the shared RPC is in flight. The wait is bounded and
	// releases the fake first on failure, so a cancellation path that waits for
	// the shared RPC cannot deadlock waiting for itself.
	cancel1()
	select {
	case err := <-errCh1:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(10 * time.Second):
		unblock()
		wg.Wait()
		t.Fatal("the cancelled caller did not return while the shared RPC was still in flight")
	}

	// Release the shared RPC; all remaining waiters must succeed from the single RPC.
	unblock()
	wg.Wait()
	require.Equal(t, []string{"gk_sf"}, verifier.calls(), "the shared flight must query the requested token exactly once")

	// A caller that arrives after the flight completed is served from the L1
	// cache, so a delayed entry cannot start a second RPC.
	resp, err := c.VerifyAccessToken(t.Context(), "gk_sf")
	require.NoError(t, err)
	require.Equal(t, int64(501), resp.ID)
	require.Equal(t, []string{"gk_sf"}, verifier.calls(), "a cached token must not reach the verifier")
}

// TestAuthQuotaCache_WaiterReturnsWhenFlightGoroutineExits pins the hazard the
// old fixture exposed: an abandoned shared flight never delivers a result, so
// only the waiter's own context can end the wait.
func TestAuthQuotaCache_WaiterReturnsWhenFlightGoroutineExits(t *testing.T) {
	c := NewAuthQuotaCache(goexitTokenVerifier{}, nil, AuthQuotaCacheOptions{
		TokenTTL:      10 * time.Second,
		LookupTimeout: 30 * time.Second,
		JitterRatio:   -1,
	})
	defer c.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()

	// Call from its own goroutine: if the wait ever stops honouring the
	// caller's context, the test must fail on the out-of-band timeout instead
	// of blocking until the package timeout.
	type lookupResult struct {
		resp *types.CheckAccessTokenResp
		err  error
	}
	done := make(chan lookupResult, 1)
	start := time.Now()
	go func() {
		resp, err := c.VerifyAccessToken(ctx, "gk_goexit")
		done <- lookupResult{resp: resp, err: err}
	}()
	select {
	case got := <-done:
		require.Nil(t, got.resp)
		require.ErrorIs(t, got.err, context.DeadlineExceeded)
		require.Less(t, time.Since(start), 5*time.Second, "an abandoned flight must not block the waiter")
	case <-time.After(5 * time.Second):
		t.Fatal("an abandoned flight must not block the waiter past its own context")
	}
}

func TestAuthQuotaCache_BoundedCapacityEvictsReverseIndexes(t *testing.T) {
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	for i := 1; i <= 3; i++ {
		key := fmt.Sprintf("gk_cap_%d", i)
		id := int64(600 + i)
		uid := fmt.Sprintf("user-%d", i)
		userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, key).Return(&types.CheckAccessTokenResp{
			ID:           id,
			Application:  types.AccessTokenAppAIGateway,
			UserUUID:     uid,
			QuotasLoaded: true,
		}, nil).Once()
	}

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenCapacity: 2,
		TokenTTL:      10 * time.Second,
		JitterRatio:   -1,
	})
	defer c.Close()

	for i := 1; i <= 3; i++ {
		_, err := c.VerifyAccessToken(context.Background(), fmt.Sprintf("gk_cap_%d", i))
		require.NoError(t, err)
	}

	c.tokenMu.Lock()
	lruLen := c.tokenLRU.Len()
	byIDLen := len(c.byTokenID)
	byUserLen := len(c.byUserUUID)
	_, hasEvictedID := c.byTokenID[601]
	_, hasEvictedUser := c.byUserUUID["user-1"]
	c.tokenMu.Unlock()

	require.Equal(t, 2, lruLen)
	require.Equal(t, 2, byIDLen)
	require.Equal(t, 2, byUserLen)
	require.False(t, hasEvictedID)
	require.False(t, hasEvictedUser)
}

func TestAuthQuotaCache_UserPriority_CacheAndErrors(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "u-low").Return([]*database.Tag{
		{Name: "low_priority"},
	}, nil).Once()
	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "u-unrestricted").Return(nil, nil).Once()
	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "u-err").Return(nil, errors.New("db down")).Twice()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		UserPriorityTTL: 15 * time.Second,
		JitterRatio:     -1,
		Now:             clk.Now,
	})
	defer c.Close()

	// Restricted user cached.
	for range 2 {
		prio, restricted, err := c.UserPriority(context.Background(), "u-low")
		require.NoError(t, err)
		require.True(t, restricted)
		require.Equal(t, 0, prio)
	}

	// Unrestricted user cached too (avoids per-request PG join for normal users).
	for range 2 {
		prio, restricted, err := c.UserPriority(context.Background(), "u-unrestricted")
		require.NoError(t, err)
		require.False(t, restricted)
		require.Equal(t, 0, prio)
	}

	// Errors are never cached.
	for range 2 {
		_, _, err := c.UserPriority(context.Background(), "u-err")
		require.Error(t, err)
	}
}

func TestAuthQuotaCache_ActiveInvalidation_PubSubEndToEnd(t *testing.T) {
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	// Key 1 will be invalidated by token_id (e.g. scope updated or key disabled).
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_k1").Return(&types.CheckAccessTokenResp{
		ID: 11, Application: types.AccessTokenAppAIGateway, UserUUID: "u1", QuotasLoaded: true,
	}, nil).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_k1").Return(nil, errorx.ErrNotFound).Once()

	// Key 2 will be invalidated by user_uuid (account banned).
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_k2").Return(&types.CheckAccessTokenResp{
		ID: 22, Application: types.AccessTokenAppAIGateway, UserUUID: "u2", QuotasLoaded: true,
	}, nil).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_k2").Return(nil, errorx.ErrAccountBanned).Once()

	// User tags for u3 will be invalidated by user_tags event.
	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "u3").Return(nil, nil).Once()
	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "u3").Return([]*database.Tag{{Name: "low_priority"}}, nil).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:        time.Minute,
		UserPriorityTTL: time.Minute,
		JitterRatio:     -1,
	})
	c.StartInvalidationListener(rc)
	defer c.Close()

	// Wait briefly for subscription to be active on miniredis.
	require.Eventually(t, func() bool {
		return mr.PubSubNumPat() > 0
	}, 2*time.Second, 10*time.Millisecond)

	// Populate caches.
	_, err = c.VerifyAccessToken(context.Background(), "gk_k1")
	require.NoError(t, err)
	_, err = c.VerifyAccessToken(context.Background(), "gk_k2")
	require.NoError(t, err)
	_, restricted, err := c.UserPriority(context.Background(), "u3")
	require.NoError(t, err)
	require.False(t, restricted)

	publish := func(ev types.AuthCacheInvalidationEvent) {
		payload, marshalErr := json.Marshal(ev)
		require.NoError(t, marshalErr)
		require.NoError(t, rc.Publish(context.Background(), types.AuthCacheInvalidationChannel, string(payload)))
	}

	// 1. Invalidate token 11.
	publish(types.AuthCacheInvalidationEvent{Kind: types.AuthCacheInvalidateTokenID, TokenID: 11})
	require.Eventually(t, func() bool {
		c.tokenMu.Lock()
		defer c.tokenMu.Unlock()
		_, ok := c.byTokenID[11]
		return !ok
	}, 2*time.Second, 10*time.Millisecond)
	_, err = c.VerifyAccessToken(context.Background(), "gk_k1")
	require.ErrorIs(t, err, errorx.ErrNotFound)

	// 2. Invalidate user u2 (ban).
	publish(types.AuthCacheInvalidationEvent{Kind: types.AuthCacheInvalidateUserUUID, UserUUID: "u2"})
	require.Eventually(t, func() bool {
		c.tokenMu.Lock()
		defer c.tokenMu.Unlock()
		_, ok := c.byUserUUID["u2"]
		return !ok
	}, 2*time.Second, 10*time.Millisecond)
	_, err = c.VerifyAccessToken(context.Background(), "gk_k2")
	require.ErrorIs(t, err, errorx.ErrAccountBanned)

	// 3. Invalidate user tags for u3.
	publish(types.AuthCacheInvalidationEvent{Kind: types.AuthCacheInvalidateUserTags, UserUUID: "u3"})
	require.Eventually(t, func() bool {
		c.priorityMu.Lock()
		defer c.priorityMu.Unlock()
		return !c.priorityLRU.Contains("u3")
	}, 2*time.Second, 10*time.Millisecond)
	prio, restricted, err := c.UserPriority(context.Background(), "u3")
	require.NoError(t, err)
	require.True(t, restricted)
	require.Equal(t, 0, prio)
}

func TestAuthQuotaCache_InFlightInvalidationDoesNotRepopulate(t *testing.T) {
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	started := make(chan struct{})
	release := make(chan struct{})

	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_race").RunAndReturn(
		func(context.Context, string) (*types.CheckAccessTokenResp, error) {
			close(started)
			<-release
			return &types.CheckAccessTokenResp{
				ID: 701, Application: types.AccessTokenAppAIGateway, UserUUID: "u-race", QuotasLoaded: true,
			}, nil
		},
	).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_race").Return(nil, errorx.ErrAccountBanned).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    time.Minute,
		JitterRatio: -1,
	})
	defer c.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := c.VerifyAccessToken(context.Background(), "gk_race")
		assert.NoError(t, err)
		assert.NotNil(t, resp)
	}()

	<-started
	// Invalidation arrives while RPC #1 is still in flight.
	c.InvalidateUser("u-race")
	close(release)
	<-done

	// Stale result from RPC #1 must NOT have been cached, so RPC #2 runs and sees ban.
	_, err := c.VerifyAccessToken(context.Background(), "gk_race")
	require.ErrorIs(t, err, errorx.ErrAccountBanned)
}

func TestAuthQuotaCache_BoundOrgKeyInvalidatedOnBoundMemberBan(t *testing.T) {
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_org_bound").Return(&types.CheckAccessTokenResp{
		ID:              801,
		Application:     types.AccessTokenAppAIGateway,
		OrganizationKey: true,
		UserUUID:        "creator-uuid",
		BoundUserUUID:   "member-uuid",
		NSUUID:          "org-ns-uuid",
		QuotasLoaded:    true,
	}, nil).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_org_bound").Return(nil, errorx.ErrNotFound).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    time.Minute,
		JitterRatio: -1,
	})
	defer c.Close()

	resp, err := c.VerifyAccessToken(context.Background(), "gk_org_bound")
	require.NoError(t, err)
	require.Equal(t, "member-uuid", resp.BoundUserUUID)

	// Banning the bound member must evict the org key and clean up both user indexes.
	c.InvalidateUser("member-uuid")

	c.tokenMu.Lock()
	_, hasCreator := c.byUserUUID["creator-uuid"]
	_, hasMember := c.byUserUUID["member-uuid"]
	_, hasTokenID := c.byTokenID[801]
	c.tokenMu.Unlock()
	require.False(t, hasCreator)
	require.False(t, hasMember)
	require.False(t, hasTokenID)

	_, err = c.VerifyAccessToken(context.Background(), "gk_org_bound")
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

func TestAuthQuotaCache_SameTokenIDSecretRotationEvictsOldHash(t *testing.T) {
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)

	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_secret_v1").Return(&types.CheckAccessTokenResp{
		ID: 802, Application: types.AccessTokenAppAIGateway, UserUUID: "u-rot", QuotasLoaded: true,
	}, nil).Once()
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_secret_v2").Return(&types.CheckAccessTokenResp{
		ID: 802, Application: types.AccessTokenAppAIGateway, UserUUID: "u-rot", QuotasLoaded: true,
	}, nil).Once()
	// After v2 is cached for tokenID 802, v1 must have been evicted and re-query userSvc.
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_secret_v1").Return(nil, errorx.ErrNotFound).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:    time.Minute,
		JitterRatio: -1,
	})
	defer c.Close()

	_, err := c.VerifyAccessToken(context.Background(), "gk_secret_v1")
	require.NoError(t, err)

	// Secret rotated in place with same tokenID 802, simulating dropped Pub/Sub invalidation.
	_, err = c.VerifyAccessToken(context.Background(), "gk_secret_v2")
	require.NoError(t, err)

	// Old secret must no longer be served from L1 cache.
	_, err = c.VerifyAccessToken(context.Background(), "gk_secret_v1")
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

func TestAuthQuotaCache_HasFiniteUsageQuotaAndTieredTTL(t *testing.T) {
	for _, tc := range []struct {
		name   string
		quotas []types.AccountAccessTokenQuotaResp
		want   bool
	}{
		{"empty", nil, false},
		{"unlimited", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTypeUnlimited, QuotaValueType: types.AccountingQuotaValueTypeFee}}, false},
		{"scope only", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTypeScope, QuotaValueType: types.AccountingQuotaValueTypeModel, Allocation: "m1"}}, false},
		{"per-minute only", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTypePerMinute, QuotaValueType: types.AccountingQuotaValueTypeRequest, Quota: 60}}, false},
		{"daily fee", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTypeDaily, QuotaValueType: types.AccountingQuotaValueTypeFee, Quota: 100}}, true},
		{"monthly token", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTypeMonthly, QuotaValueType: types.AccountingQuotaValueTypeToken, Quota: 1000}}, true},
		{"total fee", []types.AccountAccessTokenQuotaResp{{QuotaType: types.AccountingQuotaTotal, QuotaValueType: types.AccountingQuotaValueTypeFee, Quota: 500}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasFiniteUsageQuota(tc.quotas))
		})
	}

	// Verify PerMinute-only key uses the longer TokenTTL (10s), staying cached past UsageQuotaTTL (2s).
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	userSvc := mock_rpc.NewMockUserSvcClient(t)
	userTags := mock_db.NewMockUserTagStore(t)
	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_rpm").Return(&types.CheckAccessTokenResp{
		ID: 803, Application: types.AccessTokenAppAIGateway, UserUUID: "u-rpm", QuotasLoaded: true,
		Quotas: []types.AccountAccessTokenQuotaResp{
			{QuotaType: types.AccountingQuotaTypePerMinute, QuotaValueType: types.AccountingQuotaValueTypeRequest, Quota: 60},
		},
	}, nil).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:      10 * time.Second,
		UsageQuotaTTL: 2 * time.Second,
		JitterRatio:   -1,
		Now:           clk.Now,
	})
	defer c.Close()

	_, err := c.VerifyAccessToken(context.Background(), "gk_rpm")
	require.NoError(t, err)

	clk.Advance(5 * time.Second)
	_, err = c.VerifyAccessToken(context.Background(), "gk_rpm")
	require.NoError(t, err)
}

func TestAuthQuotaCache_StartInvalidationListenerIdempotent(t *testing.T) {
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	c := NewAuthQuotaCache(mock_rpc.NewMockUserSvcClient(t), mock_db.NewMockUserTagStore(t), AuthQuotaCacheOptions{})
	c.StartInvalidationListener(rc)
	c.StartInvalidationListener(rc) // second call must be a no-op
	c.Close()
}

func BenchmarkAuthQuotaCache_HotPath(b *testing.B) {
	userSvc := mock_rpc.NewMockUserSvcClient(b)
	userTags := mock_db.NewMockUserTagStore(b)

	userSvc.EXPECT().VerifyByAccessTokenWithQuotas(mock.Anything, "gk_bench").Return(&types.CheckAccessTokenResp{
		ID:           901,
		Token:        "gk_bench",
		TokenName:    "bench-key",
		Application:  types.AccessTokenAppAIGateway,
		Username:     "bench-user",
		UserUUID:     "bench-uuid",
		NSUUID:       "bench-ns",
		QuotasLoaded: true,
		Quotas: []types.AccountAccessTokenQuotaResp{
			{
				ID:             1,
				QuotaType:      types.AccountingQuotaTypeScope,
				QuotaValueType: types.AccountingQuotaValueTypeModel,
				Allocation:     "Qwen/Qwen2.5-7B",
			},
		},
	}, nil).Once()
	userTags.EXPECT().GetUserRoutingTagsByUUID(mock.Anything, "bench-uuid").Return(nil, nil).Once()

	c := NewAuthQuotaCache(userSvc, userTags, AuthQuotaCacheOptions{
		TokenTTL:        time.Minute,
		UserPriorityTTL: time.Minute,
		JitterRatio:     -1,
	})
	defer c.Close()

	ctx := context.Background()
	_, err := c.VerifyAccessToken(ctx, "gk_bench")
	require.NoError(b, err)
	_, _, err = c.UserPriority(ctx, "bench-uuid")
	require.NoError(b, err)

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := c.VerifyAccessToken(ctx, "gk_bench")
			if err != nil || resp == nil {
				b.Fatalf("unexpected error: %v", err)
			}
			if _, _, err := c.UserPriority(ctx, resp.UserUUID); err != nil {
				b.Fatalf("unexpected priority error: %v", err)
			}
		}
	})
}
