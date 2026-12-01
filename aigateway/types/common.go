package types

import (
	"net/http"
	"opencsg.com/csghub-server/aigateway/httparchive"

	commontypes "opencsg.com/csghub-server/common/types"
)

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

// ApplyRequestAuthHeaders removes inbound gateway credentials and then applies
// the upstream's configured auth headers. A nil/empty authHeadStr deliberately
// leaves the request unauthenticated instead of forwarding the gateway key.
func ApplyRequestAuthHeaders(header http.Header, authHeadStr string) error {
	for _, headerName := range inboundCredentialHeaders {
		header.Del(headerName)
	}
	authMap, err := commontypes.ParseAuthHeaders(authHeadStr)
	if err != nil {
		return err
	}
	for authKey, authVal := range authMap {
		httparchive.RegisterAuthHeader(authKey)
		header.Set(authKey, authVal)
	}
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
