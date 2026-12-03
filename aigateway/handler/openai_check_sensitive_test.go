package handler

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	comp "opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/database"
)

func Test_extractNamespaceTarget(t *testing.T) {
	testCases := []struct {
		name     string
		path     string
		expected string
	}{
		{
			name:     "normal path",
			path:     "Qwen/Qwen3Guard",
			expected: "qwen",
		},
		{
			name:     "multiple slash path",
			path:     "Qwen///Qwen3Guard",
			expected: "qwen",
		},
		{
			name:     "leading and multiple slash path",
			path:     "///Qwen////Qwen3Guard",
			expected: "qwen",
		},
		{
			name:     "single slash path",
			path:     "/",
			expected: "",
		},
		{
			name:     "special symbols namespace",
			path:     "ns-_.+@123/model-1",
			expected: "ns-_.+@123",
		},
		{
			name:     "no slash path",
			path:     "OnlyNamespace",
			expected: "onlynamespace",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := comp.ExtractNamespaceTarget(testCase.path)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func Test_buildNamespaceTargets(t *testing.T) {
	t.Run("deduplicate namespaces from model id", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("///Qwen////model", "")
		assert.Equal(t, []string{"qwen"}, targets)
	})

	t.Run("support one slash and special symbols", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("ns-_.+@123/model", "")
		assert.Equal(t, []string{"ns-_.+@123"}, targets)
	})

	t.Run("provider added as namespace target", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("Qwen/model", "huggingface")
		assert.Equal(t, []string{"qwen", "huggingface"}, targets)
	})

	t.Run("provider only no modelID namespace", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("onlymodel", "openai")
		assert.Equal(t, []string{"onlymodel", "openai"}, targets)
	})

	t.Run("provider deduplicated with modelID namespace", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("openai/gpt-4", "openai")
		assert.Equal(t, []string{"openai"}, targets)
	})

	t.Run("empty modelID and empty provider", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("", "")
		assert.Empty(t, targets)
	})

	t.Run("provider with whitespace", func(t *testing.T) {
		targets := comp.BuildNamespaceTargets("Qwen/model", "  OpenAI  ")
		assert.Equal(t, []string{"qwen", "openai"}, targets)
	})
}

func TestOpenAIHandler_sensitiveModeration(t *testing.T) {
	ctx := context.Background()

	t.Run("model not enrolled returns nil without querying the whitelist", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil

		mod := tester.handler.sensitiveModeration(ctx, &types.Model{}, "")
		assert.Nil(t, mod)
		tester.mocks.whitelistRule.AssertNotCalled(t, "ListBySensitiveCheckTargets", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("whitelisted model returns nil", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		model := &types.Model{
			BaseModel:         types.BaseModel{ID: "Qwen/Qwen3Guard"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		}
		tester.mocks.whitelistRule.EXPECT().ListBySensitiveCheckTargets(ctx, []string{"qwen"}, "Qwen/Qwen3Guard").Return(
			[]database.RepositoryFileCheckRule{{RuleType: database.RuleTypeNamespace, Pattern: "qwen"}}, nil,
		).Once()

		mod := tester.handler.sensitiveModeration(ctx, model, "")
		assert.Nil(t, mod)
	})

	t.Run("enrolled model returns the moderation component", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		model := &types.Model{
			BaseModel:         types.BaseModel{ID: "Qwen/Qwen3Guard"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		}
		tester.mocks.whitelistRule.EXPECT().ListBySensitiveCheckTargets(ctx, []string{"qwen", "openai"}, "Qwen/Qwen3Guard").Return(
			[]database.RepositoryFileCheckRule{}, nil,
		).Once()

		mod := tester.handler.sensitiveModeration(ctx, model, "openai")
		assert.Equal(t, tester.mocks.moderationComp, mod)
	})

	t.Run("whitelist lookup error skips the check", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		model := &types.Model{
			BaseModel:         types.BaseModel{ID: "Qwen/Qwen3Guard"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
		}
		tester.mocks.whitelistRule.EXPECT().ListBySensitiveCheckTargets(mock.Anything, mock.Anything, mock.Anything).Return(nil, errors.New("db down")).Once()

		mod := tester.handler.sensitiveModeration(ctx, model, "")
		assert.Nil(t, mod)
	})
}
