package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestImagebuilderStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesImageBuilder) // Initialize test database                               // Close database after test
	ctx := context.TODO()                               // Create context
	imd := database.NewImageBuilderStoreWithDB(db)      // Create store instance with test database

	newWork := &database.ImageBuilderWork{
		WorkName:            "test-work",
		WorkStatus:          "Pending",
		Message:             "",
		ImagePath:           "test:v1",
		BuildId:             "test",
		PodName:             "test-pod",
		ClusterID:           "test-cluster",
		Namespace:           "test-namespace",
		InitContainerStatus: "Running",
		InitContainerLog:    "Init log",
		MainContainerLog:    "Main log",
	}

	// Test Create method
	createdWork, err := imd.Create(ctx, newWork)
	require.NoError(t, err)           // Verify that there is no error
	require.NotNil(t, createdWork.ID) // Verify that the returned work ID is not nil

	// Test FindByWorkName method
	foundWork, err := imd.FindByWorkName(ctx, newWork.WorkName)
	require.NoError(t, err)                                    // Verify that there is no error
	require.Equal(t, newWork.WorkName, foundWork.WorkName)     // Validate work name
	require.Equal(t, newWork.WorkStatus, foundWork.WorkStatus) // Verify work status

	// Test UpdateByWorkName method
	newWork.WorkStatus = "InProgress" // Update work status
	updatedWork, err := imd.UpdateByWorkName(ctx, newWork)
	require.NoError(t, err)                                      // Verify that there is no error
	require.Equal(t, newWork.WorkStatus, updatedWork.WorkStatus) // Verify updated work status

	// Test QueryStatusByBuildID method
	statusWork, err := imd.QueryStatusByBuildID(ctx, newWork.BuildId)
	require.NoError(t, err)                                     // Verify that there is no error
	require.Equal(t, newWork.WorkStatus, statusWork.WorkStatus) // Verify work status by build ID

	foundWork, err = imd.FindByImagePath(ctx, newWork.ImagePath)
	require.NoError(t, err)                                  // Verify that there is no error
	require.Equal(t, newWork.ImagePath, foundWork.ImagePath) // Validate image path
}

// sqlFixturesImageBuilder shares exact SQL and columns and decodes only the selected test.
var sqlFixturesImageBuilder = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectImageBuilderWorks_17bd598": `SELECT "image_builder_work"."id", "image_builder_work"."work_name", "image_builder_work"."work_status", "image_builder_work"."message", "image_builder_work"."pod_name", "image_builder_work"."cluster_id", "image_builder_work"."namespace", "image_builder_work"."image_path", "image_builder_work"."build_id", "image_builder_work"."init_container_status", "image_builder_work"."init_container_log", "image_builder_work"."main_container_log", "image_builder_work"."created_at", "image_builder_work"."updated_at" FROM "image_builder_works" AS "image_builder_work" WHERE (work_name = 'test-work')`,
	},
	Columns: map[string][]string{
		"imageBuilderWorksFields_84ccfc6": {"id", "work_name", "work_status", "message", "pod_name", "cluster_id", "namespace", "image_path", "build_id", "init_container_status", "init_container_log", "main_container_log", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestImagebuilderStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"image_builder_works\" (\"id\", \"work_name\", \"work_status\", \"message\", \"pod_name\", \"cluster_id\", \"namespace\", \"image_path\", \"build_id\", \"init_container_status\", \"init_container_log\", \"main_container_log\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-work', 'Pending', '', 'test-pod', 'test-cluster', 'test-namespace', 'test:v1', 'test', 'Running', 'Init log', 'Main log', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:42.920704Z"},{"time":"2026-11-04T17:18:42.920704Z"}]]},
{"rows":[[1,"test-work","Pending","","test-pod","test-cluster","test-namespace","test:v1","test","Running","Init log","Main log",{"time":"2026-11-04T17:18:42.920704Z"},{"time":"2026-11-04T17:18:42.920704Z"}]],"sql_ref":"selectImageBuilderWorks_17bd598","columns_ref":"imageBuilderWorksFields_84ccfc6"},
{"rows":[[1,"test-work","Pending","","test-pod","test-cluster","test-namespace","test:v1","test","Running","Init log","Main log",{"time":"2026-11-04T17:18:42.920704Z"},{"time":"2026-11-04T17:18:42.920704Z"}]],"sql_ref":"selectImageBuilderWorks_17bd598","columns_ref":"imageBuilderWorksFields_84ccfc6"},
{"sql":"UPDATE \"image_builder_works\" AS \"image_builder_work\" SET \"work_name\" = 'test-work', \"work_status\" = 'InProgress', \"message\" = '', \"pod_name\" = 'test-pod', \"cluster_id\" = 'test-cluster', \"namespace\" = 'test-namespace', \"image_path\" = 'test:v1', \"build_id\" = 'test', \"init_container_status\" = 'Running', \"init_container_log\" = 'Init log', \"main_container_log\" = 'Main log', \"updated_at\" = '{{timestamp}}' WHERE (\"image_builder_work\".\"id\" = 1)","affected":1},
{"sql":"SELECT \"image_builder_work\".\"id\", \"image_builder_work\".\"work_name\", \"image_builder_work\".\"work_status\", \"image_builder_work\".\"message\", \"image_builder_work\".\"pod_name\", \"image_builder_work\".\"cluster_id\", \"image_builder_work\".\"namespace\", \"image_builder_work\".\"image_path\", \"image_builder_work\".\"build_id\", \"image_builder_work\".\"init_container_status\", \"image_builder_work\".\"init_container_log\", \"image_builder_work\".\"main_container_log\", \"image_builder_work\".\"created_at\", \"image_builder_work\".\"updated_at\" FROM \"image_builder_works\" AS \"image_builder_work\" WHERE (build_id = 'test')","rows":[[1,"test-work","InProgress","","test-pod","test-cluster","test-namespace","test:v1","test","Running","Init log","Main log",{"time":"2026-11-04T17:18:42.920704Z"},{"time":"2026-11-04T17:18:42.923146Z"}]],"columns_ref":"imageBuilderWorksFields_84ccfc6"},
{"sql":"SELECT \"image_builder_work\".\"id\", \"image_builder_work\".\"work_name\", \"image_builder_work\".\"work_status\", \"image_builder_work\".\"message\", \"image_builder_work\".\"pod_name\", \"image_builder_work\".\"cluster_id\", \"image_builder_work\".\"namespace\", \"image_builder_work\".\"image_path\", \"image_builder_work\".\"build_id\", \"image_builder_work\".\"init_container_status\", \"image_builder_work\".\"init_container_log\", \"image_builder_work\".\"main_container_log\", \"image_builder_work\".\"created_at\", \"image_builder_work\".\"updated_at\" FROM \"image_builder_works\" AS \"image_builder_work\" WHERE (image_path = 'test:v1')","rows":[[1,"test-work","InProgress","","test-pod","test-cluster","test-namespace","test:v1","test","Running","Init log","Main log",{"time":"2026-11-04T17:18:42.920704Z"},{"time":"2026-11-04T17:18:42.923146Z"}]],"columns_ref":"imageBuilderWorksFields_84ccfc6"}
]`,
		},
	},
})
