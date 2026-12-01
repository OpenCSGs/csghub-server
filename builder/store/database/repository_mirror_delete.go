package database

import (
	"context"
	"database/sql"
	"errors"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"opencsg.com/csghub-server/common/types"
)

// NewMirrorRepositoryStore constructs the store used for snapshot-checked mirror deletion.
func NewMirrorRepositoryStore(db *DB, deletionJobs RepositoryDeletionJobClient, tupleJobs RebacTupleJobClient) *repoStoreImpl {
	return newRepoStoreWithJobClients(db, deletionJobs, tupleJobs)
}

// DeleteRepoIfMirrorUnchanged deletes the repository only if its path and
// mirror still match the snapshot used to make the deletion decision.
func (s *repoStoreImpl) DeleteRepoIfMirrorUnchanged(ctx context.Context, repo Repository, mirror Mirror) (bool, error) {
	var deleted bool
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var current Repository
		repoQuery := tx.NewSelect().Model(&current).Where("id = ?", repo.ID)
		if tx.Dialect().Name() == dialect.PG {
			repoQuery.For("UPDATE")
		}
		if err := repoQuery.Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if current.Path != repo.Path || current.GitalyPath() != repo.GitalyPath() || current.RepositoryType != repo.RepositoryType {
			return nil
		}

		var currentMirror Mirror
		mirrorQuery := tx.NewSelect().Model(&currentMirror).Where("repository_id = ?", repo.ID)
		if tx.Dialect().Name() == dialect.PG {
			mirrorQuery.For("UPDATE")
		}
		if err := mirrorQuery.Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if currentMirror.ID != mirror.ID || currentMirror.SourceUrl != mirror.SourceUrl ||
			currentMirror.RepositoryType != mirror.RepositoryType || !currentMirror.UpdatedAt.Equal(mirror.UpdatedAt) {
			return nil
		}

		var events []types.RebacTuple
		repos, err := deleteRepositoriesByIDs(ctx, tx, []int64{repo.ID}, s.repositoryDeletionJobClient, &events)
		if err != nil {
			return err
		}
		deleted = len(repos) != 0
		return enqueueRebacTuple(ctx, tx, s.rebacTupleJobClient, events...)
	})
	return deleted && err == nil, err
}
