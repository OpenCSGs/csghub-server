package database

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

// ModerationBaseline is independent of the blob SHA stored on each file.
type ModerationBaseline struct {
	Branch     string
	Revision   string
	Generation int64
}

type ModerationResult struct {
	File    RepositoryFile
	Status  types.SensitiveCheckStatus
	Message string
}

type ModerationSnapshot struct {
	RepoID     int64
	Branch     string
	Revision   string
	Generation int64
	Full       bool
	Removed    []string
	Results    []ModerationResult
}

type RepoModerationStore struct{ db bun.IDB }

func NewRepoModerationStore(db *DB) *RepoModerationStore { return &RepoModerationStore{db.Core} }

var ErrModerationSuperseded = errors.New("repository moderation superseded")

var ErrIncompleteModeration = errors.New("missing or incomplete current file check")

// Claim serializes submissions on the repository before the worker accesses Git.
func (s *RepoModerationStore) Claim(ctx context.Context, id int64, branch string) (ModerationBaseline, error) {
	var b ModerationBaseline
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE repositories SET sensitive_check_status = ? WHERE id = ? AND default_branch = ?", types.SensitiveCheckPending, id, branch)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrModerationSuperseded
		}
		return tx.NewRaw(`INSERT INTO repository_sensitive_check_states (repository_id,generation) VALUES (?,1)
 ON CONFLICT (repository_id) DO UPDATE SET generation = repository_sensitive_check_states.generation + 1
 RETURNING branch, last_checked_sha AS revision, generation`, id).Scan(ctx, &b)
	})
	return b, err
}

// Lock the repository first, matching the submission lock order.
func (s *RepoModerationStore) withCurrent(ctx context.Context, m *ModerationSnapshot, apply func(bun.Tx) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var id int64
		err := tx.NewRaw(`SELECT r.id FROM repositories r JOIN repository_sensitive_check_states s ON s.repository_id=r.id
 WHERE r.id=? AND r.default_branch=? AND s.generation=? FOR UPDATE OF r, s`, m.RepoID, m.Branch, m.Generation).Scan(ctx, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrModerationSuperseded
		}
		if err != nil {
			return err
		}
		return apply(tx)
	})
}

func (s *RepoModerationStore) Abort(ctx context.Context, m *ModerationSnapshot) error {
	return s.withCurrent(ctx, m, func(tx bun.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE repositories SET sensitive_check_status = ? WHERE id = ?", types.SensitiveCheckException, m.RepoID)
		return err
	})
}

func (s *RepoModerationStore) Hide(ctx context.Context, m *ModerationSnapshot) error {
	return s.withCurrent(ctx, m, func(tx bun.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE repositories SET private = TRUE WHERE id = ?", m.RepoID)
		return err
	})
}

func (s *RepoModerationStore) Complete(ctx context.Context, m *ModerationSnapshot) (types.SensitiveCheckStatus, error) {
	status := types.SensitiveCheckException
	err := s.withCurrent(ctx, m, func(tx bun.Tx) error {
		if err := replaceModerationFiles(ctx, tx, m); err != nil {
			return err
		}
		var err error
		status, err = aggregateModeration(ctx, tx, m)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE repository_sensitive_check_states SET branch=?, last_checked_sha=?, generation=generation+1 WHERE repository_id=?`, m.Branch, m.Revision, m.RepoID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE repositories SET sensitive_check_status = ?, private = CASE WHEN ? THEN TRUE ELSE private END WHERE id = ?`, status, status == types.SensitiveCheckFail, m.RepoID)
		return err
	})
	return status, err
}

func replaceModerationFiles(ctx context.Context, tx bun.Tx, m *ModerationSnapshot) error {
	paths := slices.Clone(m.Removed)
	for _, r := range m.Results {
		if r.Status != types.SensitiveCheckFail && r.Status != types.SensitiveCheckPass && r.Status != types.SensitiveCheckSkip {
			return errors.New("incomplete moderation result")
		}
		if !m.Full {
			paths = append(paths, r.File.Path)
		}
	}
	if err := removePreviousFiles(ctx, tx, m, paths); err != nil {
		return err
	}
	for batch := range slices.Chunk(m.Results, 500) {
		files := make([]RepositoryFile, len(batch))
		for i, r := range batch {
			files[i] = r.File
			files[i].RepositoryID = m.RepoID
			files[i].Branch = m.Branch
		}
		if _, err := tx.NewInsert().Model(&files).Returning("id").Exec(ctx); err != nil {
			return err
		}
		checks := make([]RepositoryFileCheck, len(batch))
		for i, r := range batch {
			if files[i].ID == 0 {
				return errors.New("missing repository file id")
			}
			checks[i] = RepositoryFileCheck{RepoFileID: files[i].ID, Status: r.Status, Message: r.Message}
		}
		if _, err := tx.NewInsert().Model(&checks).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func aggregateModeration(ctx context.Context, tx bun.Tx, m *ModerationSnapshot) (types.SensitiveCheckStatus, error) {
	var statuses []int
	err := tx.NewRaw(`SELECT DISTINCT COALESCE(c.status,0) FROM repository_files f
 LEFT JOIN repository_file_checks c ON c.repo_file_id = f.id
 WHERE f.repository_id = ? AND f.branch = ?`, m.RepoID, m.Branch).Scan(ctx, &statuses)
	if err != nil {
		return types.SensitiveCheckException, err
	}
	status := types.SensitiveCheckPass
	for _, v := range statuses {
		switch types.SensitiveCheckStatus(v) {
		case types.SensitiveCheckFail:
			status = types.SensitiveCheckFail
		case types.SensitiveCheckPass, types.SensitiveCheckSkip:
		default:
			return types.SensitiveCheckException, ErrIncompleteModeration
		}
	}
	return status, nil
}

// A full snapshot replaces all previous branches. Incremental runs retain unchanged IDs.
func removePreviousFiles(ctx context.Context, tx bun.Tx, m *ModerationSnapshot, paths []string) error {
	query := tx.NewSelect().Table("repository_files").Column("id").Where("repository_id = ?", m.RepoID)
	if !m.Full {
		if len(paths) == 0 {
			return nil
		}
		query.Where("branch = ? AND path IN (?)", m.Branch, bun.In(paths))
	}
	var ids []int64
	if err := query.For("UPDATE").Scan(ctx, &ids); err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 500) {
		if _, err := tx.ExecContext(ctx, "DELETE FROM repository_file_checks WHERE repo_file_id IN (?)", bun.In(batch)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM repository_files WHERE id IN (?)", bun.In(batch)); err != nil {
			return err
		}
	}
	return nil
}

// A whitelist decision supersedes running scans but does not advance the checked revision.
func (s *RepoModerationStore) skip(ctx context.Context, repoID int64) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE repositories SET sensitive_check_status = ? WHERE id = ?", types.SensitiveCheckSkip, repoID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE repository_sensitive_check_states SET generation = generation + 1 WHERE repository_id = ?", repoID)
		return err
	})
}
