package database

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/common/errorx"
	commontypes "opencsg.com/csghub-server/common/types"
)

// AgentDisplayNameStore resolves an Agent instance's display name for the
// short-lived Agent Substrate token claims. It is a narrow read-only lookup so
// the credential provider does not depend on the full AgentInstanceStore.
type AgentDisplayNameStore interface {
	FindLiveDisplayNameByContentID(ctx context.Context, contentID, userUUID string) (string, error)
}

type agentDisplayNameStoreImpl struct {
	db *DB
}

// NewAgentDisplayNameStore creates a display-name lookup over the default DB.
func NewAgentDisplayNameStore() AgentDisplayNameStore {
	return &agentDisplayNameStoreImpl{db: defaultDB}
}

// NewAgentDisplayNameStoreWithDB creates a display-name lookup over db.
func NewAgentDisplayNameStoreWithDB(db *DB) AgentDisplayNameStore {
	return &agentDisplayNameStoreImpl{db: db}
}

// FindLiveDisplayNameByContentID returns the live instance name matching the
// actor content ID and owner. It returns an error when no live instance exists.
func (s *agentDisplayNameStoreImpl) FindLiveDisplayNameByContentID(ctx context.Context, contentID, userUUID string) (string, error) {
	if s == nil || s.db == nil {
		return "", fmt.Errorf("agent display name store is unavailable")
	}
	if contentID == "" || userUUID == "" {
		return "", fmt.Errorf("agent display name lookup requires content id and user uuid")
	}
	var row struct {
		Name string `bun:"name"`
	}
	err := s.db.Core.NewSelect().
		TableExpr("agent_instances").
		ColumnExpr("COALESCE(name, '') AS name").
		Where("content_id = ?", contentID).
		Where("user_uuid = ?", userUUID).
		Where("kind = ?", AgentInstanceKindRuntime).
		Where("deleted_at IS NULL").
		Where("deletion_started_at IS NULL").
		Where("publication_state <> ?", commontypes.AgentPublicationStateDeleting).
		Where("name IS NOT NULL").
		Where("BTRIM(name) <> ''").
		OrderExpr("id DESC").
		Limit(1).
		Scan(ctx, &row)
	if err != nil {
		return "", errorx.HandleDBError(err, map[string]any{
			"content_id": contentID,
			"user_uuid":  userUUID,
		})
	}
	return row.Name, nil
}
