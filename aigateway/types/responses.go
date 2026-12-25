package types

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/buger/jsonparser"

	commonweights "opencsg.com/csghub-server/common/types"
)

// ResponsesRequest is the AIGateway-owned DTO for OpenAI-compatible
// POST /v1/responses. Unknown fields are preserved for native passthrough.
type ResponsesRequest struct {
	// RetainNativeBody is enabled by the HTTP pipeline, which only rewrites
	// Model and PreviousResponseID before passing the request upstream.
	RetainNativeBody bool `json:"-"`
	nativeBody       []byte
	nativeModel      responsesFieldSpan
	nativePreviousID responsesFieldSpan
	inputView        *responsesInputView
	RoutingWeights   *commonweights.RoutingWeights `json:"-"`
	// RetainRoutingBody controls routing-only snapshots; nil preserves direct decode compatibility.
	RetainRoutingBody    func(string) bool          `json:"-"`
	RawBody              json.RawMessage            `json:"-"`
	Model                string                     `json:"model"`
	Input                json.RawMessage            `json:"input,omitempty"`
	Instructions         json.RawMessage            `json:"instructions,omitempty"`
	PreviousResponseID   string                     `json:"previous_response_id,omitempty"`
	Store                *bool                      `json:"store,omitempty"`
	Stream               bool                       `json:"stream,omitempty"`
	StreamOptions        json.RawMessage            `json:"stream_options,omitempty"`
	MaxOutputTokens      *int                       `json:"max_output_tokens,omitempty"`
	Temperature          *float64                   `json:"temperature,omitempty"`
	TopP                 *float64                   `json:"top_p,omitempty"`
	TopLogprobs          *int                       `json:"top_logprobs,omitempty"`
	Text                 json.RawMessage            `json:"text,omitempty"`
	Tools                json.RawMessage            `json:"tools,omitempty"`
	ToolChoice           json.RawMessage            `json:"tool_choice,omitempty"`
	ParallelToolCalls    *bool                      `json:"parallel_tool_calls,omitempty"`
	Metadata             json.RawMessage            `json:"metadata,omitempty"`
	Background           *bool                      `json:"background,omitempty"`
	Conversation         json.RawMessage            `json:"conversation,omitempty"`
	Prompt               json.RawMessage            `json:"prompt,omitempty"`
	MaxToolCalls         *int                       `json:"max_tool_calls,omitempty"`
	Reasoning            json.RawMessage            `json:"reasoning,omitempty"`
	Include              json.RawMessage            `json:"include,omitempty"`
	Truncation           json.RawMessage            `json:"truncation,omitempty"`
	User                 string                     `json:"user,omitempty"`
	ServiceTier          string                     `json:"service_tier,omitempty"`
	ContextManagement    json.RawMessage            `json:"context_management,omitempty"`
	PromptCacheKey       string                     `json:"prompt_cache_key,omitempty"`
	PromptCacheRetention string                     `json:"prompt_cache_retention,omitempty"`
	SafetyIdentifier     string                     `json:"safety_identifier,omitempty"`
	ExtraFields          map[string]json.RawMessage `json:"-"`
}

var errLegacyResponsesFields = errors.New("noncanonical Responses request fields")

func (r *ResponsesRequest) UnmarshalJSON(data []byte) error {
	clean, weights, err := extractRoutingWeights(data)
	if err != nil {
		return err
	}
	tmp := ResponsesRequest{RetainRoutingBody: r.RetainRoutingBody, RetainNativeBody: r.RetainNativeBody}
	// Own the original JSON because the caller may reuse its decode buffer.
	data = bytes.Clone(clean)
	err = tmp.decodeFields(data)
	if errors.Is(err, errLegacyResponsesFields) || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		// Preserve encoding/json's case-folding and duplicate-field behavior.
		tmp = ResponsesRequest{RetainRoutingBody: r.RetainRoutingBody, RetainNativeBody: r.RetainNativeBody}
		if err := tmp.decodeLegacyFields(data); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if tmp.RetainNativeBody {
		tmp.nativeBody = data
		tmp.nativeModel.value = tmp.Model
		tmp.nativePreviousID.value = tmp.PreviousResponseID
	}
	if tmp.RetainRoutingBody == nil || tmp.RetainRoutingBody(tmp.Model) {
		tmp.RawBody = data
	}
	tmp.RoutingWeights = weights
	tmp.inputView = &responsesInputView{raw: tmp.Input, instructions: tmp.Instructions}
	*r = tmp
	return nil
}

func (r *ResponsesRequest) decodeFields(data []byte) error {
	seen := make(map[string]struct{})
	return jsonparser.ObjectEach(data, func(key, value []byte, kind jsonparser.ValueType, end int) error {
		name := string(key)
		if _, exists := seen[name]; exists || !canonicalResponsesField(key) {
			return errLegacyResponsesFields
		}
		seen[name] = struct{}{}
		start := end - len(value)
		if kind == jsonparser.String {
			start -= 2 // ObjectEach excludes the enclosing quotes.
		}
		if r.RetainNativeBody {
			switch name {
			case "model":
				r.nativeModel.start, r.nativeModel.end = start, end
			case "previous_response_id":
				r.nativePreviousID.start, r.nativePreviousID.end = start, end
			}
		}
		return r.decodeField(name, data[start:end:end])
	})
}

func canonicalResponsesField(key []byte) bool {
	// Decode non-ASCII keys through encoding/json so Unicode case folds
	// (for example long s vs S) keep their previous interpretation.
	for _, ch := range key {
		if ch >= 0x80 || ch >= 'A' && ch <= 'Z' {
			return false
		}
	}
	return true
}

func (r *ResponsesRequest) decodeField(key string, data json.RawMessage) error {
	switch key {
	case "model":
		return json.Unmarshal(data, &r.Model)
	case "input":
		r.Input = data
		return nil
	case "instructions":
		r.Instructions = data
		return nil
	case "previous_response_id":
		return json.Unmarshal(data, &r.PreviousResponseID)
	case "store":
		return json.Unmarshal(data, &r.Store)
	case "stream":
		return json.Unmarshal(data, &r.Stream)
	case "stream_options":
		r.StreamOptions = data
		return nil
	case "max_output_tokens":
		return json.Unmarshal(data, &r.MaxOutputTokens)
	case "temperature":
		return json.Unmarshal(data, &r.Temperature)
	case "top_p":
		return json.Unmarshal(data, &r.TopP)
	case "top_logprobs":
		return json.Unmarshal(data, &r.TopLogprobs)
	case "text":
		r.Text = data
		return nil
	case "tools":
		r.Tools = data
		return nil
	case "tool_choice":
		r.ToolChoice = data
		return nil
	case "parallel_tool_calls":
		return json.Unmarshal(data, &r.ParallelToolCalls)
	case "metadata":
		r.Metadata = data
		return nil
	case "background":
		return json.Unmarshal(data, &r.Background)
	case "conversation":
		r.Conversation = data
		return nil
	case "prompt":
		r.Prompt = data
		return nil
	case "max_tool_calls":
		return json.Unmarshal(data, &r.MaxToolCalls)
	case "reasoning":
		r.Reasoning = data
		return nil
	case "include":
		r.Include = data
		return nil
	case "truncation":
		r.Truncation = data
		return nil
	case "user":
		return json.Unmarshal(data, &r.User)
	case "service_tier":
		return json.Unmarshal(data, &r.ServiceTier)
	case "context_management":
		r.ContextManagement = data
		return nil
	case "prompt_cache_key":
		return json.Unmarshal(data, &r.PromptCacheKey)
	case "prompt_cache_retention":
		return json.Unmarshal(data, &r.PromptCacheRetention)
	case "safety_identifier":
		return json.Unmarshal(data, &r.SafetyIdentifier)
	default:
		if r.ExtraFields == nil {
			r.ExtraFields = make(map[string]json.RawMessage)
		}
		r.ExtraFields[key] = data
		return nil
	}
}

func (r *ResponsesRequest) decodeLegacyFields(data []byte) error {
	type wire ResponsesRequest
	decoded := (*wire)(r)
	if err := json.Unmarshal(data, decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"model", "input", "instructions", "previous_response_id", "store", "stream", "stream_options", "max_output_tokens", "temperature", "top_p", "top_logprobs", "text", "tools", "tool_choice", "parallel_tool_calls", "metadata", "background", "conversation", "prompt", "max_tool_calls", "reasoning", "include", "truncation", "user", "service_tier", "context_management", "prompt_cache_key", "prompt_cache_retention", "safety_identifier"} {
		delete(fields, key)
	}
	r.ExtraFields = fields
	return nil
}

type responsesFieldSpan struct {
	start, end int
	value      string
}

type responsesNativeEdit struct {
	span  responsesFieldSpan
	value string
}

// MarshalNativeBody keeps unknown fields and their original JSON representation
// when a pipeline request only needs a downstream model or response ID change.
func (r *ResponsesRequest) MarshalNativeBody(model string) ([]byte, error) {
	if len(r.nativeBody) == 0 || r.nativeModel.end == 0 ||
		(r.PreviousResponseID != r.nativePreviousID.value && r.nativePreviousID.end == 0) {
		copy := *r
		copy.Model = model
		return json.Marshal(copy)
	}
	var edits [2]responsesNativeEdit
	n := 0
	if model != r.nativeModel.value {
		edits[n] = responsesNativeEdit{r.nativeModel, model}
		n++
	}
	if r.PreviousResponseID != r.nativePreviousID.value {
		edits[n] = responsesNativeEdit{r.nativePreviousID, r.PreviousResponseID}
		n++
	}
	if n == 0 {
		return r.nativeBody, nil
	}
	if n == 2 && edits[0].span.start > edits[1].span.start {
		edits[0], edits[1] = edits[1], edits[0]
	}
	body := make([]byte, 0, len(r.nativeBody)+len(model)+len(r.PreviousResponseID))
	last := 0
	for _, edit := range edits[:n] {
		replacement, err := json.Marshal(edit.value)
		if err != nil {
			return nil, err
		}
		body = append(body, r.nativeBody[last:edit.span.start]...)
		body = append(body, replacement...)
		last = edit.span.end
	}
	return append(body, r.nativeBody[last:]...), nil
}

func (r ResponsesRequest) MarshalJSON() ([]byte, error) {
	type alias ResponsesRequest
	known, err := json.Marshal(alias(r))
	if err != nil {
		return nil, err
	}
	if len(r.ExtraFields) == 0 {
		return known, nil
	}
	var knownFields map[string]json.RawMessage
	if err := json.Unmarshal(known, &knownFields); err != nil {
		return nil, err
	}
	for k, v := range r.ExtraFields {
		if _, exists := knownFields[k]; !exists {
			knownFields[k] = v
		}
	}
	return json.Marshal(knownFields)
}

func (r ResponsesRequest) Validate() error {
	if r.Model == "" {
		return fmt.Errorf("model is required")
	}
	if (len(r.Input) == 0 || string(r.Input) == "null") && r.PreviousResponseID == "" {
		return fmt.Errorf("input is required")
	}
	return nil
}

type ResponsesUsage struct {
	PromptIncludesMediaTokens bool                         `json:"-"`
	InputTokens               int64                        `json:"input_tokens,omitempty"`
	OutputTokens              int64                        `json:"output_tokens,omitempty"`
	TotalTokens               int64                        `json:"total_tokens,omitempty"`
	InputTokensDetails        *ResponsesInputTokenDetails  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails       *ResponsesOutputTokenDetails `json:"output_tokens_details,omitempty"`
}

type ResponsesInputTokenDetails struct {
	CachedTokens         int64 `json:"cached_tokens,omitempty"`
	CachedCreationTokens int64 `json:"cached_creation_tokens,omitempty"`
	TextTokens           int64 `json:"text_tokens,omitempty"`
	AudioTokens          int64 `json:"audio_tokens,omitempty"`
	ImageTokens          int64 `json:"image_tokens,omitempty"`
	VideoTokens          int64 `json:"video_tokens,omitempty"`
}

func (d *ResponsesInputTokenDetails) IncludesMediaTokens() bool {
	return d != nil && (d.ImageTokens > 0 || d.VideoTokens > 0 || d.AudioTokens > 0)
}

type ResponsesOutputTokenDetails struct {
	TextTokens      int64 `json:"text_tokens,omitempty"`
	AudioTokens     int64 `json:"audio_tokens,omitempty"`
	ImageTokens     int64 `json:"image_tokens,omitempty"`
	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`
}

type ResponsesResponse struct {
	ID                 string                `json:"id"`
	Object             string                `json:"object"`
	CreatedAt          int64                 `json:"created_at"`
	Status             string                `json:"status"`
	IncompleteDetails  json.RawMessage       `json:"incomplete_details,omitempty"`
	Instructions       json.RawMessage       `json:"instructions,omitempty"`
	MaxOutputTokens    int                   `json:"max_output_tokens,omitempty"`
	Model              string                `json:"model"`
	Output             []ResponsesOutputItem `json:"output,omitempty"`
	OutputText         string                `json:"output_text,omitempty"`
	ParallelToolCalls  *bool                 `json:"parallel_tool_calls,omitempty"`
	PreviousResponseID string                `json:"previous_response_id,omitempty"`
	Reasoning          json.RawMessage       `json:"reasoning,omitempty"`
	Store              *bool                 `json:"store,omitempty"`
	Temperature        *float64              `json:"temperature,omitempty"`
	ToolChoice         json.RawMessage       `json:"tool_choice,omitempty"`
	Tools              json.RawMessage       `json:"tools,omitempty"`
	TopP               *float64              `json:"top_p,omitempty"`
	Truncation         json.RawMessage       `json:"truncation,omitempty"`
	User               string                `json:"user,omitempty"`
	Metadata           json.RawMessage       `json:"metadata,omitempty"`
	Usage              *ResponsesUsage       `json:"usage,omitempty"`
	Error              any                   `json:"error,omitempty"`
}

type ResponsesOutputItem struct {
	ID        string                 `json:"id,omitempty"`
	Type      string                 `json:"type"`
	Status    string                 `json:"status,omitempty"`
	Role      string                 `json:"role,omitempty"`
	Content   []ResponsesContentPart `json:"content,omitempty"`
	Summary   []ResponsesSummaryPart `json:"summary,omitempty"`
	CallID    string                 `json:"call_id,omitempty"`
	Name      string                 `json:"name,omitempty"`
	Arguments string                 `json:"arguments,omitempty"`
	Extra     map[string]any         `json:"-"`
}

func (i ResponsesOutputItem) MarshalJSON() ([]byte, error) {
	type alias ResponsesOutputItem
	known, err := json.Marshal(alias(i))
	if err != nil {
		return nil, err
	}
	if len(i.Extra) == 0 {
		return known, nil
	}
	var fields map[string]any
	if err := json.Unmarshal(known, &fields); err != nil {
		return nil, err
	}
	for k, v := range i.Extra {
		if _, exists := fields[k]; !exists {
			fields[k] = v
		}
	}
	return json.Marshal(fields)
}

// ResponsesContentPart is one block of a message. Logprobs, when set, is the
// Responses output_text.logprobs array: the chat completions
// logprobs.content entries, passed through unchanged.
type ResponsesContentPart struct {
	Type        string          `json:"type"`
	Text        string          `json:"text,omitempty"`
	Refusal     string          `json:"refusal,omitempty"`
	Annotations []any           `json:"annotations,omitempty"`
	Logprobs    json.RawMessage `json:"logprobs,omitempty"`
}

type ResponsesSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ResponsesStreamEvent struct {
	Type         string               `json:"type,omitempty"`
	Response     *ResponsesResponse   `json:"response,omitempty"`
	Delta        string               `json:"delta,omitempty"`
	Item         *ResponsesOutputItem `json:"item,omitempty"`
	OutputIndex  *int                 `json:"output_index,omitempty"`
	ContentIndex *int                 `json:"content_index,omitempty"`
	SummaryIndex *int                 `json:"summary_index,omitempty"`
	ItemID       string               `json:"item_id,omitempty"`
	Part         json.RawMessage      `json:"part,omitempty"`
}
