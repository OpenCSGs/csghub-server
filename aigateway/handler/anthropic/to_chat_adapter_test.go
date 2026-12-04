package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestMessagesToChatRequestOmitsMetadataUser(t *testing.T) {
	req := &types.AnthropicMessagesRequest{
		Model:     "test-model",
		MaxTokens: 1024,
		Messages:  []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		Metadata:  &types.AnthropicMetadata{UserID: "claude-code-user"},
	}

	chatReq, err := messagesToChatRequest(req, "upstream-model", false)
	require.NoError(t, err)

	_, exists := chatReq["user"]
	assert.False(t, exists, "metadata.user_id must not be forwarded as the OpenAI user field")
}

func TestMarshalToChatRequestBodyInjectsToolCallReasoningContent(t *testing.T) {
	chatReq := map[string]any{
		"model": "deepseek-flash",
		"messages": []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{
				"role":    "assistant",
				"content": "Checking.",
				"tool_calls": []any{
					map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "get_weather"}},
				},
			},
		},
		"tools": []any{map[string]any{"type": "function"}},
	}

	body, err := marshalToChatRequestBody(chatReq, "deepseek-flash", true, false)
	require.NoError(t, err)

	var payload struct {
		Messages []struct {
			Role             string  `json:"role"`
			ReasoningContent *string `json:"reasoning_content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(body, &payload))
	require.Len(t, payload.Messages, 2)
	require.NotNil(t, payload.Messages[1].ReasoningContent, "assistant tool-call message must carry reasoning_content")
	assert.Empty(t, *payload.Messages[1].ReasoningContent)
	assert.Nil(t, payload.Messages[0].ReasoningContent)
}

func TestMarshalToChatRequestBodySkipsThinkingDisabled(t *testing.T) {
	chatReq := map[string]any{
		"model": "deepseek-flash",
		"messages": []any{
			map[string]any{"role": "assistant", "content": "Checking.", "tool_calls": []any{map[string]any{"id": "call_1"}}},
		},
	}

	body, err := marshalToChatRequestBody(chatReq, "deepseek-flash", true, true)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "reasoning_content")
}

func TestMarshalToChatRequestBodySkipsNonDeepSeekModels(t *testing.T) {
	chatReq := map[string]any{
		"model": "gpt-4o",
		"messages": []any{
			map[string]any{"role": "assistant", "content": "Checking.", "tool_calls": []any{map[string]any{"id": "call_1"}}},
		},
	}

	body, err := marshalToChatRequestBody(chatReq, "gpt-4o", true, false)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "reasoning_content")
}

func TestMarshalToChatRequestBodySkipsWithoutTools(t *testing.T) {
	chatReq := map[string]any{
		"model": "deepseek-flash",
		"messages": []any{
			map[string]any{"role": "assistant", "content": "Checking.", "tool_calls": []any{map[string]any{"id": "call_1"}}},
		},
	}

	body, err := marshalToChatRequestBody(chatReq, "deepseek-flash", false, false)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "reasoning_content")
}

func TestMessagesToChatRequestDisableParallelToolUse(t *testing.T) {
	newReq := func(toolChoice string) *types.AnthropicMessagesRequest {
		return &types.AnthropicMessagesRequest{
			Model:      "test-model",
			MaxTokens:  1024,
			Messages:   []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
			Tools:      []types.AnthropicTool{{Name: "get_weather", InputSchema: json.RawMessage(`{"type":"object"}`)}},
			ToolChoice: json.RawMessage(toolChoice),
		}
	}

	chatReq, err := messagesToChatRequest(newReq(`{"type":"auto","disable_parallel_tool_use":true}`), "upstream-model", false)
	require.NoError(t, err)
	assert.Equal(t, false, chatReq["parallel_tool_calls"], "disable_parallel_tool_use must map to parallel_tool_calls=false")

	chatReq, err = messagesToChatRequest(newReq(`{"type":"auto"}`), "upstream-model", false)
	require.NoError(t, err)
	_, exists := chatReq["parallel_tool_calls"]
	assert.False(t, exists, "parallel_tool_calls must be left to the upstream default when not disabled")
}
