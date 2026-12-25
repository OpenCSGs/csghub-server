package middleware

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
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

func newLongUploadRouter(t *testing.T, cfg *config.Config, handle gin.HandlerFunc) *gin.Engine {
	t.Helper()
	keys := mockdb.NewMockSSHKeyStore(t)
	repos := mockdb.NewMockRepoStore(t)
	users := mockdb.NewMockUserStore(t)
	rc := mockcache.NewMockRedisClient(t)
	user := &database.User{Username: "user", UUID: "owner"}
	keys.EXPECT().FindByID(mock.Anything, int64(17)).Return(&database.SSHKey{ID: 17, User: user}, nil).Times(3)
	repos.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "u", "r").Return(&database.Repository{ID: 3}, nil).Times(3)
	rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, mock.Anything).Return(false, nil).Times(4)
	rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()
	users.EXPECT().CheckTokenIdentity(mock.Anything, "owner", mock.Anything).Return(nil).Times(3)
	auth := gitJWTStores{users: users, keys: keys, repos: repos}.authenticator(cfg, rc)
	return testLFSRouter(auth, gitAccountAuthenticator(users), handle)
}

// A PUT accepted before expiry may finish, but verify must authenticate again.
func TestGitLFSJWTLongUploadReauthentication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testGitJWTConfig("platform")
		cfg.GitalyServer.JWTSecret = "shell"

		const content = "one upload"
		p := types.Pointer{Oid: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), Size: int64(len(content))}
		old := testLFSToken(t, cfg, types.LFSBatchUpload)
		claims, err := gitlfs.Parse(cfg, old)
		require.NoError(t, err)
		require.Equal(t, 600*time.Second, claims.ExpiresAt.Sub(claims.IssuedAt.Time))

		var verified int
		router := newLongUploadRouter(t, cfg, func(c *gin.Context) {
			require.Equal(t, claims.Subject, httpbase.GetCurrentUserUUID(c))
			switch c.FullPath() {
			case "/:repo_type/:namespace/:name/info/lfs/objects/batch":
				var batch types.BatchRequest
				require.NoError(t, c.ShouldBindJSON(&batch))
				require.Equal(t, types.LFSBatchUpload, batch.Operation)
				require.Equal(t, []types.Pointer{p}, batch.Objects)
			case "/:repo_type/:namespace/:name/info/lfs/objects/:oid/:size":
				require.Equal(t, p.Oid, c.Param("oid"))
				// Only the virtual clock advances, while the request is in flight.
				time.Sleep(599 * time.Second)
				_, err := gitlfs.Parse(cfg, old)
				require.NoError(t, err)
				time.Sleep(time.Second)
				_, err = gitlfs.Parse(cfg, old)
				require.ErrorIs(t, err, jwt.ErrTokenExpired)
				time.Sleep(time.Second)
				body, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, content, string(body))
			case "/:repo_type/:namespace/:name/info/lfs/verify":
				var got types.Pointer
				require.NoError(t, c.ShouldBindJSON(&got))
				require.Equal(t, p, got)
				verified++
			default:
				t.Fatalf("unexpected route %q", c.FullPath())
			}
			c.Status(http.StatusOK)
		})
		request := func(method, suffix, body, token string) int {
			t.Helper()
			req := httptest.NewRequest(method, "/models/u/r.git/info/lfs/"+suffix, strings.NewReader(body))
			req.SetBasicAuth("user", token)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			return res.Code
		}

		pointer, err := json.Marshal(p)
		require.NoError(t, err)
		batch := fmt.Sprintf("{\"operation\":\"upload\",\"objects\":[%s]}", pointer)
		require.Equal(t, http.StatusOK, request(http.MethodPost, "objects/batch", batch, old))
		put := fmt.Sprintf("objects/%s/%d", p.Oid, p.Size)
		require.Equal(t, http.StatusOK, request(http.MethodPut, put, content, old))
		_, err = gitlfs.Parse(cfg, old)
		require.ErrorIs(t, err, jwt.ErrTokenExpired)
		require.Equal(t, http.StatusUnauthorized, request(http.MethodPost, "verify", string(pointer), old))
		require.Zero(t, verified)

		fresh := testLFSToken(t, cfg, types.LFSBatchUpload)
		require.True(t, old != fresh)
		require.Equal(t, http.StatusOK, request(http.MethodPost, "verify", string(pointer), fresh))
		require.Equal(t, 1, verified)
	})
}
