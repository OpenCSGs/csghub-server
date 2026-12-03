package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestSensitivePolicyImpl_CheckResponsesSensitive(t *testing.T) {
	ctx := context.Background()

	modelWithCheck := &types.Model{
		BaseModel: types.BaseModel{ID: "Qwen/Qwen3Guard"},
		ExternalModelInfo: types.ExternalModelInfo{
			NeedSensitiveCheck: true,
		},
	}

	t.Run("nil model returns false", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, nil, "prompt text", "uuid", false, "")
		assert.NoError(t, err)
		assert.False(t, needCheck)
		assert.Nil(t, result)
	})

	t.Run("NeedSensitiveCheck is false returns false", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, &types.Model{}, "prompt text", "uuid", false, "")
		assert.NoError(t, err)
		assert.False(t, needCheck)
		assert.Nil(t, result)
	})

	t.Run("moderation is nil returns false", func(t *testing.T) {
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(nil, mockWhitelist).(*sensitivePolicyImpl)

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, modelWithCheck, "prompt text", "uuid", false, "")
		assert.NoError(t, err)
		assert.False(t, needCheck)
		assert.Nil(t, result)
	})

	t.Run("whitelist hit skips moderation", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(ctx, []string{"qwen"}, "Qwen/Qwen3Guard").Return(
			[]database.RepositoryFileCheckRule{{RuleType: database.RuleTypeNamespace, Pattern: "qwen"}}, nil,
		).Once()

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, modelWithCheck, "prompt text", "uuid", false, "")
		assert.NoError(t, err)
		assert.False(t, needCheck)
		assert.Nil(t, result)
	})

	t.Run("moderation returns sensitive content", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		expectedResult := &rpc.CheckResult{IsSensitive: true, Reason: "toxic"}
		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(mock.Anything, mock.Anything, mock.Anything).Return([]database.RepositoryFileCheckRule{}, nil).Once()
		mockModeration.EXPECT().CheckText(ctx, types.TextModerationRequest{
			Content: "prompt text",
			Key:     "uuid:Qwen/Qwen3Guard",
			Phase:   types.TextModerationPhasePrompt,
			Mode:    types.TextModerationModeNonStream,
		}).Return(expectedResult, nil).Once()

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, modelWithCheck, "prompt text", "uuid", false, "")
		assert.NoError(t, err)
		assert.True(t, needCheck)
		assert.Equal(t, expectedResult, result)
	})

	t.Run("moderation returns clean content", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		expectedResult := &rpc.CheckResult{IsSensitive: false}
		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(mock.Anything, mock.Anything, mock.Anything).Return([]database.RepositoryFileCheckRule{}, nil).Once()
		mockModeration.EXPECT().CheckText(ctx, types.TextModerationRequest{
			Content: "safe prompt",
			Key:     "uuid:Qwen/Qwen3Guard",
			Phase:   types.TextModerationPhasePrompt,
			Mode:    types.TextModerationModeStream,
		}).Return(expectedResult, nil).Once()

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, modelWithCheck, "safe prompt", "uuid", true, "")
		assert.NoError(t, err)
		assert.True(t, needCheck)
		assert.Equal(t, expectedResult, result)
	})

	t.Run("moderation error returned", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(mock.Anything, mock.Anything, mock.Anything).Return([]database.RepositoryFileCheckRule{}, nil).Once()
		mockModeration.EXPECT().CheckText(ctx, types.TextModerationRequest{
			Content: "prompt text",
			Key:     "uuid:Qwen/Qwen3Guard",
			Phase:   types.TextModerationPhasePrompt,
			Mode:    types.TextModerationModeNonStream,
		}).Return(nil, errors.New("mod api error")).Once()

		needCheck, result, err := policy.CheckResponsesSensitive(ctx, modelWithCheck, "prompt text", "uuid", false, "")
		assert.ErrorContains(t, err, "failed to call moderation error:mod api error")
		assert.False(t, needCheck)
		assert.Nil(t, result)
	})
}

func TestSensitivePolicyImpl_ShouldCheckSensitive(t *testing.T) {
	ctx := context.Background()

	modelWithCheck := &types.Model{
		BaseModel: types.BaseModel{ID: "Qwen/Qwen3Guard"},
		ExternalModelInfo: types.ExternalModelInfo{
			NeedSensitiveCheck: true,
		},
	}

	t.Run("nil model returns false", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, nil, "")
		assert.NoError(t, err)
		assert.False(t, shouldCheck)
	})

	t.Run("NeedSensitiveCheck is false returns false", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		// No whitelist query is expected: a disabled model must not reach
		// the whitelist store or the moderation service.
		shouldCheck, err := policy.ShouldCheckSensitive(ctx, &types.Model{}, "")
		assert.NoError(t, err)
		assert.False(t, shouldCheck)
	})

	t.Run("moderation is nil returns false", func(t *testing.T) {
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(nil, mockWhitelist).(*sensitivePolicyImpl)

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, modelWithCheck, "")
		assert.NoError(t, err)
		assert.False(t, shouldCheck)
	})

	t.Run("whitelist hit returns false", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(ctx, []string{"qwen"}, "Qwen/Qwen3Guard").Return(
			[]database.RepositoryFileCheckRule{{RuleType: database.RuleTypeNamespace, Pattern: "qwen"}}, nil,
		).Once()

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, modelWithCheck, "")
		assert.NoError(t, err)
		assert.False(t, shouldCheck)
	})

	t.Run("enrolled model without whitelist rule returns true", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(ctx, []string{"qwen", "huggingface"}, "Qwen/Qwen3Guard").Return(
			[]database.RepositoryFileCheckRule{}, nil,
		).Once()

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, modelWithCheck, "huggingface")
		assert.NoError(t, err)
		assert.True(t, shouldCheck)
	})

	t.Run("whitelist query error is returned", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		mockWhitelist := mockdatabase.NewMockRepositoryFileCheckRuleStore(t)
		policy := NewSensitivePolicy(mockModeration, mockWhitelist).(*sensitivePolicyImpl)

		mockWhitelist.EXPECT().ListBySensitiveCheckTargets(mock.Anything, mock.Anything, mock.Anything).Return(nil, errors.New("db down")).Once()

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, modelWithCheck, "")
		assert.ErrorContains(t, err, "failed to query white list rules: db down")
		assert.False(t, shouldCheck)
	})
	t.Run("nil whitelist store skips the whitelist query", func(t *testing.T) {
		mockModeration := mockcomp.NewMockModeration(t)
		policy := NewSensitivePolicy(mockModeration, nil).(*sensitivePolicyImpl)

		shouldCheck, err := policy.ShouldCheckSensitive(ctx, modelWithCheck, "")
		assert.NoError(t, err)
		assert.True(t, shouldCheck)
	})
}
