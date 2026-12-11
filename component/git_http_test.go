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
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/sha256-simd"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestGitHTTPComponent_InfoRefs(t *testing.T) {

	cases := []struct {
		rpc     string
		private bool
	}{
		{"foo", true},
		{"git-receive-pack", false},
		{"foo", false},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			ctx := context.TODO()
			gc := initializeTestGitHTTPComponent(ctx, t)

			gc.mocks.stores.RepoMock().EXPECT().FindByPath(
				ctx, types.ModelRepo, "ns", "n",
			).Return(&database.Repository{
				ID:      1,
				Private: c.private,
			}, nil)

			gc.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(1)).Return(&database.Mirror{
				CurrentTask: &database.MirrorTask{
					Status: types.MirrorLfsSyncFinished,
				},
			}, nil)

			if c.rpc == "git-receive-pack" {
				gc.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(true, nil)
			}
			if c.private {
				gc.mocks.components.repo.EXPECT().AllowReadAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(true, nil)
			}

			gc.mocks.gitServer.EXPECT().InfoRefsResponse(ctx, gitserver.InfoRefsReq{
				RepoID:      1,
				Namespace:   "ns",
				Name:        "n",
				Rpc:         c.rpc,
				RepoType:    types.ModelRepo,
				GitProtocol: "",
			}).Return(nil, nil)

			r, err := gc.InfoRefs(ctx, types.InfoRefsReq{
				Namespace:   "ns",
				Name:        "n",
				Rpc:         c.rpc,
				RepoType:    types.ModelRepo,
				CurrentUser: "user",
			})
			require.Nil(t, err)
			require.Equal(t, nil, r)

		})
	}

}

func TestGitHTTPComponent_GitUploadPack(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	repo := &database.Repository{
		ID: 7, Private: true,
	}

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(repo, nil)

	gc.mocks.stores.RepoMock().EXPECT().UpdateRepoCloneDownloads(
		ctx, repo, mock.MatchedBy(func(t time.Time) bool {
			now := time.Now()
			return t.After(now.Add(-2*time.Second)) && t.Before(now.Add(2*time.Second))
		}), int64(1),
	).Return(nil)
	gc.mocks.components.repo.EXPECT().AllowReadAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(true, nil)
	gc.mocks.gitServer.EXPECT().UploadPack(ctx, gitserver.UploadPackReq{
		RepoID:    7,
		Namespace: "ns",
		Name:      "n",
		Request:   nil,
		RepoType:  types.ModelRepo,
	}).Return(nil)
	err := gc.GitUploadPack(ctx, types.GitUploadPackReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
	})
	require.Nil(t, err)

}

func TestGitHTTPComponent_GitReceivePack(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID: 7, Private: true,
	}, nil)
	gc.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(true, nil)
	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.gitServer.EXPECT().ReceivePack(ctx, gitserver.UploadPackReq{
		RepoID:    7,
		Namespace: "ns",
		Name:      "n",
		Request:   nil,
		RepoType:  types.ModelRepo,
	}).Return(nil)
	err := gc.GitReceivePack(ctx, types.GitUploadPackReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
	})
	require.Nil(t, err)

}

func TestGitHTTPComponent_Batch(t *testing.T) {
	existOID := "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e"
	notExistOID := "c39e7f5f1d61fa58ec6dbcd3b60a50870c577f0988d7c080fc88d1b460e7f5f1"
	cases := []struct {
		name           string
		hasReadAccess  bool
		hasWriteAccess bool
		operation      types.LFSBatchOperation
		exist          bool
		err            error
		readAccessErr  error
		resp           *types.BatchResponse
		noUser         bool
	}{
		{
			name:          "download success",
			hasReadAccess: true,
			operation:     types.LFSBatchDownload,
			exist:         true,
			resp: &types.BatchResponse{
				Objects: []*types.ObjectResponse{
					{
						Pointer: types.Pointer{Oid: existOID, Size: 100},
						Actions: map[string]*types.Link{
							"download": {
								Href:   "http://foo.com/bar",
								Header: map[string]any{},
							},
						},
					},
				},
			},
		},
		{
			name:      "download no read access, no write access",
			operation: types.LFSBatchDownload,
			exist:     true,
			err:       errorx.ErrNotFound,
		},
		{
			name:           "download no read access, has write access",
			operation:      types.LFSBatchDownload,
			exist:          true,
			hasWriteAccess: true,
			err:            errorx.ErrNotFound,
		},
		{
			name:          "download file not exist",
			operation:     types.LFSBatchDownload,
			exist:         false,
			hasReadAccess: true,
			resp: &types.BatchResponse{
				Objects: []*types.ObjectResponse{
					{
						Error: &types.ObjectError{
							Code:    404,
							Message: "Object does not exist",
						},
					},
				},
			},
		},
		{
			name:           "upload success",
			operation:      types.LFSBatchUpload,
			hasWriteAccess: true,
			resp: &types.BatchResponse{
				Transfer: "basic",
				Objects: []*types.ObjectResponse{
					{
						Pointer: types.Pointer{Oid: notExistOID, Size: 100},
						Actions: map[string]*types.Link{
							"upload": {
								Href:   "https://foo.com/models/ns/n.git/info/lfs/objects/" + notExistOID + "/100",
								Header: map[string]any{},
							},
							"verify": {
								Href: "https://foo.com/models/ns/n.git/info/lfs/verify",
								Header: map[string]any{
									"Accept": "application/vnd.git-lfs+json",
								},
							},
						},
					},
				},
			},
		},
		{
			name:      "upload no read access, no write access",
			operation: types.LFSBatchUpload,
			err:       errorx.ErrNotFound,
		},
		{
			name:          "upload has read access, no write access",
			operation:     types.LFSBatchUpload,
			hasReadAccess: true,
			err:           errorx.ErrForbidden,
		},
		{
			name:           "upload file exist",
			operation:      types.LFSBatchUpload,
			hasWriteAccess: true,
			exist:          true,
			resp: &types.BatchResponse{
				Transfer: "basic",
				Objects: []*types.ObjectResponse{
					{
						Pointer: types.Pointer{Oid: existOID, Size: 100},
						Actions: map[string]*types.Link{
							"upload": {
								Href:   "https://foo.com/models/ns/n.git/info/lfs/objects/" + existOID + "/100",
								Header: map[string]any{},
							},
							"verify": {
								Href: "https://foo.com/models/ns/n.git/info/lfs/verify",
								Header: map[string]any{
									"Accept": "application/vnd.git-lfs+json",
								},
							},
						},
					},
				},
			},
		},
		{
			name:      "upload and current user empty, 401",
			operation: types.LFSBatchUpload,
			err:       errorx.ErrUnauthorized,
			noUser:    true,
		},
		{
			name:          "download and current user empty, 401",
			operation:     types.LFSBatchDownload,
			err:           errorx.ErrUnauthorized,
			readAccessErr: errorx.ErrUserNotFound,
			noUser:        true,
		},
		{
			name:          "download and user not found",
			operation:     types.LFSBatchDownload,
			err:           errorx.ErrUserNotFound,
			readAccessErr: errorx.ErrUserNotFound,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.TODO()
			gc := initializeTestGitHTTPComponent(ctx, t)
			oid := existOID
			if !c.exist {
				oid = notExistOID
			}
			path := path.Join(oid[0:2], oid[2:4], oid[4:])
			user := "user"
			if c.noUser {
				user = ""
			}

			gc.mocks.stores.RepoMock().EXPECT().FindByPath(
				ctx, types.ModelRepo, "ns", "n",
			).Return(&database.Repository{
				ID:      123,
				Private: true,
			}, nil).Maybe()

			gc.mocks.components.repo.EXPECT().AllowReadAccess(
				ctx, types.ModelRepo, "ns", "n", user,
			).Return(c.hasReadAccess, c.readAccessErr).Maybe()
			gc.mocks.components.repo.EXPECT().AllowWriteAccess(
				ctx, types.ModelRepo, "ns", "n", user,
			).Return(c.hasWriteAccess, nil).Maybe()
			gc.mocks.stores.LfsMetaObjectMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(
				[]database.LfsMetaObject{
					{Oid: existOID, Existing: true},
					{Oid: notExistOID, Existing: false},
				}, nil,
			).Maybe()
			if c.operation == types.LFSBatchDownload {
				reqParams := make(url.Values)
				url := &url.URL{Scheme: "http", Host: "foo.com", Path: "bar"}
				gc.mocks.s3Client.EXPECT().PresignedGetObject(
					ctx, gc.config.S3.Bucket, "lfs/"+path, types.OssFileExpire, reqParams,
				).Return(url, nil).Maybe()
			}

			resp, err := gc.LFSBatch(ctx, types.BatchRequest{
				Operation:   c.operation,
				Namespace:   "ns",
				Name:        "n",
				RepoType:    types.ModelRepo,
				CurrentUser: user,
				Objects: []types.Pointer{
					{Oid: oid, Size: 100},
				},
			})
			if err != nil {
				require.ErrorIs(t, err, c.err)
			} else {
				require.Equal(t, c.resp, resp)
			}
		})
	}
}

func TestGitHTTPComponent_BatchMultipart(t *testing.T) {
	for _, migrated := range []bool{false, true} {
		t.Run(fmt.Sprint("migrated=", migrated), func(t *testing.T) {
			ctx := context.TODO()
			gc := initializeTestGitHTTPComponent(ctx, t)
			oid := "3c7ce6cd03018d584e3f52543d1263aeec16945b071fc8d7bceccd6e658b120a"
			user := "user"
			gc.config.Git.MinMultipartSize = 16 * 1024 * 1024

			gc.mocks.stores.RepoMock().EXPECT().FindByPath(
				ctx, types.ModelRepo, "ns", "n",
			).Return(&database.Repository{
				ID:       123,
				Private:  true,
				Migrated: migrated,
			}, nil).Maybe()

			gc.mocks.components.repo.EXPECT().AllowWriteAccess(
				ctx, types.ModelRepo, "ns", "n", user,
			).Return(true, nil)
			u := &url.URL{Scheme: "http", Host: "url", Path: "/path"}
			key := lfsIncomingKey(&database.Repository{ID: 123, Migrated: migrated}, oid)
			if !migrated {
				require.Equal(t, "lfs-incoming/123/"+oid, key)
			}
			gc.mocks.s3Core.EXPECT().NewMultipartUpload(ctx, mock.Anything, key, mock.Anything).Return("uploadId", nil)
			gc.mocks.s3Client.EXPECT().PresignHeader(ctx, http.MethodPut, mock.Anything, key, mock.Anything, mock.Anything, mock.Anything).Return(u, nil)

			resp, err := gc.LFSBatch(ctx, types.BatchRequest{
				Operation:   types.LFSBatchUpload,
				Namespace:   "ns",
				Name:        "n",
				RepoType:    types.ModelRepo,
				CurrentUser: user,
				Transfers:   []string{"multipart"},
				Objects: []types.Pointer{
					{Oid: oid, Size: 100},
				},
			})
			require.Nil(t, err)
			pointer := types.Pointer{
				Oid:  oid,
				Size: 100,
			}

			respE := &types.BatchResponse{
				Transfer: "multipart",
				Objects: []*types.ObjectResponse{
					{
						Pointer: pointer,
						Actions: map[string]*types.Link{
							"upload": {
								Href: "abc",
								Header: map[string]any{
									"1":          "http://url/path",
									"chunk_size": strconv.Itoa(16 * 1024 * 1024),
								},
							},
							"verify": {
								Href: "https://foo.com/models/ns/n.git/info/lfs/verify",
								Header: map[string]any{
									"Accept": "application/vnd.git-lfs+json",
								},
							},
						},
					},
				},
			}
			require.Equal(t, respE.Transfer, resp.Transfer)
			require.Equal(t, respE.Objects[0].Pointer, resp.Objects[0].Pointer)
			require.Equal(t, respE.Objects[0].Actions["upload"].Header, resp.Objects[0].Actions["upload"].Header)
			require.Equal(t, respE.Objects[0].Actions["verify"], resp.Objects[0].Actions["verify"])
			u, err = url.Parse(resp.Objects[0].Actions["upload"].Href)
			require.NoError(t, err)
			require.Equal(t, key, u.Query().Get("objectKey"))
		})
	}
}

func TestGitHTTPComponent_BatchUploadAuthorization(t *testing.T) {
	const authorization = "Bearer platform-token"
	cases := []struct {
		name       string
		direct     bool
		uploadURL  string
		presignErr error
	}{
		{name: "proxy"},
		{name: "JDCloud", direct: true, uploadURL: "https://bucket.s3.cn-north-1.jdcloud-oss.com/object?X-Amz-Signature=signed"},
		{name: "AWS", direct: true, uploadURL: "https://bucket.s3.amazonaws.com/object?X-Amz-Signature=signed"},
		{name: "MinIO", direct: true, uploadURL: "http://minio:9000/bucket/object?X-Amz-Signature=signed"},
		{name: "custom domain", direct: true, uploadURL: "https://storage.example.com/object?X-Amz-Signature=signed"},
		{name: "same origin", direct: true, uploadURL: "https://foo.com/storage/object?X-Amz-Signature=signed"},
		{name: "presign fallback", direct: true, presignErr: errors.New("presign failed")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			gc := initializeTestGitHTTPComponent(ctx, t)
			gc.config.Git.SkipLfsFileValidation = tc.direct
			pointer := types.Pointer{Oid: "c39e7f5f1d61fa58ec6dbcd3b60a50870c577f0988d7c080fc88d1b460e7f5f1", Size: 100}
			gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 123}, nil)
			gc.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, types.ModelRepo, "ns", "n", "user").Return(true, nil).Once()
			if tc.direct {
				u, err := url.Parse(tc.uploadURL)
				require.NoError(t, err)
				digest, _ := hex.DecodeString(pointer.Oid)
				gc.mocks.s3Client.EXPECT().PresignHeader(ctx, http.MethodPut, gc.config.S3.Bucket, mock.Anything, types.OssFileExpire, url.Values{
					"X-Amz-Checksum-SHA256":    {base64.StdEncoding.EncodeToString(digest)},
					"X-Amz-Checksum-Algorithm": {"SHA256"},
				}, http.Header(nil)).Return(u, tc.presignErr).Once()
			}
			resp, err := gc.LFSBatch(ctx, types.BatchRequest{
				Operation: types.LFSBatchUpload, Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
				CurrentUser: "user", Authorization: authorization, Objects: []types.Pointer{pointer},
			})
			require.NoError(t, err)
			require.Equal(t, "basic", resp.Transfer)
			require.Len(t, resp.Objects, 1)
			upload := resp.Objects[0].Actions["upload"]
			if tc.direct && tc.presignErr == nil {
				require.Equal(t, tc.uploadURL, upload.Href)
				require.Empty(t, upload.Header)
			} else {
				require.Equal(t, "https://foo.com/models/ns/n.git/info/lfs/objects/"+pointer.Oid+"/100", upload.Href)
				require.Equal(t, map[string]any{"Authorization": authorization}, upload.Header)
			}
			require.Equal(t, &types.Link{
				Href:   "https://foo.com/models/ns/n.git/info/lfs/verify",
				Header: map[string]any{"Authorization": authorization, "Accept": types.LfsMediaType},
			}, resp.Objects[0].Actions["verify"])
		})
	}
}

func TestObjectStoreUploadHeaders(t *testing.T) {
	cases := []struct {
		name   string
		header map[string]any
		want   map[string]any
	}{
		{name: "nil", want: map[string]any{}},
		{name: "empty", header: map[string]any{}, want: map[string]any{}},
		{
			name: "platform auth is case insensitive",
			header: map[string]any{
				"Authorization": "Bearer token", "authorization": "Basic token", "AUTHORIZATION": "another token",
				"Content-Type": "application/octet-stream", "X-Amz-Checksum-Sha256": "checksum", "chunk_size": 1024,
			},
			want: map[string]any{"Content-Type": "application/octet-stream", "X-Amz-Checksum-Sha256": "checksum", "chunk_size": 1024},
		},
		{name: "no auth", header: map[string]any{"Content-Type": "application/octet-stream"}, want: map[string]any{"Content-Type": "application/octet-stream"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := maps.Clone(tc.header)
			filtered := objectStoreUploadHeaders(tc.header)
			require.Equal(t, tc.want, filtered)
			filtered["Content-Type"] = "changed"
			require.Equal(t, original, tc.header)
		})
	}
}

func TestGitHTTPComponent_MultipartResumeHeaders(t *testing.T) {
	ctx := context.Background()
	gc := initializeTestGitHTTPComponent(ctx, t)
	gc.config.Git.MinMultipartSize = 16 * 1024 * 1024
	presignErr := errors.New("presign failed")
	gc.mocks.s3Client.EXPECT().PresignHeader(ctx, http.MethodPut, gc.config.S3.Bucket, mock.Anything, types.OssFileExpire, url.Values{
		"uploadId": {"existing-upload"}, "partNumber": {"1"}, "Content-Type": {"application/octet-stream"},
	}, http.Header(nil)).Return(nil, presignErr).Once()
	header := map[string]any{"authorization": "Bearer platform-token", "Content-Type": "application/octet-stream"}
	original := maps.Clone(header)
	objectKey := lfsIncomingKey(&database.Repository{ID: 123}, "c39e7f5f1d61fa58ec6dbcd3b60a50870c577f0988d7c080fc88d1b460e7f5f1")
	link, err := gc.buildMultipartUploadLink(ctx, "existing-upload", objectKey, types.Pointer{Oid: "c39e7f5f1d61fa58ec6dbcd3b60a50870c577f0988d7c080fc88d1b460e7f5f1", Size: 100}, header)
	require.ErrorIs(t, err, presignErr)
	require.Nil(t, link)
	require.Equal(t, original, header)
}

func TestGitHTTPComponent_LfsUpload(t *testing.T) {

	for _, exist := range []bool{false, true} {
		t.Run(fmt.Sprintf("exist %v", exist), func(t *testing.T) {
			ctx := context.TODO()
			gc := initializeTestGitHTTPComponent(ctx, t)

			rc := io.NopCloser(&io.LimitedReader{})
			oid := "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e"
			var size int64 = 100
			if exist {
				oid = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
				size = 0
			}
			gc.mocks.stores.RepoMock().EXPECT().FindByPath(
				ctx, types.ModelRepo, "ns", "n",
			).Return(&database.Repository{
				ID:      123,
				Private: true,
			}, nil)
			if exist {
				gc.mocks.s3Client.EXPECT().StatObject(
					ctx, gc.config.S3.Bucket,
					"lfs/e3/b0/c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
					minio.StatObjectOptions{},
				).Return(
					minio.ObjectInfo{Size: size}, nil,
				)
			} else {
				gc.mocks.s3Client.EXPECT().StatObject(
					ctx, gc.config.S3.Bucket,
					"lfs/a3/f8/e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e",
					minio.StatObjectOptions{},
				).Return(
					minio.ObjectInfo{Size: 100}, os.ErrNotExist,
				)
			}
			gc.mocks.components.repo.EXPECT().AllowWriteAccess(
				ctx, types.ModelRepo, "ns", "n", "user",
			).Return(true, nil)

			if !exist {
				gc.mocks.s3Client.EXPECT().UploadAndValidate(
					ctx, gc.config.S3.Bucket,
					"lfs/a3/f8/e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e",
					rc, int64(100)).Return(minio.UploadInfo{Size: 100}, nil)

			}

			gc.mocks.stores.LfsMetaObjectMock().EXPECT().UpdateOrCreate(ctx, database.LfsMetaObject{RepositoryID: 123, Oid: oid, Size: size, Existing: true}).Return(nil, nil).Once()
			err := gc.LfsUpload(ctx, rc, types.UploadRequest{
				Oid:         oid,
				Size:        size,
				CurrentUser: "user",
				Namespace:   "ns",
				Name:        "n",
				RepoType:    types.ModelRepo,
			})
			require.Nil(t, err)
		})
	}

	t.Run("exist but sha256 not match", func(t *testing.T) {
		ctx := context.TODO()
		gc := initializeTestGitHTTPComponent(ctx, t)

		rc := io.NopCloser(&io.LimitedReader{})
		oid := "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e"
		var size int64

		gc.mocks.stores.RepoMock().EXPECT().FindByPath(
			ctx, types.ModelRepo, "ns", "n",
		).Return(&database.Repository{
			ID:      123,
			Private: true,
		}, nil)
		gc.mocks.s3Client.EXPECT().StatObject(
			ctx, gc.config.S3.Bucket,
			"lfs/a3/f8/e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e",
			minio.StatObjectOptions{},
		).Return(
			minio.ObjectInfo{Size: size}, nil,
		)
		gc.mocks.components.repo.EXPECT().AllowWriteAccess(
			ctx, types.ModelRepo, "ns", "n", "user",
		).Return(true, nil)

		err := gc.LfsUpload(ctx, rc, types.UploadRequest{
			Oid:         oid,
			Size:        size,
			CurrentUser: "user",
			Namespace:   "ns",
			Name:        "n",
			RepoType:    types.ModelRepo,
		})
		require.Equal(t, "invalid lfs size or oid", err.Error())
	})

}

func TestGitHTTPComponent_LfsVerify(t *testing.T) {
	ctx := context.Background()
	p := types.Pointer{Oid: "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e", Size: 100}
	req := types.VerifyRequest{Namespace: "ns", Name: "n", RepoType: types.ModelRepo, CurrentUser: "writer"}
	for _, tc := range []struct {
		name            string
		migrated, owned bool
		wantErr         error
	}{
		{"foreign shared object", false, false, errorx.ErrLFSNotFound},
		{"verified legacy upload", false, true, nil},
		{"repository scoped upload", true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gc := initializeTestGitHTTPComponent(ctx, t)
			repo := &database.Repository{ID: 1, Migrated: tc.migrated}
			store := gc.mocks.stores.LfsMetaObjectMock().EXPECT()
			gc.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser).Return(true, nil).Once()
			gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(repo, nil).Once()
			meta := database.LfsMetaObject{RepositoryID: 1, Oid: p.Oid, Size: p.Size, Existing: true}
			switch {
			case tc.migrated:
				gc.mocks.s3Client.EXPECT().StatObject(ctx, gc.config.S3.Bucket, lfsIncomingKey(repo, p.Oid), minio.StatObjectOptions{}).Return(minio.ObjectInfo{Size: p.Size}, nil)
				store.UpdateOrCreate(ctx, meta).Return(nil, nil).Once()
			case tc.owned:
				gc.mocks.s3Client.EXPECT().StatObject(ctx, gc.config.S3.Bucket, "lfs-incoming/1/"+p.Oid, minio.StatObjectOptions{}).Return(minio.ObjectInfo{}, os.ErrNotExist).Once()
				gc.mocks.s3Client.EXPECT().StatObject(ctx, gc.config.S3.Bucket, "lfs/"+p.Oid[:2]+"/"+p.Oid[2:4]+"/"+p.Oid[4:], minio.StatObjectOptions{}).Return(minio.ObjectInfo{Size: p.Size}, nil).Once()
				store.FindByOID(ctx, repo.ID, p.Oid).Return(&meta, nil).Once()
			default:
				store.FindByOID(ctx, repo.ID, p.Oid).Return(nil, sql.ErrNoRows).Once()
				gc.mocks.s3Client.EXPECT().StatObject(ctx, gc.config.S3.Bucket, "lfs-incoming/1/"+p.Oid, minio.StatObjectOptions{}).Return(minio.ObjectInfo{}, os.ErrNotExist).Once()
			}
			require.ErrorIs(t, gc.LfsVerify(ctx, req, p), tc.wantErr)
		})
	}
	gc := initializeTestGitHTTPComponent(ctx, t)
	req.CurrentUser = ""
	require.ErrorIs(t, gc.LfsVerify(ctx, req, p), errorx.ErrUnauthorized)
}

func TestLegacyDirectUploadVerifiesBytesBeforeAssociation(t *testing.T) {
	ctx := context.Background()
	content := "this repository has the bytes"
	p := types.Pointer{Oid: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), Size: int64(len(content))}
	repo := &database.Repository{ID: 7}
	key := lfsIncomingKey(repo, p.Oid)
	req := types.VerifyRequest{Namespace: "ns", Name: "repo", RepoType: types.ModelRepo, CurrentUser: "writer"}
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			gc := initializeTestGitHTTPComponent(ctx, t)
			gc.config.S3.Bucket = "test-bucket"
			svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/test-bucket/"+key {
					http.NotFound(w, r)
					return
				}
				data := content
				if !valid {
					data = strings.Repeat("x", len(data))
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Header().Set("Last-Modified", time.Unix(0, 0).UTC().Format(http.TimeFormat))
				_, _ = io.WriteString(w, data)
			}))
			defer svc.Close()
			client, err := minio.New(strings.TrimPrefix(svc.URL, "http://"), &minio.Options{Region: "us-east-1", BucketLookup: minio.BucketLookupPath})
			require.NoError(t, err)
			body, err := client.GetObject(ctx, gc.config.S3.Bucket, key, minio.GetObjectOptions{})
			require.NoError(t, err)
			gc.mocks.components.repo.EXPECT().AllowWriteAccess(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser).Return(true, nil)
			gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(repo, nil)
			store := gc.mocks.stores.LfsMetaObjectMock().EXPECT()

			s3 := gc.mocks.s3Client.EXPECT()
			s3.StatObject(ctx, "test-bucket", key, minio.StatObjectOptions{}).Return(minio.ObjectInfo{Size: p.Size}, nil)
			s3.GetObject(ctx, "test-bucket", key, minio.GetObjectOptions{}).Return(body, nil)
			s3.StatObject(ctx, "test-bucket", fmt.Sprintf("lfs/%s/%s/%s", p.Oid[:2], p.Oid[2:4], p.Oid[4:]), minio.StatObjectOptions{}).Return(minio.ObjectInfo{Size: p.Size}, nil)
			if valid {
				store.UpdateOrCreate(ctx, database.LfsMetaObject{RepositoryID: repo.ID, Oid: p.Oid, Size: p.Size, Existing: true}).Return(nil, nil).Once()
				s3.RemoveObject(ctx, "test-bucket", key, minio.RemoveObjectOptions{}).Return(nil)
				require.NoError(t, gc.LfsVerify(ctx, req, p))
			} else {
				require.ErrorContains(t, gc.LfsVerify(ctx, req, p), "invalid lfs size or oid")
			}
		})
	}
}

func TestGitHTTPComponent_CreateLock(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID:      123,
		Private: true,
	}, nil)

	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.components.repo.EXPECT().AllowWriteAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)
	lfslock := &database.LfsLock{Path: "path", RepositoryID: 123}
	gc.mocks.stores.LfsLockMock().EXPECT().FindByPath(ctx, int64(123), "path").Return(
		lfslock, sql.ErrNoRows,
	)
	gc.mocks.stores.LfsLockMock().EXPECT().Create(ctx, *lfslock).Return(lfslock, nil)

	l, err := gc.CreateLock(ctx, types.LfsLockReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
		Path:        "path",
	})
	require.Nil(t, err)
	require.Equal(t, lfslock, l)

}

func TestGitHTTPComponent_ListLocks(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID:      123,
		Private: true,
	}, nil)

	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.components.repo.EXPECT().AllowReadAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)

	gc.mocks.stores.LfsLockMock().EXPECT().FindByID(ctx, int64(123)).Return(
		&database.LfsLock{ID: 11, RepositoryID: 123}, nil,
	)
	gc.mocks.stores.LfsLockMock().EXPECT().FindByPath(ctx, int64(123), "foo/bar").Return(
		&database.LfsLock{ID: 12, RepositoryID: 123}, nil,
	)
	gc.mocks.stores.LfsLockMock().EXPECT().FindByRepoID(ctx, int64(123), 2, 10).Return(
		[]database.LfsLock{{ID: 13, RepositoryID: 123}}, nil,
	)

	req := types.ListLFSLockReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
		Cursor:      1,
		Limit:       10,
	}
	req1 := req
	req1.ID = 123
	ll, err := gc.ListLocks(ctx, req1)
	require.Nil(t, err)
	require.Equal(t, &types.LFSLockList{
		Locks: []*types.LFSLock{{ID: "11", Owner: &types.LFSLockOwner{}}},
	}, ll)
	req2 := req
	req2.Path = "foo/bar"
	ll, err = gc.ListLocks(ctx, req2)
	require.Nil(t, err)
	require.Equal(t, &types.LFSLockList{
		Locks: []*types.LFSLock{{ID: "12", Owner: &types.LFSLockOwner{}}},
	}, ll)
	ll, err = gc.ListLocks(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.LFSLockList{
		Locks: []*types.LFSLock{{ID: "13", Owner: &types.LFSLockOwner{}}},
	}, ll)
}

func TestGitHTTPComponent_ListLocks_CursorIsZeroBased(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{ID: 123, Private: true}, nil)
	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.components.repo.EXPECT().AllowReadAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)

	// the first request carries no cursor (0) and must be served as page 1
	gc.mocks.stores.LfsLockMock().EXPECT().FindByRepoID(ctx, int64(123), 1, 2).Return(
		[]database.LfsLock{{ID: 1, RepositoryID: 123}, {ID: 2, RepositoryID: 123}}, nil,
	)
	// the cursor returned by the first page must lead to page 2
	gc.mocks.stores.LfsLockMock().EXPECT().FindByRepoID(ctx, int64(123), 2, 2).Return(
		[]database.LfsLock{{ID: 3, RepositoryID: 123}}, nil,
	)

	req := types.ListLFSLockReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
		Cursor:      0,
		Limit:       2,
	}
	ll, err := gc.ListLocks(ctx, req)
	require.Nil(t, err)
	require.Len(t, ll.Locks, 2)
	require.Equal(t, "1", ll.Next)

	req.Cursor = 1
	ll, err = gc.ListLocks(ctx, req)
	require.Nil(t, err)
	require.Len(t, ll.Locks, 1)
	require.Equal(t, "", ll.Next)
}

func TestGitHTTPComponent_UnLock(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID:      123,
		Private: true,
	}, nil)

	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.components.repo.EXPECT().AllowWriteAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)

	gc.mocks.stores.LfsLockMock().EXPECT().FindByID(ctx, int64(123)).Return(
		&database.LfsLock{ID: 11, RepositoryID: 123}, nil,
	)
	gc.mocks.stores.LfsLockMock().EXPECT().RemoveByID(ctx, int64(123)).Return(nil)

	lk, err := gc.UnLock(ctx, types.UnlockLFSReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
		ID:          123,
	})
	require.Nil(t, err)
	require.Equal(t, &database.LfsLock{
		ID:           11,
		RepositoryID: 123,
	}, lk)

}

func TestGitHTTPComponent_VerifyLock(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID:      123,
		Private: true,
	}, nil)

	gc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{}, nil)
	gc.mocks.components.repo.EXPECT().AllowReadAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)

	gc.mocks.stores.LfsLockMock().EXPECT().FindByRepoID(ctx, int64(123), 11, 1).Return(
		[]database.LfsLock{{ID: 11, RepositoryID: 123, User: database.User{Username: "zzz"}}}, nil,
	)

	lk, err := gc.VerifyLock(ctx, types.VerifyLFSLockReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		CurrentUser: "user",
		Cursor:      10,
		Limit:       1,
	})
	require.Nil(t, err)
	require.Equal(t, &types.LFSLockListVerify{
		Ours: []*types.LFSLock{{ID: "11", Owner: &types.LFSLockOwner{Name: "zzz"}}},
		Next: "11",
	}, lk)

}

func TestGitHTTPComponent_LfsDownload(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)

	gc.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(&database.Repository{
		ID:      123,
		Private: true,
	}, nil)

	gc.mocks.components.repo.EXPECT().AllowReadAccess(
		ctx, types.ModelRepo, "ns", "n", "user",
	).Return(true, nil)
	gc.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, int64(123), "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e").Return(&database.LfsMetaObject{Existing: true}, nil)
	reqParams := make(url.Values)
	reqParams.Set("response-content-disposition", fmt.Sprintf("attachment;filename=%s", "sa"))
	url := &url.URL{Scheme: "http"}
	gc.mocks.s3Client.EXPECT().PresignedGetObject(ctx, gc.config.S3.Bucket, "lfs/a3/f8/e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e", types.OssFileExpire, reqParams).Return(url, nil)

	u, err := gc.LfsDownload(ctx, types.DownloadRequest{
		Oid:         "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e",
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		SaveAs:      "sa",
		CurrentUser: "user",
	})
	require.Nil(t, err)
	require.Equal(t, url, u)

}

func TestGitHTTPComponent_CompleteMultipartUpload(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)
	objectKey := "key"
	uploadID := "uploadID"
	expiresAt := "2099-01-01T00:00:00Z"

	toSign := fmt.Sprintf("%s:%s:%s", objectKey, uploadID, expiresAt)
	mac := hmac.New(sha256.New, []byte(gc.config.Git.SignatureSecertKey))
	mac.Write([]byte(toSign))
	sign := hex.EncodeToString(mac.Sum(nil))

	gc.mocks.s3Core.EXPECT().CompleteMultipartUpload(ctx, mock.Anything, objectKey, uploadID, mock.Anything, minio.PutObjectOptions{
		AutoChecksum: minio.ChecksumSHA256,
	}).Return(minio.UploadInfo{}, nil)

	_, err := gc.CompleteMultipartUpload(ctx, types.CompleteMultipartUploadReq{
		ObjectKey: objectKey,
		UploadID:  uploadID,
		ExpiresAt: expiresAt,
		Signature: sign,
	}, types.CompleteMultipartUploadBody{})
	require.Nil(t, err)
}

func TestGitHTTPComponent_CompleteMultipartUpload_MinioError(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)
	objectKey := "key"
	uploadID := "uploadID"
	expiresAt := "2099-01-01T00:00:00Z"

	toSign := fmt.Sprintf("%s:%s:%s", objectKey, uploadID, expiresAt)
	mac := hmac.New(sha256.New, []byte(gc.config.Git.SignatureSecertKey))
	mac.Write([]byte(toSign))
	sign := hex.EncodeToString(mac.Sum(nil))

	minioErr := minio.ErrorResponse{
		StatusCode: http.StatusNotFound,
		Code:       "NoSuchUpload",
		Message:    "The specified upload does not exist",
	}

	gc.mocks.s3Core.EXPECT().CompleteMultipartUpload(ctx, mock.Anything, objectKey, uploadID, mock.Anything, minio.PutObjectOptions{
		AutoChecksum: minio.ChecksumSHA256,
	}).Return(minio.UploadInfo{}, minioErr)

	code, err := gc.CompleteMultipartUpload(ctx, types.CompleteMultipartUploadReq{
		ObjectKey: objectKey,
		UploadID:  uploadID,
		ExpiresAt: expiresAt,
		Signature: sign,
	}, types.CompleteMultipartUploadBody{})

	require.NotNil(t, err)
	require.Equal(t, http.StatusNotFound, code)
	require.Contains(t, err.Error(), "complete multipart upload failed")
}

func TestGitHTTPComponent_CompleteMultipartUpload_GenericError(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitHTTPComponent(ctx, t)
	objectKey := "key"
	uploadID := "uploadID"
	expiresAt := "2099-01-01T00:00:00Z"

	toSign := fmt.Sprintf("%s:%s:%s", objectKey, uploadID, expiresAt)
	mac := hmac.New(sha256.New, []byte(gc.config.Git.SignatureSecertKey))
	mac.Write([]byte(toSign))
	sign := hex.EncodeToString(mac.Sum(nil))

	genericErr := fmt.Errorf("network timeout")

	gc.mocks.s3Core.EXPECT().CompleteMultipartUpload(ctx, mock.Anything, objectKey, uploadID, mock.Anything, minio.PutObjectOptions{
		AutoChecksum: minio.ChecksumSHA256,
	}).Return(minio.UploadInfo{}, genericErr)

	code, err := gc.CompleteMultipartUpload(ctx, types.CompleteMultipartUploadReq{
		ObjectKey: objectKey,
		UploadID:  uploadID,
		ExpiresAt: expiresAt,
		Signature: sign,
	}, types.CompleteMultipartUploadBody{})

	require.NotNil(t, err)
	require.Equal(t, http.StatusInternalServerError, code)
	require.Contains(t, err.Error(), "complete multipart upload failed")
	require.Contains(t, err.Error(), "network timeout")
}
