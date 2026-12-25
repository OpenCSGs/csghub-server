package database_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestAIGatewayUpstreamHealthStateMutationRetriesConcurrentUpdate(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	version := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	newerVersion := version.Add(time.Second)
	selectState := mockSQLPattern("SELECT", `FROM "ai_gateway_upstream_health_states"`, "WHERE (upstream_id = 1)")
	mock.ExpectQuery(selectState).WillReturnRows(healthStateRows().AddRow(1, 1, "healthy", version, []byte("{}"), version))
	mock.ExpectQuery(mockSQLPattern("UPDATE", `metadata = '{"inference":"available"}'`, "updated_at = '2026-11-25 00:00:00+00:00'", "RETURNING *")).
		WillReturnRows(healthStateRows())
	mock.ExpectQuery(selectState).WillReturnRows(healthStateRows().AddRow(1, 1, "healthy", newerVersion, []byte(`{"l7":"available"}`), newerVersion))
	mock.ExpectQuery(mockSQLPattern("UPDATE", `metadata = '{"inference":"available","l7":"available"}'`, "updated_at = '2026-11-25 00:00:01+00:00'", "RETURNING *")).
		WillReturnRows(healthStateRows().AddRow(1, 1, "healthy", newerVersion, []byte(`{"inference":"available","l7":"available"}`), newerVersion.Add(time.Second)))

	persisted, err := store.MutateByUpstreamID(context.Background(), database.AIGatewayUpstreamHealthStateMutation{
		UpstreamID: 1,
		Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
			state.Metadata["inference"] = "available"
			return nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"l7": "available", "inference": "available"}, persisted.Metadata)
}

func TestAIGatewayUpstreamHealthStateMutationRejectsStaleResultAfterConcurrentInsert(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	version := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	selectState := mockSQLPattern("SELECT", `FROM "ai_gateway_upstream_health_states"`, "WHERE (upstream_id = 1)")
	mock.ExpectQuery(selectState).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(mockSQLPattern("INSERT INTO", "'unhealthy'", "ON CONFLICT (upstream_id) DO NOTHING", "RETURNING *")).
		WillReturnRows(healthStateRows())
	mock.ExpectQuery(selectState).
		WillReturnRows(healthStateRows().AddRow(1, 1, "healthy", version, nil, version))

	probeStartedAt := version.Add(-time.Second)
	stale := context.Canceled
	calls := 0
	_, err := store.MutateByUpstreamID(context.Background(), database.AIGatewayUpstreamHealthStateMutation{
		UpstreamID:      1,
		CreateIfMissing: true,
		Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
			calls++
			if !probeStartedAt.After(state.LastCheckAt) {
				return stale
			}
			state.LastCheckAt = probeStartedAt
			state.HealthState = "unhealthy"
			return nil
		},
	})
	require.ErrorIs(t, err, stale)
	require.Equal(t, 2, calls)
}

func TestAIGatewayUpstreamHealthStateMutationPersistsFirstProbe(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	checkedAt := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "ai_gateway_upstream_health_states"`, "WHERE (upstream_id = 1)")).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(mockSQLPattern("INSERT INTO", "'unhealthy'", "ON CONFLICT (upstream_id) DO NOTHING", "RETURNING *")).
		WillReturnRows(healthStateRows().AddRow(1, 1, "unhealthy", checkedAt, nil, checkedAt))

	state, err := store.MutateByUpstreamID(context.Background(), database.AIGatewayUpstreamHealthStateMutation{
		UpstreamID:      1,
		CreateIfMissing: true,
		Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
			state.HealthState = "unhealthy"
			state.LastCheckAt = checkedAt
			return nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), state.ID)
	require.Equal(t, "unhealthy", state.HealthState)
	require.Equal(t, checkedAt, state.LastCheckAt)
}

func healthStateRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "upstream_id", "health_state", "last_check_at", "metadata", "updated_at"})
}
