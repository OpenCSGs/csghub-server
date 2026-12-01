package database

import (
	"context"
	"time"
)

type UpstreamQualityWindow struct {
	ModelID             string
	UpstreamID          int64
	Protocol            string
	Stream              bool
	PromptBand          int
	Attempts            int64
	Failures            int64
	TTFTSamples         int64
	SpeedSamples        int64
	TTFTP90             float64 `bun:"ttft_p90"`
	SpeedP50            float64 `bun:"speed_p50"`
	BaselineTTFT        float64
	BaselineSpeed       float64
	Penalty             float64
	WindowEnd           time.Time
	LoadDimension       string
	LoadLimit           int64
	LoadSamples         int64
	QueueSamples        int64
	LoadP90             float64 `bun:"load_p90"`
	HealthyLoad         float64
	SoftUntil           time.Time `bun:"soft_until,nullzero"`
	CacheRequests       int64
	CacheSamples        int64
	CachePromptTokens   int64
	CacheReadTokens     int64
	CacheCreationTokens int64
}

type UpstreamQualityStore struct {
	db *DB
}

func NewUpstreamQualityStore() *UpstreamQualityStore {
	return &UpstreamQualityStore{db: defaultDB}
}

// Measure compares completed attempts in the last ten minutes, with a bounded
// request-start lookback to find requests whose attempts were flushed late.
func (s *UpstreamQualityStore) Measure(ctx context.Context, end time.Time) ([]UpstreamQualityWindow, error) {
	var rows []UpstreamQualityWindow
	err := s.db.BunDB.NewRaw(`
		WITH attempts AS (
			SELECT DISTINCT ON (a.id) a.*
			FROM aigateway_metrics_events e
			CROSS JOIN LATERAL jsonb_to_recordset(e.upstream_attempts) AS a(
				id text, ended_at timestamptz, model text, upstream_id bigint,
				protocol text, stream boolean, outcome text, prompt_tokens bigint,
				completion_tokens bigint, ttft_ms double precision, generation_ms double precision, load jsonb,
				cached_prompt_tokens bigint, cache_creation_tokens bigint)
			WHERE e.bucket_time >= ? AND e.bucket_time < ?
				AND e.created_at >= ? AND e.upstream_attempts IS NOT NULL
				AND a.ended_at >= ? AND a.ended_at < ?
				AND a.outcome IN ('completed', 'upstream_429', 'upstream_failure')
			ORDER BY a.id, e.created_at DESC
		), cohorts AS (
			SELECT model AS model_id, upstream_id, protocol, stream, outcome,
				CASE WHEN prompt_tokens IS NULL THEN 0 WHEN prompt_tokens <= 1024 THEN 1
					WHEN prompt_tokens <= 8192 THEN 2 ELSE 3 END AS prompt_band,
				CASE WHEN outcome = 'completed' AND stream AND ttft_ms > 0 THEN ttft_ms END AS ttft,
				CASE WHEN outcome = 'completed' AND stream AND completion_tokens >= 8 AND generation_ms >= 10
					THEN 1000.0 * (completion_tokens - 1) / generation_ms END AS speed,
				(outcome = 'completed' AND prompt_tokens > 0 AND cached_prompt_tokens >= 0
					AND cached_prompt_tokens <= prompt_tokens) AS cache_valid,
				prompt_tokens, cached_prompt_tokens, cache_creation_tokens,
				load->>'dimension' AS dimension,
				(load->>'limit')::bigint AS hard_limit,
				(load->>'current')::bigint AS occupancy,
				(load->>'queued')::boolean AS queued
			FROM attempts
		)
		SELECT model_id, upstream_id, protocol, stream, prompt_band,
			count(*) AS attempts, count(*) FILTER (WHERE outcome <> 'completed') AS failures,
			count(ttft) AS ttft_samples, count(speed) AS speed_samples,
			coalesce(percentile_cont(0.9) WITHIN GROUP (ORDER BY ttft), 0) AS ttft_p90,
			coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY speed), 0) AS speed_p50,
			CASE WHEN count(DISTINCT dimension) = 1 AND count(DISTINCT hard_limit) = 1
				THEN min(dimension) ELSE '' END AS load_dimension,
			coalesce(max(hard_limit), 0) AS load_limit, count(occupancy) AS load_samples,
			count(*) FILTER (WHERE queued) AS queue_samples,
			coalesce(percentile_cont(0.9) WITHIN GROUP (ORDER BY occupancy), 0) AS load_p90,
			count(*) FILTER (WHERE outcome = 'completed') AS cache_requests,
			count(*) FILTER (WHERE cache_valid) AS cache_samples,
			coalesce(sum(prompt_tokens) FILTER (WHERE cache_valid), 0) AS cache_prompt_tokens,
			coalesce(sum(cached_prompt_tokens) FILTER (WHERE cache_valid), 0) AS cache_read_tokens,
			coalesce(sum(cache_creation_tokens) FILTER (WHERE cache_valid AND cache_creation_tokens >= 0
				AND cache_creation_tokens <= prompt_tokens - cached_prompt_tokens), 0) AS cache_creation_tokens
		FROM cohorts GROUP BY model_id, upstream_id, protocol, stream, prompt_band
	`, end.Add(-2*time.Hour), end, end.Add(-10*time.Minute), end.Add(-10*time.Minute), end).Scan(ctx, &rows)
	return rows, err
}

func (s *UpstreamQualityStore) Previous(ctx context.Context, end time.Time) ([]UpstreamQualityWindow, error) {
	var rows []UpstreamQualityWindow
	err := s.db.BunDB.NewRaw(`
		SELECT DISTINCT ON (model_id, upstream_id, protocol, stream, prompt_band) *
		FROM aigateway_upstream_load_rollups
		WHERE window_end >= ? AND window_end < ?
		ORDER BY model_id, upstream_id, protocol, stream, prompt_band, window_end DESC
	`, end.Add(-time.Hour), end).Scan(ctx, &rows)
	return rows, err
}

func (s *UpstreamQualityStore) Save(ctx context.Context, end time.Time, rows []UpstreamQualityWindow) error {
	if len(rows) > 0 {
		if _, err := s.db.BunDB.NewInsert().Model(&rows).ModelTableExpr("aigateway_upstream_load_rollups").
			On("CONFLICT (window_end, model_id, upstream_id, protocol, stream, prompt_band) DO UPDATE").
			Set("attempts = EXCLUDED.attempts").
			Set("failures = EXCLUDED.failures").
			Set("ttft_samples = EXCLUDED.ttft_samples").
			Set("speed_samples = EXCLUDED.speed_samples").
			Set("ttft_p90 = EXCLUDED.ttft_p90").
			Set("speed_p50 = EXCLUDED.speed_p50").
			Set("baseline_ttft = EXCLUDED.baseline_ttft").
			Set("baseline_speed = EXCLUDED.baseline_speed").
			Set("penalty = EXCLUDED.penalty").
			Set("load_dimension = EXCLUDED.load_dimension").
			Set("load_limit = EXCLUDED.load_limit").
			Set("load_samples = EXCLUDED.load_samples").
			Set("queue_samples = EXCLUDED.queue_samples").
			Set("load_p90 = EXCLUDED.load_p90").
			Set("healthy_load = EXCLUDED.healthy_load").
			Set("soft_until = EXCLUDED.soft_until").
			Set("cache_requests = EXCLUDED.cache_requests").
			Set("cache_samples = EXCLUDED.cache_samples").
			Set("cache_prompt_tokens = EXCLUDED.cache_prompt_tokens").
			Set("cache_read_tokens = EXCLUDED.cache_read_tokens").
			Set("cache_creation_tokens = EXCLUDED.cache_creation_tokens").Exec(ctx); err != nil {
			return err
		}
	}
	_, err := s.db.BunDB.ExecContext(ctx, "DELETE FROM aigateway_upstream_load_rollups WHERE window_end < ?", end.AddDate(0, 0, -7))
	return err
}
