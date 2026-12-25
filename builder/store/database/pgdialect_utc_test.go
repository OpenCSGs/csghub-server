package database

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/schema"
)

type utcDialectModel struct {
	bun.BaseModel `bun:"table:utc_dialect_models"`

	ID         int64       `bun:",pk,autoincrement"`
	CreatedAt  time.Time   `bun:",notnull,skipupdate,default:current_timestamp"`
	UpdatedAt  time.Time   `bun:",notnull,default:now()"`
	DeletedAt  *time.Time  `bun:",nullzero"`
	Day        time.Time   `bun:"day,type:date,notnull"`
	StartTime  time.Time   `bun:"start_time,type:time,notnull"`
	InvoiceAt  time.Time   `bun:"invoice_at,type:timestamp,notnull,default:current_timestamp"`
	TZAt       time.Time   `bun:"tz_at,type:timestamp with time zone,notnull"`
	Slots      []time.Time `bun:"slots,array"`
	Unrelated  string      `bun:",notnull,default:current_timestamp"`
	NotDefault time.Time   `bun:",notnull"`
}

// captureCreateTable renders the CREATE TABLE statement for model with dialect
// and returns the SQL sent to the driver.
func captureCreateTable(t *testing.T, dialect schema.Dialect, model any) string {
	t.Helper()

	var captured string
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
		func(_, actualSQL string) error {
			captured = actualSQL
			return nil
		},
	)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	db := bun.NewDB(sqlDB, dialect)
	mock.ExpectExec(".*").WillReturnResult(sqlmock.NewResult(0, 0))
	_, err = db.NewCreateTable().Model(model).Exec(context.Background())
	require.NoError(t, err)
	return captured
}

func TestUTCDialectCreateTable(t *testing.T) {
	ddl := captureCreateTable(t, newUTCPostgresDialect(), (*utcDialectModel)(nil))

	t.Run("go time fields become zone-less timestamps", func(t *testing.T) {
		require.Contains(t, ddl, `"created_at" TIMESTAMP NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')`)
		require.Contains(t, ddl, `"updated_at" TIMESTAMP NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')`)
		require.Contains(t, ddl, `"deleted_at" TIMESTAMP`)
		require.Contains(t, ddl, `"not_default" TIMESTAMP NOT NULL`)
	})
	t.Run("array fields keep the array form", func(t *testing.T) {
		require.Contains(t, ddl, `"slots" TIMESTAMP[]`)
	})
	t.Run("explicit type tags are preserved", func(t *testing.T) {
		require.Contains(t, ddl, `"day" date NOT NULL`)
		require.Contains(t, ddl, `"start_time" time NOT NULL`)
		require.Contains(t, ddl, `"tz_at" timestamp with time zone NOT NULL`)
	})
	t.Run("explicit timestamp tag is normalized like the default", func(t *testing.T) {
		require.Contains(t, ddl, `"invoice_at" timestamp NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')`)
	})
	t.Run("no timestamptz column is created", func(t *testing.T) {
		require.NotContains(t, ddl, "timestamptz")
	})
	t.Run("non time defaults and columns are untouched", func(t *testing.T) {
		require.Contains(t, ddl, `"unrelated" VARCHAR NOT NULL DEFAULT current_timestamp`)
	})
}

// TestUTCDialectKeepsBunDefaultTypes documents that the wrapping dialect changes
// behaviour only for absolute instants: the base PostgreSQL dialect still maps
// time.Time to TIMESTAMPTZ when used directly.
func TestUTCDialectKeepsBunDefaultTypes(t *testing.T) {
	ddl := captureCreateTable(t, pgdialect.New(), (*utcDialectModel)(nil))
	require.Contains(t, ddl, `"created_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp`)
}

func TestUTCTimestampDefault(t *testing.T) {
	for _, sqlDefault := range []string{
		"current_timestamp", "CURRENT_TIMESTAMP", "now()", "NOW()",
		"transaction_timestamp()", " statement_timestamp ",
		"current_timestamp(6)", "CURRENT_TIMESTAMP (3)",
		"(now())", "((CURRENT_TIMESTAMP))",
	} {
		require.Equal(t, utcNowDefault, utcTimestampDefault(sqlDefault), sqlDefault)
	}
	for _, sqlDefault := range []string{"", "0", "current_date", "(now() AT TIME ZONE 'UTC')", "true", "'2024-01-01'", "timezone('utc', now())"} {
		require.Equal(t, sqlDefault, utcTimestampDefault(sqlDefault), sqlDefault)
	}
}

func TestConfigureUTCPostgresSession(t *testing.T) {
	newConfig := func(params map[string]string) *pgxpool.Config {
		return &pgxpool.Config{ConnConfig: &pgx.ConnConfig{RuntimeParams: params}}
	}

	t.Run("defaults to UTC", func(t *testing.T) {
		config := newConfig(nil)
		require.NoError(t, ConfigureUTCPostgresSession(config))
		require.Equal(t, "UTC", config.ConnConfig.RuntimeParams["timezone"])
	})
	t.Run("accepts an explicit UTC value", func(t *testing.T) {
		config := newConfig(map[string]string{"timezone": "utc"})
		require.NoError(t, ConfigureUTCPostgresSession(config))
		require.Equal(t, "UTC", config.ConnConfig.RuntimeParams["timezone"])
	})
	t.Run("rejects a non UTC value", func(t *testing.T) {
		config := newConfig(map[string]string{"timezone": "Asia/Shanghai"})
		err := ConfigureUTCPostgresSession(config)
		require.ErrorContains(t, err, `time zone "Asia/Shanghai" is not supported`)
	})
	t.Run("rejects a non UTC value under a differently cased key", func(t *testing.T) {
		config := newConfig(map[string]string{"TimeZone": "Asia/Shanghai"})
		err := ConfigureUTCPostgresSession(config)
		require.ErrorContains(t, err, `time zone "Asia/Shanghai" is not supported`)
	})
	t.Run("normalizes a differently cased UTC key", func(t *testing.T) {
		config := newConfig(map[string]string{"TimeZone": "utc"})
		require.NoError(t, ConfigureUTCPostgresSession(config))
		require.Equal(t, map[string]string{"timezone": "UTC"}, config.ConnConfig.RuntimeParams)
	})
	t.Run("rejects a non UTC value in connection options", func(t *testing.T) {
		config := newConfig(map[string]string{"options": "-c timezone=Asia/Shanghai"})
		err := ConfigureUTCPostgresSession(config)
		require.ErrorContains(t, err, `time zone "Asia/Shanghai"`)
	})
	t.Run("accepts a UTC value in connection options", func(t *testing.T) {
		config := newConfig(map[string]string{"options": "-c timezone=UTC"})
		require.NoError(t, ConfigureUTCPostgresSession(config))
		require.Equal(t, "UTC", config.ConnConfig.RuntimeParams["timezone"])
	})
	t.Run("rejects a missing connection config", func(t *testing.T) {
		require.Error(t, ConfigureUTCPostgresSession(&pgxpool.Config{}))
	})
}

func TestTimestampTypeHelpers(t *testing.T) {
	for _, sqlType := range []string{"TIMESTAMPTZ", "TIMESTAMP WITH TIME ZONE", "TIMESTAMPTZ[]", "timestamp with time zone[]"} {
		require.True(t, isTimestampWithTimeZone(strings.ToUpper(sqlType)), sqlType)
	}
	for _, sqlType := range []string{"TIMESTAMP", "DATE", "TIME", "TIMETZ", "TIMESTAMP[]"} {
		require.False(t, isTimestampWithTimeZone(strings.ToUpper(sqlType)), sqlType)
	}
	require.True(t, isTimestampWithoutTimeZone("TIMESTAMP"))
	require.True(t, isTimestampWithoutTimeZone("TIMESTAMP[]"))
	require.False(t, isTimestampWithoutTimeZone("TIMESTAMPTZ"))
}
