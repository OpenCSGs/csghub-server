package database

import (
	"context"

	"opencsg.com/csghub-server/common/types"
)

// ListPaidSubscribers counts and paginates the same set of period-scoped subscriber totals.
func (db *Operator) ListPaidSubscribers(ctx context.Context, sku types.SKUType, page types.PageOpts, period types.PaidSubscriberPeriod) ([]types.PaidSubscriber, int, error) {
	var records []struct {
		types.PaidSubscriber `bun:",embed"`
		Total                int
	}
	err := db.Core.NewRaw(`WITH paid AS (
        SELECT b.user_uuid, MAX(b.id) AS last_bill_id, SUM(b.amount_paid) AS settled_amount
        FROM account_subscription_bills b
        JOIN users u ON u.uuid = b.user_uuid AND u.deleted_at IS NULL
        WHERE b.sku_type = ? AND b.status = ? AND b.amount_paid > 0
          AND b.created_at >= ? AND b.created_at < ?
        GROUP BY b.user_uuid
    ), page AS (
        SELECT * FROM paid ORDER BY last_bill_id DESC LIMIT ? OFFSET ?
    )
    SELECT counts.total, page.user_uuid, page.settled_amount, u.username, u.email, u.phone,
           u.phone_area, u.created_at AS registered_at, bill.created_at AS last_paid_at,
           bill.resource_id, bill.period_start, bill.period_end
    FROM (SELECT COUNT(*) AS total FROM paid) counts
    LEFT JOIN page ON TRUE
    LEFT JOIN users u ON u.uuid = page.user_uuid
    LEFT JOIN account_subscription_bills bill ON bill.id = page.last_bill_id
    ORDER BY page.last_bill_id DESC`, sku, types.BillingStatusPaid, period.StartTime, period.EndTime,
		page.PageSize, (page.Page-1)*page.PageSize).Scan(ctx, &records)
	if err != nil {
		return nil, 0, err
	}

	// The count row survives an empty page, including a page beyond the last subscriber.
	rows := make([]types.PaidSubscriber, 0, len(records))
	for _, record := range records {
		if record.UserUUID != "" {
			rows = append(rows, record.PaidSubscriber)
		}
	}
	return rows, records[0].Total, nil
}
