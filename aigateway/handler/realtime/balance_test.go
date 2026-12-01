package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/common/errorx"
)

func TestRealtimeChecksEveryClientMessageAndDrainsUpstreamOutput(t *testing.T) {
	denied := make(chan struct{})
	upstreamEnd := make(chan error, 1)
	output := []string{
		`{"type":"response.output_audio.delta","delta":"YQ=="}`,
		`{"type":"response.done","response":{"usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"response.done","response":{"usage":{"input_tokens":4,"output_tokens":1}}}`,
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			upstreamEnd <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for range 2 {
			if _, _, err := conn.ReadMessage(); err != nil {
				upstreamEnd <- err
				return
			}
		}
		select {
		case <-denied:
		case <-r.Context().Done():
			upstreamEnd <- r.Context().Err()
			return
		case <-time.After(5 * time.Second):
			upstreamEnd <- errors.New("balance was not checked for the third message")
			return
		}
		for _, event := range output {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
				upstreamEnd <- err
				return
			}
		}
		_, _, err = conn.ReadMessage()
		upstreamEnd <- err // nil means the rejected message reached the upstream.
	}))
	defer upstream.Close()

	var checks atomic.Int32
	usage := newFakeUsageRecorder()
	tpm := &fakeRateLimitCommitter{}
	h := New(Deps{
		UsageRecorder: usage, RateLimitCommitter: tpm,
		CheckBalance: func(context.Context, string, *types.Model) error {
			if checks.Add(1) == 3 {
				close(denied)
				return errorx.ErrInsufficientBalance
			}
			return nil
		},
	})
	gateway := newTestGatewayWithHandler(&fakePlanner{target: testModelTarget(upstream.URL)}, h)
	defer gateway.Close()
	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	require.Zero(t, checks.Load())

	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)))
	require.NoError(t, client.WriteMessage(websocket.BinaryMessage, []byte("audio")))
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"input_audio_buffer.append"}`)))

	for _, want := range output {
		msgType, data := readEvent(t, client)
		require.Equal(t, websocket.TextMessage, msgType)
		require.Equal(t, want, string(data))
	}
	_, _, err := client.ReadMessage()
	require.Equal(t, &websocket.CloseError{Code: closeInsufficientBalance, Text: types.ErrCodeInsufficientBalance}, err)
	select {
	case err := <-upstreamEnd:
		require.Equal(t, &websocket.CloseError{Code: websocket.CloseNormalClosure}, err)
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not receive the gateway close")
	}

	require.Equal(t, int32(3), checks.Load())
	require.EqualValues(t, 20, usage.waitCall(t).Usage.TotalTokens)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, h.Shutdown(ctx))
	require.Equal(t, 1, usage.count())
	input, outputTokens := tpm.totals()
	require.EqualValues(t, 14, input)
	require.EqualValues(t, 6, outputTokens)
}

func TestRealtimeClosesWhenMessageBalanceCheckIsUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc((&upstreamScript{}).handle))
	defer upstream.Close()
	gateway := newTestGateway(t, &fakePlanner{target: testModelTarget(upstream.URL)}, Deps{
		CheckBalance: func(context.Context, string, *types.Model) error {
			return errors.New("balance unavailable")
		},
	})
	defer gateway.Close()

	client := dialClient(t, gateway.URL, "my-realtime-model", nil)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err := client.ReadMessage()
	require.Equal(t, &websocket.CloseError{Code: websocket.CloseInternalServerErr, Text: "balance_check_unavailable"}, err)
}
