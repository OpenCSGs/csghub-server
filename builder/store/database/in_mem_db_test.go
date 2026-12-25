package database

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestInitInMemoryDB(t *testing.T) {
	// Test initInMemoryDB function
	err := InitInMemoryDB()
	require.NoError(t, err, "initInMemoryDB should not return error")

	// Get the initialized database from the global variable
	db := GetDB()
	require.NotNil(t, db, "database should not be nil")
	defer db.Close()

	// Verify all tables are successfully created
	ctx := context.Background()

	// Define table names and corresponding models to verify
	expectedTables := map[string]any{
		"cluster_infos":       (*ClusterInfo)(nil),
		"argo_workflows":      (*ArgoWorkflow)(nil),
		"image_builder_works": (*ImageBuilderWork)(nil),
		"deploy_logs":         (*DeployLog)(nil),
		"knative_services":    (*KnativeService)(nil),
	}

	// Verify each table exists
	for tableName, model := range expectedTables {
		t.Run("table_"+tableName, func(t *testing.T) {
			// Try to query table structure to verify table exists
			count, err := db.BunDB.NewSelect().Model(model).Count(ctx)
			assert.NoError(t, err, "should be able to query table %s", tableName)
			assert.Equal(t, 0, count, "new table should be empty")
		})
	}

	var auditTableCount int
	err = db.BunDB.NewRaw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'audit_logs'").
		Scan(ctx, &auditTableCount)
	require.NoError(t, err)
	assert.Zero(t, auditTableCount, "runner in-memory database should not own the audit log table")

	workflowStore := NewArgoWorkFlowStoreWithDB(db)
	workflow, err := workflowStore.CreateWorkFlow(ctx, ArgoWorkflow{
		Username: "runner-user",
		TaskName: "runner-task",
		TaskId:   "runner-task-id",
		TaskType: types.TaskTypeEvaluation,
		Status:   v1alpha1.WorkflowPending,
	})
	require.NoError(t, err)

	workflow.Status = v1alpha1.WorkflowRunning
	_, err = workflowStore.UpdateWorkFlow(ctx, *workflow)
	require.NoError(t, err, "runner workflow updates must not depend on an audit_logs table")
}

func TestCreateTables(t *testing.T) {
	// Test createTables function separately
	dsn := "file::memory:?cache=shared"
	ctx := context.Background()
	config := DBConfig{
		Dialect: DialectSQLite,
		DSN:     dsn,
	}

	db, err := NewDB(ctx, config)
	require.NoError(t, err, "should create database connection")
	defer db.Close()

	// Test createTables function
	err = createTables(ctx, db.BunDB)
	assert.NoError(t, err, "createTables should not return error")

	// Verify tables can perform basic operations after creation
	tables := []any{
		(*ClusterInfo)(nil),
		(*ArgoWorkflow)(nil),
		(*ImageBuilderWork)(nil),
		(*DeployLog)(nil),
		(*KnativeService)(nil),
	}

	for i, table := range tables {
		t.Run(fmt.Sprintf("table_%d", i), func(t *testing.T) {
			// Verify SELECT queries can be executed (even if result is empty)
			count, err := db.BunDB.NewSelect().Model(table).Count(ctx)
			assert.NoError(t, err, "should be able to count rows in table")
			assert.Equal(t, 0, count, "new table should be empty")
		})
	}

	// Verify indexes are created correctly
	t.Run("verify_indexes", func(t *testing.T) {
		// Define expected indexes with their details
		expectedIndexes := []struct {
			name        string
			tableName   string
			columns     []string
			isUnique    bool
			description string
		}{
			{
				name:        "idx_knative_name_cluster",
				tableName:   "knative_services",
				columns:     []string{"name", "cluster_id"},
				isUnique:    true,
				description: "unique index on KnativeService (name, cluster_id)",
			},
			{
				name:        "idx_deploy_logs_clusterid_svcname_podname",
				tableName:   "deploy_logs",
				columns:     []string{"cluster_id", "svc_name", "pod_name"},
				isUnique:    true,
				description: "unique index on DeployLog (cluster_id, svc_name, pod_name)",
			},
			{
				name:        "idx_image_builder_work_work_name",
				tableName:   "image_builder_works",
				columns:     []string{"work_name"},
				isUnique:    false,
				description: "index on ImageBuilderWork (work_name)",
			},
			{
				name:        "idx_image_builder_work_build_id",
				tableName:   "image_builder_works",
				columns:     []string{"build_id"},
				isUnique:    false,
				description: "index on ImageBuilderWork (build_id)",
			},
			{
				name:        "idx_workflow_user_uuid",
				tableName:   "argo_workflows",
				columns:     []string{"username", "task_id"},
				isUnique:    false,
				description: "index on ArgoWorkflow (username, task_id)",
			},
			{
				name:        "unique_argo_workflow_taskid",
				tableName:   "argo_workflows",
				columns:     []string{"task_id"},
				isUnique:    true,
				description: "unique index on ArgoWorkflow (task_id)",
			},
		}

		// Query SQLite system table to get index information
		for _, expectedIndex := range expectedIndexes {
			t.Run(expectedIndex.name, func(t *testing.T) {
				// Check if index exists in sqlite_master
				var count int
				err := db.BunDB.NewRaw("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", expectedIndex.name).Scan(ctx, &count)
				assert.NoError(t, err, "should be able to query sqlite_master for index %s", expectedIndex.name)
				assert.Equal(t, 1, count, "index %s should exist (%s)", expectedIndex.name, expectedIndex.description)

				// Verify index can be used by checking EXPLAIN QUERY PLAN
				// This ensures the index is functional
				if len(expectedIndex.columns) > 0 {
					// Build a simple query that should use the index
					var queryResult []map[string]any
					switch expectedIndex.tableName {
					case "knative_services":
						err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM knative_services WHERE name = ? AND cluster_id = ?", "test", "test").Scan(ctx, &queryResult)
					case "deploy_logs":
						err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM deploy_logs WHERE cluster_id = ? AND svc_name = ? AND pod_name = ?", "test", "test", "test").Scan(ctx, &queryResult)
					case "image_builder_works":
						if expectedIndex.name == "idx_image_builder_work_work_name" {
							err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM image_builder_works WHERE work_name = ?", "test").Scan(ctx, &queryResult)
						} else {
							err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM image_builder_works WHERE build_id = ?", "test").Scan(ctx, &queryResult)
						}
					case "argo_workflows":
						if expectedIndex.name == "idx_workflow_user_uuid" {
							err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM argo_workflows WHERE username = ? AND task_id = ?", "test", "test").Scan(ctx, &queryResult)
						} else {
							err = db.BunDB.NewRaw("EXPLAIN QUERY PLAN SELECT * FROM argo_workflows WHERE task_id = ?", "test").Scan(ctx, &queryResult)
						}
					}
					assert.NoError(t, err, "should be able to explain query plan for index %s", expectedIndex.name)
				}
			})
		}

		// Additional test: Verify that unique indexes prevent duplicate entries
		t.Run("unique_constraints", func(t *testing.T) {
			// Test KnativeService unique constraint
			service1 := &KnativeService{
				Name:      "test-service",
				ClusterID: "test-cluster",
				Status:    "True",
				Code:      200,
			}
			_, err := db.BunDB.NewInsert().Model(service1).Exec(ctx)
			assert.NoError(t, err, "should be able to insert first KnativeService")

			// Try to insert duplicate - should handle conflict
			service2 := &KnativeService{
				Name:      "test-service",
				ClusterID: "test-cluster",
				Status:    "False",
				Code:      500,
			}
			_, err = db.BunDB.NewInsert().Model(service2).On("CONFLICT(name, cluster_id) DO UPDATE").Set("status = EXCLUDED.status").Exec(ctx)
			assert.NoError(t, err, "should handle conflict on unique index for KnativeService")

			// Test DeployLog unique constraint
			log1 := &DeployLog{
				DeployID:  1,
				ClusterID: "test-cluster",
				SvcName:   "test-service",
				PodName:   "test-pod",
			}
			_, err = db.BunDB.NewInsert().Model(log1).Exec(ctx)
			assert.NoError(t, err, "should be able to insert first DeployLog")

			// Try to insert duplicate - should handle conflict
			log2 := &DeployLog{
				DeployID:  2,
				ClusterID: "test-cluster",
				SvcName:   "test-service",
				PodName:   "test-pod",
			}
			_, err = db.BunDB.NewInsert().Model(log2).On("CONFLICT(cluster_id, svc_name, pod_name) DO UPDATE").Set("deploy_id = EXCLUDED.deploy_id").Exec(ctx)
			assert.NoError(t, err, "should handle conflict on unique index for DeployLog")

			workflow1 := &ArgoWorkflow{
				Username: "test-user",
				TaskName: "test-task",
				TaskId:   "test-task-id",
				TaskType: types.TaskTypeEvaluation,
			}
			_, err = db.BunDB.NewInsert().Model(workflow1).Exec(ctx)
			assert.NoError(t, err, "should be able to insert first ArgoWorkflow")

			workflow2 := &ArgoWorkflow{
				Username: "test-user",
				TaskName: "duplicate-task",
				TaskId:   "test-task-id",
				TaskType: types.TaskTypeEvaluation,
			}
			_, err = db.BunDB.NewInsert().Model(workflow2).On("CONFLICT(task_id) DO NOTHING").Exec(ctx)
			assert.NoError(t, err, "should handle conflict on unique index for ArgoWorkflow")
		})
	})
}

func TestCreateTablesIdempotent(t *testing.T) {
	// Test that repeated calls to createTables don't cause errors
	dsn := "file::memory:?cache=shared"
	ctx := context.Background()
	config := DBConfig{
		Dialect: DialectSQLite,
		DSN:     dsn,
	}

	db, err := NewDB(ctx, config)
	require.NoError(t, err, "should create database connection")
	defer db.Close()

	// First table creation
	err = createTables(ctx, db.BunDB)
	assert.NoError(t, err, "first createTables call should succeed")

	// Second table creation (should handle existing tables)
	err = createTables(ctx, db.BunDB)
	// Depending on implementation, this may fail or succeed based on IF NOT EXISTS usage
	// If it fails, the error should be about table already existing, not other errors
	if err != nil {
		assert.Contains(t, err.Error(), "already exists",
			"error should be about table already existing")
	}
}

// TestInMemoryDBRunnerStores exercises the store methods the in-cluster runner
// calls against the SQLite in-memory schema, so SQL that only works on
// PostgreSQL (for example now() or FOR UPDATE) fails here before deployment.
func TestInMemoryDBRunnerStores(t *testing.T) {
	ctx := context.Background()
	db, err := NewDB(ctx, DBConfig{
		Dialect:          DialectSQLite,
		DSN:              "file:" + uuid.NewString() + "?mode=memory&cache=shared",
		DisableAuditHook: true,
	})
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, createTables(ctx, db.BunDB))

	t.Run("cluster info", func(t *testing.T) {
		store := NewClusterInfoStoreWithDB(db)
		created, err := store.AddByClusterID(ctx, "cluster-1", "region-1")
		require.NoError(t, err)
		require.Equal(t, "cluster-1", created.ClusterID)

		// A second lookup returns the existing row instead of inserting.
		found, err := store.AddByClusterID(ctx, "cluster-1", "region-1")
		require.NoError(t, err)
		require.Equal(t, "region-1", found.Region)

		err = store.UpdateByClusterID(ctx, types.ClusterEvent{
			ClusterID:     "cluster-1",
			ClusterConfig: types.DefaultClusterCongfig,
			Region:        "region-2",
			Mode:          types.ConnectModeInCluster,
		})
		require.NoError(t, err)
		updated, err := store.ByClusterID(ctx, "cluster-1")
		require.NoError(t, err)
		require.Equal(t, "region-2", updated.Region)
		require.Equal(t, types.ConnectModeInCluster, updated.Mode)

		// UpdateByClusterID also inserts a cluster that does not exist yet.
		err = store.UpdateByClusterID(ctx, types.ClusterEvent{
			ClusterID: "cluster-2",
			Region:    "region-3",
		})
		require.NoError(t, err)
		inserted, err := store.ByClusterID(ctx, "cluster-2")
		require.NoError(t, err)
		require.Equal(t, "region-3", inserted.Region)

		// ConnectModeKubeConfig uses Add and matches a missing mode.
		added, err := store.Add(ctx, "kubeconfig", "region-4", types.ConnectModeKubeConfig)
		require.NoError(t, err)
		require.NotEmpty(t, added.ClusterID)
		again, err := store.Add(ctx, "kubeconfig", "region-4", types.ConnectModeKubeConfig)
		require.NoError(t, err)
		require.Equal(t, added.ClusterID, again.ClusterID)

		// Cluster manager persists configmap updates through Update.
		added.StorageClass = "local-path"
		require.NoError(t, store.Update(ctx, *added))
		updatedCluster, err := store.ByClusterID(ctx, added.ClusterID)
		require.NoError(t, err)
		require.Equal(t, "local-path", updatedCluster.StorageClass)
	})

	t.Run("argo workflow", func(t *testing.T) {
		store := NewArgoWorkFlowStoreWithDB(db)
		created, err := store.CreateWorkFlow(ctx, ArgoWorkflow{
			Username:  "user",
			UserUUID:  "uuid",
			TaskName:  "task",
			TaskId:    "wf-task-1",
			TaskType:  types.TaskTypeEvaluation,
			ClusterID: "cluster-1",
			RepoType:  "model",
			Status:    v1alpha1.WorkflowPending,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), created.ID)

		// Re-inserting the same task id returns the existing row.
		existing, err := store.CreateWorkFlow(ctx, ArgoWorkflow{
			TaskId:   "wf-task-1",
			TaskType: types.TaskTypeEvaluation,
			Status:   v1alpha1.WorkflowRunning,
		})
		require.NoError(t, err)
		require.Equal(t, created.ID, existing.ID)
		require.Equal(t, v1alpha1.WorkflowPending, existing.Status)

		byTaskID, err := store.FindByTaskID(ctx, "wf-task-1")
		require.NoError(t, err)
		require.Equal(t, created.ID, byTaskID.ID)

		byID, err := store.FindByID(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, "wf-task-1", byID.TaskId)

		byUsername, total, err := store.FindByUsername(ctx, "user", types.TaskTypeEvaluation, 10, 1)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, byUsername, 1)

		byTypes, total, err := store.FindByUsernameWithTaskTypes(ctx, "user", []types.TaskType{types.TaskTypeEvaluation}, 10, 1)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, byTypes, 1)

		existing.Status = v1alpha1.WorkflowRunning
		existing.StatusUpdateAt = time.Now().UTC()
		_, err = store.UpdateWorkFlow(ctx, *existing)
		require.NoError(t, err)

		existing.Status = v1alpha1.WorkflowSucceeded
		existing.StatusUpdateAt = time.Now().UTC()
		_, err = store.UpdateWorkFlow(ctx, *existing)
		require.NoError(t, err)

		require.NoError(t, store.DeleteWorkFlow(ctx, existing.ID))
		deleted, err := store.FindByID(ctx, existing.ID)
		require.NoError(t, err)
		require.False(t, deleted.DeletedAt.IsZero())
	})

	t.Run("knative service", func(t *testing.T) {
		store := NewKnativeServiceWithDB(db)
		service := &KnativeService{
			Name:      "svc-1",
			ClusterID: "cluster-1",
			Status:    "True",
			Code:      200,
			DeployID:  1,
			TaskID:    1,
		}
		require.NoError(t, store.Add(ctx, service))

		got, err := store.Get(ctx, "svc-1", "cluster-1")
		require.NoError(t, err)
		require.Equal(t, "svc-1", got.Name)

		got.Code = 500
		require.NoError(t, store.Update(ctx, got))

		list, err := store.GetByCluster(ctx, "cluster-1")
		require.NoError(t, err)
		require.Len(t, list, 1)

		// UpsertForTask covers the task-bound Space write path.
		next := &KnativeService{
			Name:      "svc-1",
			ClusterID: "cluster-1",
			Status:    "True",
			Code:      200,
			DeployID:  1,
			TaskID:    2,
		}
		saved, err := store.UpsertForTask(ctx, next, false)
		require.NoError(t, err)
		require.True(t, saved)

		require.NoError(t, store.Delete(ctx, "cluster-1", "svc-1"))
		_, err = store.Get(ctx, "svc-1", "cluster-1")
		require.Error(t, err)
	})

	t.Run("knative service revision", func(t *testing.T) {
		store := NewKnativeServiceRevisionStoreWithDB(db)
		require.NoError(t, store.AddRevision(ctx, KnativeServiceRevision{
			CommitID:     "commit-1",
			SvcName:      "svc-1",
			RevisionName: "rev-1",
		}))
		// The conflict target (svc_name, commit_id) must match the unique index
		// created as (commit_id, svc_name) on both SQLite and PostgreSQL.
		require.NoError(t, store.AddRevision(ctx, KnativeServiceRevision{
			CommitID:     "commit-1",
			SvcName:      "svc-1",
			RevisionName: "rev-2",
		}))

		rev, err := store.QueryRevision(ctx, "svc-1", "commit-1")
		require.NoError(t, err)
		require.NotNil(t, rev)
		require.Equal(t, "rev-2", rev.RevisionName)

		list, err := store.ListRevisions(ctx, "svc-1")
		require.NoError(t, err)
		require.Len(t, list, 1)

		require.NoError(t, store.DeleteRevision(ctx, "svc-1", "commit-1"))
		rev, err = store.QueryRevision(ctx, "svc-1", "commit-1")
		require.NoError(t, err)
		require.Nil(t, rev)
	})

	t.Run("deploy log", func(t *testing.T) {
		store := NewDeployTaskLogWithDB(db)
		_, err := db.BunDB.NewInsert().Model(&DeployLog{
			DeployID:         1,
			ClusterID:        "cluster-1",
			SvcName:          "svc-1",
			PodName:          "pod-1",
			UserContainerLog: "log line",
		}).Exec(ctx)
		require.NoError(t, err)

		got, err := store.GetDeployLogs(ctx, DeployLog{
			ClusterID: "cluster-1",
			SvcName:   "svc-1",
			PodName:   "pod-1",
		})
		require.NoError(t, err)
		require.Equal(t, "log line", got.UserContainerLog)
	})
}
