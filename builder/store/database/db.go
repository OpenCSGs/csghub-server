package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"github.com/uptrace/bun/extra/bundebug"
	"github.com/uptrace/bun/extra/bunotel"

	"github.com/uptrace/bun"
)

type DatabaseDialect string

// default database connection shared between different stores
var defaultDB *DB

const (
	DialectPostgres DatabaseDialect = "pg"
	DialectSQLite   DatabaseDialect = "sqlite"
)

// DBConfig config of database
type DBConfig struct {
	// database vendor to use, valid value: pg, sqlite
	Dialect DatabaseDialect `json:"dialect" comment:"database vendor to use, valid value: pg, sqlite"`
	// e.g.: postgresql://starhub:starhub@localhost:5433/starhub?sslmode=disable
	DSN string `json:"dsn" comment:"e.g.: postgresql://starhub:starhub@localhost:5433/starhub?sslmode=disable"`
	// QueryTimeout bounds each Bun Scan or Exec, including connection acquisition.
	// Leave it zero for callers that manage their own operation deadlines.
	QueryTimeout time.Duration `json:"-"`
	// DisableAuditHook prevents this connection from recording automatic audit logs.
	// It is intended for process-local databases that do not own an audit_logs table.
	DisableAuditHook bool `json:"-"`
	// SkipGlobalCredentialKeyInit avoids populating the process-wide storageKeys cache.
	// It is intended for short-lived maintenance commands (such as key rotation) that
	// validate, own, and explicitly zero their own keyring lifecycle.
	SkipGlobalCredentialKeyInit bool `json:"-"`
}

// DB is where all database operation lives
type DB struct {
	// Operator is where database access/write methods implemented
	Operator

	// the underlying *bun.DB
	BunDB *bun.DB

	// pgxPool is the underlying pgx connection pool when the PostgreSQL driver is used.
	// Other services can access it through GetPGXPool.
	pgxPool *pgxpool.Pool
}

// GetPGXPool returns the underlying pgx connection pool when PostgreSQL is in use.
func (db *DB) GetPGXPool() (*pgxpool.Pool, bool) {
	return db.pgxPool, db.pgxPool != nil
}

// Operator is where database access/write methods implemented
// so that we don't have to write the same method on both DB and Transaction.
type Operator struct {
	Core bun.IDB
}

func GetDB() *DB {
	return defaultDB
}

// SetDB changes the default db connection globally
func SetDB(db *DB) {
	defaultDB = db
}

func InitDB(config DBConfig) error {
	bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	defaultDB, err = NewDB(bg, config)
	if err != nil {
		return fmt.Errorf("failed to initialize database error: %w", err)
	}
	return nil
}

// NewDB initializes a DB via config
func NewDB(ctx context.Context, config DBConfig) (db *DB, err error) {
	if !config.SkipGlobalCredentialKeyInit {
		if _, _, keyErr := storageCipher(); keyErr != nil {
			return nil, fmt.Errorf("initialize credential encryption: %w", keyErr)
		}
	}
	db = &DB{}
	var bunDB *bun.DB

	switch config.Dialect {
	case DialectPostgres:
		poolConfig, parseErr := pgxpool.ParseConfig(config.DSN)
		if parseErr != nil {
			return nil, fmt.Errorf("parse database config: %w", parseErr)
		}
		if err := configureAuditPGPool(poolConfig, config.DisableAuditHook); err != nil {
			return nil, err
		}
		if err := ConfigureUTCPostgresSession(poolConfig); err != nil {
			return nil, err
		}
		db.pgxPool, err = pgxpool.NewWithConfig(ctx, poolConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize database error: %w", err)
		}
		bunDB = bun.NewDB(stdlib.OpenDBFromPool(db.pgxPool), newUTCPostgresDialect(), bun.WithDiscardUnknownColumns())
	case DialectSQLite:
		var sqlDB *sql.DB
		sqlDB, err = sql.Open(sqliteshim.ShimName, config.DSN)
		if err != nil {
			err = fmt.Errorf("sql.Open: %w", err)
			return
		}

		// in-memory database is deleted when the connection is closed.
		// we should avoid this.
		// ref: https://www.sqlite.org/inmemorydb.html
		if strings.Contains(config.DSN, ":memory:") ||
			strings.Contains(config.DSN, "mode=memory") {
			sqlDB.SetMaxIdleConns(100)
			sqlDB.SetConnMaxLifetime(0)
		}

		// SQLite allows multiple readers but only a single writer at any one time.
		// If you have multiple connections to the same DB, you will inevitably run into database is locked.
		// This is an unavoidable consequence of sqlite's locking model,
		// and therefore something your application needs to deal with.
		// ref: https://github.com/mattn/go-sqlite3/issues/274#issuecomment-232942571
		//
		// Tip: Don't write through DB and TX at the same time.
		bunDB = bun.NewDB(sqlDB, sqlitedialect.New(), bun.WithDiscardUnknownColumns())
	default:
		err = fmt.Errorf("unknown database dialect %q", config.Dialect)
		return
	}

	bunDB.AddQueryHook(bundebug.NewQueryHook(
		bundebug.FromEnv("DB_DEBUG"),
	))
	bunDB.AddQueryHook(bunotel.NewQueryHook(
		bunotel.WithDBName("csghub"),
	))
	registerDatabaseHooks(bunDB, config.DisableAuditHook)
	if config.QueryTimeout > 0 {
		bunDB.AddQueryHook(queryTimeoutHook(config.QueryTimeout))
	}

	err = bunDB.PingContext(ctx)
	if err != nil {
		err = fmt.Errorf("pinging %s database: %w", config.Dialect, err)
		_ = bunDB.Close()
		if db.pgxPool != nil {
			db.pgxPool.Close()
		}
		return
	}

	db.Operator = Operator{Core: bunDB}
	db.BunDB = bunDB

	db.BunDB.RegisterModel((*RepositoryTag)(nil))
	db.BunDB.RegisterModel((*CollectionRepository)(nil))
	db.BunDB.RegisterModel((*RepositoryStatistics)(nil))
	return
}

// RunInTx runs the function in a transaction.
// If the function returns an error, the transaction is rolled back.
// Otherwise, the transaction is committed.
func (db *DB) RunInTx(ctx context.Context, fn func(ctx context.Context, tx Operator) error) error {
	return db.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		op := Operator{Core: tx}
		return fn(ctx, op)
	})
}

// Close closes the database and prevents new queries from starting.
// Close then waits for all queries that have started processing on the server to finish.
// It is rare to Close a DB,
// as the DB handle is meant to be long-lived and shared between many goroutines.
func (db *DB) Close() error {
	if db == nil {
		return nil
	}

	var err error
	if db.BunDB != nil {
		err = db.BunDB.Close()
	}
	if db.pgxPool != nil {
		db.pgxPool.Close()
	}
	return err
}
