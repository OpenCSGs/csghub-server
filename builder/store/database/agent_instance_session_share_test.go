package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAgentInstanceSessionShareStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSessionShare)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionShareStoreWithDB(db)

	shareUUID := fixtureUUID().String()
	sessionUUID := fixtureUUID().String()
	userUUID := fixtureUUID().String()
	instanceID := int64(123)
	expiresAt := time.Date(2026, time.November, 4, 19, 18, 38, 0, time.UTC).Unix()

	created, err := store.Create(ctx, &database.AgentInstanceSessionShare{
		ShareUUID:   shareUUID,
		InstanceID:  instanceID,
		SessionUUID: sessionUUID,
		MaxTurn:     7,
		UserUUID:    userUUID,
		ExpiresAt:   expiresAt,
	})
	require.NoError(t, err)
	require.NotNil(t, created)
	require.NotZero(t, created.ID)
	require.Equal(t, shareUUID, created.ShareUUID)
	require.Equal(t, instanceID, created.InstanceID)
	require.Equal(t, sessionUUID, created.SessionUUID)
	require.Equal(t, int64(7), created.MaxTurn)
	require.Equal(t, userUUID, created.UserUUID)
	require.Equal(t, expiresAt, created.ExpiresAt)
	require.False(t, created.CreatedAt.IsZero())
	require.False(t, created.UpdatedAt.IsZero())

	found, err := store.FindByShareUUID(ctx, shareUUID)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, created.ID, found.ID)
	require.Equal(t, shareUUID, found.ShareUUID)
	require.Equal(t, instanceID, found.InstanceID)
	require.Equal(t, sessionUUID, found.SessionUUID)
	require.Equal(t, int64(7), found.MaxTurn)
	require.Equal(t, userUUID, found.UserUUID)
	require.Equal(t, expiresAt, found.ExpiresAt)
}

// sqlFixturesAgentInstanceSessionShare shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentInstanceSessionShare = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestAgentInstanceSessionShareStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_session_shares\" (\"id\", \"share_uuid\", \"user_uuid\", \"instance_id\", \"session_uuid\", \"max_turn\", \"expires_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '63ed58c3-3c78-5f0d-81dd-55f32e53f44d', '9a9c0ce0-bf30-52fe-a753-a99447f85ede', 123, '1774322d-8680-5096-8442-64d7d1e500d6', 7, 1793819918, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:38.669171Z"},{"time":"2026-11-04T17:18:38.669171Z"}]]},
{"sql":"SELECT \"agent_instance_session_share\".\"id\", \"agent_instance_session_share\".\"share_uuid\", \"agent_instance_session_share\".\"user_uuid\", \"agent_instance_session_share\".\"instance_id\", \"agent_instance_session_share\".\"session_uuid\", \"agent_instance_session_share\".\"max_turn\", \"agent_instance_session_share\".\"expires_at\", \"agent_instance_session_share\".\"created_at\", \"agent_instance_session_share\".\"updated_at\" FROM \"agent_instance_session_shares\" AS \"agent_instance_session_share\" WHERE (share_uuid = '63ed58c3-3c78-5f0d-81dd-55f32e53f44d')","columns":["id","share_uuid","user_uuid","instance_id","session_uuid","max_turn","expires_at","created_at","updated_at"],"rows":[[1,"63ed58c3-3c78-5f0d-81dd-55f32e53f44d","9a9c0ce0-bf30-52fe-a753-a99447f85ede",123,"1774322d-8680-5096-8442-64d7d1e500d6",7,1793819918,{"time":"2026-11-04T17:18:38.669171Z"},{"time":"2026-11-04T17:18:38.669171Z"}]]}
]`,
		},
	},
})
