package component

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/sha256-simd"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/s3"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

type gitHTTPComponentImpl struct {
	gitServer          gitserver.GitServer
	config             *config.Config
	s3Client           s3.Client
	s3Core             s3.Core
	lfsMetaObjectStore database.LfsMetaObjectStore
	lfsLockStore       database.LfsLockStore
	repoStore          database.RepoStore
	userStore          database.UserStore
	repoComponent      RepoComponent
	mirrorStore        database.MirrorStore
	xnetClient         rpc.XnetSvcClient
}

type GitHTTPComponent interface {
	InfoRefs(ctx context.Context, req types.InfoRefsReq) (io.Reader, error)
	GitUploadPack(ctx context.Context, req types.GitUploadPackReq) error
	GitReceivePack(ctx context.Context, req types.GitReceivePackReq) error
	LFSBatch(ctx context.Context, req types.BatchRequest) (*types.BatchResponse, error)
	LfsUpload(ctx context.Context, body io.ReadCloser, req types.UploadRequest) error
	LfsVerify(ctx context.Context, req types.VerifyRequest, p types.Pointer) error
	CreateLock(ctx context.Context, req types.LfsLockReq) (*database.LfsLock, error)
	ListLocks(ctx context.Context, req types.ListLFSLockReq) (*types.LFSLockList, error)
	UnLock(ctx context.Context, req types.UnlockLFSReq) (*database.LfsLock, error)
	VerifyLock(ctx context.Context, req types.VerifyLFSLockReq) (*types.LFSLockListVerify, error)
	LfsDownload(ctx context.Context, req types.DownloadRequest) (*url.URL, error)
	CompleteMultipartUpload(ctx context.Context, req types.CompleteMultipartUploadReq, bodyReq types.CompleteMultipartUploadBody) (int, error)
}

const (
	lfsFileNonMultipartSize = 1024 * 1024 * 1024 * 5 // 5GB
	maxPartNum              = 1000
)

func NewGitHTTPComponent(config *config.Config) (GitHTTPComponent, error) {
	return NewGitHTTPComponentImpl(config)
}

func (c *gitHTTPComponentImpl) InfoRefs(ctx context.Context, req types.InfoRefsReq) (io.Reader, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	m, err := c.mirrorStore.FindByRepoID(ctx, repo.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to find mirror, error: %w", err)
	}

	if m != nil && m.CurrentTask != nil {
		if m.CurrentTask.Status == types.MirrorRepoSyncStart {
			return nil, errorx.ErrServiceUnavaliable
		}
	}

	if req.Rpc == "git-receive-pack" {
		allowed, err := c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
		if err != nil {
			return nil, errorx.ErrUnauthorized
		}
		if !allowed {
			return nil, errorx.ErrForbidden
		}
		if repo.XnetEnabled {
			return nil, errorx.ErrUsingGitInXnetRepository
		}
	} else {
		if repo.Private {
			allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
			if err != nil {
				return nil, errorx.ErrUnauthorized
			}
			if !allowed {
				return nil, errorx.ErrForbidden
			}
		}
	}

	reader, err := c.gitServer.InfoRefsResponse(ctx, gitserver.InfoRefsReq{
		RepoID:      repo.ID,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Rpc:         req.Rpc,
		RepoType:    req.RepoType,
		GitProtocol: req.GitProtocol,
	})

	return reader, err
}

func (c *gitHTTPComponentImpl) GitUploadPack(ctx context.Context, req types.GitUploadPackReq) error {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return fmt.Errorf("failed to find repo, error: %w", err)
	}

	if repo.Private {
		allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
		if err != nil {
			return errorx.ErrUnauthorized
		}
		if !allowed {
			return errorx.ErrForbidden
		}
	}
	err = c.repoStore.UpdateRepoCloneDownloads(ctx, repo, time.Now(), 1)
	if err != nil {
		slog.Error("failed to update repo clone download count", slog.Any("error", err))
	}

	err = c.gitServer.UploadPack(ctx, gitserver.UploadPackReq{
		RepoID:      repo.ID,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Request:     req.Request,
		RepoType:    req.RepoType,
		GitProtocol: req.GitProtocol,
		Writer:      req.Writer,
	})

	return err
}

func (c *gitHTTPComponentImpl) GitReceivePack(ctx context.Context, req types.GitReceivePackReq) error {
	if req.ContentLength > c.config.Git.MaxUnLfsFileSize*10 {
		return errorx.ErrContentLengthTooLarge
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return fmt.Errorf("failed to find repo, error: %w", err)
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return errorx.ErrUnauthorized
	}

	allowed, err := c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		return errorx.ErrUnauthorized
	}
	if !allowed {
		return errorx.ErrForbidden
	}
	err = c.gitServer.ReceivePack(ctx, gitserver.ReceivePackReq{
		RepoID:      repo.ID,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Request:     req.Request,
		RepoType:    req.RepoType,
		GitProtocol: req.GitProtocol,
		Writer:      req.Writer,
		UserId:      user.ID,
		Username:    user.Username,
	})

	return err
}

func (c *gitHTTPComponentImpl) lfsBatchDownloadInfo(ctx context.Context, req types.BatchRequest, repo *database.Repository) (*types.BatchResponse, error) {
	var objs []*types.ObjectResponse
	lfsFiles, err := c.lfsMetaObjectStore.FindByRepoID(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	exists := make(map[string]bool, len(lfsFiles))
	for _, f := range lfsFiles {
		exists[f.Oid] = repo.Migrated || f.Existing
	}

	for _, obj := range req.Objects {
		if !exists[obj.Oid] {
			objs = append(objs, &types.ObjectResponse{
				Error: &types.ObjectError{
					Code:    404,
					Message: "Object does not exist",
				},
			})
			continue
		}
		if !obj.Valid() {
			objs = append(objs, &types.ObjectResponse{
				Error: &types.ObjectError{},
			})
			continue
		}
		objectKey := common.BuildLfsPath(repo.ID, obj.Oid, repo.Migrated)
		resp := &types.ObjectResponse{
			Actions: map[string]*types.Link{},
			Pointer: obj,
		}
		reqParams := make(url.Values)
		var url *url.URL
		if repo.XnetEnabled {
			url, err = c.xnetClient.PresignedGetObject(ctx, objectKey, types.OssFileExpire, reqParams)
			if err != nil {
				objs = append(objs, &types.ObjectResponse{
					Error: &types.ObjectError{},
				})
				continue
			}
		} else {
			url, err = c.s3Client.PresignedGetObject(ctx, c.config.S3.Bucket, objectKey, types.OssFileExpire, reqParams)
			if err != nil {
				objs = append(objs, &types.ObjectResponse{
					Error: &types.ObjectError{},
				})
				continue
			}
		}
		resp.Actions["download"] = &types.Link{Href: url.String(), Header: map[string]any{}}
		objs = append(objs, resp)
	}
	return &types.BatchResponse{Objects: objs}, nil
}

func (c *gitHTTPComponentImpl) lfsBatchUploadInfo(ctx context.Context, req types.BatchRequest, repo *database.Repository) (*types.BatchResponse, error) {
	var transfer string
	header := make(map[string]any)
	if len(req.Authorization) > 0 {
		header["Authorization"] = req.Authorization
	}

	var objs []*types.ObjectResponse
	useMultipart := slices.Contains(req.Transfers, "multipart")
	useXnet := false
	transfer = "basic"
	if repo.XnetEnabled && slices.Contains(req.Transfers, "xet") {
		transfer = "xet"
		useXnet = true
	} else if useMultipart {
		transfer = "multipart"
	}

	if useXnet {
		header["X-Xet-Cas-Url"] = c.config.Xnet.Endpoint
		header["X-Xet-Access-Token"] = "nosniff"
		header["X-Xet-Token-Expiration"] = ""
		header["X-Xet-Session-Id"] = "1"
	}

	for _, obj := range req.Objects {
		if !obj.Valid() {
			objs = append(objs, &types.ObjectResponse{
				Pointer: obj,
				Error:   &types.ObjectError{},
			})
			continue
		}
		resp := &types.ObjectResponse{
			Actions: map[string]*types.Link{},
			Pointer: obj,
		}
		if c.config.Git.LimitLfsFileUploadSize && largeFileWithoutMultipart(req, obj) {
			resp.Error = &types.ObjectError{
				Code:    http.StatusUnprocessableEntity,
				Message: "Please use csghub-sdk to upload files > 5GB.\n",
			}
		}

		if useMultipart {
			link, err := c.buildMultipartUploadLink(ctx, req.UploadID, lfsIncomingKey(repo, obj.Oid), obj, header)
			if err != nil {
				return nil, err
			}
			resp.Actions["upload"] = link
		} else {
			resp.Actions["upload"] = c.buildUploadLink(ctx, req, obj, lfsIncomingKey(repo, obj.Oid), header)
		}

		verifyHeader := make(map[string]any)
		for key, value := range header {
			verifyHeader[key] = value
		}
		verifyHeader["Accept"] = types.LfsMediaType
		resp.Actions["verify"] = &types.Link{Href: c.buildVerifyLink(req), Header: verifyHeader}
		objs = append(objs, resp)
	}
	return &types.BatchResponse{
		Objects:  objs,
		Transfer: transfer,
	}, nil
}

// https://gitlab.com/gitlab-org/gitlab-foss/-/blob/master/app/controllers/concerns/lfs_request.rb#L45
// Only return a 403 response if the user has download(read) access permission,
// otherwise return a 404 to avoid exposing the existence of the container.
// Return nil means user has required permission.
func (c *gitHTTPComponentImpl) lfsCheckAccess(ctx context.Context, req types.BatchRequest) error {
	switch req.Operation {
	case types.LFSBatchUpload:
		if req.CurrentUser == "" {
			return errorx.ErrUnauthorized
		}
		allowWrite, err := c.repoComponent.AllowWriteAccess(
			ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser,
		)
		if err != nil {
			return err
		}
		if allowWrite {
			return nil
		}
		allowRead, err := c.repoComponent.AllowReadAccess(
			ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser,
		)
		if err != nil {
			return err
		}
		if allowRead {
			return errorx.ErrForbidden
		}
		return errorx.ErrNotFound
	case types.LFSBatchDownload:
		allowRead, err := c.repoComponent.AllowReadAccess(
			ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser,
		)
		if err != nil {
			if errors.Is(err, errorx.ErrUserNotFound) && req.CurrentUser == "" {
				err = errorx.ErrUnauthorized
			}
			return err
		}
		if !allowRead {
			return errorx.ErrNotFound
		}
		return nil
	}
	return &errorx.HTTPError{
		StatusCode: 400,
		Message:    fmt.Errorf("invalid lfs batch operation: %s", req.Operation),
	}
}

func (c *gitHTTPComponentImpl) LFSBatch(ctx context.Context, req types.BatchRequest) (*types.BatchResponse, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}
	err = c.lfsCheckAccess(ctx, req)
	if err != nil {
		return nil, err
	}

	var resp *types.BatchResponse
	switch req.Operation {
	case types.LFSBatchUpload:
		resp, err = c.lfsBatchUploadInfo(ctx, req, repo)
	case types.LFSBatchDownload:
		resp, err = c.lfsBatchDownloadInfo(ctx, req, repo)
	default:
		return nil, &errorx.HTTPError{
			StatusCode: 400,
			Message:    fmt.Errorf("invalid lfs batch operation: %s", req.Operation),
		}
	}
	return resp, err
}

// https://github.com/minio/minio-go/issues/1082
func noSuchKey(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) {
		return true
	}
	minioErr := minio.ToErrorResponse(err)
	return minioErr.Code == "NoSuchKey"
}

func (c *gitHTTPComponentImpl) LfsUpload(ctx context.Context, body io.ReadCloser, req types.UploadRequest) error {
	var allowed bool
	defer body.Close()
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return fmt.Errorf("failed to find repo, error: %w", err)
	}

	allowed, err = c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		return err
	}
	if !allowed {
		return errorx.ErrForbidden
	}

	pointer := types.Pointer{Oid: req.Oid, Size: req.Size}

	if !pointer.Valid() {
		return errors.New("invalid lfs oid")
	}

	if err := c.storeLFSUpload(ctx, repo, pointer, body); err != nil {
		return err
	}
	if !repo.Migrated {
		return c.recordLFSUpload(ctx, repo.ID, pointer)
	}
	return nil
}

// Shared objects can be reused only after the caller supplies their actual bytes.
func (c *gitHTTPComponentImpl) storeLFSUpload(ctx context.Context, repo *database.Repository, p types.Pointer, body io.Reader) error {
	key := common.BuildLfsPath(repo.ID, p.Oid, repo.Migrated)
	_, err := c.s3Client.StatObject(ctx, c.config.S3.Bucket, key, minio.StatObjectOptions{})
	if noSuchKey(err) {
		_, err = c.s3Client.UploadAndValidate(ctx, c.config.S3.Bucket, key, body, p.Size)
		return err
	}
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(h, body)
	if err != nil {
		return err
	}
	if n != p.Size || hex.EncodeToString(h.Sum(nil)) != p.Oid {
		return errors.New("invalid lfs size or oid")
	}
	return nil
}

func (c *gitHTTPComponentImpl) recordLFSUpload(ctx context.Context, repoID int64, p types.Pointer) error {
	_, err := c.lfsMetaObjectStore.UpdateOrCreate(ctx, database.LfsMetaObject{
		RepositoryID: repoID, Oid: p.Oid, Size: p.Size, Existing: true,
	})
	return err
}

// Direct S3 and multipart uploads must prove ownership independently for every
// legacy repository before their bytes can be promoted to the shared key.
func lfsIncomingKey(repo *database.Repository, oid string) string {
	if repo.Migrated {
		return common.BuildLfsPath(repo.ID, oid, true)
	}
	return fmt.Sprintf("lfs-incoming/%d/%s", repo.ID, oid)
}

func (c *gitHTTPComponentImpl) LfsVerify(ctx context.Context, req types.VerifyRequest, p types.Pointer) error {
	if !p.Valid() {
		return errors.New("invalid lfs pointer")
	}
	if err := c.lfsCheckAccess(ctx, types.BatchRequest{
		Operation: types.LFSBatchUpload, RepoType: req.RepoType, Namespace: req.Namespace,
		Name: req.Name, CurrentUser: req.CurrentUser,
	}); err != nil {
		return err
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return fmt.Errorf("find LFS repository: %w", err)
	}
	if !repo.Migrated {
		return c.verifyLegacyLFSUpload(ctx, repo, p)
	}
	if err := c.checkStoredLFSSize(ctx, repo, p); err != nil {
		return err
	}
	return c.recordLFSUpload(ctx, repo.ID, p)
}

func (c *gitHTTPComponentImpl) checkStoredLFSSize(ctx context.Context, repo *database.Repository, p types.Pointer) error {
	key := common.BuildLfsPath(repo.ID, p.Oid, repo.Migrated)
	info, err := c.s3Client.StatObject(ctx, c.config.S3.Bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return err
	}
	if info.Size != p.Size {
		return types.ErrSizeMismatch
	}
	return nil
}

func (c *gitHTTPComponentImpl) verifyLegacyLFSUpload(ctx context.Context, repo *database.Repository, p types.Pointer) error {
	key := lfsIncomingKey(repo, p.Oid)
	info, err := c.s3Client.StatObject(ctx, c.config.S3.Bucket, key, minio.StatObjectOptions{})
	if noSuchKey(err) {
		// A proxied PUT already recorded this repository's proof of possession.
		meta, lookupErr := c.lfsMetaObjectStore.FindByOID(ctx, repo.ID, p.Oid)
		if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
			return lookupErr
		}
		if meta == nil || !meta.Existing {
			return errorx.ErrLFSNotFound
		}
		if meta.Size != p.Size {
			return types.ErrSizeMismatch
		}
		return c.checkStoredLFSSize(ctx, repo, p)
	}
	if err != nil {
		return err
	}
	if info.Size != p.Size {
		return types.ErrSizeMismatch
	}
	body, err := c.s3Client.GetObject(ctx, c.config.S3.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return err
	}
	defer body.Close()
	if err := c.storeLFSUpload(ctx, repo, p, body); err != nil {
		return err
	}
	if err := c.recordLFSUpload(ctx, repo.ID, p); err != nil {
		return err
	}
	if err := c.s3Client.RemoveObject(ctx, c.config.S3.Bucket, key, minio.RemoveObjectOptions{}); err != nil {
		slog.WarnContext(ctx, "remove verified LFS upload", "key", key, "error", err)
	}
	return nil
}

func (c *gitHTTPComponentImpl) CreateLock(ctx context.Context, req types.LfsLockReq) (*database.LfsLock, error) {
	var (
		lock *database.LfsLock
	)
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, errorx.ErrUnauthorized
	}

	allowed, err := c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		slog.Error("Unable to check user write access:", slog.Any("error", err))
		return nil, err
	}

	if !allowed {
		return nil, errorx.ErrUnauthorized
	}
	lfsLock := database.LfsLock{
		Path:         req.Path,
		UserID:       user.ID,
		RepositoryID: repo.ID,
	}

	lock, err = c.lfsLockStore.FindByPath(ctx, lfsLock.RepositoryID, lfsLock.Path)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			lock, err = c.lfsLockStore.Create(ctx, lfsLock)
			if err != nil {
				return nil, errorx.ErrAlreadyExists
			}
			return lock, nil
		}
		return lock, fmt.Errorf("failed to find lfs lock, error: %w", err)
	}

	return lock, errorx.ErrAlreadyExists
}

func (c *gitHTTPComponentImpl) ListLocks(ctx context.Context, req types.ListLFSLockReq) (*types.LFSLockList, error) {
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	_, err = c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, errorx.ErrUnauthorized
	}

	allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		slog.Error("Unable to check user write access:", slog.Any("error", err))
		return nil, err
	}

	if !allowed {
		return nil, errorx.ErrUnauthorized
	}

	if req.ID != 0 {
		l, err := c.lfsLockStore.FindByID(ctx, req.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return buildLFSLockList([]database.LfsLock{}), nil
			}
			return buildLFSLockList([]database.LfsLock{}), err
		}
		if l.RepositoryID != repo.ID {
			return buildLFSLockList([]database.LfsLock{}), nil
		}
		return buildLFSLockList([]database.LfsLock{*l}), nil
	}

	if req.Path != "" {
		l, err := c.lfsLockStore.FindByPath(ctx, repo.ID, req.Path)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return buildLFSLockList([]database.LfsLock{}), nil
			}
			return buildLFSLockList([]database.LfsLock{}), err
		}
		return buildLFSLockList([]database.LfsLock{*l}), nil
	}

	// the cursor is 0-based while the store pages are 1-based
	locks, err := c.lfsLockStore.FindByRepoID(ctx, repo.ID, req.Cursor+1, req.Limit)
	if err != nil {
		return buildLFSLockList([]database.LfsLock{}), err
	}

	next := ""
	if req.Limit > 0 && len(locks) == req.Limit {
		next = strconv.Itoa(req.Cursor + 1)
	}
	res := buildLFSLockList(locks)
	res.Next = next

	return res, nil
}

func (c *gitHTTPComponentImpl) UnLock(ctx context.Context, req types.UnlockLFSReq) (*database.LfsLock, error) {
	var (
		lock *database.LfsLock
		err  error
	)
	_, err = c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, errorx.ErrUnauthorized
	}

	allowed, err := c.repoComponent.AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		slog.Error("Unable to check user write access:", slog.Any("error", err))
		return nil, err
	}

	if !allowed {
		return nil, errorx.ErrUnauthorized
	}

	lock, err = c.lfsLockStore.FindByID(ctx, req.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrNotFound
		}
		return nil, err
	}

	if !req.Force && lock.UserID != user.ID {
		return nil, errorx.ErrForbidden
	}
	err = c.lfsLockStore.RemoveByID(ctx, req.ID)
	if err != nil {
		return nil, err
	}

	return lock, nil
}

func (c *gitHTTPComponentImpl) VerifyLock(ctx context.Context, req types.VerifyLFSLockReq) (*types.LFSLockListVerify, error) {
	var (
		ourLocks   []*types.LFSLock
		theirLocks []*types.LFSLock
		res        types.LFSLockListVerify
	)
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}

	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, errorx.ErrUnauthorized
	}

	allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		slog.Error("Unable to check user write access:", slog.Any("error", err))
		return nil, err
	}

	if !allowed {
		return nil, errorx.ErrUnauthorized
	}

	// the cursor is 0-based while the store pages are 1-based
	locks, err := c.lfsLockStore.FindByRepoID(ctx, repo.ID, req.Cursor+1, req.Limit)
	if err != nil {
		return &types.LFSLockListVerify{}, err
	}

	next := ""
	if req.Limit > 0 && len(locks) == req.Limit {
		next = strconv.Itoa(req.Cursor + 1)
	}
	res.Next = next

	for _, l := range locks {
		lo := &types.LFSLock{
			ID:       strconv.FormatInt(l.ID, 10),
			Path:     l.Path,
			LockedAt: l.CreatedAt,
			Owner: &types.LFSLockOwner{
				Name: l.User.Username,
			},
		}
		if l.UserID == user.ID {
			ourLocks = append(ourLocks, lo)
		} else {
			theirLocks = append(theirLocks, lo)
		}
	}
	res.Ours = ourLocks
	res.Theirs = theirLocks

	return &res, nil
}

func requireLFSDownloadMeta(ctx context.Context, store database.LfsMetaObjectStore, repo *database.Repository, oid string) error {
	meta, err := store.FindByOID(ctx, repo.ID, oid)
	if errors.Is(err, sql.ErrNoRows) {
		return errorx.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup repository LFS object: %w", err)
	}
	if meta == nil || (!repo.Migrated && !meta.Existing) {
		return errorx.ErrNotFound
	}
	return nil
}

func (c *gitHTTPComponentImpl) LfsDownload(ctx context.Context, req types.DownloadRequest) (*url.URL, error) {
	pointer := types.Pointer{Oid: req.Oid}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find repo, error: %w", err)
	}
	allowed, err := c.repoComponent.AllowReadAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("failed to check allowed, error: %w", err)
	}

	if !allowed {
		return nil, errors.New("you have no permission to access this repo")
	}

	if !pointer.Valid() {
		return nil, errorx.ErrNotFound
	}
	if err := requireLFSDownloadMeta(ctx, c.lfsMetaObjectStore, repo, pointer.Oid); err != nil {
		return nil, err
	}
	objectKey := common.BuildLfsPath(repo.ID, pointer.Oid, repo.Migrated)

	reqParams := make(url.Values)
	if req.SaveAs != "" {
		// allow rename when download through content-disposition header
		reqParams.Set("response-content-disposition", fmt.Sprintf("attachment;filename=%s", req.SaveAs))
	}
	signedUrl, err := c.s3Client.PresignedGetObject(ctx, c.config.S3.Bucket, objectKey, types.OssFileExpire, reqParams)
	if err != nil {
		return nil, err
	}
	return signedUrl, nil
}

// objectStoreUploadHeaders keeps platform credentials out of presigned S3
// requests without changing the headers used by the platform's verify action.
func objectStoreUploadHeaders(header map[string]any) map[string]any {
	filtered := make(map[string]any, len(header))
	for key, value := range header {
		if !strings.EqualFold(key, "Authorization") {
			filtered[key] = value
		}
	}
	return filtered
}

// buildUploadLink presigns a direct S3 upload for the incoming object key when
// validation is skipped, and keeps platform credentials out of the presigned
// request headers; the API endpoint fallback still receives the full headers.
func (c *gitHTTPComponentImpl) buildUploadLink(ctx context.Context, req types.BatchRequest, pointer types.Pointer, objectKey string, header map[string]any) *types.Link {
	link := &types.Link{
		Href:   c.config.APIServer.PublicDomain + "/" + path.Join(fmt.Sprintf("%ss", req.RepoType), url.PathEscape(req.Namespace), url.PathEscape(req.Name+".git"), "info/lfs/objects", url.PathEscape(pointer.Oid), strconv.FormatInt(pointer.Size, 10)),
		Header: header,
	}
	if !c.config.Git.SkipLfsFileValidation {
		return link
	}
	digest, _ := hex.DecodeString(pointer.Oid)
	encodedOid := base64.StdEncoding.EncodeToString(digest)
	reqHeader := make(url.Values)
	reqHeader.Add("X-Amz-Checksum-SHA256", encodedOid)
	reqHeader.Add("X-Amz-Checksum-Algorithm", "SHA256")
	u, err := c.s3Client.PresignHeader(
		ctx,
		http.MethodPut,
		c.config.S3.Bucket,
		objectKey,
		types.OssFileExpire,
		reqHeader, nil)
	if err != nil {
		return link
	}
	return &types.Link{Href: u.String(), Header: objectStoreUploadHeaders(header)}
}

func (c *gitHTTPComponentImpl) buildVerifyLink(req types.BatchRequest) string {
	return c.config.APIServer.PublicDomain + "/" + path.Join(fmt.Sprintf("%ss", req.RepoType), url.PathEscape(req.Namespace), url.PathEscape(req.Name+".git"), "info/lfs/verify")
}

func (c *gitHTTPComponentImpl) buildMultipartUploadLink(ctx context.Context, requestedID, objectKey string, pointer types.Pointer, header map[string]any) (*types.Link, error) {
	var (
		resp     types.Link
		uploadID string
	)
	var err error
	chunSize := calculatePartSize(pointer.Size, c.config.Git.MinMultipartSize)

	if requestedID == "" {
		uploadID, err = c.s3Core.NewMultipartUpload(ctx, c.config.S3.Bucket, objectKey, minio.PutObjectOptions{
			PartSize: uint64(chunSize),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to initialize multipart upload: %w", err)
		}
	} else {
		uploadID = requestedID
	}
	partNumber := 1
	resp.Href = c.generateSignedCompleteURL(objectKey, uploadID)
	resp.Header = make(map[string]any)
	resp.Header["chunk_size"] = strconv.FormatInt(chunSize, 10)
	header = objectStoreUploadHeaders(header)
	for totalSize := pointer.Size; totalSize > 0; totalSize -= chunSize {
		reqHeader := make(url.Values)
		for k, v := range header {
			if strVal, ok := v.(string); ok {
				reqHeader.Set(k, strVal)
			}
		}
		reqHeader.Set("uploadId", uploadID)
		reqHeader.Set("partNumber", strconv.Itoa(partNumber))
		u, err := c.s3Client.PresignHeader(
			ctx,
			http.MethodPut,
			c.config.S3.Bucket,
			objectKey,
			types.OssFileExpire, reqHeader, nil)
		if err != nil {
			return nil, err
		}
		resp.Header[strconv.Itoa(partNumber)] = u.String()

		partNumber++
	}

	return &resp, nil
}

func (c *gitHTTPComponentImpl) CompleteMultipartUpload(ctx context.Context, req types.CompleteMultipartUploadReq, bodyReq types.CompleteMultipartUploadBody) (int, error) {
	code := http.StatusOK
	isValid := c.isValidCompleteUploadSignature(req.ObjectKey, req.UploadID, req.ExpiresAt, req.Signature)
	if !isValid {
		return code, errors.New("invalid signature")
	}
	var parts []minio.CompletePart
	for _, part := range bodyReq.Parts {
		parts = append(parts, minio.CompletePart{ETag: part.Etag, PartNumber: part.PartNumber})
	}
	_, err := c.s3Core.CompleteMultipartUpload(ctx, c.config.S3.Bucket, req.ObjectKey, req.UploadID, parts, minio.PutObjectOptions{
		AutoChecksum: minio.ChecksumSHA256,
	})
	if err != nil {
		if minioErr, ok := err.(minio.ErrorResponse); ok {
			code = minioErr.StatusCode
		} else {
			code = http.StatusInternalServerError
		}
		return code, fmt.Errorf("complete multipart upload failed: %v", err)
	}
	return code, nil
}

func (c *gitHTTPComponentImpl) generateSignedCompleteURL(objectKey, uploadID string) string {
	expiresAt := time.Now().Add(types.OssFileExpire).UTC().Format(time.RFC3339)
	toSign := fmt.Sprintf("%s:%s:%s", objectKey, uploadID, expiresAt)
	mac := hmac.New(sha256.New, []byte(c.config.Git.SignatureSecertKey))
	mac.Write([]byte(toSign))
	signature := hex.EncodeToString(mac.Sum(nil))

	params := url.Values{}
	params.Set("objectKey", objectKey)
	params.Set("uploadId", uploadID)
	params.Set("expiresAt", expiresAt)
	params.Set("signature", signature)

	return fmt.Sprintf("%s/api/v1/complete_multipart?%s", c.config.APIServer.PublicDomain, params.Encode())
}

func (c *gitHTTPComponentImpl) isValidCompleteUploadSignature(objectKey, uploadID, expiresAt string, providedSign string) bool {
	parsedTime, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil || time.Now().After(parsedTime) {
		return false
	}

	toSign := fmt.Sprintf("%s:%s:%s", objectKey, uploadID, expiresAt)
	mac := hmac.New(sha256.New, []byte(c.config.Git.SignatureSecertKey))
	mac.Write([]byte(toSign))
	expectedSign := hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expectedSign), []byte(providedSign))
}

func buildLFSLockList(lfsLocks []database.LfsLock) *types.LFSLockList {
	if len(lfsLocks) == 0 {
		return &types.LFSLockList{
			Locks: []*types.LFSLock{},
		}
	}

	var locks []*types.LFSLock
	for _, l := range lfsLocks {
		locks = append(locks, &types.LFSLock{
			ID:       strconv.FormatInt(l.ID, 10),
			Path:     l.Path,
			LockedAt: l.CreatedAt,
			Owner: &types.LFSLockOwner{
				Name: l.User.Username,
			},
		})
	}
	return &types.LFSLockList{
		Locks: locks,
	}
}

func largeFileWithoutMultipart(req types.BatchRequest, pointer types.Pointer) bool {
	if req.Operation == "upload" &&
		pointer.Size > lfsFileNonMultipartSize &&
		!slices.Contains(req.Transfers, "multipart") {
		return true
	}
	return false
}

func calculatePartSize(fileSize int64, minSize int64) int64 {
	partSize := fileSize / maxPartNum
	if fileSize%maxPartNum != 0 {
		partSize++
	}
	if partSize < minSize {
		partSize = minSize
	}
	return partSize
}
