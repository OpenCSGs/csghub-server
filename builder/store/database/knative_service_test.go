package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestKnativeServiceStore_Get(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesKnativeService)
	ctx := context.TODO()

	store := database.NewKnativeServiceWithDB(db)
	err := store.Add(ctx, &database.KnativeService{
		Name:      "test",
		Status:    corev1.ConditionTrue,
		Code:      common.Running,
		ClusterID: "cluster1",
	})
	require.Nil(t, err)
	err = store.Add(ctx, &database.KnativeService{
		Name:      "test2",
		Status:    corev1.ConditionTrue,
		Code:      common.Running,
		ClusterID: "cluster1",
	})
	require.Nil(t, err)
	err = store.Add(ctx, &database.KnativeService{
		Name:      "test3",
		Status:    corev1.ConditionTrue,
		Code:      common.Running,
		ClusterID: "cluster2",
	})
	require.Nil(t, err)
	ks, err := store.Get(ctx, "test", "cluster1")
	require.Nil(t, err)
	require.Equal(t, "test", ks.Name)
	list, err := store.GetByCluster(ctx, "cluster1")
	require.Nil(t, err)
	require.Equal(t, 2, len(list))
}

func TestKnativeServiceStore_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesKnativeService)

	ctx := context.TODO()

	store := database.NewKnativeServiceWithDB(db)
	err := store.Add(ctx, &database.KnativeService{
		Name:      "test",
		Status:    corev1.ConditionTrue,
		Code:      common.Running,
		ClusterID: "cluster1",
	})
	require.Nil(t, err)
	err = store.Delete(ctx, "cluster1", "test")
	require.Nil(t, err)
	_, err = store.Get(ctx, "test", "cluster1")
	require.NotNil(t, err)
}

func TestKnativeServiceStore_Update(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesKnativeService)
	ctx := context.TODO()

	store := database.NewKnativeServiceWithDB(db)
	err := store.Add(ctx, &database.KnativeService{
		ID:        1,
		Name:      "test",
		Status:    corev1.ConditionFalse,
		Code:      common.Deploying,
		ClusterID: "cluster1",
	})
	require.Nil(t, err)
	err = store.Update(ctx, &database.KnativeService{
		ID:        1,
		Name:      "test",
		Status:    corev1.ConditionTrue,
		Code:      common.Running,
		ClusterID: "cluster1",
	})
	require.Nil(t, err)
	ks, err := store.Get(ctx, "test", "cluster1")
	require.Nil(t, err)
	require.Equal(t, corev1.ConditionTrue, ks.Status)
	require.Equal(t, common.Running, ks.Code)
}

// sqlFixturesKnativeService shares exact SQL and columns and decodes only the selected test.
var sqlFixturesKnativeService = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertKnativeServices_a6c07fe": `INSERT INTO "knative_services" AS "knative_service" ("id", "name", "status", "code", "cluster_id", "endpoint", "actual_replica", "desired_replica", "instances", "user_uuid", "deploy_id", "deploy_type", "deploy_sku", "order_detail_id", "task_id", "cluster_node", "queue_name", "created_at", "updated_at") VALUES (DEFAULT, 'test', 'True', 23, 'cluster1', '', 0, 0, 'null', '', 0, 0, '', 0, 0, '', '', DEFAULT, DEFAULT) ON CONFLICT(name, cluster_id) DO UPDATE SET "name" = EXCLUDED."name", "status" = EXCLUDED."status", "code" = EXCLUDED."code", "cluster_id" = EXCLUDED."cluster_id", "endpoint" = EXCLUDED."endpoint", "actual_replica" = EXCLUDED."actual_replica", "desired_replica" = EXCLUDED."desired_replica", "instances" = EXCLUDED."instances", "user_uuid" = EXCLUDED."user_uuid", "deploy_id" = EXCLUDED."deploy_id", "deploy_type" = EXCLUDED."deploy_type", "deploy_sku" = EXCLUDED."deploy_sku", "order_detail_id" = EXCLUDED."order_detail_id", "task_id" = EXCLUDED."task_id", "cluster_node" = EXCLUDED."cluster_node", "queue_name" = EXCLUDED."queue_name", "created_at" = EXCLUDED."created_at", "updated_at" = EXCLUDED."updated_at" RETURNING "id", "created_at", "updated_at"`,
		"selectKnativeServices_971794d": `SELECT "knative_service"."id", "knative_service"."name", "knative_service"."status", "knative_service"."code", "knative_service"."cluster_id", "knative_service"."endpoint", "knative_service"."actual_replica", "knative_service"."desired_replica", "knative_service"."instances", "knative_service"."user_uuid", "knative_service"."deploy_id", "knative_service"."deploy_type", "knative_service"."deploy_sku", "knative_service"."order_detail_id", "knative_service"."task_id", "knative_service"."cluster_node", "knative_service"."queue_name", "knative_service"."created_at", "knative_service"."updated_at" FROM "knative_services" AS "knative_service" WHERE (name = 'test' and cluster_id = 'cluster1')`,
	},
	Columns: map[string][]string{
		"knativeServicesFields_1463794": {"id", "name", "status", "code", "cluster_id", "endpoint", "actual_replica", "desired_replica", "instances", "user_uuid", "deploy_id", "deploy_type", "deploy_sku", "order_detail_id", "task_id", "cluster_node", "queue_name", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestKnativeServiceStore_Get": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}]],"sql_ref":"insertKnativeServices_a6c07fe"},
{"sql":"INSERT INTO \"knative_services\" AS \"knative_service\" (\"id\", \"name\", \"status\", \"code\", \"cluster_id\", \"endpoint\", \"actual_replica\", \"desired_replica\", \"instances\", \"user_uuid\", \"deploy_id\", \"deploy_type\", \"deploy_sku\", \"order_detail_id\", \"task_id\", \"cluster_node\", \"queue_name\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test2', 'True', 23, 'cluster1', '', 0, 0, 'null', '', 0, 0, '', 0, 0, '', '', DEFAULT, DEFAULT) ON CONFLICT(name, cluster_id) DO UPDATE SET \"name\" = EXCLUDED.\"name\", \"status\" = EXCLUDED.\"status\", \"code\" = EXCLUDED.\"code\", \"cluster_id\" = EXCLUDED.\"cluster_id\", \"endpoint\" = EXCLUDED.\"endpoint\", \"actual_replica\" = EXCLUDED.\"actual_replica\", \"desired_replica\" = EXCLUDED.\"desired_replica\", \"instances\" = EXCLUDED.\"instances\", \"user_uuid\" = EXCLUDED.\"user_uuid\", \"deploy_id\" = EXCLUDED.\"deploy_id\", \"deploy_type\" = EXCLUDED.\"deploy_type\", \"deploy_sku\" = EXCLUDED.\"deploy_sku\", \"order_detail_id\" = EXCLUDED.\"order_detail_id\", \"task_id\" = EXCLUDED.\"task_id\", \"cluster_node\" = EXCLUDED.\"cluster_node\", \"queue_name\" = EXCLUDED.\"queue_name\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}]]},
{"sql":"INSERT INTO \"knative_services\" AS \"knative_service\" (\"id\", \"name\", \"status\", \"code\", \"cluster_id\", \"endpoint\", \"actual_replica\", \"desired_replica\", \"instances\", \"user_uuid\", \"deploy_id\", \"deploy_type\", \"deploy_sku\", \"order_detail_id\", \"task_id\", \"cluster_node\", \"queue_name\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test3', 'True', 23, 'cluster2', '', 0, 0, 'null', '', 0, 0, '', 0, 0, '', '', DEFAULT, DEFAULT) ON CONFLICT(name, cluster_id) DO UPDATE SET \"name\" = EXCLUDED.\"name\", \"status\" = EXCLUDED.\"status\", \"code\" = EXCLUDED.\"code\", \"cluster_id\" = EXCLUDED.\"cluster_id\", \"endpoint\" = EXCLUDED.\"endpoint\", \"actual_replica\" = EXCLUDED.\"actual_replica\", \"desired_replica\" = EXCLUDED.\"desired_replica\", \"instances\" = EXCLUDED.\"instances\", \"user_uuid\" = EXCLUDED.\"user_uuid\", \"deploy_id\" = EXCLUDED.\"deploy_id\", \"deploy_type\" = EXCLUDED.\"deploy_type\", \"deploy_sku\" = EXCLUDED.\"deploy_sku\", \"order_detail_id\" = EXCLUDED.\"order_detail_id\", \"task_id\" = EXCLUDED.\"task_id\", \"cluster_node\" = EXCLUDED.\"cluster_node\", \"queue_name\" = EXCLUDED.\"queue_name\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}]]},
{"rows":[[1,"test","True",23,"cluster1","",0,0,{"text":"null"},"",0,0,"",0,0,"","",{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}]],"sql_ref":"selectKnativeServices_971794d","columns_ref":"knativeServicesFields_1463794"},
{"sql":"SELECT \"knative_service\".\"id\", \"knative_service\".\"name\", \"knative_service\".\"status\", \"knative_service\".\"code\", \"knative_service\".\"cluster_id\", \"knative_service\".\"endpoint\", \"knative_service\".\"actual_replica\", \"knative_service\".\"desired_replica\", \"knative_service\".\"instances\", \"knative_service\".\"user_uuid\", \"knative_service\".\"deploy_id\", \"knative_service\".\"deploy_type\", \"knative_service\".\"deploy_sku\", \"knative_service\".\"order_detail_id\", \"knative_service\".\"task_id\", \"knative_service\".\"cluster_node\", \"knative_service\".\"queue_name\", \"knative_service\".\"created_at\", \"knative_service\".\"updated_at\" FROM \"knative_services\" AS \"knative_service\" WHERE (cluster_id = 'cluster1')","columns_ref":"knativeServicesFields_1463794","rows":[
  [1,"test","True",23,"cluster1","",0,0,{"text":"null"},"",0,0,"",0,0,"","",{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}],
  [2,"test2","True",23,"cluster1","",0,0,{"text":"null"},"",0,0,"",0,0,"","",{"time":"2026-11-04T17:18:43.025658Z"},{"time":"2026-11-04T17:18:43.025658Z"}]
]}
]`,
		},
		"TestKnativeServiceStore_Update": {
			"default": `[
{"sql":"INSERT INTO \"knative_services\" AS \"knative_service\" (\"id\", \"name\", \"status\", \"code\", \"cluster_id\", \"endpoint\", \"actual_replica\", \"desired_replica\", \"instances\", \"user_uuid\", \"deploy_id\", \"deploy_type\", \"deploy_sku\", \"order_detail_id\", \"task_id\", \"cluster_node\", \"queue_name\", \"created_at\", \"updated_at\") VALUES (1, 'test', 'False', 20, 'cluster1', '', 0, 0, 'null', '', 0, 0, '', 0, 0, '', '', DEFAULT, DEFAULT) ON CONFLICT(name, cluster_id) DO UPDATE SET \"name\" = EXCLUDED.\"name\", \"status\" = EXCLUDED.\"status\", \"code\" = EXCLUDED.\"code\", \"cluster_id\" = EXCLUDED.\"cluster_id\", \"endpoint\" = EXCLUDED.\"endpoint\", \"actual_replica\" = EXCLUDED.\"actual_replica\", \"desired_replica\" = EXCLUDED.\"desired_replica\", \"instances\" = EXCLUDED.\"instances\", \"user_uuid\" = EXCLUDED.\"user_uuid\", \"deploy_id\" = EXCLUDED.\"deploy_id\", \"deploy_type\" = EXCLUDED.\"deploy_type\", \"deploy_sku\" = EXCLUDED.\"deploy_sku\", \"order_detail_id\" = EXCLUDED.\"order_detail_id\", \"task_id\" = EXCLUDED.\"task_id\", \"cluster_node\" = EXCLUDED.\"cluster_node\", \"queue_name\" = EXCLUDED.\"queue_name\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:43.062289Z"},{"time":"2026-11-04T17:18:43.062289Z"}]]},
{"sql":"UPDATE \"knative_services\" AS \"knative_service\" SET \"name\" = 'test', \"status\" = 'True', \"code\" = 23, \"cluster_id\" = 'cluster1', \"endpoint\" = '', \"actual_replica\" = 0, \"desired_replica\" = 0, \"instances\" = 'null', \"user_uuid\" = '', \"deploy_id\" = 0, \"deploy_type\" = 0, \"deploy_sku\" = '', \"order_detail_id\" = 0, \"task_id\" = 0, \"cluster_node\" = '', \"queue_name\" = '', \"updated_at\" = '{{timestamp}}' WHERE (\"knative_service\".\"id\" = 1)","affected":1},
{"rows":[[1,"test","True",23,"cluster1","",0,0,{"text":"null"},"",0,0,"",0,0,"","",{"time":"2026-11-04T17:18:43.062289Z"},{"time":"2026-11-04T17:18:43.064135Z"}]],"sql_ref":"selectKnativeServices_971794d","columns_ref":"knativeServicesFields_1463794"}
]`,
		},
		"TestKnativeServiceStore_Delete": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:15.627833Z"},{"time":"2026-11-04T17:38:15.627833Z"}]],"sql_ref":"insertKnativeServices_a6c07fe"},
{"tx":"begin"},
{"sql":"DELETE FROM \"knative_services\" AS \"knative_service\" WHERE (name = 'test' and cluster_id = 'cluster1')","affected":1},
{"sql":"DELETE FROM \"deploy_logs\" AS \"deploy_log\" WHERE (cluster_id = 'cluster1' and svc_name = 'test')","affected":0},
{"tx":"commit"},
{"sql_ref":"selectKnativeServices_971794d","columns_ref":"knativeServicesFields_1463794"}
]`,
		},
	},
})
