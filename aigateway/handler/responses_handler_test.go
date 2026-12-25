package handler

import (
	"testing"

	"github.com/stretchr/testify/require"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestResponsesAutoRouteContextWiresReasoningInputCapability(t *testing.T) {
	body := &responsesParsedBody{Req: &types.ResponsesRequest{Model: "auto"}}
	input := body.AutoRouteContext()
	require.NotNil(t, input.UpstreamRejectsReasoningInput)

	hosted := types.Model{BaseModel: types.BaseModel{ID: "agentic"}, InternalModelInfo: types.InternalModelInfo{
		SvcName:          "s-opencsg-agentic-27b-72c9",
		RuntimeFramework: "vllm",
		ImageID:          "opencsghq/vllm:v0.31.0",
	}}
	require.True(t, input.UpstreamRejectsReasoningInput(hosted, commontypes.UpstreamConfig{URL: "http://101.71.72.246:31080"}))

	// A conversation bound to a hosted vLLM whose URL already names the
	// Responses endpoint must fail in planning instead of receiving the
	// engine's 400, so the explicit URL must not hide the engine identity.
	require.True(t, input.UpstreamRejectsReasoningInput(hosted, commontypes.UpstreamConfig{
		Source: commontypes.UpstreamSourceCSGHubDeploy,
		URL:    "http://101.71.72.246:31080/v1/responses",
	}))

	external := types.Model{BaseModel: types.BaseModel{ID: "qwen3.8-flash"}}
	require.False(t, input.UpstreamRejectsReasoningInput(external, commontypes.UpstreamConfig{
		URL:                "https://example.com/compatible-mode/v1",
		SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatResponses: ""},
	}))
}

func TestResponsesAutoRouteContextKeepsExternalUpstreamOfMixedModel(t *testing.T) {
	// One llm_config can hold a hosted deploy together with admin-added external
	// upstreams. The model-level deploy snapshot describes only the hosted one,
	// so the external upstream must not inherit the hosted vLLM identity.
	body := &responsesParsedBody{Req: &types.ResponsesRequest{Model: "auto"}}
	rejects := body.AutoRouteContext().UpstreamRejectsReasoningInput
	require.NotNil(t, rejects)

	model := types.Model{BaseModel: types.BaseModel{ID: "agentic"}, InternalModelInfo: types.InternalModelInfo{
		SvcName:          "s-opencsg-agentic-27b-72c9",
		RuntimeFramework: "vllm",
		ImageID:          "opencsghq/vllm:v0.31.0",
	}}
	hosted := commontypes.UpstreamConfig{
		ID:     1,
		Source: commontypes.UpstreamSourceCSGHubDeploy,
		URL:    "http://101.71.72.246:31080",
		Metadata: &commontypes.UpstreamMetadata{InternalModelInfo: &commontypes.InternalModelInfo{
			SvcName:          "s-opencsg-agentic-27b-72c9",
			RuntimeFramework: "vllm",
			ImageID:          "opencsghq/vllm:v0.31.0",
		}},
	}
	external := commontypes.UpstreamConfig{
		ID:                 2,
		Source:             commontypes.UpstreamSourceExternal,
		URL:                "https://dashscope.example.com/compatible-mode/v1",
		SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatResponses: ""},
	}
	require.True(t, rejects(model, hosted))
	require.False(t, rejects(model, external))
}

func TestResponsesAutoRouteContextTreatsLegacyExternalSourceRowAsHosted(t *testing.T) {
	// Rows synced before the upstream source column existed default to
	// "external"; the per-upstream deploy snapshot still identifies them as
	// hosted and carries their own runtime and image.
	body := &responsesParsedBody{Req: &types.ResponsesRequest{Model: "auto"}}
	rejects := body.AutoRouteContext().UpstreamRejectsReasoningInput
	require.NotNil(t, rejects)

	model := types.Model{BaseModel: types.BaseModel{ID: "agentic"}}
	legacy := commontypes.UpstreamConfig{
		ID:     3,
		Source: commontypes.UpstreamSourceExternal,
		URL:    "http://101.71.72.246:31080",
		Metadata: &commontypes.UpstreamMetadata{InternalModelInfo: &commontypes.InternalModelInfo{
			SvcName:          "s-opencsg-agentic-27b-72c9",
			RuntimeFramework: "vllm",
			ImageID:          "opencsghq/vllm:v0.31.0",
		}},
	}
	require.True(t, rejects(model, legacy))
}

func TestResponsesExecutionTargetKeepsPerUpstreamIdentity(t *testing.T) {
	// A candidate that survived filtering must be forwarded with the same
	// per-upstream identity. Execution used to read the model-level snapshot, so
	// an external upstream of a mixed llm_config resolved as the hosted vLLM and
	// missed its own declared Responses endpoint.
	model := types.Model{BaseModel: types.BaseModel{ID: "agentic"}, InternalModelInfo: types.InternalModelInfo{
		SvcName:          "s-opencsg-agentic-27b-72c9",
		RuntimeFramework: "vllm",
		ImageID:          "opencsghq/vllm:v0.31.0",
	}}
	const declared = "https://dashscope.example.com/custom/v1/responses"
	external := commontypes.UpstreamConfig{
		ID:                 2,
		Source:             commontypes.UpstreamSourceExternal,
		URL:                "https://dashscope.example.com/compatible-mode/v1",
		SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatResponses: declared},
	}
	decision, err := responsespkg.ResolveRouting(responsesExecutionTarget(&resolvedModelTarget{
		Model:    &model,
		Upstream: external,
		Target:   external.URL,
	}))
	require.NoError(t, err)
	require.Equal(t, responsespkg.ResponsesModeNative, decision.Mode)
	require.Equal(t, declared, decision.BackendURL)

	hosted := commontypes.UpstreamConfig{
		ID:     1,
		Source: commontypes.UpstreamSourceCSGHubDeploy,
		URL:    "http://101.71.72.246:31080",
	}
	decision, err = responsespkg.ResolveRouting(responsesExecutionTarget(&resolvedModelTarget{
		Model:    &model,
		Upstream: hosted,
		Target:   hosted.URL,
	}))
	require.NoError(t, err)
	require.Equal(t, responsespkg.ResponsesModeNative, decision.Mode)
	require.Equal(t, "http://101.71.72.246:31080/v1/responses", decision.BackendURL)

	// An external upstream that declares no protocol keeps the legacy hosted
	// resolution: existing configurations reach the standard Responses path.
	undeclared := commontypes.UpstreamConfig{
		ID:     3,
		Source: commontypes.UpstreamSourceExternal,
		URL:    "https://provider.example",
	}
	decision, err = responsespkg.ResolveRouting(responsesExecutionTarget(&resolvedModelTarget{
		Model:    &model,
		Upstream: undeclared,
		Target:   undeclared.URL,
	}))
	require.NoError(t, err)
	require.Equal(t, responsespkg.ResponsesModeNative, decision.Mode)
	require.Equal(t, "https://provider.example/v1/responses", decision.BackendURL)
}

func TestResponsesAutoRouteContextWithoutRequest(t *testing.T) {
	for _, body := range []*responsesParsedBody{nil, {}} {
		require.Nil(t, body.AutoRouteContext().UpstreamRejectsReasoningInput)
	}
}
