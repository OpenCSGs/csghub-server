package sample

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestMaskRequestHeaders(t *testing.T) {
	headers := map[string]string{
		"Content-Type":      "application/json",
		"Anthropic-Version": "2023-06-01",
		"Authorization":     "Bearer secret",
		"X-Api-Key":         "key123",
	}
	masked := maskRequestHeaders(headers)
	require.Equal(t, "application/json", masked["Content-Type"])
	require.Equal(t, "2023-06-01", masked["Anthropic-Version"])
	require.Equal(t, maskedAuthSecret, masked["Authorization"])
	require.Equal(t, maskedAuthSecret, masked["X-Api-Key"])
}

func TestSummarizeSampleRequestBodyMultipart(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "audio-model"))
	part, err := writer.CreateFormFile("file", "sample.wav")
	require.NoError(t, err)
	_, err = part.Write([]byte("audio bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	headers := make(http.Header)
	headers.Set("Content-Type", writer.FormDataContentType())
	summary, err := summarizeSampleRequestBody(headers, body.Bytes())
	require.NoError(t, err)
	require.Equal(t, "audio-model", summary["model"])
	fileSummary := summary["file"].(map[string]any)
	require.Equal(t, "sample.wav", fileSummary["filename"])
	require.Equal(t, "application/octet-stream", fileSummary["content_type"])
	require.Equal(t, len("audio bytes"), fileSummary["size"])
}

func TestSummarizeSampleRequestBodyRejectsMalformedMultipart(t *testing.T) {
	headers := make(http.Header)
	headers.Set("Content-Type", "multipart/form-data")
	_, err := summarizeSampleRequestBody(headers, []byte("invalid"))
	require.ErrorContains(t, err, "boundary is missing")
}

func mustSampleProvider(t *testing.T, url string) types.SampleProvider {
	t.Helper()
	provider, ok := NewDefaultRegistry().Find(url)
	require.True(t, ok)
	return provider
}

func probe(t *testing.T, url string, input types.SampleInput) (*commontypes.CheckUpstreamResult, error) {
	t.Helper()
	input.Endpoint = url
	return ProbeInference(context.Background(), mustSampleProvider(t, url), input)
}

// Parsed request summary of a probe result.
type probeRequestSummary struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    map[string]any    `json:"body"`
}

func TestProbeInference_ChatCompletionsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello"}}]}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/chat/completions"
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer secret")
	result, err := probe(t, url, types.SampleInput{Headers: headers, Model: "gpt-4", Text: "hi"})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.OK)
	require.Equal(t, http.StatusOK, result.Status)
	// Content is the raw upstream response, not parsed.
	require.Contains(t, result.Content, "hello")

	// The request summary masks credentials.
	var summary probeRequestSummary
	require.NoError(t, json.Unmarshal([]byte(result.Request), &summary))
	require.Equal(t, url, summary.URL)
	require.Equal(t, http.MethodPost, summary.Method)
	require.Equal(t, maskedAuthSecret, summary.Headers["Authorization"])
	require.Equal(t, "application/json", summary.Headers["Content-Type"])
}

func TestProbeInference_ResponsesSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"resp"}]}]}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/responses"
	result, err := probe(t, url, types.SampleInput{Model: "gpt-4o", Text: "hi"})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.OK)
	require.Contains(t, result.Content, "resp")
}

func TestProbeInference_MessagesPreservesVersionHeaderAndMasksAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hello"}]}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/messages"
	headers := make(http.Header)
	headers.Set("x-api-key", "secret")
	result, err := probe(t, url, types.SampleInput{Headers: headers, Model: "claude-model", Text: "hi"})
	require.NoError(t, err)
	var summary probeRequestSummary
	require.NoError(t, json.Unmarshal([]byte(result.Request), &summary))
	require.Equal(t, "2023-06-01", summary.Headers["Anthropic-Version"])
	require.Equal(t, maskedAuthSecret, summary.Headers["X-Api-Key"])
}

func TestProbeInference_MultipartSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Contains(t, r.Header.Get("Content-Type"), "multipart/form-data")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"text":"hello"}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/audio/transcriptions"
	headers := make(http.Header)
	headers.Set("Authorization", "secret")
	result, err := probe(t, url, types.SampleInput{Headers: headers, Model: "audio-model", Text: "hi"})
	require.NoError(t, err)
	var summary probeRequestSummary
	require.NoError(t, json.Unmarshal([]byte(result.Request), &summary))
	require.Equal(t, "audio-model", summary.Body["model"])
	fileSummary := summary.Body["file"].(map[string]any)
	require.Equal(t, "sample.wav", fileSummary["filename"])
	require.Equal(t, "audio/wav", fileSummary["content_type"])
	require.NotContains(t, result.Request, "RIFF")
}

func TestProbeInference_NonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/chat/completions"
	result, err := probe(t, url, types.SampleInput{Model: "gpt-4", Text: "hi"})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.OK)
	require.Equal(t, http.StatusUnauthorized, result.Status)
	// Content is the raw upstream response including errors.
	require.Contains(t, result.Content, "invalid api key")
}

func TestProbeInference_NetworkError(t *testing.T) {
	// Use a closed server to simulate a connection error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()

	url := srv.URL + "/v1/chat/completions"
	result, err := probe(t, url, types.SampleInput{Model: "gpt-4", Text: "hi"})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.OK)
	require.NotEmpty(t, result.Error)
}

func TestProbeInference_UnsupportedEndpoint(t *testing.T) {
	_, err := ProbeInference(context.Background(), nil, types.SampleInput{})
	require.ErrorIs(t, err, ErrUnsupportedEndpoint)
}

func TestProbeInference_RejectsNonPositiveTimeout(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		t.Run(timeout.String(), func(t *testing.T) {
			provider := fixedPolicyProvider{policy: types.SampleExecutionPolicy{Timeout: timeout}}

			_, err := ProbeInference(context.Background(), provider, types.SampleInput{
				Endpoint: "http://upstream.example.com/v1/chat/completions",
				Model:    "gpt-4",
				Text:     "hi",
			})
			require.ErrorContains(t, err, "sample execution timeout must be positive")
		})
	}
}

// fixedPolicyProvider reports a fixed execution policy and fails loudly if the
// probe reaches Execute, so a rejected policy is proven not to run a request.
type fixedPolicyProvider struct {
	policy types.SampleExecutionPolicy
}

func (p fixedPolicyProvider) Supports(string) bool { return true }

func (p fixedPolicyProvider) ExecutionPolicy(types.SampleKind) (types.SampleExecutionPolicy, error) {
	return p.policy, nil
}

func (p fixedPolicyProvider) Execute(context.Context, types.SampleKind, types.SampleInput, types.HTTPDoer) (*types.SampleExecutionResult, error) {
	return nil, errors.New("execute must not run when the policy is rejected")
}

func TestProbeInference_LimitsResponseBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"a-long-body"}}]}`)
	}))
	defer srv.Close()

	url := srv.URL + "/v1/chat/completions"
	result, err := probe(t, url, types.SampleInput{Model: "gpt-4", Text: "hi", MaxResponseBodyBytes: 10})
	require.NoError(t, err)
	require.Len(t, result.Content, 10)
}
