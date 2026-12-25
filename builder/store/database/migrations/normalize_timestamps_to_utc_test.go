package migrations

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// expectUTCTimestampArrayCheck mocks the preflight query that rejects
// zone-carrying timestamp arrays.
func expectUTCTimestampArrayCheck(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`timestamptz\[\]'::regtype`).
		WillReturnRows(sqlmock.NewRows([]string{"schema_name", "table_name", "column_name"}))
}

// expectUTCDiscovery mocks the column discovery query.
func expectUTCDiscovery(mock sqlmock.Sqlmock, rows *sqlmock.Rows) {
	mock.ExpectQuery(`FROM pg_attribute a\s+JOIN pg_class c`).WillReturnRows(rows)
}

// expectUTCMirrorIndexInspect mocks reading the mirror scheduling column types.
// No rows means the mirrors table is absent, so no index is recreated.
func expectUTCMirrorIndexInspect(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`FROM pg_attribute a\s+WHERE a.attrelid = to_regclass\('mirrors'\)`).
		WillReturnRows(sqlmock.NewRows([]string{"attname", "data_type"}))
}

// expectUTCSavedViews mocks loading saved view definitions with no rows.
func expectUTCSavedViews(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`FROM utc_timestamp_saved_views`).
		WillReturnRows(sqlmock.NewRows([]string{
			"schema_name", "view_name", "relkind", "definition", "owner_name",
			"index_defs", "grant_defs", "reloptions", "populated",
		}))
}

func expectUTCTransaction(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec("SET LOCAL lock_timeout").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SET LOCAL TIME ZONE 'UTC'").WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectUTCRepair(mock sqlmock.Sqlmock) {
	expectUTCTransaction(mock)
	expectUTCSavedViews(mock)
	mock.ExpectCommit()
	expectUTCTransaction(mock)
	expectUTCMirrorIndexInspect(mock)
	mock.ExpectCommit()
}

func expectUTCInit(mock sqlmock.Sqlmock) {
	done := sqlmock.NewResult(0, 0)
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS utc_timestamp_column_conversions").WillReturnResult(done)
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS utc_timestamp_saved_views").WillReturnResult(done)
	expectUTCRepair(mock)
}

func utcJournalRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"schema_name", "table_name", "column_name", "original_type", "original_default"})
}

func utcStateRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"oid", "attname", "data_type", "default_expr"})
}

func TestUTCResume(t *testing.T) {
	for _, applied := range []bool{false, true} {
		db, mock := newMigrationMockDB(t)
		mock.ExpectQuery("FROM bun_migrations WHERE name = '20261215083528'").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(applied))
		if applied {
			expectUTCInit(mock)
			expectUTCTimestampArrayCheck(mock)
			expectUTCDiscovery(mock, sqlmock.NewRows([]string{"nspname", "relname", "attname", "data_type", "default_expr"}))
			mock.ExpectQuery("WHERE state = 'pending'").WillReturnRows(utcJournalRows())
			require.NoError(t, ResumeUTCTimestamps(context.Background(), db))
		} else {
			require.ErrorContains(t, ResumeUTCTimestamps(context.Background(), db), "migration migrate")
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestNormalizeTimestampsToUTCUp(t *testing.T) {
	t.Run("commit", func(t *testing.T) { testUTCUp(t, false) })
	t.Run("trigger rollback", func(t *testing.T) { testUTCUp(t, true) })
}

func testUTCUp(t *testing.T, failRestore bool) {
	db, mock := newMigrationMockDB(t)
	done := sqlmock.NewResult(0, 0)
	expectUTCInit(mock)
	expectUTCTimestampArrayCheck(mock)
	expectUTCDiscovery(mock, sqlmock.NewRows([]string{"nspname", "relname", "attname", "data_type", "default_expr"}).
		AddRow("public", "items", "closed_at", "timestamp with time zone", "").
		AddRow("public", "items", "created_at", "timestamp with time zone", "CURRENT_TIMESTAMP").
		AddRow("public", "river_job", "created_at", "timestamp with time zone", "now()"))
	mock.ExpectExec("INSERT INTO utc_timestamp_column_conversions .*VALUES .*'closed_at'.*'created_at'.*ON CONFLICT").WillReturnResult(done)
	mock.ExpectQuery("WHERE state = 'pending'").WillReturnRows(utcJournalRows().
		AddRow("public", "items", "closed_at", "timestamp with time zone", "").
		AddRow("public", "items", "created_at", "timestamp with time zone", "CURRENT_TIMESTAMP"))
	expectUTCTransaction(mock)
	mock.ExpectQuery("FROM pg_attribute a LEFT JOIN pg_attrdef").WillReturnRows(utcStateRows().
		AddRow(1, "closed_at", "timestamp with time zone", "").AddRow(1, "created_at", "timestamp with time zone", "CURRENT_TIMESTAMP"))
	mock.ExpectExec("LOCK TABLE").WillReturnResult(done)
	mock.ExpectQuery("FROM pg_trigger t").WillReturnRows(sqlmock.NewRows([]string{"relation", "tgname", "definition", "enabled", "description"}).
		AddRow("public.items", "guard", "CREATE TRIGGER guard BEFORE UPDATE ON items FOR EACH ROW EXECUTE FUNCTION protect()", "A", "wallet"))
	mock.ExpectExec(`DROP TRIGGER "guard" ON public.items`).WillReturnResult(done)
	mock.ExpectQuery("FROM pg_depend d").WillReturnRows(sqlmock.NewRows([]string{"oid"}))
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE "public"."items" ALTER COLUMN "closed_at" TYPE timestamp without time zone, ALTER COLUMN "created_at" TYPE timestamp without time zone, ALTER COLUMN "created_at" SET DEFAULT (now() AT TIME ZONE 'UTC')`) + "$").WillReturnResult(done)
	expectUTCSavedViews(mock)
	if failRestore {
		mock.ExpectExec("CREATE TRIGGER guard").WillReturnError(errors.New("restore failed"))
		mock.ExpectRollback()
		require.ErrorContains(t, normalizeTimestampsToUTCUp(context.Background(), db), "restore failed")
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	mock.ExpectExec("CREATE TRIGGER guard").WillReturnResult(done)
	mock.ExpectExec(`ALTER TABLE public.items ENABLE ALWAYS TRIGGER "guard"`).WillReturnResult(done)
	mock.ExpectExec(`COMMENT ON TRIGGER "guard" ON public.items IS 'wallet'`).WillReturnResult(done)
	mock.ExpectExec("UPDATE utc_timestamp_column_conversions .*'closed_at', 'created_at'").WillReturnResult(done)
	mock.ExpectCommit()
	require.NoError(t, normalizeTimestampsToUTCUp(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNormalizeTimestampsToUTCUpRejectsTimestampArrays(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	expectUTCInit(mock)
	mock.ExpectQuery(`timestamptz\[\]'::regtype`).WillReturnRows(sqlmock.NewRows([]string{"schema_name", "table_name", "column_name"}).
		AddRow("public", "items", "instants").AddRow("public", "tuple", "instants"))
	err := normalizeTimestampsToUTCUp(context.Background(), db)
	require.ErrorContains(t, err, "public.items.instants")
	require.NotContains(t, err.Error(), "tuple")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNormalizeTimestampsToUTCUpRetriesLockTimeout(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	rows := []utcColumnRecord{{Schema: "public", Table: "items", Column: "created_at", OriginalType: "timestamp with time zone"}}
	ctx := context.Background()
	expectUTCTransaction(mock)
	mock.ExpectQuery("FROM pg_attribute").WillReturnRows(utcStateRows().AddRow(1, "created_at", "timestamp with time zone", ""))
	mock.ExpectExec("LOCK TABLE").WillReturnError(errors.New("lock timeout"))
	mock.ExpectRollback()
	require.ErrorContains(t, applyUTCTables(ctx, db, rows, false), "lock timeout")
	// A legacy pending row may already have the correct type. Only fix the default.
	expectUTCTransaction(mock)
	mock.ExpectQuery("FROM pg_attribute").WillReturnRows(utcStateRows().AddRow(1, "created_at", "timestamp without time zone", "now()"))
	mock.ExpectExec(`ALTER TABLE "public"."items" ALTER COLUMN "created_at" SET DEFAULT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE utc_timestamp_column_conversions").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, applyUTCTables(ctx, db, rows, false))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNormalizeTimestampsToUTCDown(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	done := sqlmock.NewResult(0, 0)
	mock.ExpectQuery("SELECT to_regclass").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	expectUTCRepair(mock)
	mock.ExpectQuery("FROM utc_timestamp_column_conversions .*ORDER BY").WillReturnRows(utcJournalRows().
		AddRow("public", "items", "created_at", "timestamp(3) with time zone", "CURRENT_TIMESTAMP"))
	expectUTCTransaction(mock)
	mock.ExpectQuery("FROM pg_attribute").WillReturnRows(utcStateRows().AddRow(1, "created_at", "timestamp without time zone", "(now() AT TIME ZONE 'UTC')"))
	mock.ExpectExec("LOCK TABLE").WillReturnResult(done)
	mock.ExpectQuery("FROM pg_trigger").WillReturnRows(sqlmock.NewRows([]string{"tgname"}))
	mock.ExpectQuery("FROM pg_depend").WillReturnRows(sqlmock.NewRows([]string{"oid"}))
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE "public"."items" ALTER COLUMN "created_at" TYPE timestamp(3) with time zone, ALTER COLUMN "created_at" SET DEFAULT CURRENT_TIMESTAMP`)).WillReturnResult(done)
	expectUTCSavedViews(mock)
	mock.ExpectExec("DELETE FROM utc_timestamp_column_conversions").WillReturnResult(done)
	mock.ExpectCommit()
	require.NoError(t, normalizeTimestampsToUTCDown(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestNormalizeTimestampsToUTCDownWithoutBookkeeping(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	require.NoError(t, normalizeTimestampsToUTCDown(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestEnsureUTCMirrorScheduleIndexUsesImmutablePredicate pins the predicate that
// is valid for the current column type. A zone-less updated_at must be compared
// directly, otherwise PostgreSQL rejects the predicate as non-IMMUTABLE.
func TestEnsureUTCMirrorScheduleIndexUsesImmutablePredicate(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		updatedAt string
		predicate string
	}{
		{
			name:      "zone-less updated_at",
			updatedAt: "timestamp without time zone",
			predicate: `WHERE remote_updated_at > updated_at OR`,
		},
		{
			name:      "zone-carrying updated_at",
			updatedAt: "timestamp with time zone",
			predicate: `WHERE remote_updated_at > \(updated_at AT TIME ZONE 'UTC'\) OR`,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			db, mock := newMigrationMockDB(t)
			done := sqlmock.NewResult(0, 0)
			mock.ExpectQuery(`FROM pg_attribute a\s+WHERE a.attrelid = to_regclass\('mirrors'\)`).
				WillReturnRows(sqlmock.NewRows([]string{"attname", "data_type"}).
					AddRow("updated_at", testCase.updatedAt).
					AddRow("remote_updated_at", "timestamp without time zone"))

			mock.ExpectExec(regexp.QuoteMeta(`CREATE INDEX IF NOT EXISTS idx_mirrors_schedule_order ON mirrors`) + `.*` + testCase.predicate).
				WillReturnResult(done)

			require.NoError(t, ensureUTCMirrorScheduleIndex(context.Background(), db))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUTCTimestampClassification(t *testing.T) {
	for _, dataType := range []string{"timestamp with time zone", "TIMESTAMPTZ", " timestamp(3) with time zone "} {
		require.True(t, utcTypeHasTimeZone(dataType), dataType)
	}
	for _, dataType := range []string{"timestamp without time zone", "timestamp", "date", "time without time zone", "bigint"} {
		require.False(t, utcTypeHasTimeZone(dataType), dataType)
	}

	require.True(t, utcDefaultNeedsUTC("CURRENT_TIMESTAMP"))
	require.True(t, utcDefaultNeedsUTC("(now())"))
	require.True(t, utcDefaultNeedsUTC("now()"))
	require.True(t, utcDefaultNeedsUTC("CURRENT_TIMESTAMP(6)"))
	require.False(t, utcDefaultNeedsUTC("(now() AT TIME ZONE 'UTC')"))
	require.False(t, utcDefaultNeedsUTC("CURRENT_DATE"))
	require.False(t, utcDefaultNeedsUTC(""))
	require.False(t, utcDefaultNeedsUTC("'2024-01-01 00:00:00+00'"))

	for _, table := range []string{
		"river_job", "river_migration", "tuple", "store", "assertion",
		"aigateway_metrics_minute", "aigateway_metrics_events", "aigateway_security_events",
		utcColumnConversionsTable, utcSavedViewsTable,
	} {
		require.True(t, utcTimestampTableExcluded(table), table)
	}
	for _, table := range []string{"account_statements", "users", "tuples"} {
		require.False(t, utcTimestampTableExcluded(table), table)
	}

	require.Equal(t, "idx_hours", utcIndexName(`CREATE UNIQUE INDEX idx_hours ON public.mv USING btree (hour)`))
	require.Equal(t, "", utcIndexName(`not an index`))
	require.Equal(t, `{"a b","c\"d"}`, utcTextArrayLiteral([]string{"a b", `c"d`}))
	require.Equal(t, `"schema"."table"`, utcQualifiedName("schema", "table"))
	require.Equal(t, `"a""b"`, utcQuoteIdent(`a"b`))
}

// TestUTCTimestampHypertablesAreExcluded keeps the TimescaleDB exclusion list in
// sync with every create_hypertable call in this package. A hypertable time
// dimension cannot be retyped in place, so a missed table would fail the
// migration on the default TimescaleDB deployment.
func TestUTCTimestampHypertablesAreExcluded(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	pattern := regexp.MustCompile(`(?is)create_hypertable\s*\(\s*'([^']+)'`)
	found := make(map[string]struct{})
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".sql") && !strings.HasSuffix(entry.Name(), ".go")) {
			continue
		}
		content, err := os.ReadFile(entry.Name())
		require.NoError(t, err)
		for _, match := range pattern.FindAllStringSubmatch(string(content), -1) {
			found[match[1]] = struct{}{}
		}
	}
	require.NotEmpty(t, found, "expected to find create_hypertable calls")
	require.Equal(t, found, utcTimestampHypertableTables)
	for table := range found {
		require.True(t, utcTimestampTableExcluded(table), table)
	}
}

// TestUTCTimestampSQLMigrationsUseUTCDefaults extends the drift guard to the
// default expressions. A session dependent default such as now() or
// CURRENT_TIMESTAMP renders differently from the UTC expression the dialect and
// the normalization migration install, so fresh and upgraded catalogs would
// diverge. Only migrations created after the normalization migration are
// checked; earlier ones are historical.
func TestUTCTimestampSQLMigrationsUseUTCDefaults(t *testing.T) {
	const conventionStart = "20261215083528"
	sessionNow := regexp.MustCompile(`(?i)\b(?:now|current_timestamp|transaction_timestamp|statement_timestamp)\b`)
	defaultClause := regexp.MustCompile(`(?is)\bdefault\b([^,;]*)`)
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".up.sql") || name < conventionStart {
			continue
		}
		content, err := os.ReadFile(name)
		require.NoError(t, err)
		for _, match := range defaultClause.FindAllStringSubmatch(string(content), -1) {
			clause := strings.ToLower(match[1])
			if !sessionNow.MatchString(clause) || strings.Contains(clause, "at time zone") {
				continue
			}
			t.Errorf(
				"%s declares a session dependent DEFAULT %q: use (now() AT TIME ZONE 'UTC') so fresh installs and converted columns agree",
				name, strings.TrimSpace(match[1]),
			)
		}
	}
}

// TestUTCTimestampSQLMigrationsDoNotAddTimestamptz guards against new drift. The
// listed migrations predate the zone-less convention and are converted by the
// normalization migration; a new SQL migration that declares timestamptz must be
// a deliberate change instead of silently recreating the mismatch.
func TestUTCTimestampSQLMigrationsDoNotAddTimestamptz(t *testing.T) {
	legacy := map[string]struct{}{
		"20260705142250_add_river_schema.up.sql":                               {},
		"20260728064449_create_organization_tags.up.sql":                       {},
		"20260731060001_create_aigateway_metrics_tables.up.sql":                {},
		"20260731060002_create_aigateway_metrics_schema.up.sql":                {},
		"20260812185410_create_openfga_schema.up.sql":                          {},
		"20260819034430_create_media_moderation.up.sql":                        {},
		"20260916094448_add_aigateway_metrics_event_queue_error.up.sql":        {},
		"20260917151104_add_agent_orchestrator_foundation.up.sql":              {},
		"20261012091000_add_llm_config_access_policy.up.sql":                   {},
		"20261014144512_add_river_ordering_schema.up.sql":                      {},
		"20261029080103_edge_serving.up.sql":                                   {},
		"20261030015930_edge_serving_stats.up.sql":                             {},
		"20261030022437_edge_serving_runtime_state.up.sql":                     {},
		"20261030080000_edge_serving_settlements.up.sql":                       {},
		"20261030100000_aigateway_model_daily_stats.up.sql":                    {},
		"20261114162734_add_account_price_time_rules.up.sql":                   {},
		"20261116074529_create_aigateway_reasoning_profiles.up.sql":            {},
		"20261207032105_create_protected_branches.up.sql":                      {},
		"20261207053927_add_indexes_for_deletion_and_mirror_scheduling.up.sql": {},
		"20261207065916_create_pull_requests.up.sql":                           {},
		"20261207140018_create_agent_substrate_actors.tx.up.sql":               {},
		"20261209090635_add_time_rule_windows_and_holiday_calendars.up.sql":    {},
		"20261209125437_create_agent_identity_tables.up.sql":                   {},
		"20261210014343_create_pull_request_activities.up.sql":                 {},
		"20261210120000_create_pull_request_reviews.up.sql":                    {},
		"20261211120100_create_moderation_connections.up.sql":                  {},
		"20261214120228_actor_resource_reservations.up.sql":                    {},
		"20261214124347_actor_restart_leases.up.sql":                           {},
	}
	pattern := regexp.MustCompile(`(?i)\btimestamptz\b`)
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		content, err := os.ReadFile(name)
		require.NoError(t, err)
		if !pattern.Match(content) {
			continue
		}
		if _, ok := legacy[name]; ok {
			continue
		}
		t.Errorf("%s declares timestamptz: use timestamp without time zone (see docs/agent/utc-timestamps.md), or add it to the legacy list when it is genuinely historical", name)
	}
}
