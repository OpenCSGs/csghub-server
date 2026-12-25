package gitaly

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	LFSPrefix             = "version https://git-lfs.github.com/spec/v1"
	NonLFSFileSizeLimit   = 10485760
	GitAttributesFileName = ".gitattributes"
	lfsMaxPointerSize     = 400
)

// commitFilesGlID returns the Gitaly hook actor. A real user ID lets the
// pre-receive hook authorize protected-branch writes. Zero marks an internal operation.
func commitFilesGlID(userID int64) string {
	if userID > 0 {
		return "user-" + strconv.FormatInt(userID, 10)
	}
	return "user-" + commitsession.InternalHookUserID
}

func (c *Client) GetRepoFileRaw(ctx context.Context, req gitserver.GetRepoInfoByPathReq) (string, error) {
	var data []byte
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return "", err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	if req.GitAlternateObjectDirectoriesRelative != nil {
		repository.GitAlternateObjectDirectories = req.GitAlternateObjectDirectoriesRelative
	}
	if req.GitObjectDirectoryRelative != "" {
		repository.GitObjectDirectory = req.GitObjectDirectoryRelative
	}

	req.Path = strings.TrimPrefix(req.Path, "/")

	if req.Ref == "" {
		req.Ref = "main"
	}

	treeEntriesReq := &gitalypb.TreeEntryRequest{
		Repository: repository,
		Revision:   []byte(req.Ref),
		Path:       []byte(req.Path),
		MaxSize:    req.MaxFileSize,
	}
	treeEntriesStream, err := c.commitClient.TreeEntry(ctx, treeEntriesReq)
	if err != nil {
		errCtx := errorx.Ctx().
			Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
			Set("branch", req.Ref).Set("path", req.Path)
		if status.Code(err) == codes.NotFound || status.Code(err) == codes.InvalidArgument {
			err = errorx.GitFileNotFound(err, errCtx)
		} else {
			err = errorx.ErrGitGetTreeEntryFailed(err, errCtx)
		}
		return "", err
	}

	for {
		treeEntriesResp, err := treeEntriesStream.Recv()
		if err != nil {
			grpcStatus, ok := status.FromError(err)
			if ok {
				if grpcStatus.Code() == codes.FailedPrecondition && strings.Contains(grpcStatus.Message(), "bigger than the maximum allowed size") {
					return "", errorx.ErrFileTooLarge
				}
				if grpcStatus.Code() == codes.NotFound {
					errCtx := errorx.Ctx().
						Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
						Set("branch", req.Ref).Set("path", req.Path)
					return "", errorx.GitFileNotFound(err, errCtx)
				}
			}
			if err == io.EOF {
				break
			}
			err = errorx.ErrGitGetTreeEntryFailed(err, errorx.Ctx().
				Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
				Set("branch", req.Ref).Set("path", req.Path))
			return "", err
		}
		if treeEntriesResp != nil {
			data = append(data, treeEntriesResp.Data...)
		}
	}

	return string(data), nil
}

func (c *Client) GetRepoFileReader(ctx context.Context, req gitserver.GetRepoInfoByPathReq) (io.ReadCloser, int64, error) {
	var size int64
	sizeChan := make(chan int64, 1)
	pr, pw := io.Pipe()
	// if we add cancel function here, it will break the download stream
	// ctx, cancel := context.WithTimeout(ctx, c.config.Git.OperationTimeout * time.Second)
	// defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, size, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	treeEntriesReq := &gitalypb.TreeEntryRequest{
		Repository: repository,
		Revision:   []byte(req.Ref),
		Path:       []byte(req.Path),
		Limit:      req.Limit,
	}

	treeEntriesStream, err := c.commitClient.TreeEntry(ctx, treeEntriesReq)
	if err != nil {
		return nil, 0, errorx.ErrGitGetTreeEntryFailed(err, errorx.Ctx().
			Set("ref", req.Ref).Set("path", req.Path))
	}

	go func() {
		defer pw.Close()
		defer close(sizeChan)

		for {
			treeEntriesResp, err := treeEntriesStream.Recv()
			if err != nil {
				if err == io.EOF {
					break
				}
				pw.CloseWithError(fmt.Errorf("failed to receive data: %v", err))
				return
			}

			if treeEntriesResp.Size != 0 {
				sizeChan <- treeEntriesResp.Size
			}

			if len(treeEntriesResp.Data) > 0 {
				if _, err := pw.Write(treeEntriesResp.Data); err != nil {
					pw.CloseWithError(fmt.Errorf("failed to write data to pipe: %v", err))
					return
				}
			}
		}
	}()
	size, ok := <-sizeChan
	if !ok {
		size = 0
	}

	return pr, size, nil
}

// GetRepoFileContents returns the file basic info and content of a file in a repository.
//
// If the file is larger than the maximum allowed size, it will return the
// file basic info, but not content, and an ErrFileTooLarge error.
func (c *Client) GetRepoFileContents(ctx context.Context, req gitserver.GetRepoInfoByPathReq) (*types.File, error) {
	req.File = true
	files, err := c.GetRepoFileTree(ctx, req)
	if err != nil {
		return nil, err
	}
	file := files[0]
	content, err := c.GetRepoFileRaw(ctx, req)
	if err != nil {
		if errors.Is(err, errorx.ErrFileTooLarge) {
			// return file basic info, but not content
			return file, err
		}
		return nil, err
	}
	file.Content = base64.StdEncoding.EncodeToString([]byte(content))

	return file, nil
}

func chunkBytes(data []byte, chunkSize int) [][]byte {
	var chunks [][]byte
	for i := 0; i < len(data); i += chunkSize {
		end := i + chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, data[i:end])
	}
	return chunks
}

func (c *Client) CreateRepoFile(req *types.CreateFileReq) (err error) {
	var startRepo *gitalypb.Repository
	ctx := context.Background()
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	if req.NewBranch == "" {
		req.NewBranch = req.Branch
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	userCommitFilesClient, err := c.operationClient.UserCommitFiles(ctx)
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
		GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
	}

	if len(req.StartNamespace) > 0 && len(req.StartName) > 0 {
		startRepoType := fmt.Sprintf("%ss", string(req.StartRepoType))
		relativePath, err := c.BuildRelativePath(ctx, req.StartRepoType, req.StartNamespace, req.StartName)
		if err != nil {
			return err
		}
		startRepo = &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(startRepoType, req.StartNamespace, req.StartName),
		}
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       commitFilesGlID(req.UserId),
			Name:       []byte(req.Username),
			GlUsername: req.Username,
			Email:      []byte(req.Email),
		},
		BranchName:        []byte(req.NewBranch),
		ExpectedOldOid:    req.ExpectedOldOID,
		CommitMessage:     []byte(req.Message),
		CommitAuthorName:  []byte(req.Username),
		CommitAuthorEmail: []byte(req.Email),
		Timestamp:         timestamppb.New(time.Now()),
	}

	// It seems that we don't need to set start_repository, but keeps it for now
	if startRepo != nil {
		header.StartRepository = startRepo
	}

	if req.Branch != "" {
		header.StartBranchName = []byte(req.Branch)
	}
	if req.StartSha != "" {
		header.StartSha = req.StartSha
		header.StartBranchName = []byte(req.StartBranch)
	}

	bodys := []*gitalypb.UserCommitFilesRequest{}
	for _, chunk := range chunkBytes([]byte(req.Content), 3<<20) {
		bodys = append(bodys, &gitalypb.UserCommitFilesRequest{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: chunk,
					},
				},
			},
		})
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_CREATE,
							Base64Content: true,
							FilePath:      []byte(req.FilePath),
						},
					},
				},
			},
		},
	}
	actions = append(actions, bodys...)
	for _, action := range actions {
		err = userCommitFilesClient.Send(action)
		if err != nil {
			return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
		}
	}
	resp, err := userCommitFilesClient.CloseAndRecv()
	if rejection := fileCommitRejection(resp, err); rejection != nil {
		return rejection
	}
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}

	return err
}

func (c *Client) UpdateRepoFile(req *types.UpdateFileReq) (err error) {
	ctx := context.Background()
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	if req.NewBranch == "" {
		req.NewBranch = req.Branch
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	userCommitFilesClient, err := c.operationClient.UserCommitFiles(ctx)
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
		GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
	}
	header := &gitalypb.UserCommitFilesActionHeader{
		Action:        gitalypb.UserCommitFilesActionHeader_UPDATE,
		Base64Content: true,
		FilePath:      []byte(req.FilePath),
	}

	if req.OriginPath != "" && req.OriginPath != req.FilePath {
		header.Action = gitalypb.UserCommitFilesActionHeader_MOVE
		header.PreviousPath = []byte(req.OriginPath)
	}

	startRepo := repository

	if len(req.StartNamespace) > 0 && len(req.StartName) > 0 {
		startRepoType := fmt.Sprintf("%ss", string(req.StartRepoType))
		relativePath, err := c.BuildRelativePath(ctx, req.StartRepoType, req.StartNamespace, req.StartName)
		if err != nil {
			return err
		}
		startRepo = &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(startRepoType, req.StartNamespace, req.StartName),
		}
	}

	fileReqHeader := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       commitFilesGlID(req.UserId),
			Name:       []byte(req.Username),
			GlUsername: req.Username,
			Email:      []byte(req.Email),
		},
		BranchName:        []byte(req.Branch),
		ExpectedOldOid:    req.ExpectedOldOID,
		CommitMessage:     []byte(req.Message),
		CommitAuthorName:  []byte(req.Username),
		CommitAuthorEmail: []byte(req.Email),
		// StartBranchName:   []byte(req.NewBranch),
		// StartRepository:   repository,
		Timestamp:       timestamppb.New(time.Now()),
		StartRepository: startRepo,
	}

	if req.Branch != "" {
		fileReqHeader.StartBranchName = []byte(req.Branch)
	}

	if req.StartSha != "" {
		fileReqHeader.StartSha = req.StartSha
		fileReqHeader.StartBranchName = []byte(req.StartBranch)
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: fileReqHeader,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: header,
					},
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: []byte(req.Content),
					},
				},
			},
		},
	}
	err = userCommitFilesClient.Send(actions[0])
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	err = userCommitFilesClient.Send(actions[1])
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	err = userCommitFilesClient.Send(actions[2])
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	resp, err := userCommitFilesClient.CloseAndRecv()
	if rejection := fileCommitRejection(resp, err); rejection != nil {
		return rejection
	}
	if err != nil {
		if req.ExpectedOldOID != "" && status.Code(err) == codes.FailedPrecondition {
			return fmt.Errorf("%w: %v", gitserver.ErrBranchUpdateConflict, err)
		}
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}

	return nil
}

func (c *Client) DeleteRepoFile(req *types.DeleteFileReq) (err error) {
	ctx := context.Background()
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	conn, err := grpc.NewClient(
		c.config.GitalyServer.Address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	userCommitFilesClient, err := c.operationClient.UserCommitFiles(ctx)
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
		GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
	}
	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: &gitalypb.UserCommitFilesRequestHeader{
					Repository: repository,
					User: &gitalypb.User{
						GlId:       commitFilesGlID(req.UserId),
						Name:       []byte(req.Name),
						GlUsername: req.Username,
						Email:      []byte(req.Email),
					},
					BranchName:        []byte(req.Branch),
					CommitMessage:     []byte(req.Message),
					CommitAuthorName:  []byte(req.Username),
					CommitAuthorEmail: []byte(req.Email),
					StartBranchName:   []byte(req.Branch),
					StartRepository:   repository,
					Timestamp:         timestamppb.New(time.Now()),
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_DELETE,
							Base64Content: true,
							FilePath:      []byte(req.FilePath),
						},
					},
				},
			},
		},
	}
	err = userCommitFilesClient.Send(actions[0])
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	err = userCommitFilesClient.Send(actions[1])
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	resp, err := userCommitFilesClient.CloseAndRecv()
	if rejection := fileCommitRejection(resp, err); rejection != nil {
		return rejection
	}
	if err != nil {
		return errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}

	return nil
}

func (c *Client) getBlobInfo(ctx context.Context, repo *gitalypb.Repository, paths []*gitalypb.GetBlobsRequest_RevisionPath) ([]*types.File, error) {

	var files []*types.File
	listBlobsReq := &gitalypb.GetBlobsRequest{
		Repository:    repo,
		RevisionPaths: paths,
		Limit:         0,
	}

	listBlobsStream, err := c.blobClient.GetBlobs(ctx, listBlobsReq)
	if err != nil {
		return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
	}
	oidFiles := map[string][]*types.File{}
	for {
		listBlobResp, err := listBlobsStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if listBlobResp != nil {
			var (
				fileType        string
				fileSize        int64
				isLfs           bool
				lfsPointerSize  int
				LfsRelativePath string
			)
			filename := filepath.Base(string(listBlobResp.Path))
			if listBlobResp.Type == gitalypb.ObjectType_BLOB {
				fileType = "file"
			} else {
				fileType = "dir"
			}
			fileSize = listBlobResp.Size
			file := &types.File{
				Name:            filename,
				Type:            fileType,
				Size:            fileSize,
				Lfs:             isLfs,
				Path:            string(listBlobResp.Path),
				Mode:            strconv.Itoa(int(listBlobResp.Mode)),
				SHA:             listBlobResp.Oid,
				LfsPointerSize:  lfsPointerSize,
				LfsRelativePath: LfsRelativePath,
			}
			if listBlobResp.Type == gitalypb.ObjectType_BLOB && listBlobResp.Oid != "" && fileSize < lfsMaxPointerSize {
				oidFiles[listBlobResp.Oid] = append(oidFiles[listBlobResp.Oid], file)
			}
			files = append(files, file)
		}
	}

	// get lfs data
	oids := []string{}
	for oid := range oidFiles {
		oids = append(oids, oid)
	}
	slices.Sort(oids)
	if len(oids) > 0 {
		listLfsStream, err := c.blobClient.GetLFSPointers(ctx, &gitalypb.GetLFSPointersRequest{
			BlobIds:    oids,
			Repository: repo,
		})
		if err != nil {
			return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
		}
		for {
			lfsResp, err := listLfsStream.Recv()
			if err != nil {
				if err == io.EOF {
					break
				}
				return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
			}
			if lfsResp != nil {
				pointers := lfsResp.GetLfsPointers()
				for _, pointer := range pointers {
					p, _ := ReadPointerFromBuffer(pointer.Data)
					if p.Valid() {
						for _, file := range oidFiles[string(pointer.Oid)] {
							file.Size = p.Size
							file.Lfs = true
							file.LfsSHA256 = p.Oid
							file.LfsRelativePath = p.RelativePath()
							file.LfsPointerSize = int(pointer.Size)
						}
					}
				}
			}
		}
	}

	return files, nil
}

func (c *Client) GetRepoFileTree(ctx context.Context, req gitserver.GetRepoInfoByPathReq) ([]*types.File, error) {
	var files []*types.File
	ctx, cancel := context.WithTimeout(ctx, c.treeTimeout)
	defer cancel()

	req.Path = strings.TrimPrefix(req.Path, "/")

	if !req.File {
		req.Path = req.Path + "/"
	}

	if req.Ref == "" {
		req.Ref = "main"
	}
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	var revision_paths []*gitalypb.GetBlobsRequest_RevisionPath

	// Get last commit
	pathCommitMap := make(map[string]*gitalypb.GitCommit)
	gitalyReq := &gitalypb.ListLastCommitsForTreeRequest{
		Repository: repository,
		Revision:   req.Ref,
		Path:       []byte(req.Path),
		Limit:      1000,
	}
	commitStream, err := c.commitClient.ListLastCommitsForTree(ctx, gitalyReq)
	if err != nil {
		return nil, errorx.ErrGitListLastCommitsForTreeFailed(err, errorx.Ctx())
	}
	for {
		commitResp, err := commitStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			errCtx := errorx.Ctx().
				Set("branch", req.Ref).Set("path", req.Path)
			// gitaly reports a repository missing from storage as NotFound, and an invalid
			// repository or revision as InvalidArgument, so those keep their not-found
			// meaning. Internal covers both an unknown revision and a genuine infrastructure
			// failure, so it needs a probe to tell them apart. Every other code is an
			// infrastructure failure and must stay a server error: reporting it as a missing
			// path would make clients silently fall back to another directory or data-file
			// pattern.
			switch status.Code(err) {
			case codes.NotFound, codes.InvalidArgument:
				return nil, errorx.ErrGitCommitNotFound
			case codes.Internal:
				if isMissingRevision(ctx, c.commitClient, repository, req.Ref) {
					return nil, errorx.ErrGitCommitNotFound
				}
				return nil, errorx.ErrGitListLastCommitsForTreeFailed(err, errCtx)
			default:
				return nil, errorx.ErrGitListLastCommitsForTreeFailed(err, errCtx)
			}
		}
		if commitResp == nil {
			return nil, errorx.ErrGitCommitNotFound
		}
		commits := commitResp.Commits
		if len(commits) > 0 {
			for _, c := range commits {
				pathCommitMap[string(c.PathBytes)] = c.Commit
				revision_paths = append(revision_paths, &gitalypb.GetBlobsRequest_RevisionPath{
					Revision: req.Ref,
					Path:     c.PathBytes,
				})
			}
		}
	}

	// gitaly rejects an empty RevisionPaths list with InvalidArgument, but relying on
	// that would make the missing path/revision outcome depend on gitaly internals.
	if len(revision_paths) == 0 {
		errCtx := errorx.Ctx().
			Set("branch", req.Ref).Set("path", req.Path)
		return nil, errorx.GitFileNotFound(errors.New("no tree entries for the requested path"), errCtx)
	}

	// Get blobs with file size
	listBlobsReq := &gitalypb.GetBlobsRequest{
		Repository:    repository,
		RevisionPaths: revision_paths,
		Limit:         1024,
	}

	listBlobsStream, err := c.blobClient.GetBlobs(ctx, listBlobsReq)
	if err != nil {
		return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
	}
	for {
		listBlobResp, err := listBlobsStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			errCtx := errorx.Ctx().
				Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
				Set("branch", req.Ref).Set("path", req.Path)
			if status.Code(err) == codes.NotFound || status.Code(err) == codes.InvalidArgument {
				err = errorx.GitFileNotFound(err, errCtx)
			} else {
				err = errorx.ErrGitGetBlobsFailed(err, errCtx)
			}
			return nil, err
		}
		if listBlobResp != nil {
			var (
				fileType        string
				fileSize        int64
				isLfs           bool
				lfsPointerSize  int
				LfsRelativePath string
				lfsSHA256       string
			)
			filename := filepath.Base(string(listBlobResp.Path))
			if listBlobResp.Type == gitalypb.ObjectType_BLOB {
				fileType = "file"
			} else {
				fileType = "dir"
			}
			fileSize = listBlobResp.Size
			if listBlobResp.Size <= 1024 {
				p, _ := ReadPointerFromBuffer(listBlobResp.Data)
				if p.Valid() {
					fileSize = p.Size
					isLfs = true
					LfsRelativePath = p.RelativePath()
					lfsPointerSize = int(listBlobResp.Size)
					lfsSHA256 = p.Oid
				}
			}
			file := &types.File{
				Name:            filename,
				Type:            fileType,
				Size:            fileSize,
				Lfs:             isLfs,
				Path:            string(listBlobResp.Path),
				Mode:            strconv.Itoa(int(listBlobResp.Mode)),
				SHA:             listBlobResp.Oid,
				LfsPointerSize:  lfsPointerSize,
				LfsRelativePath: LfsRelativePath,
				LfsSHA256:       lfsSHA256,
			}
			commit := pathCommitMap[string(listBlobResp.Path)]
			if commit != nil {
				file.Commit = types.Commit{
					ID:             commit.Id,
					CommitterName:  string(commit.Committer.Name),
					CommitterEmail: string(commit.Committer.Email),
					CommitterDate:  commit.Committer.Date.AsTime().Format(time.RFC3339),
					CreatedAt:      commit.Committer.Date.AsTime().Format(time.RFC3339),
					Message:        string(commit.Subject),
					AuthorName:     string(commit.Author.Name),
					AuthorEmail:    string(commit.Author.Email),
					AuthoredDate:   commit.Author.Date.AsTime().Format(time.RFC3339),
				}
				file.LastCommitSHA = commit.Id
			}

			files = append(files, file)
		}
	}

	return files, nil
}

// isMissingRevision reports whether ref does not exist in repository. gitaly wraps a
// failed revision lookup in codes.Internal, the same code it uses for storage and
// repository failures, so the error alone cannot tell them apart. FindCommit answers an
// unknown revision with an empty response and returns an error for infrastructure
// failures. Any probe failure is therefore treated as an infrastructure failure: keeping
// the original request a server error is safer than a misleading 404.
func isMissingRevision(ctx context.Context, client gitalypb.CommitServiceClient, repository *gitalypb.Repository, ref string) bool {
	resp, err := client.FindCommit(ctx, &gitalypb.FindCommitRequest{
		Repository: repository,
		Revision:   []byte(ref),
	})
	if err != nil {
		return false
	}
	return resp.GetCommit() == nil
}

func (c *Client) GetTree(ctx context.Context, req types.GetTreeRequest) (*types.GetRepoFileTreeResp, error) {
	requestCtx := ctx
	var cancel context.CancelFunc
	if !req.Unpaged {
		ctx, cancel = context.WithTimeout(ctx, c.treeTimeout)
		defer cancel()
	} else if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		ctx, cancel = context.WithTimeout(ctx, max(c.treeTimeout, c.timeout))
		defer cancel()
	}

	req.Path = strings.TrimPrefix(req.Path, "/")

	if req.Path == "" || req.Path == "/" {
		req.Path = "."
	}

	if req.Ref == "" {
		req.Ref = "main"
	}
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	var revisionPaths []*gitalypb.GetBlobsRequest_RevisionPath

	gitalyReq := &gitalypb.GetTreeEntriesRequest{
		Repository: repository,
		Revision:   []byte(req.Ref),
		Path:       []byte(req.Path),
		Sort:       gitalypb.GetTreeEntriesRequest_TREES_FIRST,
		Recursive:  req.Recursive,
	}
	if !req.Unpaged {
		gitalyReq.PaginationParams = &gitalypb.PaginationParameter{
			PageToken: req.Cursor,
			Limit:     int32(req.Limit),
		}
	}

	treeStream, err := c.commitClient.GetTreeEntries(ctx, gitalyReq)
	if err != nil {
		return nil, errorx.ErrGitGetTreeEntryFailed(err, errorx.Ctx())
	}
	cursor := ""
	for {
		treeEntries, err := treeStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			} else if status.Code(err) == codes.NotFound || status.Code(err) == codes.InvalidArgument {
				errCtx := errorx.Ctx().
					Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
					Set("branch", req.Ref).Set("path", req.Path)
				err = errorx.GitFileNotFound(err, errCtx)
			} else {
				errCtx := errorx.Ctx().
					Set("path", fmt.Sprintf("%s/%s", req.Namespace, req.Name)).
					Set("branch", req.Ref).Set("path", req.Path)
				err = errorx.ErrGitGetTreeEntryFailed(err, errCtx)
			}
			return nil, err
		}
		if treeEntries == nil {
			return nil, errors.New("GetTreeEntries API invalid response")
		}
		cursor = treeEntries.PaginationCursor.GetNextCursor()
		entries := treeEntries.Entries
		if len(entries) > 0 {
			for _, e := range entries {
				if req.RequireComplete && e.Type != gitalypb.TreeEntry_BLOB {
					continue
				}
				revisionPaths = append(revisionPaths, &gitalypb.GetBlobsRequest_RevisionPath{
					Revision: req.Ref,
					Path:     e.Path,
				})
			}
		}
	}

	if req.Unpaged {
		if cursor != "" {
			return nil, errors.New("unpaged tree enumeration unexpectedly returned a cursor")
		}
		return c.unpagedTreeMetadata(requestCtx, repository, revisionPaths)
	}

	if req.RequireComplete && len(revisionPaths) == 0 {
		return &types.GetRepoFileTreeResp{Cursor: cursor}, nil
	}
	files, err := c.getBlobInfo(ctx, repository, revisionPaths)
	if err != nil {
		return nil, errorx.ErrGitGetBlobInfoFailed(err, errorx.Ctx())
	}
	if req.RequireComplete && len(files) != len(revisionPaths) {
		return nil, fmt.Errorf("incomplete tree metadata: got %d of %d entries", len(files), len(revisionPaths))
	}
	return &types.GetRepoFileTreeResp{
		Files:  files,
		Cursor: cursor,
	}, nil
}

// unpagedTreeMetadata keeps blob and LFS metadata RPCs bounded for large trees.
func (c *Client) unpagedTreeMetadata(ctx context.Context, repo *gitalypb.Repository, paths []*gitalypb.GetBlobsRequest_RevisionPath) (*types.GetRepoFileTreeResp, error) {
	const batchSize = 256
	const parallelBatches = 8
	batches := make([][]*types.File, (len(paths)+batchSize-1)/batchSize)
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(parallelBatches)
	index := 0
	for batch := range slices.Chunk(paths, batchSize) {
		if groupCtx.Err() != nil {
			break
		}
		batchIndex := index
		index++
		group.Go(func() error {
			batchCtx, cancel := context.WithTimeout(groupCtx, max(c.treeTimeout, c.timeout))
			defer cancel()
			files, err := c.getBlobInfo(batchCtx, repo, batch)
			if err != nil {
				return errorx.ErrGitGetBlobInfoFailed(err, errorx.Ctx())
			}
			batches[batchIndex] = files
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tree := &types.GetRepoFileTreeResp{Files: make([]*types.File, 0, len(paths))}
	for _, files := range batches {
		tree.Files = append(tree.Files, files...)
	}
	return tree, nil
}

func (c *Client) GetLogsTree(ctx context.Context, req types.GetLogsTreeRequest) (*types.LogsTreeResp, error) {
	var resp []*types.CommitForTree
	ctx, cancel := context.WithTimeout(ctx, c.treeTimeout)
	defer cancel()

	req.Path = strings.TrimPrefix(req.Path, "/")

	if req.Ref == "" {
		req.Ref = "main"
	}
	if !strings.HasSuffix(req.Path, "/") {
		req.Path += "/"
	}
	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	gitalyReq := &gitalypb.ListLastCommitsForTreeRequest{
		Repository: repository,
		Revision:   req.Ref,
		Path:       []byte(req.Path),
		Offset:     int32(req.Offset),
		Limit:      int32(req.Limit),
	}
	commitStream, err := c.commitClient.ListLastCommitsForTree(ctx, gitalyReq)
	if err != nil {
		return nil, errorx.ErrGitListLastCommitsForTreeFailed(err, errorx.Ctx())
	}
	for {
		commitResp, err := commitStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
		}
		if commitResp == nil {
			return nil, errorx.ErrGitCommitFailed
		}
		commits := commitResp.Commits
		if len(commits) > 0 {
			for _, c := range commits {
				commit := c.Commit
				if commit == nil {
					continue
				}
				resp = append(resp, &types.CommitForTree{
					Name:           filepath.Base(string(c.PathBytes)),
					Path:           string(c.PathBytes),
					ID:             commit.Id,
					CommitterName:  string(commit.Committer.Name),
					CommitterEmail: string(commit.Committer.Email),
					CommitterDate:  commit.Committer.Date.AsTime().Format(time.RFC3339),
					CreatedAt:      commit.Committer.Date.AsTime().Format(time.RFC3339),
					Message:        string(commit.Subject),
					AuthorName:     string(commit.Author.Name),
					AuthorEmail:    string(commit.Author.Email),
					AuthoredDate:   commit.Author.Date.AsTime().Format(time.RFC3339),
				})
			}
		}
	}
	return &types.LogsTreeResp{Commits: resp}, nil

}

func (c *Client) GetRepoAllFiles(ctx context.Context, req gitserver.GetRepoAllFilesReq) ([]*types.File, error) {
	var files []*types.File
	ctx, cancel := context.WithTimeout(ctx, c.treeTimeout)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allFilesReq := &gitalypb.ListFilesRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		Revision: []byte(req.Ref),
	}

	allFilesStream, err := c.commitClient.ListFiles(ctx, allFilesReq)
	if err != nil {
		return nil, errorx.ErrGitListFilesFailed(err, errorx.Ctx())
	}

	for {
		allFilesResp, err := allFilesStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if allFilesResp != nil {
			for _, path := range allFilesResp.Paths {
				files = append(files, &types.File{
					Name: filepath.Base(string(path)),
					Path: string(path),
				})
			}

		}
	}
	return files, nil
}

// GetRepoAllLfsPointers scans the object database unless an admitted set of revisions is requested.
func (c *Client) GetRepoAllLfsPointers(ctx context.Context, req gitserver.GetRepoAllFilesReq) ([]*types.LFSPointer, error) {
	ctx, cancel := context.WithTimeout(ctx, c.treeTimeout)
	defer cancel()

	relativePath, err := c.resolveRelativePath(ctx, req.RelativePath, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	repo := &gitalypb.Repository{StorageName: c.config.GitalyServer.Storage, RelativePath: relativePath}
	limit := max(req.Limit, 0)
	if len(req.LFSRevisions) > 0 {
		stream, err := c.blobClient.ListLFSPointers(ctx, &gitalypb.ListLFSPointersRequest{
			Repository: repo,
			Revisions:  req.LFSRevisions,
			Limit:      limit,
		})
		if err != nil {
			return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
		}
		return readLFSPointerStream(stream.Recv)
	}

	stream, err := c.blobClient.ListAllLFSPointers(ctx, &gitalypb.ListAllLFSPointersRequest{Repository: repo, Limit: limit})
	if err != nil {
		return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
	}
	return readLFSPointerStream(stream.Recv)
}

func readLFSPointerStream[T interface{ GetLfsPointers() []*gitalypb.LFSPointer }](recv func() (T, error)) ([]*types.LFSPointer, error) {
	var pointers []*types.LFSPointer
	for {
		response, err := recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
		}
		for _, pointer := range response.GetLfsPointers() {
			p, _ := ReadPointerFromBuffer(pointer.Data)
			pointers = append(pointers, &types.LFSPointer{
				Oid:      pointer.Oid,
				Size:     pointer.Size,
				FileOid:  string(p.Oid),
				FileSize: p.Size,
				Data:     string(pointer.Data),
			})
		}
	}
	return pointers, nil
}

func (c *Client) GetRepoLfsPointers(ctx context.Context, req gitserver.GetRepoFilesReq) ([]*types.LFSPointer, error) {
	var pointers []*types.LFSPointer
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	if req.GitAlternateObjectDirectoriesRelative != nil {
		repository.GitAlternateObjectDirectories = req.GitAlternateObjectDirectoriesRelative
	}
	if req.GitObjectDirectoryRelative != "" {
		repository.GitObjectDirectory = req.GitObjectDirectoryRelative
	}

	pointersReq := &gitalypb.ListLFSPointersRequest{
		Repository: repository,
		Revisions:  req.Revisions,
	}

	allPointersStream, err := c.blobClient.ListLFSPointers(ctx, pointersReq)
	if err != nil {
		return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
	}
	for {
		allPointersResp, err := allPointersStream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
		}
		if allPointersResp != nil {
			for _, pointer := range allPointersResp.LfsPointers {
				var p types.Pointer
				p, _ = ReadPointerFromBuffer(pointer.Data)
				pointers = append(pointers, &types.LFSPointer{
					Oid:      pointer.Oid,
					Size:     pointer.Size,
					FileOid:  string(p.Oid),
					FileSize: p.Size,
					Data:     string(pointer.Data),
				})
			}
		}
	}
	return pointers, nil
}

func (c *Client) GetRepoFiles(ctx context.Context, req gitserver.GetRepoFilesReq) ([]*types.File, error) {
	var files []*types.File
	ctx, cancel := context.WithTimeout(ctx, time.Second*10)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	if req.GitAlternateObjectDirectoriesRelative != nil {
		repository.GitAlternateObjectDirectories = req.GitAlternateObjectDirectoriesRelative
	}
	if req.GitObjectDirectoryRelative != "" {
		repository.GitObjectDirectory = req.GitObjectDirectoryRelative
	}

	result, err := c.blobClient.ListBlobs(ctx, &gitalypb.ListBlobsRequest{
		Repository: repository,
		WithPaths:  true,
		Revisions:  req.Revisions,
	})
	if err != nil {
		return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
	}

	for {
		allFilesResp, err := result.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
		}
		if allFilesResp != nil {
			for _, blob := range allFilesResp.Blobs {
				files = append(files, &types.File{
					Name: filepath.Base(string(blob.Path)),
					Path: string(blob.Path),
					Size: blob.Size,
					SHA:  string(blob.Oid),
				})
			}

		}
	}

	return files, nil
}

func (c *Client) CommitFiles(ctx context.Context, req gitserver.CommitFilesReq) error {
	_, err := c.CommitFilesWithResult(ctx, req)
	return err
}

func (c *Client) CommitFilesWithResult(ctx context.Context, req gitserver.CommitFilesReq) (string, error) {
	repoType := fmt.Sprintf("%ss", req.RepoType)

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	userCommitFilesClient, err := c.operationClient.UserCommitFiles(ctx)
	if err != nil {
		return "", errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return "", err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
		GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
	}

	startRepo := repository

	glID := commitFilesGlID(req.UserId)
	if req.CommitSession {
		glID = "user-" + commitsession.HookUserID
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       glID,
			Name:       []byte(req.Username),
			GlUsername: req.Username,
			Email:      []byte(req.Email),
		},
		BranchName:        []byte(req.Revision),
		CommitMessage:     []byte(req.Message),
		CommitAuthorName:  []byte(req.Username),
		CommitAuthorEmail: []byte(req.Email),
		Timestamp:         timestamppb.New(time.Now()),
		StartRepository:   startRepo,
		StartSha:          req.StartSha,
		ExpectedOldOid:    req.StartSha,
		Force:             req.Force,
	}

	allFileActions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
	}
	for _, file := range req.Files {
		bodys := []*gitalypb.UserCommitFilesRequest{}
		for _, chunk := range chunkBytes([]byte(file.Content), 3<<20) {
			bodys = append(bodys, &gitalypb.UserCommitFilesRequest{
				UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
					Action: &gitalypb.UserCommitFilesAction{
						UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
							Content: chunk,
						},
					},
				},
			})
		}

		var action gitalypb.UserCommitFilesActionHeader_ActionType
		if file.Action == "create" {
			action = gitalypb.UserCommitFilesActionHeader_CREATE
		} else if file.Action == "update" {
			action = gitalypb.UserCommitFilesActionHeader_UPDATE
		} else if file.Action == "delete" {
			action = gitalypb.UserCommitFilesActionHeader_DELETE
		} else {
			return "", fmt.Errorf("unknown action: %s", file.Action)
		}

		fileAction := []*gitalypb.UserCommitFilesRequest{
			{
				UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
					Action: &gitalypb.UserCommitFilesAction{
						UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
							Header: &gitalypb.UserCommitFilesActionHeader{
								Action:        action,
								Base64Content: true,
								FilePath:      []byte(file.Path),
							},
						},
					},
				},
			},
		}
		fileAction = append(fileAction, bodys...)
		allFileActions = append(allFileActions, fileAction...)
	}
	for _, action := range allFileActions {
		err = userCommitFilesClient.Send(action)
		if err != nil {
			return "", errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
		}
	}
	resp, err := userCommitFilesClient.CloseAndRecv()
	if rejection := fileCommitRejection(resp, err); rejection != nil {
		return "", rejection
	}
	if err != nil {
		if status.Code(err) == codes.FailedPrecondition && req.StartSha != "" {
			return "", fmt.Errorf("%w: %v", gitserver.ErrBranchUpdateConflict, err)
		}
		return "", errorx.ErrGitCommitFilesFailed(err, errorx.Ctx())
	}

	sha := resp.GetBranchUpdate().GetCommitId()
	if sha == "" && req.StartSha != "" {
		return "", errors.New("Gitaly returned no commit ID")
	}
	return sha, nil
}

func (c *Client) GetFilesByRevisionAndPaths(ctx context.Context, req gitserver.GetFilesByRevisionAndPathsReq) ([]*types.File, error) {
	var (
		files []*types.File
		oids  []string
	)
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
	}

	var revision_paths []*gitalypb.GetBlobsRequest_RevisionPath
	for _, path := range req.Paths {
		revision_paths = append(revision_paths, &gitalypb.GetBlobsRequest_RevisionPath{
			Revision: req.Revision,
			Path:     []byte(path),
		})
	}

	if req.TreeMetadata {
		return c.getBlobInfo(ctx, repository, revision_paths)
	}
	res, err := c.blobClient.GetBlobs(ctx, &gitalypb.GetBlobsRequest{
		Repository:    repository,
		RevisionPaths: revision_paths,
		Limit:         0,
	})
	if err != nil {
		return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
	}

	for {
		blobResp, err := res.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.ErrGitGetBlobsFailed(err, errorx.Ctx())
		}
		if blobResp != nil && blobResp.Oid != "" {
			if req.PathsOnly {
				if blobResp.Type == gitalypb.ObjectType_BLOB {
					files = append(files, &types.File{Path: string(blobResp.Path)})
				}
				continue
			}
			file := &types.File{
				Path:    string(blobResp.Path),
				Name:    filepath.Base(string(blobResp.Path)),
				Content: string(blobResp.Data),
				Size:    blobResp.Size,
				SHA:     blobResp.Oid,
			}
			files = append(files, file)
			oids = append(oids, blobResp.Oid)
		}
	}

	if len(oids) == 0 {
		return files, nil
	}

	pRes, err := c.blobClient.GetLFSPointers(ctx, &gitalypb.GetLFSPointersRequest{
		Repository: repository,
		BlobIds:    oids,
	})
	if err != nil {
		return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
	}
	for {
		lfsPointerResp, err := pRes.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.ErrGitGetLfsPointersFailed(err, errorx.Ctx())
		}
		if lfsPointerResp != nil {
			for _, p := range lfsPointerResp.LfsPointers {
				for _, file := range files {
					if file.SHA == p.Oid {
						file.Lfs = true
						file.LfsSHA256 = string(p.FileOid)
						break
					}
				}
			}

		}
	}

	return files, nil
}

// Gitaly versions report a denied UserCommitFiles either in the response
// or as a gRPC error. Only access checks can supply a policy message.
func fileCommitRejection(resp *gitalypb.UserCommitFilesResponse, err error) error {
	if err == nil {
		if msg := resp.GetPreReceiveError(); msg != "" {
			return &gitserver.PreReceiveRejection{Message: strings.TrimPrefix(strings.TrimSpace(msg), "GitLab: ")}
		}
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return nil
	}
	if st.Code() == codes.PermissionDenied {
		for _, d := range st.Details() {
			detail, ok := d.(*gitalypb.UserCommitFilesError)
			if !ok {
				continue
			}
			if access := detail.GetAccessCheck(); access != nil {
				return &gitserver.PreReceiveRejection{Message: access.GetErrorMessage()}
			}
			switch detail.GetCustomHook().GetHookType() {
			case gitalypb.CustomHookError_HOOK_TYPE_PRERECEIVE, gitalypb.CustomHookError_HOOK_TYPE_UPDATE:
				return gitserver.ErrPreReceiveRejected
			}
		}
	}
	// v16.10 wraps NotAllowedError in the operation and reference updater.
	if st.Code() == codes.Unknown || st.Code() == codes.Internal || st.Code() == codes.PermissionDenied {
		if msg, ok := strings.CutPrefix(st.Message(), "update reference: running pre-receive hooks: GitLab: "); ok {
			return &gitserver.PreReceiveRejection{Message: msg}
		}
	}
	return nil
}
