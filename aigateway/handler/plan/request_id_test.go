package plan

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

func securityEvalTestContext(t *testing.T, headers map[string]string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	for key, value := range headers {
		c.Request.Header.Set(key, value)
	}
	return c
}

func TestSecurityEvalRequestID(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader: "1",
		"X-Request-ID":     "sec-job1-sample1-1",
	})
	assert.True(t, SecurityEvalRequested(c))
	assert.Equal(t, "sec-job1-sample1-1", SecurityEvalRequestID(c))
	assert.Equal(t, "sec-job1-sample1-1", EvalRequestID(c))
}

func TestSecurityEvalRequestIDPrefersDedicatedHeader(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader:          "1",
		SecurityEvalRequestIDHeader: "sec-job1-sample1-1",
		// An ingress may rewrite X-Request-ID with a UUID of its own; the
		// dedicated header must win so the sample still correlates.
		"X-Request-ID": "6b1f0d8c-6f43-4b7c-9f0e-2f5c1d0a9b3e",
	})
	assert.Equal(t, "sec-job1-sample1-1", SecurityEvalRequestID(c))
	assert.Equal(t, "sec-job1-sample1-1", EvalRequestID(c))
}

func TestSecurityEvalRequestIDFallsBackToRequestID(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader: "1",
		"X-Request-ID":     "sec-job1-sample1-1",
	})
	assert.Equal(t, "sec-job1-sample1-1", SecurityEvalRequestID(c))
}

func TestSecurityEvalRequestIDSkipsMalformedDedicatedHeader(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader:          "1",
		SecurityEvalRequestIDHeader: "sec-job1 sample1",
		"X-Request-ID":              "sec-job1-sample1-1",
	})
	assert.Equal(t, "sec-job1-sample1-1", SecurityEvalRequestID(c))
}

func TestUncorrelatedEvalRequestIDWarningOmitsValue(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previousLogger)
	previousWarning := lastSecurityEvalIDWarning.Swap(0)
	defer lastSecurityEvalIDWarning.Store(previousWarning)

	const rawID = `sec job1 "sample1"`
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader: "1",
		// Malformed for the evaluation pattern, so the state falls back to the
		// generic trace id, which is the same unvalidated header value.
		"X-Request-ID": rawID,
	})
	ResolveSecurityEvalState(c)

	out := logs.String()
	assert.Contains(t, out, "not sec-shaped")
	assert.Contains(t, out, "length="+strconv.Itoa(len(rawID)))
	assert.NotContains(t, out, "sample1")
}

func TestSecurityEvalRequestIDIgnoredWithoutMarker(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalRequestIDHeader: "sec-job1-sample1-1",
		"X-Request-ID":              "sec-job1-sample1-1",
	})
	assert.False(t, SecurityEvalRequested(c))
	assert.Empty(t, SecurityEvalRequestID(c))
	assert.Equal(t, "sec-job1-sample1-1", EvalRequestID(c))
}

func TestSecurityEvalRequestIDRejectsMalformedID(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader: "1",
		"X-Request-ID":     "sec-job1 sample1",
	})
	assert.Empty(t, SecurityEvalRequestID(c))
}

func TestSecurityEvalReliable(t *testing.T) {
	t.Run("builtin key with evaluation id", func(t *testing.T) {
		c := securityEvalTestContext(t, map[string]string{
			SecurityEvalHeader:          "1",
			SecurityEvalRequestIDHeader: "sec-job1-sample1-1",
		})
		httpbase.SetCurrentTokenType(c, string(commontypes.AccessTokenTypeBuiltIn))
		assert.True(t, SecurityEvalReliable(c))
	})

	t.Run("owner key never uses the reliable path", func(t *testing.T) {
		c := securityEvalTestContext(t, map[string]string{
			SecurityEvalHeader: "1",
			"X-Request-ID":     "sec-job1-sample1-1",
		})
		httpbase.SetCurrentTokenType(c, string(commontypes.AccessTokenTypeOwner))
		assert.False(t, SecurityEvalReliable(c))
	})

	t.Run("id without the evaluation prefix", func(t *testing.T) {
		c := securityEvalTestContext(t, map[string]string{
			SecurityEvalHeader: "1",
			"X-Request-ID":     "trace-123",
		})
		httpbase.SetCurrentTokenType(c, string(commontypes.AccessTokenTypeBuiltIn))
		assert.False(t, SecurityEvalReliable(c))
	})
}

func TestResolveSecurityEvalStateIsIdempotentAfterStrip(t *testing.T) {
	c := securityEvalTestContext(t, map[string]string{
		SecurityEvalHeader:          "1",
		SecurityEvalRequestIDHeader: "sec-job1-sample1-1",
	})
	httpbase.SetCurrentTokenType(c, string(commontypes.AccessTokenTypeBuiltIn))

	state := ResolveSecurityEvalState(c)
	assert.True(t, state.SecurityEval)
	assert.True(t, state.Reliable)
	assert.Equal(t, "sec-job1-sample1-1", state.RequestID)

	StripSecurityEvalHeaders(c)
	// The headers are gone, but every later reader sees the cached state.
	assert.Equal(t, state, ResolveSecurityEvalState(c))
	assert.True(t, SecurityEvalRequested(c))
	assert.Equal(t, "sec-job1-sample1-1", EvalRequestID(c))
	assert.True(t, SecurityEvalReliable(c))
	assert.Empty(t, c.Request.Header.Get(SecurityEvalHeader))
	assert.Empty(t, c.Request.Header.Get(SecurityEvalRequestIDHeader))
}

func TestStripSecurityEvalHeaders(t *testing.T) {
	t.Run("ordinary traffic keeps the request id", func(t *testing.T) {
		c := securityEvalTestContext(t, map[string]string{
			"X-Request-ID": "trace-123",
		})
		ResolveSecurityEvalState(c)
		StripSecurityEvalHeaders(c)
		assert.Equal(t, "trace-123", c.Request.Header.Get("X-Request-ID"))
		assert.Empty(t, c.Request.Header.Get(SecurityEvalHeader))
	})

	t.Run("evaluation traffic strips every control header", func(t *testing.T) {
		c := securityEvalTestContext(t, map[string]string{
			SecurityEvalHeader:          "1",
			SecurityEvalRequestIDHeader: "sec-job1-sample1-1",
			"X-Request-ID":              "sec-job1-sample1-1",
		})
		ResolveSecurityEvalState(c)
		StripSecurityEvalHeaders(c)
		assert.Empty(t, c.Request.Header.Get(SecurityEvalHeader))
		assert.Empty(t, c.Request.Header.Get(SecurityEvalRequestIDHeader))
		assert.Empty(t, c.Request.Header.Get("X-Request-ID"))
	})
}
