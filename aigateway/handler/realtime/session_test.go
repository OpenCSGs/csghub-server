package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

// --- Test doubles ---

// fakePlanner implements plan.Planner with a fixed model target.
type fakePlanner struct {
	target    *types.ModelTarget
	planErr   error
	errorCode types.PlanErrorCategory
}

func (f *fakePlanner) Plan(c *gin.Context, meta *types.RequestMetadata) (*types.RequestPlan, error) {
	c.Request = c.Request.WithContext(types.WithRequestModel(c.Request.Context(), meta.Model))
	if f.planErr != nil {
		return &types.RequestPlan{ErrorCode: f.errorCode}, f.planErr
	}
	return &types.RequestPlan{
		ModelTarget: f.target,
		BackendURL:  f.target.Target,
	}, nil
}

// fakeUsageRecorder captures the SESSION-TOTAL RecordUsage calls (the
// request-count-bearing path: exactly one per session).
type fakeUsageRecorder struct {
	mu    sync.Mutex
	calls []usageCall
	ch    chan usageCall
}

type usageCall struct {
	NSUUID          string
	TargetModelName string
	RequestModel    string
	TokenID         int64
	Usage           *token.Usage
}

func newFakeUsageRecorder() *fakeUsageRecorder {
	return &fakeUsageRecorder{ch: make(chan usageCall, 16)}
}

func (f *fakeUsageRecorder) RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	call := usageCall{
		NSUUID: nsUUID, TargetModelName: targetModelName,
		RequestModel: types.RequestModelFromContext(ctx), TokenID: tokenID, Usage: usage,
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	f.ch <- call
	return nil
}

func (f *fakeUsageRecorder) waitCall(t *testing.T) usageCall {
	t.Helper()
	select {
	case call := <-f.ch:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RecordUsage call")
		return usageCall{}
	}
}

func (f *fakeUsageRecorder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeRateLimitCommitter captures incremental TPM-only commits.
type fakeRateLimitCommitter struct {
	mu    sync.Mutex
	calls []*token.Usage
}

func (f *fakeRateLimitCommitter) CommitUsage(ctx context.Context, nsUUID string, model *types.Model, usage *token.Usage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, usage)
}

func (f *fakeRateLimitCommitter) totals() (prompt, completion int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.calls {
		prompt += u.PromptTokens
		completion += u.CompletionTokens
	}
	return prompt, completion
}

// fakeMetricsRecorder captures RecordTokenUsage calls.
type fakeMetricsRecorder struct {
	mu    sync.Mutex
	calls [][3]int64
}

func (f *fakeMetricsRecorder) RecordTokenUsage(c *gin.Context, inputTokens, outputTokens, cachedPromptTokens int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [3]int64{inputTokens, outputTokens, cachedPromptTokens})
}

// upstreamScript drives the fake upstream side of a realtime session.
type upstreamScript struct {
	mu       sync.Mutex
	received []receivedMessage
	headers  http.Header
	conn     *websocket.Conn
}

type receivedMessage struct {
	msgType int
	data    []byte
}

// handle upgrades the request and runs the script: it records every client
// message; for each input_audio_buffer.append it replies with a response.done
// event carrying usage; for session.update it replies with session.updated;
// binary frames are echoed back verbatim.
func (s *upstreamScript) handle(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	s.mu.Lock()
	s.headers = r.Header.Clone()
	s.conn = conn
	s.mu.Unlock()
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.received = append(s.received, receivedMessage{msgType: msgType, data: data})
		s.mu.Unlock()

		switch msgType {
		case websocket.BinaryMessage:
			_ = conn.WriteMessage(websocket.BinaryMessage, data)
			continue
		case websocket.TextMessage:
		default:
			continue
		}
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &event) != nil {
			continue
		}
		switch event.Type {
		case "input_audio_buffer.append":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5,"input_token_details":{"cached_tokens":2,"audio_tokens":8}}}}`))
		case "session.update":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.updated"}`))
		}
	}
}

func (s *upstreamScript) getHeaders() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers
}

func (s *upstreamScript) getReceived() []receivedMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]receivedMessage, len(s.received))
	copy(out, s.received)
	return out
}

// newTestGateway builds a gin server dispatching GET /v1/realtime through
// the Orchestrator with the given planner and handler deps, mirroring the
// production route (without auth/quota middleware, which is out of scope for
// the handler contract).
func newTestGateway(t *testing.T, planner plan.Planner, deps Deps) *httptest.Server {
	t.Helper()
	return newTestGatewayWithHandler(planner, New(deps))
}

func newTestGatewayWithHandler(planner plan.Planner, handler *Handler) *httptest.Server {
	gin.SetMode(gin.TestMode)
	orch := plan.NewOrchestrator(planner, nil)
	r := gin.New()
	r.GET("/v1/realtime", func(c *gin.Context) {
		orch.Dispatch(c, handler, handler)
	})
	return httptest.NewServer(r)
}

func testModelTarget(upstreamURL string) *types.ModelTarget {
	model := &types.Model{
		BaseModel: types.BaseModel{ID: "my-realtime-model"},
	}
	// A stale model-level auth head: the gateway must NEVER send it — the
	// SELECTED upstream's own auth config is the only credential source.
	model.AuthHead = "Bearer stale-model-secret"
	return &types.ModelTarget{
		Model:     model,
		Upstream:  commontypes.UpstreamConfig{URL: upstreamURL, Enabled: true, AuthHeader: "Bearer upstream-secret"},
		Target:    upstreamURL,
		ModelName: "qwen3.5-omni-flash-realtime",
	}
}

func dialClient(t *testing.T, gatewayURL, model string, header http.Header) *websocket.Conn {
	t.Helper()
	dialer := &websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	wsURL := strings.Replace(gatewayURL, "http://", "ws://", 1) + "/v1/realtime?model=" + model
	conn, resp, err := dialer.Dial(wsURL, header)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("client dial failed (status %d): %v", status, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn) (int, []byte) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	return msgType, data
}

// --- Tests ---

func TestRealtimeRelaysPeerClose(t *testing.T) {
	for _, tc := range []struct {
		name         string
		code         int
		reason       string
		fromUpstream bool
	}{
		{name: "provider timeout", code: 4001, reason: "session expired", fromUpstream: true},
		{name: "provider failure", code: websocket.CloseInternalServerErr, reason: "provider unavailable", fromUpstream: true},
		{name: "upstream empty payload", code: websocket.CloseNoStatusReceived, fromUpstream: true},
		{name: "client normal", code: websocket.CloseNormalClosure, reason: "finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan error, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					received <- err
					return
				}
				defer conn.Close()
				if tc.fromUpstream {
					if err := sendTestClose(conn, tc.code, tc.reason); err != nil {
						received <- err
						return
					}
				}
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				_, _, err = conn.ReadMessage()
				received <- err
			}))
			defer upstream.Close()
			gateway := newTestGateway(t, &fakePlanner{target: testModelTarget(upstream.URL)}, Deps{})
			defer gateway.Close()

			client := dialClient(t, gateway.URL, "my-realtime-model", nil)
			if tc.fromUpstream {
				require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
				_, _, err := client.ReadMessage()
				require.Equal(t, &websocket.CloseError{Code: tc.code, Text: tc.reason}, err)
				return
			}
			require.NoError(t, sendTestClose(client, tc.code, tc.reason))
			select {
			case err := <-received:
				require.Equal(t, &websocket.CloseError{Code: tc.code, Text: tc.reason}, err)
			case <-time.After(5 * time.Second):
				t.Fatal("upstream did not receive the client close")
			}
		})
	}
}

func sendTestClose(conn *websocket.Conn, code int, reason string) error {
	return conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason),
		time.Now().Add(5*time.Second))
}

type blockingUsageRecorder struct {
	*fakeUsageRecorder
	release <-chan struct{}
}

func (r blockingUsageRecorder) RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	if err := r.fakeUsageRecorder.RecordUsage(ctx, nsUUID, model, targetModelName, usage, tokenID); err != nil {
		return err
	}
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRealtimeShutdownDrainsActiveSessionAndPendingPublish(t *testing.T) {
	upstream := &upstreamScript{}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handle))
	defer upstreamServer.Close()

	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	recorder := newFakeUsageRecorder()
	h := New(Deps{UsageRecorder: blockingUsageRecorder{fakeUsageRecorder: recorder, release: release}})
	gateway := newTestGatewayWithHandler(&fakePlanner{target: testModelTarget(upstreamServer.URL)}, h)
	defer gateway.Close()

	openSession := func() *websocket.Conn {
		client := dialClient(t, gateway.URL, "auto", nil)
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.append"}`)))
		readEvent(t, client)
		return client
	}
	endedClient := openSession()
	require.NoError(t, sendTestClose(endedClient, websocket.CloseNormalClosure, ""))
	published := recorder.waitCall(t)
	require.EqualValues(t, 15, published.Usage.TotalTokens)
	require.Equal(t, "auto", published.RequestModel)
	require.Equal(t, "qwen3.5-omni-flash-realtime", published.TargetModelName)
	activeClient := openSession()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- h.Shutdown(ctx) }()
	require.NoError(t, activeClient.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err := activeClient.ReadMessage()
	require.Equal(t, &websocket.CloseError{Code: websocket.CloseGoingAway, Text: "gateway shutting down"}, err)
	require.EqualValues(t, 15, recorder.waitCall(t).Usage.TotalTokens)

	expired, cancelExpired := context.WithCancel(context.Background())
	cancelExpired()
	require.ErrorIs(t, h.Shutdown(expired), context.Canceled)
	select {
	case err := <-drained:
		t.Fatalf("shutdown returned before metering completed: %v", err)
	default:
	}
	resp, err := http.Get(gateway.URL + "/v1/realtime?model=my-realtime-model")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	unblock()
	require.NoError(t, <-drained)
	require.Equal(t, 2, recorder.count())
}

func TestRealtimeSessionPassthroughAndUsage(t *testing.T) {
	upstream := &upstreamScript{}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handle))
	defer upstreamServer.Close()

	usageRecorder := newFakeUsageRecorder()
	tpmCommitter := &fakeRateLimitCommitter{}
	metrics := &fakeMetricsRecorder{}
	planner := &fakePlanner{target: testModelTarget(upstreamServer.URL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{
		UsageRecorder:      usageRecorder,
		RateLimitCommitter: tpmCommitter,
		MetricsRecorder:    metrics,
	})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", http.Header{"Authorization": []string{"Bearer csghub-key"}})

	// The payload deliberately keeps field order and double spaces: the
	// passthrough contract is byte-for-byte, and a JSON-equality assertion
	// would not catch a re-serializing relay.
	sessionUpdate := `{"type":  "session.update","session":{"modalities":["text","audio"],"input_audio_format":"pcm16"}}`
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(sessionUpdate)))

	// Client -> upstream passthrough: identical message type and bytes.
	waitFor(t, func() bool { return len(upstream.getReceived()) >= 1 })
	received := upstream.getReceived()
	require.Len(t, received, 1)
	assert.Equal(t, websocket.TextMessage, received[0].msgType)
	assert.Equal(t, sessionUpdate, string(received[0].data))

	// The gateway must send the SELECTED upstream's credentials, never the
	// client's API key and never a stale model-level auth head.
	headers := upstream.getHeaders()
	require.NotNil(t, headers)
	assert.Equal(t, "Bearer upstream-secret", headers.Get("Authorization"))
	assert.NotEqual(t, "Bearer stale-model-secret", headers.Get("Authorization"))
	assert.NotEqual(t, "Bearer csghub-key", headers.Get("Authorization"))
	assert.Empty(t, headers.Get("OpenAI-Beta"))

	// Upstream -> client passthrough: session.updated arrives unchanged.
	msgType, msg := readEvent(t, client)
	assert.Equal(t, websocket.TextMessage, msgType)
	assert.Equal(t, `{"type":"session.updated"}`, string(msg))

	// Trigger a response.done with usage, relayed unchanged to the client.
	audioAppend := `{"type":"input_audio_buffer.append","audio":"c29tZWF1ZGlv"}`
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(audioAppend)))
	_, msg = readEvent(t, client)
	assert.Equal(t, `{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5,"input_token_details":{"cached_tokens":2,"audio_tokens":8}}}}`, string(msg))

	// The per-response increment feeds the TPM window WHILE the session is
	// still open (the worker may merge signals, so assert the CUMULATIVE
	// committed tokens rather than the number of commits)...
	waitFor(t, func() bool {
		prompt, completion := tpmCommitter.totals()
		return prompt == 10 && completion == 5
	})
	assert.Equal(t, 0, usageRecorder.count(), "no session-total usage record before the session ends")

	// Binary frames pass through unchanged in both directions.
	require.NoError(t, client.WriteMessage(websocket.BinaryMessage, []byte{0x00, 0x01, 0xFF}))
	msgType, msg = readEvent(t, client)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, []byte{0x00, 0x01, 0xFF}, msg)

	// End the session: exactly ONE session-total usage record (request
	// semantics: one connection = one request/coverage unit) and the
	// session-total metrics event.
	require.NoError(t, client.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	call := usageRecorder.waitCall(t)
	assert.Equal(t, "qwen3.5-omni-flash-realtime", call.TargetModelName)
	require.NotNil(t, call.Usage)
	assert.Equal(t, int64(10), call.Usage.PromptTokens)
	assert.Equal(t, int64(5), call.Usage.CompletionTokens)
	assert.Equal(t, int64(15), call.Usage.TotalTokens)
	assert.Equal(t, int64(2), call.Usage.CachedPromptTokens)
	waitFor(t, func() bool { return usageRecorder.count() == 1 })
	assert.Equal(t, 1, usageRecorder.count())

	waitFor(t, func() bool {
		metrics.mu.Lock()
		defer metrics.mu.Unlock()
		return len(metrics.calls) > 0
	})
	metrics.mu.Lock()
	require.Len(t, metrics.calls, 1)
	assert.Equal(t, [3]int64{10, 5, 2}, metrics.calls[0])
	metrics.mu.Unlock()
}

// TestRealtimeUsageIncrementalAndFinalSplit verifies the billing contract:
// every response.done feeds the TPM window incrementally (bounded, per
// response), while the request-count-bearing usage record is written once
// per connection with the session totals.
func TestRealtimeUsageIncrementalAndFinalSplit(t *testing.T) {
	upstream := &upstreamScript{}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handle))
	defer upstreamServer.Close()

	usageRecorder := newFakeUsageRecorder()
	tpmCommitter := &fakeRateLimitCommitter{}
	metrics := &fakeMetricsRecorder{}
	planner := &fakePlanner{target: testModelTarget(upstreamServer.URL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{
		UsageRecorder:      usageRecorder,
		RateLimitCommitter: tpmCommitter,
		MetricsRecorder:    metrics,
	})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)

	// Two responses in one session.
	for i := 0; i < 2; i++ {
		require.NoError(t, client.WriteMessage(websocket.TextMessage,
			[]byte(`{"type":"input_audio_buffer.append","audio":"c29tZWF1ZGlv"}`)))
		readEvent(t, client) // response.done
	}
	// The settlement worker may commit the two responses separately or
	// merged (a scheduling detail): the invariant is the CUMULATIVE amount
	// committed to the TPM window.
	require.Eventually(t, func() bool {
		prompt, completion := tpmCommitter.totals()
		return prompt == 20 && completion == 10
	}, 5*time.Second, 10*time.Millisecond,
		"cumulative TPM commits must equal the consumed tokens, merged or not")
	assert.Equal(t, 0, usageRecorder.count(), "no request-count record while the session runs")

	// End the session: ONE record with the session totals.
	require.NoError(t, client.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	require.Eventually(t, func() bool { return usageRecorder.count() == 1 }, 5*time.Second, 10*time.Millisecond)
	call := usageRecorder.waitCall(t)
	assert.Equal(t, int64(20), call.Usage.PromptTokens)
	assert.Equal(t, int64(10), call.Usage.CompletionTokens)
	assert.Equal(t, int64(30), call.Usage.TotalTokens)

	waitFor(t, func() bool {
		metrics.mu.Lock()
		defer metrics.mu.Unlock()
		return len(metrics.calls) > 0
	})
	metrics.mu.Lock()
	require.Len(t, metrics.calls, 1)
	assert.Equal(t, [3]int64{20, 10, 4}, metrics.calls[0])
	metrics.mu.Unlock()
}

func TestRealtimeUpstreamDialFailureSendsErrorEvent(t *testing.T) {
	// A server that closes immediately: dialing /realtime on it fails.
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer closed.Close()

	planner := &fakePlanner{target: testModelTarget(closed.URL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	_, msg := readEvent(t, client)
	var event struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(msg, &event))
	assert.Equal(t, "error", event.Type)
	assert.Equal(t, "api_error", event.Error.Type)
	// The dial error must not leak upstream configuration to the client.
	assert.NotContains(t, event.Error.Message, closed.URL)
	assert.NotContains(t, event.Error.Message, "handshake")
}

// TestRealtimeInvalidUpstreamURLNoLeak verifies that an unparseable upstream
// URL produces a fixed-text client error and that neither the client error
// nor the returned/orchestrator-visible error nor the log-safe cause carries
// the URL (which may include signed query parameters).
func TestRealtimeInvalidUpstreamURLNoLeak(t *testing.T) {
	const secretURL = "http://[::1]:named-port/realtime?token=secret-sauce"
	planner := &fakePlanner{target: testModelTarget(secretURL)}
	gateway := newTestGateway(t, planner, Deps{})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	_, msg := readEvent(t, client)
	var event struct {
		Type  string `json:"type"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(msg, &event))
	assert.Equal(t, "error", event.Type)
	assert.NotContains(t, event.Error.Message, "secret-sauce")
	assert.NotContains(t, event.Error.Message, "named-port")

	// The error returned to the orchestrator (and therefore its logs) is
	// fixed text even when the underlying parse error echoes URL fragments.
	_, err := upstreamDialURL(&types.RequestPlan{BackendURL: secretURL}, dialOptions{})
	require.Error(t, err)
	assert.Equal(t, "invalid upstream configuration", err.Error())
	assert.NotContains(t, err.Error(), "secret-sauce")
}

// TestRealtimeModerationGate verifies the shared moderation gate at the
// handshake: enrolled models are rejected, whitelist-exempt models proceed,
// and a policy read failure fails closed.
func TestRealtimeModerationGate(t *testing.T) {
	upstream := &upstreamScript{}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handle))
	defer upstreamServer.Close()

	cases := []struct {
		name       string
		gate       ModerationGate
		flag       bool
		wantStatus int // 0 means the upgrade must succeed
	}{
		{
			name:       "enrolled model rejected",
			gate:       func(ctx context.Context, model *types.Model, provider string) (bool, error) { return true, nil },
			flag:       true,
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "whitelisted model proceeds",
			gate: func(ctx context.Context, model *types.Model, provider string) (bool, error) {
				return false, nil
			},
			flag: true,
			// despite the enrollment flag, the shared policy exempts it
			wantStatus: 0,
		},
		{
			name: "policy read failure fails closed",
			gate: func(ctx context.Context, model *types.Model, provider string) (bool, error) {
				return false, fmt.Errorf("whitelist store unavailable")
			},
			flag:       true,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "no gate falls back to enrollment flag",
			gate:       nil,
			flag:       true,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "not enrolled and not exempted proceeds",
			gate:       func(ctx context.Context, model *types.Model, provider string) (bool, error) { return false, nil },
			flag:       false,
			wantStatus: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := testModelTarget(upstreamServer.URL + "/realtime")
			target.Model.NeedSensitiveCheck = tc.flag
			planner := &fakePlanner{target: target}
			gateway := newTestGateway(t, planner, Deps{RequiresModeration: tc.gate})
			defer gateway.Close()

			if tc.wantStatus != 0 {
				resp, err := http.Get(gateway.URL + "/v1/realtime?model=my-realtime-model")
				require.NoError(t, err)
				defer resp.Body.Close()
				assert.Equal(t, tc.wantStatus, resp.StatusCode)
				return
			}
			// Upgrade must succeed: a real client dial proves it.
			client := dialClient(t, gateway.URL, "my-realtime-model", nil)
			require.NoError(t, client.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
		})
	}
}

// TestRealtimePlanErrorQuotaAndPriority exercises the SHARED plan-error
// mapping (openaiplanerr.Render is the handler's default renderer — the same
// function production uses): statuses, codes, error types, and the
// user-rate-limit Retry-After hint.
func TestRealtimePlanErrorQuotaAndPriority(t *testing.T) {
	cases := []struct {
		name       string
		errorCode  types.PlanErrorCategory
		wantStatus int
		wantCode   string
		wantType   string
		wantRetry  bool
	}{
		{"quota exceeded", types.PlanErrQuotaExceeded, http.StatusTooManyRequests, "token_plan_quota_exceeded", "rate_limit_error", false},
		{"user rate limit", types.PlanErrUserRateLimitExceeded, http.StatusTooManyRequests, "user_rate_limit_exceeded", "rate_limit_error", true},
		{"upstream priority denied", types.PlanErrUpstreamPriorityDenied, http.StatusForbidden, "upstream_priority_denied", "permission_error", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			handler := New(Deps{})
			orch := plan.NewOrchestrator(&fakePlanner{
				planErr:   fmt.Errorf("limit reached"),
				errorCode: tc.errorCode,
			}, nil)
			r := gin.New()
			r.GET("/v1/realtime", func(c *gin.Context) {
				orch.Dispatch(c, handler, handler)
			})
			server := httptest.NewServer(r)
			defer server.Close()

			resp, err := http.Get(server.URL + "/v1/realtime?model=my-realtime-model")
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.wantStatus, resp.StatusCode)
			if tc.wantRetry {
				assert.NotEmpty(t, resp.Header.Get("Retry-After"))
			}

			var body struct {
				Error struct {
					Code string `json:"code"`
					Type string `json:"type"`
				} `json:"error"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
			assert.Equal(t, tc.wantCode, body.Error.Code)
			assert.Equal(t, tc.wantType, body.Error.Type)
		})
	}
}

func TestRealtimeExtractMissingModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := New(Deps{})
	orch := plan.NewOrchestrator(&fakePlanner{}, nil)
	r := gin.New()
	r.GET("/v1/realtime", func(c *gin.Context) {
		orch.Dispatch(c, handler, handler)
	})
	server := httptest.NewServer(r)
	defer server.Close()

	resp, err := http.Get(server.URL + "/v1/realtime")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "missing_parameter", body.Error.Code)
}

func TestRealtimePlanErrorModelNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := New(Deps{})
	orch := plan.NewOrchestrator(&fakePlanner{
		planErr:   fmt.Errorf("model 'nope' not found"),
		errorCode: types.PlanErrModelNotFound,
	}, nil)
	r := gin.New()
	r.GET("/v1/realtime", func(c *gin.Context) {
		orch.Dispatch(c, handler, handler)
	})
	server := httptest.NewServer(r)
	defer server.Close()

	resp, err := http.Get(server.URL + "/v1/realtime?model=nope")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	var body struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "model_not_found", body.Error.Code)
	assert.Equal(t, "invalid_request_error", body.Error.Type)
}

// TestKeepAliveAttributesWriteFailure proves that a failed keepalive write
// enters the session termination path instead of leaving the read pumps
// waiting forever.
func TestKeepAliveAttributesWriteFailure(t *testing.T) {
	serverConnCh := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverConnCh <- conn
	}))
	defer server.Close()

	dialer := &websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	clientConn, resp, err := dialer.Dial(strings.Replace(server.URL, "http://", "ws://", 1), nil)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("dial: %v", err)
	}
	defer clientConn.Close()
	serverConn := <-serverConnCh
	// Close the peer so the client-side keepalive write fails.
	_ = serverConn.Close()

	s := &session{}
	var end sessionEnd
	upstream := &wsConn{conn: clientConn}
	s.keepAlive(context.Background(), upstream, 10*time.Millisecond, func(result sessionEnd) { end = result })
	assert.Same(t, upstream, end.conn)
	assert.Error(t, end.err)
}

// TestSanitizedURL verifies the log sanitizer strips secrets.
func TestSanitizedURL(t *testing.T) {
	assert.Equal(t, "wss://host/api-ws/v1/realtime",
		sanitizedURL("wss://user:pass@host/api-ws/v1/realtime?api-key=signed-token"))
	assert.Equal(t, "http://host/path",
		sanitizedURL("http://host/path?token=x#frag"))
	assert.Equal(t, "", sanitizedURL(""))
	assert.Equal(t, "<unparseable>", sanitizedURL("http://[::1]:named"))
}

// waitFor polls cond until it returns true or the timeout expires.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within timeout")
}

// blockingRateLimitCommitter blocks inside CommitUsage until released and
// records whether its context survived session teardown.
type blockingRateLimitCommitter struct {
	started   chan struct{}
	release   chan struct{}
	mu        sync.Mutex
	ctxErr    error
	calls     int
	committed releaseCounter
}

type releaseCounter struct {
	prompt, completion int64
}

func newBlockingRateLimitCommitter() *blockingRateLimitCommitter {
	return &blockingRateLimitCommitter{
		started: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
}

func (b *blockingRateLimitCommitter) CommitUsage(ctx context.Context, _ string, _ *types.Model, usage *token.Usage) {
	b.started <- struct{}{}
	<-b.release
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	b.ctxErr = ctx.Err()
	b.committed.prompt += usage.PromptTokens
	b.committed.completion += usage.CompletionTokens
}

// TestRealtimeFinalFrameThenUpstreamClose_CommitsTPM covers the teardown
// race where the last response.done is the session's final frame and the
// upstream closes right after it: every captured token must reach the TPM
// window (the settlement worker drains only AFTER all producers stop).
func TestRealtimeFinalFrameThenUpstreamClose_CommitsTPM(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Wait for one audio append, reply with the usage-bearing event, and
		// close immediately: the response is the last frame of the session.
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5}}}`))
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
	}))
	defer upstream.Close()

	usageRecorder := newFakeUsageRecorder()
	tpmCommitter := &fakeRateLimitCommitter{}
	planner := &fakePlanner{target: testModelTarget(upstream.URL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{
		UsageRecorder:      usageRecorder,
		RateLimitCommitter: tpmCommitter,
	})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	require.NoError(t, client.WriteMessage(websocket.TextMessage,
		[]byte(`{"type":"input_audio_buffer.append","audio":"c29tZWF1ZGlv"}`)))
	// The response is relayed before the session ends.
	_, msg := readEvent(t, client)
	assert.Contains(t, string(msg), "response.done")

	// TPM must hold exactly the captured tokens, and the single session
	// usage record must carry them.
	waitFor(t, func() bool {
		prompt, completion := tpmCommitter.totals()
		return prompt == 10 && completion == 5
	})
	require.Eventually(t, func() bool { return usageRecorder.count() == 1 }, 5*time.Second, 10*time.Millisecond)
	call := usageRecorder.waitCall(t)
	assert.Equal(t, int64(10), call.Usage.PromptTokens)
	assert.Equal(t, int64(5), call.Usage.CompletionTokens)
}

// TestRealtimeInFlightCommitNotCancelledByTeardown proves an in-flight TPM
// commit is not cancelled by session teardown: commit contexts derive from
// Background, and the settlement worker outlives connection closure.
func TestRealtimeInFlightCommitNotCancelledByTeardown(t *testing.T) {
	upstream := &upstreamScript{}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handle))
	defer upstreamServer.Close()

	committer := newBlockingRateLimitCommitter()
	planner := &fakePlanner{target: testModelTarget(upstreamServer.URL + "/realtime")}
	gateway := newTestGateway(t, planner, Deps{RateLimitCommitter: committer})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	require.NoError(t, client.WriteMessage(websocket.TextMessage,
		[]byte(`{"type":"input_audio_buffer.append","audio":"c29tZWF1ZGlv"}`)))
	readEvent(t, client) // response.done

	// The settlement worker is now blocked inside CommitUsage; tear the
	// session down while the commit is in flight.
	select {
	case <-committer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("settlement worker did not start the TPM commit")
	}
	require.NoError(t, client.WriteMessage(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	// Give teardown a moment to run (connections closed, pumps exited)
	// while the commit is still blocked.
	time.Sleep(100 * time.Millisecond)
	close(committer.release)

	require.Eventually(t, func() bool {
		committer.mu.Lock()
		defer committer.mu.Unlock()
		return committer.calls == 1
	}, 5*time.Second, 10*time.Millisecond)

	committer.mu.Lock()
	defer committer.mu.Unlock()
	assert.NoError(t, committer.ctxErr, "an in-flight commit must not be cancelled by teardown")
	assert.Equal(t, int64(10), committer.committed.prompt)
	assert.Equal(t, int64(5), committer.committed.completion)
}

// --- Streaming ASR / transcription session tests ---

// TestUpstreamDialURL covers scheme normalization and the transcription query
// adjustments.
func TestUpstreamDialURL(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		modelName string
		opts      dialOptions
		want      string
	}{
		{
			name:      "https to wss with model",
			target:    "https://api.openai.com/v1/realtime",
			modelName: "gpt-realtime",
			want:      "wss://api.openai.com/v1/realtime?model=gpt-realtime",
		},
		{
			name:      "http to ws with model",
			target:    "http://127.0.0.1:8080/realtime",
			modelName: "omni",
			want:      "ws://127.0.0.1:8080/realtime?model=omni",
		},
		{
			name:      "transcription intent keeps the model query for DashScope",
			target:    "https://host/api-ws/v1/realtime",
			modelName: "qwen3-asr-flash-realtime",
			opts:      dialOptions{intent: IntentTranscription},
			want:      "wss://host/api-ws/v1/realtime?intent=transcription&model=qwen3-asr-flash-realtime",
		},
		{
			name:      "transcription intent drops the model query for OpenAI",
			target:    "https://api.openai.com/v1/realtime",
			modelName: "gpt-4o-transcribe",
			opts:      dialOptions{intent: IntentTranscription, dropModelQuery: true},
			want:      "wss://api.openai.com/v1/realtime?intent=transcription",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := upstreamDialURL(&types.RequestPlan{
				BackendURL: tt.target,
				ModelTarget: &types.ModelTarget{
					ModelName: tt.modelName,
				},
			}, tt.opts)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	_, err := upstreamDialURL(&types.RequestPlan{}, dialOptions{})
	assert.Error(t, err)
}

// TestUpstreamHandshakeErrorKeepsStatusAndCode keeps the upstream's structured
// rejection reason visible while never copying the response body (which may
// contain private diagnostics or credentials) into logs.
func TestUpstreamHandshakeErrorKeepsStatusAndCode(t *testing.T) {
	dialErr := errors.New("websocket: bad handshake")
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_api_key","message":"secret sk-abc"}}`)),
	}
	err := upstreamHandshakeError(dialErr, resp)
	require.Error(t, err)
	assert.ErrorIs(t, err, dialErr)
	assert.Contains(t, err.Error(), "status 401")
	assert.Contains(t, err.Error(), "code invalid_api_key")
	assert.NotContains(t, err.Error(), "secret")
	assert.NotContains(t, err.Error(), "sk-abc")

	// A non-JSON rejection body contributes only the status.
	resp = &http.Response{
		StatusCode: http.StatusForbidden,
		Body:       io.NopCloser(strings.NewReader("<html>private detail</html>")),
	}
	err = upstreamHandshakeError(dialErr, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 403")
	assert.NotContains(t, err.Error(), "private detail")

	assert.Same(t, dialErr, upstreamHandshakeError(dialErr, nil))
}

// TestRealtimeBetaHeader verifies the GA/Beta selector policy: GA transcription
// sessions omit the retired Beta header, a client that asked for Beta keeps it,
// DashScope examples include it, and speech-to-speech keeps the merged 1719
// behavior (no header).
func TestRealtimeBetaHeader(t *testing.T) {
	tests := []struct {
		name     string
		intent   string
		dialect  transcriptionDialect
		client   string
		expected string
	}{
		{name: "omni keeps no beta header", dialect: genericTranscriptionDialect},
		{name: "dashscope keeps beta", intent: IntentTranscription, dialect: dashScopeTranscriptionDialect, expected: betaRealtimeHeaderValue},
		{name: "openai GA omits beta", intent: IntentTranscription, dialect: openAITranscriptionDialect},
		{name: "openai beta client forwards", intent: IntentTranscription, dialect: openAITranscriptionDialect, client: betaRealtimeHeaderValue, expected: betaRealtimeHeaderValue},
		{name: "generic GA omits beta", intent: IntentTranscription, dialect: genericTranscriptionDialect},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, realtimeBetaHeader(tt.intent, tt.dialect, tt.client))
		})
	}
}

// recordingDialer captures the handshake headers without opening a connection.
type recordingDialer struct {
	header http.Header
}

func (d *recordingDialer) DialContext(ctx context.Context, url string, header http.Header) (*websocket.Conn, *http.Response, error) {
	d.header = header.Clone()
	return nil, nil, errors.New("dial stopped by test")
}

// TestDialUpstreamProtocolHeaders verifies protocol headers and the selected
// upstream's auth both reach the upstream handshake.
func TestDialUpstreamProtocolHeaders(t *testing.T) {
	dialer := &recordingDialer{}
	handler := New(Deps{Dialer: dialer})
	mt := &types.ModelTarget{
		Model:    &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Upstream: commontypes.UpstreamConfig{AuthHeader: "Bearer sk-upstream"},
	}
	headers := http.Header{}
	headers.Set(headerOpenAIBeta, betaRealtimeHeaderValue)

	_, err := handler.dialUpstream(context.Background(), "ws://127.0.0.1:1/realtime", mt, headers)
	require.Error(t, err)
	require.NotNil(t, dialer.header)
	assert.Equal(t, betaRealtimeHeaderValue, dialer.header.Get(headerOpenAIBeta))
	assert.Equal(t, "Bearer sk-upstream", dialer.header.Get("Authorization"))
}

// TestRealtimeUpstreamDropAfterHandshakeMarksFailure verifies that an upstream
// that upgrades and then dies before the session ends is reported as a 502
// rather than a successful session.
func TestRealtimeUpstreamDropAfterHandshakeMarksFailure(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// Abrupt close without a close frame: the gateway must classify this as
		// an upstream failure.
		_ = conn.Close()
	}))
	defer upstream.Close()

	planner := &fakePlanner{target: testModelTarget(upstream.URL + "/realtime")}
	handler := New(Deps{})
	orch := plan.NewOrchestrator(planner, nil)
	statusCh := make(chan int, 1)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/realtime", func(c *gin.Context) {
		orch.Dispatch(c, handler, handler)
		status, _ := httpbase.GetUpgradedHTTPStatus(c)
		statusCh <- status
	})
	server := httptest.NewServer(r)
	defer server.Close()

	client := dialClient(t, server.URL, "my-realtime-model", nil)
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, _ = client.ReadMessage()

	select {
	case status := <-statusCh:
		assert.Equal(t, http.StatusBadGateway, status)
	case <-time.After(5 * time.Second):
		t.Fatal("realtime handler did not finish")
	}
}

// TestSessionCaptureUsageCumulative verifies DashScope-style running totals:
// the session total is the latest snapshot and only its growth reaches the
// TPM window, so multi-round sessions are not double counted.
func TestSessionCaptureUsageCumulative(t *testing.T) {
	s := &session{settleCh: make(chan struct{}, 1), usageCumulative: true}
	snapshot := func() (realtimeUsage, realtimeUsage) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.usage, s.pending
	}
	s.captureUsage([]byte(`{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5}}}`))
	s.captureUsage([]byte(`{"type":"response.done","response":{"usage":{"input_tokens":15,"output_tokens":9,"input_token_details":{"cached_tokens":2}}}}`))

	usage, pending := snapshot()
	assert.Equal(t, realtimeUsage{InputTokens: 15, OutputTokens: 9, CachedTokens: 2}, usage)
	assert.Equal(t, realtimeUsage{InputTokens: 15, OutputTokens: 9, CachedTokens: 2}, pending)

	// A smaller snapshot (provider reset) must not lower the total or add usage.
	s.captureUsage([]byte(`{"type":"response.done","response":{"usage":{"input_tokens":8,"output_tokens":4}}}`))
	usage, pending = snapshot()
	assert.Equal(t, realtimeUsage{InputTokens: 15, OutputTokens: 9, CachedTokens: 2}, usage)
	assert.Equal(t, realtimeUsage{InputTokens: 15, OutputTokens: 9, CachedTokens: 2}, pending)
}

// TestSessionCaptureUsagePerResponse keeps the OpenAI semantics: each
// response.done carries its own amount and they are summed.
func TestSessionCaptureUsagePerResponse(t *testing.T) {
	s := &session{settleCh: make(chan struct{}, 1)}
	s.captureUsage([]byte(`{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5}}}`))
	s.captureUsage([]byte(`{"type":"response.done","response":{"usage":{"input_tokens":15,"output_tokens":9}}}`))

	s.mu.Lock()
	defer s.mu.Unlock()
	assert.Equal(t, realtimeUsage{InputTokens: 25, OutputTokens: 14}, s.usage)
	assert.Equal(t, realtimeUsage{InputTokens: 25, OutputTokens: 14}, s.pending)
}

func TestUpstreamVendor(t *testing.T) {
	assert.Equal(t, "dashscope", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "dashscope"}},
	}))
	assert.Equal(t, "dashscope", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Host:  "ws-example.cn-beijing.maas.aliyuncs.com",
	}))
	assert.Equal(t, "dashscope", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Host:  "ws-example.cn-beijing.maas.aliyuncs.com:443",
	}))
	assert.Equal(t, "dashscope", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "aliyuncs"}},
		Host:  "realtime-proxy.example.com",
	}))
	assert.Equal(t, "openai", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "openai"}},
	}))
	assert.Equal(t, "", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Host:  "example.com",
	}))
	// A look-alike host must not be classified as DashScope: doing so would
	// switch a per-response upstream to cumulative billing and undercharge it.
	assert.Equal(t, "", upstreamVendor(&types.ModelTarget{
		Model: &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Host:  "aliyuncs.com.example.org",
	}))
	assert.False(t, dashScopeRealtimeUsage(&types.ModelTarget{
		Model: &types.Model{BaseModel: types.BaseModel{ID: "m"}},
		Host:  "aliyuncs.com.example.org:8443",
	}))
}

func TestDashScopeRealtimeUsageAlias(t *testing.T) {
	// "ali" is accepted for realtime usage detection ...
	assert.True(t, dashScopeRealtimeUsage(&types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "ali"}},
		Host:  "realtime-proxy.example.com",
	}))
	// ... but must not change the transcription dialect of a non-Ali proxy,
	// which stays generic (no ?intent=, default sample rate, no cumulative max).
	mt := &types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "ali"}},
		Host:  "realtime-proxy.example.com",
	}
	assert.Equal(t, genericTranscriptionDialect, resolveTranscriptionDialect(mt))
	assert.Equal(t, dashScopeTranscriptionDialect, resolveTranscriptionDialect(&types.ModelTarget{
		Model: &types.Model{ExternalModelInfo: types.ExternalModelInfo{Provider: "dashscope"}},
	}))
}
