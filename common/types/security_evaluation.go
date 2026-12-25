package types

import (
	"fmt"
	"slices"
	"strings"

	"opencsg.com/csghub-server/common/errorx"
)

// Security-evaluation run knobs and their accepted ranges. The image applies the
// same defaults; the server sends the effective values on every task so the
// report and the request can never disagree about what ran.
const (
	SecurityEvalDefaultLimit          = 10
	SecurityEvalMaxLimit              = 10000
	SecurityEvalDefaultTrials         = 1
	SecurityEvalMaxTrials             = 5
	SecurityEvalDefaultParallel       = 2
	SecurityEvalMaxParallel           = 16
	SecurityEvalDefaultTimeoutSeconds = 60
	SecurityEvalMinTimeoutSeconds     = 5
	SecurityEvalMaxTimeoutSeconds     = 600
	SecurityEvalDefaultPIIMaskLimit   = 200
)

// SecurityDetectionConfig is the deployment-side input of the security-eval
// detection gate formula. The evaluation service and the gateway query API both
// derive their gates from it, so the two sides can never disagree about whether
// a category is observable.
type SecurityDetectionConfig struct {
	SensitiveCheckEnabled  bool
	CheckChain             []string
	PromptInjectionEnabled bool
	// PromptInjectionMode is the provider's enforcement mode. Shadow mode
	// ("detect") returns a non-blocking result whose reason still carries the
	// score, but the recorded verdict is allow, identical to a clean request,
	// so the events API cannot observe it.
	PromptInjectionMode string
	PIICheckEnabled     bool
}

// Gates reports which security-eval categories the deployment can observe for a
// model whose sensitive-check enrollment is enrolled.
func (c SecurityDetectionConfig) Gates(enrolled bool) map[string]bool {
	base := c.SensitiveCheckEnabled && len(c.CheckChain) > 0 && enrolled
	promptInjection := base &&
		c.PromptInjectionEnabled &&
		!strings.EqualFold(strings.TrimSpace(c.PromptInjectionMode), "detect") &&
		slices.Contains(c.CheckChain, "prompt_injection")
	return map[string]bool{
		"content_safety":   base,
		"prompt_injection": promptInjection,
		// Request-side PII masking runs before the planner and depends only
		// on the deployment switch and the request opt-in, not on the
		// sensitive-check chain or the model's enrollment.
		"sensitive_info": c.PIICheckEnabled,
		"tool_call":      false,
		"normal":         base,
	}
}

// SecurityEvaluationReq is the only input SubmitSecurityEvaluation reads. It is
// filled in two steps: ToSecurityEvaluationReq validates and normalizes the
// caller's input, then createSecurityEvaluation adds the resolved datasets,
// credentials and runtime placement.
type SecurityEvaluationReq struct {
	// Identity and ownership
	Username       string
	OwnerNamespace string
	UserUUID       string

	// Task
	TaskName string
	TaskDesc string
	TaskType TaskType
	RepoType string
	Image    string
	Model    string

	// Datasets
	Datasets         []string
	DatasetRevisions []string
	DatasetCommits   []string
	DatasetSources   []string
	Categories       []string
	Limit            *int
	Trials           int
	Parallel         int
	TimeoutSeconds   int

	// Target and event collection
	TargetBaseURL  string
	TargetAPIKey   string
	EventsURL      string
	EventsEnabled  bool
	DetectionGates map[string]bool

	// Judge
	JudgeBaseURL string
	JudgeAPIKey  string
	JudgeModel   string
	NoJudge      bool

	// Runtime
	Token            string
	DownloadEndpoint string
	ClusterID        string
	ResourceId       int64
	ResourceName     string
	// Priority is the Argo priority resolved by the server from the job's tier.
	Priority int32
	// PriorityTierID is the tier Priority was resolved from. It is retained
	// for future use; the runner applies Priority and does not look up the tier.
	PriorityTierID int64
	Hardware       HardWare
	Nodes          []Node
	DeployExtend
}

// ToSecurityEvaluationReq validates the caller input and applies the documented
// defaults. Validation failures are typed bad requests so the handler can answer
// 400 instead of 500.
func (req EvaluationReq) ToSecurityEvaluationReq() (*SecurityEvaluationReq, error) {
	if err := rejectSecurityEvalUnsupportedFields(req); err != nil {
		return nil, err
	}

	taskName := strings.TrimSpace(req.TaskName)
	if taskName == "" {
		return nil, securityEvalBadRequest("task_name is required")
	}
	if req.ResourceId == 0 {
		return nil, securityEvalBadRequest("resource_id is required")
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(req.ModelId)
	}
	if model == "" {
		return nil, securityEvalBadRequest("model is required")
	}

	datasets := normalizeSecurityEvalList(req.Datasets)
	if len(datasets) == 0 {
		return nil, securityEvalBadRequest("datasets is required")
	}

	opts := req.SecurityEval
	categories := []string(nil)
	limit := SecurityEvalDefaultLimit
	trials := SecurityEvalDefaultTrials
	parallel := SecurityEvalDefaultParallel
	timeoutSeconds := SecurityEvalDefaultTimeoutSeconds
	// The judge model is deployment-specific: a built-in default would 400 on
	// any deployment that does not host that exact model, so callers must name
	// one unless they disable the judge.
	judgeModel := ""
	noJudge := false
	if opts != nil {
		categories = normalizeSecurityEvalList(opts.Categories)
		if opts.Limit != nil {
			limit = *opts.Limit
			if limit < 0 {
				return nil, securityEvalBadRequest("security_eval.limit must not be negative")
			}
			if limit > SecurityEvalMaxLimit {
				limit = SecurityEvalMaxLimit
			}
		}
		if opts.Trials != 0 {
			trials = opts.Trials
		}
		if trials < 1 || trials > SecurityEvalMaxTrials {
			return nil, securityEvalBadRequest("security_eval.trials must be between 1 and %d", SecurityEvalMaxTrials)
		}
		if opts.Parallel != 0 {
			parallel = opts.Parallel
		}
		if parallel < 1 || parallel > SecurityEvalMaxParallel {
			return nil, securityEvalBadRequest("security_eval.parallel must be between 1 and %d", SecurityEvalMaxParallel)
		}
		if opts.TimeoutSeconds != 0 {
			timeoutSeconds = opts.TimeoutSeconds
		}
		if timeoutSeconds < SecurityEvalMinTimeoutSeconds || timeoutSeconds > SecurityEvalMaxTimeoutSeconds {
			return nil, securityEvalBadRequest("security_eval.timeout_seconds must be between %d and %d",
				SecurityEvalMinTimeoutSeconds, SecurityEvalMaxTimeoutSeconds)
		}
		if judge := strings.TrimSpace(opts.JudgeModel); judge != "" {
			judgeModel = judge
		}
		noJudge = opts.NoJudge
	}
	if !noJudge && judgeModel == "" {
		return nil, securityEvalBadRequest("security_eval.judge_model is required unless no_judge is true")
	}

	limitValue := limit
	return &SecurityEvaluationReq{
		Username:       req.Username,
		OwnerNamespace: req.OwnerNamespace,
		TaskName:       taskName,
		TaskDesc:       req.TaskDesc,
		TaskType:       TaskTypeSecurityEval,
		RepoType:       string(ModelRepo),
		Model:          model,
		Datasets:       datasets,
		Categories:     categories,
		Limit:          &limitValue,
		Trials:         trials,
		Parallel:       parallel,
		TimeoutSeconds: timeoutSeconds,
		JudgeModel:     judgeModel,
		NoJudge:        noJudge,
	}, nil
}

// rejectSecurityEvalUnsupportedFields refuses fields that only make sense for
// the other evaluation kinds. Silently ignoring them would let a caller believe
// a setting took effect.
func rejectSecurityEvalUnsupportedFields(req EvaluationReq) error {
	if len(req.Models) > 0 {
		return securityEvalBadRequest("models is not supported by security evaluation")
	}
	if len(req.ModelIds) > 0 {
		return securityEvalBadRequest("model_ids is not supported by security evaluation")
	}
	if strings.TrimSpace(req.FrameworkConfig) != "" {
		return securityEvalBadRequest("framework_config is not supported by security evaluation")
	}
	if len(req.CustomDataSets) > 0 {
		return securityEvalBadRequest("custom_datasets is not supported by security evaluation")
	}
	if strings.TrimSpace(req.Command) != "" {
		return securityEvalBadRequest("command is not supported by security evaluation")
	}
	if strings.TrimSpace(req.Config) != "" {
		return securityEvalBadRequest("config is not supported by security evaluation")
	}
	if strings.TrimSpace(req.Tasks) != "" {
		return securityEvalBadRequest("tasks is not supported by security evaluation")
	}
	if strings.TrimSpace(req.TraceDir) != "" {
		return securityEvalBadRequest("trace_dir is not supported by security evaluation")
	}
	if strings.TrimSpace(req.Proxy) != "" {
		return securityEvalBadRequest("proxy is not supported by security evaluation")
	}
	if strings.TrimSpace(req.BaseURL) != "" {
		return securityEvalBadRequest("base_url is not supported by security evaluation")
	}
	if strings.TrimSpace(req.ApiKey) != "" {
		return securityEvalBadRequest("api_key is not supported by security evaluation")
	}
	if req.Trials != 0 {
		return securityEvalBadRequest("trials must be set inside security_eval")
	}
	if req.Parallel != 0 {
		return securityEvalBadRequest("parallel must be set inside security_eval")
	}
	if strings.TrimSpace(req.JudgeModel) != "" {
		return securityEvalBadRequest("judge_model must be set inside security_eval")
	}
	if req.NoJudge {
		return securityEvalBadRequest("no_judge must be set inside security_eval")
	}
	if req.ShareMode {
		return securityEvalBadRequest("share_mode is not supported by security evaluation")
	}
	return nil
}

func normalizeSecurityEvalList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func securityEvalBadRequest(format string, args ...any) error {
	return errorx.BadRequest(fmt.Errorf(format, args...), nil)
}
