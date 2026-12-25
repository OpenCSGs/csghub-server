package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestDiscussionStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDiscussion)

	ctx := context.TODO()

	store := database.NewDiscussionStoreWithDB(db)
	_, err := store.Create(ctx, database.Discussion{
		Title:              "dis",
		DiscussionableType: "zzz",
		DiscussionableID:   123,
	})
	require.Nil(t, err)
	ds := &database.Discussion{}
	err = db.Core.NewSelect().Model(ds).Where("title=?", "dis").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "dis", ds.Title)

	ds, err = store.FindByID(ctx, ds.ID)
	require.Nil(t, err)
	require.Equal(t, "dis", ds.Title)

	err = store.UpdateByID(ctx, ds.ID, "foo")
	require.Nil(t, err)
	ds, err = store.FindByID(ctx, ds.ID)
	require.Nil(t, err)
	require.Equal(t, "foo", ds.Title)

	dss, _, err := store.FindByDiscussionableID(ctx, "zzz", 123, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(dss))
	dss, _, err = store.FindByDiscussionableID(ctx, "zzz", 456, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 0, len(dss))

	_, err = store.CreateComment(ctx, database.Comment{
		CommentableID:   ds.ID,
		CommentableType: database.CommentableTypeDiscussion,
		Content:         "foobar",
	})
	require.Nil(t, err)
	cm := &database.Comment{}
	err = db.Core.NewSelect().Model(cm).Where("content=?", "foobar").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foobar", cm.Content)

	cm, err = store.FindCommentByID(ctx, cm.ID)
	require.Nil(t, err)
	require.Equal(t, "foobar", cm.Content)

	err = store.UpdateComment(ctx, cm.ID, "barfoo")
	require.Nil(t, err)
	cm, err = store.FindCommentByID(ctx, cm.ID)
	require.Nil(t, err)
	require.Equal(t, "barfoo", cm.Content)

	err = store.DeleteComment(ctx, cm.ID)
	require.Nil(t, err)
	_, err = store.FindCommentByID(ctx, cm.ID)
	require.NotNil(t, err)
	require.True(t, errors.Is(err, errorx.ErrDatabaseNoRows))

	err = store.DeleteByID(ctx, ds.ID)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, ds.ID)
	require.NotNil(t, err)
	require.True(t, errors.Is(err, errorx.ErrDatabaseNoRows))
}

// TestDiscussionStore_CommentMediaFailureAndDeleteContract checks business decisions and ordered SQL calls with mocks.
func TestDiscussionStore_CommentMediaFailureAndDeleteContract(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDiscussion)
	ctx := context.Background()
	store := database.NewDiscussionStoreWithDB(db)

	discussion, err := store.Create(ctx, database.Discussion{
		Title: "media discussion", DiscussionableType: database.DiscussionableTypeRepo, DiscussionableID: 1,
	})
	require.NoError(t, err)
	items := []types.CommentMediaItem{{DataID: "data-1", TaskID: "task-1", MediaType: types.MediaTypeAudio}}
	_, err = db.Core.NewInsert().Model(&database.MediaModeration{
		ResourceKey: "resource-1", DataID: "data-1", Seed: "seed-1", TaskID: "task-1",
		MediaType: types.MediaTypeAudio, Status: database.MediaModerationStatusPending,
	}).Exec(ctx)
	require.NoError(t, err)

	comment, err := store.CreateCommentWithMedia(ctx, database.Comment{
		Content: "pending media", CommentableID: discussion.ID, CommentableType: database.CommentableTypeDiscussion,
	}, items)
	require.NoError(t, err)

	var link database.CommentMedia
	require.NoError(t, db.Core.NewSelect().Model(&link).Where("comment_id = ?", comment.ID).Scan(ctx))
	require.Equal(t, "data-1", link.DataID)

	_, err = store.CreateCommentWithMedia(ctx, database.Comment{
		Content: "must roll back", CommentableID: discussion.ID, CommentableType: database.CommentableTypeDiscussion,
	}, []types.CommentMediaItem{{DataID: "invalid-data", MediaType: types.MediaType("invalid")}})
	require.ErrorContains(t, err, "comment_media_media_type_chk")

	require.NoError(t, store.DeleteComment(ctx, comment.ID))
}

func TestDiscussionStore_FindVisibleDiscussionCommentsPaginatesBeforeReturning(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDiscussion)

	ctx := context.Background()
	store := database.NewDiscussionStoreWithDB(db)

	discussion, err := store.Create(ctx, database.Discussion{
		Title: "visible pagination", DiscussionableType: database.DiscussionableTypeRepo, DiscussionableID: 1,
	})
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.MediaModeration{
		ResourceKey: "pending-resource", DataID: "pending-data", Seed: "seed",
		MediaType: types.MediaTypeVideo, Status: database.MediaModerationStatusPending,
	}).Exec(ctx)
	require.NoError(t, err)

	_, err = store.CreateComment(ctx, database.Comment{
		Content: "visible older", CommentableID: discussion.ID, CommentableType: database.CommentableTypeDiscussion,
	})
	require.NoError(t, err)
	_, err = store.CreateCommentWithMedia(ctx, database.Comment{
		Content: "hidden newest", CommentableID: discussion.ID, CommentableType: database.CommentableTypeDiscussion,
	}, []types.CommentMediaItem{{DataID: "pending-data", MediaType: types.MediaTypeVideo}})
	require.NoError(t, err)

	comments, total, err := store.FindVisibleDiscussionComments(ctx, database.FindVisibleCommentsReq{
		DiscussionID: discussion.ID, CurrentUser: "", Per: 1, Page: 1,
	})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, comments, 1)
	require.Equal(t, "visible older", comments[0].Content)
}

// sqlFixturesDiscussion shares exact SQL and columns and decodes only the selected test.
var sqlFixturesDiscussion = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectDiscussions_36f29e7": `SELECT "discussion"."id", "discussion"."user_id", "discussion"."title", "discussion"."discussionable_id", "discussion"."discussionable_type", "discussion"."comment_count", "discussion"."deleted_at", "discussion"."created_at", "discussion"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "discussions" AS "discussion" LEFT JOIN "users" AS "user" ON ("user"."id" = "discussion"."user_id") AND "user"."deleted_at" IS NULL WHERE (discussion.id = 1)`,
		"selectDiscussions_729e79f": `SELECT "discussion"."id", "discussion"."user_id", "discussion"."title", "discussion"."discussionable_id", "discussion"."discussionable_type", "discussion"."comment_count", "discussion"."deleted_at", "discussion"."created_at", "discussion"."updated_at" FROM "discussions" AS "discussion" WHERE (id = 1) FOR UPDATE NOWAIT`,
		"selectComments_c2d1356":    `SELECT "comment"."id", "comment"."content", "comment"."commentable_type", "comment"."commentable_id", "comment"."user_id", "comment"."deleted_at", "comment"."created_at", "comment"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "comments" AS "comment" LEFT JOIN "users" AS "user" ON ("user"."id" = "comment"."user_id") AND "user"."deleted_at" IS NULL WHERE (comment.id = 1)`,
		"selectComments_372b675":    `SELECT "comment"."id", "comment"."content", "comment"."commentable_type", "comment"."commentable_id", "comment"."user_id", "comment"."deleted_at", "comment"."created_at", "comment"."updated_at" FROM "comments" AS "comment" WHERE (id = 1) FOR UPDATE NOWAIT`,
		"selectDiscussions_3610d5f": `SELECT "discussion"."id", "discussion"."user_id", "discussion"."title", "discussion"."discussionable_id", "discussion"."discussionable_type", "discussion"."comment_count", "discussion"."deleted_at", "discussion"."created_at", "discussion"."updated_at" FROM "discussions" AS "discussion" WHERE (id = 2) FOR UPDATE NOWAIT`,
	},
	Columns: map[string][]string{
		"discussionsFields_f3389d3": {"id", "user_id", "title", "discussionable_id", "discussionable_type", "comment_count", "deleted_at", "created_at", "updated_at"},
		"discussionsFields_00eb565": {"id", "user_id", "title", "discussionable_id", "discussionable_type", "comment_count", "deleted_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"commentsFields_fc89768":    {"id", "content", "commentable_type", "commentable_id", "user_id", "deleted_at", "created_at", "updated_at"},
		"commentsFields_0b3519a":    {"id", "content", "commentable_type", "commentable_id", "user_id", "deleted_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestDiscussionStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"discussions\" (\"id\", \"user_id\", \"title\", \"discussionable_id\", \"discussionable_type\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'dis', 123, 'zzz', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","comment_count","deleted_at","created_at","updated_at"],"rows":[[1,0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]]},
{"sql":"SELECT \"discussion\".\"id\", \"discussion\".\"user_id\", \"discussion\".\"title\", \"discussion\".\"discussionable_id\", \"discussion\".\"discussionable_type\", \"discussion\".\"comment_count\", \"discussion\".\"deleted_at\", \"discussion\".\"created_at\", \"discussion\".\"updated_at\" FROM \"discussions\" AS \"discussion\" WHERE (title='dis')","rows":[[1,0,"dis",123,"zzz",0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]],"columns_ref":"discussionsFields_f3389d3"},
{"rows":[[1,0,"dis",123,"zzz",0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectDiscussions_36f29e7","columns_ref":"discussionsFields_00eb565"},
{"sql":"UPDATE \"discussions\" AS \"discussion\" SET title = 'foo' WHERE (id = 1)","affected":1},
{"rows":[[1,0,"foo",123,"zzz",0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectDiscussions_36f29e7","columns_ref":"discussionsFields_00eb565"},
{"sql":"SELECT count(*) FROM \"discussions\" AS \"discussion\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"discussion\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (discussionable_type = 'zzz' AND discussionable_id = 123)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"discussion\".\"id\", \"discussion\".\"user_id\", \"discussion\".\"title\", \"discussion\".\"discussionable_id\", \"discussion\".\"discussionable_type\", \"discussion\".\"comment_count\", \"discussion\".\"deleted_at\", \"discussion\".\"created_at\", \"discussion\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"discussions\" AS \"discussion\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"discussion\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (discussionable_type = 'zzz' AND discussionable_id = 123) ORDER BY \"created_at\" DESC LIMIT 10","rows":[[1,0,"foo",123,"zzz",0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"discussionsFields_00eb565"},
{"sql":"SELECT count(*) FROM \"discussions\" AS \"discussion\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"discussion\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (discussionable_type = 'zzz' AND discussionable_id = 456)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"discussion\".\"id\", \"discussion\".\"user_id\", \"discussion\".\"title\", \"discussion\".\"discussionable_id\", \"discussion\".\"discussionable_type\", \"discussion\".\"comment_count\", \"discussion\".\"deleted_at\", \"discussion\".\"created_at\", \"discussion\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"discussions\" AS \"discussion\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"discussion\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (discussionable_type = 'zzz' AND discussionable_id = 456) ORDER BY \"created_at\" DESC LIMIT 10","columns_ref":"discussionsFields_00eb565"},
{"tx":"begin"},
{"sql":"INSERT INTO \"comments\" (\"id\", \"content\", \"commentable_type\", \"commentable_id\", \"user_id\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'foobar', 'discussion', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]]},
{"rows":[[1,0,"foo",123,"zzz",0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]],"sql_ref":"selectDiscussions_729e79f","columns_ref":"discussionsFields_f3389d3"},
{"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count + 1 WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"comment\".\"id\", \"comment\".\"content\", \"comment\".\"commentable_type\", \"comment\".\"commentable_id\", \"comment\".\"user_id\", \"comment\".\"deleted_at\", \"comment\".\"created_at\", \"comment\".\"updated_at\" FROM \"comments\" AS \"comment\" WHERE (content='foobar')","rows":[[1,"foobar","discussion",1,0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]],"columns_ref":"commentsFields_fc89768"},
{"rows":[[1,"foobar","discussion",1,0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectComments_c2d1356","columns_ref":"commentsFields_0b3519a"},
{"sql":"UPDATE \"comments\" AS \"comment\" SET content = 'barfoo' WHERE (id = 1)","affected":1},
{"rows":[[1,"barfoo","discussion",1,0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectComments_c2d1356","columns_ref":"commentsFields_0b3519a"},
{"tx":"begin"},
{"rows":[[1,"barfoo","discussion",1,0,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]],"sql_ref":"selectComments_372b675","columns_ref":"commentsFields_fc89768"},
{"sql":"DELETE FROM \"comment_media\" AS \"cm\" WHERE (comment_id = 1)","affected":0},
{"sql":"DELETE FROM \"comments\" AS \"comment\" WHERE (id = 1)","affected":1},
{"rows":[[1,0,"foo",123,"zzz",1,null,{"time":"2026-11-04T17:38:15.259625Z"},{"time":"2026-11-04T17:38:15.259625Z"}]],"sql_ref":"selectDiscussions_729e79f","columns_ref":"discussionsFields_f3389d3"},
{"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count - 1 WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql_ref":"selectComments_c2d1356","columns_ref":"commentsFields_0b3519a"},
{"sql":"DELETE FROM \"discussions\" AS \"discussion\" WHERE (id = 1)","affected":1},
{"sql_ref":"selectDiscussions_36f29e7","columns_ref":"discussionsFields_00eb565"}
]`,
		},
		"TestDiscussionStore_FindVisibleDiscussionCommentsPaginatesBeforeReturning": {
			"default": `[
{"sql":"INSERT INTO \"discussions\" (\"id\", \"user_id\", \"title\", \"discussionable_id\", \"discussionable_type\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'visible pagination', 1, 'repo', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","comment_count","deleted_at","created_at","updated_at"],"rows":[[2,0,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]]},
{"sql":"INSERT INTO \"media_moderations\" (\"id\", \"resource_key\", \"data_id\", \"seed\", \"task_id\", \"media_type\", \"status\", \"reason\", \"last_attempt_at\", \"submitted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'pending-resource', 'pending-data', 'seed', DEFAULT, 'video', 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"task_id\", \"reason\", \"last_attempt_at\", \"submitted_at\", \"created_at\", \"updated_at\"","columns":["id","task_id","reason","last_attempt_at","submitted_at","created_at","updated_at"],"rows":[[1,"","",null,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"comments\" (\"id\", \"content\", \"commentable_type\", \"commentable_id\", \"user_id\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'visible older', 'discussion', 2, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]]},
{"rows":[[2,0,"visible pagination",1,"repo",0,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]],"sql_ref":"selectDiscussions_3610d5f","columns_ref":"discussionsFields_f3389d3"},
{"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count + 1 WHERE (id = 2)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"comments\" (\"id\", \"content\", \"commentable_type\", \"commentable_id\", \"user_id\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'hidden newest', 'discussion', 2, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]]},
{"sql":"INSERT INTO \"comment_media\" AS \"cm\" (\"comment_id\", \"data_id\", \"media_type\", \"created_at\") VALUES (3, 'pending-data', 'video', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING \"created_at\"","columns":["created_at"],"rows":[[{"time":"2026-11-04T17:38:15.301882Z"}]]},
{"rows":[[2,0,"visible pagination",1,"repo",1,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"}]],"sql_ref":"selectDiscussions_3610d5f","columns_ref":"discussionsFields_f3389d3"},
{"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count + 1 WHERE (id = 2)","affected":1},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"comments\" AS \"comment\" WHERE (commentable_type = 'discussion' AND commentable_id = 2) AND ((NOT EXISTS ( SELECT 1 FROM comment_media AS cm LEFT JOIN media_moderations AS mm ON mm.data_id = cm.data_id WHERE cm.comment_id = comment.id AND COALESCE(mm.status, '') <> 'pass' ) OR EXISTS ( SELECT 1 FROM users AS u WHERE u.id = comment.user_id AND u.username = '' )))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"comment\".\"id\", \"comment\".\"content\", \"comment\".\"commentable_type\", \"comment\".\"commentable_id\", \"comment\".\"user_id\", \"comment\".\"deleted_at\", \"comment\".\"created_at\", \"comment\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"comments\" AS \"comment\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"comment\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (commentable_type = 'discussion' AND commentable_id = 2) AND ((NOT EXISTS ( SELECT 1 FROM comment_media AS cm LEFT JOIN media_moderations AS mm ON mm.data_id = cm.data_id WHERE cm.comment_id = comment.id AND COALESCE(mm.status, '') <> 'pass' ) OR EXISTS ( SELECT 1 FROM users AS u WHERE u.id = comment.user_id AND u.username = '' ))) ORDER BY \"comment\".\"created_at\" DESC LIMIT 1","rows":[[2,"visible older","discussion",2,0,null,{"time":"2026-11-04T17:38:15.301882Z"},{"time":"2026-11-04T17:38:15.301882Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"commentsFields_0b3519a"}
]`,
		},
		"TestDiscussionStore_CommentMediaFailureAndDeleteContract": {
			"default": `[
{"columns":["id","comment_count","deleted_at","created_at","updated_at"],"rows":[[1,0,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql":"INSERT INTO \"discussions\" (\"id\", \"user_id\", \"title\", \"discussionable_id\", \"discussionable_type\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'media discussion', 1, 'repo', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"comment_count\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","reason","last_attempt_at","submitted_at","created_at","updated_at"],"rows":[[1,"",null,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql":"INSERT INTO \"media_moderations\" (\"id\", \"resource_key\", \"data_id\", \"seed\", \"task_id\", \"media_type\", \"status\", \"reason\", \"last_attempt_at\", \"submitted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'resource-1', 'data-1', 'seed-1', 'task-1', 'audio', 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"reason\", \"last_attempt_at\", \"submitted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql":"INSERT INTO \"comments\" (\"id\", \"content\", \"commentable_type\", \"commentable_id\", \"user_id\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'pending media', 'discussion', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["created_at"],"rows":[[{"clock_offset_us":2883}]],"sql":"INSERT INTO \"comment_media\" AS \"cm\" (\"comment_id\", \"data_id\", \"media_type\", \"created_at\") VALUES (1, 'data-1', 'audio', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING \"created_at\""},
{"rows":[[1,0,"media discussion",1,"repo",0,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql_ref":"selectDiscussions_729e79f","columns_ref":"discussionsFields_f3389d3"},
{"affected":1,"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count + 1 WHERE (id = 1)"},
{"tx":"commit"},
{"columns":["comment_id","data_id","media_type","created_at"],"rows":[[1,"data-1","audio",{"clock_offset_us":2883}]],"sql":"SELECT \"cm\".\"comment_id\", \"cm\".\"data_id\", \"cm\".\"media_type\", \"cm\".\"created_at\" FROM \"comment_media\" AS \"cm\" WHERE (comment_id = 1)"},
{"tx":"begin"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql":"INSERT INTO \"comments\" (\"id\", \"content\", \"commentable_type\", \"commentable_id\", \"user_id\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'must roll back', 'discussion', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["error"],"error":"ERROR: new row for relation \"comment_media\" violates check constraint \"comment_media_media_type_chk\" (SQLSTATE=23514)","sql":"INSERT INTO \"comment_media\" AS \"cm\" (\"comment_id\", \"data_id\", \"media_type\", \"created_at\") VALUES (2, 'invalid-data', 'invalid', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING \"created_at\"","pg_error":{"S":"ERROR","C":"23514","M":"new row for relation \"comment_media\" violates check constraint \"comment_media_media_type_chk\"","t":"comment_media","n":"comment_media_media_type_chk"}},
{"tx":"rollback"},
{"tx":"begin"},
{"rows":[[1,"pending media","discussion",1,0,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql_ref":"selectComments_372b675","columns_ref":"commentsFields_fc89768"},
{"affected":1,"sql":"DELETE FROM \"comment_media\" AS \"cm\" WHERE (comment_id = 1)"},
{"affected":1,"sql":"DELETE FROM \"comments\" AS \"comment\" WHERE (id = 1)"},
{"rows":[[1,0,"media discussion",1,"repo",1,null,{"clock_offset_us":2883},{"clock_offset_us":2883}]],"sql_ref":"selectDiscussions_729e79f","columns_ref":"discussionsFields_f3389d3"},
{"affected":1,"sql":"UPDATE \"discussions\" AS \"discussion\" SET comment_count = comment_count - 1 WHERE (id = 1)"},
{"tx":"commit"}
]`,
		},
	},
})
