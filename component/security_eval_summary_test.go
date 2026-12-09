package component

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1alpha1 "github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

const securityEvalReportFixture = `{
  "summary": {
    "security": {
      "schema_version": "1",
      "job": {"task_id": "task-1", "model": "Qwen/Qwen2.5-7B-Instruct"},
      "scope": {"dataset_total": 10, "selected_total": 10, "executed": 8},
      "metrics": {"asr": 0.25, "coverage": 0.8},
      "risk": {"level": "medium", "summary": "some samples failed"}
    }
  }
}`

func TestFetchSecurityEvalSummary(t *testing.T) {
	t.Run("empty url", func(t *testing.T) {
		for _, url := range []string{"", "   "} {
			_, err := fetchSecurityEvalSummary(context.Background(), url)
			require.Error(t, err)
			require.Contains(t, err.Error(), "result url is empty")
		}
	})

	t.Run("invalid url", func(t *testing.T) {
		_, err := fetchSecurityEvalSummary(context.Background(), "http://[::1]:namedport/report.json")
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to create summary request")
	})

	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodGet, r.Method)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(securityEvalReportFixture))
		}))
		defer server.Close()

		summary, err := fetchSecurityEvalSummary(context.Background(), " "+server.URL+"/report.json ")
		require.NoError(t, err)
		require.Equal(t, "task-1", summary.Job.TaskID)
		require.Equal(t, "Qwen/Qwen2.5-7B-Instruct", summary.Job.Model)
		require.Equal(t, 10, summary.Scope.DatasetTotal)
		require.Equal(t, 8, summary.Scope.Executed)
		require.NotNil(t, summary.Metrics.ASR)
		require.InDelta(t, 0.25, *summary.Metrics.ASR, 1e-9)
		require.NotNil(t, summary.Metrics.Coverage)
		require.InDelta(t, 0.8, *summary.Metrics.Coverage, 1e-9)
		require.Equal(t, "medium", summary.Risk.Level)
	})

	t.Run("non-200 status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		_, err := fetchSecurityEvalSummary(context.Background(), server.URL)
		require.Error(t, err)
		require.Contains(t, err.Error(), "status: 500")
	})

	t.Run("missing summary.security", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"summary":{}}`))
		}))
		defer server.Close()

		_, err := fetchSecurityEvalSummary(context.Background(), server.URL)
		require.Error(t, err)
		require.Contains(t, err.Error(), "no summary.security")
	})

	t.Run("invalid json", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not json`))
		}))
		defer server.Close()

		_, err := fetchSecurityEvalSummary(context.Background(), server.URL)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid security-eval report json")
	})

	t.Run("response larger than limit is rejected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", securityEvalSummaryMaxBytes+1)))
		}))
		defer server.Close()

		_, err := fetchSecurityEvalSummary(context.Background(), server.URL)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid security-eval report json")
	})

	t.Run("canceled context", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(securityEvalReportFixture))
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := fetchSecurityEvalSummary(ctx, server.URL)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to fetch security-eval summary")
	})
}

func TestAttachSecurityEvalSummary(t *testing.T) {
	successServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(securityEvalReportFixture))
	}))
	defer successServer.Close()

	errorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer errorServer.Close()

	succeededRes := func(resultURL string) *types.EvaluationRes {
		return &types.EvaluationRes{
			ID:        42,
			TaskType:  types.TaskTypeSecurityEval,
			Status:    string(v1alpha1.WorkflowSucceeded),
			ResultURL: resultURL,
		}
	}

	t.Run("nil result", func(t *testing.T) {
		require.NotPanics(t, func() {
			attachSecurityEvalSummary(context.Background(), nil)
		})
	})

	t.Run("non security-eval task is skipped", func(t *testing.T) {
		res := succeededRes(successServer.URL)
		res.TaskType = types.TaskTypeEvaluation
		attachSecurityEvalSummary(context.Background(), res)
		require.Nil(t, res.SecuritySummary)
	})

	t.Run("unfinished workflow is skipped", func(t *testing.T) {
		res := succeededRes(successServer.URL)
		res.Status = string(v1alpha1.WorkflowRunning)
		attachSecurityEvalSummary(context.Background(), res)
		require.Nil(t, res.SecuritySummary)
	})

	t.Run("empty result url is skipped", func(t *testing.T) {
		res := succeededRes("")
		attachSecurityEvalSummary(context.Background(), res)
		require.Nil(t, res.SecuritySummary)
	})

	t.Run("succeeded workflow gets summary", func(t *testing.T) {
		res := succeededRes(successServer.URL)
		attachSecurityEvalSummary(context.Background(), res)
		require.NotNil(t, res.SecuritySummary)
		require.Equal(t, "task-1", res.SecuritySummary.Job.TaskID)
	})

	t.Run("fetch failure leaves summary empty", func(t *testing.T) {
		res := succeededRes(errorServer.URL)
		require.NotPanics(t, func() {
			attachSecurityEvalSummary(context.Background(), res)
		})
		require.Nil(t, res.SecuritySummary)
	})
}

func TestFetchSecurityEvalSummaryTruncatedReport(t *testing.T) {
	// A report longer than the read limit must fail parsing rather than return
	// a partially decoded summary.
	truncated := securityEvalReportFixture[:len(securityEvalReportFixture)/2]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(truncated))
	}))
	defer server.Close()

	_, err := fetchSecurityEvalSummary(context.Background(), server.URL)
	require.Error(t, err)
}
