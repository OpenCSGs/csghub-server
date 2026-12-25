package database_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
)

func TestKnativeServiceStoreUpsertForTask(t *testing.T) {
	ctx := t.Context()
	defer config.SetGlobalTimeZone(config.GetGlobalTimeZone())
	db, err := database.NewDB(ctx, database.DBConfig{Dialect: database.DialectSQLite, DSN: "file:" + uuid.NewString() + "?mode=memory&cache=shared", DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Core.NewCreateTable().Model((*database.KnativeService)(nil)).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewCreateIndex().Model((*database.KnativeService)(nil)).Index("unique_service").Column("name", "cluster_id").Unique().Exec(ctx)
	require.NoError(t, err)
	store := database.NewKnativeServiceWithDB(db)
	svc := database.KnativeService{Name: "app", ClusterID: "test", DeployID: 1, TaskID: 10, Code: common.Running}
	save := func(next database.KnativeService, placeholder, want bool) {
		t.Helper()
		saved, err := store.UpsertForTask(ctx, &next, placeholder)
		require.NoError(t, err)
		require.Equal(t, want, saved)
	}
	save(svc, false, true)
	// Pause a callback after reading the old row, then advance the task on
	// a second write before the callback gets a chance to persist.
	old, err := store.Get(ctx, svc.Name, svc.ClusterID)
	require.NoError(t, err)
	svc.TaskID++
	svc.Code = common.Deploying
	save(svc, true, true)
	save(*old, false, false)
	save(*old, true, false)
	svc.Code = common.Running
	save(svc, false, true)
	svc.Code = common.Deploying
	save(svc, true, false)
	foreign := svc
	foreign.DeployID++
	foreign.TaskID++
	save(foreign, false, false)
	current, err := store.Get(ctx, svc.Name, svc.ClusterID)
	require.NoError(t, err)
	require.Equal(t, old.ID, current.ID)
	require.Equal(t, svc.TaskID, current.TaskID)
	require.Equal(t, common.Running, current.Code)
	svc.TaskID = 0
	_, err = store.UpsertForTask(ctx, &svc, false)
	require.Error(t, err)
}
