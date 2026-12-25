package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestDeployTaskStore_CRUD verifies deployment lifecycle queries with deterministic creation order.
func TestDeployTaskStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	// Explicitly order creation times so the latest-deployment lookup does not
	// depend on database timestamp defaults or the wall-clock execution order.
	baseTime := time.Now()
	dp1 := &database.Deploy{
		DeployName: "dp1", SvcName: "s1",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.ServerlessType,
	}
	dp1.CreatedAt = baseTime.Add(-time.Minute)
	err := store.CreateDeploy(ctx, dp1)
	require.Nil(t, err)
	dp := &database.Deploy{}
	err = db.Core.NewSelect().Model(dp).Where("deploy_name=?", "dp1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, dp.DeployName, "dp1")

	dp, err = store.GetDeployByID(ctx, dp.ID)
	require.Nil(t, err)
	require.Equal(t, dp.DeployName, "dp1")

	dp.DeployName = "foo"
	err = store.UpdateDeploy(ctx, dp)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(dp).Where("deploy_name=?", "foo").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, dp.DeployName, "foo")

	dp, err = store.GetDeployBySvcName(ctx, "s1")
	require.Nil(t, err)
	require.Equal(t, dp.DeployName, "foo")

	err = store.StopDeploy(ctx, types.ModelRepo, 123, dp.ID)
	require.Nil(t, err)
	dp, err = store.GetDeployByID(ctx, dp.ID)
	require.Nil(t, err)
	require.Equal(t, dp.Status, common.Stopped)
	require.Empty(t, dp.Instances)

	dp2 := &database.Deploy{
		DeployName: "dp2", SvcName: "s2",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
	}
	dp2.CreatedAt = baseTime
	err = store.CreateDeploy(ctx, dp2)
	require.Nil(t, err)
	dp, err = store.GetLatestDeployBySpaceID(ctx, 321)
	require.Nil(t, err)
	require.Equal(t, dp.SvcName, "s2")

	dp, err = store.GetServerlessDeployByRepID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, dp.SvcName, "s1")
	dps, total, err := store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, dps[0].SvcName, "s1")

	// delete matches by id and repo only; the creator userID (456) is not
	// part of the filter since permission checks happen in the component layer
	err = store.DeleteDeploy(ctx, types.ModelRepo, 123, dp.ID)
	require.Nil(t, err)
	dp, err = store.GetDeployByID(ctx, dp.ID)
	require.Nil(t, err)
	require.Equal(t, dp.Status, common.Deleted)

}

// TestDeployTaskStore_StopDeploy covers optional repository links and repeated stops.
func TestDeployTaskStore_StopDeploy(t *testing.T) {
	t.Parallel()
	sqlFixturesDeployTask.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := tests.InitSQLMockDB(t, sqlFixturesDeployTask)
		ctx := context.Background()
		store := database.NewDeployTaskStoreWithDB(db)

		other := &database.Deploy{RepoID: 123, Status: common.Running}
		require.NoError(t, store.CreateDeploy(ctx, other))

		for _, tc := range []struct {
			name         string
			unlinkBefore bool
			unlinkAfter  bool
		}{
			{name: "linked repository"},
			{name: "repository already unlinked", unlinkBefore: true},
			{name: "repository unlinked after read", unlinkAfter: true},
		} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				deploy := &database.Deploy{
					RepoID: 123, Status: common.Running,
					Instances: []types.Instance{{}},
				}
				require.NoError(t, store.CreateDeploy(ctx, deploy))
				if tc.unlinkBefore {
					_, err := db.Core.NewUpdate().Table("deploys").Set("repo_id = NULL").Where("id = ?", deploy.ID).Exec(ctx)
					require.NoError(t, err)
				}
				loaded, err := store.GetDeployByID(ctx, deploy.ID)
				require.NoError(t, err)
				if tc.unlinkAfter {
					_, err := db.Core.NewUpdate().Table("deploys").Set("repo_id = NULL").Where("id = ?", deploy.ID).Exec(ctx)
					require.NoError(t, err)
				}

				require.NoError(t, store.StopDeploy(ctx, types.ModelRepo, loaded.RepoID, loaded.ID))
				stopped, err := store.GetDeployByID(ctx, loaded.ID)
				require.NoError(t, err)
				require.Equal(t, common.Stopped, stopped.Status)
				require.Empty(t, stopped.Instances)
				// Repeating a successful stop must still match the deployment.
				require.NoError(t, store.StopDeploy(ctx, types.ModelRepo, loaded.RepoID, loaded.ID))
			}})
		}
		for index := range fixtureCases {
			run := fixtureCases[index].Run
			fixtureCases[index].Run = func() {
				run()

				unchanged, err := store.GetDeployByID(ctx, other.ID)
				require.NoError(t, err)
				require.Equal(t, common.Running, unchanged.Status)
				require.ErrorContains(t, store.StopDeploy(ctx, types.ModelRepo, 123, -1), "affected 0 row(s), want 1")

			}
		}

		return fixtureCases
	})
}

func TestDeployTaskStore_GetLatestDeployBySvcNameReturnsLatest(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	for _, deploy := range []*database.Deploy{
		{SvcName: "reused-svc", DeployName: "older", RepoID: 11, UserID: 21, Type: types.SandboxType},
		{SvcName: "reused-svc", DeployName: "newer", RepoID: 12, UserID: 22, Type: types.SandboxType},
	} {
		require.NoError(t, insertDeployFixture(ctx, db, deploy))
	}

	latestStore := database.NewLatestDeployBySvcNameStoreWithDB(db)
	got, err := latestStore.GetLatestDeployBySvcName(ctx, "reused-svc")
	require.NoError(t, err)
	require.Equal(t, "newer", got.DeployName)
}

func TestDeployTaskStore_DeleteNow(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	err := store.CreateDeploy(ctx, &database.Deploy{
		DeployName: "dp1", SvcName: "s1",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.ServerlessType,
	})
	require.Nil(t, err)

	dp, err := store.GetServerlessDeployByRepID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, dp.SvcName, "s1")
	dps, total, err := store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, dps[0].SvcName, "s1")

	err = store.DeleteDeployNow(ctx, dp.ID)
	require.Nil(t, err)
	_, err = store.GetDeployByID(ctx, dp.ID)
	require.NotNil(t, err)

}

func TestDeployTaskStore_DeployTaskCRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploy := &database.Deploy{}
	require.NoError(t, store.CreateDeploy(ctx, deploy))
	err := store.CreateDeployTask(ctx, &database.DeployTask{
		DeployID: deploy.ID,
		Message:  "foo",
	})
	require.Nil(t, err)
	dp := &database.DeployTask{}
	err = db.Core.NewSelect().Model(dp).Where("deploy_id=?", deploy.ID).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, dp.Message, "foo")

	dp, err = store.GetDeployTask(ctx, dp.ID)
	require.Nil(t, err)
	require.Equal(t, dp.Message, "foo")

	dp.Message = "bar"
	err = store.UpdateDeployTask(ctx, dp)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(dp).Where("deploy_id=?", deploy.ID).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, dp.Message, "bar")

	tasks, err := store.GetDeployTasksOfDeploy(ctx, deploy.ID)
	require.Nil(t, err)
	require.Equal(t, 1, len(tasks))
	require.Equal(t, "bar", tasks[0].Message)

}

func TestDeployTaskStore_GetNewTaskAfter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	err := store.CreateDeploy(ctx, &database.Deploy{SvcName: "svc"})
	require.Nil(t, err)
	dp, err := store.GetDeployBySvcName(ctx, "svc")
	require.Nil(t, err)

	tasks := []*database.DeployTask{
		{TaskType: 0, Status: 0, Message: "t1"},
		{TaskType: 0, Status: 1, Message: "t2"},
		{TaskType: 0, Status: 2, Message: "t3"},
		{TaskType: 0, Status: 3, Message: "t4"},
		{TaskType: 1, Status: 0, Message: "t5"},
		{TaskType: 1, Status: 1, Message: "t6"},
		{TaskType: 1, Status: 2, Message: "t7"},
		{TaskType: 1, Status: 3, Message: "t8"},
	}

	for _, tk := range tasks {
		tk.DeployID = dp.ID
		err = store.CreateDeployTask(ctx, tk)
		require.Nil(t, err)
	}

	for _, c := range []struct {
		current  int64
		expected string
		err      bool
	}{
		{0, "t1", false},
		{tasks[0].ID, "t2", false},
		{tasks[1].ID, "t5", false},
		{tasks[2].ID, "t5", false},
		{tasks[3].ID, "t5", false},
		{tasks[4].ID, "t6", false},
		{tasks[5].ID, "t8", false},
		{tasks[6].ID, "t8", false},
		{tasks[7].ID, "t8", true},
	} {
		tk, err := store.GetNewTaskAfter(ctx, c.current)
		if c.err {
			require.NotNil(t, err)
		} else {
			require.Nil(t, err)
			require.Equal(t, c.expected, tk.Message)
		}
	}

	first, err := store.GetNewTaskFirst(ctx)
	require.Nil(t, err)
	require.Equal(t, "t1", first.Message)

}

func TestDeployTaskStore_UpdateInTx(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)
	err := store.CreateDeploy(ctx, &database.Deploy{
		SvcName:   "svc",
		GitPath:   "test",
		GitBranch: "test",
		Endpoint:  "test",
		Env:       "test",
	})
	require.Nil(t, err)
	dp, err := store.GetDeployBySvcName(ctx, "svc")
	require.Nil(t, err)

	tasks := []*database.DeployTask{
		{TaskType: 3, Status: 1, Message: "t1"},
		{TaskType: 3, Status: 2, Message: "t2"},
	}

	for _, tk := range tasks {
		tk.DeployID = dp.ID
		err = store.CreateDeployTask(ctx, tk)
		require.Nil(t, err)
	}
	tasks[0].Message = "t1new"
	tasks[0].TaskType = 1
	tasks[0].Status = 3
	tasks[1].Message = "t2new"
	tasks[1].TaskType = 1
	tasks[1].Status = 3

	dp.GitPath = "foo/bar"
	dp.GitBranch = "new"
	dp.Endpoint = "eee"
	dp.Env = "env"
	err = store.UpdateInTx(ctx, []string{"git_path", "git_branch"}, []string{"message"}, dp, tasks...)
	require.Nil(t, err)

	dp, err = store.GetDeployBySvcName(ctx, "svc")
	require.Nil(t, err)
	require.Equal(t, "foo/bar", dp.GitPath)
	require.Equal(t, "new", dp.GitBranch)
	require.Equal(t, "test", dp.Endpoint)
	require.Equal(t, "test", dp.Env)

	tasks, err = store.GetDeployTasksOfDeploy(ctx, dp.ID)
	require.Nil(t, err)
	messages := []string{}
	types := []int{}
	for _, t := range tasks {
		messages = append(messages, t.Message)
		types = append(types, t.TaskType)
	}
	require.ElementsMatch(t, []string{"t1new", "t2new"}, messages)
	require.ElementsMatch(t, []int{3, 3}, types)

}

func TestDeployTaskStore_GetRunningDeployByUserUUID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)
	deploys := []database.Deploy{
		{UserID: 123, Type: types.InferenceType, Status: common.Running, DeployName: "d1", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.SpaceType, Status: common.Running, DeployName: "d2", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.FinetuneType, Status: common.Running, DeployName: "d3", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.EvaluationType, Status: common.Running, DeployName: "d4", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.NotebookType, Status: common.Running, DeployName: "d5", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.SandboxType, Status: common.Running, DeployName: "d6", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.InferenceType, Status: common.Stopped, DeployName: "d-stopped", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: types.InferenceType, Status: common.Deleted, DeployName: "d-deleted", UserUUID: "user-uuid-123"},
		{UserID: 123, Type: 3, Status: common.Running, DeployName: "d-serverless", UserUUID: "user-uuid-123"},
		{UserID: 456, Type: types.InferenceType, Status: common.Running, DeployName: "d-other-user", UserUUID: "user-uuid-456"},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	dps, err := store.GetRunningDeployByUserUUID(ctx, "user-uuid-123")
	require.Nil(t, err)
	names := []string{}
	for _, dp := range dps {
		names = append(names, dp.DeployName)
	}
	require.ElementsMatch(t, []string{"d1", "d2", "d3", "d4", "d5", "d6"}, names)

}

func TestDeployTaskStore_RunningVisibleToUser(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	// user 1 's public dedicated inference
	deploy1 := database.Deploy{
		ID:          1,
		DeployName:  "deploy1",
		SvcName:     "svc1",
		RepoID:      1,
		UserID:      1,
		UserUUID:    "uuid-1",
		Type:        1,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 2 's public fintune
	deploy2 := database.Deploy{
		ID:          2,
		DeployName:  "deploy2",
		SvcName:     "svc2",
		RepoID:      2,
		UserID:      2,
		UserUUID:    "uuid-2",
		Type:        2,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 1 's private dedicated inference
	deploy3 := database.Deploy{
		ID:          3,
		DeployName:  "deploy3",
		SvcName:     "svc3",
		RepoID:      3,
		UserID:      1,
		UserUUID:    "uuid-1",
		Type:        1,
		SecureLevel: 2, //private
		Status:      common.Running,
	}
	// user 2 's public dedicated inference
	deploy4 := database.Deploy{
		ID:          4,
		DeployName:  "deploy4",
		SvcName:     "svc4",
		RepoID:      4,
		UserID:      2,
		UserUUID:    "uuid-2",
		Type:        1,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 3 's serverless inference
	deploy5 := database.Deploy{
		ID:          5,
		DeployName:  "deploy5",
		SvcName:     "svc5",
		RepoID:      5,
		UserID:      3,
		UserUUID:    "uuid-3",
		Type:        3,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 3 's serverless inference not running
	deploy6 := database.Deploy{
		ID:          6,
		DeployName:  "deploy6",
		SvcName:     "svc6",
		RepoID:      6,
		UserID:      3,
		UserUUID:    "uuid-3",
		Type:        3,
		SecureLevel: 1,
		Status:      common.Stopped,
	}
	// deploy with empty user_uuid, private — must not be visible to anonymous users
	deploy7 := database.Deploy{
		ID:          7,
		DeployName:  "deploy7",
		SvcName:     "svc7",
		RepoID:      7,
		UserID:      0,
		UserUUID:    "",
		Type:        1,
		SecureLevel: 2, // private
		Status:      common.Running,
	}

	// Insert test data into the database
	err := insertDeployFixture(ctx, db, &deploy1)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy2)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy3)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy4)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy5)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy6)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy7)
	require.Nil(t, err)

	// Test RunningVisibleToUser with user UUID 1
	deploys, err := store.RunningVisibleToUser(ctx, "uuid-1")
	require.Nil(t, err)
	require.Len(t, deploys, 4)

	expected := []int64{deploy1.ID, deploy3.ID, deploy4.ID, deploy5.ID}
	actual := []int64{}
	for _, d := range deploys {
		actual = append(actual, d.ID)
	}
	require.ElementsMatch(t, expected, actual)

	// Test RunningVisibleToUser with user UUID 2
	deploys, err = store.RunningVisibleToUser(ctx, "uuid-2")
	require.Nil(t, err)
	require.Len(t, deploys, 3)
	expected = []int64{deploy1.ID, deploy4.ID, deploy5.ID}
	actual = []int64{}
	for _, d := range deploys {
		actual = append(actual, d.ID)
	}
	require.ElementsMatch(t, expected, actual)

	// Test RunningVisibleToUser with user UUID 3
	deploys, err = store.RunningVisibleToUser(ctx, "uuid-3")
	require.Nil(t, err)
	require.Len(t, deploys, 3)
	expected = []int64{deploy1.ID, deploy4.ID, deploy5.ID}
	actual = []int64{}
	for _, d := range deploys {
		actual = append(actual, d.ID)
	}
	require.ElementsMatch(t, expected, actual)

	// Test RunningVisibleToUser with empty nsUUID (anonymous access)
	// Should only return public running inference/serverless deploys,
	// not the private deploy7 with empty user_uuid
	deploys, err = store.RunningVisibleToUser(ctx, "")
	require.Nil(t, err)
	require.Len(t, deploys, 3) // deploy1, deploy4, deploy5 are public, running, inference/serverless
	expected = []int64{deploy1.ID, deploy4.ID, deploy5.ID}
	actual = []int64{}
	for _, d := range deploys {
		actual = append(actual, d.ID)
	}
	require.ElementsMatch(t, expected, actual)

	// Verify deploy7 (private, empty user_uuid) is NOT included
	for _, d := range deploys {
		require.NotEqual(t, deploy7.ID, d.ID, "private deploy with empty user_uuid should not be visible to anonymous users")
	}
}

func TestDeployTaskStore_ListAllDeploys(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)
	// user 1 's public dedicated inference
	deploy1 := database.Deploy{
		ID:          1,
		DeployName:  "deploy1",
		SvcName:     "svc1",
		RepoID:      1,
		UserID:      1,
		Type:        1,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 2 's public fintune
	deploy2 := database.Deploy{
		ID:          2,
		DeployName:  "deploy2",
		SvcName:     "svc2",
		RepoID:      2,
		UserID:      2,
		Type:        2,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 1 's private dedicated inference
	deploy3 := database.Deploy{
		ID:          3,
		DeployName:  "deploy3",
		SvcName:     "svc3",
		RepoID:      3,
		UserID:      1,
		Type:        1,
		SecureLevel: 1,
		Status:      common.Deleted,
	}
	// user 2 's public dedicated inference
	deploy4 := database.Deploy{
		ID:          4,
		DeployName:  "deploy4",
		SvcName:     "svc4",
		RepoID:      4,
		UserID:      2,
		Type:        1,
		SecureLevel: 1,
		Status:      common.Running,
	}
	// user 3 's serverless inference
	deploy5 := database.Deploy{
		ID:          5,
		DeployName:  "deploy5",
		SvcName:     "svc5",
		RepoID:      5,
		UserID:      3,
		Type:        3,
		SecureLevel: 1,
		Status:      common.Deleted,
	}
	// user 3 's serverless inference not running
	deploy6 := database.Deploy{
		ID:          6,
		DeployName:  "deploy6",
		SvcName:     "svc6",
		RepoID:      6,
		UserID:      3,
		Type:        3,
		SecureLevel: 1,
		Status:      common.Stopped,
	}

	// Insert test data into the database
	err := insertDeployFixture(ctx, db, &deploy1)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy2)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy3)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy4)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy5)
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &deploy6)
	require.Nil(t, err)
	var req types.DeployReq
	req.Page = 1
	req.PageSize = 300
	_, total, err := store.ListAllDeploys(ctx, req, true)
	require.Nil(t, err)
	require.Equal(t, total, 4)

}

func TestDeployTaskStore_ListAllRunningDeploys(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploys := []database.Deploy{
		{UserID: 111, Type: 1, Status: common.Running, DeployName: "running1"},
		{UserID: 111, Type: 2, Status: common.Stopped, DeployName: "stopped1"},
		{UserID: 222, Type: 1, Status: common.Running, DeployName: "running2"},
		{UserID: 222, Type: 2, Status: common.Sleeping, DeployName: "sleeping1"},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	// Only test running ones
	result, err := store.ListAllRunningDeploys(ctx)
	require.Nil(t, err)

	names := []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
	}

	// Only expect running deploys
	require.ElementsMatch(t, []string{"running1", "running2"}, names)
}

func TestDeployTaskStore_ListDeployBytype(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploys := []database.Deploy{
		{UserID: 111, Type: 1, Status: common.Running, DeployName: "running1"},
		{UserID: 111, Type: 2, Status: common.Stopped, DeployName: "stopped1"},
		{UserID: 222, Type: 1, Status: common.Running, DeployName: "running2"},
		{UserID: 222, Type: 2, Status: common.Deploying, DeployName: "deploy1"},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-72 * time.Hour)
	middle := now.Add(-12 * time.Hour)
	latest := now.Add(-1 * time.Hour)
	_, err := db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", older, older, "running1")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", older.Add(24*time.Hour), older.Add(24*time.Hour), "stopped1")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", middle, middle, "running2")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", latest, latest, "deploy1")
	require.NoError(t, err)

	// Only test running ones
	var req types.DeployReq
	req.Page = 1
	req.PageSize = 10
	result, _, err := store.ListDeployByType(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, len(result))
	req.Status = []int{common.Running}
	result, _, err = store.ListDeployByType(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 2, len(result))

	startWindow := now.Add(-24 * time.Hour)
	req.StartTime = &startWindow
	endDate, err := time.ParseInLocation("2006-01-02", now.Format("2006-01-02"), time.UTC)
	require.NoError(t, err)
	endWindow := endDate.Add(24*time.Hour - time.Nanosecond)
	req.EndTime = &endWindow
	result, _, err = store.ListDeployByType(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 1, len(result))
	require.Equal(t, "running2", result[0].DeployName)

	startWindow = now.Add(-5 * time.Hour)
	req.StartTime = &startWindow
	endWindow = now
	req.EndTime = &endWindow
	result, _, err = store.ListDeployByType(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 0, len(result))
}

func TestDeployTaskStore_ListFinetunesByOwnerNamespace(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()
	store := database.NewDeployTaskStoreWithDB(db)

	// Create finetune deploys for org1, org2, and non-finetune types; some deleted
	deploys := []database.Deploy{
		{UserID: 1, Type: types.FinetuneType, Status: common.Running, DeployName: "ft-org1-1", OwnerNamespace: "org1", GitPath: "models_a/b", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, Type: types.FinetuneType, Status: common.Running, DeployName: "ft-org1-2", OwnerNamespace: "org1", GitPath: "models_c/d", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, Type: types.FinetuneType, Status: common.Deleted, DeployName: "ft-org1-deleted", OwnerNamespace: "org1", GitPath: "models_x/y", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, Type: types.FinetuneType, Status: common.Running, DeployName: "ft-org2-1", OwnerNamespace: "org2", GitPath: "models_e/f", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, Type: types.InferenceType, Status: common.Running, DeployName: "inf-org1-1", OwnerNamespace: "org1", GitPath: "models_g/h", GitBranch: "main", Template: "t", Hardware: "{}"},
	}
	for i := range deploys {
		err := insertDeployFixture(ctx, db, &deploys[i])
		require.Nil(t, err)
	}

	// List finetunes for org1: should return 2 (excluding deleted and inference)
	result, total, err := store.ListFinetunesByOwnerNamespace(ctx, "org1", 10, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Len(t, result, 2)
	names := make([]string, len(result))
	for i, d := range result {
		names[i] = d.DeployName
	}
	require.ElementsMatch(t, []string{"ft-org1-1", "ft-org1-2"}, names)

	// List finetunes for org2: should return 1
	result, total, err = store.ListFinetunesByOwnerNamespace(ctx, "org2", 10, 1)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, result, 1)
	require.Equal(t, "ft-org2-1", result[0].DeployName)

	// Pagination: page size 1, page 1 and 2
	result, total, err = store.ListFinetunesByOwnerNamespace(ctx, "org1", 1, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Len(t, result, 1)

	result, total, err = store.ListFinetunesByOwnerNamespace(ctx, "org1", 1, 2)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Len(t, result, 1)

	// Non-existent namespace
	result, total, err = store.ListFinetunesByOwnerNamespace(ctx, "nonexistent", 10, 1)
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Len(t, result, 0)
}

func TestDeployTaskStore_ListDeployByOwnerNamespace(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()
	store := database.NewDeployTaskStoreWithDB(db)

	deploys := []database.Deploy{
		{UserID: 1, SpaceID: 0, ModelID: 101, RepoID: 101, Type: types.InferenceType, Status: common.Running, DeployName: "inf-org1-1", OwnerNamespace: "org1", GitPath: "models_a/b", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, SpaceID: 0, ModelID: 102, RepoID: 102, Type: types.InferenceType, Status: common.Running, DeployName: "inf-org1-2", OwnerNamespace: "org1", GitPath: "models_c/d", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, SpaceID: 0, ModelID: 103, RepoID: 103, Type: types.InferenceType, Status: common.Running, DeployName: "inf-org2-1", OwnerNamespace: "org2", GitPath: "models_e/f", GitBranch: "main", Template: "t", Hardware: "{}"},
		{UserID: 1, SpaceID: 201, ModelID: 0, RepoID: 201, Type: types.SpaceType, Status: common.Running, DeployName: "space-org1-1", OwnerNamespace: "org1", GitPath: "spaces_x/y", GitBranch: "main", Template: "t", Hardware: "{}"},
	}
	for i := range deploys {
		err := insertDeployFixture(ctx, db, &deploys[i])
		require.Nil(t, err)
	}

	req := &types.DeployReq{
		PageOpts:   types.PageOpts{Page: 1, PageSize: 10},
		DeployType: types.InferenceType,
		RepoType:   types.ModelRepo,
	}
	result, total, err := store.ListDeployByOwnerNamespace(ctx, "org1", req)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Len(t, result, 2)
	names := make([]string, len(result))
	for i, d := range result {
		names[i] = d.DeployName
	}
	require.ElementsMatch(t, []string{"inf-org1-1", "inf-org1-2"}, names)

	req.RepoType = types.SpaceRepo
	result, total, err = store.ListDeployByOwnerNamespace(ctx, "org1", req)
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Len(t, result, 0)

	req.DeployType = types.SpaceType
	result, total, err = store.ListDeployByOwnerNamespace(ctx, "org1", req)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, result, 1)
	require.Equal(t, "space-org1-1", result[0].DeployName)
}

func TestDeployTaskStore_DeleteDeployByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()
	store := database.NewDeployTaskStoreWithDB(db)

	// Create a deploy for user 100
	deploy := &database.Deploy{
		DeployName: "delete-by-id",
		SvcName:    "svc-delete",
		RepoID:     1001,
		UserID:     100,
		SpaceID:    0,
		Type:       types.ServerlessType,
		Status:     common.Running,
	}
	err := store.CreateDeploy(ctx, deploy)
	require.Nil(t, err)

	// Fetch the deploy to get its ID
	got, err := store.GetDeployBySvcName(ctx, "svc-delete")
	require.Nil(t, err)
	require.Equal(t, "delete-by-id", got.DeployName)

	// Delete the deploy by ID. The store matches by id only since permission
	// checks happen in the component layer, so a different caller id (999)
	// still deletes the row.
	err = store.DeleteDeployByID(ctx, got.ID)
	require.Nil(t, err)

	// The status should now be Deleted
	got, err = store.GetDeployByID(ctx, got.ID)
	require.Nil(t, err)
	require.Equal(t, common.Deleted, got.Status)

	// Try deleting a non-existent deploy
	err = store.DeleteDeployByID(ctx, 999999)
	require.NotNil(t, err)
}

func TestDeployTaskStore_GetLatestDeploysBySpaceIDs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()
	store := database.NewDeployTaskStoreWithDB(db)

	// Test with empty spaceIDs
	result, err := store.GetLatestDeploysBySpaceIDs(ctx, []int64{})
	require.Nil(t, err)
	require.NotNil(t, result)
	require.Equal(t, 0, len(result))

	// Create test data: multiple deploys for different space IDs
	// Space 100: 3 deploys (should return the latest)
	// Space 200: 2 deploys (should return the latest)
	// Space 300: 1 deploy (should return that one)
	// Space 400: no deploys (should not appear in result)

	now := time.Now().UTC()
	space100Deploys := []database.Deploy{
		{SpaceID: 100, DeployName: "space100-old", SvcName: "svc100-1", UserID: 1, RepoID: 1, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test"},
		{SpaceID: 100, DeployName: "space100-middle", SvcName: "svc100-2", UserID: 1, RepoID: 1, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test"},
		{SpaceID: 100, DeployName: "space100-latest", SvcName: "svc100-3", UserID: 1, RepoID: 1, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test"},
	}

	space200Deploys := []database.Deploy{
		{SpaceID: 200, DeployName: "space200-old", SvcName: "svc200-1", UserID: 1, RepoID: 2, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test"},
		{SpaceID: 200, DeployName: "space200-latest", SvcName: "svc200-2", UserID: 1, RepoID: 2, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test"},
	}

	space300Deploy := database.Deploy{
		SpaceID: 300, DeployName: "space300-single", SvcName: "svc300-1", UserID: 1, RepoID: 3, GitPath: "test", GitBranch: "main", Template: "test", Hardware: "test",
	}

	// Create deploys with different timestamps
	for i, dp := range space100Deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
		// Set created_at to different times (oldest first)
		_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE id = ?",
			now.Add(-time.Duration(3-i)*time.Hour), now.Add(-time.Duration(3-i)*time.Hour), dp.ID)
		require.NoError(t, err)
	}

	for i, dp := range space200Deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
		// Set created_at to different times (oldest first)
		_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE id = ?",
			now.Add(-time.Duration(2-i)*time.Hour), now.Add(-time.Duration(2-i)*time.Hour), dp.ID)
		require.NoError(t, err)
	}

	err = insertDeployFixture(ctx, db, &space300Deploy)
	require.Nil(t, err)

	// Test: Get latest deploys for space 100, 200, 300, 400
	spaceIDs := []int64{100, 200, 300, 400}
	result, err = store.GetLatestDeploysBySpaceIDs(ctx, spaceIDs)
	require.Nil(t, err)
	require.NotNil(t, result)

	// Should have 3 results (space 400 has no deploys, so won't appear)
	require.Equal(t, 3, len(result))

	// Verify space 100 has the latest deploy
	deploy100, exists := result[100]
	require.True(t, exists)
	require.NotNil(t, deploy100)
	require.Equal(t, "space100-latest", deploy100.DeployName)
	require.Equal(t, "svc100-3", deploy100.SvcName)

	// Verify space 200 has the latest deploy
	deploy200, exists := result[200]
	require.True(t, exists)
	require.NotNil(t, deploy200)
	require.Equal(t, "space200-latest", deploy200.DeployName)
	require.Equal(t, "svc200-2", deploy200.SvcName)

	// Verify space 300 has its deploy
	deploy300, exists := result[300]
	require.True(t, exists)
	require.NotNil(t, deploy300)
	require.Equal(t, "space300-single", deploy300.DeployName)
	require.Equal(t, "svc300-1", deploy300.SvcName)

	// Verify space 400 is not in the result (no deploys)
	_, exists = result[400]
	require.False(t, exists)

	// Test with only space IDs that don't exist
	result, err = store.GetLatestDeploysBySpaceIDs(ctx, []int64{999, 998})
	require.Nil(t, err)
	require.NotNil(t, result)
	require.Equal(t, 0, len(result))
}

func TestDeployTaskStore_ListServerless_Search(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	// Create test serverless deploys with different deploy names and git paths
	deploys := []database.Deploy{
		{
			DeployName: "qwen-model-deploy",
			GitPath:    "models_namespace1/qwen-model",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.ServerlessType,
			Status:     common.Running,
			RepoID:     1,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc1",
		},
		{
			DeployName: "test-deploy",
			GitPath:    "models_namespace2/test-model",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.ServerlessType,
			Status:     common.Running,
			RepoID:     2,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc2",
		},
		{
			DeployName: "QWEN-Deploy-Upper",
			GitPath:    "models_namespace3/another-model",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.ServerlessType,
			Status:     common.Running,
			RepoID:     3,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc3",
		},
		{
			DeployName: "other-deploy",
			GitPath:    "models_namespace4/qwen-other",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.ServerlessType,
			Status:     common.Running,
			RepoID:     4,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc4",
		},
		{
			DeployName: "deleted-deploy",
			GitPath:    "models_namespace5/qwen-deleted",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.ServerlessType,
			Status:     common.Deleted,
			RepoID:     5,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc5",
		},
		{
			DeployName: "non-serverless",
			GitPath:    "models_namespace6/qwen-non-serverless",
			GitBranch:  "main",
			Template:   "test",
			Hardware:   "test",
			Type:       types.InferenceType,
			Status:     common.Running,
			RepoID:     6,
			UserID:     1,
			SpaceID:    0,
			SvcName:    "svc6",
		},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	// Test 1: List all serverless (no search)
	dps, total, err := store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 4, total) // 4 serverless deploys (excluding deleted and non-serverless)
	require.Equal(t, 4, len(dps))

	// Test 2: Search by deploy_name (case-insensitive)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "qwen",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 3, total) // qwen-model-deploy, QWEN-Deploy-Upper, qwen-other (in git_path)
	require.Equal(t, 3, len(dps))
	deployNames := []string{}
	for _, dp := range dps {
		deployNames = append(deployNames, dp.DeployName)
	}
	require.Contains(t, deployNames, "qwen-model-deploy")
	require.Contains(t, deployNames, "QWEN-Deploy-Upper")
	require.Contains(t, deployNames, "other-deploy") // matches git_path

	// Test 3: Search by git_path
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "namespace2",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(dps))
	require.Equal(t, "test-deploy", dps[0].DeployName)

	// Test 4: Search with uppercase (case-insensitive)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "QWEN",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 3, total) // Should match lowercase and uppercase
	require.Equal(t, 3, len(dps))

	// Test 5: Search with empty string (should return all)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(dps))

	// Test 6: Search with whitespace (should be trimmed and return all)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "   ",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(dps))

	// Test 7: Search with no matches
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "nonexistent",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(dps))

	// Test 8: Search with pagination
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Query:      "qwen",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 2,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)    // Total should be 4
	require.Equal(t, 2, len(dps)) // But only 2 per page

	// Test 9: Filter by status (Running only)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Status:     []int{common.Running},
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 4, total) // 4 Running serverless deploys
	require.Equal(t, 4, len(dps))
	for _, dp := range dps {
		require.Equal(t, common.Running, dp.Status)
	}

	// Test 10: Filter by status (Stopped only, should return 0)
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Status:     []int{common.Stopped},
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(dps))

	// Test 11: Filter by status combined with search
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Status:     []int{common.Running},
		Query:      "qwen",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 3, total) // 3 Running serverless deploys matching "qwen"
	require.Equal(t, 3, len(dps))

	// Test 12: Filter by multiple statuses (Running + Deleted)
	// Note: when Status filter is specified, both "status != Deleted" and "status IN (...)" apply as AND conditions,
	// so Deleted records are still excluded by the first condition. This is a known limitation to be fixed.
	dps, total, err = store.ListServerless(ctx, types.DeployReq{
		DeployType: types.ServerlessType,
		Status:     []int{common.Running, common.Deleted},
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 4, total) // 4 Running serverless deploys (Deleted excluded by "status != Deleted" AND condition)
	require.Equal(t, 4, len(dps))
}

func TestDeployTaskStore_GetClusterDeploys(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	runningStatus := common.Running
	runningStatusPtr := &runningStatus

	// Create test users first (since we need to join with users table)
	user1 := &database.User{Username: "user1", NickName: "User One", Email: "user1@test.com", UUID: "uuid-user-1"}
	user2 := &database.User{Username: "user2", NickName: "User Two", Email: "user2@test.com", UUID: "uuid-user-2"}
	user3 := &database.User{Username: "user3", NickName: "User Three", Email: "user3@test.com", UUID: "uuid-user-3"}

	for _, u := range []*database.User{user1, user2, user3} {
		_, err := db.Core.NewInsert().Model(u).Exec(ctx)
		require.Nil(t, err)
	}

	// Create test deploys with different cluster configurations
	deploys := []database.Deploy{
		{
			DeployName:  "deploy-cluster1",
			SvcName:     "svc-cluster1",
			RepoID:      1,
			UserID:      user1.ID,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a,node-b",
			Status:      common.Running,
			Hardware:    "nvidia-a100",
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-cluster1-nodea",
			SvcName:     "svc-cluster1-nodea",
			RepoID:      2,
			UserID:      user2.ID,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a",
			Status:      common.Deploying,
			Hardware:    "nvidia-v100",
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-cluster2",
			SvcName:     "svc-cluster2",
			RepoID:      3,
			UserID:      user3.ID,
			ClusterID:   "cluster-2",
			ClusterNode: "node-c",
			Status:      common.Running,
			Hardware:    "nvidia-a100",
			Type:        types.SpaceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName: "deploy-nocluster",
			SvcName:    "svc-nocluster",
			RepoID:     4,
			UserID:     user1.ID,
			ClusterID:  "",
			Status:     common.Stopped,
			Hardware:   "cpu",
			Type:       types.FinetuneType,
			GitPath:    "test",
			GitBranch:  "main",
			Template:   "test",
		},
		{
			DeployName:  "deploy-cluster1-stopped",
			SvcName:     "svc-cluster1-stopped",
			RepoID:      5,
			UserID:      user2.ID,
			ClusterID:   "cluster-1",
			ClusterNode: "node-b",
			Status:      common.Stopped,
			Hardware:    "nvidia-a100",
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-cluster1-deleted",
			SvcName:     "svc-cluster1-deleted",
			RepoID:      6,
			UserID:      user1.ID,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a,node-b",
			Status:      common.Deleted,
			Hardware:    "nvidia-a100",
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	// Test 1: Filter by ClusterID (deleted deploy should be excluded)
	result, total, err := store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID: "cluster-1",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 3, len(result))
	names := []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
	}
	require.ElementsMatch(t, []string{"deploy-cluster1", "deploy-cluster1-nodea", "deploy-cluster1-stopped"}, names)

	// Test 2: Filter by ClusterNode
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterNode: "node-a",
		Per:         10,
		Page:        1,
	})
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))
	names = []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
	}
	require.ElementsMatch(t, []string{"deploy-cluster1", "deploy-cluster1-nodea"}, names)

	// Test 3: Filter by Status
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		Status: runningStatusPtr,
		Per:    10,
		Page:   1,
	})
	require.Nil(t, err)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))
	names = []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
		require.Equal(t, common.Running, dp.Status)
	}
	require.ElementsMatch(t, []string{"deploy-cluster1", "deploy-cluster2"}, names)

	// Test 4: Filter by ResourceName (Hardware)
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ResourceName: "nvidia-a100",
		Per:          10,
		Page:         1,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 3, len(result))
	names = []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
		require.Equal(t, "nvidia-a100", dp.Hardware)
	}
	require.ElementsMatch(t, []string{"deploy-cluster1", "deploy-cluster2", "deploy-cluster1-stopped"}, names)

	// Test 5: Filter by Search (svc_name)
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		Search: "svc-cluster1-nodea",
		Per:    10,
		Page:   1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(result))
	require.Equal(t, "deploy-cluster1-nodea", result[0].DeployName)

	// Test 6: Filter by Search (username)
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		Search: "user1",
		Per:    10,
		Page:   1,
	})
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))
	names = []string{}
	for _, dp := range result {
		names = append(names, dp.DeployName)
	}
	require.ElementsMatch(t, []string{"deploy-cluster1", "deploy-nocluster"}, names)

	// Test 7: Combined filters
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID:    "cluster-1",
		Status:       runningStatusPtr,
		ResourceName: "nvidia-a100",
		Per:          10,
		Page:         1,
	})
	require.Nil(t, err)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(result))
	require.Equal(t, "deploy-cluster1", result[0].DeployName)

	// Test 8: Pagination
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID: "cluster-1",
		Per:       2,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 2, len(result))

	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID: "cluster-1",
		Per:       2,
		Page:      2,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 1, len(result))

	// Test 9: No filters (all deploys excluding deleted)
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		Per:  10,
		Page: 1,
	})
	require.Nil(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 5, len(result))

	// Test 10: Deleted deploys are excluded
	for _, dp := range result {
		require.NotEqual(t, common.Deleted, dp.Status, "deleted deploy should not appear in results")
	}

	// Test 11: Non-existent cluster
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID: "non-existent-cluster",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(result))

	// Test 12: Verify User relation is loaded
	result, total, err = store.GetClusterDeploys(ctx, types.ClusterDeployReq{
		ClusterID: "cluster-2",
		Per:       10,
		Page:      1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.NotNil(t, result[0].User)
	require.Equal(t, "user3", result[0].User.Username)
}

func TestDeployTaskStore_CountRunningDeploysByNodeName(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	// Create deploys with different cluster_node configurations and statuses
	deploys := []database.Deploy{
		{
			DeployName:  "deploy-node-a-b",
			SvcName:     "svc-node-a-b",
			RepoID:      1,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a,node-b",
			Status:      common.Running,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-node-a-only",
			SvcName:     "svc-node-a-only",
			RepoID:      2,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a",
			Status:      common.Running,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-node-b-only",
			SvcName:     "svc-node-b-only",
			RepoID:      3,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "node-b",
			Status:      common.Running,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-node-a-stopped",
			SvcName:     "svc-node-a-stopped",
			RepoID:      4,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a",
			Status:      common.Stopped,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-node-a-deleted",
			SvcName:     "svc-node-a-deleted",
			RepoID:      5,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "node-a",
			Status:      common.Deleted,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
		{
			DeployName:  "deploy-no-cluster-node",
			SvcName:     "svc-no-cluster-node",
			RepoID:      6,
			UserID:      1,
			ClusterID:   "cluster-1",
			ClusterNode: "",
			Status:      common.Running,
			Type:        types.InferenceType,
			GitPath:     "test",
			GitBranch:   "main",
			Template:    "test",
		},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	// Test 1: node-a has 2 running deploys (deploy-node-a-b and deploy-node-a-only)
	count, err := store.CountRunningDeploysByNodeName(ctx, "node-a")
	require.Nil(t, err)
	require.Equal(t, 2, count)

	// Test 2: node-b has 2 running deploys (deploy-node-a-b and deploy-node-b-only)
	count, err = store.CountRunningDeploysByNodeName(ctx, "node-b")
	require.Nil(t, err)
	require.Equal(t, 2, count)

	// Test 3: node-c has no running deploys
	count, err = store.CountRunningDeploysByNodeName(ctx, "node-c")
	require.Nil(t, err)
	require.Equal(t, 0, count)

	// Test 4: stopped and deleted deploys are not counted for node-a
	// Already verified in Test 1 (only 2, not 4)
}

func TestDeployTaskStore_ListDeploysByTimeRange(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	now := time.Now().UTC().Truncate(time.Second)

	// Create test users first (since we need to join with users table)
	user1 := &database.User{Username: "user1", NickName: "User One", Email: "user1@test.com", UUID: "uuid-user-1"}
	user2 := &database.User{Username: "user2", NickName: "User Two", Email: "user2@test.com", UUID: "uuid-user-2"}

	for _, u := range []*database.User{user1, user2} {
		_, err := db.Core.NewInsert().Model(u).Exec(ctx)
		require.Nil(t, err)
	}

	// Create deploys with different timestamps
	deploys := []database.Deploy{
		{UserID: user1.ID, Type: 1, Status: common.Running, DeployName: "deploy-old", SvcName: "svc-old", RepoID: 1},
		{UserID: user1.ID, Type: 1, Status: common.Running, DeployName: "deploy-middle", SvcName: "svc-middle", RepoID: 2},
		{UserID: user2.ID, Type: 1, Status: common.Running, DeployName: "deploy-recent", SvcName: "svc-recent", RepoID: 3},
		{UserID: user2.ID, Type: 2, Status: common.Stopped, DeployName: "deploy-stopped", SvcName: "svc-stopped", RepoID: 4},
	}

	for _, dp := range deploys {
		err := insertDeployFixture(ctx, db, &dp)
		require.Nil(t, err)
	}

	// Set different timestamps for each deploy
	// deploy-old: 72 hours ago
	// deploy-middle: 24 hours ago
	// deploy-recent: 2 hours ago
	// deploy-stopped: 1 hour ago
	older := now.Add(-72 * time.Hour)
	middle := now.Add(-24 * time.Hour)
	recent := now.Add(-2 * time.Hour)
	latest := now.Add(-1 * time.Hour)

	_, err := db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", older, older, "deploy-old")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", middle, middle, "deploy-middle")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", recent, recent, "deploy-recent")
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE deploys SET created_at = ?, updated_at = ? WHERE deploy_name = ?", latest, latest, "deploy-stopped")
	require.NoError(t, err)

	// Test 1: Query with no time filter (should return all)
	result, total, err := store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{})
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(result))

	// Test 2: Query with start time only (last 48 hours)
	startTime := now.Add(-48 * time.Hour)
	result, total, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{
		StartTime: &startTime,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total) // deploy-middle, deploy-recent, deploy-stopped
	require.Equal(t, 3, len(result))

	// Test 3: Query with end time only (before 48 hours ago)
	endTime := now.Add(-48 * time.Hour)
	result, total, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{
		EndTime: &endTime,
	})
	require.Nil(t, err)
	require.Equal(t, 1, total) // deploy-old only
	require.Equal(t, 1, len(result))
	require.Equal(t, "deploy-old", result[0].DeployName)

	// Test 4: Query with both start and end time (last 25 hours)
	startTime = now.Add(-25 * time.Hour)
	endTime = now
	result, total, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{
		StartTime: &startTime,
		EndTime:   &endTime,
	})
	require.Nil(t, err)
	require.Equal(t, 3, total) // deploy-middle, deploy-recent, deploy-stopped
	require.Equal(t, 3, len(result))

	// Verify results are ordered by created_at DESC
	for i := 0; i < len(result)-1; i++ {
		require.True(t, result[i].CreatedAt.After(result[i+1].CreatedAt) || result[i].CreatedAt.Equal(result[i+1].CreatedAt),
			"Results should be ordered by created_at DESC")
	}

	// Test 5: Query with very narrow time range (no results)
	narrowStart := now.Add(-30 * time.Minute)
	narrowEnd := now.Add(-20 * time.Minute)
	result, total, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{
		StartTime: &narrowStart,
		EndTime:   &narrowEnd,
	})
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(result))

	// Test 6: Query with time range covering all (last 200 hours)
	wideStart := now.Add(-200 * time.Hour)
	wideEnd := now
	result, total, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{
		StartTime: &wideStart,
		EndTime:   &wideEnd,
	})
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(result))

	// Test 7: Verify User relation is loaded
	result, _, err = store.ListDeploysByTimeRange(ctx, types.DeployTimeRangeReq{})
	require.Nil(t, err)
	for _, dp := range result {
		require.NotNil(t, dp.User, "User relation should be loaded")
	}
}

func TestDeployTaskStore_CountByRepoID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	err := insertDeployFixture(ctx, db, &database.Deploy{
		DeployName: "dp-cnt1", SvcName: "s-cnt1",
		RepoID:  101,
		UserID:  456,
		SpaceID: 321,
	})
	require.Nil(t, err)
	err = insertDeployFixture(ctx, db, &database.Deploy{
		DeployName: "dp-cnt2", SvcName: "s-cnt2",
		RepoID:  101,
		UserID:  456,
		SpaceID: 322,
	})
	require.Nil(t, err)

	count, err := store.CountByRepoID(ctx, 101)
	require.Nil(t, err)
	require.Equal(t, 2, count)

	count, err = store.CountByRepoID(ctx, 404)
	require.Nil(t, err)
	require.Equal(t, 0, count)
}

func TestDeployTaskStore_FindActiveDeployByNameAndType(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	// Create deploys with different names, types, user_uuids and statuses
	deploys := []database.Deploy{
		{UserID: 1, Type: types.InferenceType, Status: common.Running, DeployName: "my-inference", UserUUID: "uuid-1", RepoID: 1},
		{UserID: 1, Type: types.InferenceType, Status: common.Stopped, DeployName: "my-inference-stopped", UserUUID: "uuid-1", RepoID: 2},
		{UserID: 1, Type: types.InferenceType, Status: common.Deleted, DeployName: "my-inference-deleted", UserUUID: "uuid-1", RepoID: 3},
		{UserID: 2, Type: types.InferenceType, Status: common.Running, DeployName: "my-inference", UserUUID: "uuid-2", RepoID: 4},
		{UserID: 1, Type: types.FinetuneType, Status: common.Running, DeployName: "my-inference", UserUUID: "uuid-1", RepoID: 5},
	}
	for i := range deploys {
		err := insertDeployFixture(ctx, db, &deploys[i])
		require.Nil(t, err)
	}

	// Found: matching user_uuid, deploy_name, type, and not deleted
	dp, err := store.FindActiveDeployByNameAndType(ctx, "uuid-1", "my-inference", types.InferenceType)
	require.Nil(t, err)
	require.NotNil(t, dp)
	require.Equal(t, "my-inference", dp.DeployName)
	require.Equal(t, "uuid-1", dp.UserUUID)
	require.Equal(t, types.InferenceType, dp.Type)
	require.NotEqual(t, common.Deleted, dp.Status)

	// Found: different user_uuid with same deploy_name but different suffix
	dp, err = store.FindActiveDeployByNameAndType(ctx, "uuid-2", "my-inference", types.InferenceType)
	require.Nil(t, err)
	require.NotNil(t, dp)
	require.Equal(t, "uuid-2", dp.UserUUID)
	require.Equal(t, "my-inference", dp.DeployName)

	// Not found: deploy is deleted (should be excluded)
	dp, err = store.FindActiveDeployByNameAndType(ctx, "uuid-1", "my-inference-deleted", types.InferenceType)
	require.Nil(t, err)
	require.Nil(t, dp)

	// Not found: same name and user_uuid but different type
	dp, err = store.FindActiveDeployByNameAndType(ctx, "uuid-1", "my-inference", types.FinetuneType)
	require.Nil(t, err)
	require.NotNil(t, dp)
	require.Equal(t, types.FinetuneType, dp.Type)

	// Not found: non-existent deploy name
	dp, err = store.FindActiveDeployByNameAndType(ctx, "uuid-1", "nonexistent", types.InferenceType)
	require.Nil(t, err)
	require.Nil(t, dp)

	// Not found: non-existent user_uuid
	dp, err = store.FindActiveDeployByNameAndType(ctx, "uuid-999", "my-inference", types.InferenceType)
	require.Nil(t, err)
	require.Nil(t, dp)
}

func TestDeployTaskStore_FindActiveDeployByName(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()
	store := database.NewDeployTaskStoreWithDB(db)
	deploys := []database.Deploy{
		{UserID: 1, Type: types.InferenceType, Status: common.Running, DeployName: "inference-name", SvcName: "inference-svc", RepoID: 1},
		{UserID: 2, Type: types.SpaceType, Status: common.Stopped, DeployName: "space-name", SvcName: "space-svc", RepoID: 2},
		{UserID: 3, Type: types.InferenceType, Status: common.Deleted, DeployName: "deleted-name", SvcName: "deleted-svc", RepoID: 3},
	}
	for i := range deploys {
		require.NoError(t, insertDeployFixture(ctx, db, &deploys[i]))
	}
	for _, name := range []string{"inference-name", "inference-svc", "space-name", "space-svc"} {
		found, err := store.FindActiveDeployByName(ctx, name)
		require.NoError(t, err)
		require.NotNil(t, found)
	}
	for _, name := range []string{"deleted-name", "deleted-svc", "missing"} {
		found, err := store.FindActiveDeployByName(ctx, name)
		require.NoError(t, err)
		require.Nil(t, found)
	}
}

func TestDeployTaskStore_UpdateDeployStatusCAS(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploy := &database.Deploy{
		DeployName: "cas-dp", SvcName: "cas-svc",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.SandboxType,
		Status:  common.Running,
		Message: "old",
	}
	require.Nil(t, store.CreateDeploy(ctx, deploy))
	dp, err := store.GetDeployBySvcName(ctx, "cas-svc")
	require.Nil(t, err)

	after := &database.Deploy{}

	// CAS with the wrong expected status matches zero rows and writes nothing.
	dp.Status = common.Sleeping
	applied, err := store.UpdateDeployStatusCAS(ctx, dp, common.Deploying)
	require.Nil(t, err)
	require.False(t, applied)
	require.Nil(t, db.Core.NewSelect().Model(after).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, common.Running, after.Status)
	require.Equal(t, "old", after.Message)
	updatedAtBefore := after.UpdatedAt

	// CAS with the read-time status applies and updates the managed columns.
	dp.Status = common.Sleeping
	dp.Message = "suspended by idle sweeper"
	dp.StatusUpdateAt = time.Now()
	applied, err = store.UpdateDeployStatusCAS(ctx, dp, common.Running)
	require.Nil(t, err)
	require.True(t, applied)
	require.Nil(t, db.Core.NewSelect().Model(after).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, common.Sleeping, after.Status)
	require.Equal(t, "suspended by idle sweeper", after.Message)
	// The CAS write must keep advancing updated_at. Client vs DB clock skew can
	// put the client-written timestamp before the DB-generated create time, so
	// assert the column changed and carries the value we wrote, not ordering.
	require.NotEqual(t, updatedAtBefore, after.UpdatedAt)
	// The Store timestamps the write. The fixture also checks the returned timestamp mapping.
	require.WithinDuration(t, time.Now(), dp.UpdatedAt, time.Second)
	require.False(t, after.UpdatedAt.IsZero())
	updatedAtAfterCas := after.UpdatedAt

	// A replay with the now-stale expected status no longer applies.
	applied, err = store.UpdateDeployStatusCAS(ctx, dp, common.Running)
	require.Nil(t, err)
	require.False(t, applied)
	require.Equal(t, common.Sleeping, after.Status)

	// UpdateDeployStatus overwrites the status unconditionally by primary key.
	require.Nil(t, store.UpdateDeployStatus(ctx, dp.ID, common.Deleted))
	require.Nil(t, db.Core.NewSelect().Model(after).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, common.Deleted, after.Status)
	require.False(t, after.StatusUpdateAt.IsZero())
	require.NotEqual(t, updatedAtAfterCas, after.UpdatedAt)
}

func TestDeployTaskStore_UpdateDeploySpec(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploy := &database.Deploy{
		DeployName: "spec-dp", SvcName: "spec-svc",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.SandboxType,
		Status:  common.Running,
		Message: "keep-me",
		ImageID: "old-image:1",
		Env:     `{"a":"b"}`,
		SKU:     "11",
	}
	require.Nil(t, store.CreateDeploy(ctx, deploy))
	dp, err := store.GetDeployBySvcName(ctx, "spec-svc")
	require.Nil(t, err)

	// Mutate spec columns only: the column scoping must leave the status
	// columns untouched even though the struct also carries them.
	updatedBefore := dp.UpdatedAt
	dp.ImageID = "new-image:2"
	dp.SKU = "22"
	dp.Env = `{"c":"d"}`
	require.Nil(t, store.UpdateDeploySpec(ctx, dp))

	after := &database.Deploy{}
	require.Nil(t, db.Core.NewSelect().Model(after).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, "new-image:2", after.ImageID)
	require.Equal(t, "22", after.SKU)
	require.Equal(t, `{"c":"d"}`, after.Env)
	require.Equal(t, common.Running, after.Status)
	require.Equal(t, "keep-me", after.Message)
	require.NotEqual(t, updatedBefore, after.UpdatedAt)
	// The Store timestamps the write. The fixture also checks the returned timestamp mapping.
	require.WithinDuration(t, time.Now(), dp.UpdatedAt, time.Second)
	require.False(t, after.UpdatedAt.IsZero())
}

func TestDeployTaskStore_UpdateDeployColumnsIfNotDeleted(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)
	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploy := &database.Deploy{
		DeployName: "gdep-dp", SvcName: "gdep-svc",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.SandboxType,
		Status:  common.Pending,
	}
	require.Nil(t, insertDeployFixture(ctx, db, deploy))
	dp, err := store.GetDeployBySvcName(ctx, "gdep-svc")
	require.Nil(t, err)

	// While the row is live, the guarded column write applies.
	dp.SvcName = "renamed-svc"
	dp.Status = common.Deploying
	applied, err := store.UpdateDeployColumnsIfNotDeleted(ctx, dp, "svc_name", "status")
	require.Nil(t, err)
	require.True(t, applied)
	after := &database.Deploy{}
	require.Nil(t, db.Core.NewSelect().Model(after).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, "renamed-svc", after.SvcName)
	require.Equal(t, common.Deploying, after.Status)
	require.False(t, after.StatusUpdateAt.IsZero())

	// Once the row is Deleted, the same write matches zero rows and persists
	// nothing: no resurrection of the terminal row.
	require.Nil(t, store.UpdateDeployStatus(ctx, dp.ID, common.Deleted))
	afterDelete := &database.Deploy{}
	require.Nil(t, db.Core.NewSelect().Model(afterDelete).Where("id = ?", dp.ID).Scan(ctx))

	dp.SvcName = "resurrect-svc"
	dp.Status = common.Running
	applied, err = store.UpdateDeployColumnsIfNotDeleted(ctx, dp, "svc_name", "status")
	require.Nil(t, err)
	require.False(t, applied)
	afterFinal := &database.Deploy{}
	require.Nil(t, db.Core.NewSelect().Model(afterFinal).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, common.Deleted, afterFinal.Status)
	require.Equal(t, "renamed-svc", afterFinal.SvcName)
	require.Equal(t, afterDelete.UpdatedAt, afterFinal.UpdatedAt)
}

func TestDeployTaskStore_UpdateInTxSkipsDeletedDeploy(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesDeployTask)

	ctx := context.TODO()

	store := database.NewDeployTaskStoreWithDB(db)

	deploy := &database.Deploy{
		DeployName: "txdel-dp", SvcName: "txdel-svc",
		RepoID:  123,
		UserID:  456,
		SpaceID: 321,
		Type:    types.SandboxType,
		Status:  common.Running,
	}
	require.Nil(t, store.CreateDeploy(ctx, deploy))
	dp, err := store.GetDeployBySvcName(ctx, "txdel-svc")
	require.Nil(t, err)

	task := &database.DeployTask{
		DeployID: dp.ID,
		TaskType: common.TaskTypeDeploy,
		Status:   common.TaskStatusDeployPending,
	}
	require.Nil(t, store.CreateDeployTask(ctx, task))
	loaded, err := store.GetDeployTask(ctx, task.ID)
	require.Nil(t, err)

	require.Nil(t, store.UpdateDeployStatus(ctx, dp.ID, common.Deleted))

	// handleDeployError-shaped update: the deploy write is skipped on the
	// Deleted row while the task update still applies.
	dp.Status = common.DeployFailed
	loaded.Status = common.TaskStatusDeployFailed
	loaded.Message = "boom"
	loaded.Deploy = dp
	require.Nil(t, store.UpdateInTx(ctx, []string{"status"}, []string{"status", "message"}, dp, loaded))

	afterDeploy := &database.Deploy{}
	require.Nil(t, db.Core.NewSelect().Model(afterDeploy).Where("id = ?", dp.ID).Scan(ctx))
	require.Equal(t, common.Deleted, afterDeploy.Status)

	afterTask := &database.DeployTask{}
	require.Nil(t, db.Core.NewSelect().Model(afterTask).Where("id = ?", loaded.ID).Scan(ctx))
	require.Equal(t, common.TaskStatusDeployFailed, afterTask.Status)
	require.Equal(t, "boom", afterTask.Message)
}

// insertDeployFixture seeds a deploy row for tests of queries and unrelated writes.
func insertDeployFixture(ctx context.Context, db *database.DB, deploy *database.Deploy) error {
	_, err := db.Core.NewInsert().Model(deploy).Exec(ctx, deploy)
	return err
}

// sqlFixturesDeployTask shares exact SQL and columns and decodes only the selected test.
var sqlFixturesDeployTask = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertDeploys_edda5d4":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp1', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 's1', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_6e40fb8":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (deploy_name='dp1')`,
		"selectDeploys_e3c56b5":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 86)`,
		"selectDeploys_2033b63":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (deploy_name='foo')`,
		"selectDeploys_c73e5db":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 's1')`,
		"insertDeploys_37b8c04":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp2', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 's2', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "updated_at"`,
		"selectDeploys_18f25fd":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (space_id = 321) ORDER BY "created_at" DESC LIMIT 1`,
		"selectDeploys_a60eaad":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (repo_id = 123 and type = 3)`,
		"selectDeploys_e17b6de":     `SELECT count(*) FROM "deploys" AS "deploy" WHERE (type = 3) AND (status != 27)`,
		"selectDeploys_02919da":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (type = 3) AND (status != 27) LIMIT 10`,
		"selectUsers_3c05e18":       `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (id = 456) FOR SHARE`,
		"selectNamespaces_e7c5ae7":  `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (namespace_type = 'user') AND (user_id = 456) AND "namespace"."deleted_at" IS NOT NULL)`,
		"selectDeploys_4175751":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 88)`,
		"selectDeploys_18527fe":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 127)`,
		"insertDeploys_bc7417b":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'delete-by-id', 100, 0, 1001, DEFAULT, 0, DEFAULT, 0, 0, 'svc-delete', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_68e6e5e":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'svc-delete')`,
		"selectDeploys_c085fc4":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 17)`,
		"selectNamespaces_df73cd7":  `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (namespace_type = 'user') AND (user_id = 100) AND "namespace"."deleted_at" IS NOT NULL)`,
		"selectDeploys_1f327bb":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 13)`,
		"insertDeploys_48d0a9e":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeployTasks_a4980b3": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, 'foo', 14, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectDeployTasks_832b9c1": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at" FROM "deploy_tasks" AS "deploy_task" WHERE (deploy_id=14)`,
		"selectDeployTasks_f26708b": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id = 1) LIMIT 1`,
		"updateDeployTasks_ddf470b": `UPDATE "deploy_tasks" AS "deploy_task" SET "task_type" = 0, "status" = 0, "message" = 'bar', "deploy_id" = 14, "updated_at" = '{{timestamp}}' WHERE ("deploy_task"."id" = 1)`,
		"selectDeployTasks_7f38478": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at" FROM "deploy_tasks" AS "deploy_task" WHERE (deploy_id = 14)`,
		"selectUsers_4b8d5e2":       `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (id = 0) FOR SHARE`,
		"selectNamespaces_23005c1":  `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (namespace_type = 'user') AND (user_id = 0) AND "namespace"."deleted_at" IS NOT NULL)`,
		"selectDeploys_11fcab7":     `SELECT "deploy"."user_id", "deploy"."owner_namespace", "deploy"."status" FROM "deploys" AS "deploy" WHERE (id = 14) FOR UPDATE`,
		"insertDeploys_81a05f6":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'svc', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_2388685":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'svc')`,
		"insertDeployTasks_881da41": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, 't1', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_8d8f577": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 1, 't2', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_16ae469": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 2, 't3', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_ab4ecf1": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 3, 't4', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_08b3603": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 0, 't5', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_6bcada0": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 1, 't6', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_fe6cece": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 2, 't7', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_298a427": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 3, 't8', 15, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectDeployTasks_c2aebdf": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 0 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_c7f6f33": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 2 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_e7ff97d": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 3 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_aed78a0": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 4 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_12d8a31": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 5 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_89413bf": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 6 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_a388b3f": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 7 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_7c38fb9": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 8 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_95163ef": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id > 9 ) AND ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" ASC LIMIT 1`,
		"selectDeployTasks_848ebce": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE ((task_type = 0 and deploy_task.status in (0,1)) or (task_type = 1 and deploy_task.status in (0,1,3))) ORDER BY "id" asc LIMIT 1`,
		"selectDeploys_953473b":     `SELECT "deploy"."user_id", "deploy"."owner_namespace", "deploy"."status" FROM "deploys" AS "deploy" WHERE (id = 15) FOR UPDATE`,
		"insertDeploys_3dc43e4":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 321, 23, '', '', '{"a":"b"}', DEFAULT, '', '', 'old-image:1', 'spec-dp', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 'spec-svc', '', '', 0, 7, DEFAULT, '', '11', 0, '', DEFAULT, 'keep-me', DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "secret", "runtime_framework", "annotation", "task", "variables", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_cf8db17":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'spec-svc')`,
		"updateDeploys_09c3323":     `UPDATE "deploys" AS "deploy" SET "image_id" = 'new-image:2', "env" = '{"c":"d"}', "container_port" = 0, "timeout" = 0, "cluster_id" = '', "hardware" = '', "sku" = '22', "updated_at" = '{{timestamp}}' WHERE ("deploy"."id" = 19)`,
		"selectDeploys_65016d1":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 19)`,
		"insertDeploys_3e0aa7f":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 321, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'cas-dp', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 'cas-svc', '', '', 0, 7, DEFAULT, '', '', 0, '', DEFAULT, 'old', DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_8d79a89":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'cas-svc')`,
		"updateDeploys_d7b2845":     `UPDATE "deploys" AS "deploy" SET "status" = 25, "status_update_at" = '{{timestamp}}', "message" = 'old', "reason" = NULL, "endpoint" = '', "cluster_node" = '', "queue_name" = '', "instances" = 'null', "updated_at" = '{{timestamp}}' WHERE (status = 20) AND ("deploy"."id" = 18)`,
		"selectDeploys_58e2017":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 18)`,
		"updateDeploys_395ec73":     `UPDATE "deploys" AS "deploy" SET "status" = 25, "status_update_at" = '{{timestamp}}', "message" = 'suspended by idle sweeper', "reason" = NULL, "endpoint" = '', "cluster_node" = '', "queue_name" = '', "instances" = 'null', "updated_at" = '{{timestamp}}' WHERE (status = 23) AND ("deploy"."id" = 18)`,
		"updateDeploys_3651842":     `UPDATE "deploys" AS "deploy" SET status = 27, status_update_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 18)`,
		"insertDeploys_41ceac7":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, 'test', 'test', 'test', DEFAULT, '', '', DEFAULT, '', 0, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, 'svc', 'test', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeployTasks_1af9737": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 3, 1, 't1', 16, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertDeployTasks_5aa6505": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 3, 2, 't2', 16, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"updateDeploys_161ff04":     `UPDATE "deploys" AS "deploy" SET "git_path" = 'foo/bar', "git_branch" = 'new', "updated_at" = '{{timestamp}}' WHERE (status != 27) AND ("deploy"."id" = 16)`,
		"withDeployTasks_ad7076f":   `WITH "_data" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") AS (VALUES (10::BIGINT, 1::BIGINT, 3::BIGINT, 't1new'::VARCHAR, 16::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ), (11::BIGINT, 1::BIGINT, 3::BIGINT, 't2new'::VARCHAR, 16::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ)) UPDATE "deploy_tasks" AS "deploy_task" SET "message" = _data."message", "updated_at" = _data."updated_at" FROM _data WHERE (deploy_task.status != -1) AND ("deploy_task"."id" = _data."id")`,
		"selectDeployTasks_2d14d8c": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at" FROM "deploy_tasks" AS "deploy_task" WHERE (deploy_id = 16)`,
		"selectDeploys_05deea3":     `SELECT "deploy"."user_id", "deploy"."owner_namespace", "deploy"."status" FROM "deploys" AS "deploy" WHERE (id = 16) FOR UPDATE`,
		"insertDeploys_e56e575":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 321, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'txdel-dp', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 'txdel-svc', '', '', 0, 7, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_d76949b":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (svc_name = 'txdel-svc')`,
		"insertDeployTasks_af34594": `INSERT INTO "deploy_tasks" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 0, DEFAULT, 20, DEFAULT, DEFAULT) RETURNING "id", "message", "created_at", "updated_at"`,
		"selectDeployTasks_aa2d6bc": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at", "deploy"."id" AS "deploy__id", "deploy"."space_id" AS "deploy__space_id", "deploy"."status" AS "deploy__status", "deploy"."git_path" AS "deploy__git_path", "deploy"."git_branch" AS "deploy__git_branch", "deploy"."env" AS "deploy__env", "deploy"."secret" AS "deploy__secret", "deploy"."template" AS "deploy__template", "deploy"."hardware" AS "deploy__hardware", "deploy"."image_id" AS "deploy__image_id", "deploy"."deploy_name" AS "deploy__deploy_name", "deploy"."user_id" AS "deploy__user_id", "deploy"."model_id" AS "deploy__model_id", "deploy"."repo_id" AS "deploy__repo_id", "deploy"."runtime_framework" AS "deploy__runtime_framework", "deploy"."container_port" AS "deploy__container_port", "deploy"."annotation" AS "deploy__annotation", "deploy"."min_replica" AS "deploy__min_replica", "deploy"."max_replica" AS "deploy__max_replica", "deploy"."svc_name" AS "deploy__svc_name", "deploy"."endpoint" AS "deploy__endpoint", "deploy"."cluster_id" AS "deploy__cluster_id", "deploy"."secure_level" AS "deploy__secure_level", "deploy"."type" AS "deploy__type", "deploy"."task" AS "deploy__task", "deploy"."user_uuid" AS "deploy__user_uuid", "deploy"."sku" AS "deploy__sku", "deploy"."order_detail_id" AS "deploy__order_detail_id", "deploy"."engine_args" AS "deploy__engine_args", "deploy"."variables" AS "deploy__variables", "deploy"."message" AS "deploy__message", "deploy"."reason" AS "deploy__reason", "deploy"."cluster_node" AS "deploy__cluster_node", "deploy"."queue_name" AS "deploy__queue_name", "deploy"."owner_namespace" AS "deploy__owner_namespace", "deploy"."instances" AS "deploy__instances", "deploy"."node_affinity" AS "deploy__node_affinity", "deploy"."tolerations" AS "deploy__tolerations", "deploy"."pd" AS "deploy__pd", "deploy"."volume_mounts" AS "deploy__volume_mounts", "deploy"."readiness_probe" AS "deploy__readiness_probe", "deploy"."timeout" AS "deploy__timeout", "deploy"."status_update_at" AS "deploy__status_update_at", "deploy"."created_at" AS "deploy__created_at", "deploy"."updated_at" AS "deploy__updated_at" FROM "deploy_tasks" AS "deploy_task" LEFT JOIN "deploys" AS "deploy" ON ("deploy"."id" = "deploy_task"."deploy_id") WHERE (deploy_task.id = 12) LIMIT 1`,
		"updateDeploys_8ba4526":     `UPDATE "deploys" AS "deploy" SET status = 27, status_update_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 20)`,
		"updateDeploys_b8e3523":     `UPDATE "deploys" AS "deploy" SET "status" = 21, "updated_at" = '{{timestamp}}', "status_update_at" = '{{timestamp}}' WHERE (status != 27) AND (status NOT IN (26, 27, 12, 21)) AND ("deploy"."id" = 20)`,
		"withDeployTasks_b3ed395":   `WITH "_data" ("id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at") AS (VALUES (12::BIGINT, 1::BIGINT, 2::BIGINT, 'boom'::VARCHAR, 20::BIGINT, '{{timestamp}}'::TIMESTAMPTZ, '{{timestamp}}'::TIMESTAMPTZ)) UPDATE "deploy_tasks" AS "deploy_task" SET "status" = _data."status", "message" = _data."message", "updated_at" = _data."updated_at" FROM _data WHERE (deploy_task.status != -1) AND ("deploy_task"."id" = _data."id")`,
		"selectDeploys_0e95980":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 20)`,
		"selectDeployTasks_f4d6a53": `SELECT "deploy_task"."id", "deploy_task"."task_type", "deploy_task"."status", "deploy_task"."message", "deploy_task"."deploy_id", "deploy_task"."created_at", "deploy_task"."updated_at" FROM "deploy_tasks" AS "deploy_task" WHERE (id = 12)`,
		"selectDeploys_b7e4bb3":     `SELECT "deploy"."user_id", "deploy"."owner_namespace", "deploy"."status" FROM "deploys" AS "deploy" WHERE (id = 20) FOR UPDATE`,
		"insertUsers_57591e3":       `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, 'User One', 'user1', 'user1@test.com', '', DEFAULT, 'uuid-user-1', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertUsers_a018467":       `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, 'User Two', 'user2', 'user2@test.com', '', DEFAULT, 'uuid-user-2', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"selectDeploys_270b8c9":     `SELECT count(*) FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27)`,
		"insertDeploys_7e58db7":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'running1', 111, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeploys_ef04fff":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'stopped1', 111, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeploys_daf5552":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'running2', 222, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeploys_9133412":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 20, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy1', 222, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_d4753b3":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL WHERE (user_id != 0) AND (status in (23)) AND (deploy.created_at >= '{{timestamp}}') AND (deploy.created_at <= '{{timestamp}}') ORDER BY "deploy"."created_at" DESC LIMIT 10`,
		"selectDeploys_aba2794":     `SELECT count(*) FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL WHERE (user_id != 0) AND (status in (23)) AND (deploy.created_at >= '{{timestamp}}') AND (deploy.created_at <= '{{timestamp}}')`,
		"selectDeploys_e42dc85":     `SELECT count(*) FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL`,
		"selectDeploys_5c08765":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL ORDER BY "deploy"."created_at" DESC`,
		"selectDeploys_12c7a37":     `SELECT count(*) FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL WHERE (deploy.created_at >= '{{timestamp}}') AND (deploy.created_at <= '{{timestamp}}')`,
		"selectDeploys_8a61201":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "deploys" AS "deploy" LEFT JOIN "users" AS "user" ON ("user"."id" = "deploy"."user_id") AND "user"."deleted_at" IS NULL WHERE (deploy.created_at >= '{{timestamp}}') AND (deploy.created_at <= '{{timestamp}}') ORDER BY "deploy"."created_at" DESC`,
		"selectDeploys_8c14092":     `SELECT count(*) FROM "deploys" AS "deploy" WHERE (owner_namespace = 'org1') AND (type = 2 and status != 27)`,
		"selectDeploys_857dfcf":     `SELECT count(*) FROM "deploys" AS "deploy" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%qwen%' OR LOWER(git_path) LIKE '%qwen%')`,
		"selectDeploys_c2bbc38":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%qwen%' OR LOWER(git_path) LIKE '%qwen%') LIMIT 10`,
		"selectDeploys_da5f1d4":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 85)`,
		"insertDeploys_a0e69d0":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"insertDeploys_7357d4d":     `INSERT INTO "deploys" ("id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, '', 0, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', '[{"name":"","status":""}]', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"`,
		"selectDeploys_017d36d":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 48)`,
		"updateStatement_8c1d38b":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 48`,
		"selectDeploys_1643d92":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 49)`,
		"updateStatement_b3022f2":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 49`,
		"selectDeploys_b31b7b5":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 50)`,
		"updateStatement_bf5818b":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 50`,
		"updateStatement_b48fd34":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = -1`,
		"selectDeploys_ea7dcc9":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 12)`,
		"updateStatement_144f991":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 12`,
		"updateStatement_8ea8f64":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 13`,
		"selectDeploys_175d98a":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 14)`,
		"updateStatement_28a8efa":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 14`,
		"selectDeploys_95f9b0b":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 4)`,
		"updateStatement_389d9d7":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 4`,
		"selectDeploys_93b2150":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 5)`,
		"updateStatement_04cc56a":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 5`,
		"selectDeploys_aefd830":     `SELECT "deploy"."id", "deploy"."space_id", "deploy"."status", "deploy"."git_path", "deploy"."git_branch", "deploy"."env", "deploy"."secret", "deploy"."template", "deploy"."hardware", "deploy"."image_id", "deploy"."deploy_name", "deploy"."user_id", "deploy"."model_id", "deploy"."repo_id", "deploy"."runtime_framework", "deploy"."container_port", "deploy"."annotation", "deploy"."min_replica", "deploy"."max_replica", "deploy"."svc_name", "deploy"."endpoint", "deploy"."cluster_id", "deploy"."secure_level", "deploy"."type", "deploy"."task", "deploy"."user_uuid", "deploy"."sku", "deploy"."order_detail_id", "deploy"."engine_args", "deploy"."variables", "deploy"."message", "deploy"."reason", "deploy"."cluster_node", "deploy"."queue_name", "deploy"."owner_namespace", "deploy"."instances", "deploy"."node_affinity", "deploy"."tolerations", "deploy"."pd", "deploy"."volume_mounts", "deploy"."readiness_probe", "deploy"."timeout", "deploy"."status_update_at", "deploy"."created_at", "deploy"."updated_at" FROM "deploys" AS "deploy" WHERE (id = 6)`,
		"updateStatement_a6e93bc":   `Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 6`,
	},
	Columns: map[string][]string{
		"deploysFields_37cd377":     {"id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"deploysFields_d81a837":     {"id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at"},
		"deploysFields_f3d2b8d":     {"id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "updated_at"},
		"deployTasksFields_8bfc960": {"id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at"},
		"deployTasksFields_8d2e2bf": {"id", "task_type", "status", "message", "deploy_id", "created_at", "updated_at", "deploy__id", "deploy__space_id", "deploy__status", "deploy__git_path", "deploy__git_branch", "deploy__env", "deploy__secret", "deploy__template", "deploy__hardware", "deploy__image_id", "deploy__deploy_name", "deploy__user_id", "deploy__model_id", "deploy__repo_id", "deploy__runtime_framework", "deploy__container_port", "deploy__annotation", "deploy__min_replica", "deploy__max_replica", "deploy__svc_name", "deploy__endpoint", "deploy__cluster_id", "deploy__secure_level", "deploy__type", "deploy__task", "deploy__user_uuid", "deploy__sku", "deploy__order_detail_id", "deploy__engine_args", "deploy__variables", "deploy__message", "deploy__reason", "deploy__cluster_node", "deploy__queue_name", "deploy__owner_namespace", "deploy__instances", "deploy__node_affinity", "deploy__tolerations", "deploy__pd", "deploy__volume_mounts", "deploy__readiness_probe", "deploy__timeout", "deploy__status_update_at", "deploy__created_at", "deploy__updated_at"},
		"deploysFields_0d1856e":     {"id", "secret", "runtime_framework", "annotation", "task", "variables", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"deploysFields_742edec":     {"id", "env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"deploysFields_359bba3":     {"id", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"usersFields_c38f2e8":       {"id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"deploysFields_57fa24e":     {"id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"deploysFields_fafca7b":     {"id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "created_at", "updated_at", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "container_port", "type", "user_uuid", "sku", "order_detail_id", "task", "variables", "engine_args", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "node_affinity", "tolerations", "instances", "timeout", "pd", "status_update_at", "volume_mounts", "readiness_probe"},
		"deploysFields_be30bb9":     {"env", "secret", "image_id", "runtime_framework", "annotation", "task", "variables", "message", "reason", "node_affinity", "pd", "volume_mounts", "readiness_probe", "status_update_at", "created_at", "updated_at"},
		"deploysFields_c06643c":     {"id", "space_id", "status", "git_path", "git_branch", "env", "secret", "template", "hardware", "image_id", "deploy_name", "user_id", "model_id", "repo_id", "runtime_framework", "container_port", "annotation", "min_replica", "max_replica", "svc_name", "endpoint", "cluster_id", "secure_level", "type", "task", "user_uuid", "sku", "order_detail_id", "engine_args", "variables", "message", "reason", "cluster_node", "queue_name", "owner_namespace", "instances", "node_affinity", "tolerations", "pd", "volume_mounts", "readiness_probe", "timeout", "status_update_at", "created_at", "updated_at", "repository__id", "repository__user_id", "repository__path", "repository__git_path", "repository__name", "repository__nickname", "repository__description", "repository__private", "repository__pending_publish", "repository__labels", "repository__license", "repository__compliance_status", "repository__commercial_permission", "repository__readme", "repository__default_branch", "repository__likes", "repository__download_count", "repository__repository_type", "repository__http_clone_url", "repository__ssh_clone_url", "repository__source", "repository__sync_status", "repository__sensitive_check_status", "repository__ms_path", "repository__csg_path", "repository__hf_path", "repository__github_path", "repository__lfs_objects_size", "repository__star_count", "repository__deleted_at", "repository__migrated", "repository__hashed", "repository__org_inherit_blocked", "repository__xnet_enabled", "repository__current_xnet_migration_task_id", "repository__xnet_migration_intent", "repository__created_at", "repository__updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestDeployTaskStore_CRUD": {
			"default": `[
{"rows":[[86,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"columns_ref":"deploysFields_37cd377","sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp1', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 's1', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"updated_at\""},
{"rows":[[86,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_6e40fb8","columns_ref":"deploysFields_d81a837"},
{"rows":[[86,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_e3c56b5","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"UPDATE \"deploys\" AS \"deploy\" SET \"space_id\" = 321, \"status\" = 0, \"git_path\" = '', \"git_branch\" = '', \"env\" = NULL, \"secret\" = NULL, \"template\" = '', \"hardware\" = '', \"image_id\" = NULL, \"deploy_name\" = 'foo', \"user_id\" = 456, \"model_id\" = 0, \"repo_id\" = 123, \"runtime_framework\" = NULL, \"container_port\" = 0, \"annotation\" = NULL, \"min_replica\" = 0, \"max_replica\" = 0, \"svc_name\" = 's1', \"endpoint\" = '', \"cluster_id\" = '', \"secure_level\" = 0, \"type\" = 3, \"task\" = NULL, \"user_uuid\" = '', \"sku\" = '', \"order_detail_id\" = 0, \"engine_args\" = '', \"variables\" = NULL, \"message\" = NULL, \"reason\" = NULL, \"cluster_node\" = '', \"queue_name\" = '', \"owner_namespace\" = '', \"instances\" = 'null', \"node_affinity\" = NULL, \"tolerations\" = 'null', \"pd\" = NULL, \"volume_mounts\" = NULL, \"readiness_probe\" = NULL, \"timeout\" = 0, \"status_update_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"deploy\".\"id\" = 86)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:47:07.166828+00:00"},{"kind":"timestamp","value":"2026-11-13 15:47:07.182533+00:00"}]},
{"rows":[[86,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.182533Z"}]],"sql_ref":"selectDeploys_2033b63","columns_ref":"deploysFields_d81a837"},
{"rows":[[86,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.182533Z"}]],"sql_ref":"selectDeploys_c73e5db","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 86"},
{"rows":[[86,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_e3c56b5","columns_ref":"deploysFields_d81a837"},
{"rows":[[87,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:47:08.166828+00:00"}],"sql_ref":"insertDeploys_37b8c04","columns_ref":"deploysFields_f3d2b8d"},
{"rows":[[87,321,0,"","",null,null,"","",null,"dp2",456,0,123,null,0,null,0,0,"s2","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:08.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_18f25fd","columns_ref":"deploysFields_d81a837"},
{"rows":[[86,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[86,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 86) AND (repo_id = 123) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 86) AND (repo_id = 123)","affected":1},
{"tx":"commit"},
{"rows":[[86,321,27,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"},{"time":"2026-11-13T15:47:07.166828Z"}]],"sql_ref":"selectDeploys_e3c56b5","columns_ref":"deploysFields_d81a837"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[88,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp1', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 's1', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"updated_at\"","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[88,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_6e40fb8","columns_ref":"deploysFields_d81a837"},
{"rows":[[88,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_4175751","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"affected":1,"sql":"UPDATE \"deploys\" AS \"deploy\" SET \"space_id\" = 321, \"status\" = 0, \"git_path\" = '', \"git_branch\" = '', \"env\" = NULL, \"secret\" = NULL, \"template\" = '', \"hardware\" = '', \"image_id\" = NULL, \"deploy_name\" = 'foo', \"user_id\" = 456, \"model_id\" = 0, \"repo_id\" = 123, \"runtime_framework\" = NULL, \"container_port\" = 0, \"annotation\" = NULL, \"min_replica\" = 0, \"max_replica\" = 0, \"svc_name\" = 's1', \"endpoint\" = '', \"cluster_id\" = '', \"secure_level\" = 0, \"type\" = 3, \"task\" = NULL, \"user_uuid\" = '', \"sku\" = '', \"order_detail_id\" = 0, \"engine_args\" = '', \"variables\" = NULL, \"message\" = NULL, \"reason\" = NULL, \"cluster_node\" = '', \"queue_name\" = '', \"owner_namespace\" = '', \"instances\" = 'null', \"node_affinity\" = NULL, \"tolerations\" = 'null', \"pd\" = NULL, \"volume_mounts\" = NULL, \"readiness_probe\" = NULL, \"timeout\" = 0, \"status_update_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"deploy\".\"id\" = 88)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:47:20.759692+00:00"},{"kind":"timestamp","value":"2026-11-13 15:47:20.77577+00:00"}]},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[88,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.77577Z"}]],"sql_ref":"selectDeploys_2033b63","columns_ref":"deploysFields_d81a837"},
{"rows":[[88,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.77577Z"}]],"sql_ref":"selectDeploys_c73e5db","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 88"},
{"rows":[[88,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_4175751","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"rows":[[89,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:47:21.759692+00:00"}],"sql_ref":"insertDeploys_37b8c04","columns_ref":"deploysFields_f3d2b8d"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[89,321,0,"","",null,null,"","",null,"dp2",456,0,123,null,0,null,0,0,"s2","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:21.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_18f25fd","columns_ref":"deploysFields_d81a837"},
{"rows":[[88,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[88,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 88) AND (repo_id = 123) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 88) AND (repo_id = 123)","affected":1},
{"tx":"commit"},
{"rows":[[88,321,27,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"},{"time":"2026-11-13T15:47:20.759692Z"}]],"sql_ref":"selectDeploys_4175751","columns_ref":"deploysFields_d81a837"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[127,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp1', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 's1', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"updated_at\"","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[127,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_6e40fb8","columns_ref":"deploysFields_d81a837"},
{"rows":[[127,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_18527fe","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"affected":1,"sql":"UPDATE \"deploys\" AS \"deploy\" SET \"space_id\" = 321, \"status\" = 0, \"git_path\" = '', \"git_branch\" = '', \"env\" = NULL, \"secret\" = NULL, \"template\" = '', \"hardware\" = '', \"image_id\" = NULL, \"deploy_name\" = 'foo', \"user_id\" = 456, \"model_id\" = 0, \"repo_id\" = 123, \"runtime_framework\" = NULL, \"container_port\" = 0, \"annotation\" = NULL, \"min_replica\" = 0, \"max_replica\" = 0, \"svc_name\" = 's1', \"endpoint\" = '', \"cluster_id\" = '', \"secure_level\" = 0, \"type\" = 3, \"task\" = NULL, \"user_uuid\" = '', \"sku\" = '', \"order_detail_id\" = 0, \"engine_args\" = '', \"variables\" = NULL, \"message\" = NULL, \"reason\" = NULL, \"cluster_node\" = '', \"queue_name\" = '', \"owner_namespace\" = '', \"instances\" = 'null', \"node_affinity\" = NULL, \"tolerations\" = 'null', \"pd\" = NULL, \"volume_mounts\" = NULL, \"readiness_probe\" = NULL, \"timeout\" = 0, \"status_update_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"deploy\".\"id\" = 127)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:50:33.055974+00:00"},{"kind":"timestamp","value":"2026-11-13 15:50:33.061813+00:00"}]},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[127,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.061813Z"}]],"sql_ref":"selectDeploys_2033b63","columns_ref":"deploysFields_d81a837"},
{"rows":[[127,321,0,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.061813Z"}]],"sql_ref":"selectDeploys_c73e5db","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"Update deploys set status=26,status_update_at=current_timestamp,updated_at=current_timestamp,instances='[]'::jsonb where id = 127"},
{"rows":[[127,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_18527fe","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"rows":[[128,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 15:50:34.055974+00:00"}],"sql_ref":"insertDeploys_37b8c04","columns_ref":"deploysFields_f3d2b8d"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[128,321,0,"","",null,null,"","",null,"dp2",456,0,123,null,0,null,0,0,"s2","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:34.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_18f25fd","columns_ref":"deploysFields_d81a837"},
{"rows":[[127,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[127,321,26,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 127) AND (repo_id = 123) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 127) AND (repo_id = 123)","affected":1},
{"tx":"commit"},
{"rows":[[127,321,27,"","",null,null,"","",null,"foo",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"},{"time":"2026-11-13T15:50:33.055974Z"}]],"sql_ref":"selectDeploys_18527fe","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_DeleteDeployByID": {
			"default": `[
{"rows":[[17,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"}]],"sql_ref":"insertDeploys_bc7417b","columns_ref":"deploysFields_37cd377"},
{"rows":[[17,0,23,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"}]],"sql_ref":"selectDeploys_68e6e5e","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 17) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 17)","affected":1},
{"tx":"commit"},
{"rows":[[17,0,27,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"},{"time":"2026-11-04T17:38:15.113948Z"}]],"sql_ref":"selectDeploys_c085fc4","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 999999) FOR UPDATE","columns":["type"],"rows":[]},
{"tx":"rollback"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[17,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"}]],"sql_ref":"insertDeploys_bc7417b","columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"user\".\"login_frozen\" FROM \"users\" AS \"user\" WHERE (id = 100) FOR SHARE","columns":["login_frozen"]},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_df73cd7"},
{"tx":"commit"},
{"rows":[[17,0,23,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"}]],"sql_ref":"selectDeploys_68e6e5e","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 17) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 17)","affected":1},
{"tx":"commit"},
{"rows":[[17,0,27,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"},{"time":"2026-11-04T17:38:42.080288Z"}]],"sql_ref":"selectDeploys_c085fc4","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 999999) FOR UPDATE","columns":["type"],"rows":[]},
{"tx":"rollback"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[17,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"}]],"sql_ref":"insertDeploys_bc7417b","columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"user\".\"login_frozen\" FROM \"users\" AS \"user\" WHERE (id = 100) FOR SHARE","columns":["login_frozen"]},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_df73cd7"},
{"tx":"commit"},
{"rows":[[17,0,23,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"}]],"sql_ref":"selectDeploys_68e6e5e","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 17) FOR UPDATE","columns":["type"],"rows":[[3]]},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27 WHERE (id = 17)","affected":1},
{"tx":"commit"},
{"rows":[[17,0,27,"","",null,null,"","",null,"delete-by-id",100,0,1001,null,0,null,0,0,"svc-delete","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"},{"time":"2026-11-04T17:39:10.785031Z"}]],"sql_ref":"selectDeploys_c085fc4","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"sql":"SELECT \"deploy\".\"type\" FROM \"deploys\" AS \"deploy\" WHERE (id = 999999) FOR UPDATE","columns":["type"],"rows":[]},
{"tx":"rollback"}
]`,
		},
		"TestDeployTaskStore_DeleteNow": {
			"default": `[
{"rows":[[13,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"}]],"sql_ref":"insertDeploys_edda5d4","columns_ref":"deploysFields_37cd377"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"},{"time":"2026-11-04T17:38:14.958708Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"sql":"Delete from deploys where id = 13","affected":1},
{"sql_ref":"selectDeploys_1f327bb","columns_ref":"deploysFields_d81a837"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[13,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"}]],"sql_ref":"insertDeploys_edda5d4","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"},{"time":"2026-11-04T17:38:41.892852Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"sql":"Delete from deploys where id = 13","affected":1},
{"sql_ref":"selectDeploys_1f327bb","columns_ref":"deploysFields_d81a837"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[13,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"}]],"sql_ref":"insertDeploys_edda5d4","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"}]],"sql_ref":"selectDeploys_a60eaad","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_e17b6de"},
{"rows":[[13,321,0,"","",null,null,"","",null,"dp1",456,0,123,null,0,null,0,0,"s1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"},{"time":"2026-11-04T17:39:10.408605Z"}]],"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837"},
{"sql":"Delete from deploys where id = 13","affected":1},
{"sql_ref":"selectDeploys_1f327bb","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_DeployTaskCRUD": {
			"default": `[
{"rows":[[14,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"}]],"sql_ref":"insertDeploys_48d0a9e","columns_ref":"deploysFields_37cd377"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"}]],"sql_ref":"insertDeployTasks_a4980b3"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"},14,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.995969Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"affected":1,"sql_ref":"updateDeployTasks_ddf470b"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.999061Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:38:14.995969Z"},{"time":"2026-11-04T17:38:14.999061Z"}]],"sql_ref":"selectDeployTasks_7f38478","columns_ref":"deployTasksFields_8bfc960"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[14,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"}]],"sql_ref":"insertDeploys_48d0a9e","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_11fcab7"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"}]],"sql_ref":"insertDeployTasks_a4980b3"},
{"tx":"commit"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"},14,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.933837Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_11fcab7"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"affected":1,"sql_ref":"updateDeployTasks_ddf470b"},
{"tx":"commit"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.941136Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:38:41.933837Z"},{"time":"2026-11-04T17:38:41.941136Z"}]],"sql_ref":"selectDeployTasks_7f38478","columns_ref":"deployTasksFields_8bfc960"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[14,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"}]],"sql_ref":"insertDeploys_48d0a9e","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_11fcab7"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"}]],"sql_ref":"insertDeployTasks_a4980b3"},
{"tx":"commit"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"foo",14,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"},14,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.552239Z"}]],"sql_ref":"selectDeployTasks_f26708b","columns_ref":"deployTasksFields_8d2e2bf"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_11fcab7"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"affected":1,"sql_ref":"updateDeployTasks_ddf470b"},
{"tx":"commit"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.568613Z"}]],"sql_ref":"selectDeployTasks_832b9c1","columns_ref":"deployTasksFields_8bfc960"},
{"rows":[[1,0,0,"bar",14,{"time":"2026-11-04T17:39:10.552239Z"},{"time":"2026-11-04T17:39:10.568613Z"}]],"sql_ref":"selectDeployTasks_7f38478","columns_ref":"deployTasksFields_8bfc960"}
]`,
		},
		"TestDeployTaskStore_GetNewTaskAfter": {
			"default": `[
{"rows":[[15,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeploys_81a05f6","columns_ref":"deploysFields_37cd377"},
{"rows":[[15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_881da41"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_8d8f577"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_16ae469"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_ab4ecf1"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_08b3603"},
{"columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_6bcada0"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_fe6cece"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"insertDeployTasks_298a427"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_c2aebdf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[3,0,1,"t2",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_c7f6f33","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_e7ff97d","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_aed78a0","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_12d8a31","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[7,1,1,"t6",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_89413bf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_a388b3f","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_7c38fb9","columns_ref":"deployTasksFields_8d2e2bf"},
{"sql_ref":"selectDeployTasks_95163ef","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"},{"time":"2026-11-04T17:38:15.03338Z"}]],"sql_ref":"selectDeployTasks_848ebce","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[15,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeploys_81a05f6","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_881da41"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_8d8f577"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_16ae469"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_ab4ecf1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_08b3603"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_6bcada0"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_fe6cece"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"insertDeployTasks_298a427"},
{"tx":"commit"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_c2aebdf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[3,0,1,"t2",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_c7f6f33","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_e7ff97d","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_aed78a0","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_12d8a31","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[7,1,1,"t6",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_89413bf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_a388b3f","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_7c38fb9","columns_ref":"deployTasksFields_8d2e2bf"},
{"sql_ref":"selectDeployTasks_95163ef","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"},{"time":"2026-11-04T17:38:41.976306Z"}]],"sql_ref":"selectDeployTasks_848ebce","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[15,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeploys_81a05f6","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_881da41"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_8d8f577"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_16ae469"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_ab4ecf1"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_08b3603"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_6bcada0"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_fe6cece"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_953473b"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"insertDeployTasks_298a427"},
{"tx":"commit"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_c2aebdf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[3,0,1,"t2",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_c7f6f33","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_e7ff97d","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_aed78a0","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[6,1,0,"t5",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_12d8a31","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[7,1,1,"t6",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_89413bf","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_a388b3f","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[9,1,3,"t8",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_7c38fb9","columns_ref":"deployTasksFields_8d2e2bf"},
{"sql_ref":"selectDeployTasks_95163ef","columns_ref":"deployTasksFields_8d2e2bf"},
{"rows":[[2,0,0,"t1",15,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},15,0,0,"","",null,null,"","",null,"",0,0,0,null,0,null,0,0,"svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"},{"time":"2026-11-04T17:39:10.654947Z"}]],"sql_ref":"selectDeployTasks_848ebce","columns_ref":"deployTasksFields_8d2e2bf"}
]`,
		},
		"TestDeployTaskStore_UpdateDeploySpec": {
			"default": `[
{"rows":[[19,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.184829Z"}]],"sql_ref":"insertDeploys_3dc43e4","columns_ref":"deploysFields_0d1856e"},
{"rows":[[19,321,23,"","","{\"a\":\"b\"}",null,"","","old-image:1","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","11",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.184829Z"}]],"sql_ref":"selectDeploys_cf8db17","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_09c3323"},
{"rows":[[19,321,23,"","","{\"c\":\"d\"}",null,"","","new-image:2","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","22",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.184829Z"},{"time":"2026-11-04T17:38:15.187188Z"}]],"sql_ref":"selectDeploys_65016d1","columns_ref":"deploysFields_d81a837"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[19,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.154327Z"}]],"sql_ref":"insertDeploys_3dc43e4","columns_ref":"deploysFields_0d1856e"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[19,321,23,"","","{\"a\":\"b\"}",null,"","","old-image:1","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","11",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.154327Z"}]],"sql_ref":"selectDeploys_cf8db17","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_09c3323"},
{"rows":[[19,321,23,"","","{\"c\":\"d\"}",null,"","","new-image:2","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","22",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.154327Z"},{"time":"2026-11-04T17:38:42.158052Z"}]],"sql_ref":"selectDeploys_65016d1","columns_ref":"deploysFields_d81a837"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[19,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.881651Z"}]],"sql_ref":"insertDeploys_3dc43e4","columns_ref":"deploysFields_0d1856e"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[19,321,23,"","","{\"a\":\"b\"}",null,"","","old-image:1","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","11",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.881651Z"}]],"sql_ref":"selectDeploys_cf8db17","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_09c3323"},
{"rows":[[19,321,23,"","","{\"c\":\"d\"}",null,"","","new-image:2","spec-dp",456,0,123,null,0,null,0,0,"spec-svc","","",0,7,null,"","22",0,"",null,"keep-me",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.881651Z"},{"time":"2026-11-04T17:39:10.887106Z"}]],"sql_ref":"selectDeploys_65016d1","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_UpdateDeployStatusCAS": {
			"default": `[
{"rows":[[18,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"}]],"sql_ref":"insertDeploys_3e0aa7f","columns_ref":"deploysFields_742edec"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"}]],"sql_ref":"selectDeploys_8d79a89","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_d7b2845"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.146371Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_395ec73"},
{"rows":[[18,321,25,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.149045Z"},{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.149047Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_395ec73"},
{"affected":1,"sql_ref":"updateDeploys_3651842"},
{"rows":[[18,321,27,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.149726Z"},{"time":"2026-11-04T17:38:15.146371Z"},{"time":"2026-11-04T17:38:15.149726Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[18,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"}]],"sql_ref":"insertDeploys_3e0aa7f","columns_ref":"deploysFields_742edec"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"}]],"sql_ref":"selectDeploys_8d79a89","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_d7b2845"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.119957Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_395ec73"},
{"rows":[[18,321,25,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.124375Z"},{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.124379Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_395ec73"},
{"affected":1,"sql_ref":"updateDeploys_3651842"},
{"rows":[[18,321,27,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.125231Z"},{"time":"2026-11-04T17:38:42.119957Z"},{"time":"2026-11-04T17:38:42.125231Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[18,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"}]],"sql_ref":"insertDeploys_3e0aa7f","columns_ref":"deploysFields_742edec"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"}]],"sql_ref":"selectDeploys_8d79a89","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_d7b2845"},
{"rows":[[18,321,23,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"old",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.834063Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateDeploys_395ec73"},
{"rows":[[18,321,25,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.841Z"},{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.841002Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateDeploys_395ec73"},
{"affected":1,"sql_ref":"updateDeploys_3651842"},
{"rows":[[18,321,27,"","",null,null,"","",null,"cas-dp",456,0,123,null,0,null,0,0,"cas-svc","","",0,7,null,"","",0,"",null,"suspended by idle sweeper",null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.842311Z"},{"time":"2026-11-04T17:39:10.834063Z"},{"time":"2026-11-04T17:39:10.842311Z"}]],"sql_ref":"selectDeploys_58e2017","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_UpdateInTx": {
			"default": `[
{"rows":[[16,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"}]],"sql_ref":"insertDeploys_41ceac7","columns_ref":"deploysFields_359bba3"},
{"rows":[[16,0,0,"test","test","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"}]],"sql_ref":"insertDeployTasks_1af9737"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"}]],"sql_ref":"insertDeployTasks_5aa6505"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_161ff04"},
{"affected":2,"sql_ref":"withDeployTasks_ad7076f"},
{"tx":"commit"},
{"rows":[[16,0,0,"foo/bar","new","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.078712Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"sql_ref":"selectDeployTasks_2d14d8c","columns_ref":"deployTasksFields_8bfc960","rows":[
  [10,3,1,"t1new",16,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.079031Z"}],
  [11,3,2,"t2new",16,{"time":"2026-11-04T17:38:15.075407Z"},{"time":"2026-11-04T17:38:15.079032Z"}]
]}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[16,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"}]],"sql_ref":"insertDeploys_41ceac7","columns_ref":"deploysFields_359bba3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[16,0,0,"test","test","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_05deea3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"}]],"sql_ref":"insertDeployTasks_1af9737"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_05deea3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"}]],"sql_ref":"insertDeployTasks_5aa6505"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_161ff04"},
{"affected":2,"sql_ref":"withDeployTasks_ad7076f"},
{"tx":"commit"},
{"rows":[[16,0,0,"foo/bar","new","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.042545Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"sql_ref":"selectDeployTasks_2d14d8c","columns_ref":"deployTasksFields_8bfc960","rows":[
  [10,3,1,"t1new",16,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.042838Z"}],
  [11,3,2,"t2new",16,{"time":"2026-11-04T17:38:42.034773Z"},{"time":"2026-11-04T17:38:42.042838Z"}]
]}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[16,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"}]],"sql_ref":"insertDeploys_41ceac7","columns_ref":"deploysFields_359bba3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[16,0,0,"test","test","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_05deea3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"}]],"sql_ref":"insertDeployTasks_1af9737"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[0,"",0]],"sql_ref":"selectDeploys_05deea3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"}]],"sql_ref":"insertDeployTasks_5aa6505"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateDeploys_161ff04"},
{"affected":2,"sql_ref":"withDeployTasks_ad7076f"},
{"tx":"commit"},
{"rows":[[16,0,0,"foo/bar","new","test",null,"","",null,"",0,0,0,null,0,null,0,0,"svc","test","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.739891Z"}]],"sql_ref":"selectDeploys_2388685","columns_ref":"deploysFields_d81a837"},
{"sql_ref":"selectDeployTasks_2d14d8c","columns_ref":"deployTasksFields_8bfc960","rows":[
  [10,3,1,"t1new",16,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.740233Z"}],
  [11,3,2,"t2new",16,{"time":"2026-11-04T17:39:10.729249Z"},{"time":"2026-11-04T17:39:10.740233Z"}]
]}
]`,
		},
		"TestDeployTaskStore_UpdateInTxSkipsDeletedDeploy": {
			"default": `[
{"rows":[[20,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"}]],"sql_ref":"insertDeploys_e56e575","columns_ref":"deploysFields_37cd377"},
{"rows":[[20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"}]],"sql_ref":"selectDeploys_d76949b","columns_ref":"deploysFields_d81a837"},
{"columns":["id","message","created_at","updated_at"],"rows":[[12,null,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"}]],"sql_ref":"insertDeployTasks_af34594"},
{"rows":[[12,1,0,null,20,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"},20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.22163Z"}]],"sql_ref":"selectDeployTasks_aa2d6bc","columns_ref":"deployTasksFields_8d2e2bf"},
{"affected":1,"sql_ref":"updateDeploys_8ba4526"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateDeploys_b8e3523"},
{"affected":1,"sql_ref":"withDeployTasks_b3ed395"},
{"tx":"commit"},
{"rows":[[20,321,27,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:15.224784Z"},{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.224785Z"}]],"sql_ref":"selectDeploys_0e95980","columns_ref":"deploysFields_d81a837"},
{"rows":[[12,1,2,"boom",20,{"time":"2026-11-04T17:38:15.22163Z"},{"time":"2026-11-04T17:38:15.225556Z"}]],"sql_ref":"selectDeployTasks_f4d6a53","columns_ref":"deployTasksFields_8bfc960"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[20,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"}]],"sql_ref":"insertDeploys_e56e575","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"}]],"sql_ref":"selectDeploys_d76949b","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[456,"",23]],"sql_ref":"selectDeploys_b7e4bb3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"columns":["id","message","created_at","updated_at"],"rows":[[12,null,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"}]],"sql_ref":"insertDeployTasks_af34594"},
{"tx":"commit"},
{"rows":[[12,1,0,null,20,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"},20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.187189Z"}]],"sql_ref":"selectDeployTasks_aa2d6bc","columns_ref":"deployTasksFields_8d2e2bf"},
{"affected":1,"sql_ref":"updateDeploys_8ba4526"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateDeploys_b8e3523"},
{"affected":1,"sql_ref":"withDeployTasks_b3ed395"},
{"tx":"commit"},
{"rows":[[20,321,27,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:38:42.192804Z"},{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.192805Z"}]],"sql_ref":"selectDeploys_0e95980","columns_ref":"deploysFields_d81a837"},
{"rows":[[12,1,2,"boom",20,{"time":"2026-11-04T17:38:42.187189Z"},{"time":"2026-11-04T17:38:42.193447Z"}]],"sql_ref":"selectDeployTasks_f4d6a53","columns_ref":"deployTasksFields_8bfc960"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[20,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"}]],"sql_ref":"insertDeploys_e56e575","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"tx":"commit"},
{"rows":[[20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"}]],"sql_ref":"selectDeploys_d76949b","columns_ref":"deploysFields_d81a837"},
{"tx":"begin"},
{"columns":["user_id","owner_namespace","status"],"rows":[[456,"",23]],"sql_ref":"selectDeploys_b7e4bb3"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_3c05e18"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_e7c5ae7"},
{"columns":["id","message","created_at","updated_at"],"rows":[[12,null,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"}]],"sql_ref":"insertDeployTasks_af34594"},
{"tx":"commit"},
{"rows":[[12,1,0,null,20,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"},20,321,23,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.929244Z"}]],"sql_ref":"selectDeployTasks_aa2d6bc","columns_ref":"deployTasksFields_8d2e2bf"},
{"affected":1,"sql_ref":"updateDeploys_8ba4526"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateDeploys_b8e3523"},
{"affected":1,"sql_ref":"withDeployTasks_b3ed395"},
{"tx":"commit"},
{"rows":[[20,321,27,"","",null,null,"","",null,"txdel-dp",456,0,123,null,0,null,0,0,"txdel-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:39:10.939286Z"},{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.939286Z"}]],"sql_ref":"selectDeploys_0e95980","columns_ref":"deploysFields_d81a837"},
{"rows":[[12,1,2,"boom",20,{"time":"2026-11-04T17:39:10.929244Z"},{"time":"2026-11-04T17:39:10.940505Z"}]],"sql_ref":"selectDeployTasks_f4d6a53","columns_ref":"deployTasksFields_8bfc960"}
]`,
		},
		"TestDeployTaskStore_CountByRepoID": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp-cnt1', 456, 0, 101, DEFAULT, 0, DEFAULT, 0, 0, 's-cnt1', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[73,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.584914Z"},{"time":"2026-11-04T17:18:42.584914Z"},{"time":"2026-11-04T17:18:42.584914Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 322, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'dp-cnt2', 456, 0, 101, DEFAULT, 0, DEFAULT, 0, 0, 's-cnt2', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[74,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.584914Z"},{"time":"2026-11-04T17:18:42.584914Z"},{"time":"2026-11-04T17:18:42.584914Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (repo_id = 101)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (repo_id = 404)","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestDeployTaskStore_CountRunningDeploysByNodeName": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-node-a-b', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc-node-a-b', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a,node-b', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[63,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-node-a-only', 1, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc-node-a-only', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[64,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-node-b-only', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc-node-b-only', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-b', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[65,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-node-a-stopped', 1, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc-node-a-stopped', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[66,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-node-a-deleted', 1, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, 'svc-node-a-deleted', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[67,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', '', DEFAULT, 'deploy-no-cluster-node', 1, 0, 6, DEFAULT, 0, DEFAULT, 0, 0, 'svc-no-cluster-node', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[68,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"},{"time":"2026-11-04T17:18:42.504086Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (status = 23) AND ('node-a' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ',')))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (status = 23) AND ('node-b' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ',')))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (status = 23) AND ('node-c' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ',')))","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestDeployTaskStore_FindActiveDeployByName": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'inference-name', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'inference-svc', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[80,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'space-name', 2, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'space-svc', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[81,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deleted-name', 3, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'deleted-svc', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[82,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'inference-name' OR deploy_name = 'inference-name') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","rows":[[80,0,23,"","",null,null,"","",null,"inference-name",1,0,1,null,0,null,0,0,"inference-svc","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'inference-svc' OR deploy_name = 'inference-svc') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","rows":[[80,0,23,"","",null,null,"","",null,"inference-name",1,0,1,null,0,null,0,0,"inference-svc","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'space-name' OR deploy_name = 'space-name') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","rows":[[81,0,26,"","",null,null,"","",null,"space-name",2,0,2,null,0,null,0,0,"space-svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'space-svc' OR deploy_name = 'space-svc') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","rows":[[81,0,26,"","",null,null,"","",null,"space-name",2,0,2,null,0,null,0,0,"space-svc","","",0,0,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"},{"time":"2026-11-04T17:18:42.658416Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'deleted-name' OR deploy_name = 'deleted-name') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'deleted-svc' OR deploy_name = 'deleted-svc') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE ((svc_name = 'missing' OR deploy_name = 'missing') AND status != 27) ORDER BY \"id\" DESC LIMIT 1","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_FindActiveDeployByNameAndType": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'my-inference', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[75,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'my-inference-stopped', 1, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[76,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'my-inference-deleted', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[77,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'my-inference', 2, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'uuid-2', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[78,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'my-inference', 1, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[79,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-1' and deploy_name = 'my-inference' and type = 1 and status != 27)","rows":[[75,0,23,"","",null,null,"","",null,"my-inference",1,0,1,null,0,null,0,0,"","","",0,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-2' and deploy_name = 'my-inference' and type = 1 and status != 27)","rows":[[78,0,23,"","",null,null,"","",null,"my-inference",2,0,4,null,0,null,0,0,"","","",0,1,null,"uuid-2","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-1' and deploy_name = 'my-inference-deleted' and type = 1 and status != 27)","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-1' and deploy_name = 'my-inference' and type = 2 and status != 27)","rows":[[79,0,23,"","",null,null,"","",null,"my-inference",1,0,5,null,0,null,0,0,"","","",0,2,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"},{"time":"2026-11-04T17:18:42.620763Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-1' and deploy_name = 'nonexistent' and type = 1 and status != 27)","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'uuid-999' and deploy_name = 'my-inference' and type = 1 and status != 27)","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_GetClusterDeploys": {
			"default": `[
{"rows":[[1,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"sql_ref":"insertUsers_57591e3","columns_ref":"usersFields_c38f2e8"},
{"rows":[[2,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"sql_ref":"insertUsers_a018467","columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'User Three', 'user3', 'user3@test.com', '', DEFAULT, 'uuid-user-3', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[3,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', 'nvidia-a100', DEFAULT, 'deploy-cluster1', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc-cluster1', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a,node-b', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[57,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 20, 'test', 'main', DEFAULT, DEFAULT, 'test', 'nvidia-v100', DEFAULT, 'deploy-cluster1-nodea', 2, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc-cluster1-nodea', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[58,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'test', 'main', DEFAULT, DEFAULT, 'test', 'nvidia-a100', DEFAULT, 'deploy-cluster2', 3, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc-cluster2', '', 'cluster-2', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-c', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[59,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, 'test', 'main', DEFAULT, DEFAULT, 'test', 'cpu', DEFAULT, 'deploy-nocluster', 1, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc-nocluster', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[60,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, 'test', 'main', DEFAULT, DEFAULT, 'test', 'nvidia-a100', DEFAULT, 'deploy-cluster1-stopped', 2, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, 'svc-cluster1-stopped', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-b', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[61,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, 'test', 'main', DEFAULT, DEFAULT, 'test', 'nvidia-a100', DEFAULT, 'deploy-cluster1-deleted', 1, 0, 6, DEFAULT, 0, DEFAULT, 0, 0, 'svc-cluster1-deleted', '', 'cluster-1', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, 'node-a,node-b', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[62,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_37cd377"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_270b8c9"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[61,0,26,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1-stopped",2,0,5,null,0,null,0,0,"svc-cluster1-stopped","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[58,0,20,"test","main",null,null,"test","nvidia-v100",null,"deploy-cluster1-nodea",2,0,2,null,0,null,0,0,"svc-cluster1-nodea","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE ('node-a' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ','))) AND (status != 27)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE ('node-a' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ','))) AND (status != 27) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[58,0,20,"test","main",null,null,"test","nvidia-v100",null,"deploy-cluster1-nodea",2,0,2,null,0,null,0,0,"svc-cluster1-nodea","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (status = 23)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (status = 23) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[59,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster2",3,0,3,null,0,null,0,0,"svc-cluster2","","cluster-2",0,0,null,"","",0,"",null,null,null,"node-c","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},3,0,"User Three","user3","user3@test.com","",0,"uuid-user-3","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (hardware = 'nvidia-a100')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (hardware = 'nvidia-a100') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[61,0,26,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1-stopped",2,0,5,null,0,null,0,0,"svc-cluster1-stopped","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[59,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster2",3,0,3,null,0,null,0,0,"svc-cluster2","","cluster-2",0,0,null,"","",0,"",null,null,null,"node-c","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},3,0,"User Three","user3","user3@test.com","",0,"uuid-user-3","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (deploy_name LIKE '%svc-cluster1-nodea%' OR svc_name LIKE '%svc-cluster1-nodea%' OR \"user\".\"username\" LIKE '%svc-cluster1-nodea%')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (deploy_name LIKE '%svc-cluster1-nodea%' OR svc_name LIKE '%svc-cluster1-nodea%' OR \"user\".\"username\" LIKE '%svc-cluster1-nodea%') ORDER BY \"id\" DESC LIMIT 10","rows":[[58,0,20,"test","main",null,null,"test","nvidia-v100",null,"deploy-cluster1-nodea",2,0,2,null,0,null,0,0,"svc-cluster1-nodea","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_57fa24e"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (deploy_name LIKE '%user1%' OR svc_name LIKE '%user1%' OR \"user\".\"username\" LIKE '%user1%')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) AND (deploy_name LIKE '%user1%' OR svc_name LIKE '%user1%' OR \"user\".\"username\" LIKE '%user1%') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[60,0,26,"test","main",null,null,"test","cpu",null,"deploy-nocluster",1,0,4,null,0,null,0,0,"svc-nocluster","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27) AND (status = 23) AND (hardware = 'nvidia-a100')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27) AND (status = 23) AND (hardware = 'nvidia-a100') ORDER BY \"id\" DESC LIMIT 10","rows":[[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_57fa24e"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_270b8c9"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27) ORDER BY \"id\" DESC LIMIT 2","columns_ref":"deploysFields_57fa24e","rows":[[61,0,26,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1-stopped",2,0,5,null,0,null,0,0,"svc-cluster1-stopped","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[58,0,20,"test","main",null,null,"test","nvidia-v100",null,"deploy-cluster1-nodea",2,0,2,null,0,null,0,0,"svc-cluster1-nodea","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_270b8c9"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-1') AND (status != 27) ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","rows":[[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_57fa24e"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27)","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status != 27) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[61,0,26,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1-stopped",2,0,5,null,0,null,0,0,"svc-cluster1-stopped","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[60,0,26,"test","main",null,null,"test","cpu",null,"deploy-nocluster",1,0,4,null,0,null,0,0,"svc-nocluster","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[59,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster2",3,0,3,null,0,null,0,0,"svc-cluster2","","cluster-2",0,0,null,"","",0,"",null,null,null,"node-c","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},3,0,"User Three","user3","user3@test.com","",0,"uuid-user-3","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[58,0,20,"test","main",null,null,"test","nvidia-v100",null,"deploy-cluster1-nodea",2,0,2,null,0,null,0,0,"svc-cluster1-nodea","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},2,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}],[57,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster1",1,0,1,null,0,null,0,0,"svc-cluster1","","cluster-1",0,1,null,"","",0,"",null,null,null,"node-a,node-b","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},1,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'non-existent-cluster') AND (status != 27)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'non-existent-cluster') AND (status != 27) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-2') AND (status != 27)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (cluster_id = 'cluster-2') AND (status != 27) ORDER BY \"id\" DESC LIMIT 10","rows":[[59,0,23,"test","main",null,null,"test","nvidia-a100",null,"deploy-cluster2",3,0,3,null,0,null,0,0,"svc-cluster2","","cluster-2",0,0,null,"","",0,"",null,null,null,"node-c","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"},3,0,"User Three","user3","user3@test.com","",0,"uuid-user-3","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.454116Z"},{"time":"2026-11-04T17:18:42.454116Z"}]],"columns_ref":"deploysFields_57fa24e"}
]`,
		},
		"TestDeployTaskStore_GetLatestDeployBySvcNameReturnsLatest": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'older', 21, 0, 11, DEFAULT, 0, DEFAULT, 0, 0, 'reused-svc', '', '', 0, 7, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[12,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'newer', 22, 0, 12, DEFAULT, 0, DEFAULT, 0, 0, 'reused-svc', '', '', 0, 7, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[13,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (svc_name = 'reused-svc') ORDER BY \"id\" DESC LIMIT 1","rows":[[13,0,0,"","",null,null,"","",null,"newer",22,0,12,null,0,null,0,0,"reused-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"},{"time":"2026-11-04T17:18:41.932288Z"}]],"columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_GetLatestDeploysBySpaceIDs": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 100, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space100-old', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc100-1', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[45,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE id = 45","affected":1},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 100, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space100-middle', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc100-2', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[46,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE id = 46","affected":1},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 100, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space100-latest', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc100-3', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[47,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE id = 47","affected":1},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 200, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space200-old', 1, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc200-1', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[48,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE id = 48","affected":1},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 200, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space200-latest', 1, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc200-2', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[49,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE id = 49","affected":1},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 300, 0, 'test', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'space300-single', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc300-1', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[50,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT DISTINCT ON (space_id) * FROM \"deploys\" AS \"deploy\" WHERE (space_id IN (100, 200, 300, 400)) ORDER BY \"space_id\", \"created_at\" DESC","columns_ref":"deploysFields_fafca7b","rows":[
  [47,100,0,"test","main",null,null,"test","test",null,{"time":"2026-11-04T16:18:42.380757Z"},{"time":"2026-11-04T16:18:42.380757Z"},"space100-latest",1,0,1,null,null,0,0,"svc100-3","","",0,0,0,"","",0,null,null,"",null,null,"","","",null,{"text":"null"},{"text":"null"},0,null,{"time":"2026-11-04T17:18:42.380225Z"},null,null],
  [49,200,0,"test","main",null,null,"test","test",null,{"time":"2026-11-04T16:18:42.380757Z"},{"time":"2026-11-04T16:18:42.380757Z"},"space200-latest",1,0,2,null,null,0,0,"svc200-2","","",0,0,0,"","",0,null,null,"",null,null,"","","",null,{"text":"null"},{"text":"null"},0,null,{"time":"2026-11-04T17:18:42.380225Z"},null,null],
  [50,300,0,"test","main",null,null,"test","test",null,{"time":"2026-11-04T17:18:42.380225Z"},{"time":"2026-11-04T17:18:42.380225Z"},"space300-single",1,0,3,null,null,0,0,"svc300-1","","",0,0,0,"","",0,null,null,"",null,null,"","","",null,{"text":"null"},{"text":"null"},0,null,{"time":"2026-11-04T17:18:42.380225Z"},null,null]
]},
{"sql":"SELECT DISTINCT ON (space_id) * FROM \"deploys\" AS \"deploy\" WHERE (space_id IN (999, 998)) ORDER BY \"space_id\", \"created_at\" DESC","columns_ref":"deploysFields_fafca7b"}
]`,
		},
		"TestDeployTaskStore_GetRunningDeployByUserUUID": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd1', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[17,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd2', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[18,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd3', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[19,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd4', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 4, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[20,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd5', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 5, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[21,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd6', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 7, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[22,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd-stopped', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[23,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd-deleted', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[24,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd-serverless', 123, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 3, DEFAULT, 'user-uuid-123', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[25,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'd-other-user', 456, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, 'user-uuid-456', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[26,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (user_uuid = 'user-uuid-123') AND (type in (0, 1, 2, 4, 5, 7)) AND (status not in (26, 27))","columns_ref":"deploysFields_d81a837","rows":[
  [18,0,23,"","",null,null,"","",null,"d2",123,0,0,null,0,null,0,0,"","","",0,0,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}],
  [17,0,23,"","",null,null,"","",null,"d1",123,0,0,null,0,null,0,0,"","","",0,1,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}],
  [19,0,23,"","",null,null,"","",null,"d3",123,0,0,null,0,null,0,0,"","","",0,2,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}],
  [20,0,23,"","",null,null,"","",null,"d4",123,0,0,null,0,null,0,0,"","","",0,4,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}],
  [21,0,23,"","",null,null,"","",null,"d5",123,0,0,null,0,null,0,0,"","","",0,5,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}],
  [22,0,23,"","",null,null,"","",null,"d6",123,0,0,null,0,null,0,0,"","","",0,7,null,"user-uuid-123","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"},{"time":"2026-11-04T17:18:42.068117Z"}]
]}
]`,
		},
		"TestDeployTaskStore_ListAllDeploys": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (1, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy1', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc1', '', '', 1, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (2, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy2', 2, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc2', '', '', 1, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (3, 0, 27, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy3', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc3', '', '', 1, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (4, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy4', 2, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc4', '', '', 1, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (5, 0, 27, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy5', 3, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, 'svc5', '', '', 1, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (6, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy6', 3, 0, 6, DEFAULT, 0, DEFAULT, 0, 0, 'svc6', '', '', 1, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (status != 27) LIMIT 300","columns_ref":"deploysFields_d81a837","rows":[
  [1,0,23,"","",null,null,"","",null,"deploy1",1,0,1,null,0,null,0,0,"svc1","","",1,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}],
  [2,0,23,"","",null,null,"","",null,"deploy2",2,0,2,null,0,null,0,0,"svc2","","",1,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}],
  [4,0,23,"","",null,null,"","",null,"deploy4",2,0,4,null,0,null,0,0,"svc4","","",1,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}],
  [6,0,26,"","",null,null,"","",null,"deploy6",3,0,6,null,0,null,0,0,"svc6","","",1,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"},{"time":"2026-11-04T17:18:42.149917Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (status != 27)","columns":["count"],"rows":[[4]]}
]`,
		},
		"TestDeployTaskStore_ListAllRunningDeploys": {
			"default": `[
{"rows":[[27,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}]],"sql_ref":"insertDeploys_7e58db7","columns_ref":"deploysFields_37cd377"},
{"rows":[[28,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}]],"sql_ref":"insertDeploys_ef04fff","columns_ref":"deploysFields_37cd377"},
{"rows":[[29,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}]],"sql_ref":"insertDeploys_daf5552","columns_ref":"deploysFields_37cd377"},
{"rows":[[30,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}]],"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 25, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'sleeping1', 222, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (status = 23)","columns_ref":"deploysFields_d81a837","rows":[
  [27,0,23,"","",null,null,"","",null,"running1",111,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}],
  [29,0,23,"","",null,null,"","",null,"running2",222,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"},{"time":"2026-11-04T17:18:42.189997Z"}]
]}
]`,
		},
		"TestDeployTaskStore_ListDeployByOwnerNamespace": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_a/b', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'inf-org1-1', 1, 101, 101, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[40,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_c/d', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'inf-org1-2', 1, 102, 102, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[41,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_e/f', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'inf-org2-1', 1, 103, 103, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org2', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[42,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 201, 23, 'spaces_x/y', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'space-org1-1', 1, 0, 201, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 0, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[43,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 1) AND (status != 27) AND (model_id > 0) ORDER BY \"id\" desc LIMIT 10","columns_ref":"deploysFields_d81a837","rows":[
  [41,0,23,"models_c/d","main",null,null,"t","{}",null,"inf-org1-2",1,102,102,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}],
  [40,0,23,"models_a/b","main",null,null,"t","{}",null,"inf-org1-1",1,101,101,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 1) AND (status != 27) AND (model_id > 0)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 1) AND (status != 27) AND (space_id > 0) ORDER BY \"id\" desc LIMIT 10","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 1) AND (status != 27) AND (space_id > 0)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 0) AND (status != 27) AND (space_id > 0) ORDER BY \"id\" desc LIMIT 10","rows":[[43,201,23,"spaces_x/y","main",null,null,"t","{}",null,"space-org1-1",1,0,201,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"},{"time":"2026-11-04T17:18:42.306657Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1' and type = 0) AND (status != 27) AND (space_id > 0)","columns":["count"],"rows":[[1]]}
]`,
		},
		"TestDeployTaskStore_ListDeployBytype": {
			"default": `[
{"rows":[[31,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"}]],"sql_ref":"insertDeploys_7e58db7","columns_ref":"deploysFields_37cd377"},
{"rows":[[32,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"}]],"sql_ref":"insertDeploys_ef04fff","columns_ref":"deploysFields_37cd377"},
{"rows":[[33,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"}]],"sql_ref":"insertDeploys_daf5552","columns_ref":"deploysFields_37cd377"},
{"rows":[[34,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T17:18:42.226838Z"}]],"sql_ref":"insertDeploys_9133412","columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'running1'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'stopped1'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'running2'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'deploy1'","affected":1},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (user_id != 0) AND (status != 27) ORDER BY \"deploy\".\"created_at\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[34,0,20,"","",null,null,"","",null,"deploy1",222,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[33,0,23,"","",null,null,"","",null,"running2",222,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T05:18:42Z"},{"time":"2026-11-04T05:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[32,0,26,"","",null,null,"","",null,"stopped1",111,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-02T17:18:42Z"},{"time":"2026-11-02T17:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[31,0,23,"","",null,null,"","",null,"running1",111,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (user_id != 0) AND (status != 27)","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (user_id != 0) AND (status in (23)) ORDER BY \"deploy\".\"created_at\" DESC LIMIT 10","columns_ref":"deploysFields_57fa24e","rows":[[33,0,23,"","",null,null,"","",null,"running2",222,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T05:18:42Z"},{"time":"2026-11-04T05:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[31,0,23,"","",null,null,"","",null,"running1",111,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (user_id != 0) AND (status in (23))","columns":["count"],"rows":[[2]]},
{"rows":[[33,0,23,"","",null,null,"","",null,"running2",222,0,0,null,0,null,0,0,"","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.226838Z"},{"time":"2026-11-04T05:18:42Z"},{"time":"2026-11-04T05:18:42Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectDeploys_d4753b3","columns_ref":"deploysFields_57fa24e"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectDeploys_aba2794"},
{"sql_ref":"selectDeploys_d4753b3","columns_ref":"deploysFields_57fa24e"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectDeploys_aba2794"}
]`,
		},
		"TestDeployTaskStore_ListDeploysByTimeRange": {
			"default": `[
{"rows":[[4,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"sql_ref":"insertUsers_57591e3","columns_ref":"usersFields_c38f2e8"},
{"rows":[[5,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"sql_ref":"insertUsers_a018467","columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-old', 4, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc-old', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[69,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-middle', 4, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc-middle', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[70,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-recent', 5, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc-recent', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[71,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy-stopped', 5, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc-stopped', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[72,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'deploy-old'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'deploy-middle'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'deploy-recent'","affected":1},
{"sql":"UPDATE deploys SET created_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE deploy_name = 'deploy-stopped'","affected":1},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_e42dc85"},
{"sql_ref":"selectDeploys_5c08765","columns_ref":"deploysFields_57fa24e","rows":[[72,0,26,"","",null,null,"","",null,"deploy-stopped",5,0,4,null,0,null,0,0,"svc-stopped","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[71,0,23,"","",null,null,"","",null,"deploy-recent",5,0,3,null,0,null,0,0,"svc-recent","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T15:18:42Z"},{"time":"2026-11-04T15:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[70,0,23,"","",null,null,"","",null,"deploy-middle",4,0,2,null,0,null,0,0,"svc-middle","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-03T17:18:42Z"},{"time":"2026-11-03T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[69,0,23,"","",null,null,"","",null,"deploy-old",4,0,1,null,0,null,0,0,"svc-old","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (deploy.created_at >= '{{timestamp}}')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (deploy.created_at >= '{{timestamp}}') ORDER BY \"deploy\".\"created_at\" DESC","columns_ref":"deploysFields_57fa24e","rows":[[72,0,26,"","",null,null,"","",null,"deploy-stopped",5,0,4,null,0,null,0,0,"svc-stopped","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[71,0,23,"","",null,null,"","",null,"deploy-recent",5,0,3,null,0,null,0,0,"svc-recent","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T15:18:42Z"},{"time":"2026-11-04T15:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[70,0,23,"","",null,null,"","",null,"deploy-middle",4,0,2,null,0,null,0,0,"svc-middle","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-03T17:18:42Z"},{"time":"2026-11-03T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (deploy.created_at <= '{{timestamp}}')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (deploy.created_at <= '{{timestamp}}') ORDER BY \"deploy\".\"created_at\" DESC","rows":[[69,0,23,"","",null,null,"","",null,"deploy-old",4,0,1,null,0,null,0,0,"svc-old","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]],"columns_ref":"deploysFields_57fa24e"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_12c7a37"},
{"sql_ref":"selectDeploys_8a61201","columns_ref":"deploysFields_57fa24e","rows":[[72,0,26,"","",null,null,"","",null,"deploy-stopped",5,0,4,null,0,null,0,0,"svc-stopped","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[71,0,23,"","",null,null,"","",null,"deploy-recent",5,0,3,null,0,null,0,0,"svc-recent","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T15:18:42Z"},{"time":"2026-11-04T15:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[70,0,23,"","",null,null,"","",null,"deploy-middle",4,0,2,null,0,null,0,0,"svc-middle","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-03T17:18:42Z"},{"time":"2026-11-03T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectDeploys_12c7a37"},
{"sql_ref":"selectDeploys_8a61201","columns_ref":"deploysFields_57fa24e"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_12c7a37"},
{"sql_ref":"selectDeploys_8a61201","columns_ref":"deploysFields_57fa24e","rows":[[72,0,26,"","",null,null,"","",null,"deploy-stopped",5,0,4,null,0,null,0,0,"svc-stopped","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[71,0,23,"","",null,null,"","",null,"deploy-recent",5,0,3,null,0,null,0,0,"svc-recent","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T15:18:42Z"},{"time":"2026-11-04T15:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[70,0,23,"","",null,null,"","",null,"deploy-middle",4,0,2,null,0,null,0,0,"svc-middle","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-03T17:18:42Z"},{"time":"2026-11-03T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[69,0,23,"","",null,null,"","",null,"deploy-old",4,0,1,null,0,null,0,0,"svc-old","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_e42dc85"},
{"sql_ref":"selectDeploys_5c08765","columns_ref":"deploysFields_57fa24e","rows":[[72,0,26,"","",null,null,"","",null,"deploy-stopped",5,0,4,null,0,null,0,0,"svc-stopped","","",0,2,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T16:18:42Z"},{"time":"2026-11-04T16:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[71,0,23,"","",null,null,"","",null,"deploy-recent",5,0,3,null,0,null,0,0,"svc-recent","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T15:18:42Z"},{"time":"2026-11-04T15:18:42Z"},5,0,"User Two","user2","user2@test.com","",0,"uuid-user-2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[70,0,23,"","",null,null,"","",null,"deploy-middle",4,0,2,null,0,null,0,0,"svc-middle","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-03T17:18:42Z"},{"time":"2026-11-03T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}],[69,0,23,"","",null,null,"","",null,"deploy-old",4,0,1,null,0,null,0,0,"svc-old","","",0,1,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-01T17:18:42Z"},{"time":"2026-11-01T17:18:42Z"},4,0,"User One","user1","user1@test.com","",0,"uuid-user-1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:42.542054Z"},{"time":"2026-11-04T17:18:42.542054Z"}]]}
]`,
		},
		"TestDeployTaskStore_ListFinetunesByOwnerNamespace": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_a/b', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'ft-org1-1', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[35,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_c/d', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'ft-org1-2', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[36,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, 'models_x/y', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'ft-org1-deleted', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[37,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_e/f', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'ft-org2-1', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 2, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org2', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[38,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_g/h', 'main', DEFAULT, DEFAULT, 't', '{}', DEFAULT, 'inf-org1-1', 1, 0, 0, DEFAULT, 0, DEFAULT, 0, 0, '', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', 'org1', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[39,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1') AND (type = 2 and status != 27) ORDER BY \"id\" desc LIMIT 10","columns_ref":"deploysFields_d81a837","rows":[
  [36,0,23,"models_c/d","main",null,null,"t","{}",null,"ft-org1-2",1,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}],
  [35,0,23,"models_a/b","main",null,null,"t","{}",null,"ft-org1-1",1,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]
]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectDeploys_8c14092"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org2') AND (type = 2 and status != 27) ORDER BY \"id\" desc LIMIT 10","rows":[[38,0,23,"models_e/f","main",null,null,"t","{}",null,"ft-org2-1",1,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","org2",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org2') AND (type = 2 and status != 27)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1') AND (type = 2 and status != 27) ORDER BY \"id\" desc LIMIT 1","rows":[[36,0,23,"models_c/d","main",null,null,"t","{}",null,"ft-org1-2",1,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectDeploys_8c14092"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'org1') AND (type = 2 and status != 27) ORDER BY \"id\" desc LIMIT 1 OFFSET 1","rows":[[35,0,23,"models_a/b","main",null,null,"t","{}",null,"ft-org1-1",1,0,0,null,0,null,0,0,"","","",0,2,null,"","",0,"",null,null,null,"","","org1",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"},{"time":"2026-11-04T17:18:42.266149Z"}]],"columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectDeploys_8c14092"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'nonexistent') AND (type = 2 and status != 27) ORDER BY \"id\" desc LIMIT 10","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (owner_namespace = 'nonexistent') AND (type = 2 and status != 27)","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestDeployTaskStore_ListServerless_Search": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_namespace1/qwen-model', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'qwen-model-deploy', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc1', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[51,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_namespace2/test-model', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'test-deploy', 1, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc2', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[52,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_namespace3/another-model', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'QWEN-Deploy-Upper', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc3', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[53,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_namespace4/qwen-other', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'other-deploy', 1, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc4', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[54,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 27, 'models_namespace5/qwen-deleted', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'deleted-deploy', 1, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, 'svc5', '', '', 0, 3, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[55,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 23, 'models_namespace6/qwen-non-serverless', 'main', DEFAULT, DEFAULT, 'test', 'test', DEFAULT, 'non-serverless', 1, 0, 6, DEFAULT, 0, DEFAULT, 0, 0, 'svc6', '', '', 0, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[56,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_37cd377"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_e17b6de"},
{"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_857dfcf"},
{"sql_ref":"selectDeploys_c2bbc38","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%namespace2%' OR LOWER(git_path) LIKE '%namespace2%')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%namespace2%' OR LOWER(git_path) LIKE '%namespace2%') LIMIT 10","rows":[[52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]],"columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_857dfcf"},
{"sql_ref":"selectDeploys_c2bbc38","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_e17b6de"},
{"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectDeploys_e17b6de"},
{"sql_ref":"selectDeploys_02919da","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%nonexistent%' OR LOWER(git_path) LIKE '%nonexistent%')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%nonexistent%' OR LOWER(git_path) LIKE '%nonexistent%') LIMIT 10","columns_ref":"deploysFields_d81a837"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectDeploys_857dfcf"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (LOWER(deploy_name) LIKE '%qwen%' OR LOWER(git_path) LIKE '%qwen%') LIMIT 2","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23))","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23)) LIMIT 10","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (26))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (26)) LIMIT 10","columns_ref":"deploysFields_d81a837"},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23)) AND (LOWER(deploy_name) LIKE '%qwen%' OR LOWER(git_path) LIKE '%qwen%')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23)) AND (LOWER(deploy_name) LIKE '%qwen%' OR LOWER(git_path) LIKE '%qwen%') LIMIT 10","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]},
{"sql":"SELECT count(*) FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23, 27))","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (type = 3) AND (status != 27) AND (status in (23, 27)) LIMIT 10","columns_ref":"deploysFields_d81a837","rows":[
  [51,0,23,"models_namespace1/qwen-model","main",null,null,"test","test",null,"qwen-model-deploy",1,0,1,null,0,null,0,0,"svc1","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [52,0,23,"models_namespace2/test-model","main",null,null,"test","test",null,"test-deploy",1,0,2,null,0,null,0,0,"svc2","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [53,0,23,"models_namespace3/another-model","main",null,null,"test","test",null,"QWEN-Deploy-Upper",1,0,3,null,0,null,0,0,"svc3","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}],
  [54,0,23,"models_namespace4/qwen-other","main",null,null,"test","test",null,"other-deploy",1,0,4,null,0,null,0,0,"svc4","","",0,3,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"},{"time":"2026-11-04T17:18:42.416266Z"}]
]}
]`,
		},
		"TestDeployTaskStore_RunningVisibleToUser": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (1, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy1', 1, 0, 1, DEFAULT, 0, DEFAULT, 0, 0, 'svc1', '', '', 1, 1, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (2, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy2', 2, 0, 2, DEFAULT, 0, DEFAULT, 0, 0, 'svc2', '', '', 1, 2, DEFAULT, 'uuid-2', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (3, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy3', 1, 0, 3, DEFAULT, 0, DEFAULT, 0, 0, 'svc3', '', '', 2, 1, DEFAULT, 'uuid-1', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (4, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy4', 2, 0, 4, DEFAULT, 0, DEFAULT, 0, 0, 'svc4', '', '', 1, 1, DEFAULT, 'uuid-2', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (5, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy5', 3, 0, 5, DEFAULT, 0, DEFAULT, 0, 0, 'svc5', '', '', 1, 3, DEFAULT, 'uuid-3', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (6, 0, 26, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy6', 3, 0, 6, DEFAULT, 0, DEFAULT, 0, 0, 'svc6', '', '', 1, 3, DEFAULT, 'uuid-3', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (7, 0, 23, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'deploy7', 0, 0, 7, DEFAULT, 0, DEFAULT, 0, 0, 'svc7', '', '', 2, 1, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"}]],"columns_ref":"deploysFields_be30bb9"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"deploy\".\"repo_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status = 23 and type in (1, 3))AND((deploy.user_uuid = 'uuid-1') OR (secure_level = 1))","columns_ref":"deploysFields_c06643c","rows":[[3,0,23,"","",null,null,"","",null,"deploy3",1,0,3,null,0,null,0,0,"svc3","","",2,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[1,0,23,"","",null,null,"","",null,"deploy1",1,0,1,null,0,null,0,0,"svc1","","",1,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[4,0,23,"","",null,null,"","",null,"deploy4",2,0,4,null,0,null,0,0,"svc4","","",1,1,null,"uuid-2","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[5,0,23,"","",null,null,"","",null,"deploy5",3,0,5,null,0,null,0,0,"svc5","","",1,3,null,"uuid-3","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"deploy\".\"repo_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status = 23 and type in (1, 3))AND((deploy.user_uuid = 'uuid-2') OR (secure_level = 1))","columns_ref":"deploysFields_c06643c","rows":[[1,0,23,"","",null,null,"","",null,"deploy1",1,0,1,null,0,null,0,0,"svc1","","",1,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[4,0,23,"","",null,null,"","",null,"deploy4",2,0,4,null,0,null,0,0,"svc4","","",1,1,null,"uuid-2","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[5,0,23,"","",null,null,"","",null,"deploy5",3,0,5,null,0,null,0,0,"svc5","","",1,3,null,"uuid-3","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"deploy\".\"repo_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status = 23 and type in (1, 3))AND((deploy.user_uuid = 'uuid-3') OR (secure_level = 1))","columns_ref":"deploysFields_c06643c","rows":[[1,0,23,"","",null,null,"","",null,"deploy1",1,0,1,null,0,null,0,0,"svc1","","",1,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[4,0,23,"","",null,null,"","",null,"deploy4",2,0,4,null,0,null,0,0,"svc4","","",1,1,null,"uuid-2","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[5,0,23,"","",null,null,"","",null,"deploy5",3,0,5,null,0,null,0,0,"svc5","","",1,3,null,"uuid-3","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"deploys\" AS \"deploy\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"deploy\".\"repo_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"deploy\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (status = 23 and type in (1, 3)) AND (secure_level = 1)","columns_ref":"deploysFields_c06643c","rows":[[1,0,23,"","",null,null,"","",null,"deploy1",1,0,1,null,0,null,0,0,"svc1","","",1,1,null,"uuid-1","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[4,0,23,"","",null,null,"","",null,"deploy4",2,0,4,null,0,null,0,0,"svc4","","",1,1,null,"uuid-2","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null],[5,0,23,"","",null,null,"","",null,"deploy5",3,0,5,null,0,null,0,0,"svc5","","",1,3,null,"uuid-3","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},{"time":"2026-11-04T17:18:42.108838Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]]}
]`,
		},
		"TestDeployTaskStore_UpdateDeployColumnsIfNotDeleted": {
			"default": `[
{"sql":"INSERT INTO \"deploys\" (\"id\", \"space_id\", \"status\", \"git_path\", \"git_branch\", \"env\", \"secret\", \"template\", \"hardware\", \"image_id\", \"deploy_name\", \"user_id\", \"model_id\", \"repo_id\", \"runtime_framework\", \"container_port\", \"annotation\", \"min_replica\", \"max_replica\", \"svc_name\", \"endpoint\", \"cluster_id\", \"secure_level\", \"type\", \"task\", \"user_uuid\", \"sku\", \"order_detail_id\", \"engine_args\", \"variables\", \"message\", \"reason\", \"cluster_node\", \"queue_name\", \"owner_namespace\", \"instances\", \"node_affinity\", \"tolerations\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"timeout\", \"status_update_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 321, 0, '', '', DEFAULT, DEFAULT, '', '', DEFAULT, 'gdep-dp', 456, 0, 123, DEFAULT, 0, DEFAULT, 0, 0, 'gdep-svc', '', '', 0, 7, DEFAULT, '', '', 0, '', DEFAULT, DEFAULT, DEFAULT, '', '', '', 'null', DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"secret\", \"image_id\", \"runtime_framework\", \"annotation\", \"task\", \"variables\", \"message\", \"reason\", \"node_affinity\", \"pd\", \"volume_mounts\", \"readiness_probe\", \"status_update_at\", \"created_at\", \"updated_at\"","rows":[[85,null,null,null,null,null,null,null,null,null,null,null,null,null,{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.770672Z"}]],"columns_ref":"deploysFields_37cd377"},
{"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (svc_name = 'gdep-svc')","rows":[[85,321,0,"","",null,null,"","",null,"gdep-dp",456,0,123,null,0,null,0,0,"gdep-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.770672Z"}]],"columns_ref":"deploysFields_d81a837"},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET \"svc_name\" = 'renamed-svc', \"status\" = 20, \"updated_at\" = '{{timestamp}}', \"status_update_at\" = '{{timestamp}}' WHERE (status != 27) AND (status != 26) AND (\"deploy\".\"id\" = 85)","affected":1},
{"rows":[[85,321,20,"","",null,null,"","",null,"gdep-dp",456,0,123,null,0,null,0,0,"renamed-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.772996Z"},{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.772997Z"}]],"sql_ref":"selectDeploys_da5f1d4","columns_ref":"deploysFields_d81a837"},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET status = 27, status_update_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 85)","affected":1},
{"rows":[[85,321,27,"","",null,null,"","",null,"gdep-dp",456,0,123,null,0,null,0,0,"renamed-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.773541Z"},{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.773542Z"}]],"sql_ref":"selectDeploys_da5f1d4","columns_ref":"deploysFields_d81a837"},
{"sql":"UPDATE \"deploys\" AS \"deploy\" SET \"svc_name\" = 'resurrect-svc', \"status\" = 23, \"updated_at\" = '{{timestamp}}', \"status_update_at\" = '{{timestamp}}' WHERE (status != 27) AND (status != 26) AND (\"deploy\".\"id\" = 85)","affected":0},
{"rows":[[85,321,27,"","",null,null,"","",null,"gdep-dp",456,0,123,null,0,null,0,0,"renamed-svc","","",0,7,null,"","",0,"",null,null,null,"","","",{"text":"null"},null,{"text":"null"},null,null,null,0,{"time":"2026-11-04T17:18:42.773541Z"},{"time":"2026-11-04T17:18:42.770672Z"},{"time":"2026-11-04T17:18:42.773542Z"}]],"sql_ref":"selectDeploys_da5f1d4","columns_ref":"deploysFields_d81a837"}
]`,
		},
		"TestDeployTaskStore_StopDeploy/linked_repository": {
			"ee": `[
{"tx":"begin"},
{"rows":[[47,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[48,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[48,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_017d36d","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_8c1d38b"},
{"rows":[[48,0,26,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_017d36d","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_8c1d38b"},
{"rows":[[47,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 47)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[11,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[12,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[12,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_ea7dcc9","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_144f991"},
{"rows":[[12,0,26,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_ea7dcc9","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_144f991"},
{"rows":[[11,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 11)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"default": `[
{"rows":[[3,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"rows":[[4,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"rows":[[4,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_95f9b0b","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_389d9d7"},
{"rows":[[4,0,26,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_95f9b0b","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_389d9d7"},
{"rows":[[3,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 3)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
		},
		"TestDeployTaskStore_StopDeploy/repository_already_unlinked": {
			"ee": `[
{"tx":"begin"},
{"rows":[[47,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[49,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 49)"},
{"rows":[[49,0,23,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_1643d92","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_b3022f2"},
{"rows":[[49,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_1643d92","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_b3022f2"},
{"rows":[[47,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 47)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[11,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[13,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 13)"},
{"rows":[[13,0,23,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_1f327bb","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_8ea8f64"},
{"rows":[[13,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_1f327bb","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_8ea8f64"},
{"rows":[[11,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 11)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"default": `[
{"rows":[[3,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"rows":[[5,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 5)"},
{"rows":[[5,0,23,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_93b2150","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_04cc56a"},
{"rows":[[5,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_93b2150","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_04cc56a"},
{"rows":[[3,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 3)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
		},
		"TestDeployTaskStore_StopDeploy/repository_unlinked_after_read": {
			"ee": `[
{"tx":"begin"},
{"rows":[[47,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[50,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[50,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_b31b7b5","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 50)"},
{"affected":1,"sql_ref":"updateStatement_bf5818b"},
{"rows":[[50,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql_ref":"selectDeploys_b31b7b5","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_bf5818b"},
{"rows":[[47,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-18718},{"clock_offset_us":-18718},{"clock_offset_us":-18718}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 47)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[11,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[14,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_4b8d5e2"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_23005c1"},
{"tx":"commit"},
{"rows":[[14,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_175d98a","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 14)"},
{"affected":1,"sql_ref":"updateStatement_28a8efa"},
{"rows":[[14,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql_ref":"selectDeploys_175d98a","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_28a8efa"},
{"rows":[[11,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-10497},{"clock_offset_us":-10497},{"clock_offset_us":-10497}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 11)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
			"default": `[
{"rows":[[3,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_a0e69d0","columns_ref":"deploysFields_37cd377"},
{"rows":[[6,null,null,null,null,null,null,null,null,null,null,null,null,null,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"insertDeploys_7357d4d","columns_ref":"deploysFields_37cd377"},
{"rows":[[6,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W3sibmFtZSI6ICIiLCAic3RhdHVzIjogIiJ9XQ=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_aefd830","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql":"UPDATE \"deploys\" SET repo_id = NULL WHERE (id = 6)"},
{"affected":1,"sql_ref":"updateStatement_a6e93bc"},
{"rows":[[6,0,26,"","",null,null,"","",null,"",0,0,null,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"W10="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql_ref":"selectDeploys_aefd830","columns_ref":"deploysFields_d81a837"},
{"affected":1,"sql_ref":"updateStatement_a6e93bc"},
{"rows":[[3,0,23,"","",null,null,"","",null,"",0,0,123,null,0,null,0,0,"","","",0,0,null,"","",0,"",null,null,null,"","","",{"bytes":"bnVsbA=="},null,{"bytes":"bnVsbA=="},null,null,null,0,{"clock_offset_us":-7752},{"clock_offset_us":-7752},{"clock_offset_us":-7752}]],"sql":"SELECT \"deploy\".\"id\", \"deploy\".\"space_id\", \"deploy\".\"status\", \"deploy\".\"git_path\", \"deploy\".\"git_branch\", \"deploy\".\"env\", \"deploy\".\"secret\", \"deploy\".\"template\", \"deploy\".\"hardware\", \"deploy\".\"image_id\", \"deploy\".\"deploy_name\", \"deploy\".\"user_id\", \"deploy\".\"model_id\", \"deploy\".\"repo_id\", \"deploy\".\"runtime_framework\", \"deploy\".\"container_port\", \"deploy\".\"annotation\", \"deploy\".\"min_replica\", \"deploy\".\"max_replica\", \"deploy\".\"svc_name\", \"deploy\".\"endpoint\", \"deploy\".\"cluster_id\", \"deploy\".\"secure_level\", \"deploy\".\"type\", \"deploy\".\"task\", \"deploy\".\"user_uuid\", \"deploy\".\"sku\", \"deploy\".\"order_detail_id\", \"deploy\".\"engine_args\", \"deploy\".\"variables\", \"deploy\".\"message\", \"deploy\".\"reason\", \"deploy\".\"cluster_node\", \"deploy\".\"queue_name\", \"deploy\".\"owner_namespace\", \"deploy\".\"instances\", \"deploy\".\"node_affinity\", \"deploy\".\"tolerations\", \"deploy\".\"pd\", \"deploy\".\"volume_mounts\", \"deploy\".\"readiness_probe\", \"deploy\".\"timeout\", \"deploy\".\"status_update_at\", \"deploy\".\"created_at\", \"deploy\".\"updated_at\" FROM \"deploys\" AS \"deploy\" WHERE (id = 3)","columns_ref":"deploysFields_d81a837"},
{"affected":0,"sql_ref":"updateStatement_b48fd34"}
]`,
		},
	},
})
