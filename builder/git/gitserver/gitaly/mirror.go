package gitaly

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const mirrorStagingRefPrefix = "refs/staging"

func (c *Client) CreateMirrorRepo(ctx context.Context, req gitserver.CreateMirrorRepoReq) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resolvedAddresses, err := c.sourcePolicy.ResolveURLAddresses(ctx, req.CloneUrl)
	if err != nil {
		return 0, err
	}
	// FindRemoteRepository cannot pin DNS. The pinned clone below performs
	// remote validation as well, without an unprotected preliminary request.
	var authorHeader string

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return 0, err
	}
	gitalyReq := &gitalypb.CreateRepositoryFromURLRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		Url:    req.CloneUrl,
		Mirror: true,
	}

	if req.Username != "" && req.AccessToken != "" {
		authorHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", req.Username, req.AccessToken)))
	}

	if req.MirrorToken != "" {
		gitalyReq.HttpAuthorizationHeader = fmt.Sprintf("X-OPENCSG-Sync-Token%s", req.MirrorToken)
	} else if authorHeader != "" {
		gitalyReq.HttpAuthorizationHeader = authorHeader
	} else {
		gitalyReq.HttpAuthorizationHeader = ""
	}

	err = retryMirrorAddresses(ctx, resolvedAddresses, func(address string) error {
		gitalyReq.ResolvedAddress = address
		_, callErr := c.repoClient.CreateRepositoryFromURL(ctx, gitalyReq)
		return callErr
	})
	if err != nil {
		return 0, errorx.ErrGitCreateMirrorFailed(err, errorx.Ctx())
	}
	return 0, nil
}

func (c *Client) CreateMirrorForExistsRepo(ctx context.Context, req gitserver.CreateMirrorRepoReq) error {
	var authorHeader string
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resolvedAddresses, err := c.sourcePolicy.ResolveURLAddresses(ctx, req.CloneUrl)
	if err != nil {
		return err
	}

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	fetchRemoteReq := &gitalypb.FetchRemoteRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		Force:   true,
		NoPrune: true,
		RemoteParams: &gitalypb.Remote{
			Url: req.CloneUrl,
		},
	}

	if req.Username != "" && req.AccessToken != "" {
		authorHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", req.Username, req.AccessToken)))
	}

	if authorHeader != "" {
		fetchRemoteReq.RemoteParams.HttpAuthorizationHeader = authorHeader
	}

	err = c.fetchMirrorRemote(ctx, fetchRemoteReq, resolvedAddresses)
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}
	return nil
}

// MirrorSync fetches remote refs into staging before publishing them to the local repository.
func (c *Client) MirrorSync(ctx context.Context, req gitserver.MirrorSyncReq) error {
	ctx, cancel := context.WithTimeout(ctx, c.gitFetchTimeout)
	defer cancel()
	resolvedAddresses, err := c.sourcePolicy.ResolveURLAddresses(ctx, req.CloneUrl)
	if err != nil {
		return err
	}

	relativePath, err := c.resolveRelativePath(ctx, req.RelativePath, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	gitalyRepo := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}
	fetchRemoteReq := &gitalypb.FetchRemoteRequest{
		Repository: gitalyRepo,
		Force:      true,
		NoPrune:    false,
		RemoteParams: &gitalypb.Remote{
			Url: req.CloneUrl,
			MirrorRefmaps: []string{
				"+refs/*:" + mirrorStagingRefPrefix + "/*",
			},
		},
		CheckTagsChanged: true,
	}

	if req.MirrorToken != "" {
		fetchRemoteReq.RemoteParams.HttpAuthorizationHeader = fmt.Sprintf("X-OPENCSG-Sync-Token%s", req.MirrorToken)
	} else if req.Username != "" && req.AccessToken != "" {
		fetchRemoteReq.RemoteParams.HttpAuthorizationHeader = "Basic " + base64.StdEncoding.EncodeToString(
			[]byte(fmt.Sprintf("%s:%s", req.Username, req.AccessToken)),
		)
	} else {
		fetchRemoteReq.RemoteParams.HttpAuthorizationHeader = ""
	}

	if quarantineModels && req.RepoType == types.ModelRepo {
		return c.syncQuarantinedModelMirror(ctx, fetchRemoteReq, resolvedAddresses, req)
	}
	err = c.fetchMirrorRemote(ctx, fetchRemoteReq, resolvedAddresses)
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}
	refs, err := c.listMirrorRefs(ctx, gitalyRepo, mirrorStagingRefPrefix+"/", false)
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}
	return c.publishStagedMirrorRefs(ctx, gitalyRepo, refs)
}

func (c *Client) listMirrorRefs(ctx context.Context, repo *gitalypb.Repository, prefix string, peelTags bool) ([]*gitalypb.ListRefsResponse_Reference, error) {
	refsClient, err := c.refClient.ListRefs(ctx, &gitalypb.ListRefsRequest{
		Repository: repo,
		Patterns:   [][]byte{[]byte(prefix)},
		PeelTags:   peelTags,
	})
	if err != nil {
		return nil, err
	}
	var refs []*gitalypb.ListRefsResponse_Reference
	for {
		resp, err := refsClient.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if resp == nil {
			break
		}
		refs = append(refs, resp.References...)
	}
	return refs, nil
}

func (c *Client) publishStagedMirrorRefs(ctx context.Context, repo *gitalypb.Repository, refs []*gitalypb.ListRefsResponse_Reference) error {
	updateRefClient, err := c.refClient.UpdateReferences(ctx)
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}

	updates := []*gitalypb.UpdateReferencesRequest_Update{}

	for _, r := range refs {
		localRef := strings.Replace(string(r.Name), mirrorStagingRefPrefix, "refs", 1)
		updates = append(updates, &gitalypb.UpdateReferencesRequest_Update{
			Reference:   []byte(localRef),
			NewObjectId: []byte(r.Target),
		})
	}
	err = updateRefClient.Send(&gitalypb.UpdateReferencesRequest{
		Repository: repo,
		Updates:    updates,
	})
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}
	_, err = updateRefClient.CloseAndRecv()
	if err != nil {
		return errorx.ErrGitMirrorSyncFailed(err, errorx.Ctx())
	}

	return nil
}
