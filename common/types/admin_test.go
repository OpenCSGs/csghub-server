package types

import "testing"

// TestAdminRoleDefinitionValidation checks supported grant codes and immutable role identifiers.
func TestAdminRoleDefinitionValidation(t *testing.T) {
	for _, tc := range []struct {
		code   string
		grants []AdminPermission
		valid  bool
	}{
		{"Ops-read_1", []AdminPermission{AdminAccountAdminRead, AdminAccountAdminSetUser}, true},
		{"reader", []AdminPermission{"account/*"}, true},
		{"tagger", []AdminPermission{AdminAccountUserSetTags}, false},
		{"tagger", []AdminPermission{AdminAccountUserSetTags, AdminAccountUserRead}, true},
		{"ban", []AdminPermission{AdminAccountUserBan}, false},
		{"ban", []AdminPermission{AdminPermissionAll, AdminAccountUserBan}, false},
		{"delete", []AdminPermission{AdminAccountAdminRead, AdminAccountUserDelete}, false},
		{"operator", []AdminPermission{AdminAccountAdminSetUser}, false},
		{"operator", []AdminPermission{AdminAccountAdminSetRole, AdminAccountUserRead}, false},
		{"operator", []AdminPermission{AdminAccountAdminSetRole, AdminAccountAdminRead}, true},
		{"commercial_reader", []AdminPermission{AdminAPIGatewayCommercialAPIRead}, true},
		{"commercial_logs", []AdminPermission{AdminAPIGatewayCommercialLogs}, true},
		{"risk", []AdminPermission{AdminAccountUserRiskControl}, true},
		{"pricing", []AdminPermission{AdminAccountingResourcePrice}, true},
		{"legacy_pricing", []AdminPermission{"asset/resource_price"}, false},
		{"1reader", []AdminPermission{}, false},
		{"personal_user", []AdminPermission{AdminPermissionAll}, false},
		{"users", []AdminPermission{AdminAccountUserRead, AdminAccountUserBan, AdminAccountUserDelete}, true},
		{"reader", []AdminPermission{"account/user:update"}, false},
		{"reader", []AdminPermission{AdminPermissionAny}, false},
	} {
		role := AdminRoleDefinition{AdminRoleSummary: AdminRoleSummary{RoleCode: tc.code, DisplayName: "Role"}, Permissions: tc.grants}
		if got := role.Validate() == nil; got != tc.valid {
			t.Errorf("Validate(%+v) valid = %v, want %v", role, got, tc.valid)
		}
	}
}
