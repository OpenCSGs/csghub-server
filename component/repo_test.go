package component

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alibabacloud-go/tea/tea"
	"github.com/gin-gonic/gin"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/deploy"
	deployStatus "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// TestRepoComponent_CreateRepoForAuthorizedUser preserves the authorized identity and transactional tuple namespace.
func TestRepoComponent_CreateRepoForAuthorizedUser(t *testing.T) {
	t.Run("uses persisted active identity without rechecking current role", func(t *testing.T) {
		ctx := context.Background()
		repo := initializeTestRepoComponent(ctx, t)
		user := database.User{ID: 42, UUID: "user-uuid", Username: "renamed-user", Email: "user@example.com", RoleMask: "user"}
		namespace := database.Namespace{Path: "source-org", NamespaceType: database.OrgNamespace}
		created := &database.Repository{ID: 9, UserID: user.ID, RepositoryType: types.ModelRepo}

		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, namespace.Path).Return(namespace, nil).Once()
		repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, user.ID).Return(user, nil).Once()
		repo.mocks.stores.RepoMock().EXPECT().CreateRepo(ctx, mock.MatchedBy(func(got database.Repository) bool {
			return got.UserID == user.ID && got.User.Username == user.Username && got.TupleNamespacePath == namespace.Path
		})).Return(created, nil).Once()
		repo.mocks.stores.RecomMock().EXPECT().UpsertScore(ctx, mock.Anything).Return(nil).Once()
		repo.mocks.gitServer.EXPECT().CreateRepo(ctx, mock.MatchedBy(func(got gitserver.CreateRepoReq) bool {
			return got.Username == user.Username
		})).Return(&gitserver.CreateRepoResp{}, nil).Once()

		_, got, _, err := repo.createRepoForAuthorizedUser(ctx, authorizedRepoCreateRequest{
			UserID: user.ID,
			Repo:   types.CreateRepoReq{Namespace: namespace.Path, Name: "repo", RepoType: types.ModelRepo},
		})
		require.NoError(t, err)
		require.Same(t, created, got)
	})

	t.Run("rejects deleted identity", func(t *testing.T) {
		ctx := context.Background()
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "source-org").Return(database.Namespace{Path: "source-org"}, nil).Once()
		repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(42)).Return(database.User{}, sql.ErrNoRows).Once()

		_, _, _, err := repo.createRepoForAuthorizedUser(ctx, authorizedRepoCreateRequest{
			UserID: 42,
			Repo:   types.CreateRepoReq{Namespace: "source-org", Name: "repo", RepoType: types.ModelRepo},
		})
		require.ErrorIs(t, err, errorx.ErrUserNotFound)
	})
}

// superAdminRoleAssignments builds the stored global grant used by administrator mocks.
func superAdminRoleAssignments() []database.UserRole {
	return []database.UserRole{{RoleCode: "super_admin", Role: &database.Role{IsAdmin: true,
		RoleCode: "super_admin", Permissions: []database.AdminRolePermission{{PermissionCode: types.AdminPermissionAll}},
	}}}
}

// TestRepoComponent_CreateRepo checks the expected user query options.
func TestRepoComponent_CreateRepo(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.repoComponentImpl.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	accessCache := repo.repoComponentImpl.repositoryAccessCache.(*mockcache.MockRedisClient)
	accessCache.EXPECT().Del(ctx, "repo:access:read:v2:user-uuid").Return(errors.New("redis unavailable")).Once()

	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{
		Path:          "ns",
		UUID:          "namespace-uuid",
		NamespaceType: database.UserNamespace,
		User:          database.User{UUID: "user-uuid"},
	}, nil).Times(2)
	dbuser := database.User{
		ID:       123,
		UUID:     "user-uuid",
		RoleMask: "user",
		Email:    "foo@bar.com",
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user", types.UserWithAdminPermissions).Return(dbuser, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(dbuser, nil).Once()
	gitrepo := &gitserver.CreateRepoResp{
		GitPath:       "gp",
		DefaultBranch: "main",
		HttpCloneURL:  "http",
		SshCloneURL:   "ssh",
	}
	repo.mocks.stores.RecomMock().EXPECT().UpsertScore(ctx, mock.Anything).Return(nil)
	repo.mocks.gitServer.EXPECT().CreateRepo(ctx, mock.AnythingOfType("gitserver.CreateRepoReq")).Return(gitrepo, nil)
	dbrepo := &database.Repository{
		ID:             42,
		UserID:         123,
		Path:           "ns/name",
		GitPath:        "models_ns/name",
		Name:           "name",
		Nickname:       "nn",
		Description:    "desc",
		Private:        true,
		License:        "MIT",
		DefaultBranch:  "main",
		RepositoryType: types.ModelRepo,
	}
	repo.mocks.stores.RepoMock().EXPECT().CreateRepo(ctx, mock.AnythingOfType("database.Repository")).Return(dbrepo, nil)
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:  rebac.UserSubject("user-uuid"),
		Relation: rebac.NamespaceCanWrite,
		Object:   rebac.NamespaceObject("namespace-uuid"),
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	r1, r2, _, err := repo.CreateRepo(ctx, types.CreateRepoReq{
		Username:      "user",
		Namespace:     "ns",
		Name:          "name",
		Nickname:      "nn",
		License:       "MIT",
		DefaultBranch: "main",
		Readme:        "rr",
		Private:       true,
		RepoType:      types.ModelRepo,
		Description:   "desc",
		CommitFiles: []types.CommitFile{
			{
				Content: "content",
				Path:    "path",
			},
		},
	})
	require.Nil(t, err)
	require.Equal(t, gitrepo, r1)
	dbrepo.User = dbuser
	require.Equal(t, dbrepo, r2)

}

// TestEncodeCommitFileContent checks that create-time commit files are encoded
// for the git server, honoring an explicit base64 encoding.
func TestEncodeCommitFileContent(t *testing.T) {
	tests := []struct {
		name string
		file types.CommitFile
		want string
	}{
		{
			name: "plain content is encoded",
			file: types.CommitFile{Content: "{\"a\":1}\n"},
			want: base64.StdEncoding.EncodeToString([]byte("{\"a\":1}\n")),
		},
		{
			name: "base64 content is preserved",
			file: types.CommitFile{Content: "eyJhIjoxfQo=", Encoding: "base64"},
			want: "eyJhIjoxfQo=",
		},
		{
			name: "base64 encoding is case insensitive",
			file: types.CommitFile{Content: "eyJhIjoxfQo", Encoding: "BASE64"},
			want: "eyJhIjoxfQo=",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, encodeCommitFileContent(tt.file))
		})
	}
}

// TestRepoComponentCreateForkWritesOwnerTuple verifies fork creation synchronizes the target namespace owner.
func TestRepoComponentCreateForkWritesOwnerTuple(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	sourceRepo := &database.Repository{
		ID:             10,
		Name:           "source",
		Nickname:       "Source",
		DefaultBranch:  "main",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "source-ns", "source").Return(sourceRepo, nil).Once()
	repo.mocks.stores.RepoMock().EXPECT().Exists(ctx, types.ModelRepo, "alice", "fork").Return(false, nil).Once()
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "alice").Return(database.Namespace{
		Path:          "alice",
		UUID:          "alice-namespace-uuid",
		NamespaceType: database.UserNamespace,
		User:          database.User{UUID: "alice-uuid"},
	}, nil).Twice()
	user := database.User{ID: 1, Username: "alice", UUID: "alice-uuid"}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username, types.UserWithAdminPermissions).Return(user, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Twice()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject("alice-uuid"),
		Relation:    rebac.RepositoryCanRead,
		Object:      rebac.RepositoryObject(sourceRepo.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:  rebac.UserSubject("alice-uuid"),
		Relation: rebac.NamespaceCanWrite,
		Object:   rebac.NamespaceObject("alice-namespace-uuid"),
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	createdRepo := &database.Repository{ID: 100, RepositoryType: types.ModelRepo}
	repo.mocks.stores.RepoMock().EXPECT().CreateRepo(ctx, mock.MatchedBy(func(got database.Repository) bool { return got.Private == (got.NewUploadReview != nil) })).Return(createdRepo, nil).Once()

	repo.mocks.stores.RecomMock().EXPECT().UpsertScore(ctx, mock.Anything).Return(nil).Once()
	repo.mocks.gitServer.EXPECT().CreateFork(ctx, mock.AnythingOfType("gitserver.CreateForkReq")).Return(nil).Once()
	repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByRepoID(ctx, sourceRepo.ID).Return(nil, nil).Once()

	got, err := repo.CreateFork(ctx, types.CreateForkReq{
		SourceRepoType:  types.ModelRepo,
		SourceNamespace: "source-ns",
		SourceName:      "source",
		TargetNamespace: "alice",
		TargetName:      "fork",
		CurrentUser:     "alice",
	})
	require.NoError(t, err)
	require.Equal(t, createdRepo, got)
}

func TestCopyForkLFSObjects(t *testing.T) {
	for _, failCopy := range []bool{false, true} {
		t.Run(fmt.Sprintf("copy_failure_%t", failCopy), func(t *testing.T) {
			ctx := context.Background()
			repo := initializeTestRepoComponent(ctx, t)
			meta := database.LfsMetaObject{Oid: "test-oid", Size: 42, RepositoryID: 10, Existing: true}
			repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByRepoID(ctx, int64(10)).Return([]database.LfsMetaObject{meta}, nil).Once()
			repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(10)).Return(&database.Repository{ID: 10}, nil).Once()
			repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(20)).Return(&database.Repository{ID: 20}, nil).Once()
			var copyErr error
			if failCopy {
				copyErr = errors.New("copy failed")
			}
			repo.mocks.s3Client.EXPECT().CopyObject(ctx, mock.Anything, mock.Anything).Return(minio.UploadInfo{}, copyErr).Once()
			err := repo.copyLfsObjects(ctx, 10, 20)
			require.NoError(t, err)
		})
	}
}

func TestCopyForkLFSObjectsContinuesAfterCopyError(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByRepoID(ctx, int64(10)).Return([]database.LfsMetaObject{
		{Oid: "first", Size: 1}, {Oid: "second", Size: 2},
	}, nil).Once()
	repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(10)).Return(&database.Repository{ID: 10}, nil).Once()
	repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(20)).Return(&database.Repository{ID: 20}, nil).Once()
	copyErr := errors.New("copy failed")
	repo.mocks.s3Client.EXPECT().CopyObject(ctx, mock.Anything, mock.Anything).Return(minio.UploadInfo{}, copyErr).Once()
	repo.mocks.s3Client.EXPECT().CopyObject(ctx, mock.Anything, mock.Anything).Return(minio.UploadInfo{}, nil).Once()
	require.NoError(t, repo.copyLfsObjects(ctx, 10, 20))
}

// TestRepoComponent_CreateForkRejectsUnreadableSource verifies private source access is enforced.
func TestRepoComponent_CreateForkRejectsUnreadableSource(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	sourceRepo := &database.Repository{ID: 10, Private: true, RepositoryType: types.ModelRepo}
	user := database.User{ID: 1, Username: "alice", UUID: "alice-uuid"}

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "source-ns", "source").Return(sourceRepo, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RepositoryCanRead,
		Object:      rebac.RepositoryObject(sourceRepo.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: false}, nil).Once()

	got, err := repo.CreateFork(ctx, types.CreateForkReq{
		SourceRepoType:  types.ModelRepo,
		SourceNamespace: "source-ns",
		SourceName:      "source",
		TargetNamespace: "alice",
		TargetName:      "fork",
		CurrentUser:     user.Username,
	})
	require.Nil(t, got)
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

// TestRepoComponent_CreateForkRejectsUnwritableTargetNamespace verifies target writes are enforced.
func TestRepoComponent_CreateForkRejectsUnwritableTargetNamespace(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	sourceRepo := &database.Repository{ID: 10, Private: true, RepositoryType: types.ModelRepo}
	user := database.User{ID: 1, Username: "alice", UUID: "alice-uuid"}
	targetNamespace := database.Namespace{Path: "team", UUID: "team-namespace-uuid", NamespaceType: database.OrgNamespace}

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "source-ns", "source").Return(sourceRepo, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username, types.UserWithAdminPermissions).Return(user, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Twice()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RepositoryCanRead,
		Object:      rebac.RepositoryObject(sourceRepo.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	repo.mocks.stores.RepoMock().EXPECT().Exists(ctx, types.ModelRepo, targetNamespace.Path, "fork").Return(false, nil).Once()
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, targetNamespace.Path).Return(targetNamespace, nil).Twice()
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:  rebac.UserSubject(user.UUID),
		Relation: rebac.NamespaceCanWrite,
		Object:   rebac.NamespaceObject(targetNamespace.UUID),
	}).Return(rebac.Decision{Allowed: false}, nil).Once()

	got, err := repo.CreateFork(ctx, types.CreateForkReq{
		SourceRepoType:  types.ModelRepo,
		SourceNamespace: "source-ns",
		SourceName:      "source",
		TargetNamespace: targetNamespace.Path,
		TargetName:      "fork",
		CurrentUser:     user.Username,
	})
	require.Nil(t, got)
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

// TestRepoComponent_UpdateRepo checks the expected user query options.
func TestRepoComponent_UpdateRepo(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dbrepo := &database.Repository{
		UserID:         123,
		Path:           "ns/n",
		GitPath:        "gp",
		Name:           "n",
		Nickname:       "nn",
		Description:    "desc",
		Private:        true,
		License:        "MIT",
		DefaultBranch:  "main",
		RepositoryType: types.ModelRepo,
		HTTPCloneURL:   "http",
		SSHCloneURL:    "ssh",
	}
	repo.mocks.stores.RepoMock().EXPECT().Find(ctx, "ns", string(types.ModelRepo), "n").Return(dbrepo, nil)
	namespace := database.Namespace{
		Path:          "ns",
		NamespaceType: database.UserNamespace,
		User:          database.User{UUID: "namespace-user-uuid"},
	}
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(namespace, nil)
	dbuser := database.User{
		ID:              123,
		RoleAssignments: superAdminRoleAssignments(),
		Email:           "foo@bar.com",
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(dbuser, nil).Twice()
	expectReBACCheck(repo, true)
	gitrepo := &gitserver.CreateRepoResp{
		GitPath:       "gp",
		DefaultBranch: "main",
		HttpCloneURL:  "http",
		SshCloneURL:   "ssh",
	}
	repo.mocks.gitServer.EXPECT().UpdateRepo(ctx, gitserver.UpdateRepoReq{
		Namespace:     "ns",
		Name:          "n",
		Nickname:      "nn2",
		Description:   "desc2",
		DefaultBranch: "main",
		Private:       true,
		RepoType:      types.ModelRepo,
	}).Return(gitrepo, nil)

	dbrepo.Nickname = "nn2"
	dbrepo.Description = "desc2"
	repo.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, *dbrepo, types.RepositoryUpdateOptions{Private: new(true)}).Return(dbrepo, nil)

	r1, err := repo.UpdateRepo(ctx, types.UpdateRepoReq{
		Username:    "user",
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		Nickname:    tea.String("nn2"),
		Description: tea.String("desc2"),
		Private:     tea.Bool(true),
	})
	require.Nil(t, err)
	require.Equal(t, dbrepo, r1)

}

// TestRepoComponent_DeleteRepo checks the expected user query options.
func TestRepoComponent_DeleteRepo(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	expectReBACCheck(repo, true)

	dbrepo := &database.Repository{
		ID:             1,
		UserID:         123,
		Path:           "ns/n",
		GitPath:        "gp",
		Name:           "n",
		Nickname:       "nn",
		Description:    "desc",
		Private:        true,
		License:        "MIT",
		DefaultBranch:  "main",
		RepositoryType: types.ModelRepo,
		HTTPCloneURL:   "http",
		SSHCloneURL:    "ssh",
	}
	repo.mocks.stores.RepoMock().EXPECT().Find(ctx, "ns", string(types.ModelRepo), "n").Return(dbrepo, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{
		Path:          "ns",
		NamespaceType: database.UserNamespace,
		User:          database.User{UUID: "namespace-user-uuid"},
	}, nil)
	dbuser := database.User{
		ID:              123,
		UUID:            "user-uuid",
		RoleAssignments: superAdminRoleAssignments(),
		Email:           "foo@bar.com",
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user", types.UserWithAdminPermissions).Return(dbuser, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(dbuser, nil).Once()
	repo.mocks.stores.RepoMock().EXPECT().DeleteRepo(ctx, *dbrepo).Return(nil)
	repo.repoComponentImpl.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	accessCache := repo.repoComponentImpl.repositoryAccessCache.(*mockcache.MockRedisClient)
	accessCache.EXPECT().Del(ctx, "repo:access:read:v2:user-uuid").Return(errors.New("redis unavailable")).Once()

	r1, err := repo.DeleteRepo(ctx, types.DeleteRepoReq{
		Username:  "user",
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.ModelRepo,
	})
	require.Nil(t, err)
	require.Equal(t, dbrepo, r1)
}

type recordingMirrorSvcClient struct {
	cancelCalls int
}

func (c *recordingMirrorSvcClient) CancelMirror(context.Context, int64) error {
	c.cancelCalls++
	return nil
}

// TestRepoComponent_DeleteRepoEnqueueFailureDoesNotCancelMirror checks the expected user query options.
func TestRepoComponent_DeleteRepoEnqueueFailureDoesNotCancelMirror(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	expectReBACCheck(repo, true)
	canceler := &recordingMirrorSvcClient{}
	repo.mirrorSvcClient = canceler

	dbrepo := &database.Repository{
		ID:             1,
		UserID:         123,
		Path:           "ns/n",
		Name:           "n",
		RepositoryType: types.ModelRepo,
	}
	repo.mocks.stores.RepoMock().EXPECT().Find(ctx, "ns", string(types.ModelRepo), "n").Return(dbrepo, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{
		Path:          "ns",
		NamespaceType: database.UserNamespace,
	}, nil)
	user := database.User{ID: 123, RoleAssignments: superAdminRoleAssignments()}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user", types.UserWithAdminPermissions).Return(user, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(user, nil).Once()
	enqueueErr := errors.New("enqueue repository deletion job")
	repo.mocks.stores.RepoMock().EXPECT().DeleteRepo(ctx, *dbrepo).Return(enqueueErr)

	deletedRepo, err := repo.DeleteRepo(ctx, types.DeleteRepoReq{
		Username:  "user",
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.ModelRepo,
	})

	require.ErrorIs(t, err, enqueueErr)
	require.Nil(t, deletedRepo)
	require.Zero(t, canceler.cancelCalls, "enqueue failure must not cause mirror side effects")
}

func TestRepoComponent_PublicToUser(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user", "user").Return(&rpc.User{
		ID:       1,
		UUID:     "user-uuid",
		Username: "user",
		Roles:    []string{"a", "b"},
		Orgs: []rpc.Organization{
			{Name: "org1", UserID: 2},
			{Name: "org2", UserID: 3},
		},
	}, nil)

	filter := &types.RepoFilter{}
	mrepos := []*database.Repository{
		{Name: "foo"},
	}
	repoAuthorizerMock(repo).EXPECT().ListObjects(ctx, rebac.ListObjectsRequest{
		Subject:     rebac.UserSubject("user-uuid"),
		Relation:    rebac.RepositoryCanRead,
		ObjectType:  rebac.ObjectTypeRepository,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.ListObjectsResult{Objects: []rebac.Object{rebac.RepositoryObject(42)}}, nil)
	repo.mocks.stores.RepoMock().On("PublicToUserWithAccess", ctx, types.ModelRepo, mock.Anything, filter, 10, 1).Return(mrepos, &types.RepoPageMeta{Total: 100, TotalExact: true}, nil)

	repos, count, err := repo.PublicToUser(ctx, types.ModelRepo, "user", &types.RepoFilter{}, 10, 1)
	require.Equal(t, mrepos, repos)
	require.Equal(t, 100, count)
	require.Nil(t, err)
}

// TestRepoComponent_RPCSuperAdminAuthorization verifies ordinary lists and batch reads use personal grants for every role.
func TestRepoComponent_RPCSuperAdminAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		superAdmin bool
	}{
		{name: "module administrator", role: "asset_admin"},
		{name: "legacy administrator", role: "admin"},
		{name: "legacy super user", role: "super_user"},
		{name: "custom global administrator", role: "maintainer", superAdmin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			repo := initializeTestRepoComponent(ctx, t)
			repo.repositoryAccessCache = nil
			repo.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "alice", "alice").Return(&rpc.User{
				UUID: "alice-uuid", Roles: []string{tc.role}, SuperAdmin: tc.superAdmin,
			}, nil).Twice()
			repoAuthorizerMock(repo).EXPECT().ListObjects(ctx, rebac.ListObjectsRequest{
				Subject: rebac.UserSubject("alice-uuid"), Relation: rebac.RepositoryCanRead,
				ObjectType: rebac.ObjectTypeRepository, Consistency: rebac.ConsistencyHigher,
			}).Return(rebac.ListObjectsResult{Objects: []rebac.Object{rebac.RepositoryObject(42)}}, nil).Once()
			scope, err := repo.loadRepositoryReadScope(ctx, "alice")
			require.NoError(t, err)
			require.Equal(t, database.RepositoryAccessReadable, scope.Mode)
			require.Equal(t, []int64{42}, scope.ReadableRepositoryIDs)

			expectBatchRepositoryRead(repo, ctx, "alice-uuid", map[int64]bool{42: true})
			repositories := []*database.Repository{{ID: 42, Private: true}, {ID: 99, Private: true}}
			readable, err := repo.batchReadableRepositories(ctx, repositories, "alice")
			require.NoError(t, err)
			require.Equal(t, repositories[:1], readable)
		})
	}
}

// TestRepoComponent_AdminAuthorizedReadScope verifies module authorization bypasses ReBAC and the user scope cache.
func TestRepoComponent_AdminAuthorizedReadScope(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)
	repo.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	repo.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "module-admin", "module-admin").Return(&rpc.User{
		UUID: "module-admin-uuid", Roles: []string{"asset_admin"},
	}, nil).Once()
	filter := &types.RepoFilter{Search: "model", Owner: "organization"}
	repositories := []*database.Repository{{ID: 42, Private: true}}
	repo.mocks.stores.RepoMock().EXPECT().PublicToUserWithAccess(ctx, types.ModelRepo,
		database.NewRepositoryAccessScope(database.RepositoryAccessAdmin, nil), filter, 10, 2).
		Return(repositories, &types.RepoPageMeta{Total: 1, TotalExact: true}, nil).Once()

	result, total, err := repo.PublicToUser(ctx, types.ModelRepo, "module-admin", filter, 10, 2)
	require.NoError(t, err)
	require.Equal(t, repositories, result)
	require.Equal(t, 1, total)
}

func TestRepoComponent_LoadRepositoryReadScopeFromCache(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	repo.repoComponentImpl.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	repo.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user", "user").Return(&rpc.User{
		UUID: "user-uuid",
	}, nil)
	cache := repo.repoComponentImpl.repositoryAccessCache.(*mockcache.MockRedisClient)
	cache.EXPECT().Get(ctx, "repo:access:read:v2:user-uuid").Return(fmt.Sprintf(`{"schema_version":1,"repository_ids":[5,3,5],"fetched_at":%q}`, time.Now().UTC().Format(time.RFC3339Nano)), nil)

	scope, err := repo.loadRepositoryReadScope(ctx, "user")
	require.NoError(t, err)
	require.Equal(t, database.RepositoryAccessReadable, scope.Mode)
	require.Equal(t, []int64{3, 5}, scope.ReadableRepositoryIDs)
}

// TestRepoComponentLoadRepositoryReadScopeUsesOneMinuteFallback verifies cache writes use the code fallback TTL.
func TestRepoComponentLoadRepositoryReadScopeUsesOneMinuteFallback(t *testing.T) {
	ctx := context.Background()
	repo := initializeTestRepoComponent(ctx, t)
	repo.config = nil
	repo.repoComponentImpl.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	repo.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user", "user").Return(&rpc.User{
		UUID: "fallback-ttl-user-uuid",
	}, nil).Once()
	cache := repo.repoComponentImpl.repositoryAccessCache.(*mockcache.MockRedisClient)
	cache.EXPECT().Get(ctx, "repo:access:read:v2:fallback-ttl-user-uuid").Return("", redis.Nil).Once()
	repoAuthorizerMock(repo).EXPECT().ListObjects(ctx, rebac.ListObjectsRequest{
		Subject:     rebac.UserSubject("fallback-ttl-user-uuid"),
		Relation:    rebac.RepositoryCanRead,
		ObjectType:  rebac.ObjectTypeRepository,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.ListObjectsResult{Objects: []rebac.Object{rebac.RepositoryObject(42)}}, nil).Once()
	cache.EXPECT().SetEx(ctx, "repo:access:read:v2:fallback-ttl-user-uuid", mock.AnythingOfType("string"), mock.MatchedBy(func(ttl time.Duration) bool {
		return ttl > 59*time.Second && ttl <= time.Minute
	})).Return(nil).Once()

	scope, err := repo.loadRepositoryReadScope(ctx, "user")
	require.NoError(t, err)
	require.Equal(t, []int64{42}, scope.ReadableRepositoryIDs)
}

// mockUserRepoAdminPermission returns a user with the legacy administrator role.
func mockUserRepoAdminPermission(ctx context.Context, stores *tests.MockStores, userName string) {
	stores.UserMock().EXPECT().FindByUsername(ctx, userName).Return(database.User{
		RoleAssignments: superAdminRoleAssignments(),
	}, nil).Once()
	stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(
		database.Namespace{Path: "ns", NamespaceType: "user"}, nil,
	).Maybe()

}

func expectReBACCheck(repo *testRepoWithMocks, allowed bool) {
	repoAuthorizerMock(repo).EXPECT().Check(mock.Anything, mock.Anything).
		Return(rebac.Decision{Allowed: allowed}, nil).Once()
}

// expectReBACCheckTimes configures a repeated permission check for paginated operations.
func expectReBACCheckTimes(repo *testRepoWithMocks, allowed bool, times int) {
	repoAuthorizerMock(repo).EXPECT().Check(mock.Anything, mock.Anything).
		Return(rebac.Decision{Allowed: allowed}, nil).Times(times)
}

// expectNamespacePermissionCheck verifies the exact effective namespace permission used by a test.
func expectNamespacePermissionCheck(repo *testRepoWithMocks, permission rebac.Permission, allowed bool) {
	repoAuthorizerMock(repo).EXPECT().Check(mock.Anything, mock.MatchedBy(func(req rebac.CheckRequest) bool {
		return req.Relation == permission
	})).Return(rebac.Decision{Allowed: allowed}, nil).Once()
}

func repoAuthorizerMock(repo *testRepoWithMocks) *mockrebac.MockAuthorizer {
	return repo.repoComponentImpl.rebac.(*mockrebac.MockAuthorizer)
}

func expectBatchRepositoryRead(repo *testRepoWithMocks, ctx context.Context, userUUID string, allowed map[int64]bool) {
	repoAuthorizerMock(repo).EXPECT().BatchCheck(ctx, mock.MatchedBy(func(request rebac.BatchCheckRequest) bool {
		return len(request.Checks) > 0 && request.Checks[0].Check.Subject == rebac.UserSubject(userUUID)
	})).RunAndReturn(func(_ context.Context, request rebac.BatchCheckRequest) (rebac.BatchCheckResult, error) {
		result := rebac.BatchCheckResult{Results: make(map[string]rebac.BatchCheckOutcome, len(request.Checks))}
		for _, item := range request.Checks {
			repoID, _ := strconv.ParseInt(item.Check.Object.ID, 10, 64)
			result.Results[item.CorrelationID] = rebac.BatchCheckOutcome{
				Decision: rebac.Decision{Allowed: allowed[repoID]},
			}
		}
		return result, nil
	}).Once()
}

// TestRepoComponent_BatchReadableRepositoriesModuleGrant retains private results for an authorized administrator.
func TestRepoComponent_BatchReadableRepositoriesModuleGrant(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	c := initializeTestRepoComponent(ctx, t)
	c.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "operator", "operator").Return(&rpc.User{UUID: "operator-uuid"}, nil)
	repos := []*database.Repository{{ID: 1, Private: true}, {ID: 2}}
	readable, err := c.batchReadableRepositories(ctx, repos, "operator")
	require.NoError(t, err)
	require.Equal(t, repos, readable)
}

func TestRepoComponent_BatchReadableRepositoriesAcrossBatches(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)
	repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
		UUID:  "user1-uuid",
		Roles: []string{},
	}, nil)

	repos := make([]*database.Repository, 51)
	for i := range repos {
		repos[i] = &database.Repository{ID: int64(i + 1), Private: true}
	}
	repoAuthorizerMock(repoComp).EXPECT().BatchCheck(ctx, mock.MatchedBy(func(request rebac.BatchCheckRequest) bool {
		return len(request.Checks) > 0 && len(request.Checks) <= rebac.DefaultMaxBatchSize
	})).RunAndReturn(func(_ context.Context, request rebac.BatchCheckRequest) (rebac.BatchCheckResult, error) {
		result := rebac.BatchCheckResult{Results: make(map[string]rebac.BatchCheckOutcome, len(request.Checks))}
		for _, check := range request.Checks {
			result.Results[check.CorrelationID] = rebac.BatchCheckOutcome{Decision: rebac.Decision{Allowed: true}}
		}
		return result, nil
	}).Times(2)

	readable, err := repoComp.batchReadableRepositories(ctx, repos, "user1")
	require.NoError(t, err)
	require.Len(t, readable, len(repos))
}

// TestRepoComponent_RelatedRepos checks the expected user query options.
func TestRepoComponent_RelatedRepos(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	froms := []*database.RepoRelation{{ToRepoID: 1}, {ToRepoID: 2}}
	repo.mocks.stores.RepoRelationMock().EXPECT().From(ctx, int64(123)).Return(froms, nil)
	tos := []*database.RepoRelation{{FromRepoID: 3}, {FromRepoID: 4}}
	repo.mocks.stores.RepoRelationMock().EXPECT().To(ctx, int64(123)).Return(tos, nil)

	var opts []interface{}
	opts = append(opts, database.Columns("id", "repository_type", "path", "user_id", "private", "name",
		"nickname", "description", "download_count", "updated_at"))

	repos := []*database.Repository{
		{ID: 1, Private: false, RepositoryType: types.ModelRepo, Path: "a/b"},
		{ID: 2, Private: false, RepositoryType: types.ModelRepo, Path: "a/c"},
		{ID: 3, Private: true, RepositoryType: types.DatasetRepo, Path: "b/e"},
		{ID: 4, Private: true, RepositoryType: types.DatasetRepo, Path: "user/f"},
	}
	repo.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1, 2, 3, 4}, opts...).Return(repos, nil)

	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{UUID: "user-uuid", RoleMask: "foo"}, nil)
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: rebac.UserSubject("user-uuid"), Relation: rebac.RepositoryCanRead, Object: rebac.RepositoryObject(repos[2].ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: false}, nil)
	repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: rebac.UserSubject("user-uuid"), Relation: rebac.RepositoryCanRead, Object: rebac.RepositoryObject(repos[3].ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil)

	related, err := repo.RelatedRepos(ctx, 123, "user")
	require.Nil(t, err)
	require.Equal(t, map[types.RepositoryType][]*database.Repository{
		types.ModelRepo:   {repos[0], repos[1]},
		types.DatasetRepo: {repos[3]},
	}, related)

}

// TestRepoComponent_CreateFile checks the expected user query options.
func TestRepoComponent_CreateFile(t *testing.T) {

	cases := []struct {
		useLFS     bool
		path       string
		testUpload bool
	}{
		{false, "test.go", false},
		{false, "README.md", false},
		{false, "LICENSE", false},
		{true, "test.go", false},
		{false, "test.go", true},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			mockedRepo := &database.Repository{ID: 123, DefaultBranch: "main"}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(mockedRepo, nil)
			repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, mockedRepo.ID).Return(nil, nil).Once()
			mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
			expectReBACCheck(repo, true)
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "un").Return(database.User{
				Email: "foo@bar.com",
			}, nil)
			repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{}, nil)
			gitAttrContent := ""
			if c.useLFS {
				gitAttrContent = base64.RawStdEncoding.EncodeToString(
					[]byte(c.path + " filter=lfs diff=lfs merge=lfs -text"),
				)
			}
			repo.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
				RepoType:  types.ModelRepo,
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      GitAttributesFileName,
			}).Return(&types.File{
				Content: gitAttrContent,
			}, nil)
			if c.useLFS {
				repo.mocks.s3Client.EXPECT().PutObject(
					mock.Anything, repo.config.S3.Bucket,
					"lfs/e3/b0/c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", mock.Anything, int64(0), minio.PutObjectOptions{}).Return(minio.UploadInfo{
					Size: 0,
				}, nil)
				repo.mocks.stores.LfsMetaObjectMock().EXPECT().UpdateOrCreate(mock.Anything, database.LfsMetaObject{
					Oid:          "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
					Size:         0,
					RepositoryID: 123,
					Existing:     true,
				}).Return(nil, nil)
			}

			repo.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(mock.Anything, types.ModelRepo, "ns", "n", mock.Anything).Return(nil)
			if c.path == "README.md" {
				repo.mocks.components.tag.EXPECT().UpdateMetaTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "").Return(nil, nil)
			} else {
				repo.mocks.components.tag.EXPECT().UpdateLibraryTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "", c.path).Return(nil)
			}
			if c.path == "LICENSE" {
				repo.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(
					mock.Anything,
					int64(123),
					(*string)(nil),
					types.ComplianceStatusPendingReview,
					types.CommercialPermissionCustomTerms,
				).Return(nil)
			}
			req := &types.CreateFileReq{
				RepoType:        types.ModelRepo,
				Namespace:       "ns",
				Name:            "n",
				CurrentUser:     "user",
				Username:        "un",
				Branch:          "main",
				FilePath:        c.path,
				OriginalContent: []byte{},
			}
			repo.mocks.gitServer.EXPECT().CreateRepoFile(req).Return(nil)

			if c.testUpload {
				// GetRepoFileContents return error, create
				repo.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: req.Namespace,
					Name:      req.Name,
					Ref:       req.Branch,
					Path:      req.FilePath,
					RepoType:  req.RepoType,
				}).Return(nil, errors.New("not allowed")).Once()
				err := repo.UploadFile(ctx, req)
				require.Nil(t, err)
			} else {

				resp, err := repo.CreateFile(ctx, req)
				require.Nil(t, err)
				require.Equal(t, &types.CreateFileResp{}, resp)
			}
		})
	}
}

// TestRepoComponent_UpdateFile checks the expected user query options.
func TestRepoComponent_UpdateFile(t *testing.T) {

	cases := []struct {
		useLFS     bool
		path       string
		testUpload bool
	}{
		{false, "test.go", false},
		{false, "README.md", false},
		{false, "LICENSE", false},
		{true, "test.go", false},
		{false, "test.go", true},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			mockedRepo := &database.Repository{ID: 123, DefaultBranch: "main"}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(mockedRepo, nil)
			repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, mockedRepo.ID).Return(nil, nil).Once()
			mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
			expectReBACCheck(repo, true)
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "un").Return(database.User{
				Email: "foo@bar.com",
			}, nil)
			repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{}, nil)
			gitAttrContent := ""
			if c.useLFS {
				gitAttrContent = base64.RawStdEncoding.EncodeToString(
					[]byte(c.path + " filter=lfs diff=lfs merge=lfs -text"),
				)
			}
			repo.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
				RepoType:  types.ModelRepo,
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      GitAttributesFileName,
			}).Return(&types.File{
				Content: gitAttrContent,
			}, nil)
			if c.useLFS {
				repo.mocks.s3Client.EXPECT().PutObject(
					mock.Anything, repo.config.S3.Bucket,
					"lfs/af/a7/518106309c22d325df6d2663249d158d2f36f1976269d6d4104d9198a108", mock.Anything, int64(4), minio.PutObjectOptions{}).Return(minio.UploadInfo{
					Size: 4,
				}, nil)
				repo.mocks.stores.LfsMetaObjectMock().EXPECT().UpdateOrCreate(mock.Anything, database.LfsMetaObject{
					Oid:          "afa7518106309c22d325df6d2663249d158d2f36f1976269d6d4104d9198a108",
					Size:         4,
					RepositoryID: 123,
					Existing:     true,
				}).Return(nil, nil)
			}

			repo.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(mock.Anything, types.ModelRepo, "ns", "n", mock.Anything).Return(nil)
			if c.path == "README.md" {
				repo.mocks.components.tag.EXPECT().UpdateMetaTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "").Return(nil, nil)
			} else {
				repo.mocks.components.tag.EXPECT().UpdateLibraryTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "", c.path).Return(nil)
			}
			if c.path == "LICENSE" {
				repo.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(
					mock.Anything,
					int64(123),
					(*string)(nil),
					types.ComplianceStatusPendingReview,
					types.CommercialPermissionCustomTerms,
				).Return(nil)
			}
			req := &types.UpdateFileReq{
				RepoType:        types.ModelRepo,
				Namespace:       "ns",
				Name:            "n",
				CurrentUser:     "user",
				Username:        "un",
				Branch:          "main",
				FilePath:        c.path,
				OriginalContent: []byte{1, 0, 0, 1},
				Email:           "foo@bar.com",
			}
			repo.mocks.gitServer.EXPECT().UpdateRepoFile(req).Return(nil)

			if c.testUpload {
				// GetRepoFileContents success, update
				repo.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: req.Namespace,
					Name:      req.Name,
					Ref:       req.Branch,
					Path:      req.FilePath,
					RepoType:  req.RepoType,
				}).Return(&types.File{}, nil).Once()
				err := repo.UploadFile(ctx, &types.CreateFileReq{
					Username:        req.Username,
					Branch:          req.Branch,
					Namespace:       req.Namespace,
					Name:            req.Name,
					FilePath:        req.FilePath,
					RepoType:        req.RepoType,
					CurrentUser:     req.CurrentUser,
					OriginalContent: req.OriginalContent,
				})
				require.Nil(t, err)
			} else {
				resp, err := repo.UpdateFile(ctx, req)
				require.Nil(t, err)
				require.Equal(t, &types.UpdateFileResp{}, resp)
			}
		})
	}
}

// TestRepoComponent_DeleteFile checks the expected user query options.
func TestRepoComponent_DeleteFile(t *testing.T) {

	cases := []struct {
		path string
	}{
		{"test.go"},
		{"README.md"},
		{"LICENSE"},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			mockedRepo := &database.Repository{ID: 123, DefaultBranch: "main"}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(mockedRepo, nil)
			mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
			expectReBACCheck(repo, true)
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "un").Return(database.User{
				Email: "foo@bar.com",
			}, nil)
			repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{}, nil)

			repo.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(mock.Anything, types.ModelRepo, "ns", "n", mock.Anything).Return(nil)
			if c.path == "README.md" {
				repo.mocks.components.tag.EXPECT().UpdateMetaTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "").Return(nil, nil)
			} else {
				repo.mocks.components.tag.EXPECT().UpdateLibraryTags(mock.Anything, getTagScopeByRepoType(types.ModelRepo), "ns", "n", "", c.path).Return(nil)
			}
			if c.path == "LICENSE" {
				repo.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(
					mock.Anything,
					int64(123),
					(*string)(nil),
					types.ComplianceStatusPendingReview,
					types.CommercialPermissionCustomTerms,
				).Return(nil)
			}
			req := &types.DeleteFileReq{
				RepoType:        types.ModelRepo,
				Namespace:       "ns",
				Name:            "n",
				CurrentUser:     "user",
				Username:        "un",
				Branch:          "main",
				FilePath:        c.path,
				OriginalContent: []byte{1, 0, 0, 1},
			}
			repo.mocks.gitServer.EXPECT().DeleteRepoFile(req).Return(nil)

			resp, err := repo.DeleteFile(ctx, req)
			require.Nil(t, err)
			require.Equal(t, &types.DeleteFileResp{}, resp)
		})
	}
}

func TestRepoComponent_CreateFileIgnoresPackageSyncFailure(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	dbRepo := setupSkillFileWrite(t, repo, ctx, true)
	repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, dbRepo.ID).Return(nil, nil).Once()
	syncDone := expectAsyncPackageBranchResolveFailure(t, repo, types.SkillRepo, "ns", "n", "main")

	req := &types.CreateFileReq{
		RepoType:        types.SkillRepo,
		Namespace:       "ns",
		Name:            "n",
		CurrentUser:     "user",
		Username:        "un",
		Branch:          "main",
		FilePath:        "test.go",
		OriginalContent: []byte{},
	}
	repo.mocks.gitServer.EXPECT().CreateRepoFile(req).Return(nil)

	resp, err := repo.CreateFile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, &types.CreateFileResp{}, resp)
	require.Equal(t, int64(123), dbRepo.ID)
	requireAsyncPackageSyncAttempt(t, syncDone)
}

func TestRepoComponent_UpdateFileIgnoresPackageSyncFailure(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	dbRepo := setupSkillFileWrite(t, repo, ctx, true)
	repo.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, dbRepo.ID).Return(nil, nil).Once()
	syncDone := expectAsyncPackageBranchResolveFailure(t, repo, types.SkillRepo, "ns", "n", "main")

	req := &types.UpdateFileReq{
		RepoType:        types.SkillRepo,
		Namespace:       "ns",
		Name:            "n",
		CurrentUser:     "user",
		Username:        "un",
		Branch:          "main",
		FilePath:        "test.go",
		OriginalContent: []byte{1, 0, 0, 1},
		Email:           "foo@bar.com",
	}
	repo.mocks.gitServer.EXPECT().UpdateRepoFile(req).Return(nil)

	resp, err := repo.UpdateFile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, &types.UpdateFileResp{}, resp)
	requireAsyncPackageSyncAttempt(t, syncDone)
}

func TestRepoComponent_DeleteFileIgnoresPackageSyncFailure(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	setupSkillFileWrite(t, repo, ctx, false)
	syncDone := expectAsyncPackageBranchResolveFailure(t, repo, types.SkillRepo, "ns", "n", "main")

	req := &types.DeleteFileReq{
		RepoType:        types.SkillRepo,
		Namespace:       "ns",
		Name:            "n",
		CurrentUser:     "user",
		Username:        "un",
		Branch:          "main",
		FilePath:        "test.go",
		OriginalContent: []byte{1, 0, 0, 1},
	}
	repo.mocks.gitServer.EXPECT().DeleteRepoFile(req).Return(nil)

	resp, err := repo.DeleteFile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, &types.DeleteFileResp{}, resp)
	requireAsyncPackageSyncAttempt(t, syncDone)
}

// setupSkillFileWrite checks the expected user query options.
func setupSkillFileWrite(t *testing.T, repo *testRepoWithMocks, ctx context.Context, includeGitattributes bool) *database.Repository {
	t.Helper()
	dbRepo := &database.Repository{
		ID:             123,
		RepositoryType: types.SkillRepo,
		Path:           "ns/n",
		DefaultBranch:  "main",
	}
	repo.repositoryPackageSyncer = newRepositoryPackageSyncer(repo.config, repo.mocks.stores.RepoMock(), repo.mocks.gitServer, repo.mocks.s3Client, nil)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.SkillRepo, "ns", "n").Return(dbRepo, nil)
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
	expectReBACCheck(repo, true)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "un").Return(database.User{Email: "foo@bar.com"}, nil)
	repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{}, nil)
	if includeGitattributes {
		repo.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
			RepoType:  types.SkillRepo,
			Namespace: "ns",
			Name:      "n",
			Ref:       "main",
			Path:      GitAttributesFileName,
		}).Return(&types.File{}, nil)
	}
	repo.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(mock.Anything, types.SkillRepo, "ns", "n", mock.Anything).Return(nil)
	repo.mocks.components.tag.EXPECT().UpdateLibraryTags(mock.Anything, getTagScopeByRepoType(types.SkillRepo), "ns", "n", "", "test.go").Return(nil)
	return dbRepo
}

func expectAsyncPackageBranchResolveFailure(t *testing.T, repo *testRepoWithMocks, repoType types.RepositoryType, namespace, name, branch string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	repo.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
		Namespace: namespace,
		Name:      name,
		Ref:       branch,
		RepoType:  repoType,
	}).Run(func(context.Context, gitserver.GetBranchReq) {
		close(done)
	}).Return(nil, errors.New("package sync failed")).Once()
	return done
}

func requireAsyncPackageSyncAttempt(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async package sync")
	}
}

// TestRepoComponent_Commits checks the expected user query options.
func TestRepoComponent_Commits(t *testing.T) {

	for _, user := range []string{"user", ""} {
		t.Run(user, func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			r := &database.Repository{Private: true}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(r, nil)
			if user != "" {
				mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
				expectReBACCheck(repo, true)
				repo.mocks.gitServer.EXPECT().GetRepoCommits(ctx, gitserver.GetRepoCommitsReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Per:       10,
					Page:      1,
					RepoType:  types.ModelRepo,
				}).Return(nil, nil, nil)
			}

			a, b, err := repo.Commits(ctx, &types.GetCommitsReq{
				Namespace:   "ns",
				Name:        "n",
				RepoType:    types.ModelRepo,
				Per:         10,
				Page:        1,
				Ref:         "main",
				CurrentUser: user,
			})
			if user == "" {
				require.Equal(t, errorx.ErrUnauthorized, err)
				return
			}
			require.Nil(t, err)
			require.Nil(t, a)
			require.Nil(t, b)
		})
	}

}

// TestRepoComponent_FileRaw checks the expected user query options.
func TestRepoComponent_FileRaw(t *testing.T) {

	cases := []struct {
		canRead  bool
		source   types.RepositorySource
		path     string
		mirrored bool
	}{
		{false, types.HuggingfaceSource, "test.go", false},
		{true, types.HuggingfaceSource, "test.go", false},
		{true, types.LocalSource, "README.md", false},
		{true, types.HuggingfaceSource, "README.md", false},
		{true, types.HuggingfaceSource, "README.md", true},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			r := &database.Repository{
				ID:      123,
				Private: true,
				Source:  c.source,
				Readme:  "readme1",
			}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(r, nil)
			currentUser := ""
			if !c.canRead {
				_, err := repo.FileRaw(ctx, &types.GetFileReq{
					Namespace:   "ns",
					Name:        "n",
					RepoType:    types.ModelRepo,
					Ref:         "main",
					Path:        c.path,
					CurrentUser: currentUser,
				})
				require.True(t, errors.Is(err, errorx.ErrForbidden))
				return
			}

			currentUser = "user"
			mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
			expectReBACCheck(repo, true)
			rawContent := "readme1"
			if c.source != types.LocalSource && c.path == "README.md" {
				if c.mirrored {
					repo.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(nil, nil)
					repo.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
						Namespace: "ns",
						Name:      "n",
						Ref:       "main",
						Path:      c.path,
						RepoType:  types.ModelRepo,
					}).Return("readme2", nil)
					rawContent = "readme2"
				} else {
					repo.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(nil, sql.ErrNoRows)
				}
			} else {
				repo.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Path:      c.path,
					RepoType:  types.ModelRepo,
				}).Return("readme2", nil)
				rawContent = "readme2"
			}

			a, err := repo.FileRaw(ctx, &types.GetFileReq{
				Namespace:   "ns",
				Name:        "n",
				RepoType:    types.ModelRepo,
				Ref:         "main",
				Path:        c.path,
				CurrentUser: currentUser,
			})
			require.Nil(t, err)
			require.Equal(t, rawContent, a)
		})
	}

}

// TestRepoComponent_FileRawNotFound checks the expected user query options.
func TestRepoComponent_FileRawNotFound(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	r := &database.Repository{
		ID:      123,
		Private: true,
		Source:  types.LocalSource,
		Readme:  "readme1",
	}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(r, nil)
	currentUser := "user"
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
	expectReBACCheck(repo, true)

	repo.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "not_exists",
		RepoType:  types.ModelRepo,
	}).Return("", status.Error(codes.NotFound, "resource not found"))

	_, err := repo.FileRaw(ctx, &types.GetFileReq{
		Namespace:   "ns",
		Name:        "n",
		RepoType:    types.ModelRepo,
		Ref:         "main",
		Path:        "not_exists",
		CurrentUser: currentUser,
	})
	require.NotNil(t, err)
	require.Equal(t, err, errorx.ErrNotFound)
}

const downloadTestOID = "a3f8e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e"
const downloadTestKey = "lfs/a3/f8/e1b4f77bb24e508906c6972f81928f0d926e6daef1b29d12e348b8a3547e"

// TestRepoComponent_DownloadFile checks the expected user query options.
func TestRepoComponent_DownloadFile(t *testing.T) {
	for _, lfs := range []bool{false, true} {
		t.Run(fmt.Sprintf("is lfs: %v", lfs), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
			expectReBACCheck(repo, true)
			mockedRepo := &database.Repository{}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
				mockedRepo, nil,
			)

			repo.mocks.stores.RepoMock().EXPECT().UpdateRepoFileDownloads(ctx, mockedRepo, mock.Anything, int64(1)).Return(nil)

			filePath := "path"
			if lfs {
				filePath = downloadTestOID
				repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, mockedRepo.ID, downloadTestOID).Return(&database.LfsMetaObject{Existing: true}, nil).Once()
				reqParams := make(url.Values)
				reqParams.Set("response-content-disposition", fmt.Sprintf("attachment;filename=%s", "zzz"))
				repo.mocks.s3Client.EXPECT().PresignedGetObject(
					ctx, repo.lfsBucket, downloadTestKey, types.OssFileExpire, reqParams,
				).Return(&url.URL{Path: "foobar"}, nil)
			} else {
				repo.mocks.gitServer.EXPECT().GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Path:      "path",
					RepoType:  types.ModelRepo,
				}).Return(nil, 100, nil)
			}

			a, b, c, err := repo.DownloadFile(ctx, &types.GetFileReq{
				Namespace:   "ns",
				Name:        "n",
				Ref:         "main",
				Path:        filePath,
				RepoType:    types.ModelRepo,
				Lfs:         lfs,
				SaveAs:      "zzz",
				CurrentUser: "user",
			}, "user")
			require.Nil(t, err)
			if lfs {
				require.Nil(t, a)
				require.Equal(t, int64(0), b)
				require.Equal(t, "foobar", c)
			} else {
				require.Nil(t, a)
				require.Equal(t, int64(100), b)
				require.Equal(t, "", c)
			}
		})
	}

}

func TestRepoComponent_DownloadFileRejectsUnverifiedLegacyOID(t *testing.T) {
	ctx := context.Background()
	dbErr := errors.New("metadata unavailable")
	for _, tc := range []struct {
		name      string
		path      string
		meta      *database.LfsMetaObject
		lookupErr error
		wantErr   error
	}{
		{"OID belongs only to another repo", downloadTestOID, nil, sql.ErrNoRows, errorx.ErrNotFound},
		{"unverified association", downloadTestOID, &database.LfsMetaObject{}, nil, errorx.ErrNotFound},
		{"metadata lookup failed", downloadTestOID, nil, dbErr, dbErr},
		{"malformed OID", "a", nil, nil, errorx.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := initializeTestRepoComponent(ctx, t)
			public := &database.Repository{ID: 17}
			c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "public").Return(public, nil)
			c.mocks.stores.RepoMock().EXPECT().UpdateRepoFileDownloads(ctx, public, mock.Anything, int64(1)).Return(nil)
			if tc.path == downloadTestOID {
				c.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, public.ID, tc.path).Return(tc.meta, tc.lookupErr).Once()
			}
			_, _, link, err := c.DownloadFile(ctx, &types.GetFileReq{Namespace: "ns", Name: "public", RepoType: types.ModelRepo, Path: tc.path, Lfs: true}, "")
			require.ErrorIs(t, err, tc.wantErr)
			require.Empty(t, link)
		})
	}
}

func TestRepoComponent_MigratedLFSDownloadUsesRepositoryKey(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	public := &database.Repository{ID: 17, Migrated: true}
	c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "public").Return(public, nil)
	c.mocks.stores.RepoMock().EXPECT().UpdateRepoFileDownloads(ctx, public, mock.Anything, int64(1)).Return(nil)
	c.mocks.s3Client.EXPECT().PresignedGetObject(ctx, c.lfsBucket, common.BuildLfsPath(public.ID, downloadTestOID, true), types.OssFileExpire, url.Values{}).Return(&url.URL{Path: "signed"}, nil)
	path := downloadTestOID[:2] + "/" + downloadTestOID[2:4] + "/" + downloadTestOID[4:]
	_, _, link, err := c.DownloadFile(ctx, &types.GetFileReq{Namespace: "ns", Name: "public", RepoType: types.ModelRepo, Path: path, Lfs: true}, "")
	require.NoError(t, err)
	require.Equal(t, "signed", link)
}

func TestRepoComponent_InternalDownloadFile(t *testing.T) {
	for _, lfs := range []bool{true} {
		t.Run(fmt.Sprintf("is lfs: %v", lfs), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)

			mockedRepo := &database.Repository{}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
				mockedRepo, nil,
			)
			file := &types.File{Name: "zzz", LfsSHA256: downloadTestOID}
			repo.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      "path",
				RepoType:  types.ModelRepo,
			}).Return(file, nil)

			if lfs {
				repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, mockedRepo.ID, downloadTestOID).Return(&database.LfsMetaObject{Existing: true}, nil).Once()
				reqParams := make(url.Values)
				reqParams.Set("response-content-disposition", fmt.Sprintf("attachment;filename=%s", "zzz"))
				repo.mocks.s3Client.EXPECT().PresignedGetObject(
					ctx, repo.lfsBucket, downloadTestKey, types.OssFileExpire, reqParams,
				).Return(&url.URL{Path: "foobar"}, nil)
			} else {
				repo.mocks.gitServer.EXPECT().GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Path:      "path",
					RepoType:  types.ModelRepo,
				}).Return(nil, 100, nil)
			}

			a, b, c, err := repo.InternalDownloadFile(ctx, &types.GetFileReq{
				Namespace:   "ns",
				Name:        "n",
				Ref:         "main",
				Path:        "path",
				RepoType:    types.ModelRepo,
				Lfs:         lfs,
				SaveAs:      "zzz",
				CurrentUser: "user",
			})
			require.Nil(t, err)
			if lfs {
				require.Nil(t, a)
				require.Equal(t, int64(0), b)
				require.Equal(t, "foobar", c)
			} else {
				require.Nil(t, a)
				require.Equal(t, int64(100), b)
				require.Equal(t, "", c)
			}
		})
	}

}

func TestRepoComponent_SDKListFiles(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	mockedRepo := &database.Repository{Source: types.HuggingfaceSource, Private: false}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	)

	files := []*types.File{{Name: "test.go"}}
	repo.mocks.gitServer.EXPECT().GetTree(
		mock.Anything, types.GetTreeRequest{Namespace: "ns", Name: "n", Ref: "main", RepoType: "model", Limit: 500, Recursive: true},
	).Return(&types.GetRepoFileTreeResp{Files: files, Cursor: ""}, nil)

	fs, err := repo.SDKListFiles(ctx, types.ModelRepo, "ns", "n", "main", "user")
	require.Nil(t, err)
	require.Equal(t, &types.SDKFiles{
		Tags:     []string{},
		ID:       "ns/n",
		Siblings: []types.SDKFile{{}},
	}, fs)

}

func TestRepoComponent_IsLFS(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		wantLFS  bool
		wantSize int64
		wantErr  bool
	}{
		{name: "regular file", content: "readme", wantSize: 6},
		{
			name: "LFS pointer",
			content: "version https://git-lfs.github.com/spec/v1\n" +
				"oid sha256:" + strings.Repeat("a", 64) + "\n" +
				"size 10737418240\n",
			wantLFS:  true,
			wantSize: 10737418240,
		},
		{name: "invalid LFS pointer", content: types.LFSPrefix, wantSize: -1, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)
			req := &types.GetFileReq{
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      "p",
				RepoType:  types.ModelRepo,
			}
			repo.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: req.Namespace,
				Name:      req.Name,
				Ref:       req.Ref,
				Path:      req.Path,
				RepoType:  req.RepoType,
			}).Return(test.content, nil)

			lfs, size, err := repo.IsLfs(ctx, req)

			require.Equal(t, test.wantLFS, lfs)
			require.Equal(t, test.wantSize, size)
			if test.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestRepoComponent_IsLFSNotFound verifies wrapped lower-layer not-found errors are normalized.
func TestRepoComponent_IsLFSNotFound(t *testing.T) {
	testCases := []struct {
		name string
		err  error
	}{
		{name: "database repository not found", err: errorx.ErrDatabaseNoRows},
		{name: "git repository not found", err: errorx.ErrGitRepoNotFound},
		{name: "git file not found", err: errorx.ErrGitFileNotFound},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)
			req := &types.GetFileReq{
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      "p",
				RepoType:  types.ModelRepo,
			}
			repo.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: req.Namespace,
				Name:      req.Name,
				Ref:       req.Ref,
				Path:      req.Path,
				RepoType:  req.RepoType,
			}).Return("", fmt.Errorf("wrapped not-found error: %w", testCase.err))

			lfs, size, err := repo.IsLfs(ctx, req)

			require.False(t, lfs)
			require.Equal(t, int64(-1), size)
			require.ErrorIs(t, err, errorx.ErrNotFound)
		})
	}
}

func TestRepoComponent_HeadDownloadFile(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	mockedRepo := &database.Repository{Source: types.HuggingfaceSource, Private: false}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	)

	file := &types.File{Name: "zzz"}
	repo.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "path",
		RepoType:  types.ModelRepo,
	}).Return(file, nil)

	commit := &types.Commit{Message: "zzz"}
	repo.mocks.gitServer.EXPECT().GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		RepoType:  types.ModelRepo,
	}).Return(commit, nil)

	f, c, e := repo.HeadDownloadFile(ctx, &types.GetFileReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "path",
		RepoType:  types.ModelRepo,
	}, "user")
	require.Nil(t, e)
	require.Equal(t, file, f)
	require.Equal(t, commit, c)

}

// TestRepoComponent_HeadDownloadFileNotFound verifies a missing database repository is normalized.
func TestRepoComponent_HeadDownloadFileNotFound(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(
		ctx, types.ModelRepo, "ns", "n",
	).Return(nil, fmt.Errorf("wrapped database error: %w", errorx.ErrDatabaseNoRows))

	file, commit, err := repo.HeadDownloadFile(ctx, &types.GetFileReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "path",
		RepoType:  types.ModelRepo,
	}, "user")

	require.Nil(t, file)
	require.Nil(t, commit)
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

// TestRepoComponent_SDKDownloadFile verifies SDK downloads honor the explicit statistics flag.
func TestRepoComponent_SDKDownloadFile(t *testing.T) {
	for _, lfs := range []bool{false, true} {
		t.Run(fmt.Sprintf("is lfs: %v", lfs), func(t *testing.T) {
			ctx := context.TODO()
			repo := initializeTestRepoComponent(ctx, t)
			var limit int64
			if !lfs {
				limit = 6
			}

			mockedRepo := &database.Repository{}
			repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
				mockedRepo, nil,
			)

			if lfs {
				repo.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, mockedRepo.ID, downloadTestOID).Return(&database.LfsMetaObject{Existing: true}, nil).Once()

				repo.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Path:      "path",
					RepoType:  types.ModelRepo,
				}).Return(&types.File{LfsRelativePath: "qqq", LfsSHA256: downloadTestOID}, nil)

				reqParams := make(url.Values)
				reqParams.Set("response-content-disposition", fmt.Sprintf("attachment;filename=%s", "zzz"))
				repo.mocks.s3Client.EXPECT().PresignedGetObject(
					ctx, repo.lfsBucket, downloadTestKey, types.OssFileExpire, reqParams,
				).Return(&url.URL{Path: "foobar"}, nil)
			} else {
				repo.mocks.gitServer.EXPECT().GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{
					Namespace: "ns",
					Name:      "n",
					Ref:       "main",
					Path:      "path",
					RepoType:  types.ModelRepo,
					Limit:     limit,
				}).Return(nil, 100, nil)
			}

			a, b, c, err := repo.SDKDownloadFile(ctx, &types.GetFileReq{
				Namespace:   "ns",
				Name:        "n",
				Ref:         "main",
				Path:        "path",
				RepoType:    types.ModelRepo,
				Lfs:         lfs,
				SaveAs:      "zzz",
				CurrentUser: "user",
				Limit:       limit,
			}, "user")
			require.Nil(t, err)
			if lfs {
				require.Nil(t, a)
				require.Equal(t, int64(0), b)
				require.Equal(t, "foobar", c)
			} else {
				require.Nil(t, a)
				require.Equal(t, int64(100), b)
				require.Equal(t, "", c)
			}
		})
	}

	t.Run("count download", func(t *testing.T) {
		ctx := context.TODO()
		repo := initializeTestRepoComponent(ctx, t)
		mockedRepo := &database.Repository{}
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(mockedRepo, nil)
		repo.mocks.gitServer.EXPECT().GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{
			Namespace: "ns",
			Name:      "n",
			Ref:       "main",
			Path:      "path",
			RepoType:  types.ModelRepo,
		}).Return(nil, 100, nil)
		repo.mocks.stores.RepoMock().EXPECT().UpdateRepoFileDownloads(ctx, mockedRepo, mock.Anything, int64(1)).Return(nil)

		_, _, _, err := repo.SDKDownloadFile(ctx, &types.GetFileReq{
			Namespace:     "ns",
			Name:          "n",
			Ref:           "main",
			Path:          "path",
			RepoType:      types.ModelRepo,
			CurrentUser:   "user",
			CountDownload: true,
		}, "user")

		require.NoError(t, err)
	})
}

func TestRepoComponent_ListRuntimeFrameworkWithType(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	frames := []database.RuntimeFramework{
		{
			ID: 1, FrameName: "foo", FrameVersion: "v1", FrameImage: "i",
			Enabled: 1, ContainerPort: 321, Type: 12,
		},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().List(ctx, 1).Return(frames, nil)

	fs, err := repo.ListRuntimeFrameworkWithType(ctx, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(fs))
	require.Equal(t, types.RuntimeFramework{
		ID: 1, FrameName: "foo", FrameVersion: "v1", FrameImage: "i",
		Enabled: 1, ContainerPort: 321, Type: 12,
	}, fs[0])

}

func TestRepoComponent_ListRuntimeFramework(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{
				Name:     "safetensors",
				Category: "framework",
			},
		},
		Metadata: database.Metadata{
			Architecture: "qwen",
		},
	}, nil)

	frames := []database.RuntimeFramework{}
	frames = append(frames, database.RuntimeFramework{
		ID: 1, FrameName: "foo", FrameVersion: "v1",
		FrameImage: "i",
		Enabled:    1, ContainerPort: 321, Type: 12,
		ModelFormat: "safetensors",
	})
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, 1).Return(frames, nil)

	fs, err := repo.ListRuntimeFramework(ctx, types.ModelRepo, "ns", "n", 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(fs))
	require.Equal(t, types.RuntimeFramework{
		ID: 1, FrameName: "foo", FrameVersion: "v1", FrameImage: "i",
		Enabled: 1, ContainerPort: 321, Type: 12,
	}, fs[0])

}

func TestRepoComponent_ListRuntimeFramework_TypedDecisionsHidesOldSystemOneImages(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{Name: "safetensors", Category: "framework"},
			{Name: "decision-model"},
		},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "vllm", FrameVersion: "v0.32.0", FrameImage: "img:v0.32.0", ModelFormat: "safetensors"},
		{ID: 2, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "img:v0.24.0", ModelFormat: "safetensors"},
		{ID: 3, FrameName: "sglang", FrameVersion: "v0.5.22", FrameImage: "img:sglang", ModelFormat: "safetensors"},
		{ID: 4, FrameName: "laya", FrameVersion: "0.3.22", FrameImage: "img:laya", ModelFormat: "safetensors"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFramework(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	// The vllm image that predates SystemOne is dropped; engines outside the
	// SystemOne set stay listed.
	require.Len(t, list, 3)
	require.Equal(t, "vllm", list[0].FrameName)
	require.Equal(t, "v0.32.0", list[0].FrameVersion)
	require.Equal(t, "sglang", list[1].FrameName)
	require.Equal(t, "laya", list[2].FrameName)
}

func TestRepoComponent_ListRuntimeFramework_PlainModelKeepsOldSystemOneImages(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{Name: "safetensors", Category: "framework"},
			{Name: string(types.TextGeneration)},
		},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "vllm", FrameVersion: "v0.32.0", FrameImage: "img:v0.32.0", ModelFormat: "safetensors"},
		{ID: 2, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "img:v0.24.0", ModelFormat: "safetensors"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFramework(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	// Only decision models are filtered; a plain chat model keeps every image.
	require.Len(t, list, 2)
}

func TestRepoComponent_ListRuntimeFrameworkV2_TypedDecisionsHidesOldSystemOneImages(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{Name: "safetensors", Category: "framework"},
			{Name: "system-one"},
			{Name: "jev"},
		},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "img:v0.24.0", ModelFormat: "safetensors"},
		{ID: 2, FrameName: "vllm", FrameVersion: "v0.32.0", FrameImage: "img:v0.32.0", ModelFormat: "safetensors"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "vllm", list[0].FrameName)
	require.Len(t, list[0].Versions, 1)
	require.Equal(t, "v0.32.0", list[0].Versions[0].FrameVersion)
}

func TestRepoComponent_ListRuntimeFrameworkV2_PlainModelKeepsOldSystemOneImages(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{Name: "safetensors", Category: "framework"},
			{Name: string(types.TextGeneration)},
		},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "img:v0.24.0", ModelFormat: "safetensors"},
		{ID: 2, FrameName: "vllm", FrameVersion: "v0.32.0", FrameImage: "img:v0.32.0", ModelFormat: "safetensors"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	// Only decision models are filtered; a plain chat model keeps every version.
	require.Len(t, list, 1)
	require.Len(t, list[0].Versions, 2)
}

func TestRepoComponent_ListRuntimeFrameworkV2_VLLMFirstWhenDeployTypeInference(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:   123,
		Name: "test",
		Tags: []database.Tag{
			{
				Name:     "safetensors",
				Category: "framework",
			},
		},
		Metadata: database.Metadata{
			Architecture: "qwen",
		},
	}, nil)

	// frames order: amd-vllm, nvidia-vllm, vllm, sglang -> vllm should be moved to first when deploy_type=1
	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "amd-vllm", FrameVersion: "v1", FrameImage: "img:tag1", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 2, FrameName: "nvidia-vllm", FrameVersion: "v1", FrameImage: "img:tag2", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 3, FrameName: "vllm", FrameVersion: "v1", FrameImage: "img:tag3", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 4, FrameName: "sglang", FrameVersion: "v1", FrameImage: "img:tag4", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	require.Len(t, list, 4)
	// deploy_type=1: vllm must be first
	require.Equal(t, "vllm", list[0].FrameName)
	require.Equal(t, "amd-vllm", list[1].FrameName)
	require.Equal(t, "nvidia-vllm", list[2].FrameName)
	require.Equal(t, "sglang", list[3].FrameName)
}

func TestRepoComponent_ListRuntimeFrameworkV2_NoReorderWhenDeployTypeNotInference(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:       123,
		Name:     "test",
		Tags:     []database.Tag{{Name: "safetensors", Category: "framework"}},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "amd-vllm", FrameVersion: "v1", FrameImage: "img:tag1", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 2, FrameName: "vllm", FrameVersion: "v1", FrameImage: "img:tag2", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, 2).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", 2)
	require.Nil(t, err)
	require.Len(t, list, 2)
	// deploy_type!=1: keep original order
	require.Equal(t, "amd-vllm", list[0].FrameName)
	require.Equal(t, "vllm", list[1].FrameName)
}

func TestRepoComponent_ListRuntimeFrameworkV2_GroupIDIsFrameName(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:       123,
		Name:     "test",
		Tags:     []database.Tag{{Name: "safetensors", Category: "framework"}},
		Metadata: database.Metadata{Architecture: "Qwen2ForCausalLM"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 134, FrameName: "evalscope", FrameImage: "opencsghq/evalscope:1.11.1-cu130", Type: types.EvaluationType, ComputeType: "gpu", DriverVersion: "12.1"},
		{ID: 133, FrameName: "evalscope", FrameImage: "opencsghq/evalscope:1.11.1-cpu", Type: types.EvaluationType, ComputeType: "cpu"},
		{ID: 30, FrameName: "opencompass", FrameImage: "opencsghq/opencompass:0.4.2", Type: types.EvaluationType, ComputeType: "gpu", DriverVersion: "12.1"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"Qwen2ForCausalLM"}, types.EvaluationType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.EvaluationType)
	require.Nil(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "evalscope", list[0].ID)
	require.Len(t, list[0].Versions, 2)
	require.Equal(t, "opencompass", list[1].ID)
	require.Len(t, list[1].Versions, 1)
}

func TestRepoComponent_ListRuntimeFrameworkV2_VLLMAlreadyFirst(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:       123,
		Name:     "test",
		Tags:     []database.Tag{{Name: "safetensors", Category: "framework"}},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	frames := []database.RuntimeFramework{
		{ID: 1, FrameName: "vllm", FrameVersion: "v1", FrameImage: "img:tag1", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 2, FrameName: "sglang", FrameVersion: "v1", FrameImage: "img:tag2", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "vllm", list[0].FrameName)
	require.Equal(t, "sglang", list[1].FrameName)
}

func TestRepoComponent_ListRuntimeFrameworkV2_SortsVersionsByFrameVersionNewestFirst(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:       123,
		Name:     "test",
		Tags:     []database.Tag{{Name: "safetensors", Category: "framework"}},
		Metadata: database.Metadata{Architecture: "qwen"},
	}, nil)

	// frames arrive in store order (production queries return id desc);
	// FrameVersion is the config engine_version synced into the database and
	// is deliberately unsorted. Frame 99 has no FrameVersion (manually
	// created) and must sort last.
	frames := []database.RuntimeFramework{
		{ID: 88, FrameName: "vllm", FrameVersion: "0.31.0", FrameImage: "opencsghq/vllm:v0.31.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 77, FrameName: "vllm", FrameVersion: "0.25.0", FrameImage: "opencsghq/vllm:0.25.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 75, FrameName: "vllm", FrameVersion: "0.28.0", FrameImage: "opencsghq/vllm:v0.28.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 63, FrameName: "vllm", FrameVersion: "0.24.0", FrameImage: "opencsghq/vllm:v0.24.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 36, FrameName: "vllm", FrameVersion: "2.4", FrameImage: "opencsghq/vllm:2.4", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 35, FrameName: "vllm", FrameVersion: "0.8.5", FrameImage: "opencsghq/vllm:v0.8.5-dtk25.04", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 34, FrameName: "vllm", FrameVersion: "0.9.2", FrameImage: "opencsghq/vllm:v0.9.2-cu118", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 99, FrameName: "vllm", FrameImage: "opencsghq/vllm:v0.10.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 33, FrameName: "vllm", FrameVersion: "0.24.0", FrameImage: "opencsghq/vllm:v0.24.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 89, FrameName: "amd-vllm", FrameVersion: "0.28.0", FrameImage: "opencsghq/vllm:rocm7.2.1_vllm_0.28.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 74, FrameName: "amd-vllm", FrameVersion: "0.31.0", FrameImage: "opencsghq/vllm:rocm7.2.3_vllm_0.31.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 23, FrameName: "nvidia-sglang", FrameVersion: "25.10", FrameImage: "opencsghq/sglang:25.10-py3", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		{ID: 82, FrameName: "nvidia-sglang", FrameVersion: "25.12", FrameImage: "opencsghq/sglang:25.12-py3", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu", DriverVersion: "12.0"},
		// tei: cpu variant shares engine_version 1.7 with the gpu release
		{ID: 52, FrameName: "tei", FrameVersion: "1.7", FrameImage: "opencsghq/tei:cpu-1.7", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "cpu"},
		{ID: 51, FrameName: "tei", FrameVersion: "2.0", FrameImage: "opencsghq/tei:2.0", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu"},
		{ID: 53, FrameName: "tei", FrameVersion: "1.7", FrameImage: "opencsghq/tei:1.7", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "safetensors", ComputeType: "gpu"},
		// llama.cpp: cpu variant shares engine_version b11785; base tag comes
		// first in store order and must stay first
		{ID: 62, FrameName: "llama.cpp", FrameVersion: "b11785", FrameImage: "opencsghq/llama.cpp:b11785", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "gguf", ComputeType: "cpu"},
		{ID: 61, FrameName: "llama.cpp", FrameVersion: "b11785", FrameImage: "opencsghq/llama.cpp:b11785-cpu", Enabled: 1, ContainerPort: 8000, Type: 1, ModelFormat: "gguf", ComputeType: "cpu"},
		// llama-factory: the npu variant shares the base engine_version; the
		// gpu release carries build metadata in production data
		// (0.9.5+f6355ab), which does not compare equal and sorts first via
		// the longer-token tie-break
		{ID: 71, FrameName: "llama-factory", FrameVersion: "0.9.3", FrameImage: "opencsghq/llama-factory:0.9.3-dtk25.04", Enabled: 1, ContainerPort: 8000, Type: 2, ModelFormat: "safetensors", ComputeType: "dcu"},
		{ID: 72, FrameName: "llama-factory", FrameVersion: "0.9.5", FrameImage: "opencsghq/llama-factory:0.9.5-npu", Enabled: 1, ContainerPort: 8000, Type: 2, ModelFormat: "safetensors", ComputeType: "npu"},
		{ID: 70, FrameName: "llama-factory", FrameVersion: "0.9.5+f6355ab", FrameImage: "opencsghq/llama-factory:0.9.5", Enabled: 1, ContainerPort: 8000, Type: 2, ModelFormat: "safetensors", ComputeType: "gpu"},
	}
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByArchsNameAndType(ctx, "test", "safetensors", []string{"qwen"}, types.InferenceType).Return(frames, nil)

	list, err := repo.ListRuntimeFrameworkV2(ctx, types.ModelRepo, "ns", "n", types.InferenceType)
	require.Nil(t, err)
	require.Len(t, list, 6)

	// deploy_type=1 keeps vllm first
	require.Equal(t, "vllm", list[0].FrameName)
	require.Equal(t, []string{
		"2.4", "v0.31.0", "v0.28.0", "0.25.0", "v0.24.0", "v0.24.0", "v0.9.2-cu118", "v0.8.5-dtk25.04", "v0.10.0",
	}, frameworkVersionTags(list[0].Versions))
	// duplicate engine_versions keep store order (63 before 33)
	require.Equal(t, int64(63), list[0].Versions[4].ID)
	require.Equal(t, int64(33), list[0].Versions[5].ID)
	// empty frame_version sorts last
	require.Equal(t, int64(99), list[0].Versions[8].ID)

	require.Equal(t, "amd-vllm", list[1].FrameName)
	require.Equal(t, []string{"rocm7.2.3_vllm_0.31.0", "rocm7.2.1_vllm_0.28.0"}, frameworkVersionTags(list[1].Versions))

	require.Equal(t, "nvidia-sglang", list[2].FrameName)
	require.Equal(t, []string{"25.12-py3", "25.10-py3"}, frameworkVersionTags(list[2].Versions))

	// tei: 2.0 is first; cpu-1.7 and 1.7 share engine_version and keep store
	// order instead of comparing "cpu" against "2" lexicographically
	require.Equal(t, "tei", list[3].FrameName)
	require.Equal(t, []string{"2.0", "cpu-1.7", "1.7"}, frameworkVersionTags(list[3].Versions))

	// llama.cpp: same engine_version keeps store order; the -cpu suffix is
	// not treated as newer
	require.Equal(t, "llama.cpp", list[4].FrameName)
	require.Equal(t, []string{"b11785", "b11785-cpu"}, frameworkVersionTags(list[4].Versions))

	// llama-factory: build metadata (0.9.5+f6355ab) sorts deterministically
	// before the equal 0.9.5 variants, then 0.9.3
	require.Equal(t, "llama-factory", list[5].FrameName)
	require.Equal(t, []string{"0.9.5", "0.9.5-npu", "0.9.3-dtk25.04"}, frameworkVersionTags(list[5].Versions))
	require.Equal(t, int64(70), list[5].Versions[0].ID)
	require.Equal(t, int64(72), list[5].Versions[1].ID)
}

func TestCompareVersionTagsDesc(t *testing.T) {
	require.Negative(t, compareVersionTagsDesc("v0.31.0", "0.25.0"))
	require.Positive(t, compareVersionTagsDesc("0.9.2-cu118", "0.24.0"))
	require.Positive(t, compareVersionTagsDesc("0.5.12", "0.5.22-cu130"))
	require.Zero(t, compareVersionTagsDesc("0.31.0", "v0.31.0"))
	require.Zero(t, compareVersionTagsDesc("", ""))
	require.Positive(t, compareVersionTagsDesc("", "0.31.0"))
	require.Negative(t, compareVersionTagsDesc("0.27.1rc1-310p", "0.27.1rc1"))
}

func frameworkVersionTags(versions []types.RuntimeFramework) []string {
	tags := make([]string, 0, len(versions))
	for _, v := range versions {
		tags = append(tags, v.FrameVersion)
	}
	return tags
}

// TestRepoComponent_CreateRuntimeFramework checks the expected user query options.
func TestRepoComponent_CreateRuntimeFramework(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)

	frame := database.RuntimeFramework{
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 1}, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().Add(ctx, frame).Return(nil, nil)

	fn, err := repo.CreateRuntimeFramework(ctx, &types.RuntimeFrameworkReq{
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
		CurrentUser:   "user",
	})
	require.Nil(t, err)
	require.Equal(t, types.RuntimeFramework{
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
	}, *fn)

}

// TestRepoComponent_UpdateRuntimeFramework checks the expected user query options.
func TestRepoComponent_UpdateRuntimeFramework(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)

	frame := database.RuntimeFramework{
		ID:            123,
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 1}, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().Update(ctx, frame).Return(&frame, nil)

	fn, err := repo.UpdateRuntimeFramework(ctx, 123, &types.RuntimeFrameworkReq{
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
		CurrentUser:   "user",
	})
	require.Nil(t, err)
	require.Equal(t, types.RuntimeFramework{
		ID:            123,
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
	}, *fn)

}

// TestRepoComponent_DeleteRuntimeFramework checks the expected user query options.
func TestRepoComponent_DeleteRuntimeFramework(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)

	frame := database.RuntimeFramework{
		FrameName:     "fm",
		FrameVersion:  "v1",
		FrameImage:    "img",
		Enabled:       2,
		ContainerPort: 321,
		Type:          2,
	}
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 1}, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(123)).Return(&frame, nil)
	repo.mocks.stores.RuntimeFrameworkMock().EXPECT().Delete(ctx, frame).Return(nil)

	err := repo.DeleteRuntimeFramework(ctx, "user", 123)
	require.Nil(t, err)

}

func TestRepoComponent_ListDeploy(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID: 123,
	}, nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 123, Username: "user"}, nil)

	deploys := []database.Deploy{
		{ID: 123, DeployName: "foo", RepoID: 123, GitBranch: "main"},
	}
	repo.mocks.stores.DeployTaskMock().EXPECT().ListDeploy(ctx, types.ModelRepo, int64(123), int64(123), "user").Return(deploys, nil)

	ds, err := repo.ListDeploy(ctx, types.ModelRepo, "ns", "n", "user")
	require.Nil(t, err)
	require.Equal(t, 1, len(ds))
	require.Equal(t, types.DeployRequest{
		DeployID:   123,
		DeployName: "foo",
		RepoID:     123,
		GitBranch:  "main",
		Status:     "Pending",
	}, ds[0])
}

func TestRepoComponent_DeleteDeploy(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
	dr := types.DeployRequest{
		SpaceID:   0,
		DeployID:  3,
		Namespace: "ns",
		Name:      "n",
		ClusterID: "cluster",
	}
	repo.mocks.deployer.EXPECT().Purge(ctx, dr).Return(nil)
	repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
		RepoID:        1,
		UserUUID:      "uuid",
		OrderDetailID: 11,
		ClusterID:     "cluster",
		SecureLevel:   types.EndpointPublic,
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().DeleteDeploy(
		ctx, types.ModelRepo, int64(1), int64(3),
	).Return(nil)
	ur := &database.UserResources{}
	repo.mocks.stores.UserResourcesMock().EXPECT().FindUserResourcesByOrderDetailId(ctx, "uuid", int64(11)).Return(ur, nil)
	repo.mocks.stores.UserResourcesMock().EXPECT().UpdateDeployId(ctx, ur).Return(nil)

	err := repo.DeleteDeploy(ctx, types.DeployActReq{
		RepoType:    types.ModelRepo,
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "user",
		DeployID:    3,
	})
	require.Nil(t, err)

}

func TestRepoComponent_DeployDetail(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")

	repo.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster").Return(database.ClusterInfo{
		Zone: "z",
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(&database.Deploy{
		RepoID:        1,
		UserUUID:      "uuid",
		OrderDetailID: 11,
		ClusterID:     "cluster",
		SvcName:       "svc",
		Status:        deployStatus.Running,
		Type:          types.InferenceType,
		SecureLevel:   types.EndpointPublic,
	}, nil)

	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster").Return(true, nil)
	repo.mocks.deployer.EXPECT().GetReplica(ctx, types.DeployRequest{
		Namespace: "ns",
		Name:      "n",
		ClusterID: "cluster",
		SvcName:   "svc",
	}).Return(1, 2, []types.Instance{{Name: "i1"}}, nil)

	dp, err := repo.DeployDetail(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     1,
		DeployType:   2,
		InstanceName: "i1",
	})
	require.Nil(t, err)
	require.Equal(t, types.DeployRequest{
		RepoID:         1,
		ActualReplica:  1,
		DesiredReplica: 2,
		Status:         "Running",
		ClusterID:      "cluster",
		Instances:      []types.Instance{{Name: "i1"}},
		Private:        false,
		SecureLevel:    types.EndpointPublic,
		SvcName:        "svc",
		Endpoint:       "endpoint/svc",
		Type:           types.InferenceType,
		UserUUID:       "uuid",
		OwnerNamespace: "",
	}, *dp)

}

func TestRepoComponent_DeployDetailWithPD(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")

	pdConfig := &types.PDConfig{
		Enabled:         true,
		PrefillReplicas: 2,
		DecodeReplicas:  2,
		Prefill: &types.PDRoleRuntimeConfig{
			TP: 2, EP: 1, DP: 1, TotalGPUs: 2,
		},
		Decode: &types.PDRoleRuntimeConfig{
			TP: 2, EP: 1, DP: 1, TotalGPUs: 2,
		},
	}

	repo.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster").Return(database.ClusterInfo{
		Zone: "z",
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(&database.Deploy{
		RepoID:        1,
		UserUUID:      "uuid",
		OrderDetailID: 11,
		ClusterID:     "cluster",
		SvcName:       "svc",
		Status:        deployStatus.Running,
		PD:            pdConfig,
		SecureLevel:   types.EndpointPublic,
	}, nil)

	repo.mocks.deployer.EXPECT().CheckClusterHealthy(ctx, "cluster").Return(true, nil)
	repo.mocks.deployer.EXPECT().GetReplica(ctx, types.DeployRequest{
		Namespace: "ns",
		Name:      "n",
		ClusterID: "cluster",
		SvcName:   "svc",
	}).Return(1, 2, []types.Instance{{Name: "i1"}}, nil)

	dp, err := repo.DeployDetail(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     1,
		DeployType:   2,
		InstanceName: "i1",
	})
	require.Nil(t, err)

	// PD config should be populated in the response
	require.NotNil(t, dp.PD)
	require.True(t, dp.PD.Enabled)
	require.Equal(t, 2, dp.PD.PrefillReplicas)
	require.Equal(t, 2, dp.PD.DecodeReplicas)
	require.NotNil(t, dp.PD.Prefill)
	require.Equal(t, 2, dp.PD.Prefill.TP)
	require.NotNil(t, dp.PD.Decode)
	require.Equal(t, 2, dp.PD.Decode.TP)
}

func TestRepoComponent_DeployInstanceLogs(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockUserRepoAdminPermission(ctx, repo.mocks.stores, "user")
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(123)).Return(&database.Deploy{
		ID:            123,
		RepoID:        1,
		UserUUID:      "uuid",
		OrderDetailID: 11,
		ClusterID:     "cluster",
		SvcName:       "svc",
		Status:        deployStatus.Running,
		SecureLevel:   types.EndpointPublic,
	}, nil)

	m := &deploy.MultiLogReader{}
	repo.mocks.deployer.EXPECT().InstanceLogs(ctx, types.DeployRequest{
		DeployID:     123,
		Namespace:    "ns",
		Name:         "n",
		ClusterID:    "cluster",
		SvcName:      "svc",
		InstanceName: "i1",
	}).Return(m, nil)

	_, err := repo.DeployInstanceLogs(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     123,
		DeployType:   1,
		InstanceName: "i1",
	})
	require.Nil(t, err)

}

func TestRepoComponent_DeployStop_WithForce(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dr := types.DeployRequest{DeployID: 3, Namespace: "ns", Name: "n"}
	repo.mocks.deployer.EXPECT().Stop(ctx, dr).Return(nil)
	// Force=true should NOT call Exist
	repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
		ctx, types.ModelRepo, int64(0), int64(3),
	).Return(nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 2,
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
		UserID:      2,
		SecureLevel: types.EndpointPublic,
	}, nil)

	err := repo.DeployStop(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     3,
		DeployType:   1,
		InstanceName: "i1",
		Force:        true,
	})
	require.Nil(t, err)
}

func TestRepoComponent_DeployStop_ForceFalse_CallsExist(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dr := types.DeployRequest{DeployID: 3, Namespace: "ns", Name: "n"}
	repo.mocks.deployer.EXPECT().Stop(ctx, dr).Return(nil)
	// Force=false must still call Exist
	repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
		ctx, types.ModelRepo, int64(0), int64(3),
	).Return(nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 2,
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
		UserID:      2,
		SecureLevel: types.EndpointPublic,
	}, nil)

	err := repo.DeployStop(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     3,
		DeployType:   1,
		InstanceName: "i1",
		Force:        false,
	})
	require.Nil(t, err)
}

func TestRepoComponent_AllowAccessByRepoID(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.RepoMock().EXPECT().FindById(ctx, int64(123)).Return(&database.Repository{
		Path:           "foo/bar",
		RepositoryType: types.ModelRepo,
	}, nil)
	mockedRepo := &database.Repository{}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "foo", "bar").Return(
		mockedRepo, nil,
	)

	allow, err := repo.AllowAccessByRepoID(ctx, 123, "user")
	require.Nil(t, err)
	require.True(t, allow)
}

func TestRepoComponent_AllowAccessEndpoint(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(123)).Return(database.User{
		ID:       123,
		Username: "user",
	}, nil)

	allow, err := repo.AllowAccessEndpoint(ctx, "user", &database.Deploy{
		SecureLevel: types.EndpointPrivate,
		UserID:      123,
		RepoID:      456,
	})
	require.Nil(t, err)
	require.True(t, allow)
}

func TestRepoComponent_AllowAccessEndpoint_PublicRequiresLogin(t *testing.T) {
	// issue csghub-portal#3416: public endpoints require an authenticated user
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	allow, err := repo.AllowAccessEndpoint(ctx, "", &database.Deploy{
		SecureLevel: types.EndpointPublic,
		UserID:      123,
		RepoID:      456,
	})
	require.Nil(t, err)
	require.False(t, allow)
}

func TestRepoComponent_AllowAccessEndpoint_PrivateForbidden(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(123)).Return(database.User{
		ID:       123,
		Username: "owner",
	}, nil)

	// legacy deploy without owner_namespace stays creator-only
	allow, err := repo.AllowAccessEndpoint(ctx, "other", &database.Deploy{
		SecureLevel: types.EndpointPrivate,
		UserID:      123,
		RepoID:      456,
	})
	require.Nil(t, err)
	require.False(t, allow)
}

// TestRepoComponent_AllowAccessEndpoint_PrivateOrgMemberAllowed checks the expected user query options.
func TestRepoComponent_AllowAccessEndpoint_PrivateOrgMemberAllowed(t *testing.T) {
	for _, removed := range []bool{false, true} {
		ctx := context.TODO()
		repo := initializeTestRepoComponent(ctx, t)
		if removed {
			repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(123)).Return(database.User{}, sql.ErrNoRows)
		} else {
			repo.mocks.stores.UserMock().EXPECT().FindByID(ctx, int64(123)).Return(database.User{
				ID:       123,
				Username: "owner",
			}, nil)
		}
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{
			ID:   456,
			UUID: "member-uuid",
		}, nil)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "org1").Return(database.Namespace{
			UUID: "ns-uuid-1",
		}, nil)
		expectNamespacePermissionCheck(repo, rebac.NamespaceCanRead, true)

		allow, err := repo.AllowAccessEndpoint(ctx, "member", &database.Deploy{
			SecureLevel:    types.EndpointPrivate,
			UserID:         123,
			RepoID:         456,
			OwnerNamespace: "org1",
		})
		require.Nil(t, err)
		require.True(t, allow)
	}
}

func TestRepoComponent_AllowAccessDeploy(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(123)).Return(&database.Deploy{
		UserID: 123,
	}, nil)
	mockedRepo := &database.Repository{}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 123,
	}, nil)

	allow, err := repo.AllowAccessDeploy(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     123,
		DeployType:   1,
		InstanceName: "i1",
	})
	require.Nil(t, err)
	require.True(t, allow)
}

func TestRepoComponent_DeployStop(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dr := types.DeployRequest{DeployID: 3, Namespace: "ns", Name: "n"}
	repo.mocks.deployer.EXPECT().Stop(ctx, dr).Return(nil)
	repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
		ctx, types.ModelRepo, int64(0), int64(3),
	).Return(nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 2,
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
		UserID:      2,
		SecureLevel: types.EndpointPublic,
	}, nil)

	err := repo.DeployStop(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     3,
		DeployType:   1,
		InstanceName: "i1",
	})
	require.Nil(t, err)

}

// TestRepoComponent_DeployStop_OrderRelease preserves tolerant stops without leaving an order bound to Stopped.
func TestRepoComponent_DeployStop_OrderRelease(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name       string
		force      bool
		exists     bool
		existErr   error
		releaseErr error
	}{
		{name: "forced", force: true},
		{name: "already absent"},
		{name: "not found", existErr: sql.ErrNoRows},
		{name: "still running", exists: true},
		{name: "exist check failed", existErr: failure},
		{name: "forced release failed", force: true, releaseErr: failure},
		{name: "absent release failed", releaseErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			repo := initializeTestRepoComponent(ctx, t)
			dr := types.DeployRequest{DeployID: 3, OrderDetailID: 9, UserUUID: "billing-owner"}
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 2}, nil)
			repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
				ID: 3, UserID: 2, UserUUID: dr.UserUUID, OrderDetailID: dr.OrderDetailID, SecureLevel: types.EndpointPublic,
			}, nil)
			repo.mocks.deployer.EXPECT().Stop(ctx, dr).Return(context.DeadlineExceeded).Once()
			if !tc.force {
				repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(tc.exists, tc.existErr).Once()
			}
			accepted := tc.force || (!tc.exists && (tc.existErr == nil || errors.Is(tc.existErr, sql.ErrNoRows)))
			released := false
			if accepted {
				repo.mocks.deployer.EXPECT().ReleaseUserResourceByOrder(ctx, dr).Run(func(context.Context, types.DeployRequest) {
					released = tc.releaseErr == nil
				}).Return(tc.releaseErr).Once()
				if tc.releaseErr == nil {
					repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(ctx, types.ModelRepo, int64(0), int64(3)).
						Run(func(context.Context, types.RepositoryType, int64, int64) { require.True(t, released) }).Return(nil).Once()
				}
			}
			err := repo.DeployStop(ctx, types.DeployActReq{RepoType: types.ModelRepo, CurrentUser: "user", DeployID: 3, Force: tc.force})
			if accepted && tc.releaseErr == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				if tc.releaseErr != nil {
					require.ErrorIs(t, err, tc.releaseErr)
				}
				repo.mocks.stores.DeployTaskMock().AssertNotCalled(t, "StopDeploy", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			}
			if !accepted {
				repo.mocks.deployer.AssertNotCalled(t, "ReleaseUserResourceByOrder", mock.Anything, mock.Anything)
			}
		})
	}
}

func TestRepoComponent_DeployStop_ErrNoRows(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	dr := types.DeployRequest{DeployID: 3, Namespace: "ns", Name: "n"}
	repo.mocks.deployer.EXPECT().Stop(ctx, dr).Return(nil)
	repo.mocks.deployer.EXPECT().Exist(ctx, dr).Return(false, sql.ErrNoRows)
	repo.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
		ctx, types.ModelRepo, int64(0), int64(3),
	).Return(nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 2,
	}, nil)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(3)).Return(&database.Deploy{
		UserID:      2,
		SecureLevel: types.EndpointPublic,
	}, nil)

	err := repo.DeployStop(ctx, types.DeployActReq{
		RepoType:     types.ModelRepo,
		Namespace:    "ns",
		Name:         "n",
		CurrentUser:  "user",
		DeployID:     3,
		DeployType:   1,
		InstanceName: "i1",
	})
	require.Nil(t, err)

}

func TestRepoComponent_AllowReadAccessByDeployID(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(123)).Return(&database.Deploy{
		UserID: 123,
	}, nil)
	mockedRepo := &database.Repository{}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID: 123,
	}, nil)

	allow, err := repo.AllowReadAccessByDeployID(ctx, types.ModelRepo, "ns", "n", "user", 123)
	require.Nil(t, err)
	require.True(t, allow)
}

func TestRepoComponent_DeployStatus(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)

	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(123)).Return(&database.Deploy{
		ID:        1,
		SpaceID:   2,
		ModelID:   3,
		SvcName:   "svc",
		ClusterID: "cluster",
	}, nil)
	repo.mocks.deployer.EXPECT().Status(ctx, types.DeployRequest{
		DeployID:  1,
		SpaceID:   2,
		ModelID:   3,
		Namespace: "ns",
		Name:      "n",
		SvcName:   "svc",
		ClusterID: "cluster",
	}, true).Return("svc", 2, []types.Instance{{Name: "i1"}}, nil)
	status, err := repo.DeployStatus(ctx, types.ModelRepo, "ns", "n", 123)
	require.Nil(t, err)
	require.Equal(t, "Stopped", status.Status)
	require.Equal(t, []types.Instance{{Name: "i1"}}, status.Details)

}

func TestRepoComponent_Branches(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockedRepo := &database.Repository{Source: types.HuggingfaceSource, Private: false, DefaultBranch: "main"}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	).Once()
	expected := []types.Branch{{Name: "main"}, {Name: "foo"}}
	req := &types.GetBranchesReq{
		Namespace: "ns",
		Name:      "n",
		Per:       10,
		Page:      1,
		RepoType:  types.ModelRepo,
	}
	greq := gitserver.GetBranchesReq{
		Namespace: "ns",
		Name:      "n",
		Per:       10,
		Page:      1,
		RepoType:  types.ModelRepo,
	}
	repo.mocks.gitServer.EXPECT().GetRepoBranches(ctx, greq).Return(expected, nil).Once()

	bs, err := repo.Branches(ctx, req)
	require.Nil(t, err)
	require.Equal(t, expected, bs)
	require.True(t, bs[0].IsDefault)
	require.False(t, bs[1].IsDefault)

	// remote repo, err, return empty results
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	).Once()
	repo.mocks.gitServer.EXPECT().GetRepoBranches(ctx, greq).Return(nil, errors.New("err")).Once()
	bs, err = repo.Branches(ctx, req)
	require.Nil(t, err)
	require.Equal(t, []types.Branch{}, bs)

	// local repo, err, return error
	mockedRepo.Source = types.LocalSource
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	).Once()
	repo.mocks.gitServer.EXPECT().GetRepoBranches(ctx, greq).Return(nil, errors.New("err")).Once()
	_, err = repo.Branches(ctx, req)
	require.NotNil(t, err)

}

func TestRepoComponent_Tags(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	mockedRepo := &database.Repository{Source: types.HuggingfaceSource, Private: false, ID: 123}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	).Once()
	expected := []database.Tag{{Name: "foo"}}
	req := &types.GetTagsReq{
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.ModelRepo,
	}

	repo.mocks.stores.RepoMock().EXPECT().Tags(ctx, int64(123)).Return(expected, nil)

	ts, err := repo.Tags(ctx, req)
	require.Nil(t, err)
	require.Equal(t, expected, ts)

}

// TestRepoComponent_UpdateTags checks the expected user query options.
func TestRepoComponent_UpdateTags(t *testing.T) {
	ctx := context.TODO()
	repo := initializeTestRepoComponent(ctx, t)
	expectReBACCheck(repo, true)
	mockedRepo := &database.Repository{Source: types.HuggingfaceSource, Private: false, ID: 123}
	repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		mockedRepo, nil,
	).Once()
	repo.mocks.components.tag.EXPECT().UpdateRepoTagsByCategory(
		ctx, types.ModelTagScope, int64(123), "cat", []string{"foo", "bar"},
	).Return(nil)
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		RoleAssignments: superAdminRoleAssignments(),
	}, nil)

	err := repo.UpdateTags(ctx, "ns", "n", types.ModelRepo, "cat", "user", []string{"foo", "bar"})
	require.Nil(t, err)

}

func TestRepoComponent_GetFilePreviewCode(t *testing.T) {
	ctx := context.TODO()
	c := initializeTestRepoComponent(ctx, t)

	// Test case 1: file content is text
	txtContent := "Hello, World!"
	expected1 := types.FilePreviewCodeNormal
	result1 := c.getFilePreviewCode([]byte(txtContent))
	assert.Equal(t, expected1, result1)

	// Test case 2: file content is not text
	pngFileHeader := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a} // PNG file header
	expected2 := types.FilePreviewCodeNotText
	result2 := c.getFilePreviewCode(pngFileHeader)
	assert.Equal(t, expected2, result2)
}

// test for adjustMaxFileSize
func TestRepoComponent_AdjustMaxFileSize(t *testing.T) {
	ctx := context.TODO()
	c := initializeTestRepoComponent(ctx, t)
	maxFileSize := int64(0)
	expected := int64(100 * 9000)
	result := c.adjustMaxFileSize(maxFileSize)
	assert.Equal(t, expected, result)

	expected = int64(100 * 9000)
	maxFileSize = expected + 1
	result = c.adjustMaxFileSize(maxFileSize)
	assert.Equal(t, expected, result)
}

// TestRepoComponent_GetUserRepoPermissionUsesReBAC checks the expected user query options.
func TestRepoComponent_GetUserRepoPermissionUsesReBAC(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)
	repository := &database.Repository{ID: 42, Path: "organization/repository", Private: true}
	user := database.User{Username: "member", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()

	readCorrelationID := rebac.BatchCheckCorrelationID(0)
	writeCorrelationID := rebac.BatchCheckCorrelationID(1)
	adminCorrelationID := rebac.BatchCheckCorrelationID(2)
	request := rebac.BatchCheckRequest{Checks: []rebac.BatchCheckItem{
		{CorrelationID: readCorrelationID, Check: rebac.CheckRequest{
			Subject: rebac.UserSubject(user.UUID), Relation: rebac.RepositoryCanRead,
			Object: rebac.RepositoryObject(repository.ID), Consistency: rebac.ConsistencyHigher,
		}},
		{CorrelationID: writeCorrelationID, Check: rebac.CheckRequest{
			Subject: rebac.UserSubject(user.UUID), Relation: rebac.RepositoryCanWrite,
			Object: rebac.RepositoryObject(repository.ID), Consistency: rebac.ConsistencyHigher,
		}},
		{CorrelationID: adminCorrelationID, Check: rebac.CheckRequest{
			Subject: rebac.UserSubject(user.UUID), Relation: rebac.RepositoryCanAdmin,
			Object: rebac.RepositoryObject(repository.ID), Consistency: rebac.ConsistencyHigher,
		}},
	}}
	repoAuthorizerMock(repoComp).EXPECT().BatchCheck(ctx, request).Return(rebac.BatchCheckResult{Results: map[string]rebac.BatchCheckOutcome{
		readCorrelationID:  {Decision: rebac.Decision{Allowed: true}},
		writeCorrelationID: {Decision: rebac.Decision{Allowed: true}},
		adminCorrelationID: {Decision: rebac.Decision{Allowed: false}},
	}}, nil).Once()

	permission, err := repoComp.GetUserRepoPermission(ctx, user.Username, repository)
	require.NoError(t, err)
	require.Equal(t, &types.UserRepoPermission{CanRead: true, CanWrite: true, CanAdmin: false}, permission)
}

// TestRepoComponent_AdminRepositoryPermissions verifies only authorized requests bypass repository permissions.
func TestRepoComponent_AdminRepositoryPermissions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		authorized bool
		superAdmin bool
	}{
		{name: "authorized module administrator", authorized: true},
		{name: "legacy super administrator", superAdmin: true},
		{name: "ordinary user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.authorized {
				ctx = types.WithAdminAuthorization(ctx)
			}
			repo := initializeTestRepoComponent(ctx, t)
			repo.repositoryAccessCache = mockcache.NewMockRedisClient(t)
			user := database.User{Username: "user", UUID: "user-uuid"}
			if tc.superAdmin {
				user.RoleAssignments = superAdminRoleAssignments()
			}
			repository := &database.Repository{ID: 42, Private: true}
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).
				Return(user, nil).Times(4)
			allowed := tc.authorized
			if !allowed {
				repoAuthorizerMock(repo).EXPECT().BatchCheck(ctx, mock.Anything).Return(rebac.BatchCheckResult{
					Results: map[string]rebac.BatchCheckOutcome{
						rebac.BatchCheckCorrelationID(0): {},
						rebac.BatchCheckCorrelationID(1): {},
						rebac.BatchCheckCorrelationID(2): {},
					},
				}, nil).Once()
			}
			permission, err := repo.GetUserRepoPermission(ctx, user.Username, repository)
			require.NoError(t, err)
			require.Equal(t, &types.UserRepoPermission{CanRead: allowed, CanWrite: allowed, CanAdmin: allowed}, permission)
			for _, relation := range []rebac.Permission{rebac.RepositoryCanRead, rebac.RepositoryCanWrite, rebac.RepositoryCanAdmin} {
				if !allowed {
					repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
						Subject: rebac.UserSubject(user.UUID), Relation: relation,
						Object: rebac.RepositoryObject(repository.ID), Consistency: rebac.ConsistencyHigher,
					}).Return(rebac.Decision{Allowed: false}, nil).Once()
					if relation == rebac.RepositoryCanRead {
						repo.repositoryAccessCache.(*mockcache.MockRedisClient).EXPECT().Del(ctx, "repo:access:read:v2:user-uuid").Return(nil).Once()
					}
				}
				result, err := repo.CheckUserRepoPermission(ctx, user.Username, repository, relation)
				require.NoError(t, err)
				require.Equal(t, allowed, result)
			}
		})
	}
}

// TestRepoComponent_AdminAuthorizationKeepsPermissionValidation rejects unsupported permissions even for authorized requests.
func TestRepoComponent_AdminAuthorizationKeepsPermissionValidation(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	repo := initializeTestRepoComponent(ctx, t)
	allowed, err := repo.CheckUserRepoPermission(ctx, "module-admin", &database.Repository{ID: 42}, rebac.Permission("unsupported"))
	require.ErrorContains(t, err, "unsupported repository permission")
	require.False(t, allowed)
}

// TestRepoComponent_CheckUserRepoPermissionUsesRepository checks the expected user query options.
func TestRepoComponent_CheckUserRepoPermissionUsesRepository(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)
	repository := &database.Repository{ID: 42, Path: "organization/repository", Private: true}
	user := database.User{Username: "member", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
	repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RepositoryCanWrite,
		Object:      rebac.RepositoryObject(repository.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	allowed, err := repoComp.CheckUserRepoPermission(ctx, user.Username, repository, rebac.RepositoryCanWrite)
	require.NoError(t, err)
	require.True(t, allowed)
}

// TestRepoComponentCheckUserRepoPermissionInvalidatesPrivateReadDenial verifies only explicit private read denials clear the cache.
func TestRepoComponentCheckUserRepoPermissionInvalidatesPrivateReadDenial(t *testing.T) {
	t.Run("private read denial", func(t *testing.T) {
		ctx := context.Background()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.repositoryAccessCache = mockcache.NewMockRedisClient(t)
		cache := repoComp.repositoryAccessCache.(*mockcache.MockRedisClient)
		user := database.User{Username: "member", UUID: "private-denied-user-uuid"}
		repository := &database.Repository{ID: 42, Private: true}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, mock.AnythingOfType("rebac.CheckRequest")).Return(rebac.Decision{Allowed: false}, nil).Once()
		cache.EXPECT().Del(ctx, "repo:access:read:v2:private-denied-user-uuid").Return(errors.New("redis unavailable")).Once()

		allowed, err := repoComp.CheckUserRepoPermission(ctx, user.Username, repository, rebac.RepositoryCanRead)
		require.NoError(t, err)
		require.False(t, allowed)
	})

	t.Run("public read denial", func(t *testing.T) {
		ctx := context.Background()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.repositoryAccessCache = mockcache.NewMockRedisClient(t)
		user := database.User{Username: "member", UUID: "public-user-uuid"}
		repository := &database.Repository{ID: 42, Private: false}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, mock.AnythingOfType("rebac.CheckRequest")).Return(rebac.Decision{Allowed: false}, nil).Once()

		allowed, err := repoComp.CheckUserRepoPermission(ctx, user.Username, repository, rebac.RepositoryCanRead)
		require.NoError(t, err)
		require.True(t, allowed)
	})

	t.Run("provider error", func(t *testing.T) {
		ctx := context.Background()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.repositoryAccessCache = mockcache.NewMockRedisClient(t)
		user := database.User{Username: "member", UUID: "error-user-uuid"}
		repository := &database.Repository{ID: 42, Private: true}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, mock.AnythingOfType("rebac.CheckRequest")).Return(rebac.Decision{}, errors.New("rebac unavailable")).Once()

		allowed, err := repoComp.CheckUserRepoPermission(ctx, user.Username, repository, rebac.RepositoryCanRead)
		require.Error(t, err)
		require.False(t, allowed)
	})
}

// TestRepoComponent_checkCurrentUserPermission checks the expected user query options.
func TestRepoComponent_checkCurrentUserPermission(t *testing.T) {
	expectNamespaceCheck := func(repoComp *testRepoWithMocks, userUUID, namespaceUUID string, permission rebac.Permission, allowed bool) {
		repoAuthorizerMock(repoComp).EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject:  rebac.UserSubject(userUUID),
			Relation: permission,
			Object:   rebac.NamespaceObject(namespaceUUID),
		}).Return(rebac.Decision{Allowed: allowed}, nil)
	}

	t.Run("rejects non-namespace permission", func(t *testing.T) {
		repoComp := initializeTestRepoComponent(context.Background(), t)

		allowed, err := repoComp.CheckCurrentUserPermission(context.Background(), "user", "namespace", rebac.Permission("invalid"))
		require.Error(t, err)
		require.False(t, allowed)
	})

	t.Run("can read self-owned", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"
		ns.UUID = "namespace-uuid"
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(mock.Anything, ns.Path).Return(ns, nil)

		user := database.User{}
		user.Username = "user_name"
		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanRead, true)
		yes, err := repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanRead)
		require.True(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanWrite, true)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanWrite)
		require.True(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanAdmin, true)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanAdmin)
		require.True(t, yes)
		require.NoError(t, err)
	})

	t.Run("uses stored user namespace casing", func(t *testing.T) {
		ctx := context.Background()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "USER_NAME").Return(database.Namespace{
			NamespaceType: database.UserNamespace,
			Path:          "user_name",
			UUID:          "namespace-uuid",
		}, nil)
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user_name").Return(database.User{
			Username: "user_name",
			UUID:     "user-uuid",
		}, nil)
		expectNamespaceCheck(repoComp, "user-uuid", "namespace-uuid", rebac.NamespaceCanWrite, true)

		allowed, err := repoComp.CheckCurrentUserPermission(ctx, "user_name", "USER_NAME", rebac.NamespaceCanWrite)

		require.NoError(t, err)
		require.True(t, allowed)
	})

	t.Run("uses stored organization namespace casing", func(t *testing.T) {
		ctx := context.Background()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ORG_NAME").Return(database.Namespace{
			NamespaceType: database.OrgNamespace,
			Path:          "Org_Name",
			UUID:          "namespace-uuid",
		}, nil)
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "member").Return(database.User{
			Username: "member",
			UUID:     "user-uuid",
		}, nil)
		expectNamespaceCheck(repoComp, "user-uuid", "namespace-uuid", rebac.NamespaceCanWrite, true)

		allowed, err := repoComp.CheckCurrentUserPermission(ctx, "member", "ORG_NAME", rebac.NamespaceCanWrite)

		require.NoError(t, err)
		require.True(t, allowed)
	})

	t.Run("can not read other's", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name_other"
		ns.UUID = "namespace-uuid"
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(mock.Anything, ns.Path).Return(ns, nil)

		user := database.User{}
		user.Username = "user_name"
		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanRead, false)
		yes, err := repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanRead)
		require.False(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanWrite, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanWrite)
		require.False(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanAdmin, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanAdmin)
		require.False(t, yes)
		require.NoError(t, err)
	})

	t.Run("can not read org's if not org member", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		ns := database.Namespace{}
		ns.NamespaceType = "organization"
		ns.Path = "org_name"
		ns.UUID = "namespace-uuid"
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(mock.Anything, ns.Path).Return(ns, nil)

		user := database.User{}
		user.Username = "user_name"
		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)

		// The provider denies all requested relations for a non-member.
		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanRead, false)

		yes, err := repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanRead)
		require.False(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanWrite, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanWrite)
		require.False(t, yes)
		require.NoError(t, err)

		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanAdmin, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanAdmin)
		require.False(t, yes)
		require.NoError(t, err)
	})

	t.Run("can read org's as org member", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		ns := database.Namespace{}
		ns.NamespaceType = "organization"
		ns.Path = "org_name"
		ns.UUID = "namespace-uuid"
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(mock.Anything, ns.Path).Return(ns, nil)

		user := database.User{}
		user.Username = "user_name"
		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)

		// The provider returns the member's read-only decision.
		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanRead, true)

		//can read
		yes, err := repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanRead)
		require.True(t, yes)
		require.NoError(t, err)
		//can't write
		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanWrite, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanWrite)
		require.False(t, yes)
		require.NoError(t, err)
		//can't admin
		expectNamespaceCheck(repoComp, user.UUID, ns.UUID, rebac.NamespaceCanAdmin, false)
		yes, err = repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanAdmin)
		require.False(t, yes)
		require.NoError(t, err)
	})

	t.Run("global grant without organization access", func(t *testing.T) {
		ctx := context.Background()
		repo := initializeTestRepoComponent(ctx, t)
		user := database.User{Username: "admin", UUID: "user-uuid", RoleAssignments: superAdminRoleAssignments()}
		ns := database.Namespace{Path: "org", UUID: "namespace-uuid", NamespaceType: database.OrgNamespace}
		repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Times(3)
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, ns.Path).Return(ns, nil).Times(3)
		for _, permission := range []rebac.Permission{rebac.NamespaceCanRead, rebac.NamespaceCanWrite, rebac.NamespaceCanAdmin} {
			expectNamespaceCheck(repo, user.UUID, ns.UUID, permission, false)
			allowed, err := repo.CheckCurrentUserPermission(ctx, user.Username, ns.Path, permission)
			require.NoError(t, err)
			require.False(t, allowed)
		}
	})
	t.Run("authorized request bypasses namespace access", func(t *testing.T) {
		ctx := types.WithAdminAuthorization(context.Background())
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name_admin"

		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Times(3)

		yes, err := repoComp.CheckCurrentUserPermission(ctx, user.Username, "missing-namespace", rebac.NamespaceCanRead)
		require.True(t, yes)
		require.NoError(t, err)

		yes, err = repoComp.CheckCurrentUserPermission(ctx, user.Username, "missing-namespace", rebac.NamespaceCanWrite)
		require.True(t, yes)
		require.NoError(t, err)

		yes, err = repoComp.CheckCurrentUserPermission(ctx, user.Username, "missing-namespace", rebac.NamespaceCanAdmin)
		require.True(t, yes)
		require.NoError(t, err)
	})
}

// TestRepoComponent_LastCommit checks the expected user query options.
func TestRepoComponent_LastCommit(t *testing.T) {
	t.Run("can read self-owned", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&database.Repository{}, nil)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"
		ns.UUID = "namespace-uuid"
		repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(mock.Anything, ns.Path).Return(ns, nil)

		user := database.User{}
		user.Username = "user_name"
		user.UUID = "user-uuid"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)

		commit := &types.Commit{}
		repoComp.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, mock.Anything).Return(commit, nil)

		repoAuthorizerMock(repoComp).EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject: rebac.UserSubject(user.UUID), Relation: rebac.NamespaceCanRead, Object: rebac.NamespaceObject(ns.UUID),
		}).Return(rebac.Decision{Allowed: true}, nil)
		yes, err := repoComp.CheckCurrentUserPermission(context.Background(), user.Username, ns.Path, rebac.NamespaceCanRead)
		require.True(t, yes)
		require.NoError(t, err)

		actualCommit, err := repoComp.LastCommit(context.Background(), &types.GetCommitsReq{})
		require.NoError(t, err)
		require.Equal(t, commit, actualCommit)

	})

	t.Run("forbidden anonymous user to read private repo", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&database.Repository{
			// private repo don't allow read from other user
			Private: true,
		}, nil)

		actualCommit, err := repoComp.LastCommit(context.Background(), &types.GetCommitsReq{})
		require.Nil(t, actualCommit)
		require.ErrorIs(t, err, errorx.ErrForbidden)

	})
}

// TestRepoComponent_Tree checks the expected user query options.
func TestRepoComponent_Tree(t *testing.T) {
	{
		t.Run("can read self-owned", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			user := database.User{}
			user.Username = "user_name"
			repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
			expectReBACCheck(repoComp, true)

			ns := database.Namespace{}
			ns.NamespaceType = "user"
			ns.Path = "user_name"

			repo := &database.Repository{
				Private: true,
				User:    user,
				Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
				Source:  types.LocalSource,
			}
			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

			tree := []*types.File{}
			repoComp.mocks.gitServer.EXPECT().GetRepoFileTree(mock.Anything, mock.Anything).Return(tree, nil)

			actualTree, err := repoComp.Tree(context.Background(), &types.GetFileReq{
				Namespace:   ns.Path,
				Name:        repo.Name,
				Path:        "",
				RepoType:    types.ModelRepo,
				CurrentUser: user.Username,
			})
			require.Nil(t, err)
			require.Equal(t, tree, actualTree)

		})

		t.Run("forbidden anoymous user to read private repo", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&database.Repository{
				// private repo don't allow read from other user
				Private: true,
			}, nil)

			actualTree, err := repoComp.Tree(context.Background(), &types.GetFileReq{})
			require.Nil(t, actualTree)
			require.ErrorIs(t, err, errorx.ErrForbidden)
		})
	}

}

func TestRepoComponent_AllowReadAccess(t *testing.T) {
	t.Run("should return false if repo find return error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(&database.Repository{}, errors.New("error"))
		allow, err := repoComp.AllowReadAccess(ctx, types.ModelRepo, "namespace", "name", "user_name")
		require.Error(t, fmt.Errorf("failed to find repo, error: %w", err))
		require.False(t, allow)
	})
}

// TestRepoComponent_AllowWriteAccess checks the expected user query options.
func TestRepoComponent_AllowWriteAccess(t *testing.T) {
	t.Run("should return false if username is empty", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(&database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: false,
		}, nil)
		allow, err := repoComp.AllowWriteAccess(ctx, types.ModelRepo, "namespace", "name", "")
		require.Error(t, err, errorx.ErrUserNotFound)
		require.False(t, allow)
	})

	t.Run("should return false if repo find return error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(&database.Repository{}, errors.New("error"))
		allow, err := repoComp.AllowWriteAccess(ctx, types.ModelRepo, "namespace", "name", "user_name")
		require.Error(t, err, fmt.Errorf("failed to find repo, error: %w", err))
		require.False(t, allow)
	})

	t.Run("should return false if user has no write access for public repo", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repository := &database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: false,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(repository, nil)
		user := database.User{
			ID:       1,
			Username: "user_name",
			UUID:     "user-uuid",
			Email:    "user@example.com",
			RoleMask: "",
		}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     rebac.UserSubject(user.UUID),
			Relation:    rebac.RepositoryCanWrite,
			Object:      rebac.RepositoryObject(repository.ID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: false}, nil).Once()

		allow, err := repoComp.AllowWriteAccess(ctx, types.ModelRepo, "namespace", "name", user.Username)
		require.NoError(t, err)
		require.False(t, allow)
	})
}

// TestRepoComponent_AllowAdminAccess checks the expected user query options.
func TestRepoComponent_AllowAdminAccess(t *testing.T) {
	t.Run("should return false if username is empty", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(&database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: false,
		}, nil)
		allow, err := repoComp.AllowAdminAccess(ctx, types.ModelRepo, "namespace", "name", "")
		require.Error(t, err, errorx.ErrUserNotFound)
		require.False(t, allow)
	})

	t.Run("should return false if repo find return error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(&database.Repository{}, errors.New("error"))
		allow, err := repoComp.AllowAdminAccess(ctx, types.ModelRepo, "namespace", "name", "user_name")
		require.Error(t, err, fmt.Errorf("failed to find repo, error: %w", err))
		require.False(t, allow)
	})

	t.Run("should return false if user has no admin access for public repo", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repository := &database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: false,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(repository, nil)
		user := database.User{
			ID:       1,
			Username: "user_name",
			UUID:     "user-uuid",
			Email:    "user@example.com",
			RoleMask: "",
		}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     rebac.UserSubject(user.UUID),
			Relation:    rebac.RepositoryCanAdmin,
			Object:      rebac.RepositoryObject(repository.ID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: false}, nil).Once()

		allow, err := repoComp.AllowAdminAccess(ctx, types.ModelRepo, "namespace", "name", user.Username)
		require.NoError(t, err)
		require.False(t, allow)
	})
}

// TestRepoComponent_AllowReadAccessRepo checks the expected user query options.
func TestRepoComponent_AllowReadAccessRepo(t *testing.T) {
	t.Run("should return true if repo is public", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		allow, err := repoComp.AllowReadAccessRepo(ctx, &database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: false,
		}, "user_name")
		require.NoError(t, err)
		require.True(t, allow)
	})

	t.Run("should return false if repo is private and username is empty", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		allow, err := repoComp.AllowReadAccessRepo(ctx, &database.Repository{
			ID:      1,
			Name:    "name",
			Path:    "namespace/name",
			Private: true,
		}, "")
		require.Error(t, err, errorx.ErrUserNotFound)
		require.False(t, allow)
	})

	t.Run("should use repository read permission for a private repo", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repository := &database.Repository{ID: 42, Path: "namespace/name", Private: true}
		user := database.User{Username: "reader", UUID: "reader-uuid"}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
		repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     rebac.UserSubject(user.UUID),
			Relation:    rebac.RepositoryCanRead,
			Object:      rebac.RepositoryObject(repository.ID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: true}, nil).Once()

		allow, err := repoComp.AllowReadAccessRepo(ctx, repository, user.Username)

		require.NoError(t, err)
		require.True(t, allow)
	})
}

// TestRepoComponent_AllFilesUsesRepositoryPermission checks the expected user query options.
func TestRepoComponent_AllFilesUsesRepositoryPermission(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)
	repository := &database.Repository{ID: 42, Path: "namespace/name", Private: true}
	user := database.User{Username: "reader", UUID: "reader-uuid"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").Return(repository, nil)
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
	repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RepositoryCanRead,
		Object:      rebac.RepositoryObject(repository.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	want := &types.GetRepoFileTreeResp{}
	repoComp.mocks.gitServer.EXPECT().GetTree(ctx, types.GetTreeRequest{
		Ref:       "main",
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		Limit:     10,
		Cursor:    "cursor",
		Path:      "folder",
	}).Return(want, nil)

	got, err := repoComp.AllFiles(ctx, types.GetAllFilesReq{
		CurrentUser: user.Username,
		RepoType:    types.ModelRepo,
		Namespace:   "namespace",
		Name:        "name",
		Ref:         "main",
		Limit:       10,
		Cursor:      "cursor",
		Path:        "folder",
	})

	require.NoError(t, err)
	require.Same(t, want, got)
}

// TestRepoComponent_VisiableToUserUsesRepositoryPermission checks the expected user query options.
func TestRepoComponent_VisiableToUserUsesRepositoryPermission(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)
	privateRepo := &database.Repository{ID: 42, Path: "namespace/private", Private: true}
	publicRepo := &database.Repository{ID: 43, Path: "namespace/public", Private: false}
	user := database.User{Username: "reader", UUID: "reader-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
	repoAuthorizerMock(repoComp).EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.RepositoryCanRead,
		Object:      rebac.RepositoryObject(privateRepo.ID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	got, err := repoComp.VisiableToUser(ctx, []*database.Repository{privateRepo, publicRepo}, user.Username)

	require.NoError(t, err)
	require.Equal(t, []*database.Repository{privateRepo, publicRepo}, got)
}

// TestRepoComponent_TreeV2 checks the expected user query options.
func TestRepoComponent_TreeV2(t *testing.T) {
	{
		t.Run("can read self-owned", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			user := database.User{}
			user.Username = "user_name"
			repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
			expectReBACCheck(repoComp, true)

			ns := database.Namespace{}
			ns.NamespaceType = "user"
			ns.Path = "user_name"

			repo := &database.Repository{
				Private: true,
				User:    user,
				Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
				Source:  types.LocalSource,
			}
			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

			tree := &types.GetRepoFileTreeResp{}
			req := &types.GetTreeRequest{
				Namespace:   ns.Path,
				Name:        repo.Name,
				Path:        "go",
				RepoType:    types.ModelRepo,
				CurrentUser: user.Username,
				Limit:       100,
				Cursor:      "cc",
			}
			repoComp.mocks.gitServer.EXPECT().GetTree(mock.Anything, *req).Return(tree, nil)

			actualTree, err := repoComp.TreeV2(context.Background(), req)
			require.Nil(t, err)
			require.Equal(t, tree, actualTree)

		})

		t.Run("forbidden anoymous user to read private repo", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&database.Repository{
				// private repo don't allow read from other user
				Private: true,
			}, nil)

			actualTree, err := repoComp.TreeV2(context.Background(), &types.GetTreeRequest{})
			require.Nil(t, actualTree)
			require.ErrorIs(t, err, errorx.ErrForbidden)

		})
	}

}

// TestRepoComponent_TreeV2Remote checks the expected user query options.
func TestRepoComponent_TreeV2Remote(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
	expectReBACCheckTimes(repoComp, true, 3)

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
	repoComp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(1)).Return(nil, sql.ErrNoRows)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 0},
	).Return([]database.File{{Name: "f1"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 1},
	).Return([]database.File{{Name: "f2"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 2},
	).Return([]database.File{}, nil)

	req := &types.GetTreeRequest{
		Namespace:   ns.Path,
		Name:        repo.Name,
		Path:        "go",
		RepoType:    types.ModelRepo,
		CurrentUser: user.Username,
		Limit:       1,
	}

	files := []*types.File{}
	for {
		tree, err := repoComp.TreeV2(ctx, req)
		require.Nil(t, err)
		req.Cursor = tree.Cursor
		files = append(files, tree.Files...)
		if tree.Cursor == "" {
			break
		}
	}
	require.Equal(t, []*types.File{{Name: "f1"}, {Name: "f2"}}, files)
}

// TestRepoComponent_LogsTree checks the expected user query options.
func TestRepoComponent_LogsTree(t *testing.T) {
	{
		t.Run("can read self-owned", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			user := database.User{}
			user.Username = "user_name"
			repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
			expectReBACCheck(repoComp, true)

			ns := database.Namespace{}
			ns.NamespaceType = "user"
			ns.Path = "user_name"

			repo := &database.Repository{
				Private: true,
				User:    user,
				Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
				Source:  types.LocalSource,
			}
			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

			tree := &types.LogsTreeResp{}
			req := &types.GetLogsTreeRequest{
				Namespace:   ns.Path,
				Name:        repo.Name,
				Path:        "go",
				RepoType:    types.ModelRepo,
				CurrentUser: user.Username,
				Limit:       10,
				Offset:      5,
			}
			repoComp.mocks.gitServer.EXPECT().GetLogsTree(mock.Anything, *req).Return(tree, nil)

			actualTree, err := repoComp.LogsTree(context.Background(), req)
			require.Nil(t, err)
			require.Equal(t, tree, actualTree)

		})

		t.Run("forbidden anoymous user to read private repo", func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)

			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&database.Repository{
				// private repo don't allow read from other user
				Private: true,
			}, nil)

			actualTree, err := repoComp.LogsTree(context.Background(), &types.GetLogsTreeRequest{})
			require.Nil(t, actualTree)
			require.ErrorIs(t, err, errorx.ErrForbidden)

		})
	}

}

// TestRepoComponent_LogsTreeRemote checks the expected user query options.
func TestRepoComponent_LogsTreeRemote(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
	expectReBACCheckTimes(repoComp, true, 3)

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
	repoComp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(1)).Return(nil, sql.ErrNoRows)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 0},
	).Return([]database.File{{LastCommitMessage: "m1"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 1},
	).Return([]database.File{{LastCommitMessage: "m2"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 2},
	).Return([]database.File{}, nil)

	req := &types.GetLogsTreeRequest{
		Namespace:   ns.Path,
		Name:        repo.Name,
		Path:        "go",
		RepoType:    types.ModelRepo,
		CurrentUser: user.Username,
		Limit:       1,
		Offset:      0,
	}

	commits := []*types.CommitForTree{}
	for {
		tree, err := repoComp.LogsTree(ctx, req)
		require.Nil(t, err)
		commits = append(commits, tree.Commits...)
		if len(tree.Commits) == 0 {
			break
		}
		req.Offset += 1
	}
	require.Equal(t, []*types.CommitForTree{{Message: "m1"}, {Message: "m2"}}, commits)
}

func TestRepoComponent_FixRepoSource(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
		Mirror: database.Mirror{
			ID:        1,
			SourceUrl: "https://opencsg.com/abc/def.git",
		},
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindMirrorReposWithBatch(mock.Anything, 1000, 1).Return([]database.Repository{*repo}, nil)
	repoComp.mocks.stores.RepoMock().EXPECT().FindMirrorReposWithBatch(mock.Anything, 1000, 2).Return([]database.Repository{}, nil)
	repoComp.mocks.stores.RepoMock().EXPECT().BulkUpdateSourcePath(mock.Anything, mock.Anything).Return(nil)

	err := repoComp.FixRepoSource(ctx)
	require.Nil(t, err)
}

// TestRepoComponent_RemoteTree checks the expected user query options.
func TestRepoComponent_RemoteTree(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
	expectReBACCheckTimes(repoComp, true, 3)

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 0},
	).Return([]database.File{{Name: "f1"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 1},
	).Return([]database.File{{Name: "f2"}}, nil)
	repoComp.mocks.stores.FileMock().EXPECT().FindByParentPath(
		ctx, int64(1), "go", &types.OffsetPagination{Limit: 1, Offset: 2},
	).Return([]database.File{}, nil)

	req := &types.GetTreeRequest{
		Namespace:   ns.Path,
		Name:        repo.Name,
		Path:        "go",
		RepoType:    types.ModelRepo,
		CurrentUser: user.Username,
		Limit:       1,
	}

	files := []*types.File{}
	for {
		tree, err := repoComp.RemoteTree(ctx, req)
		require.Nil(t, err)
		req.Cursor = tree.Cursor
		files = append(files, tree.Files...)
		if tree.Cursor == "" {
			break
		}
	}
	require.Equal(t, []*types.File{{Name: "f1"}, {Name: "f2"}}, files)
}

// TestRepoComponent_GetRepoSizeByBranch checks the expected user query options.
func TestRepoComponent_GetRepoSizeByBranch(t *testing.T) {
	t.Run("should return repo size when user has read permission", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:      1,
			Private: true,
			User:    user,
			Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

		stats := database.RepositoryStatistics{TotalSize: 1024, LastCommitSize: 512}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDAndBranch(mock.Anything, repo.ID, "main").Return(&stats, nil)

		resp, err := repoComp.GetRepoSizeByBranch(ctx, types.ModelRepo, ns.Path, repo.Name, "main", user.Username)
		require.Nil(t, err)
		require.Equal(t, types.RepoSizeResponse{TotalSize: 1024, LastCommitSize: 512}, resp)
	})

	t.Run("should return error when repo not found", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "namespace", "name").Return(nil, errors.New("repo not found"))

		resp, err := repoComp.GetRepoSizeByBranch(ctx, types.ModelRepo, "namespace", "name", "main", "user_name")
		require.Error(t, err)
		require.Equal(t, types.RepoSizeResponse{}, resp)
	})

	t.Run("should return error when user has no read permission", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, false)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "other_user"

		repo := &database.Repository{
			ID:      1,
			Private: true,
			User:    database.User{Username: "other_user"},
			Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

		resp, err := repoComp.GetRepoSizeByBranch(ctx, types.ModelRepo, ns.Path, repo.Name, "main", user.Username)
		require.Error(t, err)
		require.Equal(t, types.RepoSizeResponse{}, resp)
	})

	t.Run("should return error when repo statistics not found", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:      1,
			Private: true,
			User:    user,
			Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)

		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDAndBranch(mock.Anything, repo.ID, "main").Return(nil, errorx.ErrNotFound)

		resp, err := repoComp.GetRepoSizeByBranch(ctx, types.ModelRepo, ns.Path, repo.Name, "main", user.Username)
		require.Error(t, err)
		require.Equal(t, types.RepoSizeResponse{}, resp)
		require.True(t, errors.Is(err, errorx.ErrNotFound))
	})
}

func TestRepoComponent_BatchGetRepoExtra(t *testing.T) {
	t.Run("super admin receives metadata only for readable repos", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "admin", "admin").Return(&rpc.User{
			UUID:       "admin-uuid",
			SuperAdmin: true,
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "admin-uuid", map[int64]bool{1: true})

		repos := []*database.Repository{
			{ID: 1, UserID: 10, Private: true, DefaultBranch: "main"},
			{ID: 2, UserID: 20, Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1, 2}).Return(repos, nil)

		stats := []*database.RepositoryStatistics{
			{RepositoryID: 1, Branch: "main", TotalSize: 1024, LastCommitSize: 100},
		}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{1}).Return(stats, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1, 2}, "admin")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 1, Size: 1024, LastCommitSize: 100}}, result)
	})

	t.Run("regular user can read own repos and public repos", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{{Name: "org1", UserID: 3}},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{1: true, 2: true})

		// Own repo, org repo, public repo, private unrelated repo
		repos := []*database.Repository{
			{ID: 1, UserID: 1, Path: "user1/repo1", Private: true, DefaultBranch: "main"},
			{ID: 2, UserID: 3, Path: "org1/repo2", Private: true, DefaultBranch: "main"},
			{ID: 3, UserID: 99, Path: "other/repo3", Private: false, DefaultBranch: "main"},
			{ID: 4, UserID: 99, Path: "other/repo4", Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1, 2, 3, 4}).Return(repos, nil)

		// Only repos 1, 2, 3 are readable
		stats := []*database.RepositoryStatistics{
			{RepositoryID: 1, Branch: "main", TotalSize: 100},
			{RepositoryID: 2, Branch: "main", TotalSize: 200},
			{RepositoryID: 3, Branch: "main", TotalSize: 300},
		}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{1, 2, 3}).Return(stats, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1, 2, 3, 4}, "user1")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 1, Size: 100}, {RepoID: 2, Size: 200}, {RepoID: 3, Size: 300}}, result)
	})

	t.Run("org member cannot read org creator personal private repos", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		// User "user1" belongs to org "org1" whose creator has UserID=3.
		// A private repo under the creator's personal namespace "creator"
		// (UserID=3, Path="creator/personal") must NOT be visible to the
		// org member, even though its UserID matches the org's UserID.
		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{{Name: "org1", UserID: 3}},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{1: true, 2: true})

		repos := []*database.Repository{
			{ID: 1, UserID: 1, Path: "user1/repo1", Private: true, DefaultBranch: "main"},
			{ID: 2, UserID: 3, Path: "org1/repo2", Private: true, DefaultBranch: "main"},
			{ID: 3, UserID: 99, Path: "other/repo3", Private: false, DefaultBranch: "main"},
			{ID: 4, UserID: 3, Path: "creator/personal", Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1, 2, 3, 4}).Return(repos, nil)

		// Only repos 1, 2, 3 are readable. Repo 4 has UserID=3 (matches
		// org's UserID) but lives under namespace "creator", which is NOT
		// in the user's accessible namespaces {"user1", "org1"}.
		stats := []*database.RepositoryStatistics{
			{RepositoryID: 1, Branch: "main", TotalSize: 100},
			{RepositoryID: 2, Branch: "main", TotalSize: 200},
			{RepositoryID: 3, Branch: "main", TotalSize: 300},
		}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{1, 2, 3}).Return(stats, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1, 2, 3, 4}, "user1")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 1, Size: 100}, {RepoID: 2, Size: 200}, {RepoID: 3, Size: 300}}, result)
	})

	t.Run("anonymous user can only read public repos", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repos := []*database.Repository{
			{ID: 1, UserID: 1, Private: true, DefaultBranch: "main"},
			{ID: 2, UserID: 2, Private: false, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1, 2}).Return(repos, nil)

		stats := []*database.RepositoryStatistics{
			{RepositoryID: 2, Branch: "main", TotalSize: 500},
		}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{2}).Return(stats, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{2}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{2}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1, 2}, "")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 2, Size: 500}}, result)
	})

	t.Run("repo without default branch is included with size 0", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{1: true})

		repos := []*database.Repository{
			{ID: 1, UserID: 1, Path: "user1/repo1", Private: true, DefaultBranch: ""},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return(repos, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 1, Size: 0}}, result)
	})

	t.Run("repo with default branch but no statistics gets size 0", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{1: true})

		repos := []*database.Repository{
			{ID: 1, UserID: 1, Path: "user1/repo1", Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return(repos, nil)

		stats := []*database.RepositoryStatistics{
			{RepositoryID: 1, Branch: "dev", TotalSize: 100},
		}
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{1}).Return(stats, nil)

		repoComp.mocks.stores.TagMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)
		repoComp.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1}).Return(nil, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Nil(t, err)
		require.Equal(t, []types.RepoExtraItem{{RepoID: 1, Size: 0}}, result)
	})

	t.Run("all repos filtered out returns empty map", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{})

		repos := []*database.Repository{
			{ID: 1, UserID: 99, Path: "other/repo1", Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return(repos, nil)

		result, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Nil(t, err)
		require.Empty(t, result)
	})

	t.Run("FindByIds error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return(nil, errors.New("db error"))

		_, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrBatchGetRepoExtraFailed))
	})

	t.Run("GetUserInfo error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return([]*database.Repository{
			{ID: 1, UserID: 1, Private: true},
		}, nil)
		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(nil, errors.New("rpc error"))

		_, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrBatchGetRepoExtraFailed))
	})

	t.Run("FindByRepositoryIDs error", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		repoComp.mocks.userSvcClient.EXPECT().GetUserInfo(ctx, "user1", "user1").Return(&rpc.User{
			ID:       1,
			UUID:     "user1-uuid",
			Username: "user1",
			Roles:    []string{},
			Orgs:     []rpc.Organization{},
		}, nil)
		expectBatchRepositoryRead(repoComp, ctx, "user1-uuid", map[int64]bool{1: true})

		repos := []*database.Repository{
			{ID: 1, UserID: 1, Path: "user1/repo1", Private: true, DefaultBranch: "main"},
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByIds(ctx, []int64{1}).Return(repos, nil)
		repoComp.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(ctx, []int64{1}).Return(nil, errors.New("db error"))

		_, err := repoComp.BatchGetRepoExtra(ctx, []int64{1}, "user1")
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrBatchGetRepoExtraFailed))
	})
}

// TestRepoComponent_DownloadCodeZip checks the expected user query options.
func TestRepoComponent_DownloadCodeZip(t *testing.T) {
	type packageWriteCall struct {
		repoType types.RepositoryType
		repoID   int64
		commitID string
		archive  []byte
	}

	requirePackageWrite := func(t *testing.T, packageWrites <-chan packageWriteCall) packageWriteCall {
		t.Helper()
		select {
		case call := <-packageWrites:
			return call
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for package write")
			return packageWriteCall{}
		}
	}

	requireNoPackageWrite := func(t *testing.T, packageWrites <-chan packageWriteCall) {
		t.Helper()
		select {
		case call := <-packageWrites:
			t.Fatalf("unexpected package write: %+v", call)
		case <-time.After(20 * time.Millisecond):
		}
	}

	t.Run("should use repository package when code branch package exists", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		packageWrites := make(chan packageWriteCall, 1)
		repoComp.packageReader = func(_ context.Context, repoType types.RepositoryType, repoID int64, branch, commitID string) ([]byte, bool) {
			require.Equal(t, types.CodeRepo, repoType)
			require.Equal(t, int64(42), repoID)
			require.Equal(t, "main", branch)
			require.Equal(t, "commit-main", commitID)
			return []byte("s3-code-zip"), true
		}
		repoComp.packageWriter = func(_ context.Context, repoType types.RepositoryType, repoID int64, commitID string, archive []byte) error {
			packageWrites <- packageWriteCall{repoType: repoType, repoID: repoID, commitID: commitID, archive: append([]byte(nil), archive...)}
			return nil
		}

		user := database.User{Username: "user_name", UUID: "user-uuid"}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)
		ns := database.Namespace{NamespaceType: "user", Path: "user_name"}
		repo := &database.Repository{
			ID:             42,
			Private:        true,
			User:           user,
			Path:           fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch:  "main",
			RepositoryType: types.CodeRepo,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "main",
			RepoType:  types.CodeRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-main"}}, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
		}, user.Username)
		require.NoError(t, err)
		require.Equal(t, []byte("s3-code-zip"), zipData)
		requireNoPackageWrite(t, packageWrites)
	})

	t.Run("should use repository package when skill branch package exists", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		packageWrites := make(chan packageWriteCall, 1)
		repoComp.packageReader = func(_ context.Context, repoType types.RepositoryType, repoID int64, branch, commitID string) ([]byte, bool) {
			require.Equal(t, types.SkillRepo, repoType)
			require.Equal(t, int64(42), repoID)
			require.Equal(t, "main", branch)
			require.Equal(t, "commit-main", commitID)
			return []byte("s3-skill-zip"), true
		}
		repoComp.packageWriter = func(_ context.Context, repoType types.RepositoryType, repoID int64, commitID string, archive []byte) error {
			packageWrites <- packageWriteCall{repoType: repoType, repoID: repoID, commitID: commitID, archive: append([]byte(nil), archive...)}
			return nil
		}

		user := database.User{Username: "user_name", UUID: "user-uuid"}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)
		ns := database.Namespace{NamespaceType: "user", Path: "user_name"}
		repo := &database.Repository{
			ID:             42,
			Private:        true,
			User:           user,
			Path:           fmt.Sprintf("%s/%s", ns.Path, "skill_name"),
			DefaultBranch:  "main",
			RepositoryType: types.SkillRepo,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.SkillRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "main",
			RepoType:  types.SkillRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-main"}}, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.SkillRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
		}, user.Username)
		require.NoError(t, err)
		require.Equal(t, []byte("s3-skill-zip"), zipData)
		requireNoPackageWrite(t, packageWrites)
	})

	t.Run("should fall back to git archive when package is missing", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		packageWrites := make(chan packageWriteCall, 1)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}
		repoComp.packageWriter = func(_ context.Context, repoType types.RepositoryType, repoID int64, commitID string, archive []byte) error {
			packageWrites <- packageWriteCall{repoType: repoType, repoID: repoID, commitID: commitID, archive: append([]byte(nil), archive...)}
			return nil
		}

		user := database.User{Username: "user_name", UUID: "user-uuid"}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)
		ns := database.Namespace{NamespaceType: "user", Path: "user_name"}
		repo := &database.Repository{
			ID:             42,
			Private:        true,
			User:           user,
			Path:           fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch:  "main",
			RepositoryType: types.CodeRepo,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "main",
			RepoType:  types.CodeRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-main"}}, nil)
		repoComp.mocks.gitServer.EXPECT().GetArchive(mock.Anything, gitserver.GetArchiveReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "commit-main",
			RepoType:  types.CodeRepo,
		}).Return([]byte("git-zip"), nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
		}, user.Username)
		require.NoError(t, err)
		require.Equal(t, []byte("git-zip"), zipData)
		writeCall := requirePackageWrite(t, packageWrites)
		require.Equal(t, types.CodeRepo, writeCall.repoType)
		require.Equal(t, int64(42), writeCall.repoID)
		require.Equal(t, "commit-main", writeCall.commitID)
		require.Equal(t, []byte("git-zip"), writeCall.archive)
	})

	t.Run("should fall back to requested revision when branch cannot resolve", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		packageWrites := make(chan packageWriteCall, 1)
		repoComp.packageWriter = func(_ context.Context, repoType types.RepositoryType, repoID int64, commitID string, archive []byte) error {
			packageWrites <- packageWriteCall{repoType: repoType, repoID: repoID, commitID: commitID, archive: append([]byte(nil), archive...)}
			return nil
		}

		user := database.User{Username: "user_name", UUID: "user-uuid"}
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)
		ns := database.Namespace{NamespaceType: "user", Path: "user_name"}
		repo := &database.Repository{
			ID:             42,
			Private:        true,
			User:           user,
			Path:           fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch:  "main",
			RepositoryType: types.CodeRepo,
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "v1.0.0",
			RepoType:  types.CodeRepo,
		}).Return(nil, errors.New("branch not found"))
		repoComp.mocks.gitServer.EXPECT().GetArchive(mock.Anything, gitserver.GetArchiveReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "v1.0.0",
			RepoType:  types.CodeRepo,
		}).Return([]byte("tag-zip"), nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "v1.0.0",
		}, user.Username)
		require.NoError(t, err)
		require.Equal(t, []byte("tag-zip"), zipData)
		requireNoPackageWrite(t, packageWrites)
	})

	t.Run("should return zip data when user has read permission and ref is provided", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:            1,
			Private:       true,
			User:          user,
			Path:          fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch: "main",
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "feature-branch",
			RepoType:  types.CodeRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-feature"}}, nil)

		expectedZip := []byte("zip-data")
		repoComp.mocks.gitServer.EXPECT().GetArchive(mock.Anything, gitserver.GetArchiveReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "commit-feature",
			RepoType:  types.CodeRepo,
		}).Return(expectedZip, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "feature-branch",
		}, user.Username)
		require.Nil(t, err)
		require.Equal(t, expectedZip, zipData)
	})

	t.Run("should use default branch when ref is empty", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:            1,
			Private:       true,
			User:          user,
			Path:          fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch: "main",
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "main",
			RepoType:  types.CodeRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-main"}}, nil)

		expectedZip := []byte("zip-data")
		repoComp.mocks.gitServer.EXPECT().GetArchive(mock.Anything, gitserver.GetArchiveReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "commit-main",
			RepoType:  types.CodeRepo,
		}).Return(expectedZip, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "",
		}, user.Username)
		require.Nil(t, err)
		require.Equal(t, expectedZip, zipData)
	})

	t.Run("should return error when repo not found", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}

		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, "namespace", "name").Return(nil, errors.New("repo not found"))

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: "namespace",
			Name:      "name",
			Revision:  "main",
		}, "user_name")
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrRepoNotFound))
		require.Nil(t, zipData)
	})

	t.Run("should return error when user has no read permission", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, false)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "other_user"

		repo := &database.Repository{
			ID:      1,
			Private: true,
			User:    database.User{Username: "other_user"},
			Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "main",
		}, user.Username)
		require.Error(t, err)
		require.Nil(t, zipData)
	})

	t.Run("should return error when git server fails", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)
		repoComp.packageReader = func(context.Context, types.RepositoryType, int64, string, string) ([]byte, bool) {
			return nil, false
		}

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:            1,
			Private:       true,
			User:          user,
			Path:          fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch: "main",
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)
		repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{
			Namespace: ns.Path,
			Name:      repo.Name,
			Ref:       "main",
			RepoType:  types.CodeRepo,
		}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "commit-main"}}, nil)

		repoComp.mocks.gitServer.EXPECT().GetArchive(mock.Anything, mock.Anything).Return(nil, errors.New("git server error"))

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "",
		}, user.Username)
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrRepoZipDownloadFailed))
		require.Nil(t, zipData)
	})

	t.Run("should return error when ref is empty and repo has no default branch", func(t *testing.T) {
		ctx := context.TODO()
		repoComp := initializeTestRepoComponent(ctx, t)

		user := database.User{}
		user.Username = "user_name"
		repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
		expectReBACCheck(repoComp, true)

		ns := database.Namespace{}
		ns.NamespaceType = "user"
		ns.Path = "user_name"

		repo := &database.Repository{
			ID:            1,
			Private:       true,
			User:          user,
			Path:          fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
			DefaultBranch: "",
		}
		repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.CodeRepo, ns.Path, repo.Name).Return(repo, nil)

		zipData, err := repoComp.DownloadRepoZip(ctx, types.DownloadRepoZipReq{
			RepoType:  types.CodeRepo,
			Namespace: ns.Path,
			Name:      repo.Name,
			Revision:  "",
		}, user.Username)
		require.Error(t, err)
		require.True(t, errors.Is(err, errorx.ErrRepoNoDefaultBranch))
		require.Nil(t, zipData)
	})
}

// TestRepoComponent_DiffBetweenTwoCommits checks the expected user query options.
func TestRepoComponent_DiffBetweenTwoCommits(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
	expectReBACCheck(repoComp, true)

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
	commit := &types.Commit{ID: "zzz"}
	repoComp.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, mock.Anything).Return(commit, nil)
	repoComp.mocks.gitServer.EXPECT().GetDiffBetweenTwoCommits(mock.Anything, mock.Anything).Return(&types.GiteaCallbackPushReq{
		Commits: []types.GiteaCallbackPushReq_Commit{
			{
				Added:    []string{"go"},
				Modified: []string{"add"},
				Removed:  []string{"abc"},
			},
		},
	}, nil)

	diff, err := repoComp.DiffBetweenTwoCommits(ctx, types.GetDiffBetweenCommitsReq{
		Namespace:    ns.Path,
		Name:         repo.Name,
		RepoType:     types.ModelRepo,
		LeftCommitID: "aaa",
		CurrentUser:  user.Username,
	})
	require.Equal(t, nil, err)
	require.Equal(t, []types.GiteaCallbackPushReq_Commit{
		{
			Added:    []string{"go"},
			Modified: []string{"add"},
			Removed:  []string{"abc"},
		},
	}, diff)
}

func TestRepoComponent_Preupload(t *testing.T) {
	for _, missingRules := range []bool{false, true} {
		t.Run(fmt.Sprintf("missingRules=%t", missingRules), func(t *testing.T) {
			ctx := context.TODO()
			repoComp := initializeTestRepoComponent(ctx, t)
			repoComp.config.Git.MaxUnLfsFileSize = 100000

			user := database.User{}
			user.Username = "user_name"
			repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil)
			expectReBACCheck(repoComp, true)

			ns := database.Namespace{}
			ns.NamespaceType = "user"
			ns.Path = "user_name"

			repo := &database.Repository{
				ID:      1,
				Private: true,
				User:    user,
				Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
				Source:  types.OpenCSGSource,
			}

			req := types.PreuploadReq{
				Namespace:   ns.Path,
				Name:        repo.Name,
				RepoType:    types.ModelRepo,
				Revision:    "revision",
				CurrentUser: user.Username,
				Files: []types.PreuploadFile{
					{
						Path:   "a.go",
						Sample: "",
						Size:   123,
					},
					{
						Path:   "b.example",
						Sample: "",
						Size:   1234,
					},
					{
						Path:   "c.parquet",
						Sample: "",
						Size:   123,
					},
					{
						Path:   "c.txt",
						Sample: "",
						Size:   10000000000,
					},
					{
						Path:   "dir",
						Sample: "",
						Size:   100,
					},
				},
			}

			repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
			repoComp.mocks.gitServer.EXPECT().GetFilesByRevisionAndPaths(mock.Anything, mock.Anything).Return([]*types.File{
				{
					Path: "a.go",
					SHA:  "sha",
				},
				{
					Path: "dir/a.go",
					SHA:  "sha",
				},
			}, nil)

			content := `
*.parquet filter=lfs diff=lfs merge=lfs -text
`
			encodedContent := base64.StdEncoding.EncodeToString([]byte(content))
			ignoreContent := `*.example`

			encodedIgnoreContent := base64.StdEncoding.EncodeToString([]byte(ignoreContent))
			attributesFile := &types.File{Content: encodedContent}
			ignoreFile := &types.File{Content: encodedIgnoreContent}
			var ruleErr error
			parquetMode := types.UploadModeLFS
			if missingRules {
				attributesFile, ignoreFile = nil, nil
				ruleErr = errorx.GitFileNotFound(errors.New("no tree entries for the requested path"), errorx.Ctx())
				parquetMode = types.UploadModeRegular
			}
			repoComp.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
				RepoType:  req.RepoType,
				Namespace: req.Namespace,
				Name:      req.Name,
				Ref:       req.Revision,
				Path:      GitAttributesFileName,
			}).Return(attributesFile, ruleErr)

			repoComp.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
				RepoType:  req.RepoType,
				Namespace: req.Namespace,
				Name:      req.Name,
				Ref:       req.Revision,
				Path:      GitIgnoreFileName,
			}).Return(ignoreFile, ruleErr)

			res, err := repoComp.Preupload(ctx, req)
			require.Equal(t, nil, err)
			require.Equal(t, &types.PreuploadResp{
				Files: []types.PreuploadRespFile{
					{
						OID:          "sha",
						Path:         "a.go",
						ShouldIgnore: false,
						UploadMode:   types.UploadModeRegular,
					},
					{
						OID:          "",
						Path:         "b.example",
						ShouldIgnore: !missingRules,
						UploadMode:   types.UploadModeRegular,
					},
					{
						OID:          "",
						Path:         "c.parquet",
						ShouldIgnore: false,
						UploadMode:   parquetMode,
					},
					{
						OID:          "",
						Path:         "c.txt",
						ShouldIgnore: false,
						UploadMode:   types.UploadModeLFS,
					},
					{
						OID:          "",
						Path:         "dir",
						ShouldIgnore: false,
						UploadMode:   types.UploadModeRegular,
						IsDir:        true,
					},
				},
			}, res)
		})
	}
}

func TestCommitFilesRequireRepositoryLFSObject(t *testing.T) {
	ctx := context.Background()
	const oid = "fc540792608c9ebf82be43f06fddb87ed455438c974cae7d233fe49e89c80523"
	content := base64.StdEncoding.EncodeToString([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 42"))
	for _, tc := range []struct {
		name      string
		meta      *database.LfsMetaObject
		wantError bool
	}{
		{"foreign oid", nil, true},
		{"missing object", &database.LfsMetaObject{Oid: oid, Size: 42}, true},
		{"size mismatch", &database.LfsMetaObject{Oid: oid, Size: 99, Existing: true}, true},
		{"verified upload", &database.LfsMetaObject{Oid: oid, Size: 42, Existing: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := initializeTestRepoComponent(ctx, t)
			repo := &database.Repository{ID: 7}
			var err error
			if tc.meta == nil {
				err = sql.ErrNoRows
			}
			c.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, repo.ID, oid).Return(tc.meta, err).Once()
			_, err = c.prepareFileActions(ctx, repo, gitserver.CommitFilesReq{CommitSession: true}, []types.CommitFileReq{
				{Path: "model", Action: types.CommitActionUpdate, Content: content},
			})
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
	t.Run("delete ignores attached pointer", func(t *testing.T) {
		c := initializeTestRepoComponent(ctx, t)
		_, err := c.prepareFileActions(ctx, &database.Repository{ID: 7}, gitserver.CommitFilesReq{}, []types.CommitFileReq{
			{Path: "model", Action: types.CommitActionDelete, Content: content},
		})
		require.NoError(t, err)
	})
	t.Run("migrated upload must match the size in repository storage", func(t *testing.T) {
		c := initializeTestRepoComponent(ctx, t)
		repo := &database.Repository{ID: 7, Migrated: true}
		store := c.mocks.stores.LfsMetaObjectMock()
		store.EXPECT().FindByOID(ctx, repo.ID, oid).Return(nil, sql.ErrNoRows).Twice()
		key := common.BuildLfsPath(repo.ID, oid, true)
		c.mocks.s3Client.EXPECT().StatObject(ctx, c.config.S3.Bucket, key, minio.StatObjectOptions{}).Return(minio.ObjectInfo{Size: 42}, nil).Twice()
		require.ErrorIs(t, c.checkCommitLFSPointer(ctx, repo, types.Pointer{Oid: oid, Size: 41}), types.ErrSizeMismatch)
		store.EXPECT().UpdateOrCreate(ctx, database.LfsMetaObject{Oid: oid, RepositoryID: 7, Size: 42, Existing: true}).Return(nil, nil).Once()
		require.NoError(t, c.checkCommitLFSPointer(ctx, repo, types.Pointer{Oid: oid, Size: 42}))
	})
	t.Run("XNet requires repo scoped upload", func(t *testing.T) {
		c := initializeTestRepoComponent(ctx, t)
		repo := &database.Repository{ID: 7, XnetEnabled: true}
		store := c.mocks.stores.LfsMetaObjectMock()
		store.EXPECT().FindByOID(ctx, repo.ID, oid).Return(nil, sql.ErrNoRows).Twice()
		req := &types.XetFileExistsReq{RepoID: "7", ObjectKey: oid}
		c.mocks.xnetClient.EXPECT().FileExists(ctx, req).Return(false, nil).Once()
		pointer := types.Pointer{Oid: oid, Size: 42}
		require.Error(t, c.checkCommitLFSPointer(ctx, repo, pointer))
		c.mocks.xnetClient.EXPECT().FileExists(ctx, req).Return(true, nil).Once()
		store.EXPECT().UpdateOrCreate(ctx, database.LfsMetaObject{Oid: oid, RepositoryID: 7, Size: 42, Existing: true}).Return(nil, nil).Once()
		require.NoError(t, c.checkCommitLFSPointer(ctx, repo, pointer))
	})
}

func TestCommitSessionLFSConflictDoesNotRewriteOwnership(t *testing.T) {
	ctx := context.Background()
	c := initializeCommitSessionTestComponent(ctx, t)
	p := testSessionPayload()
	user := database.User{Username: p.Username}
	repo := &database.Repository{ID: 7}
	expectReBACCheck(c, true)
	c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, p.RepoType, p.Namespace, p.Name).Return(repo, nil)
	c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, p.Username).Return(user, nil)
	for _, ref := range []string{p.StagingBranch, p.Revision} {
		branch := gitserver.GetBranchReq{
			RepoType: p.RepoType, Namespace: p.Namespace, Name: p.Name, Ref: ref, ExpectedRepoID: repo.ID,
		}
		c.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, branch).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: p.BaseSha}}, nil).Once()
	}
	oid := strings.Repeat("a", 64)
	content := base64.StdEncoding.EncodeToString([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 42"))
	c.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, repo.ID, oid).Return(&database.LfsMetaObject{Oid: oid, Size: 42, Existing: true}, nil).Once()
	c.mocks.gitServer.EXPECT().CommitFilesWithResult(ctx, mock.Anything).Return("", gitserver.ErrBranchUpdateConflict).Once()
	_, err := c.CommitSessionBatch(ctx, types.CommitSessionBatchReq{
		RepoType: p.RepoType, Namespace: p.Namespace, Name: p.Name, Revision: p.Revision,
		CurrentUser: p.Username, SessionID: testSessionToken(t, c, p), ExpectedOldSha: p.BaseSha,
		Files: []types.CommitFileReq{{Path: "model", Action: types.CommitActionUpdate, Content: content}},
	})
	require.ErrorIs(t, err, ErrCommitSessionConflict)
}

// TestRepoComponent_CommitFiles checks the expected user query options.
func TestRepoComponent_CommitFiles(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)

	user := database.User{}
	user.Username = "user_name"
	user.ID = 37
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Twice()
	expectReBACCheck(repoComp, true)

	ns := database.Namespace{}
	ns.NamespaceType = "user"
	ns.Path = "user_name"

	repo := &database.Repository{
		ID:      1,
		Private: true,
		User:    user,
		Path:    fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:  types.OpenCSGSource,
	}

	req := types.CommitFilesReq{
		Namespace:   ns.Path,
		Name:        repo.Name,
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: user.Username,
		Message:     "msg",
		StartSha:    "base",
		Files: []types.CommitFileReq{
			{
				Path:    "a.go",
				Action:  types.CommitActionUpdate,
				Content: "content",
			},
			{Path: "old.go", Action: types.CommitActionDelete},
		},
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, ns.Path, repo.Name).Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().CommitFiles(mock.Anything, gitserver.CommitFilesReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		RepoType:  req.RepoType,
		Revision:  req.Revision,
		Username:  user.Username,
		Email:     user.Email,
		Message:   req.Message,
		UserId:    user.ID,
		StartSha:  req.StartSha,
		Files: []gitserver.CommitFile{
			{
				Path:    "a.go",
				Content: "content=",
				Action:  gitserver.CommitActionUpdate,
			},
			{Path: "old.go", Action: gitserver.CommitActionDelete},
		},
	}).Return(nil)

	err := repoComp.CommitFiles(ctx, req)
	require.Equal(t, nil, err)
}

func TestRepoComponent_CommitFilesIgnoresPackageSyncFailure(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeTestRepoComponent(ctx, t)
	repoComp.repositoryPackageSyncer = newRepositoryPackageSyncer(repoComp.config, repoComp.mocks.stores.RepoMock(), repoComp.mocks.gitServer, repoComp.mocks.s3Client, nil)

	user := database.User{Username: "user_name", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Twice()
	expectReBACCheck(repoComp, true)

	ns := database.Namespace{NamespaceType: "user", Path: "user_name"}

	repo := &database.Repository{
		ID:             1,
		Private:        true,
		User:           user,
		Path:           fmt.Sprintf("%s/%s", ns.Path, "repo_name"),
		Source:         types.OpenCSGSource,
		RepositoryType: types.SkillRepo,
	}

	req := types.CommitFilesReq{
		Namespace:   ns.Path,
		Name:        "repo_name",
		RepoType:    types.SkillRepo,
		Revision:    "main",
		CurrentUser: user.Username,
		Message:     "msg",
		Files: []types.CommitFileReq{
			{
				Path:    "a.go",
				Action:  types.CommitActionUpdate,
				Content: "content",
			},
		},
	}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.SkillRepo, ns.Path, req.Name).Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().CommitFiles(mock.Anything, gitserver.CommitFilesReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		RepoType:  req.RepoType,
		Revision:  req.Revision,
		Username:  user.Username,
		Email:     user.Email,
		Message:   req.Message,
		Files: []gitserver.CommitFile{
			{
				Path:    "a.go",
				Content: "content=",
				Action:  gitserver.CommitActionUpdate,
			},
		},
	}).Return(nil)
	syncDone := expectAsyncPackageBranchResolveFailure(t, repoComp, types.SkillRepo, ns.Path, req.Name, req.Revision)

	err := repoComp.CommitFiles(ctx, req)
	require.NoError(t, err)
	requireAsyncPackageSyncAttempt(t, syncDone)
}

func TestRepoComponent_IsExists(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().Exists(ctx, types.ModelRepo, "namespace", "name").
		Return(true, nil).Once()

	exists, err := repoComp.IsExists(ctx, types.ModelRepo, "namespace", "name")
	require.NoError(t, err)
	require.True(t, exists)

	repoComp.mocks.stores.RepoMock().EXPECT().Exists(ctx, types.ModelRepo, "namespace", "name").
		Return(false, nil).Once()

	exists, err = repoComp.IsExists(ctx, types.ModelRepo, "namespace", "name")
	require.NoError(t, err)
	require.False(t, exists)

	repoComp.mocks.stores.RepoMock().EXPECT().Exists(ctx, types.ModelRepo, "namespace", "name").
		Return(false, errors.New("error")).Once()

	exists, err = repoComp.IsExists(ctx, types.ModelRepo, "namespace", "name")
	require.Error(t, err)
	require.False(t, exists)
}

func TestParseNDJson_LFSFileGeneration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	cfg.Git.MaxUnLfsFileSize = 10485760

	component := &repoComponentImpl{
		config: cfg,
	}

	// Test LFS file with specific values to verify the generated content
	requestBody := `{"key": "header", "value": {"summary": "LFS test"}}
{"key": "lfsFile", "value": {"path": "test.bin", "algo": "sha256", "oid": "abcdef123456", "size": 1024}}`

	req := httptest.NewRequest("POST", "/test", strings.NewReader(requestBody))
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	result, err := component.ParseNDJson(ctx)

	require.NoError(t, err)
	assert.Equal(t, "LFS test", result.Message)
	assert.Len(t, result.Files, 1)
	assert.Equal(t, "test.bin", result.Files[0].Path)
	assert.Equal(t, types.CommitActionCreate, result.Files[0].Action)

	// Verify the LFS pointer content is properly base64 encoded
	expectedBase64 := "dmVyc2lvbiBodHRwczovL2dpdC1sZnMuZ2l0aHViLmNvbS9zcGVjL3YxCm9pZCBzaGEyNTY6YWJjZGVmMTIzNDU2CnNpemUgMTAyNAo="
	assert.Equal(t, expectedBase64, result.Files[0].Content)
}

func TestParseNDJson_AllKeyTypes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	cfg.Git.MaxUnLfsFileSize = 10485760

	component := &repoComponentImpl{
		config: cfg,
	}

	// Test with all supported key types in one request
	requestBody := `{"key": "header", "value": {"summary": "Complete test", "description": "Testing all key types"}}
{"key": "file", "value": {"path": "regular.txt", "content": "cmVndWxhciBmaWxl"}}
{"key": "lfsFile", "value": {"path": "large.bin", "algo": "sha256", "oid": "123abc", "size": 5000}}
{"key": "deletedFile", "value": {"path": "remove.txt"}}
{"key": "deletedFolder", "value": {"path": "old_dir/"}}`

	req := httptest.NewRequest("POST", "/test", strings.NewReader(requestBody))
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	result, err := component.ParseNDJson(ctx)

	require.NoError(t, err)
	assert.Equal(t, "Complete test", result.Message)
	assert.Len(t, result.Files, 4)

	// Check regular file
	assert.Equal(t, "regular.txt", result.Files[0].Path)
	assert.Equal(t, "cmVndWxhciBmaWxl", result.Files[0].Content)
	assert.Equal(t, types.CommitActionCreate, result.Files[0].Action)

	// Check LFS file
	assert.Equal(t, "large.bin", result.Files[1].Path)
	assert.Equal(t, types.CommitActionCreate, result.Files[1].Action)

	// Check deleted file
	assert.Equal(t, "remove.txt", result.Files[2].Path)
	assert.Equal(t, "", result.Files[2].Content)
	assert.Equal(t, types.CommitActionDelete, result.Files[2].Action)

	// Check deleted folder
	assert.Equal(t, "old_dir/", result.Files[3].Path)
	assert.Equal(t, "", result.Files[3].Content)
	assert.Equal(t, types.CommitActionDelete, result.Files[3].Action)
}

func TestParseNDJson_AcceptsBase64ExpansionAtFileSizeLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const maxUnLfsFileSize = 1 << 20
	cfg := &config.Config{}
	cfg.Git.MaxUnLfsFileSize = maxUnLfsFileSize

	component := &repoComponentImpl{
		config: cfg,
	}

	// HF sends regular file content as Base64. A file at the configured raw size
	// limit therefore produces an NDJSON record larger than that limit.
	largeContent := base64.StdEncoding.EncodeToString(
		[]byte(strings.Repeat("a", maxUnLfsFileSize)),
	)
	largeFileJSON, err := json.Marshal(types.CommitFile{
		Path:    "tokenizer.json",
		Content: largeContent,
	})
	require.NoError(t, err)

	requestBody := fmt.Sprintf(`{"key": "header", "value": {"summary": "Large file commit"}}
{"key": "file", "value": %s}`, string(largeFileJSON))
	require.Greater(t, len(requestBody), maxUnLfsFileSize)

	req := httptest.NewRequest("POST", "/test", strings.NewReader(requestBody))
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	result, err := component.ParseNDJson(ctx)

	require.NoError(t, err)
	assert.Equal(t, "Large file commit", result.Message)
	assert.Len(t, result.Files, 1)
	assert.Equal(t, "tokenizer.json", result.Files[0].Path)
	assert.Equal(t, largeContent, result.Files[0].Content)
}

func TestParseNDJson_RejectsOversizedRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const maxUnLfsFileSize = 1 << 20
	component := &repoComponentImpl{
		config: &config.Config{},
	}
	component.config.Git.MaxUnLfsFileSize = maxUnLfsFileSize

	oversizedContent := base64.StdEncoding.EncodeToString(
		[]byte(strings.Repeat("a", 2*maxUnLfsFileSize)),
	)
	fileJSON, err := json.Marshal(types.CommitFile{
		Path:    "oversized.json",
		Content: oversizedContent,
	})
	require.NoError(t, err)

	requestBody := fmt.Sprintf(`{"key":"file","value":%s}`, fileJSON)
	req := httptest.NewRequest("POST", "/test", strings.NewReader(requestBody))
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	result, err := component.ParseNDJson(ctx)

	require.Error(t, err)
	assert.Nil(t, result)
}

func TestGetRepoUrl(t *testing.T) {
	tests := []struct {
		name     string
		repoType types.RepositoryType
		repoPath string
		expected string
	}{
		{
			name:     "Model repository",
			repoType: types.ModelRepo,
			repoPath: "namespace/model",
			expected: "/models/namespace/model",
		},
		{
			name:     "Dataset repository",
			repoType: types.DatasetRepo,
			repoPath: "namespace/dataset",
			expected: "/datasets/namespace/dataset",
		},
		{
			name:     "Space repository",
			repoType: types.SpaceRepo,
			repoPath: "namespace/space",
			expected: "/spaces/namespace/space",
		},
		{
			name:     "Code repository",
			repoType: types.CodeRepo,
			repoPath: "team/code",
			expected: "/codes/team/code",
		},
		{
			name:     "Prompt repository",
			repoType: types.PromptRepo,
			repoPath: "namespace/prompt",
			expected: "/prompts/library/namespace/prompt",
		},
		{
			name:     "MCP Server repository",
			repoType: types.MCPServerRepo,
			repoPath: "namespace/mcpserver",
			expected: "/mcp/servers/namespace/mcpserver",
		},
		{
			name:     "Unknown repository type",
			repoType: types.UnknownRepo,
			repoPath: "namespace/repo",
			expected: "",
		},
		{
			name:     "Empty repo path",
			repoType: types.ModelRepo,
			repoPath: "",
			expected: "",
		},
		{
			name:     "Empty repo type string",
			repoType: "",
			repoPath: "user/repo",
			expected: "",
		},
		{
			name:     "Invalid repo type",
			repoType: "invalid",
			repoPath: "user/repo",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := GetRepoUrl(tt.repoType, tt.repoPath)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRepoComponent_IsSyncing(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1}, nil)

	repoComp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(1)).Return(
		&database.Mirror{
			ID: 1,
			CurrentTask: &database.MirrorTask{
				ID:     1,
				Status: types.MirrorRepoSyncStart,
			},
		}, nil,
	).Once()

	syncing, err := repoComp.IsSyncing(ctx, types.ModelRepo, "namespace", "name")

	require.Nil(t, err)
	assert.True(t, syncing)

	repoComp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(1)).Return(nil, sql.ErrNoRows).Once()

	syncing, err = repoComp.IsSyncing(ctx, types.ModelRepo, "namespace", "name")

	require.Nil(t, err)
	assert.False(t, syncing)
}

func TestRepoComponent_ChangePath(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Dependency checks
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	repoComp.mocks.stores.ViewerMock().EXPECT().GetLastSuccessfulJobByRepoID(ctx, int64(1)).Return(nil, nil)
	repoComp.mocks.stores.AccountSyncQuotaStatementMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	repoComp.mocks.stores.AccountPriceMock().EXPECT().CountByResourceIDs(ctx, mock.Anything).Return(0, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
}

func TestRepoComponent_ChangePath_RepoHashed(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Dependency checks - no blocking entities
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	repoComp.mocks.stores.ViewerMock().EXPECT().GetLastSuccessfulJobByRepoID(ctx, int64(1)).Return(nil, nil)
	repoComp.mocks.stores.AccountSyncQuotaStatementMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	repoComp.mocks.stores.AccountPriceMock().EXPECT().CountByResourceIDs(ctx, mock.Anything).Return(0, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, database.Repository{
		TupleNamespacePath: "new",
		ID:                 1,
		Path:               "new/path",
		GitPath:            "models_new/path",
		Hashed:             true,
		RepositoryType:     types.ModelRepo,
	}).Return(&database.Repository{
		ID:             1,
		Path:           "new/path",
		GitPath:        "models_new/path",
		Hashed:         true,
		RepositoryType: types.ModelRepo,
	}, nil)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "namespace").Return(database.Namespace{
		Path: "namespace", NamespaceType: database.UserNamespace, User: database.User{UUID: "source-user-uuid"},
	}, nil)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "new").Return(database.Namespace{
		Path: "new", NamespaceType: database.UserNamespace, User: database.User{UUID: "target-user-uuid"},
	}, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.Nil(t, err)
}

func TestRepoComponent_ChangePath_NewNamespaceExists(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(&database.Repository{ID: 2}, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
}

func TestRepoComponent_ChangePath_NamespaceNotExist(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "newns").Return(false, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "newns/path",
	})

	require.NotNil(t, err)
	require.True(t, errors.Is(err, errorx.ErrTargetNamespaceNotFound))
}

// TestRepoComponent_TransferOwnership_Success checks the expected user query options.
func TestRepoComponent_TransferOwnership_Success(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace (user type)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sourceuser").
		Return(database.Namespace{Path: "sourceuser", NamespaceType: database.UserNamespace, User: database.User{UUID: "source-user-uuid"}}, nil)
	// Mock target namespace (org type, user has admin role via membership)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetorg").
		Return(database.Namespace{Path: "targetorg", NamespaceType: database.OrgNamespace, UserID: 99}, nil)
	// Mock current user (non-platform-admin, username matches source)
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "sourceuser").
		Return(database.User{RoleMask: ""}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)

	// Mock source repo exists and is hashed
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "sourceuser", "reponame").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "sourceuser/reponame", RepositoryType: types.ModelRepo}, nil)
	// Mock target path does not exist
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "targetorg", "reponame").
		Return(nil, sql.ErrNoRows)

	// Dependency checks - no blocking entities
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "sourceuser/reponame").Return(0, nil)
	repoComp.mocks.stores.ViewerMock().EXPECT().GetLastSuccessfulJobByRepoID(ctx, int64(1)).Return(nil, nil)
	repoComp.mocks.stores.AccountSyncQuotaStatementMock().EXPECT().CountByRepoPath(ctx, "sourceuser/reponame").Return(0, nil)
	repoComp.mocks.stores.AccountPriceMock().EXPECT().CountByResourceIDs(ctx, mock.Anything).Return(0, nil)

	// Mock UpdateRepo
	repoComp.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, database.Repository{
		TupleNamespacePath: "targetorg",
		ID:                 1,
		UserID:             99,
		Path:               "targetorg/reponame",
		GitPath:            "models_targetorg/reponame",
		Hashed:             true,
		RepositoryType:     types.ModelRepo,
	}).Return(nil, nil)
	// TransferOwnership loads both namespace records again for ReBAC synchronization.
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sourceuser").
		Return(database.Namespace{Path: "sourceuser", NamespaceType: database.UserNamespace, User: database.User{UUID: "source-user-uuid"}}, nil)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetorg").
		Return(database.Namespace{Path: "targetorg", NamespaceType: database.OrgNamespace, UserID: 99}, nil)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "sourceuser",
		Name:         "reponame",
		NewNamespace: "targetorg",
		CurrentUser:  "sourceuser",
	})

	require.Nil(t, err)
}

// TestRepoComponent_TransferOwnership_NoSourcePermission checks the expected user query options.
func TestRepoComponent_TransferOwnership_NoSourcePermission(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace (user type, different from current user)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "otheruser").
		Return(database.Namespace{Path: "otheruser", NamespaceType: database.UserNamespace}, nil)
	// Mock current user (non-admin, different from source namespace)
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "currentuser").
		Return(database.User{RoleMask: ""}, nil)

	// Mock source repo exists
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "otheruser", "reponame").
		Return(&database.Repository{ID: 1}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, false)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "otheruser",
		Name:         "reponame",
		NewNamespace: "targetuser",
		CurrentUser:  "currentuser",
	})

	require.NotNil(t, err)
	assert.True(t, errors.Is(err, errorx.ErrNoSourceTransferPermission))
}

// TestRepoComponent_TransferOwnership_NoTargetPermission checks the expected user query options.
func TestRepoComponent_TransferOwnership_NoTargetPermission(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace (user type, current user matches = has admin permission)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "currentuser").
		Return(database.Namespace{Path: "currentuser", NamespaceType: database.UserNamespace}, nil)
	// Mock target namespace (user type, different from current user = no permission)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetuser").
		Return(database.Namespace{Path: "targetuser", NamespaceType: database.UserNamespace}, nil)
	// Mock current user
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "currentuser").
		Return(database.User{RoleMask: ""}, nil)

	// Mock source repo exists
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "currentuser", "reponame").
		Return(&database.Repository{ID: 1}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, false)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "currentuser",
		Name:         "reponame",
		NewNamespace: "targetuser",
		CurrentUser:  "currentuser",
	})

	require.NotNil(t, err)
	assert.True(t, errors.Is(err, errorx.ErrNoTargetTransferPermission))
}

// TestRepoComponent_TransferOwnership_SameNamespace checks the expected user query options.
func TestRepoComponent_TransferOwnership_SameNamespace(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace (user type)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sameuser").
		Return(database.Namespace{Path: "sameuser", NamespaceType: database.UserNamespace}, nil)
	// Mock current user
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "sameuser").
		Return(database.User{RoleMask: ""}, nil)

	// Mock source repo exists
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "sameuser", "reponame").
		Return(&database.Repository{ID: 1}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "sameuser",
		Name:         "reponame",
		NewNamespace: "sameuser",
		CurrentUser:  "sameuser",
	})

	require.NotNil(t, err)
	assert.True(t, errors.Is(err, errorx.ErrTransferSameNamespace))
}

// TestRepoComponent_TransferOwnership_TargetExists checks the expected user query options.
func TestRepoComponent_TransferOwnership_TargetExists(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sourceuser").
		Return(database.Namespace{Path: "sourceuser", NamespaceType: database.UserNamespace}, nil)
	// Mock target namespace (org type)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetorg").
		Return(database.Namespace{Path: "targetorg", NamespaceType: database.OrgNamespace}, nil)
	// Mock current user
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "sourceuser").
		Return(database.User{RoleMask: ""}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)

	// Mock source repo exists and is hashed
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "sourceuser", "reponame").
		Return(&database.Repository{ID: 1, Hashed: true}, nil)
	// Mock target path already exists
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "targetorg", "reponame").
		Return(&database.Repository{ID: 2}, nil)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "sourceuser",
		Name:         "reponame",
		NewNamespace: "targetorg",
		CurrentUser:  "sourceuser",
	})

	require.NotNil(t, err)
	assert.True(t, errors.Is(err, errorx.ErrTransferTargetExists))
}

// TestRepoComponent_TransferOwnership_NotHashed checks the expected user query options.
func TestRepoComponent_TransferOwnership_NotHashed(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sourceuser").
		Return(database.Namespace{Path: "sourceuser", NamespaceType: database.UserNamespace}, nil)
	// Mock target namespace (org type)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetorg").
		Return(database.Namespace{Path: "targetorg", NamespaceType: database.OrgNamespace}, nil)
	// Mock current user
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "sourceuser").
		Return(database.User{RoleMask: ""}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)

	// Mock source repo exists but NOT hashed
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "sourceuser", "reponame").
		Return(&database.Repository{ID: 1, Hashed: false}, nil)
	// Mock target path does not exist
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "targetorg", "reponame").
		Return(nil, sql.ErrNoRows)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "sourceuser",
		Name:         "reponame",
		NewNamespace: "targetorg",
		CurrentUser:  "sourceuser",
	})

	require.NotNil(t, err)
	assert.True(t, errors.Is(err, errorx.ErrTransferNotSupported))
}

// TestRepoComponent_TransferOwnership_DependencyExists checks the expected user query options.
func TestRepoComponent_TransferOwnership_DependencyExists(t *testing.T) {
	ctx := context.Background()
	repoComp := initializeTestRepoComponent(ctx, t)

	// Mock source namespace
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "sourceuser").
		Return(database.Namespace{Path: "sourceuser", NamespaceType: database.UserNamespace}, nil)
	// Mock target namespace (org type)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "targetorg").
		Return(database.Namespace{Path: "targetorg", NamespaceType: database.OrgNamespace}, nil)
	// Mock current user
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "sourceuser").
		Return(database.User{RoleMask: ""}, nil)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)
	expectNamespacePermissionCheck(repoComp, rebac.NamespaceCanAdmin, true)

	// Mock source repo exists and is hashed
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "sourceuser", "reponame").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "sourceuser/reponame", RepositoryType: types.ModelRepo}, nil)
	// Mock target path does not exist
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "targetorg", "reponame").
		Return(nil, sql.ErrNoRows)

	// Has deploy tasks - blocks the transfer and short-circuits remaining checks
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(5, nil)

	err := repoComp.TransferOwnership(ctx, types.TransferRepoReq{
		RepoType:     types.ModelRepo,
		Namespace:    "sourceuser",
		Name:         "reponame",
		NewNamespace: "targetorg",
		CurrentUser:  "sourceuser",
	})

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "cannot change path")
	require.Contains(t, err.Error(), "the following dependent entities exist: deploy tasks")
	require.True(t, errors.Is(err, errorx.ErrChangePathBlocked))
}

func TestRepoComponent_ChangePath_DependencyExists(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Has deploy tasks - short-circuits immediately
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(5, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "cannot change path")
	require.Contains(t, err.Error(), "the following dependent entities exist: deploy tasks")
	require.True(t, errors.Is(err, errorx.ErrChangePathBlocked))
}

func TestRepoComponent_ChangePath_DependencyShortCircuits(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Deploy passes
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	// Argo workflows block - should return immediately, skipping remaining checks
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(5, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "cannot change path")
	require.Contains(t, err.Error(), "the following dependent entities exist: argo workflows")
	require.True(t, errors.Is(err, errorx.ErrChangePathBlocked))
}

func TestRepoComponent_ChangePath_DependencyCheckError(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Deploy task check fails - first check, so it returns immediately
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, errors.New("db error"))

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "failed to check deploy tasks")
}

func TestRepoComponent_ChangePath_DataviewerJobBlocked(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Deploy tasks - not blocked
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	// Argo workflows - not blocked
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	// Dataviewer job - last successful job has non-empty card_data, blocks path change
	repoComp.mocks.stores.ViewerMock().EXPECT().GetLastSuccessfulJobByRepoID(ctx, int64(1)).
		Return(&database.DataviewerJob{ID: 1, RepoID: 1, Status: 2, CardData: "has-data"}, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "cannot change path")
	require.Contains(t, err.Error(), "the following dependent entities exist: dataviewers")
	require.True(t, errors.Is(err, errorx.ErrChangePathBlocked))
}

func TestRepoComponent_ChangePath_DataviewerJobEmptyCardData(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "name").
		Return(&database.Repository{ID: 1, Hashed: true, Path: "namespace/name", RepositoryType: types.ModelRepo}, nil)

	repoComp.mocks.stores.NamespaceMock().EXPECT().Exists(ctx, "new").Return(true, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "new", "path").
		Return(nil, sql.ErrNoRows)

	// Deploy tasks - not blocked
	repoComp.mocks.stores.DeployTaskMock().EXPECT().CountByRepoID(ctx, int64(1)).Return(0, nil)
	// Argo workflows - not blocked
	repoComp.mocks.stores.WorkflowMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	// Dataviewer job - last successful job has empty card_data, path change allowed
	repoComp.mocks.stores.ViewerMock().EXPECT().GetLastSuccessfulJobByRepoID(ctx, int64(1)).
		Return(&database.DataviewerJob{ID: 1, RepoID: 1, Status: 2, CardData: ""}, nil)
	// Still passes dataviewer check, running remaining checks
	repoComp.mocks.stores.AccountSyncQuotaStatementMock().EXPECT().CountByRepoPath(ctx, "namespace/name").Return(0, nil)
	repoComp.mocks.stores.AccountPriceMock().EXPECT().CountByResourceIDs(ctx, mock.Anything).Return(0, nil)

	repoComp.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.Anything).Return(&database.Repository{
		ID: 1, Path: "new/path", GitPath: "models_new/path", Hashed: true, RepositoryType: types.ModelRepo,
	}, nil)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "namespace").Return(database.Namespace{
		Path: "namespace", NamespaceType: database.UserNamespace, User: database.User{UUID: "source-user-uuid"},
	}, nil)
	repoComp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "new").Return(database.Namespace{
		Path: "new", NamespaceType: database.UserNamespace, User: database.User{UUID: "target-user-uuid"},
	}, nil)

	err := repoComp.ChangePath(ctx, types.ChangePathReq{
		RepoType:  types.ModelRepo,
		Namespace: "namespace",
		Name:      "name",
		NewPath:   "new/path",
	})

	require.Nil(t, err)
}

func TestRepoComponent_BatchMigrateRepoToHashedPath_AutoFalse(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)
	repoComp.config.Git.RepoDataMigrateEnable = true

	repoComp.mocks.stores.RepoMock().EXPECT().FindUnhashedRepos(ctx, 10, int64(0)).
		Return([]database.Repository{{
			ID:             1,
			Hashed:         false,
			Path:           "namespace/name",
			RepositoryType: types.ModelRepo,
		}}, nil)
	repoComp.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, database.Repository{
		ID:             1,
		Path:           "namespace/name",
		RepositoryType: types.ModelRepo,
		Hashed:         true,
	}).Return(&database.Repository{}, nil)

	repoComp.mocks.gitServer.EXPECT().CopyRepository(ctx, gitserver.CopyRepositoryReq{
		Namespace: "namespace",
		Name:      "name",
		RepoType:  types.ModelRepo,
		NewPath:   "@hashed_repos/6b/86/6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b.git",
	}).Return(nil)

	lastID, err := repoComp.BatchMigrateRepoToHashedPath(ctx, false, 10, 0)

	require.Nil(t, err)
	require.Equal(t, int64(1), lastID)
}

func TestRepoComponent_BatchMigrateRepoToHashedPath_AutoTrue(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)
	repoComp.config.Git.RepoDataMigrateEnable = true

	repoComp.mocks.stores.RepoMock().EXPECT().FindUnhashedRepos(ctx, 1, int64(0)).
		Return([]database.Repository{}, nil).Once()

	_, err := repoComp.BatchMigrateRepoToHashedPath(ctx, true, 1, 0)

	require.Nil(t, err)
}

func TestRepoComponent_GetMirrorTaskStatus(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repo := &database.Repository{
		ID: 1,
		Mirror: database.Mirror{
			ID: 1,
			CurrentTask: &database.MirrorTask{
				ID:     1,
				Status: types.MirrorRepoSyncStart,
			},
		},
	}

	mirrorTaskStatus := repoComp.GetMirrorTaskStatus(repo)

	assert.Equal(t, types.MirrorRepoSyncStart, mirrorTaskStatus)

	repo1 := &database.Repository{
		ID: 1,
		Mirror: database.Mirror{
			ID: 0,
		},
		SyncStatus: types.SyncStatusInProgress,
	}

	mirrorTaskStatus = repoComp.GetMirrorTaskStatus(repo1)

	assert.Equal(t, types.MirrorTaskStatus(""), mirrorTaskStatus)

	repo2 := &database.Repository{
		ID: 1,
		Mirror: database.Mirror{
			ID:     1,
			Status: types.MirrorLfsSyncFinished,
		},
		SyncStatus: types.SyncStatusInProgress,
	}

	mirrorTaskStatus = repoComp.GetMirrorTaskStatus(repo2)

	assert.Equal(t, types.MirrorTaskStatus(""), mirrorTaskStatus)
}

// TestRepoComponent_UpdateRepo_PermissionChecks checks the expected user query options.
func TestRepoComponent_UpdateRepo_PermissionChecks(t *testing.T) {
	ctx := context.Background()
	requireSensitiveCheck, err := (&repoComponentImpl{}).allowPublic(&database.Repository{SensitiveCheckStatus: types.SensitiveCheckPass})
	require.NoError(t, err)
	nickname := "new-nickname"
	description := "new-description"

	// Test cases
	testCases := []struct {
		name             string
		setupMocks       func(repo *testRepoWithMocks, req types.UpdateRepoReq)
		req              types.UpdateRepoReq
		expectError      bool
		expectedErrorMsg string
	}{
		{
			name: "Org writer changes privacy successfully",
			req: types.UpdateRepoReq{
				Username:  "test-user",
				Namespace: "org-ns",
				Name:      "test-repo",
				RepoType:  types.ModelRepo,
				Private:   tea.Bool(false),
			},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{
					Private:              true,
					SensitiveCheckStatus: types.SensitiveCheckPass,
					RepositoryType:       types.ModelRepo,
				}, nil)
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{Path: req.Namespace, NamespaceType: database.OrgNamespace}, nil)
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: "test-user"}, nil).Twice()
				expectReBACCheck(repo, true)
				repo.mocks.gitServer.EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(updateReq gitserver.UpdateRepoReq) bool {
					return !updateReq.Private
				})).Return(&gitserver.CreateRepoResp{}, nil)
				repo.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(updated database.Repository) bool {
					return !updated.Private
				}), types.RepositoryUpdateOptions{Private: req.Private, RequireSensitiveCheckPass: requireSensitiveCheck}).Return(&database.Repository{Private: false}, nil)
			},
			expectError: false,
		},
		{
			name: "Non-admin with write access updates org repo successfully without changing privacy",
			req: types.UpdateRepoReq{
				Username:    "test-user",
				Namespace:   "org-ns",
				Name:        "test-repo",
				RepoType:    types.ModelRepo,
				Nickname:    &nickname,
				Description: &description,
			},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{}, nil)
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{Path: req.Namespace, NamespaceType: database.OrgNamespace}, nil)
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: "test-user"}, nil).Twice()
				expectReBACCheck(repo, true)
				repo.mocks.gitServer.EXPECT().UpdateRepo(ctx, mock.Anything).Return(&gitserver.CreateRepoResp{}, nil)
				repo.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.Anything).Return(&database.Repository{}, nil)
			},
			expectError: false,
		},
		{
			name: "Non-admin fails to update org repo without write access",
			req: types.UpdateRepoReq{
				Username:  "test-user",
				Namespace: "org-ns",
				Name:      "test-repo",
				RepoType:  types.ModelRepo,
			},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{}, nil)
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{Path: req.Namespace, NamespaceType: database.OrgNamespace}, nil)
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: "test-user"}, nil).Twice()
				expectReBACCheck(repo, false)
			},
			expectError:      true,
			expectedErrorMsg: "users do not have permission to update repo in this organization",
		},
		{
			name: "Non-admin fails to update another user's repo",
			req: types.UpdateRepoReq{
				Username:  "test-user",
				Namespace: "another-user",
				Name:      "test-repo",
				RepoType:  types.ModelRepo,
			},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{}, nil)
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{Path: "another-user", NamespaceType: database.UserNamespace}, nil)
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: "test-user"}, nil).Twice()
				expectReBACCheck(repo, false)
			},
			expectError:      true,
			expectedErrorMsg: "users do not have permission to update repo in this namespace",
		},
		{
			name: "Non-admin updates their own repo to public successfully",
			req: types.UpdateRepoReq{
				Username:  "test-user",
				Namespace: "test-user",
				Name:      "test-repo",
				RepoType:  types.ModelRepo,
				Private:   tea.Bool(false),
			},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{
					SensitiveCheckStatus: types.SensitiveCheckPass,
					RepositoryType:       types.ModelRepo,
				}, nil)
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{Path: "test-user", NamespaceType: database.UserNamespace}, nil)
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: "test-user"}, nil).Twice()
				expectReBACCheck(repo, true)
				repo.mocks.gitServer.EXPECT().UpdateRepo(ctx, mock.Anything).Return(&gitserver.CreateRepoResp{}, nil)
				repo.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.Anything,
					types.RepositoryUpdateOptions{Private: req.Private, RequireSensitiveCheckPass: requireSensitiveCheck}).Return(&database.Repository{}, nil)
			},
			expectError: false,
		},
		{
			name: "Global role without request authorization cannot update compliance",
			req:  types.UpdateRepoReq{Username: "operator", Namespace: "org", Name: "repo", RepoType: types.ModelRepo, ComplianceStatus: new(types.ComplianceStatusCompliant)},
			setupMocks: func(repo *testRepoWithMocks, req types.UpdateRepoReq) {
				repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{}, nil).Once()
				repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{}, nil).Once()
				repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{Username: req.Username, RoleAssignments: superAdminRoleAssignments()}, nil).Once()
			},
			expectError:      true,
			expectedErrorMsg: "only admins can update license compliance",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			repo := initializeTestRepoComponent(ctx, t)
			tc.setupMocks(repo, tc.req)

			_, err := repo.UpdateRepo(ctx, tc.req)

			if tc.expectError {
				require.Error(t, err)
				if tc.expectedErrorMsg != "" {
					require.Contains(t, err.Error(), tc.expectedErrorMsg)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestRepoComponent_UpdateRepoAdminAuthorized verifies authorized module requests use the existing administrator update rules.
func TestRepoComponent_UpdateRepoAdminAuthorized(t *testing.T) {
	for _, repoType := range []types.RepositoryType{types.ModelRepo, types.DatasetRepo, types.CodeRepo, types.SpaceRepo, types.MCPServerRepo, types.SkillRepo} {
		t.Run(string(repoType), func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			repo := initializeTestRepoComponent(ctx, t)
			repository := &database.Repository{ID: 42, Path: "organization/repository", Private: true, DefaultBranch: "main", RepositoryType: repoType}
			req := types.UpdateRepoReq{
				Username: "module-admin", Namespace: "organization", Name: "repository", RepoType: repoType,
				Private: tea.Bool(false), XnetEnabled: tea.Bool(true),
			}
			if types.SupportsLicenseCompliance(repoType) {
				compliance := types.ComplianceStatusCompliant
				req.ComplianceStatus = &compliance
				repo.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(ctx, repository.ID, (*string)(nil),
					compliance, repository.CommercialPermission).Return(nil).Once()
			}
			repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(repoType), req.Name).Return(repository, nil).Once()
			repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).
				Return(database.Namespace{NamespaceType: database.OrgNamespace}, nil).Once()
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).
				Return(database.User{Username: req.Username}, nil).Once()
			var enable *types.ModelXnetEnableOptions
			var visibilitySetting []interface{}
			if repoType == types.ModelRepo {
				enable = expectModelXnetEnableReadiness(t, repo, repository)
				repo.mocks.stores.RepoMock().EXPECT().
					VerifyModelXnetUpdateReady(ctx, repository.ID).Return(nil).Once()
				visibilitySetting = append(visibilitySetting, types.RepositoryUpdateOptions{Private: new(false), ModelXnetEnable: enable})
			}
			if enable == nil {
				repo.mocks.gitServer.EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(request gitserver.UpdateRepoReq) bool {
					return request.RepoType == repoType && request.Namespace == req.Namespace && request.Name == req.Name && !request.Private
				})).Return(&gitserver.CreateRepoResp{}, nil).Once()
			}
			repo.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(updated database.Repository) bool {
				return !updated.Private && updated.XnetEnabled
			}), visibilitySetting...).Return(repository, nil).Once()

			result, err := repo.UpdateRepo(ctx, req)
			require.NoError(t, err)
			require.False(t, result.Private)
			require.True(t, result.XnetEnabled)
			if req.ComplianceStatus != nil {
				require.Equal(t, *req.ComplianceStatus, result.ComplianceStatus)
			}
		})
	}
}

// TestRepoComponent_UpdateRepoAdminAuthorizedValidatesCompliance preserves compliance constraints for administrator requests.
func TestRepoComponent_UpdateRepoAdminAuthorizedValidatesCompliance(t *testing.T) {
	for _, tc := range []struct {
		name       string
		repoType   types.RepositoryType
		compliance types.ComplianceStatus
		message    string
	}{
		{name: "unsupported repository type", repoType: types.CodeRepo, compliance: types.ComplianceStatusCompliant, message: "license compliance can only be updated"},
		{name: "invalid status", repoType: types.ModelRepo, compliance: "invalid", message: "invalid compliance status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			repo := initializeTestRepoComponent(ctx, t)
			req := types.UpdateRepoReq{Username: "module-admin", Namespace: "organization", Name: "repository", RepoType: tc.repoType, ComplianceStatus: &tc.compliance}
			repo.mocks.stores.RepoMock().EXPECT().Find(ctx, req.Namespace, string(req.RepoType), req.Name).Return(&database.Repository{ID: 42}, nil).Once()
			repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{}, nil).Once()
			repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, req.Username).Return(database.User{}, nil).Once()

			_, err := repo.UpdateRepo(ctx, req)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestRepoComponent_SendAssetManagementMsg(t *testing.T) {
	config := &config.Config{}
	config.Notification.NotificationRetryCount = 3
	mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
	repoComp := &repoComponentImpl{
		config:                config,
		notificationSvcClient: mockNotificationRpc,
	}
	var wg sync.WaitGroup
	wg.Add(1)
	mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(func(req *types.MessageRequest) bool {
		defer wg.Done()
		return req.Scenario == types.MessageScenarioAssetManagement
	})).Return(nil).Once()

	err := repoComp.SendAssetManagementMsg(context.Background(), types.RepoNotificationReq{
		RepoType:  types.ModelRepo,
		RepoPath:  "ns/n",
		Operation: types.OperationCreate,
		UserUUID:  "user0",
	})
	require.Nil(t, err)
	wg.Wait()
}

func TestRepoComponent_GetRepos(t *testing.T) {
	ctx := context.Background()

	repoComp := initializeTestRepoComponent(ctx, t)

	repoComp.mocks.stores.RepoMock().EXPECT().GetReposBySearch(ctx, "search", types.ModelRepo, 1, 10).
		Return([]*database.Repository{{ID: 1, Path: "ns/name"}}, 1, nil).Once()
	paths, err := repoComp.GetRepos(ctx, "search", "u", types.ModelRepo)
	require.NoError(t, err)
	require.Equal(t, 1, len(paths))
	require.Equal(t, "ns/name", paths[0])
}

// TestRepoComponent_ServerlessModuleGrant keeps module authorization separate from ordinary global roles.
func TestRepoComponent_ServerlessModuleGrant(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		t.Run(fmt.Sprint(authorized), func(t *testing.T) {
			ctx := context.Background()
			if authorized {
				ctx = types.WithAdminAuthorization(ctx)
			}
			c := initializeTestRepoComponent(ctx, t)
			user := database.User{Username: "operator", RoleAssignments: superAdminRoleAssignments()}
			c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "operator").Return(user, nil)
			if authorized {
				c.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(42)).Return(&database.Deploy{ID: 42, Type: types.ServerlessType}, nil)
			}
			_, deployment, err := c.checkDeployPermissionForServerless(ctx, types.DeployActReq{CurrentUser: "operator", DeployID: 42})
			if authorized {
				require.NoError(t, err)
				require.Equal(t, int64(42), deployment.ID)
			} else {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			}
			allowed, err := c.checkAccessDeployForServerless(ctx, 7, "operator", &database.Deploy{RepoID: 7, Type: types.ServerlessType})
			require.Equal(t, authorized, allowed)
			if authorized {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			}
		})
	}
}

// TestRepoComponent_ServerlessGrantRejectsOtherDeployTypes prevents a module grant from operating private deployments.
func TestRepoComponent_ServerlessGrantRejectsOtherDeployTypes(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	c := initializeTestRepoComponent(ctx, t)
	c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "operator").Return(database.User{Username: "operator"}, nil)
	c.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(42)).Return(&database.Deploy{ID: 42, Type: types.InferenceType}, nil)
	_, _, err := c.checkDeployPermissionForServerless(ctx, types.DeployActReq{CurrentUser: "operator", DeployID: 42})
	require.ErrorContains(t, err, "not a Serverless instance")
}

// TestRepoComponent_RuntimeFrameworkModuleGrant verifies all mutations accept a module-only administrator.
func TestRepoComponent_RuntimeFrameworkModuleGrant(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			c := initializeTestRepoComponent(ctx, t)
			c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "operator").Return(database.User{Username: "operator"}, nil)
			reached := errors.New("runtime store reached")
			req := &types.RuntimeFrameworkReq{CurrentUser: "operator"}
			var err error
			switch operation {
			case "create":
				c.mocks.stores.RuntimeFrameworkMock().EXPECT().Add(ctx, mock.Anything).Return(nil, reached)
				_, err = c.CreateRuntimeFramework(ctx, req)
			case "update":
				c.mocks.stores.RuntimeFrameworkMock().EXPECT().Update(ctx, mock.Anything).Return(nil, reached)
				_, err = c.UpdateRuntimeFramework(ctx, 1, req)
			case "delete":
				c.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(1)).Return(nil, reached)
				err = c.DeleteRuntimeFramework(ctx, "operator", 1)
			}
			require.ErrorIs(t, err, reached)
		})
	}
}

// TestRepoComponent_RuntimeFrameworkRejectsUnmarkedAdmin requires route authorization for each mutation.
func TestRepoComponent_RuntimeFrameworkRejectsUnmarkedAdmin(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	operator := database.User{Username: "operator", RoleAssignments: superAdminRoleAssignments()}
	c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, operator.Username).Return(operator, nil).Times(3)
	req := &types.RuntimeFrameworkReq{CurrentUser: operator.Username}
	_, err := c.CreateRuntimeFramework(ctx, req)
	require.ErrorIs(t, err, errorx.ErrForbidden)
	_, err = c.UpdateRuntimeFramework(ctx, 1, req)
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.ErrorIs(t, c.DeleteRuntimeFramework(ctx, operator.Username, 1), errorx.ErrForbidden)
}

// TestRepoComponent_NamespaceModuleGrant avoids additional ReBAC checks but rejects unsupported permission names.
func TestRepoComponent_NamespaceModuleGrant(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	c := initializeTestRepoComponent(ctx, t)
	c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "operator").Return(database.User{Username: "operator"}, nil)
	allowed, err := c.CheckCurrentUserPermission(ctx, "operator", "other-organization", rebac.NamespaceCanWrite)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = c.CheckCurrentUserPermission(ctx, "operator", "other-organization", rebac.Permission("invalid"))
	require.Error(t, err)
	require.False(t, allowed)
}

// TestRepoComponent_UpdateRepoPendingPublish verifies explicit private requests
// cancel publication even when effective visibility does not change.
func TestRepoComponent_UpdateRepoPendingPublish(t *testing.T) {
	private, public := true, false
	requireSensitiveCheck, err := (&repoComponentImpl{}).allowPublic(&database.Repository{SensitiveCheckStatus: types.SensitiveCheckPass})
	require.NoError(t, err)
	for _, tc := range []struct {
		name           string
		private        bool
		pending        bool
		setting        *bool
		syncStatus     types.RepositorySyncStatus
		wantPrivate    bool
		wantPending    bool
		withCompliance bool
		writer         bool
		mirrorBound    bool
		sensitive      types.SensitiveCheckStatus
	}{
		{name: "cancel while already private", private: true, pending: true, setting: &private, syncStatus: types.SyncStatusPending, wantPrivate: true},
		{name: "writer cancels while already private", private: true, pending: true, setting: &private, syncStatus: types.SyncStatusPending, wantPrivate: true, writer: true},
		{name: "same private setting with compliance edit", private: true, pending: true, setting: &private, syncStatus: types.SyncStatusPending, wantPrivate: true, withCompliance: true},
		{name: "private after publication", setting: &private, syncStatus: types.SyncStatusCompleted, wantPrivate: true},
		{name: "public intent stays hidden during sync", private: true, setting: &public, syncStatus: types.SyncStatusPending, wantPrivate: true, wantPending: true},
		{name: "writer requests public before sensitive checks", private: true, setting: &public, syncStatus: types.SyncStatusPending, wantPrivate: true, wantPending: true, writer: true},
		{name: "metadata keeps pending publication", private: true, pending: true, syncStatus: types.SyncStatusPending, wantPrivate: true, wantPending: true},
		{name: "completed sync allows manual public", private: true, setting: &public, syncStatus: types.SyncStatusCompleted},
		{name: "completed sync with pending state allows manual public", private: true, pending: true, setting: &public, syncStatus: types.SyncStatusCompleted},
		{name: "cancelled detached model allows public", private: true, pending: true, setting: &public, syncStatus: types.SyncStatusCanceled},
		{name: "failed detached model allows public", private: true, pending: true, setting: &public, syncStatus: types.SyncStatusFailed},
		{name: "writer publishes cancelled detached model", private: true, setting: &public, syncStatus: types.SyncStatusCanceled, writer: true, sensitive: types.SensitiveCheckPass},
		{name: "writer publishes failed detached model", private: true, setting: &public, syncStatus: types.SyncStatusFailed, writer: true, sensitive: types.SensitiveCheckPass},
		{name: "cancelled bound model stays hidden", private: true, setting: &public, syncStatus: types.SyncStatusCanceled, mirrorBound: true, wantPrivate: true, wantPending: true},
		{name: "failed bound model stays hidden", private: true, setting: &public, syncStatus: types.SyncStatusFailed, mirrorBound: true, wantPrivate: true, wantPending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if !tc.writer {
				ctx = types.WithAdminAuthorization(ctx)
			}
			comp := initializeTestRepoComponent(ctx, t)
			comp.config.SensitiveCheck.Enable = true
			repo := &database.Repository{ID: 1, Path: "ns/model", RepositoryType: types.ModelRepo,
				Private: tc.private, PendingPublish: tc.pending, SyncStatus: tc.syncStatus, SensitiveCheckStatus: tc.sensitive}
			comp.mocks.stores.RepoMock().EXPECT().Find(ctx, "ns", "model", "model").Return(repo, nil)
			if tc.setting != nil && !*tc.setting && (tc.syncStatus == types.SyncStatusCanceled || tc.syncStatus == types.SyncStatusFailed) {
				if tc.mirrorBound {
					comp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, repo.ID).Return(&database.Mirror{ID: 2, RepositoryID: repo.ID}, nil)
				} else {
					comp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, repo.ID).Return(nil, sql.ErrNoRows)
				}
			}
			comp.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "ns").Return(database.Namespace{Path: "ns"}, nil)
			username := "admin"
			user := database.User{Username: username}
			if tc.writer {
				username = "writer"
				user = database.User{Username: username, UUID: "writer-uuid"}
				comp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, username).Return(user, nil).Once()
				repoAuthorizerMock(comp).EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil)
			}
			comp.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, username).Return(user, nil).Once()
			comp.mocks.gitServer.EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(req gitserver.UpdateRepoReq) bool {
				return req.Private == tc.wantPrivate
			})).Return(&gitserver.CreateRepoResp{}, nil)
			var setting []interface{}
			if tc.setting != nil {
				setting = append(setting, types.RepositoryUpdateOptions{Private: tc.setting, DeferPublication: tc.wantPending, RequireSensitiveCheckPass: requireSensitiveCheck && tc.writer && !*tc.setting && !tc.wantPending})
			}
			comp.mocks.stores.RepoMock().EXPECT().UpdateRepo(ctx, mock.MatchedBy(func(updated database.Repository) bool {
				return updated.Private == tc.wantPrivate && updated.PendingPublish == tc.pending
			}), setting...).Return(&database.Repository{Private: tc.wantPrivate, PendingPublish: tc.wantPending}, nil)
			req := types.UpdateRepoReq{Username: username, Namespace: "ns", Name: "model", RepoType: types.ModelRepo, Private: tc.setting}
			if tc.withCompliance {
				status := types.ComplianceStatusCompliant
				req.ComplianceStatus = &status
				comp.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(ctx, repo.ID, (*string)(nil), status, repo.CommercialPermission).Return(nil)
			}
			got, err := comp.UpdateRepo(ctx, req)
			require.NoError(t, err)
			require.Equal(t, tc.wantPrivate, got.Private)
			require.Equal(t, tc.wantPending, got.PendingPublish)
		})
	}
}

// TestRepoComponent_UpdateRepoDetachedModelBindingError prevents lookup errors from granting public visibility.
func TestRepoComponent_UpdateRepoDetachedModelBindingError(t *testing.T) {
	ctx := context.Background()
	comp := initializeTestRepoComponent(ctx, t)
	repo := &database.Repository{ID: 1, RepositoryType: types.ModelRepo, Private: true, SyncStatus: types.SyncStatusCanceled}
	comp.mocks.stores.RepoMock().EXPECT().Find(ctx, "ns", "model", "model").Return(repo, nil)
	lookupErr := errors.New("mirror lookup unavailable")
	comp.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, repo.ID).Return(nil, lookupErr)
	got, err := comp.UpdateRepo(ctx, types.UpdateRepoReq{Namespace: "ns", Name: "model", RepoType: types.ModelRepo, Private: new(false)})
	require.ErrorIs(t, err, lookupErr)
	require.Nil(t, got)
}

// TestRepoComponent_CreateRepoPendingPublish persists the internal publication intent
// while keeping the initial Git repository and API repository private and passing
// the real owner namespace to the transactional Store.
func TestRepoComponent_CreateRepoPendingPublish(t *testing.T) {
	ctx := context.Background()
	comp := initializeTestRepoComponent(ctx, t)
	user := database.User{ID: 42, UUID: "owner-uuid", Username: "owner", Email: "owner@example.com"}
	namespace := "owner"
	comp.mocks.stores.RepoMock().EXPECT().CreateRepo(ctx, mock.MatchedBy(func(repo database.Repository) bool {
		return repo.Private && repo.PendingPublish && repo.SyncStatus == types.SyncStatusPending &&
			repo.TupleNamespacePath == namespace && repo.UserID == user.ID
	})).RunAndReturn(func(_ context.Context, repo database.Repository) (*database.Repository, error) {
		repo.ID = 1
		return &repo, nil
	})
	comp.mocks.stores.RecomMock().EXPECT().UpsertScore(ctx, mock.Anything).Return(nil)
	comp.mocks.gitServer.EXPECT().CreateRepo(ctx, mock.MatchedBy(func(req gitserver.CreateRepoReq) bool { return req.Private })).
		Return(&gitserver.CreateRepoResp{}, nil)
	_, repo, _, err := comp.createRepoWithResolvedUser(ctx, types.CreateRepoReq{
		Username: user.Username, Namespace: namespace, Name: "model", RepoType: types.ModelRepo, PendingPublish: true,
	}, user)
	require.NoError(t, err)
	require.True(t, repo.Private)
	require.True(t, repo.PendingPublish)
}
