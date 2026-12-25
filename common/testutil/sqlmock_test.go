package testutil

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

// blockingSQLMockConn pauses inside a driver call to expose affinity check/execute gaps.
type blockingSQLMockConn struct {
	driver.Conn
	entered chan struct{}
	release chan struct{}
	begin   chan struct{}
}

// ExecContext reports driver entry before waiting for an explicit release.
func (c *blockingSQLMockConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	close(c.entered)
	<-c.release
	return driver.RowsAffected(1), nil
}

// QueryContext exposes the same controlled driver boundary for reads.
func (c *blockingSQLMockConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	_, err := c.ExecContext(ctx, query, args)
	return nil, err
}

// BeginTx records whether a competing transaction reaches the underlying driver.
func (c *blockingSQLMockConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	close(c.begin)
	return inertSQLMockTx{}, nil
}

// inertSQLMockTx supplies transaction finalization without additional driver work.
type inertSQLMockTx struct{}

// Commit completes the controlled transaction.
func (inertSQLMockTx) Commit() error { return nil }

// Rollback completes the controlled transaction.
func (inertSQLMockTx) Rollback() error { return nil }

// blockingSQLMockStmt reuses the driver's barriers for prepared statements.
type blockingSQLMockStmt struct {
	driver.Stmt
	*blockingSQLMockConn
}

// ExecContext pauses prepared writes at the same driver boundary.
func (s *blockingSQLMockStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.blockingSQLMockConn.ExecContext(ctx, "UPDATE values", args)
}

// QueryContext pauses prepared reads at the same driver boundary.
func (s *blockingSQLMockStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.blockingSQLMockConn.QueryContext(ctx, "SELECT values", args)
}

// TestSQLMockDriverCallOwnsScopeUntilCompletion prevents BeginTx from overtaking admitted SQL.
func TestSQLMockDriverCallOwnsScopeUntilCompletion(t *testing.T) {
	for _, operation := range []string{"exec", "query", "prepared exec", "prepared query"} {
		t.Run(operation, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			scope := &sqlMockTransactionScope{}
			underlying := &blockingSQLMockConn{entered: make(chan struct{}), release: make(chan struct{}), begin: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(underlying.release) }) }
			defer release()
			conn := &sqlMockScopedConn{Conn: underlying, scope: scope}
			stmt := &sqlMockScopedStmt{Stmt: &blockingSQLMockStmt{blockingSQLMockConn: underlying}, conn: conn}
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "exec":
					_, err = conn.ExecContext(ctx, "UPDATE values", nil)
				case "query":
					_, err = conn.QueryContext(ctx, "SELECT values", nil)
				case "prepared exec":
					_, err = stmt.ExecContext(ctx, nil)
				case "prepared query":
					_, err = stmt.QueryContext(ctx, nil)
				}
				done <- err
			}()
			select {
			case <-underlying.entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// This assertion deterministically fails if checking and delegation are separate.
			unlocked := scope.mu.TryLock()
			if unlocked {
				scope.mu.Unlock()
			}
			require.False(t, unlocked, "the scope must stay locked while SQL is inside the driver")
			competing := &sqlMockScopedConn{Conn: underlying, scope: scope}
			begun := make(chan error, 1)
			go func() {
				tx, err := competing.BeginTx(ctx, driver.TxOptions{})
				if err == nil {
					err = tx.Rollback()
				}
				begun <- err
			}()
			release()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case err := <-begun:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.Eventually(t, func() bool {
				select {
				case <-underlying.begin:
					return true
				default:
					return false
				}
			}, time.Second, time.Millisecond)
		})
	}
}

// TestSQLFixtureRejectedArgumentsDoNotAdvance preserves bindings after rejected driver calls.
func TestSQLFixtureRejectedArgumentsDoNotAdvance(t *testing.T) {
	for _, unordered := range []bool{false, true} {
		for _, exec := range []bool{false, true} {
			t.Run(fmt.Sprintf("unordered=%t/exec=%t", unordered, exec), func(t *testing.T) {
				const recorded = "872e9426-f136-4c51-a16c-9f7676e2f8a7"
				const owner = "f77533e5-7a28-450f-be3d-f6c6376f8995"
				const outsider = "210339b2-0bfe-486b-9d16-b21a526a4325"
				one := storeSQLFixtureStep{Unordered: unordered, SQL: "SELECT '{{uuid4}}', $1", Args: []driver.Value{"one"}, Bindings: []sqlFixtureBinding{{Kind: "uuid4", Value: recorded}}, Columns: []string{"owner"}, Rows: [][]driver.Value{{recorded}}}
				if exec {
					one.SQL = "UPDATE owners SET active = $1 WHERE id = '{{uuid4}}'"
					affected := int64(1)
					one.Affected = &affected
				}
				two := one
				two.Args = []driver.Value{"two"}
				steps := []storeSQLFixtureStep{one, two}
				if unordered {
					steps[0], steps[1] = two, one
				}
				source, err := json.Marshal(map[string]map[string][]storeSQLFixtureStep{t.Name(): {"default": steps}})
				require.NoError(t, err)
				db := NewSQLFixtures(string(source)).NewBunDB(t)
				run := func(id string, args ...any) error {
					query := strings.ReplaceAll(one.SQL, "{{uuid4}}", id)
					if exec {
						result, err := db.DB.ExecContext(t.Context(), query, args...)
						if err != nil {
							return err
						}
						n, err := result.RowsAffected()
						require.EqualValues(t, 1, n)
						return err
					}
					var value string
					err := db.DB.QueryRowContext(t.Context(), query, args...).Scan(&value)
					if err == nil {
						require.Equal(t, id, value)
					}
					return err
				}
				// SQL matches but missing, extra and wrong parameters must leave the slot intact.
				require.Error(t, run(outsider))
				require.Error(t, run(outsider, "one", "extra"))
				require.Error(t, run(outsider, "wrong"))
				require.NoError(t, run(owner, "one"))
				if unordered {
					// sqlmock deliberately hides individual candidate mismatch errors in this mode.
					require.Error(t, run(outsider, "two"))
				} else {
					require.ErrorContains(t, run(outsider, "two"), "uuid4 identifier changed")
				}
				require.NoError(t, run(owner, "two"))
			})
		}
	}
}

// TestSQLFixtureRejectedGroupProbe preserves group membership after unexpected arguments.
func TestSQLFixtureRejectedGroupProbe(t *testing.T) {
	step := storeSQLFixtureStep{Group: "reads", SQL: "SELECT 1", Columns: []string{"value"}, Rows: [][]driver.Value{{int64(1)}}}
	source, err := json.Marshal(map[string]map[string][]storeSQLFixtureStep{t.Name(): {"default": {step}}})
	require.NoError(t, err)
	db := NewSQLFixtures(string(source)).NewBunDB(t)
	var value int
	require.Error(t, db.DB.QueryRowContext(t.Context(), "SELECT 1", "unexpected").Scan(&value))
	require.NoError(t, db.DB.QueryRowContext(t.Context(), "SELECT 1").Scan(&value))
	require.Equal(t, 1, value)
}

// TestSQLFixtureSparseIdentityBinding keeps non-identity placeholders independent.
func TestSQLFixtureSparseIdentityBinding(t *testing.T) {
	second := 1
	contract := &sqlFixtureContract{values: make(map[string]string)}
	step := storeSQLFixtureStep{SQL: "SELECT '{{timestamp}}', '{{uuid4}}'", Bindings: []sqlFixtureBinding{{Kind: "uuid4", Value: "owner", Slot: &second}}}
	const owner = "f77533e5-7a28-450f-be3d-f6c6376f8995"
	require.NoError(t, contract.bind(step, "SELECT '2026-11-15 10:00:00', '"+owner+"'"))
	require.NoError(t, contract.bind(step, "SELECT '2026-11-16 10:00:00', '"+owner+"'"))
	require.ErrorContains(t, contract.bind(step, "SELECT '2026-11-16 10:00:00', '210339b2-0bfe-486b-9d16-b21a526a4325'"), "identifier changed")
	require.Equal(t, map[string]string{"string:owner": owner}, contract.values)
}

// TestSQLMockTupleJobsRequireBusinessTransaction rejects foreign and finalized transactions.
func TestSQLMockTupleJobsRequireBusinessTransaction(t *testing.T) {
	db, mock := NewMockBunDB(t)
	other, otherMock := NewMockBunDB(t)
	mock.ExpectBegin()
	mock.ExpectCommit()
	otherMock.ExpectBegin()
	otherMock.ExpectRollback()
	tx, err := db.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	foreign, err := other.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	jobs := SQLMockTupleJobs{DB: db}
	require.ErrorIs(t, jobs.InsertRebacTupleJobsTx(t.Context(), nil, nil), errSQLMockTransactionScope)
	require.ErrorIs(t, jobs.InsertRebacTupleJobsTx(t.Context(), foreign, nil), errSQLMockTransactionScope)
	require.ErrorIs(t, (SQLMockTupleJobs{}).InsertRebacTupleJobsTx(t.Context(), tx, nil), errSQLMockTransactionScope)
	require.NoError(t, jobs.InsertRebacTupleJobsTx(t.Context(), tx, []types.RebacTuple{{Source: "test"}}))
	require.NoError(t, tx.Commit())
	require.ErrorIs(t, jobs.InsertRebacTupleJobsTx(t.Context(), tx, nil), sql.ErrTxDone)
	require.NoError(t, foreign.Rollback())
}

// TestSQLFixtureAlternateBindings verifies exact alternatives retain their runtime bindings.
func TestSQLFixtureAlternateBindings(t *testing.T) {
	for _, order := range []string{"1, 3", "3, 1"} {
		t.Run(order, func(t *testing.T) {
			const recorded = "872e9426-f136-4c51-a16c-9f7676e2f8a7"
			const actual = "f77533e5-7a28-450f-be3d-f6c6376f8995"
			step := storeSQLFixtureStep{
				SQL:        "SELECT owner FROM resources WHERE owner = '{{uuid4}}' AND id IN (1, 3)",
				Alternates: []string{"SELECT owner FROM resources WHERE owner = '{{uuid4}}' AND id IN (3, 1)"},
				Bindings:   []sqlFixtureBinding{{Kind: "uuid4", Value: recorded}},
				Columns:    []string{"owner"},
				Rows:       [][]driver.Value{{recorded}},
			}
			source, err := json.Marshal(map[string]map[string][]storeSQLFixtureStep{
				t.Name(): {"default": {step}},
			})
			require.NoError(t, err)
			db := NewSQLFixtures(string(source)).NewBunDB(t)
			var owner string
			// Different IDs must remain invalid even when an alternative is configured.
			err = db.NewRaw("SELECT owner FROM resources WHERE owner = ? AND id IN (1, 4)", actual).Scan(t.Context(), &owner)
			require.ErrorContains(t, err, "could not match actual sql")
			err = db.NewRaw("SELECT owner FROM resources WHERE owner = ? AND id IN ("+order+")", actual).Scan(t.Context(), &owner)
			require.NoError(t, err)
			require.Equal(t, actual, owner)
		})
	}
}

// TestSQLFixtureUUIDIdentityCannotChange rejects identity drift without consuming a valid query slot.
func TestSQLFixtureUUIDIdentityCannotChange(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		name := "ordered"
		group := ""
		if grouped {
			name, group = "independent group", "owner"
		}
		t.Run(name, func(t *testing.T) {
			const recorded = "872e9426-f136-4c51-a16c-9f7676e2f8a7"
			const owner = "f77533e5-7a28-450f-be3d-f6c6376f8995"
			const outsider = "210339b2-0bfe-486b-9d16-b21a526a4325"
			steps := []storeSQLFixtureStep{
				{SQL: "SELECT '{{uuid4}}' AS owner", Bindings: []sqlFixtureBinding{{Kind: "uuid4", Value: recorded}}, Columns: []string{"owner"}, Rows: [][]driver.Value{{recorded}}},
				{Group: group, SQL: "SELECT owner FROM resources WHERE owner = '{{uuid4}}'", Bindings: []sqlFixtureBinding{{Kind: "uuid4", Value: recorded}}, Columns: []string{"owner"}, Rows: [][]driver.Value{{recorded}}},
			}
			source, err := json.Marshal(map[string]map[string][]storeSQLFixtureStep{t.Name(): {"default": steps}})
			require.NoError(t, err)
			db := NewSQLFixtures(string(source)).NewBunDB(t)
			var result string
			require.NoError(t, db.NewRaw("SELECT ? AS owner", owner).Scan(t.Context(), &result))
			err = db.NewRaw("SELECT owner FROM resources WHERE owner = ?", outsider).Scan(t.Context(), &result)
			require.ErrorContains(t, err, "uuid4 identifier changed")
			require.NoError(t, db.NewRaw("SELECT owner FROM resources WHERE owner = ?", owner).Scan(t.Context(), &result))
			require.Equal(t, owner, result)
		})
	}
}

// TestSQLFixtureBindingFailureIsAtomic keeps earlier captures intact when a later identity is invalid.
func TestSQLFixtureBindingFailureIsAtomic(t *testing.T) {
	const owner = "f77533e5-7a28-450f-be3d-f6c6376f8995"
	contract := &sqlFixtureContract{values: map[string]string{"string:owner": owner}}
	step := storeSQLFixtureStep{SQL: "SELECT '{{date}}', '{{uuid4}}'", Bindings: []sqlFixtureBinding{{Kind: "date", Value: "day"}, {Kind: "uuid4", Value: "owner"}}}
	err := contract.bind(step, "SELECT '2026-11-14', '210339b2-0bfe-486b-9d16-b21a526a4325'")
	require.ErrorContains(t, err, "uuid4 identifier changed")
	require.Equal(t, map[string]string{"string:owner": owner}, contract.values)
	step.SQL = "SELECT '{{uuid4}}', '{{uuid4}}'"
	step.Bindings = []sqlFixtureBinding{{Kind: "uuid4", Value: "new-owner"}, {Kind: "uuid4", Value: "new-owner"}}
	err = contract.bind(step, "SELECT '"+owner+"', '210339b2-0bfe-486b-9d16-b21a526a4325'")
	require.ErrorContains(t, err, "uuid4 identifier changed")
	require.Equal(t, map[string]string{"string:owner": owner}, contract.values)
}

// TestSQLMockTransactionAffinity rejects escaped reads, writes and a second transaction.
func TestSQLMockTransactionAffinity(t *testing.T) {
	for _, finish := range []string{"commit", "rollback", "failed commit"} {
		t.Run(finish, func(t *testing.T) {
			db, mock := NewMockBunDB(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE fixture_values SET value = 1").WillReturnResult(sqlmock.NewResult(0, 1))
			failure := errors.New("commit failed")
			if finish == "rollback" {
				mock.ExpectRollback()
			} else if finish == "failed commit" {
				mock.ExpectCommit().WillReturnError(failure)
			} else {
				mock.ExpectCommit()
			}
			mock.ExpectQuery("SELECT 1").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1))
			tx, err := db.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			_, err = db.ExecContext(t.Context(), "UPDATE fixture_values SET value = 1")
			require.ErrorIs(t, err, errSQLMockTransactionScope)
			var value int
			err = db.NewRaw("SELECT 1").Scan(t.Context(), &value)
			require.ErrorIs(t, err, errSQLMockTransactionScope)
			_, err = db.BeginTx(t.Context(), nil)
			require.ErrorIs(t, err, errSQLMockTransactionScope)
			_, err = tx.ExecContext(t.Context(), "UPDATE fixture_values SET value = 1")
			require.NoError(t, err)
			if finish == "rollback" {
				require.NoError(t, tx.Rollback())
			} else if finish == "failed commit" {
				require.ErrorIs(t, tx.Commit(), failure)
			} else {
				require.NoError(t, tx.Commit())
			}
			require.NoError(t, db.NewRaw("SELECT 1").Scan(t.Context(), &value))
			require.Equal(t, 1, value)
		})
	}
}

// TestSQLMockPreparedStatementCannotEscapeTransaction preserves ownership for pre-created statements.
func TestSQLMockPreparedStatementCannotEscapeTransaction(t *testing.T) {
	db, mock := NewMockBunDB(t)
	const query = "UPDATE fixture_values SET value = 1"
	mock.ExpectPrepare(query).WillBeClosed()
	mock.ExpectBegin()
	mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectRollback()
	stmt, err := db.DB.PrepareContext(t.Context(), query)
	require.NoError(t, err)
	defer stmt.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	_, err = stmt.ExecContext(t.Context())
	require.ErrorIs(t, err, errSQLMockTransactionScope)
	_, err = tx.ExecContext(t.Context(), query)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
}

// TestSQLMockCredentialEnvironmentIsolation pins fixture keys and restores the caller's valid key.
func TestSQLMockCredentialEnvironmentIsolation(t *testing.T) {
	const (
		keyVar   = "OPENCSG_CREDENTIAL_MASTER_KEY_BASE64"
		keyIDVar = "OPENCSG_CREDENTIAL_MASTER_KEY_ID"
		prevVar  = "OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS"
	)
	external := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	t.Setenv(keyVar, external)
	t.Setenv(keyIDVar, "v2")
	t.Setenv(prevVar, "v1:"+SQLFixtureCredentialMasterKey)
	t.Run("fixture", func(t *testing.T) {
		_, _ = NewMockBunDB(t)
		require.Equal(t, SQLFixtureCredentialMasterKey, os.Getenv(keyVar))
		require.Equal(t, config.DefaultCredentialMasterKeyID, os.Getenv(keyIDVar))
		require.Empty(t, os.Getenv(prevVar))
		cfg, err := config.LoadConfig()
		require.NoError(t, err)
		require.Equal(t, SQLFixtureCredentialMasterKey, cfg.Credential.MasterKeyBase64)
	})
	require.Equal(t, external, os.Getenv(keyVar))
	require.Equal(t, "v2", os.Getenv(keyIDVar))
	require.Equal(t, "v1:"+SQLFixtureCredentialMasterKey, os.Getenv(prevVar))
}

// TestSQLMockCanceledTransactionAllowsRetry waits for automatic rollback before a fresh attempt.
func TestSQLMockCanceledTransactionAllowsRetry(t *testing.T) {
	db, mock := NewMockBunDB(t)
	mock.ExpectBegin()
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectCommit()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	aborted, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	cancel()
	retry, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, retry.Commit())
	require.ErrorIs(t, aborted.Rollback(), sql.ErrTxDone)
}

// TestSQLMockBeginFailureDoesNotRetainOwnership permits normal queries after a failed begin.
func TestSQLMockBeginFailureDoesNotRetainOwnership(t *testing.T) {
	db, mock := NewMockBunDB(t)
	failure := errors.New("begin failed")
	mock.ExpectBegin().WillReturnError(failure)
	mock.ExpectQuery("SELECT 1").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1))
	_, err := db.BeginTx(t.Context(), nil)
	require.ErrorIs(t, err, failure)
	var value int
	require.NoError(t, db.NewRaw("SELECT 1").Scan(t.Context(), &value))
	require.Equal(t, 1, value)
}

// TestSQLMockExternalActorIsExplicit permits only a deliberately marked competing test operation.
func TestSQLMockExternalActorIsExplicit(t *testing.T) {
	db, mock := NewMockBunDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE resources SET deleted = TRUE").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE resources SET checked = TRUE").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectRollback()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), "UPDATE resources SET deleted = TRUE")
	require.ErrorIs(t, err, errSQLMockTransactionScope)
	_, err = db.ExecContext(SQLMockExternalActor(t, t.Context()), "UPDATE resources SET deleted = TRUE")
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), "UPDATE resources SET checked = TRUE")
	require.ErrorIs(t, err, errSQLMockTransactionScope)
	_, err = tx.ExecContext(t.Context(), "UPDATE resources SET checked = TRUE")
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
}

// TestSharedSQLFixturesPreserveContracts checks every decoded field against the inline format.
func TestSharedSQLFixturesPreserveContracts(t *testing.T) {
	const inline = `[
{"tx":"begin"},
{"sql":"SELECT '{{uuid4}}' AS owner","columns":["owner"],"rows":[["recorded"]],"bindings":[{"kind":"uuid4","value":"recorded"}],"alternates":["SELECT owner"],"group":"owners"},
{"sql":"UPDATE owners SET active = $1","args":[true],"affected":1,"error":"failed","pg_error":{"code":"23505","constraint":"owner_key"}},
{"tx":"rollback"}
]`
	shared := strings.Replace(inline, `"sql":"SELECT '{{uuid4}}' AS owner"`, `"sql_ref":"owner"`, 1)
	shared = strings.Replace(shared, `"columns":["owner"]`, `"columns_ref":"owners"`, 1)
	legacy := NewSQLFixtures(`{"contract":{"default":` + inline + `}}`)
	fixtures := NewSharedSQLFixtures(SQLFixtureDefinitions{
		Queries: map[string]string{"owner": "SELECT '{{uuid4}}' AS owner"},
		Columns: map[string][]string{"owners": {"owner"}},
		Tests:   map[string]map[string]string{"contract": {"default": shared}},
	})
	want, err := legacy.steps("contract", "ce")
	require.NoError(t, err)
	got, err := fixtures.steps("contract", "ce")
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// TestSharedSQLFixturesSelectOnlyRequestedEdition keeps unused malformed JSON out of the loading path.
func TestSharedSQLFixturesSelectOnlyRequestedEdition(t *testing.T) {
	fixtures := NewSharedSQLFixtures(SQLFixtureDefinitions{
		Tests: map[string]map[string]string{
			"selected": {"default": `[{"sql":"SELECT 1"}]`, "ee": `[{"sql":"SELECT 2"}]`, "unused": `invalid JSON`},
			"unused":   {"default": `invalid JSON`},
		},
	})
	for _, tc := range []struct{ edition, query string }{{"ce", "SELECT 1"}, {"ee", "SELECT 2"}, {"saas", "SELECT 1"}} {
		steps, err := fixtures.steps("selected", tc.edition)
		require.NoError(t, err)
		require.Equal(t, tc.query, steps[0].SQL)
	}
	_, err := fixtures.steps("selected", "unused")
	require.Error(t, err)
	_, err = fixtures.steps("missing", "ce")
	require.ErrorContains(t, err, "missing SQL fixture")
	_, err = NewSQLFixtures(`invalid JSON`).steps("selected", "ce")
	require.Error(t, err)
}

// TestSharedSQLFixturesOwnMutableState prevents caller edits and concurrent loads from sharing slices or maps.
func TestSharedSQLFixturesOwnMutableState(t *testing.T) {
	const source = `[{"sql_ref":"query","columns_ref":"values","rows":[[{"float":1}]],"args":[{"bytes":"YQ=="}],"bindings":[{"kind":"uuid4","value":"owner"}],"alternates":["SELECT 2"],"pg_error":{"code":"23505"}}]`
	definitions := SQLFixtureDefinitions{
		Queries: map[string]string{"query": "SELECT 1"},
		Columns: map[string][]string{"values": {"value"}},
		Tests:   map[string]map[string]string{"selected": {"default": source}},
	}
	fixtures := NewSharedSQLFixtures(definitions)
	definitions.Queries["query"] = "SELECT changed"
	definitions.Columns["values"][0] = "changed"
	definitions.Tests["selected"]["default"] = "invalid JSON"
	definitions.Tests["selected"] = nil

	// Each goroutine mutates all mutable payload types in its own decoded steps.
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			steps, err := fixtures.steps("selected", "ce")
			if err == nil {
				steps[0].Columns[0] = "changed"
				steps[0].Rows[0][0].(map[string]any)["float"] = json.Number("2")
				steps[0].Args[0].(map[string]any)["bytes"] = "Yg=="
				steps[0].Bindings[0].Value = "changed"
				steps[0].Alternates[0] = "SELECT changed"
				steps[0].PGError["code"] = "changed"
			}
			results <- err
		}()
	}
	for range cap(results) {
		require.NoError(t, <-results)
	}
	steps, err := fixtures.steps("selected", "ce")
	require.NoError(t, err)
	step := steps[0]
	require.Equal(t, "SELECT 1", step.SQL)
	require.Equal(t, []string{"value"}, step.Columns)
	require.Equal(t, json.Number("1"), step.Rows[0][0].(map[string]any)["float"])
	require.Equal(t, "YQ==", step.Args[0].(map[string]any)["bytes"])
	require.Equal(t, "owner", step.Bindings[0].Value)
	require.Equal(t, []string{"SELECT 2"}, step.Alternates)
	require.Equal(t, "23505", step.PGError["code"])
}

// TestSharedSQLFixturesRejectInvalidReferences forbids missing definitions and ambiguous expectations.
func TestSharedSQLFixturesRejectInvalidReferences(t *testing.T) {
	for _, source := range []string{
		`[{"sql_ref":"missing"}]`,
		`[{"sql_ref":"blank"}]`,
		`[{"sql_ref":"query","sql":"SELECT 2"}]`,
		`[{"columns_ref":"missing"}]`,
		`[{"columns_ref":"empty"}]`,
		`[{"columns_ref":"values","columns":[]}]`,
	} {
		fixtures := NewSharedSQLFixtures(SQLFixtureDefinitions{
			Queries: map[string]string{"query": "SELECT 1", "blank": " "},
			Columns: map[string][]string{"values": {"value"}, "empty": {}},
			Tests:   map[string]map[string]string{"selected": {"default": source}},
		})
		_, err := fixtures.steps("selected", "ce")
		require.ErrorContains(t, err, "reference")
	}
	for _, source := range []string{`[{"sql_ref":"query"}]`, `[{"columns_ref":"values"}]`} {
		_, err := NewSQLFixtures(`{"selected":{"default":`+source+`}}`).steps("selected", "ce")
		require.ErrorContains(t, err, "requires shared definitions")
	}
}

// TestSharedSQLFixturesRetainSQLIdentityAndTransactionChecks exercises the original strict execution path.
func TestSharedSQLFixturesRetainSQLIdentityAndTransactionChecks(t *testing.T) {
	const recorded = "872e9426-f136-4c51-a16c-9f7676e2f8a7"
	source := strings.ReplaceAll(`[
{"tx":"begin"},
{"sql_ref":"capture","columns_ref":"owners","rows":[["RECORDED"]],"bindings":[{"kind":"uuid4","value":"RECORDED"}]},
{"sql_ref":"read","columns_ref":"owners","rows":[["RECORDED"]],"bindings":[{"kind":"uuid4","value":"RECORDED"}]},
{"tx":"commit"}
]`, "RECORDED", recorded)
	fixtures := NewSharedSQLFixtures(SQLFixtureDefinitions{
		Queries: map[string]string{"capture": "SELECT '{{uuid4}}' AS owner", "read": "SELECT owner FROM owners WHERE owner = '{{uuid4}}'"},
		Columns: map[string][]string{"owners": {"owner"}},
		Tests:   map[string]map[string]string{t.Name() + "/first": {"default": source}, t.Name() + "/second": {"default": source}},
	})
	for i, owner := range []string{"f77533e5-7a28-450f-be3d-f6c6376f8995", "210339b2-0bfe-486b-9d16-b21a526a4325"} {
		t.Run([]string{"first", "second"}[i], func(t *testing.T) {
			db := fixtures.NewBunDB(t)
			tx, err := db.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			var got string
			err = db.NewRaw("SELECT ? AS owner", owner).Scan(t.Context(), &got)
			require.ErrorIs(t, err, errSQLMockTransactionScope)
			require.NoError(t, tx.NewRaw("SELECT ? AS owner", owner).Scan(t.Context(), &got))
			require.Equal(t, owner, got)
			err = tx.NewRaw("SELECT owner FROM other_owners WHERE owner = ?", owner).Scan(t.Context(), &got)
			require.ErrorContains(t, err, "could not match actual sql")
			err = tx.NewRaw("SELECT owner FROM owners WHERE owner = ?", recorded).Scan(t.Context(), &got)
			require.ErrorContains(t, err, "uuid4 identifier changed")
			require.NoError(t, tx.NewRaw("SELECT owner FROM owners WHERE owner = ?", owner).Scan(t.Context(), &got))
			require.Equal(t, owner, got)
			require.NoError(t, tx.Commit())
		})
	}
}

// TestSQLFixtureCasesOwnState gives each selected scenario a fresh UUID counter and capture state.
func TestSQLFixtureCasesOwnState(t *testing.T) {
	fixtures := NewSharedSQLFixtures(SQLFixtureDefinitions{Tests: map[string]map[string]string{
		t.Name() + "/first":       {"default": `[]`},
		t.Name() + "/second_case": {"default": `[]`},
	}})
	fixtures.RunCases(t, func(t *testing.T) []SQLFixtureCase {
		next := NewSQLFixtureUUID(t.Name())
		count := 0
		check := func() {
			require.Zero(t, count, "a sibling must not have mutated this case")
			require.Equal(t, NewSQLFixtureUUID(t.Name())(), next())
			count++
		}
		cases := []SQLFixtureCase{{Name: "first", Run: check}, {Name: "second case", Run: check}}
		switch os.Getenv("CSGHUB_SQLMOCK_MANIFEST_PROBE") {
		case "missing":
			cases = cases[:1]
		case "extra":
			cases = append(cases, SQLFixtureCase{Name: "extra", Run: check})
		case "duplicate":
			cases = append(cases, cases[0])
		}
		return cases
	})
}

// TestSQLFixtureCasesRejectManifestDrift proves that omitted, extra and duplicate scenarios fail closed.
func TestSQLFixtureCasesRejectManifestDrift(t *testing.T) {
	for _, mode := range []string{"missing", "extra", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := sqlFixtureSubtestContext(t)
			defer cancel()
			cmd := sqlFixtureSubtestCommand(ctx, "TestSQLFixtureCasesOwnState/second_case")
			cmd.Env = append(os.Environ(), "CSGHUB_SQLMOCK_MANIFEST_PROBE="+mode)
			output, err := cmd.CombinedOutput()
			require.Error(t, err, "an invalid scenario manifest must fail the selected test")
			require.Contains(t, string(output), "TestSQLFixtureCasesOwnState/second_case")
			if mode == "duplicate" {
				require.Contains(t, string(output), "duplicate subtest")
			} else {
				require.Contains(t, string(output), "subtest fixture manifest differs")
			}
		})
	}
}

// TestSQLFixtureCasesSelectedSubtest proves selection does not execute a preceding scenario.
func TestSQLFixtureCasesSelectedSubtest(t *testing.T) {
	ctx, cancel := sqlFixtureSubtestContext(t)
	defer cancel()
	cmd := sqlFixtureSubtestCommand(ctx, "TestSQLFixtureCasesOwnState/second_case")
	output, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: TestSQLFixtureCasesOwnState/second_case")
	require.NotContains(t, string(output), "=== RUN   TestSQLFixtureCasesOwnState/first")
}

// TestSQLMockCanceledTransactionReusesConnection forces asynchronous cancellation rollback.
// A single-connection pool makes retry wait for rollback instead of racing a second connection.
func TestSQLMockCanceledTransactionReusesConnection(t *testing.T) {
	db, mock := NewMockBunDB(t)
	db.DB.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	mock.ExpectBegin()
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectCommit()
	tx, err := db.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	cancel()

	retryCtx, stopRetry := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopRetry()
	retry, err := db.DB.BeginTx(retryCtx, nil)
	require.NoError(t, err, "retry must reuse the mock pool after cancellation rollback")
	require.ErrorIs(t, tx.Commit(), sql.ErrTxDone)
	require.NoError(t, ValidateSQLMockTransaction(retryCtx, db.DB, retry))
	require.NoError(t, retry.Commit())
}

// TestSQLMockCancellationUnblocksConcurrentRetry starts retry while the canceled transaction still owns the only connection.
func TestSQLMockCancellationUnblocksConcurrentRetry(t *testing.T) {
	db, mock := NewMockBunDB(t)
	db.DB.SetMaxOpenConns(1)
	mock.ExpectBegin()
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectCommit()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	original, err := db.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	retryCtx, cancelRetry := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelRetry()
	type outcome struct {
		tx  *sql.Tx
		err error
	}
	result := make(chan outcome, 1)
	go func() { tx, err := db.DB.BeginTx(retryCtx, nil); result <- outcome{tx, err} }()
	require.Eventually(t, func() bool { return db.DB.Stats().WaitCount > 0 }, time.Second, time.Millisecond,
		"retry must wait while the original transaction owns the connection")
	cancel()
	select {
	case next := <-result:
		require.NoError(t, next.err)
		require.ErrorIs(t, original.Commit(), sql.ErrTxDone)
		require.NoError(t, ValidateSQLMockTransaction(retryCtx, db.DB, next.tx))
		require.NoError(t, next.tx.Commit())
	case <-retryCtx.Done():
		t.Fatal("cancellation did not release the connection to its waiting retry")
	}
}

// TestSQLFixtureSubtestProcessLifecycle proves that both child alarms and cancellation reap a blocked process.
func TestSQLFixtureSubtestProcessLifecycle(t *testing.T) {
	const probe = "CSGHUB_SQLMOCK_SUBPROCESS_PROBE"
	const ready = "sqlmock subprocess is ready"
	if mode := os.Getenv(probe); mode != "" {
		require.Contains(t, []string{"timeout", "cancellation"}, mode)
		t.Log(ready)
		// The parent must terminate this deliberately blocked invocation, without a container or service.
		time.Sleep(time.Hour)
		return
	}
	for _, mode := range []string{"timeout", "cancellation"} {
		t.Run(mode, func(t *testing.T) {
			parentCtx, stop := sqlFixtureSubtestContext(t)
			defer stop()
			ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
			defer cancel()
			cmd := sqlFixtureSubtestCommand(ctx, "TestSQLFixtureSubtestProcessLifecycle")
			cmd.Env = append(os.Environ(), probe+"="+mode)
			if mode == "timeout" {
				output, err := cmd.CombinedOutput()
				require.Error(t, err)
				require.NoError(t, ctx.Err(), "the child's own alarm must fire before the parent's hard limit")
				require.Contains(t, string(output), ready)
				require.Contains(t, string(output), "test timed out after")
				require.NotNil(t, cmd.ProcessState)
				require.Equal(t, 2, cmd.ProcessState.ExitCode(), "the test alarm reports a panic exit")
			} else {
				stdout, err := cmd.StdoutPipe()
				require.NoError(t, err)
				cmd.Stderr = cmd.Stdout
				require.NoError(t, cmd.Start())
				t.Cleanup(func() {
					if cmd.ProcessState == nil {
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
					}
				})
				scanner := bufio.NewScanner(stdout)
				started := false
				for scanner.Scan() {
					if strings.Contains(scanner.Text(), ready) {
						started = true
						break
					}
				}
				require.True(t, started, "cancel only after the child has entered its blocking probe")
				cancel()
				require.Error(t, cmd.Wait())
				require.ErrorIs(t, ctx.Err(), context.Canceled)
				require.NotNil(t, cmd.ProcessState)
				require.NotEqual(t, 2, cmd.ProcessState.ExitCode(), "context cancellation must kill the child before its own alarm")
			}
			require.Equal(t, cmd.Process.Pid, cmd.ProcessState.Pid())
			require.ErrorIs(t, cmd.Process.Kill(), os.ErrProcessDone, "Wait must have reaped the child")
		})
	}
}
