package gitaly

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
)

func (c *Client) GetFilePatches(ctx context.Context, req gitserver.GetFilePatchesReq) (map[string]gitserver.FilePatch, error) {
	patches := make(map[string]gitserver.FilePatch)
	if len(req.Paths) == 0 {
		return patches, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	paths := make([][]byte, 0, len(req.Paths))
	for _, path := range req.Paths {
		paths = append(paths, []byte(":(literal)"+path))
	}
	stream, err := c.diffClient.CommitDiff(ctx, &gitalypb.CommitDiffRequest{
		Repository:   &gitalypb.Repository{StorageName: c.config.GitalyServer.Storage, RelativePath: relativePath},
		LeftCommitId: req.LeftCommitID, RightCommitId: req.RightCommitID, Paths: paths,
		EnforceLimits: true, CollectAllPaths: true,
		MaxFiles: 100, MaxLines: 20000, MaxBytes: 2 << 20, MaxPatchBytes: 128 << 10,
	})
	if err != nil {
		return nil, fmt.Errorf("get file patches: %w", err)
	}
	var path string
	var patch gitserver.FilePatch
	var data bytes.Buffer
	for {
		chunk, err := stream.Recv()
		if err == io.EOF && path == "" {
			return patches, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read file patches: %w", err)
		}
		if path == "" {
			path = string(chunk.GetToPath())
			if path == "" {
				path = string(chunk.GetFromPath())
			}
			patch = gitserver.FilePatch{
				Binary:    chunk.GetBinary(),
				Truncated: chunk.GetTooLarge() || chunk.GetOverflowMarker() || chunk.GetCollapsed(),
			}
		}
		data.Write(chunk.GetRawPatchData())
		if chunk.GetEndOfPatch() {
			patch.Text = data.String()
			patches[path] = patch
			data.Reset()
			path = ""
		}
	}
}
