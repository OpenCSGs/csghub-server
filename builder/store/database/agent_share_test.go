package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAgentShareStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentShare)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()
	store := database.NewAgentShareStoreWithDB(db)

	share := &database.AgentShare{
		ShareUUID:  fixtureUUID().String(),
		ShareName:  "s-" + fixtureUUID().String()[:16],
		Type:       "instance",
		UserUUID:   fixtureUUID().String(),
		InstanceID: 123,
	}
	created, err := store.Create(ctx, share)
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	byUUID, err := store.FindByShareUUID(ctx, share.ShareUUID)
	require.NoError(t, err)
	require.Equal(t, created.ID, byUUID.ID)
	require.Equal(t, share.ShareName, byUUID.ShareName)

	byName, err := store.FindByShareName(ctx, share.ShareName)
	require.NoError(t, err)
	require.Equal(t, created.ID, byName.ID)
	require.Equal(t, share.ShareUUID, byName.ShareUUID)
}

// sqlFixturesAgentShare shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentShare = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestAgentShareStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_shares\" (\"id\", \"share_uuid\", \"share_name\", \"type\", \"user_uuid\", \"instance_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '56402278-78fc-54f0-8537-0bf4d0341194', 's-a08a2553-e304-51', 'instance', '8438007a-7dea-5ea0-87cb-884f3ad5f6f9', 123, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:40.299478Z"},{"time":"2026-11-04T17:18:40.299478Z"}]]},
{"sql":"SELECT \"agent_share\".\"id\", \"agent_share\".\"share_uuid\", \"agent_share\".\"share_name\", \"agent_share\".\"type\", \"agent_share\".\"user_uuid\", \"agent_share\".\"instance_id\", \"agent_share\".\"created_at\", \"agent_share\".\"updated_at\" FROM \"agent_shares\" AS \"agent_share\" WHERE (share_uuid = '56402278-78fc-54f0-8537-0bf4d0341194')","columns":["id","share_uuid","share_name","type","user_uuid","instance_id","created_at","updated_at"],"rows":[[1,"56402278-78fc-54f0-8537-0bf4d0341194","s-a08a2553-e304-51","instance","8438007a-7dea-5ea0-87cb-884f3ad5f6f9",123,{"time":"2026-11-04T17:18:40.299478Z"},{"time":"2026-11-04T17:18:40.299478Z"}]]},
{"sql":"SELECT \"agent_share\".\"id\", \"agent_share\".\"share_uuid\", \"agent_share\".\"share_name\", \"agent_share\".\"type\", \"agent_share\".\"user_uuid\", \"agent_share\".\"instance_id\", \"agent_share\".\"created_at\", \"agent_share\".\"updated_at\" FROM \"agent_shares\" AS \"agent_share\" WHERE (share_name = 's-a08a2553-e304-51')","columns":["id","share_uuid","share_name","type","user_uuid","instance_id","created_at","updated_at"],"rows":[[1,"56402278-78fc-54f0-8537-0bf4d0341194","s-a08a2553-e304-51","instance","8438007a-7dea-5ea0-87cb-884f3ad5f6f9",123,{"time":"2026-11-04T17:18:40.299478Z"},{"time":"2026-11-04T17:18:40.299478Z"}]]}
]`,
		},
	},
})
