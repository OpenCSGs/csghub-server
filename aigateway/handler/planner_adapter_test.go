package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	commonType "opencsg.com/csghub-server/common/types"
)

func TestToTypesModelTarget_Nil(t *testing.T) {
	assert.Nil(t, toTypesModelTarget(nil))
}

func TestToTypesModelTarget_FullConversion(t *testing.T) {
	model := &types.Model{BaseModel: types.BaseModel{ID: "model-1"}}
	upstream := commonType.UpstreamConfig{URL: "http://upstream", Provider: "test"}
	attempts := []commonType.UpstreamConfig{{URL: "http://fallback"}}

	r := &resolvedModelTarget{
		Model:          model,
		Upstream:       upstream,
		Target:         "http://upstream/v1/messages",
		Host:           "upstream",
		ModelName:      "model-1",
		AttemptTargets: attempts,
	}

	mt := toTypesModelTarget(r)
	require.NotNil(t, mt)
	assert.Equal(t, model, mt.Model)
	assert.Equal(t, upstream, mt.Upstream)
	assert.Equal(t, "http://upstream/v1/messages", mt.Target)
	assert.Equal(t, "upstream", mt.Host)
	assert.Equal(t, "model-1", mt.ModelName)
	assert.Equal(t, attempts, mt.AttemptTargets)
}

func TestModelTargetError_ImplementsCodedError(t *testing.T) {
	// Verify that modelTargetError implements plan.CodedError via ModelErrorCode().
	// This is checked at compile time by the errors.As call in categorizePlanError.
	err := newInvalidRequestModelTargetError("model_not_found", "model not found", modelTargetErrorOptions{})
	assert.Equal(t, "model_not_found", err.ModelErrorCode())

	err2 := newServerModelTargetError("model_unavailable", "unavailable", modelTargetErrorOptions{})
	assert.Equal(t, "model_unavailable", err2.ModelErrorCode())
}

func TestContentSafetyAdapter_Check(t *testing.T) {
	ctx := context.Background()
	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "guard-model"},
		ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
	}
	request := func(task string) plan.ContentSafetyCheckRequest {
		return plan.ContentSafetyCheckRequest{
			Task:       task,
			Model:      model,
			PromptText: "prompt text",
			TenantID:   "tenant",
			Streaming:  true,
			Provider:   "openai",
		}
	}

	t.Run("prompt-bearing protocols run the policy check", func(t *testing.T) {
		// Whether the check actually runs is decided by the model
		// configuration inside the policy; the adapter itself no longer
		// filters protocols. Retrieval tasks are included: enabling
		// need_sensitive_check on an embedding or rerank model must take
		// effect without code changes.
		for _, task := range []string{"chat", "responses", "messages", "systemone", "decisions", "embedding", "rerank"} {
			t.Run(task, func(t *testing.T) {
				policy := mockcomp.NewMockSensitivePolicy(t)
				policy.EXPECT().
					CheckResponsesSensitive(mock.Anything, model, "prompt text", "tenant", true, "openai").
					Return(true, &rpc.CheckResult{IsSensitive: true, Reason: "blocked"}, nil).Once()

				adapter := &contentSafetyAdapter{policy: policy}
				sensitive, reason, err := adapter.Check(ctx, request(task))
				assert.NoError(t, err)
				assert.True(t, sensitive)
				assert.Equal(t, "blocked", reason)
			})
		}
	})

	t.Run("model disabled in the policy passes through", func(t *testing.T) {
		for _, task := range []string{"chat", "embedding", "rerank"} {
			t.Run(task, func(t *testing.T) {
				policy := mockcomp.NewMockSensitivePolicy(t)
				policy.EXPECT().
					CheckResponsesSensitive(mock.Anything, model, "prompt text", "tenant", true, "openai").
					Return(false, nil, nil).Once()

				adapter := &contentSafetyAdapter{policy: policy}
				sensitive, reason, err := adapter.Check(ctx, request(task))
				assert.NoError(t, err)
				assert.False(t, sensitive)
				assert.Empty(t, reason)
			})
		}
	})

	t.Run("speech is checked in its handler, not by the planner", func(t *testing.T) {
		// No expectations: any policy call fails the test.
		policy := mockcomp.NewMockSensitivePolicy(t)
		adapter := &contentSafetyAdapter{policy: policy}

		sensitive, reason, err := adapter.Check(ctx, request("speech"))
		assert.NoError(t, err)
		assert.False(t, sensitive)
		assert.Empty(t, reason)
	})
}
