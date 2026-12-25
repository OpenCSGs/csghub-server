package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestDeployLogStore_DeployLogs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployLog)
	ctx := context.TODO()

	store := database.NewDeployTaskLogWithDB(db)

	log := database.DeployLog{
		ClusterID:        "clsid",
		SvcName:          "svc",
		PodName:          "pod1",
		UserContainerLog: "test log1",
	}

	res, err := store.UpdateDeployLogs(ctx, log)
	require.Nil(t, err)
	require.Equal(t, "svc", res.SvcName)
	require.Equal(t, "pod1", res.PodName)

	res, err = store.GetDeployLogs(ctx, log)
	require.Nil(t, err)
	require.Equal(t, "svc", res.SvcName)
	require.Equal(t, "pod1", res.PodName)
	require.Equal(t, "test log1", res.UserContainerLog)
}

// sqlFixturesDeployLog shares exact SQL and columns and decodes only the selected test.
var sqlFixturesDeployLog = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestDeployLogStore_DeployLogs": {
			"default": `[
{"sql":"INSERT INTO \"deploy_logs\" AS \"deploy_log\" (\"id\", \"deploy_id\", \"cluster_id\", \"svc_name\", \"pod_name\", \"pod_status\", \"user_container_log\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'clsid', 'svc', 'pod1', DEFAULT, 'test log1', DEFAULT, DEFAULT) ON CONFLICT (cluster_id, svc_name, pod_name) DO UPDATE SET pod_status = '', user_container_log = 'test log1', deploy_id = 0, updated_at = now() RETURNING \"id\", \"pod_status\", \"created_at\", \"updated_at\"","columns":["id","pod_status","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:41.874458Z"},{"time":"2026-11-04T17:18:41.874458Z"}]]},
{"sql":"SELECT \"deploy_log\".\"id\", \"deploy_log\".\"deploy_id\", \"deploy_log\".\"cluster_id\", \"deploy_log\".\"svc_name\", \"deploy_log\".\"pod_name\", \"deploy_log\".\"pod_status\", \"deploy_log\".\"user_container_log\", \"deploy_log\".\"created_at\", \"deploy_log\".\"updated_at\" FROM \"deploy_logs\" AS \"deploy_log\" WHERE (cluster_id = 'clsid') AND (svc_name = 'svc') AND (pod_name = 'pod1')","columns":["id","deploy_id","cluster_id","svc_name","pod_name","pod_status","user_container_log","created_at","updated_at"],"rows":[[1,0,"clsid","svc","pod1",null,"test log1",{"time":"2026-11-04T17:18:41.874458Z"},{"time":"2026-11-04T17:18:41.874458Z"}]]}
]`,
		},
	},
})
