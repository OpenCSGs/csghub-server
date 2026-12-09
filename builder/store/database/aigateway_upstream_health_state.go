package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// AIGatewayUpstreamHealthState tracks health check state per upstream.
type AIGatewayUpstreamHealthState struct {
	ID                  int64          `bun:",pk,autoincrement" json:"id"`
	UpstreamID          int64          `bun:",unique,notnull" json:"upstream_id"`
	Upstream            *Upstream      `bun:"rel:belongs-to,join:upstream_id=id" json:"-"`
	HealthState         string         `bun:",notnull,default:healthy" json:"health_state"` // healthy, degraded, unhealthy
	LastCheckAt         time.Time      `bun:",notnull" json:"last_check_at"`
	LastError           string         `bun:",nullzero" json:"last_error"`
	ConsecutiveFailures int            `bun:",notnull,default:0" json:"consecutive_failures"`
	LatencyMs           int64          `bun:",notnull,default:0" json:"latency_ms"`
	Metadata            map[string]any `bun:",type:jsonb,nullzero" json:"metadata"`
	times
}

type AIGatewayUpstreamHealthStateStore interface {
	Create(ctx context.Context, state *AIGatewayUpstreamHealthState) error
	Update(ctx context.Context, state *AIGatewayUpstreamHealthState) error
	Upsert(ctx context.Context, state *AIGatewayUpstreamHealthState) error
	GetByUpstreamID(ctx context.Context, upstreamID int64) (*AIGatewayUpstreamHealthState, error)
	GetAllHealthy(ctx context.Context) ([]AIGatewayUpstreamHealthState, error)
	GetAllUnhealthy(ctx context.Context) ([]AIGatewayUpstreamHealthState, error)
	DeleteByUpstreamID(ctx context.Context, upstreamID int64) error
	MutateByUpstreamID(
		ctx context.Context,
		mutation AIGatewayUpstreamHealthStateMutation,
	) (*AIGatewayUpstreamHealthState, error)
}

type AIGatewayUpstreamHealthStateMutation struct {
	UpstreamID      int64
	CreateIfMissing bool
	// Mutate can be retried with a fresh snapshot after a concurrent write.
	Mutate func(*AIGatewayUpstreamHealthState) error
}

type aigatewayUpstreamHealthStateStoreImpl struct {
	db *DB
}

func NewAIGatewayUpstreamHealthStateStore() AIGatewayUpstreamHealthStateStore {
	return &aigatewayUpstreamHealthStateStoreImpl{db: defaultDB}
}

func NewAIGatewayUpstreamHealthStateStoreWithDB(db *DB) AIGatewayUpstreamHealthStateStore {
	return &aigatewayUpstreamHealthStateStoreImpl{db: db}
}

func (s *aigatewayUpstreamHealthStateStoreImpl) Create(ctx context.Context, state *AIGatewayUpstreamHealthState) error {
	_, err := s.db.Core.NewInsert().Model(state).Exec(ctx)
	return err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) Update(ctx context.Context, state *AIGatewayUpstreamHealthState) error {
	_, err := s.db.Core.NewUpdate().Model(state).Where("id = ?", state.ID).Exec(ctx)
	return err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) Upsert(ctx context.Context, state *AIGatewayUpstreamHealthState) error {
	_, err := s.db.Core.NewInsert().
		Model(state).
		On("CONFLICT (upstream_id) DO UPDATE").
		Set("health_state = EXCLUDED.health_state").
		Set("last_check_at = EXCLUDED.last_check_at").
		Set("last_error = EXCLUDED.last_error").
		Set("consecutive_failures = EXCLUDED.consecutive_failures").
		Set("latency_ms = EXCLUDED.latency_ms").
		Set("metadata = EXCLUDED.metadata").
		Set("updated_at = CURRENT_TIMESTAMP").
		Exec(ctx)
	return err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) GetByUpstreamID(ctx context.Context, upstreamID int64) (*AIGatewayUpstreamHealthState, error) {
	var state AIGatewayUpstreamHealthState
	err := s.db.Core.NewSelect().Model(&state).
		Where("upstream_id = ?", upstreamID).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get aigateway upstream health state: %w", err)
	}
	return &state, nil
}

func (s *aigatewayUpstreamHealthStateStoreImpl) GetAllHealthy(ctx context.Context) ([]AIGatewayUpstreamHealthState, error) {
	var states []AIGatewayUpstreamHealthState
	err := s.db.Core.NewSelect().Model(&states).
		Where("health_state = ?", "healthy").
		Scan(ctx)
	return states, err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) GetAllUnhealthy(ctx context.Context) ([]AIGatewayUpstreamHealthState, error) {
	var states []AIGatewayUpstreamHealthState
	err := s.db.Core.NewSelect().Model(&states).
		Where("health_state = ?", "unhealthy").
		Scan(ctx)
	return states, err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) DeleteByUpstreamID(ctx context.Context, upstreamID int64) error {
	_, err := s.db.Core.NewDelete().Model((*AIGatewayUpstreamHealthState)(nil)).
		Where("upstream_id = ?", upstreamID).
		Exec(ctx)
	return err
}

func (s *aigatewayUpstreamHealthStateStoreImpl) MutateByUpstreamID(
	ctx context.Context,
	mutation AIGatewayUpstreamHealthStateMutation,
) (*AIGatewayUpstreamHealthState, error) {
	if mutation.Mutate == nil {
		return nil, fmt.Errorf("mutate aigateway upstream health state: nil mutator")
	}

	const maxAttempts = 5
	for range maxAttempts {
		state, err := s.GetByUpstreamID(ctx, mutation.UpstreamID)
		missing := errors.Is(err, sql.ErrNoRows) && mutation.CreateIfMissing
		if missing {
			state = &AIGatewayUpstreamHealthState{
				UpstreamID:  mutation.UpstreamID,
				HealthState: "healthy",
				LastCheckAt: time.Unix(0, 0).UTC(),
			}
		} else if err != nil {
			return nil, err
		}

		previousUpdate := state.UpdatedAt
		if err := mutation.Mutate(state); err != nil {
			return nil, err
		}
		var applied bool
		if missing {
			applied, err = s.insertHealthStateIfMissing(ctx, state)
		} else {
			applied, err = s.updateHealthStateIfCurrent(ctx, state, previousUpdate)
		}
		if err != nil {
			return nil, err
		}
		if applied {
			return state, nil
		}
	}
	return nil, fmt.Errorf("mutate aigateway upstream health state %d: too many concurrent updates", mutation.UpstreamID)
}

func (s *aigatewayUpstreamHealthStateStoreImpl) insertHealthStateIfMissing(ctx context.Context, state *AIGatewayUpstreamHealthState) (bool, error) {
	err := s.db.Core.NewInsert().Model(state).
		On("CONFLICT (upstream_id) DO NOTHING").
		Returning("*").
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("insert aigateway upstream health state: %w", err)
	}
	return true, nil
}

func (s *aigatewayUpstreamHealthStateStoreImpl) updateHealthStateIfCurrent(ctx context.Context, state *AIGatewayUpstreamHealthState, previousUpdate time.Time) (bool, error) {
	// Advance the version even when consecutive writes share a clock tick or
	// Gateway replicas have skewed clocks. PostgreSQL stores microseconds.
	nextUpdate := time.Now().UTC().Truncate(time.Microsecond)
	if !nextUpdate.After(previousUpdate) {
		nextUpdate = previousUpdate.Add(time.Microsecond)
	}
	err := s.db.Core.NewUpdate().Model(state).
		Set("health_state = ?", state.HealthState).
		Set("last_check_at = ?", state.LastCheckAt).
		Set("last_error = ?", bun.NullZero(state.LastError)).
		Set("consecutive_failures = ?", state.ConsecutiveFailures).
		Set("latency_ms = ?", state.LatencyMs).
		Set("metadata = ?", bun.NullZero(state.Metadata)).
		Set("updated_at = ?", nextUpdate).
		WherePK().
		Where("updated_at = ?", previousUpdate).
		Returning("*").
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("update aigateway upstream health state: %w", err)
	}
	return true, nil
}
