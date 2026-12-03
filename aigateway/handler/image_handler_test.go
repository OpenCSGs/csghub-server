package handler

import (
	"net/http"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestImagePipelineHandler_ExecuteSensitiveGate verifies that the image
// prompt check honors the model-level sensitive-check enrollment. The test
// model has no provider or runtime framework, so execution stops right after
// the check with an unsupported-model response; the moderation mock has no
// expectations, so any moderation call fails the test.
func TestImagePipelineHandler_ExecuteSensitiveGate(t *testing.T) {
	newMeta := func() *types.RequestMetadata {
		return &types.RequestMetadata{
			Model:    "img-model",
			Task:     "text-to-image",
			TenantID: "testuuid",
			ParsedBody: &imageParsedBody{GenerateReq: &types.ImageGenerationRequest{
				ImageGenerateParams: openai.ImageGenerateParams{Prompt: "a cat"},
			}},
		}
	}
	newPlan := func(model *types.Model) *types.RequestPlan {
		return &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:    model,
			Upstream: commontypes.UpstreamConfig{Provider: "test-provider"},
		}}
	}

	t.Run("model with sensitive check disabled skips moderation", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &imagePipelineHandler{handler: tester.handler}

		model := &types.Model{BaseModel: types.BaseModel{ID: "img-model"}}

		err := pipeline.Execute(c, newMeta(), newPlan(model))
		assert.NoError(t, err)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		tester.mocks.moderationComp.AssertNotCalled(t, "CheckImagePrompts", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("enrolled model runs the prompt moderation", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &imagePipelineHandler{handler: tester.handler}
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().ListBySensitiveCheckTargets(mock.Anything, []string{"img-model", "test-provider"}, "img-model").Return(nil, nil).Once()
		tester.mocks.moderationComp.EXPECT().CheckImagePrompts(mock.Anything, "a cat", "testuuid").Return(&rpc.CheckResult{IsSensitive: false}, nil).Once()

		model := &types.Model{
			BaseModel:         types.BaseModel{ID: "img-model"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		}

		err := pipeline.Execute(c, newMeta(), newPlan(model))
		assert.NoError(t, err)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("sensitive prompt is rejected before the upstream call", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &imagePipelineHandler{handler: tester.handler}
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().ListBySensitiveCheckTargets(mock.Anything, []string{"img-model", "test-provider"}, "img-model").Return(nil, nil).Once()
		tester.mocks.moderationComp.EXPECT().CheckImagePrompts(mock.Anything, "a cat", "testuuid").Return(&rpc.CheckResult{IsSensitive: true, Reason: "blocked"}, nil).Once()

		model := &types.Model{
			BaseModel:         types.BaseModel{ID: "img-model"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		}

		err := pipeline.Execute(c, newMeta(), newPlan(model))
		assert.NoError(t, err)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), types.ErrCodeContentPolicyViolation)
	})
}
