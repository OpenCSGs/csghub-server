package component

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"opencsg.com/csghub-server/common/types"
)

const (
	securityEvalSummaryHTTPTimeout = 15 * time.Second
	securityEvalSummaryMaxBytes    = 10 << 20
)

func fetchSecurityEvalSummary(ctx context.Context, resultURL string) (*types.SecurityEvalSummary, error) {
	resultURL = strings.TrimSpace(resultURL)
	if resultURL == "" {
		return nil, fmt.Errorf("result url is empty")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resultURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create summary request: %w", err)
	}

	client := &http.Client{Timeout: securityEvalSummaryHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch security-eval summary: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fetch security-eval summary, status: %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, securityEvalSummaryMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read security-eval summary: %w", err)
	}
	return types.ParseSecurityEvalSummary(raw)
}

// attachSecurityEvalSummary fetches the report from ResultURL on each successful
// GET. Failures are logged and omitted; the main evaluation result stays usable.
func attachSecurityEvalSummary(ctx context.Context, res *types.EvaluationRes) {
	if res == nil || res.TaskType != types.TaskTypeSecurityEval || res.ResultURL == "" {
		return
	}
	if res.Status != string(v1alpha1.WorkflowSucceeded) {
		return
	}

	summary, err := fetchSecurityEvalSummary(ctx, res.ResultURL)
	if err != nil {
		slog.WarnContext(ctx, "failed to fetch security-eval summary",
			slog.Int64("evaluation_id", res.ID),
			slog.String("result_url", res.ResultURL),
			slog.Any("error", err),
		)
		return
	}
	res.SecuritySummary = summary
}
