package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
)

// AgentIdentity represents the identity of an external (Ed25519) Agent.
type AgentIdentity struct {
	bun.BaseModel `bun:"table:agent_identities,alias:ai"`
	ID            int64      `bun:",pk,autoincrement" json:"id"`
	AgentID       string     `bun:"agent_id,notnull" json:"agent_id"`
	OwnerUserUUID string     `bun:"owner_user_uuid,notnull" json:"owner_user_uuid"`
	AgentName     string     `bun:"agent_name,notnull" json:"agent_name"`
	AgentType     string     `bun:"agent_type,notnull,default:''" json:"agent_type"`
	IdentityType  string     `bun:"identity_type,notnull,default:'external'" json:"identity_type"`
	Description   string     `bun:"description,notnull,default:''" json:"description"`
	Status        string     `bun:"status,notnull,default:'active'" json:"status"`
	Tags          []string   `bun:"tags,type:jsonb,notnull,default:'[]'" json:"tags"`
	DeletedAt     *time.Time `bun:"deleted_at,nullzero" json:"deleted_at,omitempty"`
	times
}

// AgentIdentityStore reads external agent identities.
type AgentIdentityStore interface {
	GetByAgentID(ctx context.Context, agentID string) (*AgentIdentity, error)
	ListActiveByOwnerAndType(ctx context.Context, ownerUserUUID, identityType string) ([]AgentIdentity, error)
}

type agentIdentityStoreImpl struct {
	db *DB
}

func NewAgentIdentityStore() AgentIdentityStore {
	return &agentIdentityStoreImpl{db: defaultDB}
}

func NewAgentIdentityStoreWithDB(db *DB) AgentIdentityStore {
	return &agentIdentityStoreImpl{db: db}
}

func prepareNewAgentIdentity(identity *AgentIdentity) error {
	if identity == nil {
		return fmt.Errorf("%w: identity is required", ErrAgentAuthInvalidInput)
	}
	identity.IdentityType = strings.TrimSpace(identity.IdentityType)
	if identity.IdentityType == "" {
		identity.IdentityType = AgentIdentityTypeExternal
	}
	if identity.IdentityType != AgentIdentityTypeExternal {
		return fmt.Errorf("%w: invalid identity_type %q", ErrAgentAuthInvalidInput, identity.IdentityType)
	}
	if strings.TrimSpace(identity.AgentID) == "" {
		identity.AgentID = newExternalAgentID()
	}
	identity.OwnerUserUUID = strings.TrimSpace(identity.OwnerUserUUID)
	identity.AgentName = strings.TrimSpace(identity.AgentName)
	if identity.OwnerUserUUID == "" || identity.AgentName == "" {
		return fmt.Errorf("%w: owner_user_uuid and agent_name are required", ErrAgentAuthInvalidInput)
	}
	if len(identity.AgentName) > maxAgentAuthNameLen || containsControlChar(identity.AgentName) {
		return fmt.Errorf("%w: invalid agent_name", ErrAgentAuthInvalidInput)
	}
	agentType, err := ValidateExternalAgentType(identity.AgentType)
	if err != nil {
		return err
	}
	identity.AgentType = agentType
	desc, err := ValidateExternalAgentDescription(identity.Description)
	if err != nil {
		return err
	}
	identity.Description = desc

	if identity.Status == "" {
		identity.Status = AgentIdentityStatusActive
	}
	if identity.Status != AgentIdentityStatusActive && identity.Status != AgentIdentityStatusDisabled {
		return fmt.Errorf("%w: invalid initial agent identity status %q", ErrAgentAuthInvalidInput, identity.Status)
	}
	if identity.Tags == nil {
		identity.Tags = []string{}
	}
	return nil
}

func (s *agentIdentityStoreImpl) GetByAgentID(ctx context.Context, agentID string) (*AgentIdentity, error) {
	var identity AgentIdentity
	err := s.db.Operator.Core.NewSelect().
		Model(&identity).
		Where("ai.agent_id = ? AND ai.deleted_at IS NULL", agentID).
		Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrDatabaseNoRows
		}
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "get_agent_identity", "agent_id": agentID})
	}
	return &identity, nil
}

func (s *agentIdentityStoreImpl) ListActiveByOwnerAndType(ctx context.Context, ownerUserUUID, identityType string) ([]AgentIdentity, error) {
	identityType = strings.TrimSpace(identityType)
	if identityType != AgentIdentityTypeExternal {
		return nil, fmt.Errorf("%w: invalid identity_type %q", ErrAgentAuthInvalidInput, identityType)
	}
	identities := make([]AgentIdentity, 0)
	err := s.db.Operator.Core.NewSelect().
		Model(&identities).
		Where("ai.owner_user_uuid = ? AND ai.identity_type = ? AND ai.deleted_at IS NULL", ownerUserUUID, identityType).
		OrderExpr("ai.created_at DESC, ai.id DESC").
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_agent_identities"})
	}
	return identities, nil
}
