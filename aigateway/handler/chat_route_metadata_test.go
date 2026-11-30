package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
)

func TestChatRouteMetadataRequiresAuthorizedOptIn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tokenID int64
		optIn   string
		want    bool
	}{
		{"authorized", 42, "Probe", true},
		{"ordinary", 42, "", false},
		{"numeric opt-in", 42, "1", false},
		{"another authenticated key", 43, "Probe", true},
		{"unauthenticated", 0, "Probe", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set(chatRouteMetadataRequestHeader, tc.optIn)
			if tc.tokenID != 0 {
				httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)
				httpbase.SetCurrentTokenID(c, tc.tokenID)
			}
			captureChatRouteMetadata(c)
			require.Equal(t, tc.want, c.GetBool(chatRouteMetadataContextKey))
			require.Empty(t, c.Request.Header.Get(chatRouteMetadataRequestHeader))
		})
	}
}

func TestChatRouteMetadataComesFromCommittedAttempt(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	primary := newChatRetryResponseWriter(downstream)
	primary.routedModel = "primary"
	primary.Header().Set(chatRoutedModelHeader, "spoofed")
	primary.WriteHeader(http.StatusBadGateway)
	require.Empty(t, downstream.Header().Get(chatRoutedModelHeader))

	fallback := newChatRetryResponseWriter(downstream)
	fallback.routedModel = "fallback"
	fallback.Header().Set(chatRoutedModelHeader, "spoofed")
	fallback.WriteHeader(http.StatusOK)
	body := []byte("data: {\"model\":\"provider-model\"}\n\n")
	_, err := fallback.Write(body)
	require.NoError(t, err)
	require.Equal(t, "fallback", downstream.Header().Get(chatRoutedModelHeader))
	require.Equal(t, body, downstream.body.Bytes())
}

func TestChatRouteMetadataStripsUntrustedResponseHeader(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)
	writer.Header().Set(chatRoutedModelHeader, "spoofed")
	writer.WriteHeader(http.StatusOK)
	require.Empty(t, downstream.Header().Get(chatRoutedModelHeader))
}
