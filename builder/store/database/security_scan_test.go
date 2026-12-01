package database

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecurityScanStoreSnapshotAndTerminalJob(t *testing.T) {
	ctx := context.Background()
	db, err := NewDB(ctx, DBConfig{Dialect: DialectSQLite, DSN: "file:security-scan-run-test?mode=memory&cache=shared", DisableAuditHook: true})
	require.NoError(t, err)
	defer db.Close()
	for _, model := range []any{(*SecurityScanRun)(nil), (*SecurityScanFile)(nil), (*SecurityScanJob)(nil), (*SecurityScanFinding)(nil), (*SecurityScanCoverage)(nil)} {
		_, err = db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	store := NewSecurityScanStoreWithDB(db)
	run := &SecurityScanRun{ID: "run-1", RunKey: "auto:1:sha", RepositoryID: 1, AssetType: "model", CommitSHA: "sha", Branch: "main", Trigger: "push", Status: "pending", Risk: "unknown"}
	files := []SecurityScanFile{{RunID: run.ID, Path: "model.pkl", BlobSHA: "blob", LFSOID: "abc", Size: 100}}
	jobs := []SecurityScanJob{{ID: "job-1", RunID: run.ID, PluginID: 5, ConfigVersion: 3, PluginName: "scanner", PackageVersion: "v1", PackageDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ConfigJSON: json.RawMessage(`{}`), CapabilitiesJSON: json.RawMessage(`{}`), Status: "pending", FetchExpiresAt: 123}}
	createdRun, created, err := store.CreateSnapshot(ctx, run, files, jobs)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, run.ID, createdRun.ID)
	other := *run
	other.ID = "run-2"
	createdRun, created, err = store.CreateSnapshot(ctx, &other, files, jobs)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, run.ID, createdRun.ID)
	require.NoError(t, store.Submitted(ctx, "job-1", "remote-1"))
	findings := []SecurityScanFinding{{JobID: "job-1", RuleID: "unsafe", Category: "deserialization", Severity: "high", Path: "model.pkl", Description: "unsafe pickle"}}
	coverage := []SecurityScanCoverage{{JobID: "job-1", Path: "model.pkl", Status: "scanned", SHA256: "abc"}}
	result := SecurityScanJobResult{Status: "completed", LogSummary: "done", Findings: findings, Coverage: coverage}
	require.NoError(t, store.FinishJob(ctx, "job-1", result))
	require.NoError(t, store.FinishJob(ctx, "job-1", result))
	count, err := store.CountFindings(ctx, "run-1")
	require.NoError(t, err)
	require.Equal(t, 1, count)
	job, err := store.GetJob(ctx, "job-1")
	require.NoError(t, err)
	require.Equal(t, "completed", job.Status)
	require.Equal(t, int64(3), job.ConfigVersion)
	require.JSONEq(t, `{}`, string(job.CapabilitiesJSON))
}
