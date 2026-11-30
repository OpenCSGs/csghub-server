package testutil

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

// errSQLMockTransactionScope rejects SQL that escapes the active fixture transaction.
var errSQLMockTransactionScope = errors.New("SQL mock query escaped the active transaction connection")

// sqlMockExternalActorKey identifies explicitly staged independent test operations.
type sqlMockExternalActorKey struct{}

// sqlMockScopes contains only live test-owned pools and is cleared by their cleanup.
var sqlMockScopes sync.Map

// sqlMockTransactionCheck identifies an in-process ownership assertion, never real SQL.
type sqlMockTransactionCheck struct{}

// sqlMockTransactionProbe is intercepted only with the private assertion context.
const sqlMockTransactionProbe = "sqlmock:assert-business-transaction"

// ValidateSQLMockTransaction rejects foreign, inactive and missing business transactions.
// The private driver probe consumes no SQL expectation and opens no external service.
func ValidateSQLMockTransaction(ctx context.Context, db *sql.DB, tx *sql.Tx) error {
	if db == nil || tx == nil {
		return errSQLMockTransactionScope
	}
	scope, ok := sqlMockScopes.Load(db)
	if !ok {
		return errSQLMockTransactionScope
	}
	_, err := tx.ExecContext(context.WithValue(ctx, sqlMockTransactionCheck{}, scope), sqlMockTransactionProbe)
	return err
}

// SQLMockExternalActor marks SQL issued by a test's simulated competing actor.
// Production calls keep their unmarked context; this does not permit a second active transaction.
func SQLMockExternalActor(t testing.TB, ctx context.Context) context.Context {
	t.Helper()
	return context.WithValue(ctx, sqlMockExternalActorKey{}, true)
}

// sqlMockTransactionScope owns one transaction at a time, without simulating PostgreSQL isolation.
type sqlMockTransactionScope struct {
	mu       sync.Mutex
	owner    *sqlMockScopedConn
	ctx      context.Context
	done     chan struct{}
	contract *sqlFixtureContract
}

// lock waits for database/sql's asynchronous cancellation rollback before locking the scope.
// A nil error returns with mu held; the caller must unlock it.
func (s *sqlMockTransactionScope) lock(ctx context.Context, conn *sqlMockScopedConn) error {
	for {
		s.mu.Lock()
		// The owner must finish in-flight calls before database/sql can roll it back.
		if s.owner == nil || s.owner == conn || s.ctx.Err() == nil {
			return nil
		}
		done := s.done
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// acquire holds ownership through driver execution, preventing a concurrent BeginTx.
// A successful caller must release mu after the underlying operation completes.
func (s *sqlMockTransactionScope) acquire(ctx context.Context, conn *sqlMockScopedConn) error {
	if err := s.lock(ctx, conn); err != nil {
		return err
	}
	if s.owner != nil && s.owner != conn && ctx.Value(sqlMockExternalActorKey{}) != true {
		s.mu.Unlock()
		return errSQLMockTransactionScope
	}
	return nil
}

// sqlMockConnector gives each physical sql.DB connection a distinct scope identity.
type sqlMockConnector struct {
	driver driver.Driver
	dsn    string
	scope  sqlMockTransactionScope
}

// Connect wraps a sqlmock connection without opening a network connection.
func (c *sqlMockConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &sqlMockScopedConn{Conn: conn, scope: &c.scope}, nil
}

// Driver returns the underlying mock driver required by database/sql.
func (c *sqlMockConnector) Driver() driver.Driver { return c.driver }

// newGuardedSQLMock shares expectations while preserving physical transaction ownership.
func newGuardedSQLMock(matcher sqlmock.QueryMatcher) (*sql.DB, sqlmock.Sqlmock, error) {
	dsn := "scoped-sqlmock-" + uuid.NewString()
	base, mock, err := sqlmock.NewWithDSN(dsn, sqlmock.QueryMatcherOption(matcher))
	if err != nil {
		return nil, nil, err
	}
	connector := &sqlMockConnector{driver: base.Driver(), dsn: dsn}
	connector.scope.contract, _ = matcher.(*sqlFixtureContract)
	db := sql.OpenDB(connector)
	sqlMockScopes.Store(db, &connector.scope)
	// Open the wrapped connection before releasing sqlmock's initial connection.
	err = db.PingContext(context.Background())
	mock.ExpectClose()
	closeErr := base.Close()
	if err != nil || closeErr != nil {
		sqlMockScopes.Delete(db)
		_ = db.Close()
		return nil, nil, errors.Join(err, closeErr)
	}
	return db, mock, nil
}

// sqlMockScopedConn enforces transaction affinity before any expectation is consumed.
type sqlMockScopedConn struct {
	driver.Conn
	scope *sqlMockTransactionScope
}

// ResetSession keeps an otherwise healthy in-memory connection reusable after cancellation.
// SQLmock has no server session state to reset; transaction ownership is released by Rollback.
func (c *sqlMockScopedConn) ResetSession(ctx context.Context) error {
	return ctx.Err()
}

// IsValid prevents database/sql from discarding the only mock connection after cancellation.
// Driver errors still take the normal ErrBadConn path, and explicit Close remains unchanged.
func (c *sqlMockScopedConn) IsValid() bool { return true }

// Begin routes legacy transaction starts through the same ownership check.
func (c *sqlMockScopedConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx rejects unrelated concurrent transactions on a single ordered fixture.
func (c *sqlMockScopedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.scope.lock(ctx, nil); err != nil {
		return nil, err
	}
	defer c.scope.mu.Unlock()
	if c.scope.owner != nil {
		return nil, errSQLMockTransactionScope
	}
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.scope.owner = c
	c.scope.ctx = ctx
	c.scope.done = make(chan struct{})
	return &sqlMockScopedTx{Tx: tx, conn: c}, nil
}

// ExecContext rejects an out-of-transaction write while its business transaction is active.
func (c *sqlMockScopedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return scopedSQLCall(c, ctx, args, func() (driver.Result, error) {
		if expected := ctx.Value(sqlMockTransactionCheck{}); expected != nil && query == sqlMockTransactionProbe {
			if expected != c.scope || c.scope.owner != c {
				return nil, errSQLMockTransactionScope
			}
			return driver.RowsAffected(0), nil
		}
		return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	})
}

// QueryContext applies the same scope check to reads and INSERT ... RETURNING.
func (c *sqlMockScopedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return scopedSQLCall(c, ctx, args, func() (driver.Rows, error) {
		return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	})
}

// scopedSQLCall keeps affinity, argument validation and fixture publication in one critical section.
func scopedSQLCall[T any](c *sqlMockScopedConn, ctx context.Context, args []driver.NamedValue, run func() (T, error)) (result T, err error) {
	if err = c.scope.acquire(ctx, c); err != nil {
		return result, err
	}
	defer c.scope.mu.Unlock()
	if contract := c.scope.contract; contract != nil {
		contract.beginCall(args)
		defer func() {
			if finishErr := contract.finishCall(); finishErr != nil {
				err = errors.Join(err, finishErr)
			}
		}()
	}
	return run()
}

// Prepare routes legacy preparation through the scoped context implementation.
func (c *sqlMockScopedConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// PrepareContext keeps statements prepared before a transaction subject to affinity checks.
func (c *sqlMockScopedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.scope.acquire(ctx, c); err != nil {
		return nil, err
	}
	defer c.scope.mu.Unlock()
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &sqlMockScopedStmt{Stmt: stmt, conn: c}, nil
}

// Ping preserves optional sqlmock ping expectations on the wrapped connection.
func (c *sqlMockScopedConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}

// sqlMockScopedTx releases ownership only after Commit or Rollback returns.
type sqlMockScopedTx struct {
	driver.Tx
	conn *sqlMockScopedConn
}

// finish releases fixture ownership even when transaction finalization reports failure.
func (t *sqlMockScopedTx) finish() {
	t.conn.scope.mu.Lock()
	defer t.conn.scope.mu.Unlock()
	t.conn.scope.owner = nil
	close(t.conn.scope.done)
	t.conn.scope.done = nil
	t.conn.scope.ctx = nil
}

// Commit preserves the mock result and releases the connection for subsequent operations.
func (t *sqlMockScopedTx) Commit() error {
	defer t.finish()
	return t.Tx.Commit()
}

// Rollback preserves the mock result and releases the connection for subsequent operations.
func (t *sqlMockScopedTx) Rollback() error {
	defer t.finish()
	return t.Tx.Rollback()
}

// sqlMockScopedStmt prevents a previously prepared statement from bypassing scope checks.
type sqlMockScopedStmt struct {
	driver.Stmt
	conn *sqlMockScopedConn
}

// Exec checks transaction ownership for the legacy statement interface.
func (s *sqlMockScopedStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), namedSQLMockArguments(args))
}

// Query checks transaction ownership for the legacy statement interface.
func (s *sqlMockScopedStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), namedSQLMockArguments(args))
}

// namedSQLMockArguments preserves positional arguments for legacy statement callers.
func namedSQLMockArguments(args []driver.Value) []driver.NamedValue {
	named := make([]driver.NamedValue, len(args))
	for i, value := range args {
		named[i] = driver.NamedValue{Ordinal: i + 1, Value: value}
	}
	return named
}

// ExecContext preserves cancellation and scoped actors for prepared writes.
func (s *sqlMockScopedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return scopedSQLCall(s.conn, ctx, args, func() (driver.Result, error) {
		return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	})
}

// QueryContext preserves cancellation and scoped actors for prepared reads.
func (s *sqlMockScopedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return scopedSQLCall(s.conn, ctx, args, func() (driver.Rows, error) {
		return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	})
}
