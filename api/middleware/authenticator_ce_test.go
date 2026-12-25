//go:build !saas && !ee

package middleware

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// expectedPlatformAdminGlobalOnly fixes the CE contract independently of production configuration.
const expectedPlatformAdminGlobalOnly = true

// TestGitAuthenticationDatabaseFailureCE rejects authentication when the credential store is unavailable.
func TestGitAuthenticationDatabaseFailureCE(t *testing.T) {
	for _, header := range []string{"Bearer token", "Basic " + base64.StdEncoding.EncodeToString([]byte("user:token"))} {
		t.Run(header, func(t *testing.T) {
			store := mockdb.NewMockUserStore(t)
			store.EXPECT().FindByGitAccessToken(mock.Anything, "token").Return(nil, errors.New("database unavailable")).Once()
			router := gin.New()
			router.Use(gitAccountAuthenticator(store))
			router.GET("/repository", func(c *gin.Context) {
				require.Empty(t, httpbase.GetCurrentUser(c))
				c.Status(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "/repository", nil)
			req.Header.Set("Authorization", header)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			require.Equal(t, http.StatusInternalServerError, res.Code)
		})
	}
}

func TestIsValidOAuthToken_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/oauth", nil)

	valid, err := isValidOAuthToken(ctx, nil, "casdoor-oauth-token")
	assert.NoError(t, err)
	assert.False(t, valid)
}

// NeedEmailVerified falls back to the login requirement in CE and never calls the user service.
func TestNeedEmailVerified_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(NeedEmailVerified(&config.Config{}))
	handlerCalled := false
	router.POST("/invitations", func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	})

	// without a logged-in user the fallback rejects the request
	req := httptest.NewRequest(http.MethodPost, "/invitations", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.False(t, handlerCalled)

	// with a logged-in user the request proceeds without any email check
	loggedInRouter := gin.New()
	loggedInRouter.Use(func(c *gin.Context) {
		httpbase.SetCurrentUser(c, "test-user")
	})
	loggedInRouter.Use(NeedEmailVerified(&config.Config{}))
	loggedInRouter.POST("/invitations", func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	})

	req = httptest.NewRequest(http.MethodPost, "/invitations", nil)
	w = httptest.NewRecorder()
	loggedInRouter.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, handlerCalled)
}

// TestPlatformAdminCERequiresGlobalPermission verifies the CE gate against persisted grants and assignments.
func TestPlatformAdminCERequiresGlobalPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name              string
		roleCode          string
		grant             string
		roleMask          string
		permissions       []types.AdminPermission
		deletedUser       bool
		deletedAssignment bool
		ordinaryRole      bool
		allowed           bool
	}{
		{name: "custom role with global grant", roleCode: "owner_custom", grant: "*", allowed: true},
		{name: "ordinary role with global grant", roleCode: "member", grant: "*", ordinaryRole: true},
		{name: "super admin name with concrete grant", roleCode: "super_admin", grant: "account/user"},
		{name: "super admin name with module wildcard", roleCode: "super_admin", grant: "account/*"},
		{name: "role without grants", roleCode: "reader"},
		{name: "any requires global grant", roleCode: "owner_custom", grant: "*", permissions: []types.AdminPermission{types.AdminPermissionAny}, allowed: true},
		{name: "any rejects concrete grant", roleCode: "super_admin", grant: "account/user", permissions: []types.AdminPermission{types.AdminPermissionAny}},
		{name: "any rejects role without grants", roleCode: "reader", permissions: []types.AdminPermission{types.AdminPermissionAny}},
		{name: "multiple requirements accept global grant", roleCode: "owner_custom", grant: "*", permissions: []types.AdminPermission{types.AdminAccountUser, types.AdminSystemDashboard}, allowed: true},
		{name: "multiple requirements reject matching concrete grant", roleCode: "super_admin", grant: "account/user", permissions: []types.AdminPermission{types.AdminAccountUser, types.AdminSystemDashboard}},
		{name: "mixed any preserves business authorization", roleCode: "owner_custom", grant: "*", permissions: []types.AdminPermission{types.AdminAccountUser, types.AdminPermissionAny}, allowed: true},
		{name: "mixed any still requires global grant", roleCode: "super_admin", grant: "account/user", permissions: []types.AdminPermission{types.AdminAccountUser, types.AdminPermissionAny}},
		{name: "deleted user", roleCode: "owner_custom", grant: "*", deletedUser: true},
		{name: "revoked assignment", roleCode: "owner_custom", grant: "*", deletedAssignment: true},
		{name: "legacy admin without role assignment", roleMask: "admin"},
		{name: "legacy admin with concrete grant", roleCode: "super_admin", grant: "account/user", roleMask: "admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := newCEAdminPermissionTestDB(t)
			var userDeletedAt time.Time
			var assignmentDeletedAt any
			if tc.deletedUser {
				userDeletedAt = time.Date(2026, time.September, 30, 0, 0, 0, 0, time.UTC)
			}
			if tc.deletedAssignment {
				assignmentDeletedAt = time.Date(2026, time.September, 30, 0, 0, 0, 0, time.UTC)
			}
			user := &database.User{ID: 1, UUID: "alice-uuid", Username: "alice", RoleMask: tc.roleMask, DeletedAt: userDeletedAt}
			_, err := db.Core.NewInsert().Model(user).Exec(ctx)
			require.NoError(t, err)
			if tc.roleCode != "" {
				_, err = db.BunDB.ExecContext(ctx, `INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES (?, 'Test role', 0, ?)`, tc.roleCode, !tc.ordinaryRole)
				require.NoError(t, err)
				_, err = db.BunDB.ExecContext(ctx, `INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, ?, ?)`, tc.roleCode, assignmentDeletedAt)
				require.NoError(t, err)
			}
			if tc.grant != "" {
				_, err = db.BunDB.ExecContext(ctx, `INSERT INTO admin_role_permissions (role_code, permission_code) VALUES (?, ?)`, tc.roleCode, tc.grant)
				require.NoError(t, err)
			}
			if len(tc.permissions) == 0 {
				tc.permissions = []types.AdminPermission{types.AdminAccountUser}
			}
			store := database.NewAdminRoleStoreWithDB(db)
			var called, authorized bool
			router := gin.New()
			router.GET("/admin/users", func(ctx *gin.Context) {
				httpbase.SetCurrentUser(ctx, "alice")
				defer func() { authorized = types.IsAdminAuthorized(ctx.Request.Context()) }()
				ctx.Next()
			}, newPlatformAdmin(store)(tc.permissions...), func(ctx *gin.Context) {
				called = true
				ctx.Status(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/users", nil))
			wantStatus := http.StatusForbidden
			if tc.allowed {
				wantStatus = http.StatusNoContent
			}
			require.Equal(t, wantStatus, response.Code, response.Body.String())
			require.Equal(t, tc.allowed, called)
			require.Equal(t, tc.allowed && !slices.Contains(tc.permissions, types.AdminPermissionAny), authorized)
		})
	}
}

// newCEAdminPermissionTestDB supplies isolated user and grant SQL contracts.
func newCEAdminPermissionTestDB(t *testing.T) *database.DB {
	t.Helper()
	db := tests.InitSQLMockDB(t, sqlFixturesAuthenticatorCe)
	_, err := db.Core.ExecContext(context.Background(), "DELETE FROM admin_role_permissions; DELETE FROM roles")
	require.NoError(t, err)
	return db
}

// TestAccountStatusCECompatibility verifies CE identity restoration never queries account restrictions.
func TestAccountStatusCECompatibility(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{APIToken: "system"}
	cfg.JWT.SigningKey = "signing-key"
	user := &database.User{UUID: "owner-uuid", Username: "owner", AccountStatus: types.AccountStatusBanned}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.JWTClaims{
		UUID: user.UUID, CurrentUser: user.Username,
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "OpenCSG", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
	}).SignedString([]byte(cfg.JWT.SigningKey))
	require.NoError(t, err)
	for _, mode := range []string{"jwt-query", "session", "browser", "bearer"} {
		t.Run(mode, func(t *testing.T) {
			store := mockdb.NewMockUserStore(t)
			client := mockrpc.NewMockUserSvcClient(t)
			store.EXPECT().CheckTokenIdentity(mock.Anything, user.UUID, mock.Anything).Return(errorx.ErrInvalidJWT).Once()
			router := gin.New()
			router.Use(sessions.Sessions("session", cookie.NewStore([]byte("session-secret"))))
			path := "/resource"
			switch mode {
			case "jwt-query":
				router.Use(buildJwtSessionWithDeps(cfg.JWT.SigningKey, store, sessionRedis(t), nil), restoreSession(store, nil, sessionRedis(t)))
				path += "?jwt=" + token
			case "bearer":
				router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: store, redis: sessionRedis(t)}))
			default:
				router.Use(func(c *gin.Context) {
					session := sessions.Default(c)
					setSessionSource(session)
					session.Set(httpbase.CurrentUserCtxVar, user.Username)
					session.Set(httpbase.CurrentUserUUIDCtxVar, user.UUID)
					c.Next()
				})
				if mode == "session" {
					router.Use(restoreSession(store, nil, sessionRedis(t)))
				} else {
					router.Use(newAuthenticator(cfg, authenticatorDependencies{users: client, userStore: store, redis: sessionRedis(t)}))
				}
			}
			router.GET("/resource", func(c *gin.Context) {
				require.Equal(t, user.Username, httpbase.GetCurrentUser(c))
				c.Status(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodGet, path, nil)
			if mode == "bearer" {
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		})
	}
}

func expectAccountIdentityCheck(users *mockdb.MockUserStore, uuid string) {
	users.EXPECT().CheckAccountIdentity(mock.Anything, uuid).Return(nil).Once()
}

// expectJWTSessionResolve mocks CE user-service lookup during continueUserSession.
func expectJWTSessionResolve(_ *testing.T, client *mockrpc.MockUserSvcClient, uuid, username string) {
	client.EXPECT().GetUserByUUID(mock.Anything, uuid).Return(&types.User{UUID: uuid, Username: username}, nil).Once()
}

// TestGitJWTAdminIdleDisabledCE confirms CE Git JWT authentication never loads admin grants
// or enforces Redis idle timeouts on administrator login JWTs.
func TestGitJWTAdminIdleDisabledCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.JWTClaims{
		UUID:        "admin-uuid",
		CurrentUser: "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "OpenCSG",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(2 * time.Hour)),
		},
	}).SignedString([]byte("key"))
	require.NoError(t, err)

	users := mockdb.NewMockUserStore(t)
	users.EXPECT().CheckTokenIdentity(mock.Anything, "admin-uuid", mock.Anything).Return(nil).Once()
	users.EXPECT().FindByUUID(mock.Anything, "admin-uuid").Return(&database.User{
		UUID:     "admin-uuid",
		Username: "admin",
		RoleAssignments: []database.UserRole{{
			RoleCode: "super_admin",
			Role: &database.Role{
				RoleCode: "super_admin",
				IsAdmin:  true,
				Permissions: []database.AdminRolePermission{{
					RoleCode:       "super_admin",
					PermissionCode: types.AdminPermissionAll,
				}},
			},
		}},
	}, nil).Once()

	rc := mockcache.NewMockRedisClient(t)
	rc.EXPECT().SIsMember(mock.Anything, jwtBlacklistKey, token).Return(false, nil).Once()
	rc.EXPECT().Exists(mock.Anything, mock.Anything).Return(0, nil).Maybe()

	router := gin.New()
	router.Use(gitJWTAuthenticator(testGitJWTConfig("key"), users, rc))
	router.POST("/:repo_type/:namespace/:name/git-receive-pack", func(c *gin.Context) {
		require.Equal(t, "admin", httpbase.GetCurrentUser(c))
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/models/ns/repo.git/git-receive-pack", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	require.Equal(t, http.StatusNoContent, res.Code, res.Body.String())
}

// sqlFixturesAuthenticatorCe shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAuthenticatorCe = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"deleteStatement_3205598":            `DELETE FROM admin_role_permissions; DELETE FROM roles`,
		"insertUsers_e847f2e":                `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (1, 0, '', 'alice', DEFAULT, '', DEFAULT, 'alice-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertStatement_21d2fd1":            `INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES ('super_admin', 'Test role', 0, TRUE)`,
		"insertStatement_1bc1a83":            `INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'super_admin', NULL)`,
		"insertStatement_0651126":            `INSERT INTO admin_role_permissions (role_code, permission_code) VALUES ('super_admin', 'account/user')`,
		"selectAdminRolePermissions_c8be921": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'alice' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"insertStatement_94562dc":            `INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES ('owner_custom', 'Test role', 0, TRUE)`,
		"insertStatement_1323d51":            `INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'owner_custom', NULL)`,
		"insertStatement_a77ac49":            `INSERT INTO admin_role_permissions (role_code, permission_code) VALUES ('owner_custom', '*')`,
		"insertUsers_f97e9fa":                `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (1, 0, '', 'alice', DEFAULT, '', DEFAULT, 'alice-uuid', DEFAULT, DEFAULT, '', '', 'admin', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"usersFields_b9b196b": {"email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestPlatformAdminCERequiresGlobalPermission/any_rejects_concrete_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-14431},{"clock_offset_us":-14431}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql_ref":"insertStatement_0651126"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/custom_role_with_global_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-12119},{"clock_offset_us":-12119}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql_ref":"insertStatement_1323d51"},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/mixed_any_preserves_business_authorization": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-11653},{"clock_offset_us":-11653}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql_ref":"insertStatement_1323d51"},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/role_without_grants": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13877},{"clock_offset_us":-13877}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql":"INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES ('reader', 'Test role', 0, TRUE)"},
{"affected":1,"sql":"INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'reader', NULL)"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/deleted_user": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"columns":["email","account_status","status_id","verify_status","login_frozen","retain_data","created_at","updated_at"],"rows":[[null,"active",null,"none",false,null,{"clock_offset_us":-10729},{"clock_offset_us":-10729}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (1, 0, '', 'alice', DEFAULT, '', DEFAULT, 'alice-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-09-30 00:00:00+00:00"}]},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql_ref":"insertStatement_1323d51"},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/legacy_admin_with_concrete_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-10215},{"clock_offset_us":-10215}]],"sql_ref":"insertUsers_f97e9fa","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql_ref":"insertStatement_0651126"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/ordinary_role_with_global_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-10398},{"clock_offset_us":-10398}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql":"INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES ('member', 'Test role', 0, FALSE)"},
{"affected":1,"sql":"INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'member', NULL)"},
{"affected":1,"sql":"INSERT INTO admin_role_permissions (role_code, permission_code) VALUES ('member', '*')"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/super_admin_name_with_concrete_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-9722},{"clock_offset_us":-9722}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql_ref":"insertStatement_0651126"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/any_requires_global_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-10623},{"clock_offset_us":-10623}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql_ref":"insertStatement_1323d51"},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/mixed_any_still_requires_global_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-9206},{"clock_offset_us":-9206}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql_ref":"insertStatement_0651126"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/revoked_assignment": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-7892},{"clock_offset_us":-7892}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql":"INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'owner_custom', '{{timestamp}}')","bindings":[{"kind":"timestamp","value":"2026-09-30 00:00:00+00:00"}]},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/super_admin_name_with_module_wildcard": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-8968},{"clock_offset_us":-8968}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql":"INSERT INTO admin_role_permissions (role_code, permission_code) VALUES ('super_admin', 'account/*')"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/multiple_requirements_reject_matching_concrete_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20615},{"clock_offset_us":-20615}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_21d2fd1"},
{"affected":1,"sql_ref":"insertStatement_1bc1a83"},
{"affected":1,"sql_ref":"insertStatement_0651126"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/any_rejects_role_without_grants": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-10556},{"clock_offset_us":-10556}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql":"INSERT INTO roles (role_code, display_name, user_id, is_admin) VALUES ('reader', 'Test role', 0, TRUE)"},
{"affected":1,"sql":"INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'reader', NULL)"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/multiple_requirements_accept_global_grant": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-10281},{"clock_offset_us":-10281}]],"sql_ref":"insertUsers_e847f2e","columns_ref":"usersFields_b9b196b"},
{"affected":1,"sql_ref":"insertStatement_94562dc"},
{"affected":1,"sql_ref":"insertStatement_1323d51"},
{"affected":1,"sql_ref":"insertStatement_a77ac49"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
		"TestPlatformAdminCERequiresGlobalPermission/legacy_admin_without_role_assignment": {
			"default": `[
{"affected":1,"sql_ref":"deleteStatement_3205598"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-12856},{"clock_offset_us":-12856}]],"sql_ref":"insertUsers_f97e9fa","columns_ref":"usersFields_b9b196b"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c8be921"}
]`,
		},
	},
})
