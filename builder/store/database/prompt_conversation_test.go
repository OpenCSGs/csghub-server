package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestPromptConversationStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPromptConversation)

	ctx := context.TODO()

	store := database.NewPromptConversationStoreWithDB(db)
	msg := &database.PromptConversationMessage{
		ConversationID: "cv",
		Content:        "msg",
	}
	err := db.Core.NewInsert().Model(msg).Scan(ctx, msg)
	require.Nil(t, err)
	err = store.CreateConversation(ctx, database.PromptConversation{
		UserID:         123,
		ConversationID: "cv",
		Title:          "foo",
	})
	require.Nil(t, err)

	pc := &database.PromptConversation{}
	err = db.Core.NewSelect().Model(pc).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foo", pc.Title)

	pc, err = store.GetConversationByID(ctx, 123, "cv", false)
	require.Nil(t, err)
	require.Equal(t, "foo", pc.Title)
	require.Nil(t, pc.Messages)
	pc, err = store.GetConversationByID(ctx, 123, "cv", true)
	require.Nil(t, err)
	require.Equal(t, "foo", pc.Title)
	require.Equal(t, 1, len(pc.Messages))
	require.Equal(t, "msg", pc.Messages[0].Content)

	pc.Title = "bar"
	err = store.UpdateConversation(ctx, *pc)
	require.Nil(t, err)
	pc = &database.PromptConversation{}
	err = db.Core.NewSelect().Model(pc).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "bar", pc.Title)

	pcs, err := store.FindConversationsByUserID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, 1, len(pcs))
	require.Equal(t, "bar", pcs[0].Title)

	_, err = store.SaveConversationMessage(ctx, database.PromptConversationMessage{
		ConversationID: pc.ConversationID,
		Content:        "foobar",
	})
	require.Nil(t, err)

	pc, err = store.GetConversationByID(ctx, 123, "cv", true)
	require.Nil(t, err)
	require.Equal(t, 2, len(pc.Messages))

	err = store.LikeMessageByID(ctx, msg.ID)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(msg).WherePK().Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, true, msg.UserLike)
	err = store.LikeMessageByID(ctx, msg.ID)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(msg).WherePK().Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, false, msg.UserLike)

	err = store.HateMessageByID(ctx, msg.ID)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(msg).WherePK().Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, true, msg.UserHate)
	err = store.HateMessageByID(ctx, msg.ID)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(msg).WherePK().Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, false, msg.UserHate)

	err = store.DeleteConversationsByID(ctx, 123, pc.ConversationID)
	require.Nil(t, err)
	_, err = store.GetConversationByID(ctx, 123, "cv", false)
	require.NotNil(t, err)
}

func TestPromptConversationStore_GetByUUID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPromptConversation)

	ctx := context.TODO()

	store := database.NewPromptConversationStoreWithDB(db)
	msg := &database.PromptConversationMessage{
		ConversationID: "cv",
		Content:        "msg",
	}
	err := db.Core.NewInsert().Model(msg).Scan(ctx, msg)
	require.Nil(t, err)

	err = store.CreateConversation(ctx, database.PromptConversation{
		UserID:         123,
		ConversationID: "cv",
		Title:          "foo",
	})
	require.Nil(t, err)

	conversation, err := store.GetByUUID(ctx, "cv", true)
	require.Nil(t, err)
	require.Equal(t, 1, len(conversation.Messages))
}

// sqlFixturesPromptConversation shares exact SQL and columns and decodes only the selected test.
var sqlFixturesPromptConversation = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertPromptConversationMessages_f7314fb": `INSERT INTO "prompt_conversation_messages" ("id", "conversation_id", "role", "content", "user_like", "user_hate", "created_at", "updated_at") VALUES (DEFAULT, 'cv', '', 'msg', FALSE, FALSE, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertPromptConversations_c80e247":        `INSERT INTO "prompt_conversations" ("id", "user_id", "conversation_id", "title", "created_at", "updated_at", "deleted_at") VALUES (DEFAULT, 123, 'cv', 'foo', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at", "deleted_at"`,
		"selectPromptConversations_d6c78fa":        `SELECT "prompt_conversation"."id", "prompt_conversation"."user_id", "prompt_conversation"."conversation_id", "prompt_conversation"."title", "prompt_conversation"."created_at", "prompt_conversation"."updated_at", "prompt_conversation"."deleted_at" FROM "prompt_conversations" AS "prompt_conversation" WHERE (user_id=123) AND "prompt_conversation"."deleted_at" IS NULL`,
		"selectPromptConversations_43c3958":        `SELECT "prompt_conversation"."id", "prompt_conversation"."user_id", "prompt_conversation"."conversation_id", "prompt_conversation"."title", "prompt_conversation"."created_at", "prompt_conversation"."updated_at", "prompt_conversation"."deleted_at" FROM "prompt_conversations" AS "prompt_conversation" WHERE (user_id = 123 and conversation_id = 'cv') AND "prompt_conversation"."deleted_at" IS NULL ORDER BY "id" desc`,
		"selectPromptConversationMessages_056825c": `SELECT "prompt_conversation_message"."id", "prompt_conversation_message"."conversation_id", "prompt_conversation_message"."role", "prompt_conversation_message"."content", "prompt_conversation_message"."user_like", "prompt_conversation_message"."user_hate", "prompt_conversation_message"."created_at", "prompt_conversation_message"."updated_at" FROM "prompt_conversation_messages" AS "prompt_conversation_message" WHERE ("prompt_conversation_message"."conversation_id" IN ('cv'))`,
		"selectPromptConversationMessages_19bb587": `SELECT "prompt_conversation_message"."id", "prompt_conversation_message"."conversation_id", "prompt_conversation_message"."role", "prompt_conversation_message"."content", "prompt_conversation_message"."user_like", "prompt_conversation_message"."user_hate", "prompt_conversation_message"."created_at", "prompt_conversation_message"."updated_at" FROM "prompt_conversation_messages" AS "prompt_conversation_message" WHERE ("prompt_conversation_message"."id" = 1)`,
	},
	Columns: map[string][]string{
		"promptConversationsFields_59b25ec":        {"id", "user_id", "conversation_id", "title", "created_at", "updated_at", "deleted_at"},
		"promptConversationMessagesFields_07fda55": {"id", "conversation_id", "role", "content", "user_like", "user_hate", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestPromptConversationStore_CRUD": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"insertPromptConversationMessages_f7314fb"},
{"tx":"begin"},
{"columns":["id","created_at","updated_at","deleted_at"],"rows":[[1,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"},null]],"sql_ref":"insertPromptConversations_c80e247"},
{"tx":"commit"},
{"rows":[[1,123,"cv","foo",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"},null]],"sql_ref":"selectPromptConversations_d6c78fa","columns_ref":"promptConversationsFields_59b25ec"},
{"rows":[[1,123,"cv","foo",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"},null]],"sql_ref":"selectPromptConversations_43c3958","columns_ref":"promptConversationsFields_59b25ec"},
{"rows":[[1,123,"cv","foo",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"},null]],"sql_ref":"selectPromptConversations_43c3958","columns_ref":"promptConversationsFields_59b25ec"},
{"rows":[[1,"cv","","msg",false,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"selectPromptConversationMessages_056825c","columns_ref":"promptConversationMessagesFields_07fda55"},
{"sql":"UPDATE \"prompt_conversations\" AS \"prompt_conversation\" SET \"user_id\" = 123, \"conversation_id\" = 'cv', \"title\" = 'bar', \"updated_at\" = '{{timestamp}}', \"deleted_at\" = NULL WHERE (user_id = 123) AND (conversation_id = 'cv') AND \"prompt_conversation\".\"deleted_at\" IS NULL","affected":1},
{"rows":[[1,123,"cv","bar",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.610393Z"},null]],"sql_ref":"selectPromptConversations_d6c78fa","columns_ref":"promptConversationsFields_59b25ec"},
{"sql":"SELECT \"prompt_conversation\".\"id\", \"prompt_conversation\".\"user_id\", \"prompt_conversation\".\"conversation_id\", \"prompt_conversation\".\"title\", \"prompt_conversation\".\"created_at\", \"prompt_conversation\".\"updated_at\", \"prompt_conversation\".\"deleted_at\" FROM \"prompt_conversations\" AS \"prompt_conversation\" WHERE (user_id = 123) AND \"prompt_conversation\".\"deleted_at\" IS NULL ORDER BY \"id\" desc","rows":[[1,123,"cv","bar",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.610393Z"},null]],"columns_ref":"promptConversationsFields_59b25ec"},
{"sql":"INSERT INTO \"prompt_conversation_messages\" (\"id\", \"conversation_id\", \"role\", \"content\", \"user_like\", \"user_hate\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cv', '', 'foobar', FALSE, FALSE, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]]},
{"rows":[[1,123,"cv","bar",{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.610393Z"},null]],"sql_ref":"selectPromptConversations_43c3958","columns_ref":"promptConversationsFields_59b25ec"},
{"sql_ref":"selectPromptConversationMessages_056825c","columns_ref":"promptConversationMessagesFields_07fda55","rows":[
  [1,"cv","","msg",false,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}],
  [2,"cv","","foobar",false,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]
]},
{"sql":"update prompt_conversation_messages set user_like=NOT user_like where id = 1","affected":1},
{"rows":[[1,"cv","","msg",true,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"selectPromptConversationMessages_19bb587","columns_ref":"promptConversationMessagesFields_07fda55"},
{"sql":"update prompt_conversation_messages set user_like=NOT user_like where id = 1","affected":1},
{"rows":[[1,"cv","","msg",false,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"selectPromptConversationMessages_19bb587","columns_ref":"promptConversationMessagesFields_07fda55"},
{"sql":"update prompt_conversation_messages set user_hate=NOT user_hate where id = 1","affected":1},
{"rows":[[1,"cv","","msg",false,true,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"selectPromptConversationMessages_19bb587","columns_ref":"promptConversationMessagesFields_07fda55"},
{"sql":"update prompt_conversation_messages set user_hate=NOT user_hate where id = 1","affected":1},
{"rows":[[1,"cv","","msg",false,false,{"time":"2026-11-04T17:38:18.606862Z"},{"time":"2026-11-04T17:38:18.606862Z"}]],"sql_ref":"selectPromptConversationMessages_19bb587","columns_ref":"promptConversationMessagesFields_07fda55"},
{"tx":"begin"},
{"sql":"DELETE FROM \"prompt_conversations\" AS \"prompt_conversation\" WHERE (user_id = 123 and conversation_id = 'cv')","affected":1},
{"sql":"DELETE FROM \"prompt_conversation_messages\" AS \"prompt_conversation_message\" WHERE (conversation_id = 'cv')","affected":2},
{"tx":"commit"},
{"sql_ref":"selectPromptConversations_43c3958","columns_ref":"promptConversationsFields_59b25ec"}
]`,
		},
		"TestPromptConversationStore_GetByUUID": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:18.648708Z"},{"time":"2026-11-04T17:38:18.648708Z"}]],"sql_ref":"insertPromptConversationMessages_f7314fb"},
{"tx":"begin"},
{"columns":["id","created_at","updated_at","deleted_at"],"rows":[[2,{"time":"2026-11-04T17:38:18.648708Z"},{"time":"2026-11-04T17:38:18.648708Z"},null]],"sql_ref":"insertPromptConversations_c80e247"},
{"tx":"commit"},
{"sql":"SELECT \"prompt_conversation\".\"id\", \"prompt_conversation\".\"user_id\", \"prompt_conversation\".\"conversation_id\", \"prompt_conversation\".\"title\", \"prompt_conversation\".\"created_at\", \"prompt_conversation\".\"updated_at\", \"prompt_conversation\".\"deleted_at\" FROM \"prompt_conversations\" AS \"prompt_conversation\" WHERE (conversation_id = 'cv') AND \"prompt_conversation\".\"deleted_at\" IS NULL ORDER BY \"id\" desc","rows":[[2,123,"cv","foo",{"time":"2026-11-04T17:38:18.648708Z"},{"time":"2026-11-04T17:38:18.648708Z"},null]],"columns_ref":"promptConversationsFields_59b25ec"},
{"rows":[[3,"cv","","msg",false,false,{"time":"2026-11-04T17:38:18.648708Z"},{"time":"2026-11-04T17:38:18.648708Z"}]],"sql_ref":"selectPromptConversationMessages_056825c","columns_ref":"promptConversationMessagesFields_07fda55"}
]`,
		},
	},
})
