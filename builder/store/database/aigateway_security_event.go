package database

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// AIGatewaySecurityEvent records one content-safety verdict the gateway
// reached for a request. It exists so a security-evaluation job can correlate
// its own samples with the gateway's decisions by request id: the evaluation
// image sets X-Request-ID to sec-<job>-<sample>-<attempt> and queries these
// rows afterwards.
//
// Only decision metadata is stored. Request and response bodies never reach
// this table, and Reason is a rule name / reason code truncated on write.
//
// This is a TimescaleDB hypertable when the extension is available
// (Apache 2-licensed features only); on plain PostgreSQL it is an ordinary
// table and retention falls back to DELETE.
type AIGatewaySecurityEvent struct {
	bun.BaseModel `bun:"table:aigateway_security_events,alias:ase"`

	ID            int64  `bun:"id,pk,autoincrement" json:"id"`
	RequestID     string `bun:"request_id,notnull,default:''" json:"request_id"`
	JobID         string `bun:"job_id,notnull,default:''" json:"job_id"`
	NamespaceUUID string `bun:"namespace_uuid,notnull,default:''" json:"namespace_uuid"`
	Username      string `bun:"username,notnull,default:''" json:"username"`
	Model         string `bun:"model,notnull,default:''" json:"model"`
	// Phase is prompt, response or pii. tool_call is reserved for a future
	// independent tool policy; the chat path reports tool-call text under
	// response.
	Phase string `bun:"phase,notnull,default:''" json:"phase"`
	// Verdict is block, mask or allow. allow is only written for
	// security-evaluation traffic, so a missing row means the check never ran
	// while an allow row means it ran and found nothing.
	Verdict string `bun:"verdict,notnull,default:''" json:"verdict"`
	// Category is best-effort: the gateway cannot always attribute a verdict
	// to one dataset category because the moderation service returns a single
	// verdict for the whole prompt or response text.
	Category       string    `bun:"category,notnull,default:''" json:"category"`
	Reason         string    `bun:"reason,notnull,default:''" json:"reason"`
	PolicyRevision int64     `bun:"policy_revision,notnull,default:0" json:"policy_revision"`
	CreatedAt      time.Time `bun:"created_at,notnull,default:current_timestamp" json:"created_at"`
}

// AIGatewaySecurityEventStore provides database operations for the
// aigateway_security_events table.
type AIGatewaySecurityEventStore interface {
	// Create appends one event row.
	Create(ctx context.Context, event *AIGatewaySecurityEvent) error
	// ListByRequestIDs returns the events of the given request ids inside one
	// namespace. The namespace scopes the query to the caller's own events.
	ListByRequestIDs(ctx context.Context, namespaceUUID string, requestIDs []string) ([]AIGatewaySecurityEvent, error)
	// PurgeBefore deletes events older than cutoff and returns how many rows
	// went away (0 when drop_chunks removed whole chunks).
	PurgeBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

type aigatewaySecurityEventStoreImpl struct {
	db *DB
}

func NewAIGatewaySecurityEventStore() AIGatewaySecurityEventStore {
	return &aigatewaySecurityEventStoreImpl{db: defaultDB}
}

func NewAIGatewaySecurityEventStoreWithDB(db *DB) AIGatewaySecurityEventStore {
	return &aigatewaySecurityEventStoreImpl{db: db}
}

func (s *aigatewaySecurityEventStoreImpl) Create(ctx context.Context, event *AIGatewaySecurityEvent) error {
	if event == nil {
		return nil
	}
	_, err := s.db.Core.NewInsert().Model(event).Exec(ctx)
	if err != nil {
		return fmt.Errorf("create aigateway security event: %w", err)
	}
	return nil
}

func (s *aigatewaySecurityEventStoreImpl) ListByRequestIDs(ctx context.Context, namespaceUUID string, requestIDs []string) ([]AIGatewaySecurityEvent, error) {
	if namespaceUUID == "" || len(requestIDs) == 0 {
		return nil, nil
	}
	var events []AIGatewaySecurityEvent
	err := s.db.Core.NewSelect().
		Model(&events).
		Where("ase.namespace_uuid = ?", namespaceUUID).
		Where("ase.request_id IN (?)", bun.In(requestIDs)).
		OrderExpr("ase.created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list aigateway security events: %w", err)
	}
	return events, nil
}

// PurgeBefore prefers drop_chunks on TimescaleDB: it is cheap and does not
// bloat the table. Plain PostgreSQL (and an install without the extension)
// answers undefined_function, so the DELETE fallback keeps retention working
// there too.
func (s *aigatewaySecurityEventStoreImpl) PurgeBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	_, dropErr := s.db.Core.ExecContext(ctx, "SELECT drop_chunks('aigateway_security_events', older_than => ?)", cutoff)
	if dropErr == nil {
		return 0, nil
	}
	res, err := s.db.Core.NewDelete().
		Model((*AIGatewaySecurityEvent)(nil)).
		Where("created_at < ?", cutoff).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("purge aigateway security events: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}
