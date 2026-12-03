package executors

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// newPhase4SQLFixtureDB initializes the Bun fixture and registers relation models.
func newPhase4SQLFixtureDB(t *testing.T, fixtures *testutil.SQLFixtures) *database.DB {
	t.Helper()
	db := fixtures.NewBunDB(t)
	db.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	return &database.DB{Operator: database.Operator{Core: db}, BunDB: db}
}

// TestImageBuilderExecutor_ProcessEvent isolates each workflow event and verifies its deploy-task transition.
func TestImageBuilderExecutor_ProcessEvent(t *testing.T) {
	sqlFixturesWebhookExecutorImagebuilder.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4DB := newPhase4SQLFixtureDB(t, sqlFixturesWebhookExecutorImagebuilder)
		deployId := int64(1)
		taskId := int64(1)
		lastCommitID := "812e1575865e1bc394351b38ff16f00737ef0bb5"

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowPending", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				ID: deployId,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
				Status:   common.TaskStatusBuildPending,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowPending),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.Equal(t, common.TaskStatusBuildPending, task.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowRunning", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				Status: common.BuildInQueue,
				ID:     deployId,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
				Status:   common.TaskStatusBuildInQueue,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowRunning),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.Equal(t, common.TaskStatusBuildInProgress, task.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowSucceeded", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				ID:     deployId,
				Status: common.Building,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowSucceeded),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.Equal(t, common.TaskStatusBuildSucceed, task.Status)
			require.Equal(t, common.BuildSuccess, task.Deploy.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowFailed", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				ID:     deployId,
				Status: common.Building,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowFailed),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.Equal(t, common.TaskStatusBuildFailed, task.Status)
			require.Equal(t, common.BuildFailed, task.Deploy.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowSucceeded not building", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				ID: deployId,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowSucceeded),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.NotEqual(t, common.TaskStatusBuildSucceed, task.Status)
			require.NotEqual(t, common.BuildSuccess, task.Deploy.Status)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "WorkflowFailed not building", Run: func() {
			db := phase4DB

			mockDb := database.NewDeployTaskStoreWithDB(db)
			executor := imagebuilderExecutorImpl{
				store: mockDb,
			}
			err := mockDb.CreateDeploy(context.Background(), &database.Deploy{
				ID: deployId,
			})
			require.Nil(t, err)
			err = mockDb.CreateDeployTask(context.Background(), &database.DeployTask{
				ID:       taskId,
				DeployID: deployId,
			})
			require.Nil(t, err)
			data := types.ImageBuilderEvent{
				DeployId:   strconv.FormatInt(deployId, 10),
				TaskId:     taskId,
				Status:     string(v1alpha1.WorkflowFailed),
				Message:    "",
				ImagetPath: lastCommitID,
			}
			jsonData, err := json.Marshal(data)
			require.Nil(t, err)

			event := &types.WebHookRecvEvent{
				WebHookHeader: types.WebHookHeader{
					EventType: types.RunnerBuilderChange,
					EventTime: time.Now().Unix(),
					DataType:  types.WebHookDataTypeObject,
				},
				Data: jsonData,
			}
			err = executor.ProcessEvent(context.Background(), event)
			require.Nil(t, err)

			task, err := mockDb.GetDeployTask(context.Background(), taskId)
			require.Nil(t, err)
			require.NotEqual(t, common.TaskStatusBuildFailed, task.Status)
			require.NotEqual(t, common.BuildFailed, task.Deploy.Status)
		}})
		return fixtureCases
	})
}

// sqlFixturesWebhookExecutorImagebuilder shares exact SQL and columns and decodes only the selected test.
var sqlFixturesWebhookExecutorImagebuilder = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertDeploys_b36287b":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (1, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeployTasks_f09fd1d": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (1, 0, 0, DEFAULT, 1, DEFAULT, DEFAULT) RETURNING "message", "created_at", "updated_at"`,
		"selectDeployTasks_f26708b": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id = 1) LIMIT 1`,
		"selectDeployTasks_84668d3": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_id = 1 and task_type = 0) ORDER BY "id" DESC LIMIT 1`,
		"insertDeploys_9841d5b":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (1, 0, 10, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeployTasks_c787ba5": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (1, 0, 5, DEFAULT, 1, DEFAULT, DEFAULT) RETURNING "message", "created_at", "updated_at"`,
		"updateDeploys_046a2e2":     `UPDATE "deploys" AS "deploy" SET "status" = 11, "image_id" = NULL, "updated_at" = '{{timestamp}}', "status_update_at" = '{{timestamp}}' WHERE (status != 27) AND (status NOT IN (26, 27, 12, 21)) AND ("deploy"."id" = 1)`,
		"withDeployTasks_fad23a4":   `WITH "_data" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") AS (VALUES (1::BIGINT, 0::BIGINT, 1::BIGINT, 'build in progress'::VARCHAR, 1::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ)) UPDATE "deploy_tasks" AS "deploy_task" SET "status" = _data."status", "message" = _data."message", "updated_at" = _data."updated_at" FROM _data WHERE (deploy_task.status != -1) AND ("deploy_task"."id" = _data."id")`,
		"insertDeploys_bc4384d":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (1, 0, 11, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"updateDeploys_c00e9db":     `UPDATE "deploys" AS "deploy" SET "status" = 13, "image_id" = '812e1575865e1bc394351b38ff16f00737ef0bb5', "updated_at" = '{{timestamp}}', "status_update_at" = '{{timestamp}}' WHERE (status != 27) AND (status NOT IN (26, 27, 12, 21)) AND ("deploy"."id" = 1)`,
		"withDeployTasks_a67902a":   `WITH "_data" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") AS (VALUES (1::BIGINT, 0::BIGINT, 3::BIGINT, 'build success, image path: 812e1575865e1bc394351b38ff16f00737ef0bb5'::VARCHAR, 1::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ)) UPDATE "deploy_tasks" AS "deploy_task" SET "status" = _data."status", "message" = _data."message", "updated_at" = _data."updated_at" FROM _data WHERE (deploy_task.status != -1) AND ("deploy_task"."id" = _data."id")`,
		"updateDeploys_6e172d3":     `UPDATE "deploys" AS "deploy" SET "status" = 12, "image_id" = NULL, "updated_at" = '{{timestamp}}', "status_update_at" = '{{timestamp}}' WHERE (status != 27) AND (status NOT IN (26, 27, 12, 21)) AND ("deploy"."id" = 1)`,
		"withDeployTasks_fb86a9c":   `WITH "_data" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") AS (VALUES (1::BIGINT, 0::BIGINT, 2::BIGINT, NULL::VARCHAR, 1::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ)) UPDATE "deploy_tasks" AS "deploy_task" SET "status" = _data."status", "message" = _data."message", "updated_at" = _data."updated_at" FROM _data WHERE (deploy_task.status != -1) AND ("deploy_task"."id" = _data."id")`,
		"selectUsers_4b8d5e2":       `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (id = 0) FOR SHARE`,
		"selectNamespaces_23005c1":  `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (namespace_type = 'user') AND (user_id = 0) AND "namespace"."deleted_at" IS NOT NULL)`,
		"selectDeploys_bfef0f9":     `SELECT "deploy"."user_id", "deploy"."owner_namespace", "deploy"."status" FROM "deploys" AS "deploy" WHERE (id = 1) FOR UPDATE`,
	},
	Columns: map[string][]string{
		"deploysFields_be30bb9":     {"env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"deployTasksFields_8d2e2bf": {"id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at", "deploy__id", "deploy__space_id", "deploy__status", "deploy__git_path", "deploy__git_branch", "deploy__env", "deploy__secret", "deploy__template", "deploy__hardware", "deploy__image_id", "deploy__deploy_name", "deploy__user_id", "deploy__model_id", "deploy__repo_id", "deploy__runtime_framework", "deploy__container_port", "deploy__annotation", "deploy__min_replica", "deploy__max_replica", "deploy__svc_name", "deploy__endpoint", "deploy__cluster_id", "deploy__secure_level", "deploy__type", "deploy__task", "deploy__user_uuid", "deploy__sku", "deploy__order_detail_id", "deploy__engine_args", "deploy__variables", "deploy__message", "deploy__reason", "deploy__cluster_node", "deploy__queue_name", "deploy__owner_namespace", "deploy__instances", "deploy__node_affinity", "deploy__tolerations", "deploy__pd", "deploy__volume_mounts", "deploy__readiness_probe", "deploy__timeout", "deploy__status_update_at", "deploy__created_at", "deploy__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestImageBuilderExecutor_ProcessEvent/WorkflowPending": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"},{"time":"2026-11-04T17:38:08.884939Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"},{"time":"2026-11-04T17:38:35.300208Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"},{"time":"2026-11-04T17:39:12.451174Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestImageBuilderExecutor_ProcessEvent/WorkflowRunning": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"}]],"sql_ref":"insertDeploys_9841d5b","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"}]],"sql_ref":"insertDeployTasks_c787ba5"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.917871Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_046a2e2"},
{"affected":1,"sql_ref":"withDeployTasks_fad23a4"},
{"tx":"commit"},
{"rows":[[1,0,1,"build in progress",1,{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.921868Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.921529Z"},{"time":"2026-11-04T17:38:08.917871Z"},{"time":"2026-11-04T17:38:08.92153Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"}]],"sql_ref":"insertDeploys_9841d5b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",10]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"}]],"sql_ref":"insertDeployTasks_c787ba5"},
{"tx":"commit"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.364503Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_046a2e2"},
{"affected":1,"sql_ref":"withDeployTasks_fad23a4"},
{"tx":"commit"},
{"rows":[[1,0,1,"build in progress",1,{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.372283Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.371973Z"},{"time":"2026-11-04T17:38:35.364503Z"},{"time":"2026-11-04T17:38:35.371974Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"}]],"sql_ref":"insertDeploys_9841d5b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",10]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"}]],"sql_ref":"insertDeployTasks_c787ba5"},
{"tx":"commit"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,5,null,1,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"},1,0,10,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.504104Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_046a2e2"},
{"affected":1,"sql_ref":"withDeployTasks_fad23a4"},
{"tx":"commit"},
{"rows":[[1,0,1,"build in progress",1,{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.51275Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.512168Z"},{"time":"2026-11-04T17:39:12.504104Z"},{"time":"2026-11-04T17:39:12.512171Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestImageBuilderExecutor_ProcessEvent/WorkflowSucceeded": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.957541Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_c00e9db"},
{"affected":1,"sql_ref":"withDeployTasks_a67902a"},
{"tx":"commit"},
{"rows":[[1,0,3,"build success, image path: 812e1575865e1bc394351b38ff16f00737ef0bb5",1,{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.961378Z"},1,0,13,"","",null,null,"","","812e1575865e1bc394351b38ff16f00737ef0bb5","",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.961025Z"},{"time":"2026-11-04T17:38:08.957541Z"},{"time":"2026-11-04T17:38:08.961025Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",11]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.40864Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_c00e9db"},
{"affected":1,"sql_ref":"withDeployTasks_a67902a"},
{"tx":"commit"},
{"rows":[[1,0,3,"build success, image path: 812e1575865e1bc394351b38ff16f00737ef0bb5",1,{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.414879Z"},1,0,13,"","",null,null,"","","812e1575865e1bc394351b38ff16f00737ef0bb5","",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.414495Z"},{"time":"2026-11-04T17:38:35.40864Z"},{"time":"2026-11-04T17:38:35.414496Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",11]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.564511Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_c00e9db"},
{"affected":1,"sql_ref":"withDeployTasks_a67902a"},
{"tx":"commit"},
{"rows":[[1,0,3,"build success, image path: 812e1575865e1bc394351b38ff16f00737ef0bb5",1,{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.578848Z"},1,0,13,"","",null,null,"","","812e1575865e1bc394351b38ff16f00737ef0bb5","",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.578401Z"},{"time":"2026-11-04T17:39:12.564511Z"},{"time":"2026-11-04T17:39:12.578402Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestImageBuilderExecutor_ProcessEvent/WorkflowFailed": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.990837Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_6e172d3"},
{"affected":1,"sql_ref":"withDeployTasks_fb86a9c"},
{"tx":"commit"},
{"rows":[[1,0,2,null,1,{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.994869Z"},1,0,12,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:08.994422Z"},{"time":"2026-11-04T17:38:08.990837Z"},{"time":"2026-11-04T17:38:08.994423Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",11]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.453231Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_6e172d3"},
{"affected":1,"sql_ref":"withDeployTasks_fb86a9c"},
{"tx":"commit"},
{"rows":[[1,0,2,null,1,{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.458945Z"},1,0,12,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.45864Z"},{"time":"2026-11-04T17:38:35.453231Z"},{"time":"2026-11-04T17:38:35.458641Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"}]],"sql_ref":"insertDeploys_bc4384d","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",11]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"},1,0,11,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.619174Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_6e172d3"},
{"affected":1,"sql_ref":"withDeployTasks_fb86a9c"},
{"tx":"commit"},
{"rows":[[1,0,2,null,1,{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.627259Z"},1,0,12,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.626853Z"},{"time":"2026-11-04T17:39:12.619174Z"},{"time":"2026-11-04T17:39:12.626855Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestImageBuilderExecutor_ProcessEvent/WorkflowSucceeded_not_building": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"},{"time":"2026-11-04T17:38:09.023857Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"},{"time":"2026-11-04T17:38:35.49074Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"},{"time":"2026-11-04T17:39:12.670054Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestImageBuilderExecutor_ProcessEvent/WorkflowFailed_not_building": {
			"default": `[
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"},{"time":"2026-11-04T17:38:09.054476Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"},{"time":"2026-11-04T17:38:35.531989Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"}]],"sql_ref":"insertDeploys_b36287b","columns_ref":"deploysFields_be30bb9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_bfef0f9"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["message","created_at","updated_at"],"rows":[[null,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"}]],"sql_ref":"insertDeployTasks_f09fd1d"},
{"tx":"commit"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"}]],"sql_ref":"selectDeployTasks_84668d3","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[1,0,0,null,1,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},1,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"},{"time":"2026-11-04T17:39:12.711149Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
	},
})

// TestImageBuilderFixtureSubtestsRerunIndependently checks every scenario twice with all of its siblings excluded.
func TestImageBuilderFixtureSubtestsRerunIndependently(t *testing.T) {
	testutil.CheckSQLFixtureSubtestReruns(t, []string{
		"TestImageBuilderExecutor_ProcessEvent/WorkflowPending",
		"TestImageBuilderExecutor_ProcessEvent/WorkflowRunning",
		"TestImageBuilderExecutor_ProcessEvent/WorkflowSucceeded",
		"TestImageBuilderExecutor_ProcessEvent/WorkflowFailed",
		"TestImageBuilderExecutor_ProcessEvent/WorkflowSucceeded_not_building",
		"TestImageBuilderExecutor_ProcessEvent/WorkflowFailed_not_building",
	})
}
