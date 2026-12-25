package database

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func ensureNoUploadPush(ctx context.Context, tx bun.Tx, id int64) error {
	exists, err := tx.NewSelect().Table("repository_upload_pushes").Where("repository_id = ?", id).Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return errorx.ErrForbiddenMsg("model push in progress")
	}
	return nil
}

// ReserveUploadPush serializes writers before Git updates refs. The existing decision
// and sensitive check stay intact until post-receive confirms the actual commit.
func (s *repoStoreImpl) ReserveUploadPush(ctx context.Context, w types.UploadReviewWrite, oldOID string) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Where("id = ?", w.RepositoryID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if !matchesUpload(repo, w) || w.Commit == "" || w.Version == "" || oldOID == "" {
			return errorx.ErrForbiddenMsg("model changed before push")
		}
		// A timeout allows another attempt from the same Git base only. Either
		// writer may win Git's ref comparison, so keep the publication guard.
		result, err := tx.ExecContext(ctx, `INSERT INTO repository_upload_pushes AS p (repository_id,version,branch,old_oid,new_oid,was_public,was_pending,model_safety)
 VALUES (?,?,?,?,?,?,?,?) ON CONFLICT (repository_id) DO UPDATE SET
 version = EXCLUDED.version, new_oid = EXCLUDED.new_oid, model_safety = EXCLUDED.model_safety, created_at = (NOW() AT TIME ZONE 'UTC')
 WHERE p.branch = EXCLUDED.branch AND p.old_oid = EXCLUDED.old_oid
 AND (p.new_oid = '' OR p.created_at < (NOW() AT TIME ZONE 'UTC') - INTERVAL '5 minutes')`, repo.ID, w.Version, w.Branch, oldOID, w.Commit, !repo.Private, repo.PendingPublish, safetySnapshot(w.UploadReview))
		if err != nil {
			return err
		}
		if err := assertAffectedOneRow(result, nil); err != nil {
			return errorx.ErrForbiddenMsg("model push in progress")
		}
		_, err = tx.NewUpdate().Model(&repo).Set("private = TRUE").Set("pending_publish = FALSE").WherePK().Exec(ctx)
		return err
	})
}

// An ID of zero selects abandoned reservations for the periodic recovery job.
func (s *repoStoreImpl) UploadPushes(ctx context.Context, id int64) ([]types.UploadPush, error) {
	var pushes []types.UploadPush
	if id != 0 {
		err := s.db.Core.NewSelect().Table("repository_upload_pushes").
			Column("repository_id", "version", "branch", "old_oid", "new_oid", "was_public").
			Where("repository_id = ?", id).Scan(ctx, &pushes)
		return pushes, err
	}
	// Claim and rotate before contacting Git. Even a crash or a permanently
	// missing ref leaves the next batch eligible, without opening publication.
	err := s.db.Core.NewRaw(`WITH due AS (
 SELECT p.repository_id FROM repository_upload_pushes p
 JOIN repositories r ON r.id = p.repository_id AND r.deleted_at IS NULL
 WHERE p.created_at < (NOW() AT TIME ZONE 'UTC') - INTERVAL '5 minutes'
 ORDER BY p.created_at, p.repository_id LIMIT 100 FOR UPDATE OF p SKIP LOCKED
)
UPDATE repository_upload_pushes p SET created_at = (NOW() AT TIME ZONE 'UTC')
 FROM due WHERE p.repository_id = due.repository_id
 RETURNING p.repository_id, p.version, p.branch, p.old_oid, p.new_oid, p.was_public`).Scan(ctx, &pushes)
	return pushes, err
}

func (s *repoStoreImpl) ResolveUploadPush(ctx context.Context, push types.UploadPush, head string) error {
	if push.OldOID == "" {
		return s.finishBranchSwitch(ctx, push)
	}
	if head == push.OldOID || (head == "" && strings.Trim(push.OldOID, "0") == "") {
		// An unchanged ref cannot distinguish failure from a slow Git write.
		// Clear the expected winner to allow retries and rotate this check to
		// the back of the queue, without releasing the publication guard.
		_, err := s.db.Core.ExecContext(ctx, `UPDATE repository_upload_pushes SET new_oid = '', created_at = (NOW() AT TIME ZONE 'UTC')
 WHERE repository_id = ? AND version = ? AND branch = ? AND old_oid = ?`, push.RepositoryID, push.Version, push.Branch, push.OldOID)
		return err
	}
	if head == "" {
		return errors.New("missing model default branch")
	}
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Where("id = ?", push.RepositoryID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if repo.DefaultBranch != push.Branch {
			return errorx.ErrForbiddenMsg("model default branch changed during push")
		}
		safety, current, err := confirmUploadWriter(ctx, tx, push, head)
		if err != nil || !current {
			return err
		}
		review := types.UploadReview{RepositoryID: repo.ID, Version: push.Version, Commit: head, Status: types.UploadPending, Safety: safety}
		if err := savePendingUpload(ctx, tx, review); err != nil {
			return err
		}
		_, err = tx.NewUpdate().Model(&repo).Set("private = TRUE").Set("pending_publish = FALSE").Set("sensitive_check_status = ?", types.SensitiveCheckPending).WherePK().Exec(ctx)
		return err
	})
}

func (s *repoStoreImpl) PendingUploadChecks(ctx context.Context) ([]Repository, error) {
	var repos []Repository
	err := s.db.Core.NewSelect().Model(&repos).Join("JOIN repository_upload_reviews u ON u.repository_id = repository.id").
		// A pre-upgrade callback or an interrupted rescan can leave even
		// an approved review without a completed sensitive check.
		Where("u.status IN (?, ?)", types.UploadPending, types.UploadApproved).
		// Pre-upgrade exceptions have no recorded attempts. After the last
		// automatic retry the deadline is NULL and only explicit checks can run.
		Where(`repository.sensitive_check_status = ? OR
 (repository.sensitive_check_status = ? AND (u.check_failures = 0 OR u.next_check_at <= (NOW() AT TIME ZONE 'UTC')))`,
			types.SensitiveCheckPending, types.SensitiveCheckException).
		// Include interrupted checks from older workers that cleared needs_check
		// at startup. A submission without a commit cannot yet be checked.
		Where("u.commit_sha <> ''").
		Where("NOT EXISTS (SELECT 1 FROM repository_upload_pushes p WHERE p.repository_id = repository.id AND p.old_oid = '')").
		// Running workflows retain their retry flag. Sample so a long-running
		// first page cannot starve other pending uploads.
		OrderExpr("random()").Limit(100).Scan(ctx)
	return repos, err
}

// ErrUploadAttemptStale stops an obsolete automatic check before processing files.
var ErrUploadAttemptStale = errors.New("automatic upload check no longer due")

// Serialize with upload replacement. A job started before the first review may
// write only while the repository still has no upload record.
func (s *repoStoreImpl) UpdateCheckedUploadStatus(ctx context.Context, review types.UploadReview, status types.SensitiveCheckStatus) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Where("id = ?", review.RepositoryID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		var current types.UploadReview
		err := tx.NewRaw(`SELECT version,commit_sha AS "commit",status,`+uploadRetryDeferredSQL+`,check_failures FROM repository_upload_reviews WHERE repository_id = ?`, repo.ID).Scan(ctx, &current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		same := current.Version == review.Version && current.Commit == review.Commit
		// The first activity claims this round by writing Pending in this
		// transaction. A workflow ID serializes live runs, not completed ones.
		if review.AutomaticAttempt != nil && (status == types.SensitiveCheckPending || status == types.SensitiveCheckSkip) {
			if !same || !current.CanStartAutomaticCheck(repo.SensitiveCheckStatus) || current.CheckFailures != *review.AutomaticAttempt {
				return ErrUploadAttemptStale
			}
		}
		if !same {
			return nil
		}
		// A replayed activity must not undo a completed approval. A
		// subsequent negative verdict still takes effect and forces privacy.
		if current.Status == types.UploadApproved && status == types.SensitiveCheckPending && repo.SensitiveCheckStatus.AllowsUploadReview() {
			return nil
		}
		// A file can already have failed even when persisting its check record
		// failed. A late aggregate result cannot clear a confirmed rejection.
		if current.Status == types.UploadPending && repo.SensitiveCheckStatus == types.SensitiveCheckFail {
			return nil
		}
		if current.Version != "" && status != types.SensitiveCheckPending {
			// An activity may be delivered again after its transaction committed.
			// A new run always records Pending before it checks any files.
			if status == types.SensitiveCheckException && repo.SensitiveCheckStatus == status {
				return nil
			}
			if err := recordUploadCheckResult(ctx, tx, repo.ID, status, current.CheckFailures); err != nil {
				return err
			}
		}
		q := tx.NewUpdate().Model(&repo).Set("sensitive_check_status = ?", status)
		if status == types.SensitiveCheckFail {
			q.Set("private = TRUE")
		}
		_, err = q.WherePK().Exec(ctx)
		return err
	})
}

// recordUploadCheckResult runs under the repository lock. Use the database
// clock for both scheduling and due-time selection across workers.
func recordUploadCheckResult(ctx context.Context, tx bun.Tx, id int64, status types.SensitiveCheckStatus, failures int) error {
	if status != types.SensitiveCheckException {
		_, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews
 SET needs_check = FALSE, check_failures = 0, next_check_at = NULL WHERE repository_id = ?`, id)
		return err
	}
	minutes := [...]int{1, 5, 15}
	if failures >= len(minutes) {
		_, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews
 SET needs_check = FALSE, next_check_at = NULL WHERE repository_id = ?`, id)
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews
 SET needs_check = TRUE, check_failures = check_failures + 1,
 next_check_at = (NOW() AT TIME ZONE 'UTC') + ? * INTERVAL '1 minute' WHERE repository_id = ?`, minutes[failures], id)
	return err
}

// The repository row is locked. Never reinterpret a consumed reservation
// as a push that had no reservation: its Git base may have recurred.
func confirmUploadWriter(ctx context.Context, tx bun.Tx, push types.UploadPush, head string) (*types.ModelSafetyResult, bool, error) {
	if push.ObservedVersion != nil {
		if head != push.NewOID {
			return nil, false, nil
		}
		var current bool
		err := tx.NewRaw(`SELECT NOT EXISTS (SELECT 1 FROM repository_upload_pushes WHERE repository_id = ?)
 AND COALESCE((SELECT version FROM repository_upload_reviews WHERE repository_id = ?), '') = ?
 AND NOT EXISTS (SELECT 1 FROM repository_upload_reviews WHERE repository_id = ? AND commit_sha <> '' AND commit_sha <> ?)`,
			push.RepositoryID, push.RepositoryID, *push.ObservedVersion, push.RepositoryID, push.OldOID).Scan(ctx, &current)
		return nil, current, err
	}
	var reservation struct {
		RepositoryID int64
		Safety       *types.ModelSafetyResult `bun:"model_safety,type:jsonb"`
	}
	err := tx.NewRaw(`DELETE FROM repository_upload_pushes WHERE repository_id = ? AND version = ? AND branch = ? AND old_oid = ? RETURNING repository_id,
 CASE WHEN new_oid = ? AND model_safety->>'version' = version THEN model_safety->'result' END AS model_safety`,
		push.RepositoryID, push.Version, push.Branch, push.OldOID, head).Scan(ctx, &reservation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return reservation.Safety, err == nil, err
}

// A full ref and an empty old OID distinguish a switch from a Git push.
// The same primary key excludes concurrent reservations in either direction.
func reserveBranchSwitch(ctx context.Context, tx bun.Tx, repo *Repository, reset types.UploadReview) error {
	if repo.DefaultBranch == "" || reset.Commit == "" {
		return errorx.ErrForbiddenMsg("missing target branch or commit")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO repository_upload_pushes
 (repository_id,version,branch,old_oid,new_oid,was_public,was_pending)
 VALUES (?,?,?,'',?,FALSE,FALSE)`, repo.ID, reset.Version, "refs/heads/"+repo.DefaultBranch, reset.Commit)
	return err
}

// The private gate is already committed. Consume the matching intent before
// touching Git so a delayed replay cannot switch a newer review's HEAD.
// Deletion rolls back on error, including a lost response from Git.
func (s *repoStoreImpl) finishBranchSwitch(ctx context.Context, push types.UploadPush) error {
	if push.ApplyHead == nil || push.Version == "" || push.NewOID == "" {
		return errors.New("incomplete default branch switch")
	}
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Where("id = ?", push.RepositoryID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if !repo.Private || "refs/heads/"+repo.DefaultBranch != push.Branch {
			return errorx.ErrForbiddenMsg("model branch switch superseded")
		}
		if err := consumeBranchSwitch(ctx, tx, push); err != nil {
			return err
		}
		sha, err := push.ApplyHead(ctx)
		if err != nil {
			return err
		}
		if sha == "" {
			return errors.New("missing default branch head after switch")
		}
		if sha == push.NewOID {
			return nil
		}
		// A ref update can race the scan while the branch is still non-default.
		return rebindPendingUpload(ctx, tx, &repo, types.UploadReviewWrite{ExpectedVersion: push.Version, UploadReview: types.UploadReview{RepositoryID: repo.ID, Version: uuid.NewString(), Commit: sha, Status: types.UploadPending}})
	})
}

func consumeBranchSwitch(ctx context.Context, tx bun.Tx, push types.UploadPush) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM repository_upload_pushes p
 WHERE p.repository_id = ? AND p.version = ? AND p.branch = ? AND p.old_oid = '' AND p.new_oid = ?
 AND EXISTS (SELECT 1 FROM repository_upload_reviews u WHERE u.repository_id = p.repository_id
 AND u.version = p.version AND u.commit_sha = p.new_oid AND u.status = 'pending')`, push.RepositoryID, push.Version, push.Branch, push.NewOID)
	return assertAffectedOneRow(res, err)
}
