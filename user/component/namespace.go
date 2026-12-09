package component

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

type namespaceComponentImpl struct {
	ns database.NamespaceStore
	os database.OrgStore
	us database.UserStore
	ms database.MemberStore
}

type NamespaceComponent interface {
	GetInfo(ctx context.Context, path string) (*types.Namespace, error)
	GetInfoByUUID(ctx context.Context, uuid string) (*types.Namespace, error)
	GetInfoByUUIDs(ctx context.Context, uuids []string) ([]*types.Namespace, error)
	ResolveNotificationRecipients(ctx context.Context, namespaceUUID, operatorUUID string) ([]string, error)
}

func NewNamespaceComponent(config *config.Config) (NamespaceComponent, error) {
	return &namespaceComponentImpl{
		ns: database.NewNamespaceStore(),
		os: database.NewOrgStore(config.IsHierarchicalOrganization(), nil),
		us: database.NewUserStore(),
		ms: database.NewMemberStore(),
	}, nil
}

func (c *namespaceComponentImpl) GetInfo(ctx context.Context, path string) (*types.Namespace, error) {
	dbns, err := c.ns.FindByPath(ctx, path)
	if err != nil {
		return nil, err
	}
	return c.buildNamespace(ctx, &dbns)
}

func (c *namespaceComponentImpl) GetInfoByUUID(ctx context.Context, uuid string) (*types.Namespace, error) {
	dbns, err := c.ns.FindByUUID(ctx, uuid)
	if err != nil {
		return nil, err
	}
	return c.buildNamespace(ctx, &dbns)
}

func (c *namespaceComponentImpl) GetInfoByUUIDs(ctx context.Context, uuids []string) ([]*types.Namespace, error) {
	namespaces := make([]*types.Namespace, 0, len(uuids))
	dbNamespaces, err := c.ns.FindByUUIDs(ctx, uuids)
	if err != nil {
		return namespaces, fmt.Errorf("failed to find namespaces by uuids, error: %w", err)
	}
	for i := range dbNamespaces {
		namespace, err := c.buildNamespace(ctx, &dbNamespaces[i])
		if err != nil {
			return namespaces, fmt.Errorf("failed to build namespace, uuid: %s, error: %w", dbNamespaces[i].UUID, err)
		}
		namespaces = append(namespaces, namespace)
	}
	return namespaces, nil
}

func (c *namespaceComponentImpl) buildNamespace(ctx context.Context, dbns *database.Namespace) (*types.Namespace, error) {
	ns := &types.Namespace{
		Path:   dbns.Path,
		Type:   string(dbns.NamespaceType),
		NSType: string(dbns.NamespaceType),
		UUID:   dbns.UUID,
	}
	ns.User.ID = dbns.User.ID
	ns.User.Username = dbns.User.Username

	switch dbns.NamespaceType {
	case database.UserNamespace:
		ns.Avatar = dbns.User.Avatar
	case database.OrgNamespace:
		org, err := c.os.FindByPath(ctx, dbns.Path)
		if err != nil {
			return nil, fmt.Errorf("fail to get org info, path: %s, error: %w", dbns.Path, err)
		}
		ns.Type = string(org.OrgType)
		ns.Avatar = org.Logo
	default:
		return nil, fmt.Errorf("invalid namespace type: %s", dbns.NamespaceType)
	}
	return ns, nil
}

// ResolveNotificationRecipients maps a personal or organization namespace UUID
// to concrete active, non-frozen user UUIDs via namespace_id relations.
// When operatorUUID is supplied for an organization namespace, it is returned
// only if that operator is still an active, non-frozen member; otherwise the
// organization's active direct administrators are returned.
func (c *namespaceComponentImpl) ResolveNotificationRecipients(ctx context.Context, namespaceUUID, operatorUUID string) ([]string, error) {
	namespaceUUID = strings.TrimSpace(namespaceUUID)
	if namespaceUUID == "" {
		return []string{}, nil
	}
	if c.ns == nil {
		return nil, fmt.Errorf("namespace store is required")
	}
	dbns, err := c.ns.FindByUUID(ctx, namespaceUUID)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("failed to find namespace by uuid %s: %w", namespaceUUID, err)
	}

	switch dbns.NamespaceType {
	case database.UserNamespace:
		if c.us == nil {
			return nil, fmt.Errorf("user store is required")
		}
		user, err := c.us.FindByNamespaceID(ctx, dbns.ID)
		if err != nil {
			if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
				return []string{}, nil
			}
			return nil, fmt.Errorf("failed to find user for namespace %d: %w", dbns.ID, err)
		}
		if user == nil || !user.DeletedAt.IsZero() || user.LoginFrozen || user.AccountStatus == types.AccountStatusBanned || strings.TrimSpace(user.UUID) == "" {
			return []string{}, nil
		}
		return []string{strings.TrimSpace(user.UUID)}, nil
	case database.OrgNamespace:
		if c.os == nil || c.ms == nil {
			return nil, fmt.Errorf("organization and member stores are required")
		}
		org, err := c.os.FindByNamespaceID(ctx, dbns.ID)
		if err != nil {
			if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
				return []string{}, nil
			}
			return nil, fmt.Errorf("failed to find org for namespace %d: %w", dbns.ID, err)
		}
		if org == nil {
			return []string{}, nil
		}
		if opUUID := strings.TrimSpace(operatorUUID); opUUID != "" {
			active, err := c.ms.IsActiveMemberByUserUUID(ctx, org.ID, opUUID)
			if err != nil {
				return nil, fmt.Errorf("failed to verify operator membership for org %d: %w", org.ID, err)
			}
			if active {
				return []string{opUUID}, nil
			}
		}
		uuids, err := c.ms.AdminUserUUIDsByOrganizationID(ctx, org.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to find admin recipients for org %d: %w", org.ID, err)
		}
		return common.DedupeNonEmptyStrings(uuids), nil
	default:
		return nil, fmt.Errorf("invalid namespace type: %s", dbns.NamespaceType)
	}
}
