package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestPendingDeletionCreate(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPendingDeletion)
	ctx := context.TODO()

	store := database.NewPendingDeletionStoreWithDB(db)
	err := store.Create(ctx, &database.PendingDeletion{
		TableName: database.PendingDeletionTableNameRepository,
		Value:     "{id: 1}",
	})

	require.Nil(t, err)
}

func TestPendingDeletionFindByTableName(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPendingDeletion)
	ctx := context.TODO()

	store := database.NewPendingDeletionStoreWithDB(db)
	err := store.Create(ctx, &database.PendingDeletion{
		TableName: database.PendingDeletionTableNameRepository,
		Value:     "{id: 1}",
	})
	require.Nil(t, err)

	pds, err := store.FindByTableNameWithBatch(ctx, database.PendingDeletionTableNameRepository, 5, 0)
	require.Nil(t, err)
	require.Len(t, pds, 1)
	require.Equal(t, database.PendingDeletionTableNameRepository, pds[0].TableName)
	require.Equal(t, "{id: 1}", pds[0].Value)
}

func TestPendingDeletionDelete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPendingDeletion)
	ctx := context.TODO()

	store := database.NewPendingDeletionStoreWithDB(db)
	err := store.Create(ctx, &database.PendingDeletion{
		TableName: database.PendingDeletionTableNameRepository,
		Value:     "{id: 1}",
	})

	require.Nil(t, err)
	var pd database.PendingDeletion
	err = db.Core.NewSelect().Model(&pd).Where("table_name = ?", database.PendingDeletionTableNameRepository).Scan(ctx, &pd)
	require.Nil(t, err)
	require.Equal(t, database.PendingDeletionTableNameRepository, pd.TableName)
	require.Equal(t, "{id: 1}", pd.Value)

	err = store.Delete(ctx, &pd)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(&pd).Where("table_name = ?", database.PendingDeletionTableNameRepository).Scan(ctx, &pd)
	require.NotNil(t, err)
}

// sqlFixturesPendingDeletion shares exact SQL and columns and decodes only the selected test.
var sqlFixturesPendingDeletion = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertPendingDeletions_9b1b9ea": `INSERT INTO "pending_deletions" ("id", "table_name", "value", "created_at", "updated_at") VALUES (DEFAULT, 'repositories', '{id: 1}', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectPendingDeletions_30cd308": `SELECT "pending_deletion"."id", "pending_deletion"."table_name", "pending_deletion"."value", "pending_deletion"."created_at", "pending_deletion"."updated_at" FROM "pending_deletions" AS "pending_deletion" WHERE (table_name = 'repositories')`,
	},
	Tests: map[string]map[string]string{
		"TestPendingDeletionCreate": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:45.54978Z"},{"time":"2026-11-04T17:18:45.54978Z"}]],"sql_ref":"insertPendingDeletions_9b1b9ea"}
]`,
		},
		"TestPendingDeletionDelete": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:45.631953Z"},{"time":"2026-11-04T17:18:45.631953Z"}]],"sql_ref":"insertPendingDeletions_9b1b9ea"},
{"columns":["id","table_name","value","created_at","updated_at"],"rows":[[3,"repositories","{id: 1}",{"time":"2026-11-04T17:18:45.631953Z"},{"time":"2026-11-04T17:18:45.631953Z"}]],"sql_ref":"selectPendingDeletions_30cd308"},
{"sql":"DELETE FROM \"pending_deletions\" AS \"pending_deletion\" WHERE (\"pending_deletion\".\"id\" = 3)","affected":1},
{"columns":["id","table_name","value","created_at","updated_at"],"sql_ref":"selectPendingDeletions_30cd308"}
]`,
		},
		"TestPendingDeletionFindByTableName": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:45.582151Z"},{"time":"2026-11-04T17:18:45.582151Z"}]],"sql_ref":"insertPendingDeletions_9b1b9ea"},
{"sql":"SELECT \"pending_deletion\".\"id\", \"pending_deletion\".\"table_name\", \"pending_deletion\".\"value\", \"pending_deletion\".\"created_at\", \"pending_deletion\".\"updated_at\" FROM \"pending_deletions\" AS \"pending_deletion\" WHERE (table_name = 'repositories') ORDER BY \"id\" ASC LIMIT 5","columns":["id","table_name","value","created_at","updated_at"],"rows":[[2,"repositories","{id: 1}",{"time":"2026-11-04T17:18:45.582151Z"},{"time":"2026-11-04T17:18:45.582151Z"}]]}
]`,
		},
	},
})
