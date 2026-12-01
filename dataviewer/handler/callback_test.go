package handler

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/dataviewer"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

type recordingViewerCallback struct{ requests chan types.UpdateViewerReq }

func (c recordingViewerCallback) TriggerDataviewUpdateWorkflow(_ context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error) {
	c.requests <- req
	return &types.WorkFlowInfo{WorkFlowID: "viewer"}, nil
}

func TestPublishedViewerCallbackHTTP(t *testing.T) {
	cfg := &config.Config{APIToken: "test-token"}
	callback := recordingViewerCallback{requests: make(chan types.UpdateViewerReq, 1)}
	h := CallbackHandler{callbackComp: callback}
	router := gin.New()
	router.POST("/api/v1/datasets/:namespace/:name/callback", middleware.NeedAPIKey(cfg), h.Callback)
	server := httptest.NewServer(router)
	defer server.Close()
	address := server.Listener.Addr().(*net.TCPAddr)
	cfg.DataViewer.Host = "http://" + address.IP.String()
	cfg.DataViewer.Port = address.Port
	req := types.UpdateViewerReq{Namespace: "ns", Name: "repo", RepoID: 7, RepoType: types.DatasetRepo, Branch: "release/files", PublicationSHA: strings.Repeat("a", 40)}
	_, err := dataviewer.NewDataviewerClient(cfg).TriggerWorkflow(context.Background(), req)
	require.Error(t, err)
	client := dataviewer.NewDataviewerClient(cfg, rpc.AuthWithApiKey(cfg.APIToken))
	for _, width := range []int{40, 64} {
		req.PublicationSHA = strings.Repeat("a", width)
		result, err := client.TriggerWorkflow(context.Background(), req)
		require.NoError(t, err)
		require.Equal(t, "viewer", result.WorkFlowID)
		require.Equal(t, req, <-callback.requests)
	}
}
