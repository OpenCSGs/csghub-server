package database

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/common/errorx"
)

// Check the stored deadline after waiting for the scoped row lock. A transaction
// timestamp would miss expiration while waiting. Metadata-only edits can keep
// an unchanged deadline. Only rotation can renew an expired credential.
func checkExpirationEdit(ctx context.Context, row *bun.SelectQuery, next time.Time) error {
	if row.Dialect().Name() != dialect.SQLite {
		row.For("UPDATE")
	}
	var current AccessToken
	if err := row.Column("expired_at").Scan(ctx, &current); err != nil {
		return err
	}
	if current.ExpiredAt.Equal(next) {
		return nil
	}
	now := time.Now()
	if (!next.IsZero() && !next.After(now)) || (!current.ExpiredAt.IsZero() && !current.ExpiredAt.After(now)) {
		return errorx.ReqParamInvalid(errors.New("expired credentials require rotation"), nil)
	}
	return nil
}
