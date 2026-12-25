package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestXnetMigrationTaskStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)

	ctx := context.TODO()

	store := database.NewXnetMigrationTaskStoreWithDB(db)

	// Test CreateXnetMigrationTask
	_, err := store.CreateXnetMigrationTask(ctx, 123, "Initial task")
	require.Nil(t, err)

	// Test ListXnetMigrationTasksByRepoID
	tasks, err := store.ListXnetMigrationTasksByRepoID(ctx, 123)
	require.Nil(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, int64(123), tasks[0].RepositoryID)
	require.Equal(t, "Initial task", tasks[0].LastMessage)
	require.Equal(t, types.XnetMigrationTaskStatusPending, tasks[0].Status)

	taskID := tasks[0].ID

	// Test GetXnetMigrationTaskByID
	task, err := store.GetXnetMigrationTaskByID(ctx, taskID)
	require.Nil(t, err)
	require.Equal(t, taskID, task.ID)
	require.Equal(t, int64(123), task.RepositoryID)

	// Test UpdateXnetMigrationTask
	err = store.UpdateXnetMigrationTask(ctx, taskID, "Updated message", types.XnetMigrationTaskStatusRunning)
	require.Nil(t, err)

	// Verify update
	task, err = store.GetXnetMigrationTaskByID(ctx, taskID)
	require.Nil(t, err)
	require.Equal(t, "Updated message", task.LastMessage)
	require.Equal(t, types.XnetMigrationTaskStatusRunning, task.Status)

	// Create more tasks with different statuses
	_, err = store.CreateXnetMigrationTask(ctx, 456, "Task 2")
	require.Nil(t, err)
	tasks, err = store.ListXnetMigrationTasksByRepoID(ctx, 456)
	require.Nil(t, err)
	require.Len(t, tasks, 1)
	err = store.UpdateXnetMigrationTask(ctx, tasks[0].ID, "Task 2 completed", types.XnetMigrationTaskStatusCompleted)
	require.Nil(t, err)

	// Test ListXnetMigrationTasksByStatus
	runningTasks, err := store.ListXnetMigrationTasksByStatus(ctx, types.XnetMigrationTaskStatusRunning)
	require.Nil(t, err)
	require.Len(t, runningTasks, 1)
	require.Equal(t, "Updated message", runningTasks[0].LastMessage)

	completedTasks, err := store.ListXnetMigrationTasksByStatus(ctx, types.XnetMigrationTaskStatusCompleted)
	require.Nil(t, err)
	require.Len(t, completedTasks, 1)
	require.Equal(t, "Task 2 completed", completedTasks[0].LastMessage)

	pendingTasks, err := store.ListXnetMigrationTasksByStatus(ctx, types.XnetMigrationTaskStatusPending)
	require.Nil(t, err)
	require.Len(t, pendingTasks, 0)

	// Test with non-existent repo ID
	noTasks, err := store.ListXnetMigrationTasksByRepoID(ctx, 999)
	require.Nil(t, err)
	require.Len(t, noTasks, 0)

	// Test with non-existent task ID
	_, err = store.GetXnetMigrationTaskByID(ctx, 999)
	require.NotNil(t, err)
}

// TestXnetMigrationTaskStore_EnsureActive checks business outcomes and ordered SQL calls with mocks.
func TestXnetMigrationTaskStore_EnsureActive(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}

	db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)
	ctx := context.Background()
	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, &sqlFixtureTupleJobs{DB: db.BunDB}).CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: fmt.Sprintf("xnet-owner/xnet-ensure-%s", t.Name()),
	}, fixtureOptions))
	require.NoError(t, err)
	store := database.NewXnetMigrationTaskStoreWithDB(db)

	first, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusPending, first.Status)
	require.NoError(t, store.UpdateXnetMigrationTask(ctx, first.ID, "exhausted", types.XnetMigrationTaskStatusFailed))

	replacement, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	again, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, replacement.ID, again.ID)
	replacementID := replacement.ID

	require.NotEqual(t, first.ID, replacementID)

	loadedFirst, err := store.GetXnetMigrationTaskByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusFailed, loadedFirst.Status)
	loadedReplacement, err := store.GetXnetMigrationTaskByID(ctx, replacementID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusPending, loadedReplacement.Status)
	loadedRepo, err := database.NewRepoStoreWithDB(db).FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, replacementID, loadedRepo.CurrentXnetMigrationTaskID)
}

// TestXnetMigrationTaskStore_EnsureActiveReusesInitialTask checks business outcomes and ordered SQL calls with mocks.
func TestXnetMigrationTaskStore_EnsureActiveReusesInitialTask(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}

	db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)
	ctx := context.Background()
	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, &sqlFixtureTupleJobs{DB: db.BunDB}).CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: fmt.Sprintf("xnet-owner/xnet-ensure-initial-%s", t.Name()),
	}, fixtureOptions))
	require.NoError(t, err)
	store := database.NewXnetMigrationTaskStoreWithDB(db)

	replacement, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	again, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, replacement.ID, again.ID)
	taskID := replacement.ID

	tasks, err := store.ListXnetMigrationTasksByRepoID(ctx, repo.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, taskID, tasks[0].ID)
	loadedRepo, err := database.NewRepoStoreWithDB(db).FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, taskID, loadedRepo.CurrentXnetMigrationTaskID)
}

// TestXnetMigrationTaskStore_UpdateIfNonTerminal owns setup and SQL expectations for each selected scenario.
func TestXnetMigrationTaskStore_UpdateIfNonTerminal(t *testing.T) {
	t.Parallel()
	sqlFixturesXnetMigrationTask.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)

		ctx := context.Background()
		store := database.NewXnetMigrationTaskStoreWithDB(db)

		for _, test := range []struct {
			name            string
			initialStatus   types.XnetMigrationTaskStatus
			requestedStatus types.XnetMigrationTaskStatus
			expectedStatus  types.XnetMigrationTaskStatus
			expectedMsg     string
		}{
			{name: "pending transitions to running", initialStatus: types.XnetMigrationTaskStatusPending, requestedStatus: types.XnetMigrationTaskStatusRunning, expectedStatus: types.XnetMigrationTaskStatusRunning, expectedMsg: "late update"},
			{name: "completed is not overwritten by failed", initialStatus: types.XnetMigrationTaskStatusCompleted, requestedStatus: types.XnetMigrationTaskStatusFailed, expectedStatus: types.XnetMigrationTaskStatusCompleted, expectedMsg: "terminal"},
			{name: "failed is not overwritten by completed", initialStatus: types.XnetMigrationTaskStatusFailed, requestedStatus: types.XnetMigrationTaskStatusCompleted, expectedStatus: types.XnetMigrationTaskStatusFailed, expectedMsg: "terminal"},
		} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: test.name, Run: func() {
				task, err := store.CreateXnetMigrationTask(ctx, 123, "terminal")
				require.NoError(t, err)
				if test.initialStatus != types.XnetMigrationTaskStatusPending {
					require.NoError(t, store.UpdateXnetMigrationTask(ctx, task.ID, "terminal", test.initialStatus))
				}

				require.NoError(t, store.UpdateXnetMigrationTaskIfNonTerminal(ctx, task.ID, "late update", test.requestedStatus))

				updated, err := store.GetXnetMigrationTaskByID(ctx, task.ID)
				require.NoError(t, err)
				require.Equal(t, test.expectedStatus, updated.Status)
				require.Equal(t, test.expectedMsg, updated.LastMessage)
			}})
		}
		return fixtureCases
	})
}

func TestXnetMigrationTaskStore_CompleteCurrentConvergesAfterConcurrentFailure(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)

	ctx := context.Background()
	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: fmt.Sprintf("xnet-owner/xnet-complete-current-%s", t.Name()),
	}, fixtureOptions))
	require.NoError(t, err)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	task, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	require.NoError(t, store.UpdateXnetMigrationTask(ctx, task.ID, "running", types.XnetMigrationTaskStatusRunning))

	// Simulate sync observing exhaustion after the result handler already read
	// the task as running, but before it persists the completed state.
	staleTask, err := store.GetXnetMigrationTaskByID(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusRunning, staleTask.Status)
	require.NoError(t, store.UpdateXnetMigrationTaskIfNonTerminal(ctx, task.ID, "exhausted", types.XnetMigrationTaskStatusFailed))

	require.NoError(t, store.CompleteCurrentXnetMigrationTask(ctx, types.XnetMigrationCompletion{RepositoryID: repo.ID, ExpectedTaskID: task.ID, LastMessage: "late success"}))

	completed, err := store.GetXnetMigrationTaskByID(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusCompleted, completed.Status)
	require.Equal(t, "late success", completed.LastMessage)
	updatedRepo, err := database.NewRepoStoreWithDB(db).FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.True(t, updatedRepo.XnetEnabled)
}

func TestXnetMigrationTaskStore_CompleteCurrentCompletesReplacementTask(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesXnetMigrationTask)

	ctx := context.Background()
	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: fmt.Sprintf("xnet-owner/xnet-complete-attached-%s", t.Name()),
	}, fixtureOptions))
	require.NoError(t, err)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	oldTask, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)
	require.NoError(t, store.UpdateXnetMigrationTask(ctx, oldTask.ID, "failed", types.XnetMigrationTaskStatusFailed))
	currentTask, err := store.EnsureActiveXnetMigrationTask(ctx, repo.ID)
	require.NoError(t, err)

	require.NoError(t, store.CompleteCurrentXnetMigrationTask(ctx, types.XnetMigrationCompletion{RepositoryID: repo.ID, ExpectedTaskID: oldTask.ID, LastMessage: "done"}))

	oldTask, err = store.GetXnetMigrationTaskByID(ctx, oldTask.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusFailed, oldTask.Status)
	currentTask, err = store.GetXnetMigrationTaskByID(ctx, currentTask.ID)
	require.NoError(t, err)
	require.Equal(t, types.XnetMigrationTaskStatusCompleted, currentTask.Status)
	require.Equal(t, "done", currentTask.LastMessage)
	updatedRepo, err := database.NewRepoStoreWithDB(db).FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, currentTask.ID, updatedRepo.CurrentXnetMigrationTaskID)
	require.True(t, updatedRepo.XnetEnabled)
}

// sqlFixturesXnetMigrationTask shares exact SQL and columns and decodes only the selected test.
var sqlFixturesXnetMigrationTask = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"lockCompletionRepository":         `SELECT "repository"."id", "repository"."current_xnet_migration_task_id", "repository"."repository_type", "repository"."xnet_migration_intent", "repository"."default_branch" FROM "repositories" AS "repository" WHERE (id = 1) AND "repository"."deleted_at" IS NULL FOR UPDATE`,
		"selectXnetMigrationTasks_89f8f31": `SELECT "xnet_migration_task"."id", "xnet_migration_task"."repository_id", "xnet_migration_task"."last_message", "xnet_migration_task"."status", "xnet_migration_task"."created_at", "xnet_migration_task"."updated_at" FROM "xnet_migration_tasks" AS "xnet_migration_task" WHERE (id = 1)`,
		"selectNamespaces_663dc98":         `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (path = 'xnet-owner') AND "namespace"."deleted_at" IS NULL)`,
		"selectUsers_79c17e4":              `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'xnet-owner') AND "user"."deleted_at" IS NULL`,
		"selectNamespaces_c7cba25":         `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('xnet-owner')) ORDER BY deleted_at IS NULL DESC, (path = 'xnet-owner') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"selectNamespaces_c914ed8":         `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('xnet-owner')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'xnet-owner') DESC, namespace.id ASC LIMIT 1`,
		"selectRepositories_c5858ab":       `SELECT "repository"."id", "repository"."current_xnet_migration_task_id" FROM "repositories" AS "repository" WHERE (id = 1) AND "repository"."deleted_at" IS NULL FOR UPDATE`,
		"insertXnetMigrationTasks_ca8ec0f": `INSERT INTO "xnet_migration_tasks" ("id", "repository_id", "last_message", "status", "created_at", "updated_at") VALUES (DEFAULT, 1, '', 'pending', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"updateRepositories_084949d":       `UPDATE "repositories" AS "repository" SET current_xnet_migration_task_id = 1 WHERE (id = 1) AND "repository"."deleted_at" IS NULL`,
		"updateRepositories_640676f":       `UPDATE "repositories" AS "repository" SET xnet_enabled = TRUE WHERE (id = 1) AND "repository"."deleted_at" IS NULL`,
		"selectXnetMigrationTasks_b730198": `SELECT "xnet_migration_task"."id", "xnet_migration_task"."repository_id", "xnet_migration_task"."last_message", "xnet_migration_task"."status", "xnet_migration_task"."created_at", "xnet_migration_task"."updated_at" FROM "xnet_migration_tasks" AS "xnet_migration_task" WHERE (id = 2)`,
		"selectRepositories_079a41a":       `SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE (id =1) AND "repository"."deleted_at" IS NULL`,
		"insertXnetMigrationTasks_5ea19ad": `INSERT INTO "xnet_migration_tasks" ("id", "repository_id", "last_message", "status", "created_at", "updated_at") VALUES (DEFAULT, 123, 'terminal', 'pending', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectXnetMigrationTasks_4991f7d": `SELECT "xnet_migration_task"."id", "xnet_migration_task"."repository_id", "xnet_migration_task"."last_message", "xnet_migration_task"."status", "xnet_migration_task"."created_at", "xnet_migration_task"."updated_at" FROM "xnet_migration_tasks" AS "xnet_migration_task" WHERE (id = 3)`,
		"selectRepositories_c48d6c8":       `SELECT "repository"."id", "repository"."current_xnet_migration_task_id" FROM "repositories" AS "repository" WHERE (id = 201) AND "repository"."deleted_at" IS NULL FOR UPDATE`,
		"insertXnetMigrationTasks_b1dcc17": `INSERT INTO "xnet_migration_tasks" ("id", "repository_id", "last_message", "status", "created_at", "updated_at") VALUES (DEFAULT, 201, '', 'pending', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectRepositories_06eae74":       `SELECT "repository"."id", "repository"."current_xnet_migration_task_id" FROM "repositories" AS "repository" WHERE (id = 202) AND "repository"."deleted_at" IS NULL FOR UPDATE`,
	},
	Columns: map[string][]string{
		"xnetMigrationTasksFields_8ee2510": {"id", "repository_id", "last_message", "status", "created_at", "updated_at"},
		"usersFields_c304ed0":              {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":              {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":         {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"repositoriesFields_18939ad":       {"id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":         {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoriesFields_acc79fa":       {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestXnetMigrationTaskStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"xnet_migration_tasks\" (\"id\", \"repository_id\", \"last_message\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, 'Initial task', 'pending', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03267Z"}]]},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (repository_id = 123)","rows":[[1,123,"Initial task","pending",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03267Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[1,123,"Initial task","pending",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03267Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'Updated message', \"status\" = 'running', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.03472+00:00"}],"affected":1},
{"rows":[[1,0,"Updated message","running",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03472Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"INSERT INTO \"xnet_migration_tasks\" (\"id\", \"repository_id\", \"last_message\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 456, 'Task 2', 'pending', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03267Z"}]]},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (repository_id = 456)","rows":[[2,456,"Task 2","pending",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03267Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'Task 2 completed', \"status\" = 'completed', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 2)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.035616+00:00"}],"affected":1},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (status = 'running')","rows":[[1,0,"Updated message","running",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.03472Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (status = 'completed')","rows":[[2,0,"Task 2 completed","completed",{"time":"2026-11-05T13:58:29.03267Z"},{"time":"2026-11-05T13:58:29.035616Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (status = 'pending')","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (repository_id = 999)","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (id = 999)","columns_ref":"xnetMigrationTasksFields_8ee2510"}
]`,
		},
		"TestXnetMigrationTaskStore_CompleteCurrentCompletesReplacementTask": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_663dc98"},
{"sql_ref":"selectUsers_79c17e4","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'xnet-owner', DEFAULT, '', DEFAULT, 'ad70169e-04ff-50f1-abfa-0ebe6077d17b', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[1,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:29.194825Z"},{"time":"2026-11-05T13:58:29.194825Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'xnet-owner', 1, 'user', FALSE, DEFAULT, '054a7813-b28b-5afb-96aa-8735959c37c9', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-05T13:58:29.195439Z"},{"time":"2026-11-05T13:58:29.195439Z"}]]},
{"tx":"begin"},
{"rows":[[1,"xnet-owner",1,"user",false,null,"054a7813-b28b-5afb-96aa-8735959c37c9",{"time":"2026-11-05T13:58:29.195439Z"},{"time":"2026-11-05T13:58:29.195439Z"}]],"sql_ref":"selectNamespaces_c7cba25","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'xnet-owner/xnet-complete-attached-TestXnetMigrationTaskStore_CompleteCurrentCompletesReplacementTask', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[1,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:29.195721Z"},{"time":"2026-11-05T13:58:29.195721Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"rows":[[1,"xnet-owner",1,"user",false,null,"054a7813-b28b-5afb-96aa-8735959c37c9",{"time":"2026-11-05T13:58:29.195439Z"},{"time":"2026-11-05T13:58:29.195439Z"},1,0,"","xnet-owner",null,"",0,"ad70169e-04ff-50f1-abfa-0ebe6077d17b","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:29.194825Z"},{"time":"2026-11-05T13:58:29.194825Z"}]],"sql_ref":"selectNamespaces_c914ed8","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[1,0]],"sql_ref":"selectRepositories_c5858ab"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-05T13:58:29.198687Z"},{"time":"2026-11-05T13:58:29.198687Z"}]],"sql_ref":"insertXnetMigrationTasks_ca8ec0f"},
{"affected":1,"sql_ref":"updateRepositories_084949d"},
{"tx":"commit"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'failed', \"status\" = 'failed', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.200523+00:00"}],"affected":1},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[1,1]],"sql_ref":"selectRepositories_c5858ab"},
{"rows":[[1,0,"failed","failed",{"time":"2026-11-05T13:58:29.198687Z"},{"time":"2026-11-05T13:58:29.200523Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-05T13:58:29.199967Z"},{"time":"2026-11-05T13:58:29.199967Z"}]],"sql_ref":"insertXnetMigrationTasks_ca8ec0f"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET current_xnet_migration_task_id = 2 WHERE (id = 1) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id","repository_type","xnet_migration_intent","default_branch"],"rows":[[1,2,"dataset","inactive",""]],"sql_ref":"lockCompletionRepository"},
{"affected":1,"sql_ref":"updateRepositories_640676f"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'done', status = 'completed' WHERE (id = 2) AND (status IN ('pending', 'running', 'failed'))","affected":1},
{"tx":"commit"},
{"rows":[[1,0,"failed","failed",{"time":"2026-11-05T13:58:29.198687Z"},{"time":"2026-11-05T13:58:29.200523Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[2,1,"done","completed",{"time":"2026-11-05T13:58:29.199967Z"},{"time":"2026-11-05T13:58:29.199967Z"}]],"sql_ref":"selectXnetMigrationTasks_b730198","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[1,0,"xnet-owner/xnet-complete-attached-TestXnetMigrationTaskStore_CompleteCurrentCompletesReplacementTask","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,true,2,"inactive",{"time":"2026-11-05T13:58:29.195721Z"},{"time":"2026-11-05T13:58:29.195721Z"}]],"sql_ref":"selectRepositories_079a41a","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestXnetMigrationTaskStore_CompleteCurrentConvergesAfterConcurrentFailure": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_663dc98"},
{"sql_ref":"selectUsers_79c17e4","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'xnet-owner', DEFAULT, '', DEFAULT, '6a2073f5-e94b-5780-b28c-e87ecf23725b', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[1,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:29.131361Z"},{"time":"2026-11-05T13:58:29.131361Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'xnet-owner', 1, 'user', FALSE, DEFAULT, '314beb94-9201-588a-ba67-b5c98c68899b', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-05T13:58:29.132116Z"},{"time":"2026-11-05T13:58:29.132116Z"}]]},
{"tx":"begin"},
{"rows":[[1,"xnet-owner",1,"user",false,null,"314beb94-9201-588a-ba67-b5c98c68899b",{"time":"2026-11-05T13:58:29.132116Z"},{"time":"2026-11-05T13:58:29.132116Z"}]],"sql_ref":"selectNamespaces_c7cba25","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'xnet-owner/xnet-complete-current-TestXnetMigrationTaskStore_CompleteCurrentConvergesAfterConcurrentFailure', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[1,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:29.132394Z"},{"time":"2026-11-05T13:58:29.132394Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"rows":[[1,"xnet-owner",1,"user",false,null,"314beb94-9201-588a-ba67-b5c98c68899b",{"time":"2026-11-05T13:58:29.132116Z"},{"time":"2026-11-05T13:58:29.132116Z"},1,0,"","xnet-owner",null,"",0,"6a2073f5-e94b-5780-b28c-e87ecf23725b","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:29.131361Z"},{"time":"2026-11-05T13:58:29.131361Z"}]],"sql_ref":"selectNamespaces_c914ed8","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[1,0]],"sql_ref":"selectRepositories_c5858ab"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-05T13:58:29.135641Z"},{"time":"2026-11-05T13:58:29.135641Z"}]],"sql_ref":"insertXnetMigrationTasks_ca8ec0f"},
{"affected":1,"sql_ref":"updateRepositories_084949d"},
{"tx":"commit"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'running', \"status\" = 'running', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.137733+00:00"}],"affected":1},
{"rows":[[1,0,"running","running",{"time":"2026-11-05T13:58:29.135641Z"},{"time":"2026-11-05T13:58:29.137733Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'exhausted', status = 'failed' WHERE (id = 1) AND (status NOT IN ('completed', 'failed', 'paused'))","affected":1},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id","repository_type","xnet_migration_intent","default_branch"],"rows":[[1,1,"dataset","inactive",""]],"sql_ref":"lockCompletionRepository"},
{"affected":1,"sql_ref":"updateRepositories_640676f"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'late success', status = 'completed' WHERE (id = 1) AND (status IN ('pending', 'running', 'failed'))","affected":1},
{"tx":"commit"},
{"rows":[[1,0,"late success","completed",{"time":"2026-11-05T13:58:29.135641Z"},{"time":"2026-11-05T13:58:29.137733Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[1,0,"xnet-owner/xnet-complete-current-TestXnetMigrationTaskStore_CompleteCurrentConvergesAfterConcurrentFailure","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,true,1,"inactive",{"time":"2026-11-05T13:58:29.132394Z"},{"time":"2026-11-05T13:58:29.132394Z"}]],"sql_ref":"selectRepositories_079a41a","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestXnetMigrationTaskStore_UpdateIfNonTerminal/pending_transitions_to_running": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.073398Z"}]],"sql_ref":"insertXnetMigrationTasks_5ea19ad"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'late update', status = 'running' WHERE (id = 3) AND (status NOT IN ('completed', 'failed', 'paused'))","affected":1},
{"rows":[[3,123,"late update","running",{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.073398Z"}]],"sql_ref":"selectXnetMigrationTasks_4991f7d","columns_ref":"xnetMigrationTasksFields_8ee2510"}
]`,
		},
		"TestXnetMigrationTaskStore_UpdateIfNonTerminal/completed_is_not_overwritten_by_failed": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.073398Z"}]],"sql_ref":"insertXnetMigrationTasks_5ea19ad"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'terminal', \"status\" = 'completed', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 4)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.075915+00:00"}],"affected":1},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'late update', status = 'failed' WHERE (id = 4) AND (status NOT IN ('completed', 'failed', 'paused'))","affected":0},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (id = 4)","rows":[[4,0,"terminal","completed",{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.075915Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"}
]`,
		},
		"TestXnetMigrationTaskStore_UpdateIfNonTerminal/failed_is_not_overwritten_by_completed": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.073398Z"}]],"sql_ref":"insertXnetMigrationTasks_5ea19ad"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'terminal', \"status\" = 'failed', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 5)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:29.076754+00:00"}],"affected":1},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET last_message = 'late update', status = 'completed' WHERE (id = 5) AND (status NOT IN ('completed', 'failed', 'paused'))","affected":0},
{"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (id = 5)","rows":[[5,0,"terminal","failed",{"time":"2026-11-05T13:58:29.073398Z"},{"time":"2026-11-05T13:58:29.076754Z"}]],"columns_ref":"xnetMigrationTasksFields_8ee2510"}
]`,
		},
		"TestXnetMigrationTaskStore_EnsureActive": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_663dc98"},
{"rows":[],"sql_ref":"selectUsers_79c17e4","columns_ref":"usersFields_c304ed0"},
{"rows":[[384,null,"active",null,"none",null,false,null,{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'xnet-owner', DEFAULT, '', DEFAULT, 'a56b29d1-8fb4-5a36-bbf2-157481f6ee05', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[690,null,{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'xnet-owner', 384, 'user', FALSE, DEFAULT, '146833d0-5d36-533a-b0ef-40bf56ea5e81', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[690,"xnet-owner",384,"user",false,null,"146833d0-5d36-533a-b0ef-40bf56ea5e81",{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"selectNamespaces_c7cba25","columns_ref":"namespacesFields_8857af1"},
{"rows":[[201,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'xnet-owner/xnet-ensure-TestXnetMigrationTaskStore_EnsureActive', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[690,"xnet-owner",384,"user",false,null,"146833d0-5d36-533a-b0ef-40bf56ea5e81",{"clock_offset_us":2476},{"clock_offset_us":2476},384,0,"","xnet-owner",null,"",0,"a56b29d1-8fb4-5a36-bbf2-157481f6ee05","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"selectNamespaces_c914ed8","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[201,0]],"sql_ref":"selectRepositories_c48d6c8"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"insertXnetMigrationTasks_b1dcc17"},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET current_xnet_migration_task_id = 1 WHERE (id = 201) AND \"repository\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET \"repository_id\" = 0, \"last_message\" = 'exhausted', \"status\" = 'failed', \"updated_at\" = '{{timestamp}}' WHERE (\"xnet_migration_task\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.055731+00:00"}]},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[201,1]],"sql_ref":"selectRepositories_c48d6c8"},
{"rows":[[1,0,"exhausted","failed",{"clock_offset_us":2476},{"time":"2026-11-14T06:00:05.055731Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"insertXnetMigrationTasks_b1dcc17"},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET current_xnet_migration_task_id = 2 WHERE (id = 201) AND \"repository\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[201,2]],"sql_ref":"selectRepositories_c48d6c8"},
{"rows":[[2,201,"","pending",{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"selectXnetMigrationTasks_b730198","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"tx":"commit"},
{"rows":[[1,0,"exhausted","failed",{"clock_offset_us":2476},{"time":"2026-11-14T06:00:05.055731Z"}]],"sql_ref":"selectXnetMigrationTasks_89f8f31","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[2,201,"","pending",{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql_ref":"selectXnetMigrationTasks_b730198","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[201,0,"xnet-owner/xnet-ensure-TestXnetMigrationTaskStore_EnsureActive","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,2,"inactive",{"clock_offset_us":2476},{"clock_offset_us":2476}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE (id =201) AND \"repository\".\"deleted_at\" IS NULL","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestXnetMigrationTaskStore_EnsureActiveReusesInitialTask": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_663dc98"},
{"rows":[],"sql_ref":"selectUsers_79c17e4","columns_ref":"usersFields_c304ed0"},
{"rows":[[385,null,"active",null,"none",null,false,null,{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'xnet-owner', DEFAULT, '', DEFAULT, '142c9f86-534c-5901-8926-020832ef938e', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[691,null,{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'xnet-owner', 385, 'user', FALSE, DEFAULT, 'd8c656fe-ef39-5b3a-b5c4-30c855eb08f5', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[691,"xnet-owner",385,"user",false,null,"d8c656fe-ef39-5b3a-b5c4-30c855eb08f5",{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql_ref":"selectNamespaces_c7cba25","columns_ref":"namespacesFields_8857af1"},
{"rows":[[202,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'xnet-owner/xnet-ensure-initial-TestXnetMigrationTaskStore_EnsureActiveReusesInitialTask', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[691,"xnet-owner",385,"user",false,null,"d8c656fe-ef39-5b3a-b5c4-30c855eb08f5",{"clock_offset_us":2938},{"clock_offset_us":2938},385,0,"","xnet-owner",null,"",0,"142c9f86-534c-5901-8926-020832ef938e","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql_ref":"selectNamespaces_c914ed8","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[202,0]],"sql_ref":"selectRepositories_06eae74"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"INSERT INTO \"xnet_migration_tasks\" (\"id\", \"repository_id\", \"last_message\", \"status\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 202, '', 'pending', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET current_xnet_migration_task_id = 3 WHERE (id = 202) AND \"repository\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","current_xnet_migration_task_id"],"rows":[[202,3]],"sql_ref":"selectRepositories_06eae74"},
{"rows":[[3,202,"","pending",{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql_ref":"selectXnetMigrationTasks_4991f7d","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"tx":"commit"},
{"rows":[[3,202,"","pending",{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"SELECT \"xnet_migration_task\".\"id\", \"xnet_migration_task\".\"repository_id\", \"xnet_migration_task\".\"last_message\", \"xnet_migration_task\".\"status\", \"xnet_migration_task\".\"created_at\", \"xnet_migration_task\".\"updated_at\" FROM \"xnet_migration_tasks\" AS \"xnet_migration_task\" WHERE (repository_id = 202)","columns_ref":"xnetMigrationTasksFields_8ee2510"},
{"rows":[[202,0,"xnet-owner/xnet-ensure-initial-TestXnetMigrationTaskStore_EnsureActiveReusesInitialTask","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,3,"inactive",{"clock_offset_us":2938},{"clock_offset_us":2938}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE (id =202) AND \"repository\".\"deleted_at\" IS NULL","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
	},
})

func TestXnetMigrationTaskStore_ModelCompletionFence(t *testing.T) {
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		name           string
		current        int64
		intent         database.XnetMigrationIntent
		branch         string
		taskStatus     string
		taskRepoID     int64
		allowCompleted bool
		unmigrated     bool
		rows           int64
		wantErr        error
	}{
		{"stop committed during scan", 7, database.XnetMigrationPaused, "main", "", 0, false, false, 0, nil},
		{"task replaced during scan", 8, database.XnetMigrationActive, "main", "", 0, false, false, 0, errorx.ErrXnetMigrationRevalidate},
		{"default branch switched during scan", 7, database.XnetMigrationActive, "dev", "", 0, false, false, 0, errorx.ErrXnetMigrationRevalidate},
		{"task paused while intent active", 7, database.XnetMigrationActive, "main", "paused", 42, false, false, 0, errorx.ErrXnetMigrationRevalidate},
		{"task from another repository", 7, database.XnetMigrationActive, "main", "running", 99, false, false, 0, errorx.ErrXnetMigrationRevalidate},
		{"completed task ignored for result callback", 7, database.XnetMigrationActive, "main", "completed", 42, false, false, 0, nil},
		{"completed task enabling explicit request", 7, database.XnetMigrationActive, "main", "completed", 42, true, false, 1, nil},
		{"legacy task ownership repaired", 7, database.XnetMigrationActive, "main", "failed", 0, false, false, 1, nil},
		{"unmigrated metadata blocks completion", 7, database.XnetMigrationActive, "main", "running", 42, false, true, 0, errorx.ErrXnetMigrationRevalidate},
		{"zero-row update is a conflict", 7, database.XnetMigrationActive, "main", "running", 42, false, false, 0, errorx.ErrXnetMigrationRevalidate},
		{"active task", 7, database.XnetMigrationActive, "main", "running", 42, false, false, 1, nil},
		{"failed task converges after late success", 7, database.XnetMigrationActive, "main", "failed", 42, false, false, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newModelXnetStoreDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery(mockSQLPattern("SELECT", "current_xnet_migration_task_id", "xnet_migration_intent", "WHERE (id = 42)", "FOR UPDATE")).
				WillReturnRows(sqlmock.NewRows([]string{"id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent", "default_branch"}).
					AddRow(42, tc.current, "model", string(tc.intent), tc.branch))
			taskSelectable := tc.taskStatus != ""
			if taskSelectable {
				mock.ExpectQuery(mockSQLPattern(
					`SELECT "xnet_migration_task"."id"`, `FROM "xnet_migration_tasks" AS "xnet_migration_task"`,
					"WHERE (id = 7)", "FOR UPDATE",
				)).WillReturnRows(sqlmock.NewRows([]string{
					"id", "repository_id", "last_message", "status", "created_at", "updated_at",
				}).AddRow(7, tc.taskRepoID, "", tc.taskStatus, now, now))
			}
			taskProgressable := taskSelectable &&
				(tc.taskRepoID == 0 || tc.taskRepoID == 42) &&
				(tc.taskStatus != "completed" || tc.allowCompleted) &&
				(tc.taskStatus == "pending" || tc.taskStatus == "running" || tc.taskStatus == "failed" || tc.taskStatus == "completed")
			if taskProgressable {
				mock.ExpectQuery(mockSQLPattern(
					"SELECT EXISTS", `FROM "lfs_meta_objects" AS "lfs_meta_object"`,
					"WHERE (repository_id = 42 AND xnet_used = false))",
				)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.unmigrated))
			}
			if taskProgressable && !tc.unmigrated {
				mock.ExpectExec(mockSQLPattern(
					`UPDATE "xnet_migration_tasks"`, "repository_id = 42", "status = 'completed'", "WHERE (id = 7)",
				)).WillReturnResult(sqlmock.NewResult(0, tc.rows))
				if tc.rows == 1 {
					mock.ExpectExec(mockSQLPattern(`UPDATE "repositories"`, "SET xnet_enabled = TRUE", `WHERE (id = 42) AND "repository"."deleted_at" IS NULL`)).
						WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if tc.wantErr == nil {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := database.NewXnetMigrationTaskStoreWithDB(db).CompleteCurrentXnetMigrationTask(context.Background(),
				types.XnetMigrationCompletion{
					RepositoryID: 42, ExpectedTaskID: 7, ExpectedBranch: "main", AllowCompletedTask: tc.allowCompleted,
				})
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
