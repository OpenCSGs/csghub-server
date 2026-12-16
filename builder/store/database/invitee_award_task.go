package database

import (
	"context"
	"fmt"
	"time"
)

const (
	inviteeAwardTaskStatusPending = "pending"
	inviteeAwardTaskStatusDone    = "done"
)

// InviteeAwardTaskStore keeps the durable record of requested invitee awards.
// A task holds only the invitee: each attempt loads the current user, so a
// trigger can record its task before reading anything else.
// A task stays pending until an award attempt settles it, so a transient
// failure of a dependency is retried by the scheduled worker instead of being
// lost with the goroutine that first tried it.
type InviteeAwardTaskStore interface {
	// Enqueue records a requested award, or reopens an existing task for the
	// same invitee. It returns the key of this request: only an attempt holding
	// the current generation can settle the task.
	Enqueue(ctx context.Context, task InviteeAwardTask) (InviteeAwardTaskKey, error)
	// ListDue returns pending tasks whose next attempt is due at now, ordered by
	// id and starting after afterID.
	ListDue(ctx context.Context, now time.Time, afterID int64, limit int) ([]InviteeAwardTask, error)
	// MarkDone settles a task: the award was granted or definitively skipped.
	// It does nothing when a newer request reopened the task meanwhile.
	MarkDone(ctx context.Context, key InviteeAwardTaskKey) error
	// MarkFailed records a failed attempt and when to try the task again. It
	// does nothing when a newer request reopened the task meanwhile.
	MarkFailed(ctx context.Context, key InviteeAwardTaskKey, nextAttemptAt time.Time, lastError string) error
}

// InviteeAwardTaskKey identifies one request of an invitee award task.
type InviteeAwardTaskKey struct {
	InviteeUUID string
	Generation  int64
}

type InviteeAwardTask struct {
	ID            int64     `bun:",pk,autoincrement" json:"id"`
	InviteeUUID   string    `bun:",notnull,unique" json:"invitee_uuid"`
	Status        string    `bun:",notnull,default:'pending'" json:"status"`
	Attempts      int       `bun:",notnull,default:0" json:"attempts"`
	NextAttemptAt time.Time `bun:",notnull,default:current_timestamp" json:"next_attempt_at"`
	LastError     string    `bun:",nullzero" json:"last_error"`
	Generation    int64     `bun:",notnull,default:0" json:"generation"`
	times
}

// Key returns the key of the request this task row currently holds.
func (t InviteeAwardTask) Key() InviteeAwardTaskKey {
	return InviteeAwardTaskKey{InviteeUUID: t.InviteeUUID, Generation: t.Generation}
}

type inviteeAwardTaskStoreImpl struct {
	db *DB
}

func NewInviteeAwardTaskStore() InviteeAwardTaskStore {
	return &inviteeAwardTaskStoreImpl{db: defaultDB}
}

func NewInviteeAwardTaskStoreWithDB(db *DB) InviteeAwardTaskStore {
	return &inviteeAwardTaskStoreImpl{db: db}
}

func (s *inviteeAwardTaskStoreImpl) Enqueue(ctx context.Context, task InviteeAwardTask) (InviteeAwardTaskKey, error) {
	task.Status = inviteeAwardTaskStatusPending
	task.Generation = 0
	if task.NextAttemptAt.IsZero() {
		task.NextAttemptAt = time.Now()
	}
	err := s.db.Core.NewInsert().Model(&task).
		ExcludeColumn("id", "attempts", "last_error", "generation", "created_at", "updated_at").
		On("CONFLICT (invitee_uuid) DO UPDATE").
		Set("status = EXCLUDED.status").
		Set("next_attempt_at = EXCLUDED.next_attempt_at").
		Set("generation = invitee_award_task.generation + 1").
		Set("updated_at = now()").
		Returning("generation").
		Scan(ctx)
	if err != nil {
		return InviteeAwardTaskKey{}, fmt.Errorf("enqueue invitee award task, invitee_uuid: %s, error: %w", task.InviteeUUID, err)
	}
	return task.Key(), nil
}

func (s *inviteeAwardTaskStoreImpl) ListDue(ctx context.Context, now time.Time, afterID int64, limit int) ([]InviteeAwardTask, error) {
	var tasks []InviteeAwardTask
	err := s.db.Core.NewSelect().Model(&tasks).
		Where("status = ?", inviteeAwardTaskStatusPending).
		Where("next_attempt_at <= ?", now).
		Where("id > ?", afterID).
		Order("id ASC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list due invitee award tasks: %w", err)
	}
	return tasks, nil
}

func (s *inviteeAwardTaskStoreImpl) MarkDone(ctx context.Context, key InviteeAwardTaskKey) error {
	_, err := s.db.Core.NewUpdate().Model((*InviteeAwardTask)(nil)).
		Where("invitee_uuid = ?", key.InviteeUUID).
		Where("generation = ?", key.Generation).
		Set("status = ?", inviteeAwardTaskStatusDone).
		Set("last_error = NULL").
		Set("updated_at = now()").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("mark invitee award task done, invitee_uuid: %s, error: %w", key.InviteeUUID, err)
	}
	return nil
}

func (s *inviteeAwardTaskStoreImpl) MarkFailed(ctx context.Context, key InviteeAwardTaskKey, nextAttemptAt time.Time, lastError string) error {
	_, err := s.db.Core.NewUpdate().Model((*InviteeAwardTask)(nil)).
		Where("invitee_uuid = ?", key.InviteeUUID).
		Where("generation = ?", key.Generation).
		Where("status = ?", inviteeAwardTaskStatusPending).
		Set("attempts = attempts + 1").
		Set("next_attempt_at = ?", nextAttemptAt).
		Set("last_error = ?", lastError).
		Set("updated_at = now()").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("mark invitee award task failed, invitee_uuid: %s, error: %w", key.InviteeUUID, err)
	}
	return nil
}
