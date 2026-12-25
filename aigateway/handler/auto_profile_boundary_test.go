package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestArchiveProxyStripsRouterHeaders(t *testing.T) {
	const body = "data: {}\n\n"
	received := make(chan http.Header, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer upstream.Close()
	proxy, err := newArchiveProxy(upstream.URL)
	require.NoError(t, err)
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1/audio/voices"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set(types.HeaderRouterAutoProfile, "quality")
			req.Header.Set(chatRouteMetadataRequestHeader, "Probe-EOF 0123456789abcdef0123456789abcdef")
			req.Header.Set("X-Test-Ordinary", "kept")
			w := httptest.NewRecorder()

			proxy.ServeHTTP(w, req, path, "")

			require.Equal(t, http.StatusOK, w.Code)
			header := <-received
			require.Empty(t, header.Values(types.HeaderRouterAutoProfile))
			require.Empty(t, header.Values(chatRouteMetadataRequestHeader))
			require.Equal(t, "kept", header.Get("X-Test-Ordinary"))
			require.Equal(t, body, w.Body.String())
		})
	}
}
