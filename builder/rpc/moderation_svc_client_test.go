package rpc

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
)

func TestModerationSvcHttpClient_PassTextCheck(t *testing.T) {
	// Create a mock server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/text", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req struct {
			Scenario string `json:"scenario"`
			Text     string `json:"text"`
		}
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test_scenario", req.Scenario)
		assert.Equal(t, "test_text", req.Text)

		resp := httpbase.R{
			Data: CheckResult{
				IsSensitive: true,
				Reason:      "test_reason",
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	defer server.Close()

	client := &ModerationSvcHttpClient{
		hc: hc,
	}
	res, err := client.PassTextCheck(context.Background(), "test_scenario", "test_text")
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.True(t, res.IsSensitive)
	assert.Equal(t, "test_reason", res.Reason)
}

func TestModerationSvcHttpClient_PassImageCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/image", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req struct {
			Scenario      string `json:"scenario"`
			OssBucketName string `json:"oss_bucket_name"`
			OssObjectName string `json:"oss_object_name"`
		}
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test_scenario", req.Scenario)
		assert.Equal(t, "test_bucket", req.OssBucketName)
		assert.Equal(t, "test_object", req.OssObjectName)

		resp := httpbase.R{
			Data: CheckResult{
				IsSensitive: false,
				Reason:      "",
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	defer server.Close()

	client := &ModerationSvcHttpClient{
		hc: hc,
	}
	res, err := client.PassImageCheck(context.Background(), "test_scenario", "test_bucket", "test_object")
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.False(t, res.IsSensitive)
	assert.Empty(t, res.Reason)
}

func TestModerationSvcHttpClient_PassLLMRespCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/llmresp", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req types.LLMCheckRequest
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, types.ScenarioLLMResModeration, req.Scenario)
		assert.Equal(t, "test_text", req.Text)
		assert.Equal(t, "test_session", req.SessionId)

		resp := httpbase.R{
			Data: CheckResult{
				IsSensitive: true,
				Reason:      "sensitive content detected",
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	defer server.Close()

	client := &ModerationSvcHttpClient{
		hc: hc,
	}
	res, err := client.PassLLMRespCheck(context.Background(), types.LLMCheckRequest{
		Scenario:  types.ScenarioLLMResModeration,
		Text:      "test_text",
		SessionId: "test_session",
	})
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.True(t, res.IsSensitive)
	assert.Equal(t, "sensitive content detected", res.Reason)
}

func TestModerationSvcHttpClient_PassLLMPromptCheck(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/llmprompt", r.URL.Path)
			assert.Equal(t, http.MethodPost, r.Method)

			var req types.LLMCheckRequest
			err := json.NewDecoder(r.Body).Decode(&req)
			assert.NoError(t, err)
			assert.Equal(t, types.ScenarioLLMQueryModeration, req.Scenario)
			assert.Equal(t, "test_prompt", req.Text)
			assert.Equal(t, "test_account", req.AccountId)

			resp := httpbase.R{
				Data: CheckResult{
					IsSensitive: false,
					Reason:      "",
				},
			}
			err = json.NewEncoder(w).Encode(resp)
			assert.NoError(t, err)
		}))
		hc := &HttpClient{
			endpoint: server.URL,
			hc:       server.Client(),
			logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
		}

		defer server.Close()

		client := &ModerationSvcHttpClient{
			hc: hc,
		}
		res, err := client.PassLLMPromptCheck(context.Background(), types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMQueryModeration,
			Text:      "test_prompt",
			AccountId: "test_account",
		})

		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.False(t, res.IsSensitive)
		assert.Empty(t, res.Reason)
	})

	t.Run("timeout after 2s", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(3 * time.Second)
		}))
		hc := &HttpClient{
			endpoint: server.URL,
			hc:       server.Client(),
			logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
			retry:    1,
		}

		defer server.Close()

		client := &ModerationSvcHttpClient{
			hc: hc,
		}
		_, err := client.PassLLMPromptCheck(context.Background(), types.LLMCheckRequest{
			Scenario: types.ScenarioLLMQueryModeration,
			Text:     "test_prompt",
		})

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "context deadline exceeded")
	})
}
func TestModerationSvcHttpClient_SubmitRepoCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/repo", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req struct {
			Automatic bool                 `json:"automatic"`
			RepoType  types.RepositoryType `json:"repo_type"`
			Namespace string               `json:"namespace"`
			Name      string               `json:"name"`
		}
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, types.ModelRepo, req.RepoType)
		assert.True(t, req.Automatic)
		assert.Equal(t, "test_namespace", req.Namespace)
		assert.Equal(t, "test_name", req.Name)
		resp := httpbase.R{}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	defer server.Close()

	client := &ModerationSvcHttpClient{
		hc: hc,
	}
	err := client.SubmitRepoCheck(context.Background(), types.ModelRepo, "test_namespace", "test_name")
	assert.NoError(t, err)
}

func TestModerationSvcHttpClient_PassImageURLCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/image", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req struct {
			Scenario string `json:"scenario"`
			ImageURL string `json:"image_url"`
		}
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test_scenario", req.Scenario)
		assert.Equal(t, "test_image_url", req.ImageURL)

		resp := httpbase.R{
			Data: CheckResult{
				IsSensitive: false,
				Reason:      "",
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	defer server.Close()

	client := &ModerationSvcHttpClient{
		hc: hc,
	}
	res, err := client.PassImageURLCheck(context.Background(), "test_scenario", "test_image_url")
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.False(t, res.IsSensitive)
	assert.Empty(t, res.Reason)
}

func TestModerationSvcHttpClient_SubmitMediaModeration(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/media", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		var req types.MediaModerationRequest
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "https://bucket.example/a.mp3", req.URL)
		assert.Equal(t, types.MediaTypeAudio, req.Type)
		resp := httpbase.R{
			Data: types.MediaModerationSubmission{
				DataID: req.DataID, Seed: req.Seed, TaskID: "task-1",
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	defer server.Close()
	client := &ModerationSvcHttpClient{hc: hc}
	res, err := client.SubmitMediaModeration(context.Background(), types.MediaModerationRequest{
		URL: "https://bucket.example/a.mp3", Type: types.MediaTypeAudio, DataID: "d1", Seed: "s1",
	})
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, "task-1", res.TaskID)
	assert.Equal(t, "d1", res.DataID)
}

func TestModerationSvcHttpClient_QueryMediaModerationResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/media/result", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		var req types.MediaModerationRequest
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "task-1", req.TaskID)
		resp := httpbase.R{
			Data: types.MediaModerationResult{DataID: req.DataID, Status: "pass"},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	defer server.Close()
	client := &ModerationSvcHttpClient{hc: hc}
	res, err := client.QueryMediaModerationResult(context.Background(), types.MediaModerationRequest{
		Type: types.MediaTypeAudio, DataID: "d1", TaskID: "task-1",
	})
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, "pass", res.Status)
}

func TestModerationSvcHttpClient_SubmitRepoRevision(t *testing.T) {
	req := types.RepoModerationRequest{RepoType: types.ModelRepo, Namespace: "ns", Name: "demo", Branch: "main", Mode: "incremental", CommitSHA: "head"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/repo", r.URL.Path)
		var body map[string]string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, map[string]string{"repo_type": "model", "namespace": "ns", "name": "demo", "branch": "main", "mode": "incremental", "commit_sha": "head"}, body)
		assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{}))
	}))
	defer server.Close()
	client := &ModerationSvcHttpClient{hc: &HttpClient{endpoint: server.URL, hc: server.Client(), logger: slog.Default()}}
	assert.NoError(t, client.SubmitRepoRevision(t.Context(), req))
}

// TestModerationSvcHttpClient_SendsPlatformToken verifies internal callers
// authenticate with the shared platform token now that the moderation business
// endpoints require it.
func TestModerationSvcHttpClient_SendsPlatformToken(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		resp := httpbase.R{Data: CheckResult{IsSensitive: false}}
		assert.NoError(t, json.NewEncoder(w).Encode(resp))
	}))
	defer server.Close()

	hc := &HttpClient{
		endpoint: server.URL,
		hc:       server.Client(),
		authOpts: []RequestOption{AuthWithApiKey("platform-token")},
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	client := &ModerationSvcHttpClient{hc: hc}
	_, err := client.PassTextCheck(context.Background(), "test_scenario", "test_text")
	assert.NoError(t, err)
	assert.Equal(t, "Bearer platform-token", authorization)
}

// TestNewModerationSvcHttpClient_WiresPlatformToken verifies the production
// constructor attaches the required token, so call sites cannot drop it.
func TestNewModerationSvcHttpClient_WiresPlatformToken(t *testing.T) {
	client, ok := NewModerationSvcHttpClient("127.0.0.1:1", "platform-token").(*ModerationSvcHttpClient)
	require.True(t, ok)
	require.NotEmpty(t, client.hc.authOpts)

	req, err := http.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, err)
	for _, opt := range client.hc.authOpts {
		opt.Set(req)
	}
	assert.Equal(t, "Bearer platform-token", req.Header.Get("Authorization"))
}

// TestNewModerationSvcHttpClient_PanicsOnEmptyToken verifies a missing platform
// token fails fast at construction instead of sending "Authorization: Bearer "
// and surfacing the misconfiguration as a runtime 401.
func TestNewModerationSvcHttpClient_PanicsOnEmptyToken(t *testing.T) {
	for _, token := range []string{"", "   "} {
		require.Panics(t, func() {
			NewModerationSvcHttpClient("127.0.0.1:1", token)
		})
	}
}

func TestRequireAPIToken(t *testing.T) {
	require.Error(t, RequireAPIToken(""))
	require.Error(t, RequireAPIToken(" \t\n"))
	require.NoError(t, RequireAPIToken("platform-token"))
}
