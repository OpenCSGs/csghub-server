package llm

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestModerationClientRejectsPrivateEndpointUnlessAllowed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Safety: Safe"}}]}`))
	}))
	defer server.Close()
	endpoint := server.URL + "/v1/chat/completions"
	request := types.LLMReqBody{
		Model:    "guard",
		Messages: []types.LLMMessage{{Role: "user", Content: "hello"}},
	}

	_, err := NewModerationClient(false).Chat(t.Context(), endpoint, "", nil, request)
	require.Error(t, err, "public-address policy must reject a loopback endpoint")

	content, err := NewModerationClient(true).Chat(t.Context(), endpoint, "", nil, request)
	require.NoError(t, err)
	require.Equal(t, "Safety: Safe", content)
}
