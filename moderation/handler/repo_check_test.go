package handler

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/moderation/component"
)

func TestRepoRevisionRequest(t *testing.T) {
	tester := newRepoTester(t).WithHandleFunc(func(h *RepoHandler) gin.HandlerFunc { return h.FullCheck })
	req := types.RepoModerationRequest{Mode: "incremental", Branch: "main", CommitSHA: strings.Repeat("a", 40)}
	tester.mocks.rc.EXPECT().RepoFullCheck(mock.Anything, component.RepoFullCheckRequest(req)).Return(&types.RepoFullCheckResult{WorkflowID: "w"}, nil).Once()
	tester.WithBody(t, req)
	tester.Execute()
	tester.ResponseEq(t, 200, "OK", &types.RepoFullCheckResult{WorkflowID: "w"})
	for _, sha := range []string{"", "HEAD", strings.Repeat("0", 40)} {
		req.CommitSHA = sha
		require.False(t, validRepoCheck(req))
	}
}
