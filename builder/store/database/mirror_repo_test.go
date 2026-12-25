package database_test

import (
	"context"
	"database/sql"
	"errors"
	"github.com/uptrace/bun"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// fakeMirrorJobClient records mirror job enqueue attempts for transaction tests.
type fakeMirrorJobClient struct {
	db     *database.DB
	err    error
	inputs []database.MirrorJobInput
}

// InsertMirrorRepoJobTx records the input and optionally returns a configured error.
func (c *fakeMirrorJobClient) InsertMirrorRepoJobTx(ctx context.Context, tx *sql.Tx, input database.MirrorJobInput) (int64, error) {
	if c.db == nil {
		return 0, errors.New("capture requires a business database")
	}
	if err := testutil.ValidateSQLMockTransaction(ctx, c.db.BunDB.DB, tx); err != nil {
		return 0, err
	}

	c.inputs = append(c.inputs, input)
	if c.err != nil {
		return 0, c.err
	}
	return 123, nil
}

// assertQueuedMirrorTask verifies the task created for a mirror repo transaction.
func assertQueuedMirrorTask(t *testing.T, ctx context.Context, db *database.DB, mirror *database.Mirror, urgent bool) {
	t.Helper()

	require.NotZero(t, mirror.CurrentTaskID)
	task, err := database.NewMirrorTaskStoreWithDB(db).FindByID(ctx, mirror.CurrentTaskID)
	require.NoError(t, err)
	require.Equal(t, mirror.ID, task.MirrorID)
	require.Equal(t, types.MirrorQueued, task.Status)
	require.Equal(t, mirror.Priority, task.Priority)
	require.Equal(t, int64(123), task.RepoJobID)
	require.Equal(t, urgent, task.IsUrgent)
}

// TestMirrorRepoStore_CreateMirrorRepoRecordsForExistingRepo verifies existing repos can be bound to one mirror transactionally.
func TestMirrorRepoStore_CreateMirrorRepoRecordsForExistingRepo(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)

	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).CreateRepo(ctx, database.Repository{
		UserID:         1,
		Path:           "ns/name",
		GitPath:        "models_ns/name",
		Name:           "name",
		Nickname:       "name",
		Private:        true,
		DefaultBranch:  types.MainBranch,
		RepositoryType: types.ModelRepo,
	})
	require.NoError(t, err)

	jobClient := &fakeMirrorJobClient{db: db}
	store := database.NewMirrorRepoStoreWithJobClients(db, jobClient, fixtureOptions.jobs(db))
	mirror, err := store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		Repository: repo,
		Urgent:     true,
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/upstream/name.git",
			SourceRepoPath: "upstream/name",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.NoError(t, err)
	require.Equal(t, repo.ID, mirror.RepositoryID)
	require.Equal(t, types.SyncStatusPending, mirror.Repository.SyncStatus)
	require.Len(t, jobClient.inputs, 1)
	require.Equal(t, mirror.ID, jobClient.inputs[0].MirrorID)
	require.Equal(t, repo.ID, jobClient.inputs[0].RepositoryID)
	require.Equal(t, mirror.CurrentTaskID, jobClient.inputs[0].MirrorTaskID)
	require.Equal(t, types.ModelRepo, jobClient.inputs[0].RepoType)
	require.Equal(t, "https://github.com/upstream/name.git", jobClient.inputs[0].SourceURL)
	require.Equal(t, "ns/name", jobClient.inputs[0].RepoPath)
	require.Equal(t, types.ASAPMirrorPriority, jobClient.inputs[0].Priority)
	require.True(t, jobClient.inputs[0].Urgent)
	assertQueuedMirrorTask(t, ctx, db, mirror, true)

	reloadedRepo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).FindByPath(ctx, types.ModelRepo, "ns", "name")
	require.NoError(t, err)
	require.Equal(t, types.SyncStatusPending, reloadedRepo.SyncStatus)

	_, err = store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		Repository: repo,
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/other/name.git",
			SourceRepoPath: "other/name",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.Error(t, err)
}

// TestMirrorRepoStore_CreateMirrorRepoRecordsUpdatesExistingRepoSourceFields verifies source columns are persisted from the repository row.
func TestMirrorRepoStore_CreateMirrorRepoRecordsUpdatesExistingRepoSourceFields(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)

	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).CreateRepo(ctx, database.Repository{
		UserID:         1,
		Path:           "ns/source",
		GitPath:        "models_ns/source",
		Name:           "source",
		Nickname:       "source",
		Private:        true,
		DefaultBranch:  types.MainBranch,
		RepositoryType: types.ModelRepo,
	})
	require.NoError(t, err)

	repo.GithubPath = "upstream/source"
	store := database.NewMirrorRepoStoreWithJobClients(db, &fakeMirrorJobClient{db: db}, fixtureOptions.jobs(db))
	_, err = store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		Repository: repo,
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/upstream/source.git",
			SourceRepoPath: "upstream/source",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.NoError(t, err)

	reloadedRepo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).FindByPath(ctx, types.ModelRepo, "ns", "source")
	require.NoError(t, err)
	require.Equal(t, "upstream/source", reloadedRepo.GithubPath)
}

// TestMirrorRepoStore_CreateMirrorRepoRecordsForNewRepo verifies new mirror repos keep their final repository address.
func TestMirrorRepoStore_CreateMirrorRepoRecordsForNewRepo(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)

	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	jobClient := &fakeMirrorJobClient{db: db}
	store := database.NewMirrorRepoStoreWithJobClients(db, jobClient, fixtureOptions.jobs(db))
	mirror, err := store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		CreateRepository: true,
		Repository: &database.Repository{
			UserID:         1,
			Path:           "ns/new",
			GitPath:        "models_ns/new",
			Name:           "new",
			Nickname:       "new",
			Private:        true,
			DefaultBranch:  types.MainBranch,
			RepositoryType: types.ModelRepo,
			GithubPath:     "upstream/new",
		},
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/upstream/new.git",
			SourceRepoPath: "upstream/new",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.NoError(t, err)
	require.Equal(t, "ns/new", mirror.Repository.Path)
	require.Equal(t, "models_ns/new", mirror.Repository.GitPath)
	require.Equal(t, types.SyncStatusPending, mirror.Repository.SyncStatus)
	require.Len(t, jobClient.inputs, 1)
	require.Equal(t, mirror.ID, jobClient.inputs[0].MirrorID)
	require.Equal(t, mirror.RepositoryID, jobClient.inputs[0].RepositoryID)
	require.Equal(t, mirror.CurrentTaskID, jobClient.inputs[0].MirrorTaskID)
	require.Equal(t, types.ModelRepo, jobClient.inputs[0].RepoType)
	require.Equal(t, "ns/new", jobClient.inputs[0].RepoPath)
	assertQueuedMirrorTask(t, ctx, db, mirror, false)

	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db)).FindByPath(ctx, types.ModelRepo, "ns", "new")
	require.NoError(t, err)
	require.Equal(t, mirror.RepositoryID, repo.ID)
	require.Equal(t, "models_ns/new", repo.GitPath)
	require.Equal(t, "upstream/new", repo.GithubPath)
	require.Equal(t, types.SyncStatusPending, repo.SyncStatus)
}

// TestMirrorRepoStore_CreateMirrorRepoRecordsForNewCodeRepoSetsLastUpdatedAt preserves GitLab import code row semantics.
func TestMirrorRepoStore_CreateMirrorRepoRecordsForNewCodeRepoSetsLastUpdatedAt(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)

	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	jobClient := &fakeMirrorJobClient{db: db}
	store := database.NewMirrorRepoStoreWithJobClients(db, jobClient, fixtureOptions.jobs(db))
	mirror, err := store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		CreateRepository: true,
		Repository: &database.Repository{
			UserID:         1,
			Path:           "ns/code",
			GitPath:        "codes_ns/code",
			Name:           "code",
			Nickname:       "code",
			Private:        true,
			DefaultBranch:  types.MainBranch,
			RepositoryType: types.CodeRepo,
		},
		Mirror: database.Mirror{
			SourceUrl:      "https://gitlab.com/upstream/code.git",
			SourceRepoPath: "upstream/code",
			Priority:       types.HighMirrorPriority,
		},
	})
	require.NoError(t, err)

	code, err := database.NewCodeStoreWithDB(db).ByRepoID(ctx, mirror.RepositoryID)
	require.NoError(t, err)
	require.False(t, code.LastUpdatedAt.IsZero())
}

// TestMirrorRepoStore_CreateMirrorRepoRecordsForMCPServerRows verifies prebuilt MCP rows are inserted transactionally.
func TestMirrorRepoStore_CreateMirrorRepoRecordsForMCPServerRows(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)

	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	store := database.NewMirrorRepoStoreWithJobClients(db, &fakeMirrorJobClient{db: db}, fixtureOptions.jobs(db))
	mirror, err := store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		CreateRepository: true,
		Repository: &database.Repository{
			UserID:         1,
			Path:           "ns/mcp",
			GitPath:        "mcpservers_ns/mcp",
			Name:           "mcp",
			Nickname:       "mcp",
			Private:        true,
			DefaultBranch:  types.MainBranch,
			RepositoryType: types.MCPServerRepo,
		},
		MCPServer: &database.MCPServer{
			ToolsNum:      1,
			Configuration: `{"mode":"stdio"}`,
			Schema:        `{"tools":[{"name":"search"}]}`,
			AvatarURL:     "https://example.com/avatar.png",
		},
		MCPServerProperties: []database.MCPServerProperty{
			{
				Kind:        types.MCPPropTool,
				Name:        "search",
				Description: "Search things",
				Schema:      `{"type":"object"}`,
			},
		},
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/upstream/mcp.git",
			SourceRepoPath: "upstream/mcp",
			Priority:       types.HighMirrorPriority,
		},
	})
	require.NoError(t, err)

	mcpServer, err := database.NewMCPServerStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db)).ByRepoID(ctx, mirror.RepositoryID)
	require.NoError(t, err)
	require.Equal(t, 1, mcpServer.ToolsNum)
	require.Equal(t, `{"mode":"stdio"}`, mcpServer.Configuration)
	require.Equal(t, `{"tools":[{"name":"search"}]}`, mcpServer.Schema)
	require.Equal(t, "https://example.com/avatar.png", mcpServer.AvatarURL)

	var properties []database.MCPServerProperty
	err = db.Core.NewSelect().
		Model(&properties).
		Where("mcp_server_id = ?", mcpServer.ID).
		Scan(ctx)
	require.NoError(t, err)
	require.Len(t, properties, 1)
	require.Equal(t, types.MCPPropTool, properties[0].Kind)
	require.Equal(t, "search", properties[0].Name)
	require.Equal(t, "Search things", properties[0].Description)
	require.Equal(t, `{"type":"object"}`, properties[0].Schema)
}

// TestMirrorRepoStore_ExistingRepositoryPropagatesJobInsertFailure checks business decisions and ordered SQL calls with mocks.
func TestMirrorRepoStore_ExistingRepositoryPropagatesJobInsertFailure(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}

	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)
	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	repo, err := database.NewRepoStoreWithDBAndJobClients(db, nil, &sqlFixtureTupleJobs{DB: db.BunDB}).CreateRepo(ctx, database.Repository{
		UserID:         1,
		Path:           "ns/rollback",
		GitPath:        "models_ns/rollback",
		Name:           "rollback",
		Nickname:       "rollback",
		Private:        true,
		DefaultBranch:  types.MainBranch,
		RepositoryType: types.ModelRepo,
	})
	require.NoError(t, err)

	jobClient := &fakeMirrorJobClient{db: db, err: errors.New("insert job failed")}
	store := database.NewMirrorRepoStoreWithJobClients(db, jobClient, &sqlFixtureTupleJobs{DB: db.BunDB})
	_, err = store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		Repository: repo,
		Mirror: database.Mirror{
			SourceUrl:      "https://github.com/upstream/rollback.git",
			SourceRepoPath: "upstream/rollback",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.ErrorContains(t, err, "insert job failed")
	require.Len(t, jobClient.inputs, 1)
	require.NotZero(t, jobClient.inputs[0].MirrorTaskID)
}

// TestMirrorRepoStore_NewRepositoryPropagatesJobInsertFailure checks business decisions and ordered SQL calls with mocks.
func TestMirrorRepoStore_NewRepositoryPropagatesJobInsertFailure(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}

	db := newFixtureStoreDB(t, sqlFixturesMirrorRepo)
	seedTupleNamespace(t, db, "ns", fixtureOptions)
	ctx := context.TODO()

	sourceURL := "https://github.com/upstream/new-rollback.git"
	repoPath := "ns/new-rollback"
	jobClient := &fakeMirrorJobClient{db: db, err: errors.New("insert job failed")}
	store := database.NewMirrorRepoStoreWithJobClients(db, jobClient, &sqlFixtureTupleJobs{DB: db.BunDB})

	_, err := store.CreateMirrorRepoRecords(ctx, database.CreateMirrorRepoRecordsInput{
		CreateRepository: true,
		Repository: &database.Repository{
			UserID:         1,
			Path:           repoPath,
			GitPath:        "models_ns/new-rollback",
			Name:           "new-rollback",
			Nickname:       "new-rollback",
			Private:        true,
			DefaultBranch:  types.MainBranch,
			RepositoryType: types.ModelRepo,
		},
		Mirror: database.Mirror{
			SourceUrl:      sourceURL,
			SourceRepoPath: "upstream/new-rollback",
			Priority:       types.ASAPMirrorPriority,
		},
	})
	require.ErrorContains(t, err, "insert job failed")
	require.Len(t, jobClient.inputs, 1)
}

// sqlFixturesMirrorRepo shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMirrorRepo = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectNamespaces_d293ec1":   `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (path = 'ns') AND "namespace"."deleted_at" IS NULL)`,
		"selectUsers_59f0bb0":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'ns') AND "user"."deleted_at" IS NULL`,
		"selectNamespaces_d23eb2c":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('ns')) ORDER BY deleted_at IS NULL DESC, (path = 'ns') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"selectNamespaces_9394db6":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('ns')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'ns') DESC, namespace.id ASC LIMIT 1`,
		"selectRepositories_d36f568": `SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE "repository"."deleted_at" IS NULL AND ("repository"."id" = 24) FOR UPDATE`,
		"selectMirrors_e6bed5c":      `SELECT EXISTS (SELECT "mirror"."id", "mirror"."interval", "mirror"."source_url", "mirror"."mirror_source_id", "mirror"."username", "mirror"."access_token", "mirror"."push_url", "mirror"."push_username", "mirror"."push_access_token", "mirror"."repository_id", "mirror"."repository_type", "mirror"."repository_creator_id", "mirror"."last_updated_at", "mirror"."source_repo_path", "mirror"."local_repo_path", "mirror"."last_message", "mirror"."mirror_task_id", "mirror"."push_mirror_created", "mirror"."status", "mirror"."progress", "mirror"."next_execution_timestamp", "mirror"."mirror_priority", "mirror"."retry_count", "mirror"."remote_updated_at", "mirror"."current_task_id", "mirror"."created_at", "mirror"."updated_at" FROM "mirrors" AS "mirror" WHERE (repository_id = 24))`,
		"insertMirrorTasks_c1b36b7":  `INSERT INTO "mirror_tasks" ("latest_lfs_scan_commit_id", "id", "mirror_id", "error_message", "status", "retry_count", "payload", "priority", "before_last_commit_id", "after_last_commit_id", "repo_job_id", "lfs_job_id", "progress", "is_urgent", "started_at", "finished_at", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 2, DEFAULT, 'queued', DEFAULT, '', 1, '', '', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_lfs_scan_commit_id", "id", "error_message", "retry_count", "repo_job_id", "lfs_job_id", "is_urgent", "started_at", "finished_at", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"usersFields_c304ed0":        {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":        {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":   {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"repositoriesFields_24577f2": {"id", "description", "pending_publish", "labels", "license", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":   {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoriesFields_acc79fa": {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at"},
		"mirrorsFields_e4287d0":      {"id", "username", "access_token", "push_url", "push_username", "push_access_token", "repository_type", "repository_creator_id", "last_updated_at", "local_repo_path", "last_message", "mirror_task_id", "push_mirror_created", "progress", "next_execution_timestamp", "retry_count", "remote_updated_at", "current_task_id", "created_at", "updated_at"},
		"mirrorTasksFields_d2acc2c":  {"latest_lfs_scan_commit_id", "id", "mirror_id", "error_message", "status", "retry_count", "payload", "priority", "before_last_commit_id", "after_last_commit_id", "repo_job_id", "lfs_job_id", "progress", "is_urgent", "started_at", "finished_at", "created_at", "updated_at", "mirror__id", "mirror__interval", "mirror__source_url", "mirror__mirror_source_id", "mirror__username", "mirror__access_token", "mirror__push_url", "mirror__push_username", "mirror__push_access_token", "mirror__repository_id", "mirror__repository_type", "mirror__repository_creator_id", "mirror__last_updated_at", "mirror__source_repo_path", "mirror__local_repo_path", "mirror__last_message", "mirror__mirror_task_id", "mirror__push_mirror_created", "mirror__status", "mirror__progress", "mirror__next_execution_timestamp", "mirror__mirror_priority", "mirror__retry_count", "mirror__remote_updated_at", "mirror__current_task_id", "mirror__created_at", "mirror__updated_at", "mirror__repository__id", "mirror__repository__user_id", "mirror__repository__path", "mirror__repository__git_path", "mirror__repository__name", "mirror__repository__nickname", "mirror__repository__description", "mirror__repository__private", "mirror__repository__pending_publish", "mirror__repository__labels", "mirror__repository__license", "mirror__repository__compliance_status", "mirror__repository__commercial_permission", "mirror__repository__readme", "mirror__repository__default_branch", "mirror__repository__likes", "mirror__repository__download_count", "mirror__repository__repository_type", "mirror__repository__http_clone_url", "mirror__repository__ssh_clone_url", "mirror__repository__source", "mirror__repository__sync_status", "mirror__repository__sensitive_check_status", "mirror__repository__ms_path", "mirror__repository__csg_path", "mirror__repository__hf_path", "mirror__repository__github_path", "mirror__repository__lfs_objects_size", "mirror__repository__star_count", "mirror__repository__deleted_at", "mirror__repository__migrated", "mirror__repository__hashed", "mirror__repository__org_inherit_blocked", "mirror__repository__xnet_enabled", "mirror__repository__current_xnet_migration_task_id", "mirror__repository__xnet_migration_intent", "mirror__repository__created_at", "mirror__repository__updated_at"},
		"repositoriesFields_b0dcaaf": {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at", "metadata__id", "metadata__repository_id", "metadata__model_params", "metadata__model_params_valid", "metadata__tensor_type", "metadata__mini_gpu_memory_gb", "metadata__mini_gpu_finetune_gb", "metadata__architecture", "metadata__model_type", "metadata__class_name", "metadata__quantizations", "metadata__model_arch_type", "metadata__pd_recommendation", "metadata__has_mtp_weights", "metadata__num_nextn_predict_layers", "metadata__created_at", "metadata__updated_at"},
		"tagsFields_4660b54":         {"repository_id", "id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
		"repositoriesFields_863b314": {"id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"mirrorTasksFields_4a8123b":  {"latest_lfs_scan_commit_id", "id", "error_message", "retry_count", "repo_job_id", "lfs_job_id", "is_urgent", "started_at", "finished_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestMirrorRepoStore_CreateMirrorRepoRecordsForExistingRepo": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '10871e08-3416-5aa9-bc65-9f82c8fd71d7', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[27,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 27, 'user', FALSE, DEFAULT, 'f07599b5-988b-5df5-8899-751250618706', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[28,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]]},
{"tx":"begin"},
{"rows":[[28,"ns",27,"user",false,null,"f07599b5-988b-5df5-8899-751250618706",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/name', 'models_ns/name', 'name', 'name', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, 'main', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[24,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"rows":[[28,"ns",27,"user",false,null,"f07599b5-988b-5df5-8899-751250618706",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"},27,0,"","ns",null,"",0,"10871e08-3416-5aa9-bc65-9f82c8fd71d7","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[24,1,"ns/name","models_ns/name","name","name",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"sql_ref":"selectRepositories_d36f568","columns_ref":"repositoriesFields_acc79fa"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMirrors_e6bed5c"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET sync_status = 'pending' WHERE (id = 24) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/name.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 24, DEFAULT, DEFAULT, DEFAULT, 'upstream/name', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"columns_ref":"mirrorsFields_e4287d0"},
{"sql":"INSERT INTO \"mirror_tasks\" (\"latest_lfs_scan_commit_id\", \"id\", \"mirror_id\", \"error_message\", \"status\", \"retry_count\", \"payload\", \"priority\", \"before_last_commit_id\", \"after_last_commit_id\", \"repo_job_id\", \"lfs_job_id\", \"progress\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, DEFAULT, 'queued', DEFAULT, '', 1, '', '', DEFAULT, DEFAULT, 0, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_lfs_scan_commit_id\", \"id\", \"error_message\", \"retry_count\", \"repo_job_id\", \"lfs_job_id\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\"","columns":["latest_lfs_scan_commit_id","id","error_message","retry_count","repo_job_id","lfs_job_id","started_at","finished_at","created_at","updated_at"],"rows":[["",1,null,0,null,null,null,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]]},
{"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 1 WHERE (\"mirror\".\"id\" = 1)","affected":1},
{"sql":"UPDATE \"mirror_tasks\" AS \"mirror_task\" SET \"repo_job_id\" = 123 WHERE (\"mirror_task\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"mirror_task\".\"latest_lfs_scan_commit_id\", \"mirror_task\".\"id\", \"mirror_task\".\"mirror_id\", \"mirror_task\".\"error_message\", \"mirror_task\".\"status\", \"mirror_task\".\"retry_count\", \"mirror_task\".\"payload\", \"mirror_task\".\"priority\", \"mirror_task\".\"before_last_commit_id\", \"mirror_task\".\"after_last_commit_id\", \"mirror_task\".\"repo_job_id\", \"mirror_task\".\"lfs_job_id\", \"mirror_task\".\"progress\", \"mirror_task\".\"is_urgent\", \"mirror_task\".\"started_at\", \"mirror_task\".\"finished_at\", \"mirror_task\".\"created_at\", \"mirror_task\".\"updated_at\", \"mirror\".\"id\" AS \"mirror__id\", \"mirror\".\"interval\" AS \"mirror__interval\", \"mirror\".\"source_url\" AS \"mirror__source_url\", \"mirror\".\"mirror_source_id\" AS \"mirror__mirror_source_id\", \"mirror\".\"username\" AS \"mirror__username\", \"mirror\".\"access_token\" AS \"mirror__access_token\", \"mirror\".\"push_url\" AS \"mirror__push_url\", \"mirror\".\"push_username\" AS \"mirror__push_username\", \"mirror\".\"push_access_token\" AS \"mirror__push_access_token\", \"mirror\".\"repository_id\" AS \"mirror__repository_id\", \"mirror\".\"repository_type\" AS \"mirror__repository_type\", \"mirror\".\"repository_creator_id\" AS \"mirror__repository_creator_id\", \"mirror\".\"last_updated_at\" AS \"mirror__last_updated_at\", \"mirror\".\"source_repo_path\" AS \"mirror__source_repo_path\", \"mirror\".\"local_repo_path\" AS \"mirror__local_repo_path\", \"mirror\".\"last_message\" AS \"mirror__last_message\", \"mirror\".\"mirror_task_id\" AS \"mirror__mirror_task_id\", \"mirror\".\"push_mirror_created\" AS \"mirror__push_mirror_created\", \"mirror\".\"status\" AS \"mirror__status\", \"mirror\".\"progress\" AS \"mirror__progress\", \"mirror\".\"next_execution_timestamp\" AS \"mirror__next_execution_timestamp\", \"mirror\".\"mirror_priority\" AS \"mirror__mirror_priority\", \"mirror\".\"retry_count\" AS \"mirror__retry_count\", \"mirror\".\"remote_updated_at\" AS \"mirror__remote_updated_at\", \"mirror\".\"current_task_id\" AS \"mirror__current_task_id\", \"mirror\".\"created_at\" AS \"mirror__created_at\", \"mirror\".\"updated_at\" AS \"mirror__updated_at\", \"mirror__repository\".\"id\" AS \"mirror__repository__id\", \"mirror__repository\".\"user_id\" AS \"mirror__repository__user_id\", \"mirror__repository\".\"path\" AS \"mirror__repository__path\", \"mirror__repository\".\"git_path\" AS \"mirror__repository__git_path\", \"mirror__repository\".\"name\" AS \"mirror__repository__name\", \"mirror__repository\".\"nickname\" AS \"mirror__repository__nickname\", \"mirror__repository\".\"description\" AS \"mirror__repository__description\", \"mirror__repository\".\"private\" AS \"mirror__repository__private\", \"mirror__repository\".\"pending_publish\" AS \"mirror__repository__pending_publish\", \"mirror__repository\".\"labels\" AS \"mirror__repository__labels\", \"mirror__repository\".\"license\" AS \"mirror__repository__license\", \"mirror__repository\".\"compliance_status\" AS \"mirror__repository__compliance_status\", \"mirror__repository\".\"commercial_permission\" AS \"mirror__repository__commercial_permission\", \"mirror__repository\".\"readme\" AS \"mirror__repository__readme\", \"mirror__repository\".\"default_branch\" AS \"mirror__repository__default_branch\", \"mirror__repository\".\"likes\" AS \"mirror__repository__likes\", \"mirror__repository\".\"download_count\" AS \"mirror__repository__download_count\", \"mirror__repository\".\"repository_type\" AS \"mirror__repository__repository_type\", \"mirror__repository\".\"http_clone_url\" AS \"mirror__repository__http_clone_url\", \"mirror__repository\".\"ssh_clone_url\" AS \"mirror__repository__ssh_clone_url\", \"mirror__repository\".\"source\" AS \"mirror__repository__source\", \"mirror__repository\".\"sync_status\" AS \"mirror__repository__sync_status\", \"mirror__repository\".\"sensitive_check_status\" AS \"mirror__repository__sensitive_check_status\", \"mirror__repository\".\"ms_path\" AS \"mirror__repository__ms_path\", \"mirror__repository\".\"csg_path\" AS \"mirror__repository__csg_path\", \"mirror__repository\".\"hf_path\" AS \"mirror__repository__hf_path\", \"mirror__repository\".\"github_path\" AS \"mirror__repository__github_path\", \"mirror__repository\".\"lfs_objects_size\" AS \"mirror__repository__lfs_objects_size\", \"mirror__repository\".\"star_count\" AS \"mirror__repository__star_count\", \"mirror__repository\".\"deleted_at\" AS \"mirror__repository__deleted_at\", \"mirror__repository\".\"migrated\" AS \"mirror__repository__migrated\", \"mirror__repository\".\"hashed\" AS \"mirror__repository__hashed\", \"mirror__repository\".\"org_inherit_blocked\" AS \"mirror__repository__org_inherit_blocked\", \"mirror__repository\".\"xnet_enabled\" AS \"mirror__repository__xnet_enabled\", \"mirror__repository\".\"current_xnet_migration_task_id\" AS \"mirror__repository__current_xnet_migration_task_id\", \"mirror__repository\".\"xnet_migration_intent\" AS \"mirror__repository__xnet_migration_intent\", \"mirror__repository\".\"created_at\" AS \"mirror__repository__created_at\", \"mirror__repository\".\"updated_at\" AS \"mirror__repository__updated_at\" FROM \"mirror_tasks\" AS \"mirror_task\" LEFT JOIN \"mirrors\" AS \"mirror\" ON (\"mirror\".\"id\" = \"mirror_task\".\"mirror_id\") LEFT JOIN \"repositories\" AS \"mirror__repository\" ON (\"mirror__repository\".\"id\" = \"mirror\".\"repository_id\") AND \"mirror__repository\".\"deleted_at\" IS NULL WHERE (mirror_task.id = 1)","rows":[["",1,1,null,"queued",0,"",1,"","",123,null,0,true,null,null,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"},1,"","https://github.com/upstream/name.git",0,null,null,null,null,null,24,null,null,null,"upstream/name",null,null,null,false,"queued",null,null,1,null,null,1,{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"},24,1,"ns/name","models_ns/name","name","name",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"columns_ref":"mirrorTasksFields_d2acc2c"},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\", \"metadata\".\"id\" AS \"metadata__id\", \"metadata\".\"repository_id\" AS \"metadata__repository_id\", \"metadata\".\"model_params\" AS \"metadata__model_params\", \"metadata\".\"model_params_valid\" AS \"metadata__model_params_valid\", \"metadata\".\"tensor_type\" AS \"metadata__tensor_type\", \"metadata\".\"mini_gpu_memory_gb\" AS \"metadata__mini_gpu_memory_gb\", \"metadata\".\"mini_gpu_finetune_gb\" AS \"metadata__mini_gpu_finetune_gb\", \"metadata\".\"architecture\" AS \"metadata__architecture\", \"metadata\".\"model_type\" AS \"metadata__model_type\", \"metadata\".\"class_name\" AS \"metadata__class_name\", \"metadata\".\"quantizations\" AS \"metadata__quantizations\", \"metadata\".\"model_arch_type\" AS \"metadata__model_arch_type\", \"metadata\".\"pd_recommendation\" AS \"metadata__pd_recommendation\", \"metadata\".\"has_mtp_weights\" AS \"metadata__has_mtp_weights\", \"metadata\".\"num_nextn_predict_layers\" AS \"metadata__num_nextn_predict_layers\", \"metadata\".\"created_at\" AS \"metadata__created_at\", \"metadata\".\"updated_at\" AS \"metadata__updated_at\" FROM \"repositories\" AS \"repository\" LEFT JOIN \"metadata\" AS \"metadata\" ON (\"metadata\".\"repository_id\" = \"repository\".\"id\") WHERE (repository_type = 'model' AND LOWER(path) = LOWER('ns/name')) AND \"repository\".\"deleted_at\" IS NULL LIMIT 1","rows":[[24,1,"ns/name","models_ns/name","name","name",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"repositoriesFields_b0dcaaf"},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (24) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\")","columns_ref":"tagsFields_4660b54"},
{"tx":"begin"},
{"rows":[[24,1,"ns/name","models_ns/name","name","name",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.433377Z"},{"time":"2026-11-05T13:58:21.433377Z"}]],"sql_ref":"selectRepositories_d36f568","columns_ref":"repositoriesFields_acc79fa"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectMirrors_e6bed5c"},
{"tx":"rollback"}
]`,
		},
		"TestMirrorRepoStore_CreateMirrorRepoRecordsForMCPServerRows": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '6de137ca-b674-592a-8b58-cd8ede02fc26', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[31,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 31, 'user', FALSE, DEFAULT, '800bd1bf-694e-55f8-8e60-62ee53087518', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[32,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]},
{"tx":"begin"},
{"rows":[[32,"ns",31,"user",false,null,"800bd1bf-694e-55f8-8e60-62ee53087518",{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/mcp', 'mcpservers_ns/mcp', 'mcp', 'mcp', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main', DEFAULT, DEFAULT, 'mcpserver', DEFAULT, DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[28,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"columns_ref":"repositoriesFields_863b314"},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 28, 'total', 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]},
{"sql":"INSERT INTO \"mcp_servers\" (\"id\", \"repository_id\", \"tools_num\", \"configuration\", \"schema\", \"program_language\", \"run_mode\", \"install_deps_cmds\", \"build_cmds\", \"launch_cmds\", \"avatar_url\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 28, 1, '{\"mode\":\"stdio\"}', '{\"tools\":[{\"name\":\"search\"}]}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'https://example.com/avatar.png', DEFAULT, DEFAULT) RETURNING \"id\", \"program_language\", \"run_mode\", \"install_deps_cmds\", \"build_cmds\", \"launch_cmds\", \"created_at\", \"updated_at\"","columns":["id","program_language","run_mode","install_deps_cmds","build_cmds","launch_cmds","created_at","updated_at"],"rows":[[5,null,null,null,null,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]},
{"sql":"INSERT INTO \"mcp_server_properties\" (\"id\", \"mcp_server_id\", \"kind\", \"name\", \"description\", \"schema\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 'tool', 'search', 'Search things', '{\"type\":\"object\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]},
{"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/mcp.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 28, DEFAULT, DEFAULT, DEFAULT, 'upstream/mcp', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","rows":[[5,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"columns_ref":"mirrorsFields_e4287d0"},
{"sql":"INSERT INTO \"mirror_tasks\" (\"latest_lfs_scan_commit_id\", \"id\", \"mirror_id\", \"error_message\", \"status\", \"retry_count\", \"payload\", \"priority\", \"before_last_commit_id\", \"after_last_commit_id\", \"repo_job_id\", \"lfs_job_id\", \"progress\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 5, DEFAULT, 'queued', DEFAULT, '', 2, '', '', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_lfs_scan_commit_id\", \"id\", \"error_message\", \"retry_count\", \"repo_job_id\", \"lfs_job_id\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\"","rows":[["",5,null,0,null,null,false,null,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"columns_ref":"mirrorTasksFields_4a8123b"},
{"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 5 WHERE (\"mirror\".\"id\" = 5)","affected":1},
{"sql":"UPDATE \"mirror_tasks\" AS \"mirror_task\" SET \"repo_job_id\" = 123 WHERE (\"mirror_task\".\"id\" = 5)","affected":1},
{"rows":[[32,"ns",31,"user",false,null,"800bd1bf-694e-55f8-8e60-62ee53087518",{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"},31,0,"","ns",null,"",0,"6de137ca-b674-592a-8b58-cd8ede02fc26","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"SELECT \"mcp_server\".\"id\", \"mcp_server\".\"repository_id\", \"mcp_server\".\"tools_num\", \"mcp_server\".\"configuration\", \"mcp_server\".\"schema\", \"mcp_server\".\"program_language\", \"mcp_server\".\"run_mode\", \"mcp_server\".\"install_deps_cmds\", \"mcp_server\".\"build_cmds\", \"mcp_server\".\"launch_cmds\", \"mcp_server\".\"avatar_url\", \"mcp_server\".\"created_at\", \"mcp_server\".\"updated_at\" FROM \"mcp_servers\" AS \"mcp_server\" WHERE (repository_id = 28)","columns":["id","repository_id","tools_num","configuration","schema","program_language","run_mode","install_deps_cmds","build_cmds","launch_cmds","avatar_url","created_at","updated_at"],"rows":[[5,28,1,"{\"mode\":\"stdio\"}","{\"tools\":[{\"name\":\"search\"}]}",null,null,null,null,null,"https://example.com/avatar.png",{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]},
{"sql":"SELECT \"mcp_server_property\".\"id\", \"mcp_server_property\".\"mcp_server_id\", \"mcp_server_property\".\"kind\", \"mcp_server_property\".\"name\", \"mcp_server_property\".\"description\", \"mcp_server_property\".\"schema\", \"mcp_server_property\".\"created_at\", \"mcp_server_property\".\"updated_at\" FROM \"mcp_server_properties\" AS \"mcp_server_property\" WHERE (mcp_server_id = 5)","columns":["id","mcp_server_id","kind","name","description","schema","created_at","updated_at"],"rows":[[2,5,"tool","search","Search things","{\"type\":\"object\"}",{"time":"2026-11-05T13:58:21.624147Z"},{"time":"2026-11-05T13:58:21.624147Z"}]]}
]`,
		},
		"TestMirrorRepoStore_CreateMirrorRepoRecordsForNewCodeRepoSetsLastUpdatedAt": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '5b0d1fd9-f8b7-5296-bef2-39ea3ff54e2a', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[30,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 30, 'user', FALSE, DEFAULT, '829a82a6-a77c-5b4a-854f-c47d362e2f37', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[31,null,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]]},
{"tx":"begin"},
{"rows":[[31,"ns",30,"user",false,null,"829a82a6-a77c-5b4a-854f-c47d362e2f37",{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/code', 'codes_ns/code', 'code', 'code', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main', DEFAULT, DEFAULT, 'code', DEFAULT, DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[27,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"columns_ref":"repositoriesFields_863b314"},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 27, 'total', 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]]},
{"sql":"INSERT INTO \"codes\" (\"id\", \"repository_id\", \"last_updated_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 27, '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:21.585685+00:00"}],"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]]},
{"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://gitlab.com/upstream/code.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 27, DEFAULT, DEFAULT, DEFAULT, 'upstream/code', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","rows":[[4,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"columns_ref":"mirrorsFields_e4287d0"},
{"sql":"INSERT INTO \"mirror_tasks\" (\"latest_lfs_scan_commit_id\", \"id\", \"mirror_id\", \"error_message\", \"status\", \"retry_count\", \"payload\", \"priority\", \"before_last_commit_id\", \"after_last_commit_id\", \"repo_job_id\", \"lfs_job_id\", \"progress\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 4, DEFAULT, 'queued', DEFAULT, '', 2, '', '', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_lfs_scan_commit_id\", \"id\", \"error_message\", \"retry_count\", \"repo_job_id\", \"lfs_job_id\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\"","rows":[["",4,null,0,null,null,false,null,null,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"columns_ref":"mirrorTasksFields_4a8123b"},
{"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 4 WHERE (\"mirror\".\"id\" = 4)","affected":1},
{"sql":"UPDATE \"mirror_tasks\" AS \"mirror_task\" SET \"repo_job_id\" = 123 WHERE (\"mirror_task\".\"id\" = 4)","affected":1},
{"rows":[[31,"ns",30,"user",false,null,"829a82a6-a77c-5b4a-854f-c47d362e2f37",{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"},30,0,"","ns",null,"",0,"5b0d1fd9-f8b7-5296-bef2-39ea3ff54e2a","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"SELECT \"code\".\"id\", \"code\".\"repository_id\", \"code\".\"last_updated_at\", \"code\".\"created_at\", \"code\".\"updated_at\" FROM \"codes\" AS \"code\" WHERE (repository_id = 27)","columns":["id","repository_id","last_updated_at","created_at","updated_at"],"rows":[[5,27,{"time":"2026-11-05T13:58:21.585685Z"},{"time":"2026-11-05T13:58:21.579862Z"},{"time":"2026-11-05T13:58:21.579862Z"}]]}
]`,
		},
		"TestMirrorRepoStore_CreateMirrorRepoRecordsForNewRepo": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, 'ccf6d537-5481-5834-bfba-8ccae4116062', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[29,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 29, 'user', FALSE, DEFAULT, '12471e20-fd47-56d5-ad9e-cb3880246461', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[30,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]]},
{"tx":"begin"},
{"rows":[[30,"ns",29,"user",false,null,"12471e20-fd47-56d5-ad9e-cb3880246461",{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/new', 'models_ns/new', 'new', 'new', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'upstream/new', DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns":["id","description","pending_publish","labels","license","compliance_status","commercial_permission","readme","likes","download_count","http_clone_url","ssh_clone_url","source","sensitive_check_status","ms_path","csg_path","hf_path","lfs_objects_size","star_count","deleted_at","org_inherit_blocked","xnet_migration_intent","created_at","updated_at"],"rows":[[26,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",0,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 26, 'total', 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]]},
{"sql":"INSERT INTO \"models\" (\"id\", \"repository_id\", \"last_updated_at\", \"base_model\", \"report_url\", \"medium_risk_count\", \"high_risk_count\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 26, '0001-01-01 00:00:00+00:00', '', '', 0, 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]]},
{"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/new.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 26, DEFAULT, DEFAULT, DEFAULT, 'upstream/new', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","rows":[[3,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"columns_ref":"mirrorsFields_e4287d0"},
{"sql":"INSERT INTO \"mirror_tasks\" (\"latest_lfs_scan_commit_id\", \"id\", \"mirror_id\", \"error_message\", \"status\", \"retry_count\", \"payload\", \"priority\", \"before_last_commit_id\", \"after_last_commit_id\", \"repo_job_id\", \"lfs_job_id\", \"progress\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 3, DEFAULT, 'queued', DEFAULT, '', 1, '', '', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_lfs_scan_commit_id\", \"id\", \"error_message\", \"retry_count\", \"repo_job_id\", \"lfs_job_id\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\"","rows":[["",3,null,0,null,null,false,null,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"columns_ref":"mirrorTasksFields_4a8123b"},
{"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 3 WHERE (\"mirror\".\"id\" = 3)","affected":1},
{"sql":"UPDATE \"mirror_tasks\" AS \"mirror_task\" SET \"repo_job_id\" = 123 WHERE (\"mirror_task\".\"id\" = 3)","affected":1},
{"rows":[[30,"ns",29,"user",false,null,"12471e20-fd47-56d5-ad9e-cb3880246461",{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"},29,0,"","ns",null,"",0,"ccf6d537-5481-5834-bfba-8ccae4116062","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"SELECT \"mirror_task\".\"latest_lfs_scan_commit_id\", \"mirror_task\".\"id\", \"mirror_task\".\"mirror_id\", \"mirror_task\".\"error_message\", \"mirror_task\".\"status\", \"mirror_task\".\"retry_count\", \"mirror_task\".\"payload\", \"mirror_task\".\"priority\", \"mirror_task\".\"before_last_commit_id\", \"mirror_task\".\"after_last_commit_id\", \"mirror_task\".\"repo_job_id\", \"mirror_task\".\"lfs_job_id\", \"mirror_task\".\"progress\", \"mirror_task\".\"is_urgent\", \"mirror_task\".\"started_at\", \"mirror_task\".\"finished_at\", \"mirror_task\".\"created_at\", \"mirror_task\".\"updated_at\", \"mirror\".\"id\" AS \"mirror__id\", \"mirror\".\"interval\" AS \"mirror__interval\", \"mirror\".\"source_url\" AS \"mirror__source_url\", \"mirror\".\"mirror_source_id\" AS \"mirror__mirror_source_id\", \"mirror\".\"username\" AS \"mirror__username\", \"mirror\".\"access_token\" AS \"mirror__access_token\", \"mirror\".\"push_url\" AS \"mirror__push_url\", \"mirror\".\"push_username\" AS \"mirror__push_username\", \"mirror\".\"push_access_token\" AS \"mirror__push_access_token\", \"mirror\".\"repository_id\" AS \"mirror__repository_id\", \"mirror\".\"repository_type\" AS \"mirror__repository_type\", \"mirror\".\"repository_creator_id\" AS \"mirror__repository_creator_id\", \"mirror\".\"last_updated_at\" AS \"mirror__last_updated_at\", \"mirror\".\"source_repo_path\" AS \"mirror__source_repo_path\", \"mirror\".\"local_repo_path\" AS \"mirror__local_repo_path\", \"mirror\".\"last_message\" AS \"mirror__last_message\", \"mirror\".\"mirror_task_id\" AS \"mirror__mirror_task_id\", \"mirror\".\"push_mirror_created\" AS \"mirror__push_mirror_created\", \"mirror\".\"status\" AS \"mirror__status\", \"mirror\".\"progress\" AS \"mirror__progress\", \"mirror\".\"next_execution_timestamp\" AS \"mirror__next_execution_timestamp\", \"mirror\".\"mirror_priority\" AS \"mirror__mirror_priority\", \"mirror\".\"retry_count\" AS \"mirror__retry_count\", \"mirror\".\"remote_updated_at\" AS \"mirror__remote_updated_at\", \"mirror\".\"current_task_id\" AS \"mirror__current_task_id\", \"mirror\".\"created_at\" AS \"mirror__created_at\", \"mirror\".\"updated_at\" AS \"mirror__updated_at\", \"mirror__repository\".\"id\" AS \"mirror__repository__id\", \"mirror__repository\".\"user_id\" AS \"mirror__repository__user_id\", \"mirror__repository\".\"path\" AS \"mirror__repository__path\", \"mirror__repository\".\"git_path\" AS \"mirror__repository__git_path\", \"mirror__repository\".\"name\" AS \"mirror__repository__name\", \"mirror__repository\".\"nickname\" AS \"mirror__repository__nickname\", \"mirror__repository\".\"description\" AS \"mirror__repository__description\", \"mirror__repository\".\"private\" AS \"mirror__repository__private\", \"mirror__repository\".\"pending_publish\" AS \"mirror__repository__pending_publish\", \"mirror__repository\".\"labels\" AS \"mirror__repository__labels\", \"mirror__repository\".\"license\" AS \"mirror__repository__license\", \"mirror__repository\".\"compliance_status\" AS \"mirror__repository__compliance_status\", \"mirror__repository\".\"commercial_permission\" AS \"mirror__repository__commercial_permission\", \"mirror__repository\".\"readme\" AS \"mirror__repository__readme\", \"mirror__repository\".\"default_branch\" AS \"mirror__repository__default_branch\", \"mirror__repository\".\"likes\" AS \"mirror__repository__likes\", \"mirror__repository\".\"download_count\" AS \"mirror__repository__download_count\", \"mirror__repository\".\"repository_type\" AS \"mirror__repository__repository_type\", \"mirror__repository\".\"http_clone_url\" AS \"mirror__repository__http_clone_url\", \"mirror__repository\".\"ssh_clone_url\" AS \"mirror__repository__ssh_clone_url\", \"mirror__repository\".\"source\" AS \"mirror__repository__source\", \"mirror__repository\".\"sync_status\" AS \"mirror__repository__sync_status\", \"mirror__repository\".\"sensitive_check_status\" AS \"mirror__repository__sensitive_check_status\", \"mirror__repository\".\"ms_path\" AS \"mirror__repository__ms_path\", \"mirror__repository\".\"csg_path\" AS \"mirror__repository__csg_path\", \"mirror__repository\".\"hf_path\" AS \"mirror__repository__hf_path\", \"mirror__repository\".\"github_path\" AS \"mirror__repository__github_path\", \"mirror__repository\".\"lfs_objects_size\" AS \"mirror__repository__lfs_objects_size\", \"mirror__repository\".\"star_count\" AS \"mirror__repository__star_count\", \"mirror__repository\".\"deleted_at\" AS \"mirror__repository__deleted_at\", \"mirror__repository\".\"migrated\" AS \"mirror__repository__migrated\", \"mirror__repository\".\"hashed\" AS \"mirror__repository__hashed\", \"mirror__repository\".\"org_inherit_blocked\" AS \"mirror__repository__org_inherit_blocked\", \"mirror__repository\".\"xnet_enabled\" AS \"mirror__repository__xnet_enabled\", \"mirror__repository\".\"current_xnet_migration_task_id\" AS \"mirror__repository__current_xnet_migration_task_id\", \"mirror__repository\".\"xnet_migration_intent\" AS \"mirror__repository__xnet_migration_intent\", \"mirror__repository\".\"created_at\" AS \"mirror__repository__created_at\", \"mirror__repository\".\"updated_at\" AS \"mirror__repository__updated_at\" FROM \"mirror_tasks\" AS \"mirror_task\" LEFT JOIN \"mirrors\" AS \"mirror\" ON (\"mirror\".\"id\" = \"mirror_task\".\"mirror_id\") LEFT JOIN \"repositories\" AS \"mirror__repository\" ON (\"mirror__repository\".\"id\" = \"mirror\".\"repository_id\") AND \"mirror__repository\".\"deleted_at\" IS NULL WHERE (mirror_task.id = 3)","rows":[["",3,3,null,"queued",0,"",1,"","",123,null,0,false,null,null,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"},3,"","https://github.com/upstream/new.git",0,null,null,null,null,null,26,null,null,null,"upstream/new",null,null,null,false,"queued",null,null,1,null,null,3,{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"},26,1,"ns/new","models_ns/new","new","new",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,"upstream/new",null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"}]],"columns_ref":"mirrorTasksFields_d2acc2c"},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\", \"metadata\".\"id\" AS \"metadata__id\", \"metadata\".\"repository_id\" AS \"metadata__repository_id\", \"metadata\".\"model_params\" AS \"metadata__model_params\", \"metadata\".\"model_params_valid\" AS \"metadata__model_params_valid\", \"metadata\".\"tensor_type\" AS \"metadata__tensor_type\", \"metadata\".\"mini_gpu_memory_gb\" AS \"metadata__mini_gpu_memory_gb\", \"metadata\".\"mini_gpu_finetune_gb\" AS \"metadata__mini_gpu_finetune_gb\", \"metadata\".\"architecture\" AS \"metadata__architecture\", \"metadata\".\"model_type\" AS \"metadata__model_type\", \"metadata\".\"class_name\" AS \"metadata__class_name\", \"metadata\".\"quantizations\" AS \"metadata__quantizations\", \"metadata\".\"model_arch_type\" AS \"metadata__model_arch_type\", \"metadata\".\"pd_recommendation\" AS \"metadata__pd_recommendation\", \"metadata\".\"has_mtp_weights\" AS \"metadata__has_mtp_weights\", \"metadata\".\"num_nextn_predict_layers\" AS \"metadata__num_nextn_predict_layers\", \"metadata\".\"created_at\" AS \"metadata__created_at\", \"metadata\".\"updated_at\" AS \"metadata__updated_at\" FROM \"repositories\" AS \"repository\" LEFT JOIN \"metadata\" AS \"metadata\" ON (\"metadata\".\"repository_id\" = \"repository\".\"id\") WHERE (repository_type = 'model' AND LOWER(path) = LOWER('ns/new')) AND \"repository\".\"deleted_at\" IS NULL LIMIT 1","rows":[[26,1,"ns/new","models_ns/new","new","new",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,"upstream/new",null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.534332Z"},{"time":"2026-11-05T13:58:21.534332Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"repositoriesFields_b0dcaaf"},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (26) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\")","columns_ref":"tagsFields_4660b54"}
]`,
		},
		"TestMirrorRepoStore_CreateMirrorRepoRecordsUpdatesExistingRepoSourceFields": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '7fb90e41-8035-5030-8402-a9efd0a2e788', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[28,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 28, 'user', FALSE, DEFAULT, '639e11b3-5b62-5d2a-b9e9-19e0e0436b5a', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[29,null,{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]]},
{"tx":"begin"},
{"rows":[[29,"ns",28,"user",false,null,"639e11b3-5b62-5d2a-b9e9-19e0e0436b5a",{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/source', 'models_ns/source', 'source', 'source', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, 'main', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[25,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"rows":[[29,"ns",28,"user",false,null,"639e11b3-5b62-5d2a-b9e9-19e0e0436b5a",{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"},28,0,"","ns",null,"",0,"7fb90e41-8035-5030-8402-a9efd0a2e788","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE \"repository\".\"deleted_at\" IS NULL AND (\"repository\".\"id\" = 25) FOR UPDATE","rows":[[25,1,"ns/source","models_ns/source","source","source",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"columns_ref":"repositoriesFields_acc79fa"},
{"sql":"SELECT EXISTS (SELECT \"mirror\".\"id\", \"mirror\".\"interval\", \"mirror\".\"source_url\", \"mirror\".\"mirror_source_id\", \"mirror\".\"username\", \"mirror\".\"access_token\", \"mirror\".\"push_url\", \"mirror\".\"push_username\", \"mirror\".\"push_access_token\", \"mirror\".\"repository_id\", \"mirror\".\"repository_type\", \"mirror\".\"repository_creator_id\", \"mirror\".\"last_updated_at\", \"mirror\".\"source_repo_path\", \"mirror\".\"local_repo_path\", \"mirror\".\"last_message\", \"mirror\".\"mirror_task_id\", \"mirror\".\"push_mirror_created\", \"mirror\".\"status\", \"mirror\".\"progress\", \"mirror\".\"next_execution_timestamp\", \"mirror\".\"mirror_priority\", \"mirror\".\"retry_count\", \"mirror\".\"remote_updated_at\", \"mirror\".\"current_task_id\", \"mirror\".\"created_at\", \"mirror\".\"updated_at\" FROM \"mirrors\" AS \"mirror\" WHERE (repository_id = 25))","columns":["exists"],"rows":[[false]]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET sync_status = 'pending' WHERE (id = 25) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET github_path = 'upstream/source' WHERE (id = 25) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/source.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 25, DEFAULT, DEFAULT, DEFAULT, 'upstream/source', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"columns_ref":"mirrorsFields_e4287d0"},
{"rows":[["",2,null,0,null,null,false,null,null,{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"}]],"sql_ref":"insertMirrorTasks_c1b36b7","columns_ref":"mirrorTasksFields_4a8123b"},
{"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 2 WHERE (\"mirror\".\"id\" = 2)","affected":1},
{"sql":"UPDATE \"mirror_tasks\" AS \"mirror_task\" SET \"repo_job_id\" = 123 WHERE (\"mirror_task\".\"id\" = 2)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\", \"metadata\".\"id\" AS \"metadata__id\", \"metadata\".\"repository_id\" AS \"metadata__repository_id\", \"metadata\".\"model_params\" AS \"metadata__model_params\", \"metadata\".\"model_params_valid\" AS \"metadata__model_params_valid\", \"metadata\".\"tensor_type\" AS \"metadata__tensor_type\", \"metadata\".\"mini_gpu_memory_gb\" AS \"metadata__mini_gpu_memory_gb\", \"metadata\".\"mini_gpu_finetune_gb\" AS \"metadata__mini_gpu_finetune_gb\", \"metadata\".\"architecture\" AS \"metadata__architecture\", \"metadata\".\"model_type\" AS \"metadata__model_type\", \"metadata\".\"class_name\" AS \"metadata__class_name\", \"metadata\".\"quantizations\" AS \"metadata__quantizations\", \"metadata\".\"model_arch_type\" AS \"metadata__model_arch_type\", \"metadata\".\"pd_recommendation\" AS \"metadata__pd_recommendation\", \"metadata\".\"has_mtp_weights\" AS \"metadata__has_mtp_weights\", \"metadata\".\"num_nextn_predict_layers\" AS \"metadata__num_nextn_predict_layers\", \"metadata\".\"created_at\" AS \"metadata__created_at\", \"metadata\".\"updated_at\" AS \"metadata__updated_at\" FROM \"repositories\" AS \"repository\" LEFT JOIN \"metadata\" AS \"metadata\" ON (\"metadata\".\"repository_id\" = \"repository\".\"id\") WHERE (repository_type = 'model' AND LOWER(path) = LOWER('ns/source')) AND \"repository\".\"deleted_at\" IS NULL LIMIT 1","rows":[[25,1,"ns/source","models_ns/source","source","source",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local","pending",0,null,null,null,"upstream/source",null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:21.480765Z"},{"time":"2026-11-05T13:58:21.480765Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"repositoriesFields_b0dcaaf"},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (25) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\")","columns_ref":"tagsFields_4660b54"}
]`,
		},
		"TestMirrorRepoStore_ExistingRepositoryPropagatesJobInsertFailure": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"rows":[],"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"rows":[[7,null,"active",null,"none",null,false,null,{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, 'e35ef07b-1fa4-5864-a716-3647976a0edf', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[7,null,{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 7, 'user', FALSE, DEFAULT, '5addc115-353f-5a6b-b88e-765c95d41125', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[7,"ns",7,"user",false,null,"5addc115-353f-5a6b-b88e-765c95d41125",{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[1,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/rollback', 'models_ns/rollback', 'rollback', 'rollback', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, 'main', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_24577f2"},
{"rows":[[7,"ns",7,"user",false,null,"5addc115-353f-5a6b-b88e-765c95d41125",{"clock_offset_us":3036},{"clock_offset_us":3036},7,0,"","ns",null,"",0,"e35ef07b-1fa4-5864-a716-3647976a0edf","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[1,1,"ns/rollback","models_ns/rollback","rollback","rollback",null,true,false,null,null,"pending_review","custom_terms",null,"main",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE \"repository\".\"deleted_at\" IS NULL AND (\"repository\".\"id\" = 1) FOR UPDATE","columns_ref":"repositoriesFields_acc79fa"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"mirror\".\"id\", \"mirror\".\"interval\", \"mirror\".\"source_url\", \"mirror\".\"mirror_source_id\", \"mirror\".\"username\", \"mirror\".\"access_token\", \"mirror\".\"push_url\", \"mirror\".\"push_username\", \"mirror\".\"push_access_token\", \"mirror\".\"repository_id\", \"mirror\".\"repository_type\", \"mirror\".\"repository_creator_id\", \"mirror\".\"last_updated_at\", \"mirror\".\"source_repo_path\", \"mirror\".\"local_repo_path\", \"mirror\".\"last_message\", \"mirror\".\"mirror_task_id\", \"mirror\".\"push_mirror_created\", \"mirror\".\"status\", \"mirror\".\"progress\", \"mirror\".\"next_execution_timestamp\", \"mirror\".\"mirror_priority\", \"mirror\".\"retry_count\", \"mirror\".\"remote_updated_at\", \"mirror\".\"current_task_id\", \"mirror\".\"created_at\", \"mirror\".\"updated_at\" FROM \"mirrors\" AS \"mirror\" WHERE (repository_id = 1))"},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET sync_status = 'pending' WHERE (id = 1) AND \"repository\".\"deleted_at\" IS NULL"},
{"rows":[[1,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/rollback.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'upstream/rollback', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","columns_ref":"mirrorsFields_e4287d0"},
{"rows":[["",1,null,0,null,null,false,null,null,{"clock_offset_us":3036},{"clock_offset_us":3036}]],"sql":"INSERT INTO \"mirror_tasks\" (\"latest_lfs_scan_commit_id\", \"id\", \"mirror_id\", \"error_message\", \"status\", \"retry_count\", \"payload\", \"priority\", \"before_last_commit_id\", \"after_last_commit_id\", \"repo_job_id\", \"lfs_job_id\", \"progress\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, DEFAULT, 'queued', DEFAULT, '', 1, '', '', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_lfs_scan_commit_id\", \"id\", \"error_message\", \"retry_count\", \"repo_job_id\", \"lfs_job_id\", \"is_urgent\", \"started_at\", \"finished_at\", \"created_at\", \"updated_at\"","columns_ref":"mirrorTasksFields_4a8123b"},
{"affected":1,"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 1 WHERE (\"mirror\".\"id\" = 1)"},
{"tx":"rollback"}
]`,
		},
		"TestMirrorRepoStore_NewRepositoryPropagatesJobInsertFailure": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"rows":[],"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"rows":[[8,null,"active",null,"none",null,false,null,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, 'c236d9a4-ceed-51ae-9866-4183edb0e9f4', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[8,null,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 8, 'user', FALSE, DEFAULT, '0ce4f87b-0c73-52b1-8210-c3ae56e59fd4', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[8,"ns",8,"user",false,null,"0ce4f87b-0c73-52b1-8210-c3ae56e59fd4",{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[2,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'ns/new-rollback', 'models_ns/new-rollback', 'new-rollback', 'new-rollback', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_863b314"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'total', 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"models\" (\"id\", \"repository_id\", \"last_updated_at\", \"base_model\", \"report_url\", \"medium_risk_count\", \"high_risk_count\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, '0001-01-01 00:00:00+00:00', '', '', 0, 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"rows":[[2,null,null,null,null,null,null,null,null,null,null,null,false,null,null,null,null,null,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql":"INSERT INTO \"mirrors\" (\"id\", \"interval\", \"source_url\", \"mirror_source_id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_id\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"source_repo_path\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"status\", \"progress\", \"next_execution_timestamp\", \"mirror_priority\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'https://github.com/upstream/new-rollback.git', 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT, 'upstream/new-rollback', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'queued', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"username\", \"access_token\", \"push_url\", \"push_username\", \"push_access_token\", \"repository_type\", \"repository_creator_id\", \"last_updated_at\", \"local_repo_path\", \"last_message\", \"mirror_task_id\", \"push_mirror_created\", \"progress\", \"next_execution_timestamp\", \"retry_count\", \"remote_updated_at\", \"current_task_id\", \"created_at\", \"updated_at\"","columns_ref":"mirrorsFields_e4287d0"},
{"rows":[["",2,null,0,null,null,false,null,null,{"clock_offset_us":4723},{"clock_offset_us":4723}]],"sql_ref":"insertMirrorTasks_c1b36b7","columns_ref":"mirrorTasksFields_4a8123b"},
{"affected":1,"sql":"UPDATE \"mirrors\" AS \"mirror\" SET \"current_task_id\" = 2 WHERE (\"mirror\".\"id\" = 2)"},
{"tx":"rollback"}
]`,
		},
	},
})

// TestMirrorCaptureRequiresBusinessTransaction checks enqueue ownership independently from mirror payload validation.
func TestMirrorCaptureRequiresBusinessTransaction(t *testing.T) {
	t.Parallel()
	testutil.CheckSQLMockTransactionCapture(t, func(core *bun.DB) testutil.SQLMockTransactionCapture {
		jobs := &fakeMirrorJobClient{db: &database.DB{Operator: database.Operator{Core: core}, BunDB: core}}
		return testutil.SQLMockTransactionCapture{
			Insert: func(ctx context.Context, tx *sql.Tx) error {
				_, err := jobs.InsertMirrorRepoJobTx(ctx, tx, database.MirrorJobInput{})
				return err
			},
			Count: func() int { return len(jobs.inputs) },
		}
	})
}
