package database

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/schema"
)

const (
	// utcTimestampCreateType is the PostgreSQL type every CSGHub managed
	// absolute-instant column uses. It holds the UTC wall clock of the instant,
	// see docs/agent/utc-timestamps.md.
	utcTimestampCreateType = "TIMESTAMP"
	// utcTimestampArrayCreateType is the array form of utcTimestampCreateType.
	utcTimestampArrayCreateType = "TIMESTAMP[]"
	// UTCNowDefaultSQL keeps a timestamp default independent of the session and
	// server time zone. The normalization migration uses the same expression for
	// existing columns so fresh installs and conversions stay identical.
	UTCNowDefaultSQL = "(now() AT TIME ZONE 'UTC')"
	utcNowDefault    = UTCNowDefaultSQL
	// utcSessionTimeZone is the time zone every server connection uses so that
	// implicit timestamp conversions and now() agree with the storage convention.
	utcSessionTimeZone = "UTC"
)

// utcPostgresDialect is the PostgreSQL Bun dialect that stores absolute instants
// as time zone independent UTC timestamps instead of TIMESTAMPTZ.
//
// Model fields keep their Go type (time.Time); only the generated column type and
// the generated DEFAULT expression change. Fields with an explicit `type:` tag
// are never overridden, so DATE, TIME, INTERVAL and third-party types keep the
// type their author declared.
type utcPostgresDialect struct {
	*pgdialect.Dialect
	tables *schema.Tables
}

// newUTCPostgresDialect builds the dialect used by every PostgreSQL connection.
func newUTCPostgresDialect() *utcPostgresDialect {
	dialect := &utcPostgresDialect{Dialect: pgdialect.New()}
	// pgdialect builds its own table registry against the inner dialect. Rebuild
	// it against this wrapper so OnTable for model fields runs the override below.
	dialect.tables = schema.NewTables(dialect)
	return dialect
}

// Tables returns the model registry processed by this dialect.
func (d *utcPostgresDialect) Tables() *schema.Tables {
	return d.tables
}

// OnTable rewrites timestamp columns and their defaults after the base dialect
// resolved the SQL types for a model.
func (d *utcPostgresDialect) OnTable(table *schema.Table) {
	d.Dialect.OnTable(table)
	for _, field := range table.FieldMap {
		fieldType := strings.ToUpper(strings.TrimSpace(field.DiscoveredSQLType))
		if fieldType == "" {
			continue
		}
		if field.UserSQLType == "" && isTimestampWithTimeZone(fieldType) {
			fieldType = utcTimestampCreateType
			if strings.HasSuffix(field.DiscoveredSQLType, "[]") {
				fieldType = utcTimestampArrayCreateType
			}
			field.DiscoveredSQLType = fieldType
			field.CreateTableSQLType = fieldType
		}
		if isTimestampWithoutTimeZone(fieldType) {
			field.SQLDefault = utcTimestampDefault(field.SQLDefault)
		}
	}
}

// isTimestampWithTimeZone reports whether sqlType is a PostgreSQL type that
// carries a time zone, including the array form.
func isTimestampWithTimeZone(sqlType string) bool {
	switch strings.TrimSuffix(sqlType, "[]") {
	case "TIMESTAMPTZ", "TIMESTAMP WITH TIME ZONE":
		return true
	default:
		return false
	}
}

// isTimestampWithoutTimeZone reports whether sqlType stores a zone-less
// timestamp, including the array form.
func isTimestampWithoutTimeZone(sqlType string) bool {
	return strings.TrimSuffix(sqlType, "[]") == "TIMESTAMP"
}

// utcNowDefaultPattern matches the session dependent "current time" defaults a
// model tag or a PostgreSQL default expression may contain, with or without an
// explicit precision. Whitespace is removed before matching, so
// "current_timestamp (6)" normalizes too.
var utcNowDefaultPattern = regexp.MustCompile(`^(?:now|current_timestamp|transaction_timestamp|statement_timestamp)(?:\(\d*\))?$`)

// UTCTimestampDefaultSQL reports whether sqlDefault is a session dependent
// "current time" expression and, if so, returns the UTC replacement. The dialect
// (fresh DDL) and the normalization migration (existing columns) share this rule
// so both paths produce the same default.
func UTCTimestampDefaultSQL(sqlDefault string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(sqlDefault))
	normalized = strings.Join(strings.Fields(normalized), "")
	for len(normalized) > 1 && strings.HasPrefix(normalized, "(") && strings.HasSuffix(normalized, ")") {
		normalized = normalized[1 : len(normalized)-1]
	}
	if utcNowDefaultPattern.MatchString(normalized) {
		return utcNowDefault, true
	}
	return sqlDefault, false
}

// utcTimestampDefault replaces a session dependent "current time" default with
// an explicit UTC expression. Other defaults are returned unchanged.
func utcTimestampDefault(sqlDefault string) string {
	replacement, _ := UTCTimestampDefaultSQL(sqlDefault)
	return replacement
}

// utcOptionsTimeZonePattern matches a time zone set through the libpq `options`
// startup parameter, such as `options=-c timezone=Asia/Shanghai` or
// `options=--timezone=Asia/Shanghai`.
var utcOptionsTimeZonePattern = regexp.MustCompile(`(?i)(?:^|\s)(?:-c\s*)?(?:timezone|time\s+zone)\s*=\s*([^\s]+)`)

// ConfigureUTCPostgresSession pins every pooled connection to the UTC session
// time zone, which the zone-less timestamp columns require. An explicitly
// configured non-UTC time zone is rejected instead of silently shifting values.
// Keys are compared case-insensitively because PGOPTIONS/PGTZ and URL query
// parameters are not normalized by pgx. A non-UTC time zone inside the libpq
// `options` parameter is rejected too; pgx otherwise forwards it to the server
// outside RuntimeParams.
func ConfigureUTCPostgresSession(config *pgxpool.Config) error {
	if config == nil || config.ConnConfig == nil {
		return fmt.Errorf("configure database session time zone: missing connection config")
	}
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = make(map[string]string, 1)
	}
	for key, value := range config.ConnConfig.RuntimeParams {
		if strings.EqualFold(key, "options") {
			if match := utcOptionsTimeZonePattern.FindStringSubmatch(value); match != nil {
				if !strings.EqualFold(match[1], utcSessionTimeZone) {
					return fmt.Errorf(
						"database session time zone %q in connection options is not supported: CSGHub stores absolute timestamps as UTC, configure timezone=%s",
						match[1], utcSessionTimeZone,
					)
				}
			}
			continue
		}
		if !strings.EqualFold(key, "timezone") {
			continue
		}
		if value != "" && !strings.EqualFold(value, utcSessionTimeZone) {
			return fmt.Errorf(
				"database session time zone %q is not supported: CSGHub stores absolute timestamps as UTC, configure timezone=%s",
				value, utcSessionTimeZone,
			)
		}
		if key != "timezone" {
			delete(config.ConnConfig.RuntimeParams, key)
		}
	}
	config.ConnConfig.RuntimeParams["timezone"] = utcSessionTimeZone
	return nil
}
