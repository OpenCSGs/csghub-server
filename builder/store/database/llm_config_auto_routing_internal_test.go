package database

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/common/types"
)

func TestAutoRoutingConfigPredicate(t *testing.T) {
	db, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE llm_configs (id INTEGER, model_name TEXT, metadata TEXT);
 INSERT INTO llm_configs VALUES
 (1, 'auto', '{"auto_routing":null}'),
 (2, 'auto', '{"auto_routing":false}'),
 (3, 'auto', '{"auto_routing":{}}'),
 (4, 'auto', '{}'),
 (5, 'auto', NULL),
 (6, 'real-model', '{"auto_routing":{}}');`)
	require.NoError(t, err)
	store := &lLMConfigStoreImpl{dbDriver: "sqlite"}
	rows, err := db.QueryContext(context.Background(), "SELECT id FROM llm_configs AS llm_config WHERE "+store.routableLLMConfigPredicate()+" ORDER BY id")
	require.NoError(t, err)
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int{4, 5}, ids, "marker presence excludes controls even with null/false values; ordinary auto remains visible")
}

func TestAutoRoutingConfigCallerVisibility(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	core := bun.NewDB(sqlDB, sqlitedialect.New())
	defer core.Close()
	core.RegisterModel((*RepositoryTag)(nil), (*CollectionRepository)(nil), (*RepositoryStatistics)(nil))
	for _, model := range []any{(*LLMConfig)(nil), (*Repository)(nil), (*Upstream)(nil), (*AIGatewayUpstreamHealthState)(nil), (*AIGatewayUpstreamCircuitState)(nil)} {
		_, err := core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	store := &lLMConfigStoreImpl{db: &DB{Operator: Operator{Core: core}, BunDB: core}, dbDriver: "sqlite"}
	configs := []*LLMConfig{
		{ModelName: "auto", Metadata: map[string]any{"auto_routing": nil}, Enabled: true, AccessPolicy: "public"},
		{ModelName: "first", Enabled: true, AccessPolicy: "public"},
		{ModelName: "second", Enabled: true, AccessPolicy: "public"},
	}
	_, err = core.NewInsert().Model(&configs).Exec(ctx)
	require.NoError(t, err)
	// Bypass only bypasses the access whitelist, never the control-record boundary.
	caller := &types.GatewayWhitelistCaller{Bypass: true}
	found, err := store.GetByModelNameForCaller(ctx, "auto", caller)
	require.NoError(t, err)
	require.Nil(t, found)
	found, err = store.GetByModelName(ctx, "auto")
	require.NoError(t, err)
	require.Equal(t, configs[0].ID, found.ID)
	found, err = store.GetByID(ctx, configs[0].ID)
	require.NoError(t, err)
	require.Equal(t, "auto", found.ModelName)
	admin, total, err := store.Index(ctx, 10, 1, nil)
	require.NoError(t, err)
	require.Len(t, admin, 3)
	require.Equal(t, 3, total)
	search := &types.SearchLLMConfig{SortBy: "updated_at", SortOrder: "ASC"}
	for page, name := range []string{"first", "second"} {
		candidates, total, err := store.IndexWithRepoForCaller(ctx, 1, page+1, search, caller)
		require.NoError(t, err)
		require.Equal(t, 2, total)
		require.Len(t, candidates, 1)
		require.Equal(t, name, candidates[0].ModelName)
	}
	candidates, total, err := store.IndexWithRepoForCaller(ctx, 1, 3, search, caller)
	require.NoError(t, err)
	require.Empty(t, candidates)
	require.Equal(t, 2, total)

	// Public list and agent validation queries filter before pagination/count,
	// while management Index and IndexWithRepo retain the control row.
	for _, list := range []func(context.Context, int, int, *types.SearchLLMConfig) ([]*LLMConfig, int, error){store.Index, store.IndexWithRepo} {
		admin, total, err := list(ctx, 10, 1, nil)
		require.NoError(t, err)
		require.Len(t, admin, 3)
		require.Equal(t, 3, total)
		search.RoutableOnly = true
		for page, name := range []string{"first", "second"} {
			rows, total, err := list(ctx, 1, page+1, search)
			require.NoError(t, err)
			require.Equal(t, 2, total)
			require.Len(t, rows, 1)
			require.Equal(t, name, rows[0].ModelName)
		}
	}
	// Clearing the marker restores a genuine model named auto to the caller path.
	_, err = core.NewUpdate().Model((*LLMConfig)(nil)).Set("metadata = NULL").Where("id = ?", configs[0].ID).Exec(ctx)
	require.NoError(t, err)
	found, err = store.GetByModelNameForCaller(ctx, "auto", caller)
	require.NoError(t, err)
	require.NotNil(t, found)
}

func TestGetByModelNameForCaller_ProjectsRepoColumnsWithoutReadme(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	core := bun.NewDB(sqlDB, sqlitedialect.New())
	defer core.Close()
	core.RegisterModel((*RepositoryTag)(nil), (*CollectionRepository)(nil), (*RepositoryStatistics)(nil))
	for _, model := range []any{(*LLMConfig)(nil), (*Repository)(nil), (*Upstream)(nil), (*AIGatewayUpstreamHealthState)(nil), (*AIGatewayUpstreamCircuitState)(nil)} {
		_, err := core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	store := &lLMConfigStoreImpl{db: &DB{Operator: Operator{Core: core}, BunDB: core}, dbDriver: "sqlite"}

	repo := &Repository{
		Name:           "model-a",
		Path:           "org/model-a",
		Description:    "large description",
		Readme:         "# Huge README that must not be fetched on inference",
		RepositoryType: types.ModelRepo,
	}
	_, err = core.NewInsert().Model(repo).Exec(ctx)
	require.NoError(t, err)

	cfg := &LLMConfig{
		ModelName:    "model-a",
		RepoID:       repo.ID,
		Enabled:      true,
		AccessPolicy: "public",
	}
	_, err = core.NewInsert().Model(cfg).Exec(ctx)
	require.NoError(t, err)

	found, err := store.GetByModelNameForCaller(ctx, "model-a", &types.GatewayWhitelistCaller{Bypass: true})
	require.NoError(t, err)
	require.NotNil(t, found)
	require.NotNil(t, found.Repo)
	require.Equal(t, repo.ID, found.Repo.ID)
	require.Equal(t, "org/model-a", found.Repo.Path)
	require.Empty(t, found.Repo.Readme, "repositories.readme must not be selected on the inference path")
	require.Empty(t, found.Repo.Description, "non-essential repository columns must not be selected on the inference path")
}
