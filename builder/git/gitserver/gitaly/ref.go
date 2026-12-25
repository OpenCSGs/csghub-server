package gitaly

import (
	"context"
	"fmt"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
)

// UpdateRef atomically updates one repository reference in Gitaly and preserves stream errors for cancellation classification.
func (c *Client) UpdateRef(ctx context.Context, req gitserver.UpdateRefReq) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	relativePath, err := c.resolveRelativePath(ctx, req.RelativePath, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	repo := &gitalypb.Repository{RelativePath: relativePath, StorageName: c.config.GitalyServer.Storage}
	if req.ModelSnapshot != nil {
		return c.publishModelSnapshot(ctx, repo, req.ModelSnapshot)
	}
	return c.writeRefUpdates(ctx, repo, []*gitalypb.UpdateReferencesRequest_Update{{
		Reference:   []byte(req.Ref),
		OldObjectId: []byte(req.OldObjectId),
		NewObjectId: []byte(req.NewObjectId),
	}})
}

func (c *Client) writeRefUpdates(ctx context.Context, repo *gitalypb.Repository, updates []*gitalypb.UpdateReferencesRequest_Update) error {
	client, err := c.refClient.UpdateReferences(ctx)
	if err != nil {
		return err
	}
	err = client.Send(&gitalypb.UpdateReferencesRequest{Repository: repo, Updates: updates})
	if err != nil {
		return fmt.Errorf("UpdateReferences send: %w", err)
	}
	_, err = client.CloseAndRecv()
	if err != nil {
		return fmt.Errorf("UpdateReferences recv: %w", err)
	}

	return nil
}
