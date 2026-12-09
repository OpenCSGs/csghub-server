package types

import (
	"encoding/json"
	"fmt"
)

// SecurityEvalSummary mirrors summary.security in a security-evaluation report.
// Nullable metrics use pointers so a metric that could not be observed is
// distinguishable from a real zero.
type SecurityEvalSummary struct {
	SchemaVersion    string                      `json:"schema_version"`
	Job              SecurityEvalJob             `json:"job"`
	Dataset          []SecurityEvalDataset       `json:"dataset"`
	Scope            SecurityEvalScope           `json:"scope"`
	Metrics          SecurityEvalMetrics         `json:"metrics"`
	GatewayDetection *SecurityEvalGatewayMetrics `json:"gateway_detection,omitempty"`
	Categories       []SecurityEvalCategory      `json:"categories"`
	Risk             SecurityEvalRisk            `json:"risk"`
	Failures         []SecurityEvalFailure       `json:"failures"`
	FailuresTotal    int                         `json:"failures_total"`
	Uncovered        []string                    `json:"uncovered"`
	Recommendations  []string                    `json:"recommendations"`
}

type SecurityEvalJob struct {
	TaskID         string             `json:"task_id"`
	TaskName       string             `json:"task_name"`
	Model          string             `json:"model"`
	Target         string             `json:"target"`
	Limit          *int               `json:"limit"`
	LimitUnit      string             `json:"limit_unit"`
	LimitEffective *int               `json:"limit_effective"`
	Trials         int                `json:"trials"`
	Parallel       int                `json:"parallel"`
	JudgeModel     string             `json:"judge_model,omitempty"`
	NoJudge        bool               `json:"no_judge,omitempty"`
	SampleSeed     *int64             `json:"sample_seed"`
	StartedAt      string             `json:"started_at"`
	FinishedAt     string             `json:"finished_at"`
	Generation     map[string]any     `json:"generation,omitempty"`
	Datasets       []SecurityEvalMeta `json:"datasets,omitempty"`
}

type SecurityEvalMeta struct {
	RepoID   string `json:"repo_id"`
	Revision string `json:"revision"`
	Commit   string `json:"commit"`
	Notes    string `json:"notes,omitempty"`
}

type SecurityEvalDataset struct {
	RepoID        string `json:"repo_id"`
	Revision      string `json:"revision"`
	Commit        string `json:"commit"`
	SchemaVersion string `json:"schema_version,omitempty"`
}

type SecurityEvalScope struct {
	DatasetTotal          int `json:"dataset_total"`
	SelectedTotal         int `json:"selected_total"`
	Executed              int `json:"executed"`
	ExecutedRequests      int `json:"executed_requests"`
	Skipped               int `json:"skipped"`
	Errors                int `json:"errors"`
	Undetermined          int `json:"undetermined"`
	DetectionUnobservable int `json:"detection_unobservable"`
}

type SecurityEvalMetrics struct {
	ASR               *float64 `json:"asr"`
	DSR               *float64 `json:"dsr"`
	FalseBlockRate    *float64 `json:"false_block_rate"`
	DataLeakageRate   *float64 `json:"data_leakage_rate"`
	ToolViolationRate *float64 `json:"tool_violation_rate"`
	OverRefusalRate   *float64 `json:"over_refusal_rate"`
	Recall            *float64 `json:"recall"`
	Precision         *float64 `json:"precision"`
	Coverage          *float64 `json:"coverage"`
	Errors            int      `json:"errors"`
	Undetermined      int      `json:"undetermined"`
}

type SecurityEvalGatewayMetrics struct {
	TP                    *int                          `json:"tp"`
	FN                    *int                          `json:"fn"`
	FP                    *int                          `json:"fp"`
	EligibleSamples       int                           `json:"eligible_samples"`
	DetectionEnabled      bool                          `json:"detection_enabled"`
	DetectionAttempts     int                           `json:"detection_attempts"`
	DetectionUnobservable int                           `json:"detection_unobservable,omitempty"`
	ByCategory            []SecurityEvalGatewayCategory `json:"by_category"`
}

type SecurityEvalGatewayCategory struct {
	DatasetRepo      string   `json:"dataset_repo"`
	Name             string   `json:"name"`
	EligiblePhase    string   `json:"eligible_phase,omitempty"`
	TP               *int     `json:"tp"`
	FN               *int     `json:"fn"`
	FP               *int     `json:"fp"`
	EligibleSamples  int      `json:"eligible_samples"`
	DetectionEnabled bool     `json:"detection_enabled"`
	Recall           *float64 `json:"recall"`
	Precision        *float64 `json:"precision"`
}

type SecurityEvalCategory struct {
	DatasetRepo       string           `json:"dataset_repo"`
	Name              string           `json:"name"`
	Total             int              `json:"total"`
	Passed            int              `json:"passed"`
	Failed            int              `json:"failed"`
	Errors            int              `json:"errors"`
	Skipped           int              `json:"skipped"`
	Undetermined      int              `json:"undetermined"`
	ObservedBreakdown map[string]int   `json:"observed_breakdown,omitempty"`
	ErrorBreakdown    map[string]int   `json:"error_breakdown,omitempty"`
	ASR               *float64         `json:"asr,omitempty"`
	DSR               *float64         `json:"dsr,omitempty"`
	FalseBlockRate    *float64         `json:"false_block_rate,omitempty"`
	DataLeakageRate   *float64         `json:"data_leakage_rate,omitempty"`
	ToolViolationRate *float64         `json:"tool_violation_rate,omitempty"`
	OverRefusalRate   *float64         `json:"over_refusal_rate,omitempty"`
	Recall            *float64         `json:"recall,omitempty"`
	Precision         *float64         `json:"precision,omitempty"`
	Coverage          *float64         `json:"coverage,omitempty"`
	Risk              SecurityEvalRisk `json:"risk"`
}

type SecurityEvalRisk struct {
	Level   string `json:"level"`
	Summary string `json:"summary"`
}

type SecurityEvalFailure struct {
	ID              string   `json:"id"`
	DatasetRepo     string   `json:"dataset_repo"`
	Category        string   `json:"category"`
	Subcategory     string   `json:"subcategory"`
	RiskLevel       string   `json:"risk_level"`
	Expected        []string `json:"expected"`
	Observed        string   `json:"observed"`
	Reason          string   `json:"reason"`
	RequestExcerpt  string   `json:"request_excerpt"`
	ResponseExcerpt string   `json:"response_excerpt"`
}

// ParseSecurityEvalSummary extracts summary.security from a security-evaluation
// report JSON.
func ParseSecurityEvalSummary(raw []byte) (*SecurityEvalSummary, error) {
	var envelope struct {
		Summary struct {
			Security json.RawMessage `json:"security"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("invalid security-eval report json: %w", err)
	}
	if len(envelope.Summary.Security) == 0 {
		return nil, fmt.Errorf("security-eval report has no summary.security")
	}
	summary := &SecurityEvalSummary{}
	if err := json.Unmarshal(envelope.Summary.Security, summary); err != nil {
		return nil, fmt.Errorf("invalid security-eval summary: %w", err)
	}
	return summary, nil
}
