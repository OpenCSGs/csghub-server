package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	// wsReadLimit caps a single WebSocket message.  Audio chunks arrive as
	// base64-encoded PCM inside JSON text frames; DashScope accepts up to
	// 15 MB per input_audio_buffer.append event, so the gateway must not
	// reject a legal chunk before it reaches the upstream.  16 MB covers that
	// limit with room for the JSON envelope.
	wsReadLimit = 16 * 1024 * 1024
	// wsWriteTimeout bounds every write (data frames and pings): a peer
	// that stops reading must not hold a pump goroutine — and with it the
	// whole session teardown — forever.
	wsWriteTimeout = 10 * time.Second
	// dialTimeout bounds the upstream WebSocket handshake.
	dialTimeout = 10 * time.Second
	// settlementTimeout bounds each incremental TPM commit.
	settlementTimeout = 5 * time.Second
	wsCloseTimeout    = time.Second

	headerOpenAIBeta        = "OpenAI-Beta"
	betaRealtimeHeaderValue = "realtime=v1"
)

// Ping intervals keep long-lived sessions alive through intermediaries that
// drop idle WebSocket connections; the upstream interval is more aggressive
// because realtime providers close idle server connections.  Variables (not
// constants) only so tests can shorten them.
var (
	upstreamPingInterval = 10 * time.Second
	clientPingInterval   = 30 * time.Second
)

// sessionBilling captures the values needed for metering before the request's
// Gin context is recycled.
type sessionBilling struct {
	usageRecorder      UsageRecorder
	checkBalance       BalanceCheck
	rateLimitCommitter SessionUsageCommitter
	nsUUID             string
	model              *types.Model
	targetModelName    string
	requestModel       string
	tokenID            int64
}

// runSession upgrades the client connection, dials the upstream, and pumps
// events between the two until either side disconnects.  A transcription
// session additionally meters appended audio and normalizes the upstream
// transcript events for the client.
func (h *Handler) runSession(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	if !h.admitSession() {
		writeError(c, http.StatusServiceUnavailable, types.ErrCodeInternal, "realtime service is shutting down")
		return nil
	}
	defer h.active.Done()

	intent := requestIntent(c)
	var (
		dialect transcriptionDialect
		relay   *transcriptionRelay
	)
	if intent == IntentTranscription {
		dialect = resolveTranscriptionDialect(p.ModelTarget)
		relay = newTranscriptionRelay(dialect, upstreamModelName(p))
	}

	billing := h.sessionBilling(c, meta, p.ModelTarget)

	clientConn, err := h.upgradeClient(c)
	if err != nil {
		// Upgrader.Upgrade already wrote the HTTP error response.
		return err
	}
	defer clientConn.Close()

	upstreamConn, err := h.connectUpstream(c, p, meta.Model, clientConn, intent, dialect)
	if err != nil || upstreamConn == nil {
		return err
	}
	defer upstreamConn.Close()

	session := newSession(clientConn, upstreamConn, billing)
	session.relay = relay
	// DashScope realtime upstreams report a running session total on every
	// response.done; other vendors report per-response amounts.
	session.usageCumulative = dashScopeRealtimeUsage(p.ModelTarget)
	end := session.pump(h.shutdownCtx)

	// Upstream faults that happen AFTER a successful upgrade are only
	// observable through the session outcome: classify attributable
	// upstream failures on the request metrics so they do not count as
	// successes.  A normal close (either side) keeps the success semantics.
	switch {
	case end.balanceErr != nil:
		failure := balanceFailureFor(end.balanceErr)
		recordSessionError(c, failure.code, failure.message)
		httpbase.SetUpgradedHTTPStatus(c, http.StatusPaymentRequired)
	case end.conn == nil:
		// The gateway shut the session down; it is not a successful session.
		if h.shutdownCtx.Err() != nil {
			httpbase.SetUpgradedHTTPStatus(c, http.StatusServiceUnavailable)
		}
	case end.conn == session.upstream && !isNormalClose(end.err):
		recordSessionError(c, "upstream_session_error", "realtime upstream closed abnormally")
		httpbase.SetUpgradedHTTPStatus(c, http.StatusBadGateway)
	}

	session.finalize(h, c)
	return nil
}

func (h *Handler) sessionBilling(c *gin.Context, meta *types.RequestMetadata, mt *types.ModelTarget) sessionBilling {
	billing := sessionBilling{
		usageRecorder:      h.UsageRecorder,
		rateLimitCommitter: h.RateLimitCommitter,
		nsUUID:             meta.TenantID,
		requestModel:       types.RequestModelFromContext(c.Request.Context()),
		tokenID:            httpbase.GetCurrentTokenID(c),
	}
	if mt != nil {
		billing.model = mt.Model
		billing.targetModelName = mt.ModelName
		if mt.Model != nil && !mt.Model.SkipBalance() {
			billing.checkBalance = h.CheckBalance
		}
	}
	return billing
}

// connectUpstream reports failure on the client WebSocket, which has already upgraded.
func (h *Handler) connectUpstream(c *gin.Context, p *types.RequestPlan, requestedModel string, clientConn *websocket.Conn, intent string, dialect transcriptionDialect) (*websocket.Conn, error) {
	dialOpts := dialOptions{}
	if intent == IntentTranscription {
		dialOpts.dropModelQuery = dialect.dropModelQuery
		if dialect.sendIntent {
			dialOpts.intent = IntentTranscription
		}
	}
	dialURL, err := upstreamDialURL(p, dialOpts)
	if err != nil {
		httpbase.SetUpgradedHTTPStatus(c, http.StatusBadRequest)
		// The orchestrator logs the returned error too. Keep URL fragments
		// out of the error message and log a sanitized location separately.
		slog.ErrorContext(c.Request.Context(), "realtime upstream URL invalid",
			slog.String("model", requestedModel),
			slog.String("upstream", sanitizedURL(rawUpstreamURL(p))),
			slog.Any("error", err))
		recordSessionError(c, "upstream_config_error", "invalid realtime upstream configuration")
		writeWSError(clientConn, "invalid_request_error", "invalid upstream configuration")
		return nil, err
	}

	dialHeaders := http.Header{}
	if beta := realtimeBetaHeader(intent, dialect, c.GetHeader(headerOpenAIBeta)); beta != "" {
		dialHeaders.Set(headerOpenAIBeta, beta)
	}
	upstreamConn, err := h.dialUpstream(h.shutdownCtx, dialURL, p.ModelTarget, dialHeaders)
	if err != nil {
		if h.shutdownCtx.Err() != nil {
			httpbase.SetUpgradedHTTPStatus(c, http.StatusServiceUnavailable)
			(&wsConn{conn: clientConn}).writeClose(websocket.CloseGoingAway, "gateway shutting down")
			return nil, nil
		}
		httpbase.SetUpgradedHTTPStatus(c, http.StatusBadGateway)
		slog.ErrorContext(c.Request.Context(), "realtime upstream dial failed",
			slog.String("model", requestedModel),
			slog.String("upstream", sanitizedURL(dialURL)),
			slog.Any("error", err))
		// The upgrade has already happened, so the HTTP status cannot
		// report the failure any more: classify it on the request metrics
		// instead and tell the client with a fixed-text error event.
		recordSessionError(c, "upstream_connect_error", "realtime upstream dial failed")
		writeWSError(clientConn, "api_error", "failed to connect to the model upstream")
		return nil, err
	}
	return upstreamConn, nil
}

// rawUpstreamURL returns the configured upstream URL for logging (before any
// scheme normalization).
func rawUpstreamURL(p *types.RequestPlan) string {
	if p.BackendURL != "" {
		return p.BackendURL
	}
	if p.ModelTarget != nil {
		return p.ModelTarget.Target
	}
	return ""
}

// sanitizedURL strips everything that could carry secrets (userinfo, query
// parameters — signed URLs included — and fragments) so logs never echo
// credentials or configuration details.
func sanitizedURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "<unparseable>"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// upgradeClient performs the WebSocket upgrade on the client connection.
// Authentication, quota, and metrics middleware have already run at this
// point; the metrics middleware only buffers non-2xx response bodies, so
// hijacking the connection is safe.
func (h *Handler) upgradeClient(c *gin.Context) (*websocket.Conn, error) {
	upgrader := websocket.Upgrader{
		HandshakeTimeout: dialTimeout,
		// Clients authenticate with the API key during the HTTP upgrade, so
		// the Origin check cannot rely on cookies; accept all origins like
		// the CORS middleware of this service does.  The read limit is set
		// per connection below (older gorilla versions have no Upgrader
		// field for it).
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(wsReadLimit)
	// The hijacked connection's HTTP status is 101 on the wire, but gin's
	// writer keeps the default 200.  Record the successful upgrade so the
	// logging and metrics middlewares do not turn the normal end-of-session
	// client close into a 499 client-abort status.
	httpbase.SetUpgradedHTTPStatus(c, http.StatusOK)
	return conn, nil
}

// dialUpstream opens the upstream WebSocket with the SELECTED upstream's auth
// configuration.  Client headers are deliberately NOT forwarded: the client's
// Authorization header carries the CSGHub API key, which must never reach the
// upstream.  The model-level AuthHead is also NOT used: it can hold a stale
// value from an earlier upstream configuration, and sending old credentials
// to the wrong upstream would leak them — an empty upstream auth config
// means no upstream auth, exactly as configured.
func (h *Handler) dialUpstream(ctx context.Context, dialURL string, mt *types.ModelTarget, protocolHeaders http.Header) (*websocket.Conn, error) {
	header := http.Header{}
	for name, values := range protocolHeaders {
		for _, value := range values {
			header.Add(name, value)
		}
	}
	if mt != nil && mt.Upstream.AuthHeader != "" {
		if err := types.ApplyRequestAuthHeaders(header, mt.Upstream.AuthHeader); err != nil {
			return nil, err
		}
	}
	dialer := h.Dialer
	if dialer == nil {
		dialer = defaultDialer{}
	}
	//nolint:bodyclose // upstreamHandshakeError reads and closes resp.Body.
	conn, resp, err := dialer.DialContext(ctx, dialURL, header)
	if err != nil {
		return nil, upstreamHandshakeError(err, resp)
	}
	conn.SetReadLimit(wsReadLimit)
	return conn, nil
}

// upstreamHandshakeError keeps the upstream's rejection reason when the
// WebSocket handshake fails.  Only the HTTP status and the vendor's structured
// error code are retained: the response body may contain private request
// diagnostics, so it is never copied into the returned (and logged) error.
func upstreamHandshakeError(dialErr error, resp *http.Response) error {
	if resp == nil {
		return dialErr
	}
	code := handshakeErrorCode(resp.Body)
	if code == "" {
		return fmt.Errorf("upstream websocket handshake failed (status %d): %w", resp.StatusCode, dialErr)
	}
	return fmt.Errorf("upstream websocket handshake failed (status %d, code %s): %w", resp.StatusCode, code, dialErr)
}

// handshakeErrorCode extracts a vendor error code from a JSON rejection body.
// It only reads the structured code; free-form messages are discarded.
func handshakeErrorCode(body io.ReadCloser) string {
	if body == nil {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(body, 4096))
	_ = body.Close()
	if err != nil {
		return ""
	}
	var payload struct {
		Code  string `json:"code"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	if payload.Error != nil && payload.Error.Code != "" {
		return payload.Error.Code
	}
	return payload.Code
}

// defaultDialer adapts websocket.Dialer to the UpstreamDialer interface.
type defaultDialer struct{}

func (defaultDialer) DialContext(ctx context.Context, url string, header http.Header) (*websocket.Conn, *http.Response, error) {
	dialer := &websocket.Dialer{HandshakeTimeout: dialTimeout}
	return dialer.DialContext(ctx, url, header)
}

// dialOptions carries the per-session query adjustments for the upstream dial.
type dialOptions struct {
	// intent is appended as ?intent= when non-empty.
	intent string
	// dropModelQuery removes ?model= from the upstream URL; the model is
	// injected into session.update instead.
	dropModelQuery bool
}

// upstreamModelName returns the model name the upstream expects.
func upstreamModelName(p *types.RequestPlan) string {
	if p == nil || p.ModelTarget == nil {
		return ""
	}
	if name := p.ModelTarget.ModelName; name != "" {
		return name
	}
	if p.ModelTarget.Model != nil {
		return p.ModelTarget.Model.ID
	}
	return ""
}

// realtimeBetaHeader decides whether the upstream handshake carries the
// OpenAI Realtime Beta selector.  GA transcription sessions must not send it:
// the Beta API is retired and GA clients omit the header.  A transcription
// client that explicitly sent the Beta header keeps it (beta compatibility),
// and DashScope's documented examples still include it.  Speech-to-speech
// sessions keep the merged 1719 behavior (no header).
func realtimeBetaHeader(intent string, dialect transcriptionDialect, clientValue string) string {
	if intent != IntentTranscription {
		return ""
	}
	if dialect.name == dashScopeTranscriptionDialect.name {
		return betaRealtimeHeaderValue
	}
	return strings.TrimSpace(clientValue)
}

// upstreamDialURL builds the upstream WebSocket URL from the plan's backend
// URL: it normalizes the scheme (http→ws, https→wss) and appends the upstream
// model name as the ?model= query parameter, which both OpenAI and DashScope
// realtime endpoints require (except for OpenAI transcription sessions, which
// select the model in session.update instead).
func upstreamDialURL(p *types.RequestPlan, opts dialOptions) (string, error) {
	raw := p.BackendURL
	if raw == "" && p.ModelTarget != nil {
		raw = p.ModelTarget.Target
	}
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("upstream realtime URL is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "wss://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		// Even the inner parse error can contain fragments of the URL.
		return "", errors.New("invalid upstream configuration")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported upstream URL scheme: %s", parsed.Scheme)
	}
	q := parsed.Query()
	if opts.dropModelQuery {
		q.Del("model")
	} else if modelName := upstreamModelName(p); modelName != "" {
		q.Set("model", modelName)
	}
	if opts.intent != "" {
		q.Set("intent", opts.intent)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

// sessionEnd describes why a session ended first.
type sessionEnd struct {
	conn       *wsConn // nil on gateway-initiated teardown
	err        error
	peer       *wsConn // relay destination when the failure occurred during a read
	balanceErr error
}

// session owns one proxied realtime session: a client connection, an
// upstream connection, and the usage accumulated from response.done events.
type session struct {
	client         *wsConn
	upstream       *wsConn
	mu             sync.Mutex
	usage          realtimeUsage // session totals (metrics + final usage record)
	pending        realtimeUsage // tokens not yet TPM-committed
	committed      realtimeUsage // tokens whose TPM commit call has completed
	settleCh       chan struct{}
	outputActivity chan struct{}
	writingOutput  atomic.Bool
	billing        sessionBilling
	// relay is non-nil for transcription sessions; it meters appended audio
	// and normalizes the upstream transcript events for the client.
	relay *transcriptionRelay
	// usageCumulative marks upstreams whose response.done usage is a running
	// session total (DashScope) instead of a per-response amount (OpenAI).
	// Cumulative sessions keep the latest snapshot and commit only the growth
	// to the TPM window, so multi-round sessions are not double counted.
	usageCumulative bool
	// ping intervals are fields so tests can shorten them.
	upstreamPing time.Duration
	clientPing   time.Duration
}

func newSession(client, upstream *websocket.Conn, billing sessionBilling) *session {
	return &session{
		client:         &wsConn{conn: client},
		upstream:       &wsConn{conn: upstream},
		billing:        billing,
		settleCh:       make(chan struct{}, 1),
		outputActivity: make(chan struct{}, 1),
		upstreamPing:   upstreamPingInterval,
		clientPing:     clientPingInterval,
	}
}

// pump stops both connections on the first read, write, or shutdown event.
// Settlement outlives the pumps so a response.done already read from the
// upstream can still reach the TPM window.
func (s *session) pump(shutdown context.Context) sessionEnd {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var pumps, settlement sync.WaitGroup
	var once sync.Once
	var end sessionEnd
	terminate := func(result sessionEnd) {
		once.Do(func() {
			end = result
			cancel()
			switch {
			case result.balanceErr != nil:
				failure := balanceFailureFor(result.balanceErr)
				s.client.writeClose(failure.closeCode, failure.code)
				s.upstream.writeClose(websocket.CloseNormalClosure, "")
			case result.conn == nil:
				s.client.writeClose(websocket.CloseGoingAway, "gateway shutting down")
				s.upstream.writeClose(websocket.CloseGoingAway, "gateway shutting down")
			case result.peer != nil:
				result.relayClose()
			}
			s.client.close()
			s.upstream.close()
		})
	}

	stopSettlement := make(chan struct{})
	settlement.Go(func() { s.settleLoop(stopSettlement) })
	pumps.Go(func() { terminate(s.forward(ctx, s.client, s.upstream)) })
	pumps.Go(func() { terminate(s.forward(ctx, s.upstream, s.client)) })
	pumps.Go(func() { s.keepAlive(ctx, s.upstream, s.upstreamPing, terminate) })
	pumps.Go(func() { s.keepAlive(ctx, s.client, s.clientPing, terminate) })
	pumps.Go(func() {
		select {
		case <-shutdown.Done():
			terminate(sessionEnd{})
		case <-ctx.Done():
		}
	})

	pumps.Wait()
	close(stopSettlement)
	settlement.Wait()
	return end
}

// forward relays messages unchanged and captures upstream usage before writing.
func (s *session) forward(ctx context.Context, src, dst *wsConn) sessionEnd {
	// Acknowledge the close under the same teardown path as the relay. An
	// automatic reply here would make a concurrent data write fail with
	// ErrCloseSent and let that pump tear down the connection first.
	src.conn.SetCloseHandler(func(int, string) error { return nil })
	for {
		msgType, data, err := src.readMessage()
		if err != nil {
			return sessionEnd{conn: src, err: err, peer: dst}
		}
		if src == s.client {
			if err := s.billing.verifyBalance(ctx); err != nil {
				s.drainOutput(ctx)
				return sessionEnd{balanceErr: err}
			}
			if s.relay != nil && msgType == websocket.TextMessage {
				data = s.relay.observeClient(data)
			}
		}
		write := dst.writeMessage
		if src == s.upstream {
			write = s.writeOutput
		}
		if err := write(msgType, data); err != nil {
			return sessionEnd{conn: dst, err: err}
		}
	}
}

func (s *session) writeOutput(msgType int, data []byte) error {
	s.writingOutput.Store(true)
	defer s.writingOutput.Store(false)
	if msgType == websocket.TextMessage {
		if s.relay != nil {
			rewritten, shouldForward := s.relay.observeUpstream(data)
			if !shouldForward {
				return nil
			}
			data = rewritten
			if delta, ok := s.relay.takeUsageDelta(); ok {
				s.addUsage(delta)
			}
		} else {
			s.captureUsage(data)
		}
	}
	if err := s.client.writeMessage(msgType, data); err != nil {
		return err
	}
	select {
	case s.outputActivity <- struct{}{}:
	default:
	}
	return nil
}

func (e sessionEnd) relayClose() {
	var closeErr *websocket.CloseError
	if !errors.As(e.err, &closeErr) ||
		closeErr.Code == websocket.CloseAbnormalClosure || closeErr.Code == websocket.CloseTLSHandshake {
		return
	}
	e.peer.writeClose(closeErr.Code, closeErr.Text)
	e.conn.writeClose(closeErr.Code, "")
}

// keepAlive attributes a ping write failure to the connection that failed.
func (s *session) keepAlive(ctx context.Context, conn *wsConn, interval time.Duration, terminate func(sessionEnd)) {
	if err := s.pingLoop(ctx, conn, interval); err != nil {
		terminate(sessionEnd{conn: conn, err: err})
	}
}

// pingLoop sends WebSocket pings at the given interval until ctx is done.
// A write failure is returned so the caller can terminate the session.
func (s *session) pingLoop(ctx context.Context, conn *wsConn, interval time.Duration) error {
	if interval <= 0 {
		return nil
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := conn.ping(); err != nil {
				return err
			}
		}
	}
}

// settleLoop is the session's bounded settlement worker: captureUsage only
// accumulates a pending increment and signals; this single goroutine commits
// it to the TPM window, so a slow commit path cannot spawn unbounded
// goroutines.  It stops ONLY when stop is closed — after every usage producer
// (data pump) has exited — and performs the final drain then.  Commit
// contexts derive from Background, never from the session context: a teardown
// must not cancel an in-flight commit after its pending increment was taken.
func (s *session) settleLoop(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			// Producers have stopped; pending is final.
			drainCtx, cancel := context.WithTimeout(context.Background(), settlementTimeout)
			s.flushPending(drainCtx)
			cancel()
			return
		case <-s.settleCh:
			commitCtx, cancel := context.WithTimeout(context.Background(), settlementTimeout)
			s.flushPending(commitCtx)
			cancel()
		}
	}
}

// flushPending commits the accumulated-but-uncommitted token increment to
// the per-user TPM window (no request count, no metering event).  The
// increment is moved to `committed` once the commit call returns: the
// limiter's commit is fail-soft (it logs Redis failures and returns), so a
// returned call is the strongest completion signal available.  Pending and
// committed are tracked separately so tests can verify nothing is left
// unaccounted for.
func (s *session) flushPending(ctx context.Context) {
	s.mu.Lock()
	delta := s.pending
	s.pending = realtimeUsage{}
	s.mu.Unlock()
	if delta.InputTokens == 0 && delta.OutputTokens == 0 {
		return
	}
	committer := s.billing.rateLimitCommitter
	if committer == nil {
		return
	}
	committer.CommitUsage(ctx, s.billing.nsUUID, s.billing.model, usageOf(delta))
	s.mu.Lock()
	s.committed.InputTokens += delta.InputTokens
	s.committed.OutputTokens += delta.OutputTokens
	s.committed.CachedTokens += delta.CachedTokens
	s.mu.Unlock()
}

// usageOf converts an accumulated delta to the shared usage type.
func usageOf(delta realtimeUsage) *token.Usage {
	return &token.Usage{
		PromptTokens:       delta.InputTokens,
		CompletionTokens:   delta.OutputTokens,
		TotalTokens:        delta.InputTokens + delta.OutputTokens,
		CachedPromptTokens: delta.CachedTokens,
	}
}

// addUsage folds a transcript-usage increment into the session totals and the
// incremental TPM window.  It mirrors captureUsage for transcription sessions,
// whose usage arrives on transcription completed events instead of
// response.done.
func (s *session) addUsage(delta realtimeUsage) {
	if delta.InputTokens == 0 && delta.OutputTokens == 0 && delta.CachedTokens == 0 {
		return
	}
	s.mu.Lock()
	s.usage.InputTokens += delta.InputTokens
	s.usage.OutputTokens += delta.OutputTokens
	s.usage.CachedTokens += delta.CachedTokens
	s.pending.InputTokens += delta.InputTokens
	s.pending.OutputTokens += delta.OutputTokens
	s.pending.CachedTokens += delta.CachedTokens
	s.mu.Unlock()
	select {
	case s.settleCh <- struct{}{}:
	default:
	}
}

// finalize records session metrics and starts the single request-count-bearing
// metering publish. The handler tracks the publish through gateway shutdown.
func (s *session) finalize(h *Handler, c *gin.Context) {
	if s.relay != nil {
		s.finalizeTranscription(h, c)
		return
	}
	u := s.usageSnapshot()
	if h.MetricsRecorder != nil {
		h.MetricsRecorder.RecordTokenUsage(c, u.InputTokens, u.OutputTokens, u.CachedTokens)
	}

	recorder := s.billing.usageRecorder
	if recorder == nil || s.billing.model == nil {
		return
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 {
		// No usable upstream usage was observed: skip
		// metering instead of publishing a zero-value event.
		return
	}
	nsUUID := s.billing.nsUUID
	model := s.billing.model
	targetModelName := s.billing.targetModelName
	tokenID := s.billing.tokenID
	usage := usageOf(u)

	// Fire-and-forget, like every other protocol's async post-processing:
	// the WebSocket session is over, so the metering pipeline's latency must
	// not be counted into the request's duration (the metrics middleware
	// snapshots when the handler returns) nor keep the active-request gauge
	// up.  The TPM increments were already committed during the session;
	// this is the one request-count-bearing usage record.
	// The handler is still counted in active, so shutdown cannot finish
	// between the handler registration and the publish registration.
	h.active.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ctx = types.WithRequestModel(ctx, s.billing.requestModel)
		if err := recorder.RecordUsage(ctx, nsUUID, model, targetModelName, usage, tokenID); err != nil {
			slog.ErrorContext(ctx, "failed to record realtime token usage", slog.Any("error", err))
		}
	})
}

// finalizeTranscription records audio usage for a transcription session.
// Realtime ASR upstreams bill by audio duration; OpenAI-style upstreams may
// additionally report token usage on completed events, which takes precedence
// when present.  Sessions with neither audio nor a transcript are left
// unmetered.
func (s *session) finalizeTranscription(h *Handler, c *gin.Context) {
	snapshot := s.relay.snapshot()
	if h.MetricsRecorder != nil && (snapshot.InputTokens > 0 || snapshot.OutputTokens > 0) {
		h.MetricsRecorder.RecordTokenUsage(c, snapshot.InputTokens, snapshot.OutputTokens, snapshot.CachedTokens)
	}

	recorder := s.billing.usageRecorder
	if recorder == nil || s.billing.model == nil {
		return
	}
	if snapshot.DurationSeconds <= 0 && snapshot.Transcript == "" &&
		snapshot.InputTokens == 0 && snapshot.OutputTokens == 0 {
		// Nothing was appended and nothing was transcribed.
		return
	}
	nsUUID := s.billing.nsUUID
	model := s.billing.model
	targetModelName := s.billing.targetModelName
	tokenID := s.billing.tokenID
	usage := transcriptionUsage(snapshot)

	h.active.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ctx = types.WithRequestModel(ctx, s.billing.requestModel)
		if err := recorder.RecordUsage(ctx, nsUUID, model, targetModelName, usage, tokenID); err != nil {
			slog.ErrorContext(ctx, "failed to record realtime transcription usage", slog.Any("error", err))
		}
	})
}

// transcriptionUsage builds the metering record for one transcription session.
// Upstream-reported token usage wins.  Otherwise the transcript is counted by
// rune, the same fallback the batch /v1/audio/transcriptions path uses when
// tokenizer access fails; realtime ASR is billed by audio duration and
// completion count, so no tokenizer RPC is spent on the session teardown path.
func transcriptionUsage(snapshot transcriptionSnapshot) *token.Usage {
	completionTokens := snapshot.OutputTokens
	totalTokens := snapshot.InputTokens + snapshot.OutputTokens
	if snapshot.InputTokens == 0 && snapshot.OutputTokens == 0 {
		completionTokens = int64(utf8.RuneCountInString(snapshot.Transcript))
		totalTokens = completionTokens
	}
	return &token.Usage{
		PromptTokens:       snapshot.InputTokens,
		CompletionTokens:   completionTokens,
		TotalTokens:        totalTokens,
		CachedPromptTokens: snapshot.CachedTokens,
		DataType:           string(commontypes.DataTypeAudio),
		Duration:           snapshot.DurationSeconds,
		CompletionRC:       1,
		CompletionDesc:     snapshot.Transcript,
	}
}

func (s *session) usageSnapshot() realtimeUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage
}

// captureUsage parses response.done events for token usage, accumulates the
// session totals, and signals the settlement worker to feed THIS response's
// increment into the per-user TPM window while the session runs.  The
// increment is coalesced if a previous one is still being committed, so the
// cost per response is bounded.  Both OpenAI and DashScope realtime upstreams
// report usage on response.done; events without a usage block are ignored.
// DashScope reports a running session total, so only its growth is committed
// to the TPM window and the latest snapshot becomes the session total.
func (s *session) captureUsage(data []byte) {
	var event responseDoneEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return
	}
	if event.Type != "response.done" || event.Response == nil || event.Response.Usage == nil {
		return
	}
	u := event.Response.Usage
	snapshot := realtimeUsage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		CachedTokens: u.CachedTokens(),
	}
	if snapshot.InputTokens < 0 || snapshot.OutputTokens < 0 || snapshot.CachedTokens < 0 || snapshot.CachedTokens > snapshot.InputTokens {
		return
	}
	if snapshot.InputTokens == 0 && snapshot.OutputTokens == 0 {
		return
	}

	var delta realtimeUsage
	s.mu.Lock()
	if s.usageCumulative {
		// The snapshot covers the whole session; only its growth since the
		// previous response is new usage. A smaller snapshot (provider reset)
		// adds nothing and never lowers the recorded total.
		delta = realtimeUsage{
			InputTokens:  max(snapshot.InputTokens-s.usage.InputTokens, 0),
			OutputTokens: max(snapshot.OutputTokens-s.usage.OutputTokens, 0),
			CachedTokens: max(snapshot.CachedTokens-s.usage.CachedTokens, 0),
		}
		s.usage.InputTokens = max(s.usage.InputTokens, snapshot.InputTokens)
		s.usage.OutputTokens = max(s.usage.OutputTokens, snapshot.OutputTokens)
		s.usage.CachedTokens = max(s.usage.CachedTokens, snapshot.CachedTokens)
	} else {
		delta = snapshot
		s.usage.InputTokens += snapshot.InputTokens
		s.usage.OutputTokens += snapshot.OutputTokens
		s.usage.CachedTokens += snapshot.CachedTokens
	}
	if delta.InputTokens == 0 && delta.OutputTokens == 0 && delta.CachedTokens == 0 {
		s.mu.Unlock()
		return
	}
	s.pending.InputTokens += delta.InputTokens
	s.pending.OutputTokens += delta.OutputTokens
	s.pending.CachedTokens += delta.CachedTokens
	s.mu.Unlock()

	// Non-blocking signal: an already-pending settlement covers the tokens
	// accumulated since (they are committed on the next flush).
	select {
	case s.settleCh <- struct{}{}:
	default:
	}
}

// realtimeUsage accumulates token usage across one realtime session (and,
// for pending, the increment not yet committed to the TPM window).
type realtimeUsage struct {
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
}

// responseDoneEvent models the usage-bearing part of a response.done event.
type responseDoneEvent struct {
	Type     string `json:"type"`
	Response *struct {
		Usage *responseDoneUsage `json:"usage"`
	} `json:"response"`
}

// responseDoneUsage accepts both OpenAI's detail naming
// (input_token_details) and the chat-completions-style naming
// (prompt_tokens_details) that some providers use.
type responseDoneUsage struct {
	InputTokens        int64         `json:"input_tokens"`
	OutputTokens       int64         `json:"output_tokens"`
	TotalTokens        int64         `json:"total_tokens"`
	InputTokenDetails  *tokenDetails `json:"input_token_details"`
	PromptTokenDetails *tokenDetails `json:"prompt_tokens_details"`
}

func (u *responseDoneUsage) CachedTokens() int64 {
	if u.InputTokenDetails != nil {
		return u.InputTokenDetails.CachedTokens
	}
	if u.PromptTokenDetails != nil {
		return u.PromptTokenDetails.CachedTokens
	}
	return 0
}

type tokenDetails struct {
	CachedTokens int64 `json:"cached_tokens"`
	AudioTokens  int64 `json:"audio_tokens"`
	TextTokens   int64 `json:"text_tokens"`
}

// wsConn serializes writes on one WebSocket connection: gorilla/websocket
// allows at most one concurrent writer, and data pumps and ping loops write
// concurrently.  Every write is bounded by wsWriteTimeout, and close does
// NOT take the write lock — gorilla's Conn.Close is safe to call
// concurrently with writers, and closing the underlying connection is what
// unblocks a writer stuck on a peer that stopped reading.  Taking the lock
// in close would deadlock teardown behind exactly that stuck write.
type wsConn struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (w *wsConn) readMessage() (int, []byte, error) {
	return w.conn.ReadMessage()
}

// close tears down the underlying connection without serializing behind
// pending writes (see the type comment).
func (w *wsConn) close() {
	_ = w.conn.Close()
}

func (w *wsConn) writeClose(code int, reason string) {
	// WriteControl has its own deadline and can run concurrently with a
	// data write. Waiting on w.mu could stall teardown behind that write.
	_ = w.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason),
		time.Now().Add(wsCloseTimeout))
}

func (w *wsConn) writeMessage(messageType int, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return w.conn.WriteMessage(messageType, data)
}

func (w *wsConn) ping() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return w.conn.WriteMessage(websocket.PingMessage, nil)
}

// isNormalClose reports whether a WebSocket error is an expected session end
// that should keep success metrics. A lost upstream transport is abnormal.
func isNormalClose(err error) bool {
	return websocket.IsCloseError(err,
		websocket.CloseNormalClosure,
		websocket.CloseGoingAway,
		websocket.CloseNoStatusReceived)
}
