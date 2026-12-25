package types

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func inboundGatewayHeaders() http.Header {
	header := http.Header{}
	header.Set("Authorization", "Bearer gk_organization_shared_key")
	header.Set("Proxy-Authorization", "Bearer proxy-key")
	header.Set("Cookie", "user_token=session")
	header.Set("X-Api-Key", "client-api-key")
	header.Set("Api-Key", "client-api-key-2")
	return header
}

func requireInboundCredentialsCleared(t *testing.T, header http.Header) {
	t.Helper()
	require.Empty(t, header.Get("Proxy-Authorization"))
	require.Empty(t, header.Get("Cookie"))
	require.Empty(t, header.Get("X-Api-Key"))
	require.Empty(t, header.Get("Api-Key"))
}

func TestApplyRequestAuthHeaders_JSON(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, `{"Authorization":"Bearer provider-token","X-Test":"ok"}`)
	require.NoError(t, err)
	require.Equal(t, "Bearer provider-token", header.Get("Authorization"))
	require.Equal(t, "ok", header.Get("X-Test"))
	requireInboundCredentialsCleared(t, header)
}

func TestApplyRequestAuthHeaders_BearerString(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, "Bearer provider-token")
	require.NoError(t, err)
	require.Equal(t, "Bearer provider-token", header.Get("Authorization"))
	requireInboundCredentialsCleared(t, header)
}

func TestApplyRequestAuthHeaders_CustomHeaderOnly(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, `{"X-Custom-Auth":"provider"}`)
	require.NoError(t, err)
	require.Equal(t, "provider", header.Get("X-Custom-Auth"))
	// The gateway's own bearer must not survive when the upstream uses a
	// different auth header.
	require.Empty(t, header.Get("Authorization"))
	requireInboundCredentialsCleared(t, header)
}

func TestApplyRequestAuthHeaders_Invalid(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, "not-json")
	require.Error(t, err)
	require.Empty(t, header.Get("Authorization"))
	requireInboundCredentialsCleared(t, header)
}

func TestApplyRequestAuthHeaders_Empty(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, "")
	require.NoError(t, err)
	require.Empty(t, header.Get("Authorization"))
	requireInboundCredentialsCleared(t, header)
}

func TestApplyRequestAuthHeaders_EmptyStripsCallerAuthorization(t *testing.T) {
	header := http.Header{}
	header.Set("Authorization", "Bearer user-api-key")
	err := ApplyRequestAuthHeaders(header, "")
	require.NoError(t, err)
	require.Empty(t, header.Get("Authorization"))
}

func TestApplyRequestAuthHeaders_ReplacesCallerAuthorization(t *testing.T) {
	header := http.Header{}
	header.Set("Authorization", "Bearer user-api-key")
	err := ApplyRequestAuthHeaders(header, "Bearer provider-token")
	require.NoError(t, err)
	require.Equal(t, "Bearer provider-token", header.Get("Authorization"))
}

func TestApplyRequestAuthHeaders_ProviderCookieAndProxyAuthReplaceCallerCredentials(t *testing.T) {
	header := inboundGatewayHeaders()
	err := ApplyRequestAuthHeaders(header, `{"Cookie":"provider_session=upstream","Proxy-Authorization":"Basic upstream-proxy"}`)
	require.NoError(t, err)
	require.Empty(t, header.Get("Authorization"))
	require.Empty(t, header.Get("X-Api-Key"))
	require.Empty(t, header.Get("Api-Key"))
	require.Equal(t, "provider_session=upstream", header.Get("Cookie"))
	require.Equal(t, "Basic upstream-proxy", header.Get("Proxy-Authorization"))
}

func TestApplyRequestAuthHeadersToRequest_UpstreamAuthHeadersBoundaryAndFallbackClear(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header = inboundGatewayHeaders()

	// Primary upstream configures Authorization + Cookie + Proxy-Authorization + custom header.
	err := ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer primary-key","Cookie":"provider_session=primary","proxy-authorization":"Basic primary-proxy","X-Custom-Auth":"primary-custom"}`)
	require.NoError(t, err)
	require.Equal(t, "Bearer primary-key", req.Header.Get("Authorization"))
	require.Equal(t, "provider_session=primary", req.Header.Get("Cookie"))
	require.Equal(t, "Basic primary-proxy", req.Header.Get("Proxy-Authorization"))
	require.Equal(t, "primary-custom", req.Header.Get("X-Custom-Auth"))
	primaryCtxHeaders := UpstreamAuthHeaders(req.Context())
	require.Equal(t, "Bearer primary-key", primaryCtxHeaders.Get("Authorization"))
	require.Equal(t, "provider_session=primary", primaryCtxHeaders.Get("Cookie"))
	require.Equal(t, "Basic primary-proxy", primaryCtxHeaders.Get("Proxy-Authorization"))
	require.Equal(t, "primary-custom", primaryCtxHeaders.Get("X-Custom-Auth"))

	// Mutating the returned clone must not corrupt stored context headers.
	primaryCtxHeaders.Set("Authorization", "Bearer mutated")
	require.Equal(t, "Bearer primary-key", UpstreamAuthHeaders(req.Context()).Get("Authorization"))

	// Fallback upstream without Proxy-Authorization / Cookie / X-Custom-Auth must clear both header and context.
	err = ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer fallback-key","X-Fallback-Auth":"fallback-custom"}`)
	require.NoError(t, err)
	require.Equal(t, "Bearer fallback-key", req.Header.Get("Authorization"))
	require.Equal(t, "fallback-custom", req.Header.Get("X-Fallback-Auth"))
	require.Empty(t, req.Header.Get("Cookie"))
	require.Empty(t, req.Header.Get("Proxy-Authorization"))
	require.Empty(t, req.Header.Get("X-Custom-Auth"))
	fallbackCtxHeaders := UpstreamAuthHeaders(req.Context())
	require.Len(t, fallbackCtxHeaders, 2)
	require.Equal(t, "Bearer fallback-key", fallbackCtxHeaders.Get("Authorization"))
	require.Equal(t, "fallback-custom", fallbackCtxHeaders.Get("X-Fallback-Auth"))

	// Set again, then fail with invalid AuthHead: header and context must be cleared fail-closed.
	require.NoError(t, ApplyRequestAuthHeadersToRequest(req, `{"Proxy-Authorization":"Basic temp-proxy","X-Temp-Auth":"temp-secret"}`))
	require.Equal(t, "Basic temp-proxy", UpstreamAuthHeaders(req.Context()).Get("Proxy-Authorization"))
	require.Error(t, ApplyRequestAuthHeadersToRequest(req, "not-json"))
	require.Empty(t, req.Header.Get("Proxy-Authorization"))
	require.Empty(t, req.Header.Get("X-Temp-Auth"))
	require.Nil(t, UpstreamAuthHeaders(req.Context()))

	// Empty AuthHead clears prior context headers as well.
	require.NoError(t, ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer another-key"}`))
	require.Equal(t, "Bearer another-key", UpstreamAuthHeaders(req.Context()).Get("Authorization"))
	require.NoError(t, ApplyRequestAuthHeadersToRequest(req, ""))
	require.Empty(t, req.Header.Get("Authorization"))
	require.Nil(t, UpstreamAuthHeaders(req.Context()))

	// Nil safety.
	require.NoError(t, ApplyRequestAuthHeadersToRequest(nil, `{"Proxy-Authorization":"Basic ignored"}`))
	require.Nil(t, UpstreamAuthHeaders(nil)) //nolint:staticcheck // Exercise the nil-context guard explicitly.
}
