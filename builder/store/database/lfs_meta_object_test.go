package database_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

type xnetClaimQueryHook struct {
	query string
}

func (h *xnetClaimQueryHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if strings.Contains(event.Query, "JOIN repositories AS repository") && strings.Contains(event.Query, "FOR UPDATE") {
		h.query = event.Query
	}
	return ctx
}

func (*xnetClaimQueryHook) AfterQuery(context.Context, *bun.QueryEvent) {}

func createXnetIntentRepositories(t *testing.T, db *database.DB, repositoryIDs ...int64) {
	t.Helper()
	for _, repositoryID := range repositoryIDs {
		_, err := db.Core.NewInsert().Model(&database.Repository{
			ID: repositoryID, Path: fmt.Sprintf("xnet-intent/%d", repositoryID),
			GitPath: fmt.Sprintf("xnet-intent/%d.git", repositoryID), Name: fmt.Sprintf("repo-%d", repositoryID),
		}).Exec(context.Background())
		require.NoError(t, err)
	}
}

func activateXnetIntentRepositories(t *testing.T, db *database.DB, repositoryIDs ...int64) {
	t.Helper()
	createXnetIntentRepositories(t, db, repositoryIDs...)
	_, err := db.Core.NewUpdate().Model((*database.Repository)(nil)).
		Set("xnet_migration_intent = ?", database.XnetMigrationActive).
		Where("id IN (?)", bun.In(repositoryIDs)).Exec(context.Background())
	require.NoError(t, err)
}

func TestLfsMetaStore_ClaimXnetDispatchObjects(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 1, 2, 3, 4)
	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		LeaseDuration: 10 * time.Minute, MaxAttempts: 2,
	}))
	now := time.Now()
	expired := now.Add(-11 * time.Minute)
	active := now.Add(-9 * time.Minute)

	objects := []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "pending-1", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 1, Oid: "pending-2", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 2, Oid: "active", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &active, XnetDispatchAttempts: 1},
		{RepositoryID: 2, Oid: "expired", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 1},
		{RepositoryID: 3, Oid: "retryable", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 1},
		{RepositoryID: 3, Oid: "exhausted", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 2},
		{RepositoryID: 4, Oid: "completed", XnetUsed: true, XnetDispatchStatus: database.XnetDispatchCompleted},
	}
	for _, object := range objects {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 3, MaxAttempts: 2,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 3)
	require.Equal(t, []string{"pending-1", "pending-2", "expired"}, []string{claimed[0].Oid, claimed[1].Oid, claimed[2].Oid})
	for _, object := range claimed {
		require.Equal(t, database.XnetDispatchDispatched, object.XnetDispatchStatus)
		require.WithinDuration(t, now, *object.XnetDispatchedAt, 5*time.Second)
		if object.Oid == "expired" {
			require.Equal(t, 2, object.XnetDispatchAttempts)
		} else {
			require.Equal(t, 1, object.XnetDispatchAttempts)
		}
	}

	second, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 2,
	})
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.Equal(t, "retryable", second[0].Oid)
	require.Equal(t, 2, second[0].XnetDispatchAttempts)
}

// Deleted repositories must not consume claim capacity or retry attempts while
// their LFS rows await asynchronous deletion.
func TestLfsMetaStore_ClaimExcludesSoftDeletedRepositories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 9141, 9142)
	expired := time.Now().Add(-time.Hour)
	objects := []database.LfsMetaObject{
		{RepositoryID: 9141, Oid: "deleted-pending", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 9141, Oid: "deleted-retry", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 1},
		{RepositoryID: 9141, Oid: "deleted-expired", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchAttempts: 1, XnetDispatchedAt: &expired},
		{RepositoryID: 9142, Oid: "live-pending", XnetDispatchStatus: database.XnetDispatchPending},
	}
	_, err := db.Core.NewInsert().Model(&objects).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewUpdate().Model((*database.Repository)(nil)).Set("deleted_at = NOW()").Where("id = ?", 9141).Exec(ctx)
	require.NoError(t, err)
	for _, repositoryID := range []*int64{nil, &objects[0].RepositoryID} {
		claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
			RepositoryID: repositoryID, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
		})
		require.NoError(t, err)
		if repositoryID == nil {
			require.Len(t, claimed, 1)
			require.Equal(t, "live-pending", claimed[0].Oid)
		} else {
			require.Empty(t, claimed)
		}
	}
	var unchanged []database.LfsMetaObject
	require.NoError(t, db.Core.NewSelect().Model(&unchanged).Where("repository_id = ?", 9141).Order("id ASC").Scan(ctx))
	require.Len(t, unchanged, 3)
	for i, object := range unchanged {
		require.Equal(t, objects[i].XnetDispatchStatus, object.XnetDispatchStatus)
		require.Equal(t, objects[i].XnetDispatchAttempts, object.XnetDispatchAttempts)
	}
}

func TestLfsMetaStore_RepositoryIntentScopesGlobalClaim(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 9101, 9102)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 9101, Oid: "active-repository"},
		{RepositoryID: 9102, Oid: "inactive-repository"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}
	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		LeaseDuration: 10 * time.Minute, MaxAttempts: 3, RepositoryID: 9101,
	}))

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, "active-repository", claimed[0].Oid)
}

func TestLfsMetaStore_ClaimQualifiesJoinedOrderAndLockTarget(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 9151)
	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 9151, Oid: "qualified-claim"})
	require.NoError(t, err)
	hook := &xnetClaimQueryHook{}
	db.BunDB.AddQueryHook(hook)

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Contains(t, hook.query, `ORDER BY "lfs_meta_object"."id" ASC`)
	require.Contains(t, hook.query, `FOR UPDATE OF lfs_meta_object SKIP LOCKED`)
}

func TestLfsMetaStore_RepositoryPauseExcludesFutureObjects(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 9201)

	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		LeaseDuration: 10 * time.Minute, MaxAttempts: 3, RepositoryID: 9201,
	}))
	require.NoError(t, pauseXnetDispatchForTest(ctx, db, 9201))
	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 9201, Oid: "created-after-repository-stop"})
	require.NoError(t, err)

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)
}

func TestLfsMetaStore_StopAllExcludesFutureObjects(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 9301)

	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		LeaseDuration: 10 * time.Minute, MaxAttempts: 3, RepositoryID: 9301,
	}))
	require.NoError(t, database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 9301, Oid: "created-after-stop-all"})
	require.NoError(t, err)

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)
}

func TestLfsMetaStore_ExpireExhaustedXnetDispatchesReturnsOnlyNewlyExpiredRepositories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)

	now := time.Now()
	expired := now.Add(-2 * time.Minute)
	active := now
	objects := []database.LfsMetaObject{
		{RepositoryID: 7, Oid: "expired-a", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 2},
		{RepositoryID: 7, Oid: "expired-b", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 2},
		{RepositoryID: 8, Oid: "active", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &active, XnetDispatchAttempts: 2},
		{RepositoryID: 9, Oid: "retryable", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 1},
	}
	for _, object := range objects {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	repositories, err := store.ExpireExhaustedXnetDispatches(ctx, database.XnetDispatchExpiry{
		LeaseDuration: time.Minute,
		MaxAttempts:   2,
		Limit:         2,
	})
	require.NoError(t, err)
	require.Equal(t, []int64{7}, repositories)

	// The transition is one-shot, so an idle heartbeat does not repeatedly sync
	// repositories that were exhausted by an earlier batch.
	repositories, err = store.ExpireExhaustedXnetDispatches(ctx, database.XnetDispatchExpiry{
		LeaseDuration: time.Minute,
		MaxAttempts:   2,
		Limit:         2,
	})
	require.NoError(t, err)
	require.Empty(t, repositories)
}

func TestLfsMetaStore_XnetDispatchIgnoresSkewedCallerClock(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)

	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 1,
		Oid:          "clock-skew",
	})
	require.NoError(t, err)

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: time.Now().Add(-24 * time.Hour), LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)

	// A replica whose clock is far ahead must not consider the database lease expired.
	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: time.Now().Add(24 * time.Hour), LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	stats, err := store.GetXnetDispatchStats(ctx, database.XnetDispatchStatsQuery{
		Now: time.Now().Add(24 * time.Hour), LeaseDuration: 10 * time.Minute, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Equal(t, 1, stats.Active)
	require.Zero(t, stats.Retryable)
}

func TestLfsMetaStore_CompleteXnetDispatchIsIdempotent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Now().Add(-time.Minute)

	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 123, Oid: "complete-me", XnetDispatchStatus: database.XnetDispatchDispatched,
		XnetDispatchedAt: &dispatchedAt, XnetDispatchAttempts: 1,
	})
	require.NoError(t, err)

	for range 2 {
		err = store.CompleteXnetDispatch(ctx, 123, "complete-me")
		require.NoError(t, err)
	}

	object, err := store.FindByOID(ctx, 123, "complete-me")
	require.NoError(t, err)
	require.True(t, object.XnetUsed)
	require.Equal(t, database.XnetDispatchCompleted, object.XnetDispatchStatus)
	require.Nil(t, object.XnetDispatchedAt)
	require.Equal(t, 1, object.XnetDispatchAttempts)
}

func TestLfsMetaStore_XnetDispatchStatsAndFailure(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	now := time.Now()
	active := now.Add(-time.Minute)
	expired := now.Add(-20 * time.Minute)

	objects := []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "pending", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 1, Oid: "active", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &active, XnetDispatchAttempts: 1},
		{RepositoryID: 1, Oid: "expired", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 1},
		{RepositoryID: 1, Oid: "retryable", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 1},
		{RepositoryID: 1, Oid: "exhausted", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 2},
		{RepositoryID: 1, Oid: "completed", XnetUsed: true, XnetDispatchStatus: database.XnetDispatchCompleted},
	}
	for _, object := range objects {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}
	activeClaim, err := store.FindByOID(ctx, 1, "active")
	require.NoError(t, err)

	stats, err := store.GetXnetDispatchStats(ctx, database.XnetDispatchStatsQuery{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 2,
	})
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchStats{
		Active: 1, Retryable: 3, Exhausted: 1, Completed: 1,
		ExhaustedByRepository: map[int64]int{1: 1},
	}, stats)

	_, err = store.FailXnetDispatch(ctx, *activeClaim)
	require.NoError(t, err)
	failed, err := store.FindByOID(ctx, 1, "active")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchFailed, failed.XnetDispatchStatus)
	require.Nil(t, failed.XnetDispatchedAt)
}

func TestLfsMetaStore_FailedDispatchWaitsForBackoff(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)
	claimAt := time.Now()

	created, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 1,
		Oid:          "retry-with-backoff",
	})
	require.NoError(t, err)
	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: claimAt, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 5,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, 1, claimed[0].XnetDispatchAttempts)

	_, err = store.FailXnetDispatch(ctx, claimed[0])
	require.NoError(t, err)
	failed, err := store.FindByOID(ctx, 1, created.Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchFailed, failed.XnetDispatchStatus)
	require.NotNil(t, failed.XnetNextAttemptAt)

	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now:           failed.XnetNextAttemptAt.Add(-time.Nanosecond),
		LeaseDuration: 10 * time.Minute,
		Limit:         1,
		MaxAttempts:   5,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute,
		Limit:         1,
		MaxAttempts:   5,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)
	_, err = db.Operator.Core.NewUpdate().Model((*database.LfsMetaObject)(nil)).
		Set("xnet_next_attempt_at = clock_timestamp() - INTERVAL '1 microsecond'").
		Where("id = ?", created.ID).Exec(ctx)
	require.NoError(t, err)
	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute,
		Limit:         1,
		MaxAttempts:   5,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, 2, claimed[0].XnetDispatchAttempts)
}

func TestLfsMetaStore_FailureBackoffIncreasesWithAttempts(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Now()

	created, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID:         1,
		Oid:                  "exponential-backoff",
		XnetDispatchStatus:   database.XnetDispatchDispatched,
		XnetDispatchAttempts: 2,
		XnetDispatchedAt:     &dispatchedAt,
	})
	require.NoError(t, err)
	created, err = store.FindByOID(ctx, created.RepositoryID, created.Oid)
	require.NoError(t, err)
	failureRecordedAt := time.Now()
	_, err = store.FailXnetDispatch(ctx, *created)
	require.NoError(t, err)

	failed, err := store.FindByOID(ctx, 1, created.Oid)
	require.NoError(t, err)
	require.NotNil(t, failed.XnetNextAttemptAt)
	require.GreaterOrEqual(t, failed.XnetNextAttemptAt.Sub(failureRecordedAt), 2*time.Minute-time.Second)
	require.Less(t, failed.XnetNextAttemptAt.Sub(failureRecordedAt), 2*time.Minute+time.Second)
}

func TestLfsMetaStore_FailureBackoffIsCappedForLargeAttemptCount(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Now()

	created, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID:         1,
		Oid:                  "capped-backoff",
		XnetDispatchStatus:   database.XnetDispatchDispatched,
		XnetDispatchAttempts: 100,
		XnetDispatchedAt:     &dispatchedAt,
	})
	require.NoError(t, err)
	created, err = store.FindByOID(ctx, created.RepositoryID, created.Oid)
	require.NoError(t, err)
	failureRecordedAt := time.Now()
	_, err = store.FailXnetDispatch(ctx, *created)
	require.NoError(t, err)

	failed, err := store.FindByOID(ctx, 1, created.Oid)
	require.NoError(t, err)
	require.NotNil(t, failed.XnetNextAttemptAt)
	require.GreaterOrEqual(t, failed.XnetNextAttemptAt.Sub(failureRecordedAt), 30*time.Minute-time.Second)
	require.Less(t, failed.XnetNextAttemptAt.Sub(failureRecordedAt), 30*time.Minute+time.Second)
}

func TestLfsMetaStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.TODO()

	store := database.NewLfsMetaObjectStoreWithDB(db)
	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "foobar",
	})
	require.Nil(t, err)

	obj := &database.LfsMetaObject{}
	err = db.Core.NewSelect().Model(obj).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foobar", obj.Oid)

	obj, err = store.FindByOID(ctx, 123, "foobar")
	require.Nil(t, err)
	require.Equal(t, "foobar", obj.Oid)

	objs, err := store.FindByRepoID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, 1, len(objs))
	require.Equal(t, "foobar", objs[0].Oid)

	objs, err = store.FindByRepoID(ctx, 987)
	require.Nil(t, err)
	require.Equal(t, 0, len(objs))

	// update
	_, err = store.UpdateOrCreate(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "foobar",
		Size:         999,
	})
	require.Nil(t, err)
	obj, err = store.FindByOID(ctx, 123, "foobar")
	require.Nil(t, err)
	require.Equal(t, 999, int(obj.Size))

	// create
	_, err = store.UpdateOrCreate(ctx, database.LfsMetaObject{
		RepositoryID: 456,
		Oid:          "bar",
		Size:         998,
	})
	require.Nil(t, err)
	obj, err = store.FindByOID(ctx, 456, "bar")
	require.Nil(t, err)
	require.Equal(t, 998, int(obj.Size))

	err = store.BulkUpdateOrCreate(ctx, int64(456), []database.LfsMetaObject{
		{RepositoryID: 456, Oid: "foobar", Size: 1},
		{RepositoryID: 456, Oid: "bar", Size: 2},
		{RepositoryID: 456, Oid: "barfoo", Size: 3},
	})
	require.Nil(t, err)

	obj, err = store.FindByOID(ctx, 456, "foobar")
	require.Nil(t, err)
	require.Equal(t, 1, int(obj.Size))
	obj, err = store.FindByOID(ctx, 456, "bar")
	require.Nil(t, err)
	require.Equal(t, 2, int(obj.Size))
	obj, err = store.FindByOID(ctx, 456, "barfoo")
	require.Nil(t, err)
	require.Equal(t, 3, int(obj.Size))

	err = store.RemoveByOid(ctx, "foobar", 456)
	require.Nil(t, err)
	_, err = store.FindByOID(ctx, 456, "foobar")
	require.NotNil(t, err)

}

func TestLfsMetaStore_UpdateOrCreatePreservesXnetDispatchState(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Date(2026, 9, 24, 8, 0, 0, 0, time.UTC)
	nextAttemptAt := dispatchedAt.Add(4 * time.Minute)

	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID:         123,
		Oid:                  "preserve-on-update",
		Size:                 1,
		Existing:             false,
		XnetDispatchStatus:   database.XnetDispatchFailed,
		XnetDispatchedAt:     &dispatchedAt,
		XnetNextAttemptAt:    &nextAttemptAt,
		XnetDispatchAttempts: 3,
	})
	require.NoError(t, err)

	updated, err := store.UpdateOrCreate(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "preserve-on-update",
		Size:         99,
		Existing:     true,
	})
	require.NoError(t, err)
	require.Equal(t, int64(99), updated.Size)
	require.True(t, updated.Existing)
	require.Equal(t, database.XnetDispatchFailed, updated.XnetDispatchStatus)
	require.Equal(t, &dispatchedAt, updated.XnetDispatchedAt)
	require.Equal(t, &nextAttemptAt, updated.XnetNextAttemptAt)
	require.Equal(t, 3, updated.XnetDispatchAttempts)
}

func TestLfsMetaStore_BulkUpdateOrCreatePreservesXnetDispatchState(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Date(2026, 9, 24, 8, 0, 0, 0, time.UTC)

	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID:         456,
		Oid:                  "preserve-in-bulk",
		Size:                 1,
		XnetDispatchStatus:   database.XnetDispatchDispatched,
		XnetDispatchedAt:     &dispatchedAt,
		XnetDispatchAttempts: 2,
	})
	require.NoError(t, err)

	err = store.BulkUpdateOrCreate(ctx, 456, []database.LfsMetaObject{
		{RepositoryID: 456, Oid: "preserve-in-bulk", Size: 99, Existing: true},
		{RepositoryID: 456, Oid: "new-in-bulk", Size: 5},
	})
	require.NoError(t, err)

	preserved, err := store.FindByOID(ctx, 456, "preserve-in-bulk")
	require.NoError(t, err)
	require.Equal(t, int64(99), preserved.Size)
	require.True(t, preserved.Existing)
	require.Equal(t, database.XnetDispatchDispatched, preserved.XnetDispatchStatus)
	require.Equal(t, &dispatchedAt, preserved.XnetDispatchedAt)
	require.Equal(t, 2, preserved.XnetDispatchAttempts)

	created, err := store.FindByOID(ctx, 456, "new-in-bulk")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, created.XnetDispatchStatus)
	require.Zero(t, created.XnetDispatchAttempts)
}

func TestLfsMetaStore_PauseAndResumeXnetDispatchByRepository(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1, 2)
	now := time.Now()
	nextAttemptAt := now.Add(time.Hour)

	objects := []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "repo-1-pending", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 1, Oid: "repo-1-partially-used-budget", XnetDispatchStatus: database.XnetDispatchPending, XnetDispatchAttempts: 2},
		{RepositoryID: 1, Oid: "repo-1-failed", XnetDispatchStatus: database.XnetDispatchFailed, XnetNextAttemptAt: &nextAttemptAt, XnetDispatchAttempts: 5},
		{RepositoryID: 1, Oid: "repo-1-completed", XnetUsed: true, XnetDispatchStatus: database.XnetDispatchCompleted},
		{RepositoryID: 2, Oid: "repo-2-pending", XnetDispatchStatus: database.XnetDispatchPending},
	}
	for _, object := range objects {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, pauseXnetDispatchForTest(ctx, db, 1))
	paused, err := store.FindByRepoID(ctx, 1)
	require.NoError(t, err)
	require.Len(t, paused, 4)
	for _, object := range paused {
		if object.XnetUsed {
			require.Equal(t, database.XnetDispatchCompleted, object.XnetDispatchStatus)
			continue
		}
		require.Equal(t, database.XnetDispatchPaused, object.XnetDispatchStatus)
		require.Nil(t, object.XnetDispatchedAt)
		require.Nil(t, object.XnetNextAttemptAt)
	}

	stats, err := store.GetXnetDispatchStats(ctx, database.XnetDispatchStatsQuery{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	})
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchStats{Retryable: 1, Completed: 1}, stats)
	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 5,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, "repo-2-pending", claimed[0].Oid)

	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5, RepositoryID: 1,
	}))
	resumed, err := store.FindByRepoID(ctx, 1)
	require.NoError(t, err)
	for _, object := range resumed {
		if !object.XnetUsed {
			require.Equal(t, database.XnetDispatchPending, object.XnetDispatchStatus)
			if object.Oid == "repo-1-failed" {
				require.Zero(t, object.XnetDispatchAttempts)
			}
			if object.Oid == "repo-1-partially-used-budget" {
				require.Equal(t, 2, object.XnetDispatchAttempts)
			}
		}
	}
	repositoryID := int64(1)
	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 5, RepositoryID: &repositoryID,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 3)
}

func TestLfsMetaStore_PauseAndResumeAllXnetDispatch(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1, 2)
	now := time.Now()

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "repo-1", XnetDispatchAttempts: 2},
		{RepositoryID: 2, Oid: "repo-2"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	for _, repoID := range []int64{1, 2} {
		objects, err := store.FindByRepoID(ctx, repoID)
		require.NoError(t, err)
		require.Equal(t, database.XnetDispatchPending, objects[0].XnetDispatchStatus)
	}
	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 5,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))
	for _, repoID := range []int64{1, 2} {
		objects, err := store.FindByRepoID(ctx, repoID)
		require.NoError(t, err)
		require.Equal(t, database.XnetDispatchPending, objects[0].XnetDispatchStatus)
		if repoID == 1 {
			require.Equal(t, 2, objects[0].XnetDispatchAttempts)
		}
	}
}

func TestLfsMetaStore_ResumeAllRestoresBudgetForExhaustedGloballyPausedObject(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)
	now := time.Now()

	object, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 1, Oid: "exhausted-before-global-pause",
		XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 5,
	})
	require.NoError(t, err)
	require.NoError(t, database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	resumed, err := store.FindByOID(ctx, object.RepositoryID, object.Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, resumed.XnetDispatchStatus)
	require.Zero(t, resumed.XnetDispatchAttempts)
	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 5,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, object.Oid, claimed[0].Oid)
}

func TestLfsMetaStore_ResumeXnetDispatchRestartsFailedObjects(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	nextAttemptAt := time.Now().Add(time.Hour)

	for _, object := range []database.LfsMetaObject{
		{
			RepositoryID:         1,
			Oid:                  "exhausted",
			XnetDispatchStatus:   database.XnetDispatchFailed,
			XnetDispatchAttempts: 5,
			XnetNextAttemptAt:    &nextAttemptAt,
		},
		{
			RepositoryID:         2,
			Oid:                  "other-repository",
			XnetDispatchStatus:   database.XnetDispatchFailed,
			XnetDispatchAttempts: 5,
			XnetNextAttemptAt:    &nextAttemptAt,
		},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		Now: time.Now(), LeaseDuration: 10 * time.Minute, MaxAttempts: 5, RepositoryID: 1,
	}))

	restarted, err := store.FindByOID(ctx, 1, "exhausted")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, restarted.XnetDispatchStatus)
	require.Zero(t, restarted.XnetDispatchAttempts)
	require.Nil(t, restarted.XnetDispatchedAt)
	require.Nil(t, restarted.XnetNextAttemptAt)

	untouched, err := store.FindByOID(ctx, 2, "other-repository")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchFailed, untouched.XnetDispatchStatus)
	require.Equal(t, 5, untouched.XnetDispatchAttempts)
	require.NotNil(t, untouched.XnetNextAttemptAt)
}

func TestLfsMetaStore_ResumeXnetDispatchRestartsExpiredExhaustedDispatch(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	now := time.Now()
	expiredAt := now.Add(-11 * time.Minute)
	activeAt := now.Add(-time.Minute)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "expired-exhausted", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchAttempts: 5, XnetDispatchedAt: &expiredAt},
		{RepositoryID: 1, Oid: "active-exhausted", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchAttempts: 5, XnetDispatchedAt: &activeAt},
		{RepositoryID: 2, Oid: "other-repository", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchAttempts: 5, XnetDispatchedAt: &expiredAt},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, store.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5, RepositoryID: 1,
	}))

	restarted, err := store.FindByOID(ctx, 1, "expired-exhausted")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, restarted.XnetDispatchStatus)
	require.Zero(t, restarted.XnetDispatchAttempts)
	require.Nil(t, restarted.XnetDispatchedAt)

	active, err := store.FindByOID(ctx, 1, "active-exhausted")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchDispatched, active.XnetDispatchStatus)
	require.Equal(t, 5, active.XnetDispatchAttempts)

	other, err := store.FindByOID(ctx, 2, "other-repository")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchDispatched, other.XnetDispatchStatus)
}

func TestLfsMetaStore_ResumeAllRestartsFailedButPreservesRepositoryPause(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 1, 2, 3)
	_, err := db.Core.NewUpdate().Model((*database.Repository)(nil)).
		Set("xnet_migration_intent = ?", database.XnetMigrationPaused).Where("id = ?", 2).Exec(ctx)
	require.NoError(t, err)
	nextAttemptAt := time.Now().Add(time.Hour)

	for _, object := range []database.LfsMetaObject{
		{
			RepositoryID:         1,
			Oid:                  "exhausted",
			XnetDispatchStatus:   database.XnetDispatchFailed,
			XnetDispatchAttempts: 5,
			XnetNextAttemptAt:    &nextAttemptAt,
		},
		{RepositoryID: 2, Oid: "repository-paused", XnetDispatchStatus: database.XnetDispatchPaused},
		{RepositoryID: 3, Oid: "globally-paused", XnetDispatchStatus: database.XnetDispatchGlobalPause},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: time.Now(), LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	restarted, err := store.FindByOID(ctx, 1, "exhausted")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, restarted.XnetDispatchStatus)
	require.Zero(t, restarted.XnetDispatchAttempts)
	require.Nil(t, restarted.XnetNextAttemptAt)

	manuallyPaused, err := store.FindByOID(ctx, 2, "repository-paused")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, manuallyPaused.XnetDispatchStatus)

	globallyPaused, err := store.FindByOID(ctx, 3, "globally-paused")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, globallyPaused.XnetDispatchStatus)
}

func TestLfsMetaStore_ResumeAllRestartsExpiredExhaustedDispatchButPreservesRepositoryPause(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	createXnetIntentRepositories(t, db, 1, 2)
	_, err := db.Core.NewUpdate().Model((*database.Repository)(nil)).
		Set("xnet_migration_intent = ?", database.XnetMigrationPaused).Where("id = ?", 2).Exec(ctx)
	require.NoError(t, err)
	now := time.Now()
	expiredAt := now.Add(-11 * time.Minute)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "expired-exhausted", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchAttempts: 5, XnetDispatchedAt: &expiredAt},
		{RepositoryID: 2, Oid: "repository-paused", XnetDispatchStatus: database.XnetDispatchPaused, XnetDispatchAttempts: 5},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	restarted, err := store.FindByOID(ctx, 1, "expired-exhausted")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, restarted.XnetDispatchStatus)
	require.Zero(t, restarted.XnetDispatchAttempts)

	paused, err := store.FindByOID(ctx, 2, "repository-paused")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, paused.XnetDispatchStatus)
}

func TestLfsMetaStore_ResumeAllDoesNotResumeRepositoryPause(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1, 2)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "manually-paused"},
		{RepositoryID: 2, Oid: "globally-paused"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, pauseXnetDispatchForTest(ctx, db, 1))
	require.NoError(t, database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: time.Now(), LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	manual, err := store.FindByOID(ctx, 1, "manually-paused")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, manual.XnetDispatchStatus)
	global, err := store.FindByOID(ctx, 2, "globally-paused")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, global.XnetDispatchStatus)
}

func TestLfsMetaStore_RepositoryPauseOverridesGlobalPause(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)

	object, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "repository-paused-after-global"})
	require.NoError(t, err)
	require.NoError(t, database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	require.NoError(t, pauseXnetDispatchForTest(ctx, db, object.RepositoryID))
	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: time.Now(), LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	paused, err := store.FindByOID(ctx, object.RepositoryID, object.Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, paused.XnetDispatchStatus)
}

func TestLfsMetaStore_StopFenceRepositoryPauseOverridesGlobalPause(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	fence := database.NewXnetDispatchFenceWithDB(db)

	object, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "fenced-repository-paused-after-global"})
	require.NoError(t, err)
	require.NoError(t, fence.WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))
	require.NoError(t, fence.WithXnetDispatchStopFence(ctx, &object.RepositoryID, func() error { return nil }))
	require.NoError(t, store.ResumeAllXnetDispatch(ctx, database.XnetDispatchResume{
		Now: time.Now(), LeaseDuration: 10 * time.Minute, MaxAttempts: 5,
	}))

	paused, err := store.FindByOID(ctx, object.RepositoryID, object.Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, paused.XnetDispatchStatus)
}

func TestLfsMetaStore_ClaimXnetDispatchObjectsForRepository(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1, 2)
	now := time.Now()
	repoID := int64(2)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "other-repo"},
		{RepositoryID: repoID, Oid: "target-1"},
		{RepositoryID: repoID, Oid: "target-2"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxAttempts: 3, RepositoryID: &repoID,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 2)
	require.Equal(t, []string{"target-1", "target-2"}, []string{claimed[0].Oid, claimed[1].Oid})

	other, err := store.FindByOID(ctx, 1, "other-repo")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, other.XnetDispatchStatus)
}

func TestLfsMetaStore_ClaimXnetDispatchObjectsHonorsGlobalMaxInFlight(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1, 2)
	now := time.Now()
	activeAt := now.Add(-time.Minute)
	repoID := int64(2)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "active-elsewhere", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &activeAt, XnetDispatchAttempts: 1},
		{RepositoryID: repoID, Oid: "target-1"},
		{RepositoryID: repoID, Oid: "target-2"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxInFlight: 2, MaxAttempts: 3, RepositoryID: &repoID,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)

	claimed, err = store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: now, LeaseDuration: 10 * time.Minute, Limit: 10, MaxInFlight: 2, MaxAttempts: 3, RepositoryID: &repoID,
	})
	require.NoError(t, err)
	require.Empty(t, claimed)
}

func TestLfsMetaStore_GetXnetDispatchStatsScopesRepository(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	now := time.Now()
	activeAt := now.Add(-time.Minute)
	repoID := int64(1)

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: repoID, Oid: "target-pending"},
		{RepositoryID: repoID, Oid: "target-completed", XnetUsed: true, XnetDispatchStatus: database.XnetDispatchCompleted},
		{RepositoryID: 2, Oid: "other-active", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &activeAt, XnetDispatchAttempts: 1},
		{RepositoryID: 2, Oid: "other-pending"},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	stats, err := store.GetXnetDispatchStats(ctx, database.XnetDispatchStatsQuery{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 3, RepositoryID: &repoID,
	})
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchStats{Retryable: 1, Completed: 1}, stats)
}

func TestLfsMetaStore_GetXnetDispatchStatsGroupsExhaustedByRepository(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	now := time.Now()

	for _, object := range []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "repo-1-exhausted-1", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 3},
		{RepositoryID: 1, Oid: "repo-1-exhausted-2", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 4},
		{RepositoryID: 2, Oid: "repo-2-exhausted", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 3},
		{RepositoryID: 2, Oid: "repo-2-retryable", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 2},
		{RepositoryID: 3, Oid: "repo-3-paused", XnetDispatchStatus: database.XnetDispatchPaused, XnetDispatchAttempts: 3},
	} {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	stats, err := store.GetXnetDispatchStats(ctx, database.XnetDispatchStatsQuery{
		Now: now, LeaseDuration: 10 * time.Minute, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Equal(t, 3, stats.Exhausted)
	require.Equal(t, map[int64]int{1: 2, 2: 1}, stats.ExhaustedByRepository)
}

func TestLfsMetaStore_XnetDispatchClaimFenceRejectsPausedAndStaleClaims(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)
	fence := database.NewXnetDispatchFenceWithDB(db)
	firstClaimAt := time.Now()

	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "fenced"})
	require.NoError(t, err)
	first, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: firstClaimAt, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, first, 1)
	publishCount := 0
	published, err := fence.WithXnetDispatchPublishFence(ctx, first[0], func() error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.True(t, published)
	_, err = db.Operator.Core.NewUpdate().Model((*database.LfsMetaObject)(nil)).
		Set("xnet_dispatched_at = clock_timestamp() - INTERVAL '11 minutes'").
		Where("id = ?", first[0].ID).Exec(ctx)
	require.NoError(t, err)

	second, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, second, 1)
	published, err = fence.WithXnetDispatchPublishFence(ctx, first[0], func() error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.False(t, published)
	published, err = fence.WithXnetDispatchPublishFence(ctx, second[0], func() error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.True(t, published)

	require.NoError(t, pauseXnetDispatchForTest(ctx, db, 1))
	published, err = fence.WithXnetDispatchPublishFence(ctx, second[0], func() error {
		publishCount++
		return nil
	})
	require.NoError(t, err)
	require.False(t, published)
	require.Equal(t, 2, publishCount)
}

// TestLfsMetaStore_XnetPublishRefreshesClaimLease checks business outcomes and ordered SQL calls with mocks.
func TestLfsMetaStore_XnetPublishRefreshesClaimLease(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)
	fence := database.NewXnetDispatchFenceWithDB(db)
	oldClaimAt := time.Now().Add(-11 * time.Minute)

	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "slow-publish"})
	require.NoError(t, err)
	claimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: oldClaimAt, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	_, err = db.Operator.Core.NewUpdate().Model((*database.LfsMetaObject)(nil)).
		Set("xnet_dispatched_at = ?", oldClaimAt).Where("id = ?", claimed[0].ID).Exec(ctx)
	require.NoError(t, err)
	claimedObject, err := store.FindByOID(ctx, claimed[0].RepositoryID, claimed[0].Oid)
	require.NoError(t, err)
	claimed[0] = *claimedObject

	called := false
	published, err := fence.WithXnetDispatchPublishFence(ctx, claimed[0], func() error { called = true; return nil })
	require.NoError(t, err)
	require.True(t, published)
	require.True(t, called)
	reclaimed, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3})
	require.NoError(t, err)
	require.Empty(t, reclaimed)

	refreshed, err := store.FindByOID(ctx, claimed[0].RepositoryID, claimed[0].Oid)
	require.NoError(t, err)
	require.NotNil(t, refreshed.XnetDispatchedAt)
	require.True(t, refreshed.XnetDispatchedAt.After(oldClaimAt))
}

func TestLfsMetaStore_StaleDispatchFailureDoesNotOverwriteRenewedClaim(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	activateXnetIntentRepositories(t, db, 1)
	firstClaimAt := time.Now().Add(-11 * time.Minute)

	_, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "stale-failure"})
	require.NoError(t, err)
	first, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		Now: firstClaimAt, LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, first, 1)
	_, err = db.Operator.Core.NewUpdate().Model((*database.LfsMetaObject)(nil)).
		Set("xnet_dispatched_at = ?", firstClaimAt).Where("id = ?", first[0].ID).Exec(ctx)
	require.NoError(t, err)
	firstClaim, err := store.FindByOID(ctx, first[0].RepositoryID, first[0].Oid)
	require.NoError(t, err)
	first[0] = *firstClaim
	second, err := store.ClaimXnetDispatchObjects(ctx, database.XnetDispatchClaim{
		LeaseDuration: 10 * time.Minute, Limit: 1, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Len(t, second, 1)

	applied, err := store.FailXnetDispatch(ctx, first[0])
	require.NoError(t, err)
	require.False(t, applied)
	current, err := store.FindByOID(ctx, second[0].RepositoryID, second[0].Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchDispatched, current.XnetDispatchStatus)
	require.Equal(t, second[0].XnetDispatchAttempts, current.XnetDispatchAttempts)
	require.Equal(t, second[0].XnetDispatchedAt, current.XnetDispatchedAt)
}

func TestXnetPublishRateLimiter_UsesDatabaseClockAndDoesNotReserveFutureSlots(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	firstLimiter := database.NewXnetPublishRateLimiterWithDB(db)
	secondLimiter := database.NewXnetPublishRateLimiterWithDB(db)
	interval := 50 * time.Millisecond

	var wait time.Duration
	wait, acquired, err := firstLimiter.AcquireXnetPublishSlot(ctx, interval)
	require.NoError(t, err)
	require.True(t, acquired)
	require.Zero(t, wait)
	var firstHorizon time.Time
	require.NoError(t, db.Operator.Core.NewRaw(`
		SELECT next_allowed_at FROM xnet_dispatch_rate_limits WHERE name = 'publish'
	`).Scan(ctx, &firstHorizon))

	wait, acquired, err = secondLimiter.AcquireXnetPublishSlot(ctx, interval)
	require.NoError(t, err)
	require.False(t, acquired)
	require.Positive(t, wait)
	require.LessOrEqual(t, wait, interval)

	secondWait, acquired, err := secondLimiter.AcquireXnetPublishSlot(ctx, interval)
	require.NoError(t, err)
	require.False(t, acquired)
	require.Positive(t, secondWait)
	require.LessOrEqual(t, secondWait, wait)
	var unchangedHorizon time.Time
	require.NoError(t, db.Operator.Core.NewRaw(`
		SELECT next_allowed_at FROM xnet_dispatch_rate_limits WHERE name = 'publish'
	`).Scan(ctx, &unchangedHorizon))
	require.Equal(t, firstHorizon, unchangedHorizon)

	_, err = db.Operator.Core.NewRaw("SELECT pg_sleep(0.06)").Exec(ctx)
	require.NoError(t, err)
	wait, acquired, err = secondLimiter.AcquireXnetPublishSlot(ctx, interval)
	require.NoError(t, err)
	require.True(t, acquired)
	require.Zero(t, wait)

	wait, acquired, err = firstLimiter.AcquireXnetPublishSlot(ctx, interval)
	require.NoError(t, err)
	require.False(t, acquired)
	require.Positive(t, wait)
	require.LessOrEqual(t, wait, interval)
}

// TestLfsMetaStore_StopFencePropagatesCallbackFailure checks business decisions and ordered SQL calls with mocks.
func TestLfsMetaStore_StopFencePropagatesCallbackFailure(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	fence := database.NewXnetDispatchFenceWithDB(db)
	activateXnetIntentRepositories(t, db, 1)

	created, err := store.Create(ctx, database.LfsMetaObject{RepositoryID: 1, Oid: "stop-fenced"})
	require.NoError(t, err)
	stopErr := errors.New("purge failed")
	err = fence.WithXnetDispatchStopFence(ctx, &created.RepositoryID, func() error { return stopErr })
	require.ErrorIs(t, err, stopErr)
}

func TestLfsMetaStore_StopAllOnlyNormalizesDispatchedObjects(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	fence := database.NewXnetDispatchFenceWithDB(db)

	now := time.Now()
	objects := []database.LfsMetaObject{
		{RepositoryID: 1, Oid: "pending", XnetDispatchStatus: database.XnetDispatchPending},
		{RepositoryID: 1, Oid: "failed", XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 1},
		{RepositoryID: 1, Oid: "dispatched", XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &now, XnetDispatchAttempts: 1},
	}
	store := database.NewLfsMetaObjectStoreWithDB(db)
	for _, object := range objects {
		_, err := store.Create(ctx, object)
		require.NoError(t, err)
	}

	require.NoError(t, fence.WithXnetDispatchStopFence(ctx, nil, func() error { return nil }))

	pending, err := store.FindByOID(ctx, 1, "pending")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPending, pending.XnetDispatchStatus)
	failed, err := store.FindByOID(ctx, 1, "failed")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchFailed, failed.XnetDispatchStatus)
	dispatched, err := store.FindByOID(ctx, 1, "dispatched")
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchGlobalPause, dispatched.XnetDispatchStatus)
}

func TestLfsMetaStore_FailureDoesNotResumePausedDispatch(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	store := database.NewLfsMetaObjectStoreWithDB(db)
	dispatchedAt := time.Now()

	created, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID:         1,
		Oid:                  "paused-in-flight",
		XnetDispatchStatus:   database.XnetDispatchDispatched,
		XnetDispatchAttempts: 1,
		XnetDispatchedAt:     &dispatchedAt,
	})
	require.NoError(t, err)
	require.NoError(t, pauseXnetDispatchForTest(ctx, db, created.RepositoryID))

	applied, err := store.FailXnetDispatch(ctx, *created)
	require.NoError(t, err)
	require.False(t, applied)
	paused, err := store.FindByOID(ctx, created.RepositoryID, created.Oid)
	require.NoError(t, err)
	require.Equal(t, database.XnetDispatchPaused, paused.XnetDispatchStatus)
	require.Nil(t, paused.XnetNextAttemptAt)
}

// TestLfsMetaStoreBulkUpdateOrCreateUpdatesRepositorySize verifies LFS metadata and its repository total stay consistent.
func TestLfsMetaStoreBulkUpdateOrCreateUpdatesRepositorySize(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.TODO()
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	lfsStore := database.NewLfsMetaObjectStoreWithDB(db)

	repo, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: "ns/repo", GitPath: "models_ns/repo"}, fixtureOptions))
	require.NoError(t, err)

	err = lfsStore.BulkUpdateOrCreate(ctx, repo.ID, []database.LfsMetaObject{
		{RepositoryID: repo.ID, Oid: "one", Size: 10},
		{RepositoryID: repo.ID, Oid: "two", Size: 20},
	})
	require.NoError(t, err)
	repo, err = repoStore.FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.Equal(t, int64(30), repo.LFSObjectsSize)

	err = lfsStore.BulkUpdateOrCreate(ctx, repo.ID, nil)
	require.NoError(t, err)
	repo, err = repoStore.FindById(ctx, repo.ID)
	require.NoError(t, err)
	require.Zero(t, repo.LFSObjectsSize)
}

func TestLfsMetaStore_UpdateXnetUsed(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.TODO()

	store := database.NewLfsMetaObjectStoreWithDB(db)

	// Create a test LFS object
	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "test-oid-123",
		Size:         1024,
		XnetUsed:     false,
	})
	require.Nil(t, err)

	// Verify initial state
	obj, err := store.FindByOID(ctx, 123, "test-oid-123")
	require.Nil(t, err)
	require.Equal(t, "test-oid-123", obj.Oid)
	require.Equal(t, false, obj.XnetUsed)

	// Update XnetUsed to true
	err = store.UpdateXnetUsed(ctx, 123, "test-oid-123", true)
	require.Nil(t, err)

	// Verify update
	obj, err = store.FindByOID(ctx, 123, "test-oid-123")
	require.Nil(t, err)
	require.Equal(t, true, obj.XnetUsed)

	// Update XnetUsed back to false
	err = store.UpdateXnetUsed(ctx, 123, "test-oid-123", false)
	require.Nil(t, err)

	// Verify update
	obj, err = store.FindByOID(ctx, 123, "test-oid-123")
	require.Nil(t, err)
	require.Equal(t, false, obj.XnetUsed)

	// Test updating non-existent object (should not error but affect 0 rows)
	err = store.UpdateXnetUsed(ctx, 999, "non-existent-oid", true)
	require.Nil(t, err)
}

func TestLfsMetaStore_BulkUpdateExistingByOIDs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.TODO()

	store := database.NewLfsMetaObjectStoreWithDB(db)

	// Seed rows with intentionally stale Existing values to verify that the
	// bulk update writes the checked object-storage state instead of trusting DB.
	_, err := store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "existing-oid",
		Size:         1024,
		Existing:     false,
	})
	require.Nil(t, err)
	_, err = store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 123,
		Oid:          "missing-oid",
		Size:         2048,
		Existing:     true,
	})
	require.Nil(t, err)
	_, err = store.Create(ctx, database.LfsMetaObject{
		RepositoryID: 456,
		Oid:          "missing-oid",
		Size:         4096,
		Existing:     true,
	})
	require.Nil(t, err)

	err = store.BulkUpdateExistingByOIDs(ctx, 123, []string{"existing-oid"}, []string{"missing-oid"})
	require.Nil(t, err)

	existingObj, err := store.FindByOID(ctx, 123, "existing-oid")
	require.Nil(t, err)
	require.True(t, existingObj.Existing)

	missingObj, err := store.FindByOID(ctx, 123, "missing-oid")
	require.Nil(t, err)
	require.False(t, missingObj.Existing)

	otherRepoObj, err := store.FindByOID(ctx, 456, "missing-oid")
	require.Nil(t, err)
	require.True(t, otherRepoObj.Existing)

	objs, err := store.FindByRepoID(ctx, 123)
	require.Nil(t, err)
	require.Len(t, objs, 2)
}

func TestLfsMetaStore_CheckIfAllMigratedToXnet(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.TODO()

	store := database.NewLfsMetaObjectStoreWithDB(db)

	// Test with no objects
	allMigrated, err := store.CheckIfAllMigratedToXnet(ctx, 123)
	require.Nil(t, err)
	require.True(t, allMigrated, "No objects should return true")

	// Create test objects
	testCases := []database.LfsMetaObject{
		{RepositoryID: 123, Oid: "oid-1", Size: 1024, XnetUsed: false},
		{RepositoryID: 123, Oid: "oid-2", Size: 2048, XnetUsed: false},
		{RepositoryID: 456, Oid: "oid-3", Size: 3072, XnetUsed: true}, // Different repo
	}

	for _, tc := range testCases {
		_, err := store.Create(ctx, tc)
		require.Nil(t, err)
	}

	// Test with some objects not migrated
	allMigrated, err = store.CheckIfAllMigratedToXnet(ctx, 123)
	require.Nil(t, err)
	require.False(t, allMigrated, "Should return false when some objects are not migrated")

	// Test with all objects migrated in another repo
	allMigrated, err = store.CheckIfAllMigratedToXnet(ctx, 456)
	require.Nil(t, err)
	require.True(t, allMigrated, "Should return true when all objects are migrated")

	// Update one object to migrated
	err = store.UpdateXnetUsed(ctx, 123, "oid-1", true)
	require.Nil(t, err)

	// Test with one migrated, one not migrated
	allMigrated, err = store.CheckIfAllMigratedToXnet(ctx, 123)
	require.Nil(t, err)
	require.False(t, allMigrated, "Should return false when not all objects are migrated")

	// Update all objects to migrated
	err = store.UpdateXnetUsed(ctx, 123, "oid-2", true)
	require.Nil(t, err)

	// Test with all objects migrated
	allMigrated, err = store.CheckIfAllMigratedToXnet(ctx, 123)
	require.Nil(t, err)
	require.True(t, allMigrated, "Should return true when all objects are migrated")
}

func TestLfsMetaStore_ExistsByOidExclRepo(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
	ctx := context.TODO()

	store := database.NewLfsMetaObjectStoreWithDB(db)

	oid := "test-oid-exists"
	repo1 := int64(1001)
	repo2 := int64(1002)

	// Test with no objects
	exists, err := store.ExistsByOidExclRepo(ctx, oid, repo1)
	require.Nil(t, err)
	require.False(t, exists)

	// Create object in repo1
	_, err = store.Create(ctx, database.LfsMetaObject{
		RepositoryID: repo1,
		Oid:          oid,
		Size:         1024,
	})
	require.Nil(t, err)

	// Should be false because we exclude repo1
	exists, err = store.ExistsByOidExclRepo(ctx, oid, repo1)
	require.Nil(t, err)
	require.False(t, exists)

	// Should be true because we exclude repo2, and repo1 has the oid
	exists, err = store.ExistsByOidExclRepo(ctx, oid, repo2)
	require.Nil(t, err)
	require.True(t, exists)

	// Create object in repo2 as well
	_, err = store.Create(ctx, database.LfsMetaObject{
		RepositoryID: repo2,
		Oid:          oid,
		Size:         1024,
	})
	require.Nil(t, err)

	// Now it should be true for both
	exists, err = store.ExistsByOidExclRepo(ctx, oid, repo1)
	require.Nil(t, err)
	require.True(t, exists)
}

func TestLfsMetaStore_ExistsByOidInActiveRepoExclRepoIgnoresSoftDeletedRepositories(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)

	ctx := context.Background()
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	store := database.NewLfsMetaObjectStoreWithDB(db)

	repo1, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		RepositoryType: types.ModelRepo, Path: "ns/deleting-one", Name: "deleting-one", GitPath: "models_ns/deleting-one",
	}, fixtureOptions))
	require.NoError(t, err)
	repo2, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		RepositoryType: types.ModelRepo, Path: "ns/deleting-two", Name: "deleting-two", GitPath: "models_ns/deleting-two",
	}, fixtureOptions))
	require.NoError(t, err)
	activeRepo, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		RepositoryType: types.ModelRepo, Path: "ns/active", Name: "active", GitPath: "models_ns/active",
	}, fixtureOptions))
	require.NoError(t, err)
	for _, repoID := range []int64{repo1.ID, repo2.ID, activeRepo.ID} {
		_, err = store.Create(ctx, database.LfsMetaObject{RepositoryID: repoID, Oid: "shared"})
		require.NoError(t, err)
	}

	_, err = db.Core.NewDelete().Model((*database.Repository)(nil)).Where("id = ? OR id = ?", repo1.ID, repo2.ID).Exec(ctx)
	require.NoError(t, err)
	exists, err := store.ExistsByOidInActiveRepoExclRepo(ctx, "shared", repo1.ID)
	require.NoError(t, err)
	require.True(t, exists)

	_, err = db.Core.NewDelete().Model(activeRepo).WherePK().Exec(ctx)
	require.NoError(t, err)
	exists, err = store.ExistsByOidInActiveRepoExclRepo(ctx, "shared", repo1.ID)
	require.NoError(t, err)
	require.False(t, exists, "another soft-deleted repository must not retain the shared object")
}

// The result-message path must ask existence questions, not repeatedly count a
// repository's growing history of completed objects.
type xnetStateQueryHook struct{ queries []string }

func (h *xnetStateQueryHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	h.queries = append(h.queries, event.Query)
	return ctx
}
func (*xnetStateQueryHook) AfterQuery(context.Context, *bun.QueryEvent) {}

// TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries owns setup and SQL expectations for each selected scenario.
func TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries(t *testing.T) {
	t.Parallel()
	sqlFixturesLfsMetaObject.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesLfsMetaObject)
		ctx := context.Background()
		store := database.NewLfsMetaObjectStoreWithDB(db)
		now := time.Now()
		expired := now.Add(-20 * time.Minute)
		future := now.Add(time.Hour)
		cases := []struct {
			name     string
			object   database.LfsMetaObject
			expected types.XnetDispatchState
			checks   int
		}{
			{"active final attempt", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &now, XnetDispatchAttempts: 3}, types.XnetDispatchState{Active: true}, 1},
			{"pending", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchPending}, types.XnetDispatchState{Retryable: true}, 2},
			{"backoff still retryable", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchFailed, XnetNextAttemptAt: &future, XnetDispatchAttempts: 1}, types.XnetDispatchState{Retryable: true}, 2},
			{"expired retryable", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 1}, types.XnetDispatchState{Retryable: true}, 2},
			{"failed exhausted", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchFailed, XnetDispatchAttempts: 3}, types.XnetDispatchState{Exhausted: true}, 3},
			{"expired exhausted", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchDispatched, XnetDispatchedAt: &expired, XnetDispatchAttempts: 3}, types.XnetDispatchState{Exhausted: true}, 3},
			{"paused", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchPaused, XnetDispatchAttempts: 3}, types.XnetDispatchState{}, 3},
			{"global paused", database.LfsMetaObject{XnetDispatchStatus: database.XnetDispatchGlobalPause, XnetDispatchAttempts: 3}, types.XnetDispatchState{}, 3},
			{"completed legacy", database.LfsMetaObject{XnetUsed: true}, types.XnetDispatchState{}, 3},
		}
		hook := &xnetStateQueryHook{}
		db.BunDB.AddQueryHook(hook)
		for i, tc := range cases {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				object := tc.object
				object.RepositoryID = int64(7000 + i)
				object.Oid = tc.name
				_, err := store.Create(ctx, object)
				require.NoError(t, err)
				hook.queries = nil
				state, err := store.GetXnetDispatchState(ctx, types.XnetDispatchStateQuery{RepositoryID: object.RepositoryID, LeaseDuration: 10 * time.Minute, MaxAttempts: 3})
				require.NoError(t, err)
				require.Equal(t, tc.expected, state)
				exists := 0
				for _, query := range hook.queries {
					require.NotContains(t, strings.ToLower(query), "count(")
					if strings.Contains(strings.ToLower(query), "exists") {
						exists++
					}
				}
				require.Equal(t, tc.checks, exists)
				hook.queries = nil
				migrated, err := store.CheckIfAllMigratedToXnet(ctx, object.RepositoryID)
				require.NoError(t, err)
				require.Equal(t, object.XnetUsed, migrated)
				for _, query := range hook.queries {
					require.NotContains(t, strings.ToLower(query), "count(")
				}
			}})
		}
		return fixtureCases
	})
}

func pauseXnetDispatchForTest(ctx context.Context, db *database.DB, repoID int64) error {
	return database.NewXnetDispatchFenceWithDB(db).WithXnetDispatchStopFence(ctx, &repoID, func() error { return nil })
}

// sqlFixturesLfsMetaObject shares exact SQL and columns and decodes only the selected test.
var sqlFixturesLfsMetaObject = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectLfsMetaObjects_7698b97": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id=123)`,
		"insertLfsMetaObjects_07f8bc2": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'preserve-in-bulk', 1, 456, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_next_attempt_at", "created_at", "updated_at"`,
		"selectLfsMetaObjects_55aca55": `SELECT "lfs_meta_object"."oid", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 456) FOR UPDATE`,
		"deleteLfsMetaObjects_bb5355c": `DELETE FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 456)`,
		"insertLfsMetaObjects_ae77dbd": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'preserve-in-bulk', 99, 456, TRUE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'new-in-bulk', 5, 456, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_next_attempt_at", "created_at", "updated_at", "xnet_dispatched_at", "xnet_dispatch_attempts"`,
		"updateRepositories_277a2c0":   `UPDATE "repositories" AS "repository" SET lfs_objects_size = 104 WHERE (id = 456) AND "repository"."deleted_at" IS NULL`,
		"selectLfsMetaObjects_be84468": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='preserve-in-bulk' and repository_id=456)`,
		"selectLfsMetaObjects_1d13123": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='new-in-bulk' and repository_id=456)`,
		"selectMirrors_f4ed0a2":        `SELECT "mirror"."id", "mirror"."interval", "mirror"."source_url", "mirror"."mirror_source_id", "mirror"."username", "mirror"."access_token", "mirror"."push_url", "mirror"."push_username", "mirror"."push_access_token", "mirror"."repository_id", "mirror"."repository_type", "mirror"."repository_creator_id", "mirror"."last_updated_at", "mirror"."source_repo_path", "mirror"."local_repo_path", "mirror"."last_message", "mirror"."mirror_task_id", "mirror"."push_mirror_created", "mirror"."status", "mirror"."progress", "mirror"."next_execution_timestamp", "mirror"."mirror_priority", "mirror"."retry_count", "mirror"."remote_updated_at", "mirror"."current_task_id", "mirror"."created_at", "mirror"."updated_at" FROM "mirrors" AS "mirror" WHERE (repository_id = 456) ORDER BY "id" FOR UPDATE`,
		"insertLfsMetaObjects_982113b": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'foobar', 0, 123, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"selectLfsMetaObjects_2b29e99": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object"`,
		"selectLfsMetaObjects_d308f49": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='foobar' and repository_id=123)`,
		"selectLfsMetaObjects_d0444c6": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id=987)`,
		"updateLfsMetaObjects_b5078c2": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET size = 999, existing = FALSE, updated_at = '{{timestamp}}' WHERE (oid = 'foobar' and repository_id = 123) RETURNING *`,
		"updateLfsMetaObjects_3918edb": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET size = 998, existing = FALSE, updated_at = '{{timestamp}}' WHERE (oid = 'bar' and repository_id = 456) RETURNING *`,
		"insertLfsMetaObjects_13cdbd9": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'bar', 998, 456, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at"`,
		"selectLfsMetaObjects_81bb012": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='bar' and repository_id=456)`,
		"insertLfsMetaObjects_ce9ee0e": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'foobar', 1, 456, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'bar', 2, 456, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'barfoo', 3, 456, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"updateRepositories_3dae40a":   `UPDATE "repositories" AS "repository" SET lfs_objects_size = 6 WHERE (id = 456) AND "repository"."deleted_at" IS NULL`,
		"selectLfsMetaObjects_0bb7a2f": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='foobar' and repository_id=456)`,
		"selectLfsMetaObjects_79f1e9c": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='barfoo' and repository_id=456)`,
		"deleteLfsMetaObjects_92bb0b3": `DELETE FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid = 'foobar' and repository_id= 456)`,
		"selectStatement_182638a":      `SELECT pg_advisory_xact_lock_shared(hashtextextended('xnet_dispatch:global', 0))`,
		"selectLfsMetaObjects_6189b18": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY "lfs_meta_object"."id" ASC LIMIT 1 FOR UPDATE OF lfs_meta_object SKIP LOCKED`,
		"insertRepositories_24911a1":   `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (1, 0, 'xnet-intent/1', 'xnet-intent/1.git', 'repo-1', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"insertRepositories_957bc7b":   `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (2, 0, 'xnet-intent/2', 'xnet-intent/2.git', 'repo-2', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"insertRepositories_213352c":   `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (3, 0, 'xnet-intent/3', 'xnet-intent/3.git', 'repo-3', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"selectStatement_91167d8":      `SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:global', 0))`,
		"updateRepositories_a491797":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active' WHERE (xnet_migration_intent != 'paused') AND "repository"."deleted_at" IS NULL`,
		"updateRepositories_ecdbf3d":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active' WHERE (id IN (1, 2)) AND "repository"."deleted_at" IS NULL`,
		"insertLfsMetaObjects_dab5cdb": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'target-1', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"insertLfsMetaObjects_f7709a2": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'target-2', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"selectStatement_bc8649d":      `SELECT pg_advisory_xact_lock_shared(hashtextextended('xnet_dispatch:repo:2', 0))`,
		"selectLfsMetaObjects_b8c6ea3": `SELECT count(*) FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}')`,
		"updateRepositories_8ba4208":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active' WHERE (id IN (1)) AND "repository"."deleted_at" IS NULL`,
		"selectLfsMetaObjects_74dd624": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 5) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY "lfs_meta_object"."id" ASC LIMIT 1 FOR UPDATE OF lfs_meta_object SKIP LOCKED`,
		"updateLfsMetaObjects_c406204": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (23))`,
		"selectLfsMetaObjects_a356a70": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at", "repository"."id" AS "repository__id", "repository"."user_id" AS "repository__user_id", "repository"."path" AS "repository__path", "repository"."git_path" AS "repository__git_path", "repository"."name" AS "repository__name", "repository"."nickname" AS "repository__nickname", "repository"."description" AS "repository__description", "repository"."private" AS "repository__private", "repository"."pending_publish" AS "repository__pending_publish", "repository"."labels" AS "repository__labels", "repository"."license" AS "repository__license", "repository"."compliance_status" AS "repository__compliance_status", "repository"."commercial_permission" AS "repository__commercial_permission", "repository"."readme" AS "repository__readme", "repository"."default_branch" AS "repository__default_branch", "repository"."likes" AS "repository__likes", "repository"."download_count" AS "repository__download_count", "repository"."repository_type" AS "repository__repository_type", "repository"."http_clone_url" AS "repository__http_clone_url", "repository"."ssh_clone_url" AS "repository__ssh_clone_url", "repository"."source" AS "repository__source", "repository"."sync_status" AS "repository__sync_status", "repository"."sensitive_check_status" AS "repository__sensitive_check_status", "repository"."ms_path" AS "repository__ms_path", "repository"."csg_path" AS "repository__csg_path", "repository"."hf_path" AS "repository__hf_path", "repository"."github_path" AS "repository__github_path", "repository"."lfs_objects_size" AS "repository__lfs_objects_size", "repository"."star_count" AS "repository__star_count", "repository"."deleted_at" AS "repository__deleted_at", "repository"."migrated" AS "repository__migrated", "repository"."hashed" AS "repository__hashed", "repository"."org_inherit_blocked" AS "repository__org_inherit_blocked", "repository"."xnet_enabled" AS "repository__xnet_enabled", "repository"."current_xnet_migration_task_id" AS "repository__current_xnet_migration_task_id", "repository"."xnet_migration_intent" AS "repository__xnet_migration_intent", "repository"."created_at" AS "repository__created_at", "repository"."updated_at" AS "repository__updated_at", "repository__current_xnet_migration_task"."id" AS "repository__current_xnet_migration_task__id", "repository__current_xnet_migration_task"."repository_id" AS "repository__current_xnet_migration_task__repository_id", "repository__current_xnet_migration_task"."last_message" AS "repository__current_xnet_migration_task__last_message", "repository__current_xnet_migration_task"."status" AS "repository__current_xnet_migration_task__status", "repository__current_xnet_migration_task"."created_at" AS "repository__current_xnet_migration_task__created_at", "repository__current_xnet_migration_task"."updated_at" AS "repository__current_xnet_migration_task__updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" LEFT JOIN "repositories" AS "repository" ON ("repository"."id" = "lfs_meta_object"."repository_id") AND "repository"."deleted_at" IS NULL LEFT JOIN "xnet_migration_tasks" AS "repository__current_xnet_migration_task" ON ("repository__current_xnet_migration_task"."id" = "repository"."current_xnet_migration_task_id") WHERE (lfs_meta_object.id IN (23)) ORDER BY "lfs_meta_object"."id" ASC`,
		"selectLfsMetaObjects_ed878c2": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='exponential-backoff' and repository_id=1)`,
		"selectLfsMetaObjects_5669128": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='capped-backoff' and repository_id=1)`,
		"selectStatement_824ed2b":      `SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:repo:1', 0))`,
		"updateRepositories_cc33ec7":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'paused' WHERE (id = 1) AND "repository"."deleted_at" IS NULL`,
		"updateLfsMetaObjects_ba3e56f": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'paused', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (repository_id = 1) AND (xnet_dispatch_status NOT IN ('paused'))`,
		"updateRepositories_439ad64":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'inactive' WHERE (xnet_migration_intent = 'active') AND "repository"."deleted_at" IS NULL`,
		"updateLfsMetaObjects_ca27388": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'global_paused', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status = 'dispatched')`,
		"selectLfsMetaObjects_0a1199a": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id=1)`,
		"selectLfsMetaObjects_86a8724": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id=2)`,
		"selectLfsMetaObjects_bb376e9": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 5) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY "lfs_meta_object"."id" ASC LIMIT 10 FOR UPDATE OF lfs_meta_object SKIP LOCKED`,
		"updateLfsMetaObjects_e0dde93": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 5 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 5 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id IN (SELECT "repository"."id" FROM "repositories" AS "repository" WHERE (xnet_migration_intent = 'active') AND "repository"."deleted_at" IS NULL))`,
		"selectLfsMetaObjects_8c6eada": `SELECT count(*) FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (xnet_used = true)`,
		"updateRepositories_f16acc8":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active' WHERE (id = 1) AND "repository"."deleted_at" IS NULL`,
		"updateLfsMetaObjects_63929d9": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 5 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('paused', 'global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 5 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 1)`,
		"selectStatement_66ebdc9":      `SELECT pg_advisory_xact_lock_shared(hashtextextended('xnet_dispatch:repo:1', 0))`,
		"selectLfsMetaObjects_e8d348e": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY "lfs_meta_object"."id" ASC LIMIT 10 FOR UPDATE OF lfs_meta_object SKIP LOCKED`,
		"updateRepositories_f41e3f9":   `UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'paused' WHERE (id = 2) AND "repository"."deleted_at" IS NULL`,
		"insertLfsMetaObjects_dec840d": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'expired-exhausted', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 5, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_next_attempt_at", "created_at", "updated_at"`,
		"selectLfsMetaObjects_5307062": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='expired-exhausted' and repository_id=1)`,
		"selectLfsMetaObjects_9a3f0bf": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='repository-paused' and repository_id=2)`,
		"insertLfsMetaObjects_613a6a4": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'exhausted', 0, 1, FALSE, FALSE, 'failed', DEFAULT, '{{timestamp}}', 5, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "created_at", "updated_at"`,
		"selectLfsMetaObjects_cba0eae": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='exhausted' and repository_id=1)`,
		"selectLfsMetaObjects_f75aa0d": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='other-repository' and repository_id=2)`,
		"updateLfsMetaObjects_3b811ec": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (63))`,
		"selectLfsMetaObjects_c57edad": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at", "repository"."id" AS "repository__id", "repository"."user_id" AS "repository__user_id", "repository"."path" AS "repository__path", "repository"."git_path" AS "repository__git_path", "repository"."name" AS "repository__name", "repository"."nickname" AS "repository__nickname", "repository"."description" AS "repository__description", "repository"."private" AS "repository__private", "repository"."pending_publish" AS "repository__pending_publish", "repository"."labels" AS "repository__labels", "repository"."license" AS "repository__license", "repository"."compliance_status" AS "repository__compliance_status", "repository"."commercial_permission" AS "repository__commercial_permission", "repository"."readme" AS "repository__readme", "repository"."default_branch" AS "repository__default_branch", "repository"."likes" AS "repository__likes", "repository"."download_count" AS "repository__download_count", "repository"."repository_type" AS "repository__repository_type", "repository"."http_clone_url" AS "repository__http_clone_url", "repository"."ssh_clone_url" AS "repository__ssh_clone_url", "repository"."source" AS "repository__source", "repository"."sync_status" AS "repository__sync_status", "repository"."sensitive_check_status" AS "repository__sensitive_check_status", "repository"."ms_path" AS "repository__ms_path", "repository"."csg_path" AS "repository__csg_path", "repository"."hf_path" AS "repository__hf_path", "repository"."github_path" AS "repository__github_path", "repository"."lfs_objects_size" AS "repository__lfs_objects_size", "repository"."star_count" AS "repository__star_count", "repository"."deleted_at" AS "repository__deleted_at", "repository"."migrated" AS "repository__migrated", "repository"."hashed" AS "repository__hashed", "repository"."org_inherit_blocked" AS "repository__org_inherit_blocked", "repository"."xnet_enabled" AS "repository__xnet_enabled", "repository"."current_xnet_migration_task_id" AS "repository__current_xnet_migration_task_id", "repository"."xnet_migration_intent" AS "repository__xnet_migration_intent", "repository"."created_at" AS "repository__created_at", "repository"."updated_at" AS "repository__updated_at", "repository__current_xnet_migration_task"."id" AS "repository__current_xnet_migration_task__id", "repository__current_xnet_migration_task"."repository_id" AS "repository__current_xnet_migration_task__repository_id", "repository__current_xnet_migration_task"."last_message" AS "repository__current_xnet_migration_task__last_message", "repository__current_xnet_migration_task"."status" AS "repository__current_xnet_migration_task__status", "repository__current_xnet_migration_task"."created_at" AS "repository__current_xnet_migration_task__created_at", "repository__current_xnet_migration_task"."updated_at" AS "repository__current_xnet_migration_task__updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" LEFT JOIN "repositories" AS "repository" ON ("repository"."id" = "lfs_meta_object"."repository_id") AND "repository"."deleted_at" IS NULL LEFT JOIN "xnet_migration_tasks" AS "repository__current_xnet_migration_task" ON ("repository__current_xnet_migration_task"."id" = "repository"."current_xnet_migration_task_id") WHERE (lfs_meta_object.id IN (63)) ORDER BY "lfs_meta_object"."id" ASC`,
		"selectLfsMetaObjects_e9e14d0": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='stale-failure' and repository_id=1)`,
		"insertLfsMetaObjects_f0223a0": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'pending', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"updateLfsMetaObjects_3e640f8": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (62))`,
		"selectLfsMetaObjects_d99ec16": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at", "repository"."id" AS "repository__id", "repository"."user_id" AS "repository__user_id", "repository"."path" AS "repository__path", "repository"."git_path" AS "repository__git_path", "repository"."name" AS "repository__name", "repository"."nickname" AS "repository__nickname", "repository"."description" AS "repository__description", "repository"."private" AS "repository__private", "repository"."pending_publish" AS "repository__pending_publish", "repository"."labels" AS "repository__labels", "repository"."license" AS "repository__license", "repository"."compliance_status" AS "repository__compliance_status", "repository"."commercial_permission" AS "repository__commercial_permission", "repository"."readme" AS "repository__readme", "repository"."default_branch" AS "repository__default_branch", "repository"."likes" AS "repository__likes", "repository"."download_count" AS "repository__download_count", "repository"."repository_type" AS "repository__repository_type", "repository"."http_clone_url" AS "repository__http_clone_url", "repository"."ssh_clone_url" AS "repository__ssh_clone_url", "repository"."source" AS "repository__source", "repository"."sync_status" AS "repository__sync_status", "repository"."sensitive_check_status" AS "repository__sensitive_check_status", "repository"."ms_path" AS "repository__ms_path", "repository"."csg_path" AS "repository__csg_path", "repository"."hf_path" AS "repository__hf_path", "repository"."github_path" AS "repository__github_path", "repository"."lfs_objects_size" AS "repository__lfs_objects_size", "repository"."star_count" AS "repository__star_count", "repository"."deleted_at" AS "repository__deleted_at", "repository"."migrated" AS "repository__migrated", "repository"."hashed" AS "repository__hashed", "repository"."org_inherit_blocked" AS "repository__org_inherit_blocked", "repository"."xnet_enabled" AS "repository__xnet_enabled", "repository"."current_xnet_migration_task_id" AS "repository__current_xnet_migration_task_id", "repository"."xnet_migration_intent" AS "repository__xnet_migration_intent", "repository"."created_at" AS "repository__created_at", "repository"."updated_at" AS "repository__updated_at", "repository__current_xnet_migration_task"."id" AS "repository__current_xnet_migration_task__id", "repository__current_xnet_migration_task"."repository_id" AS "repository__current_xnet_migration_task__repository_id", "repository__current_xnet_migration_task"."last_message" AS "repository__current_xnet_migration_task__last_message", "repository__current_xnet_migration_task"."status" AS "repository__current_xnet_migration_task__status", "repository__current_xnet_migration_task"."created_at" AS "repository__current_xnet_migration_task__created_at", "repository__current_xnet_migration_task"."updated_at" AS "repository__current_xnet_migration_task__updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" LEFT JOIN "repositories" AS "repository" ON ("repository"."id" = "lfs_meta_object"."repository_id") AND "repository"."deleted_at" IS NULL LEFT JOIN "xnet_migration_tasks" AS "repository__current_xnet_migration_task" ON ("repository__current_xnet_migration_task"."id" = "repository"."current_xnet_migration_task_id") WHERE (lfs_meta_object.id IN (62)) ORDER BY "lfs_meta_object"."id" ASC`,
		"selectLfsMetaObjects_debd377": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (id = 62) FOR UPDATE`,
		"updateLfsMetaObjects_4b2fdc9": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatched_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 62)`,
		"selectLfsMetaObjects_3d0508c": `SELECT count(*) FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}'))`,
		"selectLfsMetaObjects_7b2086e": `SELECT "lfs_meta_object"."repository_id", COUNT(*) AS count FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}') GROUP BY "repository_id"`,
		"selectLfsMetaObjects_b04e922": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='active' and repository_id=1)`,
		"insertStatement_f54c70d":      `INSERT INTO xnet_dispatch_rate_limits (name, next_allowed_at) VALUES ('publish', clock_timestamp()) ON CONFLICT (name) DO NOTHING`,
		"withStatement_330b3bd":        `WITH db_clock AS MATERIALIZED (SELECT clock_timestamp() AS now) SELECT next_allowed_at <= db_clock.now AS acquired, GREATEST( CEIL(EXTRACT(EPOCH FROM (next_allowed_at - db_clock.now)) * 1000000), 0 )::BIGINT AS wait_microseconds FROM xnet_dispatch_rate_limits CROSS JOIN db_clock WHERE name = 'publish' FOR UPDATE OF xnet_dispatch_rate_limits`,
		"updateStatement_fd1d302":      `UPDATE xnet_dispatch_rate_limits SET next_allowed_at = clock_timestamp() + CAST('50ms' AS INTERVAL) WHERE name = 'publish'`,
		"updateLfsMetaObjects_266dabf": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_used = true, xnet_dispatch_status = 'completed', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, updated_at = '{{timestamp}}' WHERE (repository_id = 123 AND oid = 'complete-me')`,
		"selectLfsMetaObjects_93f81db": `SELECT EXISTS (SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid = 'test-oid-exists' AND repository_id != 1001))`,
		"selectLfsMetaObjects_c74382d": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='test-oid-123' and repository_id=123)`,
		"selectNamespaces_d293ec1":     `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (path = 'ns') AND "namespace"."deleted_at" IS NULL)`,
		"selectUsers_59f0bb0":          `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'ns') AND "user"."deleted_at" IS NULL`,
		"insertUsers_0543aa8":          `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '15ee8c27-d0cb-5cee-9bf8-f8d987ae0050', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"selectNamespaces_d23eb2c":     `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('ns')) ORDER BY deleted_at IS NULL DESC, (path = 'ns') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"insertRepositories_8399f24":   `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (DEFAULT, 0, 'ns/repo', 'models_ns/repo', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"selectNamespaces_9394db6":     `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('ns')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'ns') DESC, namespace.id ASC LIMIT 1`,
		"selectLfsMetaObjects_9d14b64": `SELECT "lfs_meta_object"."oid", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 15) FOR UPDATE`,
		"selectRepositories_218d769":   `SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE (id =15) AND "repository"."deleted_at" IS NULL`,
		"selectMirrors_df1ffd2":        `SELECT "mirror"."id", "mirror"."interval", "mirror"."source_url", "mirror"."mirror_source_id", "mirror"."username", "mirror"."access_token", "mirror"."push_url", "mirror"."push_username", "mirror"."push_access_token", "mirror"."repository_id", "mirror"."repository_type", "mirror"."repository_creator_id", "mirror"."last_updated_at", "mirror"."source_repo_path", "mirror"."local_repo_path", "mirror"."last_message", "mirror"."mirror_task_id", "mirror"."push_mirror_created", "mirror"."status", "mirror"."progress", "mirror"."next_execution_timestamp", "mirror"."mirror_priority", "mirror"."retry_count", "mirror"."remote_updated_at", "mirror"."current_task_id", "mirror"."created_at", "mirror"."updated_at" FROM "mirrors" AS "mirror" WHERE (repository_id = 18) ORDER BY "id" FOR UPDATE`,
		"selectLfsMetaObjects_d76e7b4": `SELECT "lfs_meta_object"."oid", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 18) FOR UPDATE`,
		"deleteLfsMetaObjects_40be9f2": `DELETE FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 18)`,
		"insertLfsMetaObjects_e3d533b": `INSERT INTO "lfs_meta_objects" ("latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, 'one', 10, 18, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'two', 20, 18, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"`,
		"updateRepositories_11369da":   `UPDATE "repositories" AS "repository" SET lfs_objects_size = 30 WHERE (id = 18) AND "repository"."deleted_at" IS NULL`,
		"selectRepositories_0a9135f":   `SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE (id =18) AND "repository"."deleted_at" IS NULL`,
		"updateRepositories_73a4c30":   `UPDATE "repositories" AS "repository" SET lfs_objects_size = 0 WHERE (id = 18) AND "repository"."deleted_at" IS NULL`,
		"selectLfsMetaObjects_dcbfcf0": `SELECT EXISTS (SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 123 AND xnet_used = false))`,
		"updateLfsMetaObjects_d3a05f7": `UPDATE "lfs_meta_objects" AS "lfs_meta_object" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (1))`,
		"selectLfsMetaObjects_d82938d": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at", "repository"."id" AS "repository__id", "repository"."user_id" AS "repository__user_id", "repository"."path" AS "repository__path", "repository"."git_path" AS "repository__git_path", "repository"."name" AS "repository__name", "repository"."nickname" AS "repository__nickname", "repository"."description" AS "repository__description", "repository"."private" AS "repository__private", "repository"."pending_publish" AS "repository__pending_publish", "repository"."labels" AS "repository__labels", "repository"."license" AS "repository__license", "repository"."compliance_status" AS "repository__compliance_status", "repository"."commercial_permission" AS "repository__commercial_permission", "repository"."readme" AS "repository__readme", "repository"."default_branch" AS "repository__default_branch", "repository"."likes" AS "repository__likes", "repository"."download_count" AS "repository__download_count", "repository"."repository_type" AS "repository__repository_type", "repository"."http_clone_url" AS "repository__http_clone_url", "repository"."ssh_clone_url" AS "repository__ssh_clone_url", "repository"."source" AS "repository__source", "repository"."sync_status" AS "repository__sync_status", "repository"."sensitive_check_status" AS "repository__sensitive_check_status", "repository"."ms_path" AS "repository__ms_path", "repository"."csg_path" AS "repository__csg_path", "repository"."hf_path" AS "repository__hf_path", "repository"."github_path" AS "repository__github_path", "repository"."lfs_objects_size" AS "repository__lfs_objects_size", "repository"."star_count" AS "repository__star_count", "repository"."deleted_at" AS "repository__deleted_at", "repository"."migrated" AS "repository__migrated", "repository"."hashed" AS "repository__hashed", "repository"."org_inherit_blocked" AS "repository__org_inherit_blocked", "repository"."xnet_enabled" AS "repository__xnet_enabled", "repository"."current_xnet_migration_task_id" AS "repository__current_xnet_migration_task_id", "repository"."xnet_migration_intent" AS "repository__xnet_migration_intent", "repository"."created_at" AS "repository__created_at", "repository"."updated_at" AS "repository__updated_at", "repository__current_xnet_migration_task"."id" AS "repository__current_xnet_migration_task__id", "repository__current_xnet_migration_task"."repository_id" AS "repository__current_xnet_migration_task__repository_id", "repository__current_xnet_migration_task"."last_message" AS "repository__current_xnet_migration_task__last_message", "repository__current_xnet_migration_task"."status" AS "repository__current_xnet_migration_task__status", "repository__current_xnet_migration_task"."created_at" AS "repository__current_xnet_migration_task__created_at", "repository__current_xnet_migration_task"."updated_at" AS "repository__current_xnet_migration_task__updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" LEFT JOIN "repositories" AS "repository" ON ("repository"."id" = "lfs_meta_object"."repository_id") AND "repository"."deleted_at" IS NULL LEFT JOIN "xnet_migration_tasks" AS "repository__current_xnet_migration_task" ON ("repository__current_xnet_migration_task"."id" = "repository"."current_xnet_migration_task_id") WHERE (lfs_meta_object.id IN (1)) ORDER BY "lfs_meta_object"."id" ASC`,
		"selectLfsMetaObjects_21e9b71": `SELECT EXISTS (SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (lfs_meta_object.oid = 'shared') AND (lfs_meta_object.repository_id != 16) AND (repository.deleted_at IS NULL))`,
		"selectLfsMetaObjects_6779856": `SELECT "lfs_meta_object"."id", "lfs_meta_object"."repository_id" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatch_attempts >= 2) AND (xnet_dispatched_at < '{{timestamp}}') ORDER BY "id" ASC LIMIT 2 FOR UPDATE SKIP LOCKED`,
		"selectLfsMetaObjects_710bce8": `SELECT "lfs_meta_object"."latest_commit_id", "lfs_meta_object"."id", "lfs_meta_object"."oid", "lfs_meta_object"."size", "lfs_meta_object"."repository_id", "lfs_meta_object"."existing", "lfs_meta_object"."xnet_used", "lfs_meta_object"."xnet_dispatch_status", "lfs_meta_object"."xnet_dispatched_at", "lfs_meta_object"."xnet_next_attempt_at", "lfs_meta_object"."xnet_dispatch_attempts", "lfs_meta_object"."created_at", "lfs_meta_object"."updated_at" FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (oid='slow-publish' and repository_id=1)`,
	},
	Columns: map[string][]string{
		"lfsMetaObjectsFields_2b25b0f": {"latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"},
		"lfsMetaObjectsFields_d143ee8": {"latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at"},
		"lfsMetaObjectsFields_d5258e0": {"latest_commit_id", "id", "xnet_next_attempt_at", "created_at", "updated_at"},
		"lfsMetaObjectsFields_10816ec": {"oid", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts"},
		"lfsMetaObjectsFields_67be8ae": {"latest_commit_id", "id", "xnet_next_attempt_at", "created_at", "updated_at", "xnet_dispatched_at", "xnet_dispatch_attempts"},
		"mirrorsFields_31a33c0":        {"id", "interval", "source_url", "mirror_source_id", "username", "access_token", "push_url", "push_username", "push_access_token", "repository_id", "repository_type", "repository_creator_id", "last_updated_at", "source_repo_path", "local_repo_path", "last_message", "mirror_task_id", "push_mirror_created", "status", "progress", "next_execution_timestamp", "mirror_priority", "retry_count", "remote_updated_at", "current_task_id", "created_at", "updated_at"},
		"lfsMetaObjectsFields_d91eb9f": {"id", "oid", "size", "repository_id", "existing", "created_at", "updated_at", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "latest_commit_id"},
		"lfsMetaObjectsFields_1829f41": {"latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at"},
		"repositoriesFields_0a1aee6":   {"description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"lfsMetaObjectsFields_ec77b30": {"latest_commit_id", "id", "oid", "size", "repository_id", "existing", "xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at", "updated_at", "repository__id", "repository__user_id", "repository__path", "repository__git_path", "repository__name", "repository__nickname", "repository__description", "repository__private", "repository__pending_publish", "repository__labels", "repository__license", "repository__compliance_status", "repository__commercial_permission", "repository__readme", "repository__default_branch", "repository__likes", "repository__download_count", "repository__repository_type", "repository__http_clone_url", "repository__ssh_clone_url", "repository__source", "repository__sync_status", "repository__sensitive_check_status", "repository__ms_path", "repository__csg_path", "repository__hf_path", "repository__github_path", "repository__lfs_objects_size", "repository__star_count", "repository__deleted_at", "repository__migrated", "repository__hashed", "repository__org_inherit_blocked", "repository__xnet_enabled", "repository__current_xnet_migration_task_id", "repository__xnet_migration_intent", "repository__created_at", "repository__updated_at", "repository__current_xnet_migration_task__id", "repository__current_xnet_migration_task__repository_id", "repository__current_xnet_migration_task__last_message", "repository__current_xnet_migration_task__status", "repository__current_xnet_migration_task__created_at", "repository__current_xnet_migration_task__updated_at"},
		"lfsMetaObjectsFields_56dad55": {"latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "created_at", "updated_at"},
		"lfsMetaObjectsFields_435cd1b": {"latest_commit_id", "id", "xnet_dispatched_at", "created_at", "updated_at"},
		"usersFields_c304ed0":          {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":          {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":     {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"repositoriesFields_18939ad":   {"id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":     {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoriesFields_acc79fa":   {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at"},
		"repositoriesFields_24577f2":   {"id", "description", "pending_publish", "labels", "license", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestLfsMetaStore_BulkUpdateExistingByOIDs": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'existing-oid', 1024, 123, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",68,null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.87843Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'missing-oid', 2048, 123, TRUE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",69,null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.87843Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'missing-oid', 4096, 456, TRUE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",70,null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.87843Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET existing = TRUE, updated_at = '{{timestamp}}' WHERE (repository_id = 123) AND (oid IN ('existing-oid'))","affected":1},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET existing = FALSE, updated_at = '{{timestamp}}' WHERE (repository_id = 123) AND (oid IN ('missing-oid'))","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='existing-oid' and repository_id=123)","rows":[["",68,"existing-oid",1024,123,true,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.880563Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='missing-oid' and repository_id=123)","rows":[["",69,"missing-oid",2048,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.881049Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='missing-oid' and repository_id=456)","rows":[["",70,"missing-oid",4096,456,true,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.87843Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"selectLfsMetaObjects_7698b97","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",68,"existing-oid",1024,123,true,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.880563Z"}],
  ["",69,"missing-oid",2048,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.87843Z"},{"time":"2026-11-04T17:38:16.881049Z"}]
]}
]`,
		},
		"TestLfsMetaStore_BulkUpdateOrCreatePreservesXnetDispatchState": {
			"default": `[
{"rows":[["",31,null,{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-11-04T17:38:16.09836Z"}]],"sql_ref":"insertLfsMetaObjects_07f8bc2","columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"rows":[["preserve-in-bulk",false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ae77dbd","columns_ref":"lfsMetaObjectsFields_67be8ae","rows":[
  ["",32,null,{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-09-24T08:00:00Z"},2],
  ["",33,null,{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-11-04T17:38:16.09836Z"},null,0]
]},
{"affected":0,"sql_ref":"updateRepositories_277a2c0"},
{"tx":"commit"},
{"rows":[["",32,"preserve-in-bulk",99,456,true,false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2,{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-11-04T17:38:16.09836Z"}]],"sql_ref":"selectLfsMetaObjects_be84468","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",33,"new-in-bulk",5,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.09836Z"},{"time":"2026-11-04T17:38:16.09836Z"}]],"sql_ref":"selectLfsMetaObjects_1d13123","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
			"ee": `[
{"rows":[["",31,null,{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-11-04T17:38:43.100939Z"}]],"sql_ref":"insertLfsMetaObjects_07f8bc2","columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_f4ed0a2","columns_ref":"mirrorsFields_31a33c0"},
{"rows":[["preserve-in-bulk",false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ae77dbd","columns_ref":"lfsMetaObjectsFields_67be8ae","rows":[
  ["",32,null,{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-09-24T08:00:00Z"},2],
  ["",33,null,{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-11-04T17:38:43.100939Z"},null,0]
]},
{"affected":0,"sql_ref":"updateRepositories_277a2c0"},
{"tx":"commit"},
{"rows":[["",32,"preserve-in-bulk",99,456,true,false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2,{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-11-04T17:38:43.100939Z"}]],"sql_ref":"selectLfsMetaObjects_be84468","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",33,"new-in-bulk",5,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.100939Z"},{"time":"2026-11-04T17:38:43.100939Z"}]],"sql_ref":"selectLfsMetaObjects_1d13123","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
			"saas": `[
{"rows":[["",31,null,{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-11-04T17:39:13.731678Z"}]],"sql_ref":"insertLfsMetaObjects_07f8bc2","columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_f4ed0a2","columns_ref":"mirrorsFields_31a33c0"},
{"rows":[["preserve-in-bulk",false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ae77dbd","columns_ref":"lfsMetaObjectsFields_67be8ae","rows":[
  ["",32,null,{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-09-24T08:00:00Z"},2],
  ["",33,null,{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-11-04T17:39:13.731678Z"},null,0]
]},
{"affected":0,"sql_ref":"updateRepositories_277a2c0"},
{"tx":"commit"},
{"rows":[["",32,"preserve-in-bulk",99,456,true,false,"dispatched",{"time":"2026-09-24T08:00:00Z"},null,2,{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-11-04T17:39:13.731678Z"}]],"sql_ref":"selectLfsMetaObjects_be84468","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",33,"new-in-bulk",5,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.731678Z"},{"time":"2026-11-04T17:39:13.731678Z"}]],"sql_ref":"selectLfsMetaObjects_1d13123","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_CRUD": {
			"default": `[
{"rows":[["",26,null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"insertLfsMetaObjects_982113b","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_2b29e99","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_7698b97","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"selectLfsMetaObjects_d0444c6","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[[26,"foobar",999,123,false,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.062965Z"},false,"pending",null,null,0,""]],"sql_ref":"updateLfsMetaObjects_b5078c2","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"rows":[["",26,"foobar",999,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.062965Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"updateLfsMetaObjects_3918edb","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"tx":"begin"},
{"rows":[[456]],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE (id = 456) AND \"repository\".\"deleted_at\" IS NULL FOR SHARE","columns":["id"]},
{"rows":[["",27,null,null,0,{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"insertLfsMetaObjects_13cdbd9","columns_ref":"lfsMetaObjectsFields_1829f41"},
{"tx":"commit"},
{"rows":[["",27,"bar",998,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.063531Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"rows":[["bar",false,"pending",null,null,0]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ce9ee0e","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",28,null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}],
  ["",29,null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}],
  ["",30,null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]
]},
{"affected":0,"sql_ref":"updateRepositories_3dae40a"},
{"tx":"commit"},
{"rows":[["",28,"foobar",1,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",29,"bar",2,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",30,"barfoo",3,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.060361Z"},{"time":"2026-11-04T17:38:16.060361Z"}]],"sql_ref":"selectLfsMetaObjects_79f1e9c","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_92bb0b3"},
{"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
			"ee": `[
{"rows":[["",26,null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"insertLfsMetaObjects_982113b","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_2b29e99","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_7698b97","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"selectLfsMetaObjects_d0444c6","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[[26,"foobar",999,123,false,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.063469Z"},false,"pending",null,null,0,""]],"sql_ref":"updateLfsMetaObjects_b5078c2","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"rows":[["",26,"foobar",999,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.063469Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"updateLfsMetaObjects_3918edb","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"tx":"begin"},
{"rows":[[456]],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE (id = 456) AND \"repository\".\"deleted_at\" IS NULL FOR SHARE","columns":["id"]},
{"rows":[["",27,null,null,0,{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"insertLfsMetaObjects_13cdbd9","columns_ref":"lfsMetaObjectsFields_1829f41"},
{"tx":"commit"},
{"rows":[["",27,"bar",998,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.063967Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_f4ed0a2","columns_ref":"mirrorsFields_31a33c0"},
{"rows":[["bar",false,"pending",null,null,0]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ce9ee0e","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",28,null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}],
  ["",29,null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}],
  ["",30,null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]
]},
{"affected":0,"sql_ref":"updateRepositories_3dae40a"},
{"tx":"commit"},
{"rows":[["",28,"foobar",1,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",29,"bar",2,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",30,"barfoo",3,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:43.060876Z"},{"time":"2026-11-04T17:38:43.060876Z"}]],"sql_ref":"selectLfsMetaObjects_79f1e9c","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_92bb0b3"},
{"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
			"saas": `[
{"rows":[["",26,null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"insertLfsMetaObjects_982113b","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_2b29e99","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",26,"foobar",0,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_7698b97","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"selectLfsMetaObjects_d0444c6","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[[26,"foobar",999,123,false,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.69347Z"},false,"pending",null,null,0,""]],"sql_ref":"updateLfsMetaObjects_b5078c2","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"rows":[["",26,"foobar",999,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.69347Z"}]],"sql_ref":"selectLfsMetaObjects_d308f49","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql_ref":"updateLfsMetaObjects_3918edb","columns_ref":"lfsMetaObjectsFields_d91eb9f"},
{"tx":"begin"},
{"rows":[[456]],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE (id = 456) AND \"repository\".\"deleted_at\" IS NULL FOR SHARE","columns":["id"]},
{"rows":[["",27,null,null,0,{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"insertLfsMetaObjects_13cdbd9","columns_ref":"lfsMetaObjectsFields_1829f41"},
{"tx":"commit"},
{"rows":[["",27,"bar",998,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.693945Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_f4ed0a2","columns_ref":"mirrorsFields_31a33c0"},
{"rows":[["bar",false,"pending",null,null,0]],"sql_ref":"selectLfsMetaObjects_55aca55","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_bb5355c"},
{"sql_ref":"insertLfsMetaObjects_ce9ee0e","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",28,null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}],
  ["",29,null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}],
  ["",30,null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]
]},
{"affected":0,"sql_ref":"updateRepositories_3dae40a"},
{"tx":"commit"},
{"rows":[["",28,"foobar",1,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",29,"bar",2,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_81bb012","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",30,"barfoo",3,456,false,false,"pending",null,null,0,{"time":"2026-11-04T17:39:13.690518Z"},{"time":"2026-11-04T17:39:13.690518Z"}]],"sql_ref":"selectLfsMetaObjects_79f1e9c","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"deleteLfsMetaObjects_92bb0b3"},
{"sql_ref":"selectLfsMetaObjects_0bb7a2f","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ClaimExcludesSoftDeletedRepositories": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9141, 0, 'xnet-intent/9141', 'xnet-intent/9141.git', 'repo-9141', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9142, 0, 'xnet-intent/9142', 'xnet-intent/9142.git', 'repo-9142', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'active' WHERE (id IN (9141, 9142)) AND \"repository\".\"deleted_at\" IS NULL","affected":2},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'deleted-pending', 0, 9141, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'deleted-retry', 0, 9141, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'deleted-expired', 0, 9141, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'live-pending', 0, 9142, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",8,null,null,0,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}],
  ["",9,null,null,1,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}],
  ["",10,{"time":"2026-11-04T16:38:15.706294Z"},null,1,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}],
  ["",11,null,null,0,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}]
]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET deleted_at = NOW() WHERE (id = 9141) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.706552Z"}]]},
{"rows":[["",11,"live-pending",0,9142,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (11))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (11)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",11,"live-pending",0,9142,false,false,"dispatched",{"time":"2026-11-04T17:38:15.706552Z"},null,1,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"},9142,0,"xnet-intent/9142","xnet-intent/9142.git","repo-9142","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT pg_advisory_xact_lock_shared(hashtextextended('xnet_dispatch:repo:9141', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.708465Z"}]]},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 9141) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 1 FOR UPDATE OF lfs_meta_object SKIP LOCKED","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 9141) ORDER BY \"id\" ASC","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",8,"deleted-pending",0,9141,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}],
  ["",9,"deleted-retry",0,9141,false,false,"failed",null,null,1,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}],
  ["",10,"deleted-expired",0,9141,false,false,"dispatched",{"time":"2026-11-04T16:38:15.706294Z"},null,1,{"time":"2026-11-04T17:38:15.702858Z"},{"time":"2026-11-04T17:38:15.702858Z"}]
]}
]`,
		},
		"TestLfsMetaStore_ClaimXnetDispatchObjects": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":29823},{"clock_offset_us":29823}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":29823},{"clock_offset_us":29823}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":29823},{"clock_offset_us":29823}]],"sql_ref":"insertRepositories_213352c","columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (4, 0, 'xnet-intent/4', 'xnet-intent/4.git', 'repo-4', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"clock_offset_us":33055}]]},
{"affected":4,"sql_ref":"updateRepositories_a491797"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 2 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 2 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id IN (SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE (xnet_migration_intent = 'active') AND \"repository\".\"deleted_at\" IS NULL))","affected":0},
{"tx":"commit"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'pending-1', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",1,null,null,0,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'pending-2', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",2,null,null,0,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active', 0, 2, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",3,null,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired', 0, 2, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",4,null,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'retryable', 0, 3, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",5,null,null,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'exhausted', 0, 3, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",6,null,null,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'completed', 0, 4, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",7,null,null,0,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"clock_offset_us":36430}]]},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 2) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 3 FOR UPDATE OF lfs_meta_object SKIP LOCKED","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",1,"pending-1",0,1,false,false,"pending",null,null,0,{"clock_offset_us":29823},{"clock_offset_us":29823}],
  ["",2,"pending-2",0,1,false,false,"pending",null,null,0,{"clock_offset_us":29823},{"clock_offset_us":29823}],
  ["",4,"expired",0,2,false,false,"dispatched",{"clock_offset_us":-659964641},null,1,{"clock_offset_us":29823},{"clock_offset_us":29823}]
]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (1, 2, 4))","affected":3},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (1, 2, 4)) ORDER BY \"lfs_meta_object\".\"id\" ASC","columns_ref":"lfsMetaObjectsFields_ec77b30","rows":[
  ["",1,"pending-1",0,1,false,false,"dispatched",{"clock_offset_us":36430},null,1,{"clock_offset_us":29823},{"clock_offset_us":29823},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"clock_offset_us":29823},{"clock_offset_us":29823},null,null,null,null,null,null],
  ["",2,"pending-2",0,1,false,false,"dispatched",{"clock_offset_us":36430},null,1,{"clock_offset_us":29823},{"clock_offset_us":29823},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"clock_offset_us":29823},{"clock_offset_us":29823},null,null,null,null,null,null],
  ["",4,"expired",0,2,false,false,"dispatched",{"clock_offset_us":36430},null,2,{"clock_offset_us":29823},{"clock_offset_us":29823},2,0,"xnet-intent/2","xnet-intent/2.git","repo-2","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"clock_offset_us":29823},{"clock_offset_us":29823},null,null,null,null,null,null]
]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"clock_offset_us":38253}]]},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 2) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 10 FOR UPDATE OF lfs_meta_object SKIP LOCKED","rows":[["",5,"retryable",0,3,false,false,"failed",null,null,1,{"clock_offset_us":29823},{"clock_offset_us":29823}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (5))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (5)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",5,"retryable",0,3,false,false,"dispatched",{"clock_offset_us":38253},null,2,{"clock_offset_us":29823},{"clock_offset_us":29823},3,0,"xnet-intent/3","xnet-intent/3.git","repo-3","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"clock_offset_us":29823},{"clock_offset_us":29823},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_ClaimXnetDispatchObjectsForRepository": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":2,"sql_ref":"updateRepositories_ecdbf3d"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'other-repo', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",56,null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",57,null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"sql_ref":"insertLfsMetaObjects_dab5cdb","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",58,null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"sql_ref":"insertLfsMetaObjects_f7709a2","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_bc8649d"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.529579Z"}]]},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 2) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 10 FOR UPDATE OF lfs_meta_object SKIP LOCKED","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",57,"target-1",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}],
  ["",58,"target-2",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]
]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (57, 58))","affected":2},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (57, 58)) ORDER BY \"lfs_meta_object\".\"id\" ASC","columns_ref":"lfsMetaObjectsFields_ec77b30","rows":[
  ["",57,"target-1",0,2,false,false,"dispatched",{"time":"2026-11-04T17:38:16.529579Z"},null,1,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"},2,0,"xnet-intent/2","xnet-intent/2.git","repo-2","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"},null,null,null,null,null,null],
  ["",58,"target-2",0,2,false,false,"dispatched",{"time":"2026-11-04T17:38:16.529579Z"},null,1,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"},2,0,"xnet-intent/2","xnet-intent/2.git","repo-2","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"},null,null,null,null,null,null]
]},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='other-repo' and repository_id=1)","rows":[["",56,"other-repo",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.525086Z"},{"time":"2026-11-04T17:38:16.525086Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ClaimXnetDispatchObjectsHonorsGlobalMaxInFlight": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":2,"sql_ref":"updateRepositories_ecdbf3d"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active-elsewhere', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",59,null,{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"rows":[["",60,null,null,0,{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"sql_ref":"insertLfsMetaObjects_dab5cdb","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",61,null,null,0,{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"sql_ref":"insertLfsMetaObjects_f7709a2","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_bc8649d"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:claim_scheduler', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.571627Z"}]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 2) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 1 FOR UPDATE OF lfs_meta_object SKIP LOCKED","rows":[["",60,"target-1",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (60))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (60)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",60,"target-1",0,2,false,false,"dispatched",{"time":"2026-11-04T17:38:16.571627Z"},null,1,{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"},2,0,"xnet-intent/2","xnet-intent/2.git","repo-2","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.567126Z"},{"time":"2026-11-04T17:38:16.567126Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_bc8649d"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:claim_scheduler', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.574125Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_FailedDispatchWaitsForBackoff": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'retry-with-backoff', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",23,null,null,0,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.947266Z"}]]},
{"rows":[["",23,"retry-with-backoff",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"}]],"sql_ref":"selectLfsMetaObjects_74dd624","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_c406204"},
{"rows":[["",23,"retry-with-backoff",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:15.947266Z"},null,1,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_a356a70","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 23) FOR UPDATE","rows":[["",23,"retry-with-backoff",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:15.947266Z"},null,1,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.949777Z"}]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'failed', xnet_dispatched_at = NULL, xnet_next_attempt_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 23)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='retry-with-backoff' and repository_id=1)","rows":[["",23,"retry-with-backoff",0,1,false,false,"failed",null,{"time":"2026-11-04T17:39:15.949777Z"},1,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.949777Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.951033Z"}]]},
{"sql_ref":"selectLfsMetaObjects_74dd624","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.952065Z"}]]},
{"sql_ref":"selectLfsMetaObjects_74dd624","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_next_attempt_at = clock_timestamp() - INTERVAL '1 microsecond' WHERE (id = 23)","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.953262Z"}]]},
{"rows":[["",23,"retry-with-backoff",0,1,false,false,"failed",null,{"time":"2026-11-04T17:38:15.952772Z"},1,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.949777Z"}]],"sql_ref":"selectLfsMetaObjects_74dd624","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_c406204"},
{"rows":[["",23,"retry-with-backoff",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:15.953262Z"},null,2,{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.949777Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:15.94387Z"},{"time":"2026-11-04T17:38:15.94387Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_a356a70","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_FailureBackoffIncreasesWithAttempts": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'exponential-backoff', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",24,null,{"clock_offset_us":32481},{"clock_offset_us":32481}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"rows":[["",24,"exponential-backoff",0,1,false,false,"dispatched",{"clock_offset_us":33236},null,2,{"clock_offset_us":32481},{"clock_offset_us":32481}]],"sql_ref":"selectLfsMetaObjects_ed878c2","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 24) FOR UPDATE","rows":[["",24,"exponential-backoff",0,1,false,false,"dispatched",{"clock_offset_us":33236},null,2,{"clock_offset_us":32481},{"clock_offset_us":32481}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"clock_offset_us":33963}]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'failed', xnet_dispatched_at = NULL, xnet_next_attempt_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 24)","affected":1},
{"tx":"commit"},
{"rows":[["",24,"exponential-backoff",0,1,false,false,"failed",null,{"clock_offset_us":120033963},2,{"clock_offset_us":32481},{"clock_offset_us":33963}]],"sql_ref":"selectLfsMetaObjects_ed878c2","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_FailureBackoffIsCappedForLargeAttemptCount": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'capped-backoff', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 100, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",25,null,{"clock_offset_us":32324},{"clock_offset_us":32324}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"rows":[["",25,"capped-backoff",0,1,false,false,"dispatched",{"clock_offset_us":32977},null,100,{"clock_offset_us":32324},{"clock_offset_us":32324}]],"sql_ref":"selectLfsMetaObjects_5669128","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 25) FOR UPDATE","rows":[["",25,"capped-backoff",0,1,false,false,"dispatched",{"clock_offset_us":32977},null,100,{"clock_offset_us":32324},{"clock_offset_us":32324}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"clock_offset_us":33909}]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'failed', xnet_dispatched_at = NULL, xnet_next_attempt_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 25)","affected":1},
{"tx":"commit"},
{"rows":[["",25,"capped-backoff",0,1,false,false,"failed",null,{"clock_offset_us":1800033909},100,{"clock_offset_us":32324},{"clock_offset_us":33909}]],"sql_ref":"selectLfsMetaObjects_5669128","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_FailureDoesNotResumePausedDispatch": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'paused-in-flight', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",67,null,{"time":"2026-11-04T17:38:16.84118Z"},{"time":"2026-11-04T17:38:16.84118Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":0,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 67) FOR UPDATE","rows":[["",67,"paused-in-flight",0,1,false,false,"paused",null,null,1,{"time":"2026-11-04T17:38:16.84118Z"},{"time":"2026-11-04T17:38:16.844418Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='paused-in-flight' and repository_id=1)","rows":[["",67,"paused-in-flight",0,1,false,false,"paused",null,null,1,{"time":"2026-11-04T17:38:16.84118Z"},{"time":"2026-11-04T17:38:16.844418Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_PauseAndResumeAllXnetDispatch": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":2,"sql_ref":"updateRepositories_ecdbf3d"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",39,null,null,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-2', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",40,null,null,0,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":2,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"rows":[["",39,"repo-1",0,1,false,false,"pending",null,null,2,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"selectLfsMetaObjects_0a1199a","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",40,"repo-2",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"selectLfsMetaObjects_86a8724","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.177261Z"}]]},
{"sql_ref":"selectLfsMetaObjects_bb376e9","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.178107Z"}]]},
{"affected":2,"sql_ref":"updateRepositories_a491797"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"rows":[["",39,"repo-1",0,1,false,false,"pending",null,null,2,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"selectLfsMetaObjects_0a1199a","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",40,"repo-2",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.172403Z"},{"time":"2026-11-04T17:38:16.172403Z"}]],"sql_ref":"selectLfsMetaObjects_86a8724","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_PauseAndResumeXnetDispatchByRepository": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":2,"sql_ref":"updateRepositories_ecdbf3d"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-pending', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",34,null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-partially-used-budget', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",35,null,null,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-failed', 0, 1, FALSE, FALSE, 'failed', DEFAULT, '{{timestamp}}', 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"created_at\", \"updated_at\"","rows":[["",36,null,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"columns_ref":"lfsMetaObjectsFields_435cd1b"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-completed', 0, 1, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",37,null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-2-pending', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",38,null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":1,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":3,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"sql_ref":"selectLfsMetaObjects_0a1199a","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",37,"repo-1-completed",0,1,false,true,"completed",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}],
  ["",36,"repo-1-failed",0,1,false,false,"paused",null,null,5,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.139359Z"}],
  ["",34,"repo-1-pending",0,1,false,false,"paused",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.139359Z"}],
  ["",35,"repo-1-partially-used-budget",0,1,false,false,"paused",null,null,2,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.139359Z"}]
]},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.139208Z"}]]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (xnet_used = false) AND (xnet_dispatch_attempts < 5) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}'))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"lfs_meta_object\".\"repository_id\", COUNT(*) AS count FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (xnet_used = false) AND (xnet_dispatch_attempts >= 5) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}') GROUP BY \"repository_id\"","columns":["repository_id","count"]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_8c6eada"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.140522Z"}]]},
{"rows":[["",38,"repo-2-pending",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}]],"sql_ref":"selectLfsMetaObjects_bb376e9","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (38))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (38)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",38,"repo-2-pending",0,2,false,false,"dispatched",{"time":"2026-11-04T17:38:16.140522Z"},null,1,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"},2,0,"xnet-intent/2","xnet-intent/2.git","repo-2","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.142109Z"}]]},
{"affected":1,"sql_ref":"updateRepositories_f16acc8"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 1) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"affected":3,"sql_ref":"updateLfsMetaObjects_63929d9"},
{"tx":"commit"},
{"sql_ref":"selectLfsMetaObjects_0a1199a","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",37,"repo-1-completed",0,1,false,true,"completed",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"}],
  ["",34,"repo-1-pending",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}],
  ["",35,"repo-1-partially-used-budget",0,1,false,false,"pending",null,null,2,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}],
  ["",36,"repo-1-failed",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.143476Z"}]]},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" JOIN repositories AS repository ON repository.id = lfs_meta_object.repository_id WHERE (repository.deleted_at IS NULL) AND (repository.xnet_migration_intent = 'active') AND (xnet_used = false) AND (xnet_dispatch_attempts < 5) AND (xnet_dispatch_status = 'pending' OR (xnet_dispatch_status = 'failed' AND (xnet_next_attempt_at IS NULL OR xnet_next_attempt_at <= '{{timestamp}}')) OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 1) ORDER BY \"lfs_meta_object\".\"id\" ASC LIMIT 10 FOR UPDATE OF lfs_meta_object SKIP LOCKED","columns_ref":"lfsMetaObjectsFields_d143ee8","rows":[
  ["",34,"repo-1-pending",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}],
  ["",35,"repo-1-partially-used-budget",0,1,false,false,"pending",null,null,2,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}],
  ["",36,"repo-1-failed",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"}]
]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (34, 35, 36))","affected":3},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (34, 35, 36)) ORDER BY \"lfs_meta_object\".\"id\" ASC","columns_ref":"lfsMetaObjectsFields_ec77b30","rows":[
  ["",34,"repo-1-pending",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.143476Z"},null,1,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"},null,null,null,null,null,null],
  ["",35,"repo-1-partially-used-budget",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.143476Z"},null,3,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"},null,null,null,null,null,null],
  ["",36,"repo-1-failed",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.143476Z"},null,1,{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.142109Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.133907Z"},{"time":"2026-11-04T17:38:16.133907Z"},null,null,null,null,null,null]
]},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_RepositoryIntentScopesGlobalClaim": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9101, 0, 'xnet-intent/9101', 'xnet-intent/9101.git', 'repo-9101', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9102, 0, 'xnet-intent/9102', 'xnet-intent/9102.git', 'repo-9102', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active-repository', 0, 9101, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",12,null,null,0,{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'inactive-repository', 0, 9102, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",13,null,null,0,{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:repo:9101', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.747227Z"}]]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'active' WHERE (id = 9101) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 9101) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 3 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('paused', 'global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 3 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 9101)","affected":0},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.748641Z"}]]},
{"rows":[["",12,"active-repository",0,9101,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"}]],"sql_ref":"selectLfsMetaObjects_e8d348e","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (12))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (12)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",12,"active-repository",0,9101,false,false,"dispatched",{"time":"2026-11-04T17:38:15.748641Z"},null,1,{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"},9101,0,"xnet-intent/9101","xnet-intent/9101.git","repo-9101","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:15.743916Z"},{"time":"2026-11-04T17:38:15.743916Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_RepositoryPauseExcludesFutureObjects": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9201, 0, 'xnet-intent/9201', 'xnet-intent/9201.git', 'repo-9201', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.783476Z"},{"time":"2026-11-04T17:38:15.783476Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:repo:9201', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.786066Z"}]]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'active' WHERE (id = 9201) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 9201) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 3 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('paused', 'global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 3 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 9201)","affected":0},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:repo:9201', 0))","affected":1},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'paused' WHERE (id = 9201) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'paused', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (repository_id = 9201) AND (xnet_dispatch_status NOT IN ('paused'))","affected":0},
{"tx":"commit"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'created-after-repository-stop', 0, 9201, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",14,null,null,0,{"time":"2026-11-04T17:38:15.783476Z"},{"time":"2026-11-04T17:38:15.783476Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.789042Z"}]]},
{"sql_ref":"selectLfsMetaObjects_e8d348e","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_RepositoryPauseOverridesGlobalPause": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repository-paused-after-global', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",54,null,null,0,{"time":"2026-11-04T17:38:16.44683Z"},{"time":"2026-11-04T17:38:16.44683Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":0,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":0,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.451723Z"}]]},
{"affected":0,"sql_ref":"updateRepositories_a491797"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='repository-paused-after-global' and repository_id=1)","rows":[["",54,"repository-paused-after-global",0,1,false,false,"paused",null,null,0,{"time":"2026-11-04T17:38:16.44683Z"},{"time":"2026-11-04T17:38:16.451133Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ResumeAllDoesNotResumeRepositoryPause": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.403812Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.403812Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":2,"sql_ref":"updateRepositories_ecdbf3d"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'manually-paused', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",52,null,null,0,{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.403812Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'globally-paused', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",53,null,null,0,{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.403812Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":1,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":1,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.410169Z"}]]},
{"affected":1,"sql_ref":"updateRepositories_a491797"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='manually-paused' and repository_id=1)","rows":[["",52,"manually-paused",0,1,false,false,"paused",null,null,0,{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.409152Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='globally-paused' and repository_id=2)","rows":[["",53,"globally-paused",0,2,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.403812Z"},{"time":"2026-11-04T17:38:16.403812Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ResumeAllRestartsExpiredExhaustedDispatchButPreservesRepositoryPause": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.365212Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.365212Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_f41e3f9"},
{"rows":[["",50,null,{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.365212Z"}]],"sql_ref":"insertLfsMetaObjects_dec840d","columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repository-paused', 0, 2, FALSE, FALSE, 'paused', DEFAULT, DEFAULT, 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",51,null,null,{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.365212Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.368928Z"}]]},
{"affected":1,"sql_ref":"updateRepositories_a491797"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"rows":[["",50,"expired-exhausted",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.368928Z"}]],"sql_ref":"selectLfsMetaObjects_5307062","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",51,"repository-paused",0,2,false,false,"paused",null,null,5,{"time":"2026-11-04T17:38:16.365212Z"},{"time":"2026-11-04T17:38:16.365212Z"}]],"sql_ref":"selectLfsMetaObjects_9a3f0bf","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ResumeAllRestartsFailedButPreservesRepositoryPause": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"sql_ref":"insertRepositories_957bc7b","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"sql_ref":"insertRepositories_213352c","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_f41e3f9"},
{"rows":[["",47,null,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"sql_ref":"insertLfsMetaObjects_613a6a4","columns_ref":"lfsMetaObjectsFields_435cd1b"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repository-paused', 0, 2, FALSE, FALSE, 'paused', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",48,null,null,0,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'globally-paused', 0, 3, FALSE, FALSE, 'global_paused', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",49,null,null,0,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.332147Z"}]]},
{"affected":2,"sql_ref":"updateRepositories_a491797"},
{"affected":2,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"rows":[["",47,"exhausted",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.332147Z"}]],"sql_ref":"selectLfsMetaObjects_cba0eae","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",48,"repository-paused",0,2,false,false,"paused",null,null,0,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.327695Z"}]],"sql_ref":"selectLfsMetaObjects_9a3f0bf","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='globally-paused' and repository_id=3)","rows":[["",49,"globally-paused",0,3,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.327695Z"},{"time":"2026-11-04T17:38:16.332147Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ResumeAllRestoresBudgetForExhaustedGloballyPausedObject": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.208118Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'exhausted-before-global-pause', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",41,null,null,{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.208118Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":1,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.212291Z"}]]},
{"affected":1,"sql_ref":"updateRepositories_a491797"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='exhausted-before-global-pause' and repository_id=1)","rows":[["",41,"exhausted-before-global-pause",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.212291Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.213694Z"}]]},
{"rows":[["",41,"exhausted-before-global-pause",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.212291Z"}]],"sql_ref":"selectLfsMetaObjects_74dd624","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (41))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (41)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",41,"exhausted-before-global-pause",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.213694Z"},null,1,{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.212291Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.208118Z"},{"time":"2026-11-04T17:38:16.208118Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_ResumeXnetDispatchRestartsExpiredExhaustedDispatch": {
			"default": `[
{"rows":[["",44,null,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.291309Z"}]],"sql_ref":"insertLfsMetaObjects_dec840d","columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active-exhausted', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",45,null,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.291309Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'other-repository', 0, 2, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",46,null,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.291309Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.293051Z"}]]},
{"affected":0,"sql_ref":"updateRepositories_f16acc8"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 1) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"affected":1,"sql_ref":"updateLfsMetaObjects_63929d9"},
{"tx":"commit"},
{"rows":[["",44,"expired-exhausted",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.293051Z"}]],"sql_ref":"selectLfsMetaObjects_5307062","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='active-exhausted' and repository_id=1)","rows":[["",45,"active-exhausted",0,1,false,false,"dispatched",{"time":"2026-11-04T17:37:16.291971Z"},null,5,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.291309Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",46,"other-repository",0,2,false,false,"dispatched",{"time":"2026-11-04T17:27:16.291971Z"},null,5,{"time":"2026-11-04T17:38:16.291309Z"},{"time":"2026-11-04T17:38:16.291309Z"}]],"sql_ref":"selectLfsMetaObjects_f75aa0d","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ResumeXnetDispatchRestartsFailedObjects": {
			"default": `[
{"rows":[["",42,null,{"time":"2026-11-04T17:38:16.252383Z"},{"time":"2026-11-04T17:38:16.252383Z"}]],"sql_ref":"insertLfsMetaObjects_613a6a4","columns_ref":"lfsMetaObjectsFields_435cd1b"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'other-repository', 0, 2, FALSE, FALSE, 'failed', DEFAULT, '{{timestamp}}', 5, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"created_at\", \"updated_at\"","rows":[["",43,null,{"time":"2026-11-04T17:38:16.252383Z"},{"time":"2026-11-04T17:38:16.252383Z"}]],"columns_ref":"lfsMetaObjectsFields_435cd1b"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.254001Z"}]]},
{"affected":0,"sql_ref":"updateRepositories_f16acc8"},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 1) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"affected":1,"sql_ref":"updateLfsMetaObjects_63929d9"},
{"tx":"commit"},
{"rows":[["",42,"exhausted",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.252383Z"},{"time":"2026-11-04T17:38:16.254001Z"}]],"sql_ref":"selectLfsMetaObjects_cba0eae","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"rows":[["",43,"other-repository",0,2,false,false,"failed",null,{"time":"2026-11-04T18:38:16.253056Z"},5,{"time":"2026-11-04T17:38:16.252383Z"},{"time":"2026-11-04T17:38:16.252383Z"}]],"sql_ref":"selectLfsMetaObjects_f75aa0d","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_StaleDispatchFailureDoesNotOverwriteRenewedClaim": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'stale-failure', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",63,null,null,0,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.657345Z"}]]},
{"rows":[["",63,"stale-failure",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_3b811ec"},
{"rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.657345Z"},null,1,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_c57edad","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatched_at = '{{timestamp}}' WHERE (id = 63)","affected":1},
{"rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:27:16.65724Z"},null,1,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"sql_ref":"selectLfsMetaObjects_e9e14d0","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.660025Z"}]]},
{"rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:27:16.65724Z"},null,1,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_3b811ec"},
{"rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.660025Z"},null,2,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_c57edad","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 63) FOR UPDATE","rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.660025Z"},null,2,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"rows":[["",63,"stale-failure",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.660025Z"},null,2,{"time":"2026-11-04T17:38:16.654011Z"},{"time":"2026-11-04T17:38:16.654011Z"}]],"sql_ref":"selectLfsMetaObjects_e9e14d0","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_StopAllExcludesFutureObjects": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9301, 0, 'xnet-intent/9301', 'xnet-intent/9301.git', 'repo-9301', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.822867Z"},{"time":"2026-11-04T17:38:15.822867Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('xnet_dispatch:repo:9301', 0))","affected":1},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.825227Z"}]]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'active' WHERE (id = 9301) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"UPDATE \"xnet_migration_tasks\" AS \"xnet_migration_task\" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT \"repository\".\"current_xnet_migration_task_id\" FROM \"repositories\" AS \"repository\" WHERE (id = 9301) AND (repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL)) AND (status = 'paused')","affected":0},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'pending', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, xnet_dispatch_attempts = CASE WHEN xnet_dispatch_status = 'failed' OR xnet_dispatch_attempts >= 3 THEN 0 ELSE xnet_dispatch_attempts END, updated_at = '{{timestamp}}' WHERE (xnet_used = false) AND (xnet_dispatch_status IN ('paused', 'global_paused', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatch_attempts >= 3 AND xnet_dispatched_at < '{{timestamp}}')) AND (repository_id = 9301)","affected":0},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":1,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'created-after-stop-all', 0, 9301, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",15,null,null,0,{"time":"2026-11-04T17:38:15.822867Z"},{"time":"2026-11-04T17:38:15.822867Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.827884Z"}]]},
{"sql_ref":"selectLfsMetaObjects_e8d348e","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_StopAllOnlyNormalizesDispatchedObjects": {
			"default": `[
{"rows":[["",64,null,null,0,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.802101Z"}]],"sql_ref":"insertLfsMetaObjects_f0223a0","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'failed', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",65,null,null,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.802101Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'dispatched', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",66,null,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.802101Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":0,"sql_ref":"updateRepositories_439ad64"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='pending' and repository_id=1)","rows":[["",64,"pending",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.802101Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='failed' and repository_id=1)","rows":[["",65,"failed",0,1,false,false,"failed",null,null,1,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.802101Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='dispatched' and repository_id=1)","rows":[["",66,"dispatched",0,1,false,false,"global_paused",null,null,1,{"time":"2026-11-04T17:38:16.802101Z"},{"time":"2026-11-04T17:38:16.805593Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_StopFenceRepositoryPauseOverridesGlobalPause": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'fenced-repository-paused-after-global', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",55,null,null,0,{"time":"2026-11-04T17:38:16.486826Z"},{"time":"2026-11-04T17:38:16.486826Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"affected":0,"sql_ref":"updateRepositories_439ad64"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_ca27388"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":0,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_91167d8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.490669Z"}]]},
{"affected":0,"sql_ref":"updateRepositories_a491797"},
{"affected":0,"sql_ref":"updateLfsMetaObjects_e0dde93"},
{"tx":"commit"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='fenced-repository-paused-after-global' and repository_id=1)","rows":[["",55,"fenced-repository-paused-after-global",0,1,false,false,"paused",null,null,0,{"time":"2026-11-04T17:38:16.486826Z"},{"time":"2026-11-04T17:38:16.490756Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_XnetDispatchClaimFenceRejectsPausedAndStaleClaims": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'fenced', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",62,null,null,0,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.611235Z"}]]},
{"rows":[["",62,"fenced",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_3e640f8"},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.611235Z"},null,1,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_d99ec16","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.611235Z"},null,1,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"}]],"sql_ref":"selectLfsMetaObjects_debd377","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.613843Z"}]]},
{"affected":1,"sql_ref":"updateLfsMetaObjects_4b2fdc9"},
{"tx":"commit"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatched_at = clock_timestamp() - INTERVAL '11 minutes' WHERE (id = 62)","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.615075Z"}]]},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:27:16.614501Z"},null,1,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.613843Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_3e640f8"},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.615075Z"},null,2,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.613843Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.607801Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_d99ec16","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.615075Z"},null,2,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.613843Z"}]],"sql_ref":"selectLfsMetaObjects_debd377","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"rows":[["",62,"fenced",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:16.615075Z"},null,2,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.613843Z"}]],"sql_ref":"selectLfsMetaObjects_debd377","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:16.618312Z"}]]},
{"affected":1,"sql_ref":"updateLfsMetaObjects_4b2fdc9"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":1,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"rows":[["",62,"fenced",0,1,false,false,"paused",null,null,2,{"time":"2026-11-04T17:38:16.607801Z"},{"time":"2026-11-04T17:38:16.620325Z"}]],"sql_ref":"selectLfsMetaObjects_debd377","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_XnetDispatchIgnoresSkewedCallerClock": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:38:15.862387Z"},{"time":"2026-11-04T17:38:15.862387Z"}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'clock-skew', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",16,null,null,0,{"time":"2026-11-04T17:38:15.862387Z"},{"time":"2026-11-04T17:38:15.862387Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.866026Z"}]]},
{"rows":[["",16,"clock-skew",0,1,false,false,"pending",null,null,0,{"time":"2026-11-04T17:38:15.862387Z"},{"time":"2026-11-04T17:38:15.862387Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'dispatched', xnet_dispatched_at = '{{timestamp}}', xnet_next_attempt_at = NULL, xnet_dispatch_attempts = xnet_dispatch_attempts + 1 WHERE (id IN (16))","affected":1},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\", \"repository__current_xnet_migration_task\".\"id\" AS \"repository__current_xnet_migration_task__id\", \"repository__current_xnet_migration_task\".\"repository_id\" AS \"repository__current_xnet_migration_task__repository_id\", \"repository__current_xnet_migration_task\".\"last_message\" AS \"repository__current_xnet_migration_task__last_message\", \"repository__current_xnet_migration_task\".\"status\" AS \"repository__current_xnet_migration_task__status\", \"repository__current_xnet_migration_task\".\"created_at\" AS \"repository__current_xnet_migration_task__created_at\", \"repository__current_xnet_migration_task\".\"updated_at\" AS \"repository__current_xnet_migration_task__updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"lfs_meta_object\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN \"xnet_migration_tasks\" AS \"repository__current_xnet_migration_task\" ON (\"repository__current_xnet_migration_task\".\"id\" = \"repository\".\"current_xnet_migration_task_id\") WHERE (lfs_meta_object.id IN (16)) ORDER BY \"lfs_meta_object\".\"id\" ASC","rows":[["",16,"clock-skew",0,1,false,false,"dispatched",{"time":"2026-11-04T17:38:15.866026Z"},null,1,{"time":"2026-11-04T17:38:15.862387Z"},{"time":"2026-11-04T17:38:15.862387Z"},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-04T17:38:15.862387Z"},{"time":"2026-11-04T17:38:15.862387Z"},null,null,null,null,null,null]],"columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.868601Z"}]]},
{"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.869315Z"}]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectLfsMetaObjects_3d0508c"},
{"columns":["repository_id","count"],"sql_ref":"selectLfsMetaObjects_7b2086e"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectLfsMetaObjects_8c6eada"}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStatsAndFailure": {
			"default": `[
{"rows":[["",17,null,null,0,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"sql_ref":"insertLfsMetaObjects_f0223a0","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",18,null,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired', 0, 1, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",19,null,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'retryable', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",20,null,null,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'exhausted', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",21,null,null,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'completed', 0, 1, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",22,null,null,0,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",18,"active",0,1,false,false,"dispatched",{"time":"2026-11-04T17:37:15.904944Z"},null,1,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"sql_ref":"selectLfsMetaObjects_b04e922","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.906607Z"}]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (xnet_used = false) AND (xnet_dispatch_attempts < 2) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}'))","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"lfs_meta_object\".\"repository_id\", COUNT(*) AS count FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (xnet_used = false) AND (xnet_dispatch_attempts >= 2) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}') GROUP BY \"repository_id\"","columns":["repository_id","count"],"rows":[[1,1]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_8c6eada"},
{"tx":"begin"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 18) FOR UPDATE","rows":[["",18,"active",0,1,false,false,"dispatched",{"time":"2026-11-04T17:37:15.904944Z"},null,1,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.904264Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:38:15.908334Z"}]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'failed', xnet_dispatched_at = NULL, xnet_next_attempt_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 18)","affected":1},
{"tx":"commit"},
{"rows":[["",18,"active",0,1,false,false,"failed",null,{"time":"2026-11-04T17:39:15.908334Z"},1,{"time":"2026-11-04T17:38:15.904264Z"},{"time":"2026-11-04T17:38:15.908334Z"}]],"sql_ref":"selectLfsMetaObjects_b04e922","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestXnetPublishRateLimiter_UsesDatabaseClockAndDoesNotReserveFutureSlots": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql_ref":"insertStatement_f54c70d"},
{"columns":["acquired","wait_microseconds"],"rows":[[true,0]],"sql_ref":"withStatement_330b3bd"},
{"affected":1,"sql_ref":"updateStatement_fd1d302"},
{"tx":"commit"},
{"sql":"SELECT next_allowed_at FROM xnet_dispatch_rate_limits WHERE name = 'publish'","columns":["next_allowed_at"],"rows":[[{"time":"2026-11-04T17:38:16.745249Z"}]]},
{"tx":"begin"},
{"affected":0,"sql_ref":"insertStatement_f54c70d"},
{"columns":["acquired","wait_microseconds"],"rows":[[false,48931]],"sql_ref":"withStatement_330b3bd"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"insertStatement_f54c70d"},
{"columns":["acquired","wait_microseconds"],"rows":[[false,48284]],"sql_ref":"withStatement_330b3bd"},
{"tx":"commit"},
{"sql":"SELECT next_allowed_at FROM xnet_dispatch_rate_limits WHERE name = 'publish'","columns":["next_allowed_at"],"rows":[[{"time":"2026-11-04T17:38:16.745249Z"}]]},
{"sql":"SELECT pg_sleep(0.06)","affected":1},
{"tx":"begin"},
{"affected":0,"sql_ref":"insertStatement_f54c70d"},
{"columns":["acquired","wait_microseconds"],"rows":[[true,0]],"sql_ref":"withStatement_330b3bd"},
{"affected":1,"sql_ref":"updateStatement_fd1d302"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"insertStatement_f54c70d"},
{"columns":["acquired","wait_microseconds"],"rows":[[false,49222]],"sql_ref":"withStatement_330b3bd"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_CompleteXnetDispatchIsIdempotent": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'complete-me', 0, 123, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",1,null,{"time":"2026-11-04T17:18:43.12422Z"},{"time":"2026-11-04T17:18:43.12422Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_266dabf"},
{"affected":1,"sql_ref":"updateLfsMetaObjects_266dabf"},
{"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid='complete-me' and repository_id=123)","rows":[["",1,"complete-me",0,123,false,true,"completed",null,null,1,{"time":"2026-11-04T17:18:43.12422Z"},{"time":"2026-11-04T17:18:43.126394Z"}]],"columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_ExistsByOidExclRepo": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectLfsMetaObjects_93f81db"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'test-oid-exists', 1024, 1001, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",13,null,null,0,{"time":"2026-11-04T17:18:43.293288Z"},{"time":"2026-11-04T17:18:43.293288Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectLfsMetaObjects_93f81db"},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (oid = 'test-oid-exists' AND repository_id != 1002))","columns":["exists"],"rows":[[true]]},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'test-oid-exists', 1024, 1002, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",14,null,null,0,{"time":"2026-11-04T17:18:43.293288Z"},{"time":"2026-11-04T17:18:43.293288Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectLfsMetaObjects_93f81db"}
]`,
		},
		"TestLfsMetaStore_GetXnetDispatchStatsGroupsExhaustedByRepository": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-exhausted-1', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",7,null,null,{"time":"2026-11-04T17:18:43.226917Z"},{"time":"2026-11-04T17:18:43.226917Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-1-exhausted-2', 0, 1, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 4, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",8,null,null,{"time":"2026-11-04T17:18:43.226917Z"},{"time":"2026-11-04T17:18:43.226917Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-2-exhausted', 0, 2, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",9,null,null,{"time":"2026-11-04T17:18:43.226917Z"},{"time":"2026-11-04T17:18:43.226917Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-2-retryable', 0, 2, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",10,null,null,{"time":"2026-11-04T17:18:43.226917Z"},{"time":"2026-11-04T17:18:43.226917Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'repo-3-paused', 0, 3, FALSE, FALSE, 'paused', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",11,null,null,{"time":"2026-11-04T17:18:43.226917Z"},{"time":"2026-11-04T17:18:43.226917Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.228507Z"}]]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectLfsMetaObjects_b8c6ea3"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectLfsMetaObjects_3d0508c"},
{"columns":["repository_id","count"],"sql_ref":"selectLfsMetaObjects_7b2086e","rows":[
  [2,1],
  [1,2]
]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectLfsMetaObjects_8c6eada"}
]`,
		},
		"TestLfsMetaStore_GetXnetDispatchStatsScopesRepository": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'target-pending', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",3,null,null,0,{"time":"2026-11-04T17:18:43.188889Z"},{"time":"2026-11-04T17:18:43.188889Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'target-completed', 0, 1, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",4,null,null,0,{"time":"2026-11-04T17:18:43.188889Z"},{"time":"2026-11-04T17:18:43.188889Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'other-active', 0, 2, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",5,null,{"time":"2026-11-04T17:18:43.188889Z"},{"time":"2026-11-04T17:18:43.188889Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'other-pending', 0, 2, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",6,null,null,0,{"time":"2026-11-04T17:18:43.188889Z"},{"time":"2026-11-04T17:18:43.188889Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.190218Z"}]]},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 1) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 1) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}'))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 1) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 1) AND (xnet_used = true)","columns":["count"],"rows":[[1]]}
]`,
		},
		"TestLfsMetaStore_UpdateOrCreatePreservesXnetDispatchState": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'preserve-on-update', 1, 123, FALSE, FALSE, 'failed', '{{timestamp}}', '{{timestamp}}', 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"created_at\", \"updated_at\"","columns":["latest_commit_id","id","created_at","updated_at"],"rows":[["",2,{"time":"2026-11-04T17:18:43.159062Z"},{"time":"2026-11-04T17:18:43.159062Z"}]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET size = 99, existing = TRUE, updated_at = '{{timestamp}}' WHERE (oid = 'preserve-on-update' and repository_id = 123) RETURNING *","rows":[[2,"preserve-on-update",99,123,true,{"time":"2026-11-04T17:18:43.159062Z"},{"time":"2026-11-04T17:18:43.160796Z"},false,"failed",{"time":"2026-09-24T08:00:00Z"},{"time":"2026-09-24T08:04:00Z"},3,""]],"columns_ref":"lfsMetaObjectsFields_d91eb9f"}
]`,
		},
		"TestLfsMetaStore_UpdateXnetUsed": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'test-oid-123', 1024, 123, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",12,null,null,0,{"time":"2026-11-04T17:18:43.261273Z"},{"time":"2026-11-04T17:18:43.261273Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"rows":[["",12,"test-oid-123",1024,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:18:43.261273Z"},{"time":"2026-11-04T17:18:43.261273Z"}]],"sql_ref":"selectLfsMetaObjects_c74382d","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_used = TRUE, updated_at = '{{timestamp}}' WHERE (repository_id = 123 AND oid = 'test-oid-123')","affected":1},
{"rows":[["",12,"test-oid-123",1024,123,false,true,"pending",null,null,0,{"time":"2026-11-04T17:18:43.261273Z"},{"time":"2026-11-04T17:18:43.263466Z"}]],"sql_ref":"selectLfsMetaObjects_c74382d","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_used = FALSE, updated_at = '{{timestamp}}' WHERE (repository_id = 123 AND oid = 'test-oid-123')","affected":1},
{"rows":[["",12,"test-oid-123",1024,123,false,false,"pending",null,null,0,{"time":"2026-11-04T17:18:43.261273Z"},{"time":"2026-11-04T17:18:43.263913Z"}]],"sql_ref":"selectLfsMetaObjects_c74382d","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_used = TRUE, updated_at = '{{timestamp}}' WHERE (repository_id = 999 AND oid = 'non-existent-oid')","affected":0}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/active_final_attempt": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active final attempt', 0, 7000, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",15,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.330834Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7000) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7000 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/pending": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'pending', 0, 7001, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",16,null,null,0,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.331892Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7001) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7001) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7001 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/backoff_still_retryable": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'backoff still retryable', 0, 7002, FALSE, FALSE, 'failed', DEFAULT, '{{timestamp}}', 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"created_at\", \"updated_at\"","rows":[["",17,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_435cd1b"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.333102Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7002) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7002) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7002 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/expired_retryable": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired retryable', 0, 7003, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",18,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.334361Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7003) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7003) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7003 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/failed_exhausted": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'failed exhausted', 0, 7004, FALSE, FALSE, 'failed', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",19,null,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.335339Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7004) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7004) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7004) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7004 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/expired_exhausted": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired exhausted', 0, 7005, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",20,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.336674Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7005) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7005) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7005) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7005 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/paused": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'paused', 0, 7006, FALSE, FALSE, 'paused', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",21,null,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.337817Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7006) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7006) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7006) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7006 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/global_paused": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'global paused', 0, 7007, FALSE, FALSE, 'global_paused', DEFAULT, DEFAULT, 3, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","rows":[["",22,null,null,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_56dad55"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.338969Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7007) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7007) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7007) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7007 AND xnet_used = false))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestLfsMetaStore_XnetDispatchStateUsesExistenceQueries/completed_legacy": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'completed legacy', 0, 7008, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",23,null,null,0,{"time":"2026-11-04T17:18:43.329943Z"},{"time":"2026-11-04T17:18:43.329943Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-04T17:18:43.340268Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7008) AND (xnet_used = false) AND (xnet_dispatch_status = 'dispatched') AND (xnet_dispatched_at >= '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7008) AND (xnet_used = false) AND (xnet_dispatch_attempts < 3) AND (xnet_dispatch_status IN ('pending', 'failed') OR (xnet_dispatch_status = 'dispatched' AND xnet_dispatched_at < '{{timestamp}}')))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7008) AND (xnet_used = false) AND (xnet_dispatch_attempts >= 3) AND (xnet_dispatch_status NOT IN ('paused', 'global_paused')) AND (xnet_dispatch_status != 'dispatched' OR xnet_dispatched_at < '{{timestamp}}'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 7008 AND xnet_used = false))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestLfsMetaStoreBulkUpdateOrCreateUpdatesRepositorySize": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"rows":[[18,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"insertUsers_0543aa8","columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 18, 'user', FALSE, DEFAULT, '99ce0d0d-6b21-56da-b525-57720f3269ef', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[17,null,{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]]},
{"tx":"begin"},
{"rows":[[17,"ns",18,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[15,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"insertRepositories_8399f24","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[17,"ns",18,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"},18,0,"","ns",null,"",0,"15ee8c27-d0cb-5cee-9bf8-f8d987ae0050","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectLfsMetaObjects_9d14b64","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"sql":"DELETE FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 15)","affected":0},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'one', 10, 15, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, DEFAULT, 'two', 20, 15, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",2,null,null,0,{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}],
  ["",3,null,null,0,{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]
]},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET lfs_objects_size = 30 WHERE (id = 15) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"rows":[[15,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,30,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"selectRepositories_218d769","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"sql_ref":"selectLfsMetaObjects_9d14b64","columns_ref":"lfsMetaObjectsFields_10816ec","rows":[
  ["one",false,"pending",null,null,0],
  ["two",false,"pending",null,null,0]
]},
{"sql":"DELETE FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 15)","affected":2},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET lfs_objects_size = 0 WHERE (id = 15) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"rows":[[15,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,0,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:20.94737Z"},{"time":"2026-11-05T13:58:20.94737Z"}]],"sql_ref":"selectRepositories_218d769","columns_ref":"repositoriesFields_acc79fa"}
]`,
			"ee": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"rows":[[39,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"insertUsers_0543aa8","columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 39, 'user', FALSE, DEFAULT, '99ce0d0d-6b21-56da-b525-57720f3269ef', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[39,null,{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]]},
{"tx":"begin"},
{"rows":[[39,"ns",39,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[18,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"insertRepositories_8399f24","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[39,"ns",39,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"},39,0,"","ns",null,"",0,"15ee8c27-d0cb-5cee-9bf8-f8d987ae0050","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_df1ffd2","columns_ref":"mirrorsFields_31a33c0"},
{"sql_ref":"selectLfsMetaObjects_d76e7b4","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":0,"sql_ref":"deleteLfsMetaObjects_40be9f2"},
{"sql_ref":"insertLfsMetaObjects_e3d533b","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",2,null,null,0,{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}],
  ["",3,null,null,0,{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]
]},
{"affected":1,"sql_ref":"updateRepositories_11369da"},
{"tx":"commit"},
{"rows":[[18,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,30,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"selectRepositories_0a9135f","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_df1ffd2","columns_ref":"mirrorsFields_31a33c0"},
{"sql_ref":"selectLfsMetaObjects_d76e7b4","columns_ref":"lfsMetaObjectsFields_10816ec","rows":[
  ["one",false,"pending",null,null,0],
  ["two",false,"pending",null,null,0]
]},
{"affected":2,"sql_ref":"deleteLfsMetaObjects_40be9f2"},
{"affected":1,"sql_ref":"updateRepositories_73a4c30"},
{"tx":"commit"},
{"rows":[[18,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,0,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:59:45.345352Z"},{"time":"2026-11-05T13:59:45.345352Z"}]],"sql_ref":"selectRepositories_0a9135f","columns_ref":"repositoriesFields_acc79fa"}
]`,
			"saas": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"rows":[[41,null,"active",null,"none",null,false,null,{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"insertUsers_0543aa8","columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 41, 'user', FALSE, DEFAULT, '99ce0d0d-6b21-56da-b525-57720f3269ef', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[41,null,{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]]},
{"tx":"begin"},
{"rows":[[41,"ns",41,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[18,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"insertRepositories_8399f24","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[41,"ns",41,"user",false,null,"99ce0d0d-6b21-56da-b525-57720f3269ef",{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"},41,0,"","ns",null,"",0,"15ee8c27-d0cb-5cee-9bf8-f8d987ae0050","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_df1ffd2","columns_ref":"mirrorsFields_31a33c0"},
{"sql_ref":"selectLfsMetaObjects_d76e7b4","columns_ref":"lfsMetaObjectsFields_10816ec"},
{"affected":0,"sql_ref":"deleteLfsMetaObjects_40be9f2"},
{"sql_ref":"insertLfsMetaObjects_e3d533b","columns_ref":"lfsMetaObjectsFields_2b25b0f","rows":[
  ["",2,null,null,0,{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}],
  ["",3,null,null,0,{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]
]},
{"affected":1,"sql_ref":"updateRepositories_11369da"},
{"tx":"commit"},
{"rows":[[18,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,30,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"selectRepositories_0a9135f","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"sql_ref":"selectMirrors_df1ffd2","columns_ref":"mirrorsFields_31a33c0"},
{"sql_ref":"selectLfsMetaObjects_d76e7b4","columns_ref":"lfsMetaObjectsFields_10816ec","rows":[
  ["one",false,"pending",null,null,0],
  ["two",false,"pending",null,null,0]
]},
{"affected":2,"sql_ref":"deleteLfsMetaObjects_40be9f2"},
{"affected":1,"sql_ref":"updateRepositories_73a4c30"},
{"tx":"commit"},
{"rows":[[18,0,"ns/repo","models_ns/repo","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,0,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T14:01:14.878178Z"},{"time":"2026-11-05T14:01:14.878178Z"}]],"sql_ref":"selectRepositories_0a9135f","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestLfsMetaStore_CheckIfAllMigratedToXnet": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectLfsMetaObjects_dcbfcf0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'oid-1', 1024, 123, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",4,null,null,0,{"time":"2026-11-05T13:58:21.003113Z"},{"time":"2026-11-05T13:58:21.003113Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'oid-2', 2048, 123, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",5,null,null,0,{"time":"2026-11-05T13:58:21.003113Z"},{"time":"2026-11-05T13:58:21.003113Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'oid-3', 3072, 456, FALSE, TRUE, 'completed', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",6,null,null,0,{"time":"2026-11-05T13:58:21.003113Z"},{"time":"2026-11-05T13:58:21.003113Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectLfsMetaObjects_dcbfcf0"},
{"sql":"SELECT EXISTS (SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (repository_id = 456 AND xnet_used = false))","columns":["exists"],"rows":[[false]]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_used = TRUE, updated_at = '{{timestamp}}' WHERE (repository_id = 123 AND oid = 'oid-1')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:21.006562+00:00"}],"affected":1},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectLfsMetaObjects_dcbfcf0"},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_used = TRUE, updated_at = '{{timestamp}}' WHERE (repository_id = 123 AND oid = 'oid-2')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:21.007064+00:00"}],"affected":1},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectLfsMetaObjects_dcbfcf0"}
]`,
		},
		"TestLfsMetaStore_ClaimQualifiesJoinedOrderAndLockTarget": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (9151, 0, 'xnet-intent/9151', 'xnet-intent/9151.git', 'repo-9151', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:20.839012Z"},{"time":"2026-11-05T13:58:20.839012Z"}]],"columns_ref":"repositoriesFields_0a1aee6"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET xnet_migration_intent = 'active' WHERE (id IN (9151)) AND \"repository\".\"deleted_at\" IS NULL","affected":1},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'qualified-claim', 0, 9151, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",1,null,null,0,{"time":"2026-11-05T13:58:20.839012Z"},{"time":"2026-11-05T13:58:20.839012Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-05T13:58:20.842875Z"}]]},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.842875+00:00"},{"kind":"timestamp","value":"2026-11-05 13:48:20.842875+00:00"}],"rows":[["",1,"qualified-claim",0,9151,false,false,"pending",null,null,0,{"time":"2026-11-05T13:58:20.839012Z"},{"time":"2026-11-05T13:58:20.839012Z"}]],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.842875+00:00"}],"affected":1,"sql_ref":"updateLfsMetaObjects_d3a05f7"},
{"rows":[["",1,"qualified-claim",0,9151,false,false,"dispatched",{"time":"2026-11-05T13:58:20.842875Z"},null,1,{"time":"2026-11-05T13:58:20.839012Z"},{"time":"2026-11-05T13:58:20.839012Z"},9151,0,"xnet-intent/9151","xnet-intent/9151.git","repo-9151","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"time":"2026-11-05T13:58:20.839012Z"},{"time":"2026-11-05T13:58:20.839012Z"},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_d82938d","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_ExistsByOidInActiveRepoExclRepoIgnoresSoftDeletedRepositories": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_d293ec1"},
{"sql_ref":"selectUsers_59f0bb0","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'ns', DEFAULT, '', DEFAULT, '1cb40342-8b5a-5ae5-afa2-90be87d7f2ec', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[19,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', 19, 'user', FALSE, DEFAULT, 'f42068e1-d421-5c0a-b1e0-6a6224532fc3', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[18,null,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]]},
{"tx":"begin"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'ns/deleting-one', 'models_ns/deleting-one', 'deleting-one', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[16,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"},19,0,"","ns",null,"",0,"1cb40342-8b5a-5ae5-afa2-90be87d7f2ec","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectNamespaces_d293ec1"},
{"tx":"begin"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'ns/deleting-two', 'models_ns/deleting-two', 'deleting-two', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[17,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"},19,0,"","ns",null,"",0,"1cb40342-8b5a-5ae5-afa2-90be87d7f2ec","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectNamespaces_d293ec1"},
{"tx":"begin"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_d23eb2c","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'ns/active', 'models_ns/active', 'active', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[18,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"rows":[[18,"ns",19,"user",false,null,"f42068e1-d421-5c0a-b1e0-6a6224532fc3",{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"},19,0,"","ns",null,"",0,"1cb40342-8b5a-5ae5-afa2-90be87d7f2ec","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"sql_ref":"selectNamespaces_9394db6","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'shared', 0, 16, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",7,null,null,0,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'shared', 0, 17, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",8,null,null,0,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'shared', 0, 18, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","rows":[["",9,null,null,0,{"time":"2026-11-05T13:58:21.040551Z"},{"time":"2026-11-05T13:58:21.040551Z"}]],"columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 16 OR id = 17) AND \"repository\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:21.051284+00:00"}],"affected":2},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectLfsMetaObjects_21e9b71"},
{"sql":"UPDATE \"repositories\" AS \"repository\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"repository\".\"deleted_at\" IS NULL AND (\"repository\".\"id\" = 18)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:21.05194+00:00"}],"affected":1},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectLfsMetaObjects_21e9b71"}
]`,
		},
		"TestLfsMetaStore_ExpireExhaustedXnetDispatchesReturnsOnlyNewlyExpiredRepositories": {
			"default": `[
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired-a', 0, 7, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:56:20.91185+00:00"}],"rows":[["",1,null,{"time":"2026-11-05T13:58:20.911018Z"},{"time":"2026-11-05T13:58:20.911018Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'expired-b', 0, 7, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:56:20.91185+00:00"}],"rows":[["",2,null,{"time":"2026-11-05T13:58:20.912138Z"},{"time":"2026-11-05T13:58:20.912138Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'active', 0, 8, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 2, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.91185+00:00"}],"rows":[["",3,null,{"time":"2026-11-05T13:58:20.912327Z"},{"time":"2026-11-05T13:58:20.912327Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'retryable', 0, 9, FALSE, FALSE, 'dispatched', '{{timestamp}}', DEFAULT, 1, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_next_attempt_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:56:20.91185+00:00"}],"rows":[["",4,null,{"time":"2026-11-05T13:58:20.912561Z"},{"time":"2026-11-05T13:58:20.912561Z"}]],"columns_ref":"lfsMetaObjectsFields_d5258e0"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-05T13:58:20.913146Z"}]]},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:20.913146+00:00"}],"columns":["id","repository_id"],"sql_ref":"selectLfsMetaObjects_6779856","rows":[
  [1,7],
  [2,7]
]},
{"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatch_status = 'failed', xnet_dispatched_at = NULL, xnet_next_attempt_at = NULL, updated_at = '{{timestamp}}' WHERE (id IN (1, 2))","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.913146+00:00"}],"affected":2},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"sql":"SELECT clock_timestamp()","columns":["clock_timestamp"],"rows":[[{"time":"2026-11-05T13:58:20.914639Z"}]]},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:20.914639+00:00"}],"columns":["id","repository_id"],"sql_ref":"selectLfsMetaObjects_6779856"},
{"tx":"commit"}
]`,
		},
		"TestLfsMetaStore_XnetPublishRefreshesClaimLease": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":3090},{"clock_offset_us":3090}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"rows":[["",1,null,null,0,{"clock_offset_us":3090},{"clock_offset_us":3090}]],"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'slow-publish', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"columns":["clock_timestamp"],"rows":[[{"clock_offset_us":8266}]],"sql":"SELECT clock_timestamp()"},
{"rows":[["",1,"slow-publish",0,1,false,false,"pending",null,null,0,{"clock_offset_us":3090},{"clock_offset_us":3090}]],"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.316117+00:00"},{"kind":"timestamp","value":"2026-11-14 05:50:00.316117+00:00"}],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.316117+00:00"}],"sql_ref":"updateLfsMetaObjects_d3a05f7"},
{"rows":[["",1,"slow-publish",0,1,false,false,"dispatched",{"time":"2026-11-14T06:00:00.316117Z"},null,1,{"clock_offset_us":3090},{"clock_offset_us":3090},1,0,"xnet-intent/1","xnet-intent/1.git","repo-1","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"active",{"clock_offset_us":3090},{"clock_offset_us":3090},null,null,null,null,null,null]],"sql_ref":"selectLfsMetaObjects_d82938d","columns_ref":"lfsMetaObjectsFields_ec77b30"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatched_at = '{{timestamp}}' WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 05:49:00.316223+00:00"}]},
{"rows":[["",1,"slow-publish",0,1,false,false,"dispatched",{"time":"2026-11-14T05:49:00.316223Z"},null,1,{"clock_offset_us":3090},{"clock_offset_us":3090}]],"sql_ref":"selectLfsMetaObjects_710bce8","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_66ebdc9"},
{"rows":[["",1,"slow-publish",0,1,false,false,"dispatched",{"time":"2026-11-14T05:49:00.316223Z"},null,1,{"clock_offset_us":3090},{"clock_offset_us":3090}]],"sql":"SELECT \"lfs_meta_object\".\"latest_commit_id\", \"lfs_meta_object\".\"id\", \"lfs_meta_object\".\"oid\", \"lfs_meta_object\".\"size\", \"lfs_meta_object\".\"repository_id\", \"lfs_meta_object\".\"existing\", \"lfs_meta_object\".\"xnet_used\", \"lfs_meta_object\".\"xnet_dispatch_status\", \"lfs_meta_object\".\"xnet_dispatched_at\", \"lfs_meta_object\".\"xnet_next_attempt_at\", \"lfs_meta_object\".\"xnet_dispatch_attempts\", \"lfs_meta_object\".\"created_at\", \"lfs_meta_object\".\"updated_at\" FROM \"lfs_meta_objects\" AS \"lfs_meta_object\" WHERE (id = 1) FOR UPDATE","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"columns":["clock_timestamp"],"rows":[[{"clock_offset_us":10480}]],"sql":"SELECT clock_timestamp()"},
{"affected":1,"sql":"UPDATE \"lfs_meta_objects\" AS \"lfs_meta_object\" SET xnet_dispatched_at = '{{timestamp}}', updated_at = '{{timestamp}}' WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.318331+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.318331+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"columns":["clock_timestamp"],"rows":[[{"clock_offset_us":11283}]],"sql":"SELECT clock_timestamp()"},
{"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.319134+00:00"},{"kind":"timestamp","value":"2026-11-14 05:50:00.319134+00:00"}],"sql_ref":"selectLfsMetaObjects_6189b18","columns_ref":"lfsMetaObjectsFields_d143ee8"},
{"tx":"commit"},
{"rows":[["",1,"slow-publish",0,1,false,false,"dispatched",{"time":"2026-11-14T06:00:00.318331Z"},null,1,{"clock_offset_us":3090},{"time":"2026-11-14T06:00:00.318331Z"}]],"sql_ref":"selectLfsMetaObjects_710bce8","columns_ref":"lfsMetaObjectsFields_d143ee8"}
]`,
		},
		"TestLfsMetaStore_StopFencePropagatesCallbackFailure": {
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":3079},{"clock_offset_us":3079}]],"sql_ref":"insertRepositories_24911a1","columns_ref":"repositoriesFields_0a1aee6"},
{"affected":1,"sql_ref":"updateRepositories_8ba4208"},
{"rows":[["",1,null,null,0,{"clock_offset_us":3079},{"clock_offset_us":3079}]],"sql":"INSERT INTO \"lfs_meta_objects\" (\"latest_commit_id\", \"id\", \"oid\", \"size\", \"repository_id\", \"existing\", \"xnet_used\", \"xnet_dispatch_status\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 'stop-fenced', 0, 1, FALSE, FALSE, 'pending', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"latest_commit_id\", \"id\", \"xnet_dispatched_at\", \"xnet_next_attempt_at\", \"xnet_dispatch_attempts\", \"created_at\", \"updated_at\"","columns_ref":"lfsMetaObjectsFields_2b25b0f"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_182638a"},
{"affected":1,"sql_ref":"selectStatement_824ed2b"},
{"affected":1,"sql_ref":"updateRepositories_cc33ec7"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 08:28:23.024346+00:00"}],"sql_ref":"updateLfsMetaObjects_ba3e56f"},
{"tx":"rollback"}
]`,
		},
	},
})
