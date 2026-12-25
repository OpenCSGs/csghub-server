package database_test

import (
	"context"
	"testing"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAddRevision(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesKantiveServiceRevison)

	store := database.NewKnativeServiceRevisionStoreWithDB(db)
	revision := &database.KnativeServiceRevision{
		SvcName:        "test-svc",
		RevisionName:   "test-revision-1",
		CommitID:       "test-commit-1",
		TrafficPercent: 100,
		IsReady:        false,
		CreateTime:     time.Now(),
	}
	err := store.AddRevision(context.Background(), *revision)
	if err != nil {
		t.Errorf("Add revision failed: %v", err)
	}

	revision = &database.KnativeServiceRevision{
		SvcName:        "test-svc",
		RevisionName:   "test-revision-1",
		CommitID:       "test-commit-1",
		TrafficPercent: 80,
		IsReady:        false,
		CreateTime:     time.Now(),
	}

	revision2 := &database.KnativeServiceRevision{
		SvcName:        "test-svc",
		RevisionName:   "test-revision-1",
		CommitID:       "test-commit-2",
		TrafficPercent: 20,
		IsReady:        false,
		CreateTime:     time.Now(),
	}
	err = store.AddRevision(context.Background(), *revision)
	if err != nil {
		t.Errorf("Add revision failed: %v", err)
	}
	err = store.AddRevision(context.Background(), *revision2)
	if err != nil {
		t.Errorf("Add revision failed: %v", err)
	}
	result, err := store.ListRevisions(context.Background(), "test-svc")
	if err != nil {
		t.Errorf("Get revision failed: %v", err)
	}

	if len(result) != 2 {
		t.Errorf("Get revision failed: expect 2, got %d", len(result))
	}

}

func TestGetRevision(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesKantiveServiceRevison)
	store := database.NewKnativeServiceRevisionStoreWithDB(db)
	result, err := store.ListRevisions(context.Background(), "test-svc")
	if err != nil {
		t.Errorf("Get revision failed: %v", err)
	}
	if result != nil {
		t.Errorf("Get revision failed: expect nil, got %v", result)
	}

}

// sqlFixturesKantiveServiceRevison shares exact SQL and columns and decodes only the selected test.
var sqlFixturesKantiveServiceRevison = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectKnativeServiceRevisions_653a271": `SELECT "knative_service_revision"."id", "knative_service_revision"."commit_id", "knative_service_revision"."svc_name", "knative_service_revision"."revision_name", "knative_service_revision"."traffic_percent", "knative_service_revision"."is_ready", "knative_service_revision"."message", "knative_service_revision"."reason", "knative_service_revision"."create_time" FROM "knative_service_revisions" AS "knative_service_revision" WHERE (svc_name = 'test-svc')`,
	},
	Tests: map[string]map[string]string{
		"TestAddRevision": {
			"default": `[
{"sql":"INSERT INTO \"knative_service_revisions\" AS \"knative_service_revision\" (\"id\", \"commit_id\", \"svc_name\", \"revision_name\", \"traffic_percent\", \"is_ready\", \"message\", \"reason\", \"create_time\") VALUES (DEFAULT, 'test-commit-1', 'test-svc', 'test-revision-1', 100, FALSE, '', '', '{{timestamp}}') ON CONFLICT(svc_name,commit_id) DO UPDATE SET \"commit_id\" = EXCLUDED.\"commit_id\", \"svc_name\" = EXCLUDED.\"svc_name\", \"revision_name\" = EXCLUDED.\"revision_name\", \"traffic_percent\" = EXCLUDED.\"traffic_percent\", \"is_ready\" = EXCLUDED.\"is_ready\", \"message\" = EXCLUDED.\"message\", \"reason\" = EXCLUDED.\"reason\", \"create_time\" = EXCLUDED.\"create_time\" RETURNING \"id\"","columns":["id"],"rows":[[1]]},
{"sql":"INSERT INTO \"knative_service_revisions\" AS \"knative_service_revision\" (\"id\", \"commit_id\", \"svc_name\", \"revision_name\", \"traffic_percent\", \"is_ready\", \"message\", \"reason\", \"create_time\") VALUES (DEFAULT, 'test-commit-1', 'test-svc', 'test-revision-1', 80, FALSE, '', '', '{{timestamp}}') ON CONFLICT(svc_name,commit_id) DO UPDATE SET \"commit_id\" = EXCLUDED.\"commit_id\", \"svc_name\" = EXCLUDED.\"svc_name\", \"revision_name\" = EXCLUDED.\"revision_name\", \"traffic_percent\" = EXCLUDED.\"traffic_percent\", \"is_ready\" = EXCLUDED.\"is_ready\", \"message\" = EXCLUDED.\"message\", \"reason\" = EXCLUDED.\"reason\", \"create_time\" = EXCLUDED.\"create_time\" RETURNING \"id\"","columns":["id"],"rows":[[1]]},
{"sql":"INSERT INTO \"knative_service_revisions\" AS \"knative_service_revision\" (\"id\", \"commit_id\", \"svc_name\", \"revision_name\", \"traffic_percent\", \"is_ready\", \"message\", \"reason\", \"create_time\") VALUES (DEFAULT, 'test-commit-2', 'test-svc', 'test-revision-1', 20, FALSE, '', '', '{{timestamp}}') ON CONFLICT(svc_name,commit_id) DO UPDATE SET \"commit_id\" = EXCLUDED.\"commit_id\", \"svc_name\" = EXCLUDED.\"svc_name\", \"revision_name\" = EXCLUDED.\"revision_name\", \"traffic_percent\" = EXCLUDED.\"traffic_percent\", \"is_ready\" = EXCLUDED.\"is_ready\", \"message\" = EXCLUDED.\"message\", \"reason\" = EXCLUDED.\"reason\", \"create_time\" = EXCLUDED.\"create_time\" RETURNING \"id\"","columns":["id"],"rows":[[3]]},
{"columns":["id","commit_id","svc_name","revision_name","traffic_percent","is_ready","message","reason","create_time"],"sql_ref":"selectKnativeServiceRevisions_653a271","rows":[
  [1,"test-commit-1","test-svc","test-revision-1",80,false,"","",{"time":"2026-11-04T17:38:15.597191Z"}],
  [3,"test-commit-2","test-svc","test-revision-1",20,false,"","",{"time":"2026-11-04T17:38:15.597191Z"}]
]}
]`,
		},
		"TestGetRevision": {
			"default": `[
{"columns":["id","commit_id","svc_name","revision_name","traffic_percent","is_ready","message","reason","create_time"],"sql_ref":"selectKnativeServiceRevisions_653a271"}
]`,
		},
	},
})
