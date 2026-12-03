package types

import (
	"net/http"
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
