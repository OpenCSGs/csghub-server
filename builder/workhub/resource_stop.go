package workhub

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// ResourceStopQueue isolates retryable runtime shutdown from other background work.
const ResourceStopQueue = "resource_stop"

// ResourceStopTimeout bounds one attempt; subsequent attempts use the same captured target.
const ResourceStopTimeout = 10 * time.Minute

// ResourceStopMaxAttempts allows one initial execution and eleven retries.
const ResourceStopMaxAttempts = 12

// ResourceStopArgs carries the captured shutdown target directly in the River job.
type ResourceStopArgs struct {
	StatusID int64                    `json:"status_id"`
	Target   types.ResourceStopTarget `json:"target"`
}

// Kind identifies runtime shutdown jobs to every River maintenance client.
func (ResourceStopArgs) Kind() string { return ResourceStopQueue }

type resourceStopJobClient struct{ client JobClient }

// NewResourceStopJobClient adapts River without introducing a database-to-workhub dependency.
func NewResourceStopJobClient(c JobClient) database.ResourceStopJobClient {
	return resourceStopJobClient{c}
}

// InsertResourceStopJobsTx uses exactly the caller's transaction for all requests in a batch.
func (c resourceStopJobClient) InsertResourceStopJobsTx(ctx context.Context, tx *sql.Tx, requests []database.ResourceStopRequest) error {
	if c.client == nil {
		return fmt.Errorf("resource stop job client is required")
	}
	params := make([]InsertManyParams, 0, len(requests))
	for _, r := range requests {
		params = append(params, InsertManyParams{Args: ResourceStopArgs{StatusID: r.StatusID, Target: r.Target}, Opts: &InsertOpts{Queue: ResourceStopQueue, MaxAttempts: ResourceStopMaxAttempts}})
	}
	if len(params) == 0 {
		return nil
	}
	_, err := c.client.InsertManyTx(ctx, tx, params)
	return err
}
