package anthropic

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

func TestExtractStripsSecurityEvalHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := `{"model":"fake-chat","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set(plan.SecurityEvalHeader, "1")
	c.Request.Header.Set(plan.SecurityEvalRequestIDHeader, "sec-job1-sample1-1")
	c.Request.Header.Set(commontrace.HeaderRequestID, "sec-job1-sample1-1")

	h := New(Deps{})
	meta, err := h.Extract(c)
	require.NoError(t, err)
	require.NotNil(t, meta)
	assert.Empty(t, c.Request.Header.Get(plan.SecurityEvalHeader), "evaluation marker must not reach the upstream")
	assert.Empty(t, c.Request.Header.Get(plan.SecurityEvalRequestIDHeader), "evaluation request id must not reach the upstream")
	assert.Empty(t, c.Request.Header.Get(commontrace.HeaderRequestID), "evaluation request id must not reach the upstream")
	assert.Equal(t, "sec-job1-sample1-1", plan.EvalRequestID(c), "the id must be cached before stripping")
}
