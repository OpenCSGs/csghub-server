package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// The mirror scheduling partial index mixes the zone-less upstream instant
// (remote_updated_at) with the row's own updated_at. PostgreSQL only accepts the
// predicate in an index when the comparison is IMMUTABLE, and the two column
// types determine which form is immutable:
//
//	updated_at timestamptz: remote_updated_at > (updated_at AT TIME ZONE 'UTC')
//	updated_at timestamp:   remote_updated_at > updated_at
//
// Converting updated_at therefore requires dropping the index before the ALTER
// and recreating it with the new predicate, and rolling the conversion back
// requires the opposite. The index is created here for new installations too,
// because the historical migration that used to create it cannot produce a
// valid predicate for both column types.
const (
	utcMirrorTable                = "mirrors"
	utcMirrorScheduleIndex        = "idx_mirrors_schedule_order"
	utcMirrorScheduleIndexCols    = "((CASE WHEN repository_id = 0 AND next_execution_timestamp IS NOT NULL THEN 1 ELSE 0 END), (CASE WHEN repository_id = 0 THEN next_execution_timestamp END) NULLS FIRST, mirror_priority, id)"
	utcMirrorPredicateTimestamp   = "remote_updated_at > updated_at OR (repository_id = 0 AND status = 'queued')"
	utcMirrorPredicateTimestamptz = "remote_updated_at > (updated_at AT TIME ZONE 'UTC') OR (repository_id = 0 AND status = 'queued')"
)

// dropUTCMirrorScheduleIndex removes the scheduling index before a type change
// of either column it compares.
func dropUTCMirrorScheduleIndex(ctx context.Context, db bun.IDB) error {
	if _, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS "+utcMirrorScheduleIndex); err != nil {
		return fmt.Errorf("drop mirror scheduling index: %w", err)
	}
	return nil
}

// ensureUTCMirrorScheduleIndex recreates the scheduling index with the predicate
// that is immutable for the current column types. It does nothing when the
// mirrors table is absent or the columns have an unexpected combination.
func ensureUTCMirrorScheduleIndex(ctx context.Context, db bun.IDB) error {
	predicate, err := utcMirrorSchedulePredicate(ctx, db)
	if err != nil || predicate == "" {
		return err
	}
	statement := fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON %s %s WHERE %s",
		utcMirrorScheduleIndex, utcMirrorTable, utcMirrorScheduleIndexCols, predicate,
	)
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("create mirror scheduling index: %w", err)
	}
	return nil
}

// utcMirrorSchedulePredicate returns the index predicate matching the current
// types of the two compared columns, or an empty string when the table or
// columns are missing.
func utcMirrorSchedulePredicate(ctx context.Context, db bun.IDB) (string, error) {
	const query = `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod) AS data_type
		FROM pg_attribute a
		WHERE a.attrelid = to_regclass(?)
		  AND a.attname IN ('updated_at', 'remote_updated_at')
		  AND a.attnum > 0
		  AND NOT a.attisdropped`
	var rows []struct {
		Name     string `bun:"attname"`
		DataType string `bun:"data_type"`
	}
	if err := db.NewRaw(query, utcMirrorTable).Scan(ctx, &rows); err != nil {
		return "", fmt.Errorf("read mirror scheduling columns: %w", err)
	}
	if len(rows) != 2 {
		return "", nil
	}
	types := make(map[string]string, 2)
	for _, row := range rows {
		types[row.Name] = row.DataType
	}
	updatedAt, remoteUpdatedAt := types["updated_at"], types["remote_updated_at"]
	if updatedAt == "" || remoteUpdatedAt == "" || utcTypeHasTimeZone(remoteUpdatedAt) {
		return "", nil
	}
	switch {
	case utcTypeHasTimeZone(updatedAt):
		return utcMirrorPredicateTimestamptz, nil
	default:
		return utcMirrorPredicateTimestamp, nil
	}
}
