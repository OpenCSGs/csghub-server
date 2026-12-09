package types

import (
	"encoding/json"

	"github.com/openai/openai-go/v3"
)

type LLMLogUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type LLMLogMessage struct {
	Role             string          `json:"role"`
	Content          string          `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        json.RawMessage `json:"tool_calls,omitempty"`
	FinishReason     string          `json:"finish_reason,omitempty"`
}

type LLMLogTraceInfo struct {
	ResponseID    string
	FinishReasons []string
}

type LLMLogRecord struct {
	// HTTPArchive preserves the versioned raw exchange event without interpreting protocol fields.
	HTTPArchive json.RawMessage `json:"http_archive,omitempty"`
	RequestID   string          `json:"request_id"`
	EventTime   string          `json:"event_time"`
	SampleType  string          `json:"sample_type"`
	ModelID     string          `json:"model_id"`
	UserUUID    string          `json:"user_uuid"`
	Tools       json.RawMessage `json:"tools"`
	Messages    []LLMLogMessage `json:"messages"`
	Usage       LLMLogUsage     `json:"usage"`
	Metadata    map[string]any  `json:"metadata,omitempty"`
}

type LLMLogRequest struct {
	Messages []openai.ChatCompletionMessageParamUnion
	Tools    []openai.ChatCompletionToolUnionParam
	Stream   bool
}

const (
	LLMLogSourceStatusAvailable   = "available"
	LLMLogSourceStatusEmpty       = "empty"
	LLMLogSourceStatusUnavailable = "unavailable"
)

// LLMLogSyncSourceSummary is a point-in-time snapshot of the OSS objects the
// curated dataflow reads for one date. Chat logs and HTTP archives live under
// the same date prefix and are counted separately.
type LLMLogSyncSourceSummary struct {
	Bucket             string `json:"bucket"`
	Prefix             string `json:"prefix"`
	ChatObjectCount    int64  `json:"chat_object_count"`
	ChatBytes          int64  `json:"chat_bytes"`
	ArchiveObjectCount int64  `json:"archive_object_count"`
	ArchiveBytes       int64  `json:"archive_bytes"`
	// Truncated reports that the listing stopped at its object cap.
	Truncated bool `json:"truncated"`
}

func (s LLMLogSyncSourceSummary) ObjectCount() int64 {
	return s.ChatObjectCount + s.ArchiveObjectCount
}

func (s LLMLogSyncSourceSummary) TotalBytes() int64 {
	return s.ChatBytes + s.ArchiveBytes
}
