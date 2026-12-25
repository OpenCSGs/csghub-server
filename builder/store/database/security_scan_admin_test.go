package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

// TestSecurityScanAuditKeepsExpiredWaiverAndOriginalFinding checks security Scan Audit Keeps Expired Waiver And Original Finding with isolated SQL expectations.
func TestSecurityScanAuditKeepsExpiredWaiverAndOriginalFinding(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesSecurityScanAdmin)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	store := database.NewSecurityScanStoreWithDB(db)
	run := &database.SecurityScanRun{ID: "scan-audit-run", RunKey: "scan-audit-run", RepositoryID: 601}
	job := database.SecurityScanJob{ID: "scan-audit-job", RunID: run.ID, Status: "pending",
		ConfigJSON: json.RawMessage(`{}`), CapabilitiesJSON: json.RawMessage(`{}`)}
	_, _, err := store.CreateSnapshot(ctx, run, nil, []database.SecurityScanJob{job})
	require.NoError(t, err)
	require.NoError(t, store.FinishJob(ctx, job.ID, database.SecurityScanJobResult{
		Status: "completed", Findings: []database.SecurityScanFinding{{JobID: job.ID, Description: "original"}},
	}))
	page := database.SecurityScanPage{Limit: 20}
	findings, err := store.ScanFindings(ctx, run.ID, page)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	id := findings[0].ID
	expires := time.Now().Add(-time.Hour).Truncate(time.Second)
	waiver := database.SecurityScanAction{FindingID: id, ActorID: 42, Action: "waive",
		NewStatus: "waived", Reason: "temporary exception", ExpiresAt: expires.Unix()}
	require.ErrorIs(t, store.RecordScanAction(ctx, "another-run", &waiver), sql.ErrNoRows)
	// Seed a historical waiver: new requests correctly reject already expired waivers.
	waiver.PreviousStatus = "open"
	waiver.CreatedAt = expires.Add(-time.Hour)
	waiver.UpdatedAt = waiver.CreatedAt
	_, err = db.Core.NewInsert().Model(&waiver).Returning("*").Exec(ctx)
	require.NoError(t, err)

	review := database.SecurityScanAction{FindingID: id, ActorID: 43, Action: "review",
		NewStatus: "reviewed", Reason: "checked again"}
	renewal := database.SecurityScanAction{FindingID: id, ActorID: 44, Action: "waive",
		NewStatus: "waived", Reason: "renewal", ExpiresAt: expires.Unix()}
	require.NoError(t, store.RecordScanAction(ctx, run.ID, &review))
	require.ErrorIs(t, store.RecordScanAction(ctx, run.ID, &renewal), database.ErrScanWaiverExpired)
	require.Equal(t, "open", review.PreviousStatus)
	require.Equal(t, "reviewed", review.NewStatus)
	require.False(t, review.CreatedAt.Before(expires))
	actions, err := store.ScanActions(ctx, run.ID, id, page)
	require.NoError(t, err)
	require.Len(t, actions, 2)
	require.Equal(t, int64(42), actions[1].ActorID)
	require.Equal(t, "temporary exception", actions[1].Reason)
	require.Equal(t, expires.Unix(), actions[1].ExpiresAt)
	var original database.SecurityScanFinding
	require.NoError(t, db.Core.NewSelect().Model(&original).Where("id = ?", id).Scan(ctx))
	require.Equal(t, "original", original.Description)
}

// TestSecurityScanActionsUseCurrentWaiverExpiry checks business outcomes and ordered SQL calls with mocks.
func TestSecurityScanActionsUseCurrentWaiverExpiry(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSecurityScanAdmin)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	store := database.NewSecurityScanStoreWithDB(db)
	run := &database.SecurityScanRun{ID: "scan-audit-run", RunKey: "scan-audit-run", RepositoryID: 601}
	job := database.SecurityScanJob{ID: "scan-audit-job", RunID: run.ID, Status: "pending",
		ConfigJSON: json.RawMessage(`{}`), CapabilitiesJSON: json.RawMessage(`{}`)}
	_, _, err := store.CreateSnapshot(ctx, run, nil, []database.SecurityScanJob{job})
	require.NoError(t, err)
	require.NoError(t, store.FinishJob(ctx, job.ID, database.SecurityScanJobResult{
		Status: "completed", Findings: []database.SecurityScanFinding{{JobID: job.ID, Description: "original"}},
	}))
	page := database.SecurityScanPage{Limit: 20}
	findings, err := store.ScanFindings(ctx, run.ID, page)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	id := findings[0].ID
	expires := time.Now().Add(time.Hour).Truncate(time.Second)
	waiver := database.SecurityScanAction{FindingID: id, ActorID: 42, Action: "waive",
		NewStatus: "waived", Reason: "temporary exception", ExpiresAt: expires.Unix()}
	require.ErrorIs(t, store.RecordScanAction(ctx, "another-run", &waiver), sql.ErrNoRows)
	require.NoError(t, store.RecordScanAction(ctx, run.ID, &waiver))
	require.Equal(t, "open", waiver.PreviousStatus)

	// Return an expired prior waiver without waiting for wall-clock time to pass.
	expires = time.Now().Add(-time.Hour).Truncate(time.Second)
	_, err = db.Core.NewUpdate().Model((*database.SecurityScanAction)(nil)).Set("expires_at = ?", expires.Unix()).Where("finding_id = ?", id).Exec(ctx)
	require.NoError(t, err)

	review := database.SecurityScanAction{FindingID: id, ActorID: 43, Action: "review",
		NewStatus: "reviewed", Reason: "checked again"}
	renewal := database.SecurityScanAction{FindingID: id, ActorID: 44, Action: "waive",
		NewStatus: "waived", Reason: "renewal", ExpiresAt: expires.Unix()}
	require.ErrorIs(t, store.RecordScanAction(ctx, run.ID, &renewal), database.ErrScanWaiverExpired)
	require.NoError(t, store.RecordScanAction(ctx, run.ID, &review))
	require.Equal(t, "open", review.PreviousStatus)
	require.Equal(t, "reviewed", review.NewStatus)
	require.False(t, review.CreatedAt.Before(expires))
	actions, err := store.ScanActions(ctx, run.ID, id, page)
	require.NoError(t, err)
	require.Len(t, actions, 2)
	require.Equal(t, int64(42), actions[1].ActorID)
	require.Equal(t, "temporary exception", actions[1].Reason)
	require.Equal(t, expires.Unix(), actions[1].ExpiresAt)
	var original database.SecurityScanFinding
	require.NoError(t, db.Core.NewSelect().Model(&original).Where("id = ?", id).Scan(ctx))
	require.Equal(t, "original", original.Description)
}

// sqlFixturesSecurityScanAdmin shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSecurityScanAdmin = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertSecurityScanRuns_be50efe":     `INSERT INTO "security_scan_runs" AS "security_scan_run" ("id", "run_key", "repository_id", "asset_type", "commit_sha", "branch", "trigger", "status", "risk", "error", "created_at", "updated_at") VALUES ('scan-audit-run', 'scan-audit-run', 601, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (run_key) DO NOTHING RETURNING "error", "created_at", "updated_at"`,
		"insertSecurityScanJobs_1a53e09":     `INSERT INTO "security_scan_jobs" ("id", "run_id", "plugin_id", "config_version", "plugin_name", "package_version", "package_digest", "config_json", "capabilities_json", "provider_job_id", "status", "error", "log_summary", "fetch_expires_at", "created_at", "updated_at") VALUES ('scan-audit-job', 'scan-audit-run', 0, 0, '', '', '', '{}', '{}', DEFAULT, 'pending', DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT) RETURNING "provider_job_id", "error", "log_summary", "created_at", "updated_at"`,
		"updateSecurityScanJobs_24164b2":     `UPDATE "security_scan_jobs" AS "security_scan_job" SET status = 'completed', log_summary = '', error = '', updated_at = '{{timestamp}}' WHERE (id = 'scan-audit-job' AND status IN ('pending', 'running'))`,
		"insertSecurityScanFindings_1a9c181": `INSERT INTO "security_scan_findings" ("id", "job_id", "rule_id", "category", "severity", "path", "line", "description", "remediation", "created_at", "updated_at") VALUES (DEFAULT, 'scan-audit-job', '', '', '', '', DEFAULT, 'original', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "line", "remediation", "created_at", "updated_at"`,
		"selectStatement_810ddda":            `SELECT f.id, f.job_id, f.severity, f.category, f.path, f.line, a.new_status AS status, a.expires_at FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id LEFT JOIN security_scan_actions AS a ON a.id = (SELECT MAX(sa.id) FROM security_scan_actions AS sa WHERE sa.finding_id = f.id) WHERE (j.run_id = 'scan-audit-run') ORDER BY f.id ASC LIMIT 20`,
		"selectStatement_6eb08de":            `SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'scan-audit-run' AND f.id = 2) FOR UPDATE OF f`,
		"selectSecurityScanActions_917098d":  `SELECT "security_scan_action"."id", "security_scan_action"."finding_id", "security_scan_action"."action", "security_scan_action"."previous_status", "security_scan_action"."new_status", "security_scan_action"."actor_id", "security_scan_action"."reason", "security_scan_action"."expires_at", "security_scan_action"."created_at", "security_scan_action"."updated_at" FROM "security_scan_actions" AS "security_scan_action" WHERE (finding_id = 2) ORDER BY "id" DESC LIMIT 1`,
		"selectStatement_2dc306d":            `SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'another-run' AND f.id = 1) FOR UPDATE OF f`,
		"insertSecurityScanActions_c85ec29":  `INSERT INTO "security_scan_actions" ("id", "finding_id", "action", "previous_status", "new_status", "actor_id", "reason", "expires_at", "created_at", "updated_at") VALUES (DEFAULT, 1, 'waive', 'open', 'waived', 42, 'temporary exception', {{unix}}, '{{timestamp}}', '{{timestamp}}') RETURNING *`,
		"selectStatement_8cc5692":            `SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'scan-audit-run' AND f.id = 1) FOR UPDATE OF f`,
		"selectSecurityScanActions_8a1f1df":  `SELECT "security_scan_action"."id", "security_scan_action"."finding_id", "security_scan_action"."action", "security_scan_action"."previous_status", "security_scan_action"."new_status", "security_scan_action"."actor_id", "security_scan_action"."reason", "security_scan_action"."expires_at", "security_scan_action"."created_at", "security_scan_action"."updated_at" FROM "security_scan_actions" AS "security_scan_action" WHERE (finding_id = 1) ORDER BY "id" DESC LIMIT 1`,
		"insertSecurityScanActions_8133f8b":  `INSERT INTO "security_scan_actions" ("id", "finding_id", "action", "previous_status", "new_status", "actor_id", "reason", "expires_at", "created_at", "updated_at") VALUES (DEFAULT, 1, 'review', 'open', 'reviewed', 43, 'checked again', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *`,
		"selectStatement_e5113e0":            `SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'scan-audit-run' AND f.id = 1)`,
		"selectSecurityScanActions_d74559e":  `SELECT "security_scan_action"."id", "security_scan_action"."finding_id", "security_scan_action"."action", "security_scan_action"."previous_status", "security_scan_action"."new_status", "security_scan_action"."actor_id", "security_scan_action"."reason", "security_scan_action"."expires_at", "security_scan_action"."created_at", "security_scan_action"."updated_at" FROM "security_scan_actions" AS "security_scan_action" WHERE (finding_id = 1) ORDER BY "id" DESC LIMIT 20`,
		"selectSecurityScanFindings_b0ff8b4": `SELECT "security_scan_finding"."id", "security_scan_finding"."job_id", "security_scan_finding"."rule_id", "security_scan_finding"."category", "security_scan_finding"."severity", "security_scan_finding"."path", "security_scan_finding"."line", "security_scan_finding"."description", "security_scan_finding"."remediation", "security_scan_finding"."created_at", "security_scan_finding"."updated_at" FROM "security_scan_findings" AS "security_scan_finding" WHERE (id = 1)`,
	},
	Columns: map[string][]string{
		"securityScanActionsFields_d9d0711":  {"id", "finding_id", "action", "previous_status", "new_status", "actor_id", "reason", "expires_at", "created_at", "updated_at"},
		"securityScanFindingsFields_2230314": {"id", "job_id", "rule_id", "category", "severity", "path", "line", "description", "remediation", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestSecurityScanAuditKeepsExpiredWaiverAndOriginalFinding": {
			"saas": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-8268},{"clock_offset_us":-8268}]],"sql_ref":"insertSecurityScanRuns_be50efe"},
{"columns":["provider_job_id","error","log_summary","created_at","updated_at"],"rows":[[null,null,null,{"clock_offset_us":-8268},{"clock_offset_us":-8268}]],"sql_ref":"insertSecurityScanJobs_1a53e09"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.603575+00:00"}],"sql_ref":"updateSecurityScanJobs_24164b2"},
{"columns":["id","line","remediation","created_at","updated_at"],"rows":[[2,null,null,{"clock_offset_us":-8268},{"clock_offset_us":-8268}]],"sql_ref":"insertSecurityScanFindings_1a9c181"},
{"tx":"commit"},
{"columns":["id","job_id","severity","category","path","line","status","expires_at"],"rows":[[2,"scan-audit-job","","","",null,null,null]],"sql_ref":"selectStatement_810ddda"},
{"tx":"begin"},
{"columns":["id"],"rows":[],"sql":"SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'another-run' AND f.id = 2) FOR UPDATE OF f"},
{"tx":"rollback"},
{"rows":[[3,2,"waive","open","waived",42,"temporary exception",1794585379,{"time":"2026-11-13T14:56:19Z"},{"time":"2026-11-13T14:56:19Z"}]],"sql":"INSERT INTO \"security_scan_actions\" (\"id\", \"finding_id\", \"action\", \"previous_status\", \"new_status\", \"actor_id\", \"reason\", \"expires_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'waive', 'open', 'waived', 42, 'temporary exception', {{unix}}, '{{timestamp}}', '{{timestamp}}') RETURNING *","bindings":[{"kind":"unix","value":"1794585379"},{"kind":"timestamp","value":"2026-11-13 14:56:19+00:00"},{"kind":"timestamp","value":"2026-11-13 14:56:19+00:00"}],"columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"begin"},
{"columns":["id"],"rows":[[2]],"sql_ref":"selectStatement_6eb08de"},
{"rows":[[3,2,"waive","open","waived",42,"temporary exception",1794585379,{"time":"2026-11-13T14:56:19Z"},{"time":"2026-11-13T14:56:19Z"}]],"sql_ref":"selectSecurityScanActions_917098d","columns_ref":"securityScanActionsFields_d9d0711"},
{"rows":[[4,2,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:56:19.606007Z"},{"time":"2026-11-13T16:56:19.606007Z"}]],"sql":"INSERT INTO \"security_scan_actions\" (\"id\", \"finding_id\", \"action\", \"previous_status\", \"new_status\", \"actor_id\", \"reason\", \"expires_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'review', 'open', 'reviewed', 43, 'checked again', DEFAULT, '{{timestamp}}', '{{timestamp}}') RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.606007+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.606007+00:00"}],"columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id"],"rows":[[2]],"sql_ref":"selectStatement_6eb08de"},
{"rows":[[4,2,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:56:19.606007Z"},{"time":"2026-11-13T16:56:19.606007Z"}]],"sql_ref":"selectSecurityScanActions_917098d","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"rollback"},
{"columns":["id"],"rows":[[2]],"sql":"SELECT f.id FROM security_scan_findings AS f JOIN security_scan_jobs AS j ON j.id = f.job_id WHERE (j.run_id = 'scan-audit-run' AND f.id = 2)"},
{"sql":"SELECT \"security_scan_action\".\"id\", \"security_scan_action\".\"finding_id\", \"security_scan_action\".\"action\", \"security_scan_action\".\"previous_status\", \"security_scan_action\".\"new_status\", \"security_scan_action\".\"actor_id\", \"security_scan_action\".\"reason\", \"security_scan_action\".\"expires_at\", \"security_scan_action\".\"created_at\", \"security_scan_action\".\"updated_at\" FROM \"security_scan_actions\" AS \"security_scan_action\" WHERE (finding_id = 2) ORDER BY \"id\" DESC LIMIT 20","columns_ref":"securityScanActionsFields_d9d0711","rows":[
  [4,2,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:56:19.606007Z"},{"time":"2026-11-13T16:56:19.606007Z"}],
  [3,2,"waive","open","waived",42,"temporary exception",1794585379,{"time":"2026-11-13T14:56:19Z"},{"time":"2026-11-13T14:56:19Z"}]
]},
{"rows":[[2,"scan-audit-job","","","","",null,"original",null,{"clock_offset_us":-8268},{"clock_offset_us":-8268}]],"sql":"SELECT \"security_scan_finding\".\"id\", \"security_scan_finding\".\"job_id\", \"security_scan_finding\".\"rule_id\", \"security_scan_finding\".\"category\", \"security_scan_finding\".\"severity\", \"security_scan_finding\".\"path\", \"security_scan_finding\".\"line\", \"security_scan_finding\".\"description\", \"security_scan_finding\".\"remediation\", \"security_scan_finding\".\"created_at\", \"security_scan_finding\".\"updated_at\" FROM \"security_scan_findings\" AS \"security_scan_finding\" WHERE (id = 2)","columns_ref":"securityScanFindingsFields_2230314"}
]`,
			"default": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-9383},{"clock_offset_us":-9383}]],"sql_ref":"insertSecurityScanRuns_be50efe"},
{"columns":["provider_job_id","error","log_summary","created_at","updated_at"],"rows":[[null,null,null,{"clock_offset_us":-9383},{"clock_offset_us":-9383}]],"sql_ref":"insertSecurityScanJobs_1a53e09"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.266329+00:00"}],"sql_ref":"updateSecurityScanJobs_24164b2"},
{"columns":["id","line","remediation","created_at","updated_at"],"rows":[[1,null,null,{"clock_offset_us":-9383},{"clock_offset_us":-9383}]],"sql_ref":"insertSecurityScanFindings_1a9c181"},
{"tx":"commit"},
{"columns":["id","job_id","severity","category","path","line","status","expires_at"],"rows":[[1,"scan-audit-job","","","",null,null,null]],"sql_ref":"selectStatement_810ddda"},
{"tx":"begin"},
{"columns":["id"],"rows":[],"sql_ref":"selectStatement_2dc306d"},
{"tx":"rollback"},
{"rows":[[1,1,"waive","open","waived",42,"temporary exception",1794585244,{"time":"2026-11-13T14:54:04Z"},{"time":"2026-11-13T14:54:04Z"}]],"bindings":[{"kind":"unix","value":"1794585244"},{"kind":"timestamp","value":"2026-11-13 14:54:04+00:00"},{"kind":"timestamp","value":"2026-11-13 14:54:04+00:00"}],"sql_ref":"insertSecurityScanActions_c85ec29","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_8cc5692"},
{"rows":[[1,1,"waive","open","waived",42,"temporary exception",1794585244,{"time":"2026-11-13T14:54:04Z"},{"time":"2026-11-13T14:54:04Z"}]],"sql_ref":"selectSecurityScanActions_8a1f1df","columns_ref":"securityScanActionsFields_d9d0711"},
{"rows":[[2,1,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:54:04.269173Z"},{"time":"2026-11-13T16:54:04.269173Z"}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.269173+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.269173+00:00"}],"sql_ref":"insertSecurityScanActions_8133f8b","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_8cc5692"},
{"rows":[[2,1,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:54:04.269173Z"},{"time":"2026-11-13T16:54:04.269173Z"}]],"sql_ref":"selectSecurityScanActions_8a1f1df","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"rollback"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_e5113e0"},
{"sql_ref":"selectSecurityScanActions_d74559e","columns_ref":"securityScanActionsFields_d9d0711","rows":[
  [2,1,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-13T16:54:04.269173Z"},{"time":"2026-11-13T16:54:04.269173Z"}],
  [1,1,"waive","open","waived",42,"temporary exception",1794585244,{"time":"2026-11-13T14:54:04Z"},{"time":"2026-11-13T14:54:04Z"}]
]},
{"rows":[[1,"scan-audit-job","","","","",null,"original",null,{"clock_offset_us":-9383},{"clock_offset_us":-9383}]],"sql_ref":"selectSecurityScanFindings_b0ff8b4","columns_ref":"securityScanFindingsFields_2230314"}
]`,
		},
		"TestSecurityScanActionsUseCurrentWaiverExpiry": {
			"default": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":2561},{"clock_offset_us":2561}]],"sql_ref":"insertSecurityScanRuns_be50efe"},
{"columns":["provider_job_id","error","log_summary","created_at","updated_at"],"rows":[[null,null,null,{"clock_offset_us":2561},{"clock_offset_us":2561}]],"sql_ref":"insertSecurityScanJobs_1a53e09"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:04.735798+00:00"}],"sql_ref":"updateSecurityScanJobs_24164b2"},
{"columns":["id","line","remediation","created_at","updated_at"],"rows":[[1,null,null,{"clock_offset_us":2561},{"clock_offset_us":2561}]],"sql_ref":"insertSecurityScanFindings_1a9c181"},
{"tx":"commit"},
{"columns":["id","job_id","severity","category","path","line","status","expires_at"],"rows":[[1,"scan-audit-job","","","",null,null,null]],"sql_ref":"selectStatement_810ddda"},
{"tx":"begin"},
{"columns":["id"],"rows":[],"sql_ref":"selectStatement_2dc306d"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_8cc5692"},
{"rows":[],"sql_ref":"selectSecurityScanActions_8a1f1df","columns_ref":"securityScanActionsFields_d9d0711"},
{"rows":[[1,1,"waive","open","waived",42,"temporary exception",1794639604,{"time":"2026-11-14T06:00:04.737967Z"},{"time":"2026-11-14T06:00:04.737967Z"}]],"bindings":[{"kind":"unix","value":"1794639604"},{"kind":"timestamp","value":"2026-11-14 06:00:04.737967+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:04.737967+00:00"}],"sql_ref":"insertSecurityScanActions_c85ec29","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"security_scan_actions\" AS \"security_scan_action\" SET expires_at = {{unix}} WHERE (finding_id = 1)","bindings":[{"kind":"unix","value":"1794632404"}]},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_8cc5692"},
{"rows":[[1,1,"waive","open","waived",42,"temporary exception",1794632404,{"time":"2026-11-14T06:00:04.737967Z"},{"time":"2026-11-14T06:00:04.737967Z"}]],"sql_ref":"selectSecurityScanActions_8a1f1df","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_8cc5692"},
{"rows":[[1,1,"waive","open","waived",42,"temporary exception",1794632404,{"time":"2026-11-14T06:00:04.737967Z"},{"time":"2026-11-14T06:00:04.737967Z"}]],"sql_ref":"selectSecurityScanActions_8a1f1df","columns_ref":"securityScanActionsFields_d9d0711"},
{"rows":[[2,1,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-14T06:00:04.73931Z"},{"time":"2026-11-14T06:00:04.73931Z"}]],"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:04.73931+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:04.73931+00:00"}],"sql_ref":"insertSecurityScanActions_8133f8b","columns_ref":"securityScanActionsFields_d9d0711"},
{"tx":"commit"},
{"columns":["id"],"rows":[[1]],"sql_ref":"selectStatement_e5113e0"},
{"sql_ref":"selectSecurityScanActions_d74559e","columns_ref":"securityScanActionsFields_d9d0711","rows":[
  [2,1,"review","open","reviewed",43,"checked again",null,{"time":"2026-11-14T06:00:04.73931Z"},{"time":"2026-11-14T06:00:04.73931Z"}],
  [1,1,"waive","open","waived",42,"temporary exception",1794632404,{"time":"2026-11-14T06:00:04.737967Z"},{"time":"2026-11-14T06:00:04.737967Z"}]
]},
{"rows":[[1,"scan-audit-job","","","","",null,"original",null,{"clock_offset_us":2561},{"clock_offset_us":2561}]],"sql_ref":"selectSecurityScanFindings_b0ff8b4","columns_ref":"securityScanFindingsFields_2230314"}
]`,
		},
	},
})
