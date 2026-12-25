package database

import (
	"context"
	"log/slog"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

type RepositoryFile struct {
	UploadVersion   string      `bun:",nullzero"`
	UploadCommit    string      `bun:",nullzero"`
	ID              int64       `bun:",pk,autoincrement" `
	RepositoryID    int64       `bun:",notnull" `
	Path            string      `bun:",notnull" `
	FileType        string      `bun:",notnull" `
	Size            int64       `bun:",nullzero" `
	LastModify      time.Time   `bun:",nullzero" `
	CommitSha       string      `bun:",nullzero" `
	LfsRelativePath string      `bun:",nullzero" `
	Branch          string      `bun:",nullzero" `
	Repository      *Repository `bun:"rel:belongs-to,join:repository_id=id"`
}

type repoFileStoreImpl struct {
	uploadVersion string
	uploadCommit  string
	uploadBranch  string
	db            *DB
}

type RepoFileStore interface {
	Create(ctx context.Context, file *RepositoryFile) error
	BatchGet(ctx context.Context, repoID, lastRepoFileID, batch int64) ([]*RepositoryFile, error)
	BatchGetUnchcked(ctx context.Context, repoID, lastRepoFileID, batch int64) ([]*RepositoryFile, error)
	Exists(ctx context.Context, file RepositoryFile) (bool, error)
	ExistsSensitiveCheckRecord(ctx context.Context, repoID int64, branch string, status types.SensitiveCheckStatus) (bool, error)
}

func NewUploadFileStore(review types.UploadReview, branch string) RepoFileStore {
	return &repoFileStoreImpl{db: defaultDB, uploadVersion: review.Version, uploadCommit: review.Commit, uploadBranch: branch}
}

func NewRepoFileStore() RepoFileStore {
	return &repoFileStoreImpl{
		db: defaultDB,
	}
}

func NewRepoFileStoreWithDB(db *DB) RepoFileStore {
	return &repoFileStoreImpl{
		db: db,
	}
}

func (s *repoFileStoreImpl) Create(ctx context.Context, file *RepositoryFile) error {
	_, err := s.db.Operator.Core.NewInsert().Model(file).Exec(ctx)
	return err
}

// File checks are upserted by file ID. A metadata-only edit keeps the
// Git commit but must not reuse file IDs from an earlier review.
func (s *repoFileStoreImpl) fileQuery(files *[]*RepositoryFile, repoID int64) *bun.SelectQuery {
	q := s.db.Operator.Core.NewSelect().Model(files).Relation("Repository").
		Where("COALESCE(repository_file.upload_commit, '') = ?", s.uploadCommit).
		Where("COALESCE(repository_file.upload_version, '') = ?", s.uploadVersion).
		Where("repository.id = ?", repoID)
	if s.uploadCommit != "" {
		q.Where("repository_file.branch = ?", s.uploadBranch)
	}
	return q
}

func (s *repoFileStoreImpl) BatchGet(ctx context.Context, repoID, lastRepoFileID, batch int64) ([]*RepositoryFile, error) {
	files := make([]*RepositoryFile, 0, batch)
	err := s.fileQuery(&files, repoID).
		Where("repository_file.id > ? ", lastRepoFileID).
		Order("repository_file.id ASC").
		Limit(int(batch)).
		Scan(ctx)
	return files, err
}

func (s *repoFileStoreImpl) BatchGetUnchcked(ctx context.Context, repoID, lastRepoFileID, batch int64) ([]*RepositoryFile, error) {
	files := make([]*RepositoryFile, 0, batch)
	q := s.fileQuery(&files, repoID).
		Join("LEFT JOIN repository_file_checks rfc ON rfc.repo_file_id = repository_file.id")
	// A retry must re-read failed service calls, never an actual content rejection.
	if s.uploadCommit != "" {
		q.Where("repository_file.id > ? AND (rfc.status IS NULL OR rfc.status IN (?, ?))", lastRepoFileID, types.SensitiveCheckPending, types.SensitiveCheckException)
	} else {
		q.Where("repository_file.id > ? and (rfc.status is null or rfc.status = 0)", lastRepoFileID)
	}
	err := q.Order("repository_file.id ASC").
		Limit(int(batch)).
		Scan(ctx)
	return files, err
}

func (s *repoFileStoreImpl) Exists(ctx context.Context, file RepositoryFile) (bool, error) {
	slog.Debug("file", slog.Any("file", file))
	return s.db.Operator.Core.NewSelect().Model(&file).
		Where("COALESCE(upload_commit, '') = ?", file.UploadCommit).
		Where("COALESCE(upload_version, '') = ?", file.UploadVersion).
		Where("path = ? and repository_id = ? and branch = ? and COALESCE(commit_sha, '') = ?", file.Path, file.RepositoryID, file.Branch, file.CommitSha).
		Exists(ctx)
}

func (s *repoFileStoreImpl) ExistsSensitiveCheckRecord(ctx context.Context, repoID int64, branch string, status types.SensitiveCheckStatus) (bool, error) {
	return s.db.Operator.Core.NewSelect().Model(&RepositoryFileCheck{}).
		Join("INNER JOIN repository_files rf ON rf.id = repository_file_check.repo_file_id").
		Where("COALESCE(rf.upload_commit, '') = ?", s.uploadCommit).
		Where("COALESCE(rf.upload_version, '') = ?", s.uploadVersion).
		Where("rf.repository_id = ? and rf.branch = ? and repository_file_check.status = ?", repoID, branch, status).
		Exists(ctx)
}
