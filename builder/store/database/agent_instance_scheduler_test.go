package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentInstanceSchedulerStore_CountByUserUUID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceScheduler)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	instanceStore := database.NewAgentInstanceStoreWithDB(db)
	schedulerStore := database.NewAgentInstanceSchedulerStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create agent instances for both users (use unique content_id per user to satisfy unique constraint)
	instance1 := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID1,
		Type:       "code",
		ContentID:  "genius-agent-" + userUUID1,
		Public:     false,
	}
	createdInstance1, err := instanceStore.Create(ctx, instance1)
	require.NoError(t, err)

	instance2 := &database.AgentInstance{
		TemplateID: 2,
		UserUUID:   userUUID2,
		Type:       "code",
		ContentID:  "genius-agent-" + userUUID2,
		Public:     false,
	}
	createdInstance2, err := instanceStore.Create(ctx, instance2)
	require.NoError(t, err)

	baseTime := time.Date(2025, 1, 1, 1, 0, 0, 0, time.UTC)

	// Count with no schedulers (should return 0)
	count, err := schedulerStore.CountByUserUUID(ctx, userUUID1)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Create active and paused schedulers for user1
	s1 := &database.AgentInstanceScheduler{
		UserUUID:       userUUID1,
		InstanceID:     createdInstance1.ID,
		Name:           "s1",
		Prompt:         "p1",
		ScheduleType:   types.AgentScheduleTypeDaily,
		CronExpression: "0 1 * * *",
		StartDate:      baseTime,
		StartTime:      baseTime,
		Status:         types.AgentSchedulerStatusActive,
	}
	_, err = schedulerStore.Create(ctx, s1)
	require.NoError(t, err)

	s2 := &database.AgentInstanceScheduler{
		UserUUID:       userUUID1,
		InstanceID:     createdInstance1.ID,
		Name:           "s2",
		Prompt:         "p2",
		ScheduleType:   types.AgentScheduleTypeDaily,
		CronExpression: "0 2 * * *",
		StartDate:      baseTime,
		StartTime:      baseTime,
		Status:         types.AgentSchedulerStatusPaused,
	}
	_, err = schedulerStore.Create(ctx, s2)
	require.NoError(t, err)

	// Count should be 2 (active + paused, excluding finished)
	count, err = schedulerStore.CountByUserUUID(ctx, userUUID1)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Create finished scheduler for user1
	s3 := &database.AgentInstanceScheduler{
		UserUUID:       userUUID1,
		InstanceID:     createdInstance1.ID,
		Name:           "s3",
		Prompt:         "p3",
		ScheduleType:   types.AgentScheduleTypeOnce,
		CronExpression: "0 1 1 1 *",
		StartDate:      baseTime,
		StartTime:      baseTime,
		Status:         types.AgentSchedulerStatusFinished,
	}
	_, err = schedulerStore.Create(ctx, s3)
	require.NoError(t, err)

	// Count should still be 2 (finished excluded)
	count, err = schedulerStore.CountByUserUUID(ctx, userUUID1)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Create scheduler for user2
	s4 := &database.AgentInstanceScheduler{
		UserUUID:       userUUID2,
		InstanceID:     createdInstance2.ID,
		Name:           "s4",
		Prompt:         "p4",
		ScheduleType:   types.AgentScheduleTypeDaily,
		CronExpression: "0 1 * * *",
		StartDate:      baseTime,
		StartTime:      baseTime,
		Status:         types.AgentSchedulerStatusActive,
	}
	_, err = schedulerStore.Create(ctx, s4)
	require.NoError(t, err)

	count, err = schedulerStore.CountByUserUUID(ctx, userUUID2)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Count with non-existent user (should return 0)
	nonExistentUser := fixtureUUID().String()
	count, err = schedulerStore.CountByUserUUID(ctx, nonExistentUser)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

// sqlFixturesAgentInstanceScheduler shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentInstanceScheduler = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentInstanceSchedulers_cc3f7f9": `SELECT count(*) FROM "agent_instance_schedulers" AS "agent_instance_scheduler" WHERE (user_uuid = '68c771d4-95e6-59d4-b171-9f11c585be8e') AND (status != 'finished')`,
	},
	Columns: map[string][]string{
		"agentInstancesFields_45c5bdc_publication": {"id", "publication_state", "name", "description", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentInstanceSchedulerStore_CountByUserUUID": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '68c771d4-95e6-59d4-b171-9f11c585be8e', 'code', 'genius-agent-68c771d4-95e6-59d4-b171-9f11c585be8e', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'd905cb37-a3f1-59e2-aa98-6714a0809b29', 'code', 'genius-agent-d905cb37-a3f1-59e2-aa98-6714a0809b29', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[8,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAgentInstanceSchedulers_cc3f7f9"},
{"sql":"INSERT INTO \"agent_instance_schedulers\" (\"id\", \"user_uuid\", \"instance_id\", \"name\", \"prompt\", \"schedule_type\", \"cron_expression\", \"start_date\", \"start_time\", \"end_date\", \"schedule_id\", \"status\", \"last_run_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '68c771d4-95e6-59d4-b171-9f11c585be8e', 7, 's1', 'p1', 'daily', '0 1 * * *', '2025-01-01 01:00:00+00:00', '2025-01-01 01:00:00+00:00', DEFAULT, DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_date\", \"schedule_id\", \"last_run_at\", \"created_at\", \"updated_at\"","columns":["id","end_date","schedule_id","last_run_at","created_at","updated_at"],"rows":[[1,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]]},
{"sql":"INSERT INTO \"agent_instance_schedulers\" (\"id\", \"user_uuid\", \"instance_id\", \"name\", \"prompt\", \"schedule_type\", \"cron_expression\", \"start_date\", \"start_time\", \"end_date\", \"schedule_id\", \"status\", \"last_run_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '68c771d4-95e6-59d4-b171-9f11c585be8e', 7, 's2', 'p2', 'daily', '0 2 * * *', '2025-01-01 01:00:00+00:00', '2025-01-01 01:00:00+00:00', DEFAULT, DEFAULT, 'paused', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_date\", \"schedule_id\", \"last_run_at\", \"created_at\", \"updated_at\"","columns":["id","end_date","schedule_id","last_run_at","created_at","updated_at"],"rows":[[2,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAgentInstanceSchedulers_cc3f7f9"},
{"sql":"INSERT INTO \"agent_instance_schedulers\" (\"id\", \"user_uuid\", \"instance_id\", \"name\", \"prompt\", \"schedule_type\", \"cron_expression\", \"start_date\", \"start_time\", \"end_date\", \"schedule_id\", \"status\", \"last_run_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '68c771d4-95e6-59d4-b171-9f11c585be8e', 7, 's3', 'p3', 'once', '0 1 1 1 *', '2025-01-01 01:00:00+00:00', '2025-01-01 01:00:00+00:00', DEFAULT, DEFAULT, 'finished', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_date\", \"schedule_id\", \"last_run_at\", \"created_at\", \"updated_at\"","columns":["id","end_date","schedule_id","last_run_at","created_at","updated_at"],"rows":[[3,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAgentInstanceSchedulers_cc3f7f9"},
{"sql":"INSERT INTO \"agent_instance_schedulers\" (\"id\", \"user_uuid\", \"instance_id\", \"name\", \"prompt\", \"schedule_type\", \"cron_expression\", \"start_date\", \"start_time\", \"end_date\", \"schedule_id\", \"status\", \"last_run_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd905cb37-a3f1-59e2-aa98-6714a0809b29', 8, 's4', 'p4', 'daily', '0 1 * * *', '2025-01-01 01:00:00+00:00', '2025-01-01 01:00:00+00:00', DEFAULT, DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"end_date\", \"schedule_id\", \"last_run_at\", \"created_at\", \"updated_at\"","columns":["id","end_date","schedule_id","last_run_at","created_at","updated_at"],"rows":[[4,null,null,null,{"time":"2026-11-04T17:18:38.631945Z"},{"time":"2026-11-04T17:18:38.631945Z"}]]},
{"sql":"SELECT count(*) FROM \"agent_instance_schedulers\" AS \"agent_instance_scheduler\" WHERE (user_uuid = 'd905cb37-a3f1-59e2-aa98-6714a0809b29') AND (status != 'finished')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"agent_instance_schedulers\" AS \"agent_instance_scheduler\" WHERE (user_uuid = '0cb53b00-bf5e-5aca-be58-87915ba36084') AND (status != 'finished')","columns":["count"],"rows":[[0]]}
]`,
		},
	},
})
