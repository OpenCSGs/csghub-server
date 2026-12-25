package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestMediaModerationStore checks media Moderation Store with isolated SQL expectations.
func TestMediaModerationStore(t *testing.T) {
	t.Parallel()
	sqlFixturesMediaModeration.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := tests.InitSQLMockDB(t, sqlFixturesMediaModeration)
		ctx := context.TODO()
		store := database.NewMediaModerationStoreWithDB(db)
		leaseAt := time.Now().UTC().Truncate(time.Microsecond)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "create or get is idempotent by resource key", Run: func() {
			m := database.MediaModeration{
				ResourceKey:   "rk-1",
				DataID:        "data-1",
				Seed:          "seed-1",
				MediaType:     types.MediaTypeAudio,
				Status:        database.MediaModerationStatusPending,
				LastAttemptAt: &leaseAt,
			}
			created, isNew, err := store.CreateOrGet(ctx, m)
			require.NoError(t, err)
			require.True(t, isNew)
			require.NotZero(t, created.ID)

			dup := m
			dup.DataID = "must-not-replace"
			existing, isNew, err := store.CreateOrGet(ctx, dup)
			require.NoError(t, err)
			require.False(t, isNew)
			require.Equal(t, created.ID, existing.ID)
			require.Equal(t, "data-1", existing.DataID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "find by resource keys and data id", Run: func() {
			_, _, err := store.CreateOrGet(ctx, database.MediaModeration{
				ResourceKey: "rk-2", DataID: "data-2", Seed: "seed-2",
				MediaType: types.MediaTypeVideo, Status: database.MediaModerationStatusPending,
			})
			require.NoError(t, err)
			rows, err := store.FindByResourceKeys(ctx, []string{"rk-1", "rk-2"})
			require.NoError(t, err)
			require.Len(t, rows, 2)
			byDataID, err := store.FindByDataID(ctx, "data-2")
			require.NoError(t, err)
			require.Equal(t, "rk-2", byDataID.ResourceKey)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "mark submitted persists task id", Run: func() {
			require.NoError(t, store.MarkSubmitted(ctx, "data-1", "task-1", leaseAt))
			row, err := store.FindByDataID(ctx, "data-1")
			require.NoError(t, err)
			require.Equal(t, "task-1", row.TaskID)
			require.NotNil(t, row.SubmittedAt)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "mark submitted requires lease ownership", Run: func() {
			wrongLease := leaseAt.Add(time.Second)
			err := store.MarkSubmitted(ctx, "data-1", "must-not-overwrite", wrongLease)
			require.Error(t, err)
			row, findErr := store.FindByDataID(ctx, "data-1")
			require.NoError(t, findErr)
			require.Equal(t, "task-1", row.TaskID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "update result transitions pending to terminal", Run: func() {
			require.NoError(t, store.UpdateResult(ctx, "data-2", "", database.MediaModerationStatusPass, ""))
			row, err := store.FindByDataID(ctx, "data-2")
			require.NoError(t, err)
			require.Equal(t, database.MediaModerationStatusPass, row.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "update result rejects non-terminal status", Run: func() {
			err := store.UpdateResult(ctx, "data-2", "", database.MediaModerationStatusPending, "")
			require.Error(t, err)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "stale task result cannot update resubmitted resource", Run: func() {
			_, _, err := store.CreateOrGet(ctx, database.MediaModeration{
				ResourceKey: "rk-resubmitted", DataID: "data-resubmitted", Seed: "seed-resubmitted",
				TaskID: "new-task", MediaType: types.MediaTypeVideo, Status: database.MediaModerationStatusPending,
			})
			require.NoError(t, err)
			require.NoError(t, store.UpdateResult(ctx, "data-resubmitted", "old-task", database.MediaModerationStatusPass, ""))
			row, err := store.FindByDataID(ctx, "data-resubmitted")
			require.NoError(t, err)
			require.Equal(t, database.MediaModerationStatusPending, row.Status)
			require.Equal(t, "new-task", row.TaskID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "link comment media is idempotent", Run: func() {
			items := []types.CommentMediaItem{
				{DataID: "data-1", TaskID: "task-1", MediaType: types.MediaTypeAudio},
				{DataID: "data-2", TaskID: "", MediaType: types.MediaTypeVideo},
			}
			require.NoError(t, store.LinkCommentMedia(ctx, 100, items))
			require.NoError(t, store.LinkCommentMedia(ctx, 100, items)) // no-op
			views, err := store.FindMediaByCommentIDs(ctx, []int64{100})
			require.NoError(t, err)
			require.Len(t, views, 2)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "two comments share one pending data id independently", Run: func() {
			_, _, err := store.CreateOrGet(ctx, database.MediaModeration{
				ResourceKey: "rk-shared", DataID: "data-shared", Seed: "seed-shared",
				MediaType: types.MediaTypeAudio, Status: database.MediaModerationStatusPending, LastAttemptAt: &leaseAt,
			})
			require.NoError(t, err)
			require.NoError(t, store.MarkSubmitted(ctx, "data-shared", "task-shared", leaseAt))
			shared := types.CommentMediaItem{DataID: "data-shared", TaskID: "task-shared", MediaType: types.MediaTypeAudio}
			require.NoError(t, store.LinkCommentMedia(ctx, 200, []types.CommentMediaItem{shared}))
			require.NoError(t, store.LinkCommentMedia(ctx, 201, []types.CommentMediaItem{shared}))
			views, err := store.FindMediaByCommentIDs(ctx, []int64{200, 201, 999})
			require.NoError(t, err)
			require.Len(t, views, 2)
			require.ElementsMatch(t, []int64{200, 201}, []int64{views[0].CommentID, views[1].CommentID})
			for _, v := range views {
				require.Equal(t, "data-shared", v.DataID)
				require.Equal(t, "task-shared", v.TaskID)
				require.Equal(t, database.MediaModerationStatusPending, v.Status)
			}
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "find media by empty comment ids returns empty", Run: func() {
			views, err := store.FindMediaByCommentIDs(ctx, nil)
			require.NoError(t, err)
			require.Empty(t, views)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "claim for resubmit resets error row", Run: func() {
			// A row in 'error' status is eligible for resubmission after the lease.
			_, _, err := store.CreateOrGet(ctx, database.MediaModeration{
				ResourceKey: "rk-err", DataID: "data-err", Seed: "seed-err",
				MediaType: types.MediaTypeAudio, Status: database.MediaModerationStatusError,
			})
			require.NoError(t, err)
			// UpdateResult only transitions pending/error→terminal, so set error via UpdateResult.
			require.NoError(t, store.UpdateResult(ctx, "data-err", "", database.MediaModerationStatusError, "boom"))
			errRow, _ := store.FindByDataID(ctx, "data-err")
			require.Equal(t, database.MediaModerationStatusError, errRow.Status)

			// Claim succeeds when last_attempt_at is older than the lease.
			claimAt := time.Now().UTC().Truncate(time.Microsecond)
			claimed, err := store.ClaimForResubmit(ctx, "data-err", claimAt.Add(time.Second), claimAt)
			require.NoError(t, err)
			require.True(t, claimed)
			after, _ := store.FindByDataID(ctx, "data-err")
			require.Equal(t, database.MediaModerationStatusPending, after.Status)
			require.Empty(t, after.TaskID)
			require.WithinDuration(t, claimAt, *after.LastAttemptAt, time.Microsecond)

			// A second claim fails because last_attempt_at was just refreshed to
			// now; staleBefore must be in the past for the lease to hold.
			claimed2, err := store.ClaimForResubmit(ctx, "data-err", claimAt.Add(-time.Second), claimAt.Add(time.Second))
			require.NoError(t, err)
			require.False(t, claimed2)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "claim for resubmit does not touch submitted pending", Run: func() {
			// A pending row with a task_id is already submitted; not eligible.
			claimed, err := store.ClaimForResubmit(ctx, "data-1", time.Now().Add(-time.Hour), time.Now().UTC())
			require.NoError(t, err)
			require.False(t, claimed)
			row, _ := store.FindByDataID(ctx, "data-1")
			require.Equal(t, "task-1", row.TaskID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "orphan comment_media row returns empty status (fail-closed)", Run: func() {
			// Link a comment to a data_id that has no media_moderations row.
			// LEFT JOIN must still return the row with an empty status so the
			// visibility logic treats it as under-moderation (hidden), not public.
			require.NoError(t, store.LinkCommentMedia(ctx, 7777, []types.CommentMediaItem{
				{DataID: "data-orphan", TaskID: "", MediaType: types.MediaTypeAudio},
			}))
			views, err := store.FindMediaByCommentIDs(ctx, []int64{7777})
			require.NoError(t, err)
			require.Len(t, views, 1)
			require.Equal(t, int64(7777), views[0].CommentID)
			require.Equal(t, "data-orphan", views[0].DataID)
			require.Empty(t, views[0].Status, "orphan row must have empty status so it is treated as under-moderation")
		}})
		return fixtureCases
	})
}

// sqlFixturesMediaModeration shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMediaModeration = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertMediaModerations_178a70e": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-1', 'data-1', 'seed-1', DEFAULT, 'audio', 'pending', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "task_id", "reason", "submitted_at", "created_at", "updated_at"`,
		"insertMediaModerations_e86929b": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-1', 'must-not-replace', 'seed-1', DEFAULT, 'audio', 'pending', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "task_id", "reason", "submitted_at", "created_at", "updated_at"`,
		"selectMediaModerations_6a81527": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (resource_key = 'rk-1')`,
		"insertMediaModerations_b4d9f66": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-2', 'data-2', 'seed-2', DEFAULT, 'video', 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "task_id", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at"`,
		"selectMediaModerations_06ccf6e": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (resource_key IN ('rk-1', 'rk-2'))`,
		"selectMediaModerations_9e4c122": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (data_id = 'data-2')`,
		"updateMediaModerations_dfcb6c6": `UPDATE "media_moderations" AS "mm" SET task_id = 'task-1', submitted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-1') AND (status = 'pending') AND (task_id = '') AND (last_attempt_at = '{{timestamp}}')`,
		"selectMediaModerations_3413eac": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (data_id = 'data-1')`,
		"updateMediaModerations_52f4403": `UPDATE "media_moderations" AS "mm" SET task_id = 'must-not-overwrite', submitted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-1') AND (status = 'pending') AND (task_id = '') AND (last_attempt_at = '{{timestamp}}')`,
		"updateMediaModerations_a3c14f4": `UPDATE "media_moderations" AS "mm" SET status = 'pass', reason = '', updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-2') AND (task_id = '') AND (status IN ('pending', 'error'))`,
		"insertMediaModerations_336f8b6": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-resubmitted', 'data-resubmitted', 'seed-resubmitted', 'new-task', 'video', 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at"`,
		"updateMediaModerations_edbd295": `UPDATE "media_moderations" AS "mm" SET status = 'pass', reason = '', updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-resubmitted') AND (task_id = 'old-task') AND (status IN ('pending', 'error'))`,
		"selectMediaModerations_c35a724": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (data_id = 'data-resubmitted')`,
		"insertCommentMedia_e89eecf":     `INSERT INTO "comment_media" AS "cm" ("comment_id", "data_id", "media_type", "created_at") VALUES (100, 'data-1', 'audio', DEFAULT), (100, 'data-2', 'video', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING "created_at"`,
		"selectStatement_36c555d":        `SELECT cm.comment_id, cm.data_id, mm.task_id, mm.media_type, mm.status FROM comment_media AS cm LEFT JOIN media_moderations AS mm ON mm.data_id = cm.data_id WHERE (cm.comment_id IN (100))`,
		"insertMediaModerations_2f9e629": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-shared', 'data-shared', 'seed-shared', DEFAULT, 'audio', 'pending', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "task_id", "reason", "submitted_at", "created_at", "updated_at"`,
		"updateMediaModerations_3062eaa": `UPDATE "media_moderations" AS "mm" SET task_id = 'task-shared', submitted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-shared') AND (status = 'pending') AND (task_id = '') AND (last_attempt_at = '{{timestamp}}')`,
		"insertCommentMedia_01156d0":     `INSERT INTO "comment_media" AS "cm" ("comment_id", "data_id", "media_type", "created_at") VALUES (200, 'data-shared', 'audio', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING "created_at"`,
		"insertCommentMedia_b912202":     `INSERT INTO "comment_media" AS "cm" ("comment_id", "data_id", "media_type", "created_at") VALUES (201, 'data-shared', 'audio', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING "created_at"`,
		"selectStatement_ad27877":        `SELECT cm.comment_id, cm.data_id, mm.task_id, mm.media_type, mm.status FROM comment_media AS cm LEFT JOIN media_moderations AS mm ON mm.data_id = cm.data_id WHERE (cm.comment_id IN (200, 201, 999))`,
		"insertMediaModerations_dcf0651": `INSERT INTO "media_moderations" AS "mm" ("id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at") VALUES (DEFAULT, 'rk-err', 'data-err', 'seed-err', DEFAULT, 'audio', 'error', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (resource_key) DO NOTHING RETURNING "id", "task_id", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at"`,
		"updateMediaModerations_4b9ed8e": `UPDATE "media_moderations" AS "mm" SET status = 'error', reason = 'boom', updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-err') AND (task_id = '') AND (status IN ('pending', 'error'))`,
		"selectMediaModerations_0d7717e": `SELECT "mm"."id", "mm"."resource_key", "mm"."data_id", "mm"."seed", "mm"."task_id", "mm"."media_type", "mm"."status", "mm"."reason", "mm"."last_attempt_at", "mm"."submitted_at", "mm"."created_at", "mm"."updated_at" FROM "media_moderations" AS "mm" WHERE (data_id = 'data-err')`,
		"updateMediaModerations_a8c0307": `UPDATE "media_moderations" AS "mm" SET status = 'pending', task_id = '', submitted_at = NULL, last_attempt_at = '{{timestamp}}', updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-err') AND (status = 'error' OR (status = 'pending' AND task_id = '')) AND (last_attempt_at IS NULL OR last_attempt_at < '{{timestamp}}')`,
		"updateMediaModerations_b6d2516": `UPDATE "media_moderations" AS "mm" SET status = 'pending', task_id = '', submitted_at = NULL, last_attempt_at = '{{timestamp}}', updated_at = CURRENT_TIMESTAMP WHERE (data_id = 'data-1') AND (status = 'error' OR (status = 'pending' AND task_id = '')) AND (last_attempt_at IS NULL OR last_attempt_at < '{{timestamp}}')`,
		"insertCommentMedia_778caa0":     `INSERT INTO "comment_media" AS "cm" ("comment_id", "data_id", "media_type", "created_at") VALUES (7777, 'data-orphan', 'audio', DEFAULT) ON CONFLICT (comment_id, data_id) DO NOTHING RETURNING "created_at"`,
		"selectStatement_15703fb":        `SELECT cm.comment_id, cm.data_id, mm.task_id, mm.media_type, mm.status FROM comment_media AS cm LEFT JOIN media_moderations AS mm ON mm.data_id = cm.data_id WHERE (cm.comment_id IN (7777))`,
	},
	Columns: map[string][]string{
		"mediaModerationsFields_3ef341d": {"id", "task_id", "reason", "submitted_at", "created_at", "updated_at"},
		"mediaModerationsFields_db142f4": {"id", "resource_key", "data_id", "seed", "task_id", "media_type", "status", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at"},
		"mediaModerationsFields_9f3fa51": {"id", "task_id", "reason", "last_attempt_at", "submitted_at", "created_at", "updated_at"},
		"statementFields_3b5809e":        {"comment_id", "data_id", "task_id", "media_type", "status"},
	},
	Tests: map[string]map[string]string{
		"TestMediaModerationStore/create_or_get_is_idempotent_by_resource_key": {
			"ee": `[
{"rows":[[7,"","",null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.369057+00:00"}],"sql_ref":"insertMediaModerations_178a70e","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.369057+00:00"}],"sql_ref":"insertMediaModerations_e86929b","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[[7,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:49:34.369057Z"},null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_6a81527","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"rows":[[7,"","",null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.502382+00:00"}],"sql_ref":"insertMediaModerations_178a70e","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.502382+00:00"}],"sql_ref":"insertMediaModerations_e86929b","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[[7,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:56:19.502382Z"},null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_6a81527","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"rows":[[1,"","",null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.084171+00:00"}],"sql_ref":"insertMediaModerations_178a70e","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.084171+00:00"}],"sql_ref":"insertMediaModerations_e86929b","columns_ref":"mediaModerationsFields_3ef341d"},
{"rows":[[1,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:54:04.084171Z"},null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_6a81527","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/find_by_resource_keys_and_data_id": {
			"ee": `[
{"rows":[[9,"","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"insertMediaModerations_b4d9f66","columns_ref":"mediaModerationsFields_9f3fa51"},
{"sql_ref":"selectMediaModerations_06ccf6e","columns_ref":"mediaModerationsFields_db142f4","rows":[[7,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:49:34.369057Z"},null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}],[9,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]]},
{"rows":[[9,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"rows":[[9,"","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"insertMediaModerations_b4d9f66","columns_ref":"mediaModerationsFields_9f3fa51"},
{"sql_ref":"selectMediaModerations_06ccf6e","columns_ref":"mediaModerationsFields_db142f4","rows":[[7,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:56:19.502382Z"},null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}],[9,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]]},
{"rows":[[9,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"rows":[[3,"","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"insertMediaModerations_b4d9f66","columns_ref":"mediaModerationsFields_9f3fa51"},
{"sql_ref":"selectMediaModerations_06ccf6e","columns_ref":"mediaModerationsFields_db142f4","rows":[[1,"rk-1","data-1","seed-1","","audio","pending","",{"time":"2026-11-13T16:54:04.084171Z"},null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}],[3,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]]},
{"rows":[[3,"rk-2","data-2","seed-2","","video","pending","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/mark_submitted_persists_task_id": {
			"ee": `[
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.369057+00:00"}],"sql_ref":"updateMediaModerations_dfcb6c6"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:49:34.369057Z"},{"clock_offset_us":-14298},{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.502382+00:00"}],"sql_ref":"updateMediaModerations_dfcb6c6"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:56:19.502382Z"},{"clock_offset_us":-9791},{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.084171+00:00"}],"sql_ref":"updateMediaModerations_dfcb6c6"},
{"rows":[[1,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:54:04.084171Z"},{"clock_offset_us":-10454},{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/mark_submitted_requires_lease_ownership": {
			"ee": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:35.369057+00:00"}],"sql_ref":"updateMediaModerations_52f4403"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:49:34.369057Z"},{"clock_offset_us":-14298},{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:20.502382+00:00"}],"sql_ref":"updateMediaModerations_52f4403"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:56:19.502382Z"},{"clock_offset_us":-9791},{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:05.084171+00:00"}],"sql_ref":"updateMediaModerations_52f4403"},
{"rows":[[1,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:54:04.084171Z"},{"clock_offset_us":-10454},{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/update_result_transitions_pending_to_terminal": {
			"ee": `[
{"affected":1,"sql_ref":"updateMediaModerations_a3c14f4"},
{"rows":[[9,"rk-2","data-2","seed-2","","video","pass","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"affected":1,"sql_ref":"updateMediaModerations_a3c14f4"},
{"rows":[[9,"rk-2","data-2","seed-2","","video","pass","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"affected":1,"sql_ref":"updateMediaModerations_a3c14f4"},
{"rows":[[3,"rk-2","data-2","seed-2","","video","pass","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_9e4c122","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/update_result_rejects_non-terminal_status": {
			"ee": `[

]`,
			"saas": `[

]`,
			"default": `[

]`,
		},
		"TestMediaModerationStore/stale_task_result_cannot_update_resubmitted_resource": {
			"ee": `[
{"columns":["id","reason","last_attempt_at","submitted_at","created_at","updated_at"],"rows":[[10,"",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"insertMediaModerations_336f8b6"},
{"affected":0,"sql_ref":"updateMediaModerations_edbd295"},
{"rows":[[10,"rk-resubmitted","data-resubmitted","seed-resubmitted","new-task","video","pending","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_c35a724","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"columns":["id","reason","last_attempt_at","submitted_at","created_at","updated_at"],"rows":[[10,"",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"insertMediaModerations_336f8b6"},
{"affected":0,"sql_ref":"updateMediaModerations_edbd295"},
{"rows":[[10,"rk-resubmitted","data-resubmitted","seed-resubmitted","new-task","video","pending","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_c35a724","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"columns":["id","reason","last_attempt_at","submitted_at","created_at","updated_at"],"rows":[[4,"",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"insertMediaModerations_336f8b6"},
{"affected":0,"sql_ref":"updateMediaModerations_edbd295"},
{"rows":[[4,"rk-resubmitted","data-resubmitted","seed-resubmitted","new-task","video","pending","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_c35a724","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/link_comment_media_is_idempotent": {
			"ee": `[
{"columns":["created_at"],"sql_ref":"insertCommentMedia_e89eecf","rows":[[{"clock_offset_us":-14298}],[{"clock_offset_us":-14298}]]},
{"columns":["created_at"],"rows":[],"sql_ref":"insertCommentMedia_e89eecf"},
{"sql_ref":"selectStatement_36c555d","columns_ref":"statementFields_3b5809e","rows":[[100,"data-1","task-1","audio","pending"],[100,"data-2","","video","pass"]]}
]`,
			"saas": `[
{"columns":["created_at"],"sql_ref":"insertCommentMedia_e89eecf","rows":[[{"clock_offset_us":-9791}],[{"clock_offset_us":-9791}]]},
{"columns":["created_at"],"rows":[],"sql_ref":"insertCommentMedia_e89eecf"},
{"sql_ref":"selectStatement_36c555d","columns_ref":"statementFields_3b5809e","rows":[[100,"data-1","task-1","audio","pending"],[100,"data-2","","video","pass"]]}
]`,
			"default": `[
{"columns":["created_at"],"sql_ref":"insertCommentMedia_e89eecf","rows":[[{"clock_offset_us":-10454}],[{"clock_offset_us":-10454}]]},
{"columns":["created_at"],"rows":[],"sql_ref":"insertCommentMedia_e89eecf"},
{"sql_ref":"selectStatement_36c555d","columns_ref":"statementFields_3b5809e","rows":[[100,"data-1","task-1","audio","pending"],[100,"data-2","","video","pass"]]}
]`,
		},
		"TestMediaModerationStore/two_comments_share_one_pending_data_id_independently": {
			"ee": `[
{"rows":[[11,"","",null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.369057+00:00"}],"sql_ref":"insertMediaModerations_2f9e629","columns_ref":"mediaModerationsFields_3ef341d"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.369057+00:00"}],"sql_ref":"updateMediaModerations_3062eaa"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-14298}]],"sql_ref":"insertCommentMedia_01156d0"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-14298}]],"sql_ref":"insertCommentMedia_b912202"},
{"sql_ref":"selectStatement_ad27877","columns_ref":"statementFields_3b5809e","rows":[[201,"data-shared","task-shared","audio","pending"],[200,"data-shared","task-shared","audio","pending"]]}
]`,
			"saas": `[
{"rows":[[11,"","",null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.502382+00:00"}],"sql_ref":"insertMediaModerations_2f9e629","columns_ref":"mediaModerationsFields_3ef341d"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.502382+00:00"}],"sql_ref":"updateMediaModerations_3062eaa"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-9791}]],"sql_ref":"insertCommentMedia_01156d0"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-9791}]],"sql_ref":"insertCommentMedia_b912202"},
{"sql_ref":"selectStatement_ad27877","columns_ref":"statementFields_3b5809e","rows":[[201,"data-shared","task-shared","audio","pending"],[200,"data-shared","task-shared","audio","pending"]]}
]`,
			"default": `[
{"rows":[[5,"","",null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.084171+00:00"}],"sql_ref":"insertMediaModerations_2f9e629","columns_ref":"mediaModerationsFields_3ef341d"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.084171+00:00"}],"sql_ref":"updateMediaModerations_3062eaa"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-10454}]],"sql_ref":"insertCommentMedia_01156d0"},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-10454}]],"sql_ref":"insertCommentMedia_b912202"},
{"sql_ref":"selectStatement_ad27877","columns_ref":"statementFields_3b5809e","rows":[[201,"data-shared","task-shared","audio","pending"],[200,"data-shared","task-shared","audio","pending"]]}
]`,
		},
		"TestMediaModerationStore/find_media_by_empty_comment_ids_returns_empty": {
			"ee": `[

]`,
			"saas": `[

]`,
			"default": `[

]`,
		},
		"TestMediaModerationStore/claim_for_resubmit_resets_error_row": {
			"ee": `[
{"rows":[[12,"","",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"insertMediaModerations_dcf0651","columns_ref":"mediaModerationsFields_9f3fa51"},
{"affected":1,"sql_ref":"updateMediaModerations_4b9ed8e"},
{"rows":[[12,"rk-err","data-err","seed-err","","audio","error","boom",null,null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.386888+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:35.386888+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"},
{"rows":[[12,"rk-err","data-err","seed-err","","audio","pending","boom",{"time":"2026-11-13T16:49:34.386888Z"},null,{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:35.386888+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:33.386888+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"}
]`,
			"saas": `[
{"rows":[[12,"","",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"insertMediaModerations_dcf0651","columns_ref":"mediaModerationsFields_9f3fa51"},
{"affected":1,"sql_ref":"updateMediaModerations_4b9ed8e"},
{"rows":[[12,"rk-err","data-err","seed-err","","audio","error","boom",null,null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.514107+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:20.514107+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"},
{"rows":[[12,"rk-err","data-err","seed-err","","audio","pending","boom",{"time":"2026-11-13T16:56:19.514107Z"},null,{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:20.514107+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:18.514107+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"}
]`,
			"default": `[
{"rows":[[6,"","",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"insertMediaModerations_dcf0651","columns_ref":"mediaModerationsFields_9f3fa51"},
{"affected":1,"sql_ref":"updateMediaModerations_4b9ed8e"},
{"rows":[[6,"rk-err","data-err","seed-err","","audio","error","boom",null,null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.096957+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:05.096957+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"},
{"rows":[[6,"rk-err","data-err","seed-err","","audio","pending","boom",{"time":"2026-11-13T16:54:04.096957Z"},null,{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_0d7717e","columns_ref":"mediaModerationsFields_db142f4"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:05.096957+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:03.096957+00:00"}],"sql_ref":"updateMediaModerations_a8c0307"}
]`,
		},
		"TestMediaModerationStore/claim_for_resubmit_does_not_touch_submitted_pending": {
			"ee": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.387584+00:00"},{"kind":"timestamp","value":"2026-11-13 15:49:34.387584+00:00"}],"sql_ref":"updateMediaModerations_b6d2516"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:49:34.369057Z"},{"clock_offset_us":-14298},{"clock_offset_us":-14298},{"clock_offset_us":-14298}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"saas": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.514638+00:00"},{"kind":"timestamp","value":"2026-11-13 15:56:19.514638+00:00"}],"sql_ref":"updateMediaModerations_b6d2516"},
{"rows":[[7,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:56:19.502382Z"},{"clock_offset_us":-9791},{"clock_offset_us":-9791},{"clock_offset_us":-9791}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
			"default": `[
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.097445+00:00"},{"kind":"timestamp","value":"2026-11-13 15:54:04.097445+00:00"}],"sql_ref":"updateMediaModerations_b6d2516"},
{"rows":[[1,"rk-1","data-1","seed-1","task-1","audio","pending","",{"time":"2026-11-13T16:54:04.084171Z"},{"clock_offset_us":-10454},{"clock_offset_us":-10454},{"clock_offset_us":-10454}]],"sql_ref":"selectMediaModerations_3413eac","columns_ref":"mediaModerationsFields_db142f4"}
]`,
		},
		"TestMediaModerationStore/orphan_comment_media_row_returns_empty_status_(fail-closed)": {
			"ee": `[
{"columns":["created_at"],"rows":[[{"clock_offset_us":-14298}]],"sql_ref":"insertCommentMedia_778caa0"},
{"rows":[[7777,"data-orphan",null,null,null]],"sql_ref":"selectStatement_15703fb","columns_ref":"statementFields_3b5809e"}
]`,
			"saas": `[
{"columns":["created_at"],"rows":[[{"clock_offset_us":-9791}]],"sql_ref":"insertCommentMedia_778caa0"},
{"rows":[[7777,"data-orphan",null,null,null]],"sql_ref":"selectStatement_15703fb","columns_ref":"statementFields_3b5809e"}
]`,
			"default": `[
{"columns":["created_at"],"rows":[[{"clock_offset_us":-10454}]],"sql_ref":"insertCommentMedia_778caa0"},
{"rows":[[7777,"data-orphan",null,null,null]],"sql_ref":"selectStatement_15703fb","columns_ref":"statementFields_3b5809e"}
]`,
		},
	},
})
