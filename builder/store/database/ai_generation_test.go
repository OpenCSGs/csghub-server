package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestAIGenerationStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)

	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_gateway_1",
		ProviderResourceID: "vid_123",
		ProviderMetadata:   map[string]any{"file_id": "file_123"},
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusQueued),
		Progress:           "0.5",
		UpstreamID:         123,
		MeteringMetadata:   &commontypes.MeteringEvent{Value: 1},
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)
	require.NotZero(t, generation.ID)

	_, err = store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_gateway_2",
		ProviderResourceID: "vid_123",
		OwnerUUID:          "user-2",
		ModelID:            "other/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusQueued),
	})
	require.NoError(t, err)

	generation, err = store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_gateway_1")
	require.NoError(t, err)
	require.Equal(t, "user-1", generation.OwnerUUID)
	require.Equal(t, "vid_123", generation.ProviderResourceID)
	require.Equal(t, "file_123", generation.ProviderMetadata["file_id"])
	require.Equal(t, "0.5", generation.Progress)
	require.Equal(t, int64(123), generation.UpstreamID)
	require.NotEqual(t, uuid.Nil, generation.EventUUID)

	generation.Status = string(commontypes.AIGatewayAsyncGenerationStatusCompleted)
	now := time.Now()
	generation.StartedAt = &now
	generation.FinishedAt = &now
	generation.EventPublishedAt = &now
	generation, err = store.Update(ctx, *generation)
	require.NoError(t, err)
	require.Equal(t, string(commontypes.AIGatewayAsyncGenerationStatusCompleted), generation.Status)
	require.NotNil(t, generation.EventPublishedAt)

	generation, err = store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_gateway_1")
	require.NoError(t, err)
	require.Equal(t, string(commontypes.AIGatewayAsyncGenerationStatusCompleted), generation.Status)
	require.NotNil(t, generation.StartedAt)
	require.NotNil(t, generation.FinishedAt)
	require.NotNil(t, generation.EventPublishedAt)
}

func TestAIGenerationMeteringStore_ListMeteringCandidates(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	meteringStore := database.NewAIGenerationMeteringStoreWithDB(db)

	completed, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_completed",
		ProviderResourceID: "vid_completed",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)

	staleQueued, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_stale",
		ProviderResourceID: "vid_stale",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusQueued),
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)

	staleImage, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       "image",
		ResourceID:         "image_stale",
		ProviderResourceID: "img_stale",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-image",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusQueued),
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)

	_, err = store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_fresh",
		ProviderResourceID: "vid_fresh",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusInProgress),
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)

	meteredAt := time.Now()
	_, err = store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_metered",
		ProviderResourceID: "vid_metered",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		EventUUID:          fixtureUUID(),
		EventPublishedAt:   &meteredAt,
	})
	require.NoError(t, err)

	staleTime := time.Now().Add(-2 * time.Minute)
	_, err = db.Core.NewUpdate().
		Table("ai_generations").
		Set("updated_at = ?", staleTime).
		Where("id = ?", staleQueued.ID).
		Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewUpdate().
		Table("ai_generations").
		Set("updated_at = ?", staleTime).
		Where("id = ?", staleImage.ID).
		Exec(ctx)
	require.NoError(t, err)

	rows, err := meteringStore.ListMeteringCandidates(ctx, time.Now().Add(-30*time.Second), 100)
	require.NoError(t, err)

	got := map[string]bool{}
	for _, row := range rows {
		got[row.ResourceID] = true
	}
	require.True(t, got[completed.ResourceID])
	require.True(t, got[staleQueued.ResourceID])
	require.True(t, got[staleImage.ResourceID])
	require.False(t, got["video_fresh"])
	require.False(t, got["video_metered"])
}

func TestAIGenerationStore_UpdateWithStatus(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_cas",
		ProviderResourceID: "vid_cas",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusInProgress),
		EventUUID:          fixtureUUID(),
	})
	require.NoError(t, err)

	generation.Status = string(commontypes.AIGatewayAsyncGenerationStatusCompleted)
	won, err := store.UpdateWithStatus(ctx, *generation, string(commontypes.AIGatewayAsyncGenerationStatusQueued))
	require.NoError(t, err)
	require.False(t, won)

	won, err = store.UpdateWithStatus(ctx, *generation, string(commontypes.AIGatewayAsyncGenerationStatusInProgress))
	require.NoError(t, err)
	require.True(t, won)

	updated, err := store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_cas")
	require.NoError(t, err)
	require.Equal(t, string(commontypes.AIGatewayAsyncGenerationStatusCompleted), updated.Status)
}

func TestAIGenerationStore_PublishMeteringEventInTx(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)

	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	eventUUID := phase4UUID()
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_publish",
		ProviderResourceID: "vid_publish",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		EventUUID:          eventUUID,
	})
	require.NoError(t, err)

	publishCount := 0
	err = store.PublishMeteringEventInTx(ctx, generation.ID, func(input database.AIGeneration) error {
		publishCount++
		require.Equal(t, eventUUID, input.EventUUID)
		require.Equal(t, string(commontypes.AIGatewayAsyncGenerationStatusCompleted), input.Status)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, publishCount)

	updated, err := store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_publish")
	require.NoError(t, err)
	require.NotNil(t, updated.EventPublishedAt)

	err = store.PublishMeteringEventInTx(ctx, generation.ID, func(input database.AIGeneration) error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, publishCount)
}

func TestAIGenerationStore_PublishMeteringEventInTxSkipsNonCompleted(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)

	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_publish_in_progress",
		ProviderResourceID: "vid_publish_in_progress",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusInProgress),
		EventUUID:          phase4UUID(),
	})
	require.NoError(t, err)

	publishCount := 0
	err = store.PublishMeteringEventInTx(ctx, generation.ID, func(input database.AIGeneration) error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 0, publishCount)
}

func TestAIGenerationStore_PublishMeteringEventInTxRequiresEventUUID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)

	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_publish_no_uuid",
		ProviderResourceID: "vid_publish_no_uuid",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
	})
	require.NoError(t, err)

	publishCount := 0
	err = store.PublishMeteringEventInTx(ctx, generation.ID, func(input database.AIGeneration) error {
		publishCount++
		return nil
	})
	require.Error(t, err)
	require.Equal(t, 0, publishCount)
}

func TestAIGenerationStore_PublishMeteringEventInTxDoesNotMarkOnPublishFailure(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)

	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_publish_failure",
		ProviderResourceID: "vid_publish_failure",
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		EventUUID:          phase4UUID(),
	})
	require.NoError(t, err)

	expectedErr := errors.New("publish failed")
	err = store.PublishMeteringEventInTx(ctx, generation.ID, func(input database.AIGeneration) error {
		return expectedErr
	})
	require.ErrorIs(t, err, expectedErr)

	updated, err := store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_publish_failure")
	require.NoError(t, err)
	require.Nil(t, updated.EventPublishedAt)
}

func TestAIGenerationStore_UpdateProviderMetadataOnly(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAiGeneration)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAIGenerationStoreWithDB(db)
	publishedAt := time.Now()
	generation, err := store.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         "video_metadata_only",
		ProviderResourceID: "vid_metadata_only",
		ProviderMetadata:   map[string]any{"old": "value"},
		OwnerUUID:          "user-1",
		ModelID:            "openai/gpt-video",
		Status:             string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		EventUUID:          fixtureUUID(),
		EventPublishedAt:   &publishedAt,
	})
	require.NoError(t, err)

	err = store.UpdateProviderMetadata(ctx, generation.ID, map[string]any{"file_id": "file_123"})
	require.NoError(t, err)

	updated, err := store.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, "video_metadata_only")
	require.NoError(t, err)
	require.Equal(t, string(commontypes.AIGatewayAsyncGenerationStatusCompleted), updated.Status)
	require.NotNil(t, updated.EventPublishedAt)
	require.Equal(t, "file_123", updated.ProviderMetadata["file_id"])
}

// sqlFixturesAiGeneration shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAiGeneration = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAiGenerations_0795d00": `SELECT "ai_generation"."id", "ai_generation"."resource_type", "ai_generation"."resource_id", "ai_generation"."provider_resource_id", "ai_generation"."provider_metadata", "ai_generation"."owner_uuid", "ai_generation"."model_id", "ai_generation"."status", "ai_generation"."fail_reason", "ai_generation"."progress", "ai_generation"."started_at", "ai_generation"."finished_at", "ai_generation"."upstream_id", "ai_generation"."event_uuid", "ai_generation"."metering_metadata", "ai_generation"."event_published_at", "ai_generation"."created_at", "ai_generation"."updated_at" FROM "ai_generations" AS "ai_generation" WHERE (resource_type = 'video') AND (resource_id = 'video_gateway_1')`,
		"selectAiGenerations_f71011e": `SELECT "ai_generation"."id", "ai_generation"."resource_type", "ai_generation"."resource_id", "ai_generation"."provider_resource_id", "ai_generation"."provider_metadata", "ai_generation"."owner_uuid", "ai_generation"."model_id", "ai_generation"."status", "ai_generation"."fail_reason", "ai_generation"."progress", "ai_generation"."started_at", "ai_generation"."finished_at", "ai_generation"."upstream_id", "ai_generation"."event_uuid", "ai_generation"."metering_metadata", "ai_generation"."event_published_at", "ai_generation"."created_at", "ai_generation"."updated_at" FROM "ai_generations" AS "ai_generation" WHERE (id = 1) FOR UPDATE`,
	},
	Columns: map[string][]string{
		"aiGenerationsFields_10fe4b9": {"id", "provider_metadata", "fail_reason", "progress", "started_at", "finished_at", "upstream_id", "metering_metadata", "event_published_at", "created_at", "updated_at"},
		"aiGenerationsFields_f8459d7": {"id", "resource_type", "resource_id", "provider_resource_id", "provider_metadata", "owner_uuid", "model_id", "status", "fail_reason", "progress", "started_at", "finished_at", "upstream_id", "event_uuid", "metering_metadata", "event_published_at", "created_at", "updated_at"},
		"aiGenerationsFields_043b13d": {"id", "provider_metadata", "fail_reason", "progress", "started_at", "finished_at", "upstream_id", "event_uuid", "metering_metadata", "event_published_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAIGenerationMeteringStore_ListMeteringCandidates": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_completed', 'vid_completed', DEFAULT, 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '71a6d9ed-716d-5755-849d-e422283c529a', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[3,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_stale', 'vid_stale', DEFAULT, 'user-1', 'openai/gpt-video', 'queued', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '9b8787ad-1d44-555f-9cf3-e58744cbd541', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[4,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'image', 'image_stale', 'img_stale', DEFAULT, 'user-1', 'openai/gpt-image', 'queued', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '27955240-713b-552e-aedb-1c3aea73798e', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[5,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_fresh', 'vid_fresh', DEFAULT, 'user-1', 'openai/gpt-video', 'in_progress', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'b45e9e0a-d5f8-5d8f-bbd1-43e5bccc135a', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[6,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_metered', 'vid_metered', DEFAULT, 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '9d6ecae7-9134-56f1-8083-690dc8531e3a', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"created_at\", \"updated_at\"","columns":["id","provider_metadata","fail_reason","progress","started_at","finished_at","upstream_id","metering_metadata","created_at","updated_at"],"rows":[[7,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]]},
{"sql":"UPDATE \"ai_generations\" SET updated_at = '{{timestamp}}' WHERE (id = 4)","affected":1},
{"sql":"UPDATE \"ai_generations\" SET updated_at = '{{timestamp}}' WHERE (id = 5)","affected":1},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (event_published_at IS NULL) AND ((status = 'completed') OR (status IN ('queued', 'in_progress') AND updated_at < '{{timestamp}}')) ORDER BY \"updated_at\" ASC LIMIT 100","columns_ref":"aiGenerationsFields_f8459d7","rows":[
  [5,"image","image_stale","img_stale",null,"user-1","openai/gpt-image","queued",null,null,null,null,null,{"text":"27955240-713b-552e-aedb-1c3aea73798e"},null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:16:40.731566Z"}],
  [4,"video","video_stale","vid_stale",null,"user-1","openai/gpt-video","queued",null,null,null,null,null,{"text":"9b8787ad-1d44-555f-9cf3-e58744cbd541"},null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:16:40.731566Z"}],
  [3,"video","video_completed","vid_completed",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"71a6d9ed-716d-5755-849d-e422283c529a"},null,null,{"time":"2026-11-04T17:18:40.728418Z"},{"time":"2026-11-04T17:18:40.728418Z"}]
]}
]`,
		},
		"TestAIGenerationStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_gateway_1', 'vid_123', '{\"file_id\":\"file_123\"}', 'user-1', 'openai/gpt-video', 'queued', DEFAULT, '0.5', DEFAULT, DEFAULT, 123, '62dca6e9-a97c-56d5-9d01-d01965c71bdd', '{\"uuid\":\"00000000-0000-0000-0000-000000000000\",\"user_uuid\":\"\",\"value\":1,\"value_type\":0,\"scene\":0,\"op_uid\":\"\",\"resource_id\":\"\",\"resource_name\":\"\",\"customer_id\":\"\",\"created_at\":\"0001-01-01T00:00:00Z\",\"extra\":\"\"}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"fail_reason\", \"started_at\", \"finished_at\", \"event_published_at\", \"created_at\", \"updated_at\"","columns":["id","fail_reason","started_at","finished_at","event_published_at","created_at","updated_at"],"rows":[[1,null,null,null,null,{"time":"2026-11-04T17:18:40.554086Z"},{"time":"2026-11-04T17:18:40.554086Z"}]]},
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_gateway_2', 'vid_123', DEFAULT, 'user-2', 'other/gpt-video', 'queued', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.554086Z"},{"time":"2026-11-04T17:18:40.554086Z"}]],"columns_ref":"aiGenerationsFields_043b13d"},
{"rows":[[1,"video","video_gateway_1","vid_123",{"text":"{\"file_id\": \"file_123\"}"},"user-1","openai/gpt-video","queued",null,"0.5",null,null,123,{"text":"62dca6e9-a97c-56d5-9d01-d01965c71bdd"},{"text":"{\"uuid\": \"00000000-0000-0000-0000-000000000000\", \"extra\": \"\", \"scene\": 0, \"value\": 1, \"op_uid\": \"\", \"user_uuid\": \"\", \"created_at\": \"0001-01-01T00:00:00Z\", \"value_type\": 0, \"customer_id\": \"\", \"resource_id\": \"\", \"resource_name\": \"\"}"},null,{"time":"2026-11-04T17:18:40.554086Z"},{"time":"2026-11-04T17:18:40.554086Z"}]],"sql_ref":"selectAiGenerations_0795d00","columns_ref":"aiGenerationsFields_f8459d7"},
{"sql":"UPDATE \"ai_generations\" AS \"ai_generation\" SET \"resource_type\" = 'video', \"resource_id\" = 'video_gateway_1', \"provider_resource_id\" = 'vid_123', \"provider_metadata\" = '{\"file_id\":\"file_123\"}', \"owner_uuid\" = 'user-1', \"model_id\" = 'openai/gpt-video', \"status\" = 'completed', \"fail_reason\" = NULL, \"progress\" = '0.5', \"started_at\" = '{{timestamp}}', \"finished_at\" = '{{timestamp}}', \"upstream_id\" = 123, \"event_uuid\" = '62dca6e9-a97c-56d5-9d01-d01965c71bdd', \"metering_metadata\" = '{\"uuid\":\"00000000-0000-0000-0000-000000000000\",\"user_uuid\":\"\",\"value\":1,\"value_type\":0,\"scene\":0,\"op_uid\":\"\",\"resource_id\":\"\",\"resource_name\":\"\",\"customer_id\":\"\",\"created_at\":\"0001-01-01T00:00:00Z\",\"extra\":\"\"}', \"event_published_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"ai_generation\".\"id\" = 1)","affected":1},
{"rows":[[1,"video","video_gateway_1","vid_123",{"text":"{\"file_id\": \"file_123\"}"},"user-1","openai/gpt-video","completed",null,"0.5",{"time":"2026-11-04T17:18:40.559434Z"},{"time":"2026-11-04T17:18:40.559434Z"},123,{"text":"62dca6e9-a97c-56d5-9d01-d01965c71bdd"},{"text":"{\"uuid\": \"00000000-0000-0000-0000-000000000000\", \"extra\": \"\", \"scene\": 0, \"value\": 1, \"op_uid\": \"\", \"user_uuid\": \"\", \"created_at\": \"0001-01-01T00:00:00Z\", \"value_type\": 0, \"customer_id\": \"\", \"resource_id\": \"\", \"resource_name\": \"\"}"},{"time":"2026-11-04T17:18:40.559434Z"},{"time":"2026-11-04T17:18:40.554086Z"},{"time":"2026-11-04T17:18:40.559438Z"}]],"sql_ref":"selectAiGenerations_0795d00","columns_ref":"aiGenerationsFields_f8459d7"}
]`,
		},
		"TestAIGenerationStore_UpdateProviderMetadataOnly": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_metadata_only', 'vid_metadata_only', '{\"old\":\"value\"}', 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '1d10ebcc-1ea5-5e39-b578-1a6724a6a265', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"created_at\", \"updated_at\"","columns":["id","fail_reason","progress","started_at","finished_at","upstream_id","metering_metadata","created_at","updated_at"],"rows":[[9,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.808458Z"},{"time":"2026-11-04T17:18:40.808458Z"}]]},
{"sql":"UPDATE \"ai_generations\" AS \"ai_generation\" SET provider_metadata = '{\"file_id\":\"file_123\"}', updated_at = '{{timestamp}}' WHERE (id = 9)","affected":1},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (resource_type = 'video') AND (resource_id = 'video_metadata_only')","rows":[[9,"video","video_metadata_only","vid_metadata_only",{"text":"{\"file_id\": \"file_123\"}"},"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"1d10ebcc-1ea5-5e39-b578-1a6724a6a265"},null,{"time":"2026-11-04T17:18:40.809365Z"},{"time":"2026-11-04T17:18:40.808458Z"},{"time":"2026-11-04T17:18:40.810177Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"}
]`,
		},
		"TestAIGenerationStore_UpdateWithStatus": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_cas', 'vid_cas', DEFAULT, 'user-1', 'openai/gpt-video', 'in_progress', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'e3552ca3-b32b-5dd9-8aec-3d1d3465c126', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[8,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:40.777238Z"},{"time":"2026-11-04T17:18:40.777238Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"sql":"UPDATE \"ai_generations\" AS \"ai_generation\" SET \"resource_type\" = 'video', \"resource_id\" = 'video_cas', \"provider_resource_id\" = 'vid_cas', \"provider_metadata\" = NULL, \"owner_uuid\" = 'user-1', \"model_id\" = 'openai/gpt-video', \"status\" = 'completed', \"fail_reason\" = NULL, \"progress\" = NULL, \"started_at\" = NULL, \"finished_at\" = NULL, \"upstream_id\" = NULL, \"event_uuid\" = 'e3552ca3-b32b-5dd9-8aec-3d1d3465c126', \"metering_metadata\" = NULL, \"event_published_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (status = 'queued') AND (\"ai_generation\".\"id\" = 8)","affected":0},
{"sql":"UPDATE \"ai_generations\" AS \"ai_generation\" SET \"resource_type\" = 'video', \"resource_id\" = 'video_cas', \"provider_resource_id\" = 'vid_cas', \"provider_metadata\" = NULL, \"owner_uuid\" = 'user-1', \"model_id\" = 'openai/gpt-video', \"status\" = 'completed', \"fail_reason\" = NULL, \"progress\" = NULL, \"started_at\" = NULL, \"finished_at\" = NULL, \"upstream_id\" = NULL, \"event_uuid\" = 'e3552ca3-b32b-5dd9-8aec-3d1d3465c126', \"metering_metadata\" = NULL, \"event_published_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (status = 'in_progress') AND (\"ai_generation\".\"id\" = 8)","affected":1},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (resource_type = 'video') AND (resource_id = 'video_cas')","rows":[[8,"video","video_cas","vid_cas",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"e3552ca3-b32b-5dd9-8aec-3d1d3465c126"},null,null,{"time":"2026-11-04T17:18:40.777238Z"},{"time":"2026-11-04T17:18:40.779577Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"}
]`,
		},
		"TestAIGenerationStore_PublishMeteringEventInTx": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_publish', 'vid_publish', DEFAULT, 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'e7e6c32b-5c7a-5070-8cad-3989098a066d', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:13.529267Z"},{"time":"2026-11-04T17:38:13.529267Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"tx":"begin"},
{"rows":[[1,"video","video_publish","vid_publish",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"e7e6c32b-5c7a-5070-8cad-3989098a066d"},null,null,{"time":"2026-11-04T17:38:13.529267Z"},{"time":"2026-11-04T17:38:13.529267Z"}]],"sql_ref":"selectAiGenerations_f71011e","columns_ref":"aiGenerationsFields_f8459d7"},
{"sql":"UPDATE \"ai_generations\" AS \"ai_generation\" SET \"event_published_at\" = '{{timestamp}}' WHERE (\"ai_generation\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (resource_type = 'video') AND (resource_id = 'video_publish')","rows":[[1,"video","video_publish","vid_publish",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"e7e6c32b-5c7a-5070-8cad-3989098a066d"},null,{"time":"2026-11-04T17:38:13.531599Z"},{"time":"2026-11-04T17:38:13.529267Z"},{"time":"2026-11-04T17:38:13.529267Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"},
{"tx":"begin"},
{"rows":[[1,"video","video_publish","vid_publish",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"e7e6c32b-5c7a-5070-8cad-3989098a066d"},null,{"time":"2026-11-04T17:38:13.531599Z"},{"time":"2026-11-04T17:38:13.529267Z"},{"time":"2026-11-04T17:38:13.529267Z"}]],"sql_ref":"selectAiGenerations_f71011e","columns_ref":"aiGenerationsFields_f8459d7"},
{"tx":"commit"}
]`,
		},
		"TestAIGenerationStore_PublishMeteringEventInTxDoesNotMarkOnPublishFailure": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_publish_failure', 'vid_publish_failure', DEFAULT, 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '81990cdc-24c9-5332-8e47-0e38bcf2662b', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[4,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:13.638977Z"},{"time":"2026-11-04T17:38:13.638977Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"tx":"begin"},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (id = 4) FOR UPDATE","rows":[[4,"video","video_publish_failure","vid_publish_failure",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"81990cdc-24c9-5332-8e47-0e38bcf2662b"},null,null,{"time":"2026-11-04T17:38:13.638977Z"},{"time":"2026-11-04T17:38:13.638977Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"},
{"tx":"rollback"},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (resource_type = 'video') AND (resource_id = 'video_publish_failure')","rows":[[4,"video","video_publish_failure","vid_publish_failure",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,{"text":"81990cdc-24c9-5332-8e47-0e38bcf2662b"},null,null,{"time":"2026-11-04T17:38:13.638977Z"},{"time":"2026-11-04T17:38:13.638977Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"}
]`,
		},
		"TestAIGenerationStore_PublishMeteringEventInTxRequiresEventUUID": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_publish_no_uuid', 'vid_publish_no_uuid', DEFAULT, 'user-1', 'openai/gpt-video', 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[3,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:13.602791Z"},{"time":"2026-11-04T17:38:13.602791Z"}]],"columns_ref":"aiGenerationsFields_043b13d"},
{"tx":"begin"},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (id = 3) FOR UPDATE","rows":[[3,"video","video_publish_no_uuid","vid_publish_no_uuid",null,"user-1","openai/gpt-video","completed",null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:13.602791Z"},{"time":"2026-11-04T17:38:13.602791Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"},
{"tx":"rollback"}
]`,
		},
		"TestAIGenerationStore_PublishMeteringEventInTxSkipsNonCompleted": {
			"default": `[
{"sql":"INSERT INTO \"ai_generations\" (\"id\", \"resource_type\", \"resource_id\", \"provider_resource_id\", \"provider_metadata\", \"owner_uuid\", \"model_id\", \"status\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"event_uuid\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'video', 'video_publish_in_progress', 'vid_publish_in_progress', DEFAULT, 'user-1', 'openai/gpt-video', 'in_progress', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '3a474331-7928-5e75-930b-ef3d05abdedc', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"provider_metadata\", \"fail_reason\", \"progress\", \"started_at\", \"finished_at\", \"upstream_id\", \"metering_metadata\", \"event_published_at\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:13.56625Z"},{"time":"2026-11-04T17:38:13.56625Z"}]],"columns_ref":"aiGenerationsFields_10fe4b9"},
{"tx":"begin"},
{"sql":"SELECT \"ai_generation\".\"id\", \"ai_generation\".\"resource_type\", \"ai_generation\".\"resource_id\", \"ai_generation\".\"provider_resource_id\", \"ai_generation\".\"provider_metadata\", \"ai_generation\".\"owner_uuid\", \"ai_generation\".\"model_id\", \"ai_generation\".\"status\", \"ai_generation\".\"fail_reason\", \"ai_generation\".\"progress\", \"ai_generation\".\"started_at\", \"ai_generation\".\"finished_at\", \"ai_generation\".\"upstream_id\", \"ai_generation\".\"event_uuid\", \"ai_generation\".\"metering_metadata\", \"ai_generation\".\"event_published_at\", \"ai_generation\".\"created_at\", \"ai_generation\".\"updated_at\" FROM \"ai_generations\" AS \"ai_generation\" WHERE (id = 2) FOR UPDATE","rows":[[2,"video","video_publish_in_progress","vid_publish_in_progress",null,"user-1","openai/gpt-video","in_progress",null,null,null,null,null,{"text":"3a474331-7928-5e75-930b-ef3d05abdedc"},null,null,{"time":"2026-11-04T17:38:13.56625Z"},{"time":"2026-11-04T17:38:13.56625Z"}]],"columns_ref":"aiGenerationsFields_f8459d7"},
{"tx":"commit"}
]`,
		},
	},
})
