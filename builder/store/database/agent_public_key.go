package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
)

// AgentPublicKey stores one Ed25519 public key bound to an external AgentIdentity.
type AgentPublicKey struct {
	bun.BaseModel `bun:"table:agent_public_keys,alias:apk"`
	ID            int64             `bun:",pk,autoincrement" json:"id"`
	AgentID       string            `bun:"agent_id,notnull" json:"agent_id"`
	OwnerUserUUID string            `bun:"owner_user_uuid,notnull" json:"owner_user_uuid"`
	Kid           string            `bun:"kid,notnull" json:"kid"`
	PublicKeyJWK  AgentPublicKeyJWK `bun:"public_key_jwk,type:jsonb,notnull" json:"public_key_jwk"`
	Fingerprint   string            `bun:"fingerprint,notnull" json:"fingerprint"`
	Status        string            `bun:"status,notnull,default:'active'" json:"status"`
	RevokedAt     *time.Time        `bun:"revoked_at,nullzero" json:"revoked_at,omitempty"`
	DeletedAt     *time.Time        `bun:"deleted_at,nullzero" json:"deleted_at,omitempty"`
	times
}

// CreateExternalIdentityParams holds inputs for atomically registering an external AgentIdentity
// together with its initial Ed25519 public key.
type CreateExternalIdentityParams struct {
	Identity             *AgentIdentity
	PublicKey            *AgentPublicKey
	MaxIdentitiesPerUser int
}

// CreateExternalIdentityResult returns the persisted external identity and its initial key.
type CreateExternalIdentityResult struct {
	Identity  *AgentIdentity
	PublicKey *AgentPublicKey
}

// AgentPublicKeyStore manages external AgentIdentity lifecycle and bound Ed25519 public keys.
type AgentPublicKeyStore interface {
	CreateExternalIdentityWithKey(ctx context.Context, params CreateExternalIdentityParams) (*CreateExternalIdentityResult, error)
	UpdateExternalIdentityStatus(ctx context.Context, agentID, ownerUserUUID, status string) error
	AddKey(ctx context.Context, agentID, ownerUserUUID string, key *AgentPublicKey, maxKeysPerAgent int) (*AgentPublicKey, error)
	RevokeKey(ctx context.Context, agentID, ownerUserUUID, kid string) error
	ListByAgentID(ctx context.Context, agentID string) ([]AgentPublicKey, error)
	ListByAgentIDs(ctx context.Context, agentIDs []string) (map[string][]AgentPublicKey, error)
	GetActiveByAgentIDAndKid(ctx context.Context, agentID, kid string) (*AgentPublicKey, error)
	SoftDeleteExternalIdentity(ctx context.Context, agentID, ownerUserUUID string) error
}

const maxRetainedRevokedPublicKeysPerAgent = 10

type agentPublicKeyStoreImpl struct {
	db *DB
}

func NewAgentPublicKeyStore() AgentPublicKeyStore {
	return &agentPublicKeyStoreImpl{db: defaultDB}
}

func NewAgentPublicKeyStoreWithDB(db *DB) AgentPublicKeyStore {
	return &agentPublicKeyStoreImpl{db: db}
}

func newExternalAgentID() string {
	return "agt_" + strings.ReplaceAll(uuid.NewString(), "-", "")
}

func (s *agentPublicKeyStoreImpl) CreateExternalIdentityWithKey(ctx context.Context, params CreateExternalIdentityParams) (*CreateExternalIdentityResult, error) {
	if params.Identity == nil || params.PublicKey == nil {
		return nil, fmt.Errorf("%w: identity and public_key are required", ErrAgentAuthInvalidInput)
	}
	identity := *params.Identity
	identity.IdentityType = AgentIdentityTypeExternal
	if strings.TrimSpace(identity.AgentID) == "" {
		identity.AgentID = newExternalAgentID()
	}
	if err := prepareNewAgentIdentity(&identity); err != nil {
		return nil, err
	}

	key := *params.PublicKey
	key.AgentID = identity.AgentID
	key.OwnerUserUUID = identity.OwnerUserUUID
	if err := prepareNewAgentPublicKey(&key); err != nil {
		return nil, err
	}

	maxPerUser := params.MaxIdentitiesPerUser
	if maxPerUser <= 0 {
		maxPerUser = DefaultMaxExternalAgentIdentitiesPerUser
	}

	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAgentAuthOwnerTx(ctx, tx, identity.OwnerUserUUID); err != nil {
			return err
		}
		count, err := tx.NewSelect().
			Model((*AgentIdentity)(nil)).
			Where("ai.owner_user_uuid = ? AND ai.identity_type = ? AND ai.deleted_at IS NULL", identity.OwnerUserUUID, AgentIdentityTypeExternal).
			Count(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "count_external_agent_identities"})
		}
		if count >= maxPerUser {
			return fmt.Errorf("%w: max %d external agent identities per user", ErrAgentExternalQuotaExceeded, maxPerUser)
		}
		if _, err := tx.NewInsert().Model(&identity).Exec(ctx); err != nil {
			return classifyExternalAgentDBError(err, "create_external_agent_identity")
		}
		if _, err := tx.NewInsert().Model(&key).Exec(ctx); err != nil {
			return classifyExternalAgentDBError(err, "create_external_agent_public_key")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &CreateExternalIdentityResult{
		Identity:  &identity,
		PublicKey: &key,
	}, nil
}

func (s *agentPublicKeyStoreImpl) AddKey(ctx context.Context, agentID, ownerUserUUID string, key *AgentPublicKey, maxKeysPerAgent int) (*AgentPublicKey, error) {
	agentID = strings.TrimSpace(agentID)
	ownerUserUUID = strings.TrimSpace(ownerUserUUID)
	if agentID == "" || ownerUserUUID == "" || key == nil {
		return nil, fmt.Errorf("%w: agent_id, owner_user_uuid and public_key are required", ErrAgentAuthInvalidInput)
	}
	record := *key
	record.AgentID = agentID
	record.OwnerUserUUID = ownerUserUUID
	if err := prepareNewAgentPublicKey(&record); err != nil {
		return nil, err
	}
	if maxKeysPerAgent <= 0 {
		maxKeysPerAgent = DefaultMaxPublicKeysPerAgent
	}

	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAgentAuthOwnerTx(ctx, tx, ownerUserUUID); err != nil {
			return err
		}
		identity, err := loadOwnedExternalIdentityTx(ctx, tx, agentID, ownerUserUUID)
		if err != nil {
			return err
		}
		if identity.Status == AgentIdentityStatusDeleted {
			return ErrAgentIdentityDeleted
		}
		count, err := tx.NewSelect().
			Model((*AgentPublicKey)(nil)).
			Where("apk.agent_id = ? AND apk.deleted_at IS NULL AND apk.status = ?", agentID, AgentPublicKeyStatusActive).
			Count(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "count_agent_public_keys", "agent_id": agentID})
		}
		if count >= maxKeysPerAgent {
			return fmt.Errorf("%w: max %d active public keys per agent", ErrAgentPublicKeyQuotaExceeded, maxKeysPerAgent)
		}
		if _, err := tx.NewInsert().Model(&record).Exec(ctx); err != nil {
			return classifyExternalAgentDBError(err, "add_agent_public_key")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// UpdateExternalIdentityStatus atomically switches an owner's external AgentIdentity between active and disabled.
func (s *agentPublicKeyStoreImpl) UpdateExternalIdentityStatus(ctx context.Context, agentID, ownerUserUUID, status string) error {
	agentID = strings.TrimSpace(agentID)
	ownerUserUUID = strings.TrimSpace(ownerUserUUID)
	status = strings.TrimSpace(status)
	if agentID == "" || ownerUserUUID == "" {
		return fmt.Errorf("%w: agent_id and owner_user_uuid are required", ErrAgentAuthInvalidInput)
	}
	if status != AgentIdentityStatusActive && status != AgentIdentityStatusDisabled {
		return fmt.Errorf("%w: status must be %q or %q, got %q", ErrAgentAuthInvalidInput, AgentIdentityStatusActive, AgentIdentityStatusDisabled, status)
	}

	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAgentAuthOwnerTx(ctx, tx, ownerUserUUID); err != nil {
			return err
		}
		identity, err := loadOwnedExternalIdentityTx(ctx, tx, agentID, ownerUserUUID)
		if err != nil {
			return err
		}
		if identity.Status == AgentIdentityStatusDeleted {
			return ErrAgentIdentityDeleted
		}
		res, err := tx.NewUpdate().
			Model((*AgentIdentity)(nil)).
			Set("status = ?", status).
			Set("updated_at = CURRENT_TIMESTAMP").
			Where("agent_id = ? AND owner_user_uuid = ? AND identity_type = ? AND deleted_at IS NULL AND status <> ?", agentID, ownerUserUUID, AgentIdentityTypeExternal, AgentIdentityStatusDeleted).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "update_external_agent_identity_status", "agent_id": agentID})
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return errorx.ErrDatabaseNoRows
		}
		return nil
	})
}

func (s *agentPublicKeyStoreImpl) RevokeKey(ctx context.Context, agentID, ownerUserUUID, kid string) error {
	agentID = strings.TrimSpace(agentID)
	ownerUserUUID = strings.TrimSpace(ownerUserUUID)
	if agentID == "" || ownerUserUUID == "" {
		return fmt.Errorf("%w: agent_id, owner_user_uuid and kid are required", ErrAgentAuthInvalidInput)
	}
	validKid, err := ValidateAgentPublicKeyKid(kid, "")
	if err != nil {
		return err
	}

	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAgentAuthOwnerTx(ctx, tx, ownerUserUUID); err != nil {
			return err
		}
		if _, err := loadOwnedExternalIdentityTx(ctx, tx, agentID, ownerUserUUID); err != nil {
			return err
		}
		res, err := tx.NewUpdate().
			Model((*AgentPublicKey)(nil)).
			Set("status = ?", AgentPublicKeyStatusRevoked).
			Set("revoked_at = CURRENT_TIMESTAMP").
			Set("updated_at = CURRENT_TIMESTAMP").
			Where("agent_id = ? AND owner_user_uuid = ? AND kid = ? AND deleted_at IS NULL AND status = ?", agentID, ownerUserUUID, validKid, AgentPublicKeyStatusActive).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "revoke_agent_public_key", "agent_id": agentID, "kid": validKid})
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return errorx.ErrDatabaseNoRows
		}
		// Keep visible revoked key history bounded per agent so list queries stay O(1) per agent.
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE agent_public_keys SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT id FROM agent_public_keys WHERE agent_id = ? AND status = ? AND deleted_at IS NULL ORDER BY revoked_at DESC NULLS LAST, id DESC OFFSET ?)`,
			agentID,
			AgentPublicKeyStatusRevoked,
			maxRetainedRevokedPublicKeysPerAgent,
		); err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "prune_revoked_agent_public_keys", "agent_id": agentID})
		}
		return nil
	})
}

func (s *agentPublicKeyStoreImpl) ListByAgentID(ctx context.Context, agentID string) ([]AgentPublicKey, error) {
	keys := make([]AgentPublicKey, 0)
	err := s.db.Operator.Core.NewSelect().
		Model(&keys).
		Where("apk.agent_id = ? AND apk.deleted_at IS NULL", agentID).
		OrderExpr("(apk.status = 'active') DESC, apk.created_at DESC, apk.id DESC").
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_agent_public_keys", "agent_id": agentID})
	}
	return keys, nil
}

func (s *agentPublicKeyStoreImpl) ListByAgentIDs(ctx context.Context, agentIDs []string) (map[string][]AgentPublicKey, error) {
	out := make(map[string][]AgentPublicKey, len(agentIDs))
	if len(agentIDs) == 0 {
		return out, nil
	}
	keys := make([]AgentPublicKey, 0)
	err := s.db.Operator.Core.NewSelect().
		Model(&keys).
		Where("apk.agent_id IN (?) AND apk.deleted_at IS NULL", bun.In(agentIDs)).
		OrderExpr("(apk.status = 'active') DESC, apk.created_at DESC, apk.id DESC").
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "list_agent_public_keys_batch"})
	}
	for _, k := range keys {
		out[k.AgentID] = append(out[k.AgentID], k)
	}
	return out, nil
}

func (s *agentPublicKeyStoreImpl) GetActiveByAgentIDAndKid(ctx context.Context, agentID, kid string) (*AgentPublicKey, error) {
	var key AgentPublicKey
	err := s.db.Operator.Core.NewSelect().
		Model(&key).
		Join("INNER JOIN agent_identities AS ai ON ai.agent_id = apk.agent_id").
		Where("apk.agent_id = ? AND apk.kid = ? AND apk.status = ? AND apk.deleted_at IS NULL", agentID, kid, AgentPublicKeyStatusActive).
		Where("ai.identity_type = ? AND ai.status = ? AND ai.deleted_at IS NULL", AgentIdentityTypeExternal, AgentIdentityStatusActive).
		Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrDatabaseNoRows
		}
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "get_active_agent_public_key", "agent_id": agentID, "kid": kid})
	}
	return &key, nil
}

// SoftDeleteExternalIdentity atomically soft-deletes an owner's external AgentIdentity
// and revokes/soft-deletes all its bound public keys so name and key fingerprints are freed.
func (s *agentPublicKeyStoreImpl) SoftDeleteExternalIdentity(ctx context.Context, agentID, ownerUserUUID string) error {
	agentID = strings.TrimSpace(agentID)
	ownerUserUUID = strings.TrimSpace(ownerUserUUID)
	if agentID == "" || ownerUserUUID == "" {
		return fmt.Errorf("%w: agent_id and owner_user_uuid are required", ErrAgentAuthInvalidInput)
	}

	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockAgentAuthOwnerTx(ctx, tx, ownerUserUUID); err != nil {
			return err
		}
		if _, err := loadOwnedExternalIdentityTx(ctx, tx, agentID, ownerUserUUID); err != nil {
			return err
		}
		res, err := tx.NewUpdate().
			Model((*AgentIdentity)(nil)).
			Set("status = ?", AgentIdentityStatusDeleted).
			Set("deleted_at = CURRENT_TIMESTAMP").
			Set("updated_at = CURRENT_TIMESTAMP").
			Where("agent_id = ? AND owner_user_uuid = ? AND identity_type = ? AND deleted_at IS NULL", agentID, ownerUserUUID, AgentIdentityTypeExternal).
			Exec(ctx)
		if err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "soft_delete_external_agent_identity", "agent_id": agentID})
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return errorx.ErrDatabaseNoRows
		}
		if _, err := tx.NewUpdate().
			Model((*AgentPublicKey)(nil)).
			Set("status = ?", AgentPublicKeyStatusRevoked).
			Set("revoked_at = COALESCE(revoked_at, CURRENT_TIMESTAMP)").
			Set("deleted_at = CURRENT_TIMESTAMP").
			Set("updated_at = CURRENT_TIMESTAMP").
			Where("agent_id = ? AND deleted_at IS NULL", agentID).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, map[string]any{"operation": "revoke_agent_public_keys_on_delete", "agent_id": agentID})
		}
		return nil
	})
}

func loadOwnedExternalIdentityTx(ctx context.Context, tx bun.Tx, agentID, ownerUserUUID string) (*AgentIdentity, error) {
	var identity AgentIdentity
	err := tx.NewSelect().
		Model(&identity).
		Where("ai.agent_id = ? AND ai.owner_user_uuid = ? AND ai.deleted_at IS NULL", agentID, ownerUserUUID).
		Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrDatabaseNoRows
		}
		return nil, errorx.HandleDBError(err, map[string]any{"operation": "load_external_agent_identity", "agent_id": agentID})
	}
	if identity.IdentityType != AgentIdentityTypeExternal {
		return nil, fmt.Errorf("%w: operation is only supported for external agent identities", ErrAgentAuthInvalidInput)
	}
	return &identity, nil
}

func prepareNewAgentPublicKey(key *AgentPublicKey) error {
	if key == nil {
		return fmt.Errorf("%w: public_key is required", ErrAgentAuthInvalidInput)
	}
	key.AgentID = strings.TrimSpace(key.AgentID)
	key.OwnerUserUUID = strings.TrimSpace(key.OwnerUserUUID)
	if key.AgentID == "" || key.OwnerUserUUID == "" {
		return fmt.Errorf("%w: agent_id and owner_user_uuid are required", ErrAgentAuthInvalidInput)
	}
	if key.PublicKeyJWK.Kty != "OKP" || key.PublicKeyJWK.Crv != "Ed25519" {
		return fmt.Errorf("%w: normalized Ed25519 public_key_jwk is required", ErrAgentAuthInvalidInput)
	}
	canonicalX, err := validateEd25519PublicKeyX(key.PublicKeyJWK.X)
	if err != nil {
		return err
	}
	key.PublicKeyJWK.X = canonicalX
	expectedFP := ComputeEd25519JWKThumbprint(key.PublicKeyJWK)
	if strings.TrimSpace(key.Fingerprint) == "" {
		key.Fingerprint = expectedFP
	} else if key.Fingerprint != expectedFP {
		return fmt.Errorf("%w: public key fingerprint mismatch", ErrAgentAuthInvalidInput)
	}
	kid, err := ValidateAgentPublicKeyKid(key.Kid, key.Fingerprint)
	if err != nil {
		return err
	}
	key.Kid = kid
	key.Status = AgentPublicKeyStatusActive
	return nil
}

func classifyExternalAgentDBError(err error, operation string) error {
	if isDuplicateKeyError(err) {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "uidx_agent_identities_owner_external_name_active"):
			return ErrAgentExternalNameDuplicate
		case strings.Contains(msg, "uidx_agent_public_keys_agent_kid_active"):
			return ErrAgentPublicKeyKidDuplicate
		case strings.Contains(msg, "uidx_agent_public_keys_fingerprint_active"):
			return ErrAgentPublicKeyDuplicate
		default:
			return errorx.ErrDatabaseDuplicateKey
		}
	}
	return errorx.HandleDBError(err, map[string]any{"operation": operation})
}
