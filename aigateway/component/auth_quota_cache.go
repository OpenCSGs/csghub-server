package component

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	gatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

const (
	defaultAuthTokenCacheCapacity    = 4096
	defaultUserPriorityCacheCapacity = 8192
	defaultAuthTokenCacheTTL         = 10 * time.Second
	defaultAuthUsageQuotaCacheTTL    = 2 * time.Second
	defaultUserPriorityCacheTTL      = 15 * time.Second
	defaultAuthCacheJitterRatio      = 0.15

	invalidationResubscribeBase = 500 * time.Millisecond
	invalidationResubscribeMax  = 5 * time.Second
	invalidationChannelBuffer   = 1024
)

// AuthQuotaCacheOptions configures capacities, TTLs, and lookup bounds for AuthQuotaCache.
type AuthQuotaCacheOptions struct {
	TokenCapacity        int
	UserPriorityCapacity int
	// TokenTTL applies to API keys without finite Daily/Monthly/Total usage quotas
	// (e.g. Unlimited, Scope-only, or PerMinute-only keys).
	TokenTTL time.Duration
	// UsageQuotaTTL applies to API keys with finite Daily/Monthly/Total fee or
	// token quotas so asynchronously updated usage stays fresh within a tight bound.
	UsageQuotaTTL time.Duration
	// UserPriorityTTL applies to resolved user routing-tag priority entries.
	UserPriorityTTL time.Duration
	// JitterRatio adds +-JitterRatio random spread to TTLs to prevent synchronized expiry.
	// Zero uses the default (0.15); pass a negative value (e.g. -1) to disable jitter.
	JitterRatio   float64
	LookupTimeout time.Duration
	// Now overrides the clock for deterministic testing; defaults to time.Now.
	Now func() time.Time
}

func normalizeAuthQuotaCacheOptions(opts AuthQuotaCacheOptions) AuthQuotaCacheOptions {
	if opts.TokenCapacity <= 0 {
		opts.TokenCapacity = defaultAuthTokenCacheCapacity
	}
	if opts.UserPriorityCapacity <= 0 {
		opts.UserPriorityCapacity = defaultUserPriorityCacheCapacity
	}
	if opts.TokenTTL <= 0 {
		opts.TokenTTL = defaultAuthTokenCacheTTL
	}
	if opts.UsageQuotaTTL <= 0 {
		opts.UsageQuotaTTL = defaultAuthUsageQuotaCacheTTL
	}
	if opts.UserPriorityTTL <= 0 {
		opts.UserPriorityTTL = defaultUserPriorityCacheTTL
	}
	if opts.JitterRatio < 0 {
		opts.JitterRatio = 0
	} else if opts.JitterRatio == 0 {
		opts.JitterRatio = defaultAuthCacheJitterRatio
	}
	if opts.LookupTimeout <= 0 {
		opts.LookupTimeout = gatewaytypes.LookupTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return opts
}

type cachedTokenEntry struct {
	resp          *types.CheckAccessTokenResp
	expiresAt     time.Time
	tokenID       int64
	userUUID      string
	boundUserUUID string
}

type cachedUserPriority struct {
	priority   int
	restricted bool
	expiresAt  time.Time
}

type userPriorityResult struct {
	priority   int
	restricted bool
}

// AuthQuotaCache provides bounded, singleflight-coalesced, short-TTL L1 caching
// for AIGateway API key verification (with preloaded quotas/scopes) and user
// routing-tag priorities, paired with Redis Pub/Sub active invalidation.
type AuthQuotaCache struct {
	userSvc  rpc.UserSvcClient
	userTags database.UserTagStore
	opts     AuthQuotaCacheOptions

	tokenMu    sync.Mutex
	tokenLRU   *simplelru.LRU[[32]byte, *cachedTokenEntry]
	byTokenID  map[int64][32]byte
	byUserUUID map[string]map[[32]byte]struct{}
	tokenGen   uint64
	tokenSF    singleflight.Group

	priorityMu  sync.Mutex
	priorityLRU *simplelru.LRU[string, cachedUserPriority]
	priorityGen uint64
	prioritySF  singleflight.Group

	startOnce sync.Once
	stopOnce  sync.Once
	cancel    context.CancelFunc
	done      chan struct{}
}

// NewAuthQuotaCache constructs a bounded L1 auth, quota, and user-priority cache.
func NewAuthQuotaCache(
	userSvc rpc.UserSvcClient,
	userTags database.UserTagStore,
	opts AuthQuotaCacheOptions,
) *AuthQuotaCache {
	opts = normalizeAuthQuotaCacheOptions(opts)
	c := &AuthQuotaCache{
		userSvc:    userSvc,
		userTags:   userTags,
		opts:       opts,
		byTokenID:  make(map[int64][32]byte),
		byUserUUID: make(map[string]map[[32]byte]struct{}),
	}
	// tokenLRU is always accessed under tokenMu, so onEvict runs with tokenMu held.
	c.tokenLRU, _ = simplelru.NewLRU[[32]byte, *cachedTokenEntry](opts.TokenCapacity, c.onTokenEvictLocked)
	c.priorityLRU, _ = simplelru.NewLRU[string, cachedUserPriority](opts.UserPriorityCapacity, nil)
	return c
}

func (c *AuthQuotaCache) onTokenEvictLocked(key [32]byte, entry *cachedTokenEntry) {
	if entry == nil {
		return
	}
	if entry.tokenID > 0 {
		if existing, ok := c.byTokenID[entry.tokenID]; ok && existing == key {
			delete(c.byTokenID, entry.tokenID)
		}
	}
	c.removeUserIndexLocked(entry.userUUID, key)
	if entry.boundUserUUID != "" && entry.boundUserUUID != entry.userUUID {
		c.removeUserIndexLocked(entry.boundUserUUID, key)
	}
}

func (c *AuthQuotaCache) addUserIndexLocked(userUUID string, key [32]byte) {
	if userUUID == "" {
		return
	}
	keys := c.byUserUUID[userUUID]
	if keys == nil {
		keys = make(map[[32]byte]struct{}, 1)
		c.byUserUUID[userUUID] = keys
	}
	keys[key] = struct{}{}
}

func (c *AuthQuotaCache) removeUserIndexLocked(userUUID string, key [32]byte) {
	if userUUID == "" {
		return
	}
	if keys, ok := c.byUserUUID[userUUID]; ok {
		delete(keys, key)
		if len(keys) == 0 {
			delete(c.byUserUUID, userUUID)
		}
	}
}

// VerifyAccessToken verifies an access token via the L1 cache and falls back to
// a singleflight-coalesced VerifyByAccessTokenWithQuotas RPC on cache miss.
// Only AccessTokenAppAIGateway responses are cached; errors are never cached.
func (c *AuthQuotaCache) VerifyAccessToken(ctx context.Context, token string) (*types.CheckAccessTokenResp, error) {
	if token == "" {
		loadCtx, cancel := context.WithTimeout(ctx, c.opts.LookupTimeout)
		defer cancel()
		return c.userSvc.VerifyByAccessTokenWithQuotas(loadCtx, token)
	}
	keyHash := sha256.Sum256([]byte(token))
	now := c.opts.Now()

	if cached := c.getCachedToken(keyHash, now); cached != nil {
		return cached, nil
	}

	sfKey := string(keyHash[:])
	ch := c.tokenSF.DoChan(sfKey, func() (any, error) {
		startGen := c.currentTokenGen()
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.LookupTimeout)
		defer cancel()

		resp, err := c.userSvc.VerifyByAccessTokenWithQuotas(loadCtx, token)
		if err != nil {
			return nil, err
		}
		if resp != nil && resp.Application == types.AccessTokenAppAIGateway {
			c.putCachedToken(keyHash, resp, startGen)
		}
		return resp, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		resp, _ := res.Val.(*types.CheckAccessTokenResp)
		return cloneCheckAccessTokenResp(resp), nil
	}
}

// UserPriority resolves the caller's upstream channel priority from the L1 cache
// or a singleflight-coalesced database lookup. Errors are never cached.
func (c *AuthQuotaCache) UserPriority(ctx context.Context, userUUID string) (int, bool, error) {
	if userUUID == "" {
		return 0, false, nil
	}
	now := c.opts.Now()

	if priority, restricted, ok := c.getCachedPriority(userUUID, now); ok {
		return priority, restricted, nil
	}

	ch := c.prioritySF.DoChan(userUUID, func() (any, error) {
		startGen := c.currentPriorityGen()
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.LookupTimeout)
		defer cancel()

		tags, err := c.userTags.GetUserRoutingTagsByUUID(loadCtx, userUUID)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(tags))
		for _, tag := range tags {
			names = append(names, tag.Name)
		}
		priority := types.UserRoutingPriorityFromTags(names)
		res := userPriorityResult{
			priority:   priority,
			restricted: priority < types.UnrestrictedUpstreamPriority,
		}
		if !res.restricted {
			res.priority = 0
		}
		c.putCachedPriority(userUUID, res, startGen)
		return res, nil
	})

	select {
	case <-ctx.Done():
		return 0, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return 0, false, res.Err
		}
		out := res.Val.(userPriorityResult)
		return out.priority, out.restricted, nil
	}
}

func (c *AuthQuotaCache) getCachedToken(keyHash [32]byte, now time.Time) *types.CheckAccessTokenResp {
	c.tokenMu.Lock()
	entry, ok := c.tokenLRU.Get(keyHash)
	if !ok || entry == nil {
		c.tokenMu.Unlock()
		return nil
	}
	if !now.Before(entry.expiresAt) {
		c.tokenLRU.Remove(keyHash)
		c.tokenMu.Unlock()
		return nil
	}
	// entry.resp is treated as immutable once stored; clone outside tokenMu to minimize lock hold time.
	resp := entry.resp
	c.tokenMu.Unlock()
	return cloneCheckAccessTokenResp(resp)
}

func (c *AuthQuotaCache) currentTokenGen() uint64 {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	return c.tokenGen
}

func (c *AuthQuotaCache) putCachedToken(keyHash [32]byte, resp *types.CheckAccessTokenResp, startGen uint64) {
	now := c.opts.Now()
	if !resp.ExpireAt.IsZero() && !resp.ExpireAt.After(now) {
		return
	}

	ttl := c.opts.TokenTTL
	if hasFiniteUsageQuota(resp.Quotas) {
		ttl = c.opts.UsageQuotaTTL
	}
	ttl = applyJitter(ttl, c.opts.JitterRatio)
	expiresAt := now.Add(ttl)
	if !resp.ExpireAt.IsZero() && resp.ExpireAt.Before(expiresAt) {
		expiresAt = resp.ExpireAt
	}

	cloned := cloneCheckAccessTokenResp(resp)
	entry := &cachedTokenEntry{
		resp:          cloned,
		expiresAt:     expiresAt,
		tokenID:       cloned.ID,
		userUUID:      cloned.UserUUID,
		boundUserUUID: cloned.BoundUserUUID,
	}

	var rotatedOldHash [32]byte
	var hasRotatedOld bool

	c.tokenMu.Lock()
	if c.tokenGen != startGen {
		c.tokenMu.Unlock()
		// An invalidation arrived while this load was in flight; skip caching
		// so the next request re-fetches fresh state.
		return
	}
	// If the same tokenID was rotated in place to a new secret and the Pub/Sub
	// invalidation was dropped, evict the superseded secret hash so it cannot
	// remain active or orphaned outside byTokenID.
	if entry.tokenID > 0 {
		if oldHash, exists := c.byTokenID[entry.tokenID]; exists && oldHash != keyHash {
			c.tokenLRU.Remove(oldHash)
			rotatedOldHash = oldHash
			hasRotatedOld = true
		}
	}
	if prev, ok := c.tokenLRU.Peek(keyHash); ok && prev != nil {
		c.onTokenEvictLocked(keyHash, prev)
	}
	c.tokenLRU.Add(keyHash, entry)
	if entry.tokenID > 0 {
		c.byTokenID[entry.tokenID] = keyHash
	}
	c.addUserIndexLocked(entry.userUUID, keyHash)
	if entry.boundUserUUID != "" && entry.boundUserUUID != entry.userUUID {
		c.addUserIndexLocked(entry.boundUserUUID, keyHash)
	}
	c.tokenMu.Unlock()

	if hasRotatedOld {
		c.tokenSF.Forget(string(rotatedOldHash[:]))
	}
}

func (c *AuthQuotaCache) getCachedPriority(userUUID string, now time.Time) (int, bool, bool) {
	c.priorityMu.Lock()
	defer c.priorityMu.Unlock()

	entry, ok := c.priorityLRU.Get(userUUID)
	if !ok {
		return 0, false, false
	}
	if !now.Before(entry.expiresAt) {
		c.priorityLRU.Remove(userUUID)
		return 0, false, false
	}
	return entry.priority, entry.restricted, true
}

func (c *AuthQuotaCache) currentPriorityGen() uint64 {
	c.priorityMu.Lock()
	defer c.priorityMu.Unlock()
	return c.priorityGen
}

func (c *AuthQuotaCache) putCachedPriority(userUUID string, res userPriorityResult, startGen uint64) {
	now := c.opts.Now()
	ttl := applyJitter(c.opts.UserPriorityTTL, c.opts.JitterRatio)

	c.priorityMu.Lock()
	defer c.priorityMu.Unlock()
	if c.priorityGen != startGen {
		return
	}
	c.priorityLRU.Add(userUUID, cachedUserPriority{
		priority:   res.priority,
		restricted: res.restricted,
		expiresAt:  now.Add(ttl),
	})
}

// InvalidateTokenID evicts a cached API key entry by its database token ID.
func (c *AuthQuotaCache) InvalidateTokenID(tokenID int64) {
	if tokenID <= 0 {
		return
	}
	c.tokenMu.Lock()
	c.tokenGen++
	keyHash, ok := c.byTokenID[tokenID]
	if ok {
		c.tokenLRU.Remove(keyHash)
	}
	c.tokenMu.Unlock()
	if ok {
		c.tokenSF.Forget(string(keyHash[:]))
	}
}

// InvalidateUser evicts all cached API keys and routing priority for userUUID
// (used when an account is banned/unbanned).
func (c *AuthQuotaCache) InvalidateUser(userUUID string) {
	if userUUID == "" {
		return
	}
	var removed [][32]byte
	c.tokenMu.Lock()
	c.tokenGen++
	if keys, ok := c.byUserUUID[userUUID]; ok {
		removed = make([][32]byte, 0, len(keys))
		for k := range keys {
			removed = append(removed, k)
		}
		for _, k := range removed {
			c.tokenLRU.Remove(k)
		}
	}
	c.tokenMu.Unlock()
	for _, k := range removed {
		c.tokenSF.Forget(string(k[:]))
	}
	c.InvalidateUserPriority(userUUID)
}

// InvalidateUserPriority evicts the cached routing-tag priority for userUUID.
func (c *AuthQuotaCache) InvalidateUserPriority(userUUID string) {
	if userUUID == "" {
		return
	}
	c.priorityMu.Lock()
	c.priorityGen++
	c.priorityLRU.Remove(userUUID)
	c.priorityMu.Unlock()
	c.prioritySF.Forget(userUUID)
}

// ApplyInvalidationEvent applies a single invalidation event received from Redis Pub/Sub.
func (c *AuthQuotaCache) ApplyInvalidationEvent(ev types.AuthCacheInvalidationEvent) {
	switch ev.Kind {
	case types.AuthCacheInvalidateTokenID:
		c.InvalidateTokenID(ev.TokenID)
	case types.AuthCacheInvalidateUserUUID:
		c.InvalidateUser(ev.UserUUID)
	case types.AuthCacheInvalidateUserTags:
		c.InvalidateUserPriority(ev.UserUUID)
	}
}

// StartInvalidationListener starts a single background goroutine subscribed to
// Redis Pub/Sub invalidation events. Subsequent calls are no-ops. Call Close to
// stop it cleanly.
func (c *AuthQuotaCache) StartInvalidationListener(rc cache.RedisClient) {
	if rc == nil {
		return
	}
	c.startOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		c.cancel = cancel
		c.done = make(chan struct{})
		go c.runInvalidationLoop(ctx, rc)
	})
}

func (c *AuthQuotaCache) runInvalidationLoop(ctx context.Context, rc cache.RedisClient) {
	defer close(c.done)
	backoff := invalidationResubscribeBase
	for {
		if ctx.Err() != nil {
			return
		}
		sub, err := rc.PSubscribe(ctx, types.AuthCacheInvalidationChannel)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("auth cache invalidation pub/sub unavailable, relying on short TTL until reconnect",
				slog.Any("error", err))
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, invalidationResubscribeMax)
			continue
		}
		backoff = invalidationResubscribeBase
		c.consumeInvalidationSub(ctx, sub)
		// Apply a minimum backoff after an established subscription drops so a
		// flapping Redis connection cannot spin in a tight resubscribe loop.
		if !sleepWithContext(ctx, invalidationResubscribeBase) {
			return
		}
	}
}

func (c *AuthQuotaCache) consumeInvalidationSub(ctx context.Context, sub *redis.PubSub) {
	defer func() {
		_ = sub.Close()
	}()
	// Larger channel buffer absorbs burst invalidations (e.g. batch bans); any
	// overflow falls back safely to the short entry TTLs.
	msgCh := sub.Channel(redis.WithChannelSize(invalidationChannelBuffer))
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-msgCh:
			if !ok {
				return
			}
			if msg == nil || msg.Payload == "" {
				continue
			}
			var ev types.AuthCacheInvalidationEvent
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				slog.Warn("failed to decode auth cache invalidation event", slog.Any("error", err))
				continue
			}
			c.ApplyInvalidationEvent(ev)
		}
	}
}

// Close stops the background Redis Pub/Sub listener and waits for it to exit.
func (c *AuthQuotaCache) Close() {
	c.stopOnce.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		if c.done != nil {
			<-c.done
		}
	})
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func hasFiniteUsageQuota(quotas []types.AccountAccessTokenQuotaResp) bool {
	for _, q := range quotas {
		if q.QuotaValueType != types.AccountingQuotaValueTypeFee &&
			q.QuotaValueType != types.AccountingQuotaValueTypeToken {
			continue
		}
		switch q.QuotaType {
		case types.AccountingQuotaTypeDaily,
			types.AccountingQuotaTypeMonthly,
			types.AccountingQuotaTotal:
			return true
		}
	}
	return false
}

func applyJitter(ttl time.Duration, ratio float64) time.Duration {
	if ttl <= 0 || ratio <= 0 {
		return ttl
	}
	// Uniformly distribute within [1-ratio, 1+ratio].
	factor := 1 + (rand.Float64()*2-1)*ratio
	jittered := time.Duration(float64(ttl) * factor)
	if jittered <= 0 {
		return ttl
	}
	return jittered
}

func cloneCheckAccessTokenResp(src *types.CheckAccessTokenResp) *types.CheckAccessTokenResp {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Quotas != nil {
		cp.Quotas = make([]types.AccountAccessTokenQuotaResp, len(src.Quotas))
		for i, q := range src.Quotas {
			if q.LastUsedAt != nil {
				t := *q.LastUsedAt
				q.LastUsedAt = &t
			}
			cp.Quotas[i] = q
		}
	}
	return &cp
}
