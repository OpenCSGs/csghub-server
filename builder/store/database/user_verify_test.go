package database_test

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestUserVerifyStore verifies manual review commits both statuses without a separate mirroring call.
func TestUserVerifyStore(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.TODO()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	verifyStore := database.NewUserVerifyStoreWithDB(db)

	user := &database.User{
		GitID:    1001,
		NickName: "tester",
		Username: "verify_user",
		Email:    "verify_user@example.com",
		Password: "secret123",
		UUID:     "uuid-verify-user",
	}
	ns := &database.Namespace{
		Path: "verify_user",
	}
	err := userStore.Create(ctx, user, ns)
	require.NoError(t, err)

	userVerify := &database.UserVerify{
		UUID:        user.UUID,
		IDCardFront: "front_img_url",
		IDCardBack:  "back_img_url",
		Status:      "pending",
	}
	created, err := verifyStore.CreateUserVerify(ctx, userVerify)
	require.NoError(t, err)
	require.Equal(t, types.VerifyStatusPending, created.Status)

	updated, err := verifyStore.UpdateUserVerify(ctx, created.ID, types.VerifyStatusApproved, "已通过审核")
	require.NoError(t, err)
	require.Equal(t, types.VerifyStatusApproved, updated.Status)
	require.Equal(t, "已通过审核", updated.Reason)

	freshUser, err := userStore.FindByUUID(ctx, user.UUID)
	require.NoError(t, err)
	require.Equal(t, types.VerifyStatusApproved, freshUser.VerifyStatus)
}

// TestIdentityStoreLifecycle covers atomic status mirroring, restarts, stale updates and manual guards.
func TestIdentityStoreLifecycle(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	user := &database.User{UUID: "identity-store-user", Username: "identity-store-user", Email: "identity-store@example.com"}
	_, err := db.Core.NewInsert().Model(user).Exec(ctx)
	require.NoError(t, err)
	store := database.NewIdentityStoreWithDB(db)
	proposed := &database.UserVerify{UUID: user.UUID, Provider: "alipay"}
	first, err := store.Begin(ctx, proposed)
	require.NoError(t, err)
	next := *proposed
	again, err := store.Begin(ctx, &next)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	require.True(t, again.UpdatedAt.After(first.UpdatedAt))
	require.ErrorIs(t, store.Attach(ctx, first, "stale-cert"), database.ErrIdentityConflict)
	first = again
	require.NoError(t, store.Attach(ctx, first, "cert-one"))
	first.VerificationID = "cert-one"
	require.NoError(t, store.Finish(ctx, first, types.VerifyStatusRejected, "expired"))
	second, err := store.Begin(ctx, &database.UserVerify{UUID: user.UUID, Provider: "alipay"})
	require.NoError(t, err)
	require.NoError(t, store.Attach(ctx, second, "cert-two"))
	second.VerificationID = "cert-two"
	require.ErrorIs(t, store.Finish(ctx, first, types.VerifyStatusApproved, ""), database.ErrIdentityConflict)
	require.ErrorIs(t, store.Attach(ctx, first, "cert-one"), database.ErrIdentityConflict)
	require.NoError(t, store.Finish(ctx, second, types.VerifyStatusApproved, ""))
	fresh := new(database.User)
	require.NoError(t, db.Core.NewSelect().Model(fresh).Where("uuid = ?", user.UUID).Scan(ctx))
	require.Equal(t, types.VerifyStatusApproved, fresh.VerifyStatus)
	_, err = store.Begin(ctx, proposed)
	require.ErrorIs(t, err, database.ErrIdentityConflict)
	manual := database.NewUserVerifyStoreWithDB(db)
	_, err = manual.UpdateUserVerify(ctx, second.ID, types.VerifyStatusRejected, "manual override")
	require.ErrorIs(t, err, database.ErrIdentityConflict)
	_, err = manual.CreateUserVerify(ctx, &database.UserVerify{UUID: user.UUID, IDCardFront: "front", IDCardBack: "back", Status: types.VerifyStatusPending})
	require.ErrorIs(t, err, database.ErrIdentityConflict)
	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	require.NoError(t, userStore.UpdateVerifyStatus(ctx, user.UUID, types.VerifyStatusPending))
	require.NoError(t, db.Core.NewSelect().Model(fresh).Where("uuid = ?", user.UUID).Scan(ctx))
	require.Equal(t, types.VerifyStatusApproved, fresh.VerifyStatus)
	stored, err := store.Get(ctx, user.UUID)
	require.NoError(t, err)
	encoded, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "new-cipher")
	require.NotContains(t, string(encoded), "hmac-value")
	require.NotContains(t, string(encoded), "cert-two")
	require.NotContains(t, string(encoded), "测试用户")
	require.NotContains(t, string(encoded), "real_name")
}

// TestUserVerifyStoreExternalConflict preserves external records and user status for both guarded manual writes.
func TestUserVerifyStoreExternalConflict(t *testing.T) {
	t.Parallel()
	sqlFixturesUserVerify.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4DB := newFixtureStoreDB(t, sqlFixturesUserVerify)
		for _, status := range []types.VerifyStatus{types.VerifyStatusPending, types.VerifyStatusRejected, types.VerifyStatusApproved} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: string(status), Run: func() {
				db := phase4DB

				ctx := context.Background()
				user := &database.User{UUID: "manual-conflict", Username: "manual-conflict", Email: "manual-conflict@example.com", VerifyStatus: status}
				_, err := db.Core.NewInsert().Model(user).Exec(ctx)
				require.NoError(t, err)
				record := &database.UserVerify{UUID: user.UUID, Provider: "alipay", Status: status,
					VerificationID: "original-cert"}
				_, err = db.Core.NewInsert().Model(record).Exec(ctx)
				require.NoError(t, err)
				store := database.NewUserVerifyStoreWithDB(db)
				before, err := store.GetUserVerify(ctx, user.UUID)
				require.NoError(t, err)
				_, err = store.CreateUserVerify(ctx, &database.UserVerify{UUID: user.UUID,
					IDCardFront: "front.png", IDCardBack: "back.png", Status: types.VerifyStatusPending})
				require.ErrorIs(t, err, database.ErrIdentityConflict)
				reviewStatus := types.VerifyStatusApproved
				if status == types.VerifyStatusApproved {
					reviewStatus = types.VerifyStatusRejected
				}
				_, err = store.UpdateUserVerify(ctx, before.ID, reviewStatus, "manual override")
				require.ErrorIs(t, err, database.ErrIdentityConflict)
				after, err := store.GetUserVerify(ctx, user.UUID)
				require.NoError(t, err)
				require.Equal(t, before, after)
				var userStatus types.VerifyStatus
				require.NoError(t, db.Core.NewSelect().Table("users").Column("verify_status").Where("uuid = ?", user.UUID).Scan(ctx, &userStatus))
				require.Equal(t, status, userStatus)
				_, err = store.UpdateUserVerify(ctx, before.ID+1, types.VerifyStatusApproved, "")
				require.ErrorIs(t, err, database.ErrIdentityConflict, "missing review IDs share the zero-row conflict contract")
			}})
		}
		return fixtureCases
	})
}

// TestUserVerifyStoreUpdateErrors distinguishes zero-row conflicts from execution and row-count failures.
func TestUserVerifyStoreUpdateErrors(t *testing.T) {
	t.Parallel()
	backendErr := errors.New("database result unavailable")
	for _, tc := range []struct {
		name     string
		result   driver.Result
		execErr  error
		wantErr  error
		wantText string
	}{
		{name: "zero rows", result: sqlmock.NewResult(0, 0), wantErr: database.ErrIdentityConflict},
		{name: "execution failure", execErr: backendErr, wantErr: backendErr},
		{name: "row count failure", result: sqlmock.NewErrorResult(backendErr), wantErr: backendErr},
		{name: "unexpected row count", result: sqlmock.NewResult(0, 2), wantText: "affected 2 row(s), want 1"},
		{name: "unknown row count", result: sqlmock.NewResult(0, -1), wantText: "affected -1 row(s), want 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, sqlMock, err := sqlmock.New()
			require.NoError(t, err)
			core := bun.NewDB(sqlDB, pgdialect.New())
			t.Cleanup(func() { _ = core.Close() })
			sqlMock.ExpectQuery(`SELECT .* FROM "user_verifies"`).WillReturnRows(sqlmock.NewRows([]string{"id", "uuid", "provider", "status", "updated_at"}).AddRow(42, "user", "manual", "pending", time.Now()))
			sqlMock.ExpectBegin()
			sqlMock.ExpectQuery(`SELECT "id" FROM "users".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
			expected := sqlMock.ExpectExec(`UPDATE "user_verifies"`)
			if tc.execErr != nil {
				expected.WillReturnError(tc.execErr)
			} else {
				expected.WillReturnResult(tc.result)
			}
			sqlMock.ExpectRollback()
			store := database.NewUserVerifyStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core})
			_, err = store.UpdateUserVerify(context.Background(), 42, types.VerifyStatusApproved, "")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.EqualError(t, err, tc.wantText)
			}
			if !errors.Is(tc.wantErr, database.ErrIdentityConflict) {
				require.NotErrorIs(t, err, database.ErrIdentityConflict)
			}
			require.NoError(t, sqlMock.ExpectationsWereMet())
		})
	}
}

// TestUserVerifyStoreAtomicRollback ensures failed user-status mirroring rolls back the review.
func TestUserVerifyStoreAtomicRollback(t *testing.T) {
	t.Parallel()
	sqlDB, sqlMock, err := sqlmock.New()
	require.NoError(t, err)
	core := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = core.Close() })
	backendErr := errors.New("user status update failed")
	sqlMock.ExpectQuery(`SELECT .* FROM "user_verifies"`).WillReturnRows(sqlmock.NewRows([]string{"id", "uuid", "provider", "status", "updated_at"}).AddRow(42, "user", "manual", "pending", time.Now()))
	sqlMock.ExpectBegin()
	sqlMock.ExpectQuery(`SELECT "id" FROM "users".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	sqlMock.ExpectExec(`UPDATE "user_verifies"`).WillReturnResult(sqlmock.NewResult(0, 1))
	sqlMock.ExpectExec(`UPDATE "users"`).WillReturnError(backendErr)
	sqlMock.ExpectRollback()
	store := database.NewUserVerifyStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core})
	result, err := store.UpdateUserVerify(context.Background(), 42, types.VerifyStatusApproved, "")
	require.ErrorIs(t, err, backendErr)
	require.Nil(t, result)
	require.NoError(t, sqlMock.ExpectationsWereMet())
}

// TestVerificationCompletionRejectsRepeatedGeneration checks business outcomes and ordered SQL calls with mocks.
func TestVerificationCompletionRejectsRepeatedGeneration(t *testing.T) {
	t.Parallel()
	sqlFixturesUserVerify.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesUserVerify)
		ctx := context.Background()
		for _, provider := range []string{"manual", "alipay"} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: provider, Run: func() {
				user := &database.User{UUID: "completion-" + provider, Username: "completion-" + provider, Email: provider + "@completion.test", VerifyStatus: types.VerifyStatusPending}
				_, err := db.Core.NewInsert().Model(user).Exec(ctx)
				require.NoError(t, err)
				record := &database.UserVerify{UUID: user.UUID, Provider: provider, Status: types.VerifyStatusPending}
				_, err = db.Core.NewInsert().Model(record).Exec(ctx)
				require.NoError(t, err)
				// Reload the persisted generation timestamp before checking the guard.
				manual := database.NewUserVerifyStoreWithDB(db)
				record, err = manual.GetUserVerify(ctx, user.UUID)
				require.NoError(t, err)
				original := *record
				finish := func() error {
					if provider == "manual" {
						_, err := manual.UpdateUserVerify(ctx, record.ID, types.VerifyStatusApproved, "")
						return err
					}
					return database.NewIdentityStoreWithDB(db).Finish(ctx, record, types.VerifyStatusApproved, "")
				}
				require.NoError(t, finish())
				require.ErrorIs(t, finish(), database.ErrIdentityConflict)
				require.Equal(t, original, *record, "completion must not mutate a shared snapshot")
				fresh, err := manual.GetUserVerify(ctx, user.UUID)
				require.NoError(t, err)
				require.Equal(t, types.VerifyStatusApproved, fresh.Status)
				var status types.VerifyStatus
				require.NoError(t, db.Core.NewSelect().Table("users").Column("verify_status").Where("uuid = ?", user.UUID).Scan(ctx, &status))
				require.Equal(t, types.VerifyStatusApproved, status)
			}})
		}
		return fixtureCases
	})
}

// TestManualVerificationGeneration rejects a decision computed before replacement material was submitted.
func TestManualVerificationGeneration(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	user := &database.User{UUID: "manual-generation", Username: "manual-generation", Email: "generation@example.com"}
	_, err := db.Core.NewInsert().Model(user).Exec(ctx)
	require.NoError(t, err)
	store := database.NewUserVerifyStoreWithDB(db)
	_, err = store.CreateUserVerify(ctx, &database.UserVerify{UUID: user.UUID, Status: types.VerifyStatusPending})
	require.NoError(t, err)
	old, err := store.GetUserVerify(ctx, user.UUID)
	require.NoError(t, err)
	// Replacement uses the current submission time even if the stored timestamp is in the future.
	old.UpdatedAt = time.Now().Add(time.Minute).Truncate(time.Microsecond)
	_, err = db.Core.NewUpdate().Table("user_verifies").Set("updated_at = ?", old.UpdatedAt).Where("id = ?", old.ID).Exec(ctx)
	require.NoError(t, err)
	submittedAt := time.Now().Truncate(time.Microsecond)
	replacement, err := store.CreateUserVerify(ctx, &database.UserVerify{UUID: user.UUID, Status: types.VerifyStatusPending})
	require.NoError(t, err)
	fresh, err := store.GetUserVerify(ctx, user.UUID)
	require.NoError(t, err)
	require.False(t, fresh.UpdatedAt.Before(submittedAt))
	require.False(t, fresh.UpdatedAt.After(time.Now()))
	require.True(t, fresh.UpdatedAt.Before(old.UpdatedAt))
	require.True(t, fresh.UpdatedAt.Equal(replacement.UpdatedAt))
	require.ErrorIs(t, database.NewIdentityStoreWithDB(db).Finish(ctx, old, types.VerifyStatusApproved, ""), database.ErrIdentityConflict)
}

// TestIdentityStoreRestart replaces unfinished data while rejecting stale writes and approved identities.
func TestIdentityStoreRestart(t *testing.T) {
	t.Parallel()
	sqlFixturesUserVerify.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4DB := newFixtureStoreDB(t, sqlFixturesUserVerify)
		for _, tc := range []struct {
			name       string
			provider   string
			status     types.VerifyStatus
			userStatus types.VerifyStatus
			certifyID  string
			conflict   bool
		}{
			{name: "pending without provider ID", provider: "alipay", status: types.VerifyStatusPending},
			{name: "pending with provider ID", provider: "alipay", status: types.VerifyStatusPending, certifyID: "old-cert"},
			{name: "rejected", provider: "alipay", status: types.VerifyStatusRejected, userStatus: types.VerifyStatusRejected, certifyID: "old-cert"},
			{name: "manual pending", provider: "manual", status: types.VerifyStatusPending},
			{name: "approved user", provider: "alipay", status: types.VerifyStatusPending, userStatus: types.VerifyStatusApproved, conflict: true},
			{name: "approved record", provider: "alipay", status: types.VerifyStatusApproved, conflict: true},
		} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				db := phase4DB

				ctx := context.Background()
				user := &database.User{UUID: "identity-restart", Username: "identity-restart", Email: "identity-restart@example.com", VerifyStatus: tc.userStatus}
				_, err := db.Core.NewInsert().Model(user).Exec(ctx)
				require.NoError(t, err)
				old := &database.UserVerify{UUID: user.UUID, Provider: tc.provider, Status: tc.status,
					VerificationID: tc.certifyID,
					IDCardFront:    "front", IDCardBack: "back", Reason: "old-reason"}
				// A future timestamp also verifies monotonic generation changes after clock adjustments.
				old.UpdatedAt = time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
				_, err = db.Core.NewInsert().Model(old).Returning("*").Exec(ctx)
				require.NoError(t, err)
				store := database.NewIdentityStoreWithDB(db)
				next, err := store.Begin(ctx, &database.UserVerify{UUID: user.UUID, Provider: "alipay"})
				if tc.conflict {
					require.ErrorIs(t, err, database.ErrIdentityConflict)
					stored, err := store.Get(ctx, user.UUID)
					require.NoError(t, err)
					require.Equal(t, old.Status, stored.Status)
					require.Equal(t, old.Provider, stored.Provider)
					return
				}
				require.NoError(t, err)
				require.Equal(t, old.ID, next.ID)
				require.True(t, next.UpdatedAt.After(old.UpdatedAt))
				require.Empty(t, next.VerificationID)
				require.ErrorIs(t, store.Attach(ctx, old, "late-cert"), database.ErrIdentityConflict)
				for _, status := range []types.VerifyStatus{types.VerifyStatusApproved, types.VerifyStatusRejected} {
					require.ErrorIs(t, store.Finish(ctx, old, status, "late-result"), database.ErrIdentityConflict)
				}
				stored, err := store.Get(ctx, user.UUID)
				require.NoError(t, err)
				require.Equal(t, "alipay", stored.Provider)
				require.Equal(t, types.VerifyStatusPending, stored.Status)
				require.Empty(t, stored.VerificationID)
				require.Empty(t, stored.Reason)
				require.Empty(t, stored.IDCardFront)
				require.Empty(t, stored.IDCardBack)
				fresh := new(database.User)
				require.NoError(t, db.Core.NewSelect().Model(fresh).Where("uuid = ?", user.UUID).Scan(ctx))
				require.Equal(t, types.VerifyStatusPending, fresh.VerifyStatus)
			}})
		}
		return fixtureCases
	})
}

// TestIdentityJSONOmitsPersonalData checks both providers expose no removed fields.
func TestIdentityJSONOmitsPersonalData(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"alipay", "manual"} {
		encoded, err := json.Marshal(database.UserVerify{Provider: provider, VerificationID: "private-cert", IDNumberHash: "internal-hash-token"})
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		for _, field := range []string{"real_name", "id_number", "id_number_encrypted", "id_number_hash", "verification_id"} {
			require.NotContains(t, decoded, field)
		}
		require.NotContains(t, string(encoded), "private-cert")
		require.NotContains(t, string(encoded), "internal-hash-token")
	}
}

// TestUserVerifyWritesWithoutIdentityText exercises both writers after the legacy identity columns are removed.
func TestUserVerifyWritesWithoutIdentityText(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	store := database.NewIdentityStoreWithDB(db)
	for _, provider := range []string{"manual", "alipay"} {
		uuid := "new-identity-" + provider
		var err error
		if provider == "manual" {
			_, err = database.NewUserVerifyStoreWithDB(db).CreateUserVerify(ctx, &database.UserVerify{
				UUID: uuid, Username: uuid, IDCardFront: "front", IDCardBack: "back", Status: types.VerifyStatusPending,
			})
		} else {
			_, err = db.Core.NewInsert().Model(&database.User{UUID: uuid, Username: uuid, Email: uuid + "@example.com"}).Exec(ctx)
			require.NoError(t, err)
			_, err = store.Begin(ctx, &database.UserVerify{UUID: uuid, Provider: provider, IDNumberHash: "new-keyed-hash"})
		}
		require.NoError(t, err)
		record, err := store.Get(ctx, uuid)
		require.NoError(t, err)
		require.NotNil(t, record)
		require.Equal(t, provider, record.Provider)
		require.Equal(t, types.VerifyStatusPending, record.Status)
	}
}

// TestIdentityRewardHasSingleOwner checks business outcomes and ordered SQL calls with mocks.
func TestIdentityRewardHasSingleOwner(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)
	ctx := context.Background()
	store := database.NewIdentityStoreWithDB(db)
	var records []*database.UserVerify
	for _, uuid := range []string{"first-identity-user", "second-identity-user"} {
		_, err := db.Core.NewInsert().Model(&database.User{UUID: uuid, Username: uuid, Email: uuid + "@example.com"}).Exec(ctx)
		require.NoError(t, err)
		record, err := store.Begin(ctx, &database.UserVerify{UUID: uuid, Provider: "alipay", IDNumberHash: "same-identity-hash"})
		require.NoError(t, err)
		records = append(records, record)
	}
	for _, record := range records {
		require.NoError(t, store.Finish(ctx, record, types.VerifyStatusApproved, ""))
	}
	owners := 0
	for _, record := range records {
		fresh, err := store.Get(ctx, record.UUID)
		require.NoError(t, err)
		require.Equal(t, types.VerifyStatusApproved, fresh.Status)
		eligible, err := store.IsFirstIdentityVerification(ctx, record.UUID)
		require.NoError(t, err)
		if eligible {
			owners++
		}
		again, err := store.IsFirstIdentityVerification(ctx, record.UUID)
		require.NoError(t, err)
		require.Equal(t, eligible, again)
	}
	require.Equal(t, 1, owners)

}

// TestIdentityRewardStates permits rewards only for successful, identifiable verification.
func TestIdentityRewardStates(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	store := database.NewIdentityStoreWithDB(db)
	for _, tc := range []struct {
		uuid, hash string
		status     types.VerifyStatus
		eligible   bool
	}{
		{"failed", "reusable-hash", types.VerifyStatusRejected, false},
		{"successful", "reusable-hash", types.VerifyStatusApproved, true},
		{"missing-hash", "", types.VerifyStatusApproved, false},
	} {
		_, err := db.Core.NewInsert().Model(&database.User{UUID: tc.uuid, Username: tc.uuid, Email: tc.uuid + "@example.com"}).Exec(ctx)
		require.NoError(t, err)
		record, err := store.Begin(ctx, &database.UserVerify{UUID: tc.uuid, Provider: "alipay", IDNumberHash: tc.hash})
		require.NoError(t, err)
		eligible, err := store.IsFirstIdentityVerification(ctx, tc.uuid)
		require.NoError(t, err)
		require.False(t, eligible)
		require.NoError(t, store.Finish(ctx, record, tc.status, ""))
		eligible, err = store.IsFirstIdentityVerification(ctx, tc.uuid)
		require.NoError(t, err)
		require.Equal(t, tc.eligible, eligible)
	}
}

// TestIdentityRewardHistoricalRecords uses existing approved records and ignores unsuccessful attempts.
func TestIdentityRewardHistoricalRecords(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	_, err := db.Core.ExecContext(ctx, `INSERT INTO user_verifies (uuid, username, provider, status, id_number_hash, updated_at) VALUES
 ('old-first', 'first', 'alipay', 'approved', 'old-hash', '2026-01-01'),
 ('old-second', 'second', 'alipay', 'approved', 'old-hash', '2026-01-02'),
 ('old-failed', 'failed', 'alipay', 'rejected', 'failed-hash', '2026-01-01'),
 ('old-manual', 'manual', 'manual', 'approved', NULL, '2026-01-01')`)
	require.NoError(t, err)
	store := database.NewIdentityStoreWithDB(db)
	for _, uuid := range []string{"old-second", "old-failed", "old-manual", "old-first"} {
		expected := uuid == "old-first"
		eligible, err := store.IsFirstIdentityVerification(ctx, uuid)
		require.NoError(t, err)
		require.Equal(t, expected, eligible, uuid)
	}
}

// TestIdentityRewardCompletionOrder uses approval order, even when the older submission finishes later.
func TestIdentityRewardCompletionOrder(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserVerify)

	ctx := context.Background()
	store := database.NewIdentityStoreWithDB(db)
	var records []*database.UserVerify
	for _, uuid := range []string{"submitted-first", "approved-first"} {
		_, err := db.Core.NewInsert().Model(&database.User{UUID: uuid, Username: uuid, Email: uuid + "@example.com"}).Exec(ctx)
		require.NoError(t, err)
		record, err := store.Begin(ctx, &database.UserVerify{UUID: uuid, Provider: "alipay", IDNumberHash: "completion-order-hash"})
		require.NoError(t, err)
		records = append(records, record)
	}
	require.NoError(t, store.Finish(ctx, records[1], types.VerifyStatusApproved, ""))
	// Simulate an earlier approval from a replica with a clock ahead of this process.
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	_, err := db.Core.NewUpdate().Table("user_verifies").Set("updated_at = ?", future).Where("id = ?", records[1].ID).Exec(ctx)
	require.NoError(t, err)
	eligible, err := store.IsFirstIdentityVerification(ctx, records[1].UUID)
	require.NoError(t, err)
	require.True(t, eligible)
	require.NoError(t, store.Finish(ctx, records[0], types.VerifyStatusApproved, ""))
	for i, record := range records {
		eligible, err := store.IsFirstIdentityVerification(ctx, record.UUID)
		require.NoError(t, err)
		require.Equal(t, i == 1, eligible)
	}
}

// sqlFixturesUserVerify shares exact SQL and columns and decodes only the selected test.
var sqlFixturesUserVerify = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectUserVerifies_c5296d5": `SELECT MAX(updated_at) FROM "user_verifies" WHERE (id_number_hash = 'completion-order-hash' AND status = 'approved')`,
		"selectStatement_84b4c8d":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'approved-first' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
		"selectStatement_34c0c6f":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'failed' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
		"selectStatement_1037e8e":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'successful' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
		"selectStatement_acaffad":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'missing-hash' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
		"insertUsers_b8383d4":        `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'identity-restart', 'identity-restart@example.com', '', DEFAULT, 'identity-restart', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertUserVerifies_4b9c023": `INSERT INTO "user_verifies" ("provider", "id_number_hash", "verification_id", "id", "uuid", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at") VALUES ('alipay', DEFAULT, DEFAULT, DEFAULT, 'identity-restart', '', 'front', 'back', 'pending', 'old-reason', DEFAULT, '{{timestamp}}') RETURNING *`,
		"selectUsers_8b489f4":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (uuid = 'identity-restart') AND "user"."deleted_at" IS NULL FOR UPDATE`,
		"selectUserVerifies_6fc9147": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'identity-restart') FOR UPDATE`,
		"updateUsers_aef685f":        `UPDATE "users" SET verify_status = 'pending' WHERE (uuid = 'identity-restart')`,
		"selectUsers_b532716":        `SELECT "id" FROM "users" WHERE (uuid = 'identity-restart') FOR UPDATE`,
		"selectUserVerifies_49efa26": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'identity-restart') LIMIT 1`,
		"selectUsers_bb9fefe":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (uuid = 'identity-restart') AND "user"."deleted_at" IS NULL`,
		"selectUserVerifies_b1d8076": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'manual-conflict') LIMIT 1`,
		"insertUserVerifies_ffbb672": `INSERT INTO "user_verifies" AS "user_verify" ("provider", "id_number_hash", "verification_id", "id", "uuid", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'manual-conflict', '', 'front.png', 'back.png', 'pending', DEFAULT, DEFAULT, '{{timestamp}}') ON CONFLICT (uuid) DO UPDATE SET username = EXCLUDED.username, id_card_front = EXCLUDED.id_card_front, id_card_back = EXCLUDED.id_card_back, status = EXCLUDED.status, reason = EXCLUDED.reason, updated_at = EXCLUDED.updated_at WHERE (user_verify.provider = 'manual') RETURNING *`,
		"selectUserVerifies_4d5cb76": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (id = 1) LIMIT 1`,
		"selectUsers_8f9d5b5":        `SELECT "verify_status" FROM "users" WHERE (uuid = 'manual-conflict')`,
		"selectUserVerifies_a98fe7c": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (id = 2) LIMIT 1`,
		"selectUsers_177b820":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (uuid = 'identity-store-user') AND "user"."deleted_at" IS NULL FOR UPDATE`,
		"selectUserVerifies_404bf72": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'identity-store-user') FOR UPDATE`,
		"updateUsers_fbe52a6":        `UPDATE "users" SET verify_status = 'pending' WHERE (uuid = 'identity-store-user')`,
		"updateUserVerifies_3683970": `UPDATE "user_verifies" SET provider = 'alipay', verification_id = NULL, id_number_hash = '', username = 'identity-store-user', status = 'pending', reason = NULL, id_card_front = NULL, id_card_back = NULL, updated_at = '{{timestamp}}' WHERE (id = 2)`,
		"updateUserVerifies_577ad0e": `UPDATE "user_verifies" SET verification_id = 'cert-one' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'cert-one' OR verification_id = '')`,
		"selectUsers_fb3e89c":        `SELECT "id" FROM "users" WHERE (uuid = 'identity-store-user') FOR UPDATE`,
		"selectUsers_a7f1cc6":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (uuid = 'identity-store-user') AND "user"."deleted_at" IS NULL`,
		"insertUserVerifies_dd132cd": `INSERT INTO "user_verifies" AS "user_verify" ("provider", "id_number_hash", "verification_id", "id", "uuid", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at") VALUES (DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'manual-generation', '', DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, '{{timestamp}}') ON CONFLICT (uuid) DO UPDATE SET username = EXCLUDED.username, id_card_front = EXCLUDED.id_card_front, id_card_back = EXCLUDED.id_card_back, status = EXCLUDED.status, reason = EXCLUDED.reason, updated_at = EXCLUDED.updated_at WHERE (user_verify.provider = 'manual') RETURNING *`,
		"selectUserVerifies_a9e7dc5": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'manual-generation') LIMIT 1`,
		"selectUserVerifies_654978d": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'completion-manual') LIMIT 1`,
		"updateUserVerifies_0999d9f": `UPDATE "user_verifies" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 1 AND uuid = 'completion-manual' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')`,
		"selectUserVerifies_fb62ead": `SELECT "user_verify"."provider", "user_verify"."id_number_hash", "user_verify"."verification_id", "user_verify"."id", "user_verify"."uuid", "user_verify"."username", "user_verify"."id_card_front", "user_verify"."id_card_back", "user_verify"."status", "user_verify"."reason", "user_verify"."created_at", "user_verify"."updated_at" FROM "user_verifies" AS "user_verify" WHERE (uuid = 'completion-alipay') LIMIT 1`,
		"updateUserVerifies_2f9e6d6": `UPDATE "user_verifies" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 2 AND uuid = 'completion-alipay' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')`,
		"selectUserVerifies_5fcc984": `SELECT MAX(updated_at) FROM "user_verifies" WHERE (id_number_hash = 'same-identity-hash' AND status = 'approved')`,
		"selectStatement_8c6e2b5":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'first-identity-user' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
		"selectStatement_4421b51":    `SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'second-identity-user' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))`,
	},
	Columns: map[string][]string{
		"usersFields_c38f2e8":                   {"id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_c304ed0":                   {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"userVerifiesFields_3ba18ba":            {"provider", "id_number_hash", "verification_id", "id", "uuid", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at"},
		"userVerifiesFields_1b2a2d2":            {"id", "uuid", "real_name", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at", "provider", "verification_id", "id_number_encrypted", "id_number_hash"},
		"usersFields_a7a4d60":                   {"id", "account_status", "status_id", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"userVerifiesFields_e3ad281":            {"id_number_hash", "id", "id_card_front", "id_card_back", "reason", "created_at", "updated_at"},
		"userVerifiesFields_cf21b35":            {"id", "uuid", "username", "id_card_front", "id_card_back", "status", "reason", "created_at", "updated_at", "provider", "verification_id", "id_number_hash"},
		"usersFields_c304ed0_personalNamespace": {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestIdentityRewardCompletionOrder": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'submitted-first', 'submitted-first@example.com', '', DEFAULT, 'submitted-first', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[33,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.264601Z"},{"time":"2026-11-04T17:38:20.264601Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'submitted-first') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[33,0,"","submitted-first","submitted-first@example.com","",0,"submitted-first","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.264601Z"},{"time":"2026-11-04T17:38:20.264601Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'submitted-first') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'completion-order-hash', DEFAULT, DEFAULT, 'submitted-first', 'submitted-first', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[24,"submitted-first","","submitted-first",null,null,"pending",null,{"time":"2026-11-04T17:38:20.267459Z"},{"time":"2026-11-04T17:38:20.267459Z"},"alipay",null,null,"completion-order-hash"]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'submitted-first')","affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'approved-first', 'approved-first@example.com', '', DEFAULT, 'approved-first', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[34,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.264601Z"},{"time":"2026-11-04T17:38:20.264601Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'approved-first') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[34,0,"","approved-first","approved-first@example.com","",0,"approved-first","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.264601Z"},{"time":"2026-11-04T17:38:20.264601Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'approved-first') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'completion-order-hash', DEFAULT, DEFAULT, 'approved-first', 'approved-first', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[25,"approved-first","","approved-first",null,null,"pending",null,{"time":"2026-11-04T17:38:20.268981Z"},{"time":"2026-11-04T17:38:20.268981Z"},"alipay",null,null,"completion-order-hash"]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'approved-first')","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'approved-first') FOR UPDATE","columns":["id"],"rows":[[34]]},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('identity-approval:completion-order-hash', 0))","affected":1},
{"columns":["max"],"rows":[[null]],"sql_ref":"selectUserVerifies_c5296d5"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 25 AND uuid = 'approved-first' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'approved-first')","affected":1},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET updated_at = '{{timestamp}}' WHERE (id = 25)","affected":1},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_84b4c8d"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'submitted-first') FOR UPDATE","columns":["id"],"rows":[[33]]},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('identity-approval:completion-order-hash', 0))","affected":1},
{"columns":["max"],"rows":[[{"time":"2026-11-04T18:38:20.270878Z"}]],"sql_ref":"selectUserVerifies_c5296d5"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 24 AND uuid = 'submitted-first' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'submitted-first')","affected":1},
{"tx":"commit"},
{"sql":"SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'submitted-first' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))","columns":["exists"],"rows":[[false]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_84b4c8d"}
]`,
		},
		"TestIdentityRewardHistoricalRecords": {
			"default": `[
{"sql":"INSERT INTO user_verifies (uuid, username, provider, status, id_number_hash, updated_at) VALUES ('old-first', 'first', 'alipay', 'approved', 'old-hash', '2026-01-01'), ('old-second', 'second', 'alipay', 'approved', 'old-hash', '2026-01-02'), ('old-failed', 'failed', 'alipay', 'rejected', 'failed-hash', '2026-01-01'), ('old-manual', 'manual', 'manual', 'approved', NULL, '2026-01-01')","affected":4},
{"sql":"SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'old-second' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'old-failed' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'old-manual' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT * FROM user_verifies AS v WHERE (v.uuid = 'old-first' AND v.status = 'approved') AND (v.id_number_hash IS NOT NULL AND v.id_number_hash <> '') AND (NOT EXISTS (SELECT 1 FROM user_verifies AS earlier WHERE earlier.id_number_hash = v.id_number_hash AND earlier.status = 'approved' AND (earlier.updated_at, earlier.id) < (v.updated_at, v.id))))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestIdentityRewardStates": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'failed', 'failed@example.com', '', DEFAULT, 'failed', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[30,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'failed') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[30,0,"","failed","failed@example.com","",0,"failed","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'failed') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'reusable-hash', DEFAULT, DEFAULT, 'failed', 'failed', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[17,"failed","","failed",null,null,"pending",null,{"time":"2026-11-04T17:38:20.197287Z"},{"time":"2026-11-04T17:38:20.197287Z"},"alipay",null,null,"reusable-hash"]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'failed')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_34c0c6f"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'failed') FOR UPDATE","columns":["id"],"rows":[[30]]},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = '', updated_at = '{{timestamp}}' WHERE (id = 17 AND uuid = 'failed' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'rejected' WHERE (uuid = 'failed')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_34c0c6f"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'successful', 'successful@example.com', '', DEFAULT, 'successful', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[31,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'successful') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[31,0,"","successful","successful@example.com","",0,"successful","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'successful') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'reusable-hash', DEFAULT, DEFAULT, 'successful', 'successful', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[18,"successful","","successful",null,null,"pending",null,{"time":"2026-11-04T17:38:20.200318Z"},{"time":"2026-11-04T17:38:20.200318Z"},"alipay",null,null,"reusable-hash"]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'successful')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1037e8e"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'successful') FOR UPDATE","columns":["id"],"rows":[[31]]},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('identity-approval:reusable-hash', 0))","affected":1},
{"sql":"SELECT MAX(updated_at) FROM \"user_verifies\" WHERE (id_number_hash = 'reusable-hash' AND status = 'approved')","columns":["max"],"rows":[[null]]},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 18 AND uuid = 'successful' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'successful')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_1037e8e"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'missing-hash', 'missing-hash@example.com', '', DEFAULT, 'missing-hash', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[32,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'missing-hash') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[32,0,"","missing-hash","missing-hash@example.com","",0,"missing-hash","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.194499Z"},{"time":"2026-11-04T17:38:20.194499Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'missing-hash') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, DEFAULT, DEFAULT, 'missing-hash', 'missing-hash', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[19,"missing-hash","","missing-hash",null,null,"pending",null,{"time":"2026-11-04T17:38:20.203356Z"},{"time":"2026-11-04T17:38:20.203356Z"},"alipay",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'missing-hash')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_acaffad"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'missing-hash') FOR UPDATE","columns":["id"],"rows":[[32]]},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 19 AND uuid = 'missing-hash' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'missing-hash')","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_acaffad"}
]`,
		},
		"TestIdentityStoreRestart/pending_without_provider_ID": {
			"default": `[
{"rows":[[23,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:38:19.926558Z"}]],"sql_ref":"insertUsers_b8383d4","columns_ref":"usersFields_c38f2e8"},
{"rows":[[9,"identity-restart","","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:39:19.928452Z"},"alipay",null,null,null]],"sql_ref":"insertUserVerifies_4b9c023","columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[23,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:38:19.926558Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay",null,null,9,"identity-restart","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:39:19.928452Z"}]],"sql_ref":"selectUserVerifies_6fc9147","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"UPDATE \"user_verifies\" SET provider = 'alipay', verification_id = NULL, id_number_hash = '', username = 'identity-restart', status = 'pending', reason = NULL, id_card_front = NULL, id_card_back = NULL, updated_at = '{{timestamp}}' WHERE (id = 9)","affected":1},
{"affected":1,"sql_ref":"updateUsers_aef685f"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'late-cert' WHERE (id = 9 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'late-cert' OR verification_id = '')","affected":0},
{"tx":"begin"},
{"columns":["id"],"rows":[[23]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 9 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":0},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[23]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 9 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":0},
{"tx":"rollback"},
{"rows":[["alipay","",null,9,"identity-restart","identity-restart",null,null,"pending",null,{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:39:19.928453Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[23,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"pending",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:19.926558Z"},{"time":"2026-11-04T17:38:19.926558Z"}]],"sql_ref":"selectUsers_bb9fefe","columns_ref":"usersFields_c304ed0"}
]`,
		},
		"TestIdentityStoreRestart/pending_with_provider_ID": {
			"default": `[
{"rows":[[24,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:38:19.96474Z"}]],"sql_ref":"insertUsers_b8383d4","columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, 'old-cert', DEFAULT, 'identity-restart', '', 'front', 'back', 'pending', 'old-reason', DEFAULT, '{{timestamp}}') RETURNING *","rows":[[10,"identity-restart","","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:39:19.967664Z"},"alipay","old-cert",null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[24,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:38:19.96474Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay",null,"old-cert",10,"identity-restart","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:39:19.967664Z"}]],"sql_ref":"selectUserVerifies_6fc9147","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"UPDATE \"user_verifies\" SET provider = 'alipay', verification_id = NULL, id_number_hash = '', username = 'identity-restart', status = 'pending', reason = NULL, id_card_front = NULL, id_card_back = NULL, updated_at = '{{timestamp}}' WHERE (id = 10)","affected":1},
{"affected":1,"sql_ref":"updateUsers_aef685f"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'late-cert' WHERE (id = 10 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'late-cert' OR verification_id = '')","affected":0},
{"tx":"begin"},
{"columns":["id"],"rows":[[24]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 10 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'old-cert')","affected":0},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[24]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 10 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'old-cert')","affected":0},
{"tx":"rollback"},
{"rows":[["alipay","",null,10,"identity-restart","identity-restart",null,null,"pending",null,{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:39:19.967665Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[24,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"pending",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:19.96474Z"},{"time":"2026-11-04T17:38:19.96474Z"}]],"sql_ref":"selectUsers_bb9fefe","columns_ref":"usersFields_c304ed0"}
]`,
		},
		"TestIdentityStoreRestart/rejected": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'identity-restart', 'identity-restart@example.com', '', DEFAULT, 'identity-restart', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'rejected', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[25,"active",null,null,false,null,{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:38:20.004471Z"}]],"columns_ref":"usersFields_a7a4d60"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, 'old-cert', DEFAULT, 'identity-restart', '', 'front', 'back', 'rejected', 'old-reason', DEFAULT, '{{timestamp}}') RETURNING *","rows":[[11,"identity-restart","","","front","back","rejected","old-reason",{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:39:20.006387Z"},"alipay","old-cert",null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[25,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"rejected",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:38:20.004471Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay",null,"old-cert",11,"identity-restart","","front","back","rejected","old-reason",{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:39:20.006387Z"}]],"sql_ref":"selectUserVerifies_6fc9147","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"UPDATE \"user_verifies\" SET provider = 'alipay', verification_id = NULL, id_number_hash = '', username = 'identity-restart', status = 'pending', reason = NULL, id_card_front = NULL, id_card_back = NULL, updated_at = '{{timestamp}}' WHERE (id = 11)","affected":1},
{"affected":1,"sql_ref":"updateUsers_aef685f"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'late-cert' WHERE (id = 11 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'late-cert' OR verification_id = '')","affected":0},
{"tx":"begin"},
{"columns":["id"],"rows":[[25]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 11 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'old-cert')","affected":0},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[25]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 11 AND uuid = 'identity-restart' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'old-cert')","affected":0},
{"tx":"rollback"},
{"rows":[["alipay","",null,11,"identity-restart","identity-restart",null,null,"pending",null,{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:39:20.006388Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[25,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"pending",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.004471Z"},{"time":"2026-11-04T17:38:20.004471Z"}]],"sql_ref":"selectUsers_bb9fefe","columns_ref":"usersFields_c304ed0"}
]`,
		},
		"TestIdentityStoreRestart/manual_pending": {
			"default": `[
{"rows":[[26,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:38:20.044282Z"}]],"sql_ref":"insertUsers_b8383d4","columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('manual', DEFAULT, DEFAULT, DEFAULT, 'identity-restart', '', 'front', 'back', 'pending', 'old-reason', DEFAULT, '{{timestamp}}') RETURNING *","rows":[[12,"identity-restart","","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:39:20.046271Z"},"manual",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[26,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:38:20.044282Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"rows":[["manual",null,null,12,"identity-restart","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:39:20.046271Z"}]],"sql_ref":"selectUserVerifies_6fc9147","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"UPDATE \"user_verifies\" SET provider = 'alipay', verification_id = NULL, id_number_hash = '', username = 'identity-restart', status = 'pending', reason = NULL, id_card_front = NULL, id_card_back = NULL, updated_at = '{{timestamp}}' WHERE (id = 12)","affected":1},
{"affected":1,"sql_ref":"updateUsers_aef685f"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'late-cert' WHERE (id = 12 AND uuid = 'identity-restart' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'late-cert' OR verification_id = '')","affected":0},
{"tx":"begin"},
{"columns":["id"],"rows":[[26]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 12 AND uuid = 'identity-restart' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":0},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[26]],"sql_ref":"selectUsers_b532716"},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = 'late-result', updated_at = '{{timestamp}}' WHERE (id = 12 AND uuid = 'identity-restart' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","affected":0},
{"tx":"rollback"},
{"rows":[["alipay","",null,12,"identity-restart","identity-restart",null,null,"pending",null,{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:39:20.046272Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[26,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"pending",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.044282Z"},{"time":"2026-11-04T17:38:20.044282Z"}]],"sql_ref":"selectUsers_bb9fefe","columns_ref":"usersFields_c304ed0"}
]`,
		},
		"TestIdentityStoreRestart/approved_user": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'identity-restart', 'identity-restart@example.com', '', DEFAULT, 'identity-restart', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'approved', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[27,"active",null,null,false,null,{"time":"2026-11-04T17:38:20.088934Z"},{"time":"2026-11-04T17:38:20.088934Z"}]],"columns_ref":"usersFields_a7a4d60"},
{"rows":[[13,"identity-restart","","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:20.088934Z"},{"time":"2026-11-04T17:39:20.090837Z"},"alipay",null,null,null]],"sql_ref":"insertUserVerifies_4b9c023","columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[27,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"approved",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.088934Z"},{"time":"2026-11-04T17:38:20.088934Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"tx":"rollback"},
{"rows":[["alipay",null,null,13,"identity-restart","","front","back","pending","old-reason",{"time":"2026-11-04T17:38:20.088934Z"},{"time":"2026-11-04T17:39:20.090837Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestIdentityStoreRestart/approved_record": {
			"default": `[
{"rows":[[28,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.12689Z"},{"time":"2026-11-04T17:38:20.12689Z"}]],"sql_ref":"insertUsers_b8383d4","columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, DEFAULT, DEFAULT, 'identity-restart', '', 'front', 'back', 'approved', 'old-reason', DEFAULT, '{{timestamp}}') RETURNING *","rows":[[14,"identity-restart","","","front","back","approved","old-reason",{"time":"2026-11-04T17:38:20.12689Z"},{"time":"2026-11-04T17:39:20.128808Z"},"alipay",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"rows":[[28,0,"","identity-restart","identity-restart@example.com","",0,"identity-restart","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.12689Z"},{"time":"2026-11-04T17:38:20.12689Z"}]],"sql_ref":"selectUsers_8b489f4","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay",null,null,14,"identity-restart","","front","back","approved","old-reason",{"time":"2026-11-04T17:38:20.12689Z"},{"time":"2026-11-04T17:39:20.128808Z"}]],"sql_ref":"selectUserVerifies_6fc9147","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"rollback"},
{"rows":[["alipay",null,null,14,"identity-restart","","front","back","approved","old-reason",{"time":"2026-11-04T17:38:20.12689Z"},{"time":"2026-11-04T17:39:20.128808Z"}]],"sql_ref":"selectUserVerifies_49efa26","columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestUserVerifyStoreExternalConflict/pending": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'manual-conflict', 'manual-conflict@example.com', '', DEFAULT, 'manual-conflict', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'pending', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[19,"active",null,null,false,null,{"time":"2026-11-04T17:38:19.774351Z"},{"time":"2026-11-04T17:38:19.774351Z"}]],"columns_ref":"usersFields_a7a4d60"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, 'original-cert', DEFAULT, 'manual-conflict', '', DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id_number_hash\", \"id\", \"id_card_front\", \"id_card_back\", \"reason\", \"created_at\", \"updated_at\"","rows":[[null,1,null,null,null,{"time":"2026-11-04T17:38:19.774351Z"},{"time":"2026-11-04T17:38:19.774351Z"}]],"columns_ref":"userVerifiesFields_e3ad281"},
{"rows":[["alipay",null,"original-cert",1,"manual-conflict","",null,null,"pending",null,{"time":"2026-11-04T17:38:19.774351Z"},{"time":"2026-11-04T17:38:19.774351Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql_ref":"insertUserVerifies_ffbb672","columns_ref":"userVerifiesFields_1b2a2d2"},
{"rows":[["alipay",null,"original-cert",1,"manual-conflict","",null,null,"pending",null,{"time":"2026-11-04T17:38:19.774351Z"},{"time":"2026-11-04T17:38:19.774351Z"}]],"sql_ref":"selectUserVerifies_4d5cb76","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[["alipay",null,"original-cert",1,"manual-conflict","",null,null,"pending",null,{"time":"2026-11-04T17:38:19.774351Z"},{"time":"2026-11-04T17:38:19.774351Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["verify_status"],"rows":[["pending"]],"sql_ref":"selectUsers_8f9d5b5"},
{"sql_ref":"selectUserVerifies_a98fe7c","columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestUserVerifyStoreExternalConflict/rejected": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'manual-conflict', 'manual-conflict@example.com', '', DEFAULT, 'manual-conflict', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'rejected', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[20,"active",null,null,false,null,{"time":"2026-11-04T17:38:19.811712Z"},{"time":"2026-11-04T17:38:19.811712Z"}]],"columns_ref":"usersFields_a7a4d60"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, 'original-cert', DEFAULT, 'manual-conflict', '', DEFAULT, DEFAULT, 'rejected', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id_number_hash\", \"id\", \"id_card_front\", \"id_card_back\", \"reason\", \"created_at\", \"updated_at\"","rows":[[null,3,null,null,null,{"time":"2026-11-04T17:38:19.811712Z"},{"time":"2026-11-04T17:38:19.811712Z"}]],"columns_ref":"userVerifiesFields_e3ad281"},
{"rows":[["alipay",null,"original-cert",3,"manual-conflict","",null,null,"rejected",null,{"time":"2026-11-04T17:38:19.811712Z"},{"time":"2026-11-04T17:38:19.811712Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql_ref":"insertUserVerifies_ffbb672","columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (id = 3) LIMIT 1","rows":[["alipay",null,"original-cert",3,"manual-conflict","",null,null,"rejected",null,{"time":"2026-11-04T17:38:19.811712Z"},{"time":"2026-11-04T17:38:19.811712Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[["alipay",null,"original-cert",3,"manual-conflict","",null,null,"rejected",null,{"time":"2026-11-04T17:38:19.811712Z"},{"time":"2026-11-04T17:38:19.811712Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["verify_status"],"rows":[["rejected"]],"sql_ref":"selectUsers_8f9d5b5"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (id = 4) LIMIT 1","columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestUserVerifyStoreExternalConflict/approved": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'manual-conflict', 'manual-conflict@example.com', '', DEFAULT, 'manual-conflict', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'approved', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[21,"active",null,null,false,null,{"time":"2026-11-04T17:38:19.84858Z"},{"time":"2026-11-04T17:38:19.84858Z"}]],"columns_ref":"usersFields_a7a4d60"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, 'original-cert', DEFAULT, 'manual-conflict', '', DEFAULT, DEFAULT, 'approved', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id_number_hash\", \"id\", \"id_card_front\", \"id_card_back\", \"reason\", \"created_at\", \"updated_at\"","rows":[[null,5,null,null,null,{"time":"2026-11-04T17:38:19.84858Z"},{"time":"2026-11-04T17:38:19.84858Z"}]],"columns_ref":"userVerifiesFields_e3ad281"},
{"rows":[["alipay",null,"original-cert",5,"manual-conflict","",null,null,"approved",null,{"time":"2026-11-04T17:38:19.84858Z"},{"time":"2026-11-04T17:38:19.84858Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql_ref":"insertUserVerifies_ffbb672","columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (id = 5) LIMIT 1","rows":[["alipay",null,"original-cert",5,"manual-conflict","",null,null,"approved",null,{"time":"2026-11-04T17:38:19.84858Z"},{"time":"2026-11-04T17:38:19.84858Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[["alipay",null,"original-cert",5,"manual-conflict","",null,null,"approved",null,{"time":"2026-11-04T17:38:19.84858Z"},{"time":"2026-11-04T17:38:19.84858Z"}]],"sql_ref":"selectUserVerifies_b1d8076","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["verify_status"],"rows":[["approved"]],"sql_ref":"selectUsers_8f9d5b5"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (id = 6) LIMIT 1","columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestUserVerifyWritesWithoutIdentityText": {
			"default": `[
{"sql":"INSERT INTO \"user_verifies\" AS \"user_verify\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'new-identity-manual', 'new-identity-manual', 'front', 'back', 'pending', DEFAULT, DEFAULT, '{{timestamp}}') ON CONFLICT (uuid) DO UPDATE SET username = EXCLUDED.username, id_card_front = EXCLUDED.id_card_front, id_card_back = EXCLUDED.id_card_back, status = EXCLUDED.status, reason = EXCLUDED.reason, updated_at = EXCLUDED.updated_at WHERE (user_verify.provider = 'manual') RETURNING *","rows":[[15,"new-identity-manual","","new-identity-manual","front","back","pending",null,{"time":"2026-11-04T17:38:20.158867Z"},{"time":"2026-11-04T17:38:20.159603Z"},"manual",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'new-identity-manual') LIMIT 1","rows":[["manual",null,null,15,"new-identity-manual","new-identity-manual","front","back","pending",null,{"time":"2026-11-04T17:38:20.158867Z"},{"time":"2026-11-04T17:38:20.159603Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'new-identity-alipay', 'new-identity-alipay@example.com', '', DEFAULT, 'new-identity-alipay', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[29,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:20.158867Z"},{"time":"2026-11-04T17:38:20.158867Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'new-identity-alipay') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[29,0,"","new-identity-alipay","new-identity-alipay@example.com","",0,"new-identity-alipay","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:38:20.158867Z"},{"time":"2026-11-04T17:38:20.158867Z"}]],"columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'new-identity-alipay') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'new-keyed-hash', DEFAULT, DEFAULT, 'new-identity-alipay', 'new-identity-alipay', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","rows":[[16,"new-identity-alipay","","new-identity-alipay",null,null,"pending",null,{"time":"2026-11-04T17:38:20.16235Z"},{"time":"2026-11-04T17:38:20.16235Z"},"alipay",null,null,"new-keyed-hash"]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'new-identity-alipay')","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'new-identity-alipay') LIMIT 1","rows":[["alipay","new-keyed-hash",null,16,"new-identity-alipay","new-identity-alipay",null,null,"pending",null,{"time":"2026-11-04T17:38:20.16235Z"},{"time":"2026-11-04T17:38:20.16235Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestIdentityStoreLifecycle": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'identity-store-user', 'identity-store@example.com', '', DEFAULT, 'identity-store-user', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[253,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_177b820","columns_ref":"usersFields_c304ed0"},
{"sql_ref":"selectUserVerifies_404bf72","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, DEFAULT, DEFAULT, 'identity-store-user', 'identity-store-user', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.952053+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:28.952053+00:00"}],"rows":[[2,"identity-store-user","","identity-store-user",null,null,"pending",null,{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.952053Z"},"alipay",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"affected":1,"sql_ref":"updateUsers_fbe52a6"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"pending",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_177b820","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay",null,null,2,"identity-store-user","identity-store-user",null,null,"pending",null,{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.952053Z"}]],"sql_ref":"selectUserVerifies_404bf72","columns_ref":"userVerifiesFields_3ba18ba"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.95358+00:00"}],"affected":1,"sql_ref":"updateUserVerifies_3683970"},
{"affected":1,"sql_ref":"updateUsers_fbe52a6"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'stale-cert' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'stale-cert' OR verification_id = '')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.952053+00:00"}],"affected":0},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.95358+00:00"}],"affected":1,"sql_ref":"updateUserVerifies_577ad0e"},
{"tx":"begin"},
{"columns":["id"],"rows":[[253]],"sql_ref":"selectUsers_fb3e89c"},
{"sql":"UPDATE \"user_verifies\" SET status = 'rejected', reason = 'expired', updated_at = '{{timestamp}}' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'cert-one')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.955052+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:28.95358+00:00"}],"affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'rejected' WHERE (uuid = 'identity-store-user')","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"rejected",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_177b820","columns_ref":"usersFields_c304ed0"},
{"rows":[["alipay","","cert-one",2,"identity-store-user","identity-store-user",null,null,"rejected","expired",{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.955052Z"}]],"sql_ref":"selectUserVerifies_404bf72","columns_ref":"userVerifiesFields_3ba18ba"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.956096+00:00"}],"affected":1,"sql_ref":"updateUserVerifies_3683970"},
{"affected":1,"sql_ref":"updateUsers_fbe52a6"},
{"tx":"commit"},
{"sql":"UPDATE \"user_verifies\" SET verification_id = 'cert-two' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (verification_id IS NULL OR verification_id = 'cert-two' OR verification_id = '')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.956096+00:00"}],"affected":1},
{"tx":"begin"},
{"columns":["id"],"rows":[[253]],"sql_ref":"selectUsers_fb3e89c"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'cert-one')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.956998+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:28.95358+00:00"}],"affected":0},
{"tx":"rollback"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.95358+00:00"}],"affected":0,"sql_ref":"updateUserVerifies_577ad0e"},
{"tx":"begin"},
{"columns":["id"],"rows":[[253]],"sql_ref":"selectUsers_fb3e89c"},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 2 AND uuid = 'identity-store-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = 'cert-two')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.957741+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:28.956096+00:00"}],"affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'identity-store-user')","affected":1},
{"tx":"commit"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"approved",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_a7f1cc6","columns_ref":"usersFields_c304ed0"},
{"tx":"begin"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"approved",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_177b820","columns_ref":"usersFields_c304ed0"},
{"tx":"rollback"},
{"rows":[["alipay","","cert-two",2,"identity-store-user","identity-store-user",null,null,"approved","",{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.957741Z"}]],"sql_ref":"selectUserVerifies_a98fe7c","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"INSERT INTO \"user_verifies\" AS \"user_verify\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'identity-store-user', '', 'front', 'back', 'pending', DEFAULT, DEFAULT, '{{timestamp}}') ON CONFLICT (uuid) DO UPDATE SET username = EXCLUDED.username, id_card_front = EXCLUDED.id_card_front, id_card_back = EXCLUDED.id_card_back, status = EXCLUDED.status, reason = EXCLUDED.reason, updated_at = EXCLUDED.updated_at WHERE (user_verify.provider = 'manual') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.959027+00:00"}],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"tx":"begin"},
{"columns":["id"],"rows":[[253]],"sql_ref":"selectUsers_fb3e89c"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'identity-store-user')","rows":[["alipay","","cert-two",2,"identity-store-user","identity-store-user",null,null,"approved","",{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.957741Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"commit"},
{"rows":[[253,0,"","identity-store-user","identity-store@example.com","",0,"identity-store-user","active",null,"","","","","",false,false,"","",false,"","","",false,"approved",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.949058Z"},{"time":"2026-11-05T13:58:28.949058Z"}]],"sql_ref":"selectUsers_a7f1cc6","columns_ref":"usersFields_c304ed0"},
{"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'identity-store-user') LIMIT 1","rows":[["alipay","","cert-two",2,"identity-store-user","identity-store-user",null,null,"approved","",{"time":"2026-11-05T13:58:28.952053Z"},{"time":"2026-11-05T13:58:28.957741Z"}]],"columns_ref":"userVerifiesFields_3ba18ba"}
]`,
		},
		"TestManualVerificationGeneration": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'manual-generation', 'generation@example.com', '', DEFAULT, 'manual-generation', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[254,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:28.994255Z"},{"time":"2026-11-05T13:58:28.994255Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.996276+00:00"}],"rows":[[4,"manual-generation","","",null,null,"pending",null,{"time":"2026-11-05T13:58:28.994255Z"},{"time":"2026-11-05T13:58:28.996276Z"},"manual",null,null,null]],"sql_ref":"insertUserVerifies_dd132cd","columns_ref":"userVerifiesFields_1b2a2d2"},
{"rows":[["manual",null,null,4,"manual-generation","",null,null,"pending",null,{"time":"2026-11-05T13:58:28.994255Z"},{"time":"2026-11-05T13:58:28.996276Z"}]],"sql_ref":"selectUserVerifies_a9e7dc5","columns_ref":"userVerifiesFields_3ba18ba"},
{"sql":"UPDATE \"user_verifies\" SET updated_at = '{{timestamp}}' WHERE (id = 4)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:59:28.997234+00:00"}],"affected":1},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.997538+00:00"}],"rows":[[4,"manual-generation","","",null,null,"pending",null,{"time":"2026-11-05T13:58:28.994255Z"},{"time":"2026-11-05T13:58:28.997538Z"},"manual",null,null,null]],"sql_ref":"insertUserVerifies_dd132cd","columns_ref":"userVerifiesFields_1b2a2d2"},
{"rows":[["manual",null,null,4,"manual-generation","",null,null,"pending",null,{"time":"2026-11-05T13:58:28.994255Z"},{"time":"2026-11-05T13:58:28.997538Z"}]],"sql_ref":"selectUserVerifies_a9e7dc5","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'manual-generation') FOR UPDATE","columns":["id"],"rows":[[254]]},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 4 AND uuid = 'manual-generation' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.998532+00:00"},{"kind":"timestamp","value":"2026-11-05 13:59:28.997234+00:00"}],"affected":0},
{"tx":"rollback"}
]`,
		},
		"TestUserVerifyStore": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1001, 'tester', 'verify_user', 'verify_user@example.com', 'secret123', DEFAULT, 'uuid-verify-user', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[252,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.906066Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'verify_user', 252, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[330,null,null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.906066Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 330 WHERE (id = 252 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"user_verifies\" AS \"user_verify\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'uuid-verify-user', '', 'front_img_url', 'back_img_url', 'pending', DEFAULT, DEFAULT, '{{timestamp}}') ON CONFLICT (uuid) DO UPDATE SET username = EXCLUDED.username, id_card_front = EXCLUDED.id_card_front, id_card_back = EXCLUDED.id_card_back, status = EXCLUDED.status, reason = EXCLUDED.reason, updated_at = EXCLUDED.updated_at WHERE (user_verify.provider = 'manual') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.908861+00:00"}],"rows":[[1,"uuid-verify-user","","","front_img_url","back_img_url","pending",null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.908861Z"},"manual",null,null,null]],"columns_ref":"userVerifiesFields_1b2a2d2"},
{"rows":[["manual",null,null,1,"uuid-verify-user","","front_img_url","back_img_url","pending",null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.908861Z"}]],"sql_ref":"selectUserVerifies_4d5cb76","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"begin"},
{"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'uuid-verify-user') FOR UPDATE","columns":["id"],"rows":[[252]]},
{"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '已通过审核', updated_at = '{{timestamp}}' WHERE (id = 1 AND uuid = 'uuid-verify-user' AND provider = 'manual') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:28.910941+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:28.908861+00:00"}],"affected":1},
{"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'uuid-verify-user')","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (\"user\".uuid = 'uuid-verify-user') AND \"user\".\"deleted_at\" IS NULL","rows":[[252,1001,"tester","verify_user","verify_user@example.com","secret123",330,"uuid-verify-user","active",null,"","","","","",false,false,"","",false,"","","",false,"approved",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.906066Z"},330,"verify_user",252,"user",false,null,null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.906066Z"}]],"columns_ref":"usersFields_c304ed0_personalNamespace"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (252)) AND \"namespace\".\"deleted_at\" IS NULL","columns":["id","path","user_id","namespace_type","mirrored","deleted_at","uuid","created_at","updated_at"],"rows":[[330,"verify_user",252,"user",false,null,null,{"time":"2026-11-05T13:58:28.906066Z"},{"time":"2026-11-05T13:58:28.906066Z"}]]},
{"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (252)) AND \"ur\".\"deleted_at\" IS NULL","columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"]}
]`,
		},
		"TestVerificationCompletionRejectsRepeatedGeneration/manual": {
			"default": `[
{"rows":[[380,"active",null,null,false,null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'completion-manual', 'manual@completion.test', '', DEFAULT, 'completion-manual', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'pending', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_a7a4d60"},
{"columns":["id_number_hash","verification_id","id","id_card_front","id_card_back","reason","created_at","updated_at"],"rows":[[null,null,1,null,null,null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('manual', DEFAULT, DEFAULT, DEFAULT, 'completion-manual', '', DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id_number_hash\", \"verification_id\", \"id\", \"id_card_front\", \"id_card_back\", \"reason\", \"created_at\", \"updated_at\""},
{"rows":[["manual",null,null,1,"completion-manual","",null,null,"pending",null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql_ref":"selectUserVerifies_654978d","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[["manual",null,null,1,"completion-manual","",null,null,"pending",null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql_ref":"selectUserVerifies_4d5cb76","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"begin"},
{"columns":["id"],"rows":[[380]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'completion-manual') FOR UPDATE"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.028744+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.023144+00:00"}],"sql_ref":"updateUserVerifies_0999d9f"},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'completion-manual')"},
{"tx":"commit"},
{"rows":[["manual",null,null,1,"completion-manual","",null,null,"approved","",{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.028744Z"}]],"sql_ref":"selectUserVerifies_4d5cb76","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"begin"},
{"columns":["id"],"rows":[[380]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'completion-manual') FOR UPDATE"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.029667+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.028744+00:00"}],"sql_ref":"updateUserVerifies_0999d9f"},
{"tx":"rollback"},
{"rows":[["manual",null,null,1,"completion-manual","",null,null,"approved","",{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.028744Z"}]],"sql_ref":"selectUserVerifies_654978d","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["verify_status"],"rows":[["approved"]],"sql":"SELECT \"verify_status\" FROM \"users\" WHERE (uuid = 'completion-manual')"}
]`,
		},
		"TestVerificationCompletionRejectsRepeatedGeneration/alipay": {
			"default": `[
{"rows":[[381,"active",null,null,false,null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'completion-alipay', 'alipay@completion.test', '', DEFAULT, 'completion-alipay', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, 'pending', 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_a7a4d60"},
{"columns":["id_number_hash","verification_id","id","id_card_front","id_card_back","reason","created_at","updated_at"],"rows":[[null,null,2,null,null,null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', DEFAULT, DEFAULT, DEFAULT, 'completion-alipay', '', DEFAULT, DEFAULT, 'pending', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id_number_hash\", \"verification_id\", \"id\", \"id_card_front\", \"id_card_back\", \"reason\", \"created_at\", \"updated_at\""},
{"rows":[["alipay",null,null,2,"completion-alipay","",null,null,"pending",null,{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.023144Z"}]],"sql_ref":"selectUserVerifies_fb62ead","columns_ref":"userVerifiesFields_3ba18ba"},
{"tx":"begin"},
{"columns":["id"],"rows":[[381]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'completion-alipay') FOR UPDATE"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.031004+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.023144+00:00"}],"sql_ref":"updateUserVerifies_2f9e6d6"},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'completion-alipay')"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id"],"rows":[[381]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'completion-alipay') FOR UPDATE"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.03167+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.023144+00:00"}],"sql_ref":"updateUserVerifies_2f9e6d6"},
{"tx":"rollback"},
{"rows":[["alipay",null,null,2,"completion-alipay","",null,null,"approved","",{"time":"2026-11-14T06:00:05.023144Z"},{"time":"2026-11-14T06:00:05.031004Z"}]],"sql_ref":"selectUserVerifies_fb62ead","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["verify_status"],"rows":[["approved"]],"sql":"SELECT \"verify_status\" FROM \"users\" WHERE (uuid = 'completion-alipay')"}
]`,
		},
		"TestIdentityRewardHasSingleOwner": {
			"default": `[
{"rows":[[382,"active",null,"none",null,false,null,{"clock_offset_us":2733},{"clock_offset_us":2733}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'first-identity-user', 'first-identity-user@example.com', '', DEFAULT, 'first-identity-user', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"rows":[[382,0,"","first-identity-user","first-identity-user@example.com","",0,"first-identity-user","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":2733},{"clock_offset_us":2733}]],"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'first-identity-user') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"usersFields_c304ed0"},
{"rows":[],"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'first-identity-user') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[3,"first-identity-user","first-identity-user",null,null,"pending",null,{"time":"2026-11-14T06:00:05.040129Z"},{"time":"2026-11-14T06:00:05.040129Z"},"alipay",null,"same-identity-hash"]],"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'same-identity-hash', DEFAULT, DEFAULT, 'first-identity-user', 'first-identity-user', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.040129+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.040129+00:00"}],"columns_ref":"userVerifiesFields_cf21b35"},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'first-identity-user')"},
{"tx":"commit"},
{"rows":[[383,"active",null,"none",null,false,null,{"clock_offset_us":2733},{"clock_offset_us":2733}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'second-identity-user', 'second-identity-user@example.com', '', DEFAULT, 'second-identity-user', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_c38f2e8"},
{"tx":"begin"},
{"rows":[[383,0,"","second-identity-user","second-identity-user@example.com","",0,"second-identity-user","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":2733},{"clock_offset_us":2733}]],"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (uuid = 'second-identity-user') AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"usersFields_c304ed0"},
{"rows":[],"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'second-identity-user') FOR UPDATE","columns_ref":"userVerifiesFields_3ba18ba"},
{"rows":[[4,"second-identity-user","second-identity-user",null,null,"pending",null,{"time":"2026-11-14T06:00:05.041258Z"},{"time":"2026-11-14T06:00:05.041258Z"},"alipay",null,"same-identity-hash"]],"sql":"INSERT INTO \"user_verifies\" (\"provider\", \"id_number_hash\", \"verification_id\", \"id\", \"uuid\", \"username\", \"id_card_front\", \"id_card_back\", \"status\", \"reason\", \"created_at\", \"updated_at\") VALUES ('alipay', 'same-identity-hash', DEFAULT, DEFAULT, 'second-identity-user', 'second-identity-user', DEFAULT, DEFAULT, 'pending', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.041258+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.041258+00:00"}],"columns_ref":"userVerifiesFields_cf21b35"},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'pending' WHERE (uuid = 'second-identity-user')"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id"],"rows":[[382]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'first-identity-user') FOR UPDATE"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('identity-approval:same-identity-hash', 0))"},
{"columns":["max"],"rows":[[null]],"sql_ref":"selectUserVerifies_5fcc984"},
{"affected":1,"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 3 AND uuid = 'first-identity-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.041925+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.040129+00:00"}]},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'first-identity-user')"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id"],"rows":[[383]],"sql":"SELECT \"id\" FROM \"users\" WHERE (uuid = 'second-identity-user') FOR UPDATE"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('identity-approval:same-identity-hash', 0))"},
{"columns":["max"],"rows":[[{"time":"2026-11-14T06:00:05.041925Z"}]],"sql_ref":"selectUserVerifies_5fcc984"},
{"affected":1,"sql":"UPDATE \"user_verifies\" SET status = 'approved', reason = '', updated_at = '{{timestamp}}' WHERE (id = 4 AND uuid = 'second-identity-user' AND provider = 'alipay') AND (status = 'pending' AND updated_at = '{{timestamp}}') AND (COALESCE(verification_id, '') = '')","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:05.042983+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:05.041258+00:00"}]},
{"affected":1,"sql":"UPDATE \"users\" SET verify_status = 'approved' WHERE (uuid = 'second-identity-user')"},
{"tx":"commit"},
{"rows":[["alipay","same-identity-hash",null,3,"first-identity-user","first-identity-user",null,null,"approved","",{"time":"2026-11-14T06:00:05.040129Z"},{"time":"2026-11-14T06:00:05.041925Z"}]],"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'first-identity-user') LIMIT 1","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_8c6e2b5"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_8c6e2b5"},
{"rows":[["alipay","same-identity-hash",null,4,"second-identity-user","second-identity-user",null,null,"approved","",{"time":"2026-11-14T06:00:05.041258Z"},{"time":"2026-11-14T06:00:05.042983Z"}]],"sql":"SELECT \"user_verify\".\"provider\", \"user_verify\".\"id_number_hash\", \"user_verify\".\"verification_id\", \"user_verify\".\"id\", \"user_verify\".\"uuid\", \"user_verify\".\"username\", \"user_verify\".\"id_card_front\", \"user_verify\".\"id_card_back\", \"user_verify\".\"status\", \"user_verify\".\"reason\", \"user_verify\".\"created_at\", \"user_verify\".\"updated_at\" FROM \"user_verifies\" AS \"user_verify\" WHERE (uuid = 'second-identity-user') LIMIT 1","columns_ref":"userVerifiesFields_3ba18ba"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_4421b51"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_4421b51"}
]`,
		},
	},
})
