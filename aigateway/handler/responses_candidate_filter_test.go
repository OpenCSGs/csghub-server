package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func candidateFilterTestModel(id string) types.Model {
	return types.Model{BaseModel: types.BaseModel{ID: id}}
}

func chatAdapterTestUpstream(modelName string, metadata *commontypes.UpstreamMetadata) commontypes.UpstreamConfig {
	return commontypes.UpstreamConfig{
		URL:       "https://chat.example/v1/chat/completions",
		ModelName: modelName,
		Metadata:  metadata,
	}
}

// requireResponsesAdapterRejection asserts the filter kept the adapter verdict
// typed so the plan-error path can record gateway_error evidence.
func requireResponsesAdapterRejection(t *testing.T, err error, stage string) {
	t.Helper()
	var rejection *responsesAdapterRejection
	require.ErrorAs(t, err, &rejection)
	require.Equal(t, stage, rejection.Stage)
}

// A request whose input the Chat adapter cannot convert must be rejected
// request-wide: every Chat candidate sees the same verdict, while a native
// target can still carry the request.
func TestResponsesCandidateFilterRejectsUnconvertibleInputRequestWide(t *testing.T) {
	body := &responsesParsedBody{Req: &types.ResponsesRequest{
		Model: "auto",
		Input: json.RawMessage(`[{"type":"web_search_call"}]`),
	}}
	filter := body.UpstreamCandidateFilter()
	ctx := context.Background()

	for _, modelID := range []string{"model-a", "model-b"} {
		err := filter(ctx, candidateFilterTestModel(modelID), chatAdapterTestUpstream("backend-"+modelID, nil))
		require.EqualError(t, err, "unsupported_feature:input.web_search_call")
		requireResponsesAdapterRejection(t, err, "conversion")
	}

	require.NoError(t, filter(ctx, candidateFilterTestModel("model-c"), commontypes.UpstreamConfig{
		URL:       "https://native.example/v1/responses",
		ModelName: "native",
	}))
}

// The request-wide conversion verdict is cached, but the reasoning adapter
// configuration comes from each target's metadata and must still be checked
// per candidate.
func TestResponsesCandidateFilterKeepsReasoningChecksTargetSpecific(t *testing.T) {
	body := &responsesParsedBody{Req: &types.ResponsesRequest{
		Model:     "auto",
		Input:     json.RawMessage(`"hi"`),
		Reasoning: json.RawMessage(`{"effort":"high"}`),
	}}
	filter := body.UpstreamCandidateFilter()
	ctx := context.Background()
	disabled := &commontypes.UpstreamMetadata{ResponsesChatAdapter: &commontypes.ResponsesChatAdapter{
		ReasoningRequest: &commontypes.ReasoningRequestConfig{Enabled: false},
	}}
	enabled := &commontypes.UpstreamMetadata{ResponsesChatAdapter: &commontypes.ResponsesChatAdapter{
		ReasoningRequest: &commontypes.ReasoningRequestConfig{Enabled: true, EffortField: "reasoning_effort"},
	}}

	err := filter(ctx, candidateFilterTestModel("model-a"), chatAdapterTestUpstream("backend-a", disabled))
	require.EqualError(t, err, "unsupported_feature:reasoning")
	requireResponsesAdapterRejection(t, err, "conversion")
	require.NoError(t,
		filter(ctx, candidateFilterTestModel("model-b"), chatAdapterTestUpstream("backend-b", enabled)))
}

// Request-level adapter flags stay request-wide rejections for every Chat
// candidate.
func TestResponsesCandidateFilterRejectsRequestLevelUnsupportedFeatures(t *testing.T) {
	store := true
	body := &responsesParsedBody{Req: &types.ResponsesRequest{
		Model: "auto",
		Input: json.RawMessage(`"hi"`),
		Store: &store,
	}}
	filter := body.UpstreamCandidateFilter()
	ctx := context.Background()

	for _, modelID := range []string{"model-a", "model-b"} {
		err := filter(ctx, candidateFilterTestModel(modelID), chatAdapterTestUpstream("backend-"+modelID, nil))
		require.EqualError(t, err, "unsupported_feature:store")
		requireResponsesAdapterRejection(t, err, "validation")
	}
}

func TestResponsesCandidateFilterIsolatesDeveloperInstructionConversion(t *testing.T) {
	body := &responsesParsedBody{Req: &types.ResponsesRequest{
		Model: "auto",
		Input: json.RawMessage(`[
			{"role":"developer","content":[{"type":"input_image","image_url":"https://example.test/a.png"}]},
			{"role":"user","content":"describe the image"}
		]`),
	}}
	const qwenError = "unsupported_feature:input.developer.content.input_image"
	for _, tt := range []struct {
		name   string
		models []string
		want   []string
	}{
		{"Qwen first", []string{"Qwen3.5-plus", "gpt-5", "qwen3.8-flash", "other-openai"}, []string{qwenError, "", qwenError, ""}},
		{"standard first", []string{"gpt-5", "qwen3.6-plus", "other-openai", "qwen3.8-flash"}, []string{"", qwenError, "", qwenError}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filter := body.UpstreamCandidateFilter()
			for i, name := range tt.models {
				err := filter(context.Background(), candidateFilterTestModel("public-alias"), chatAdapterTestUpstream(name, nil))
				if tt.want[i] == "" {
					require.NoError(t, err, name)
				} else {
					require.EqualError(t, err, tt.want[i], name)
				}
			}
		})
	}
}
