package database

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/common/types"
)

func TestSandboxImageRefPersistence(t *testing.T) {
	ctx := t.Context()
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if strings.Contains(actual, "UPDATE \"deploy_tasks\"") && strings.Contains(actual, "sandbox_image_ref") {
			return errors.New("status write changed the immutable image")
		}
		return sqlmock.QueryMatcherRegexp.Match(expected, actual)
	})
	raw, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	db := bun.NewDB(raw, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	store := NewDeployTaskStoreWithDB(&DB{Operator: Operator{Core: db}})
	const image = "registry.example.org/ns/run@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	task := &DeployTask{DeployID: 71, TaskType: common.TaskTypeDeploy, SandboxImageRef: image, Deploy: &Deploy{ID: 71, Type: types.SandboxType}}
	mock.ExpectQuery(`INSERT INTO "deploy_tasks" .*"sandbox_image_ref".*'` + image + `'.*RETURNING`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(43))
	require.NoError(t, insertDeployTask(ctx, db, task))
	require.Equal(t, int64(43), task.ID)
	data, err := json.Marshal(task)
	require.NoError(t, err)
	require.NotContains(t, string(data), image)

	const read = `SELECT .*"status", .*"sandbox_image_ref" FROM "deploy_tasks".*id = 43 AND deploy_id = 71.*FOR UPDATE`
	task.SandboxImageRef = "transient value"
	mock.ExpectQuery(read).WillReturnRows(sqlmock.NewRows([]string{"status", "sandbox_image_ref"}).AddRow(common.Pending, image))
	status, err := lockDispatchTask(ctx, db, task)
	require.NoError(t, err)
	require.Equal(t, common.Pending, status)
	require.Equal(t, image, task.SandboxImageRef)

	task.Status = common.TaskStatusDeploying
	task.Message = "assigned"
	mock.ExpectExec(`UPDATE "deploy_tasks".*SET .*"message" = 'assigned'`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.UpdateDeployTask(ctx, task))

	task.Status = common.TaskStatusDeployFailed
	task.Deploy.Status = common.DeployFailed
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "deploys".*WHERE .*image_id = '` + image + `'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "deploy_tasks".*WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, store.UpdateInTx(ctx, []string{"status"}, []string{"status", "message"}, task.Deploy, task))

	mock.ExpectQuery(read).WillReturnRows(sqlmock.NewRows([]string{"status", "sandbox_image_ref"}).AddRow(common.Pending, nil))
	_, err = lockDispatchTask(ctx, db, task)
	require.NoError(t, err)
	require.Empty(t, task.SandboxImageRef)
	require.NoError(t, mock.ExpectationsWereMet())
}
