package database_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestDataviewerStore_CreateAndGetViewerByRepoIDAndUpdate(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDataviewer)

	ctx := context.TODO()

	viewer := database.Dataviewer{
		RepoID:     1,
		RepoPath:   "test/path",
		RepoBranch: "test-branch",
		WorkflowID: "test-workflow",
	}

	dv := database.NewDataViewerStoreWithDB(db)
	err := dv.CreateViewer(ctx, viewer)
	require.Nil(t, err)

	res, err := dv.GetViewerByRepoID(ctx, int64(1))
	require.Nil(t, err)
	require.Equal(t, res.RepoID, int64(1))
	require.Equal(t, res.WorkflowID, "test-workflow")

	viewer.WorkflowID = "updated-workflow"
	res, err = dv.UpdateViewer(ctx, viewer)
	require.Nil(t, err)
	require.Equal(t, res.WorkflowID, "updated-workflow")
}

// TestDataviewerStore_CreateAndGetAndUpdateJob checks job creation, workflow lookup, and affected-row validation.
func TestDataviewerStore_CreateAndGetAndUpdateJob(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewDataViewerStoreWithDB(db)
	ctx := context.Background()
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "dataviewer_jobs"`,
		`VALUES (DEFAULT, 7, 'workflow-a', 0, FALSE`,
		`RETURNING`,
		`"updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	require.NoError(t, store.CreateJob(ctx, database.DataviewerJob{RepoID: 7, WorkflowID: "workflow-a", Status: types.WorkflowPending}))
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "dataviewer_jobs" AS "dataviewer_job" WHERE (workflow_id = 'workflow-a')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repo_id", "workflow_id", "status"}).AddRow(9, 7, "workflow-a", 0))
	got, err := store.GetJob(ctx, "workflow-a")
	require.NoError(t, err)
	require.Equal(t, int64(7), got.RepoID)
	got.Status = types.WorkflowDone
	for _, affected := range []int64{1, 0} {
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "dataviewer_jobs" AS "dataviewer_job" SET`,
			`"workflow_id" = 'workflow-a'`,
			fmt.Sprintf(`"status" = %d`, types.WorkflowDone),
			`WHERE ("dataviewer_job"."id" = 9)`,
		)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		updated, err := store.UpdateJob(ctx, *got)
		if affected == 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.Equal(t, types.WorkflowDone, updated.Status)
		}
	}
}

// TestDataviewerStore_GetRunningJobsByRepoID checks the pending/running interval and repository scope.
func TestDataviewerStore_GetRunningJobsByRepoID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "dataviewer_jobs" AS "dataviewer_job" WHERE (repo_id = 7) AND (status >= 0 and status <=1)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repo_id", "status"}).AddRow(9, 7, 0).AddRow(10, 7, 1))
	got, err := database.NewDataViewerStoreWithDB(db).GetRunningJobsByRepoID(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, 0, got[0].Status)
	require.Equal(t, 1, got[1].Status)
}

// TestDataviewerStore_GetLastSuccessfulJobByRepoID checks successful-job ordering and empty-result handling.
func TestDataviewerStore_GetLastSuccessfulJobByRepoID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	rows := sqlmock.NewRows([]string{"id", "repo_id", "status", "workflow_id"})
	rows.AddRow(9, 7, types.WorkflowDone, "workflow-a")

	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		fmt.Sprintf(`FROM "dataviewer_jobs" AS "dataviewer_job" WHERE (repo_id = 7) AND (status = %d) ORDER BY "id" DESC LIMIT 1`, types.WorkflowDone),
	)).
		WillReturnRows(rows)
	got, err := database.NewDataViewerStoreWithDB(db).GetLastSuccessfulJobByRepoID(context.Background(), 7)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "workflow-a", got.WorkflowID)
	require.Equal(t, types.WorkflowDone, got.Status)
}

// TestDataviewerStore_GetLastSuccessfulJobByRepoID_NoMatch checks successful-job ordering and empty-result handling.
func TestDataviewerStore_GetLastSuccessfulJobByRepoID_NoMatch(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	rows := sqlmock.NewRows([]string{"id", "repo_id", "status", "workflow_id"})

	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		fmt.Sprintf(`FROM "dataviewer_jobs" AS "dataviewer_job" WHERE (repo_id = 7) AND (status = %d) ORDER BY "id" DESC LIMIT 1`, types.WorkflowDone),
	)).
		WillReturnRows(rows)
	got, err := database.NewDataViewerStoreWithDB(db).GetLastSuccessfulJobByRepoID(context.Background(), 7)
	require.NoError(t, err)
	require.Nil(t, got)
}

// sqlFixturesDataviewer shares exact SQL and columns and decodes only the selected test.
var sqlFixturesDataviewer = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestDataviewerStore_CreateAndGetViewerByRepoIDAndUpdate": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"dataviewers\" (\"id\", \"repo_id\", \"repo_path\", \"repo_branch\", \"workflow_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'test/path', 'test-branch', 'test-workflow', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:14.879762Z"},{"time":"2026-11-04T17:38:14.879762Z"}]]},
{"sql":"INSERT INTO \"dataviewer_jobs\" (\"id\", \"repo_id\", \"workflow_id\", \"status\", \"auto_card\", \"card_data\", \"card_md5\", \"run_id\", \"logs\", \"start_time\", \"end_time\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'test-workflow', 0, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"card_data\", \"card_md5\", \"run_id\", \"logs\", \"start_time\", \"end_time\", \"created_at\", \"updated_at\"","columns":["id","card_data","card_md5","run_id","logs","start_time","end_time","created_at","updated_at"],"rows":[[1,null,null,null,null,null,null,{"time":"2026-11-04T17:38:14.879762Z"},{"time":"2026-11-04T17:38:14.879762Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"dataviewer\".\"id\", \"dataviewer\".\"repo_id\", \"dataviewer\".\"repo_path\", \"dataviewer\".\"repo_branch\", \"dataviewer\".\"workflow_id\", \"dataviewer\".\"created_at\", \"dataviewer\".\"updated_at\", \"dataviewer_job\".\"id\" AS \"dataviewer_job__id\", \"dataviewer_job\".\"repo_id\" AS \"dataviewer_job__repo_id\", \"dataviewer_job\".\"workflow_id\" AS \"dataviewer_job__workflow_id\", \"dataviewer_job\".\"status\" AS \"dataviewer_job__status\", \"dataviewer_job\".\"auto_card\" AS \"dataviewer_job__auto_card\", \"dataviewer_job\".\"card_data\" AS \"dataviewer_job__card_data\", \"dataviewer_job\".\"card_md5\" AS \"dataviewer_job__card_md5\", \"dataviewer_job\".\"run_id\" AS \"dataviewer_job__run_id\", \"dataviewer_job\".\"logs\" AS \"dataviewer_job__logs\", \"dataviewer_job\".\"start_time\" AS \"dataviewer_job__start_time\", \"dataviewer_job\".\"end_time\" AS \"dataviewer_job__end_time\", \"dataviewer_job\".\"created_at\" AS \"dataviewer_job__created_at\", \"dataviewer_job\".\"updated_at\" AS \"dataviewer_job__updated_at\" FROM \"dataviewers\" AS \"dataviewer\" LEFT JOIN \"dataviewer_jobs\" AS \"dataviewer_job\" ON (\"dataviewer_job\".\"workflow_id\" = \"dataviewer\".\"workflow_id\") WHERE (dataviewer.repo_id = 1)","columns":["id","repo_id","repo_path","repo_branch","workflow_id","created_at","updated_at","dataviewer_job__id","dataviewer_job__repo_id","dataviewer_job__workflow_id","dataviewer_job__status","dataviewer_job__auto_card","dataviewer_job__card_data","dataviewer_job__card_md5","dataviewer_job__run_id","dataviewer_job__logs","dataviewer_job__start_time","dataviewer_job__end_time","dataviewer_job__created_at","dataviewer_job__updated_at"],"rows":[[1,1,"test/path","test-branch","test-workflow",{"time":"2026-11-04T17:38:14.879762Z"},{"time":"2026-11-04T17:38:14.879762Z"},1,1,"test-workflow",0,true,null,null,null,null,null,null,{"time":"2026-11-04T17:38:14.879762Z"},{"time":"2026-11-04T17:38:14.879762Z"}]]},
{"sql":"UPDATE \"dataviewers\" AS \"dataviewer\" SET \"repo_id\" = 1, \"repo_path\" = 'test/path', \"repo_branch\" = 'test-branch', \"workflow_id\" = 'updated-workflow', \"updated_at\" = '{{timestamp}}' WHERE (\"dataviewer\".\"id\" = NULL)","affected":0}
]`,
		},
	},
})
