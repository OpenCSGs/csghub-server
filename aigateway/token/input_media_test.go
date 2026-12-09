package token

import (
	"encoding/json"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestChatUsageIncludesMediaTokens(t *testing.T) {
	for _, details := range []string{`"image_tokens":12`, `"video_tokens":12`, `"audio_tokens":12`, `"cached_tokens":12`} {
		var usage openai.CompletionUsage
		require.NoError(t, json.Unmarshal([]byte(`{"prompt_tokens":15,"completion_tokens":1,"total_tokens":16,"prompt_tokens_details":{`+details+`}}`), &usage))
		want := details != `"cached_tokens":12`
		counter := NewLLMTokenCounter(nil)
		counter.AppendCompletionChunk(types.ChatCompletionChunk{Usage: usage})
		got, err := counter.Usage(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, got.PromptIncludesMediaTokens)
		require.EqualValues(t, 15, got.PromptTokens)
	}
}

func TestResponsesUsageIncludesVideoTokens(t *testing.T) {
	usage := responsesUsageToTokenUsage(&types.ResponsesUsage{
		OutputTokens:       2,
		InputTokensDetails: &types.ResponsesInputTokenDetails{TextTokens: 5, VideoTokens: 15},
	})
	require.True(t, usage.PromptIncludesMediaTokens)
	require.EqualValues(t, 20, usage.PromptTokens)
}
