package database_test

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// newPromptPrefixMock creates an isolated store with explicit PostgreSQL configuration.
func newPromptPrefixMock(t *testing.T) (database.PromptPrefixStore, sqlmock.Sqlmock) {
	t.Helper()
	bunDB, mock := testutil.NewMockBunDB(t)
	cfg := &config.Config{}
	cfg.Database.Driver = "pg"
	return database.NewPromptPrefixStoreWithDB(&database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB}, cfg), mock
}

// TestPromptPrefixStore_Get verifies kind filtering, latest-row ordering, and query errors.
func TestPromptPrefixStore_Get(t *testing.T) {
	t.Parallel()
	for _, queryErr := range []error{nil, sql.ErrNoRows, errors.New("query failed")} {
		name := "found"
		if queryErr != nil {
			name = queryErr.Error()
		}
		t.Run(name, func(t *testing.T) {
			store, mock := newPromptPrefixMock(t)
			query := mock.ExpectQuery(`^SELECT .* FROM "prompt_prefixes" AS "prompt_prefix" ` + regexp.QuoteMeta(`WHERE (kind = 'optimize') ORDER BY "id" desc LIMIT 1`) + `$`)
			if queryErr != nil {
				query.WillReturnError(queryErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"id", "en", "kind"}).AddRow(8, "bar", "optimize"))
			}
			prefix, err := store.Get(context.Background(), types.PromptActionOptimize)
			if queryErr != nil {
				require.ErrorIs(t, err, queryErr)
				require.Nil(t, prefix)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(8), prefix.ID)
			require.Equal(t, "bar", prefix.EN)
			require.Equal(t, "optimize", prefix.Kind)
		})
	}
}

// TestPromptPrefixStore_GetByID verifies ID selection and propagation of missing rows and failures.
func TestPromptPrefixStore_GetByID(t *testing.T) {
	t.Parallel()
	for _, queryErr := range []error{nil, sql.ErrNoRows, errors.New("query failed")} {
		name := "found"
		if queryErr != nil {
			name = queryErr.Error()
		}
		t.Run(name, func(t *testing.T) {
			store, mock := newPromptPrefixMock(t)
			query := mock.ExpectQuery(`^SELECT .* FROM "prompt_prefixes" AS "prompt_prefix" ` + regexp.QuoteMeta(`WHERE (id = 42)`) + `$`)
			if queryErr != nil {
				query.WillReturnError(queryErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"id", "en", "kind"}).AddRow(42, "foo", "optimize"))
			}
			prefix, err := store.GetByID(context.Background(), 42)
			if queryErr != nil {
				require.ErrorIs(t, err, queryErr)
				require.Nil(t, prefix)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(42), prefix.ID)
			require.Equal(t, "foo", prefix.EN)
		})
	}
}

// TestPromptPrefixStore_CRUD verifies write SQL, returned IDs, and write error propagation.
func TestPromptPrefixStore_CRUD(t *testing.T) {
	t.Parallel()
	for _, writeErr := range []error{nil, errors.New("write failed")} {
		name := "success"
		if writeErr != nil {
			name = "error"
		}
		t.Run(name, func(t *testing.T) {
			store, mock := newPromptPrefixMock(t)
			insert := mock.ExpectQuery("^" + regexp.QuoteMeta(`INSERT INTO "prompt_prefixes" ("id", "zh", "en", "kind") VALUES (DEFAULT, '', 'foo', 'optimize') RETURNING "id"`) + "$")
			if writeErr != nil {
				insert.WillReturnError(writeErr)
			} else {
				insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
			}
			prefix, err := store.Create(context.Background(), database.PromptPrefix{EN: "foo", Kind: "optimize"})
			if writeErr != nil {
				require.ErrorIs(t, err, writeErr)
				require.Nil(t, prefix)
			} else {
				require.NoError(t, err)
				require.Equal(t, int64(42), prefix.ID)
				require.Equal(t, "foo", prefix.EN)
			}

			deleteQuery := mock.ExpectExec("^" + regexp.QuoteMeta(`DELETE FROM "prompt_prefixes" AS "prompt_prefix" WHERE (id = 42)`) + "$")
			if writeErr != nil {
				deleteQuery.WillReturnError(writeErr)
			} else {
				deleteQuery.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err = store.Delete(context.Background(), 42)
			require.ErrorIs(t, err, writeErr)
		})
	}
}

// TestPromptPrefixStore_Index verifies filtering, pagination, counts, and both query failure stages.
func TestPromptPrefixStore_Index(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("query failed")
	for _, tc := range []struct {
		name      string
		total     int
		countErr  error
		selectErr error
	}{
		{name: "page two", total: 4},
		{name: "empty"},
		{name: "count error", countErr: queryErr},
		{name: "select error", total: 4, selectErr: queryErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := newPromptPrefixMock(t)
			count := mock.ExpectQuery("^" + regexp.QuoteMeta(`SELECT count(*) FROM "prompt_prefixes" AS "prompt_prefix" WHERE (prompt_prefix.kind = 'optimize')`) + "$")
			if tc.countErr != nil {
				count.WillReturnError(tc.countErr)
			} else {
				count.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.total))
				query := mock.ExpectQuery(`^SELECT .* FROM "prompt_prefixes" AS "prompt_prefix" ` + regexp.QuoteMeta(`WHERE (prompt_prefix.kind = 'optimize') LIMIT 2 OFFSET 2`) + `$`)
				if tc.selectErr != nil {
					query.WillReturnError(tc.selectErr)
				} else {
					rows := sqlmock.NewRows([]string{"id", "en", "kind"})
					if tc.total > 0 {
						rows.AddRow(3, "foo", "optimize").AddRow(4, "bar", "optimize")
					}
					query.WillReturnRows(rows)
				}
			}

			prefixes, total, err := store.Index(context.Background(), 2, 2, &types.SearchPromptPrefix{Kind: "optimize"})
			if tc.countErr != nil || tc.selectErr != nil {
				require.ErrorIs(t, err, queryErr)
				require.Nil(t, prefixes)
				require.Zero(t, total)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.total, total)
			if tc.total == 0 {
				require.Empty(t, prefixes)
				return
			}
			require.Len(t, prefixes, 2)
			require.Equal(t, int64(3), prefixes[0].ID)
			require.Equal(t, "foo", prefixes[0].EN)
			require.Equal(t, "optimize", prefixes[1].Kind)
		})
	}
}
