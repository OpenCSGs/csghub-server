package component

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestAdminComponentCurrentRoles checks identity, administrator membership, and store errors.
func TestAdminComponentCurrentRoles(t *testing.T) {
	roles := []types.AdminRoleDetail{
		{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "asset_admin"}, IsAdmin: true, Permissions: []types.AdminPermission{"asset/*"}},
		{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "finance_admin"}, IsAdmin: true, Permissions: []types.AdminPermission{"accounting/*"}},
	}
	storeErr := errors.New("database unavailable")
	for _, tc := range []struct {
		name     string
		username string
		roles    []types.AdminRoleDetail
		storeErr error
		wantErr  error
	}{
		{name: "missing identity", wantErr: errorx.ErrUnauthorized},
		{name: "multiple administrator roles", username: "operator", roles: roles},
		{name: "no administrator roles", username: "member", roles: []types.AdminRoleDetail{}, wantErr: errorx.ErrForbidden},
		{name: "revoked roles", username: "revoked", wantErr: errorx.ErrForbidden},
		{name: "database error", username: "operator", storeErr: storeErr, wantErr: storeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := mockdb.NewMockAdminRoleStore(t)
			if tc.username != "" {
				store.EXPECT().ListByUsername(ctx, tc.username).Return(tc.roles, tc.storeErr).Once()
			}
			admin := &adminComponentImpl{adminRoles: store}
			if !config.SupportsMultipleAdminRoles() && tc.name == "multiple administrator roles" {
				tc.wantErr = errorx.ErrForbidden
			}
			result, err := admin.CurrentRoles(ctx, tc.username)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.roles, result)
			}
		})
	}
}

// TestAdminComponentCheckPermissions verifies identity, validation, live queries, and denied grants.
func TestAdminComponentCheckPermissions(t *testing.T) {
	databaseError := errors.New("database unavailable")
	for _, tc := range []struct {
		name, user        string
		required          []types.AdminPermission
		allowed           bool
		storeErr, wantErr error
		query             bool
	}{
		{name: "anonymous", required: []types.AdminPermission{types.AdminSystemErrorLog}, wantErr: errorx.ErrUnauthorized},
		{name: "empty", user: "operator", wantErr: errorx.ErrReqParamInvalid},
		{name: "invalid", user: "operator", required: []types.AdminPermission{types.AdminPermissionAny, "system/*"}, wantErr: errorx.ErrReqParamInvalid},
		{name: "too many", user: "operator", required: make([]types.AdminPermission, 101), wantErr: errorx.ErrReqParamInvalid},
		{name: "allowed", user: "operator", required: []types.AdminPermission{types.AdminSystemErrorLog}, allowed: true, query: true},
		{name: "OR", user: "operator", required: []types.AdminPermission{types.AdminSystemErrorLog, types.AdminMarketingArticle}, allowed: true, query: true},
		{name: "membership", user: "operator", required: []types.AdminPermission{types.AdminPermissionAny}, allowed: true, query: true},
		{name: "global", user: "operator", required: []types.AdminPermission{types.AdminPermissionAll}, allowed: true, query: true},
		{name: "revoked or non-admin", user: "operator", required: []types.AdminPermission{types.AdminSystemErrorLog}, query: true},
		{name: "store failure", user: "operator", required: []types.AdminPermission{types.AdminSystemErrorLog}, query: true, storeErr: databaseError, wantErr: databaseError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockAdminRoleStore(t)
			ctx := context.Background()
			if tc.query {
				store.EXPECT().HasPermission(ctx, tc.user, adminPermissionMockArguments(tc.required)...).Return(tc.allowed, tc.storeErr).Once()
			}
			allowed, err := (&adminComponentImpl{adminRoles: store}).CheckPermissions(ctx, tc.user, types.AdminPermissionCheckRequest{Permissions: tc.required})
			require.Equal(t, tc.allowed, allowed)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestAdminComponentCheckPermissionsRevocation confirms subsequent requests do not reuse grants.
func TestAdminComponentCheckPermissionsRevocation(t *testing.T) {
	ctx := context.Background()
	store := mockdb.NewMockAdminRoleStore(t)
	req := types.AdminPermissionCheckRequest{Permissions: []types.AdminPermission{types.AdminSystemErrorLog}}
	store.EXPECT().HasPermission(ctx, "operator", adminPermissionMockArguments(req.Permissions)...).Return(true, nil).Once()
	store.EXPECT().HasPermission(ctx, "operator", adminPermissionMockArguments(req.Permissions)...).Return(false, nil).Once()
	admin := &adminComponentImpl{adminRoles: store}
	allowed, err := admin.CheckPermissions(ctx, "operator", req)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = admin.CheckPermissions(ctx, "operator", req)
	require.NoError(t, err)
	require.False(t, allowed)
}

// adminPermissionMockArguments converts variadic requirements for the generated expecter.
func adminPermissionMockArguments(required []types.AdminPermission) []interface{} {
	mapped := config.PlatformAdminPermissions(required)
	result := make([]interface{}, len(mapped))
	for i, permission := range mapped {
		result[i] = permission
	}
	return result
}

// TestAdminComponentEditionCatalog verifies CE does not expose assignable module roles or invalid global definitions.
func TestAdminComponentEditionCatalog(t *testing.T) {
	ctx := context.Background()
	global := types.AdminRoleDetail{AdminRoleSummary: types.AdminRoleSummary{RoleCode: types.SuperAdminRoleCode}, IsAdmin: true, Permissions: []types.AdminPermission{types.AdminPermissionAll}}
	module := types.AdminRoleDetail{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "asset_admin"}, IsAdmin: true, Permissions: []types.AdminPermission{"asset/*"}}
	custom := global
	custom.RoleCode = "test"
	revoked := global
	revoked.Permissions = []types.AdminPermission{types.AdminSystemDashboard}
	nonAdmin := global
	nonAdmin.IsAdmin = false
	for _, tc := range []struct {
		name   string
		roles  []types.AdminRoleDetail
		global []types.AdminRoleDetail
	}{
		{name: "named and custom global grants", roles: []types.AdminRoleDetail{global, module, custom}, global: []types.AdminRoleDetail{global, custom}},
		{name: "module only", roles: []types.AdminRoleDetail{module}},
		{name: "super_admin without wildcard", roles: []types.AdminRoleDetail{revoked}},
		{name: "ordinary role with wildcard", roles: []types.AdminRoleDetail{nonAdmin}},
		{name: "empty catalog", roles: []types.AdminRoleDetail{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockAdminRoleStore(t)
			store.EXPECT().List(ctx).Return(tc.roles, nil).Once()
			actual, err := (&adminComponentImpl{adminRoles: store}).Roles(ctx)
			require.NoError(t, err)
			if config.SupportsMultipleAdminRoles() {
				require.Equal(t, tc.roles, actual)
			} else if len(tc.global) > 0 {
				require.Equal(t, tc.global, actual)
			} else {
				require.Empty(t, actual)
			}
		})
	}
	store := mockdb.NewMockAdminRoleStore(t)
	failure := errors.New("catalog unavailable")
	store.EXPECT().List(ctx).Return(nil, failure).Once()
	_, err := (&adminComponentImpl{adminRoles: store}).Roles(ctx)
	require.ErrorIs(t, err, failure)
}

// TestAdminComponentEditionCurrentRoles preserves global capability while denying module-only users in CE.
func TestAdminComponentEditionCurrentRoles(t *testing.T) {
	ctx := context.Background()
	global := types.AdminRoleDetail{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "test"}, IsAdmin: true, Permissions: []types.AdminPermission{types.AdminPermissionAll}}
	module := types.AdminRoleDetail{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "asset_admin"}, IsAdmin: true, Permissions: []types.AdminPermission{"asset/*"}}
	nameOnly := module
	nameOnly.RoleCode = types.SuperAdminRoleCode
	for _, roles := range [][]types.AdminRoleDetail{{global, module}, {module}, {nameOnly}} {
		store := mockdb.NewMockAdminRoleStore(t)
		store.EXPECT().ListByUsername(ctx, "operator").Return(roles, nil).Once()
		actual, err := (&adminComponentImpl{adminRoles: store}).CurrentRoles(ctx, "operator")
		if config.SupportsMultipleAdminRoles() {
			require.NoError(t, err)
			require.Equal(t, roles, actual)
		} else if len(roles) == 2 {
			require.NoError(t, err)
			require.Equal(t, []types.AdminRoleDetail{global}, actual)
		} else {
			require.ErrorIs(t, err, errorx.ErrForbidden)
			require.Nil(t, actual)
		}
	}
}

// TestAdminComponentEditionUsers delegates pagination and projection with a server-controlled grant scope.
func TestAdminComponentEditionUsers(t *testing.T) {
	ctx := context.Background()
	source := []types.AdminUser{{UserID: 42, Roles: []types.AdminRoleSummary{{RoleCode: "test"}, {RoleCode: "custom_owner"}}}}
	for _, code := range []string{"", "test", types.SuperAdminRoleCode, "asset_admin"} {
		t.Run("role="+code, func(t *testing.T) {
			roles := mockdb.NewMockAdminRoleStore(t)
			users := mockdb.NewMockUserRoleStore(t)
			req := types.AdminUserListRequest{RoleCode: code, Page: 2, Per: 10, GlobalOnly: config.SupportsMultipleAdminRoles()}
			expected := req
			expected.GlobalOnly = !config.SupportsMultipleAdminRoles()
			users.EXPECT().ListAdminUsers(ctx, expected).Return(source, 21, nil).Once()
			actual, total, err := (&adminComponentImpl{adminRoles: roles, userRoles: users}).Users(ctx, req)
			require.NoError(t, err)
			require.Equal(t, 21, total)
			require.Equal(t, source, actual)
			roles.AssertNotCalled(t, "List", mock.Anything)
		})
	}
}

// TestAdminComponentEditionAssignments delegates grant validation and preserves transactional store errors.
func TestAdminComponentEditionAssignments(t *testing.T) {
	ctx := context.Background()
	databaseErr := errors.New("database unavailable")
	for _, tc := range []struct {
		name, code string
		failure    error
		global     bool
	}{
		{name: "custom global", code: "test", global: true},
		{name: "module role", code: "finance_admin"},
		{name: "name does not imply wildcard", code: types.SuperAdminRoleCode},
		{name: "store failure", code: "test", global: true, failure: databaseErr},
		{name: "missing operator", code: "test", global: true, failure: errorx.ErrUnauthorized},
		{name: "missing role", failure: errorx.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roles := mockdb.NewMockAdminRoleStore(t)
			users := mockdb.NewMockUserRoleStore(t)
			req := types.AdminUserRoleRequest{UserID: 42, RoleCode: tc.code, CurrentUser: "operator", GlobalOnly: config.SupportsMultipleAdminRoles()}
			expected := req
			expected.GlobalOnly = !config.SupportsMultipleAdminRoles()
			failure := tc.failure
			if failure == nil && !tc.global && expected.GlobalOnly {
				failure = errorx.ErrForbidden
			}
			users.EXPECT().AssignAdminRole(ctx, expected).Return(failure).Once()
			users.EXPECT().RemoveAdminRole(ctx, expected).Return(failure).Once()
			admin := &adminComponentImpl{adminRoles: roles, userRoles: users}
			assignErr, removeErr := admin.AssignRole(ctx, req), admin.RemoveRole(ctx, req)
			if failure == nil {
				require.NoError(t, assignErr)
				require.NoError(t, removeErr)
			} else {
				require.ErrorIs(t, assignErr, failure)
				require.ErrorIs(t, removeErr, failure)
			}
			roles.AssertNotCalled(t, "List", mock.Anything)
		})
	}
}

// TestAdminComponentCEFailures preserves store failures without querying an unrelated role catalog.
func TestAdminComponentCEFailures(t *testing.T) {
	if config.SupportsMultipleAdminRoles() {
		t.Skip("CE-only policy")
	}
	ctx := context.Background()
	for _, failure := range []error{errorx.ErrForbidden, errors.New("database unavailable")} {
		roles := mockdb.NewMockAdminRoleStore(t)
		users := mockdb.NewMockUserRoleStore(t)
		req := types.AdminUserListRequest{RoleCode: "test", Page: 1, Per: 10}
		expected := req
		expected.GlobalOnly = true
		users.EXPECT().ListAdminUsers(ctx, expected).Return(nil, 0, failure).Once()
		admin := &adminComponentImpl{adminRoles: roles, userRoles: users}
		result, total, err := admin.Users(ctx, req)
		require.ErrorIs(t, err, failure)
		require.Nil(t, result)
		require.Zero(t, total)
		roles.AssertNotCalled(t, "List", mock.Anything)
	}
}

// adminFixtureRoleUUIDs identify the seeded role instances used in assignment requests.
var adminFixtureRoleUUIDs = map[string]string{
	"test":         "00000000-0000-4000-8000-000000000001",
	"custom_owner": "00000000-0000-4000-8000-000000000002",
	"super_admin":  "00000000-0000-4000-8000-000000000003",
	"module_admin": "00000000-0000-4000-8000-000000000004",
	"member":       "00000000-0000-4000-8000-000000000005",
}

// newAdminComponentGrantTestDB isolates active, revoked, and deleted assignment SQL contracts.
func newAdminComponentGrantTestDB(t *testing.T) (*database.DB, *adminComponentImpl) {
	t.Helper()
	ctx := context.Background()
	db := tests.InitSQLMockDB(t, sqlFixturesAdmin)
	users := []database.User{
		{ID: 1, UUID: "uuid-1", Username: "operator", NickName: "Operator"},
		{ID: 2, UUID: "uuid-2", Username: "target", NickName: "Target"},
		{ID: 3, UUID: "uuid-3", Username: "mixed", NickName: "Mixed", Avatar: "avatar-3"},
		{ID: 4, UUID: "uuid-4", Username: "custom", NickName: "Custom"},
		{ID: 5, UUID: "uuid-5", Username: "name-only", NickName: "Name Only"},
		{ID: 6, UUID: "uuid-6", Username: "module", NickName: "Module"},
		{ID: 7, UUID: "uuid-7", Username: "revoked", NickName: "Revoked"},
		{ID: 8, UUID: "uuid-8", Username: "deleted", NickName: "Deleted", DeletedAt: time.Now()},
		{ID: 9, UUID: "uuid-9", Username: "ordinary", NickName: "Ordinary"},
	}
	_, err := db.Core.NewInsert().Model(&users).Exec(ctx)
	require.NoError(t, err)
	for _, statement := range []string{
		// Keep migration-provided roles out of this scenario's catalog; closing the fixture rolls back changes.
		`DELETE FROM admin_role_permissions`,
		`DELETE FROM roles`,
		`INSERT INTO roles (uuid, role_code, display_name, description, user_id, is_admin) VALUES
		 ('00000000-0000-4000-8000-000000000001', 'test', 'Test Owner', 'Custom global role', 0, TRUE), ('00000000-0000-4000-8000-000000000002', 'custom_owner', 'Custom Owner', 'Another global role', 0, TRUE),
		 ('00000000-0000-4000-8000-000000000003', 'super_admin', 'Name Only', 'No global grant', 0, TRUE), ('00000000-0000-4000-8000-000000000004', 'module_admin', 'Module Admin', 'Account grants only', 0, TRUE),
		 ('00000000-0000-4000-8000-000000000005', 'member', 'Member', 'Ordinary role with a wildcard', 0, FALSE)`,
		`INSERT INTO admin_role_permissions (role_code, permission_code) VALUES
		 ('test', '*'), ('test', 'account/user'), ('custom_owner', '*'), ('custom_owner', 'system/dashboard'),
		 ('super_admin', 'account/admin'), ('module_admin', 'account/*'), ('member', '*')`,
		`INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES
		 (1, 'test', NULL), (3, 'test', NULL), (3, 'custom_owner', NULL), (3, 'custom_owner', CURRENT_TIMESTAMP),
		 (3, 'super_admin', NULL), (3, 'module_admin', NULL), (3, 'member', NULL), (4, 'test', NULL),
		 (5, 'super_admin', NULL), (6, 'module_admin', NULL), (7, 'test', CURRENT_TIMESTAMP),
		 (8, 'test', NULL), (9, 'member', NULL)`,
	} {
		_, err := db.BunDB.ExecContext(ctx, statement)
		require.NoError(t, err)
	}
	return db, &adminComponentImpl{
		adminRoles: database.NewAdminRoleStoreWithDB(db),
		userRoles:  database.NewUserRoleStoreWithDB(db),
	}
}

// adminRoleDetailCodes extracts role identifiers while retaining their store order.
func adminRoleDetailCodes(roles []types.AdminRoleDetail) []string {
	codes := make([]string, 0, len(roles))
	for _, role := range roles {
		codes = append(codes, role.RoleCode)
	}
	return codes
}

// adminUserRoleCodes extracts projected role identifiers without depending on permission details.
func adminUserRoleCodes(user types.AdminUser) []string {
	codes := make([]string, 0, len(user.Roles))
	for _, role := range user.Roles {
		codes = append(codes, role.RoleCode)
	}
	return codes
}

// TestAdminComponentEditionGlobalCatalog uses real grants for catalog, current-role, and permission checks.
func TestAdminComponentEditionGlobalCatalog(t *testing.T) {
	sqlFixturesAdmin.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		_, admin := newAdminComponentGrantTestDB(t)
		globalCodes := []string{"custom_owner", "test"}
		allCodes := []string{"custom_owner", "module_admin", "super_admin", "test"}
		wantCodes := globalCodes
		if config.SupportsMultipleAdminRoles() {
			wantCodes = allCodes
		}
		roles, err := admin.Roles(ctx)
		require.NoError(t, err)
		require.Equal(t, wantCodes, adminRoleDetailCodes(roles))
		roles, err = admin.CurrentRoles(ctx, "mixed")
		require.NoError(t, err)
		require.Equal(t, wantCodes, adminRoleDetailCodes(roles))
		for _, role := range roles {
			require.NotEmpty(t, role.DisplayName)
			require.NotEmpty(t, role.Description)
		}
		roles, err = admin.CurrentRoles(ctx, "custom")
		require.NoError(t, err)
		require.Equal(t, []string{"test"}, adminRoleDetailCodes(roles))
		allowed, err := admin.CheckPermissions(ctx, "custom", types.AdminPermissionCheckRequest{Permissions: []types.AdminPermission{types.AdminAccountUser}})
		require.NoError(t, err)
		require.True(t, allowed)
		for _, username := range []string{"name-only", "module", "revoked", "deleted", "ordinary"} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: username, Run: func() {
				roles, err := admin.CurrentRoles(ctx, username)
				if config.SupportsMultipleAdminRoles() && (username == "name-only" || username == "module") {
					require.NoError(t, err)
					require.Len(t, roles, 1)
				} else {
					require.ErrorIs(t, err, errorx.ErrForbidden)
					require.Nil(t, roles)
				}
				allowed, err := admin.CheckPermissions(ctx, username, types.AdminPermissionCheckRequest{Permissions: []types.AdminPermission{types.AdminPermissionAll}})
				require.NoError(t, err)
				require.False(t, allowed)
				allowed, err = admin.CheckPermissions(ctx, username, types.AdminPermissionCheckRequest{Permissions: []types.AdminPermission{types.AdminPermissionAny}})
				require.NoError(t, err)
				require.Equal(t, config.SupportsMultipleAdminRoles() && (username == "name-only" || username == "module"), allowed)
			}})
		}
		return fixtureCases
	})
}

// TestAdminComponentEditionGlobalUsers verifies grant filtering precedes pagination and role summaries remain complete.
func TestAdminComponentEditionGlobalUsers(t *testing.T) {
	sqlFixturesAdmin.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		_, admin := newAdminComponentGrantTestDB(t)
		for _, tc := range []struct {
			name, code string
			page, per  int
			ceIDs      []int64
			multiIDs   []int64
			ceTotal    int
			multiTotal int
			ceDenied   bool
		}{
			{name: "first page", page: 1, per: 1, ceIDs: []int64{4}, multiIDs: []int64{6}, ceTotal: 3, multiTotal: 5},
			{name: "second page", page: 2, per: 1, ceIDs: []int64{3}, multiIDs: []int64{5}, ceTotal: 3, multiTotal: 5},
			{name: "complete page", page: 1, per: 10, ceIDs: []int64{4, 3, 1}, multiIDs: []int64{6, 5, 4, 3, 1}, ceTotal: 3, multiTotal: 5},
			{name: "past last page", page: 9, per: 1, ceIDs: []int64{}, multiIDs: []int64{}, ceTotal: 3, multiTotal: 5},
			{name: "custom global role", code: "test", page: 1, per: 10, ceIDs: []int64{4, 3, 1}, multiIDs: []int64{4, 3, 1}, ceTotal: 3, multiTotal: 3},
			{name: "another global role", code: "custom_owner", page: 1, per: 10, ceIDs: []int64{3}, multiIDs: []int64{3}, ceTotal: 1, multiTotal: 1},
			{name: "name without global grant", code: types.SuperAdminRoleCode, page: 1, per: 10, multiIDs: []int64{5, 3}, multiTotal: 2, ceDenied: true},
			{name: "module role", code: "module_admin", page: 1, per: 10, multiIDs: []int64{6, 3}, multiTotal: 2, ceDenied: true},
			{name: "ordinary role", code: "member", page: 1, per: 10, multiIDs: []int64{}, ceDenied: true},
		} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				req := types.AdminUserListRequest{RoleCode: tc.code, Page: tc.page, Per: tc.per, GlobalOnly: config.SupportsMultipleAdminRoles()}
				users, total, err := admin.Users(ctx, req)
				if !config.SupportsMultipleAdminRoles() && tc.ceDenied {
					require.ErrorIs(t, err, errorx.ErrForbidden)
					require.Nil(t, users)
					require.Zero(t, total)
					return
				}
				require.NoError(t, err)
				wantIDs, wantTotal := tc.ceIDs, tc.ceTotal
				if config.SupportsMultipleAdminRoles() {
					wantIDs, wantTotal = tc.multiIDs, tc.multiTotal
				}
				require.Equal(t, wantTotal, total)
				ids := make([]int64, 0, len(users))
				for _, user := range users {
					ids = append(ids, user.UserID)
					if user.UserID == 3 {
						wantCodes := []string{"custom_owner", "test"}
						if config.SupportsMultipleAdminRoles() {
							wantCodes = []string{"custom_owner", "module_admin", "super_admin", "test"}
						}
						require.Equal(t, wantCodes, adminUserRoleCodes(user))
						require.Equal(t, "uuid-3", user.UUID)
						require.Equal(t, "mixed", user.Username)
						require.Equal(t, "Mixed", user.Nickname)
						require.Equal(t, "avatar-3", user.Avatar)
					}
					for _, role := range user.Roles {
						require.NotEmpty(t, role.DisplayName)
						require.NotEmpty(t, role.Description)
					}
				}
				require.Equal(t, wantIDs, ids)
			}})
		}
		return fixtureCases
	})
}

// TestAdminComponentEditionGlobalRoleMutations keeps custom global grants idempotent and revocations immediately effective.
func TestAdminComponentEditionGlobalRoleMutations(t *testing.T) {
	for _, code := range []string{"test", "custom_owner"} {
		t.Run(code, func(t *testing.T) {
			ctx := context.Background()
			db, admin := newAdminComponentGrantTestDB(t)
			req := types.AdminUserRoleRequest{UserID: 2, RoleCode: code, RoleUUID: adminFixtureRoleUUIDs[code], CurrentUser: "operator", GlobalOnly: config.SupportsMultipleAdminRoles()}
			for range 2 {
				require.NoError(t, admin.AssignRole(ctx, req))
			}
			var active int
			require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = ? AND role_code = ? AND deleted_at IS NULL`, req.UserID, code).Scan(ctx, &active))
			require.Equal(t, 1, active)
			var operatorID int64
			require.NoError(t, db.BunDB.NewRaw(`SELECT operator_user_id FROM user_roles WHERE user_id = ? AND role_code = ? AND deleted_at IS NULL`, req.UserID, code).Scan(ctx, &operatorID))
			require.Equal(t, int64(1), operatorID)
			roles, err := admin.CurrentRoles(ctx, "target")
			require.NoError(t, err)
			require.Equal(t, []string{code}, adminRoleDetailCodes(roles))
			allowed, err := admin.adminRoles.HasPermission(ctx, "target", types.AdminPermissionAll)
			require.NoError(t, err)
			require.True(t, allowed)
			for range 2 {
				require.NoError(t, admin.RemoveRole(ctx, req))
			}
			allowed, err = admin.adminRoles.HasPermission(ctx, "target", types.AdminPermissionAll)
			require.NoError(t, err)
			require.False(t, allowed)
			roles, err = admin.CurrentRoles(ctx, "target")
			require.ErrorIs(t, err, errorx.ErrForbidden)
			require.Nil(t, roles)
			require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = ? AND role_code = ? AND deleted_at IS NULL`, req.UserID, code).Scan(ctx, &active))
			require.Zero(t, active)
			var historical int
			require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = ? AND role_code = ? AND deleted_at IS NOT NULL AND operator_user_id = ?`, req.UserID, code, operatorID).Scan(ctx, &historical))
			require.Equal(t, 1, historical)
		})
	}
}

// TestAdminComponentEditionLastAdminProtection counts only grants accepted by the edition's administrator gate.
func TestAdminComponentEditionLastAdminProtection(t *testing.T) {
	for _, tc := range []struct {
		name, remainingRole string
		holderID            int64
		global              bool
	}{
		{name: "another user with exact grant", remainingRole: "super_admin", holderID: 2},
		{name: "another user with account wildcard", remainingRole: "module_admin", holderID: 2},
		{name: "own other module role", remainingRole: "module_admin", holderID: 1},
		{name: "another user with global grant", remainingRole: "custom_owner", holderID: 2, global: true},
		{name: "own other global role", remainingRole: "custom_owner", holderID: 1, global: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, admin := newAdminComponentGrantTestDB(t)
			_, err := db.Core.ExecContext(ctx, `DELETE FROM user_roles`)
			require.NoError(t, err)
			_, err = db.Core.ExecContext(ctx, `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (?, ?)`, tc.holderID, tc.remainingRole)
			require.NoError(t, err)
			// Deliberately supply the opposite policy to prove the component derives it from the edition.
			req := types.AdminUserRoleRequest{UserID: 1, RoleCode: "test", CurrentUser: "operator", GlobalOnly: config.SupportsMultipleAdminRoles()}
			err = admin.RemoveRole(ctx, req)
			allowed := config.SupportsMultipleAdminRoles() || tc.global
			if allowed {
				require.NoError(t, err)
				require.NoError(t, admin.RemoveRole(ctx, req), "repeated revocation remains idempotent")
			} else {
				require.ErrorIs(t, err, errorx.ErrLastAccountAdmin)
			}
			var active int
			require.NoError(t, db.Core.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = 1 AND role_code = 'test' AND deleted_at IS NULL`).Scan(ctx, &active))
			require.Equal(t, !allowed, active == 1)
			holder := "target"
			if tc.holderID == 1 {
				holder = "operator"
			}
			permissions := config.PlatformAdminPermissions([]types.AdminPermission{types.AdminAccountAdmin})
			hasPermission, err := admin.adminRoles.HasPermission(ctx, holder, permissions...)
			require.NoError(t, err)
			require.True(t, hasPermission || !allowed, "an allowed removal must retain a user accepted by the administrator gate")
		})
	}
}

// TestAdminComponentEditionNonGlobalRoleMutations denies non-global CE writes while preserving module roles in other editions.
func TestAdminComponentEditionNonGlobalRoleMutations(t *testing.T) {
	for _, code := range []string{"module_admin", types.SuperAdminRoleCode, "member"} {
		t.Run(code, func(t *testing.T) {
			ctx := context.Background()
			db, admin := newAdminComponentGrantTestDB(t)
			req := types.AdminUserRoleRequest{UserID: 2, RoleCode: code, RoleUUID: adminFixtureRoleUUIDs[code], CurrentUser: "operator", GlobalOnly: config.SupportsMultipleAdminRoles()}
			assignErr, removeErr := admin.AssignRole(ctx, req), admin.RemoveRole(ctx, req)
			switch {
			case !config.SupportsMultipleAdminRoles():
				require.ErrorIs(t, assignErr, errorx.ErrForbidden)
				require.ErrorIs(t, removeErr, errorx.ErrForbidden)
				if code != "member" {
					req.UserID = 5
					if code == "module_admin" {
						req.UserID = 6
					}
					require.ErrorIs(t, admin.RemoveRole(ctx, req), errorx.ErrForbidden)
					var active int
					require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = ? AND role_code = ? AND deleted_at IS NULL`, req.UserID, code).Scan(ctx, &active))
					require.Equal(t, 1, active)
				}
			case code == "member":
				require.ErrorIs(t, assignErr, errorx.ErrNotFound)
				require.ErrorIs(t, removeErr, errorx.ErrNotFound)
			default:
				require.NoError(t, assignErr)
				require.NoError(t, removeErr)
			}
			allowed, err := admin.adminRoles.HasPermission(ctx, "target", types.AdminPermissionAll)
			require.NoError(t, err)
			require.False(t, allowed)
			var active int
			require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND deleted_at IS NULL`).Scan(ctx, &active))
			require.Zero(t, active)
			require.NoError(t, db.BunDB.NewRaw(`SELECT COUNT(*) FROM user_roles WHERE user_id = 3 AND role_code = 'member' AND deleted_at IS NULL`).Scan(ctx, &active))
			require.Equal(t, 1, active)
		})
	}
}

// sqlFixturesAdmin shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAdmin = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectUserRoles_146fae3_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (ur.user_id = 2 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_1a5a9cf_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (ur.user_id = 2 AND ur.role_code = 'custom_owner') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_63aab4b_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (NOT (ur.user_id = 2 AND ur.role_code = 'test')) AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_6690893_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (ur.user_id = 2 AND ur.role_code = 'super_admin') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_6d9028a_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (ur.user_id = 2 AND ur.role_code = 'module_admin') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_7326260_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (NOT (ur.user_id = 2 AND ur.role_code = 'custom_owner')) AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_7bd1350_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (ur.user_id = 1 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_b76c983_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (NOT (ur.user_id = 2 AND ur.role_code = 'module_admin')) AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_cc94037_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (NOT (ur.user_id = 1 AND ur.role_code = 'test')) AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_dfb58a1_active":   `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (u.account_status = 'active') AND (NOT (ur.user_id = 2 AND ur.role_code = 'super_admin')) AND "ur"."deleted_at" IS NULL)`,
		"selectedRole_custom_owner":        `SELECT "ar"."uuid", ar.is_admin AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'custom_owner')`,
		"selectedRole_custom_owner_global": `SELECT "ar"."uuid", ar.is_admin AND EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*')) AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'custom_owner')`,
		"selectedRole_member":              `SELECT "ar"."uuid", ar.is_admin AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'member')`,
		"selectedRole_member_global":       `SELECT "ar"."uuid", ar.is_admin AND EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*')) AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'member')`,
		"selectedRole_module_admin":        `SELECT "ar"."uuid", ar.is_admin AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'module_admin')`,
		"selectedRole_module_admin_global": `SELECT "ar"."uuid", ar.is_admin AND EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*')) AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'module_admin')`,
		"selectedRole_super_admin":         `SELECT "ar"."uuid", ar.is_admin AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'super_admin')`,
		"selectedRole_super_admin_global":  `SELECT "ar"."uuid", ar.is_admin AND EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*')) AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'super_admin')`,
		"selectedRole_test":                `SELECT "ar"."uuid", ar.is_admin AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'test')`,
		"selectedRole_test_global":         `SELECT "ar"."uuid", ar.is_admin AND EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*')) AS eligible FROM "roles" AS "ar" WHERE (ar.role_code = 'test')`,

		"insertUsers_4354a27":                `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (1, 0, 'Operator', 'operator', DEFAULT, '', DEFAULT, 'uuid-1', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (2, 0, 'Target', 'target', DEFAULT, '', DEFAULT, 'uuid-2', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (3, 0, 'Mixed', 'mixed', DEFAULT, '', DEFAULT, 'uuid-3', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', 'avatar-3', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (4, 0, 'Custom', 'custom', DEFAULT, '', DEFAULT, 'uuid-4', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (5, 0, 'Name Only', 'name-only', DEFAULT, '', DEFAULT, 'uuid-5', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (6, 0, 'Module', 'module', DEFAULT, '', DEFAULT, 'uuid-6', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (7, 0, 'Revoked', 'revoked', DEFAULT, '', DEFAULT, 'uuid-7', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (8, 0, 'Deleted', 'deleted', DEFAULT, '', DEFAULT, 'uuid-8', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT), (9, 0, 'Ordinary', 'ordinary', DEFAULT, '', DEFAULT, 'uuid-9', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertStatement_019c839":            `INSERT INTO roles (uuid, role_code, display_name, description, user_id, is_admin) VALUES ('00000000-0000-4000-8000-000000000001', 'test', 'Test Owner', 'Custom global role', 0, TRUE), ('00000000-0000-4000-8000-000000000002', 'custom_owner', 'Custom Owner', 'Another global role', 0, TRUE), ('00000000-0000-4000-8000-000000000003', 'super_admin', 'Name Only', 'No global grant', 0, TRUE), ('00000000-0000-4000-8000-000000000004', 'module_admin', 'Module Admin', 'Account grants only', 0, TRUE), ('00000000-0000-4000-8000-000000000005', 'member', 'Member', 'Ordinary role with a wildcard', 0, FALSE)`,
		"insertStatement_a658b1e":            `INSERT INTO admin_role_permissions (role_code, permission_code) VALUES ('test', '*'), ('test', 'account/user'), ('custom_owner', '*'), ('custom_owner', 'system/dashboard'), ('super_admin', 'account/admin'), ('module_admin', 'account/*'), ('member', '*')`,
		"insertStatement_4dc99c6":            `INSERT INTO user_roles (user_id, role_code, deleted_at) VALUES (1, 'test', NULL), (3, 'test', NULL), (3, 'custom_owner', NULL), (3, 'custom_owner', CURRENT_TIMESTAMP), (3, 'super_admin', NULL), (3, 'module_admin', NULL), (3, 'member', NULL), (4, 'test', NULL), (5, 'super_admin', NULL), (6, 'module_admin', NULL), (7, 'test', CURRENT_TIMESTAMP), (8, 'test', NULL), (9, 'member', NULL)`,
		"insertStatement_0d86ba4":            `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (1, 'custom_owner')`,
		"selectStatement_8a5b621":            `SELECT pg_advisory_xact_lock({{unixnano}})`,
		"selectUsers_6dbe1c3":                `SELECT EXISTS (SELECT 1 FROM "users" AS "user" WHERE (id = 1) AND "user"."deleted_at" IS NULL)`,
		"selectUsers_44844a8":                `SELECT "user"."id" FROM "users" AS "user" WHERE (username = 'operator') AND "user"."deleted_at" IS NULL`,
		"selectRoles_1200a60":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'test') AND (ar.is_admin = TRUE))`,
		"selectUserRoles_7bd1350":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (ur.user_id = 1 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_cc94037":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (NOT (ur.user_id = 1 AND ur.role_code = 'test')) AND "ur"."deleted_at" IS NULL)`,
		"updateUserRoles_4196b95":            `UPDATE "user_roles" AS "ur" SET deleted_at = CURRENT_TIMESTAMP, operator_user_id = 1 WHERE (user_id = 1 AND role_code = 'test') AND (deleted_at IS NULL) AND "ur"."deleted_at" IS NULL`,
		"selectStatement_463b8b4":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 1 AND role_code = 'test' AND deleted_at IS NULL`,
		"selectAdminRolePermissions_b3923e1": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'operator' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin', 'account/*', '*')))`,
		"selectRoles_efe2f3b":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'test') AND (ar.is_admin = TRUE) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))))`,
		"selectUserRoles_e796761":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (ur.user_id = 1 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_34e0719":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (NOT (ur.user_id = 1 AND ur.role_code = 'test')) AND "ur"."deleted_at" IS NULL)`,
		"selectAdminRolePermissions_75639b4": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'operator' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectUsers_86b71a3":                `SELECT EXISTS (SELECT 1 FROM "users" AS "user" WHERE (id = 2) AND (NOT login_frozen) AND "user"."deleted_at" IS NULL)`,
		"selectRoles_a513de8":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'module_admin') AND (ar.is_admin = TRUE))`,
		"insertUserRoles_69d0abb":            `INSERT INTO "user_roles" AS "ur" ("id", "user_id", "role_code", "operator_user_id", "created_at", "deleted_at") VALUES (DEFAULT, 2, 'module_admin', 1, DEFAULT, DEFAULT) ON CONFLICT (user_id, role_code) WHERE deleted_at IS NULL DO NOTHING RETURNING "id", "created_at", "deleted_at"`,
		"selectUsers_e13ceab":                `SELECT EXISTS (SELECT 1 FROM "users" AS "user" WHERE (id = 2) AND "user"."deleted_at" IS NULL)`,
		"selectUserRoles_6d9028a":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (ur.user_id = 2 AND ur.role_code = 'module_admin') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_b76c983":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'module_admin')) AND "ur"."deleted_at" IS NULL)`,
		"updateUserRoles_9715ce7":            `UPDATE "user_roles" AS "ur" SET deleted_at = CURRENT_TIMESTAMP, operator_user_id = 1 WHERE (user_id = 2 AND role_code = 'module_admin') AND (deleted_at IS NULL) AND "ur"."deleted_at" IS NULL`,
		"selectAdminRolePermissions_6f367f2": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'target' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectStatement_77d4524":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND deleted_at IS NULL`,
		"selectStatement_8229b8f":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 3 AND role_code = 'member' AND deleted_at IS NULL`,
		"selectRoles_77e2125":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'module_admin') AND (ar.is_admin = TRUE) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))))`,
		"insertStatement_0692706":            `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (2, 'super_admin')`,
		"selectAdminRolePermissions_823d450": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'target' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin', 'account/*', '*')))`,
		"selectRoles_cfce8da":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'member') AND (ar.is_admin = TRUE))`,
		"selectRoles_8794f7e":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'member') AND (ar.is_admin = TRUE) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))))`,
		"insertStatement_c5524b6":            `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (1, 'module_admin')`,
		"selectRoles_3c5a454":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_6830a97": `SELECT "arp"."role_code", "arp"."permission_code", "arp"."created_at" FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code IN ('custom_owner', 'module_admin', 'super_admin', 'test')) ORDER BY "role_code" ASC, "permission_code" ASC`,
		"selectRoles_137e4cd":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'mixed' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectRoles_067eb16":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'custom' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_ec8ae65": `SELECT "arp"."role_code", "arp"."permission_code", "arp"."created_at" FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code IN ('test')) ORDER BY "role_code" ASC, "permission_code" ASC`,
		"selectAdminRolePermissions_ed7d17b": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/user', 'account/*', '*')))`,
		"selectRoles_1fbea1d":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'name-only' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_11522e4": `SELECT "arp"."role_code", "arp"."permission_code", "arp"."created_at" FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code IN ('super_admin')) ORDER BY "role_code" ASC, "permission_code" ASC`,
		"selectAdminRolePermissions_cb2b1c8": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'name-only' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectRoles_a80be45":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" JOIN user_roles AS ur ON ur.role_code = ar.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'name-only' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE))`,
		"selectRoles_95618fb":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'module' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_ee400f4": `SELECT "arp"."role_code", "arp"."permission_code", "arp"."created_at" FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code IN ('module_admin')) ORDER BY "role_code" ASC, "permission_code" ASC`,
		"selectAdminRolePermissions_89daf46": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'module' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectRoles_60c5f09":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" JOIN user_roles AS ur ON ur.role_code = ar.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'module' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE))`,
		"selectRoles_17a71a7":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'revoked' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_5bca474": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'revoked' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectRoles_d390569":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" JOIN user_roles AS ur ON ur.role_code = ar.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'revoked' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE))`,
		"selectRoles_f8a2a54":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'deleted' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_a7626a6": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'deleted' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectRoles_8fa8ba3":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" JOIN user_roles AS ur ON ur.role_code = ar.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'deleted' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE))`,
		"selectRoles_a9f63ef":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'ordinary' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_c59b601": `SELECT EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'ordinary' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))`,
		"selectRoles_ef5308b":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" JOIN user_roles AS ur ON ur.role_code = ar.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'ordinary' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE))`,
		"selectRoles_7581811":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'custom_owner') AND (ar.is_admin = TRUE))`,
		"insertUserRoles_2db2cf6":            `INSERT INTO "user_roles" AS "ur" ("id", "user_id", "role_code", "operator_user_id", "created_at", "deleted_at") VALUES (DEFAULT, 2, 'custom_owner', 1, DEFAULT, DEFAULT) ON CONFLICT (user_id, role_code) WHERE deleted_at IS NULL DO NOTHING RETURNING "id", "created_at", "deleted_at"`,
		"selectStatement_1700aa2":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND role_code = 'custom_owner' AND deleted_at IS NULL`,
		"selectStatement_aa383ac":            `SELECT operator_user_id FROM user_roles WHERE user_id = 2 AND role_code = 'custom_owner' AND deleted_at IS NULL`,
		"selectRoles_935ffa8":                `SELECT "ar"."role_code", "ar"."display_name", "ar"."description", "ar"."is_admin", "ar"."is_builtin", "ar"."can_delete", "ar"."created_at", "ar"."user_id", "ar"."uuid" FROM "roles" AS "ar" WHERE (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id WHERE (ur.role_code = ar.role_code) AND (ur.deleted_at IS NULL) AND (u.username = 'target' AND u.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) AND (ar.is_admin = TRUE) ORDER BY "created_at" DESC, "role_code" ASC`,
		"selectAdminRolePermissions_5263cad": `SELECT "arp"."role_code", "arp"."permission_code", "arp"."created_at" FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code IN ('custom_owner')) ORDER BY "role_code" ASC, "permission_code" ASC`,
		"selectUserRoles_1a5a9cf":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (ur.user_id = 2 AND ur.role_code = 'custom_owner') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_7326260":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'custom_owner')) AND "ur"."deleted_at" IS NULL)`,
		"updateUserRoles_49f9837":            `UPDATE "user_roles" AS "ur" SET deleted_at = CURRENT_TIMESTAMP, operator_user_id = 1 WHERE (user_id = 2 AND role_code = 'custom_owner') AND (deleted_at IS NULL) AND "ur"."deleted_at" IS NULL`,
		"selectStatement_4867c4c":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND role_code = 'custom_owner' AND deleted_at IS NOT NULL AND operator_user_id = 1`,
		"selectRoles_9a1d9f4":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'custom_owner') AND (ar.is_admin = TRUE) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))))`,
		"selectUserRoles_02c7748":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (ur.user_id = 2 AND ur.role_code = 'custom_owner') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_d124839":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_4685de2":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 1`,
		"selectUserRoles_940ebe3":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (6)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_f787076":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 1 OFFSET 1`,
		"selectUserRoles_c1c0dc3":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (5)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_650a2d9":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_44537e1":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (6, 5, 4, 3, 1)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_3522791":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 1 OFFSET 8`,
		"selectUserRoles_370ddd3":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'test') AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_87ed172":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_bf22574":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (4, 3, 1)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_78672d1":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'custom_owner') AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_f962574":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'custom_owner') AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_c77c067":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (3)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_a5c11f3":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'super_admin') AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_125c1b9":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'super_admin') AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_b02609a":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (5, 3)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_6d3a0b1":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'module_admin') AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_723fec2":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'module_admin') AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_3ba9192":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (6, 3)) AND (ur.deleted_at IS NULL) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_d3cc067":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'member') AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_75406ea":            `SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'member') AND "ur"."deleted_at" IS NULL)) ORDER BY u.id DESC LIMIT 10`,
		"selectUserRoles_6e18799":            `SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND "ur"."deleted_at" IS NULL))`,
		"selectUserRoles_fb8eef1":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (3)) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectUserRoles_8cdf499":            `SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM "user_roles" AS "ur" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (4, 3, 1)) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND "ur"."deleted_at" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC`,
		"selectRoles_f72a701":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'super_admin') AND (ar.is_admin = TRUE) AND (EXISTS (SELECT 1 FROM "admin_role_permissions" AS "arp" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))))`,
		"insertStatement_1f835a8":            `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (2, 'module_admin')`,
		"selectRoles_54e8eb9":                `SELECT EXISTS (SELECT 1 FROM "roles" AS "ar" WHERE (ar.role_code = 'super_admin') AND (ar.is_admin = TRUE))`,
		"insertUserRoles_0a7b053":            `INSERT INTO "user_roles" AS "ur" ("id", "user_id", "role_code", "operator_user_id", "created_at", "deleted_at") VALUES (DEFAULT, 2, 'super_admin', 1, DEFAULT, DEFAULT) ON CONFLICT (user_id, role_code) WHERE deleted_at IS NULL DO NOTHING RETURNING "id", "created_at", "deleted_at"`,
		"selectUserRoles_6690893":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (ur.user_id = 2 AND ur.role_code = 'super_admin') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_dfb58a1":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'super_admin')) AND "ur"."deleted_at" IS NULL)`,
		"updateUserRoles_b93cff5":            `UPDATE "user_roles" AS "ur" SET deleted_at = CURRENT_TIMESTAMP, operator_user_id = 1 WHERE (user_id = 2 AND role_code = 'super_admin') AND (deleted_at IS NULL) AND "ur"."deleted_at" IS NULL`,
		"insertUserRoles_70d8ebf":            `INSERT INTO "user_roles" AS "ur" ("id", "user_id", "role_code", "operator_user_id", "created_at", "deleted_at") VALUES (DEFAULT, 2, 'test', 1, DEFAULT, DEFAULT) ON CONFLICT (user_id, role_code) WHERE deleted_at IS NULL DO NOTHING RETURNING "id", "created_at", "deleted_at"`,
		"selectStatement_4ab793b":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND role_code = 'test' AND deleted_at IS NULL`,
		"selectStatement_2a1f154":            `SELECT operator_user_id FROM user_roles WHERE user_id = 2 AND role_code = 'test' AND deleted_at IS NULL`,
		"selectUserRoles_146fae3":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (ur.user_id = 2 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"selectUserRoles_63aab4b":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('account/admin:set_user', 'account/admin', 'account/*', '*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'test')) AND "ur"."deleted_at" IS NULL)`,
		"updateUserRoles_205da82":            `UPDATE "user_roles" AS "ur" SET deleted_at = CURRENT_TIMESTAMP, operator_user_id = 1 WHERE (user_id = 2 AND role_code = 'test') AND (deleted_at IS NULL) AND "ur"."deleted_at" IS NULL`,
		"selectStatement_5e9d24c":            `SELECT COUNT(*) FROM user_roles WHERE user_id = 2 AND role_code = 'test' AND deleted_at IS NOT NULL AND operator_user_id = 1`,
		"selectUserRoles_fab7c42":            `SELECT EXISTS (SELECT 1 FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (ur.user_id = 2 AND ur.role_code = 'test') AND "ur"."deleted_at" IS NULL)`,
		"insertStatement_9b96afc":            `INSERT INTO user_roles (user_id, role_code) VALUES (1, 'test'), (2, 'custom_owner')`,
	},
	Columns: map[string][]string{
		"usersFields_b9b196b":     {"email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"rolesFields_0175203":     {"role_code", "display_name", "description", "is_admin", "is_builtin", "can_delete", "created_at", "user_id", "uuid"},
		"userRolesFields_a6a536a": {"user_id", "uuid", "username", "nickname", "avatar"},
		"userRolesFields_1727720": {"user_id", "role_code", "display_name", "description"},
	},
	Tests: map[string]map[string]string{
		"TestAdminComponentEditionLastAdminProtection/own_other_global_role": {
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.343456+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.343456Z"},false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13823},{"clock_offset_us":-13823}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0d86ba4"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_b3923e1"}
]`,
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.315138+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.315138Z"},false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14331},{"clock_offset_us":-14331}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0d86ba4"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_b3923e1"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.967631+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.967631Z"},false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10805},{"clock_offset_us":-10805}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0d86ba4"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_e796761"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_34e0719"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_e796761"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_75639b4"}
]`,
		},
		"TestAdminComponentEditionNonGlobalRoleMutations/module_admin": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.329868+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.329868Z"},false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13349},{"clock_offset_us":-13349}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000004",true]],"sql_ref":"selectedRole_module_admin"},
{"columns":["id","created_at","deleted_at"],"rows":[[359,{"clock_offset_us":-13349},null]],"sql_ref":"insertUserRoles_69d0abb"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_a513de8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_6d9028a_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_b76c983_active"},
{"affected":1,"sql_ref":"updateUserRoles_9715ce7"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.367078+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.367078Z"},false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9851},{"clock_offset_us":-9851}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000004",true]],"sql_ref":"selectedRole_module_admin"},
{"columns":["id","created_at","deleted_at"],"rows":[[599,{"clock_offset_us":-9851},null]],"sql_ref":"insertUserRoles_69d0abb"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_a513de8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_6d9028a_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_b76c983_active"},
{"affected":1,"sql_ref":"updateUserRoles_9715ce7"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.981011+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.981011Z"},false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10594},{"clock_offset_us":-10594}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000004",false]],"sql_ref":"selectedRole_module_admin_global"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_77e2125"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"users\" AS \"user\" WHERE (id = 6) AND \"user\".\"deleted_at\" IS NULL)"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_77e2125"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT COUNT(*) FROM user_roles WHERE user_id = 6 AND role_code = 'module_admin' AND deleted_at IS NULL"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
		},
		"TestAdminComponentEditionLastAdminProtection/another_user_with_exact_grant": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.244685+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.244685Z"},false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-25648},{"clock_offset_us":-25648}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0692706"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.259805+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.259805Z"},false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-24115},{"clock_offset_us":-24115}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0692706"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.91671+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.91671Z"},false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9877},{"clock_offset_us":-9877}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_0692706"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_e796761"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_34e0719"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"}
]`,
		},
		"TestAdminComponentEditionNonGlobalRoleMutations/member": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.356367+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.356367Z"},false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-11881},{"clock_offset_us":-11881}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000005",false]],"sql_ref":"selectedRole_member"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_cfce8da"},
{"tx":"rollback"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.393324+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.393324Z"},false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9471},{"clock_offset_us":-9471}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000005",false]],"sql_ref":"selectedRole_member"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_cfce8da"},
{"tx":"rollback"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:37.006875+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:37.006875Z"},false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9267},{"clock_offset_us":-9267}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000005",false]],"sql_ref":"selectedRole_member_global"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_8794f7e"},
{"tx":"rollback"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
		},
		"TestAdminComponentEditionLastAdminProtection/own_other_module_role": {
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.306127+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.306127Z"},false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10596},{"clock_offset_us":-10596}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_c5524b6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_b3923e1"}
]`,
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.286911+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.286911Z"},false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13829},{"clock_offset_us":-13829}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_c5524b6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_b3923e1"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.941266+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.941266Z"},false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9376},{"clock_offset_us":-9376}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_c5524b6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_e796761"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_34e0719"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_75639b4"}
]`,
		},
		"TestAdminComponentEditionGlobalCatalog/name-only": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.133132+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.133132Z"},false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"]],"sql_ref":"selectRoles_1fbea1d","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["super_admin","account/admin",{"clock_offset_us":-20467}]],"sql_ref":"selectAdminRolePermissions_11522e4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_cb2b1c8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_a80be45"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.129294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.129294Z"},false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"]],"sql_ref":"selectRoles_1fbea1d","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["super_admin","account/admin",{"clock_offset_us":-16520}]],"sql_ref":"selectAdminRolePermissions_11522e4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_cb2b1c8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_a80be45"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.843305+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.843305Z"},false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))"},
{"rows":[["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"]],"sql_ref":"selectRoles_1fbea1d","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["super_admin","account/admin",{"clock_offset_us":-15172}]],"sql_ref":"selectAdminRolePermissions_11522e4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_cb2b1c8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_cb2b1c8"}
]`,
		},
		"TestAdminComponentEditionGlobalCatalog/module": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.133132+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.133132Z"},false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"]],"sql_ref":"selectRoles_95618fb","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["module_admin","account/*",{"clock_offset_us":-20467}]],"sql_ref":"selectAdminRolePermissions_ee400f4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_89daf46"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_60c5f09"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.129294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.129294Z"},false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"]],"sql_ref":"selectRoles_95618fb","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["module_admin","account/*",{"clock_offset_us":-16520}]],"sql_ref":"selectAdminRolePermissions_ee400f4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_89daf46"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_60c5f09"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.843305+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.843305Z"},false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))"},
{"rows":[["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"]],"sql_ref":"selectRoles_95618fb","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"rows":[["module_admin","account/*",{"clock_offset_us":-15172}]],"sql_ref":"selectAdminRolePermissions_ee400f4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_89daf46"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_89daf46"}
]`,
		},
		"TestAdminComponentEditionGlobalCatalog/revoked": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.133132+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.133132Z"},false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_17a71a7","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_5bca474"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_d390569"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.129294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.129294Z"},false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_17a71a7","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_5bca474"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_d390569"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.843305+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.843305Z"},false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))"},
{"rows":[],"sql_ref":"selectRoles_17a71a7","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_5bca474"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_5bca474"}
]`,
		},
		"TestAdminComponentEditionGlobalCatalog/deleted": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.133132+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.133132Z"},false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_f8a2a54","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_a7626a6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_8fa8ba3"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.129294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.129294Z"},false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_f8a2a54","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_a7626a6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_8fa8ba3"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.843305+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.843305Z"},false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))"},
{"rows":[],"sql_ref":"selectRoles_f8a2a54","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_a7626a6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_a7626a6"}
]`,
		},
		"TestAdminComponentEditionGlobalCatalog/ordinary": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.133132+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.133132Z"},false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-20467},{"clock_offset_us":-20467}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-20467}],["custom_owner","system/dashboard",{"clock_offset_us":-20467}],["module_admin","account/*",{"clock_offset_us":-20467}],["super_admin","account/admin",{"clock_offset_us":-20467}],["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-20467},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-20467}],["test","account/user",{"clock_offset_us":-20467}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_a9f63ef","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c59b601"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_ef5308b"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.129294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.129294Z"},false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-16520},{"clock_offset_us":-16520}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-16520}],["custom_owner","system/dashboard",{"clock_offset_us":-16520}],["module_admin","account/*",{"clock_offset_us":-16520}],["super_admin","account/admin",{"clock_offset_us":-16520}],["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-16520},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-16520}],["test","account/user",{"clock_offset_us":-16520}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_ed7d17b"},
{"rows":[],"sql_ref":"selectRoles_a9f63ef","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c59b601"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_ef5308b"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.843305+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.843305Z"},false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-15172},{"clock_offset_us":-15172}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"sql_ref":"selectRoles_3c5a454","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"sql_ref":"selectRoles_137e4cd","columns_ref":"rolesFields_0175203","rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000002"],["module_admin","Module Admin","Account grants only",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000004"],["super_admin","Name Only","No global grant",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000003"],["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]]},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_6830a97","rows":[["custom_owner","*",{"clock_offset_us":-15172}],["custom_owner","system/dashboard",{"clock_offset_us":-15172}],["module_admin","account/*",{"clock_offset_us":-15172}],["super_admin","account/admin",{"clock_offset_us":-15172}],["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-15172},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_067eb16","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[["test","*",{"clock_offset_us":-15172}],["test","account/user",{"clock_offset_us":-15172}]]},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" JOIN roles AS ar ON ar.role_code = arp.role_code JOIN user_roles AS ur ON ur.role_code = arp.role_code JOIN users AS u ON u.id = ur.user_id WHERE (u.username = 'custom' AND u.deleted_at IS NULL) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')))"},
{"rows":[],"sql_ref":"selectRoles_a9f63ef","columns_ref":"rolesFields_0175203"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c59b601"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_c59b601"}
]`,
		},
		"TestAdminComponentEditionGlobalRoleMutations/custom_owner": {
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.220773+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.220773Z"},false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-35583},{"clock_offset_us":-35583}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner"},
{"columns":["id","created_at","deleted_at"],"rows":[[509,{"clock_offset_us":-35583},null]],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_aa383ac"},
{"rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-35583},0,"00000000-0000-4000-8000-000000000002"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_5263cad","rows":[
  ["custom_owner","*",{"clock_offset_us":-35583}],
  ["custom_owner","system/dashboard",{"clock_offset_us":-35583}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_7581811"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_1a5a9cf_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7326260_active"},
{"affected":1,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_7581811"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_1a5a9cf_active"},
{"affected":0,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4867c4c"}
]`,
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.215015+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.215015Z"},false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-28163},{"clock_offset_us":-28163}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner"},
{"columns":["id","created_at","deleted_at"],"rows":[[269,{"clock_offset_us":-28163},null]],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_aa383ac"},
{"rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-28163},0,"00000000-0000-4000-8000-000000000002"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_5263cad","rows":[
  ["custom_owner","*",{"clock_offset_us":-28163}],
  ["custom_owner","system/dashboard",{"clock_offset_us":-28163}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_7581811"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_1a5a9cf_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7326260_active"},
{"affected":1,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_7581811"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_1a5a9cf_active"},
{"affected":0,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4867c4c"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.900035+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.900035Z"},false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13804},{"clock_offset_us":-13804}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner_global"},
{"columns":["id","created_at","deleted_at"],"rows":[[70,{"clock_offset_us":-13804},null]],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000002",true]],"sql_ref":"selectedRole_custom_owner_global"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_2db2cf6"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_aa383ac"},
{"rows":[["custom_owner","Custom Owner","Another global role",true,false,true,{"clock_offset_us":-13804},0,"00000000-0000-4000-8000-000000000002"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_5263cad","rows":[
  ["custom_owner","*",{"clock_offset_us":-13804}],
  ["custom_owner","system/dashboard",{"clock_offset_us":-13804}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_9a1d9f4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_02c7748"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'custom_owner')) AND \"ur\".\"deleted_at\" IS NULL)"},
{"affected":1,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_9a1d9f4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_02c7748"},
{"affected":0,"sql_ref":"updateUserRoles_49f9837"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_1700aa2"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4867c4c"}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/first_page": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_6","sql_ref":"selectUserRoles_d124839"},
{"rows":[[6,"uuid-6","module","Module",""]],"group":"list_count_6","sql_ref":"selectUserRoles_4685de2","columns_ref":"userRolesFields_a6a536a"},
{"rows":[[6,"module_admin","Module Admin","Account grants only"]],"sql_ref":"selectUserRoles_940ebe3","columns_ref":"userRolesFields_1727720"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_6","sql_ref":"selectUserRoles_d124839"},
{"rows":[[6,"uuid-6","module","Module",""]],"group":"list_count_6","sql_ref":"selectUserRoles_4685de2","columns_ref":"userRolesFields_a6a536a"},
{"rows":[[6,"module_admin","Module Admin","Account grants only"]],"sql_ref":"selectUserRoles_940ebe3","columns_ref":"userRolesFields_1727720"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[3]],"group":"list_count_6","sql_ref":"selectUserRoles_6e18799"},
{"rows":[[4,"uuid-4","custom","Custom",""]],"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 1","group":"list_count_6","columns_ref":"userRolesFields_a6a536a"},
{"rows":[[4,"test","Test Owner","Custom global role"]],"sql":"SELECT ur.user_id, ar.role_code, ar.display_name, ar.description FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id IN (4)) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL ORDER BY ur.user_id ASC, ar.role_code ASC","columns_ref":"userRolesFields_1727720"}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/second_page": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_9","sql_ref":"selectUserRoles_d124839"},
{"rows":[[5,"uuid-5","name-only","Name Only",""]],"group":"list_count_9","sql_ref":"selectUserRoles_f787076","columns_ref":"userRolesFields_a6a536a"},
{"rows":[[5,"super_admin","Name Only","No global grant"]],"sql_ref":"selectUserRoles_c1c0dc3","columns_ref":"userRolesFields_1727720"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_9","sql_ref":"selectUserRoles_d124839"},
{"rows":[[5,"uuid-5","name-only","Name Only",""]],"group":"list_count_9","sql_ref":"selectUserRoles_f787076","columns_ref":"userRolesFields_a6a536a"},
{"rows":[[5,"super_admin","Name Only","No global grant"]],"sql_ref":"selectUserRoles_c1c0dc3","columns_ref":"userRolesFields_1727720"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"rows":[[3,"uuid-3","mixed","Mixed","avatar-3"]],"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 1 OFFSET 1","group":"list_count_9","columns_ref":"userRolesFields_a6a536a"},
{"columns":["count"],"rows":[[3]],"group":"list_count_9","sql_ref":"selectUserRoles_6e18799"},
{"sql_ref":"selectUserRoles_fb8eef1","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"test","Test Owner","Custom global role"]]}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/complete_page": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_12","sql_ref":"selectUserRoles_d124839"},
{"group":"list_count_12","sql_ref":"selectUserRoles_650a2d9","columns_ref":"userRolesFields_a6a536a","rows":[[6,"uuid-6","module","Module",""],[5,"uuid-5","name-only","Name Only",""],[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"sql_ref":"selectUserRoles_44537e1","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"],[5,"super_admin","Name Only","No global grant"],[6,"module_admin","Module Admin","Account grants only"]]}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"group":"list_count_12","sql_ref":"selectUserRoles_650a2d9","columns_ref":"userRolesFields_a6a536a","rows":[[6,"uuid-6","module","Module",""],[5,"uuid-5","name-only","Name Only",""],[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"columns":["count"],"rows":[[5]],"group":"list_count_12","sql_ref":"selectUserRoles_d124839"},
{"sql_ref":"selectUserRoles_44537e1","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"],[5,"super_admin","Name Only","No global grant"],[6,"module_admin","Module Admin","Account grants only"]]}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[3]],"group":"list_count_12","sql_ref":"selectUserRoles_6e18799"},
{"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 10","group":"list_count_12","columns_ref":"userRolesFields_a6a536a","rows":[[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"sql_ref":"selectUserRoles_8cdf499","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"]]}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/past_last_page": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_15","sql_ref":"selectUserRoles_d124839"},
{"rows":[],"group":"list_count_15","sql_ref":"selectUserRoles_3522791","columns_ref":"userRolesFields_a6a536a"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[5]],"group":"list_count_15","sql_ref":"selectUserRoles_d124839"},
{"rows":[],"group":"list_count_15","sql_ref":"selectUserRoles_3522791","columns_ref":"userRolesFields_a6a536a"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[3]],"group":"list_count_15","sql_ref":"selectUserRoles_6e18799"},
{"rows":[],"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 1 OFFSET 8","group":"list_count_15","columns_ref":"userRolesFields_a6a536a"}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/custom_global_role": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[3]],"group":"list_count_17","sql_ref":"selectUserRoles_370ddd3"},
{"group":"list_count_17","sql_ref":"selectUserRoles_87ed172","columns_ref":"userRolesFields_a6a536a","rows":[[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"sql_ref":"selectUserRoles_bf22574","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"]]}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[3]],"group":"list_count_17","sql_ref":"selectUserRoles_370ddd3"},
{"group":"list_count_17","sql_ref":"selectUserRoles_87ed172","columns_ref":"userRolesFields_a6a536a","rows":[[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"sql_ref":"selectUserRoles_bf22574","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"]]}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'test') AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 10","group":"list_count_18","columns_ref":"userRolesFields_a6a536a","rows":[[4,"uuid-4","custom","Custom",""],[3,"uuid-3","mixed","Mixed","avatar-3"],[1,"uuid-1","operator","Operator",""]]},
{"columns":["count"],"rows":[[3]],"sql":"SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'test') AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL))","group":"list_count_18"},
{"sql_ref":"selectUserRoles_8cdf499","columns_ref":"userRolesFields_1727720","rows":[[1,"test","Test Owner","Custom global role"],[3,"custom_owner","Custom Owner","Another global role"],[3,"test","Test Owner","Custom global role"],[4,"test","Test Owner","Custom global role"]]}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/another_global_role": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[1]],"group":"list_count_20","sql_ref":"selectUserRoles_78672d1"},
{"rows":[[3,"uuid-3","mixed","Mixed","avatar-3"]],"group":"list_count_20","sql_ref":"selectUserRoles_f962574","columns_ref":"userRolesFields_a6a536a"},
{"sql_ref":"selectUserRoles_c77c067","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"]]}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[1]],"group":"list_count_20","sql_ref":"selectUserRoles_78672d1"},
{"rows":[[3,"uuid-3","mixed","Mixed","avatar-3"]],"group":"list_count_20","sql_ref":"selectUserRoles_f962574","columns_ref":"userRolesFields_a6a536a"},
{"sql_ref":"selectUserRoles_c77c067","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"]]}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_9a1d9f4"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'custom_owner') AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL))","group":"list_count_22"},
{"rows":[[3,"uuid-3","mixed","Mixed","avatar-3"]],"sql":"SELECT u.id AS user_id, u.uuid, u.username, u.name AS nickname, u.avatar FROM users AS u WHERE (u.deleted_at IS NULL) AND (EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN roles AS ar ON ar.role_code = ur.role_code WHERE (ar.is_admin = TRUE) AND (ur.user_id = u.id) AND (ur.deleted_at IS NULL) AND (ur.role_code = 'custom_owner') AND (EXISTS (SELECT 1 FROM \"admin_role_permissions\" AS \"arp\" WHERE (arp.role_code = ar.role_code) AND (arp.permission_code = '*'))) AND \"ur\".\"deleted_at\" IS NULL)) ORDER BY u.id DESC LIMIT 10","group":"list_count_22","columns_ref":"userRolesFields_a6a536a"},
{"sql_ref":"selectUserRoles_fb8eef1","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"test","Test Owner","Custom global role"]]}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/name_without_global_grant": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[2]],"group":"list_count_23","sql_ref":"selectUserRoles_a5c11f3"},
{"group":"list_count_23","sql_ref":"selectUserRoles_125c1b9","columns_ref":"userRolesFields_a6a536a","rows":[[5,"uuid-5","name-only","Name Only",""],[3,"uuid-3","mixed","Mixed","avatar-3"]]},
{"sql_ref":"selectUserRoles_b02609a","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[5,"super_admin","Name Only","No global grant"]]}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[2]],"group":"list_count_23","sql_ref":"selectUserRoles_a5c11f3"},
{"group":"list_count_23","sql_ref":"selectUserRoles_125c1b9","columns_ref":"userRolesFields_a6a536a","rows":[[5,"uuid-5","name-only","Name Only",""],[3,"uuid-3","mixed","Mixed","avatar-3"]]},
{"sql_ref":"selectUserRoles_b02609a","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[5,"super_admin","Name Only","No global grant"]]}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_f72a701"}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/module_role": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"group":"list_count_26","sql_ref":"selectUserRoles_6d3a0b1","columns_ref":"userRolesFields_a6a536a","rows":[[6,"uuid-6","module","Module",""],[3,"uuid-3","mixed","Mixed","avatar-3"]]},
{"columns":["count"],"rows":[[2]],"group":"list_count_26","sql_ref":"selectUserRoles_723fec2"},
{"sql_ref":"selectUserRoles_3ba9192","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[6,"module_admin","Module Admin","Account grants only"]]}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[2]],"group":"list_count_26","sql_ref":"selectUserRoles_723fec2"},
{"group":"list_count_26","sql_ref":"selectUserRoles_6d3a0b1","columns_ref":"userRolesFields_a6a536a","rows":[[6,"uuid-6","module","Module",""],[3,"uuid-3","mixed","Mixed","avatar-3"]]},
{"sql_ref":"selectUserRoles_3ba9192","columns_ref":"userRolesFields_1727720","rows":[[3,"custom_owner","Custom Owner","Another global role"],[3,"module_admin","Module Admin","Account grants only"],[3,"super_admin","Name Only","No global grant"],[3,"test","Test Owner","Custom global role"],[6,"module_admin","Module Admin","Account grants only"]]}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_77e2125"}
]`,
		},
		"TestAdminComponentEditionGlobalUsers/ordinary_role": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.17881+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",{"time":"2026-11-13T16:49:04.17881Z"},false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-18646},{"clock_offset_us":-18646}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[0]],"group":"list_count_29","sql_ref":"selectUserRoles_d3cc067"},
{"rows":[],"group":"list_count_29","sql_ref":"selectUserRoles_75406ea","columns_ref":"userRolesFields_a6a536a"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.170094+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",{"time":"2026-11-13T16:51:06.170094Z"},false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-24648},{"clock_offset_us":-24648}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["count"],"rows":[[0]],"group":"list_count_29","sql_ref":"selectUserRoles_d3cc067"},
{"rows":[],"group":"list_count_29","sql_ref":"selectUserRoles_75406ea","columns_ref":"userRolesFields_a6a536a"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.865044+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",{"time":"2026-11-13T16:47:36.865044Z"},false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}],[null,"active",null,"none",null,false,null,{"clock_offset_us":-13039},{"clock_offset_us":-13039}]]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_8794f7e"}
]`,
		},
		"TestAdminComponentEditionLastAdminProtection/another_user_with_account_wildcard": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.271148+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.271148Z"},false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15716},{"clock_offset_us":-15716}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_1f835a8"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.28733+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.28733Z"},false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-15455},{"clock_offset_us":-15455}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_1f835a8"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.929555+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.929555Z"},false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9065},{"clock_offset_us":-9065}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_1f835a8"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_e796761"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_34e0719"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"}
]`,
		},
		"TestAdminComponentEditionNonGlobalRoleMutations/super_admin": {
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.380008+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.380008Z"},false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10356},{"clock_offset_us":-10356}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000003",true]],"sql_ref":"selectedRole_super_admin"},
{"columns":["id","created_at","deleted_at"],"rows":[[613,{"clock_offset_us":-10356},null]],"sql_ref":"insertUserRoles_0a7b053"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_54e8eb9"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_6690893_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_dfb58a1_active"},
{"affected":1,"sql_ref":"updateUserRoles_b93cff5"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.343306+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.343306Z"},false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-12793},{"clock_offset_us":-12793}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000003",true]],"sql_ref":"selectedRole_super_admin"},
{"columns":["id","created_at","deleted_at"],"rows":[[373,{"clock_offset_us":-12793},null]],"sql_ref":"insertUserRoles_0a7b053"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_54e8eb9"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_6690893_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_dfb58a1_active"},
{"affected":1,"sql_ref":"updateUserRoles_b93cff5"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.994294+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.994294Z"},false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-9948},{"clock_offset_us":-9948}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000003",false]],"sql_ref":"selectedRole_super_admin_global"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_f72a701"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"users\" AS \"user\" WHERE (id = 5) AND \"user\".\"deleted_at\" IS NULL)"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRoles_f72a701"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT COUNT(*) FROM user_roles WHERE user_id = 5 AND role_code = 'super_admin' AND deleted_at IS NULL"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_77d4524"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_8229b8f"}
]`,
		},
		"TestAdminComponentEditionGlobalRoleMutations/test": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.197682+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.197682Z"},false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17017},{"clock_offset_us":-17017}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test"},
{"columns":["id","created_at","deleted_at"],"rows":[[254,{"clock_offset_us":-17017},null]],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_2a1f154"},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-17017},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[
  ["test","*",{"clock_offset_us":-17017}],
  ["test","account/user",{"clock_offset_us":-17017}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_146fae3_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_63aab4b_active"},
{"affected":1,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_146fae3_active"},
{"affected":0,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_5e9d24c"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.199968+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.199968Z"},false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-17424},{"clock_offset_us":-17424}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test"},
{"columns":["id","created_at","deleted_at"],"rows":[[493,{"clock_offset_us":-17424},null]],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_2a1f154"},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-17424},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[
  ["test","*",{"clock_offset_us":-17424}],
  ["test","account/user",{"clock_offset_us":-17424}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_146fae3_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_63aab4b_active"},
{"affected":1,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_146fae3_active"},
{"affected":0,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_5e9d24c"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.882803+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.882803Z"},false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-13969},{"clock_offset_us":-13969}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test_global"},
{"columns":["id","created_at","deleted_at"],"rows":[[55,{"clock_offset_us":-13969},null]],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_86b71a3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["uuid","eligible"],"rows":[["00000000-0000-4000-8000-000000000001",true]],"sql_ref":"selectedRole_test_global"},
{"columns":["id","created_at","deleted_at"],"rows":[],"sql_ref":"insertUserRoles_70d8ebf"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["operator_user_id"],"rows":[[1]],"sql_ref":"selectStatement_2a1f154"},
{"rows":[["test","Test Owner","Custom global role",true,false,true,{"clock_offset_us":-13969},0,"00000000-0000-4000-8000-000000000001"]],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["role_code","permission_code","created_at"],"sql_ref":"selectAdminRolePermissions_ec8ae65","rows":[
  ["test","*",{"clock_offset_us":-13969}],
  ["test","account/user",{"clock_offset_us":-13969}]
]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_fab7c42"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT 1 FROM \"user_roles\" AS \"ur\" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('*')) AND (NOT (ur.user_id = 2 AND ur.role_code = 'test')) AND \"ur\".\"deleted_at\" IS NULL)"},
{"affected":1,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_e13ceab"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_fab7c42"},
{"affected":0,"sql_ref":"updateUserRoles_205da82"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAdminRolePermissions_6f367f2"},
{"rows":[],"sql_ref":"selectRoles_935ffa8","columns_ref":"rolesFields_0175203"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_4ab793b"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_5e9d24c"}
]`,
		},
		"TestAdminComponentEditionLastAdminProtection/another_user_with_global_grant": {
			"ee": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:04.300666+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",{"time":"2026-11-13T16:49:04.300666Z"},false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-14180},{"clock_offset_us":-14180}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_9b96afc"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"saas": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:51:06.319868+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",{"time":"2026-11-13T16:51:06.319868Z"},false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-19504},{"clock_offset_us":-19504}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_9b96afc"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_cc94037_active"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_1200a60"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_7bd1350_active"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_823d450"}
]`,
			"default": `[
{"bindings":[{"kind":"timestamp","value":"2026-11-13 16:47:36.954091+00:00"}],"sql_ref":"insertUsers_4354a27","columns_ref":"usersFields_b9b196b","rows":[
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",{"time":"2026-11-13T16:47:36.954091Z"},false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}],
  [null,"active",null,"none",null,false,null,{"clock_offset_us":-10524},{"clock_offset_us":-10524}]
]},
{"affected":1,"sql":"DELETE FROM admin_role_permissions"},
{"affected":1,"sql":"DELETE FROM roles"},
{"affected":5,"sql_ref":"insertStatement_019c839"},
{"affected":7,"sql_ref":"insertStatement_a658b1e"},
{"affected":13,"sql_ref":"insertStatement_4dc99c6"},
{"affected":13,"sql":"DELETE FROM user_roles"},
{"affected":2,"sql_ref":"insertStatement_9b96afc"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_e796761"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUserRoles_34e0719"},
{"affected":1,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"unixnano","value":"4851299569252518222"}],"sql_ref":"selectStatement_8a5b621"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectUsers_6dbe1c3"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectUsers_44844a8"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRoles_efe2f3b"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserRoles_e796761"},
{"affected":0,"sql_ref":"updateUserRoles_4196b95"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_463b8b4"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAdminRolePermissions_6f367f2"}
]`,
		},
	},
})

// TestIndirectComponentFixtureSubtestsRerunIndependently checks every scenario twice with all of its siblings excluded.
func TestIndirectComponentFixtureSubtestsRerunIndependently(t *testing.T) {
	testutil.CheckSQLFixtureSubtestReruns(t, []string{
		"TestAdminComponentEditionGlobalCatalog/name-only",
		"TestAdminComponentEditionGlobalCatalog/module",
		"TestAdminComponentEditionGlobalCatalog/revoked",
		"TestAdminComponentEditionGlobalCatalog/deleted",
		"TestAdminComponentEditionGlobalCatalog/ordinary",
		"TestAdminComponentEditionGlobalUsers/first_page",
		"TestAdminComponentEditionGlobalUsers/second_page",
		"TestAdminComponentEditionGlobalUsers/complete_page",
		"TestAdminComponentEditionGlobalUsers/past_last_page",
		"TestAdminComponentEditionGlobalUsers/custom_global_role",
		"TestAdminComponentEditionGlobalUsers/another_global_role",
		"TestAdminComponentEditionGlobalUsers/name_without_global_grant",
		"TestAdminComponentEditionGlobalUsers/module_role",
		"TestAdminComponentEditionGlobalUsers/ordinary_role",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/frontend_payload_with_queue_mode_persists_to_DB",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/rate_mode_policy_with_queue_fields_zero_is_accepted",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/enabled_policy_with_all_limits_unset_is_rejected_(mode_must_be_explicit)",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/half-configured_queue_is_rejected",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/queue_mode_with_rate_limits_is_rejected",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/negative_limits_are_rejected",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/capacity_policy_omitted_keeps_stored_policy",
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/HTTP_update_semantics:_null_keeps,_toggle_preserves_limits",
	})
}

// TestAdminSaveDefinitionEdition checks edition restrictions on all role definition writes.
func TestAdminSaveDefinitionEdition(t *testing.T) {
	ctx := context.Background()
	store := mockdb.NewMockAdminRoleStore(t)
	admin := &adminComponentImpl{adminRoles: store}
	role := types.AdminRoleDefinition{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "Ops", DisplayName: "Operator"}}
	for _, grant := range []types.AdminPermission{types.AdminAccountAdminRead, types.AdminPermissionAll} {
		role.Permissions = []types.AdminPermission{grant}
		for _, create := range []bool{true, false} {
			if config.SupportsMultipleAdminRoles() {
				store.EXPECT().SaveDefinition(ctx, "actor", role, create).Return(nil).Once()
				require.NoError(t, admin.SaveDefinition(ctx, "actor", role, create))
			} else {
				require.ErrorIs(t, admin.SaveDefinition(ctx, "actor", role, create), errorx.ErrForbidden)
			}
		}
	}
	if config.SupportsMultipleAdminRoles() {
		store.EXPECT().DeleteDefinition(ctx, "actor", "Ops").Return(nil).Once()
		require.NoError(t, admin.DeleteDefinition(ctx, "actor", "Ops"))
	} else {
		require.ErrorIs(t, admin.DeleteDefinition(ctx, "actor", "Ops"), errorx.ErrForbidden)
	}
}

// TestAdminRoleDefinitionMutations rejects incomplete grants on both writes and requires an identified deletion operator.
func TestAdminRoleDefinitionMutations(t *testing.T) {
	ctx := context.Background()
	store := mockdb.NewMockAdminRoleStore(t)
	admin := &adminComponentImpl{adminRoles: store}
	role := types.AdminRoleDefinition{AdminRoleSummary: types.AdminRoleSummary{RoleCode: "Ops", DisplayName: "Operator"}, Permissions: []types.AdminPermission{types.AdminAccountUserBan}}
	require.ErrorIs(t, admin.DeleteDefinition(ctx, "", "Ops"), errorx.ErrUnauthorized)
	for _, create := range []bool{true, false} {
		require.ErrorIs(t, admin.SaveDefinition(ctx, "", role, create), errorx.ErrUnauthorized)
		if config.SupportsMultipleAdminRoles() {
			require.ErrorIs(t, admin.SaveDefinition(ctx, "actor", role, create), errorx.ErrReqParamInvalid)
		}
	}
	if config.SupportsMultipleAdminRoles() {
		store.EXPECT().DeleteDefinition(ctx, "actor", "Ops").Return(errorx.ErrAdminRoleInUse).Once()
		require.ErrorIs(t, admin.DeleteDefinition(ctx, "actor", "Ops"), errorx.ErrAdminRoleInUse)
	}
}

// TestAdminUpdateUserRolesEdition applies the server's edition policy to the entire edit.
func TestAdminUpdateUserRolesEdition(t *testing.T) {
	ctx := context.Background()
	store := mockdb.NewMockUserRoleStore(t)
	changes := types.AdminUserRoleChanges{UserID: 42, CurrentUser: "actor", Revoke: []string{"A"}}
	want := changes
	want.GlobalOnly = !config.SupportsMultipleAdminRoles()
	store.EXPECT().UpdateAdminRoles(ctx, want).Return(errorx.ErrLastAccountAdmin).Once()
	require.ErrorIs(t, (&adminComponentImpl{userRoles: store}).UpdateUserRoles(ctx, changes), errorx.ErrLastAccountAdmin)
}
