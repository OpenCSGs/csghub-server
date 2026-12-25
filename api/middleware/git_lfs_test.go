package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/types"
)

func testLFSToken(t *testing.T, cfg *config.Config, op types.LFSBatchOperation) string {
	t.Helper()
	token, err := gitlfs.Sign(cfg, "owner", gitlfs.Scope{
		KeyID: 17, RepositoryID: 3, Repository: "/models/u/r.git", Operation: op,
	})
	require.NoError(t, err)
	return token
}

func TestGitLFSJWTRequestScope(t *testing.T) {
	cfg := testGitJWTConfig("platform")
	cfg.GitalyServer.JWTSecret = "shell"
	for _, tc := range []struct {
		op                 types.LFSBatchOperation
		method, path, body string
		status             int
	}{
		{"download", "POST", "/info/lfs/objects/batch", `{"operation":"download"}`, 204},
		{"download", "GET", "/info/lfs/oid", "", 204},
		{"download", "GET", "/info/lfs/locks", "", 204},
		{"download", "POST", "/info/lfs/objects/batch", `{"operation":"upload"}`, 403},
		{"download", "POST", "/info/lfs/objects/batch", `{"operation":"download","Operation":"upload"}`, 403},
		{"download", "PUT", "/info/lfs/objects/oid/4", "", 403},
		{"download", "POST", "/info/lfs/verify", "", 403},
		{"download", "POST", "/info/lfs/locks", "", 403},
		{"download", "GET", "/info/refs?service=git-upload-pack", "", 403},
		{"download", "POST", "/git-upload-pack", "", 403},
		{"upload", "POST", "/info/lfs/objects/batch", `{"operation":"upload"}`, 204},
		{"upload", "POST", "/info/lfs/objects/batch", `{"operation":"download"}`, 403},
		{"upload", "POST", "/info/lfs/objects/batch", `{"operation":"upload"}{}`, 403},
		{"upload", "PUT", "/info/lfs/objects/oid/4", "", 204},
		{"upload", "POST", "/info/lfs/verify", "", 204},
		{"upload", "POST", "/info/lfs/locks/verify", "", 204},
		{"upload", "POST", "/info/lfs/locks/42/unlock", "", 204},
		{"upload", "GET", "/info/lfs/oid", "", 403},
		{"upload", "POST", "/git-receive-pack", "", 403},
	} {
		t.Run(string(tc.op)+tc.method+tc.path, func(t *testing.T) {
			keys := mockdb.NewMockSSHKeyStore(t)
			repos := mockdb.NewMockRepoStore(t)
			users := mockdb.NewMockUserStore(t)
			rc := mockcache.NewMockRedisClient(t)
			token := testLFSToken(t, cfg, tc.op)
			require.False(t, validShellToken(cfg, token))
			_, err := parseJWTToken(cfg.JWT.SigningKey, token)
			require.Error(t, err)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Twice()
			rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
			if tc.status == http.StatusNoContent {
				users.EXPECT().CheckTokenIdentity(mock.Anything, "owner", mock.Anything).Return(nil).Twice()
				keys.EXPECT().FindByID(mock.Anything, int64(17)).Return(&database.SSHKey{ID: 17, User: &database.User{Username: "user", UUID: "owner"}}, nil).Twice()
				repos.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "u", "r").Return(&database.Repository{ID: 3}, nil).Twice()
			}
			auth := gitJWTStores{users: users, keys: keys, repos: repos}.authenticator(cfg, rc)
			router := testLFSRouter(auth, gitAccountAuthenticator(users), func(c *gin.Context) {
				require.Equal(t, "user", httpbase.GetCurrentUser(c))
				require.Equal(t, "owner", httpbase.GetCurrentUserUUID(c))
				body, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, tc.body, string(body))
				c.Status(http.StatusNoContent)
			})
			for _, basic := range []bool{true, false} {
				req := httptest.NewRequest(tc.method, "/models/u/r.git"+tc.path, strings.NewReader(tc.body))
				if basic {
					req.SetBasicAuth("user", token)
				} else {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				require.Equal(t, tc.status, res.Code)
			}
		})
	}
}

func testLFSRouter(handlers ...gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	group := r.Group("/:repo_type/:namespace/:name", GitHTTPParamMiddleware())
	group.Use(handlers...)
	for _, route := range []string{
		"GET /info/refs", "POST /git-receive-pack", "POST /git-upload-pack",
		"POST /info/lfs/objects/batch", "GET /info/lfs/:oid", "GET /info/lfs/locks",
		"POST /info/lfs/locks", "POST /info/lfs/locks/verify", "POST /info/lfs/locks/:lid/unlock",
		"POST /info/lfs/verify", "PUT /info/lfs/objects/:oid/:size",
	} {
		method, path, _ := strings.Cut(route, " ")
		group.Handle(method, path, func(*gin.Context) {})
	}
	return r
}

func TestGitLFSJWTRechecksBinding(t *testing.T) {
	cfg := testGitJWTConfig("login")
	cfg.GitalyServer.JWTSecret = "shell"
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"cross repository", 403}, {"revoked", 401}, {"removed", 401}, {"reassigned", 401},
		{"repository replaced", 403}, {"wrong username", 401}, {"frozen", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := mockdb.NewMockSSHKeyStore(t)
			repos := mockdb.NewMockRepoStore(t)
			rc := mockcache.NewMockRedisClient(t)
			token := testLFSToken(t, cfg, types.LFSBatchDownload)
			rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(tc.name == "revoked", nil).Once()
			rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
			path := "/models/u/r.git/info/lfs/oid"
			user := &database.User{Username: "user", UUID: "owner", LoginFrozen: tc.name == "frozen"}
			switch tc.name {
			case "cross repository":
				path = "/models/u/other.git/info/lfs/oid"
			case "revoked":
			case "removed":
				keys.EXPECT().FindByID(mock.Anything, int64(17)).Return(nil, errors.New("removed")).Once()
			default:
				if tc.name == "reassigned" {
					user.UUID = "different"
				} else {
					repo := &database.Repository{ID: 3}
					if tc.name == "repository replaced" {
						repo.ID++
					}
					repos.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "u", "r").Return(repo, nil).Once()
				}
				keys.EXPECT().FindByID(mock.Anything, int64(17)).Return(&database.SSHKey{ID: 17, User: user}, nil).Once()
			}
			router := testLFSRouter(gitJWTStores{keys: keys, repos: repos}.authenticator(cfg, rc),
				func(*gin.Context) { t.Fatal("denied LFS credential reached handler") })
			req := httptest.NewRequest("GET", path, nil)
			if tc.name == "wrong username" {
				req.SetBasicAuth("different", token)
			} else {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code)
		})
	}
}
