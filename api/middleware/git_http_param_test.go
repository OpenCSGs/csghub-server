package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestMain(m *testing.M) {
	database.EnableSQLFixtureMasterKeyForTest()
	testutil.PinSQLFixtureCredentialsForTestMain()
	if _, err := config.LoadConfig(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// TestGitHTTPRejectsDeletedPersonalAccessToken exercises real token storage and
// the Git HTTP authentication middleware across a committed soft deletion.
func TestGitHTTPRejectsDeletedPersonalAccessToken(t *testing.T) {
	ctx := t.Context()
	db, err := database.NewDB(ctx, database.DBConfig{
		Dialect:          database.DialectSQLite,
		DSN:              "file:git-token-revocation?mode=memory&cache=shared",
		DisableAuditHook: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, model := range []any{(*database.User)(nil), (*database.UserRole)(nil), (*database.AccessToken)(nil)} {
		_, err := db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}

	user := &database.User{Username: "git-owner", UUID: "git-owner-uuid", AccountStatus: types.AccountStatusActive}
	_, err = db.Core.NewInsert().Model(user).Exec(ctx)
	require.NoError(t, err)
	tokens := database.NewAccessTokenStoreWithDB(db)
	createToken := func(name, secret string) *database.AccessToken {
		t.Helper()
		token := &database.AccessToken{
			UserID: user.ID, Name: name, Token: secret, Application: types.AccessTokenAppGit,
			IsActive: true, TokenType: types.AccessTokenTypePersonal,
		}
		require.NoError(t, tokens.Create(ctx, token, nil))
		return token
	}
	deleted := createToken("build", "test-build-token")
	retained := createToken("import", "test-import-token")

	previousDB := database.GetDB()
	database.SetDB(db)
	t.Cleanup(func() { database.SetDB(previousDB) })
	router := gin.New()
	const refs = "/models/git-owner/private-repo.git/info/refs?service=git-upload-pack"
	router.GET("/models/git-owner/private-repo.git/info/refs", GetCurrentUserFromHeader(), MustLogin(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	requestRefs := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, refs, nil)
		req.SetBasicAuth(user.Username, token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, http.StatusOK, requestRefs(deleted.Token), "token before deletion")
	require.NoError(t, database.NewPersonalAccessTokenStore().DeletePersonal(ctx, user.ID, deleted.ID))
	require.Equal(t, http.StatusUnauthorized, requestRefs(deleted.Token), "same token after deletion")
	require.Equal(t, http.StatusOK, requestRefs(retained.Token), "second token after deletion")
}

// TestGitHTTPReadOnlyTokenEnforcementEndToEnd exercises real SQL token storage through
// GitHTTPParamMiddleware -> GetCurrentUserFromHeader -> MirrorTokenAccountCheck ->
// RestrictMultiSyncGitToRead so token permissions propagate end to end without mocking.
func TestGitHTTPReadOnlyTokenEnforcementEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := t.Context()
	db, err := database.NewDB(ctx, database.DBConfig{
		Dialect:          database.DialectSQLite,
		DSN:              "file:git-readonly-token-e2e?mode=memory&cache=shared",
		DisableAuditHook: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, model := range []any{(*database.User)(nil), (*database.UserRole)(nil), (*database.AccessToken)(nil)} {
		_, err := db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}

	alice := &database.User{Username: "alice", UUID: "alice-e2e-uuid", AccountStatus: types.AccountStatusActive}
	multisync := &database.User{Username: "multisync", UUID: "multisync-e2e-uuid", AccountStatus: types.AccountStatusActive}
	_, err = db.Core.NewInsert().Model(alice).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(multisync).Exec(ctx)
	require.NoError(t, err)

	tokens := database.NewAccessTokenStoreWithDB(db)
	createGitToken := func(userID int64, name, secret, perm string) {
		t.Helper()
		require.NoError(t, tokens.Create(ctx, &database.AccessToken{
			UserID: userID, Name: name, Token: secret, Application: types.AccessTokenAppGit,
			Permission: perm, IsActive: true, TokenType: types.AccessTokenTypePersonal,
		}, nil))
	}
	createGitToken(alice.ID, "alice-ro", "alice-readonly-git-secret", "read")
	createGitToken(alice.ID, "alice-rw", "alice-normal-git-secret", "")
	createGitToken(multisync.ID, "ms-git", "multisync-normal-git-secret", "")

	previousDB := database.GetDB()
	database.SetDB(db)
	t.Cleanup(func() { database.SetDB(previousDB) })

	router := gin.New()
	gitHTTP := router.Group("/:repo_type/:namespace/:name")
	gitHTTP.Use(GitHTTPParamMiddleware())
	gitHTTP.Use(GetCurrentUserFromHeader())
	gitHTTP.Use(MirrorTokenAccountCheck())
	gitHTTP.Use(RestrictMultiSyncGitToRead(&config.Config{}))
	okHandler := func(c *gin.Context) {
		if c.Request.Body != nil {
			_, _ = io.ReadAll(c.Request.Body)
		}
		c.JSON(http.StatusOK, gin.H{
			"user": httpbase.GetCurrentUser(c),
			"perm": httpbase.GetCurrentTokenPermission(c),
		})
	}
	gitHTTP.GET("/info/refs", okHandler)
	gitHTTP.POST("/git-upload-pack", okHandler)
	gitHTTP.POST("/git-receive-pack", okHandler)
	gitHTTP.POST("/info/lfs/objects/batch", okHandler)
	gitHTTP.PUT("/info/lfs/objects/:oid/:size", okHandler)

	const oid = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name       string
		username   string
		token      string
		useBearer  bool
		method     string
		target     string
		body       string
		wantStatus int
	}{
		{name: "alice read-only Basic upload-pack allowed", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "alice read-only Basic lfs batch download allowed", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[{"oid":"` + oid + `","size":1}]}`, wantStatus: http.StatusOK},
		{name: "alice read-only Basic receive-pack forbidden", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice read-only Bearer info/refs receive-pack forbidden", username: "alice", token: "alice-readonly-git-secret", useBearer: true, method: http.MethodGet, target: "/models/alice/demo.git/info/refs?service=git-receive-pack", wantStatus: http.StatusForbidden},
		{name: "alice read-only Basic lfs batch upload forbidden", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusForbidden},
		{name: "alice read-only Basic lfs duplicate objects forbidden", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/info/lfs/objects/batch", body: `{"operation":"download","objects":[],"Objects":[]}`, wantStatus: http.StatusForbidden},
		{name: "alice read-only Basic lfs PUT forbidden", username: "alice", token: "alice-readonly-git-secret", method: http.MethodPut, target: "/models/alice/demo.git/info/lfs/objects/" + oid + "/1", wantStatus: http.StatusForbidden},

		{name: "alice normal Basic receive-pack allowed", username: "alice", token: "alice-normal-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/git-receive-pack", wantStatus: http.StatusOK},
		{name: "alice normal Bearer lfs batch upload allowed", username: "alice", token: "alice-normal-git-secret", useBearer: true, method: http.MethodPost, target: "/models/alice/demo.git/info/lfs/objects/batch", body: `{"operation":"upload"}`, wantStatus: http.StatusOK},

		{name: "multisync normal Basic upload-pack allowed", username: "multisync", token: "multisync-normal-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/git-upload-pack", wantStatus: http.StatusOK},
		{name: "multisync normal Basic receive-pack forbidden", username: "multisync", token: "multisync-normal-git-secret", method: http.MethodPost, target: "/models/alice/demo.git/git-receive-pack", wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.target, body)
			if tc.useBearer {
				req.Header.Set(types.HeaderAuthorization, "Bearer "+tc.token)
			} else {
				req.SetBasicAuth(tc.username, tc.token)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
		})
	}
}
