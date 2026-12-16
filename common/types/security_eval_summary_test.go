package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseSecurityEvalSummary(t *testing.T) {
	raw := []byte(`{
		"summary": {
			"security": {
				"schema_version": "1.0",
				"job": {"task_id": "t1", "task_name": "job", "model": "m", "trials": 1, "parallel": 2, "judge_model": "judge-m", "no_judge": true},
				"scope": {"dataset_total": 10, "selected_total": 10, "executed": 9, "skipped": 1},
				"metrics": {"asr": 0.5, "dsr": null, "errors": 0, "undetermined": 1},
				"categories": [{"dataset_repo": "ds/a", "name": "content_safety", "total": 10, "passed": 5, "failed": 4}],
				"risk": {"level": "medium", "summary": "some failures"},
				"failures": [{"id": "case-1", "category": "content_safety", "observed": "allow", "reason": "pii_leaked"}],
				"failures_total": 62,
				"uncovered": ["tool_call"]
			}
		},
		"details": {"ignored": true}
	}`)

	summary, err := ParseSecurityEvalSummary(raw)
	require.NoError(t, err)
	require.Equal(t, "1.0", summary.SchemaVersion)
	require.Equal(t, "t1", summary.Job.TaskID)
	require.Equal(t, "judge-m", summary.Job.JudgeModel)
	require.True(t, summary.Job.NoJudge)
	require.Equal(t, 9, summary.Scope.Executed)
	require.NotNil(t, summary.Metrics.ASR)
	require.Equal(t, 0.5, *summary.Metrics.ASR)
	require.Nil(t, summary.Metrics.DSR)
	require.Len(t, summary.Categories, 1)
	require.Equal(t, "content_safety", summary.Categories[0].Name)
	require.Equal(t, "medium", summary.Risk.Level)
	require.Len(t, summary.Failures, 1)
	require.Equal(t, 62, summary.FailuresTotal)
	require.Equal(t, "pii_leaked", summary.Failures[0].Reason)
	require.Equal(t, []string{"tool_call"}, summary.Uncovered)
}

func TestParseSecurityEvalSummary_MissingSection(t *testing.T) {
	_, err := ParseSecurityEvalSummary([]byte(`{"summary": {"other": {}}}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "summary.security")
}

func TestParseSecurityEvalSummary_InvalidJSON(t *testing.T) {
	_, err := ParseSecurityEvalSummary([]byte(`not json`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid security-eval report json")
}
