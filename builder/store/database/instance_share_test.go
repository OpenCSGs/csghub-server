package database_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func setupInstanceShareTestDB(t *testing.T) *database.DB {
	t.Helper()
	sqlDB, err := sql.Open(sqliteshim.ShimName, ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	core := bun.NewDB(sqlDB, sqlitedialect.New())
	ctx := context.Background()
	ddl := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			avatar TEXT NOT NULL DEFAULT '',
			uuid TEXT NOT NULL,
			account_status TEXT NOT NULL DEFAULT 'active',
			deleted_at DATETIME
		)`,
		`CREATE TABLE repositories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			private BOOLEAN NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE spaces (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repository_id INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE deploys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repo_id INTEGER NOT NULL DEFAULT 0,
			type INTEGER NOT NULL,
			status INTEGER NOT NULL DEFAULT 0,
			secure_level INTEGER NOT NULL DEFAULT 2
		)`,
		`CREATE TABLE instance_shares (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			instance_type TEXT NOT NULL,
			instance_id INTEGER NOT NULL,
			owner_user_id INTEGER NOT NULL,
			grantee_user_id INTEGER NOT NULL,
			grantee_user_uuid TEXT NOT NULL,
			permission TEXT NOT NULL,
			status TEXT NOT NULL,
			expires_at DATETIME,
			revoked_at DATETIME,
			revoked_reason TEXT NOT NULL DEFAULT '',
			created_by INTEGER NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX instance_shares_active_unique_idx
		 ON instance_shares (instance_type, instance_id, grantee_user_id)
		 WHERE status = 'active'`,
		`CREATE TABLE instance_share_histories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			share_id INTEGER NOT NULL,
			instance_type TEXT NOT NULL,
			instance_id INTEGER NOT NULL,
			grantee_user_id INTEGER NOT NULL,
			grantee_username TEXT NOT NULL,
			event_type TEXT NOT NULL,
			operator_type TEXT NOT NULL,
			operator_user_id INTEGER,
			operator_name TEXT NOT NULL DEFAULT '',
			prev_expires_at DATETIME,
			prev_never_expires BOOLEAN NOT NULL DEFAULT 0,
			next_expires_at DATETIME,
			next_never_expires BOOLEAN NOT NULL DEFAULT 0,
			result_note TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, stmt := range ddl {
		_, err = core.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	return &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
}

func TestInstanceShareStore_LifecycleAndHistory(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)
	store := database.NewInstanceShareStoreWithDB(db)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'chenxi', 'uuid-chenxi', 'active'), (3, 'banned', 'uuid-banned', 'banned')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO repositories (id, private) VALUES (100, 1)`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO spaces (id, repository_id) VALUES (10, 100)`)
	require.NoError(t, err)

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	exp7d := base.Add(7 * 24 * time.Hour)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeSpace, InstanceID: 10}

	// 1. Create active share for active grantee.
	created, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType:    key.InstanceType,
			InstanceID:      key.InstanceID,
			OwnerUserID:     1,
			GranteeUserID:   2,
			GranteeUserUUID: "uuid-chenxi",
			Permission:      types.InstanceSharePermUseApp,
			ExpiresAt:       &exp7d,
			CreatedBy:       1,
		},
		GranteeUsername: "chenxi",
		OperatorName:    "Owner",
		Now:             base,
	})
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	// 2. Duplicate create must reject instead of silently overwriting.
	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType:    key.InstanceType,
			InstanceID:      key.InstanceID,
			OwnerUserID:     1,
			GranteeUserID:   2,
			GranteeUserUUID: "uuid-chenxi",
			Permission:      types.InstanceSharePermUseApp,
			ExpiresAt:       &exp7d,
			CreatedBy:       1,
		},
		GranteeUsername: "chenxi",
		OperatorName:    "Owner",
		Now:             base.Add(time.Minute),
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareAlreadyExists)

	// 3. Creating for a banned grantee fails.
	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType:    key.InstanceType,
			InstanceID:      key.InstanceID,
			OwnerUserID:     1,
			GranteeUserID:   3,
			GranteeUserUUID: "uuid-banned",
			Permission:      types.InstanceSharePermUseApp,
			ExpiresAt:       &exp7d,
			CreatedBy:       1,
		},
		GranteeUsername: "banned",
		OperatorName:    "Owner",
		Now:             base,
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareGranteeInvalid)

	// 4. Update expiry to never expires.
	updated, err := store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID:        created.ID,
		Key:            key,
		NewExpiresAt:   nil,
		OperatorUserID: 1,
		OperatorName:   "Owner",
		Now:            base.Add(time.Hour),
	})
	require.NoError(t, err)
	require.Nil(t, updated.ExpiresAt)

	// 5. Revoke and verify idempotency.
	require.NoError(t, store.Revoke(ctx, database.InstanceShareRevokeInput{
		ShareID:        created.ID,
		Key:            key,
		OperatorUserID: 1,
		OperatorName:   "Owner",
		Now:            base.Add(2 * time.Hour),
	}))
	require.NoError(t, store.Revoke(ctx, database.InstanceShareRevokeInput{
		ShareID:        created.ID,
		Key:            key,
		OperatorUserID: 1,
		OperatorName:   "Owner",
		Now:            base.Add(3 * time.Hour),
	}))

	// 6. Latest lookup reports revoked so caller distinguishes expired/revoked vs never shared.
	latest, err := store.FindLatestForGrantee(ctx, key, 2, base.Add(3*time.Hour))
	require.NoError(t, err)
	require.Equal(t, types.InstanceShareStatusRevoked, latest.Status)

	// 7. Re-sharing creates a NEW share record instead of overwriting history.
	exp1d := base.Add(4*time.Hour + 24*time.Hour)
	recreated, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType:    key.InstanceType,
			InstanceID:      key.InstanceID,
			OwnerUserID:     1,
			GranteeUserID:   2,
			GranteeUserUUID: "uuid-chenxi",
			Permission:      types.InstanceSharePermUseApp,
			ExpiresAt:       &exp1d,
			CreatedBy:       1,
		},
		GranteeUsername: "chenxi",
		OperatorName:    "Owner",
		Now:             base.Add(4 * time.Hour),
	})
	require.NoError(t, err)
	require.NotEqual(t, created.ID, recreated.ID)

	// 8. Lazy expiration settles expired share and records system expire event at expires_at.
	afterExpiry := exp1d.Add(time.Minute)
	activeList, totalActive, err := store.ListActive(ctx, key, 20, 1, afterExpiry)
	require.NoError(t, err)
	require.Zero(t, totalActive)
	require.Empty(t, activeList)

	history, totalHist, err := store.ListHistory(ctx, key, 20, 1, afterExpiry)
	require.NoError(t, err)
	require.Equal(t, 5, totalHist)
	require.Equal(t, types.InstanceShareEventExpire, history[0].EventType)
	require.Equal(t, types.InstanceShareOperatorSystem, history[0].OperatorType)
	require.True(t, history[0].CreatedAt.Equal(exp1d))
	require.Equal(t, types.InstanceShareEventGrant, history[1].EventType)
	require.Equal(t, types.InstanceShareEventRevoke, history[2].EventType)
	require.Equal(t, types.InstanceShareEventUpdateExpiry, history[3].EventType)
	require.Equal(t, types.InstanceShareEventGrant, history[4].EventType)
}

func TestInstanceShareStore_CascadeInvalidation(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)
	store := database.NewInstanceShareStoreWithDB(db)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'u2', 'uuid-u2', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status) VALUES (20, 1, 10), (21, 5, 10)`)
	require.NoError(t, err)

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	k1 := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 20}
	k2 := database.InstanceShareKey{InstanceType: types.InstanceShareTypeNotebook, InstanceID: 21}

	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: k1.InstanceType, InstanceID: k1.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-u2",
			Permission: types.InstanceSharePermUseInference, CreatedBy: 1,
		},
		GranteeUsername: "u2", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)
	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: k2.InstanceType, InstanceID: k2.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-u2",
			Permission: types.InstanceSharePermUseWorkspace, CreatedBy: 1,
		},
		GranteeUsername: "u2", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)

	// Instance delete invalidates only k1, leaving k2 active.
	require.NoError(t, store.InvalidateByInstance(ctx, k1, types.InstanceShareReasonInstanceDeleted, now.Add(time.Minute)))
	s1, err := store.FindLatestForGrantee(ctx, k1, 2, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, types.InstanceShareStatusAutoRevoked, s1.Status)
	require.Equal(t, types.InstanceShareReasonInstanceDeleted, s1.RevokedReason)

	s2, err := store.FindLatestForGrantee(ctx, k2, 2, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, types.InstanceShareStatusActive, s2.Status)
}

func TestInstanceShareStore_CreateRequiresPrivateInTx(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)
	store := database.NewInstanceShareStoreWithDB(db)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'u2', 'uuid-u2', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO repositories (id, private) VALUES (100, 0), (101, 1)`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO spaces (id, repository_id) VALUES (10, 100), (11, 101)`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (20, 1, 10, 1)`)
	require.NoError(t, err)

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)

	// Public space must be rejected under tx lock.
	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: types.InstanceShareTypeSpace, InstanceID: 10,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-u2",
			Permission: types.InstanceSharePermUseApp, CreatedBy: 1,
		},
		GranteeUsername: "u2", OperatorName: "owner", Now: now,
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareRequiresPrivate)

	// Public endpoint must be rejected under tx lock.
	_, err = store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 20,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-u2",
			Permission: types.InstanceSharePermUseInference, CreatedBy: 1,
		},
		GranteeUsername: "u2", OperatorName: "owner", Now: now,
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareRequiresPrivate)

	// Existing share can still have its expiry updated if the space is later toggled public.
	created, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: types.InstanceShareTypeSpace, InstanceID: 11,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-u2",
			Permission: types.InstanceSharePermUseApp, CreatedBy: 1,
		},
		GranteeUsername: "u2", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `UPDATE repositories SET private = 0 WHERE id = 101`)
	require.NoError(t, err)

	newExp := now.Add(24 * time.Hour)
	updated, err := store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID:        created.ID,
		Key:            database.InstanceShareKey{InstanceType: types.InstanceShareTypeSpace, InstanceID: 11},
		NewExpiresAt:   &newExp,
		OperatorUserID: 1,
		OperatorName:   "owner",
		Now:            now.Add(time.Minute),
	})
	require.NoError(t, err)
	require.NotNil(t, updated.ExpiresAt)
}

func TestInstanceShareStore_BannedVisibleAndSoftDeletedUpdateRejected(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)
	store := database.NewInstanceShareStoreWithDB(db)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'bob', 'uuid-bob', 'active'), (3, 'carol', 'uuid-carol', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (30, 1, 10, 2)`)
	require.NoError(t, err)

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}
	exp := now.Add(24 * time.Hour)

	bobShare, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)

	carolShare, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 3, GranteeUserUUID: "uuid-carol",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "carol", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)

	// Ban Bob and soft-delete Carol.
	_, err = db.Core.ExecContext(ctx, `UPDATE users SET account_status = 'banned' WHERE id = 2`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `UPDATE users SET deleted_at = ? WHERE id = 3`, now.Add(time.Minute))
	require.NoError(t, err)

	// Banned Bob remains visible in ListActive so the owner can inspect and revoke; soft-deleted Carol is excluded.
	active, total, err := store.ListActive(ctx, key, 20, 1, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, active, 1)
	require.Equal(t, bobShare.ID, active[0].ID)

	// Updating expiry for banned Bob fails inside tx without mutating expires_at, while Revoke still succeeds.
	newExp := now.Add(7 * 24 * time.Hour)
	_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID: bobShare.ID, Key: key, NewExpiresAt: &newExp,
		OperatorUserID: 1, OperatorName: "owner", Now: now.Add(3 * time.Minute),
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareGranteeInvalid)

	latestBob, err := store.FindLatestForGrantee(ctx, key, 2, now.Add(3*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, latestBob.ExpiresAt)
	require.True(t, latestBob.ExpiresAt.Equal(exp))

	require.NoError(t, store.Revoke(ctx, database.InstanceShareRevokeInput{
		ShareID: bobShare.ID, Key: key, OperatorUserID: 1, OperatorName: "owner", Now: now.Add(3 * time.Minute),
	}))

	// Updating expiry for soft-deleted Carol fails inside tx without mutating expires_at.
	_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID: carolShare.ID, Key: key, NewExpiresAt: &newExp,
		OperatorUserID: 1, OperatorName: "owner", Now: now.Add(3 * time.Minute),
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareGranteeInvalid)

	latestCarol, err := store.FindLatestForGrantee(ctx, key, 3, now.Add(4*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, latestCarol.ExpiresAt)
	require.True(t, latestCarol.ExpiresAt.Equal(exp))
}

func TestInstanceShareStore_ExpiredMutationPersistsSettlement(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)
	store := database.NewInstanceShareStoreWithDB(db)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'bob', 'uuid-bob', 'active'), (3, 'carol', 'uuid-carol', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (30, 1, 10, 2)`)
	require.NoError(t, err)

	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}
	exp := now.Add(time.Hour)

	bobShare, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)

	carolShare, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 3, GranteeUserUUID: "uuid-carol",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "carol", OperatorName: "owner", Now: now,
	})
	require.NoError(t, err)

	afterExpiry := exp.Add(time.Minute)
	newExp := afterExpiry.Add(24 * time.Hour)

	// 1. UpdateExpiry on an unsettled expired share returns ErrInstanceShareNotFound AND persists expired status + expire audit.
	_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID: bobShare.ID, Key: key, NewExpiresAt: &newExp,
		OperatorUserID: 1, OperatorName: "owner", Now: afterExpiry,
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)

	var bobStatus string
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status FROM instance_shares WHERE id = ?`, bobShare.ID).Scan(&bobStatus))
	require.Equal(t, string(types.InstanceShareStatusExpired), bobStatus)

	var bobExpireCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, bobShare.ID).Scan(&bobExpireCount))
	require.Equal(t, 1, bobExpireCount)

	// 2. Revoke on an unsettled expired share returns ErrInstanceShareNotFound AND persists expired status + expire audit.
	err = store.Revoke(ctx, database.InstanceShareRevokeInput{
		ShareID: carolShare.ID, Key: key, OperatorUserID: 1, OperatorName: "owner", Now: afterExpiry,
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)

	var carolStatus string
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status FROM instance_shares WHERE id = ?`, carolShare.ID).Scan(&carolStatus))
	require.Equal(t, string(types.InstanceShareStatusExpired), carolStatus)

	var carolExpireCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, carolShare.ID).Scan(&carolExpireCount))
	require.Equal(t, 1, carolExpireCount)
}

func TestInstanceShareStore_PGDialectLockOrderAndClauses(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)

	t.Run("Create locks Space FOR UPDATE, Repository FOR SHARE, active Share FOR UPDATE, then User FOR SHARE", func(t *testing.T) {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		core := bun.NewDB(sqlDB, pgdialect.New())
		store := database.NewInstanceShareStoreWithDB(&database.DB{
			Operator: database.Operator{Core: core},
		})

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT "space"\."repository_id" FROM "spaces" AS "space" WHERE \(id = 10\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"repository_id"}).AddRow(100))
		mock.ExpectQuery(`SELECT "private" FROM "repositories" WHERE \(id = 100\) FOR SHARE`).
			WillReturnRows(sqlmock.NewRows([]string{"private"}).AddRow(true))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'space' AND instance_id = 10\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) ORDER BY "id" ASC FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "username", "name", "avatar", "account_status"}).AddRow(2, "bob", "Bob", "", "banned"))
		mock.ExpectRollback()

		_, err = store.Create(ctx, database.InstanceShareCreateInput{
			Share: &database.InstanceShare{
				InstanceType: types.InstanceShareTypeSpace, InstanceID: 10,
				OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-2",
				Permission: types.InstanceSharePermUseApp, ExpiresAt: &exp, CreatedBy: 1,
			},
			GranteeUsername: "bob", OperatorName: "owner", Now: now,
		})
		require.ErrorIs(t, err, errorx.ErrInstanceShareGranteeInvalid)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Create and UpdateExpiry lock Deploy, Share, and User in identical canonical order", func(t *testing.T) {
		recordLockOrder := func(run func(store database.InstanceShareStore, mock sqlmock.Sqlmock)) []string {
			sqlDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = sqlDB.Close() }()

			core := bun.NewDB(sqlDB, pgdialect.New())
			hook := &pgLockOrderHook{}
			core.AddQueryHook(hook)
			store := database.NewInstanceShareStoreWithDB(&database.DB{
				Operator: database.Operator{Core: core},
			})

			run(store, mock)
			require.NoError(t, mock.ExpectationsWereMet())
			return hook.order
		}

		createOrder := recordLockOrder(func(store database.InstanceShareStore, mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT "deploy"\."secure_level" FROM "deploys" AS "deploy" WHERE \(id = 30 AND type = 1 AND status != 27\) FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"secure_level"}).AddRow(2))
			mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) ORDER BY "id" ASC FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
					AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
			mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "username", "name", "avatar", "account_status"}).AddRow(2, "bob", "Bob", "", "active"))
			mock.ExpectRollback()

			_, err := store.Create(ctx, database.InstanceShareCreateInput{
				Share: &database.InstanceShare{
					InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30,
					OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-2",
					Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
				},
				GranteeUsername: "bob", OperatorName: "owner", Now: now,
			})
			require.ErrorIs(t, err, errorx.ErrInstanceShareAlreadyExists)
		})

		updateOrder := recordLockOrder(func(store database.InstanceShareStore, mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT "deploy"\."secure_level" FROM "deploys" AS "deploy" WHERE \(id = 30 AND type = 1 AND status != 27\) FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"secure_level"}).AddRow(2))
			mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1 FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
					AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
			mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) AND \(expires_at IS NOT NULL AND expires_at <= .*\) ORDER BY "id" ASC FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
					AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
			mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "username", "name", "avatar", "account_status"}).AddRow(2, "bob", "Bob", "", "banned"))
			mock.ExpectRollback()

			_, err := store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
				ShareID:        7,
				Key:            database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30},
				NewExpiresAt:   &exp,
				OperatorUserID: 1,
				OperatorName:   "owner",
				Now:            now,
			})
			require.ErrorIs(t, err, errorx.ErrInstanceShareGranteeInvalid)
		})

		require.Equal(t, []string{"deploys:FOR UPDATE", "instance_shares:FOR UPDATE", "users:FOR SHARE"}, createOrder)
		require.Equal(t, createOrder, updateOrder)
	})

	t.Run("Revoke locks only the target instance_shares row FOR UPDATE without locking instance or users", func(t *testing.T) {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		core := bun.NewDB(sqlDB, pgdialect.New())
		hook := &pgLockOrderHook{}
		core.AddQueryHook(hook)
		store := database.NewInstanceShareStoreWithDB(&database.DB{
			Operator: database.Operator{Core: core},
		})

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) AND \(expires_at IS NOT NULL AND expires_at <= .*\) ORDER BY "id" ASC FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectExec(`UPDATE "instance_shares" AS "instance_share" SET .* WHERE \(id = 7 AND status = 'active'\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT "user"\."username" FROM "users" AS "user" WHERE \(id = 2\) LIMIT 1`).
			WillReturnRows(sqlmock.NewRows([]string{"username"}).AddRow("bob"))
		mock.ExpectQuery(`INSERT INTO "instance_share_histories"`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "prev_never_expires", "next_expires_at", "next_never_expires"}).AddRow(1, false, nil, false))
		mock.ExpectCommit()

		err = store.Revoke(ctx, database.InstanceShareRevokeInput{
			ShareID:        7,
			Key:            database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30},
			OperatorUserID: 1,
			OperatorName:   "owner",
			Now:            now,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, []string{"instance_shares:FOR UPDATE"}, hook.order)
	})

	t.Run("Create crossing expiry during User FOR SHARE keeps canonical lock order without post-user FOR UPDATE", func(t *testing.T) {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		core := bun.NewDB(sqlDB, pgdialect.New())
		lockHook := &pgLockOrderHook{}
		currentTime := exp.Add(-time.Second)
		clockHook := &clockAdvanceOnShareLockHook{
			armed: true,
			matchQuery: func(q string) bool {
				return strings.Contains(q, `FROM "users"`) && strings.HasSuffix(q, "FOR SHARE")
			},
			onLock: func() {
				currentTime = exp.Add(time.Second)
			},
		}
		core.AddQueryHook(lockHook)
		core.AddQueryHook(clockHook)
		store := database.NewInstanceShareStoreWithDBAndClock(&database.DB{
			Operator: database.Operator{Core: core},
		}, func() time.Time { return currentTime })

		newExp := exp.Add(7 * 24 * time.Hour)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT "deploy"\."secure_level" FROM "deploys" AS "deploy" WHERE \(id = 30 AND type = 1 AND status != 27\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"secure_level"}).AddRow(2))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) ORDER BY "id" ASC FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "username", "name", "avatar", "account_status"}).AddRow(2, "bob", "Bob", "", "active"))
		mock.ExpectExec(`UPDATE "instance_shares" AS "instance_share" SET status = 'expired', revoked_at = .*, revoked_reason = 'expired', updated_at = .* WHERE \(id = 7 AND status = 'active'\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO "instance_share_histories" .* 'expire'`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "prev_never_expires", "next_expires_at", "next_never_expires"}).AddRow(11, false, nil, false))
		mock.ExpectQuery(`INSERT INTO "instance_shares"`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "revoked_at", "revoked_reason"}).AddRow(8, nil, ""))
		mock.ExpectQuery(`INSERT INTO "instance_share_histories" .* 'grant'`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "prev_expires_at", "prev_never_expires", "next_never_expires", "result_note"}).AddRow(12, nil, false, false, ""))
		mock.ExpectCommit()

		created, err := store.Create(ctx, database.InstanceShareCreateInput{
			Share: &database.InstanceShare{
				InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30,
				OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-2",
				Permission: types.InstanceSharePermUseInference, ExpiresAt: &newExp, CreatedBy: 1,
			},
			GranteeUsername: "bob", OperatorName: "owner",
		})
		require.NoError(t, err)
		require.Equal(t, int64(8), created.ID)
		require.Equal(t, 1, clockHook.triggered)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, []string{"deploys:FOR UPDATE", "instance_shares:FOR UPDATE", "users:FOR SHARE"}, lockHook.order)
	})

	t.Run("UpdateExpiry crossing expiry during User FOR SHARE keeps canonical lock order without post-user FOR UPDATE", func(t *testing.T) {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		core := bun.NewDB(sqlDB, pgdialect.New())
		lockHook := &pgLockOrderHook{}
		currentTime := exp.Add(-time.Second)
		clockHook := &clockAdvanceOnShareLockHook{
			armed: true,
			matchQuery: func(q string) bool {
				return strings.Contains(q, `FROM "users"`) && strings.HasSuffix(q, "FOR SHARE")
			},
			onLock: func() {
				currentTime = exp.Add(time.Second)
			},
		}
		core.AddQueryHook(lockHook)
		core.AddQueryHook(clockHook)
		store := database.NewInstanceShareStoreWithDBAndClock(&database.DB{
			Operator: database.Operator{Core: core},
		}, func() time.Time { return currentTime })

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT "deploy"\."secure_level" FROM "deploys" AS "deploy" WHERE \(id = 30 AND type = 1 AND status != 27\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"secure_level"}).AddRow(2))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) AND \(expires_at IS NOT NULL AND expires_at <= .*\) ORDER BY "id" ASC FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "username", "name", "avatar", "account_status"}).AddRow(2, "bob", "Bob", "", "active"))
		mock.ExpectExec(`UPDATE "instance_shares" AS "instance_share" SET status = 'expired', revoked_at = .*, revoked_reason = 'expired', updated_at = .* WHERE \(id = 7 AND status = 'active'\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO "instance_share_histories" .* 'expire'`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "prev_never_expires", "next_expires_at", "next_never_expires"}).AddRow(11, false, nil, false))
		mock.ExpectCommit()

		_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
			ShareID:        7,
			Key:            database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30},
			NewExpiresAt:   nil,
			OperatorUserID: 1,
			OperatorName:   "owner",
		})
		require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)
		require.Equal(t, 1, clockHook.triggered)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, []string{"deploys:FOR UPDATE", "instance_shares:FOR UPDATE", "users:FOR SHARE"}, lockHook.order)
	})
}

func TestInstanceShareStore_LockWaitCrossingExpirySettlesInsteadOfMutating(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, uuid, account_status) VALUES (1, 'owner', 'uuid-owner', 'active'), (2, 'bob', 'uuid-bob', 'active'), (3, 'carol', 'uuid-carol', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (30, 1, 10, 2)`)
	require.NoError(t, err)

	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	exp := base.Add(time.Hour)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}

	seedStore := database.NewInstanceShareStoreWithDB(db)
	bobShare, err := seedStore.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner", Now: base,
	})
	require.NoError(t, err)

	carolShare, err := seedStore.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 3, GranteeUserUUID: "uuid-carol",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "carol", OperatorName: "owner", Now: base,
	})
	require.NoError(t, err)

	currentTime := exp.Add(-time.Second)
	hook := &clockAdvanceOnShareLockHook{
		armed: true,
		onLock: func() {
			// Simulate waiting on the share row lock until after expires_at.
			currentTime = exp.Add(time.Second)
		},
	}
	db.BunDB.AddQueryHook(hook)
	store := database.NewInstanceShareStoreWithDBAndClock(db, func() time.Time { return currentTime })

	// 1. UpdateExpiry started 1s before expiry and waited on the share lock until 1s after expiry:
	// must NOT extend to never; must settle as expired and return ErrInstanceShareNotFound.
	_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID: bobShare.ID, Key: key, NewExpiresAt: nil,
		OperatorUserID: 1, OperatorName: "owner",
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)
	require.Equal(t, 1, hook.triggered)

	var bobStatus string
	var bobExpiresAt *time.Time
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status, expires_at FROM instance_shares WHERE id = ?`, bobShare.ID).Scan(&bobStatus, &bobExpiresAt))
	require.Equal(t, string(types.InstanceShareStatusExpired), bobStatus)
	require.NotNil(t, bobExpiresAt)
	require.True(t, bobExpiresAt.UTC().Equal(exp))

	var bobExpireCount, bobUpdateCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, bobShare.ID).Scan(&bobExpireCount))
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'update_expiry'`, bobShare.ID).Scan(&bobUpdateCount))
	require.Equal(t, 1, bobExpireCount)
	require.Equal(t, 0, bobUpdateCount)

	// 2. Revoke started 1s before expiry and waited on the share lock until 1s after expiry:
	// must settle as expired with an expire audit entry rather than recording a manual revoke.
	currentTime = exp.Add(-time.Second)
	hook.armed = true
	err = store.Revoke(ctx, database.InstanceShareRevokeInput{
		ShareID: carolShare.ID, Key: key, OperatorUserID: 1, OperatorName: "owner",
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)
	require.Equal(t, 2, hook.triggered)

	var carolStatus string
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status FROM instance_shares WHERE id = ?`, carolShare.ID).Scan(&carolStatus))
	require.Equal(t, string(types.InstanceShareStatusExpired), carolStatus)

	var carolExpireCount, carolRevokeCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, carolShare.ID).Scan(&carolExpireCount))
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'revoke'`, carolShare.ID).Scan(&carolRevokeCount))
	require.Equal(t, 1, carolExpireCount)
	require.Equal(t, 0, carolRevokeCount)
}

func TestInstanceShareStore_UpdateExpiryReturnsGranteeAndRollsBackOnGranteeQueryFailure(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}

	t.Run("UpdateExpiry returns locked grantee profile from tx without post-commit query", func(t *testing.T) {
		db := setupInstanceShareTestDB(t)
		store := database.NewInstanceShareStoreWithDB(db)

		_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, name, avatar, uuid, account_status) VALUES (1, 'owner', 'Owner', '', 'uuid-owner', 'active'), (2, 'bob', 'Bob Nick', 'https://img/bob.png', 'uuid-bob', 'active')`)
		require.NoError(t, err)
		_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (30, 1, 10, 2)`)
		require.NoError(t, err)

		created, err := store.Create(ctx, database.InstanceShareCreateInput{
			Share: &database.InstanceShare{
				InstanceType: key.InstanceType, InstanceID: key.InstanceID,
				OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
				Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
			},
			GranteeUsername: "bob", OperatorName: "owner", Now: now,
		})
		require.NoError(t, err)

		updated, err := store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
			ShareID: created.ID, Key: key, NewExpiresAt: nil,
			OperatorUserID: 1, OperatorName: "owner", Now: now.Add(time.Minute),
		})
		require.NoError(t, err)
		require.Nil(t, updated.ExpiresAt)
		require.NotNil(t, updated.Grantee)
		require.Equal(t, int64(2), updated.Grantee.ID)
		require.Equal(t, "bob", updated.Grantee.Username)
		require.Equal(t, "Bob Nick", updated.Grantee.NickName)
		require.Equal(t, "https://img/bob.png", updated.Grantee.Avatar)
	})

	t.Run("UpdateExpiry rolls back share mutation and audit history when grantee query fails", func(t *testing.T) {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		core := bun.NewDB(sqlDB, pgdialect.New())
		store := database.NewInstanceShareStoreWithDB(&database.DB{
			Operator: database.Operator{Core: core},
		})

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT "deploy"\."secure_level" FROM "deploys" AS "deploy" WHERE \(id = 30 AND type = 1 AND status != 27\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"secure_level"}).AddRow(2))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 30\) AND \(grantee_user_id = 2\) AND \(status = 'active'\) AND \(expires_at IS NOT NULL AND expires_at <= .*\) ORDER BY "id" ASC FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(id = 7 AND instance_type = 'endpoint' AND instance_id = 30\) LIMIT 1`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "instance_type", "instance_id", "owner_user_id", "grantee_user_id", "grantee_user_uuid", "permission", "status", "expires_at"}).
				AddRow(7, "endpoint", 30, 1, 2, "uuid-2", "use_inference", "active", exp))
		mock.ExpectQuery(`SELECT "user"\."id", "user"\."username", "user"\."name", "user"\."avatar", "user"\."account_status" FROM "users" AS "user" WHERE \(id = 2 AND deleted_at IS NULL\).* FOR SHARE`).
			WillReturnError(errors.New("db connection reset"))
		mock.ExpectRollback()

		_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
			ShareID:        7,
			Key:            key,
			NewExpiresAt:   nil,
			OperatorUserID: 1,
			OperatorName:   "owner",
			Now:            now,
		})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestInstanceShareStore_GranteeLockWaitCrossingExpirySettlesInsteadOfExtending(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, name, avatar, uuid, account_status) VALUES (1, 'owner', 'Owner', '', 'uuid-owner', 'active'), (2, 'bob', 'Bob', '', 'uuid-bob', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, type, status, secure_level) VALUES (30, 1, 10, 2)`)
	require.NoError(t, err)

	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	exp := base.Add(time.Hour)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}

	seedStore := database.NewInstanceShareStoreWithDB(db)
	bobShare, err := seedStore.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner", Now: base,
	})
	require.NoError(t, err)

	// Share row lock passes at exp-1s (unexpired), then waiting on the grantee user row lock
	// crosses expires_at to exp+1s. UpdateExpiry must re-sample time, settle expired + audit,
	// commit, and return ErrInstanceShareNotFound instead of extending to never.
	currentTime := exp.Add(-time.Second)
	hook := &clockAdvanceOnShareLockHook{
		armed: true,
		matchQuery: func(q string) bool {
			return strings.Contains(q, `FROM "users"`) && strings.Contains(q, `deleted_at IS NULL`)
		},
		onLock: func() {
			currentTime = exp.Add(time.Second)
		},
	}
	db.BunDB.AddQueryHook(hook)
	store := database.NewInstanceShareStoreWithDBAndClock(db, func() time.Time { return currentTime })

	_, err = store.UpdateExpiry(ctx, database.InstanceShareUpdateExpiryInput{
		ShareID: bobShare.ID, Key: key, NewExpiresAt: nil,
		OperatorUserID: 1, OperatorName: "owner",
	})
	require.ErrorIs(t, err, errorx.ErrInstanceShareNotFound)
	require.Equal(t, 1, hook.triggered)

	var status string
	var storedExpiresAt *time.Time
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status, expires_at FROM instance_shares WHERE id = ?`, bobShare.ID).Scan(&status, &storedExpiresAt))
	require.Equal(t, string(types.InstanceShareStatusExpired), status)
	require.NotNil(t, storedExpiresAt)
	require.True(t, storedExpiresAt.UTC().Equal(exp))

	var expireCount, updateCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, bobShare.ID).Scan(&expireCount))
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'update_expiry'`, bobShare.ID).Scan(&updateCount))
	require.Equal(t, 1, expireCount)
	require.Equal(t, 0, updateCount)
}

func TestInstanceShareStore_CreateGranteeLockWaitCrossingExpirySettlesAndRegrants(t *testing.T) {
	ctx := context.Background()
	db := setupInstanceShareTestDB(t)

	_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, name, avatar, uuid, account_status) VALUES (1, 'owner', 'Owner', '', 'uuid-owner', 'active'), (2, 'bob', 'Bob', '', 'uuid-bob', 'active')`)
	require.NoError(t, err)
	_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, repo_id, type, status, secure_level) VALUES (30, 10, 1, 10, 2)`)
	require.NoError(t, err)

	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	exp := base.Add(time.Hour)
	newExp := exp.Add(7 * 24 * time.Hour)
	key := database.InstanceShareKey{InstanceType: types.InstanceShareTypeEndpoint, InstanceID: 30}

	seedStore := database.NewInstanceShareStoreWithDB(db)
	oldShare, err := seedStore.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &exp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner", Now: base,
	})
	require.NoError(t, err)

	// Pre-user-lock settle runs at exp-1s (oldShare is still unexpired). While waiting on the
	// grantee user row lock, time advances to exp+1s. Create must re-sample time, settle oldShare
	// as expired + expire audit, and create the new active share instead of failing with 409 conflict.
	currentTime := exp.Add(-time.Second)
	hook := &clockAdvanceOnShareLockHook{
		armed: true,
		matchQuery: func(q string) bool {
			return strings.Contains(q, `FROM "users"`) && strings.Contains(q, `deleted_at IS NULL`)
		},
		onLock: func() {
			currentTime = exp.Add(time.Second)
		},
	}
	db.BunDB.AddQueryHook(hook)
	store := database.NewInstanceShareStoreWithDBAndClock(db, func() time.Time { return currentTime })

	recreated, err := store.Create(ctx, database.InstanceShareCreateInput{
		Share: &database.InstanceShare{
			InstanceType: key.InstanceType, InstanceID: key.InstanceID,
			OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
			Permission: types.InstanceSharePermUseInference, ExpiresAt: &newExp, CreatedBy: 1,
		},
		GranteeUsername: "bob", OperatorName: "owner",
	})
	require.NoError(t, err)
	require.Equal(t, 1, hook.triggered)
	require.NotEqual(t, oldShare.ID, recreated.ID)
	require.Equal(t, types.InstanceShareStatusActive, recreated.Status)

	var oldStatus string
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status FROM instance_shares WHERE id = ?`, oldShare.ID).Scan(&oldStatus))
	require.Equal(t, string(types.InstanceShareStatusExpired), oldStatus)

	var expireCount, grantCount int
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'expire'`, oldShare.ID).Scan(&expireCount))
	require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'grant'`, recreated.ID).Scan(&grantCount))
	require.Equal(t, 1, expireCount)
	require.Equal(t, 1, grantCount)
}

func TestInstanceShareStore_AtomicDeleteInvalidationAndRollback(t *testing.T) {
	ctx := context.Background()

	t.Run("Space Delete, Deploy DeleteDeploy, and Notebook DeleteDeployByID atomically invalidate active shares and write auto_revoke audits", func(t *testing.T) {
		db := setupInstanceShareTestDB(t)
		shareStore := database.NewInstanceShareStoreWithDB(db)
		spaceStore := database.NewSpaceStoreWithDB(db)
		deployStore := database.NewDeployTaskStoreWithDB(db)

		_, err := db.Core.ExecContext(ctx, `INSERT INTO users (id, username, name, avatar, uuid, account_status) VALUES (1, 'owner', 'Owner', '', 'uuid-owner', 'active'), (2, 'bob', 'Bob', '', 'uuid-bob', 'active')`)
		require.NoError(t, err)
		_, err = db.Core.ExecContext(ctx, `INSERT INTO repositories (id, private) VALUES (100, 1)`)
		require.NoError(t, err)
		_, err = db.Core.ExecContext(ctx, `INSERT INTO spaces (id, repository_id) VALUES (10, 100)`)
		require.NoError(t, err)
		_, err = db.Core.ExecContext(ctx, `INSERT INTO deploys (id, repo_id, type, status, secure_level) VALUES (31, 200, ?, 23, 2), (32, 201, ?, 23, 2), (33, 0, ?, 23, 2)`,
			types.InferenceType, types.FinetuneType, types.NotebookType)
		require.NoError(t, err)

		now := time.Now().UTC()
		futureExp := now.Add(24 * time.Hour)

		seedShare := func(instType types.InstanceShareType, instID int64, perm types.InstanceSharePermission) int64 {
			created, createErr := shareStore.Create(ctx, database.InstanceShareCreateInput{
				Share: &database.InstanceShare{
					InstanceType: instType, InstanceID: instID,
					OwnerUserID: 1, GranteeUserID: 2, GranteeUserUUID: "uuid-bob",
					Permission: perm, ExpiresAt: &futureExp, CreatedBy: 1,
				},
				GranteeUsername: "bob", OperatorName: "owner", Now: now,
			})
			require.NoError(t, createErr)
			return created.ID
		}
		spaceShareID := seedShare(types.InstanceShareTypeSpace, 10, types.InstanceSharePermUseApp)
		epShareID := seedShare(types.InstanceShareTypeEndpoint, 31, types.InstanceSharePermUseInference)
		ftShareID := seedShare(types.InstanceShareTypeFinetune, 32, types.InstanceSharePermViewFinetune)
		nbShareID := seedShare(types.InstanceShareTypeNotebook, 33, types.InstanceSharePermUseWorkspace)

		require.NoError(t, spaceStore.Delete(ctx, database.Space{ID: 10}))
		require.NoError(t, deployStore.DeleteDeploy(ctx, types.ModelRepo, 200, 31))
		require.NoError(t, deployStore.DeleteDeploy(ctx, types.ModelRepo, 201, 32))
		require.NoError(t, deployStore.DeleteDeployByID(ctx, 33))

		var spaceCount int
		require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM spaces WHERE id = 10`).Scan(&spaceCount))
		require.Zero(t, spaceCount)

		for _, deployID := range []int64{31, 32, 33} {
			var status int
			require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status FROM deploys WHERE id = ?`, deployID).Scan(&status))
			require.Equal(t, deploycommon.Deleted, status)
		}

		for _, shareID := range []int64{spaceShareID, epShareID, ftShareID, nbShareID} {
			var status, reason string
			require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT status, revoked_reason FROM instance_shares WHERE id = ?`, shareID).Scan(&status, &reason))
			require.Equal(t, string(types.InstanceShareStatusAutoRevoked), status)
			require.Equal(t, types.InstanceShareReasonInstanceDeleted, reason)

			var auditCount int
			require.NoError(t, db.Core.QueryRowContext(ctx, `SELECT COUNT(*) FROM instance_share_histories WHERE share_id = ? AND event_type = 'auto_revoke'`, shareID).Scan(&auditCount))
			require.Equal(t, 1, auditCount)
		}
	})

	t.Run("Delete rolls back Space, Deploy, and Notebook deletion if share invalidation fails", func(t *testing.T) {
		invalidationErr := errors.New("db failure invalidating shares")

		// 1. SpaceStore.Delete rolls back when share invalidation fails.
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()
		core := bun.NewDB(sqlDB, pgdialect.New())
		spaceStore := database.NewSpaceStoreWithDB(&database.DB{Operator: database.Operator{Core: core}})

		mock.ExpectBegin()
		mock.ExpectExec(`DELETE FROM "spaces" AS "space" WHERE \("space"\."id" = 10\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'space' AND instance_id = 10\)`).
			WillReturnError(invalidationErr)
		mock.ExpectRollback()

		require.Error(t, spaceStore.Delete(ctx, database.Space{ID: 10}))
		require.NoError(t, mock.ExpectationsWereMet())

		// 2. DeployTaskStore.DeleteDeploy rolls back when share invalidation fails.
		sqlDB2, mock2, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB2.Close() }()
		core2 := bun.NewDB(sqlDB2, pgdialect.New())
		deployStore := database.NewDeployTaskStoreWithDB(&database.DB{Operator: database.Operator{Core: core2}, BunDB: core2})

		mock2.ExpectBegin()
		mock2.ExpectQuery(`SELECT "deploy"\."type" FROM "deploys" AS "deploy" WHERE \(id = 31\) AND \(repo_id = 200\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"type"}).AddRow(types.InferenceType))
		mock2.ExpectExec(`UPDATE "deploys" AS "deploy" SET status = 27 WHERE \(id = 31\) AND \(repo_id = 200\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'endpoint' AND instance_id = 31\)`).
			WillReturnError(invalidationErr)
		mock2.ExpectRollback()

		require.Error(t, deployStore.DeleteDeploy(ctx, types.ModelRepo, 200, 31))
		require.NoError(t, mock2.ExpectationsWereMet())

		// 3. DeployTaskStore.DeleteDeployByID rolls back when share invalidation fails.
		sqlDB3, mock3, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = sqlDB3.Close() }()
		core3 := bun.NewDB(sqlDB3, pgdialect.New())
		deployStore3 := database.NewDeployTaskStoreWithDB(&database.DB{Operator: database.Operator{Core: core3}, BunDB: core3})

		mock3.ExpectBegin()
		mock3.ExpectQuery(`SELECT "deploy"\."type" FROM "deploys" AS "deploy" WHERE \(id = 33\) FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"type"}).AddRow(types.NotebookType))
		mock3.ExpectExec(`UPDATE "deploys" AS "deploy" SET status = 27 WHERE \(id = 33\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock3.ExpectQuery(`SELECT .* FROM "instance_shares" AS "instance_share" WHERE \(instance_type = 'notebook' AND instance_id = 33\)`).
			WillReturnError(invalidationErr)
		mock3.ExpectRollback()

		require.Error(t, deployStore3.DeleteDeployByID(ctx, 33))
		require.NoError(t, mock3.ExpectationsWereMet())
	})
}

type clockAdvanceOnShareLockHook struct {
	armed      bool
	triggered  int
	matchQuery func(string) bool
	onLock     func()
}

func (h *clockAdvanceOnShareLockHook) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (h *clockAdvanceOnShareLockHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if !h.armed {
		return
	}
	matched := false
	if h.matchQuery != nil {
		matched = h.matchQuery(event.Query)
	} else {
		matched = strings.Contains(event.Query, `FROM "instance_shares"`) && strings.Contains(event.Query, `WHERE (id =`)
	}
	if matched {
		h.armed = false
		h.triggered++
		h.onLock()
	}
}

type pgLockOrderHook struct {
	order []string
}

func (h *pgLockOrderHook) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (h *pgLockOrderHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	var mode string
	switch {
	case strings.HasSuffix(event.Query, "FOR UPDATE"):
		mode = "FOR UPDATE"
	case strings.HasSuffix(event.Query, "FOR SHARE"):
		mode = "FOR SHARE"
	default:
		return
	}
	var table string
	switch {
	case strings.Contains(event.Query, `FROM "deploys"`):
		table = "deploys"
	case strings.Contains(event.Query, `FROM "spaces"`):
		table = "spaces"
	case strings.Contains(event.Query, `FROM "repositories"`):
		table = "repositories"
	case strings.Contains(event.Query, `FROM "instance_shares"`):
		table = "instance_shares"
	case strings.Contains(event.Query, `FROM "users"`):
		table = "users"
	default:
		return
	}
	entry := table + ":" + mode
	if len(h.order) == 0 || h.order[len(h.order)-1] != entry {
		h.order = append(h.order, entry)
	}
}
