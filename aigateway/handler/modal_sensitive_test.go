package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestOpenAIHandler_checkModalPromptSensitive(t *testing.T) {
	ctx := context.Background()
	enrolled := &types.Model{
		BaseModel:         types.BaseModel{ID: "media-model"},
		ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
	}

	t.Run("model not enrolled skips the check", func(t *testing.T) {
		tester, c, w := setupTest(t)

		handled := tester.handler.checkModalPromptSensitive(modalPromptCheckInput{
			Ctx: ctx, Response: c, Model: &types.Model{},
			Prompt: "hello", AccountID: "acct", ErrorLabel: "failed to check media prompts: ",
		})
		assert.False(t, handled)
		assert.Equal(t, http.StatusOK, w.Code)
		tester.mocks.moderationComp.AssertNotCalled(t, "CheckImagePrompts", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("moderation failure writes 500 and stops", func(t *testing.T) {
		tester, c, w := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().
			ListBySensitiveCheckTargets(mock.Anything, []string{"media-model", "test-provider"}, "media-model").
			Return([]database.RepositoryFileCheckRule{}, nil).Once()
		tester.mocks.moderationComp.EXPECT().
			CheckImagePrompts(mock.Anything, "hello", "acct").
			Return(nil, errors.New("boom")).Once()

		handled := tester.handler.checkModalPromptSensitive(modalPromptCheckInput{
			Ctx: ctx, Response: c, Model: enrolled, Provider: "test-provider",
			Prompt: "hello", AccountID: "acct", ErrorLabel: "failed to check media prompts: ",
		})
		assert.True(t, handled)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "failed to check media prompts: boom")
	})

	t.Run("sensitive prompt writes 400 and stops", func(t *testing.T) {
		tester, c, w := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().
			ListBySensitiveCheckTargets(mock.Anything, []string{"media-model", "test-provider"}, "media-model").
			Return([]database.RepositoryFileCheckRule{}, nil).Once()
		tester.mocks.moderationComp.EXPECT().
			CheckImagePrompts(mock.Anything, "hello", "acct").
			Return(&rpc.CheckResult{IsSensitive: true, Reason: "blocked"}, nil).Once()

		handled := tester.handler.checkModalPromptSensitive(modalPromptCheckInput{
			Ctx: ctx, Response: c, Model: enrolled, Provider: "test-provider",
			Prompt: "hello", AccountID: "acct", ErrorLabel: "failed to check media prompts: ",
		})
		assert.True(t, handled)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), types.ErrCodeContentPolicyViolation)
	})

	t.Run("clean prompt lets the request continue", func(t *testing.T) {
		tester, c, w := setupTest(t)
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().
			ListBySensitiveCheckTargets(mock.Anything, []string{"media-model", "test-provider"}, "media-model").
			Return([]database.RepositoryFileCheckRule{}, nil).Once()
		tester.mocks.moderationComp.EXPECT().
			CheckImagePrompts(mock.Anything, "hello", "acct").
			Return(&rpc.CheckResult{IsSensitive: false}, nil).Once()

		handled := tester.handler.checkModalPromptSensitive(modalPromptCheckInput{
			Ctx: ctx, Response: c, Model: enrolled, Provider: "test-provider",
			Prompt: "hello", AccountID: "acct", ErrorLabel: "failed to check media prompts: ",
		})
		assert.False(t, handled)
		assert.Equal(t, http.StatusOK, w.Code)
	})
}
