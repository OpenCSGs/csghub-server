package database_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// testRepositoryDeletionJobClient captures cleanup only within its configured business transaction.
type testRepositoryDeletionJobClient struct {
	db                 *database.DB
	mu                 sync.Mutex
	inputs             []database.RepositoryDeletionJobInput
	organizationInputs []database.OrganizationDeletionJobInput
	err                error
	organizationErr    error
}

// InsertOrganizationDeletionJobTx validates transaction ownership before recording organization cleanup.
func (c *testRepositoryDeletionJobClient) InsertOrganizationDeletionJobTx(
	ctx context.Context,
	tx *sql.Tx,
	input database.OrganizationDeletionJobInput,
) (int64, error) {
	if c.db == nil {
		return 0, errors.New("deletion capture requires a business database")
	}
	if err := testutil.ValidateSQLMockTransaction(ctx, c.db.BunDB.DB, tx); err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.organizationErr != nil {
		return 0, c.organizationErr
	}
	c.organizationInputs = append(c.organizationInputs, input)
	return int64(len(c.organizationInputs)), nil
}

// InsertRepositoryDeletionJobTx validates transaction ownership before recording repository cleanup.
func (c *testRepositoryDeletionJobClient) InsertRepositoryDeletionJobTx(
	ctx context.Context,
	tx *sql.Tx,
	input database.RepositoryDeletionJobInput,
) (int64, error) {
	if c.db == nil {
		return 0, errors.New("deletion capture requires a business database")
	}
	if err := testutil.ValidateSQLMockTransaction(ctx, c.db.BunDB.DB, tx); err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	c.inputs = append(c.inputs, input)
	return int64(len(c.inputs)), nil
}

// recordedInputs returns an independent snapshot of captured repository requests.
func (c *testRepositoryDeletionJobClient) recordedInputs() []database.RepositoryDeletionJobInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]database.RepositoryDeletionJobInput(nil), c.inputs...)
}

// recordedOrganizationInputs returns an independent snapshot of captured organization requests.
func (c *testRepositoryDeletionJobClient) recordedOrganizationInputs() []database.OrganizationDeletionJobInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]database.OrganizationDeletionJobInput(nil), c.organizationInputs...)
}

// TestRepositoryDeletionCaptureRequiresBusinessTransaction rejects invalid transactions before either capture path records effects.
func TestRepositoryDeletionCaptureRequiresBusinessTransaction(t *testing.T) {
	t.Parallel()
	for _, organization := range []bool{false, true} {
		name := "repository"
		if organization {
			name = "organization"
		}
		t.Run(name, func(t *testing.T) {
			testutil.CheckSQLMockTransactionCapture(t, func(core *bun.DB) testutil.SQLMockTransactionCapture {
				jobs := &testRepositoryDeletionJobClient{db: &database.DB{Operator: database.Operator{Core: core}, BunDB: core}}
				return testutil.SQLMockTransactionCapture{
					Insert: func(ctx context.Context, tx *sql.Tx) error {
						if organization {
							_, err := jobs.InsertOrganizationDeletionJobTx(ctx, tx, database.OrganizationDeletionJobInput{})
							return err
						}
						_, err := jobs.InsertRepositoryDeletionJobTx(ctx, tx, database.RepositoryDeletionJobInput{})
						return err
					},
					Count: func() int {
						if organization {
							return len(jobs.recordedOrganizationInputs())
						}
						return len(jobs.recordedInputs())
					},
				}
			})
		})
	}
}
