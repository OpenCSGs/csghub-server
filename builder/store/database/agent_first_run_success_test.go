package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAgentFirstRunSuccessStoreClaimAndRelease(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentFirstRunSuccess)

	store := database.NewAgentFirstRunSuccessStoreWithDB(db)
	ctx := context.Background()

	claimed, err := store.Claim(ctx, 42, time.Now())
	require.NoError(t, err)
	require.True(t, claimed)

	claimed, err = store.Claim(ctx, 42, time.Now())
	require.NoError(t, err)
	require.False(t, claimed)

	require.NoError(t, store.Release(ctx, 42))
	claimed, err = store.Claim(ctx, 42, time.Now())
	require.NoError(t, err)
	require.True(t, claimed)
}

// TestAgentFirstRunSuccessStoreClaimIsIdempotent checks business outcomes and ordered SQL calls with mocks.
func TestAgentFirstRunSuccessStoreClaimIsIdempotent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentFirstRunSuccess)
	store := database.NewAgentFirstRunSuccessStoreWithDB(db)
	ctx := context.Background()
	claimed, err := store.Claim(ctx, 42, time.Now())
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = database.NewAgentFirstRunSuccessStoreWithDB(db).Claim(ctx, 42, time.Now())
	require.NoError(t, err)
	require.False(t, claimed)
	claimed, err = store.Claim(ctx, 43, time.Now())
	require.NoError(t, err)
	require.True(t, claimed)
}

func TestWorkspaceFirstRunReceipts(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentFirstRunSuccess)
	ctx := t.Context()
	const instanceID int64 = 42
	claims := database.NewAgentFirstRunSuccessStoreWithDB(db)
	won, err := claims.Claim(ctx, instanceID, time.Now())
	require.NoError(t, err)
	require.True(t, won)
	store := database.NewWorkspaceFirstRunReceipts(db)
	id, found, err := store.Lookup(ctx, "owner", "sandbox-a")
	require.NoError(t, err)
	require.Equal(t, instanceID, id)
	require.False(t, found, "claim is not a receipt")
	require.NoError(t, store.Confirm(ctx, instanceID))
	require.NoError(t, claims.Release(ctx, instanceID))
	id, found, err = database.NewWorkspaceFirstRunReceipts(db).Lookup(ctx, "owner", "sandbox-a")
	require.NoError(t, err)
	require.Equal(t, instanceID, id)
	require.True(t, found)
	id, found, err = store.Lookup(ctx, "visitor", "sandbox-a")
	require.NoError(t, err)
	require.Zero(t, id)
	require.False(t, found)
	require.Error(t, store.Confirm(ctx, -99))
}

func TestOpenClawFirstRunReceiptOwner(t *testing.T) {
	t.Parallel()
	store := database.NewAgentFirstRunReceipts(newFixtureStoreDB(t, sqlFixturesAgentFirstRunSuccess), "openclaw")
	id, confirmed, err := store.Lookup(t.Context(), "owner", "sandbox-a")
	require.NoError(t, err)
	require.EqualValues(t, 42, id)
	require.True(t, confirmed)
	id, confirmed, err = store.Lookup(t.Context(), "visitor", "sandbox-a")
	require.NoError(t, err)
	require.Zero(t, id)
	require.False(t, confirmed)
	held, err := store.HasClaim(t.Context(), 42)
	require.NoError(t, err)
	require.True(t, held)
	held, err = store.HasClaim(t.Context(), 42)
	require.NoError(t, err)
	require.False(t, held)
}

var sqlFixturesAgentFirstRunSuccess = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"hasClaim":                             `SELECT EXISTS (SELECT 1 FROM "agent_first_run_successes" AS "agent_first_run_success" WHERE (agent_id = 42))`,
		"insertAgentFirstRunSuccesses_280a357": `INSERT INTO "agent_first_run_successes" AS "agent_first_run_success" ("agent_id", "completed_at") VALUES (42, '{{timestamp}}') ON CONFLICT (agent_id) DO NOTHING`,
		"releaseUnconfirmed":                   `DELETE FROM "agent_first_run_successes" AS "agent_first_run_success" WHERE (agent_id = 42 AND enqueued_at IS NULL)`,
		"lookupOwner":                          `SELECT i.id, r.enqueued_at IS NOT NULL FROM agent_instances AS i LEFT JOIN agent_first_run_successes AS r ON r.agent_id = i.id WHERE (i.deleted_at IS NULL AND i.type = 'csgclaw-workspace' AND i.user_uuid = 'owner' AND i.content_id = 'sandbox-a') LIMIT 1`,
	},
	Tests: map[string]map[string]string{
		"TestOpenClawFirstRunReceiptOwner": {
			"default": `[
{"sql":"SELECT i.id, r.enqueued_at IS NOT NULL FROM agent_instances AS i LEFT JOIN agent_first_run_successes AS r ON r.agent_id = i.id WHERE (i.deleted_at IS NULL AND i.type = 'openclaw' AND i.user_uuid = 'owner' AND i.content_id = 'sandbox-a') LIMIT 1","columns":["id","confirmed"],"rows":[[42,true]]},
{"sql":"SELECT i.id, r.enqueued_at IS NOT NULL FROM agent_instances AS i LEFT JOIN agent_first_run_successes AS r ON r.agent_id = i.id WHERE (i.deleted_at IS NULL AND i.type = 'openclaw' AND i.user_uuid = 'visitor' AND i.content_id = 'sandbox-a') LIMIT 1","columns":["id","confirmed"],"rows":[]},
{"sql_ref":"hasClaim","columns":["exists"],"rows":[[true]]},
{"sql_ref":"hasClaim","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestWorkspaceFirstRunReceipts": {
			"default": `[
{"affected":1,"sql_ref":"insertAgentFirstRunSuccesses_280a357"},
{"sql_ref":"lookupOwner","columns":["id","confirmed"],"rows":[[42,false]]},
{"sql":"UPDATE \"agent_first_run_successes\" AS \"agent_first_run_success\" SET enqueued_at = COALESCE(enqueued_at, CURRENT_TIMESTAMP) WHERE (agent_id = 42)","affected":1},
{"sql_ref":"releaseUnconfirmed","affected":0},
{"sql_ref":"lookupOwner","columns":["id","confirmed"],"rows":[[42,true]]},
{"sql":"SELECT i.id, r.enqueued_at IS NOT NULL FROM agent_instances AS i LEFT JOIN agent_first_run_successes AS r ON r.agent_id = i.id WHERE (i.deleted_at IS NULL AND i.type = 'csgclaw-workspace' AND i.user_uuid = 'visitor' AND i.content_id = 'sandbox-a') LIMIT 1","columns":["id","confirmed"],"rows":[]},
{"sql":"UPDATE \"agent_first_run_successes\" AS \"agent_first_run_success\" SET enqueued_at = COALESCE(enqueued_at, CURRENT_TIMESTAMP) WHERE (agent_id = -99)","affected":0}
]`,
		},
		"TestAgentFirstRunSuccessStoreClaimAndRelease": {
			"default": `[
{"affected":1,"sql_ref":"insertAgentFirstRunSuccesses_280a357"},
{"affected":0,"sql_ref":"insertAgentFirstRunSuccesses_280a357"},
{"sql_ref":"releaseUnconfirmed","affected":1},
{"affected":1,"sql_ref":"insertAgentFirstRunSuccesses_280a357"}
]`,
		},
		"TestAgentFirstRunSuccessStoreClaimIsIdempotent": {
			"default": `[
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:01:39.522376+00:00"}],"sql_ref":"insertAgentFirstRunSuccesses_280a357"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:01:39.540731+00:00"}],"sql_ref":"insertAgentFirstRunSuccesses_280a357"},
{"affected":1,"sql":"INSERT INTO \"agent_first_run_successes\" AS \"agent_first_run_success\" (\"agent_id\", \"completed_at\") VALUES (43, '{{timestamp}}') ON CONFLICT (agent_id) DO NOTHING","bindings":[{"kind":"timestamp","value":"2026-11-14 06:01:39.541324+00:00"}]}
]`,
		},
	},
})
