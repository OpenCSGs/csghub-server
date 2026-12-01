package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// ModelDailyStat holds one gateway model's additive serving counters for one
// day (see migration aigateway_model_daily_stats).
type ModelDailyStat struct {
	bun.BaseModel `bun:"table:aigateway_model_daily_stats"`

	LLMConfigID int64     `bun:",pk" json:"llm_config_id"`
	Day         time.Time `bun:",pk,type:date" json:"day"`
	ModelName   string    `bun:",notnull" json:"model_name"`
	ServingCounters
	OnlineSeconds int64     `bun:",notnull" json:"online_seconds"`
	UpdatedAt     time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

type ModelServingStatsStore interface {
	// AddModelStats adds per-model daily counters, creating the rows that do
	// not exist yet.
	AddModelStats(ctx context.Context, deltas []ModelDailyStat) error
	// AddAvailableOnlineSeconds credits serving time for one day to every
	// model that is routable right now (enabled, with a usable upstream).
	AddAvailableOnlineSeconds(ctx context.Context, day time.Time, seconds int64) error
	// ModelStatsByConfig sums each model's counters since from.
	ModelStatsByConfig(ctx context.Context, llmConfigIDs []int64, from time.Time) (map[int64]ServingStatTotals, error)
	// LLMConfigIDOfUpstream returns the model an upstream belongs to; 0 when
	// the upstream no longer exists.
	LLMConfigIDOfUpstream(ctx context.Context, upstreamID int64) (int64, string, error)
}

type modelServingStatsStoreImpl struct {
	db *DB
}

func NewModelServingStatsStore() ModelServingStatsStore {
	return &modelServingStatsStoreImpl{db: defaultDB}
}

func NewModelServingStatsStoreWithDB(db *DB) ModelServingStatsStore {
	return &modelServingStatsStoreImpl{db: db}
}

func (s *modelServingStatsStoreImpl) AddModelStats(ctx context.Context, deltas []ModelDailyStat) error {
	if len(deltas) == 0 {
		return nil
	}
	now := time.Now()
	for i := range deltas {
		deltas[i].UpdatedAt = now
	}
	q := s.db.Core.NewInsert().Model(&deltas).On("CONFLICT (llm_config_id, day) DO UPDATE")
	for _, col := range servingCounterColumns {
		q.Set(fmt.Sprintf("%s = model_daily_stat.%s + EXCLUDED.%s", col, col, col))
	}
	q.Set("model_name = EXCLUDED.model_name")
	q.Set("updated_at = EXCLUDED.updated_at")
	if _, err := q.Exec(ctx); err != nil {
		return fmt.Errorf("add model serving stats: %w", err)
	}
	return nil
}

func (s *modelServingStatsStoreImpl) AddAvailableOnlineSeconds(ctx context.Context, day time.Time, seconds int64) error {
	if seconds <= 0 {
		return nil
	}
	_, err := s.db.Core.NewRaw(`INSERT INTO aigateway_model_daily_stats (llm_config_id, day, model_name, online_seconds, updated_at)
		SELECT llm_config.id, ?::date, llm_config.model_name, ?, current_timestamp
		FROM llm_configs AS llm_config
		WHERE `+llmAvailableSQL+`
		ON CONFLICT (llm_config_id, day) DO UPDATE
		SET online_seconds = aigateway_model_daily_stats.online_seconds + EXCLUDED.online_seconds,
			model_name = EXCLUDED.model_name,
			updated_at = EXCLUDED.updated_at`,
		day.Format("2006-01-02"), seconds).Exec(ctx)
	if err != nil {
		return fmt.Errorf("add model online seconds: %w", err)
	}
	return nil
}

func (s *modelServingStatsStoreImpl) ModelStatsByConfig(ctx context.Context, llmConfigIDs []int64, from time.Time) (map[int64]ServingStatTotals, error) {
	out := make(map[int64]ServingStatTotals, len(llmConfigIDs))
	if len(llmConfigIDs) == 0 {
		return out, nil
	}
	var rows []ServingStatTotals
	err := s.db.Core.NewSelect().
		TableExpr("aigateway_model_daily_stats AS s").
		ColumnExpr("s.llm_config_id AS llm_config_id").
		ColumnExpr(servingCounterSums).
		ColumnExpr("SUM(s.online_seconds) AS online_seconds, 1 AS nodes").
		Where("s.llm_config_id IN (?)", bun.In(llmConfigIDs)).
		Where("s.day >= ?::date", from.Format("2006-01-02")).
		GroupExpr("s.llm_config_id").
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("sum model serving stats: %w", err)
	}
	for _, r := range rows {
		out[r.LLMConfigID] = r
	}
	return out, nil
}

func (s *modelServingStatsStoreImpl) LLMConfigIDOfUpstream(ctx context.Context, upstreamID int64) (int64, string, error) {
	var row struct {
		LLMConfigID int64  `bun:"llm_config_id"`
		ModelName   string `bun:"model_name"`
	}
	err := s.db.Core.NewSelect().
		TableExpr("ai_gateway_upstreams AS u").
		Join("JOIN llm_configs AS lc ON lc.id = u.llm_config_id").
		ColumnExpr("u.llm_config_id, lc.model_name").
		Where("u.id = ?", upstreamID).
		Limit(1).
		Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", fmt.Errorf("find model of upstream %d: %w", upstreamID, err)
	}
	return row.LLMConfigID, row.ModelName, nil
}
