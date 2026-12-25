package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestUserResourcesStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserResources)
	ctx := context.TODO()

	store := database.NewUserResourcesStoreWithDB(db)

	err := store.AddUserResources(ctx, &database.UserResources{
		UserUID:       "u1",
		OrderId:       "o1",
		OrderDetailId: 123,
		EndTime:       time.Now(),
	})
	require.Nil(t, err)

	ur := &database.UserResources{}
	err = db.Core.NewSelect().Model(ur).Where("user_uid=?", "u1").Scan(ctx, ur)
	require.Nil(t, err)
	require.Equal(t, "o1", ur.OrderId)

	urs, total, totalPrice, err := store.GetUserResourcesByUserUID(ctx, 10, 1, "u1", "", "")
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "o1", urs[0].OrderId)
	require.Equal(t, 0.0, totalPrice)

	ur, err = store.FindUserResourcesByOrderDetailId(ctx, "u1", 123)
	require.Nil(t, err)
	require.Equal(t, "o1", ur.OrderId)

	ur.PayMode = "foo"
	err = store.UpdateDeployId(ctx, ur)
	require.Nil(t, err)
	ur, err = store.FindUserResourcesByOrderDetailId(ctx, "u1", 123)
	require.Nil(t, err)
	require.Equal(t, "foo", ur.PayMode)

	err = store.DeleteUserResourcesByOrderDetailId(ctx, "u1", 123)
	require.Nil(t, err)
	_, err = store.FindUserResourcesByOrderDetailId(ctx, "u1", 123)
	require.NotNil(t, err)

	sp1 := &database.SpaceResource{
		ClusterID: "c1",
		Name:      "s1",
	}
	err = db.Core.NewInsert().Model(sp1).Scan(ctx, sp1)
	require.Nil(t, err)
	sp2 := &database.SpaceResource{
		ClusterID: "c2",
		Name:      "s2",
	}
	err = db.Core.NewInsert().Model(sp2).Scan(ctx, sp2)
	require.Nil(t, err)

	err = store.AddUserResources(ctx, &database.UserResources{
		UserUID:       "u1",
		OrderId:       "o1",
		OrderDetailId: 123,
		ResourceId:    sp1.ID,
		EndTime:       time.Now().Add(5 * time.Hour),
	})
	require.Nil(t, err)
	err = store.AddUserResources(ctx, &database.UserResources{
		UserUID:       "u1",
		OrderId:       "o2",
		OrderDetailId: 124,
		ResourceId:    sp2.ID,
		EndTime:       time.Now().Add(5 * time.Hour),
	})
	require.Nil(t, err)

	urs, err = store.GetReservedUserResources(ctx, "u1", "c1")
	require.Nil(t, err)
	require.Equal(t, 1, len(urs))
	require.Equal(t, "o1", urs[0].OrderId)

}

// sqlFixturesUserResources shares exact SQL and columns and decodes only the selected test.
var sqlFixturesUserResources = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectUserResources_d54d4d7": `SELECT "user_resources"."id", "user_resources"."user_uid", "user_resources"."order_id", "user_resources"."order_detail_id", "user_resources"."resource_id", "user_resources"."deploy_id", "user_resources"."xpu_num", "user_resources"."pay_mode", "user_resources"."price", "user_resources"."created_at", "user_resources"."start_time", "user_resources"."end_time" FROM "user_resources" WHERE (user_resources.order_detail_id = 123) AND (user_resources.user_uid = 'u1')`,
	},
	Columns: map[string][]string{
		"userResourcesFields_5115ba0": {"id", "user_uid", "order_id", "order_detail_id", "resource_id", "deploy_id", "xpu_num", "pay_mode", "price", "created_at", "start_time", "end_time"},
	},
	Tests: map[string]map[string]string{
		"TestUserResourcesStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"user_resources\" (\"id\", \"user_uid\", \"order_id\", \"order_detail_id\", \"resource_id\", \"deploy_id\", \"xpu_num\", \"pay_mode\", \"price\", \"created_at\", \"start_time\", \"end_time\") VALUES (DEFAULT, 'u1', 'o1', 123, 0, 0, 0, '', 0, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"created_at\", \"start_time\"","columns":["id","created_at","start_time"],"rows":[[1,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]]},
{"sql":"SELECT \"user_resources\".\"id\", \"user_resources\".\"user_uid\", \"user_resources\".\"order_id\", \"user_resources\".\"order_detail_id\", \"user_resources\".\"resource_id\", \"user_resources\".\"deploy_id\", \"user_resources\".\"xpu_num\", \"user_resources\".\"pay_mode\", \"user_resources\".\"price\", \"user_resources\".\"created_at\", \"user_resources\".\"start_time\", \"user_resources\".\"end_time\" FROM \"user_resources\" WHERE (user_uid='u1')","rows":[[1,"u1","o1",123,0,0,0,"",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100347Z"}]],"columns_ref":"userResourcesFields_5115ba0"},
{"sql":"SELECT COALESCE(SUM(price), 0) FROM \"user_resources\" WHERE (user_resources.user_uid = 'u1')","columns":["coalesce"],"rows":[[{"float":0}]]},
{"sql":"SELECT \"user_resources\".\"id\", \"user_resources\".\"user_uid\", \"user_resources\".\"order_id\", \"user_resources\".\"order_detail_id\", \"user_resources\".\"resource_id\", \"user_resources\".\"deploy_id\", \"user_resources\".\"xpu_num\", \"user_resources\".\"pay_mode\", \"user_resources\".\"price\", \"user_resources\".\"created_at\", \"user_resources\".\"start_time\", \"user_resources\".\"end_time\", \"space_resource\".\"id\" AS \"space_resource__id\", \"space_resource\".\"name\" AS \"space_resource__name\", \"space_resource\".\"resources\" AS \"space_resource__resources\", \"space_resource\".\"cluster_id\" AS \"space_resource__cluster_id\", \"space_resource\".\"scenarios\" AS \"space_resource__scenarios\", \"space_resource\".\"created_at\" AS \"space_resource__created_at\", \"space_resource\".\"updated_at\" AS \"space_resource__updated_at\", \"deploy\".\"id\" AS \"deploy__id\", \"deploy\".\"space_id\" AS \"deploy__space_id\", \"deploy\".\"status\" AS \"deploy__status\", \"deploy\".\"git_path\" AS \"deploy__git_path\", \"deploy\".\"git_branch\" AS \"deploy__git_branch\", \"deploy\".\"env\" AS \"deploy__env\", \"deploy\".\"secret\" AS \"deploy__secret\", \"deploy\".\"template\" AS \"deploy__template\", \"deploy\".\"hardware\" AS \"deploy__hardware\", \"deploy\".\"image_id\" AS \"deploy__image_id\", \"deploy\".\"deploy_name\" AS \"deploy__deploy_name\", \"deploy\".\"user_id\" AS \"deploy__user_id\", \"deploy\".\"model_id\" AS \"deploy__model_id\", \"deploy\".\"repo_id\" AS \"deploy__repo_id\", \"deploy\".\"runtime_framework\" AS \"deploy__runtime_framework\", \"deploy\".\"container_port\" AS \"deploy__container_port\", \"deploy\".\"annotation\" AS \"deploy__annotation\", \"deploy\".\"min_replica\" AS \"deploy__min_replica\", \"deploy\".\"max_replica\" AS \"deploy__max_replica\", \"deploy\".\"svc_name\" AS \"deploy__svc_name\", \"deploy\".\"endpoint\" AS \"deploy__endpoint\", \"deploy\".\"cluster_id\" AS \"deploy__cluster_id\", \"deploy\".\"secure_level\" AS \"deploy__secure_level\", \"deploy\".\"type\" AS \"deploy__type\", \"deploy\".\"task\" AS \"deploy__task\", \"deploy\".\"user_uuid\" AS \"deploy__user_uuid\", \"deploy\".\"sku\" AS \"deploy__sku\", \"deploy\".\"order_detail_id\" AS \"deploy__order_detail_id\", \"deploy\".\"engine_args\" AS \"deploy__engine_args\", \"deploy\".\"variables\" AS \"deploy__variables\", \"deploy\".\"message\" AS \"deploy__message\", \"deploy\".\"reason\" AS \"deploy__reason\", \"deploy\".\"cluster_node\" AS \"deploy__cluster_node\", \"deploy\".\"queue_name\" AS \"deploy__queue_name\", \"deploy\".\"owner_namespace\" AS \"deploy__owner_namespace\", \"deploy\".\"instances\" AS \"deploy__instances\", \"deploy\".\"node_affinity\" AS \"deploy__node_affinity\", \"deploy\".\"tolerations\" AS \"deploy__tolerations\", \"deploy\".\"pd\" AS \"deploy__pd\", \"deploy\".\"volume_mounts\" AS \"deploy__volume_mounts\", \"deploy\".\"readiness_probe\" AS \"deploy__readiness_probe\", \"deploy\".\"timeout\" AS \"deploy__timeout\", \"deploy\".\"status_update_at\" AS \"deploy__status_update_at\", \"deploy\".\"created_at\" AS \"deploy__created_at\", \"deploy\".\"updated_at\" AS \"deploy__updated_at\" FROM \"user_resources\" LEFT JOIN \"space_resources\" AS \"space_resource\" ON (\"space_resource\".\"id\" = \"user_resources\".\"resource_id\") LEFT JOIN \"deploys\" AS \"deploy\" ON (\"deploy\".\"id\" = \"user_resources\".\"deploy_id\") WHERE (user_resources.user_uid = 'u1') ORDER BY \"user_resources\".\"created_at\" DESC LIMIT 10","columns":["id","user_uid","order_id","order_detail_id","resource_id","deploy_id","xpu_num","pay_mode","price","created_at","start_time","end_time","space_resource__id","space_resource__name","space_resource__resources","space_resource__cluster_id","space_resource__scenarios","space_resource__created_at","space_resource__updated_at","deploy__id","deploy__space_id","deploy__status","deploy__git_path","deploy__git_branch","deploy__env","deploy__secret","deploy__template","deploy__hardware","deploy__image_id","deploy__deploy_name","deploy__user_id","deploy__model_id","deploy__repo_id","deploy__runtime_framework","deploy__container_port","deploy__annotation","deploy__min_replica","deploy__max_replica","deploy__svc_name","deploy__endpoint","deploy__cluster_id","deploy__secure_level","deploy__type","deploy__task","deploy__user_uuid","deploy__sku","deploy__order_detail_id","deploy__engine_args","deploy__variables","deploy__message","deploy__reason","deploy__cluster_node","deploy__queue_name","deploy__owner_namespace","deploy__instances","deploy__node_affinity","deploy__tolerations","deploy__pd","deploy__volume_mounts","deploy__readiness_probe","deploy__timeout","deploy__status_update_at","deploy__created_at","deploy__updated_at"],"rows":[[1,"u1","o1",123,0,0,0,"",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100347Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT count(*) FROM \"user_resources\" LEFT JOIN \"space_resources\" AS \"space_resource\" ON (\"space_resource\".\"id\" = \"user_resources\".\"resource_id\") LEFT JOIN \"deploys\" AS \"deploy\" ON (\"deploy\".\"id\" = \"user_resources\".\"deploy_id\") WHERE (user_resources.user_uid = 'u1')","columns":["count"],"rows":[[1]]},
{"rows":[[1,"u1","o1",123,0,0,0,"",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100347Z"}]],"sql_ref":"selectUserResources_d54d4d7","columns_ref":"userResourcesFields_5115ba0"},
{"sql":"UPDATE \"user_resources\" AS \"user_resources\" SET \"user_uid\" = 'u1', \"order_id\" = 'o1', \"order_detail_id\" = 123, \"resource_id\" = 0, \"deploy_id\" = 0, \"xpu_num\" = 0, \"pay_mode\" = 'foo', \"price\" = 0 WHERE (\"user_resources\".\"id\" = 1)","affected":1},
{"rows":[[1,"u1","o1",123,0,0,0,"foo",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100347Z"}]],"sql_ref":"selectUserResources_d54d4d7","columns_ref":"userResourcesFields_5115ba0"},
{"sql":"DELETE FROM \"user_resources\" AS \"user_resources\" WHERE (order_detail_id = 123) AND (user_uid = 'u1')","affected":1},
{"sql_ref":"selectUserResources_d54d4d7","columns_ref":"userResourcesFields_5115ba0"},
{"sql":"INSERT INTO \"space_resources\" (\"id\", \"name\", \"resources\", \"cluster_id\", \"scenarios\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 's1', '', 'c1', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"scenarios\", \"created_at\", \"updated_at\"","columns":["id","scenarios","created_at","updated_at"],"rows":[[1,0,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]]},
{"sql":"INSERT INTO \"space_resources\" (\"id\", \"name\", \"resources\", \"cluster_id\", \"scenarios\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 's2', '', 'c2', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"scenarios\", \"created_at\", \"updated_at\"","columns":["id","scenarios","created_at","updated_at"],"rows":[[2,0,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]]},
{"sql":"INSERT INTO \"user_resources\" (\"id\", \"user_uid\", \"order_id\", \"order_detail_id\", \"resource_id\", \"deploy_id\", \"xpu_num\", \"pay_mode\", \"price\", \"created_at\", \"start_time\", \"end_time\") VALUES (DEFAULT, 'u1', 'o1', 123, 1, 0, 0, '', 0, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"created_at\", \"start_time\"","columns":["id","created_at","start_time"],"rows":[[2,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]]},
{"sql":"INSERT INTO \"user_resources\" (\"id\", \"user_uid\", \"order_id\", \"order_detail_id\", \"resource_id\", \"deploy_id\", \"xpu_num\", \"pay_mode\", \"price\", \"created_at\", \"start_time\", \"end_time\") VALUES (DEFAULT, 'u1', 'o2', 124, 2, 0, 0, '', 0, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"created_at\", \"start_time\"","columns":["id","created_at","start_time"],"rows":[[3,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]]},
{"sql":"SELECT \"user_resources\".\"id\", \"user_resources\".\"user_uid\", \"user_resources\".\"order_id\", \"user_resources\".\"order_detail_id\", \"user_resources\".\"resource_id\", \"user_resources\".\"deploy_id\", \"user_resources\".\"xpu_num\", \"user_resources\".\"pay_mode\", \"user_resources\".\"price\", \"user_resources\".\"created_at\", \"user_resources\".\"start_time\", \"user_resources\".\"end_time\", \"space_resource\".\"id\" AS \"space_resource__id\", \"space_resource\".\"name\" AS \"space_resource__name\", \"space_resource\".\"resources\" AS \"space_resource__resources\", \"space_resource\".\"cluster_id\" AS \"space_resource__cluster_id\", \"space_resource\".\"scenarios\" AS \"space_resource__scenarios\", \"space_resource\".\"created_at\" AS \"space_resource__created_at\", \"space_resource\".\"updated_at\" AS \"space_resource__updated_at\" FROM \"user_resources\" LEFT JOIN \"space_resources\" AS \"space_resource\" ON (\"space_resource\".\"id\" = \"user_resources\".\"resource_id\") WHERE (user_resources.deploy_id = 0) AND (user_resources.end_time > '{{timestamp}}') AND (user_resources.user_uid = 'u1')","columns":["id","user_uid","order_id","order_detail_id","resource_id","deploy_id","xpu_num","pay_mode","price","created_at","start_time","end_time","space_resource__id","space_resource__name","space_resource__resources","space_resource__cluster_id","space_resource__scenarios","space_resource__created_at","space_resource__updated_at"],"rows":[
  [2,"u1","o1",123,1,0,0,"",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T22:18:48.106629Z"},1,"s1","","c1",0,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}],
  [3,"u1","o2",124,2,0,0,"",{"float":0},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T22:18:48.106802Z"},2,"s2","","c2",0,{"time":"2026-11-04T17:18:48.100217Z"},{"time":"2026-11-04T17:18:48.100217Z"}]
]}
]`,
		},
	},
})
