package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
)

func newSecurityEventsTestContext(method, target, body string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	c.Request = httptest.NewRequest(method, target, reader)
	if body != "" {
		c.Request.Header.Set("Content-Type", "application/json")
	}
	return c, recorder
}

func securityEventsTestConfig() *config.Config {
	cfg := &config.Config{}
	cfg.SensitiveCheck.Enable = true
	cfg.SensitiveCheck.CheckChain = []string{"ac_automaton", "prompt_injection"}
	cfg.SensitiveCheck.PromptInjection.Enable = true
	cfg.AIGateway.PIICheckEnabled = true
	return cfg
}

func TestSecurityEventsHandler_ListSecurityEvents(t *testing.T) {
	createdAt := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	events := []database.AIGatewaySecurityEvent{
		{RequestID: "sec-1", Phase: "response", Verdict: "block", Reason: "content_safety", PolicyRevision: 3, CreatedAt: createdAt},
		{RequestID: "sec-2", Phase: "prompt", Verdict: "allow", CreatedAt: createdAt},
	}

	t.Run("rejects missing namespace", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodGet, "/v1/security/events?request_ids=sec-1", "")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusForbidden, recorder.Code)
	})

	t.Run("rejects missing request ids", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodGet, "/v1/security/events", "")
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusBadRequest, recorder.Code)
	})

	t.Run("rejects too many request ids", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		ids := make([]string, maxSecurityEventRequestIDs+1)
		for i := range ids {
			ids[i] = "sec-" + strings.Repeat("x", i+1)
		}
		c, recorder := newSecurityEventsTestContext(http.MethodGet, "/v1/security/events?request_ids="+strings.Join(ids, ","), "")
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusBadRequest, recorder.Code)
	})

	t.Run("GET dedupes ids and returns events with gates", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		store.On("ListByRequestIDs", mock.Anything, "ns-1", []string{"sec-1", "sec-2"}).Return(events, nil)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodGet, "/v1/security/events?request_ids=sec-1,%20sec-2,sec-1,", "")
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusOK, recorder.Code)
		require.Contains(t, recorder.Body.String(), `"request_id":"sec-1"`)
		require.Contains(t, recorder.Body.String(), `"verdict":"block"`)
		require.Contains(t, recorder.Body.String(), `"content_safety":true`)
		require.Contains(t, recorder.Body.String(), `"tool_call":false`)
	})

	t.Run("POST reads ids from the body", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		store.On("ListByRequestIDs", mock.Anything, "ns-1", []string{"sec-1", "sec-2"}).Return(events, nil)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodPost, "/v1/security/events", `{"request_ids":["sec-1","sec-2","sec-1"]}`)
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("invalid POST body is a bad request", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodPost, "/v1/security/events", `{`)
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusBadRequest, recorder.Code)
		// Exactly one error body: the bind failure must not be followed by a
		// second "request_ids is required" response.
		require.JSONEq(t, `{"msg":"invalid request body"}`, recorder.Body.String())
	})

	t.Run("store failure is a server error", func(t *testing.T) {
		store := mockdb.NewMockAIGatewaySecurityEventStore(t)
		store.On("ListByRequestIDs", mock.Anything, "ns-1", []string{"sec-1"}).Return(nil, errors.New("db down"))
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), store: store}
		c, recorder := newSecurityEventsTestContext(http.MethodGet, "/v1/security/events?request_ids=sec-1", "")
		httpbase.SetCurrentNamespaceUUID(c, "ns-1")

		h.ListSecurityEvents(c)

		require.Equal(t, http.StatusInternalServerError, recorder.Code)
	})
}

func TestSecurityEventsHandler_DetectionGates(t *testing.T) {
	t.Run("deployment gates when no model is named", func(t *testing.T) {
		h := &SecurityEventsHandler{config: securityEventsTestConfig()}
		gates := h.detectionGates(t.Context(), "")
		require.True(t, gates["content_safety"])
		require.True(t, gates["prompt_injection"])
		require.True(t, gates["sensitive_info"])
		require.False(t, gates["tool_call"])
	})

	t.Run("shadow mode disables prompt injection gate", func(t *testing.T) {
		cfg := securityEventsTestConfig()
		cfg.SensitiveCheck.PromptInjection.Mode = "detect"
		h := &SecurityEventsHandler{config: cfg}
		gates := h.detectionGates(t.Context(), "")
		require.False(t, gates["prompt_injection"])
		require.True(t, gates["content_safety"])
	})

	t.Run("model not enrolled disables base", func(t *testing.T) {
		llmStore := mockdb.NewMockLLMConfigStore(t)
		llmStore.On("GetByModelName", mock.Anything, "qwen").Return(&database.LLMConfig{NeedSensitiveCheck: false}, nil)
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), llm: llmStore}
		gates := h.detectionGates(t.Context(), "qwen")
		require.False(t, gates["content_safety"])
		require.False(t, gates["prompt_injection"])
		require.True(t, gates["sensitive_info"], "PII masking does not depend on enrollment")
	})

	t.Run("unknown model keeps deployment gates", func(t *testing.T) {
		llmStore := mockdb.NewMockLLMConfigStore(t)
		llmStore.On("GetByModelName", mock.Anything, "missing").Return(nil, errors.New("not found"))
		h := &SecurityEventsHandler{config: securityEventsTestConfig(), llm: llmStore}
		gates := h.detectionGates(t.Context(), "missing")
		require.True(t, gates["content_safety"])
	})
}
