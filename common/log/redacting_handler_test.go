package log

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestRedactingHandlerRedactsSensitiveAttributes(t *testing.T) {
	type nestedCredentials struct {
		Username string `json:"username"`
		Token    string `json:"token"`
	}

	var output bytes.Buffer
	handler := NewRedactingHandler(slog.NewJSONHandler(&output, nil))
	logger := slog.New(handler).With("api_key", "bound-secret")
	logger.InfoContext(context.Background(), "request failed",
		slog.String("authorization", "Bearer direct-secret"),
		slog.Group("oauth", slog.String("refresh_token", "group-secret"), slog.String("provider", "example")),
		slog.Any("request", nestedCredentials{Username: "alice", Token: "nested-secret"}),
	)

	line := output.String()
	for _, secret := range []string{"bound-secret", "direct-secret", "group-secret", "nested-secret"} {
		require.NotContains(t, line, secret)
	}
	require.Contains(t, line, redactedValue)
	require.Contains(t, line, "alice")
	require.Contains(t, line, "example")
}

func TestRedactingHandlerSanitizesHTTPRequest(t *testing.T) {
	requestURL, err := url.Parse("https://alice:password@example.com/path?jwt_token=url-secret&plain=visible")
	require.NoError(t, err)
	request := &http.Request{
		Method: http.MethodGet,
		URL:    requestURL,
		Header: http.Header{
			"Authorization": []string{"Bearer header-secret"},
			"Private-Token": []string{"private-secret"},
			"X-Request-ID":  []string{"request-123"},
		},
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("proxy request", slog.Any("request", request))

	line := output.String()
	for _, secret := range []string{"password", "url-secret", "header-secret", "private-secret"} {
		require.NotContains(t, line, secret)
	}
	require.Contains(t, line, redactedValue)
	require.Contains(t, line, "visible")
	require.Contains(t, line, "request-123")
}

func TestSafeHeadersDoesNotMutateInput(t *testing.T) {
	headers := http.Header{
		"Authorization": []string{"Bearer secret"},
		"X-User-Token":  []string{"user-secret"},
		"Content-Type":  []string{"application/json"},
	}

	got := SafeHeaders(headers)

	require.Equal(t, "Bearer secret", headers.Get("Authorization"))
	require.Equal(t, redactedValue, got.Get("Authorization"))
	require.Equal(t, redactedValue, got.Get("X-User-Token"))
	require.Equal(t, "application/json", got.Get("Content-Type"))
}

func TestSafeURLStringRedactsCredentials(t *testing.T) {
	rawURL := "https://alice:password@example.com/path?access_token=secret&plain=visible"

	got := SafeURLString(rawURL)

	require.NotContains(t, got, "password")
	require.NotContains(t, got, "secret")
	require.Contains(t, got, url.QueryEscape(redactedValue))
	require.Contains(t, got, "plain=visible")
	require.False(t, strings.Contains(got, "alice"))
}

func TestSafeErrorRedactsURLCredentials(t *testing.T) {
	err := &url.Error{
		Op:  "Get",
		URL: "https://alice:password@example.com/path?access_token=secret",
		Err: context.DeadlineExceeded,
	}

	got := SafeError(err)

	require.NotContains(t, got.Error(), "password")
	require.NotContains(t, got.Error(), "secret")
	require.Contains(t, got.Error(), url.QueryEscape(redactedValue))
}

func TestSafeErrorRedactsCredentialTextAndPreservesCause(t *testing.T) {
	cause := context.Canceled
	err := fmt.Errorf("request failed with Authorization: Bearer jwt-secret and api_key=key-secret: %w", cause)

	got := SafeError(err)

	require.NotContains(t, got.Error(), "jwt-secret")
	require.NotContains(t, got.Error(), "key-secret")
	require.Contains(t, got.Error(), redactedValue)
	require.ErrorIs(t, got, cause)
}

func TestSensitiveAPIKeySuffixIsRedacted(t *testing.T) {
	type providerConfig struct {
		OpenAIAPIKey string `json:"openai_api_key"`
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Error("provider failed", "error", errors.New("api_key=error-secret"), "config", providerConfig{OpenAIAPIKey: "field-secret"})

	line := output.String()
	require.NotContains(t, line, "error-secret")
	require.NotContains(t, line, "field-secret")
	require.NotContains(t, SafeURLString("/?openai_api_key=query-secret"), "query-secret")
}

func TestCredentialFingerprintIsStableAndDoesNotExposeCredential(t *testing.T) {
	const credential = "short-secret"

	first := CredentialFingerprint("api_key", credential)
	second := CredentialFingerprint("api_key", credential)

	require.Equal(t, first, second)
	require.Equal(t, "api_key:sha256:4cce02651adfe686", first)
	require.NotContains(t, first, credential)
	require.Empty(t, CredentialFingerprint("api_key", ""))
}

func TestRedactingHandlerPreservesOrdinaryStructuredValues(t *testing.T) {
	type ordinary struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("ordinary", slog.Any("value", ordinary{Name: "item", Count: 2}))

	var record map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	require.Equal(t, map[string]any{"name": "item", "count": float64(2)}, record["value"])
}

func TestSafeURLRedactsCredentialPathsAndOAuthCallbacks(t *testing.T) {
	for _, raw := range []string{
		"/jwt/path-secret?plain=visible", "/api/v1/jwt/path-secret",
		"/token/path-secret", "/api/v1/token/path-secret/quotas",
		"/api/v1/token/path%2Dsecret/quotas", "/token/path-secret%2Fother",
		"https://example.com/api/v1/fedap/oauth/callback?code=code-secret&state=state-secret&plain=visible",
		"/api/v1/federation-adapter/oauth/callback?CODE=code-secret&State=state-secret",
		"/api/v1/callback/casdoor?code=code-secret&state=state-secret",
		"/api/v1/callback/portico?code=code-secret&state=state-secret&plain=visible",
		"/api/v1/callback/portico?CODE=code-secret&STATE=state-secret&plain=visible",
		"/api/v1/signin/casdoor?state=https%3A%2F%2Fbiz.example.com%2Fcb%3Fnext%3D%2Fprivate%26ticket%3Dstate-secret&plain=visible",
		"/api/v1/signin/casdoor/?CODE=code-secret&STATE=state-secret&plain=visible",
		"/api/v1/signin/portico?state=https%3A%2F%2Fbiz.example.com%2Fcb%3Fnext%3D%2Fprivate%26ticket%3Dstate-secret&plain=visible",
		"https://hub.example.com/api/v1/signin/portico?code=code-secret&State=state-secret&plain=visible",
	} {
		t.Run(raw, func(t *testing.T) {
			parsed, err := url.Parse(raw)
			require.NoError(t, err)
			original := parsed.String()
			safe := SafeURL(parsed)
			got := safe.String()
			for _, secret := range []string{"path-secret", "path%2Dsecret", "code-secret", "state-secret", "biz.example.com", "private", "ticket"} {
				require.NotContains(t, got, secret)
			}
			require.Contains(t, got, url.QueryEscape(redactedValue))
			if strings.Contains(raw, "plain=visible") {
				require.Equal(t, "visible", safe.Query().Get("plain"))
				require.Contains(t, got, "plain=visible")
			}
			for key := range parsed.Query() {
				if normalizeLogKey(key) == "code" || normalizeLogKey(key) == "state" {
					require.Equal(t, redactedValue, safe.Query().Get(key))
				}
			}
			require.Equal(t, original, parsed.String())
		})
	}
	for _, raw := range []string{"/api/v1/token/csghub/my-key", "/models/alice/model?code=sample&state=ready"} {
		require.Equal(t, raw, SafeURLString(raw))
	}
	require.Equal(t, redactedValue, SafeURLString("https://user:secret@host/%zz"))
}

func TestSafeTextRedactsJSONAndEmbeddedURLs(t *testing.T) {
	for _, raw := range []string{
		`{"access_token":"json-secret","refresh_token":"other-secret"}`,
		`{"API_KEY": "json-secret", "password": "other-secret"}`,
		`{"access_token":"json-secret\"other-secret"}`,
		`request failed: https://user:json-secret@host/path?token=other-secret`,
		`jwt=json-secret token=other-secret`,
	} {
		got := SafeText(raw)
		require.NotContains(t, got, "json-secret")
		require.NotContains(t, got, "other-secret")
	}
}

func TestRedactingHandlerRedactsNestedURLStrings(t *testing.T) {
	config := struct {
		Database struct{ DSN string }
		Nats     struct{ URL string }
		Values   map[string]any
	}{}
	config.Database.DSN = "postgresql://alice:db-secret@localhost/db?sslmode=disable"
	config.Nats.URL = "nats://alice:nats-secret@localhost:4222"
	config.Values = map[string]any{"items": []string{"https://alice:list-secret@example.com/path", `{"access_token":"json-secret"}`}}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("config", "data", config, "path", "/api/v1/jwt/path-secret", "targetUrl", "vscode://open?jwt=redirect-secret")
	logger.Info("database", "dsn", "host=localhost password=dsn-secret dbname=server")
	for _, secret := range []string{"db-secret", "nats-secret", "list-secret", "json-secret", "path-secret", "redirect-secret", "dsn-secret"} {
		require.NotContains(t, output.String(), secret)
	}
	require.Contains(t, output.String(), "sslmode=disable")
	require.Contains(t, config.Database.DSN, "db-secret")
	require.Contains(t, config.Nats.URL, "nats-secret")
}

func TestRedactingHandlerRedactsKeyValueEnvVarStructs(t *testing.T) {
	type workflowLike struct {
		Name string          `json:"name"`
		Env  []corev1.EnvVar `json:"env"`
		Pair struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"pair"`
	}

	wf := workflowLike{
		Name: "wf-1",
		Env: []corev1.EnvVar{
			{Name: "ACCESS_TOKEN", Value: "access-token-secret"},
			{Name: "HF_TOKEN", Value: "hf-token-secret"},
			{Name: "OPENAI_API_KEY", Value: "openai-key-secret"},
			{Name: "S3_ACCESS_ID", Value: "s3-access-id-secret"},
			{Name: "S3_ACCESS_SECRET", Value: "s3-access-secret-val"},
			{Name: "STARHUB_SERVER_S3_ACCESS_KEY_ID", Value: "oss-ak-secret"},
			{Name: "PUBLIC_FLAG", Value: "enabled"},
		},
	}
	wf.Pair.Key = "PRIVATE_KEY"
	wf.Pair.Value = "private-key-secret"

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("create workflow", slog.Any("awf", wf))

	line := output.String()
	for _, secret := range []string{
		"access-token-secret",
		"hf-token-secret",
		"openai-key-secret",
		"s3-access-id-secret",
		"s3-access-secret-val",
		"oss-ak-secret",
		"private-key-secret",
	} {
		require.NotContains(t, line, secret)
	}
	require.Contains(t, line, "PUBLIC_FLAG")
	require.Contains(t, line, "enabled")
	require.Contains(t, line, redactedValue)
}

func TestRedactingHandlerRedactsStructsWithBothNameAndKey(t *testing.T) {
	type dualKeyEntry struct {
		Name  string `json:"name"`
		Key   string `json:"key"`
		Value string `json:"value"`
	}

	entries := []dualKeyEntry{
		{Name: "", Key: "ACCESS_TOKEN", Value: "empty-name-secret"},
		{Name: "display-label", Key: "OPENAI_API_KEY", Value: "non-sensitive-name-secret"},
		{Name: "HF_TOKEN", Key: "public-key", Value: "sensitive-name-secret"},
		{Name: "display-label", Key: "PUBLIC_FLAG", Value: "visible-value"},
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("entries", slog.Any("entries", entries))

	line := output.String()
	for _, secret := range []string{"empty-name-secret", "non-sensitive-name-secret", "sensitive-name-secret"} {
		require.NotContains(t, line, secret)
	}
	require.Contains(t, line, "visible-value")
	require.Contains(t, line, "PUBLIC_FLAG")
	require.Contains(t, line, redactedValue)
}

func TestRedactingHandlerRedactsRenamedJSONTagEntryFields(t *testing.T) {
	type renamedEnvEntry struct {
		Name  string `json:"env_name"`
		Value string `json:"data"`
	}
	type renamedKeyEntry struct {
		Key   string `json:"secret_key_label"`
		Value string `json:"payload"`
	}

	entries := []any{
		renamedEnvEntry{Name: "ACCESS_TOKEN", Value: "renamed-env-secret"},
		renamedEnvEntry{Name: "PUBLIC_FLAG", Value: "renamed-env-public"},
		renamedKeyEntry{Key: "OPENAI_API_KEY", Value: "renamed-key-secret"},
		renamedKeyEntry{Key: "APP_MODE", Value: "renamed-key-public"},
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("renamed entries", slog.Any("entries", entries))

	line := output.String()
	require.NotContains(t, line, "renamed-env-secret")
	require.NotContains(t, line, "renamed-key-secret")
	require.Contains(t, line, `"env_name":"ACCESS_TOKEN"`)
	require.Contains(t, line, `"data":"[REDACTED]"`)
	require.Contains(t, line, `"payload":"[REDACTED]"`)
	require.Contains(t, line, "renamed-env-public")
	require.Contains(t, line, "renamed-key-public")
}

func TestRedactingHandlerRedactsJSONIgnoredEntryKeyFields(t *testing.T) {
	type hiddenNameEntry struct {
		Name  string `json:"-"`
		Value string `json:"value"`
	}
	type hiddenKeyEntry struct {
		Key   string `json:"-"`
		Value string `json:"payload"`
	}

	entries := []any{
		hiddenNameEntry{Name: "ACCESS_TOKEN", Value: "hidden-name-secret"},
		hiddenNameEntry{Name: "PUBLIC_FLAG", Value: "hidden-name-public"},
		hiddenKeyEntry{Key: "OPENAI_API_KEY", Value: "hidden-key-secret"},
		hiddenKeyEntry{Key: "APP_MODE", Value: "hidden-key-public"},
	}

	var output bytes.Buffer
	logger := slog.New(NewRedactingHandler(slog.NewJSONHandler(&output, nil)))
	logger.Info("hidden key entries", slog.Any("entries", entries))

	line := output.String()
	require.NotContains(t, line, "hidden-name-secret")
	require.NotContains(t, line, "hidden-key-secret")
	require.NotContains(t, line, "ACCESS_TOKEN")
	require.NotContains(t, line, "OPENAI_API_KEY")
	require.NotContains(t, line, "PUBLIC_FLAG")
	require.NotContains(t, line, "APP_MODE")
	require.Contains(t, line, `"value":"[REDACTED]"`)
	require.Contains(t, line, `"payload":"[REDACTED]"`)
	require.Contains(t, line, `"value":"hidden-name-public"`)
	require.Contains(t, line, `"payload":"hidden-key-public"`)
}

func TestEmailVerificationURLRedaction(t *testing.T) {
	for _, path := range []string{"/api/v1/user/", "/api/v1/admin/common/user/", "/user/"} {
		raw := path + "email-verification-code/target%40example.com?plain=visible"
		got := SafeURLString(raw)
		require.NotContains(t, got, "target")
		require.Contains(t, got, "email-verification-code/")
		require.Contains(t, got, "plain=visible")
	}
}
