package database

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentInstanceCatalogSearch(t *testing.T) {
	db, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	core := bun.NewDB(db, sqlitedialect.New())
	defer core.Close()
	_, err = core.Exec(`CREATE TABLE agent_instances (id INTEGER, name TEXT, description TEXT, source TEXT);
		INSERT INTO agent_instances VALUES (1, 'A_B', '50% off', 'platform'),
		(2, 'axb', '500 off', 'platform'), (3, 'other', 'a\b', 'platform')`)
	require.NoError(t, err)
	store := &agentInstanceStoreImpl{}
	for _, tc := range []struct {
		search string
		mixed  bool
		want   []int
	}{
		{" a_b ", true, []int{1}},
		{"50%", true, []int{1}},
		{`a\b`, true, []int{3}},
		{"a_b", false, []int{1, 2, 3}},
		{"50%", false, []int{1, 2}},
	} {
		q := core.NewSelect().TableExpr("agent_instances AS ai").Column("id").Order("id")
		f := types.AgentInstanceFilter{Search: tc.search, MergeByUpdated: tc.mixed}
		var ids []int
		require.NoError(t, store.applyAgentInstanceFilters(q, "owner", f).Scan(t.Context(), &ids))
		require.Equal(t, tc.want, ids, "search=%q mixed=%t", tc.search, tc.mixed)
	}
}
