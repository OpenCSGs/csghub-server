package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"opencsg.com/csghub-server/aigateway/sample"
	aigatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// parseAuthHeader parses the upstream auth_header field into a map of
// HTTP headers. The auth_header is either a plain "Bearer xxx" string or
// a JSON object string like {"Authorization":"Bearer xxx"}.
func parseAuthHeader(authHeader string) (map[string]string, error) {
	trimmed := strings.TrimSpace(authHeader)
	if trimmed == "" {
		return map[string]string{}, nil
	}

	var parsed map[string]string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		// Not a JSON object; treat as a bare Authorization value.
		return map[string]string{
			"Authorization": trimmed,
		}, nil
	}

	headers := make(map[string]string, len(parsed))
	for k, v := range parsed {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		headers[key] = v
	}
	return headers, nil
}

// upstreamCheckParams carries the sample-specific inputs for an upstream
// connection test.
type upstreamCheckParams struct {
	url         string
	modelName   string
	authHeaders map[string]string
	tasks       []string
}

// doUpstreamCheck performs the protocol-specific sample request against the
// upstream and returns the test result. The shared sample probe applies the
// provider's inference policy to both the request context and HTTP client, and
// masks the request summary returned to the frontend.
func doUpstreamCheck(ctx context.Context, provider aigatewaytypes.SampleProvider, params upstreamCheckParams) (*types.CheckUpstreamResult, error) {
	headers := make(http.Header, len(params.authHeaders))
	for k, v := range params.authHeaders {
		headers.Set(k, v)
	}
	return sample.ProbeInference(ctx, provider, aigatewaytypes.SampleInput{
		Endpoint: params.url,
		Headers:  headers,
		Model:    params.modelName,
		Text:     "hi",
		Tasks:    params.tasks,
	})
}

// CheckUpstream tests connectivity to an upstream endpoint by ID.
func (s *llmServiceComponentImpl) CheckUpstream(ctx context.Context, req *types.CheckUpstreamReq) (*types.CheckUpstreamResult, error) {
	dbUp, err := s.upstreamStore.GetByID(ctx, req.ID)
	if err != nil {
		return nil, fmt.Errorf("upstream not found: %w", err)
	}

	// Edge (CSGLite) upstreams are reached only through the gateway's
	// cluster-internal relay, so this service cannot dial their inference
	// endpoint. The gateway holds the tunnel and runs the same sample probe
	// against the edge node's inference API, which is the only test that can
	// actually succeed for these upstreams.
	if dbUp.Source == types.UpstreamSourceLite {
		return s.testEdgeUpstream(ctx, dbUp)
	}

	url := strings.TrimSpace(dbUp.URL)
	if url == "" {
		return nil, fmt.Errorf("upstream url is empty")
	}
	modelName := strings.TrimSpace(dbUp.ModelName)
	if modelName == "" {
		return nil, fmt.Errorf("upstream model_name is empty")
	}

	// Base-URL upstreams are probed at the declared protocol's standard path.
	probeURL := dbUp.EffectiveSampleEndpoint()
	provider, ok := s.sampleRegistry.Find(probeURL)
	if !ok {
		return nil, errorx.ErrUpstreamConnectionCheckNotSupported
	}

	authHeaders, err := parseAuthHeader(dbUp.AuthHeader)
	if err != nil {
		return nil, fmt.Errorf("invalid auth_header: %w", err)
	}

	tasks := database.ResolveLLMTasks(ctx, s.llmConfigStore, dbUp.LLMConfigID)

	slog.InfoContext(ctx, "testing upstream connection",
		slog.Int64("upstream_id", dbUp.ID),
		slog.String("url", url),
	)

	return doUpstreamCheck(ctx, provider, upstreamCheckParams{
		url:         probeURL,
		modelName:   modelName,
		authHeaders: authHeaders,
		tasks:       tasks,
	})
}

// edgeUpstreamTestResponse is the AI Gateway's envelope for an edge upstream
// connection test.
type edgeUpstreamTestResponse struct {
	Msg  string                     `json:"msg"`
	Data *types.CheckUpstreamResult `json:"data"`
}

// testEdgeUpstream runs the connection test in the AI Gateway. A lite
// upstream's URL is the gateway's cluster-internal relay address, which only
// the gateway process can dial, so the platform delegates the probe instead of
// reporting the upstream untestable. The probe reaches the edge node's own
// inference API through the tunnel and creates no usage record.
func (s *llmServiceComponentImpl) testEdgeUpstream(ctx context.Context, up *database.Upstream) (*types.CheckUpstreamResult, error) {
	if s.aigatewayClient == nil {
		return nil, errors.New("aigateway client is not configured for edge upstream checks")
	}
	path := fmt.Sprintf("/api/v1/internal/edge/upstreams/%d/test", up.ID)
	slog.InfoContext(ctx, "testing edge upstream through aigateway",
		slog.Int64("upstream_id", up.ID),
		slog.String("model_name", up.ModelName),
	)
	var resp edgeUpstreamTestResponse
	if err := s.aigatewayClient.Post(ctx, path, nil, &resp); err != nil {
		// Preserve the platform's own contract for an unprobeable upstream,
		// so the admin API keeps answering 422 instead of 500.
		var statusErr *rpc.HTTPStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnprocessableEntity {
			return nil, errorx.ErrUpstreamConnectionCheckNotSupported
		}
		return nil, fmt.Errorf("test edge upstream through aigateway: %w", err)
	}
	if resp.Data == nil {
		return nil, errors.New("aigateway returned an empty edge upstream test result")
	}
	return resp.Data, nil
}

// validateHealthCheckEndpoint checks that the sample registry supports
// probing the upstream. Base-URL upstreams are validated against the declared
// protocol's standard path, mirroring the probe endpoint used by the
// scheduled health-check routine. The upstream carries the probe-relevant
// fields (URL, IsFullURL, Source, SupportedEndpoints).
func (s *llmServiceComponentImpl) validateHealthCheckEndpoint(upstream types.UpstreamConfig, healthCheckEnabled bool) error {
	if !healthCheckEnabled {
		return nil
	}
	if _, ok := s.sampleRegistry.Find(upstream.EffectiveSampleEndpoint()); !ok {
		return errorx.ErrUpstreamHealthCheckNotSupported
	}
	return nil
}
