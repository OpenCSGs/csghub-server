package component

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/openai/openai-go/v3"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	// max content length for moderation
	defaultMaxContentLength = 2000 // sliding window size
	slidingWindowSize       = 2000
	// cache ttl for the legacy prompt cache (guard-only strategy)
	cacheTTL = 24 * time.Hour
	// promptCacheTTLWhenInjectionEnabled matches the moderation service's
	// prompt_prefixes instruction-cache TTL (builder/sensitive
	// instructionsCacheTTL): the gateway cannot observe the DB instruction
	// override the moderation service reads at runtime, so with the
	// prompt-injection provider enabled a cached verdict is only trusted for
	// that window — after it the prompt is re-checked against the current
	// instructions and model.
	injectionPromptCacheTTL = time.Minute
	// moderation cache prefix
	moderationCachePromptPrefix = "moderation:prompt:"
	// default session cache size
	defaultSessionCacheSize = 10000
	// timeout for the background goroutine checking a prompt worth more than
	// one moderation call
	asyncPromptCheckTimeout = 30 * time.Second
	// asyncFlushSettleTimeout caps how long session close waits for in-flight
	// background flush checks; each check carries a 5s RPC timeout of its own.
	asyncFlushSettleTimeout = 6 * time.Second
	// asyncTailCheckTimeout is the fresh deadline reserved for the per-field
	// tail submissions at close, independent of the writer's close context
	// that a slow flush may have nearly exhausted.
	asyncTailCheckTimeout = 5 * time.Second

	StreamCheckModeAsync       = "async"
	StreamCheckModeSync        = "sync"
	DefaultAsyncBufferMaxChars = 50
)

type Moderation interface {
	CheckChatStreamResponse(ctx context.Context, chunk types.ChatCompletionChunk, uuid string) (*rpc.CheckResult, error)
	CheckChatNonStreamResponse(ctx context.Context, completion types.ChatCompletion) (*rpc.CheckResult, error)
	CheckText(ctx context.Context, req types.TextModerationRequest) (*rpc.CheckResult, error)
	CheckImagePrompts(ctx context.Context, prompt string, uuid string) (*rpc.CheckResult, error)
	CheckImage(ctx context.Context, completion types.ImageGenerationResponse) (*rpc.CheckResult, error)
	CloseStreamCheck(ctx context.Context, uuid string) (*rpc.CheckResult, error)
}

type sessionState struct {
	sync.Mutex
	// buffers keep one continuous text per visible moderation field key, so
	// a field's fragments are never separated by another field's text inside
	// the same moderation session.
	buffers   map[string]*strings.Builder
	sensitive bool
	reason    string
	// flushes counts the in-flight async field checks so closing a session
	// waits for their verdicts instead of racing their delivery. flushesDone
	// is closed once the count drops back to zero; it stays nil while no
	// check is in flight, so a wait with no pending check returns at once.
	flushes     int
	flushesDone chan struct{}
}

func (s *sessionState) trackFlushLocked() {
	if s.flushes == 0 {
		s.flushesDone = make(chan struct{})
	}
	s.flushes++
}

func (s *sessionState) flushSettled() {
	s.Lock()
	s.flushes--
	if s.flushes == 0 && s.flushesDone != nil {
		close(s.flushesDone)
	}
	s.Unlock()
}

// waitFlushes blocks until every in-flight flush check settled, the wait cap
// expires, or the request context ends — whichever comes first. The cap keeps
// a wedged background check from stalling close past the check's own RPC
// timeout; the context keeps close from waiting on a request that is already
// done. A flush still in flight after the wait logs its verdict on its own,
// but can no longer record it in this state.
func (s *sessionState) waitFlushes(ctx context.Context, cap time.Duration) {
	s.Lock()
	n, done := s.flushes, s.flushesDone
	s.Unlock()
	if n == 0 {
		return
	}
	timer := time.NewTimer(cap)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-ctx.Done():
	}
}

// buffer returns the continuous-text buffer of one moderation field key,
// creating it on first use.
func (s *sessionState) buffer(key string) *strings.Builder {
	if s.buffers == nil {
		s.buffers = make(map[string]*strings.Builder)
	}
	buf, ok := s.buffers[key]
	if !ok {
		buf = &strings.Builder{}
		s.buffers[key] = buf
	}
	return buf
}

// ModerationPart is re-exported for the StreamChecker interface: the type
// itself lives in aigateway/types because mocks of this interface must
// import it without an import cycle.
type ModerationPart = types.ModerationPart

// moderationFieldSessionID isolates one field's continuous text in its own
// moderation session: fragments of different fields must never interleave in
// the service-side session, or a term spanning two fragments of one field
// becomes unrecognizable.
func moderationFieldSessionID(sessionID, key string) string {
	return sessionID + "/" + key
}

type StreamChecker interface {
	CheckStreamResponseText(ctx context.Context, parts []types.ModerationPart, sessionID string) (*rpc.CheckResult, error)
	CloseStreamCheck(ctx context.Context, sessionID string) (*rpc.CheckResult, error)
}

type moderationImpl struct {
	modSvcClient     rpc.ModerationSvcClient
	cacheClient      cache.RedisClient
	config           *config.Config
	streamChecker    StreamChecker
	maxContentLength int
	// promptMaxChunks caps the estimated number of moderation calls per
	// prompt: above it, prompt moderation is skipped; within it but above
	// one call, the check runs asynchronously. Zero keeps the legacy
	// all-synchronous behavior.
	promptMaxChunks int
	// cacheVersion is derived from the detection policy and embedded in the
	// prompt-cache keys: enabling the prompt-injection provider or changing
	// the strategy changes the version, so verdicts cached as safe under the
	// old policy are never served against the new one (stale entries expire
	// with the TTL instead).
	cacheVersion   string
	policyRevision *int64
	// promptCacheTTL is the expiry for prompt-cache entries: 24h for the
	// legacy strategy, the instruction-effect window (1m) when the
	// prompt-injection provider is enabled, because the verdicts then also
	// depend on the moderation service's runtime DB instruction state.
	promptCacheTTL time.Duration
	// pendingPromptChecks tracks the in-flight asynchronous prompt moderation
	// of one request, keyed by its moderation session id, so the response
	// emitted for that request can gate on the verdict: stream chunk checks
	// peek at landed verdicts, and response finalization awaits an in-flight
	// check (bounded by pendingVerdictWait, independent of the caller's
	// check context so the wait never cannibalizes the body-check budget).
	// Entries are removed when the response-side check consumes them and
	// otherwise evicted by capacity.
	pendingPromptChecks *lru.Cache[string, *pendingPromptCheck]
	// pendingVerdictWait bounds how long response finalization waits for an
	// in-flight async prompt check. Defaults to asyncPromptCheckTimeout, the
	// background check's own budget, so the wait observes every completion
	// that happens within it.
	pendingVerdictWait time.Duration
	// securityEvents records the verdicts of asynchronous prompt checks,
	// which land after the request returned. Nil disables the recording.
	securityEvents securityevents.Writer
}

// SetSecurityEventsWriter wires the security-event sink into the component.
// It stays off the Moderation interface so CE, tests and the generated mock
// keep their current shape; callers type-assert it instead.
func (modImpl *moderationImpl) SetSecurityEventsWriter(writer securityevents.Writer) {
	modImpl.securityEvents = writer
}

// pendingPromptCheck tracks one in-flight asynchronous prompt moderation.
// done is closed once the check finished; result is only meaningful after
// that (nil when the check errored). The entry is removed when the
// response-side check consumes it and otherwise evicted by capacity, so no
// separate expiry is needed (the background check is bounded by its own
// timeout and always completes).
type pendingPromptCheck struct {
	once   sync.Once
	done   chan struct{}
	result *rpc.CheckResult
}

// moderationEventMeta is the request identity an asynchronous verdict is
// recorded under. Empty RequestID disables recording.
type moderationEventMeta struct {
	RequestID     string
	NamespaceUUID string
	Username      string
	Model         string
	SecurityEval  bool
	Reliable      bool
}

func moderationEventMetaFromRequest(req types.TextModerationRequest) moderationEventMeta {
	return moderationEventMeta{
		RequestID:     req.RequestID,
		NamespaceUUID: req.NamespaceUUID,
		Username:      req.Username,
		Model:         req.Model,
		SecurityEval:  req.SecurityEval,
		Reliable:      req.Reliable,
	}
}

type syncStreamChecker struct {
	modImpl *moderationImpl
}

func (s *syncStreamChecker) CheckStreamResponseText(ctx context.Context, parts []types.ModerationPart, sessionID string) (*rpc.CheckResult, error) {
	if s.modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	var firstErr error
	for _, part := range parts {
		if part.Text == "" {
			continue
		}
		req := commontypes.LLMCheckRequest{
			Scenario:  commontypes.ScenarioLLMResModeration,
			Text:      part.Text,
			SessionId: moderationFieldSessionID(sessionID, part.Key),
			Resumable: true,
			Stream:    true,
		}
		result, err := s.modImpl.modSvcClient.PassLLMRespCheck(ctx, req)
		// A partial service failure must not skip the remaining fields:
		// keep checking, and a clear rejection below wins over the
		// transport error.
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// Judge the RPC outcome before reading the verdict: a failed call
		// returns (nil, err) and postCheck dereferences the result.
		if result == nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("moderation service returned no result for field %s", part.Key)
			}
			continue
		}
		s.modImpl.postCheck(ctx, result)
		if result.IsSensitive {
			return result, nil
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return &rpc.CheckResult{IsSensitive: false}, nil
}

func (s *syncStreamChecker) CloseStreamCheck(ctx context.Context, sessionID string) (*rpc.CheckResult, error) {
	return &rpc.CheckResult{IsSensitive: false}, nil
}

type asyncStreamChecker struct {
	modImpl      *moderationImpl
	sessionCache *lru.Cache[string, *sessionState]
	maxChars     int
}

func (a *asyncStreamChecker) CheckStreamResponseText(ctx context.Context, parts []types.ModerationPart, sessionID string) (*rpc.CheckResult, error) {
	if a.modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	var incoming []ModerationPart
	for _, part := range parts {
		if part.Text != "" {
			incoming = append(incoming, part)
		}
	}
	if len(incoming) == 0 {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}

	if a.sessionCache == nil {
		slog.Warn("moderation session cache is nil, fallback to sync mode")
		var firstErr error
		for _, part := range incoming {
			req := commontypes.LLMCheckRequest{
				Scenario:  commontypes.ScenarioLLMResModeration,
				Text:      part.Text,
				SessionId: moderationFieldSessionID(sessionID, part.Key),
				Resumable: true,
				Stream:    true,
			}
			result, err := a.modImpl.modSvcClient.PassLLMRespCheck(ctx, req)
			// Same contract as the sync checker: a partial failure must
			// not skip the remaining fields, and a rejection wins over it.
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if result == nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("moderation service returned no result for field %s", part.Key)
				}
				continue
			}
			a.modImpl.postCheck(ctx, result)
			if result.IsSensitive {
				return result, nil
			}
		}
		if firstErr != nil {
			return nil, firstErr
		}
		return &rpc.CheckResult{IsSensitive: false}, nil
	}

	state, ok := a.sessionCache.Get(sessionID)
	if !ok {
		state = &sessionState{}
		a.sessionCache.Add(sessionID, state)
	}

	state.Lock()
	if state.sensitive {
		state.Unlock()
		return &rpc.CheckResult{IsSensitive: true, Reason: state.reason}, nil
	}

	var flushes []ModerationPart
	for _, part := range incoming {
		buf := state.buffer(part.Key)
		buf.WriteString(part.Text)
		if buf.Len() >= a.maxChars {
			flushes = append(flushes, ModerationPart{Key: part.Key, Text: buf.String()})
			buf.Reset()
		}
	}
	// Register every pending flush before releasing the lock, so a concurrent
	// close either waits for all of these checks or observes them all as not
	// yet tracked — never a state in between. Registering under the lock also
	// keeps the zero-state and done-channel swap of trackFlushLocked and
	// flushSettled atomic with each other: without it, one background check of
	// a multi-field flush could settle between two registrations, close the
	// channel at zero, and make waitFlushes observe the stale closed channel
	// while later checks are still in flight.
	for range flushes {
		state.trackFlushLocked()
	}
	state.Unlock()

	for _, flush := range flushes {
		go func(state *sessionState, text string, key string) {
			defer state.flushSettled()
			a.executeAsyncCheck(text, sessionID, key)
		}(state, flush.Text, flush.Key)
	}

	return &rpc.CheckResult{IsSensitive: false}, nil
}

func (a *asyncStreamChecker) executeAsyncCheck(text string, sessionId string, key string) {
	bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req := commontypes.LLMCheckRequest{
		Scenario:  commontypes.ScenarioLLMResModeration,
		Text:      text,
		SessionId: moderationFieldSessionID(sessionId, key),
		Resumable: true,
		Stream:    true,
	}
	result, err := a.modImpl.modSvcClient.PassLLMRespCheck(bgCtx, req)
	if err != nil {
		slog.Warn("async moderation check failed", slog.Any("error", err))
		return
	}
	if result == nil {
		return
	}

	if result.IsSensitive {
		slog.ErrorContext(bgCtx, "sensitive content found asynchronously", slog.Any("reason", result.Reason))

		if s, ok := a.sessionCache.Get(sessionId); ok {
			s.Lock()
			s.sensitive = true
			s.reason = result.Reason
			s.Unlock()
		}
	}
}

func (a *asyncStreamChecker) CloseStreamCheck(ctx context.Context, sessionID string) (*rpc.CheckResult, error) {
	if a.sessionCache == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}

	state, ok := a.sessionCache.Get(sessionID)
	if !ok {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}

	state.Lock()
	sensitive := state.sensitive
	reason := state.reason
	state.Unlock()
	if sensitive {
		a.sessionCache.Remove(sessionID)
		return &rpc.CheckResult{IsSensitive: true, Reason: reason}, nil
	}

	// In-flight field flushes must land before their sessions close: the
	// removal below drops the state, and a slow reject verdict that arrives
	// after it would be thrown away. The wait is capped at the flush checks'
	// own RPC timeout plus slack and ends as soon as the request context is
	// done — a canceled client has nothing left worth blocking on.
	state.waitFlushes(ctx, asyncFlushSettleTimeout)

	state.Lock()
	if state.sensitive {
		reason = state.reason
		state.Unlock()
		a.sessionCache.Remove(sessionID)
		return &rpc.CheckResult{IsSensitive: true, Reason: reason}, nil
	}

	// A request whose context is already done gets no tail submission: the
	// client is gone and the writer forwards the raw end events regardless.
	// Background flushes still log their verdicts on their own.
	if ctx.Err() != nil {
		state.Unlock()
		a.sessionCache.Remove(sessionID)
		return &rpc.CheckResult{IsSensitive: false}, nil
	}

	// Close every field stream separately so each field's remaining text is
	// checked as one continuous piece. A partial failure must not skip the
	// remaining fields, and a rejection wins over it; fields left unchecked
	// only get their service-side session ended asynchronously. Fields are
	// closed in sorted order so the budget consumption is deterministic.
	keys := make([]string, 0, len(state.buffers))
	for key := range state.buffers {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// The writer's close context may be nearly spent by the flush wait above,
	// so the remaining text and the end signals submit on a fresh deadline
	// detached from it.
	tailCtx, cancelTail := context.WithTimeout(context.WithoutCancel(ctx), asyncTailCheckTimeout)
	defer cancelTail()

	var reject *rpc.CheckResult
	var firstErr error
	for _, key := range keys {
		buf := state.buffers[key]
		text := buf.String()
		req := commontypes.LLMCheckRequest{
			Scenario:  commontypes.ScenarioLLMResModeration,
			Text:      text,
			SessionId: moderationFieldSessionID(sessionID, key),
			Resumable: false,
			Stream:    true,
		}
		if strings.TrimSpace(text) == "" || reject != nil {
			// set end text to trigger check of the end of the session stream
			a.endFieldSessionAsync(req)
			continue
		}
		result, err := a.modImpl.modSvcClient.PassLLMRespCheck(tailCtx, req)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if result == nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("moderation service returned no result for field %s", key)
			}
			continue
		}
		a.modImpl.postCheck(tailCtx, result)
		if result.IsSensitive {
			reject = result
			state.sensitive = true
			state.reason = result.Reason
		}
	}
	if reject != nil {
		state.Unlock()
		a.sessionCache.Remove(sessionID)
		return reject, nil
	}
	if firstErr != nil {
		state.Unlock()
		a.sessionCache.Remove(sessionID)
		return nil, firstErr
	}
	state.Unlock()
	a.sessionCache.Remove(sessionID)
	return &rpc.CheckResult{IsSensitive: false}, nil
}

// endFieldSessionAsync ends one field's service-side session without
// blocking close on its RPC outcome.
func (a *asyncStreamChecker) endFieldSessionAsync(req commontypes.LLMCheckRequest) {
	go func(req commontypes.LLMCheckRequest) {
		req.Text = "[Done]"
		cancelCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = a.modImpl.modSvcClient.PassLLMRespCheck(cancelCtx, req)
	}(req)
}

func NewModerationImpl(config *config.Config) Moderation {
	cacheClient, err := cache.NewCache(context.Background(), cache.RedisConfigFromAppConfig(config))
	if err != nil {
		return nil
	}

	modImpl := &moderationImpl{
		modSvcClient:        rpc.NewModerationSvcHttpClient(fmt.Sprintf("%s:%d", config.Moderation.Host, config.Moderation.Port), config.APIToken),
		cacheClient:         cacheClient,
		promptMaxChunks:     promptMaxChunksFromConfig(config),
		pendingPromptChecks: newPendingPromptCheckCache(),
		cacheVersion:        moderationCachePolicyVersion(config),
		promptCacheTTL:      promptCacheTTLFromConfig(config),
		config:              config,
	}

	initStreamChecker(modImpl)
	return modImpl
}

func NewModerationImplWithClient(config *config.Config, modSvcClient rpc.ModerationSvcClient, cacheClient cache.RedisClient) Moderation {
	return newModerationWithClient(config, modSvcClient, cacheClient)
}

func NewModerationForRevision(config *config.Config, modSvcClient rpc.ModerationSvcClient, cacheClient cache.RedisClient, revision int64) Moderation {
	impl := newModerationWithClient(config, modSvcClient, cacheClient)
	impl.policyRevision = &revision
	impl.cacheVersion += fmt.Sprintf("-%d", revision)
	return impl
}

func newModerationWithClient(config *config.Config, modSvcClient rpc.ModerationSvcClient, cacheClient cache.RedisClient) *moderationImpl {
	maxContentLength := config.SensitiveCheck.MaxContentLength
	if config.SensitiveCheck.MaxContentLength <= 0 {
		maxContentLength = defaultMaxContentLength
	}
	modImpl := &moderationImpl{
		modSvcClient:        modSvcClient,
		cacheClient:         cacheClient,
		maxContentLength:    maxContentLength,
		promptMaxChunks:     promptMaxChunksFromConfig(config),
		pendingPromptChecks: newPendingPromptCheckCache(),
		pendingVerdictWait:  asyncPromptCheckTimeout,
		cacheVersion:        moderationCachePolicyVersion(config),
		promptCacheTTL:      promptCacheTTLFromConfig(config),
		config:              config,
	}

	initStreamChecker(modImpl)
	return modImpl
}

func newPendingPromptCheckCache() *lru.Cache[string, *pendingPromptCheck] {
	checks, err := lru.New[string, *pendingPromptCheck](defaultSessionCacheSize)
	if err != nil {
		slog.Error("failed to init pending prompt check cache, async prompt verdicts will not gate responses", slog.Any("error", err))
		return nil
	}
	return checks
}

// moderationCachePolicyVersion derives the prompt-cache key version from
// the detection policy: check chain, guard LLM enablement and rules, and the
// prompt-injection provider switches. Baking it into the keys means enabling
// the provider or flipping its mode/threshold orphans the old key space
// instead of serving stale safe verdicts against the new policy; the stale
// entries simply expire with the TTL.
func moderationCachePolicyVersion(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "chain=%v;", cfg.SensitiveCheck.CheckChain)
	fmt.Fprintf(h, "llm=%t;", cfg.SensitiveCheck.LLM.Enable)
	fmt.Fprintf(h, "unsafe_rules=%v;", cfg.SensitiveCheck.LLM.UnsafeRules)
	pi := cfg.SensitiveCheck.PromptInjection
	fmt.Fprintf(h, "pi=%t|%s|%v;", pi.Enable, pi.Mode, pi.RiskThreshold)
	// Model identity is config too: switching a model or its endpoint
	// changes the verdicts, so it must change the key space — this covers
	// both the injection decision model and the guard_llm models whose
	// verdicts land in the same prompt cache.
	fmt.Fprintf(h, "model=%s|%s;", pi.Model.Model, pi.Model.Endpoint)
	fmt.Fprintf(h, "guard=%s|%s;stream=%s|%s;",
		cfg.SensitiveCheck.LLM.Guard.Model, cfg.SensitiveCheck.LLM.Guard.Endpoint,
		cfg.SensitiveCheck.LLM.GuardStream.Model, cfg.SensitiveCheck.LLM.GuardStream.Endpoint)
	return fmt.Sprintf("%016x", h.Sum64())
}

// promptCacheTTLFromConfig derives the prompt-cache expiry: the
// instruction-effect window when the prompt-injection provider is enabled
// (its verdicts also depend on the moderation service's runtime DB
// instruction state, which the gateway cannot observe), the legacy 24h
// otherwise.
func promptCacheTTLFromConfig(cfg *config.Config) time.Duration {
	if cfg == nil || !cfg.SensitiveCheck.PromptInjection.Enable {
		return cacheTTL
	}
	return injectionPromptCacheTTL
}

func promptMaxChunksFromConfig(cfg *config.Config) int {
	if cfg == nil || cfg.SensitiveCheck.PromptMaxChunks <= 0 {
		return 0
	}
	return cfg.SensitiveCheck.PromptMaxChunks
}

func initStreamChecker(modImpl *moderationImpl) {
	isAsync := modImpl.config != nil && modImpl.config.SensitiveCheck.StreamCheckMode == StreamCheckModeAsync

	if isAsync {
		sessionCache, err := lru.New[string, *sessionState](defaultSessionCacheSize)
		if err != nil {
			slog.Error("failed to init moderation session cache, fallback to sync mode", slog.Any("error", err))
			modImpl.streamChecker = &syncStreamChecker{modImpl: modImpl}
			return
		}

		maxChars := DefaultAsyncBufferMaxChars
		if modImpl.config.SensitiveCheck.AsyncBufferMaxChars > 0 {
			maxChars = modImpl.config.SensitiveCheck.AsyncBufferMaxChars
		}

		modImpl.streamChecker = &asyncStreamChecker{
			modImpl:      modImpl,
			sessionCache: sessionCache,
			maxChars:     maxChars,
		}
	} else {
		modImpl.streamChecker = &syncStreamChecker{modImpl: modImpl}
	}
}

func splitContentIntoChunksByWindow(content string) []string {
	re := regexp.MustCompile(`[.?!]`)
	sentences := re.Split(content, -1)
	chunks := []string{}

	for _, sentence := range sentences {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			continue
		}

		if len(sentence) > slidingWindowSize {
			for i := 0; i < len(sentence); i += slidingWindowSize {
				end := i + slidingWindowSize
				if end > len(sentence) {
					end = len(sentence)
				}
				chunks = append(chunks, sentence[i:end])
			}
		} else {
			chunks = append(chunks, sentence)
		}
	}
	return chunks
}

//TODO: use cdc to get chunk

func (modImpl *moderationImpl) matchesPolicyRevision(result *rpc.CheckResult) bool {
	return modImpl.policyRevision == nil || (result.PolicyRevision != nil && *result.PolicyRevision == *modImpl.policyRevision)
}

// cachedPromptChunkResult returns the cached moderation verdict for one
// content chunk, or false when caching is disabled or the chunk is not
// cached.
func (modImpl *moderationImpl) cachedPromptChunkResult(ctx context.Context, chunk string) (*rpc.CheckResult, bool) {
	if modImpl.cacheClient == nil {
		return nil, false
	}
	cacheKey := modImpl.promptCacheKey(chunk)
	cached, err := modImpl.cacheClient.Get(ctx, cacheKey)
	if err != nil {
		slog.Debug("failed to get cached prompt chunk in redis", slog.String("error", err.Error()))
		return nil, false
	}
	var result rpc.CheckResult
	if err := json.Unmarshal([]byte(cached), &result); err != nil {
		return nil, false
	}
	return &result, modImpl.matchesPolicyRevision(&result)
}

// effectivePromptCacheTTL falls back to the legacy TTL for hand-built impls
// that did not derive one from config.
func (modImpl *moderationImpl) effectivePromptCacheTTL() time.Duration {
	if modImpl.promptCacheTTL <= 0 {
		return cacheTTL
	}
	return modImpl.promptCacheTTL
}

// promptCacheKey builds the Redis key for one cached prompt verdict.
func (modImpl *moderationImpl) promptCacheKey(chunk string) string {
	chunkHash := md5.Sum([]byte(chunk))
	return moderationCachePromptPrefix + modImpl.cacheVersion + fmt.Sprintf("%x", chunkHash)
}

// used for single chunk or short content
func (modImpl *moderationImpl) checkSingleChunk(ctx context.Context, content, key string, isStream bool) (*rpc.CheckResult, error) {
	if modImpl.cacheClient != nil {
		if cached, ok := modImpl.cachedPromptChunkResult(ctx, content); ok {
			slog.Debug("moderation check cache hit", slog.String("content", content))
			return cached, nil
		}
	}

	req := commontypes.LLMCheckRequest{
		Scenario:  commontypes.ScenarioLLMQueryModeration,
		Text:      content,
		AccountId: key,
		Resumable: true,
		Stream:    isStream,
	}
	result, err := modImpl.modSvcClient.PassLLMPromptCheck(ctx, req)
	if err != nil {
		return nil, err
	}

	if modImpl.cacheClient != nil && modImpl.matchesPolicyRevision(result) {
		// Cache the result for the single chunk
		cacheKey := modImpl.promptCacheKey(content)
		resultBytes, err := json.Marshal(result)
		if err == nil {
			err := modImpl.cacheClient.SetEx(ctx, cacheKey, string(resultBytes), modImpl.effectivePromptCacheTTL())
			if err != nil {
				slog.Warn("failed to cache moderation result", slog.String("error", err.Error()))
			}
		}
	}
	modImpl.postCheck(ctx, result)
	return result, nil
}

func (modImpl *moderationImpl) checkBuffer(
	ctx context.Context,
	content string,
	currentBufferChunks []string,
	key string,
	isStream bool,
) (*rpc.CheckResult, error) {
	req := commontypes.LLMCheckRequest{
		Scenario:  commontypes.ScenarioLLMQueryModeration,
		Text:      content,
		AccountId: key,
		Resumable: true,
		Stream:    isStream,
	}
	result, err := modImpl.modSvcClient.PassLLMPromptCheck(ctx, req)
	if err != nil {
		return nil, err
	}
	// Cache each chunk of the buffer under its own md5 key, whatever the
	// buffer verdict: caching sensitive chunk results is what lets the async
	// tier's replay scan block a repeated sensitive prompt without another
	// moderation call.
	if modImpl.cacheClient != nil && modImpl.matchesPolicyRevision(result) {
		for _, chunk := range currentBufferChunks {
			cacheKey := modImpl.promptCacheKey(chunk)
			resultBytes, err := json.Marshal(result)
			if err == nil {
				err := modImpl.cacheClient.SetEx(ctx, cacheKey, string(resultBytes), modImpl.effectivePromptCacheTTL())
				if err != nil {
					slog.Warn("failed to cache moderation result", slog.String("error", err.Error()))
				}
			}
		}
	}
	modImpl.postCheck(ctx, result)
	return result, nil
}

func (modImpl *moderationImpl) CheckText(ctx context.Context, req types.TextModerationRequest) (*rpc.CheckResult, error) {
	switch req.Phase {
	case types.TextModerationPhasePrompt:
		return modImpl.checkPromptText(ctx, req, req.Mode == types.TextModerationModeStream)
	case types.TextModerationPhaseResponse:
		if req.Mode == types.TextModerationModeStream {
			// Callers that hand over one pre-assembled text per event (the
			// responses writers) keep a single field stream keyed "text";
			// the chat chunk path passes real parts instead.
			parts := []ModerationPart{{Key: "text", Text: req.Content}}
			return modImpl.checkStreamResponseText(ctx, parts, req.Key)
		}
		// The writer session id travels in Key and equals the planner's id
		// when the writer derived it from the request context; the check
		// context may be deliberately detached from the request (e.g.
		// responsespkg.ModerationContext), so both keys are consulted. The
		// await also covers verdicts still in flight: a response must not
		// finish before its asynchronous prompt check did.
		if blocked, ok := modImpl.awaitAndBlockNonStream(ctx, req.Key); ok {
			return blocked, nil
		}
		return modImpl.checkResponseText(ctx, req.Content)
	default:
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
}

func (modImpl *moderationImpl) checkPromptText(ctx context.Context, req types.TextModerationRequest, isStream bool) (*rpc.CheckResult, error) {
	if modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	if strings.TrimSpace(req.Content) == "" {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	result, err := modImpl.checkLLMPrompt(ctx, req.Content, req.Key, isStream, moderationEventMetaFromRequest(req))
	if err != nil {
		return nil, err
	}
	modImpl.postCheck(ctx, result)
	return result, nil
}

// checkLLMPrompt checks if the prompt is sensitive.
// A prompt worth at most one moderation call (maxContentLength) is checked
// synchronously with caching. When promptMaxChunks is configured, a larger
// prompt is either checked in the background (within the limit, so the
// request does not wait on moderation and TTFT stays low) or skipped
// entirely (above the limit, where chunked checking would cost too much
// time and resources). With promptMaxChunks unset, every prompt is checked
// synchronously as before.
func (modImpl *moderationImpl) checkLLMPrompt(ctx context.Context, content, key string, isStream bool, meta moderationEventMeta) (*rpc.CheckResult, error) {
	content = strings.ReplaceAll(content, `\\n`, "\n")
	content = strings.ReplaceAll(content, `\n`, "")
	if len(content) < modImpl.maxContentLength {
		return modImpl.checkSingleChunk(ctx, content, key, isStream)
	}

	if modImpl.promptMaxChunks > 0 {
		// Approximate estimate of the moderation calls the chunked check
		// below would make: sentence-boundary packing can make the real
		// count drift slightly in either direction.
		estimatedChunks := (len(content) + modImpl.maxContentLength - 1) / modImpl.maxContentLength
		if estimatedChunks > modImpl.promptMaxChunks {
			slog.WarnContext(ctx, "prompt exceeds moderation chunk limit, skipping prompt moderation",
				slog.Int("content_length", len(content)),
				slog.Int("estimated_chunks", estimatedChunks),
				slog.Int("max_chunks", modImpl.promptMaxChunks))
			return &rpc.CheckResult{IsSensitive: false, Skipped: true}, nil
		}
		if estimatedChunks > 1 {
			// Replay protection: consult the per-chunk cache synchronously
			// before deferring to the background check, so content whose
			// chunks were already judged is answered without another async
			// pass (a cached sensitive chunk blocks the replay).
			if verdict := modImpl.cachedChunkVerdictFor(ctx, content); verdict != nil {
				return verdict, nil
			}
			// The background context carries no values, so the session id is
			// extracted before the goroutine starts.
			sessionID := types.ModerationSessionIDFromContext(ctx)
			modImpl.registerPendingPromptCheck(sessionID)
			go modImpl.checkLLMPromptAsync(content, key, isStream, estimatedChunks, sessionID, meta)
			return &rpc.CheckResult{IsSensitive: false, Pending: true}, nil
		}
	}

	return modImpl.checkLLMPromptSync(ctx, content, key, isStream)
}

// checkLLMPromptAsync runs the full chunked prompt check in the background.
// The originating request has already proceeded, so a sensitive verdict can
// no longer block the model call; it is recorded under the request's
// moderation session id so the response-side checks gate what that request
// emits, and the per-chunk results are cached so replaying the same content
// is caught by the synchronous path.
func (modImpl *moderationImpl) checkLLMPromptAsync(content, key string, isStream bool, estimatedChunks int, sessionID string, meta moderationEventMeta) {
	bgCtx, cancel := context.WithTimeout(context.Background(), asyncPromptCheckTimeout)
	defer cancel()

	result, err := modImpl.checkLLMPromptSync(bgCtx, content, key, isStream)
	if err != nil {
		slog.Warn("async prompt moderation failed",
			slog.Int("estimated_chunks", estimatedChunks),
			slog.Any("error", err))
		modImpl.completePendingPromptCheck(sessionID, nil)
		return
	}
	if result.IsSensitive {
		slog.Error("sensitive content found in async prompt moderation",
			slog.Any("reason", result.Reason),
			slog.Int("estimated_chunks", estimatedChunks),
			slog.String("session_id", sessionID))
	}
	// Publish the verdict before the durable event write: the response side
	// waits for the verdict, so a slow or rate-limited sink must never delay
	// the enforcement decision.
	modImpl.completePendingPromptCheck(sessionID, result)
	modImpl.recordAsyncPromptEvent(result, meta)
}

// registerPendingPromptCheck reserves the tracking entry for one request's
// in-flight asynchronous check so response finalization can await it.
func (modImpl *moderationImpl) registerPendingPromptCheck(sessionID string) {
	if modImpl.pendingPromptChecks == nil || sessionID == "" {
		return
	}
	modImpl.pendingPromptChecks.Add(sessionID, &pendingPromptCheck{done: make(chan struct{})})
}

// recordAsyncPromptEvent records the asynchronous verdict. The request already
// returned, so this write never delays it; the caller's evaluation identity
// decides whether the durable path is used. A clean verdict is written only
// for evaluation traffic: it is the authoritative "checked and clean" signal
// the report needs, and it lands in time for the report's settle window when
// the background check finishes quickly. Ordinary traffic only records blocks.
func (modImpl *moderationImpl) recordAsyncPromptEvent(result *rpc.CheckResult, meta moderationEventMeta) {
	if modImpl.securityEvents == nil || result == nil {
		return
	}
	verdict := securityevents.VerdictBlock
	if !result.IsSensitive {
		if !meta.SecurityEval {
			return
		}
		verdict = securityevents.VerdictAllow
	}
	var revision int64
	if result.PolicyRevision != nil {
		revision = *result.PolicyRevision
	}
	securityevents.Record(context.Background(), modImpl.securityEvents, securityevents.Event{
		RequestID:      meta.RequestID,
		NamespaceUUID:  meta.NamespaceUUID,
		Username:       meta.Username,
		Model:          meta.Model,
		Phase:          securityevents.PhasePrompt,
		Verdict:        verdict,
		Reason:         result.Reason,
		PolicyRevision: revision,
	}, meta.Reliable)
}

// completePendingPromptCheck stores the final verdict (nil on error) and
// wakes everything waiting for this check.
func (modImpl *moderationImpl) completePendingPromptCheck(sessionID string, result *rpc.CheckResult) {
	if modImpl.pendingPromptChecks == nil || sessionID == "" {
		return
	}
	if p, ok := modImpl.pendingPromptChecks.Get(sessionID); ok && p != nil {
		p.once.Do(func() {
			p.result = result
			close(p.done)
		})
	}
}

// pendingPromptCheckFor returns the tracked check for the request-context id
// first, then the writer-provided session id (the two coincide when the
// writer derived its id from the request context).
func (modImpl *moderationImpl) pendingPromptCheckFor(ctx context.Context, sessionID string) *pendingPromptCheck {
	if modImpl.pendingPromptChecks == nil {
		return nil
	}
	ctxID := types.ModerationSessionIDFromContext(ctx)
	if ctxID != "" {
		if p, ok := modImpl.pendingPromptChecks.Get(ctxID); ok && p != nil {
			return p
		}
	}
	if sessionID != "" && sessionID != ctxID {
		if p, ok := modImpl.pendingPromptChecks.Get(sessionID); ok && p != nil {
			return p
		}
	}
	return nil
}

// awaitAndBlockNonStream consumes the request's pending prompt verdict at the
// non-stream finalization boundary and renders the blocked result when it is
// sensitive. The writer session id is consulted alongside the request-context
// id, because the check context may be deliberately detached from the request
// (e.g. responsespkg.ModerationContext).
func (modImpl *moderationImpl) awaitAndBlockNonStream(ctx context.Context, sessionID string) (*rpc.CheckResult, bool) {
	verdict, ok := modImpl.awaitPendingPromptVerdict(ctx, sessionID)
	if !ok {
		return nil, false
	}
	blocked := *verdict
	modImpl.postCheck(ctx, &blocked)
	slog.WarnContext(ctx, "blocking non-stream response: async prompt moderation found sensitive content",
		slog.String("session_id", sessionID), slog.Any("reason", blocked.Reason))
	return &blocked, true
}

// peekPendingPromptVerdict reports a landed sensitive verdict without
// consuming it or waiting; per-chunk stream checks consult it non-blockingly.
func (modImpl *moderationImpl) peekPendingPromptVerdict(ctx context.Context, sessionID string) (*rpc.CheckResult, bool) {
	p := modImpl.pendingPromptCheckFor(ctx, sessionID)
	if p == nil {
		return nil, false
	}
	select {
	case <-p.done:
	default:
		return nil, false
	}
	if p.result == nil || !p.result.IsSensitive {
		return nil, false
	}
	return p.result, true
}

// awaitPendingPromptVerdict waits for an in-flight check to finish and
// consumes the tracking entry, so response finalization gates on verdicts
// that have not landed yet. The wait runs on its own budget over a
// cancellation-detached copy of the context: it must not consume the
// caller's check-context timeout, which the follow-up response-text check
// still needs. When the budget expires the response proceeds and the verdict
// only feeds later replays.
// AwaitPendingPromptCheckOutcome waits for an in-flight asynchronous prompt
// check bound to sessionID and returns (result, found, completed) so callers
// that gate delivery before forwarding can distinguish:
//   - found == false: no pending check was registered for sessionID
//   - found == true, completed == false: wait timed out before completion
//   - found == true, completed == true, result == nil: async check failed
//   - found == true, completed == true, result != nil: explicit allow/block verdict
func (modImpl *moderationImpl) AwaitPendingPromptCheckOutcome(ctx context.Context, sessionID string) (result *rpc.CheckResult, found bool, completed bool) {
	p := modImpl.pendingPromptCheckFor(ctx, sessionID)
	if p == nil {
		return nil, false, false
	}
	wait := modImpl.pendingVerdictWait
	if wait <= 0 {
		wait = asyncPromptCheckTimeout
	}
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	select {
	case <-p.done:
	case <-waitCtx.Done():
		return nil, true, false
	}
	if ctxID := types.ModerationSessionIDFromContext(ctx); ctxID != "" {
		modImpl.pendingPromptChecks.Remove(ctxID)
	}
	if sessionID != "" {
		modImpl.pendingPromptChecks.Remove(sessionID)
	}
	return p.result, true, true
}

func (modImpl *moderationImpl) awaitPendingPromptVerdict(ctx context.Context, sessionID string) (*rpc.CheckResult, bool) {
	result, found, completed := modImpl.AwaitPendingPromptCheckOutcome(ctx, sessionID)
	if !found || !completed || result == nil || !result.IsSensitive {
		return nil, false
	}
	return result, true
}

// cachedChunkVerdictFor scans the per-chunk cache synchronously. A cached
// sensitive chunk blocks the prompt outright; when every chunk is already
// cached safe it returns non-sensitive so a replay does not re-enter the
// background check. nil means at least one chunk is unjudged and the check
// must still run.
func (modImpl *moderationImpl) cachedChunkVerdictFor(ctx context.Context, content string) *rpc.CheckResult {
	if modImpl.cacheClient == nil {
		return nil
	}
	chunks := splitContentIntoChunksByWindow(content)
	if len(chunks) == 0 {
		return nil
	}
	for _, chunk := range chunks {
		result, ok := modImpl.cachedPromptChunkResult(ctx, chunk)
		if !ok {
			return nil
		}
		if result.IsSensitive {
			modImpl.postCheck(ctx, result)
			return result
		}
	}
	return &rpc.CheckResult{IsSensitive: false}
}

// checkLLMPromptSync checks a long prompt by splitting it into chunks.
// Cached chunks are skipped; the rest are packed into buffers of at most
// maxContentLength and checked with one moderation call per buffer.
func (modImpl *moderationImpl) checkLLMPromptSync(ctx context.Context, content, key string, isStream bool) (*rpc.CheckResult, error) {
	chunks := splitContentIntoChunksByWindow(content)

	// 1. Check individual chunks from cache
	unCheckedChunks := make([]string, 0)
	for _, chunk := range chunks {
		result, ok := modImpl.cachedPromptChunkResult(ctx, chunk)
		if !ok {
			unCheckedChunks = append(unCheckedChunks, chunk)
			continue
		}
		slog.Debug("moderation check cache hit for chunk", slog.String("chunk", chunk))
		modImpl.postCheck(ctx, result)
		if result.IsSensitive {
			return result, nil
		}
	}

	// 2. Check for sensitive combinations using sliding window with the remaining chunks
	var buffer strings.Builder
	var currentBufferChunks []string

	for _, chunk := range unCheckedChunks {
		separatorLen := 0
		if buffer.Len() > 0 {
			separatorLen = 1 // for "."
		}

		if buffer.Len()+separatorLen+len(chunk) > modImpl.maxContentLength && buffer.Len() > 0 {
			result, err := modImpl.checkBuffer(ctx, buffer.String(), currentBufferChunks, key, isStream)
			if err != nil {
				return nil, fmt.Errorf("failed to call moderation on buffer: %w", err)
			}
			if result.IsSensitive {
				slog.Debug("sensitive content in buffer", slog.String("reason", result.Reason), slog.String("buffer", buffer.String()))
				return result, nil
			}

			buffer.Reset()
			currentBufferChunks = []string{}
		}

		if buffer.Len() > 0 {
			buffer.WriteString(".")
		}
		buffer.WriteString(chunk)
		currentBufferChunks = append(currentBufferChunks, chunk)
	}

	// Check any remaining content in the buffer.
	if buffer.Len() > 0 {
		result, err := modImpl.checkBuffer(ctx, buffer.String(), currentBufferChunks, key, isStream)
		if err != nil {
			return nil, fmt.Errorf("failed to call moderation on remaining buffer: %w", err)
		}
		if result.IsSensitive {
			slog.Debug("sensitive content in remaining buffer", slog.String("reason", result.Reason), slog.String("buffer", buffer.String()))
			return result, nil
		}
	}

	return &rpc.CheckResult{IsSensitive: false}, nil
}

func (modImpl *moderationImpl) CheckChatStreamResponse(ctx context.Context, chunk types.ChatCompletionChunk, uuid string) (*rpc.CheckResult, error) {
	return modImpl.checkStreamResponseText(ctx, chatCompletionChunkModerationParts(chunk), uuid)
}

func (modImpl *moderationImpl) checkStreamResponseText(ctx context.Context, parts []types.ModerationPart, sessionID string) (*rpc.CheckResult, error) {
	if verdict, ok := modImpl.peekPendingPromptVerdict(ctx, sessionID); ok {
		blocked := *verdict
		modImpl.postCheck(ctx, &blocked)
		slog.WarnContext(ctx, "blocking response chunk: async prompt moderation found sensitive content",
			slog.String("session_id", sessionID), slog.Any("reason", blocked.Reason))
		return &blocked, nil
	}
	if modImpl.streamChecker == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	return modImpl.streamChecker.CheckStreamResponseText(ctx, parts, sessionID)
}

func (modImpl *moderationImpl) CheckChatNonStreamResponse(ctx context.Context, completion types.ChatCompletion) (*rpc.CheckResult, error) {
	// Await the request's asynchronous prompt verdict before any early
	// return: a completion with empty content (tool calls only, the common
	// agent shape) must still be gated, since the client may execute the
	// returned calls. The session id travels on the request context.
	if verdict, ok := modImpl.awaitPendingPromptVerdict(ctx, ""); ok {
		blocked := *verdict
		modImpl.postCheck(ctx, &blocked)
		slog.WarnContext(ctx, "blocking non-stream response: async prompt moderation found sensitive content",
			slog.Any("reason", blocked.Reason))
		return &blocked, nil
	}
	if len(completion.Choices) == 0 {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	// The writer forwards every choice to the client, so all of them must
	// pass moderation, not only the first one.
	for _, choice := range completion.Choices {
		text := chatCompletionMessageModerationText(choice.Message)
		if strings.TrimSpace(text) == "" {
			continue
		}
		result, err := modImpl.CheckText(ctx, types.TextModerationRequest{
			Content: text,
			Phase:   types.TextModerationPhaseResponse,
			Mode:    types.TextModerationModeNonStream,
		})
		if err != nil {
			return nil, err
		}
		if result.IsSensitive {
			return result, nil
		}
	}
	return &rpc.CheckResult{IsSensitive: false}, nil
}

// chatCompletionMessageModerationText extracts the moderation text of one
// non-stream chat completion message, mirroring the responses adapter: tool
// calls (and the legacy function call) are part of the audited text, so an
// empty content with tool calls is still submitted for checking.
func chatCompletionMessageModerationText(message openai.ChatCompletionMessage) string {
	var b strings.Builder
	writeTextModerationPart(&b, message.Content)
	for _, reasoning := range chatCompletionMessageReasoning(message) {
		writeTextModerationPart(&b, reasoning)
	}
	writeTextModerationPart(&b, message.Refusal)
	//nolint:staticcheck // legacy field still emitted by some upstreams and must stay audited
	writeTextModerationPart(&b, message.FunctionCall.Name)
	//nolint:staticcheck // legacy field still emitted by some upstreams and must stay audited
	writeTextModerationPart(&b, message.FunctionCall.Arguments)
	for _, call := range message.ToolCalls {
		writeTextModerationPart(&b, call.Function.Name)
		writeTextModerationPart(&b, call.Function.Arguments)
		writeTextModerationPart(&b, call.Custom.Name)
		writeTextModerationPart(&b, call.Custom.Input)
	}
	return b.String()
}

// chatCompletionMessageReasoning returns the distinct reasoning_content and
// reasoning values of a non-stream message. The SDK message type has no field
// for them, so they are read from the unknown fields it preserves; the
// response is forwarded to the client unchanged, so both must be audited.
func chatCompletionMessageReasoning(message openai.ChatCompletionMessage) []string {
	var out []string
	for _, key := range []string{"reasoning_content", "reasoning"} {
		field, ok := message.JSON.ExtraFields[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal([]byte(field.Raw()), &value); err != nil || strings.TrimSpace(value) == "" {
			continue
		}
		if len(out) == 1 && out[0] == value {
			continue
		}
		out = append(out, value)
	}
	return out
}

func (modImpl *moderationImpl) checkResponseText(ctx context.Context, content string) (*rpc.CheckResult, error) {
	if modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	if strings.TrimSpace(content) == "" {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	result, err := modImpl.modSvcClient.PassTextCheck(ctx, commontypes.ScenarioChatDetection, content)
	if err != nil {
		return nil, err
	}
	modImpl.postCheck(ctx, result)
	return result, nil
}

// chatCompletionChunkModerationParts extracts the moderation text of every
// visible field of a chat chunk, keyed so each field keeps one continuous
// moderation stream: the raw event is forwarded to the client, so content,
// both reasoning fields, refusal, and each tool call's fragments are checked
// separately, mirroring how the client reassembles them.
func chatCompletionChunkModerationParts(chunk types.ChatCompletionChunk) []ModerationPart {
	var parts []ModerationPart
	add := func(key, text string) {
		if text == "" {
			return
		}
		parts = append(parts, ModerationPart{Key: key, Text: text})
	}
	for _, choice := range chunk.Choices {
		add("content", choice.Delta.Content)
		add("reasoning_content", choice.Delta.ReasoningContent)
		if choice.Delta.Reasoning != choice.Delta.ReasoningContent {
			add("reasoning", choice.Delta.Reasoning)
		}
		add("refusal", choice.Delta.Refusal)
		for _, call := range choice.Delta.ToolCalls {
			add(fmt.Sprintf("tool_call:%d:%d:name", choice.Index, call.Index), call.Function.Name)
			add(fmt.Sprintf("tool_call:%d:%d:arguments", choice.Index, call.Index), call.Function.Arguments)
		}
	}
	return parts
}

func writeTextModerationPart(b *strings.Builder, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(text)
}

func (modImpl *moderationImpl) postCheck(ctx context.Context, result *rpc.CheckResult) {
	if result.IsSensitive {
		slog.ErrorContext(ctx, "sensitive content found", slog.Any("reason", result.Reason))
	}
}

func (modImpl *moderationImpl) CloseStreamCheck(ctx context.Context, uuid string) (*rpc.CheckResult, error) {
	if verdict, ok := modImpl.awaitPendingPromptVerdict(ctx, uuid); ok {
		blocked := *verdict
		modImpl.postCheck(ctx, &blocked)
		slog.WarnContext(ctx, "closing stream blocked by async prompt moderation verdict",
			slog.String("session_id", uuid), slog.Any("reason", blocked.Reason))
		return &blocked, nil
	}
	if modImpl.streamChecker != nil {
		return modImpl.streamChecker.CloseStreamCheck(ctx, uuid)
	}
	return &rpc.CheckResult{IsSensitive: false}, nil
}

// CheckImagePrompts checks image-generation prompts (also used by the speech
// and video handlers). These paths have no response-side consumer for an
// asynchronous verdict, so the async tier would let a first-time sensitive
// prompt pass unchecked; the full check therefore runs synchronously
// regardless of how many moderation calls it is worth.
func (modImpl *moderationImpl) CheckImagePrompts(ctx context.Context, prompt string, uuid string) (*rpc.CheckResult, error) {
	if modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	content := strings.ReplaceAll(prompt, `\n`, "\n")
	content = strings.ReplaceAll(content, `\n`, "")
	if len(content) < modImpl.maxContentLength {
		return modImpl.checkSingleChunk(ctx, content, uuid, false)
	}
	return modImpl.checkLLMPromptSync(ctx, content, uuid, false)
}

func (modImpl *moderationImpl) CheckImage(ctx context.Context, completion types.ImageGenerationResponse) (*rpc.CheckResult, error) {
	if modImpl.modSvcClient == nil {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	if len(completion.Data) == 0 {
		return &rpc.CheckResult{IsSensitive: false}, nil
	}
	for _, item := range completion.Data {
		if item.URL == "" && item.B64JSON == "" {
			continue
		}
		if item.URL != "" {
			slog.Debug("check image url", slog.String("url", item.URL))
		} else if item.B64JSON != "" {
			slog.Debug("check image b64json", slog.String("b64json", item.B64JSON))
		}
	}
	return &rpc.CheckResult{IsSensitive: false}, nil
}
