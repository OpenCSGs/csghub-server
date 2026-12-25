//go:build !saas

package gitaly

import (
	"context"
	"errors"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/modelmirror"
)

const quarantineModels = false

func (c *Client) syncQuarantinedModelMirror(context.Context, *gitalypb.FetchRemoteRequest, []string, gitserver.MirrorSyncReq) error {
	return nil
}

func (c *Client) publishModelSnapshot(context.Context, *gitalypb.Repository, *modelmirror.Snapshot) error {
	return errors.New("model mirror admission requires SaaS")
}

func (c *Client) WalkModelREADMEs(context.Context, gitserver.GetRepoInfoByPathReq, modelmirror.AdmitCommit) error {
	return errors.New("model upload checks require SaaS")
}
