package types

import (
	"context"
	"net/http"
	"sort"

	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/builder/proxy"
	commontypes "opencsg.com/csghub-server/common/types"
)

// WithUpstreamAuthHeaders stores the server-configured upstream auth headers on
// ctx so builder/proxy's transport wrapper injects them after httputil.ReverseProxy
// removes RFC 9110 hop-by-hop headers (both Proxy-Authorization and any header
// names nominated by an inbound Connection header). Passing nil or an empty
// header map explicitly clears any prior upstream credentials on fallback,
// retry, or signed download attempts.
func WithUpstreamAuthHeaders(ctx context.Context, headers http.Header) context.Context {
	return proxy.WithTrustedUpstreamHeaders(ctx, headers)
}

// UpstreamAuthHeaders returns a clone of the server-configured upstream auth
// headers stored on ctx, or nil if none are set.
func UpstreamAuthHeaders(ctx context.Context) http.Header {
	return proxy.TrustedUpstreamHeaders(ctx)
}

// inboundCredentialHeaders are credentials issued to the gateway (the caller's
// Authorization/Cookie and common API-key headers). They must never be
// forwarded to a model upstream: an upstream that does not configure an auth
// header would otherwise receive the gateway's shared organization key.
var inboundCredentialHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-Api-Key",
	"Api-Key",
}

func applyParsedAuthHeaders(header http.Header, authHeadStr string) (http.Header, error) {
	for _, headerName := range inboundCredentialHeaders {
		header.Del(headerName)
	}
	authMap, err := commontypes.ParseAuthHeaders(authHeadStr)
	if err != nil {
		return nil, err
	}
	if len(authMap) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(authMap))
	for authKey := range authMap {
		keys = append(keys, authKey)
	}
	sort.Strings(keys)
	trusted := make(http.Header, len(keys))
	for _, authKey := range keys {
		authVal := authMap[authKey]
		httparchive.RegisterAuthHeader(authKey)
		header.Set(authKey, authVal)
		trusted.Set(authKey, authVal)
	}
	return trusted, nil
}

// ApplyRequestAuthHeaders removes inbound gateway credentials and then applies
// the upstream's configured auth headers. A nil/empty authHeadStr deliberately
// leaves the request unauthenticated instead of forwarding the gateway key.
func ApplyRequestAuthHeaders(header http.Header, authHeadStr string) error {
	_, err := applyParsedAuthHeaders(header, authHeadStr)
	return err
}

// ApplyRequestAuthHeadersToRequest removes inbound gateway credentials and any
// previously applied upstream auth headers from req.Header, applies the
// upstream's configured auth headers, and carries the trusted upstream header
// set across the httputil.ReverseProxy hop-by-hop boundary via req.Context().
// When authHeadStr is empty or invalid, any prior trusted upstream auth headers
// on req.Context() are explicitly cleared fail-closed so fallback attempts
// never leak a previous upstream's credentials.
func ApplyRequestAuthHeadersToRequest(req *http.Request, authHeadStr string) error {
	if req == nil {
		return nil
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	for prevKey := range UpstreamAuthHeaders(req.Context()) {
		req.Header.Del(prevKey)
	}
	trusted, err := applyParsedAuthHeaders(req.Header, authHeadStr)
	if err != nil {
		*req = *req.WithContext(WithUpstreamAuthHeaders(req.Context(), nil))
		return err
	}
	*req = *req.WithContext(WithUpstreamAuthHeaders(req.Context(), trusted))
	return nil
}

// ShouldAttemptFailureStatus evaluates fail status codes to see if AIGateway should retry.
// - 499 is a client-closed connection and should not be retried.
// - 400 indicates a client argument error and should not be retried.
// Returns true for other status codes greater than 400.
func ShouldAttemptFailureStatus(statusCode int) bool {
	return statusCode > http.StatusBadRequest && statusCode != 499
}

// IsCircuitNeutralStatus reports whether an upstream HTTP status carries no
// signal about upstream availability, so it must not be recorded by the
// circuit breaker in either direction. 429 means the upstream responded but
// is throttling, and 499 means the client gave up before the upstream
// finished. Neither may count as a failure that opens the circuit, nor as a
// success that could spuriously close a half-open circuit.
func IsCircuitNeutralStatus(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode == 499
}
