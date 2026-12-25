package handler

import (
	"context"
	"net/http"

	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/proxy"
)

// newArchiveProxy is shared by every Gateway inference protocol, including unknown future bodies.
// Capture runs after the proxy Director and before response transformations.
// Caller credentials (Authorization, Proxy-Authorization, Cookie, X-Api-Key, Api-Key)
// must be stripped BEFORE server-configured upstream auth headers are injected
// (e.g. via types.ApplyRequestAuthHeadersToRequest or proxy.WithoutAuthCredentials).
//
// Hop-by-hop auth boundary:
// Go's httputil.ReverseProxy removes RFC 9110 hop-by-hop headers (both
// Proxy-Authorization and any header names nominated in an inbound Connection
// header) AFTER Director returns. types.ApplyRequestAuthHeadersToRequest and
// prepareSandboxProxyRequest carry server-configured upstream auth headers via
// proxy.WithTrustedUpstreamHeaders, which builder/proxy's transport wrapper
// injects after ReverseProxy hop-by-hop cleanup completes and before
// inferenceOriginTransport and httparchive.WrapTransport run.
func newArchiveProxy(target string, options ...proxy.ReverseProxyOption) (proxy.ReverseProxy, error) {
	options = append(options,
		proxy.WithTransport(inferenceOriginTransport{base: httparchive.WrapTransport(nil)}),
		proxy.WithoutRequestHeaders(types.HeaderRouterAutoProfile, chatRouteMetadataRequestHeader),
		proxy.WithoutRequestQueryParams("jwt", "jwt_token"),
	)
	return proxy.NewReverseProxy(target, options...)
}

// newDirectProxy creates a reverse proxy without httparchive body/WebSocket capture.
// Non-inference proxies (sandbox, agent, MCP) use this so user sessions, tool
// parameters, credentials, and raw WebSocket frames are never archived to OSS.
func newDirectProxy(target string, options ...proxy.ReverseProxyOption) (proxy.ReverseProxy, error) {
	options = append(options,
		proxy.WithoutRequestHeaders(types.HeaderRouterAutoProfile, chatRouteMetadataRequestHeader),
		proxy.WithoutRequestQueryParams("jwt", "jwt_token"),
	)
	return proxy.NewReverseProxy(target, options...)
}

type inferenceProxyRequestKey struct{}

// WithInferenceProxyRequest marks a request routed to model inference.
func WithInferenceProxyRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, inferenceProxyRequestKey{}, true)
}

type inferenceOriginTransport struct {
	base http.RoundTripper
}

func (t inferenceOriginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// ReverseProxy has already removed RFC 9110 hop-by-hop headers and only
	// restores Upgrade for a valid upgrade request.
	inference, _ := req.Context().Value(inferenceProxyRequestKey{}).(bool)
	if inference && len(req.Header.Values("Origin")) > 0 && req.Header.Get("Upgrade") == "" {
		req = req.Clone(req.Context())
		req.Header.Del("Origin")
	}
	return t.base.RoundTrip(req)
}
