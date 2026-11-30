package database

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/uptrace/bun"
)

// AIGatewayReasoningProfile is a provider-specific auto-routing capability.
type AIGatewayReasoningProfile struct {
	bun.BaseModel `bun:"table:aigateway_reasoning_profiles,alias:arp"`
	ID            int64           `bun:",pk,autoincrement"`
	Provider      string          `bun:",notnull"`
	Model         string          `bun:",notnull"`
	Profile       json.RawMessage `bun:",type:jsonb,notnull"`
}

// AIGatewayReasoningProfileStore reads the live capability catalogue.
type AIGatewayReasoningProfileStore struct{ db *DB }

func NewAIGatewayReasoningProfileStore() *AIGatewayReasoningProfileStore {
	return &AIGatewayReasoningProfileStore{db: defaultDB}
}

func NewAIGatewayReasoningProfileStoreWithDB(db *DB) *AIGatewayReasoningProfileStore {
	return &AIGatewayReasoningProfileStore{db: db}
}

func (s *AIGatewayReasoningProfileStore) List(ctx context.Context) ([]AIGatewayReasoningProfile, error) {
	if s == nil || s.db == nil || s.db.Core == nil {
		return nil, fmt.Errorf("reasoning profile database is not initialized")
	}
	var rows []AIGatewayReasoningProfile
	err := s.db.Core.NewSelect().Model(&rows).OrderExpr("provider, model").Scan(ctx)
	return rows, err
}
