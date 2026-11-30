package anthropic

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// fakeUsageLogRecorder captures what the native writer feeds the LLM log.
type fakeUsageLogRecorder struct {
	completions []types.ChatCompletion
	chunks      []types.ChatCompletionChunk
}

func (f *fakeUsageLogRecorder) Completion(resp types.ChatCompletion) {
	f.completions = append(f.completions, resp)
}

func (f *fakeUsageLogRecorder) AppendCompletionChunk(chunk types.ChatCompletionChunk) {
	f.chunks = append(f.chunks, chunk)
}

func (f *fakeUsageLogRecorder) Record() (*commontypes.LLMLogRecord, error) {
	return nil, nil
}

func (f *fakeUsageLogRecorder) Messages() (input, output []commontypes.LLMLogMessage) {
	return nil, nil
}

func (f *fakeUsageLogRecorder) TraceInfo() commontypes.LLMLogTraceInfo {
	return commontypes.LLMLogTraceInfo{}
}

func TestNativeUsage_PromptTokensIncludeCache_NonStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, false, "pub-model", nil)
	body := `{"id":"msg_1","type":"message","role":"assistant","model":"up","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}`
	_, err := w.Write([]byte(body))
	assert.NoError(t, err)
	assert.NoError(t, w.Finalize())

	u := w.Usage()
	assert.Equal(t, int64(130), u.PromptTokens)
	assert.Equal(t, int64(100), u.CachedPromptTokens)
	assert.Equal(t, int64(20), u.CacheCreationPromptTokens)
	assert.Equal(t, int64(135), u.TotalTokens)
	assert.LessOrEqual(t, u.CachedPromptTokens, u.PromptTokens)
}

func TestNativeUsage_PromptTokensIncludeCache_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}}`))
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`))

	u := w.Usage()
	assert.Equal(t, int64(130), u.PromptTokens)
	assert.Equal(t, int64(135), u.TotalTokens)
	assert.LessOrEqual(t, u.CachedPromptTokens, u.PromptTokens)
}

func TestNativeUsage_MessageDeltaCumulativeUsage_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	// Upstream sends zero usage in message_start and the real totals in message_delta.
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":0,"output_tokens":1}}}`))
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":20,"output_tokens":5}}`))

	u := w.Usage()
	assert.Equal(t, int64(130), u.PromptTokens)
	assert.Equal(t, int64(100), u.CachedPromptTokens)
	assert.Equal(t, int64(20), u.CacheCreationPromptTokens)
	assert.Equal(t, int64(135), u.TotalTokens)
}

func TestNativeUsage_MessageDeltaWithoutInputKeepsMessageStart_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10,"cache_read_input_tokens":100}}}`))
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`))

	assert.Equal(t, int64(110), w.Usage().PromptTokens)
}

func TestNativeUsage_MessageDeltaZeroInputKeepsMessageStart_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10,"cache_read_input_tokens":100}}}`))
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":5}}`))

	assert.Equal(t, int64(110), w.Usage().PromptTokens)
}

func TestNativeUsage_MessageDeltaMalformedOptionalFieldKeepsOutput_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10,"cache_read_input_tokens":100}}}`))
	// A malformed optional usage value must not discard the valid output count.
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":"many","output_tokens":5}}`))

	u := w.Usage()
	assert.Equal(t, int64(5), u.CompletionTokens)
	assert.Equal(t, int64(115), u.TotalTokens)
	// The malformed input field is ignored and message_start values survive.
	assert.Equal(t, int64(110), u.PromptTokens)
}

func TestNativeUsage_LogUsageMatchesMetering_NonStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	rec := &fakeUsageLogRecorder{}
	w := newNativeResponseWriter(c.Writer, false, "pub-model", rec)
	body := `{"id":"msg_1","type":"message","role":"assistant","model":"up","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}`
	_, err := w.Write([]byte(body))
	assert.NoError(t, err)
	assert.NoError(t, w.Finalize())

	u := w.Usage()
	assert.Len(t, rec.completions, 1)
	logUsage := rec.completions[0].Usage
	// The training log must use the same cache-inclusive totals as metering.
	assert.Equal(t, u.PromptTokens, logUsage.PromptTokens)
	assert.Equal(t, u.CompletionTokens, logUsage.CompletionTokens)
	assert.Equal(t, u.TotalTokens, logUsage.TotalTokens)
	assert.Equal(t, int64(130), logUsage.PromptTokens)
	assert.Equal(t, int64(135), logUsage.TotalTokens)
}

func TestNativeUsage_LogUsageMatchesMetering_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	rec := &fakeUsageLogRecorder{}
	w := newNativeResponseWriter(c.Writer, true, "pub-model", rec)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}}`))
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`))

	u := w.Usage()
	// The final chunk carries the same cache-inclusive totals as metering.
	assert.NotEmpty(t, rec.chunks)
	chunkUsage := rec.chunks[len(rec.chunks)-1].Usage
	assert.Equal(t, u.PromptTokens, chunkUsage.PromptTokens)
	assert.Equal(t, u.CompletionTokens, chunkUsage.CompletionTokens)
	assert.Equal(t, u.TotalTokens, chunkUsage.TotalTokens)
	assert.Equal(t, int64(130), chunkUsage.PromptTokens)
	assert.Equal(t, int64(135), chunkUsage.TotalTokens)
}

func TestNativeUsage_MalformedOptionalKeepsSiblingCacheCounts_Stream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	w := newNativeResponseWriter(c.Writer, true, "pub-model", nil)
	w.extractUsageFromNativeSSE("message_start", []byte(`{"message":{"id":"msg_1","usage":{"input_tokens":10}}}`))
	// One malformed optional field must not discard the valid cache counts
	// reported in the same batch.
	w.extractUsageFromNativeSSE("message_delta", []byte(`{"delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":"many","cache_read_input_tokens":100,"cache_creation_input_tokens":20,"output_tokens":5}}`))

	u := w.Usage()
	// The malformed input field is ignored and the message_start base (10)
	// survives; prompt tokens are the cache-inclusive 10+100+20.
	assert.Equal(t, int64(130), u.PromptTokens)
	// The valid sibling cache counts in the same batch are applied.
	assert.Equal(t, int64(100), w.cacheReadTokens)
	assert.Equal(t, int64(20), w.cacheCreationTokens)
	assert.Equal(t, int64(5), u.CompletionTokens)
	assert.Equal(t, int64(135), u.TotalTokens)
}
