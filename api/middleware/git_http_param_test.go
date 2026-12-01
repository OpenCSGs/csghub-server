package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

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
