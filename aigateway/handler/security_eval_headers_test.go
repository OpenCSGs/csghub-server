package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/aigateway/handler/plan"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

const testSecurityEvalRequestID = "sec-job1-sample1-1"

func newSecurityEvalExtractContext(t *testing.T, path, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set(plan.SecurityEvalHeader, "1")
	c.Request.Header.Set(plan.SecurityEvalRequestIDHeader, testSecurityEvalRequestID)
	c.Request.Header.Set(commontrace.HeaderRequestID, testSecurityEvalRequestID)
	return c
}

func assertSecurityEvalHeadersStripped(t *testing.T, c *gin.Context) {
	t.Helper()
	assert.Empty(t, c.Request.Header.Get(plan.SecurityEvalHeader), "evaluation marker must not reach the upstream")
	assert.Empty(t, c.Request.Header.Get(plan.SecurityEvalRequestIDHeader), "evaluation request id must not reach the upstream")
	assert.Empty(t, c.Request.Header.Get(commontrace.HeaderRequestID), "evaluation request id must not reach the upstream")
	assert.Equal(t, testSecurityEvalRequestID, plan.EvalRequestID(c), "the id must be cached before stripping")
}

func TestChatExtractStripsSecurityEvalHeaders(t *testing.T) {
	h := &chatPipelineHandler{handler: &OpenAIHandlerImpl{}}
	c := newSecurityEvalExtractContext(t, "/v1/chat/completions",
		`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}`)

	meta, err := h.Extract(c)
	require.NoError(t, err)
	require.NotNil(t, meta)
	assertSecurityEvalHeadersStripped(t, c)
}

func TestResponsesExtractStripsSecurityEvalHeaders(t *testing.T) {
	h := &responsesPipelineHandler{handler: &OpenAIHandlerImpl{}}
	c := newSecurityEvalExtractContext(t, "/v1/responses", `{"model":"gpt-x","input":"hi"}`)

	meta, err := h.Extract(c)
	require.NoError(t, err)
	require.NotNil(t, meta)
	assertSecurityEvalHeadersStripped(t, c)
}
