package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const uploadRetryDeferredSQL = `(check_failures > 0 AND (next_check_at IS NULL OR next_check_at > (NOW() AT TIME ZONE 'UTC'))) AS retry_deferred`

func (s *repoStoreImpl) GetUploadReview(ctx context.Context, repoID int64) (*types.UploadReview, error) {
	var review types.UploadReview
	err := s.db.Core.NewRaw(`SELECT repository_id, version, commit_sha AS "commit", status, reviewer,check_failures,
 `+uploadRetryDeferredSQL+`
 FROM repository_upload_reviews WHERE repository_id = ?`, repoID).Scan(ctx, &review)
	if err != nil {
		return nil, err
	}
	return &review, nil
}

// Older writers can replace a version without clearing the new column.
const currentUploadSafety = `CASE WHEN u.model_safety->>'version' = u.version THEN u.model_safety->'result' END`

func safetySnapshot(review types.UploadReview) any {
	if review.Safety == nil {
		return nil
	}
	// The wire result contains only strings and a string slice.
	data, _ := json.Marshal(struct {
		Version string                   `json:"version"`
		Result  *types.ModelSafetyResult `json:"result"`
	}{review.Version, review.Safety})
	return string(data)
}

// All writers take the repository lock first, including explicit publication.
func (s *repoStoreImpl) SetUploadReview(ctx context.Context, write types.UploadReviewWrite) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var repo Repository
		if err := tx.NewSelect().Model(&repo).Where("id = ?", write.RepositoryID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if !matchesUpload(repo, write) {
			return errorx.ErrForbiddenMsg("repository changed during review")
		}
		if err := ensureNoUploadPush(ctx, tx, repo.ID); err != nil {
			return err
		}
		if write.FillSafety {
			if write.Safety == nil || write.Commit == "" || !repo.Private {
				return errorx.ErrForbiddenMsg("invalid upload safety snapshot")
			}
			_, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews SET model_safety = ?
 WHERE repository_id = ? AND version = ? AND commit_sha = ? AND status = 'pending'
 AND (model_safety->>'version') IS DISTINCT FROM version`, safetySnapshot(write.UploadReview), repo.ID, write.Version, write.Commit)
			return err
		}
		if write.ExpectedVersion != "" {
			return rebindPendingUpload(ctx, tx, &repo, write)
		}
		if write.Status == types.UploadApproved && !repo.SensitiveCheckStatus.AllowsUploadReview() {
			return errorx.ErrForbiddenMsg("sensitive check has not passed")
		}
		if write.Status != types.UploadApproved && write.Status != types.UploadRejected || write.Reviewer == "" || !repo.Private {
			return errorx.ErrForbiddenMsg("invalid upload review decision")
		}
		result, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews SET status = ?, reviewer = ?, commit_sha = ?
 WHERE repository_id = ? AND version = ? AND status = ? AND (commit_sha = ? OR commit_sha = '')`,
			write.Status, write.Reviewer, write.Commit, repo.ID, write.Version, types.UploadPending, write.Commit)
		if err != nil {
			return err
		}
		if err := assertAffectedOneRow(result, nil); err != nil {
			return errorx.ErrForbiddenMsg("upload is no longer pending at this version")
		}
		return nil
	})
}

// A switch can race a push that was still targeting a non-default branch.
// Replace only the observed pending version. A scan can never grant approval.
func rebindPendingUpload(ctx context.Context, tx bun.Tx, repo *Repository, w types.UploadReviewWrite) error {
	if w.Commit == "" || w.Version == "" || w.Version == w.ExpectedVersion || (w.Status != types.UploadPending && w.Status != types.UploadRejected) {
		return errorx.ErrForbiddenMsg("invalid model review replacement")
	}
	pending := w.Status == types.UploadPending
	result, err := tx.ExecContext(ctx, `UPDATE repository_upload_reviews SET version = ?, commit_sha = ?, status = ?, reviewer = '', needs_check = ?, model_safety = ?,
 check_failures = 0, next_check_at = NULL
 WHERE repository_id = ? AND version = ? AND status = ?`, w.Version, w.Commit, w.Status, pending, safetySnapshot(w.UploadReview), repo.ID, w.ExpectedVersion, types.UploadPending)
	if err != nil {
		return err
	}
	if err := assertAffectedOneRow(result, nil); err != nil {
		return errorx.ErrForbiddenMsg("upload is no longer pending at this version")
	}
	status := types.SensitiveCheckPending
	if !pending {
		status = types.SensitiveCheckFail
	}
	_, err = tx.NewUpdate().Model(repo).Set("private = TRUE").Set("pending_publish = FALSE").Set("sensitive_check_status = ?", status).WherePK().Exec(ctx)
	return err
}

func matchesUpload(repo Repository, write types.UploadReviewWrite) bool {
	return repo.ID == write.RepositoryID && repo.Path == write.Path && repo.Description == write.Description && repo.DefaultBranch == write.Branch
}

func savePendingUpload(ctx context.Context, tx bun.Tx, review types.UploadReview) error {
	if review.Version == "" || review.Status != types.UploadPending {
		return errors.New("invalid pending upload")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO repository_upload_reviews (repository_id,version,commit_sha,status,needs_check,model_safety)
 VALUES (?,?,?,?,?,?) ON CONFLICT (repository_id) DO UPDATE SET
 version = EXCLUDED.version, commit_sha = COALESCE(NULLIF(EXCLUDED.commit_sha,''),repository_upload_reviews.commit_sha),
 model_safety = CASE WHEN EXCLUDED.commit_sha <> '' OR repository_upload_reviews.commit_sha = '' THEN EXCLUDED.model_safety END,
 status = EXCLUDED.status, reviewer = '', needs_check = TRUE, check_failures = 0, next_check_at = NULL`, review.RepositoryID, review.Version, review.Commit, review.Status, review.Commit != "", safetySnapshot(review))
	return err
}

// Only a versioned approval can carry a whitelist exemption through the row lock.
// applyUploadReview verifies that exact approval before the transaction commits.
func sensitiveCheckSatisfied(status types.SensitiveCheckStatus, approval *types.UploadReview) bool {
	if approval != nil && approval.Version != "" && approval.Status == types.UploadApproved {
		return status.AllowsUploadReview()
	}
	return status == types.SensitiveCheckPass
}

func applyUploadReview(ctx context.Context, tx bun.Tx, input *Repository, locked Repository, settings types.RepositoryUpdateOptions) error {
	// Establish the guard from the locked identity even for callers without options.
	localModel := config.Edition == "saas" && locked.RepositoryType == types.ModelRepo && locked.Source == types.LocalSource
	if localModel {
		if input.RepositoryType != locked.RepositoryType || input.Source != locked.Source {
			return errorx.ErrForbiddenMsg("model identity changed during settings update")
		}
		if settings.Private != nil && !*settings.Private && settings.ApprovedUpload == nil {
			// Without live approval only a legacy repository with no review may publish.
			settings.ApprovedUpload = &types.UploadReview{RepositoryID: locked.ID}
		}
	}
	if (localModel || settings.GuardUpload) && settings.ResetUploadReview == nil && (input.Path != locked.Path || input.Description != locked.Description || input.DefaultBranch != locked.DefaultBranch) {
		if settings.GuardUpload || settings.Private != nil || settings.ApprovedUpload != nil || input.DefaultBranch != locked.DefaultBranch {
			return errorx.ErrForbiddenMsg("repository changed since model settings were loaded")
		}
		// Internal transfers of legacy models predate upload review. Under
		// the repository lock, prove there is no decision or pending writer
		// that a stale snapshot could carry over to different metadata.
		if err := ensureNoUploadPush(ctx, tx, locked.ID); err != nil {
			return err
		}
		return ensureNoUploadReview(ctx, tx, locked.ID)
	}
	if err := guardUploadWriters(ctx, tx, input, locked, settings); err != nil {
		return err
	}
	if reset := settings.ResetUploadReview; reset != nil {
		if !matchesUpload(locked, *reset) || settings.Private != nil && !*settings.Private {
			return errorx.ErrForbiddenMsg("upload requires a new review")
		}
		// A push can finish between the Git read for a metadata edit and this
		// lock. Do not overwrite its confirmed commit with the earlier observation.
		if input.DefaultBranch == locked.DefaultBranch {
			stale, err := tx.NewSelect().Table("repository_upload_reviews").Where("repository_id = ? AND commit_sha <> '' AND commit_sha <> ?", locked.ID, reset.Commit).Exists(ctx)
			if err != nil {
				return err
			}
			if stale {
				return errorx.ErrForbiddenMsg("model commit changed during settings update")
			}
		} else {
			if err := reserveBranchSwitch(ctx, tx, input, reset.UploadReview); err != nil {
				return err
			}
		}
		input.Private = true
		input.PendingPublish = false
		input.SensitiveCheckStatus = types.SensitiveCheckPending
		return savePendingUpload(ctx, tx, reset.UploadReview)
	}
	return verifyUploadApproval(ctx, tx, input, locked, settings.ApprovedUpload)
}

func verifyUploadApproval(ctx context.Context, tx bun.Tx, input *Repository, locked Repository, approved *types.UploadReview) error {
	if approved == nil {
		return nil
	}
	if approved.RepositoryID != locked.ID || input.Path != locked.Path || input.Description != locked.Description || input.DefaultBranch != locked.DefaultBranch {
		return errorx.ErrForbiddenMsg("repository changed since review")
	}
	if approved.Version != "" && (approved.Commit == "" || approved.Status != types.UploadApproved || !locked.SensitiveCheckStatus.AllowsUploadReview()) {
		return errorx.ErrForbiddenMsg("model upload has not passed review")
	}
	if approved.Version != "" && input.PendingPublish {
		return errorx.ErrForbiddenMsg("cannot defer publication of a reviewed upload")
	}
	if approved.Version == "" {
		return ensureNoUploadReview(ctx, tx, locked.ID)
	}
	ok, err := tx.NewSelect().Table("repository_upload_reviews").
		Where("repository_id = ? AND version = ? AND status = ? AND commit_sha = ?", locked.ID, approved.Version, types.UploadApproved, approved.Commit).Exists(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return errorx.ErrForbiddenMsg("upload review is no longer current")
	}
	return nil
}

func (s *repoStoreImpl) ListPendingModelUploads(ctx context.Context, page types.UploadReviewPage) ([]types.UploadReviewItem, int, error) {
	var items []types.UploadReviewItem
	query := s.db.Core.NewSelect().TableExpr("repository_upload_reviews AS u").
		ColumnExpr(`u.repository_id, r.path, r.nickname, u.version, u.commit_sha AS "commit", r.sensitive_check_status`).
		ColumnExpr(currentUploadSafety+" AS model_safety").
		Join("JOIN repositories AS r ON r.id = u.repository_id").
		Where("u.status = ?", types.UploadPending).
		Where("r.repository_type = ? AND r.source = ?", types.ModelRepo, types.LocalSource).
		Where("r.private AND r.deleted_at IS NULL").
		Where("u.commit_sha <> ''").
		Where("EXISTS (SELECT 1 FROM models m WHERE m.repository_id = r.id)")
	if search := strings.TrimSpace(page.Search); search != "" {
		// The path includes both the owner and repository name.
		pattern := "%" + escapeLikePattern(search) + "%"
		query.Where("(r.path ILIKE ? OR r.nickname ILIKE ?)", pattern, pattern)
	}
	if page.SensitiveCheckStatus != nil {
		query.Where("r.sensitive_check_status = ?", *page.SensitiveCheckStatus)
	}
	switch page.ModelSafety {
	case "unknown":
		query.Where("(" + currentUploadSafety + ") IS NULL")
	case "":
	default:
		query.Where("("+currentUploadSafety+")->>'decision' = ?", page.ModelSafety)
	}
	if page.ForSafetyBackfill {
		// Rotate the sample so one unavailable Git repository cannot starve the backlog.
		err := query.OrderExpr("random()").Limit(page.Per).Scan(ctx, &items)
		return items, len(items), err
	}
	total, err := query.OrderExpr("u.repository_id DESC").Limit(page.Per).Offset((page.Page-1)*page.Per).
		ScanAndCount(ctx, &items)
	return items, total, err
}

func ensureNoUploadReview(ctx context.Context, tx bun.Tx, id int64) error {
	exists, err := tx.NewSelect().Table("repository_upload_reviews").Where("repository_id = ?", id).Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return errorx.ErrForbiddenMsg("upload requires review")
	}
	return nil
}

func guardUploadWriters(ctx context.Context, tx bun.Tx, input *Repository, locked Repository, settings types.RepositoryUpdateOptions) error {
	// A scanned replacement can recover a switch whose target disappeared.
	// Keep the repository lock through replacement so an old worker cannot
	// move HEAD. A normal push or a mismatched intent still blocks the edit.
	if settings.ResetUploadReview != nil && locked.Private && input.DefaultBranch != locked.DefaultBranch {
		_, err := tx.ExecContext(ctx, `DELETE FROM repository_upload_pushes p
 USING repository_upload_reviews u
 WHERE p.repository_id = ? AND p.branch = ? AND p.old_oid = ''
 AND u.repository_id = p.repository_id AND u.version = p.version
 AND u.commit_sha = p.new_oid AND u.status = 'pending'`, locked.ID, "refs/heads/"+locked.DefaultBranch)
		if err != nil {
			return err
		}
	}
	// A retry may already see the new branch in SQL while Git still points
	// at the old one. Keep XNet disabled until the switch intent is gone.
	if settings.ResetUploadReview != nil || settings.ApprovedUpload != nil || settings.GuardUpload && (settings.Private != nil || settings.ModelXnetEnable != nil) {
		if err := ensureNoUploadPush(ctx, tx, locked.ID); err != nil {
			return err
		}
	}
	return nil
}

// prepareUpload runs under the mirror, repository and task locks. A nonempty
// result requests a commit before Git and identifies the only valid retry.
func (p MirrorPublication) prepareUpload(ctx context.Context, tx bun.Tx, repo *Repository, prepared string) (string, error) {
	if config.Edition != "saas" || repo.RepositoryType != types.ModelRepo || repo.Source != types.LocalSource {
		if prepared != "" {
			return "", errors.New("model identity changed before mirror publication")
		}
		return "", nil
	}
	if prepared == "" {
		if err := ensureNoUploadPush(ctx, tx, repo.ID); err != nil {
			return "", err
		}
	}
	var review struct{ Version, CommitSHA, Status string }
	err := tx.NewRaw(`SELECT version, commit_sha, status FROM repository_upload_reviews WHERE repository_id = ?`, repo.ID).Scan(ctx, &review)
	if errors.Is(err, sql.ErrNoRows) && prepared == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if prepared != "" {
		if !repo.Private || review.Version != prepared || review.Status != types.UploadPending {
			return "", errors.New("model review changed before mirror publication")
		}
		return "", consumeBranchSwitch(ctx, tx, types.UploadPush{
			RepositoryID: repo.ID, Version: prepared,
			Branch: "refs/heads/" + repo.DefaultBranch, NewOID: review.CommitSHA,
		})
	}
	if review.CommitSHA == p.Commit && repo.DefaultBranch == p.Branch {
		return "", nil
	}
	if review.CommitSHA == "" {
		// A failed initial upload may have no branch to restore. The private
		// gate already exists. Commit its first SHA only with Git publication.
		if !repo.Private || review.Status != types.UploadPending {
			return "", errors.New("unconfirmed model must be private and pending")
		}
		_, err := resetMirroredUpload(ctx, tx, repo, p.Commit)
		return "", err
	}
	// Reserve the confirmed branch even when only its tip changes. If Git
	// succeeds but the final transaction rolls back, recovery must re-read
	// that tip independently of any late verdict for the old SHA.
	version, err := resetMirroredUpload(ctx, tx, repo, review.CommitSHA)
	if err != nil {
		return "", err
	}
	return version, reserveBranchSwitch(ctx, tx, repo, types.UploadReview{Version: version, Commit: review.CommitSHA})
}

func resetMirroredUpload(ctx context.Context, tx bun.Tx, repo *Repository, commit string) (string, error) {
	review := types.UploadReview{RepositoryID: repo.ID, Version: uuid.NewString(), Commit: commit, Status: types.UploadPending}
	if err := savePendingUpload(ctx, tx, review); err != nil {
		return "", err
	}
	result, err := tx.NewUpdate().Model(repo).Set("private = TRUE").Set("pending_publish = FALSE").
		Set("sensitive_check_status = ?", types.SensitiveCheckPending).WherePK().Exec(ctx)
	return review.Version, assertAffectedOneRow(result, err)
}
