package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// SaveDefinition serializes role edits with assignments and preserves existing holders on update.
func (s *adminRoleStoreImpl) SaveDefinition(ctx context.Context, operator string, role types.AdminRoleDefinition, create bool) error {
	return s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAdminRoleRevocation(ctx, tx); err != nil {
			return err
		}
		if create {
			if err := insertCustomAdminRole(ctx, tx, operator, role); err != nil {
				return err
			}
		} else {
			if err := updateCustomAdminRole(ctx, tx, role); err != nil {
				return err
			}
		}
		return replaceAdminRoleGrants(ctx, tx, role.RoleCode, role.Permissions)
	})
}

// replaceAdminRoleGrants updates grants under the revocation lock and protects the last manager.
func replaceAdminRoleGrants(ctx context.Context, tx bun.Tx, roleCode string, permissions []types.AdminPermission) error {
	hadManager, err := availableAccountManagerAssignments(tx, false).ColumnExpr("1").Where("ur.role_code = ?", roleCode).Exists(ctx)
	if err != nil {
		return err
	}
	if _, err = tx.NewDelete().Model((*AdminRolePermission)(nil)).Where("role_code = ?", roleCode).Exec(ctx); err != nil {
		return err
	}
	grants := make([]AdminRolePermission, 0, len(permissions)+1)
	needLegacyResourcePrice := false
	for _, code := range permissions {
		grants = append(grants, AdminRolePermission{RoleCode: roleCode, PermissionCode: code})
		if code == types.AdminAccountingResourcePrice || code == types.AdminPermission("accounting/*") {
			needLegacyResourcePrice = true
		}
	}
	if needLegacyResourcePrice && !slices.Contains(permissions, legacyAdminAssetResourcePrice) {
		// Dual-write legacy asset/resource_price during rolling upgrades so
		// older replicas keep authorizing custom roles saved on new replicas.
		grants = append(grants, AdminRolePermission{RoleCode: roleCode, PermissionCode: legacyAdminAssetResourcePrice})
	}
	if len(grants) > 0 {
		if _, err = tx.NewInsert().Model(&grants).Exec(ctx); err != nil {
			return err
		}
	}
	if hadManager {
		remains, err := availableAccountManagerAssignments(tx, false).ColumnExpr("1").Exists(ctx)
		if err != nil {
			return err
		}
		if !remains {
			return errorx.ErrLastAccountAdmin
		}
	}
	return nil
}

// DeleteDefinition removes a deletable role only after its last assignment has been revoked.
func (s *adminRoleStoreImpl) DeleteDefinition(ctx context.Context, operator, roleCode string) error {
	return s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAdminRoleRevocation(ctx, tx); err != nil {
			return err
		}
		var canDelete bool
		role := tx.NewSelect().Model((*Role)(nil)).Column("can_delete").Where("ar.role_code = ? AND ar.is_admin", roleCode)
		if !config.SupportsMultipleAdminRoles() {
			role.Where("EXISTS (?)", globalAdminRoleGrantQuery(tx))
		}
		if err := role.Scan(ctx, &canDelete); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorx.ErrNotFound
			}
			return err
		}
		if !canDelete {
			return errorx.ErrForbidden
		}
		if _, err := roleDefinitionOperatorID(ctx, tx, operator); err != nil {
			return err
		}
		// The assignment lock also guards new grants. UserRole excludes soft-deleted assignments.
		assigned, err := tx.NewSelect().Model((*UserRole)(nil)).Where("role_code = ?", roleCode).Exists(ctx)
		if err != nil {
			return err
		}
		if assigned {
			return errorx.ErrAdminRoleInUse
		}
		if _, err := tx.NewDelete().Model((*AdminRolePermission)(nil)).Where("role_code = ?", roleCode).Exec(ctx); err != nil {
			return err
		}
		result, err := tx.NewDelete().Model((*Role)(nil)).Where("role_code = ? AND is_admin AND can_delete", roleCode).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return errorx.ErrForbidden
		}
		return err
	})
}

// roleDefinitionOperatorID identifies the current operator for role definition changes.
func roleDefinitionOperatorID(ctx context.Context, tx bun.Tx, operator string) (int64, error) {
	var id int64
	err := tx.NewSelect().Model((*User)(nil)).Column("id").Where("username = ?", operator).Scan(ctx, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errorx.ErrUnauthorized
	}
	return id, err
}

// insertCustomAdminRole rejects existing role codes and active assignments that would inherit the new grants.
func insertCustomAdminRole(ctx context.Context, tx bun.Tx, operator string, role types.AdminRoleDefinition) error {
	used, err := tx.NewSelect().Model((*UserRole)(nil)).Where("role_code = ?", role.RoleCode).Exists(ctx)
	if err != nil {
		return err
	}
	if used {
		return errorx.ErrAlreadyExists
	}
	creator, err := roleDefinitionOperatorID(ctx, tx, operator)
	if err != nil {
		return err
	}
	record := &Role{RoleCode: role.RoleCode, DisplayName: role.DisplayName, Description: role.Description, IsAdmin: true, CanDelete: true, UserID: creator}
	result, err := tx.NewInsert().Model(record).On("CONFLICT (role_code) DO NOTHING").Returning("").Exec(ctx)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return errorx.ErrAlreadyExists
	}
	return err
}

// updateCustomAdminRole protects built-in and ordinary roles from the administrator editor.
func updateCustomAdminRole(ctx context.Context, tx bun.Tx, role types.AdminRoleDefinition) error {
	var current Role
	err := tx.NewSelect().Model(&current).Where("role_code = ? AND is_admin", role.RoleCode).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return errorx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if current.IsBuiltin {
		return errorx.ErrForbidden
	}
	_, err = tx.NewUpdate().Model(&current).Set("display_name = ?", role.DisplayName).Set("description = ?", role.Description).WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("update administrator role %q: %w", role.RoleCode, err)
	}
	return nil
}
