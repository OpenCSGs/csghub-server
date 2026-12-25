package handler

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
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

func TestContentSafetyAdapter_RecordPromptEventSkipsNonAuthoritativeVerdicts(t *testing.T) {
	req := plan.ContentSafetyCheckRequest{
		Model:        &types.Model{BaseModel: types.BaseModel{ID: "guard-model"}},
		SecurityEval: true,
		RequestID:    "sec-job-1-1",
	}
	adapter := func(writer securityevents.Writer) *contentSafetyAdapter {
		return &contentSafetyAdapter{handler: &OpenAIHandlerImpl{securityEvents: writer}}
	}

	for _, tc := range []struct {
		name   string
		result *rpc.CheckResult
	}{
		{name: "pending", result: &rpc.CheckResult{Pending: true}},
		{name: "skipped", result: &rpc.CheckResult{Skipped: true}},
	} {
		t.Run(tc.name+" verdict is not recorded as allow", func(t *testing.T) {
			writer := &recordingSecurityEvents{}
			adapter(writer).recordPromptEvent(context.Background(), req, tc.result)
			assert.Empty(t, writer.events)
		})
	}

	t.Run("authoritative clean verdict is recorded as allow", func(t *testing.T) {
		writer := &recordingSecurityEvents{}
		adapter(writer).recordPromptEvent(context.Background(), req, &rpc.CheckResult{})
		require.Len(t, writer.events, 1)
		assert.Equal(t, securityevents.VerdictAllow, writer.events[0].Verdict)
		assert.Equal(t, "sec-job-1-1", writer.events[0].RequestID)
	})

	t.Run("ordinary traffic still records only a block", func(t *testing.T) {
		writer := &recordingSecurityEvents{}
		ordinary := req
		ordinary.SecurityEval = false
		adapter(writer).recordPromptEvent(context.Background(), ordinary, &rpc.CheckResult{})
		assert.Empty(t, writer.events)
	})
}

type recordingSecurityEvents struct {
	events []securityevents.Event
}

func (w *recordingSecurityEvents) Record(_ context.Context, event securityevents.Event, _ bool) {
	w.events = append(w.events, event)
}

func (w *recordingSecurityEvents) Close() {}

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
					CheckResponsesSensitive(mock.Anything, types.SensitiveCheckRequest{Model: model, PromptText: "prompt text", UserUUID: "tenant", Stream: true, Provider: "openai"}).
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
					CheckResponsesSensitive(mock.Anything, types.SensitiveCheckRequest{Model: model, PromptText: "prompt text", UserUUID: "tenant", Stream: true, Provider: "openai"}).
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

func TestContentSafetyAdapter_CheckDetailedClassification(t *testing.T) {
	ctx := context.Background()
	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "guard-model"},
		ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
	}
	baseReq := plan.ContentSafetyCheckRequest{
		Task:       "messages",
		Model:      model,
		PromptText: "prompt text",
		TenantID:   "tenant",
		Streaming:  false,
		Provider:   "prov-a",
	}

	t.Run("nil policy returns not_required", func(t *testing.T) {
		adapter := &contentSafetyAdapter{}
		verdict, reason, err := adapter.CheckDetailed(ctx, baseReq)
		assert.NoError(t, err)
		assert.Equal(t, types.InputSafetyVerdictNotRequired, verdict)
		assert.Empty(t, reason)
	})

	t.Run("speech task returns not_required without calling policy", func(t *testing.T) {
		policy := mockcomp.NewMockSensitivePolicy(t)
		adapter := &contentSafetyAdapter{policy: policy}
		req := baseReq
		req.Task = "speech"
		verdict, reason, err := adapter.CheckDetailed(ctx, req)
		assert.NoError(t, err)
		assert.Equal(t, types.InputSafetyVerdictNotRequired, verdict)
		assert.Empty(t, reason)
	})

	cases := []struct {
		name        string
		shouldCheck bool
		result      *rpc.CheckResult
		policyErr   error
		wantVerdict types.InputSafetyVerdict
		wantReason  string
	}{
		{
			name:        "policy explicitly exempts returns not_required",
			shouldCheck: false,
			result:      nil,
			wantVerdict: types.InputSafetyVerdictNotRequired,
		},
		{
			name:        "required check with explicit clean result returns allow",
			shouldCheck: true,
			result:      &rpc.CheckResult{IsSensitive: false},
			wantVerdict: types.InputSafetyVerdictAllow,
		},
		{
			name:        "required check with sensitive result returns block",
			shouldCheck: true,
			result:      &rpc.CheckResult{IsSensitive: true, Reason: "blocked"},
			wantVerdict: types.InputSafetyVerdictBlock,
			wantReason:  "blocked",
		},
		{
			name:        "required check with pending result returns pending",
			shouldCheck: true,
			result:      &rpc.CheckResult{Pending: true},
			wantVerdict: types.InputSafetyVerdictPending,
		},
		{
			name:        "required check with nil result returns unavailable",
			shouldCheck: true,
			result:      nil,
			wantVerdict: types.InputSafetyVerdictUnavailable,
		},
		{
			name:        "required check with skipped result returns unavailable",
			shouldCheck: true,
			result:      &rpc.CheckResult{IsSensitive: false, Skipped: true},
			wantVerdict: types.InputSafetyVerdictUnavailable,
		},
		{
			name:        "policy error returns unavailable",
			shouldCheck: false,
			result:      nil,
			policyErr:   errors.New("moderation rpc error"),
			wantVerdict: types.InputSafetyVerdictUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := mockcomp.NewMockSensitivePolicy(t)
			policy.EXPECT().
				CheckResponsesSensitive(mock.Anything, mock.Anything).
				Return(tc.shouldCheck, tc.result, tc.policyErr).Once()

			adapter := &contentSafetyAdapter{policy: policy}
			verdict, reason, err := adapter.CheckDetailed(ctx, baseReq)
			if tc.policyErr != nil {
				assert.ErrorIs(t, err, tc.policyErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.wantVerdict, verdict)
			assert.Equal(t, tc.wantReason, reason)
		})
	}
}
