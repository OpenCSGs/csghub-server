package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jarcoal/httpmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
)

// TestMain activates the default HTTP mock for tests that use the package transport.
func TestMain(m *testing.M) {
	httpmock.Activate()
	defer httpmock.DeactivateAndReset()
	m.Run()
}

// mockRPCTransport installs a transport whose responders belong to one client.
func mockRPCTransport(client *HttpClient) *httpmock.MockTransport {
	transport := httpmock.NewMockTransport()
	client.hc.Transport = transport
	return transport
}

func TestNewHttpClient(t *testing.T) {
	client := NewHttpClient("http://test.com")
	assert.NotNil(t, client)
	assert.NotNil(t, client.logger)
	assert.Equal(t, uint(1), client.retry)
}

func TestHttpClient_WithRetry(t *testing.T) {
	client := NewHttpClient("http://test.com")
	client.WithRetry(5)
	assert.Equal(t, uint(5), client.retry)
}

func TestHttpClient_Get(t *testing.T) {
	httpmock.RegisterResponder("GET", "http://test.com/api/v1/test",
		httpmock.NewStringResponder(200, `{"message": "success"}`))

	client := NewHttpClient("http://test.com")
	var result map[string]interface{}
	err := client.Get(context.Background(), "/api/v1/test", &result)

	assert.NoError(t, err)
	assert.Equal(t, "success", result["message"])
}

func TestHttpClient_Get_WithRetry(t *testing.T) {
	client := NewHttpClient("http://test.com").WithRetry(3)
	// Count attempts on this client's transport without resetting the package mock.
	transport := mockRPCTransport(client)
	responder := httpmock.NewErrorResponder(errors.New("network error"))
	transport.RegisterResponder("GET", "http://test.com/api/v1/retry", responder)

	var result map[string]interface{}
	err := client.Get(context.Background(), "/api/v1/retry", &result)

	assert.Error(t, err)
	// 1 initial attempt + 2 retries = 3 calls
	assert.Equal(t, 3, transport.GetTotalCallCount())
}

func TestHttpClient_DoDoesNotExposeURLCredentialOnError(t *testing.T) {
	const secret = "query-secret"
	httpmock.RegisterResponder(http.MethodGet, "http://test.com/fail?access_token="+secret, httpmock.NewErrorResponder(errors.New("network error")))
	client := NewHttpClient("http://test.com")
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://test.com/fail?access_token="+secret, nil)
	require.NoError(t, err)

	response, err := client.Do(request)
	if response != nil {
		defer response.Body.Close()
	}

	require.Error(t, err)
	require.NotContains(t, err.Error(), secret)
	require.Contains(t, err.Error(), "%5BREDACTED%5D")
}

func TestHttpClient_Post(t *testing.T) {
	httpmock.RegisterResponder("POST", "http://test.com/api/v1/test",
		func(req *http.Request) (*http.Response, error) {
			var reqBody map[string]interface{}
			if err := json.NewDecoder(req.Body).Decode(&reqBody); err != nil {
				return httpmock.NewStringResponse(400, ""), nil
			}
			assert.Equal(t, "value", reqBody["key"])
			resp, err := httpmock.NewJsonResponse(200, map[string]interface{}{"status": "created"})
			return resp, err
		},
	)

	client := NewHttpClient("http://test.com")
	requestData := map[string]interface{}{"key": "value"}
	var result map[string]interface{}
	err := client.Post(context.Background(), "/api/v1/test", requestData, &result)

	assert.NoError(t, err)
	assert.Equal(t, "created", result["status"])
}

func TestHttpClient_PostResponse(t *testing.T) {
	// Create a mock server
	httpmock.RegisterResponder("POST", "http://test.com/api/v1/post-resp",
		httpmock.NewStringResponder(http.StatusCreated, "created"))

	// Create an instance of HttpClient
	client := NewHttpClient("http://test.com")

	// Define the request data
	requestData := map[string]string{"key": "value"}

	// Call the PostResponse method
	resp, err := client.PostResponse(context.Background(), "/api/v1/post-resp", requestData)
	require.NoError(t, err)
	defer resp.Body.Close()

	// Check the response
	require.Equal(t, http.StatusCreated, resp.StatusCode)
}

// TestAccountStatusRemoteErrors preserves explicit account denial across GET and POST calls only.
func TestAccountStatusRemoteErrors(t *testing.T) {
	for _, banned := range []bool{true, false} {
		t.Run(fmt.Sprint(banned), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				code := "AUTH-ERR-9"
				if banned {
					code = errorx.ErrAccountBanned.Code()
				}
				_, err := fmt.Fprintf(w, `{"code":%q}`, code)
				require.NoError(t, err)
			}))
			defer server.Close()
			client := NewHttpClient(server.URL)
			client.hc = server.Client()
			for _, err := range []error{client.Get(context.Background(), "/verify", nil), client.Post(context.Background(), "/exchange", nil, nil)} {
				require.Error(t, err)
				require.Equal(t, banned, errors.Is(err, errorx.ErrAccountBanned))
				var status *HTTPStatusError
				require.ErrorAs(t, err, &status)
				require.Equal(t, 403, status.StatusCode)
			}
		})
	}
}
