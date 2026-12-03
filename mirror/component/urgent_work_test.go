package component

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/workhub"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/mirror/reposyncer"
)

// preemptionTaskStore isolates business persistence for direct worker and manager tests.
type preemptionTaskStore struct {
	mu         sync.Mutex
	tasks      map[int64]database.MirrorTask
	pauseDelay time.Duration
}

// clonePreemptionTask prevents worker-owned values from racing with persisted test snapshots.
func clonePreemptionTask(task database.MirrorTask) database.MirrorTask {
	mirror := *task.Mirror
	repo := *mirror.Repository
	mirror.Repository = &repo
	task.Mirror = &mirror
	return task
}

// FindByID returns an independent business task snapshot.
func (s *preemptionTaskStore) FindByID(ctx context.Context, id int64) (*database.MirrorTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	task := clonePreemptionTask(s.tasks[id])
	return &task, nil
}

// UpdateStatusAndRepoSyncStatus applies the task FSM and persists the execution fields used by worker assertions.
func (s *preemptionTaskStore) UpdateStatusAndRepoSyncStatus(ctx context.Context, task database.MirrorTask, action string) (database.MirrorTask, error) {
	if action == database.MirrorPause && s.pauseDelay > 0 {
		// Simulate bounded business-state lock contention after the syncer exits.
		timer := time.NewTimer(s.pauseDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return task, ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return task, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := clonePreemptionTask(s.tasks[task.ID])
	fsm := database.NewMirrorTaskWithFSM(&current)
	if !fsm.SubmitEvent(ctx, action) {
		return current, fmt.Errorf("invalid test task transition: %s, %s", current.Status, action)
	}
	current.Status = types.MirrorTaskStatus(fsm.Current())
	current.Progress = task.Progress
	current.RetryCount = task.RetryCount
	current.BeforeLastCommitID = task.BeforeLastCommitID
	current.AfterLastCommitID = task.AfterLastCommitID
	current.ErrorMessage = task.ErrorMessage
	// Match production error clearing for successful, resumed, and paused execution.
	switch action {
	case database.MirrorContinue, database.MirrorRetry, database.MirrorPause, database.MirrorSuccess, database.MirrorNoLfsToSync:
		current.ErrorMessage = ""
	}
	s.tasks[task.ID] = clonePreemptionTask(current)
	return current, nil
}

// CompleteRepoSyncAndInsertLFSJob completes the no-LFS fixture without introducing an unrelated stage.
func (s *preemptionTaskStore) CompleteRepoSyncAndInsertLFSJob(ctx context.Context, input database.CompleteRepoSyncInput) (database.MirrorTask, error) {
	if !input.SkipLFSJob {
		return input.Task, fmt.Errorf("worker fixture expects no LFS objects")
	}
	return s.UpdateStatusAndRepoSyncStatus(ctx, input.Task, database.MirrorNoLfsToSync)
}

// TestPreemptionTaskStoreExecutionFields prevents the fixture from hiding lost checkpoints or stale errors.
func TestPreemptionTaskStoreExecutionFields(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    types.MirrorTaskStatus
		action    string
		wantError string
	}{
		{name: "pause", status: types.MirrorRepoSyncStart, action: database.MirrorPause},
		{name: "continue", status: types.MirrorQueued, action: database.MirrorContinue},
		{name: "failure", status: types.MirrorRepoSyncStart, action: database.MirrorFail, wantError: "sync failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := repoWorkerTask(tc.status)
			original.Progress = 10
			original.ErrorMessage = "previous failure"
			store := &preemptionTaskStore{tasks: map[int64]database.MirrorTask{original.ID: clonePreemptionTask(*original)}}
			input := clonePreemptionTask(*original)
			input.Progress, input.RetryCount = 42, 2
			input.BeforeLastCommitID, input.AfterLastCommitID = "before", "saved-commit"
			input.ErrorMessage = "sync failed"

			updated, err := store.UpdateStatusAndRepoSyncStatus(t.Context(), input, tc.action)
			require.NoError(t, err)
			persisted, err := store.FindByID(t.Context(), input.ID)
			require.NoError(t, err)
			require.Equal(t, updated, *persisted)
			require.Equal(t, 42, persisted.Progress)
			require.Equal(t, 2, persisted.RetryCount)
			require.Equal(t, "before", persisted.BeforeLastCommitID)
			require.Equal(t, "saved-commit", persisted.AfterLastCommitID)
			require.Equal(t, tc.wantError, persisted.ErrorMessage)
		})
	}
}

// preemptionSyncer holds normal work until context cancellation and urgent work until explicit release.
type preemptionSyncer struct {
	mu        sync.Mutex
	attempts  map[int64]int
	starts    chan int64
	releaseM  chan struct{}
	store     *preemptionTaskStore
	exitDelay time.Duration
	canceledA chan time.Time
	cancelErr error
	// releaseCanceledA optionally holds compensation until a canceled urgent waiter has exited.
	releaseCanceledA <-chan struct{}
}

// sync records business execution order and saves a checkpoint before A's first cancellation.
func (s *preemptionSyncer) sync(ctx context.Context, task *database.MirrorTask) error {
	s.mu.Lock()
	s.attempts[task.ID]++
	firstA := task.ID == 1 && s.attempts[task.ID] == 1
	s.mu.Unlock()
	if firstA {
		s.store.mu.Lock()
		checkpoint := s.store.tasks[task.ID]
		checkpoint.Progress = 42
		checkpoint.AfterLastCommitID = "saved-commit"
		s.store.tasks[task.ID] = checkpoint
		s.store.mu.Unlock()
	}
	s.starts <- task.ID
	if firstA {
		<-ctx.Done()
		s.canceledA <- time.Now()
		if s.releaseCanceledA != nil {
			<-s.releaseCanceledA
		}
		// Compensation may continue after cancellation, independently of the business context.
		time.Sleep(s.exitDelay)
		if s.cancelErr != nil {
			return s.cancelErr
		}
		return ctx.Err()
	}
	if task.ID == 5 {
		select {
		case <-s.releaseM:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// SyncRepo exercises the real repo Work lifecycle around a controllable external operation.
func (s *preemptionSyncer) SyncRepo(ctx context.Context, _ *database.Mirror, task *database.MirrorTask) (reposyncer.RepoSyncResult, error) {
	err := s.sync(ctx, task)
	return reposyncer.RepoSyncResult{Task: task, NoLFS: true}, err
}

// SyncLFS exercises the real LFS Work lifecycle using the same synchronization gates.
func (s *preemptionSyncer) SyncLFS(ctx context.Context, task *database.MirrorTask) error {
	return s.sync(ctx, task)
}

// preemptionIdleDelay exercises real timer-based restoration without waiting for the production debounce.
// TestMirrorUrgentIdleDelay verifies the full production debounce using virtual time.
const preemptionIdleDelay = 100 * time.Millisecond

// preemptionWaitTimeout bounds virtual-time waits while allowing cooperative cleanup.
const preemptionWaitTimeout = 30 * time.Second

// preemptionIdleQueueController exposes queue restoration without external I/O in a synctest bubble.
type preemptionIdleQueueController struct {
	workerQueueController
	restored chan struct{}
}

// AddQueue signals the actual queue restoration so state updates alone cannot satisfy the delay assertion.
func (c *preemptionIdleQueueController) AddQueue(_ string, _ river.QueueConfig) error {
	close(c.restored)
	return nil
}

// TestMirrorUrgentIdleDelay preserves the production debounce boundary without real ten-second waits.
func TestMirrorUrgentIdleDelay(t *testing.T) {
	for _, queue := range []string{workhub.MirrorRepoQueue, workhub.MirrorLFSQueue} {
		t.Run(queue, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				controller := &preemptionIdleQueueController{restored: make(chan struct{})}
				manager := workhub.NewUrgentManager(workhub.UrgentManagerConfig{
					QueueController: controller, NormalQueue: queue,
					NormalQueueConfig: river.QueueConfig{MaxWorkers: 1}, UrgentIdleDelay: urgentIdleDelay,
				})
				defer manager.Close(workhub.ErrWorkerShutdown)
				done, err := manager.BeginUrgent(t.Context())
				require.NoError(t, err)
				done()
				time.Sleep(urgentIdleDelay - time.Nanosecond)
				synctest.Wait()
				require.Equal(t, workhub.UrgentStateUrgentIdle, manager.State())
				select {
				case <-controller.restored:
					t.Fatal("normal queue restored before the production idle delay elapsed")
				default:
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				select {
				case <-controller.restored:
				default:
					t.Fatal("normal queue did not restore when the production idle delay elapsed")
				}
				require.Equal(t, workhub.UrgentStateNormal, manager.State())
			})
		})
	}
}

// preemptionQueueCapture replaces producer removal while observing the real manager's queue decisions.
type preemptionQueueCapture struct {
	remove   func(context.Context, string) error
	restored chan string
}

// RemoveQueue waits for the supplied cooperative worker cleanup before confirming removal.
func (c *preemptionQueueCapture) RemoveQueue(ctx context.Context, queue string) error {
	if c.remove != nil {
		return c.remove(ctx, queue)
	}
	return nil
}

// AddQueue records restoration without creating a River producer.
func (c *preemptionQueueCapture) AddQueue(queue string, _ river.QueueConfig) error {
	c.restored <- queue
	return nil
}

// mirrorBusinessFixture runs actual repo/LFS workers against controllable business dependencies.
type mirrorBusinessFixture struct {
	store  *preemptionTaskStore
	syncer *preemptionSyncer
	run    func(context.Context, int64, bool) error
}

// newMirrorBusinessFixture shares the same task snapshots across direct worker attempts.
func newMirrorBusinessFixture(t *testing.T, stage string, manager *workhub.UrgentManager) *mirrorBusinessFixture {
	t.Helper()
	store := &preemptionTaskStore{tasks: make(map[int64]database.MirrorTask)}
	syncer := &preemptionSyncer{store: store, attempts: make(map[int64]int), starts: make(chan int64, 16), releaseM: make(chan struct{}), canceledA: make(chan time.Time, 1)}
	for _, id := range []int64{1, 2, 5} {
		state := types.MirrorQueued
		if stage == "lfs" {
			state = types.MirrorRepoSyncFinished
		}
		task := repoWorkerTask(state)
		task.ID, task.Mirror.CurrentTaskID, task.RepoJobID, task.LFSJobID = id, id, id, id
		store.tasks[id] = clonePreemptionTask(*task)
	}
	f := &mirrorBusinessFixture{store: store, syncer: syncer}
	if stage == "repo" {
		worker := newRepoWorker(RepoWorkDeps{MirrorTaskStore: store, Syncer: syncer, LFSJobClient: fakeMirrorLFSJobClient{}})
		worker.urgentManager = manager
		f.run = func(ctx context.Context, id int64, urgent bool) error {
			task, err := store.FindByID(ctx, id)
			if err != nil {
				return err
			}
			args := repoArgsFromTask(task)
			args.Urgent = urgent
			return worker.Work(ctx, &river.Job[workhub.RepoArgs]{JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3}, Args: args})
		}
	} else {
		worker := newLFSWorker(LFSWorkDeps{MirrorTaskStore: store, Syncer: syncer})
		worker.urgentManager = manager
		f.run = func(ctx context.Context, id int64, urgent bool) error {
			task, err := store.FindByID(ctx, id)
			if err != nil {
				return err
			}
			args := workhub.LFSArgs{MirrorArgs: repoArgsFromTask(task).MirrorArgs}
			args.Urgent = urgent
			return worker.Work(ctx, &river.Job[workhub.LFSArgs]{JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3}, Args: args})
		}
	}
	return f
}

// waitStart observes the business syncer rather than a database job state.
func (f *mirrorBusinessFixture) waitStart(t *testing.T, want int64) {
	t.Helper()
	select {
	case got := <-f.syncer.starts:
		require.Equal(t, want, got)
	case <-time.After(preemptionWaitTimeout):
		t.Fatalf("task %d did not start", want)
	}
}

// assertPaused checks checkpoint preservation after the real worker performs pause cleanup.
func (f *mirrorBusinessFixture) assertPaused(t *testing.T, stage string) {
	t.Helper()
	task, err := f.store.FindByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 42, task.Progress)
	require.Equal(t, "saved-commit", task.AfterLastCommitID)
	expected := types.MirrorQueued
	if stage == "lfs" {
		expected = types.MirrorRepoSyncFinished
	}
	require.Equal(t, expected, task.Status)
	require.Empty(t, task.ErrorMessage)
}

// waitMirrorResult bounds a direct worker attempt while virtual-time tests remain deterministic.
func waitMirrorResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(preemptionWaitTimeout):
		t.Fatal("worker did not finish")
		return nil
	}
}

// waitNormalRestoration verifies the debounce before the actual queue-controller callback.
func waitNormalRestoration(t *testing.T, manager *workhub.UrgentManager, controller *preemptionQueueCapture) {
	t.Helper()
	synctest.Wait()
	require.Equal(t, workhub.UrgentStateUrgentIdle, manager.State())
	time.Sleep(preemptionIdleDelay - time.Nanosecond)
	synctest.Wait()
	select {
	case <-controller.restored:
		t.Fatal("normal queue restored before idle delay")
	default:
	}
	time.Sleep(time.Nanosecond)
	synctest.Wait()
	select {
	case queue := <-controller.restored:
		require.Equal(t, "normal", queue)
	default:
		t.Fatal("normal queue was not restored")
	}
	require.Equal(t, workhub.UrgentStateNormal, manager.State())
}

// TestMirrorWorkerShutdownPreservesCheckpoint checks cancellation without database settlement assertions.
func TestMirrorWorkerShutdownPreservesCheckpoint(t *testing.T) {
	for _, stage := range []string{"repo", "lfs"} {
		for _, rpcCancellation := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rpc=%t", stage, rpcCancellation), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newMirrorBusinessFixture(t, stage, nil)
					if rpcCancellation {
						f.syncer.cancelErr = status.Error(codes.Canceled, "worker stopped during fetch")
					}
					ctx, cancel := context.WithCancelCause(t.Context())
					defer cancel(nil)
					result := make(chan error, 1)
					go func() { result <- f.run(ctx, 1, false) }()
					f.waitStart(t, 1)
					cancel(workhub.ErrWorkerShutdown)
					err := waitMirrorResult(t, result)
					require.ErrorIs(t, err, context.Canceled)
					require.NotErrorIs(t, err, river.ErrQueuePaused)
					task, err := f.store.FindByID(t.Context(), 1)
					require.NoError(t, err)
					require.Equal(t, 42, task.Progress)
					require.Equal(t, "saved-commit", task.AfterLastCommitID)
					expected := types.MirrorRepoSyncStart
					if stage == "lfs" {
						expected = types.MirrorLfsSyncStart
					}
					require.Equal(t, expected, task.Status)
					require.NoError(t, f.run(t.Context(), 1, false))
					task, err = f.store.FindByID(t.Context(), 1)
					require.NoError(t, err)
					require.Equal(t, types.MirrorLfsSyncFinished, task.Status)
				})
			})
		}
	}
}

// TestMirrorUrgentPreemptionDrainsLocalWork preserves pause cleanup and process-local queue control.
func TestMirrorUrgentPreemptionDrainsLocalWork(t *testing.T) {
	for _, stage := range []string{"repo", "lfs"} {
		for _, rpcCancellation := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rpc=%t", stage, rpcCancellation), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					controller := &preemptionQueueCapture{restored: make(chan string, 1)}
					manager := workhub.NewUrgentManager(workhub.UrgentManagerConfig{QueueController: controller, NormalQueue: "normal", NormalQueueConfig: river.QueueConfig{MaxWorkers: 1}, UrgentIdleDelay: preemptionIdleDelay})
					defer manager.Close(workhub.ErrWorkerShutdown)
					f := newMirrorBusinessFixture(t, stage, manager)
					if rpcCancellation {
						f.syncer.cancelErr = errorx.ErrGitMirrorSyncFailed(status.Error(codes.Canceled, "RPC interrupted"), errorx.Ctx())
					}
					normalCtx, cancel := context.WithCancelCause(t.Context())
					defer cancel(nil)
					normal := make(chan error, 1)
					paused := make(chan error, 1)
					controller.remove = func(_ context.Context, queue string) error {
						require.Equal(t, "normal", queue)
						cancel(river.ErrQueuePaused)
						paused <- <-normal
						return nil
					}
					go func() { normal <- f.run(normalCtx, 1, false) }()
					f.waitStart(t, 1)
					urgent := make(chan error, 1)
					go func() { urgent <- f.run(t.Context(), 5, true) }()
					f.waitStart(t, 5)
					require.ErrorIs(t, waitMirrorResult(t, paused), river.ErrQueuePaused)
					f.assertPaused(t, stage)
					require.Equal(t, workhub.UrgentStateUrgent, manager.State())
					remote := workhub.NewUrgentManager(workhub.UrgentManagerConfig{QueueController: workerQueueController{}, NormalQueue: "normal", UrgentIdleDelay: preemptionIdleDelay})
					defer remote.Close(workhub.ErrWorkerShutdown)
					require.Equal(t, workhub.UrgentStateNormal, remote.State())
					close(f.syncer.releaseM)
					require.NoError(t, waitMirrorResult(t, urgent))
					waitNormalRestoration(t, manager, controller)
					require.NoError(t, f.run(t.Context(), 1, false))
					require.Equal(t, workhub.UrgentStateNormal, remote.State())
				})
			})
		}
	}
}

// TestMirrorUrgentCanceledWaiterStillDrainsWork keeps the manager's removal barrier after waiter cancellation.
func TestMirrorUrgentCanceledWaiterStillDrainsWork(t *testing.T) {
	for _, stage := range []string{"repo", "lfs"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				controller := &preemptionQueueCapture{restored: make(chan string, 1)}
				manager := workhub.NewUrgentManager(workhub.UrgentManagerConfig{QueueController: controller, NormalQueue: "normal", UrgentIdleDelay: preemptionIdleDelay})
				defer manager.Close(workhub.ErrWorkerShutdown)
				f := newMirrorBusinessFixture(t, stage, manager)
				releaseA := make(chan struct{})
				resume := sync.OnceFunc(func() { close(releaseA) })
				defer resume()
				f.syncer.releaseCanceledA = releaseA
				normalCtx, cancelNormal := context.WithCancelCause(t.Context())
				defer cancelNormal(nil)
				normal := make(chan error, 1)
				paused := make(chan error, 1)
				controller.remove = func(context.Context, string) error {
					cancelNormal(river.ErrQueuePaused)
					paused <- <-normal
					return nil
				}
				go func() { normal <- f.run(normalCtx, 1, false) }()
				f.waitStart(t, 1)
				urgentCtx, cancelUrgent := context.WithCancel(t.Context())
				defer cancelUrgent()
				urgent := make(chan error, 1)
				go func() { urgent <- f.run(urgentCtx, 5, true) }()
				<-f.syncer.canceledA
				cancelUrgent()
				require.ErrorIs(t, waitMirrorResult(t, urgent), context.Canceled)
				require.Zero(t, manager.UrgentReservations())
				require.Equal(t, workhub.UrgentStatePreempting, manager.State())
				select {
				case <-controller.restored:
					t.Fatal("queue restored before cleanup finished")
				default:
				}
				select {
				case <-f.syncer.starts:
					t.Fatal("canceled urgent work reached business execution")
				default:
				}
				resume()
				require.ErrorIs(t, waitMirrorResult(t, paused), river.ErrQueuePaused)
				f.assertPaused(t, stage)
				waitNormalRestoration(t, manager, controller)
				require.NoError(t, f.run(t.Context(), 1, false))
			})
		})
	}
}

// TestMirrorUrgentJoinedBusinessFailurePreservesError keeps real failures distinct from pure queue cancellation.
func TestMirrorUrgentJoinedBusinessFailurePreservesError(t *testing.T) {
	for _, stage := range []string{"repo", "lfs"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				controller := &preemptionQueueCapture{restored: make(chan string, 1)}
				manager := workhub.NewUrgentManager(workhub.UrgentManagerConfig{QueueController: controller, NormalQueue: "normal", UrgentIdleDelay: preemptionIdleDelay})
				defer manager.Close(workhub.ErrWorkerShutdown)
				f := newMirrorBusinessFixture(t, stage, manager)
				failure := errors.New("checkpoint persistence failed")
				f.syncer.cancelErr = errors.Join(status.Error(codes.Canceled, "RPC interrupted"), failure)
				normalCtx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				normal := make(chan error, 1)
				settled := make(chan error, 1)
				controller.remove = func(context.Context, string) error { cancel(river.ErrQueuePaused); settled <- <-normal; return nil }
				go func() { normal <- f.run(normalCtx, 1, false) }()
				f.waitStart(t, 1)
				urgent := make(chan error, 1)
				go func() { urgent <- f.run(t.Context(), 5, true) }()
				f.waitStart(t, 5)
				err := waitMirrorResult(t, settled)
				require.ErrorIs(t, err, failure)
				require.False(t, isQueuePauseCancellation(normalCtx, err))
				require.False(t, isWorkCancellation(normalCtx, err))
				task, err := f.store.FindByID(t.Context(), 1)
				require.NoError(t, err)
				expected := types.MirrorRepoSyncStart
				if stage == "lfs" {
					expected = types.MirrorLfsSyncStart
				}
				require.Equal(t, expected, task.Status)
				close(f.syncer.releaseM)
				require.NoError(t, waitMirrorResult(t, urgent))
				waitNormalRestoration(t, manager, controller)
			})
		})
	}
}

// TestMirrorUrgentPreemptionWaitsForCooperativeCleanup checks the compensation budget using virtual time.
func TestMirrorUrgentPreemptionWaitsForCooperativeCleanup(t *testing.T) {
	for _, stage := range []string{"repo", "lfs"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				controller := &preemptionQueueCapture{restored: make(chan string, 1)}
				manager := workhub.NewUrgentManager(workhub.UrgentManagerConfig{QueueController: controller, NormalQueue: "normal", UrgentIdleDelay: preemptionIdleDelay})
				defer manager.Close(workhub.ErrWorkerShutdown)
				f := newMirrorBusinessFixture(t, stage, manager)
				f.syncer.exitDelay, f.store.pauseDelay = 4*time.Second, 7*time.Second
				normalCtx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				normal := make(chan error, 1)
				paused := make(chan error, 1)
				controller.remove = func(context.Context, string) error { cancel(river.ErrQueuePaused); paused <- <-normal; return nil }
				go func() { normal <- f.run(normalCtx, 1, false) }()
				f.waitStart(t, 1)
				urgent := make(chan error, 1)
				go func() { urgent <- f.run(t.Context(), 5, true) }()
				canceledAt := <-f.syncer.canceledA
				f.waitStart(t, 5)
				require.GreaterOrEqual(t, time.Since(canceledAt), 11*time.Second)
				require.ErrorIs(t, waitMirrorResult(t, paused), river.ErrQueuePaused)
				f.assertPaused(t, stage)
				close(f.syncer.releaseM)
				require.NoError(t, waitMirrorResult(t, urgent))
				waitNormalRestoration(t, manager, controller)
			})
		})
	}
}
