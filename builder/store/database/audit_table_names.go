package database

import (
	"context"
	"fmt"
	"sort"
)

// ListTableNames includes both currently audited relations and historical names.
// History deliberately bypasses today's exclusions so old events remain searchable.
func (s *auditLogStoreImpl) ListTableNames(ctx context.Context, skipTables []string) ([]string, error) {
	var current []string
	err := s.db.Operator.Core.NewRaw(`SELECT c.relname
 FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
 AND NOT c.relispartition
 AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger t
 WHERE t.tgrelid = c.oid AND t.tgname = 'csghub_audit_row' AND NOT t.tgisinternal)`).Scan(ctx, &current)
	if err != nil {
		return nil, fmt.Errorf("list audit relations: %w", err)
	}

	// Seek the next distinct key using the table_name-leading index. DISTINCT
	// would scan every entry in the potentially very large audit history.
	var history []string
	err = s.db.Operator.Core.NewRaw(`WITH RECURSIVE table_names AS (
 (SELECT table_name FROM public.audit_logs WHERE table_name IS NOT NULL ORDER BY table_name LIMIT 1)
 UNION ALL
 SELECT next_name.table_name FROM table_names previous
 CROSS JOIN LATERAL (
 SELECT table_name FROM public.audit_logs
 WHERE table_name > previous.table_name ORDER BY table_name LIMIT 1
 ) next_name
 )
 SELECT table_name FROM table_names`).Scan(ctx, &history)
	if err != nil {
		return nil, fmt.Errorf("list historical audit relations: %w", err)
	}

	skipped := make(map[string]bool, len(skipTables))
	for _, name := range skipTables {
		skipped[normalizeTableName(name)] = true
	}
	names := make(map[string]bool, len(current)+len(history))
	for _, name := range current {
		if !auditExcludedTable(name) && !skipped[normalizeTableName(name)] {
			names[name] = true
		}
	}
	for _, name := range history {
		names[name] = true
	}
	delete(names, "")
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result, nil
}
