package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	slogmulti "github.com/samber/slog-multi"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	common "opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/common/utils/trace"
)

type HttpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

type HttpClient struct {
	endpoint   string
	hc         *http.Client
	authOpts   []RequestOption
	logger     *slog.Logger
	retry      uint
	retryDelay time.Duration
}

func NewHttpDoer(endpoint string, opts ...RequestOption) HttpDoer {
	return NewHttpClient(endpoint, opts...)
}

// WithPublicHTTPPolicy replaces the transport with one that only dials
// public addresses, unless allowPrivate explicitly permits private targets.
func (c *HttpClient) WithPublicHTTPPolicy(allowPrivate bool, trustedDomains []string) *HttpClient {
	if allowPrivate {
		return c
	}
	policy := common.PublicHTTPPolicy{TrustedDomains: trustedDomains}
	c.hc.Transport = otelhttp.NewTransport(policy.Transport())
	return c
}

// WithCheckRedirect replaces the HTTP redirect policy for this client.
func (c *HttpClient) WithCheckRedirect(fn func(*http.Request, []*http.Request) error) *HttpClient {
	c.hc.CheckRedirect = fn
	return c
}

func NewHttpClient(endpoint string, opts ...RequestOption) *HttpClient {
	defaultClient := &HttpClient{
		endpoint: endpoint,
		hc: &http.Client{
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
		authOpts:   opts,
		retry:      1,
		retryDelay: 100 * time.Millisecond,
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		// return default client without proxy but with otel and logging
		defaultClient.logger = slog.New(commonlog.NewRedactingHandler(slog.NewJSONHandler(os.Stdout, nil)))
		return defaultClient
	}

	// As a temporary solution, a new logger is created here.
	// For a better long-term solution, a centralized logging instance should be injected.
	handlers := []slog.Handler{
		slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
			AddSource: false,
			Level:     slog.LevelInfo,
		}),
	}
	if cfg.Instrumentation.OTLPEndpoint != "" && cfg.Instrumentation.OTLPLogging {
		handlers = append(handlers, otelslog.NewHandler("csghub-server"))
	}
	defaultClient.logger = slog.New(commonlog.NewRedactingHandler(slogmulti.Fanout(handlers...)))

	if !cfg.Proxy.Enable || cfg.Proxy.URL == "" {
		return defaultClient
	}
	proxyHosts := cfg.Proxy.Hosts
	proxyURL, err := url.Parse(cfg.Proxy.URL)
	if err != nil {
		slog.Error("failed to parse proxy url", "url", cfg.Proxy.URL, "error", err)
		return defaultClient
	}

	for _, host := range proxyHosts {
		if strings.Contains(endpoint, host) {
			defaultClient.hc = &http.Client{
				Transport: otelhttp.NewTransport(&http.Transport{
					Proxy: http.ProxyURL(proxyURL),
				}),
			}
			return defaultClient
		}
	}

	return defaultClient
}

// WrapTransport adds an observer without replacing proxy, tracing, timeout or retry settings.
// Configure clients before sharing them between goroutines.
func (c *HttpClient) WrapTransport(wrap func(http.RoundTripper) http.RoundTripper) *HttpClient {
	if wrap != nil {
		c.hc.Transport = wrap(c.hc.Transport)
	}
	return c
}

// WithRetry sets the total number of attempts for the requests. retry number is n-1
// 0 - means forever retry req | 1 - means no retry, n - means retry n-1 times
func (c *HttpClient) WithRetry(attempts uint) *HttpClient {
	c.retry = max(attempts, 1)
	return c
}

func (c *HttpClient) WithDelay(delay time.Duration) *HttpClient {
	c.retryDelay = delay
	return c
}

func (c *HttpClient) SetTimeout(timeout time.Duration) {
	c.hc.Timeout = timeout
}

// Get decodes a successful response and preserves remote HTTP authorization status on failure.
func (c *HttpClient) Get(ctx context.Context, path string, outObj interface{}) error {
	fullPath := fmt.Sprintf("%s%s", c.endpoint, path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullPath, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	for _, opt := range c.authOpts {
		opt.Set(req)
	}

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return responseStatusError(resp, path)
	}
	err = json.NewDecoder(resp.Body).Decode(outObj)
	if err != nil {
		return fmt.Errorf("failed to decode resp body in HttpClient.Get, err:%w", err)
	}
	return nil
}

// Post sends JSON and preserves remote HTTP authorization status on failure.
func (c *HttpClient) Post(ctx context.Context, path string, data interface{}, outObj interface{}) error {
	fullPath := fmt.Sprintf("%s%s", c.endpoint, path)
	var body io.Reader
	if data != nil {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("failed to marshal data: %w", err)
		}
		body = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullPath, body)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	for _, opt := range c.authOpts {
		opt.Set(req)
	}

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return responseStatusError(resp, path)
	}

	if outObj != nil {
		err = json.NewDecoder(resp.Body).Decode(outObj)
		if err != nil {
			return fmt.Errorf("failed to decode resp body in HttpClient.Post, err:%w", err)
		}
	}

	return nil
}

func (c *HttpClient) Do(req *http.Request) (resp *http.Response, err error) {
	ctx := req.Context()
	fullPath := commonlog.SafeURLString(req.URL.String())
	traceID := trace.PropagateTrace(ctx, req.Header)
	startTime := time.Now()
	retryTime := time.Now()
	err = retry.Do(
		func() error {
			var doErr error
			retryTime = time.Now()
			// resp will be closed by caller and OnRetry
			r, doErr := c.hc.Do(req)
			if doErr != nil {
				if r != nil {
					_ = r.Body.Close()
				}
				return fmt.Errorf("failed to do http request, path:%s, err:%w", fullPath, commonlog.SafeError(doErr))
			}
			resp = r
			return nil
		},
		retry.Attempts(c.retry),
		retry.Delay(c.retryDelay),
		retry.OnRetry(func(n uint, err error) {
			if n == 0 {
				return
			}
			retryLatency := time.Since(retryTime).Milliseconds()
			c.logger.InfoContext(ctx, "retrying http request",
				slog.String("trace_id", traceID),
				slog.String("method", req.Method),
				slog.String("url", fullPath),
				slog.Uint64("retry_attempt", uint64(n)),
				slog.Int64("latency(ms)", retryLatency),
				slog.String("error", err.Error()),
			)
		}),
	)
	latency := time.Since(startTime).Milliseconds()

	if err != nil {
		c.logger.ErrorContext(ctx, "http request failed after retries",
			slog.String("trace_id", traceID),
			slog.String("method", req.Method),
			slog.String("url", fullPath),
			slog.Int64("latency(ms)", latency),
			slog.String("error", err.Error()),
		)
		return nil, err
	} else {
		c.logger.InfoContext(ctx, "http request",
			slog.String("trace_id", traceID),
			slog.String("method", req.Method),
			slog.String("url", fullPath),
			slog.Int("status", resp.StatusCode),
			slog.Int64("latency(ms)", latency),
		)
	}

	return resp, nil
}

func (c *HttpClient) PostResponse(ctx context.Context, path string, data interface{}) (*http.Response, error) {
	fullPath := fmt.Sprintf("%s%s", c.endpoint, path)
	var body io.Reader
	if data != nil {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal data: %w", err)
		}
		body = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	for _, opt := range c.authOpts {
		opt.Set(req)
	}

	return c.Do(req)
}

// HTTPStatusError preserves a remote HTTP status without exposing response bodies or credentials.
type HTTPStatusError struct {
	StatusCode    int
	Path          string
	cause         error
	routeNotFound bool
}

// Error retains the existing client error format for non-successful responses.
func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("failed to get response, path:%s, status:%d", e.Path, e.StatusCode)
}

// Unwrap preserves recognized business errors across service boundaries.
func (e *HTTPStatusError) Unwrap() error { return e.cause }

// IsDependencyUnavailable identifies a local dependency timeout or a remote 503.
func IsDependencyUnavailable(err error) bool {
	var status *HTTPStatusError
	return errorx.IsDependencyTimeout(err) || (errors.As(err, &status) && status.StatusCode == http.StatusServiceUnavailable)
}

var ginDefaultRouteNotFoundBody = []byte("404 page not found")

// responseStatusError preserves known business errors when both status and code match.
func responseStatusError(resp *http.Response, path string) error {
	err := &HTTPStatusError{StatusCode: resp.StatusCode, Path: commonlog.SafeURLString(path)}
	if resp.StatusCode == http.StatusNotFound {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
		if readErr != nil || len(raw) > 4096 {
			return err
		}
		ctValues := resp.Header.Values("Content-Type")
		if len(ctValues) == 1 {
			mediaType, params, parseErr := mime.ParseMediaType(ctValues[0])
			if parseErr == nil && mediaType == "text/plain" &&
				(len(params) == 0 || (len(params) == 1 && strings.EqualFold(params["charset"], "utf-8"))) &&
				bytes.Equal(raw, ginDefaultRouteNotFoundBody) {
				err.routeNotFound = true
				return err
			}
			if parseErr == nil && mediaType == "application/json" {
				var body struct {
					Msg string `json:"msg"`
				}
				if json.Unmarshal(raw, &body) == nil && body.Msg == errorx.ErrNotFound.Error() {
					err.cause = errorx.ErrNotFound
				}
			}
			return err
		}
		if len(ctValues) == 0 {
			var body struct {
				Msg string `json:"msg"`
			}
			if json.Unmarshal(raw, &body) == nil && body.Msg == errorx.ErrNotFound.Error() {
				err.cause = errorx.ErrNotFound
			}
		}
		return err
	}
	var expected error
	switch resp.StatusCode {
	case http.StatusForbidden:
		expected = errorx.ErrAccountBanned
	case http.StatusBadRequest:
		expected = errorx.ErrAccessTokenLimitReached
	default:
		return err
	}
	var body struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) == nil && body.Code == expected.Error() {
		err.cause = expected
	}
	return err
}
