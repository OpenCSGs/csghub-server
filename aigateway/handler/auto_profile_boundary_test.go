package handler

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"opencsg.com/csghub-server/aigateway/types"
	"testing"
)

func TestArchiveProxyStripsRouterHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get(types.HeaderRouterAutoProfile))
		require.Empty(t, r.Header.Get(chatRouteMetadataRequestHeader))
		require.Equal(t, "kept", r.Header.Get("X-Test-Ordinary"))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	proxy, err := newArchiveProxy(upstream.URL)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/v1/audio/voices?model=physical", nil)
	req.Header.Set(types.HeaderRouterAutoProfile, "quality")
	req.Header.Set(chatRouteMetadataRequestHeader, "Probe")
	req.Header.Set("X-Test-Ordinary", "kept")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req, "/v1/audio/voices", "")
	require.Equal(t, http.StatusNoContent, w.Code)
}
