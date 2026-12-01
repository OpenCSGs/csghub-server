package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/compress"
	"opencsg.com/csghub-server/builder/rpc"
)

func TestNonStreamResponseWriter_Write(t *testing.T) {
	// Create test context
	gin.SetMode(gin.TestMode)
	t.Run("basic write without processing", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		modComponent := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: modComponent, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})
		// Execute write operation
		data := []byte("Hello, World!")
		n, err := nsw.Write(data)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})

	t.Run("write with valid JSON completion", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		modComponent := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: modComponent, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "This is a test response",
						},
					},
				},
			},
		}

		data, _ := json.Marshal(completion)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(data, &expectCompletion)

		modComponent.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).Return(&rpc.CheckResult{IsSensitive: false}, nil)
		// Execute write operation
		n, err := nsw.Write(data)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})

	t.Run("write with nil moderation component", func(t *testing.T) {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: nil, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "This is a test response",
						},
					},
				},
			},
		}

		data, _ := json.Marshal(completion)
		n, err := nsw.Write(data)

		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})

	t.Run("write with empty choices", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data without choices
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{},
			},
		}
		data, _ := json.Marshal(completion)

		// Execute write operation
		n, err := nsw.Write(data)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})
}

func TestNonStreamResponseWriter_WithModeration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("moderation detects sensitive content", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "sensitive content",
						},
					},
				},
			},
		}

		data, _ := json.Marshal(completion)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(data, &expectCompletion)
		mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).
			Return(&rpc.CheckResult{IsSensitive: true}, nil)
		// Execute write operation
		n, err := nsw.Write(data)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})

	t.Run("moderation returns error", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "test content",
						},
					},
				},
			},
		}
		data, _ := json.Marshal(completion)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(data, &expectCompletion)
		mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).
			Return(nil, errors.New("some error"))

		// Execute write operation
		n, err := nsw.Write(data)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})
}

func TestNonStreamResponseWriter_compressedData(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("compressed data processing", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "gzip")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data and compress
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "test content",
						},
					},
				},
			},
		}
		jsonData, _ := json.Marshal(completion)
		compressedData, err := compress.Encode("gzip", jsonData)
		require.NoError(t, err)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(jsonData, &expectCompletion)
		mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).
			Return(&rpc.CheckResult{IsSensitive: false}, nil)
		// Execute write operation
		n, err := nsw.Write(compressedData)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(compressedData), n)
	})

	t.Run("compressed data wrong", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "gzip")
		ctx, _ := gin.CreateTestContext(w)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: component.NewMockModeration(t), TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data and compress
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "test content",
						},
					},
				},
			},
		}
		jsonData, _ := json.Marshal(completion)

		// Execute write operation
		n, err := nsw.Write(jsonData)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(jsonData), n)
	})

	t.Run("moderation with compressed data", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "gzip")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data and compress
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "sensitive content",
						},
					},
				},
			},
		}
		jsonData, _ := json.Marshal(completion)
		compressedData, err := compress.Encode("gzip", jsonData)
		require.NoError(t, err)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(jsonData, &expectCompletion)
		mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).
			Return(&rpc.CheckResult{IsSensitive: true}, nil)

		// Execute write operation
		n, err := nsw.Write(compressedData)

		// Verify results
		require.NoError(t, err)
		require.Equal(t, len(compressedData), n)
	})
}

func TestNonStreamResponseWriter_multipleWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("multiple writes should not process multiple times", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		w.Header().Set("Content-Encoding", "")
		ctx, _ := gin.CreateTestContext(w)
		mockMod := component.NewMockModeration(t)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Create valid ChatCompletion data
		completion := types.ChatCompletion{
			ChatCompletion: openai.ChatCompletion{
				Choices: []openai.ChatCompletionChoice{
					{
						Message: openai.ChatCompletionMessage{
							Content: "test content",
						},
					},
				},
			},
		}
		data, _ := json.Marshal(completion)
		var expectCompletion types.ChatCompletion
		_ = json.Unmarshal(data, &expectCompletion)
		mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, expectCompletion).
			Return(&rpc.CheckResult{IsSensitive: false}, nil)

		// Execute multiple write operations
		for i := 0; i < 3; i++ {
			n, err := nsw.Write(data)
			require.NoError(t, err)
			require.Equal(t, len(data), n)
		}

	})
}

func TestNonStreamResponseWriter_ClearBuffer(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("clear buffer writes remaining data", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: component.NewMockModeration(t), TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Write some data without triggering processing
		data := []byte("incomplete data")
		datalen, err := nsw.Write(data)
		require.Equal(t, datalen, len(data))
		require.NoError(t, err)
		// Clear buffer
		nsw.ClearBuffer()

		// Verify data was written
		require.Contains(t, w.Body.String(), string(data))
	})
}

func TestNonStreamResponseWriter_HeaderAndWriteHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("header methods delegate to internal writer", func(t *testing.T) {
		// Prepare test data
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: component.NewMockModeration(t), TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

		// Test Header method
		header := nsw.Header()
		header.Set("X-Test", "test value")
		require.Equal(t, "test value", w.Header().Get("X-Test"))

		// Test WriteHeader method
		nsw.WriteHeader(http.StatusOK)
		require.Equal(t, http.StatusOK, w.Code)
	})
}

// Helper method: implements Usage interface
type Usage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

func TestNonStreamResponseWriter_BlockedResponseStripsToolCalls(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Encoding", "")
	ctx, _ := gin.CreateTestContext(w)
	mockMod := component.NewMockModeration(t)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, RequestCtx: context.Background()})

	completion := types.ChatCompletion{
		ChatCompletion: openai.ChatCompletion{
			Choices: []openai.ChatCompletionChoice{{
				Message: openai.ChatCompletionMessage{
					Content: "",
					ToolCalls: []openai.ChatCompletionMessageToolCallUnion{{
						ID:       "call-1",
						Type:     "function",
						Function: openai.ChatCompletionMessageFunctionToolCallFunction{Name: "run_shell", Arguments: "{\"cmd\":\"ls\"}"},
					}},
				},
				FinishReason: "tool_calls",
			}},
		},
	}
	raw, err := json.Marshal(completion)
	require.NoError(t, err)

	mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, mock.Anything).
		Return(&rpc.CheckResult{IsSensitive: true, Reason: "toxic"}, nil).Once()

	n, err := nsw.Write(raw)
	require.NoError(t, err)
	assert.Positive(t, n)

	var out types.ChatCompletion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "The message includes inappropriate content and has been blocked. We appreciate your understanding and cooperation.", out.Choices[0].Message.Content)
	assert.Empty(t, out.Choices[0].Message.ToolCalls, "a gated response must not carry executable tool calls")
}

func TestNonStreamResponseWriter_EmptyChoicesSplitAcrossWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, RequestCtx: context.Background()})

	body := []byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":0,"total_tokens":1}}`)
	half := len(body) / 2

	n, err := nsw.Write(body[:half])
	require.NoError(t, err)
	require.Equal(t, half, n)

	n, err = nsw.Write(body[half:])
	require.NoError(t, err)
	require.Equal(t, len(body)-half, n)

	assert.Equal(t, string(body), w.Body.String())
}

func TestNonStreamResponseWriter_BlockedResponseDropsReasoning(t *testing.T) {
	for name, body := range map[string]string{
		"reasoning_content": `{"choices":[{"message":{"role":"assistant","content":"answer","reasoning_content":"secret thoughts"}}]}`,
		"reasoning":         `{"choices":[{"message":{"role":"assistant","content":"answer","reasoning":"secret thoughts"}}]}`,
		"both":              `{"choices":[{"message":{"role":"assistant","content":"answer","reasoning_content":"secret thoughts","reasoning":"secret thoughts"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			w.Header().Set("Content-Encoding", "")
			ctx, _ := gin.CreateTestContext(w)
			mockMod := component.NewMockModeration(t)
			nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, RequestCtx: context.Background()})

			mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, mock.Anything).
				Return(&rpc.CheckResult{IsSensitive: true, Reason: "toxic"}, nil).Once()

			_, err := nsw.Write([]byte(body))
			require.NoError(t, err)

			assert.NotContains(t, w.Body.String(), "secret thoughts", "a blocked response must not carry the original reasoning text")
			var out types.ChatCompletion
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			assert.Contains(t, out.Choices[0].Message.Content, "has been blocked")
		})
	}
}

func TestNonStreamResponseWriter_BlockedResponseRedactsAllChoices(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Encoding", "")
	ctx, _ := gin.CreateTestContext(w)
	mockMod := component.NewMockModeration(t)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, RequestCtx: context.Background()})

	mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, mock.Anything).
		Return(&rpc.CheckResult{IsSensitive: true, Reason: "toxic"}, nil).Once()

	body := `{"choices":[{"index":0,"message":{"role":"assistant","content":"first answer","annotations":[{"type":"url_citation","url_citation":{"title":"Example","url":"https://example.com","start_index":0,"end_index":5}}]}},{"index":1,"message":{"role":"assistant","content":"second answer","refusal":"sample refusal","audio":{"id":"audio-1","data":"c2FtcGxl","expires_at":123,"transcript":"sample transcript"},"tool_calls":[{"id":"call-1","type":"function","function":{"name":"run_shell","arguments":"{}"}}]}}]}`
	_, err := nsw.Write([]byte(body))
	require.NoError(t, err)

	var out types.ChatCompletion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Choices, 2)
	for _, choice := range out.Choices {
		assert.Contains(t, choice.Message.Content, "has been blocked")
		assert.Empty(t, choice.Message.ToolCalls)
		assert.Empty(t, choice.Message.Refusal)
		assert.Empty(t, choice.Message.Annotations)
		assert.Empty(t, choice.Message.Audio.ID)
		assert.Empty(t, choice.Message.Audio.Data)
		assert.Zero(t, choice.Message.Audio.ExpiresAt)
		assert.Empty(t, choice.Message.Audio.Transcript)
	}
}

func TestNonStreamResponseWriter_NoModerationPreservesReasoning(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Encoding", "")
	ctx, _ := gin.CreateTestContext(w)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, RequestCtx: context.Background()})

	body := `{"choices":[{"message":{"role":"assistant","content":"answer","reasoning_content":"thoughts a","reasoning":"thoughts b"}}]}`
	_, err := nsw.Write([]byte(body))
	require.NoError(t, err)
	assert.Equal(t, body, w.Body.String())
}

func TestNonStreamResponseWriter_SensitiveReplacesEveryChoice(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	w.Header().Set("Content-Encoding", "")
	ctx, _ := gin.CreateTestContext(w)
	mockMod := component.NewMockModeration(t)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

	completion := types.ChatCompletion{
		ChatCompletion: openai.ChatCompletion{
			Choices: []openai.ChatCompletionChoice{
				{
					Message: openai.ChatCompletionMessage{
						Content: "clean choice",
						ToolCalls: []openai.ChatCompletionMessageToolCallUnion{{
							ID:       "call_1",
							Type:     "function",
							Function: openai.ChatCompletionMessageFunctionToolCallFunction{Name: "get_weather", Arguments: `{"city":"SF"}`},
						}},
					},
					FinishReason: "tool_calls",
				},
				{
					Message: openai.ChatCompletionMessage{
						Content: "sensitive choice",
					},
				},
			},
		},
	}
	data, _ := json.Marshal(completion)
	mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, mock.Anything).
		Return(&rpc.CheckResult{IsSensitive: true}, nil)

	_, err := nsw.Write(data)
	require.NoError(t, err)

	var got types.ChatCompletion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Choices, 2)
	blockMessage := "The message includes inappropriate content and has been blocked. We appreciate your understanding and cooperation."
	for i, choice := range got.Choices {
		assert.Equal(t, blockMessage, choice.Message.Content, "choice %d must be replaced", i)
		assert.Empty(t, choice.Message.ToolCalls, "choice %d must not carry executable tool calls", i)
	}
}

func TestNonStreamResponseWriter_SensitiveClearsRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	w.Header().Set("Content-Encoding", "")
	ctx, _ := gin.CreateTestContext(w)
	mockMod := component.NewMockModeration(t)
	nsw := newNonStreamResponseWriter(ChatWriterParams{InternalWriter: ctx.Writer, ModerationComponent: mockMod, TokenCounter: nil, Recorder: nil, RequestCtx: context.Background()})

	// Refusal is an audited named field: a blocked response must not carry
	// the refused text back to the client.
	completion := types.ChatCompletion{
		ChatCompletion: openai.ChatCompletion{
			Choices: []openai.ChatCompletionChoice{
				{
					Message: openai.ChatCompletionMessage{Content: "clean"},
				},
				{
					Message: openai.ChatCompletionMessage{
						Content: "",
						Refusal: "the rejected secret text",
						Role:    "assistant",
					},
				},
			},
		},
	}
	data, _ := json.Marshal(completion)
	mockMod.EXPECT().CheckChatNonStreamResponse(mock.Anything, mock.Anything).
		Return(&rpc.CheckResult{IsSensitive: true, Reason: "toxic"}, nil)

	_, err := nsw.Write(data)
	require.NoError(t, err)

	var got types.ChatCompletion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Choices, 2)
	for i, choice := range got.Choices {
		assert.Empty(t, choice.Message.Refusal, "choice %d must not carry the refused text", i)
		assert.NotContains(t, w.Body.String(), "the rejected secret text")
	}
}
