package sample

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"opencsg.com/csghub-server/aigateway/types"
)

const (
	// realtimeRoute is the OpenAI Realtime API resource path. A model that
	// declares the realtime API format is probed with a WebSocket handshake
	// instead of an HTTP inference request.
	realtimeRoute = "/realtime"
	// realtimeHandshakeTimeout bounds one connection test / health probe.
	realtimeHandshakeTimeout = 30 * time.Second
	// realtimeHandshakeBody is the synthetic, secret-free body returned to
	// the admin connection test after a successful upgrade. A realtime
	// handshake has no response body.
	realtimeHandshakeBody = `{"type":"realtime.handshake","status":"accepted"}`
	// maxRealtimeRejectionBodyBytes limits the vendor rejection body copied
	// into the admin connection-test result.
	maxRealtimeRejectionBodyBytes = 4096
)

// realtimeProvider probes realtime upstreams with a WebSocket handshake: the
// same dial the gateway performs for a session. The L7 /models probe stays a
// plain HTTP GET (WS schemes are converted to HTTP for it) so the health
// checker can keep its usual /models -> inference fallback flow.
type realtimeProvider struct{}

var (
	_ types.SampleProvider       = realtimeProvider{}
	_ types.SampleRequestBuilder = realtimeProvider{}
)

func newRealtimeProvider() realtimeProvider {
	return realtimeProvider{}
}

func (p realtimeProvider) Supports(endpoint string) bool {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return false
	}
	// A scheme-less endpoint is what the runtime dials as wss://; match it the
	// same way so the probe selection and the dial agree.
	if !strings.Contains(trimmed, "://") {
		trimmed = "wss://" + trimmed
	}
	return endpointMatchesRoute(trimmed, realtimeRoute)
}

func (p realtimeProvider) ExecutionPolicy(kind types.SampleKind) (types.SampleExecutionPolicy, error) {
	switch kind {
	case types.SampleKindL7API:
		return types.SampleExecutionPolicy{Timeout: defaultSampleTimeout}, nil
	case types.SampleKindInference:
		return types.SampleExecutionPolicy{Timeout: realtimeHandshakeTimeout}, nil
	default:
		return types.SampleExecutionPolicy{}, fmt.Errorf("unsupported sample kind %q", kind)
	}
}

func (p realtimeProvider) Build(kind types.SampleKind, input types.SampleInput) (*types.SampleRequest, error) {
	switch kind {
	case types.SampleKindL7API:
		return modelsL7Request(realtimeRoute)(input)
	case types.SampleKindInference:
		return realtimeSampleRequest(input)
	default:
		return nil, fmt.Errorf("unsupported sample kind %q", kind)
	}
}

func (p realtimeProvider) Execute(ctx context.Context, kind types.SampleKind, input types.SampleInput, client types.HTTPDoer) (*types.SampleExecutionResult, error) {
	if kind == types.SampleKindL7API {
		result, err := executeSampleFactory(ctx, modelsL7Request(realtimeRoute), input, client)
		if err == nil && modelsProbeNeedsInferenceFallback(result) {
			result.InferenceFallbackRequired = true
		}
		return result, err
	}
	if kind != types.SampleKindInference {
		return nil, fmt.Errorf("unsupported sample kind %q", kind)
	}

	sampleRequest, err := realtimeSampleRequest(input)
	if err != nil {
		return nil, err
	}
	result := &types.SampleExecutionResult{Request: sampleRequest}

	dialer := websocket.Dialer{HandshakeTimeout: realtimeHandshakeTimeout}
	start := time.Now()
	conn, resp, dialErr := dialer.DialContext(ctx, sampleRequest.Endpoint, sampleRequest.Headers)
	result.Latency = time.Since(start)
	if resp != nil {
		result.StatusCode = resp.StatusCode
		result.Status = resp.Status
		if resp.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRealtimeRejectionBodyBytes))
			_ = resp.Body.Close()
			if readErr == nil {
				result.ResponseBody = body
			}
		}
	}
	if dialErr != nil {
		// A rejected handshake has an HTTP response (401/403/404...): keep
		// the status and the vendor's structured body for the admin test,
		// exactly like an HTTP protocol probe. Transport failures and invalid
		// upgrades with a success status are reported as execution errors.
		if resp == nil || types.IsSampleSuccessStatus(resp.StatusCode) {
			result.Error = dialErr
		}
		return result, nil
	}

	// A successful handshake is a 101 Switching Protocols response: close the
	// connection immediately, the probe does not run a session.
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(time.Second),
	)
	_ = conn.Close()

	result.StatusCode = http.StatusSwitchingProtocols
	result.Status = fmt.Sprintf("%d %s", http.StatusSwitchingProtocols, http.StatusText(http.StatusSwitchingProtocols))
	result.ResponseBody = []byte(realtimeHandshakeBody)
	return result, nil
}

// realtimeSampleRequest builds the inference probe: a WebSocket GET to the
// realtime endpoint carrying the upstream auth headers and the upstream model
// name as ?model=, mirroring the gateway's upstream dial.
func realtimeSampleRequest(input types.SampleInput) (*types.SampleRequest, error) {
	endpoint, err := realtimeDialURL(input.Endpoint, input.Model)
	if err != nil {
		return nil, err
	}
	return &types.SampleRequest{
		Method:   http.MethodGet,
		Endpoint: endpoint,
		Headers:  cloneSampleHeaders(input.Headers),
	}, nil
}

// realtimeDialURL normalizes the endpoint scheme the same way the runtime
// dial does (http->ws, https->wss, bare host->wss) and sets the ?model= query
// parameter from the upstream model name.
func realtimeDialURL(rawEndpoint, modelName string) (string, error) {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" {
		return "", fmt.Errorf("realtime endpoint is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "wss://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid realtime endpoint")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported realtime endpoint scheme %q", parsed.Scheme)
	}
	if model := strings.TrimSpace(modelName); model != "" {
		query := parsed.Query()
		query.Set("model", model)
		parsed.RawQuery = query.Encode()
	}
	return parsed.String(), nil
}
