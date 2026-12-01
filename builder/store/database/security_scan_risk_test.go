package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

// TestSecurityScanRiskNoticeRetriesAndDeduplicatesRescans checks security Scan Risk Notice Retries And Deduplicates Rescans with isolated SQL expectations.
func TestSecurityScanRiskNoticeRetriesAndDeduplicatesRescans(t *testing.T) {
	ctx := context.Background()
	db := tests.InitSQLMockDB(t, sqlFixturesSecurityScanRisk)
	store := database.NewSecurityScanStoreWithDB(db)
	for _, seed := range []struct{ id, sha string }{
		{"first-risk", "same-sha"},
		{"second-risk", "same-sha"},
		{"new-version-risk", "new-sha"},
	} {
		run := &database.SecurityScanRun{ID: seed.id, RunKey: seed.id, RepositoryID: 701,
			CommitSHA: seed.sha, Status: "running"}
		_, _, err := store.CreateSnapshot(ctx, run, nil, nil)
		require.NoError(t, err)
		require.NoError(t, store.CompleteRiskyScan(ctx, run.ID))
		require.NoError(t, store.CompleteRiskyScan(ctx, run.ID))
		require.NoError(t, store.SetRunResult(ctx, run.ID, "running", "unknown", ""))
		saved, err := store.GetRun(ctx, run.ID)
		require.NoError(t, err)
		require.Equal(t, "completed", saved.Status)
	}
	offline := errors.New("notification unavailable")
	require.ErrorIs(t, store.PublishScanRisk(ctx, "first-risk", func(_ context.Context, id string) error {
		require.Equal(t, "first-risk", id)
		return offline
	}), offline)
	var sent []string
	publish := func(_ context.Context, id string) error {
		sent = append(sent, id)
		return nil
	}
	for _, id := range []string{"second-risk", "first-risk", "second-risk", "new-version-risk"} {
		require.NoError(t, store.PublishScanRisk(ctx, id, publish))
	}
	require.Equal(t, []string{"first-risk", "new-version-risk"}, sent)
}

// sqlFixturesSecurityScanRisk shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSecurityScanRisk = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertSecurityScanRuns_0722f63":        `INSERT INTO "security_scan_runs" AS "security_scan_run" ("id", "run_key", "repository_id", "asset_type", "commit_sha", "branch", "trigger", "status", "risk", "error", "created_at", "updated_at") VALUES ('first-risk', 'first-risk', 701, '', 'same-sha', '', '', 'running', '', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (run_key) DO NOTHING RETURNING "error", "created_at", "updated_at"`,
		"updateSecurityScanRuns_2c8d0f0":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'completed', risk = 'risk', error = '', updated_at = '{{timestamp}}' WHERE (id = 'first-risk' AND status NOT IN ('completed', 'failed')) RETURNING repository_id, commit_sha`,
		"insertSecurityScanRiskNotices_577c594": `INSERT INTO "security_scan_risk_notices" AS "security_scan_risk_notice" ("repository_id", "commit_sha", "run_id", "published") VALUES (701, 'same-sha', 'first-risk', DEFAULT) ON CONFLICT (repository_id, commit_sha) DO NOTHING RETURNING "published"`,
		"updateSecurityScanRuns_dbcd639":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'running', risk = 'unknown', error = '', updated_at = '{{timestamp}}' WHERE (id = 'first-risk' AND status NOT IN ('completed', 'failed'))`,
		"selectSecurityScanRuns_6f94893":        `SELECT "security_scan_run"."id", "security_scan_run"."run_key", "security_scan_run"."repository_id", "security_scan_run"."asset_type", "security_scan_run"."commit_sha", "security_scan_run"."branch", "security_scan_run"."trigger", "security_scan_run"."status", "security_scan_run"."risk", "security_scan_run"."error", "security_scan_run"."created_at", "security_scan_run"."updated_at" FROM "security_scan_runs" AS "security_scan_run" WHERE (id = 'first-risk')`,
		"insertSecurityScanRuns_9c4a993":        `INSERT INTO "security_scan_runs" AS "security_scan_run" ("id", "run_key", "repository_id", "asset_type", "commit_sha", "branch", "trigger", "status", "risk", "error", "created_at", "updated_at") VALUES ('second-risk', 'second-risk', 701, '', 'same-sha', '', '', 'running', '', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (run_key) DO NOTHING RETURNING "error", "created_at", "updated_at"`,
		"updateSecurityScanRuns_4d9f455":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'completed', risk = 'risk', error = '', updated_at = '{{timestamp}}' WHERE (id = 'second-risk' AND status NOT IN ('completed', 'failed')) RETURNING repository_id, commit_sha`,
		"insertSecurityScanRiskNotices_23b9400": `INSERT INTO "security_scan_risk_notices" AS "security_scan_risk_notice" ("repository_id", "commit_sha", "run_id", "published") VALUES (701, 'same-sha', 'second-risk', DEFAULT) ON CONFLICT (repository_id, commit_sha) DO NOTHING RETURNING "published"`,
		"updateSecurityScanRuns_cbd1c8c":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'running', risk = 'unknown', error = '', updated_at = '{{timestamp}}' WHERE (id = 'second-risk' AND status NOT IN ('completed', 'failed'))`,
		"selectSecurityScanRuns_9570495":        `SELECT "security_scan_run"."id", "security_scan_run"."run_key", "security_scan_run"."repository_id", "security_scan_run"."asset_type", "security_scan_run"."commit_sha", "security_scan_run"."branch", "security_scan_run"."trigger", "security_scan_run"."status", "security_scan_run"."risk", "security_scan_run"."error", "security_scan_run"."created_at", "security_scan_run"."updated_at" FROM "security_scan_runs" AS "security_scan_run" WHERE (id = 'second-risk')`,
		"insertSecurityScanRuns_3e4754e":        `INSERT INTO "security_scan_runs" AS "security_scan_run" ("id", "run_key", "repository_id", "asset_type", "commit_sha", "branch", "trigger", "status", "risk", "error", "created_at", "updated_at") VALUES ('new-version-risk', 'new-version-risk', 701, '', 'new-sha', '', '', 'running', '', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (run_key) DO NOTHING RETURNING "error", "created_at", "updated_at"`,
		"updateSecurityScanRuns_6b0f0fd":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'completed', risk = 'risk', error = '', updated_at = '{{timestamp}}' WHERE (id = 'new-version-risk' AND status NOT IN ('completed', 'failed')) RETURNING repository_id, commit_sha`,
		"insertSecurityScanRiskNotices_6d7a396": `INSERT INTO "security_scan_risk_notices" AS "security_scan_risk_notice" ("repository_id", "commit_sha", "run_id", "published") VALUES (701, 'new-sha', 'new-version-risk', DEFAULT) ON CONFLICT (repository_id, commit_sha) DO NOTHING RETURNING "published"`,
		"updateSecurityScanRuns_697b513":        `UPDATE "security_scan_runs" AS "security_scan_run" SET status = 'running', risk = 'unknown', error = '', updated_at = '{{timestamp}}' WHERE (id = 'new-version-risk' AND status NOT IN ('completed', 'failed'))`,
		"selectSecurityScanRuns_8449ed3":        `SELECT "security_scan_run"."id", "security_scan_run"."run_key", "security_scan_run"."repository_id", "security_scan_run"."asset_type", "security_scan_run"."commit_sha", "security_scan_run"."branch", "security_scan_run"."trigger", "security_scan_run"."status", "security_scan_run"."risk", "security_scan_run"."error", "security_scan_run"."created_at", "security_scan_run"."updated_at" FROM "security_scan_runs" AS "security_scan_run" WHERE (id = 'new-version-risk')`,
		"selectSecurityScanRiskNotices_5096de9": `SELECT "security_scan_risk_notice"."repository_id", "security_scan_risk_notice"."commit_sha", "security_scan_risk_notice"."run_id", "security_scan_risk_notice"."published" FROM "security_scan_risk_notices" AS "security_scan_risk_notice" WHERE ((repository_id, commit_sha) = (SELECT repository_id, commit_sha FROM security_scan_runs WHERE id = 'first-risk' AND status = 'completed' AND risk = 'risk')) AND (NOT published) FOR UPDATE`,
		"selectSecurityScanRiskNotices_c1c4114": `SELECT "security_scan_risk_notice"."repository_id", "security_scan_risk_notice"."commit_sha", "security_scan_risk_notice"."run_id", "security_scan_risk_notice"."published" FROM "security_scan_risk_notices" AS "security_scan_risk_notice" WHERE ((repository_id, commit_sha) = (SELECT repository_id, commit_sha FROM security_scan_runs WHERE id = 'second-risk' AND status = 'completed' AND risk = 'risk')) AND (NOT published) FOR UPDATE`,
		"updateSecurityScanRiskNotices_aa0f22d": `UPDATE "security_scan_risk_notices" AS "security_scan_risk_notice" SET published = TRUE WHERE ("security_scan_risk_notice"."repository_id" = 701 AND "security_scan_risk_notice"."commit_sha" = 'same-sha')`,
		"selectSecurityScanRiskNotices_5018336": `SELECT "security_scan_risk_notice"."repository_id", "security_scan_risk_notice"."commit_sha", "security_scan_risk_notice"."run_id", "security_scan_risk_notice"."published" FROM "security_scan_risk_notices" AS "security_scan_risk_notice" WHERE ((repository_id, commit_sha) = (SELECT repository_id, commit_sha FROM security_scan_runs WHERE id = 'new-version-risk' AND status = 'completed' AND risk = 'risk')) AND (NOT published) FOR UPDATE`,
		"updateSecurityScanRiskNotices_e7e8937": `UPDATE "security_scan_risk_notices" AS "security_scan_risk_notice" SET published = TRUE WHERE ("security_scan_risk_notice"."repository_id" = 701 AND "security_scan_risk_notice"."commit_sha" = 'new-sha')`,
	},
	Columns: map[string][]string{
		"securityScanRunsFields_62cbd41": {"id", "run_key", "repository_id", "asset_type", "commit_sha", "branch", "trigger", "status", "risk", "error", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestSecurityScanRiskNoticeRetriesAndDeduplicatesRescans": {
			"saas": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11203},{"clock_offset_us":-11203}]],"sql_ref":"insertSecurityScanRuns_0722f63"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.624887+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_577c594"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.625807+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.626063+00:00"}],"sql_ref":"updateSecurityScanRuns_dbcd639"},
{"rows":[["first-risk","first-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-11203},{"time":"2026-11-13T16:56:19.624887Z"}]],"sql_ref":"selectSecurityScanRuns_6f94893","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11203},{"clock_offset_us":-11203}]],"sql_ref":"insertSecurityScanRuns_9c4a993"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.626879+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"columns":["published"],"rows":[],"sql_ref":"insertSecurityScanRiskNotices_23b9400"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.627531+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.627883+00:00"}],"sql_ref":"updateSecurityScanRuns_cbd1c8c"},
{"rows":[["second-risk","second-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-11203},{"time":"2026-11-13T16:56:19.626879Z"}]],"sql_ref":"selectSecurityScanRuns_9570495","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11203},{"clock_offset_us":-11203}]],"sql_ref":"insertSecurityScanRuns_3e4754e"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"new-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.628833+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_6d7a396"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.629402+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.629693+00:00"}],"sql_ref":"updateSecurityScanRuns_697b513"},
{"rows":[["new-version-risk","new-version-risk",701,"","new-sha","","","completed","risk","",{"clock_offset_us":-11203},{"time":"2026-11-13T16:56:19.628833Z"}]],"sql_ref":"selectSecurityScanRuns_8449ed3","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_aa0f22d"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"new-sha","new-version-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5018336"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_e7e8937"},
{"tx":"commit"}
]`,
			"ee": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-20453},{"clock_offset_us":-20453}]],"sql_ref":"insertSecurityScanRuns_0722f63"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.061717+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_577c594"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.06343+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.063927+00:00"}],"sql_ref":"updateSecurityScanRuns_dbcd639"},
{"rows":[["first-risk","first-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-20453},{"time":"2026-11-13T16:49:39.061717Z"}]],"sql_ref":"selectSecurityScanRuns_6f94893","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-20453},{"clock_offset_us":-20453}]],"sql_ref":"insertSecurityScanRuns_9c4a993"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.065458+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"columns":["published"],"rows":[],"sql_ref":"insertSecurityScanRiskNotices_23b9400"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.06632+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.066775+00:00"}],"sql_ref":"updateSecurityScanRuns_cbd1c8c"},
{"rows":[["second-risk","second-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-20453},{"time":"2026-11-13T16:49:39.065458Z"}]],"sql_ref":"selectSecurityScanRuns_9570495","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-20453},{"clock_offset_us":-20453}]],"sql_ref":"insertSecurityScanRuns_3e4754e"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"new-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.067963+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_6d7a396"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.068799+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.069171+00:00"}],"sql_ref":"updateSecurityScanRuns_697b513"},
{"rows":[["new-version-risk","new-version-risk",701,"","new-sha","","","completed","risk","",{"clock_offset_us":-20453},{"time":"2026-11-13T16:49:39.067963Z"}]],"sql_ref":"selectSecurityScanRuns_8449ed3","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_aa0f22d"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"new-sha","new-version-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5018336"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_e7e8937"},
{"tx":"commit"}
]`,
			"default": `[
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11670},{"clock_offset_us":-11670}]],"sql_ref":"insertSecurityScanRuns_0722f63"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.290852+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_577c594"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.291863+00:00"}],"sql_ref":"updateSecurityScanRuns_2c8d0f0"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.292137+00:00"}],"sql_ref":"updateSecurityScanRuns_dbcd639"},
{"rows":[["first-risk","first-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-11670},{"time":"2026-11-13T16:54:04.290852Z"}]],"sql_ref":"selectSecurityScanRuns_6f94893","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11670},{"clock_offset_us":-11670}]],"sql_ref":"insertSecurityScanRuns_9c4a993"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"same-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.293014+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"columns":["published"],"rows":[],"sql_ref":"insertSecurityScanRiskNotices_23b9400"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.293653+00:00"}],"sql_ref":"updateSecurityScanRuns_4d9f455"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.293946+00:00"}],"sql_ref":"updateSecurityScanRuns_cbd1c8c"},
{"rows":[["second-risk","second-risk",701,"","same-sha","","","completed","risk","",{"clock_offset_us":-11670},{"time":"2026-11-13T16:54:04.293014Z"}]],"sql_ref":"selectSecurityScanRuns_9570495","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["error","created_at","updated_at"],"rows":[[null,{"clock_offset_us":-11670},{"clock_offset_us":-11670}]],"sql_ref":"insertSecurityScanRuns_3e4754e"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[[701,"new-sha"]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.294824+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"columns":["published"],"rows":[[false]],"sql_ref":"insertSecurityScanRiskNotices_6d7a396"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha"],"rows":[],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.29536+00:00"}],"sql_ref":"updateSecurityScanRuns_6b0f0fd"},
{"tx":"commit"},
{"affected":0,"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.295628+00:00"}],"sql_ref":"updateSecurityScanRuns_697b513"},
{"rows":[["new-version-risk","new-version-risk",701,"","new-sha","","","completed","risk","",{"clock_offset_us":-11670},{"time":"2026-11-13T16:54:04.294824Z"}]],"sql_ref":"selectSecurityScanRuns_8449ed3","columns_ref":"securityScanRunsFields_62cbd41"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"same-sha","first-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_aa0f22d"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_5096de9"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[],"sql_ref":"selectSecurityScanRiskNotices_c1c4114"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["repository_id","commit_sha","run_id","published"],"rows":[[701,"new-sha","new-version-risk",false]],"sql_ref":"selectSecurityScanRiskNotices_5018336"},
{"affected":1,"sql_ref":"updateSecurityScanRiskNotices_e7e8937"},
{"tx":"commit"}
]`,
		},
	},
})
