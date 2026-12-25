package database_test

import (
	"context"
	"opencsg.com/csghub-server/common/testutil"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestEdgeSettlementStore_BusinessFlowAndAggregateMapping verifies business decisions and ordered SQL calls without PostgreSQL.
func TestEdgeSettlementStore_BusinessFlowAndAggregateMapping(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesEdgeServingSettlementTestContracts)
	ctx := context.TODO()
	store := database.NewEdgeSettlementStoreWithDB(db)
	totals, err := store.MonthTotals(ctx, "owner-st", "")
	require.NoError(t, err)
	require.Len(t, totals, 2)
	oct, sep := totals[0], totals[1]
	require.Equal(t, "2026-10", oct.Month)
	require.Equal(t, int64(2), oct.Requests)
	require.Equal(t, int64(13501), oct.Amount)      // 13500.6 -> 13501
	require.Equal(t, int64(10801), oct.OwnerAmount) // 10800.5 -> 10801 (half away from zero)
	require.Equal(t, "owner-st-name", oct.OwnerUsername)
	require.Equal(t, "2026-09", sep.Month)
	require.Equal(t, int64(3), sep.Requests)
	require.Equal(t, int64(2), sep.Amount)
	require.Equal(t, int64(1), sep.OwnerAmount)
	require.Equal(t, int64(300), sep.PromptTokens)

	octAll, err := store.MonthTotals(ctx, "", "2026-10")
	require.NoError(t, err)
	require.Len(t, octAll, 2)
	require.Equal(t, "owner-st", octAll[0].OwnerUUID, "richest owner first")

	settle := func(month string) (*database.EdgeServingSettlement, error) {
		st := &database.EdgeServingSettlement{OwnerUUID: "owner-st", Month: month, Reference: "TX-" + month, SettledByUsername: "admin"}
		return st, store.Settle(ctx, st)
	}
	st, err := settle("2026-09")
	require.NoError(t, err)
	require.Equal(t, int64(1), st.OwnerAmount)
	require.Equal(t, int64(2), st.Amount)
	require.Equal(t, int64(1), st.PlatformAmount)
	require.Equal(t, types.EdgeSettlementActive, st.Status)
	require.NotZero(t, st.ID)

	_, err = settle("2026-09")
	require.ErrorIs(t, err, database.ErrEdgeMonthSettled)
	_, err = settle("2026-08")
	require.ErrorIs(t, err, database.ErrEdgeNothingToSettle)

	revoked, err := store.Revoke(ctx, st.ID, "admin-uuid", "admin", "wrong account", time.Now())
	require.NoError(t, err)
	require.Equal(t, types.EdgeSettlementRevoked, revoked.Status)
	require.Equal(t, "wrong account", revoked.RevokeReason)
	_, err = store.Revoke(ctx, st.ID, "admin-uuid", "admin", "again", time.Now())
	require.ErrorIs(t, err, database.ErrEdgeSettlementNotActive)

	// Once revoked, the month can be settled again; both records stay.
	again, err := settle("2026-09")
	require.NoError(t, err)
	history, err := store.ListSettlements(ctx, database.EdgeSettlementFilter{OwnerUUID: "owner-st", Month: "2026-09"})
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, again.ID, history[0].ID)
	active, err := store.ListSettlements(ctx, database.EdgeSettlementFilter{OwnerUUID: "owner-st", ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)

	payees, err := store.Payees(ctx, []string{"owner-st"})
	require.NoError(t, err)
	require.Empty(t, payees)
	_, err = store.SetPayee(ctx, "owner-st", "Alipay a@b.c")
	require.NoError(t, err)
	_, err = store.SetPayee(ctx, "owner-st", "Bank 6222")
	require.NoError(t, err)
	payees, err = store.Payees(ctx, []string{"owner-st", "nobody"})
	require.NoError(t, err)
	require.Equal(t, "Bank 6222", payees["owner-st"].PayeeNote)
	require.Len(t, payees, 1)
}

// sqlFixturesEdgeServingSettlementTestContracts stores ordered SQL contracts beside their tests.
var sqlFixturesEdgeServingSettlementTestContracts = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectStatement_bf2b1fc":              `SELECT pg_advisory_xact_lock(hashtextextended('edge-settlement:owner-st:2026-09', 0))`,
		"selectEdgeServingSettlements_8788815": `SELECT EXISTS (SELECT "edge_serving_settlement"."id", "edge_serving_settlement"."owner_uuid", "edge_serving_settlement"."owner_username", "edge_serving_settlement"."month", "edge_serving_settlement"."requests", "edge_serving_settlement"."amount", "edge_serving_settlement"."owner_amount", "edge_serving_settlement"."platform_amount", "edge_serving_settlement"."currency", "edge_serving_settlement"."status", "edge_serving_settlement"."reference", "edge_serving_settlement"."note", "edge_serving_settlement"."settled_by_uuid", "edge_serving_settlement"."settled_by_username", "edge_serving_settlement"."settled_at", "edge_serving_settlement"."revoked_by_uuid", "edge_serving_settlement"."revoked_by_username", "edge_serving_settlement"."revoked_at", "edge_serving_settlement"."revoke_reason", "edge_serving_settlement"."created_at", "edge_serving_settlement"."updated_at" FROM "edge_serving_settlements" AS "edge_serving_settlement" WHERE (owner_uuid = 'owner-st' AND month = '2026-09' AND status = 'settled'))`,
		"selectStatement_78bce3b":              `SELECT u.owner_uuid AS owner_uuid, COALESCE(MAX(a.owner_username), '') AS owner_username, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month, COUNT(*) AS requests, COALESCE(SUM(u.prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(u.completion_tokens), 0) AS completion_tokens, ROUND(SUM(u.amount)::numeric)::bigint AS amount, ROUND(SUM(u.owner_earning)::numeric)::bigint AS owner_amount, MAX(u.currency) AS currency FROM edge_serving_usages AS u LEFT JOIN edge_serving_applications AS a ON a.id = u.application_id WHERE (u.owner_uuid = 'owner-st') AND (to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') = '2026-09') GROUP BY u.owner_uuid, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') ORDER BY month DESC, owner_amount DESC`,
		"insertEdgeServingSettlements_faf81bf": `INSERT INTO "edge_serving_settlements" ("id", "owner_uuid", "owner_username", "month", "requests", "amount", "owner_amount", "platform_amount", "currency", "status", "reference", "note", "settled_by_uuid", "settled_by_username", "settled_at", "revoked_by_uuid", "revoked_by_username", "revoked_at", "revoke_reason", "created_at", "updated_at") VALUES (DEFAULT, 'owner-st', 'owner-st-name', '2026-09', 3, 2, 1, 1, 'CNY', 'settled', 'TX-2026-09', '', '', 'admin', DEFAULT, '', '', DEFAULT, '', DEFAULT, DEFAULT) RETURNING *`,
	},
	Columns: map[string][]string{
		"statementFields_d14efec":              {"owner_uuid", "owner_username", "month", "requests", "prompt_tokens", "completion_tokens", "amount", "owner_amount", "currency"},
		"edgeServingSettlementsFields_51ccbc5": {"id", "owner_uuid", "owner_username", "month", "requests", "amount", "owner_amount", "platform_amount", "currency", "status", "reference", "note", "settled_by_uuid", "settled_by_username", "settled_at", "revoked_by_uuid", "revoked_by_username", "revoked_at", "revoke_reason", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestEdgeSettlementStore_BusinessFlowAndAggregateMapping": {
			"default": `[
{"sql":"SELECT u.owner_uuid AS owner_uuid, COALESCE(MAX(a.owner_username), '') AS owner_username, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month, COUNT(*) AS requests, COALESCE(SUM(u.prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(u.completion_tokens), 0) AS completion_tokens, ROUND(SUM(u.amount)::numeric)::bigint AS amount, ROUND(SUM(u.owner_earning)::numeric)::bigint AS owner_amount, MAX(u.currency) AS currency FROM edge_serving_usages AS u LEFT JOIN edge_serving_applications AS a ON a.id = u.application_id WHERE (u.owner_uuid = 'owner-st') GROUP BY u.owner_uuid, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') ORDER BY month DESC, owner_amount DESC","columns_ref":"statementFields_d14efec","rows":[
  ["owner-st","owner-st-name","2026-10",2,{"bytes":"MjAw"},{"bytes":"MTAw"},13501,10801,"CNY"],
  ["owner-st","owner-st-name","2026-09",3,{"bytes":"MzAw"},{"bytes":"MTUw"},2,1,"CNY"]
]},
{"sql":"SELECT u.owner_uuid AS owner_uuid, COALESCE(MAX(a.owner_username), '') AS owner_username, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month, COUNT(*) AS requests, COALESCE(SUM(u.prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(u.completion_tokens), 0) AS completion_tokens, ROUND(SUM(u.amount)::numeric)::bigint AS amount, ROUND(SUM(u.owner_earning)::numeric)::bigint AS owner_amount, MAX(u.currency) AS currency FROM edge_serving_usages AS u LEFT JOIN edge_serving_applications AS a ON a.id = u.application_id WHERE (to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') = '2026-10') GROUP BY u.owner_uuid, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') ORDER BY month DESC, owner_amount DESC","columns_ref":"statementFields_d14efec","rows":[
  ["owner-st","owner-st-name","2026-10",2,{"bytes":"MjAw"},{"bytes":"MTAw"},13501,10801,"CNY"],
  ["owner-other","owner-st-name","2026-10",1,{"bytes":"MTAw"},{"bytes":"NTA="},100,80,"CNY"]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bf2b1fc"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectEdgeServingSettlements_8788815"},
{"rows":[["owner-st","owner-st-name","2026-09",3,{"bytes":"MzAw"},{"bytes":"MTUw"},2,1,"CNY"]],"sql_ref":"selectStatement_78bce3b","columns_ref":"statementFields_d14efec"},
{"rows":[[1,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","settled","TX-2026-09","","","admin",{"clock_offset_us":48154},"","",null,"",{"clock_offset_us":48154},{"clock_offset_us":48154}]],"sql_ref":"insertEdgeServingSettlements_faf81bf","columns_ref":"edgeServingSettlementsFields_51ccbc5"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bf2b1fc"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectEdgeServingSettlements_8788815"},
{"tx":"rollback"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('edge-settlement:owner-st:2026-08', 0))"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"edge_serving_settlement\".\"id\", \"edge_serving_settlement\".\"owner_uuid\", \"edge_serving_settlement\".\"owner_username\", \"edge_serving_settlement\".\"month\", \"edge_serving_settlement\".\"requests\", \"edge_serving_settlement\".\"amount\", \"edge_serving_settlement\".\"owner_amount\", \"edge_serving_settlement\".\"platform_amount\", \"edge_serving_settlement\".\"currency\", \"edge_serving_settlement\".\"status\", \"edge_serving_settlement\".\"reference\", \"edge_serving_settlement\".\"note\", \"edge_serving_settlement\".\"settled_by_uuid\", \"edge_serving_settlement\".\"settled_by_username\", \"edge_serving_settlement\".\"settled_at\", \"edge_serving_settlement\".\"revoked_by_uuid\", \"edge_serving_settlement\".\"revoked_by_username\", \"edge_serving_settlement\".\"revoked_at\", \"edge_serving_settlement\".\"revoke_reason\", \"edge_serving_settlement\".\"created_at\", \"edge_serving_settlement\".\"updated_at\" FROM \"edge_serving_settlements\" AS \"edge_serving_settlement\" WHERE (owner_uuid = 'owner-st' AND month = '2026-08' AND status = 'settled'))"},
{"rows":[],"sql":"SELECT u.owner_uuid AS owner_uuid, COALESCE(MAX(a.owner_username), '') AS owner_username, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') AS month, COUNT(*) AS requests, COALESCE(SUM(u.prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(u.completion_tokens), 0) AS completion_tokens, ROUND(SUM(u.amount)::numeric)::bigint AS amount, ROUND(SUM(u.owner_earning)::numeric)::bigint AS owner_amount, MAX(u.currency) AS currency FROM edge_serving_usages AS u LEFT JOIN edge_serving_applications AS a ON a.id = u.application_id WHERE (u.owner_uuid = 'owner-st') AND (to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') = '2026-08') GROUP BY u.owner_uuid, to_char(u.created_at::timestamptz AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM') ORDER BY month DESC, owner_amount DESC","columns_ref":"statementFields_d14efec"},
{"tx":"rollback"},
{"rows":[[1,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","revoked","TX-2026-09","","","admin",{"clock_offset_us":48154},"admin-uuid","admin",{"time":"2026-11-14T09:16:41.991407Z"},"wrong account",{"clock_offset_us":48154},{"time":"2026-11-14T09:16:41.991407Z"}]],"sql":"UPDATE \"edge_serving_settlements\" AS \"edge_serving_settlement\" SET status = 'revoked', revoked_by_uuid = 'admin-uuid', revoked_by_username = 'admin', revoked_at = '{{timestamp}}', revoke_reason = 'wrong account', updated_at = '{{timestamp}}' WHERE (id = 1 AND status = 'settled') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:41.991407+00:00"},{"kind":"timestamp","value":"2026-11-14 09:16:41.991407+00:00"}],"columns_ref":"edgeServingSettlementsFields_51ccbc5"},
{"rows":[],"sql":"UPDATE \"edge_serving_settlements\" AS \"edge_serving_settlement\" SET status = 'revoked', revoked_by_uuid = 'admin-uuid', revoked_by_username = 'admin', revoked_at = '{{timestamp}}', revoke_reason = 'again', updated_at = '{{timestamp}}' WHERE (id = 1 AND status = 'settled') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:41.991664+00:00"},{"kind":"timestamp","value":"2026-11-14 09:16:41.991664+00:00"}],"columns_ref":"edgeServingSettlementsFields_51ccbc5"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_bf2b1fc"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectEdgeServingSettlements_8788815"},
{"rows":[["owner-st","owner-st-name","2026-09",3,{"bytes":"MzAw"},{"bytes":"MTUw"},2,1,"CNY"]],"sql_ref":"selectStatement_78bce3b","columns_ref":"statementFields_d14efec"},
{"rows":[[2,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","settled","TX-2026-09","","","admin",{"clock_offset_us":51792},"","",null,"",{"clock_offset_us":51792},{"clock_offset_us":51792}]],"sql_ref":"insertEdgeServingSettlements_faf81bf","columns_ref":"edgeServingSettlementsFields_51ccbc5"},
{"tx":"commit"},
{"sql":"SELECT \"edge_serving_settlement\".\"id\", \"edge_serving_settlement\".\"owner_uuid\", \"edge_serving_settlement\".\"owner_username\", \"edge_serving_settlement\".\"month\", \"edge_serving_settlement\".\"requests\", \"edge_serving_settlement\".\"amount\", \"edge_serving_settlement\".\"owner_amount\", \"edge_serving_settlement\".\"platform_amount\", \"edge_serving_settlement\".\"currency\", \"edge_serving_settlement\".\"status\", \"edge_serving_settlement\".\"reference\", \"edge_serving_settlement\".\"note\", \"edge_serving_settlement\".\"settled_by_uuid\", \"edge_serving_settlement\".\"settled_by_username\", \"edge_serving_settlement\".\"settled_at\", \"edge_serving_settlement\".\"revoked_by_uuid\", \"edge_serving_settlement\".\"revoked_by_username\", \"edge_serving_settlement\".\"revoked_at\", \"edge_serving_settlement\".\"revoke_reason\", \"edge_serving_settlement\".\"created_at\", \"edge_serving_settlement\".\"updated_at\" FROM \"edge_serving_settlements\" AS \"edge_serving_settlement\" WHERE (owner_uuid = 'owner-st') AND (month = '2026-09') ORDER BY \"id\" DESC","columns_ref":"edgeServingSettlementsFields_51ccbc5","rows":[
  [2,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","settled","TX-2026-09","","","admin",{"clock_offset_us":51792},"","",null,"",{"clock_offset_us":51792},{"clock_offset_us":51792}],
  [1,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","revoked","TX-2026-09","","","admin",{"clock_offset_us":48154},"admin-uuid","admin",{"time":"2026-11-14T09:16:41.991407Z"},"wrong account",{"clock_offset_us":48154},{"time":"2026-11-14T09:16:41.991407Z"}]
]},
{"rows":[[2,"owner-st","owner-st-name",{"bytes":"MjAyNi0wOQ=="},3,2,1,1,"CNY","settled","TX-2026-09","","","admin",{"clock_offset_us":51792},"","",null,"",{"clock_offset_us":51792},{"clock_offset_us":51792}]],"sql":"SELECT \"edge_serving_settlement\".\"id\", \"edge_serving_settlement\".\"owner_uuid\", \"edge_serving_settlement\".\"owner_username\", \"edge_serving_settlement\".\"month\", \"edge_serving_settlement\".\"requests\", \"edge_serving_settlement\".\"amount\", \"edge_serving_settlement\".\"owner_amount\", \"edge_serving_settlement\".\"platform_amount\", \"edge_serving_settlement\".\"currency\", \"edge_serving_settlement\".\"status\", \"edge_serving_settlement\".\"reference\", \"edge_serving_settlement\".\"note\", \"edge_serving_settlement\".\"settled_by_uuid\", \"edge_serving_settlement\".\"settled_by_username\", \"edge_serving_settlement\".\"settled_at\", \"edge_serving_settlement\".\"revoked_by_uuid\", \"edge_serving_settlement\".\"revoked_by_username\", \"edge_serving_settlement\".\"revoked_at\", \"edge_serving_settlement\".\"revoke_reason\", \"edge_serving_settlement\".\"created_at\", \"edge_serving_settlement\".\"updated_at\" FROM \"edge_serving_settlements\" AS \"edge_serving_settlement\" WHERE (owner_uuid = 'owner-st') AND (status = 'settled') ORDER BY \"id\" DESC","columns_ref":"edgeServingSettlementsFields_51ccbc5"},
{"columns":["owner_uuid","payee_note","updated_at"],"rows":[],"sql":"SELECT \"edge_serving_payee\".\"owner_uuid\", \"edge_serving_payee\".\"payee_note\", \"edge_serving_payee\".\"updated_at\" FROM \"edge_serving_payees\" AS \"edge_serving_payee\" WHERE (owner_uuid IN ('owner-st'))"},
{"affected":1,"sql":"INSERT INTO \"edge_serving_payees\" AS \"edge_serving_payee\" (\"owner_uuid\", \"payee_note\", \"updated_at\") VALUES ('owner-st', 'Alipay a@b.c', '{{timestamp}}') ON CONFLICT (owner_uuid) DO UPDATE SET payee_note = EXCLUDED.payee_note, updated_at = EXCLUDED.updated_at","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:41.993817+00:00"}]},
{"affected":1,"sql":"INSERT INTO \"edge_serving_payees\" AS \"edge_serving_payee\" (\"owner_uuid\", \"payee_note\", \"updated_at\") VALUES ('owner-st', 'Bank 6222', '{{timestamp}}') ON CONFLICT (owner_uuid) DO UPDATE SET payee_note = EXCLUDED.payee_note, updated_at = EXCLUDED.updated_at","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:41.994015+00:00"}]},
{"columns":["owner_uuid","payee_note","updated_at"],"rows":[["owner-st","Bank 6222",{"time":"2026-11-14T09:16:41.994015Z"}]],"sql":"SELECT \"edge_serving_payee\".\"owner_uuid\", \"edge_serving_payee\".\"payee_note\", \"edge_serving_payee\".\"updated_at\" FROM \"edge_serving_payees\" AS \"edge_serving_payee\" WHERE (owner_uuid IN ('owner-st', 'nobody'))"}
]`,
		},
	},
})
