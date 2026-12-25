package database_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
)

// TestUserTagStoreImpl_ResetUserTags owns setup and SQL expectations for each selected scenario.
func TestUserTagStoreImpl_ResetUserTags(t *testing.T) {
	t.Parallel()
	sqlFixturesUserTag.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		ctx := context.Background()
		testDB := newFixtureStoreDB(t, sqlFixturesUserTag)
		userTagStore := database.NewUserTagStoreWithDB(testDB)

		userId := int64(1)
		tagIDs := []int64{1, 2, 3}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "ResetUserTags", Run: func() {
			err := userTagStore.ResetUserTags(ctx, userId, tagIDs)
			if err != nil {
				t.Errorf("ResetUserTags failed, err: %v", err)
			}
		}})
		return fixtureCases
	})
}

func TestUserTagStoreImpl_GetUserRoutingTagsByUUID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	testDB := newFixtureStoreDB(t, sqlFixturesUserTag)

	userTagStore := database.NewUserTagStoreWithDB(testDB)

	// The suffix identifies the user in this SQL fixture.
	const suffix int64 = 1793813899690090000
	user := database.User{
		UUID:     fmt.Sprintf("routing-tags-user-%d", suffix),
		GitID:    suffix,
		Username: fmt.Sprintf("routing-tags-user-%d", suffix),
		NickName: "Routing Tags User",
		Email:    fmt.Sprintf("routing-tags-%d@example.com", suffix),
	}
	_, err := testDB.Core.NewInsert().Model(&user).Exec(ctx)
	require.Nil(t, err)

	// ensureTag resolves a tag by its unique key, inserting it only when it
	// does not exist yet: the user-scope seed migration already ships
	// low_priority, so a plain insert would violate idx_tags_name_category_scope.
	ensureTag := func(def database.Tag) *database.Tag {
		tag := def
		_, insertErr := testDB.Core.NewInsert().Model(&tag).
			On("CONFLICT (name, category, scope) DO NOTHING").
			Exec(ctx)
		require.Nil(t, insertErr)
		if tag.ID == 0 {
			tag = database.Tag{}
			selectErr := testDB.Core.NewSelect().Model(&tag).
				Where("name = ? AND category = ? AND scope = ?", def.Name, def.Category, def.Scope).
				Limit(1).
				Scan(ctx)
			require.Nil(t, selectErr)
		}
		return &tag
	}

	// One routing tag of each kind plus unrelated tags that must not be
	// returned: a topic tag, and a model-scope tag that happens to use the
	// priority:<n> naming (only user-scope tags may affect routing).
	tags := []database.Tag{
		{Name: "Automotive", Category: "topic", Group: "topic", Scope: "model"},
		{Name: types.UserTagLowPriority, Category: "user", Group: "user", Scope: "user"},
		{Name: types.UserTagPriorityPrefix + "50", Category: "user", Group: "user", Scope: "user"},
		{Name: types.UserTagPriorityPrefix + "99", Category: "topic", Group: "topic", Scope: "model"},
	}
	for i := range tags {
		tag := ensureTag(tags[i])
		_, err = testDB.Core.NewInsert().Model(&database.UserTag{UserID: user.ID, TagID: tag.ID}).Exec(ctx)
		require.Nil(t, err)
	}

	got, err := userTagStore.GetUserRoutingTagsByUUID(ctx, user.UUID)
	require.Nil(t, err)
	names := make([]string, 0, len(got))
	for _, tag := range got {
		names = append(names, tag.Name)
	}
	require.ElementsMatch(t, []string{types.UserTagLowPriority, "priority:50"}, names)
	require.Equal(t, 50, types.UserRoutingPriorityFromTags(names))

	// A user without routing tags yields no rows, and so does an unknown
	// uuid.
	plainUser := database.User{
		UUID:     fmt.Sprintf("plain-tags-user-%d", suffix),
		GitID:    suffix + 1,
		Username: fmt.Sprintf("plain-tags-user-%d", suffix),
		NickName: "Plain User",
		Email:    fmt.Sprintf("plain-tags-%d@example.com", suffix),
	}
	_, err = testDB.Core.NewInsert().Model(&plainUser).Exec(ctx)
	require.Nil(t, err)
	empty, err := userTagStore.GetUserRoutingTagsByUUID(ctx, plainUser.UUID)
	require.Nil(t, err)
	require.Empty(t, empty)
	missing, err := userTagStore.GetUserRoutingTagsByUUID(ctx, "no-such-uuid")
	require.Nil(t, err)
	require.Empty(t, missing)
}

// TestUserTagStoreImpl_ResetUserTagsPreservesRoutingTags covers the
// self-service tag reset used by the personal tag endpoint and the profile
// update path: operator-managed routing tags must survive it, so a restricted
// user cannot lift their own upstream isolation by clearing or overriding
// their tags.
func TestUserTagStoreImpl_ResetUserTagsPreservesRoutingTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	testDB := newFixtureStoreDB(t, sqlFixturesUserTag)

	userTagStore := database.NewUserTagStoreWithDB(testDB)

	const suffix int64 = 1793813899727928000
	user := database.User{
		UUID:     fmt.Sprintf("reset-routing-user-%d", suffix),
		GitID:    suffix,
		Username: fmt.Sprintf("reset-routing-user-%d", suffix),
		NickName: "Reset Routing User",
		Email:    fmt.Sprintf("reset-routing-%d@example.com", suffix),
	}
	_, err := testDB.Core.NewInsert().Model(&user).Exec(ctx)
	require.Nil(t, err)

	ensureTag := func(def database.Tag) *database.Tag {
		tag := def
		_, insertErr := testDB.Core.NewInsert().Model(&tag).
			On("CONFLICT (name, category, scope) DO NOTHING").
			Exec(ctx)
		require.Nil(t, insertErr)
		if tag.ID == 0 {
			tag = database.Tag{}
			selectErr := testDB.Core.NewSelect().Model(&tag).
				Where("name = ? AND category = ? AND scope = ?", def.Name, def.Category, def.Scope).
				Limit(1).
				Scan(ctx)
			require.Nil(t, selectErr)
		}
		return &tag
	}

	lowPriority := ensureTag(database.Tag{Name: types.UserTagLowPriority, Category: "user", Group: "user", Scope: "user"})
	tier := ensureTag(database.Tag{Name: types.UserTagPriorityPrefix + "50", Category: "user", Group: "user", Scope: "user"})
	profile := ensureTag(database.Tag{Name: fmt.Sprintf("profile-%d", suffix), Category: "user", Group: "user", Scope: "user"})
	for _, tag := range []*database.Tag{lowPriority, tier, profile} {
		_, err = testDB.Core.NewInsert().Model(&database.UserTag{UserID: user.ID, TagID: tag.ID}).Exec(ctx)
		require.Nil(t, err)
	}

	names := func() []string {
		tags, err := userTagStore.GetUserTags(ctx, user.ID)
		require.Nil(t, err)
		out := make([]string, 0, len(tags))
		for _, tag := range tags {
			out = append(out, tag.Name)
		}
		return out
	}
	want := []string{types.UserTagLowPriority, types.UserTagPriorityPrefix + "50", profile.Name}
	operatorReset := func(ids []int64) database.UserTagOperatorResetRequest {
		return database.UserTagOperatorResetRequest{
			UserID: user.ID, TagIDs: ids, OperatorID: user.UUID, UserUUID: user.UUID, UserName: user.Username,
		}
	}

	// Resetting with only the profile tag keeps both operator routing tags.
	require.Nil(t, userTagStore.ResetUserTags(ctx, user.ID, []int64{profile.ID}))
	require.ElementsMatch(t, want, names())

	// Granting a routing tag through the same entry point is ignored, and the
	// existing routing tags are neither duplicated nor removed.
	require.Nil(t, userTagStore.ResetUserTags(ctx, user.ID, []int64{profile.ID, tier.ID, lowPriority.ID}))
	require.ElementsMatch(t, want, names())

	// A same-named tag from another scope is not a routing entitlement: the
	// write-side guard matches scope='user' (like the read side), so the
	// self-service reset clears it as an ordinary label.
	modelScoped := ensureTag(database.Tag{Name: types.UserTagPriorityPrefix + "99", Category: "topic", Group: "topic", Scope: "model"})
	_, err = testDB.Core.NewInsert().Model(&database.UserTag{UserID: user.ID, TagID: modelScoped.ID}).Exec(ctx)
	require.Nil(t, err)

	// An empty reset clears self-service tags only.
	require.Nil(t, userTagStore.ResetUserTags(ctx, user.ID, nil))
	require.ElementsMatch(t, want[:2], names())

	// The operator path replaces the USER-SCOPE subset as requested (routing
	// tags included) but preserves tags of other scopes: the admin surface
	// never shows them, so saving must not delete them. The returned set is
	// the exact user-scope state that was replaced (read inside the tx).
	_, err = testDB.Core.NewInsert().Model(&database.UserTag{UserID: user.ID, TagID: modelScoped.ID}).Exec(ctx)
	require.Nil(t, err)
	before, err := userTagStore.ResetUserTagsAsOperator(ctx, operatorReset([]int64{tier.ID}))
	require.Nil(t, err)
	beforeNames := make([]string, 0, len(before))
	for _, tag := range before {
		beforeNames = append(beforeNames, tag.Name)
	}
	require.ElementsMatch(t, want[:2], beforeNames)
	require.ElementsMatch(t, []string{tier.Name, modelScoped.Name}, names())
	_, err = userTagStore.ResetUserTagsAsOperator(ctx, operatorReset([]int64{}))
	require.Nil(t, err)
	require.ElementsMatch(t, []string{modelScoped.Name}, names())

	var logs []database.AuditLog
	err = testDB.Core.NewSelect().Model(&logs).
		Where("table_name = ? AND resource_id = ?", "user_tags", user.UUID).
		Order("id ASC").Scan(ctx)
	require.Nil(t, err)
	require.Len(t, logs, 2)
	var firstBefore struct {
		TagIDs   []int64  `json:"tag_ids"`
		TagNames []string `json:"tag_names"`
	}
	var firstAfter struct {
		TagIDs []int64 `json:"tag_ids"`
	}
	var secondBefore struct {
		TagIDs   []int64  `json:"tag_ids"`
		TagNames []string `json:"tag_names"`
	}
	var secondAfter struct {
		TagIDs []int64 `json:"tag_ids"`
	}
	require.NoError(t, json.Unmarshal(logs[0].Before, &firstBefore))
	require.NoError(t, json.Unmarshal(logs[0].After, &firstAfter))
	require.NoError(t, json.Unmarshal(logs[1].Before, &secondBefore))
	require.NoError(t, json.Unmarshal(logs[1].After, &secondAfter))
	require.ElementsMatch(t, []int64{lowPriority.ID, tier.ID}, firstBefore.TagIDs)
	require.ElementsMatch(t, []string{lowPriority.Name, tier.Name}, firstBefore.TagNames)
	require.Equal(t, []int64{tier.ID}, firstAfter.TagIDs)
	require.Equal(t, []int64{tier.ID}, secondBefore.TagIDs)
	require.Equal(t, []string{tier.Name}, secondBefore.TagNames)
	require.NotNil(t, secondAfter.TagIDs)
	require.Empty(t, secondAfter.TagIDs)
}

// TestUserTagStoreImpl_OperatorResetReplacesPreviousTags checks business outcomes and ordered SQL calls with mocks.
func TestUserTagStoreImpl_OperatorResetReplacesPreviousTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	testDB := newFixtureStoreDB(t, sqlFixturesUserTag)
	userTagStore := database.NewUserTagStoreWithDB(testDB)

	suffix := time.Now().UnixNano()
	user := database.User{
		UUID:     fmt.Sprintf("concurrent-user-%d", suffix),
		GitID:    suffix,
		Username: fmt.Sprintf("concurrent-user-%d", suffix),
		NickName: "Concurrent User",
		Email:    fmt.Sprintf("concurrent-%d@example.com", suffix),
	}
	_, err := testDB.Core.NewInsert().Model(&user).Exec(ctx)
	require.Nil(t, err)

	ensureTag := func(def database.Tag) *database.Tag {
		tag := def
		_, insertErr := testDB.Core.NewInsert().Model(&tag).
			On("CONFLICT (name, category, scope) DO NOTHING").
			Exec(ctx)
		require.Nil(t, insertErr)
		if tag.ID == 0 {
			tag = database.Tag{}
			require.Nil(t, testDB.Core.NewSelect().Model(&tag).
				Where("name = ? AND category = ? AND scope = ?", def.Name, def.Category, def.Scope).
				Limit(1).Scan(ctx))
		}
		return &tag
	}
	low := ensureTag(database.Tag{Name: types.UserTagLowPriority, Category: "user", Group: "user", Scope: "user"})
	high := ensureTag(database.Tag{Name: types.UserTagPriorityPrefix + "100", Category: "user", Group: "user", Scope: "user"})

	for _, selected := range []*database.Tag{low, high, low} {
		_, err := userTagStore.ResetUserTagsAsOperator(ctx, database.UserTagOperatorResetRequest{UserID: user.ID, TagIDs: []int64{selected.ID}, OperatorID: user.UUID, UserUUID: user.UUID, UserName: user.Username})
		require.NoError(t, err)
		tags, err := userTagStore.GetUserTags(ctx, user.ID)
		require.NoError(t, err)
		require.Len(t, tags, 1)
		require.Equal(t, selected.ID, tags[0].ID)
	}
}

// TestUserTagStoreImpl_AuditFailureAndOperatorAttribution checks business decisions and ordered SQL calls with mocks.
func TestUserTagStoreImpl_AuditFailureAndOperatorAttribution(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.LoadConfig()
	require.NoError(t, err)
	prevAuditEnabled := cfg.AuditLog.Enabled
	cfg.AuditLog.Enabled = true
	t.Cleanup(func() { cfg.AuditLog.Enabled = prevAuditEnabled })
	testDB := newFixtureStoreDB(t, sqlFixturesUserTag)
	userTagStore := database.NewUserTagStoreWithDB(testDB)

	const suffix int64 = 1700000000000000000
	user := database.User{
		UUID:     fmt.Sprintf("audit-failure-user-%d", suffix),
		GitID:    suffix,
		Username: fmt.Sprintf("audit-failure-user-%d", suffix),
		NickName: "Audit Failure User",
		Email:    fmt.Sprintf("audit-failure-%d@example.com", suffix),
	}
	_, err = testDB.Core.NewInsert().Model(&user).Exec(ctx)
	require.NoError(t, err)
	beforeTag := database.Tag{Name: fmt.Sprintf("before-%d", suffix), Category: "user", Group: "user", Scope: "user"}
	afterTag := database.Tag{Name: fmt.Sprintf("after-%d", suffix), Category: "user", Group: "user", Scope: "user"}
	for _, tag := range []*database.Tag{&beforeTag, &afterTag} {
		_, err = testDB.Core.NewInsert().Model(tag).Exec(ctx)
		require.NoError(t, err)
	}
	_, err = testDB.Core.NewInsert().Model(&database.UserTag{UserID: user.ID, TagID: beforeTag.ID}).Exec(ctx)
	require.NoError(t, err)

	// The acting administrator supplies the audit identity; the resource names the target user.
	operator := database.User{
		UUID:     fmt.Sprintf("audit-operator-%d", suffix),
		GitID:    suffix + 1,
		Username: fmt.Sprintf("audit-operator-%d", suffix),
		NickName: "Audit Operator",
		Email:    fmt.Sprintf("audit-operator-%d@example.com", suffix),
	}
	_, err = testDB.Core.NewInsert().Model(&operator).Exec(ctx)
	require.NoError(t, err)

	_, err = userTagStore.ResetUserTagsAsOperator(ctx, database.UserTagOperatorResetRequest{
		UserID: user.ID, TagIDs: []int64{afterTag.ID}, OperatorID: user.UUID, UserUUID: user.UUID, UserName: user.Username,
	})
	require.ErrorContains(t, err, "insert user tag audit log")

	_, err = userTagStore.ResetUserTagsAsOperator(ctx, database.UserTagOperatorResetRequest{
		UserID: user.ID, TagIDs: []int64{afterTag.ID}, OperatorID: operator.UUID, UserUUID: user.UUID, UserName: operator.Username,
	})
	require.NoError(t, err)
	var logs []database.AuditLog
	require.NoError(t, testDB.Core.NewSelect().Model(&logs).
		Where("table_name = ? AND resource_id = ?", "user_tags", user.UUID).
		Scan(ctx))
	require.Len(t, logs, 1, "the aggregate audit event should replace per-row hook entries")
	require.Equal(t, enum.AuditActionUpdate, logs[0].Action)
	require.Equal(t, operator.UUID, logs[0].OperatorID, "audit operator must be the acting admin, not the target user")
	require.Equal(t, operator.Username, logs[0].UserName, "audit user_name must be the acting admin, not the target user")
	require.Equal(t, user.UUID, logs[0].ResourceID, "the audit resource is the target user")
	require.JSONEq(t, `{"tag_ids":[`+strconv.FormatInt(afterTag.ID, 10)+`]}`, string(logs[0].After))
}

// sqlFixturesUserTag shares exact SQL and columns and decodes only the selected test.
var sqlFixturesUserTag = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertTags_d98575e":      `INSERT INTO "tags" AS "tag" ("id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at") VALUES (DEFAULT, 'low_priority', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING "id", "created_at", "updated_at"`,
		"selectTags_c8c28cd":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" WHERE (name = 'low_priority' AND category = 'user' AND scope = 'user') LIMIT 1`,
		"insertTags_c60613a":      `INSERT INTO "tags" AS "tag" ("id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at") VALUES (DEFAULT, 'priority:50', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING "id", "created_at", "updated_at"`,
		"insertTags_c89b864":      `INSERT INTO "tags" AS "tag" ("id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at") VALUES (DEFAULT, 'priority:99', 'topic', 'topic', 'model', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING "id", "created_at", "updated_at"`,
		"insertUserTags_dbc4b58":  `INSERT INTO "user_tags" ("pk", "user_id", "tag_id", "created_at", "updated_at") VALUES (DEFAULT, 18, 326, DEFAULT, DEFAULT) RETURNING "pk", "created_at", "updated_at"`,
		"insertUserTags_274b733":  `INSERT INTO "user_tags" ("pk", "user_id", "tag_id", "created_at", "updated_at") VALUES (DEFAULT, 18, 327, DEFAULT, DEFAULT) RETURNING "pk", "created_at", "updated_at"`,
		"selectStatement_3dbb5fe": `SELECT pg_advisory_xact_lock(hashtextextended('user_tags:18', 0))`,
		"deleteUserTags_1f82675":  `DELETE FROM "user_tags" AS "user_tag" WHERE (user_id = 18) AND (tag_id NOT IN (SELECT routing_tag.id FROM tags AS routing_tag WHERE routing_tag.scope = 'user' AND (routing_tag.name = 'low_priority' OR routing_tag.name LIKE 'priority:%')))`,
		"selectTags_4f395c7":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" INNER JOIN user_tags ON user_tags.tag_id = tag.id WHERE (user_tags.user_id = 18)`,
		"insertUserTags_d722492":  `INSERT INTO "user_tags" ("pk", "user_id", "tag_id", "created_at", "updated_at") VALUES (DEFAULT, 18, 328, DEFAULT, DEFAULT) RETURNING "pk", "created_at", "updated_at"`,
		"selectTags_c8e9caa":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" INNER JOIN user_tags ON user_tags.tag_id = tag.id WHERE (user_tags.user_id = 18) AND (tag.scope = 'user')`,
		"deleteUserTags_1219822":  `DELETE FROM "user_tags" AS "user_tag" WHERE (user_id = 18) AND (tag_id IN (SELECT user_scope_tag.id FROM tags AS user_scope_tag WHERE user_scope_tag.scope = 'user'))`,
		"selectTags_872efcf":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" INNER JOIN user_tags ON user_tags.tag_id = tag.id WHERE (user_tags.user_id = 357) AND (tag.scope = 'user')`,
		"deleteUserTags_03d4907":  `DELETE FROM "user_tags" AS "user_tag" WHERE (user_id = 357) AND (tag_id IN (SELECT user_scope_tag.id FROM tags AS user_scope_tag WHERE user_scope_tag.scope = 'user'))`,
		"insertUserTags_f9ce66a":  `INSERT INTO "user_tags" ("pk", "user_id", "tag_id", "created_at", "updated_at") VALUES (DEFAULT, 357, 139, DEFAULT, DEFAULT) RETURNING "pk", "created_at", "updated_at"`,
		"selectTags_4e302b1":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" INNER JOIN user_tags ON user_tags.tag_id = tag.id WHERE (user_tags.user_id = 357)`,
		"selectTags_51d4e19":      `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" INNER JOIN user_tags ON user_tags.tag_id = tag.id WHERE (user_tags.user_id = 33) AND (tag.scope = 'user')`,
		"deleteUserTags_90d3d25":  `DELETE FROM "user_tags" AS "user_tag" WHERE (user_id = 33) AND (tag_id IN (SELECT user_scope_tag.id FROM tags AS user_scope_tag WHERE user_scope_tag.scope = 'user'))`,
		"insertUserTags_cad8e84":  `INSERT INTO "user_tags" ("pk", "user_id", "tag_id", "created_at", "updated_at") VALUES (DEFAULT, 33, 322, DEFAULT, DEFAULT) RETURNING "pk", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"usersFields_c38f2e8":     {"id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"tagsFields_e59c01e":      {"id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
		"auditLogsFields_e974390": {"id", "bearer_token", "ip_address", "auth_type", "created_at", "updated_at"},
		"auditLogsFields_18fe979": {"id", "table_name", "action", "operator_id", "before", "after", "user_name", "bearer_token", "ip_address", "auth_type", "resource_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestUserTagStoreImpl_GetUserRoutingTagsByUUID": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1793813899690090000, 'Routing Tags User', 'routing-tags-user-1793813899690090000', 'routing-tags-1793813899690090000@example.com', '', DEFAULT, 'routing-tags-user-1793813899690090000', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[16,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"tags\" AS \"tag\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Automotive', 'topic', 'topic', 'model', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[321,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]]},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 321, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]]},
{"columns":["id","created_at","updated_at"],"sql_ref":"insertTags_d98575e"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}]],"sql_ref":"selectTags_c8c28cd","columns_ref":"tagsFields_e59c01e"},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 139, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]]},
{"columns":["id","created_at","updated_at"],"rows":[[323,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]],"sql_ref":"insertTags_c60613a"},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 323, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]]},
{"columns":["id","created_at","updated_at"],"rows":[[324,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]],"sql_ref":"insertTags_c89b864"},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 324, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" INNER JOIN user_tags ON user_tags.tag_id = tag.id INNER JOIN users ON users.id = user_tags.user_id WHERE (users.uuid = 'routing-tags-user-1793813899690090000') AND ((tag.name = 'low_priority' OR tag.name LIKE 'priority:%')) AND (tag.scope = 'user')","columns_ref":"tagsFields_e59c01e","rows":[
  [139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}],
  [323,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]
]},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1793813899690090001, 'Plain User', 'plain-tags-user-1793813899690090000', 'plain-tags-1793813899690090000@example.com', '', DEFAULT, 'plain-tags-user-1793813899690090000', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[17,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:19.689793Z"},{"time":"2026-11-04T17:38:19.689793Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" INNER JOIN user_tags ON user_tags.tag_id = tag.id INNER JOIN users ON users.id = user_tags.user_id WHERE (users.uuid = 'plain-tags-user-1793813899690090000') AND ((tag.name = 'low_priority' OR tag.name LIKE 'priority:%')) AND (tag.scope = 'user')","columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" INNER JOIN user_tags ON user_tags.tag_id = tag.id INNER JOIN users ON users.id = user_tags.user_id WHERE (users.uuid = 'no-such-uuid') AND ((tag.name = 'low_priority' OR tag.name LIKE 'priority:%')) AND (tag.scope = 'user')","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestUserTagStoreImpl_ResetUserTags/ResetUserTags": {
			"default": `[
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"scope\" FROM \"tags\" AS \"tag\" WHERE (tag.id IN (1, 2, 3))","columns":["id","name","scope"],"rows":[[1,"image-classification","model"],[2,"image-segmentation","model"],[3,"ocr","model"]]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:1', 0))","affected":1},
{"sql":"DELETE FROM \"user_tags\" AS \"user_tag\" WHERE (user_id = 1) AND (tag_id NOT IN (SELECT routing_tag.id FROM tags AS routing_tag WHERE routing_tag.scope = 'user' AND (routing_tag.name = 'low_priority' OR routing_tag.name LIKE 'priority:%')))","affected":0},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 1, DEFAULT, DEFAULT), (DEFAULT, 1, 2, DEFAULT, DEFAULT), (DEFAULT, 1, 3, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:19.656132Z"},{"time":"2026-11-04T17:38:19.656132Z"}],[2,{"time":"2026-11-04T17:38:19.656132Z"},{"time":"2026-11-04T17:38:19.656132Z"}],[3,{"time":"2026-11-04T17:38:19.656132Z"},{"time":"2026-11-04T17:38:19.656132Z"}]]},
{"tx":"commit"}
]`,
		},
		"TestUserTagStoreImpl_ResetUserTagsPreservesRoutingTags": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1793813899727928000, 'Reset Routing User', 'reset-routing-user-1793813899727928000', 'reset-routing-1793813899727928000@example.com', '', DEFAULT, 'reset-routing-user-1793813899727928000', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[18,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"columns":["id","created_at","updated_at"],"sql_ref":"insertTags_d98575e"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}]],"sql_ref":"selectTags_c8c28cd","columns_ref":"tagsFields_e59c01e"},
{"columns":["id","created_at","updated_at"],"rows":[[326,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertTags_c60613a"},
{"sql":"INSERT INTO \"tags\" AS \"tag\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'profile-1793813899727928000', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[327,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]]},
{"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 18, 139, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\"","columns":["pk","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]]},
{"columns":["pk","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_dbc4b58"},
{"columns":["pk","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_274b733"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"scope\" FROM \"tags\" AS \"tag\" WHERE (tag.id IN (327))","columns":["id","name","scope"],"rows":[[327,"profile-1793813899727928000","user"]]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_3dbb5fe"},
{"affected":1,"sql_ref":"deleteUserTags_1f82675"},
{"columns":["pk","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_274b733"},
{"tx":"commit"},
{"sql_ref":"selectTags_4f395c7","columns_ref":"tagsFields_e59c01e","rows":[
  [139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}],
  [326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}],
  [327,"profile-1793813899727928000","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"scope\" FROM \"tags\" AS \"tag\" WHERE (tag.id IN (327, 326, 139))","columns":["id","name","scope"],"rows":[
  [139,"low_priority","user"],
  [326,"priority:50","user"],
  [327,"profile-1793813899727928000","user"]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_3dbb5fe"},
{"affected":1,"sql_ref":"deleteUserTags_1f82675"},
{"columns":["pk","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_274b733"},
{"tx":"commit"},
{"sql_ref":"selectTags_4f395c7","columns_ref":"tagsFields_e59c01e","rows":[
  [139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}],
  [326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}],
  [327,"profile-1793813899727928000","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]},
{"columns":["id","created_at","updated_at"],"rows":[[328,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertTags_c89b864"},
{"columns":["pk","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_d722492"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_3dbb5fe"},
{"affected":2,"sql_ref":"deleteUserTags_1f82675"},
{"tx":"commit"},
{"sql_ref":"selectTags_4f395c7","columns_ref":"tagsFields_e59c01e","rows":[
  [139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}],
  [326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]},
{"columns":["pk","created_at","updated_at"],"rows":[[14,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_d722492"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_3dbb5fe"},
{"sql_ref":"selectTags_c8e9caa","columns_ref":"tagsFields_e59c01e","rows":[
  [139,"low_priority","user","user","user",true,"低优先级","low_priority",{"time":"2026-11-04T17:38:06.418183Z"},{"time":"2026-11-04T17:38:06.418183Z"}],
  [326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]},
{"affected":2,"sql_ref":"deleteUserTags_1219822"},
{"columns":["pk","created_at","updated_at"],"rows":[[15,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"insertUserTags_dbc4b58"},
{"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'reset-routing-user-1793813899727928000', '{\"tag_ids\":[139,326],\"tag_names\":[\"low_priority\",\"priority:50\"]}', '{\"tag_ids\":[326]}', 'reset-routing-user-1793813899727928000', DEFAULT, DEFAULT, DEFAULT, 'reset-routing-user-1793813899727928000', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"sql_ref":"selectTags_4f395c7","columns_ref":"tagsFields_e59c01e","rows":[
  [326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}],
  [328,"priority:99","topic","topic","model",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_3dbb5fe"},
{"rows":[[326,"priority:50","user","user","user",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"selectTags_c8e9caa","columns_ref":"tagsFields_e59c01e"},
{"affected":1,"sql_ref":"deleteUserTags_1219822"},
{"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'reset-routing-user-1793813899727928000', '{\"tag_ids\":[326],\"tag_names\":[\"priority:50\"]}', '{\"tag_ids\":[]}', 'reset-routing-user-1793813899727928000', DEFAULT, DEFAULT, DEFAULT, 'reset-routing-user-1793813899727928000', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"rows":[[328,"priority:99","topic","topic","model",false,"","",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]],"sql_ref":"selectTags_4f395c7","columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"audit_log\".\"id\", \"audit_log\".\"table_name\", \"audit_log\".\"action\", \"audit_log\".\"operator_id\", \"audit_log\".\"before\", \"audit_log\".\"after\", \"audit_log\".\"user_name\", \"audit_log\".\"bearer_token\", \"audit_log\".\"ip_address\", \"audit_log\".\"auth_type\", \"audit_log\".\"resource_id\", \"audit_log\".\"created_at\", \"audit_log\".\"updated_at\" FROM \"audit_logs\" AS \"audit_log\" WHERE (table_name = 'user_tags' AND resource_id = 'reset-routing-user-1793813899727928000') ORDER BY \"id\" ASC","columns_ref":"auditLogsFields_18fe979","rows":[
  [1,"user_tags","update","reset-routing-user-1793813899727928000",{"text":"{\"tag_ids\": [139, 326], \"tag_names\": [\"low_priority\", \"priority:50\"]}"},{"text":"{\"tag_ids\": [326]}"},"reset-routing-user-1793813899727928000",null,null,null,"reset-routing-user-1793813899727928000",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}],
  [2,"user_tags","update","reset-routing-user-1793813899727928000",{"text":"{\"tag_ids\": [326], \"tag_names\": [\"priority:50\"]}"},{"text":"{\"tag_ids\": []}"},"reset-routing-user-1793813899727928000",null,null,null,"reset-routing-user-1793813899727928000",{"time":"2026-11-04T17:38:19.727762Z"},{"time":"2026-11-04T17:38:19.727762Z"}]
]}
]`,
		},
		"TestUserTagStoreImpl_OperatorResetReplacesPreviousTags": {
			"default": `[
{"rows":[[357,"active",null,"none",null,false,null,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, {{unixnano}}, 'Concurrent User', 'concurrent-user-{{unixnano}}', 'concurrent-{{unixnano}}@example.com', '', DEFAULT, 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"}],"columns_ref":"usersFields_c38f2e8"},
{"columns":["id","created_at","updated_at"],"rows":[],"sql_ref":"insertTags_d98575e"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"clock_offset_us":-538013633},{"clock_offset_us":-538013633}]],"sql_ref":"selectTags_c8c28cd","columns_ref":"tagsFields_e59c01e"},
{"columns":["id","created_at","updated_at"],"rows":[[328,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"tags\" AS \"tag\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'priority:100', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) ON CONFLICT (name, category, scope) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:357', 0))"},
{"rows":[],"sql_ref":"selectTags_872efcf","columns_ref":"tagsFields_e59c01e"},
{"affected":0,"sql_ref":"deleteUserTags_03d4907"},
{"columns":["pk","created_at","updated_at"],"rows":[[1,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql_ref":"insertUserTags_f9ce66a"},
{"rows":[[1,null,null,null,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'concurrent-user-{{unixnano}}', '{\"tag_ids\":[],\"tag_names\":[]}', '{\"tag_ids\":[139]}', 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"}],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"clock_offset_us":-538013633},{"clock_offset_us":-538013633}]],"sql_ref":"selectTags_4e302b1","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:357', 0))"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"clock_offset_us":-538013633},{"clock_offset_us":-538013633}]],"sql_ref":"selectTags_872efcf","columns_ref":"tagsFields_e59c01e"},
{"affected":1,"sql_ref":"deleteUserTags_03d4907"},
{"columns":["pk","created_at","updated_at"],"rows":[[2,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 357, 328, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\""},
{"rows":[[2,null,null,null,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'concurrent-user-{{unixnano}}', '{\"tag_ids\":[139],\"tag_names\":[\"low_priority\"]}', '{\"tag_ids\":[328]}', 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"}],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"rows":[[328,"priority:100","user","user","user",false,"","",{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql_ref":"selectTags_4e302b1","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:357', 0))"},
{"rows":[[328,"priority:100","user","user","user",false,"","",{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql_ref":"selectTags_872efcf","columns_ref":"tagsFields_e59c01e"},
{"affected":1,"sql_ref":"deleteUserTags_03d4907"},
{"columns":["pk","created_at","updated_at"],"rows":[[3,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql_ref":"insertUserTags_f9ce66a"},
{"rows":[[3,null,null,null,{"clock_offset_us":2666},{"clock_offset_us":2666}]],"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'concurrent-user-{{unixnano}}', '{\"tag_ids\":[328],\"tag_names\":[\"priority:100\"]}', '{\"tag_ids\":[139]}', 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, 'concurrent-user-{{unixnano}}', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"},{"kind":"unixnano","value":"1794636004740781000"}],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"rows":[[139,"low_priority","user","user","user",true,"低优先级","low_priority",{"clock_offset_us":-538013633},{"clock_offset_us":-538013633}]],"sql_ref":"selectTags_4e302b1","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestUserTagStoreImpl_AuditFailureAndOperatorAttribution": {
			"default": `[
{"rows":[[33,"active",null,"none",null,false,null,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, {{unixnano}}, 'Audit Failure User', 'audit-failure-user-{{unixnano}}', 'audit-failure-{{unixnano}}@example.com', '', DEFAULT, 'audit-failure-user-{{unixnano}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"}],"columns_ref":"usersFields_c38f2e8"},
{"columns":["id","created_at","updated_at"],"rows":[[321,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'before-{{unixnano}}', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000000"}]},
{"columns":["id","created_at","updated_at"],"rows":[[322,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'after-{{unixnano}}', 'user', 'user', 'user', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000000"}]},
{"columns":["pk","created_at","updated_at"],"rows":[[1,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"user_tags\" (\"pk\", \"user_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 33, 321, DEFAULT, DEFAULT) RETURNING \"pk\", \"created_at\", \"updated_at\""},
{"rows":[[34,"active",null,"none",null,false,null,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, {{unixnano}}, 'Audit Operator', 'audit-operator-{{unixnano}}', 'audit-operator-{{unixnano}}@example.com', '', DEFAULT, 'audit-operator-{{unixnano}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000001"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"}],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:33', 0))"},
{"rows":[[321,"before-1700000000000000000","user","user","user",false,"","",{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql_ref":"selectTags_51d4e19","columns_ref":"tagsFields_e59c01e"},
{"affected":1,"sql_ref":"deleteUserTags_90d3d25"},
{"columns":["pk","created_at","updated_at"],"rows":[[2,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql_ref":"insertUserTags_cad8e84"},
{"columns":["error"],"error":"ERROR: relation \"audit_logs\" does not exist (SQLSTATE=42P01)","sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'audit-failure-user-{{unixnano}}', '{\"tag_ids\":[321],\"tag_names\":[\"before-{{unixnano}}\"]}', '{\"tag_ids\":[322]}', 'audit-failure-user-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, 'audit-failure-user-{{unixnano}}', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"}]},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('user_tags:33', 0))"},
{"rows":[[321,"before-1700000000000000000","user","user","user",false,"","",{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql_ref":"selectTags_51d4e19","columns_ref":"tagsFields_e59c01e"},
{"affected":1,"sql_ref":"deleteUserTags_90d3d25"},
{"columns":["pk","created_at","updated_at"],"rows":[[3,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql_ref":"insertUserTags_cad8e84"},
{"rows":[[1,null,null,null,{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_tags', 'update', 'audit-operator-{{unixnano}}', '{\"tag_ids\":[321],\"tag_names\":[\"before-{{unixnano}}\"]}', '{\"tag_ids\":[322]}', 'audit-operator-{{unixnano}}', DEFAULT, DEFAULT, DEFAULT, 'audit-failure-user-{{unixnano}}', DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"auth_type\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"},{"kind":"unixnano","value":"1700000000000000000"}],"columns_ref":"auditLogsFields_e974390"},
{"tx":"commit"},
{"rows":[[1,"user_tags","update","audit-operator-1700000000000000000",{"bytes":"eyJ0YWdfaWRzIjogWzMyMV0sICJ0YWdfbmFtZXMiOiBbImJlZm9yZS0xNzAwMDAwMDAwMDAwMDAwMDAwIl19"},{"bytes":"eyJ0YWdfaWRzIjogWzMyMl19"},"audit-operator-1700000000000000000",null,null,null,"audit-failure-user-1700000000000000000",{"clock_offset_us":3378},{"clock_offset_us":3378}]],"sql":"SELECT \"audit_log\".\"id\", \"audit_log\".\"table_name\", \"audit_log\".\"action\", \"audit_log\".\"operator_id\", \"audit_log\".\"before\", \"audit_log\".\"after\", \"audit_log\".\"user_name\", \"audit_log\".\"bearer_token\", \"audit_log\".\"ip_address\", \"audit_log\".\"auth_type\", \"audit_log\".\"resource_id\", \"audit_log\".\"created_at\", \"audit_log\".\"updated_at\" FROM \"audit_logs\" AS \"audit_log\" WHERE (table_name = 'user_tags' AND resource_id = 'audit-failure-user-{{unixnano}}')","bindings":[{"kind":"unixnano","value":"1700000000000000000"}],"columns_ref":"auditLogsFields_18fe979"}
]`,
		},
	},
})
