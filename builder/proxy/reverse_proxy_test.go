package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	commonutils "opencsg.com/csghub-server/common/utils/common"
)

func TestReverseProxy_AcceptEncodingDefaultGzip(t *testing.T) {
	var downstreamAcceptEncoding string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstreamAcceptEncoding = r.Header.Get("Accept-Encoding")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	resp := httptest.NewRecorder()
	require.NoError(t, serveHTTPWithError(t, rp, resp, req))

	require.Equal(t, http.StatusOK, resp.Code)
	require.Equal(t, "gzip", downstreamAcceptEncoding)
}

func TestReverseProxy_AcceptEncodingDisabled(t *testing.T) {
	var downstreamAcceptEncoding string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstreamAcceptEncoding = r.Header.Get("Accept-Encoding")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL, WithoutAcceptEncoding())
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "br")
	resp := httptest.NewRecorder()
	require.NoError(t, serveHTTPWithError(t, rp, resp, req))

	require.Equal(t, http.StatusOK, resp.Code)
	require.Equal(t, "identity", downstreamAcceptEncoding)
}

func TestReverseProxy_RemovesConfiguredRequestHeaders(t *testing.T) {
	var authorization, cookie, preserved string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		cookie = r.Header.Get("Cookie")
		preserved = r.Header.Get("X-Preserved")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL, WithoutRequestHeaders("Authorization", "Cookie"))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("X-Preserved", "value")
	resp := httptest.NewRecorder()
	require.NoError(t, serveHTTPWithError(t, rp, resp, req))

	require.Equal(t, http.StatusOK, resp.Code)
	require.Empty(t, authorization)
	require.Empty(t, cookie)
	require.Equal(t, "value", preserved)
}

func TestReverseProxy_AppliesResponseModifiersInOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Value", "initial")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL,
		WithResponseModifier(func(resp *http.Response) error {
			resp.Header.Set("X-Value", resp.Header.Get("X-Value")+"-first")
			return nil
		}),
		WithResponseModifier(func(resp *http.Response) error {
			resp.Header.Set("X-Value", resp.Header.Get("X-Value")+"-second")
			return nil
		}),
	)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	resp := httptest.NewRecorder()
	require.NoError(t, serveHTTPWithError(t, rp, resp, req))

	require.Equal(t, http.StatusAccepted, resp.Code)
	require.Equal(t, "initial-first-second", resp.Header().Get("X-Value"))
}

func TestReverseProxy_ResponseModifierErrorWritesBadGateway(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL, WithResponseModifier(func(*http.Response) error {
		return errors.New("invalid upstream response")
	}))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	resp := httptest.NewRecorder()
	require.ErrorContains(t, serveHTTPWithError(t, rp, resp, req), "invalid upstream response")

	require.Equal(t, http.StatusBadGateway, resp.Code)
}

func TestReverseProxy_ContextCanceledWritesClientClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	resp := httptest.NewRecorder()
	require.ErrorIs(t, serveHTTPWithError(t, rp, resp, req), context.Canceled)

	require.Equal(t, commonutils.StatusClientClosedRequest, resp.Code)
}

func TestReverseProxy_RemovesConfiguredQueryParamsAndAuthCredentials(t *testing.T) {
	var gotAuth, gotProxyAuth, gotCookie, gotXAPIKey, gotAPIKey, gotPreserved, gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotProxyAuth = r.Header.Get("Proxy-Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotXAPIKey = r.Header.Get("X-Api-Key")
		gotAPIKey = r.Header.Get("Api-Key")
		gotPreserved = r.Header.Get("X-Preserved")
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rp, err := NewReverseProxy(server.URL+"?target=1&jwt=from-target", WithoutAuthCredentials())
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/?jwt=secret&jwt_token=secret2&keep=1", nil)
	req.Header.Set("Authorization", "Bearer user-jwt")
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Cookie", "opencsg_jwt_session=secret")
	req.Header.Set("X-Api-Key", "x-key")
	req.Header.Set("Api-Key", "api-key")
	req.Header.Set("X-Preserved", "ok")
	resp := httptest.NewRecorder()
	require.NoError(t, serveHTTPWithError(t, rp, resp, req))

	require.Equal(t, http.StatusOK, resp.Code)
	require.Empty(t, gotAuth)
	require.Empty(t, gotProxyAuth)
	require.Empty(t, gotCookie)
	require.Empty(t, gotXAPIKey)
	require.Empty(t, gotAPIKey)
	require.Equal(t, "ok", gotPreserved)
	require.Equal(t, "target=1&jwt=from-target&keep=1", gotQuery)
	require.NotContains(t, gotQuery, "secret")
}

func serveHTTPWithError(t *testing.T, rp ReverseProxy, w http.ResponseWriter, r *http.Request) error {
	t.Helper()
	errorReportingProxy, ok := rp.(ErrorReportingReverseProxy)
	require.True(t, ok)
	return errorReportingProxy.ServeHTTPWithError(w, r, "", "")
}

// import (
// 	"bytes"
// 	"io"
// 	"net/http"
// 	"net/http/httptest"
// 	"testing"

// 	"github.com/stretchr/testify/mock"
// 	"github.com/stretchr/testify/require"
// 	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
// 	"opencsg.com/csghub-server/builder/rpc"
// )

// func TestReverseProxy(t *testing.T) {
// 	// init a test http server for the backend service of reverse proxy
// 	hander := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
// 		w.WriteHeader(http.StatusOK)
// 		_, _ = w.Write([]byte("server response"))
// 	})
// 	server := httptest.NewServer(hander)
// 	rp, err := NewReverseProxy(server.URL)
// 	if err != nil {
// 		t.Fatalf("failed to create reverse proxy: %v", err)
// 	}

// 	// http test request
// 	reqBody := bytes.NewBufferString("hello world")
// 	req := httptest.NewRequest(http.MethodGet, "/", reqBody)
// 	respWriter := httptest.NewRecorder()
// 	rp.ServeHTTP(respWriter, req, "")

// 	require.True(t, respWriter.Code == http.StatusOK)
// 	require.Equal(t, respWriter.Body.String(), "server response")

// }

// func TestReverseProxy_RequestModNotPass(t *testing.T) {
// 	// init a test http server for the backend service of reverse proxy
// 	hander := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
// 		// make sure we keep the requesty body after moderation
// 		requestBodyContent, err := io.ReadAll(r.Body)
// 		require.NoError(t, err)
// 		require.Equal(t, "sensitive content", string(requestBodyContent))

// 		w.WriteHeader(http.StatusOK)
// 		_, _ = w.Write([]byte("server response"))
// 	})
// 	server := httptest.NewServer(hander)
// 	rp, err := NewReverseProxy(server.URL)
// 	if err != nil {
// 		t.Fatalf("failed to create reverse proxy: %v", err)
// 	}
// 	mockModSvcClient := mockrpc.NewMockModerationSvcClient(t)
// 	mockModSvcClient.EXPECT().PassTextCheck(mock.Anything, "comment_detection", "sensitive content").Return(&rpc.CheckResult{
// 		IsSensitive: true,
// 		Reason:      "sensitive content detected",
// 	}, nil)
// 	//enable moderation
// 	rp.WithModeration(mockModSvcClient)

// 	reqBody := bytes.NewBufferString("sensitive content")
// 	// can't use httptest.NewRequest which dont support GetBody method
// 	req, _ := http.NewRequest(http.MethodGet, "/", reqBody)
// 	respWriter := httptest.NewRecorder()
// 	rp.ServeHTTP(respWriter, req, "")

// 	require.True(t, respWriter.Code == http.StatusBadRequest)
// 	require.Equal(t, respWriter.Body.String(), "sensitive content detected in request body:sensitive content detected")
// }

// func TestReverseProxy_ResponseModNotPass(t *testing.T) {
// 	// init a test http server for the backend service of reverse proxy
// 	hander := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
// 		// make sure we keep the requesty body after moderation
// 		requestBodyContent, err := io.ReadAll(r.Body)
// 		require.NoError(t, err)
// 		require.Equal(t, "normal request body", string(requestBodyContent))

// 		w.WriteHeader(http.StatusOK)
// 		_, _ = w.Write([]byte("sensitive content"))
// 	})
// 	server := httptest.NewServer(hander)
// 	rp, err := NewReverseProxy(server.URL)
// 	if err != nil {
// 		t.Fatalf("failed to create reverse proxy: %v", err)
// 	}
// 	mockModSvcClient := mockrpc.NewMockModerationSvcClient(t)
// 	mockModSvcClient.EXPECT().PassTextCheck(mock.Anything, "comment_detection", "sensitive content").Return(&rpc.CheckResult{
// 		IsSensitive: true,
// 		Reason:      "sensitive content detected",
// 	}, nil)
// 	mockModSvcClient.EXPECT().PassTextCheck(mock.Anything, "comment_detection", "normal request body").Return(&rpc.CheckResult{
// 		IsSensitive: false,
// 	}, nil)
// 	//enable moderation
// 	rp.WithModeration(mockModSvcClient)

// 	reqBody := bytes.NewBufferString("normal request body")
// 	// can't use httptest.NewRequest which dont support GetBody method
// 	req, _ := http.NewRequest(http.MethodGet, "/", reqBody)
// 	respWriter := httptest.NewRecorder()
// 	rp.ServeHTTP(respWriter, req, "")

// 	require.True(t, respWriter.Code == http.StatusBadRequest)
// 	require.Equal(t, respWriter.Body.String(), "sensitive content detected in response body:sensitive content detected")
// }

// func TestReverseProxy_isTextContent(t *testing.T) {
// 	// init a test http server for the backend service of reverse proxy
// 	hander := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
// 		// make sure we keep the requesty body after moderation
// 		requestBodyContent, err := io.ReadAll(r.Body)
// 		require.NoError(t, err)
// 		require.Equal(t, "normal request body", string(requestBodyContent))

// 		w.WriteHeader(http.StatusOK)
// 		_, _ = w.Write([]byte("sensitive content"))
// 	})
// 	server := httptest.NewServer(hander)
// 	rp, err := NewReverseProxy(server.URL)
// 	if err != nil {
// 		t.Fatalf("failed to create reverse proxy: %v", err)
// 	}
// 	header := make(http.Header)
// 	require.False(t, rp.isTextContent(header))

// 	header.Set("Content-Type", "application/json")
// 	require.True(t, rp.isTextContent(header))

// 	header.Set("Content-Type", "text/event-stream;charset=utf-8")
// 	require.False(t, rp.isTextContent(header))
// }

// The transport observes the finalized upstream exchange, before response modifiers.
func TestReverseProxyTransportSeesFinalRequestAndRawResponse(t *testing.T) {
	payload := `{ "model":"jev", "unknown":{"nested":[1,2]} }`
	called := false
	rp, err := NewReverseProxy("http://upstream.invalid/base?version=2",
		WithoutAcceptEncoding(), WithTransport(archiveTestTransport(func(req *http.Request) (*http.Response, error) {
			called = true
			require.Equal(t, "/v1/systemone", req.URL.Path)
			require.Equal(t, "model.internal", req.Host)
			require.Equal(t, "identity", req.Header.Get("Accept-Encoding"))
			body, readErr := io.ReadAll(req.Body)
			require.NoError(t, readErr)
			require.Equal(t, payload, string(body))
			return &http.Response{StatusCode: 200, Header: http.Header{"X-Raw": []string{"yes"}}, Body: io.NopCloser(strings.NewReader("raw-response")), Request: req}, nil
		})), WithResponseModifier(func(resp *http.Response) error {
			require.True(t, called)
			require.Equal(t, "yes", resp.Header.Get("X-Raw"))
			resp.Header.Set("X-Modified", "yes")
			return nil
		}))
	require.NoError(t, err)
	w := httptest.NewRecorder()
	require.NoError(t, rp.(ErrorReportingReverseProxy).ServeHTTPWithError(w, httptest.NewRequest(http.MethodPost, "/client", strings.NewReader(payload)), "/v1/systemone", "model.internal"))
	require.True(t, called)
	require.Equal(t, "raw-response", w.Body.String())
	require.Equal(t, "yes", w.Header().Get("X-Modified"))
}

type archiveTestTransport func(*http.Request) (*http.Response, error)

func (f archiveTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReverseProxyStripsCallerQueryParamsBeforeMergingUpstreamTargetQuery(t *testing.T) {
	var observedQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observedQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	// Target URL mimics a provider-generated signed download URL containing jwt / jwt_token.
	rp, err := NewReverseProxy(
		upstream.URL+"/files/video.mp4?jwt=provider-signed-jwt&jwt_token=provider-signed-token&sig=valid",
		WithoutRequestQueryParams("jwt", "jwt_token"),
	)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/download?jwt=caller-secret&jwt_token=caller-secret-2&keep=1", nil)
	w := httptest.NewRecorder()
	rp.ServeHTTP(w, req, "", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, observedQuery, "caller-secret")
	require.Contains(t, observedQuery, "jwt=provider-signed-jwt")
	require.Contains(t, observedQuery, "jwt_token=provider-signed-token")
	require.Contains(t, observedQuery, "sig=valid")
	require.Contains(t, observedQuery, "keep=1")
}

func TestReverseProxy_TrustedUpstreamHeadersSurviveConnectionHopByHop(t *testing.T) {
	var gotHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	rp, err := NewReverseProxy(upstream.URL, WithoutRequestHeaders("Authorization", "X-Api-Key", "Proxy-Authorization", "Cookie"))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.Header.Set("Connection", "Authorization, X-Api-Key, Proxy-Authorization")
	req.Header.Set("Authorization", "Bearer caller-secret")
	req.Header.Set("Proxy-Authorization", "Basic caller-proxy")
	req.Header.Set("Cookie", "session=caller")
	req = req.WithContext(WithTrustedUpstreamHeaders(req.Context(), http.Header{
		"Authorization":       {"Bearer server-trusted-token"},
		"X-Api-Key":           {"server-api-key"},
		"Proxy-Authorization": {"Basic server-proxy"},
	}))

	w := httptest.NewRecorder()
	rp.ServeHTTP(w, req, "", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "Bearer server-trusted-token", gotHeaders.Get("Authorization"))
	require.Equal(t, "server-api-key", gotHeaders.Get("X-Api-Key"))
	require.Equal(t, "Basic server-proxy", gotHeaders.Get("Proxy-Authorization"))
	require.Empty(t, gotHeaders.Get("Cookie"))
	require.Empty(t, gotHeaders.Get("Connection"))

	// Deriving a cleared request from the populated trusted-headers request must
	// overwrite and clear prior trusted headers on the wire.
	clearedReq := req.Clone(WithTrustedUpstreamHeaders(req.Context(), nil))
	w2 := httptest.NewRecorder()
	rp.ServeHTTP(w2, clearedReq, "", "")
	require.Equal(t, http.StatusOK, w2.Code)
	require.Empty(t, gotHeaders.Get("Authorization"))
	require.Empty(t, gotHeaders.Get("X-Api-Key"))
	require.Empty(t, gotHeaders.Get("Proxy-Authorization"))
	require.Empty(t, gotHeaders.Get("Cookie"))
}
