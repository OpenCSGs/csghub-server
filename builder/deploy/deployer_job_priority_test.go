package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/deploy/imagerunner"
	"opencsg.com/csghub-server/common/errorx"
)

// The deployer wraps runner errors, so the client-error marker has to survive
// the wrap: the component decides whether to revert a reservation by it.
func TestDeployer_UpdateWorkflowPriorityKeepsClientError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"workflow is no longer pending"}`))
	}))
	defer server.Close()

	runner, err := imagerunner.NewRemoteRunner(server.URL, common.DeployConfig{})
	require.NoError(t, err)
	d := &deployer{imageRunner: runner}

	err = d.UpdateWorkflowPriority(context.Background(), "", "user-ns", "df-1", 50)

	require.ErrorIs(t, err, errorx.ErrInvalidJobPriority)
}
