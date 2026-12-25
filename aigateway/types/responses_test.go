package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesRequestPreservesUnknownFields(t *testing.T) {
	var req ResponsesRequest
	err := json.Unmarshal([]byte(`{
		"model":"public-model",
		"input":"hello",
		"stream":true,
		"future_field":{"enabled":true}
	}`), &req)
	require.NoError(t, err)
	require.Equal(t, "public-model", req.Model)
	require.True(t, req.Stream)
	require.NotEmpty(t, req.ExtraFields)

	data, err := json.Marshal(req)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, map[string]any{"enabled": true}, out["future_field"])
}

func TestResponsesRequestCoversOpenAICompatibleFields(t *testing.T) {
	var req ResponsesRequest
	err := json.Unmarshal([]byte(`{
		"model":"public-model",
		"input":"hello",
		"instructions":{"type":"developer","content":"be concise"},
		"stream_options":{"include_usage":true},
		"truncation":"auto",
		"user":"user-1",
		"service_tier":"auto",
		"top_logprobs":2,
		"context_management":{"type":"auto"},
		"prompt_cache_key":"cache-key",
		"prompt_cache_retention":"24h",
		"safety_identifier":"safe-user",
		"metadata":{"k":"v"},
		"include":["reasoning.summary"]
	}`), &req)
	require.NoError(t, err)
	require.Equal(t, "user-1", req.User)
	require.Equal(t, "auto", req.ServiceTier)
	require.Equal(t, "cache-key", req.PromptCacheKey)
	require.NotEmpty(t, req.Instructions)
	require.NotEmpty(t, req.StreamOptions)
	require.NotEmpty(t, req.Metadata)
	require.NotEmpty(t, req.Include)
	require.Empty(t, req.ExtraFields)

	data, err := json.Marshal(req)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, "auto", out["service_tier"])
	require.Equal(t, map[string]any{"k": "v"}, out["metadata"])
}

func TestResponsesRequestValidate(t *testing.T) {
	require.Error(t, (ResponsesRequest{}).Validate())
	require.Error(t, (ResponsesRequest{Model: "m"}).Validate())
	require.Error(t, (ResponsesRequest{Model: "m", Input: json.RawMessage(`null`)}).Validate())
	require.NoError(t, (ResponsesRequest{Model: "m", Input: json.RawMessage(`"hi"`)}).Validate())
	require.NoError(t, (ResponsesRequest{Model: "m", PreviousResponseID: "resp_agw_v1.k1.x"}).Validate())
}

func TestResponsesRequestMarshalKnownFieldsWinOverExtraFields(t *testing.T) {
	req := ResponsesRequest{
		Model: "typed-model",
		Input: json.RawMessage(`"hi"`),
		ExtraFields: map[string]json.RawMessage{
			"model":        json.RawMessage(`"extra-model"`),
			"future_field": json.RawMessage(`{"enabled":true}`),
		},
	}

	data, err := json.Marshal(req)
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, "typed-model", out["model"])
	require.Equal(t, map[string]any{"enabled": true}, out["future_field"])
}

func TestResponsesOutputItemMarshalPreservesExtraFields(t *testing.T) {
	item := ResponsesOutputItem{
		ID:   "item_1",
		Type: "message",
		Extra: map[string]any{
			"provider_trace_id": "trace-1",
			"type":              "overridden",
		},
	}

	data, err := json.Marshal(item)
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, "message", out["type"])
	require.Equal(t, "trace-1", out["provider_trace_id"])
}

func TestResponsesContentPartOmitsEmptyRefusal(t *testing.T) {
	part := ResponsesContentPart{
		Type: "output_text",
		Text: "hello",
	}

	data, err := json.Marshal(part)
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	require.Equal(t, "output_text", out["type"])
	require.Equal(t, "hello", out["text"])
	require.NotContains(t, out, "refusal")
}

func TestResponsesNativeBodyRetainsUnknownBytesAndRewritesOnlyRoutingFields(t *testing.T) {
	data := []byte(`{"previous_response_id":"public", "\u006dodel":"m", "input":[{"role":"user","content":"hi"}], "unknown": { "value": 9007199254740993 }}`)
	req := ResponsesRequest{RetainNativeBody: true}
	require.NoError(t, json.Unmarshal(data, &req))
	require.Equal(t, "m", req.Model)
	require.JSONEq(t, `[{"role":"user","content":"hi"}]`, string(req.Input))
	require.Equal(t, "hi\n", req.PromptText())
	req.PreviousResponseID = "upstream"
	got, err := req.MarshalNativeBody("private")
	require.NoError(t, err)
	require.Equal(t, `{"previous_response_id":"upstream", "\u006dodel":"private", "input":[{"role":"user","content":"hi"}], "unknown": { "value": 9007199254740993 }}`, string(got))
	require.Contains(t, string(req.RawBody), `"previous_response_id":"public"`)
}

func TestResponsesLegacyDuplicatePreservesLastModel(t *testing.T) {
	req := ResponsesRequest{RetainNativeBody: true}
	require.NoError(t, json.Unmarshal([]byte(`{"model":"first","MODEL":"second","model":"last","input":"ok"}`), &req))
	require.Equal(t, "last", req.Model)
	body, err := req.MarshalNativeBody("target")
	require.NoError(t, err)
	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &got))
	require.Equal(t, `"target"`, string(got["model"]))
}

func TestPlainResponsesTextDeltaRejectsFieldsThatNeedFurtherProcessing(t *testing.T) {
	prefix := `{"type":"response.output_text.delta","delta":"escaped \n text"`
	delta, ok := PlainResponsesTextDelta([]byte(prefix + `,"item_id":"msg_1","output_index":0,"content_index":0}`))
	require.True(t, ok)
	require.Equal(t, "escaped \n text", delta)
	for _, suffix := range []string{`,"usage":{}}`, `,"response_id":"resp_raw"}`, `,"delta":"duplicate"}`, `,"output_index":1.5}`, `,"content_index":"x"}`, `,"response":{}}`, ` }{}`} {
		_, ok := PlainResponsesTextDelta([]byte(prefix + suffix))
		require.False(t, ok, suffix)
	}
}
