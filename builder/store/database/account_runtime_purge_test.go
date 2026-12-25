package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestPurgeExpiredRuntimes(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"not due", "runner failure", "success"} {
		t.Run(scenario, func(t *testing.T) {
			core, mock := testutil.NewMockBunDB(t)
			store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core}).(*database.UserStoreImpl)
			user := database.User{ID: 8, UUID: "personal"}
			empty := func() *sqlmock.Rows { return sqlmock.NewRows([]string{"id"}) }

			mock.ExpectQuery(`SELECT EXISTS .*FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours`).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(scenario != "not due"))

			if scenario != "not due" {
				flowQuery := `FROM "argo_workflows".*id > 0 AND user_uuid = 'personal' AND task_type = 'dataflow'`
				mock.ExpectQuery(flowQuery).WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "task_id"}).AddRow(21, "cluster", "df-done"))
				if scenario != "runner failure" {
					mock.ExpectBegin()
					mock.ExpectQuery(`FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours.*FOR UPDATE`).
						WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(8))
					mock.ExpectExec(`DELETE FROM "argo_workflows".*id = 21`).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectCommit()
				}
				mock.ExpectQuery(`FROM "argo_workflows".*id > 21 AND user_uuid = 'personal' AND task_type = 'dataflow'`).WillReturnRows(empty())

				deployQuery := `FROM "deploys".*id > 0 AND user_uuid = 'personal'`
				if scenario == "runner failure" {
					mock.ExpectQuery(deployQuery).WillReturnRows(empty())
				} else {
					mock.ExpectQuery(deployQuery).WillReturnRows(
						sqlmock.NewRows([]string{"id", "user_uuid", "svc_name", "cluster_id", "type", "runtime_framework"}).
							AddRow(35, "personal", "service", "cluster", types.InferenceType, ""),
					)
					mock.ExpectBegin()
					mock.ExpectQuery(`FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours.*FOR UPDATE`).
						WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(8))
					mock.ExpectQuery(`FROM "agent_allocations".*deploy_id = 35.*FOR UPDATE`).WillReturnRows(empty())
					mock.ExpectExec(`UPDATE "agent_allocations".*deploy_id = NULL.*deploy_id = 35`).WillReturnResult(sqlmock.NewResult(0, 0))
					mock.ExpectExec(`UPDATE "user_resources".*deploy_id = 0.*deploy_id = 35 AND user_uid = 'personal'`).WillReturnResult(sqlmock.NewResult(0, 0))
					for _, table := range []string{"deploy_logs", "deploy_benchmark_tasks", "deploy_tasks", "deploys"} {
						mock.ExpectExec(`DELETE FROM "` + table + `".*35`).WillReturnResult(sqlmock.NewResult(0, 1))
					}
					mock.ExpectCommit()
					mock.ExpectQuery(`FROM "deploys".*id > 35 AND user_uuid = 'personal'`).WillReturnRows(empty())
				}
			}

			var calls []int64
			outage := errors.New("runner unavailable")
			err := store.PurgeExpiredRuntimes(t.Context(), user, 7, func(ctx context.Context, target types.ResourceStopTarget) error {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), 30*time.Second)
				calls = append(calls, target.ResourceID)
				if scenario == "runner failure" {
					return outage
				}
				return nil
			})
			switch scenario {
			case "not due":
				require.Error(t, err)
				require.Empty(t, calls)
			case "runner failure":
				require.ErrorIs(t, err, outage)
				require.Equal(t, []int64{21}, calls)
			default:
				require.NoError(t, err)
				require.Equal(t, []int64{21, 35}, calls)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPurgeExpiredRuntimes_StopsBeforeDeploys(t *testing.T) {
	t.Parallel()
	t.Run("nil remover", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t)
		store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core}).(*database.UserStoreImpl)
		err := store.PurgeExpiredRuntimes(t.Context(), database.User{ID: 8, UUID: "personal"}, 7, nil)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not due during dataflow cleanup skips deploys", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t)
		store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core}).(*database.UserStoreImpl)
		user := database.User{ID: 8, UUID: "personal"}

		mock.ExpectQuery(`SELECT EXISTS .*FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "argo_workflows".*id > 0 AND user_uuid = 'personal' AND task_type = 'dataflow'`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "task_id"}).AddRow(21, "cluster", "df-done"))
		mock.ExpectBegin()
		mock.ExpectQuery(`FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours.*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		var calls []types.ResourceStopTarget
		err := store.PurgeExpiredRuntimes(t.Context(), user, 7, func(_ context.Context, target types.ResourceStopTarget) error {
			calls = append(calls, target)
			return nil
		})
		require.Error(t, err)
		require.Len(t, calls, 1)
		require.Equal(t, "workflow", calls[0].Kind)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("canceled context during dataflow cleanup skips deploys", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t)
		store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core}).(*database.UserStoreImpl)
		user := database.User{ID: 8, UUID: "personal"}

		mock.ExpectQuery(`SELECT EXISTS .*FROM "users".*id = 8 AND uuid = 'personal'.*login_frozen.*168 hours`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "argo_workflows".*id > 0 AND user_uuid = 'personal' AND task_type = 'dataflow'`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "cluster_id", "task_id"}).AddRow(21, "cluster", "df-done"))

		ctx, cancel := context.WithCancel(t.Context())
		var calls []types.ResourceStopTarget
		err := store.PurgeExpiredRuntimes(ctx, user, 7, func(_ context.Context, target types.ResourceStopTarget) error {
			calls = append(calls, target)
			cancel()
			return context.Canceled
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, calls, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestResourceStopOperatorSelfClosure(t *testing.T) {
	t.Parallel()
	store := database.NewResourceStopStore(nil)
	operator, err := store.StopOperator(t.Context(), &database.ResourceStopRequest{
		StatusID: 0,
		Target:   types.ResourceStopTarget{Kind: "deploy", ResourceID: 1, UserUUID: "closing-user"},
	})
	require.NoError(t, err)
	require.Equal(t, "closing-user", operator)
}
