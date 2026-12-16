package anthropic

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStreamAdaptersPreserveInputMediaUsageForBilling(t *testing.T) {
	t.Run("Chat", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		w := &toChatResponseWriter{ginWriter: c.Writer}
		w.handleChatStreamChunk([]byte(`{"usage":{"prompt_tokens":25,"completion_tokens":3,"prompt_tokens_details":{"image_tokens":20,"cached_tokens":2}}}`))
		adapterUsage := w.Usage()
		usage := adapterUsage.toUsage()
		require.True(t, usage.PromptIncludesMediaTokens)
		require.EqualValues(t, 25, usage.PromptTokens)
		require.EqualValues(t, 2, usage.CachedPromptTokens)
	})
	t.Run("Responses", func(t *testing.T) {
		w := &toResponsesResponseWriter{}
		w.handleResponsesStreamEvent("response.completed", []byte(`{"response":{"usage":{"input_tokens":25,"output_tokens":3,"input_tokens_details":{"video_tokens":20,"cached_tokens":2}}}}`))
		adapterUsage := w.Usage()
		usage := adapterUsage.toUsage()
		require.True(t, usage.PromptIncludesMediaTokens)
		require.EqualValues(t, 25, usage.PromptTokens)
		require.EqualValues(t, 2, usage.CachedPromptTokens)
	})
}
