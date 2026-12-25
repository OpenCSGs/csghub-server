package database

import (
	"context"
	"database/sql"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "github.com/uptrace/bun/driver/sqliteshim"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestUploadReviewTransactions(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		stale        bool
		sensitive    types.SensitiveCheckStatus
	}{
		{"admin approval", types.UploadApproved, false, types.SensitiveCheckPass},
		{"whitelisted", types.UploadApproved, false, types.SensitiveCheckSkip},
		{"superseded approval", types.UploadApproved, true, types.SensitiveCheckSkip},
		{"reject", types.UploadRejected, false, types.SensitiveCheckPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			db := bun.NewDB(sqlDB, pgdialect.New())
			t.Cleanup(func() { _ = db.Close() })
			db.RegisterModel((*RepositoryTag)(nil))
			store := NewRepoStoreWithDB(&DB{Operator: Operator{Core: db}, BunDB: db})
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM .*repositories.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "path", "private", "default_branch", "sensitive_check_status"}).AddRow(42, "org/model", true, "main", tc.sensitive))
			write := types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Version: "v1", Commit: "sha", Status: tc.status}, Path: "org/model", Branch: "main"}
			mock.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			write.Reviewer = "admin"
			rows := int64(1)
			if tc.stale {
				rows = 0
			}
			mock.ExpectExec("UPDATE repository_upload_reviews SET .*version = 'v1'.*status = 'pending'.*commit_sha = 'sha'").WillReturnResult(sqlmock.NewResult(0, rows))
			if tc.stale {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			err = store.SetUploadReview(context.Background(), write)
			if tc.stale {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUploadXnetEnableWaitsForPendingSwitch(t *testing.T) {
	ctx := context.Background()
	sqlDB, m, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	locked := Repository{ID: 42, RepositoryType: types.ModelRepo, Source: types.LocalSource, Private: true, DefaultBranch: "dev"}
	input := locked
	input.XnetEnabled = true
	options := types.RepositoryUpdateOptions{GuardUpload: true, ModelXnetEnable: &types.ModelXnetEnableOptions{ExpectedDefaultBranch: "dev"}}
	for _, pending := range []bool{true, false} {
		m.ExpectBegin()
		m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(pending))
		if pending {
			m.ExpectRollback()
		} else {
			m.ExpectCommit()
		}
		err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			return applyUploadReview(ctx, tx, &input, locked, options)
		})
		if pending {
			require.ErrorIs(t, err, errorx.ErrForbidden)
		} else {
			require.NoError(t, err)
		}
		require.NoError(t, m.ExpectationsWereMet())
	}
}

func TestUploadReviewReadAndPublishGuard(t *testing.T) {
	ctx := context.Background()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	store := NewRepoStoreWithDB(&DB{Operator: Operator{Core: db}, BunDB: db})
	mock.ExpectQuery("SELECT repository_id, version, commit_sha .* FROM repository_upload_reviews WHERE repository_id = 42").
		WillReturnRows(sqlmock.NewRows([]string{"repository_id", "version", "commit", "status", "reviewer"}).AddRow(42, "v1", "sha", "approved", "admin"))
	review, err := store.GetUploadReview(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, &types.UploadReview{RepositoryID: 42, Version: "v1", Commit: "sha", Status: types.UploadApproved, Reviewer: "admin"}, review)
	locked := Repository{ID: 42, SensitiveCheckStatus: types.SensitiveCheckPass, Private: true, Path: "org/model", Description: "original", DefaultBranch: "main"}
	public := false
	for _, tc := range []struct {
		name                  string
		legacy, exists, allow bool
	}{
		{"same version", false, true, true},
		{"new submission invalidates approval", false, false, false},
		{"legacy without submissions", true, false, true},
		{"first upload while waiting for lock", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approval := review
			query := "SELECT EXISTS .*repository_upload_reviews.*repository_id = 42 AND version = 'v1' AND status = 'approved' AND commit_sha = 'sha'"
			if tc.legacy {
				approval = &types.UploadReview{RepositoryID: 42}
				query = "SELECT EXISTS .*repository_upload_reviews.*repository_id = 42"
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.exists))
			if tc.allow {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				input := locked
				input.Private = false
				return applyUploadReview(ctx, tx, &input, locked, types.RepositoryUpdateOptions{Private: &public, ApprovedUpload: approval})
			})
			if tc.allow {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func uploadStoreMock(t *testing.T) (RepoStore, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(conn, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	db.RegisterModel((*RepositoryTag)(nil))
	return NewRepoStoreWithDB(&DB{Operator: Operator{Core: db}, BunDB: db}), mock
}

func expectUploadLock(m sqlmock.Sqlmock, status types.SensitiveCheckStatus) {
	m.ExpectBegin()
	m.ExpectQuery("SELECT .* FROM .*repositories.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "path", "default_branch", "sensitive_check_status"}).AddRow(42, "org/model", "main", status))
}

func TestUploadPushReservation(t *testing.T) {
	ctx := context.Background()
	store, m := uploadStoreMock(t)
	w := types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Commit: "new", Version: "v"}, Path: "org/model", Branch: "main"}
	query := "INSERT INTO repository_upload_pushes .*ON CONFLICT .*created_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].*p.branch = EXCLUDED.branch AND p.old_oid = EXCLUDED.old_oid.*p.new_oid = '' OR p.created_at < [(]NOW[(][)] AT TIME ZONE 'UTC'[)] - INTERVAL '5 minutes'"
	expectUploadLock(m, types.SensitiveCheckPass)
	m.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE .*repositories.* SET private = TRUE, pending_publish = FALSE WHERE").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	require.NoError(t, store.ReserveUploadPush(ctx, w, "old"))
	expectUploadLock(m, types.SensitiveCheckPass)
	m.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectRollback()
	w.Commit = "loser"
	require.ErrorIs(t, store.ReserveUploadPush(ctx, w, "old"), errorx.ErrForbidden)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadTimeoutRetainsPublicationGuard(t *testing.T) {
	for _, tc := range []struct{ name, old, head string }{
		{"unchanged public branch", "old", "old"},
		{"first push still in flight", "0000", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			push := types.UploadPush{RepositoryID: 42, Version: "v", Branch: "main", OldOID: tc.old, NewOID: "new", WasPublic: true}
			// Neither the reservation nor the private/pending flags may be released.
			m.ExpectExec("UPDATE repository_upload_pushes SET new_oid = '', created_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].*repository_id = 42 AND version = 'v' AND branch = 'main' AND old_oid = '" + tc.old + "'").
				WillReturnResult(sqlmock.NewResult(0, 1))
			require.NoError(t, store.ResolveUploadPush(context.Background(), push, tc.head))
			expectUploadLock(m, types.SensitiveCheckPass)
			m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			m.ExpectRollback()
			w := types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Status: types.UploadApproved, Reviewer: "admin"}, Path: "org/model", Branch: "main"}
			require.ErrorIs(t, store.SetUploadReview(context.Background(), w), errorx.ErrForbidden)
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadPushResolution(t *testing.T) {
	for _, tc := range []struct {
		name, expected string
		late           bool
	}{
		{"confirmed", "new", false},
		{"confirmed after timeout", "", false},
		{"previous writer beat retry", "retry", false},
		{"late duplicate callback", "new", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, types.SensitiveCheckPass)
			rows := sqlmock.NewRows([]string{"repository_id", "model_safety"})
			expected := "NULL"
			if tc.name == "confirmed" {
				rows.AddRow(42, []byte(`{"decision":"review","keywords":["uncensored"]}`))
				expected = "uncensored"
			} else if !tc.late {
				rows.AddRow(42, nil)
			}
			m.ExpectQuery("DELETE FROM repository_upload_pushes WHERE repository_id = 42 AND version = 'v'.*RETURNING repository_id, CASE WHEN new_oid = 'new' AND model_safety->>'version' = version").WillReturnRows(rows)
			// A second resolver that observed the very same reservation
			// must stop here even when Git has since gone A -> B -> A.
			if !tc.late {
				m.ExpectExec("INSERT INTO repository_upload_reviews .*'new'.*'pending'.*" + expected + ".*ON CONFLICT").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectExec("UPDATE .*repositories.*private = TRUE.*sensitive_check_status = 0").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			m.ExpectCommit()
			require.NoError(t, store.ResolveUploadPush(context.Background(), types.UploadPush{RepositoryID: 42, Version: "v", Branch: "main", OldOID: "old", NewOID: tc.expected}, "new"))
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadRebindAfterBranchSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, status, sensitive string
		stale                   bool
	}{
		{"changed head", types.UploadPending, "0", false},
		{"unsafe head", types.UploadRejected, "-1", false},
		{"newer review wins", types.UploadPending, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, types.SensitiveCheckPass)
			m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			rows := int64(1)
			if tc.stale {
				rows = 0
			}
			m.ExpectExec("UPDATE repository_upload_reviews SET version = 'v2', commit_sha = 'actual', status = '" + tc.status + "'.*needs_check = .*check_failures = 0, next_check_at = NULL WHERE repository_id = 42 AND version = 'v1' AND status = 'pending'").WillReturnResult(sqlmock.NewResult(0, rows))
			if tc.stale {
				m.ExpectRollback()
			} else {
				m.ExpectExec("UPDATE .*repositories.*private = TRUE.*pending_publish = FALSE.*sensitive_check_status = " + tc.sensitive).WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectCommit()
			}
			w := types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Version: "v2", Commit: "actual", Status: tc.status}, Path: "org/model", Branch: "main", ExpectedVersion: "v1"}
			err := store.SetUploadReview(context.Background(), w)
			if tc.stale {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestCheckedUploadVersion(t *testing.T) {
	for _, tc := range []struct {
		version, commit string
		current         bool
	}{{"", "", false}, {"v0", "sha", false}, {"v1", "other", false}, {"v1", "sha", true}} {
		store, m := uploadStoreMock(t)
		expectUploadLock(m, types.SensitiveCheckPending)
		m.ExpectQuery("SELECT version,commit_sha .*repository_upload_reviews").WillReturnRows(sqlmock.NewRows([]string{"version", "commit"}).AddRow("v1", "sha"))
		if tc.current {
			m.ExpectExec("UPDATE repository_upload_reviews SET needs_check = FALSE").WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectExec("UPDATE .*repositories.*sensitive_check_status = 1").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		m.ExpectCommit()
		require.NoError(t, store.UpdateCheckedUploadStatus(context.Background(), types.UploadReview{RepositoryID: 42, Version: tc.version, Commit: tc.commit}, types.SensitiveCheckPass))
		require.NoError(t, m.ExpectationsWereMet())
	}
}

func TestUploadBranchSwitchResetsSensitiveCheck(t *testing.T) {
	sqlDB, m, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	defer db.Close()
	locked := Repository{ID: 42, DefaultBranch: "main", SensitiveCheckStatus: types.SensitiveCheckPass}
	input := locked
	input.DefaultBranch = "dev"
	reset := &types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Status: types.UploadPending, Version: "v", Commit: "dev-sha"}, Branch: "main"}
	m.ExpectBegin()
	m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectExec("INSERT INTO repository_upload_pushes .*'refs/heads/dev','','dev-sha'").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("INSERT INTO repository_upload_reviews .*'dev-sha'.*needs_check = TRUE, check_failures = 0, next_check_at = NULL").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	require.NoError(t, db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		return applyUploadReview(ctx, tx, &input, locked, types.RepositoryUpdateOptions{ResetUploadReview: reset})
	}))
	require.True(t, input.Private)
	require.Equal(t, types.SensitiveCheckPending, input.SensitiveCheckStatus)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadPushList(t *testing.T) {
	store, m := uploadStoreMock(t)
	for _, id := range []int64{42, 0} {
		query := "SELECT .* FROM .*repository_upload_pushes.*repository_id = 42"
		if id == 0 {
			query = "WITH due AS .*JOIN repositories r .*r.deleted_at IS NULL.*p.created_at < [(]NOW[(][)] AT TIME ZONE 'UTC'[)] - INTERVAL '5 minutes'.*ORDER BY p.created_at, p.repository_id LIMIT 100 FOR UPDATE OF p SKIP LOCKED.*SET created_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].*RETURNING p.repository_id"
		}
		m.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"repository_id", "version", "branch", "old_oid", "new_oid", "was_public"}).AddRow(42, "v", "main", "old", "new", true))
		pushes, err := store.UploadPushes(context.Background(), id)
		require.NoError(t, err)
		require.Equal(t, []types.UploadPush{{RepositoryID: 42, Version: "v", Branch: "main", OldOID: "old", NewOID: "new", WasPublic: true}}, pushes)
	}
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadMetadataCannotReplaceConfirmedPush(t *testing.T) {
	conn, m, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(conn, pgdialect.New())
	defer db.Close()
	locked := Repository{ID: 42, DefaultBranch: "main", Private: true}
	input := locked
	input.Description = "changed"
	reset := &types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Status: types.UploadPending, Version: "settings", Commit: "older"}, Branch: "main"}
	m.ExpectBegin()
	m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectQuery("SELECT EXISTS .*repository_upload_reviews.*commit_sha <> 'older'").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	m.ExpectRollback()
	err = db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		return applyUploadReview(ctx, tx, &input, locked, types.RepositoryUpdateOptions{ResetUploadReview: reset})
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadUnreservedConfirmationUsesObservedVersion(t *testing.T) {
	for _, tc := range []struct {
		name, observed string
		matches        bool
	}{
		{"same review", "v1", true},
		{"same SHA but newer review", "v1", false},
		{"still absent", "", true},
		{"first review appeared", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, types.SensitiveCheckPass)
			m.ExpectQuery("SELECT NOT EXISTS .*repository_upload_pushes.*COALESCE.*SELECT version FROM repository_upload_reviews.* = '" + tc.observed + "'.*commit_sha <> 'old'").WillReturnRows(sqlmock.NewRows([]string{"recoverable"}).AddRow(tc.matches))
			if tc.matches {
				m.ExpectExec("INSERT INTO repository_upload_reviews .*'new'.*'pending'").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectExec("UPDATE .*repositories.*private = TRUE.*sensitive_check_status = 0").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			m.ExpectCommit()
			push := types.UploadPush{RepositoryID: 42, Version: "v", Branch: "main", OldOID: "old", NewOID: "new", ObservedVersion: &tc.observed}
			require.NoError(t, store.ResolveUploadPush(context.Background(), push, "new"))
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestListPendingModelUploads(t *testing.T) {
	s, m := uploadStoreMock(t)
	m.MatchExpectationsInOrder(false)
	filter := "FROM repository_upload_reviews AS u JOIN repositories AS r ON r.id = u.repository_id.*u.status = 'pending'.*r.repository_type = 'model' AND r.source = 'local'.*r.private AND r.deleted_at IS NULL.*u.commit_sha <> ''.*EXISTS .*FROM models m WHERE m.repository_id = r.id"
	m.ExpectQuery("SELECT count.*" + filter).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(21))
	m.ExpectQuery("SELECT u.repository_id.*" + filter + ".* ORDER BY u.repository_id DESC LIMIT 20 OFFSET 20").WillReturnRows(sqlmock.NewRows([]string{"repository_id", "path", "version", "commit", "sensitive_check_status"}).AddRow(42, "org/model", "v1", "sha", 1))
	items, total, err := s.ListPendingModelUploads(context.Background(), types.UploadReviewPage{Page: 2, Per: 20})
	require.NoError(t, err)
	require.Equal(t, 21, total)
	require.Equal(t, []types.UploadReviewItem{{RepositoryID: 42, Path: "org/model", Version: "v1", Commit: "sha", SensitiveCheckStatus: types.SensitiveCheckPass}}, items)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadSensitiveCheckGate(t *testing.T) {
	approved := &types.UploadReview{Version: "v", Status: types.UploadApproved}
	require.True(t, sensitiveCheckSatisfied(types.SensitiveCheckSkip, approved))
	require.True(t, sensitiveCheckSatisfied(types.SensitiveCheckPass, nil))
	for _, unapproved := range []*types.UploadReview{nil, {}, {Version: "v", Status: types.UploadPending}, {Version: "v", Status: types.UploadRejected}} {
		require.False(t, sensitiveCheckSatisfied(types.SensitiveCheckSkip, unapproved))
	}
	for _, verdict := range []types.SensitiveCheckStatus{types.SensitiveCheckPending, types.SensitiveCheckFail, types.SensitiveCheckException} {
		require.False(t, sensitiveCheckSatisfied(verdict, approved))
	}
}

func TestPendingUploadCheckRemainsRecoverable(t *testing.T) {
	ctx := context.Background()
	store, m := uploadStoreMock(t)
	review := types.UploadReview{RepositoryID: 42, Version: "v1", Commit: "sha"}
	for _, verdict := range []types.SensitiveCheckStatus{types.SensitiveCheckPending, types.SensitiveCheckSkip} {
		expectUploadLock(m, types.SensitiveCheckPending)
		m.ExpectQuery("SELECT version,commit_sha .*repository_upload_reviews").WillReturnRows(sqlmock.NewRows([]string{"version", "commit"}).AddRow("v1", "sha"))
		if verdict == types.SensitiveCheckSkip {
			m.ExpectExec("UPDATE repository_upload_reviews SET needs_check = FALSE").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		m.ExpectExec("UPDATE .*repositories.*sensitive_check_status = ").WillReturnResult(sqlmock.NewResult(0, 1))
		m.ExpectCommit()
		require.NoError(t, store.UpdateCheckedUploadStatus(ctx, review, verdict))
		if verdict == types.SensitiveCheckPending {
			m.ExpectQuery("SELECT .*JOIN repository_upload_reviews u .*u.status IN [(]'pending', 'approved'[)].*repository.sensitive_check_status = 0 OR .*repository.sensitive_check_status = 3 AND .*u.check_failures = 0 OR u.next_check_at <= [(]NOW[(][)] AT TIME ZONE 'UTC'[)].*u.commit_sha <> ''.*LIMIT 100").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
			repos, err := store.PendingUploadChecks(ctx)
			require.NoError(t, err)
			require.Len(t, repos, 1)
			require.EqualValues(t, 42, repos[0].ID)
		}
	}
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadExceptionRetryBudget(t *testing.T) {
	ctx := context.Background()
	review := types.UploadReview{RepositoryID: 42, Version: "v", Commit: "sha", Status: types.UploadPending}
	for _, tc := range []struct {
		name            string
		failures        int
		previous        types.SensitiveCheckStatus
		version, update string
	}{
		{"first", 0, types.SensitiveCheckPending, "v", "needs_check = TRUE, check_failures = check_failures .*next_check_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].* 1 .*INTERVAL '1 minute'"},
		{"second", 1, types.SensitiveCheckPending, "v", "needs_check = TRUE, check_failures = check_failures .*next_check_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].* 5 .*INTERVAL '1 minute'"},
		{"third", 2, types.SensitiveCheckPending, "v", "needs_check = TRUE, check_failures = check_failures .*next_check_at = [(]NOW[(][)] AT TIME ZONE 'UTC'[)].* 15 .*INTERVAL '1 minute'"},
		{"exhausted", 3, types.SensitiveCheckPending, "v", "needs_check = FALSE, next_check_at = NULL"},
		{"confirmed rejection", 0, types.SensitiveCheckFail, "v", ""},
		{"duplicate", 1, types.SensitiveCheckException, "v", ""},
		{"superseded", 0, types.SensitiveCheckPending, "new", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, tc.previous)
			m.ExpectQuery("SELECT version,commit_sha .*check_failures FROM repository_upload_reviews").
				WillReturnRows(sqlmock.NewRows([]string{"version", "commit", "status", "check_failures"}).AddRow(tc.version, "sha", types.UploadPending, tc.failures))
			if tc.update != "" {
				m.ExpectExec("UPDATE repository_upload_reviews SET " + tc.update + " WHERE repository_id = 42").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectExec("UPDATE .*repositories.*sensitive_check_status = 3").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			m.ExpectCommit()
			require.NoError(t, store.UpdateCheckedUploadStatus(ctx, review, types.SensitiveCheckException))
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadExceptionRecoveryResetsBudget(t *testing.T) {
	for _, status := range []types.SensitiveCheckStatus{types.SensitiveCheckPass, types.SensitiveCheckSkip, types.SensitiveCheckFail} {
		t.Run(status.String(), func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, types.SensitiveCheckPending)
			m.ExpectQuery("SELECT version,commit_sha .*check_failures FROM repository_upload_reviews").
				WillReturnRows(sqlmock.NewRows([]string{"version", "commit", "check_failures"}).AddRow("v", "sha", 3))
			m.ExpectExec("UPDATE repository_upload_reviews SET needs_check = FALSE, check_failures = 0, next_check_at = NULL").WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectExec("UPDATE .*repositories.*sensitive_check_status = ").WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectCommit()
			review := types.UploadReview{RepositoryID: 42, Version: "v", Commit: "sha"}
			require.NoError(t, store.UpdateCheckedUploadStatus(context.Background(), review, status))
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadFileExceptionSelection(t *testing.T) {
	conn, m, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(conn, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	db.RegisterModel((*RepositoryTag)(nil))
	store := &repoFileStoreImpl{db: &DB{Operator: Operator{Core: db}, BunDB: db}, uploadCommit: "sha", uploadBranch: "main"}
	m.ExpectQuery("SELECT .*upload_commit.* = 'sha'.*repository_file.branch = 'main'.*repository_file.id > 7 AND .*rfc.status IS NULL OR rfc.status IN [(]0, 3[)]").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(8))
	files, err := store.BatchGetUnchcked(context.Background(), 42, 7, 10)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.EqualValues(t, 8, files[0].ID)
	store.uploadCommit = ""
	m.ExpectQuery("SELECT .*upload_commit.* = ''.*repository_file.id > 7 and .*rfc.status is null or rfc.status = 0").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	files, err = store.BatchGetUnchcked(context.Background(), 42, 7, 10)
	require.NoError(t, err)
	require.Empty(t, files)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadReviewRetryDeferred(t *testing.T) {
	store, m := uploadStoreMock(t)
	m.ExpectQuery("SELECT .*check_failures > 0 AND .*next_check_at IS NULL OR next_check_at > [(]NOW[(][)] AT TIME ZONE 'UTC'[)].* AS retry_deferred FROM repository_upload_reviews").
		WillReturnRows(sqlmock.NewRows([]string{"repository_id", "version", "commit", "status", "retry_deferred"}).AddRow(42, "v1", "sha", types.UploadPending, true))
	review, err := store.GetUploadReview(context.Background(), 42)
	require.NoError(t, err)
	require.True(t, review.RetryDeferred)
	require.NoError(t, m.ExpectationsWereMet())
}

func TestListPendingModelUploadsFilters(t *testing.T) {
	pending := types.SensitiveCheckPending
	failed := types.SensitiveCheckFail
	search := regexp.QuoteMeta(`(r.path ILIKE '%Org\_A\%%' OR r.nickname ILIKE '%Org\_A\%%')`)
	for _, tc := range []struct {
		name   string
		search string
		status *types.SensitiveCheckStatus
		where  string
	}{
		{"name or owner", "  Org_A% ", nil, search},
		{"zero status", "", &pending, "r.sensitive_check_status = 0"},
		{"combined", "Org_A%", &failed, search + ".*r.sensitive_check_status = -1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			m.MatchExpectationsInOrder(false)
			filter := "FROM repository_upload_reviews AS u .*u.status = 'pending'.*r.private AND r.deleted_at IS NULL.*u.commit_sha <> ''.*EXISTS .*FROM models m WHERE m.repository_id = r.id.*" + tc.where + ".*model_safety->>'version' = u.version.*->>'decision' = 'review'"
			m.ExpectQuery("SELECT count.*" + filter).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(11))
			m.ExpectQuery("SELECT u.repository_id, r.path, r.nickname.*" + filter + ".* ORDER BY u.repository_id DESC LIMIT 10 OFFSET 10").WillReturnRows(sqlmock.NewRows([]string{"repository_id", "path", "nickname", "model_safety"}).AddRow(42, "Org_A%/model", "Display", []byte(`{"decision":"review","keywords":["uncensored"]}`)))
			items, total, err := store.ListPendingModelUploads(context.Background(), types.UploadReviewPage{Page: 2, Per: 10, Search: tc.search, SensitiveCheckStatus: tc.status, ModelSafety: "review"})
			require.NoError(t, err)
			require.Equal(t, 11, total)
			require.Len(t, items, 1)
			require.Equal(t, "Display", items[0].Nickname)
			require.Equal(t, []string{"uncensored"}, items[0].ModelSafety.Keywords)
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadSafetyBackfillVersionGuard(t *testing.T) {
	store, m := uploadStoreMock(t)
	m.ExpectQuery("SELECT u.repository_id.*model_safety.*commit_sha <> ''.*IS NULL.*ORDER BY random.*LIMIT 10").WillReturnRows(sqlmock.NewRows([]string{"repository_id", "model_safety"}).AddRow(42, nil))
	items, total, err := store.ListPendingModelUploads(context.Background(), types.UploadReviewPage{ModelSafety: "unknown", ForSafetyBackfill: true, Per: 10})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Nil(t, items[0].ModelSafety)
	m.ExpectBegin()
	m.ExpectQuery("SELECT .* FROM .*repositories.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "path", "default_branch", "private"}).AddRow(42, "org/model", "main", true))
	m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectExec("UPDATE repository_upload_reviews SET model_safety = .*pass.* WHERE repository_id = 42 AND version = 'v' AND commit_sha = 'sha' AND status = 'pending'.*IS DISTINCT FROM version").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectCommit()
	w := types.UploadReviewWrite{FillSafety: true, Path: "org/model", Branch: "main", UploadReview: types.UploadReview{Version: "v", Commit: "sha", RepositoryID: 42, Safety: &types.ModelSafetyResult{Decision: "pass"}}}
	require.NoError(t, store.SetUploadReview(context.Background(), w))
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadSwitchConsumesOnlyLiveIntent(t *testing.T) {
	for _, tc := range []string{"stale", "git failed", "commit failed", "moved", "same"} {
		t.Run(tc, func(t *testing.T) {
			ctx := context.Background()
			store, m := uploadStoreMock(t)
			m.ExpectBegin()
			m.ExpectQuery("SELECT .* FROM .*repositories.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "default_branch", "private"}).AddRow(42, "dev", true))
			rows := int64(1)
			if tc == "stale" {
				rows = 0
			}
			m.ExpectExec("DELETE FROM repository_upload_pushes p .*p.version = 'v'.*p.branch = 'refs/heads/dev'.*p.old_oid = ''.*p.new_oid = 'sha'.*u.version = p.version.*u.status = 'pending'").WillReturnResult(sqlmock.NewResult(0, rows))
			if tc == "moved" {
				m.ExpectExec("UPDATE repository_upload_reviews SET version = .*commit_sha = 'actual'.*model_safety = NULL.*version = 'v'").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectExec("UPDATE .*repositories.*private = TRUE.*sensitive_check_status = 0").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			switch tc {
			case "stale", "git failed":
				m.ExpectRollback()
			case "commit failed":
				m.ExpectCommit().WillReturnError(context.Canceled)
			default:
				m.ExpectCommit()
			}
			called := false
			p := types.UploadPush{RepositoryID: 42, Version: "v", Branch: "refs/heads/dev", NewOID: "sha", ApplyHead: func(context.Context) (string, error) {
				called = true
				if tc == "git failed" {
					return "", context.DeadlineExceeded
				}
				if tc == "moved" {
					return "actual", nil
				}
				return "sha", nil
			}}
			err := store.ResolveUploadPush(ctx, p, "")
			require.Equal(t, tc != "stale", called)
			if tc == "same" || tc == "moved" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestUploadRetargetMissingSwitchBranch(t *testing.T) {
	for _, tc := range []string{"missing branch", "push in progress"} {
		t.Run(tc, func(t *testing.T) {
			conn, m, err := sqlmock.New()
			require.NoError(t, err)
			db := bun.NewDB(conn, pgdialect.New())
			defer db.Close()
			locked := Repository{ID: 42, DefaultBranch: "gone", Private: true}
			input := locked
			input.DefaultBranch = "main"
			reset := &types.UploadReviewWrite{UploadReview: types.UploadReview{RepositoryID: 42, Status: types.UploadPending, Version: "v2", Commit: "main-sha"}, Branch: "gone"}
			blocked := tc == "push in progress"
			rows := int64(1)
			if blocked {
				rows = 0
			}
			m.ExpectBegin()
			m.ExpectExec("DELETE FROM repository_upload_pushes p USING repository_upload_reviews u .*p.repository_id = 42 AND p.branch = 'refs/heads/gone' AND p.old_oid = ''.*u.version = p.version.*u.commit_sha = p.new_oid AND u.status = 'pending'").WillReturnResult(sqlmock.NewResult(0, rows))
			m.ExpectQuery("SELECT EXISTS .*repository_upload_pushes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(blocked))
			if blocked {
				m.ExpectRollback()
			} else {
				m.ExpectExec("INSERT INTO repository_upload_pushes .*'v2','refs/heads/main','','main-sha'").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectExec("INSERT INTO repository_upload_reviews .*'v2','main-sha','pending'").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectCommit()
			}
			err = db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
				return applyUploadReview(ctx, tx, &input, locked, types.RepositoryUpdateOptions{ResetUploadReview: reset})
			})
			if blocked {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			} else {
				require.NoError(t, err)
				require.True(t, input.Private)
				require.Equal(t, types.SensitiveCheckPending, input.SensitiveCheckStatus)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestListPendingModelUploadsWaitsForConfirmedCommit(t *testing.T) {
	store, m := uploadStoreMock(t)
	m.MatchExpectationsInOrder(false)
	// The model row may already exist after a failed initial Git write.
	// Both queries must ignore the empty SHA until a successful push.
	for _, total := range []int{0, 1} {
		rows := sqlmock.NewRows([]string{"repository_id", "version", "commit"})
		if total == 1 {
			rows.AddRow(42, "v2", "confirmed")
		}
		filter := ".*u.status = 'pending'.*u.commit_sha <> ''.*FROM models m"
		m.ExpectQuery("SELECT count" + filter).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(total))
		m.ExpectQuery("SELECT u.repository_id" + filter).WillReturnRows(rows)
		items, count, err := store.ListPendingModelUploads(context.Background(), types.UploadReviewPage{Page: 1, Per: 20})
		require.NoError(t, err)
		require.Equal(t, total, count)
		require.Len(t, items, total)
		if total == 1 {
			require.Equal(t, "confirmed", items[0].Commit)
		}
	}
	require.NoError(t, m.ExpectationsWereMet())
}

func TestUploadFilesIsolateLateResultsOnSameCommit(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	core := bun.NewDB(conn, sqlitedialect.New())
	defer core.Close()
	core.RegisterModel((*RepositoryTag)(nil))
	for _, table := range []any{(*Repository)(nil), (*RepositoryFile)(nil), (*RepositoryFileCheck)(nil)} {
		_, err = core.NewCreateTable().Model(table).Exec(ctx)
		require.NoError(t, err)
	}
	_, err = core.ExecContext(ctx, "CREATE UNIQUE INDEX check_by_file ON repository_file_checks (repo_file_id)")
	require.NoError(t, err)
	_, err = core.NewInsert().Model(&Repository{ID: 42, Path: "org/model", DefaultBranch: "main", RepositoryType: types.ModelRepo}).Exec(ctx)
	require.NoError(t, err)
	db := &DB{Operator: Operator{Core: core}, BunDB: core}
	checks := NewRepoFileCheckStoreWithDB(db)
	start := func(version string) (*repoFileStoreImpl, int64) {
		t.Helper()
		files := &repoFileStoreImpl{db: db, uploadVersion: version, uploadCommit: "sha", uploadBranch: "main"}
		file := RepositoryFile{RepositoryID: 42, UploadCommit: "sha", UploadVersion: version, Branch: "main", CommitSha: "blob", Path: "README.md", FileType: "file"}
		found, err := files.Exists(ctx, file)
		require.NoError(t, err)
		require.False(t, found)
		require.NoError(t, files.Create(ctx, &file))
		pending, err := files.BatchGetUnchcked(ctx, 42, 0, 10)
		require.NoError(t, err)
		require.Len(t, pending, 1)
		require.Equal(t, file.ID, pending[0].ID)
		return files, file.ID
	}
	old, oldID := start("old")
	current, currentID := start("current")
	require.NotEqual(t, oldID, currentID)
	// The newer workflow rejects first, then the old callback writes Pass.
	require.NoError(t, checks.Upsert(ctx, RepositoryFileCheck{RepoFileID: currentID, Status: types.SensitiveCheckFail}))
	require.NoError(t, checks.Upsert(ctx, RepositoryFileCheck{RepoFileID: oldID, Status: types.SensitiveCheckPass}))
	for _, tc := range []struct {
		files    *repoFileStoreImpl
		rejected bool
	}{{current, true}, {old, false}} {
		rejected, err := tc.files.ExistsSensitiveCheckRecord(ctx, 42, "main", types.SensitiveCheckFail)
		require.NoError(t, err)
		require.Equal(t, tc.rejected, rejected)
	}
	// The reverse ordering must not leak an old rejection into the new review.
	require.NoError(t, checks.Upsert(ctx, RepositoryFileCheck{RepoFileID: currentID, Status: types.SensitiveCheckPass}))
	require.NoError(t, checks.Upsert(ctx, RepositoryFileCheck{RepoFileID: oldID, Status: types.SensitiveCheckFail}))
	rejected, err := current.ExistsSensitiveCheckRecord(ctx, 42, "main", types.SensitiveCheckFail)
	require.NoError(t, err)
	require.False(t, rejected)
	forced, err := current.BatchGet(ctx, 42, 0, 10)
	require.NoError(t, err)
	require.Len(t, forced, 1)
	require.Equal(t, currentID, forced[0].ID)
}

func TestApprovedUploadIgnoresLatePending(t *testing.T) {
	for _, status := range []types.SensitiveCheckStatus{types.SensitiveCheckPass, types.SensitiveCheckSkip} {
		store, m := uploadStoreMock(t)
		expectUploadLock(m, status)
		m.ExpectQuery("SELECT version,commit_sha .*repository_upload_reviews").WillReturnRows(sqlmock.NewRows([]string{"version", "commit", "status"}).AddRow("v1", "sha", types.UploadApproved))
		m.ExpectCommit()
		review := types.UploadReview{RepositoryID: 42, Version: "v1", Commit: "sha", Status: types.UploadPending}
		require.NoError(t, store.UpdateCheckedUploadStatus(context.Background(), review, types.SensitiveCheckPending))
		require.NoError(t, m.ExpectationsWereMet())
	}
}

func TestUploadAutomaticAttemptUnderLock(t *testing.T) {
	for _, tc := range []struct {
		name               string
		observed, failures int
		status             types.SensitiveCheckStatus
		deferred, allow    bool
	}{
		{"initial", 0, 0, types.SensitiveCheckPending, false, true},
		{"due", 1, 1, types.SensitiveCheckException, false, true},
		{"interrupted", 2, 2, types.SensitiveCheckPending, true, true},
		{"first run finished before second starts", 1, 2, types.SensitiveCheckException, true, false},
		{"next deadline also elapsed", 1, 2, types.SensitiveCheckException, false, false},
		{"last retry exhausted", 3, 3, types.SensitiveCheckException, true, false},
		{"already passed", 0, 0, types.SensitiveCheckPass, false, false},
		{"already skipped", 0, 0, types.SensitiveCheckSkip, false, false},
		{"already failed", 0, 0, types.SensitiveCheckFail, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, m := uploadStoreMock(t)
			expectUploadLock(m, tc.status)
			m.ExpectQuery("SELECT version,commit_sha .*retry_deferred.*repository_upload_reviews").WillReturnRows(sqlmock.NewRows([]string{"version", "commit", "status", "check_failures", "retry_deferred"}).AddRow("v", "sha", types.UploadPending, tc.failures, tc.deferred))
			if tc.allow {
				m.ExpectExec("UPDATE .*repositories.*sensitive_check_status = 0").WillReturnResult(sqlmock.NewResult(0, 1))
				m.ExpectCommit()
			} else {
				m.ExpectRollback()
			}
			review := types.UploadReview{RepositoryID: 42, Version: "v", Commit: "sha", Status: types.UploadPending, AutomaticAttempt: &tc.observed}
			err := store.UpdateCheckedUploadStatus(context.Background(), review, types.SensitiveCheckPending)
			if tc.allow {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrUploadAttemptStale)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

// Exercise the actual conditional query with a new review at the same SHA.
// An unreserved callback captured v1, read B from Git and lost the race to v2.
func TestUploadConfirmationAfterReturnToSameCommit(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	core := bun.NewDB(conn, sqlitedialect.New())
	defer core.Close()
	for _, q := range []string{
		"CREATE TABLE repository_upload_pushes (repository_id INTEGER)",
		"CREATE TABLE repository_upload_reviews (repository_id INTEGER, version TEXT, commit_sha TEXT)",
		"INSERT INTO repository_upload_reviews VALUES (42,'v1','A')",
	} {
		_, err = core.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	v := "v1"
	push := types.UploadPush{RepositoryID: 42, OldOID: "A", NewOID: "B", ObservedVersion: &v}
	err = core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, tc := range []struct {
			query   string
			allowed bool
		}{
			{"", true},
			{"UPDATE repository_upload_reviews SET commit_sha='B'", false},
			{"UPDATE repository_upload_reviews SET commit_sha='A',version='v2'", false},
			{"UPDATE repository_upload_reviews SET version='v1'", true},
			{"INSERT INTO repository_upload_pushes VALUES (42)", false},
		} {
			if tc.query != "" {
				_, err := tx.ExecContext(ctx, tc.query)
				require.NoError(t, err)
			}
			_, ok, err := confirmUploadWriter(ctx, tx, push, "B")
			require.NoError(t, err)
			require.Equal(t, tc.allowed, ok, tc.query)
		}
		return nil
	})
	require.NoError(t, err)
}
