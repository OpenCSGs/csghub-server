package database

import (
	"context"
	"fmt"
	"time"

	"opencsg.com/csghub-server/common/types"
)

// AutoUsageStatRow is one (day, serving model) group of automatic-routing
// usage. Value is the full charged fee in cents, negative like every
// deduction.
type AutoUsageStatRow struct {
	StatDate          time.Time `bun:"stat_date" json:"stat_date"`
	Model             string    `bun:"model" json:"model"`
	ResourceID        string    `bun:"resource_id" json:"resource_id"`
	Currency          string    `bun:"currency" json:"currency"`
	RequestCount      int64     `bun:"request_count" json:"request_count"`
	PromptToken       float64   `bun:"prompt_token" json:"prompt_token"`
	PromptCachedToken float64   `bun:"prompt_cached_token" json:"prompt_cached_token"`
	CompletionToken   float64   `bun:"completion_token" json:"completion_token"`
	Value             float64   `bun:"value" json:"value"`
}

// AccountAutoUsageStore aggregates token usage by the requested model
// (request_model). It reads account_statements, one charge ledger row per
// metering event, so a request split into several payment rows is counted
// once. The event_uuid grouping keeps that guarantee even if a future write
// path emits more than one statement row for the same event.
//
// Only SceneModelServerless is read: automatic routing serves the text chat
// protocols, while multimodal generation (image/audio/video/ocr) is metered
// under SceneMultiModalServerless and never carries the virtual model.
type AccountAutoUsageStore interface {
	AggregateByRequestModel(ctx context.Context, userUUID, requestModel, startDate, endDate string) ([]AutoUsageStatRow, error)
}

type accountAutoUsageStoreImpl struct {
	db *DB
}

func NewAccountAutoUsageStore() AccountAutoUsageStore {
	return &accountAutoUsageStoreImpl{db: defaultDB}
}

func NewAccountAutoUsageStoreWithDB(db *DB) AccountAutoUsageStore {
	return &accountAutoUsageStoreImpl{db: db}
}

// autoUsageAggregateSQL collapses rows of one event before grouping by day and
// serving model: COUNT(*) then counts distinct events, MAX() takes one copy of
// the usage detail, and SUM(value) keeps the full fee across any split rows.
const autoUsageAggregateSQL = `
WITH events AS (
	SELECT event_uuid,
	       MIN(event_date) AS event_date,
	       MIN(customer_id) AS customer_id,
	       COALESCE(MIN(resource_id), '') AS resource_id,
	       COALESCE(MAX(sku_price_currency), '') AS sku_price_currency,
	       COALESCE(MAX(prompt_token), 0) AS prompt_token,
	       COALESCE(MAX(prompt_cached_token), 0) AS prompt_cached_token,
	       COALESCE(MAX(completion_token), 0) AS completion_token,
	       COALESCE(SUM(value), 0) AS value
	FROM account_statements
	WHERE user_uuid = ?
	  AND request_model = ?
	  AND scene = ?
	  AND event_date >= ?::date
	  AND event_date <= ?::date
	  AND (is_cancel IS NULL OR is_cancel = false)
	GROUP BY event_uuid
)
SELECT event_date AS stat_date,
       customer_id AS model,
       resource_id,
       COALESCE(MAX(sku_price_currency), '') AS currency,
       COUNT(*) AS request_count,
       COALESCE(SUM(prompt_token), 0) AS prompt_token,
       COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token,
       COALESCE(SUM(completion_token), 0) AS completion_token,
       COALESCE(SUM(value), 0) AS value
FROM events
GROUP BY event_date, customer_id, resource_id
ORDER BY event_date DESC, request_count DESC`

func (s *accountAutoUsageStoreImpl) AggregateByRequestModel(ctx context.Context, userUUID, requestModel, startDate, endDate string) ([]AutoUsageStatRow, error) {
	var rows []AutoUsageStatRow
	err := s.db.Operator.Core.NewRaw(autoUsageAggregateSQL,
		userUUID, requestModel, types.SceneModelServerless, startDate, endDate,
	).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("aggregate auto usage for user %s model %s, error: %w", userUUID, requestModel, err)
	}
	return rows, nil
}
