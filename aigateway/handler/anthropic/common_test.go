package anthropic

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
)

func TestCheckAdapterCapabilities(t *testing.T) {
	t.Run("all satisfied", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"hello"`)},
			},
		}
		cap := types.CapabilityFor(types.ProtocolChat)
		missing := checkAdapterCapabilities(req, cap)
		assert.Empty(t, missing)
	})

	t.Run("cache_control satisfied by default chat capability", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		cap := types.CapabilityFor(types.ProtocolChat)
		missing := checkAdapterCapabilities(req, cap)
		assert.Empty(t, missing,
			"chat upstreams cache prompts automatically, so the cache_control hint counts as satisfied")
	})

	t.Run("cache_control still gated when capability explicitly disables it", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		cap := types.ProtocolCapability{PromptCaching: false}
		missing := checkAdapterCapabilities(req, cap)
		assert.Contains(t, missing, "prompt_caching",
			"an upstream that explicitly declares no prompt caching must still gate the hint")
	})

	t.Run("thinking not supported", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Thinking: &types.AnthropicThinking{Type: "enabled", BudgetTokens: 5000},
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"hello"`)},
			},
		}
		// Use a custom capability with Thinking disabled — the default
		// ProtocolChat capability now supports thinking via reasoning_effort.
		cap := types.ProtocolCapability{Thinking: false}
		missing := checkAdapterCapabilities(req, cap)
		assert.Contains(t, missing, "thinking")
	})

	t.Run("vision not supported", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"abc"}}]`)},
			},
		}
		cap := types.ProtocolCapability{Tools: true}
		missing := checkAdapterCapabilities(req, cap)
		assert.Contains(t, missing, "vision")
	})
}

func TestMessagesToChatMessages(t *testing.T) {
	t.Run("simple text conversation", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			System: json.RawMessage(`"You are helpful"`),
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Hello"`)},
				{Role: "assistant", Content: json.RawMessage(`"Hi there"`)},
				{Role: "user", Content: json.RawMessage(`"How are you?"`)},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 4)

		assert.Equal(t, "system", msgs[0]["role"])
		assert.Equal(t, "You are helpful", msgs[0]["content"])

		assert.Equal(t, "user", msgs[1]["role"])
		assert.Equal(t, "Hello", msgs[1]["content"])

		assert.Equal(t, "assistant", msgs[2]["role"])
		assert.Equal(t, "Hi there", msgs[2]["content"])

		assert.Equal(t, "user", msgs[3]["role"])
		assert.Equal(t, "How are you?", msgs[3]["content"])
	})

	t.Run("tool use and tool result", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{
					Role:    "user",
					Content: json.RawMessage(`"What's the weather?"`),
				},
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"tool_use","id":"tool_1","name":"get_weather","input":{"city":"SF"}}]`),
				},
				{
					Role:    "user",
					Content: json.RawMessage(`[{"type":"tool_result","tool_use_id":"tool_1","content":"72°F sunny"}]`),
				},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 3)

		// User message
		assert.Equal(t, "user", msgs[0]["role"])

		// Assistant with tool_calls
		assert.Equal(t, "assistant", msgs[1]["role"])
		toolCalls, ok := msgs[1]["tool_calls"].([]map[string]any)
		require.True(t, ok)
		require.Len(t, toolCalls, 1)
		assert.Equal(t, "tool_1", toolCalls[0]["id"])
		fn := toolCalls[0]["function"].(map[string]any)
		assert.Equal(t, "get_weather", fn["name"])

		// Tool result
		assert.Equal(t, "tool", msgs[2]["role"])
		assert.Equal(t, "tool_1", msgs[2]["tool_call_id"])
		assert.Equal(t, "72°F sunny", msgs[2]["content"])
	})

	t.Run("thinking blocks", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"thinking","thinking":"Let me think..."},{"type":"text","text":"The answer is 42"}]`),
				},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		assert.Equal(t, "assistant", msgs[0]["role"])
		assert.Equal(t, "The answer is 42", msgs[0]["content"])
		assert.Equal(t, "Let me think...", msgs[0]["reasoning_content"])
	})

	t.Run("thinking blocks without reasoning support", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"thinking","thinking":"Let me think..."},{"type":"text","text":"The answer is 42"}]`),
				},
			},
		}
		// When the upstream does not support thinking, reasoning_content should be omitted.
		msgs, err := messagesToChatMessages(req, false)
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		assert.Equal(t, "assistant", msgs[0]["role"])
		assert.Equal(t, "The answer is 42", msgs[0]["content"])
		_, hasReasoning := msgs[0]["reasoning_content"]
		assert.False(t, hasReasoning)
	})

	t.Run("system as content blocks", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			System: json.RawMessage(`[{"type":"text","text":"Be concise"}]`),
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Hello"`)},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		assert.Equal(t, "system", msgs[0]["role"])
		assert.Equal(t, "Be concise", msgs[0]["content"])
	})
	t.Run("tool result and user text in one message keeps tool adjacency", func(t *testing.T) {
		// Claude Code sends tool_result blocks and the user's new text in one
		// user message when the user types while a tool runs.  The converted
		// sequence must keep the tool response directly after the assistant
		// tool_calls message and before the user text.
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"List files"`)},
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"tool_use","id":"tool_1","name":"ls","input":{"path":"."}}]`),
				},
				{
					Role:    "user",
					Content: json.RawMessage(`[{"type":"tool_result","tool_use_id":"tool_1","content":"main.go"},{"type":"text","text":"Now summarize."}]`),
				},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 4)

		roles := chatMessageRoles(msgs)
		assert.Equal(t, []string{"user", "assistant", "tool", "user"}, roles)
		assert.Equal(t, "tool_1", msgs[2]["tool_call_id"])
		assert.Equal(t, "Now summarize.", msgs[3]["content"])
	})

	t.Run("non-tool message between tool_calls and result is deferred", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"List files"`)},
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"tool_use","id":"tool_1","name":"ls","input":{"path":"."}}]`),
				},
				{Role: "system", Content: json.RawMessage(`"A reminder arrived mid-turn."`)},
				{
					Role:    "user",
					Content: json.RawMessage(`[{"type":"tool_result","tool_use_id":"tool_1","content":"main.go"}]`),
				},
				{Role: "user", Content: json.RawMessage(`"Now summarize."`)},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 5)

		roles := chatMessageRoles(msgs)
		assert.Equal(t, []string{"user", "assistant", "tool", "system", "user"}, roles)
		assert.Equal(t, "A reminder arrived mid-turn.", msgs[3]["content"])
	})

	t.Run("parallel tool results keep adjacency", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Messages: []types.AnthropicMessage{
				{
					Role: "assistant",
					Content: json.RawMessage(`[
						{"type":"tool_use","id":"tool_1","name":"ls","input":{"path":"."}},
						{"type":"tool_use","id":"tool_2","name":"cat","input":{"file":"main.go"}}
					]`),
				},
				{
					Role: "user",
					Content: json.RawMessage(`[
						{"type":"tool_result","tool_use_id":"tool_1","content":"main.go"},
						{"type":"tool_result","tool_use_id":"tool_2","content":"package main"}
					]`),
				},
			},
		}
		msgs, err := messagesToChatMessages(req, true)
		require.NoError(t, err)
		require.Len(t, msgs, 3)

		roles := chatMessageRoles(msgs)
		assert.Equal(t, []string{"assistant", "tool", "tool"}, roles)
		assert.Equal(t, "tool_1", msgs[1]["tool_call_id"])
		assert.Equal(t, "tool_2", msgs[2]["tool_call_id"])
	})
}

// chatMessageRoles extracts the role sequence from converted chat messages.
func chatMessageRoles(msgs []map[string]any) []string {
	roles := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		role, _ := msg["role"].(string)
		roles = append(roles, role)
	}
	return roles
}

func TestMessagesToolsToChatTools(t *testing.T) {
	tools := []types.AnthropicTool{
		{
			Name:        "get_weather",
			Description: "Get the weather",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
		},
	}
	chatTools := messagesToolsToChatTools(tools)
	require.Len(t, chatTools, 1)
	assert.Equal(t, "function", chatTools[0]["type"])
	fn := chatTools[0]["function"].(map[string]any)
	assert.Equal(t, "get_weather", fn["name"])
	assert.Equal(t, "Get the weather", fn["description"])
}

func TestChatResponseToMessagesResponse(t *testing.T) {
	t.Run("text response", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-1",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "Hello!"},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "message", resp.Type)
		assert.Equal(t, "assistant", resp.Role)
		require.Len(t, resp.Content, 1)
		assert.Equal(t, "text", resp.Content[0].Type)
		assert.Equal(t, "Hello!", resp.Content[0].Text)
		assert.Equal(t, "end_turn", *resp.StopReason)
		assert.Equal(t, 10, resp.Usage.InputTokens)
		assert.Equal(t, 5, resp.Usage.OutputTokens)
	})

	t.Run("tool use response", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-2",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":\"SF\"}"}
					}]
				},
				"finish_reason": "tool_calls"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		require.Len(t, resp.Content, 1)
		assert.Equal(t, "tool_use", resp.Content[0].Type)
		assert.Equal(t, "call_1", resp.Content[0].ID)
		assert.Equal(t, "get_weather", resp.Content[0].Name)
		assert.JSONEq(t, `{"city":"SF"}`, string(resp.Content[0].Input))
		assert.Equal(t, "tool_use", *resp.StopReason)
	})

	t.Run("truncated tool call arguments still serialize", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-5",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":"}
					}]
				},
				"finish_reason": "length"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 100, "total_tokens": 110}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		_, err = json.Marshal(resp)
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(resp.Content[0].Input))
		assert.Equal(t, "max_tokens", *resp.StopReason)
	})

	t.Run("empty tool call arguments still serialize", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-6",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": ""}
					}]
				},
				"finish_reason": "tool_calls"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		_, err = json.Marshal(resp)
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(resp.Content[0].Input))
		assert.Equal(t, "tool_use", *resp.StopReason)
	})

	t.Run("with reasoning", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-3",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "42", "reasoning_content": "Thinking..."},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		require.Len(t, resp.Content, 2)
		assert.Equal(t, "thinking", resp.Content[0].Type)
		assert.Equal(t, "Thinking...", resp.Content[0].Thinking)
		assert.Equal(t, "text", resp.Content[1].Type)
		assert.Equal(t, "42", resp.Content[1].Text)
	})

	t.Run("max_tokens finish reason", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-4",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "partial..."},
				"finish_reason": "length"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 100, "total_tokens": 110}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "max_tokens", *resp.StopReason)
	})

	t.Run("stop finish reason with invalid arguments never reports tool_use", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-5",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":"}
					}]
				},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		require.NotNil(t, resp.StopReason)
		// A fabricated empty call must not be executed: without a usable
		// argument payload the turn is not a tool_use turn.
		assert.Equal(t, "end_turn", *resp.StopReason)
		require.Len(t, resp.Content, 1)
		assert.JSONEq(t, `{}`, string(resp.Content[0].Input))
		_, err = json.Marshal(resp)
		require.NoError(t, err)
	})

	t.Run("mixed calls drop the truncated tool call", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-6",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [
						{
							"id": "call_ok",
							"type": "function",
							"function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}
						},
						{
							"id": "call_cut",
							"type": "function",
							"function": {"name": "get_time", "arguments": "{\"tz\":"}
						}
					]
				},
				"finish_reason": "tool_calls"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		require.NotNil(t, resp.StopReason)
		assert.Equal(t, "tool_use", *resp.StopReason)
		require.Len(t, resp.Content, 1, "the truncated call must not reach the client as an executable tool_use block")
		assert.Equal(t, "call_ok", resp.Content[0].ID)
		assert.JSONEq(t, `{"city":"Paris"}`, string(resp.Content[0].Input))
		_, err = json.Marshal(resp)
		require.NoError(t, err)
	})

	t.Run("all arguments corrupted with tool_calls finish never reports tool_use", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-6b",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [
						{
							"id": "call_cut",
							"type": "function",
							"function": {"name": "get_weather", "arguments": "{\"city\":"}
						},
						{
							"id": "call_bad",
							"type": "function",
							"function": {"name": "get_time", "arguments": "not-json"}
						}
					]
				},
				"finish_reason": "tool_calls"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		require.NotNil(t, resp.StopReason)
		// No executable tool block survived, so the turn must not claim
		// tool_use: clients would otherwise stop and wait for tool results
		// that can never be produced.
		assert.Equal(t, "end_turn", *resp.StopReason)
		require.Len(t, resp.Content, 2)
		assert.JSONEq(t, `{}`, string(resp.Content[0].Input))
		assert.JSONEq(t, `{}`, string(resp.Content[1].Input))
		_, err = json.Marshal(resp)
		require.NoError(t, err)
	})

	t.Run("stop finish reason with valid tool arguments reports tool_use", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-7",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "qwen3",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":\"SF\"}"}
					}]
				},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "tool_use", *resp.StopReason)
	})
}

func TestResponsesResponseToMessagesResponse(t *testing.T) {
	t.Run("text output", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			ID:     "resp_1",
			Status: "completed",
			Model:  "gpt-4",
			Output: []types.ResponsesOutputItem{
				{
					Type: "message",
					Role: "assistant",
					Content: []types.ResponsesContentPart{
						{Type: "output_text", Text: "Hello from responses!"},
					},
				},
			},
			Usage: &types.ResponsesUsage{
				InputTokens:  10,
				OutputTokens: 5,
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		require.Len(t, result.Content, 1)
		assert.Equal(t, "text", result.Content[0].Type)
		assert.Equal(t, "Hello from responses!", result.Content[0].Text)
		assert.Equal(t, "end_turn", *result.StopReason)
		assert.Equal(t, 10, result.Usage.InputTokens)
	})

	t.Run("function call output", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "completed",
			Output: []types.ResponsesOutputItem{
				{
					Type:      "function_call",
					CallID:    "call_1",
					Name:      "get_weather",
					Arguments: `{"city":"SF"}`,
				},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		require.Len(t, result.Content, 1)
		assert.Equal(t, "tool_use", result.Content[0].Type)
		assert.Equal(t, "call_1", result.Content[0].ID)
		assert.Equal(t, "tool_use", *result.StopReason)
	})

	t.Run("non-completed statuses never report tool_use", func(t *testing.T) {
		for _, status := range []string{"failed", "in_progress", "queued", "cancelled", ""} {
			resp := &types.ResponsesResponse{
				Status: status,
				Output: []types.ResponsesOutputItem{
					{Type: "function_call", CallID: "call_1", Name: "get_weather", Arguments: `{"city":"SF"}`},
				},
			}
			result, err := responsesResponseToMessagesResponse(resp, "claude-3")
			require.NoError(t, err)
			assert.Equal(t, "end_turn", *result.StopReason, "status %q", status)
		}
	})

	t.Run("truncated function call arguments still serialize", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "incomplete",
			Output: []types.ResponsesOutputItem{
				{Type: "function_call", CallID: "call_1", Name: "get_weather", Arguments: `{"city":`},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		_, err = json.Marshal(result)
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(result.Content[0].Input))
	})

	t.Run("completed function call with invalid arguments never reports tool_use", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "completed",
			Output: []types.ResponsesOutputItem{
				{Type: "function_call", CallID: "call_1", Name: "get_weather", Arguments: `{"city":`},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		require.NotNil(t, result.StopReason)
		// A fabricated empty call must not be executed: without a usable
		// argument payload the turn is not a tool_use turn.
		assert.Equal(t, "end_turn", *result.StopReason)
		require.Len(t, result.Content, 1)
		assert.JSONEq(t, `{}`, string(result.Content[0].Input))
		_, err = json.Marshal(result)
		require.NoError(t, err)
	})

	t.Run("completed mixed calls drop the truncated tool call", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "completed",
			Output: []types.ResponsesOutputItem{
				{Type: "function_call", CallID: "call_ok", Name: "get_weather", Arguments: `{"city":"Paris"}`},
				{Type: "function_call", CallID: "call_cut", Name: "get_time", Arguments: `{"tz":`},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		require.NotNil(t, result.StopReason)
		assert.Equal(t, "tool_use", *result.StopReason)
		require.Len(t, result.Content, 1, "the truncated call must not reach the client as an executable tool_use block")
		assert.Equal(t, "call_ok", result.Content[0].ID)
		assert.JSONEq(t, `{"city":"Paris"}`, string(result.Content[0].Input))
		_, err = json.Marshal(result)
		require.NoError(t, err)
	})

	t.Run("incomplete function call keeps max_tokens", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "incomplete",
			Output: []types.ResponsesOutputItem{
				{Type: "function_call", CallID: "call_1", Name: "get_weather", Arguments: `{"city":`},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "max_tokens", *result.StopReason)
	})

	t.Run("reasoning output", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "completed",
			Output: []types.ResponsesOutputItem{
				{
					Type: "reasoning",
					Summary: []types.ResponsesSummaryPart{
						{Type: "summary_text", Text: "Reasoning here"},
					},
				},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		require.Len(t, result.Content, 1)
		assert.Equal(t, "thinking", result.Content[0].Type)
		assert.Equal(t, "Reasoning here", result.Content[0].Thinking)
	})

	t.Run("incomplete status", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status: "incomplete",
			Output: []types.ResponsesOutputItem{
				{Type: "message", Role: "assistant", Content: []types.ResponsesContentPart{{Type: "output_text", Text: "partial"}}},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "max_tokens", *result.StopReason)
	})

	t.Run("incomplete status with content_filter", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			Status:            "incomplete",
			IncompleteDetails: json.RawMessage(`{"reason":"content_filter"}`),
			Output: []types.ResponsesOutputItem{
				{Type: "message", Role: "assistant", Content: []types.ResponsesContentPart{{Type: "output_text", Text: "partial"}}},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "refusal", *result.StopReason)
	})
}

func TestMessagesToResponsesRequest(t *testing.T) {
	t.Run("basic conversion", func(t *testing.T) {
		temp := 0.7
		req := &types.AnthropicMessagesRequest{
			Model:     "claude-3",
			MaxTokens: 1024,
			System:    json.RawMessage(`"Be helpful"`),
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Hello"`)},
				{Role: "assistant", Content: json.RawMessage(`"Hi"`)},
				{Role: "user", Content: json.RawMessage(`"How are you?"`)},
			},
			Temperature: &temp,
		}
		respReq, err := messagesToResponsesRequest(req, "claude-3")
		require.NoError(t, err)
		assert.Equal(t, "claude-3", respReq.Model)
		assert.NotNil(t, respReq.MaxOutputTokens)
		assert.Equal(t, 1024, *respReq.MaxOutputTokens)
		assert.NotNil(t, respReq.Temperature)
		assert.Equal(t, 0.7, *respReq.Temperature)

		// Check instructions
		var instrStr string
		require.NoError(t, json.Unmarshal(respReq.Instructions, &instrStr))
		assert.Equal(t, "Be helpful", instrStr)

		// Check input items
		var items []map[string]any
		require.NoError(t, json.Unmarshal(respReq.Input, &items))
		require.Len(t, items, 3)
	})

	t.Run("with tools", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Model:     "claude-3",
			MaxTokens: 1024,
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"What's the weather?"`)},
			},
			Tools: []types.AnthropicTool{
				{Name: "get_weather", Description: "Get weather", InputSchema: json.RawMessage(`{"type":"object"}`)},
			},
		}
		respReq, err := messagesToResponsesRequest(req, "claude-3")
		require.NoError(t, err)
		require.NotNil(t, respReq.Tools)

		var tools []map[string]any
		require.NoError(t, json.Unmarshal(respReq.Tools, &tools))
		require.Len(t, tools, 1)
		assert.Equal(t, "function", tools[0]["type"])
		assert.Equal(t, "get_weather", tools[0]["name"])
	})

	t.Run("with thinking", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Model:     "claude-3",
			MaxTokens: 1024,
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Think carefully"`)},
			},
			Thinking: &types.AnthropicThinking{Type: "enabled", BudgetTokens: 10000},
		}
		respReq, err := messagesToResponsesRequest(req, "claude-3")
		require.NoError(t, err)
		require.NotNil(t, respReq.Reasoning)

		var reasoning map[string]any
		require.NoError(t, json.Unmarshal(respReq.Reasoning, &reasoning))
		assert.Equal(t, "medium", reasoning["effort"])
	})

	t.Run("metadata user is not forwarded", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Model:     "claude-3",
			MaxTokens: 1024,
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Hello"`)},
			},
			Metadata: &types.AnthropicMetadata{UserID: "claude-code-user"},
		}
		respReq, err := messagesToResponsesRequest(req, "claude-3")
		require.NoError(t, err)
		assert.Empty(t, respReq.User, "metadata.user_id must not be forwarded as the upstream user field")
	})

	t.Run("tool use and result in messages", func(t *testing.T) {
		req := &types.AnthropicMessagesRequest{
			Model:     "claude-3",
			MaxTokens: 1024,
			Messages: []types.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"Weather?"`)},
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"tool_use","id":"tool_1","name":"get_weather","input":{"city":"SF"}}]`),
				},
				{
					Role:    "user",
					Content: json.RawMessage(`[{"type":"tool_result","tool_use_id":"tool_1","content":"72F"}]`),
				},
			},
		}
		respReq, err := messagesToResponsesRequest(req, "claude-3")
		require.NoError(t, err)

		var items []map[string]any
		require.NoError(t, json.Unmarshal(respReq.Input, &items))
		require.Len(t, items, 3)

		// The third item should be function_call_output
		assert.Equal(t, "function_call_output", items[2]["type"])
		assert.Equal(t, "tool_1", items[2]["call_id"])
	})
}

func TestChatFinishReasonToStopReason(t *testing.T) {
	tests := []struct {
		finishReason string
		expected     string
	}{
		{"stop", "end_turn"},
		{"length", "max_tokens"},
		{"tool_calls", "tool_use"},
		{"function_call", "tool_use"},
		{"stop_sequence", "stop_sequence"},
		{"content_filter", "refusal"},
		{"unknown", "end_turn"},
	}
	for _, tt := range tests {
		t.Run(tt.finishReason, func(t *testing.T) {
			assert.Equal(t, tt.expected, chatFinishReasonToStopReason(tt.finishReason))
		})
	}
}

func TestBudgetToEffort(t *testing.T) {
	tests := []struct {
		budget   int
		expected string
	}{
		{1000, "low"},
		{5000, "low"},
		{10000, "medium"},
		{20000, "medium"},
		{50000, "high"},
	}
	for _, tt := range tests {
		t.Run("", func(t *testing.T) {
			assert.Equal(t, tt.expected, budgetToEffort(tt.budget))
		})
	}
}

func TestNewMessagesResponseID(t *testing.T) {
	id1 := newMessagesResponseID()
	id2 := newMessagesResponseID()
	assert.NotEmpty(t, id1)
	assert.NotEqual(t, id1, id2)
	assert.Contains(t, id1, "msg_agw_")
}

func TestConvertToolChoiceForChat(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"auto", `{"type":"auto"}`, `"auto"`},
		{"any → required", `{"type":"any"}`, `"required"`},
		{"none", `{"type":"none"}`, `"none"`},
		{"tool → function", `{"type":"tool","name":"get_weather"}`, `{"type":"function","function":{"name":"get_weather"}}`},
		{"unknown defaults to auto", `{"type":"weird"}`, `"auto"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := convertToolChoiceForChat(json.RawMessage(tt.input))
			require.NoError(t, err)
			assert.JSONEq(t, tt.expected, string(result))
		})
	}
}

func TestConvertToolChoiceForResponses(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"auto", `{"type":"auto"}`, `"auto"`},
		{"any → required", `{"type":"any"}`, `"required"`},
		{"none", `{"type":"none"}`, `"none"`},
		{"tool → function (flat)", `{"type":"tool","name":"get_weather"}`, `{"type":"function","name":"get_weather"}`},
		{"unknown defaults to auto", `{"type":"weird"}`, `"auto"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := convertToolChoiceForResponses(json.RawMessage(tt.input))
			require.NoError(t, err)
			assert.JSONEq(t, tt.expected, string(result))
		})
	}
}

func TestExtractCarriesPriorityScope(t *testing.T) {
	// The quota middleware sets the API key's server-side priority scope in
	// the request context BEFORE the handler runs; the Extract phase must
	// copy it onto the metadata so the admission reservation queue resolves
	// the queue priority from the trusted source (scope wins over anything
	// else; without this line the anthropic /v1/messages path silently
	// degrades every key to low priority).
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	httpbase.SetCurrentUser(c, "tester")
	httpbase.SetCurrentNamespaceUUID(c, "ns-uuid")
	httpbase.SetAccessToken(c, "k")
	httpbase.SetAPIKeyPriorityScope(c, "high")

	req := &types.AnthropicMessagesRequest{
		Model:     "fake-chat",
		MaxTokens: 16,
		Messages:  []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

	h := New(Deps{})
	meta, err := h.Extract(c)
	require.NoError(t, err)
	require.NotNil(t, meta)
	require.Equal(t, "high", meta.PriorityScope, "the Extract phase must carry the server-side priority scope")
}

func TestUncachedInputTokens(t *testing.T) {
	assert.Equal(t, 70, uncachedInputTokens(100, 30))
	assert.Equal(t, 100, uncachedInputTokens(100, 0))
	assert.Equal(t, 0, uncachedInputTokens(100, 150), "cached larger than prompt must not go negative")
	assert.Equal(t, 50, uncachedInputTokens(100, 30, 20), "cache reads and writes are both excluded")
	assert.Equal(t, 0, uncachedInputTokens(100, 80, 40), "combined cache larger than prompt must not go negative")
}

func TestResponsesUsageExcludesCacheReadsAndWrites(t *testing.T) {
	resp := &types.ResponsesResponse{
		ID: "resp_1", Status: "completed", Model: "gpt-4",
		Output: []types.ResponsesOutputItem{{
			Type: "message", Role: "assistant",
			Content: []types.ResponsesContentPart{{Type: "output_text", Text: "Hi"}},
		}},
		Usage: &types.ResponsesUsage{
			InputTokens: 100, OutputTokens: 5,
			InputTokensDetails: &types.ResponsesInputTokenDetails{CachedTokens: 30, CachedCreationTokens: 20},
		},
	}
	result, err := responsesResponseToMessagesResponse(resp, "claude-3")
	require.NoError(t, err)
	assert.Equal(t, 50, result.Usage.InputTokens)
	assert.Equal(t, 30, result.Usage.CacheReadInputTokens)
	assert.Equal(t, 20, result.Usage.CacheCreationInputTokens)
}

func TestUsageExcludesCacheReads(t *testing.T) {
	t.Run("chat response", func(t *testing.T) {
		chatJSON := `{
			"id": "chatcmpl-1", "object": "chat.completion", "model": "qwen3",
			"choices": [{"index": 0, "message": {"role": "assistant", "content": "Hi"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 100, "completion_tokens": 5, "total_tokens": 105,
				"prompt_tokens_details": {"cached_tokens": 30}}
		}`
		resp, err := chatResponseToMessagesResponse([]byte(chatJSON), "claude-3")
		require.NoError(t, err)
		assert.Equal(t, 70, resp.Usage.InputTokens)
		assert.Equal(t, 30, resp.Usage.CacheReadInputTokens)
	})

	t.Run("responses response", func(t *testing.T) {
		resp := &types.ResponsesResponse{
			ID: "resp_1", Status: "completed", Model: "gpt-4",
			Output: []types.ResponsesOutputItem{{
				Type: "message", Role: "assistant",
				Content: []types.ResponsesContentPart{{Type: "output_text", Text: "Hi"}},
			}},
			Usage: &types.ResponsesUsage{
				InputTokens: 100, OutputTokens: 5,
				InputTokensDetails: &types.ResponsesInputTokenDetails{CachedTokens: 30},
			},
		}
		result, err := responsesResponseToMessagesResponse(resp, "claude-3")
		require.NoError(t, err)
		assert.Equal(t, 70, result.Usage.InputTokens)
		assert.Equal(t, 30, result.Usage.CacheReadInputTokens)
	})
}

func TestBuildChatCompletionFromResponsesResponseFinishReason(t *testing.T) {
	call := types.ResponsesOutputItem{Type: "function_call", CallID: "call_1", Name: "get_weather", Arguments: `{"city":"SF"}`}
	cases := []struct {
		status string
		output []types.ResponsesOutputItem
		want   string
	}{
		{"completed", []types.ResponsesOutputItem{call}, "tool_calls"},
		{"completed", nil, "stop"},
		{"incomplete", []types.ResponsesOutputItem{call}, "length"},
		{"failed", []types.ResponsesOutputItem{call}, "stop"},
	}
	for _, tc := range cases {
		got := buildChatCompletionFromResponsesResponse(&types.ResponsesResponse{Status: tc.status, Output: tc.output}, "m")
		require.Len(t, got.Choices, 1)
		assert.Equal(t, tc.want, got.Choices[0].FinishReason, "status %q", tc.status)
	}
}

func TestMessagesToResponsesRequestDisableParallelToolUse(t *testing.T) {
	req := &types.AnthropicMessagesRequest{
		Model:      "test-model",
		MaxTokens:  1024,
		Messages:   []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		Tools:      []types.AnthropicTool{{Name: "get_weather", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		ToolChoice: json.RawMessage(`{"type":"any","disable_parallel_tool_use":true}`),
	}
	respReq, err := messagesToResponsesRequest(req, "upstream-model")
	require.NoError(t, err)
	require.NotNil(t, respReq.ParallelToolCalls)
	assert.False(t, *respReq.ParallelToolCalls)

	req.ToolChoice = json.RawMessage(`{"type":"any"}`)
	respReq, err = messagesToResponsesRequest(req, "upstream-model")
	require.NoError(t, err)
	assert.Nil(t, respReq.ParallelToolCalls)
}
