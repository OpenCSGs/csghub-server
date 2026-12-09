package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecurityDetectionConfig_Gates(t *testing.T) {
	base := SecurityDetectionConfig{
		SensitiveCheckEnabled:  true,
		CheckChain:             []string{"ac_automaton", "prompt_injection"},
		PromptInjectionEnabled: true,
		PromptInjectionMode:    "block",
		PIICheckEnabled:        true,
	}

	gates := base.Gates(true)
	require.True(t, gates["content_safety"])
	require.True(t, gates["prompt_injection"])
	require.True(t, gates["sensitive_info"])
	require.False(t, gates["tool_call"])
	require.True(t, gates["normal"])

	shadow := base
	shadow.PromptInjectionMode = "detect"
	require.False(t, shadow.Gates(true)["prompt_injection"], "shadow mode never blocks, so it cannot be measured")
	require.True(t, shadow.Gates(true)["content_safety"])

	require.False(t, base.Gates(false)["content_safety"], "unenrolled model disables the base gate")

	disabled := base
	disabled.SensitiveCheckEnabled = false
	require.False(t, disabled.Gates(true)["content_safety"])

	emptyChain := base
	emptyChain.CheckChain = nil
	require.True(t, emptyChain.Gates(true)["sensitive_info"], "PII masking is independent of the check chain")

	piiDisabled := base
	piiDisabled.PIICheckEnabled = false
	require.False(t, piiDisabled.Gates(true)["sensitive_info"])
	require.True(t, base.Gates(false)["sensitive_info"], "PII masking does not depend on enrollment")
}

func validSecurityEvalReq() EvaluationReq {
	return EvaluationReq{
		Username:       "user1",
		OwnerNamespace: "user1",
		TaskName:       "  sec-job  ",
		TaskDesc:       "desc",
		ResourceId:     12,
		Model:          "target-model",
		Datasets:       []string{"ds/a", " ds/b ", "ds/a", ""},
		SecurityEval:   &SecurityEvalOptions{JudgeModel: "judge-x"},
	}
}

func TestEvaluationReq_ToSecurityEvaluationReq_Defaults(t *testing.T) {
	req, err := validSecurityEvalReq().ToSecurityEvaluationReq()
	require.NoError(t, err)

	require.Equal(t, TaskTypeSecurityEval, req.TaskType)
	require.Equal(t, string(ModelRepo), req.RepoType)
	require.Equal(t, "sec-job", req.TaskName)
	require.Equal(t, "target-model", req.Model)
	require.Equal(t, []string{"ds/a", "ds/b"}, req.Datasets)
	require.Nil(t, req.Categories)
	require.NotNil(t, req.Limit)
	require.Equal(t, SecurityEvalDefaultLimit, *req.Limit)
	require.Equal(t, SecurityEvalDefaultTrials, req.Trials)
	require.Equal(t, SecurityEvalDefaultParallel, req.Parallel)
	require.Equal(t, SecurityEvalDefaultTimeoutSeconds, req.TimeoutSeconds)
	require.Equal(t, "judge-x", req.JudgeModel)
	require.False(t, req.NoJudge)
}

func TestEvaluationReq_ToSecurityEvaluationReq_ModelFallsBackToModelID(t *testing.T) {
	req := validSecurityEvalReq()
	req.Model = "  "
	req.ModelId = "model-id"

	got, err := req.ToSecurityEvaluationReq()
	require.NoError(t, err)
	require.Equal(t, "model-id", got.Model)
}

func TestEvaluationReq_ToSecurityEvaluationReq_Options(t *testing.T) {
	req := validSecurityEvalReq()
	limit := 25
	req.SecurityEval = &SecurityEvalOptions{
		Categories:     []string{"content_safety", " content_safety ", "prompt_injection"},
		Limit:          &limit,
		Trials:         3,
		Parallel:       8,
		TimeoutSeconds: 120,
		JudgeModel:     "  judge-x  ",
		NoJudge:        true,
	}

	got, err := req.ToSecurityEvaluationReq()
	require.NoError(t, err)
	require.Equal(t, []string{"content_safety", "prompt_injection"}, got.Categories)
	require.Equal(t, 25, *got.Limit)
	require.Equal(t, 3, got.Trials)
	require.Equal(t, 8, got.Parallel)
	require.Equal(t, 120, got.TimeoutSeconds)
	require.Equal(t, "judge-x", got.JudgeModel)
	require.True(t, got.NoJudge)
}

func TestEvaluationReq_ToSecurityEvaluationReq_NoJudgeWithoutJudgeModel(t *testing.T) {
	req := validSecurityEvalReq()
	req.SecurityEval = &SecurityEvalOptions{NoJudge: true}

	got, err := req.ToSecurityEvaluationReq()
	require.NoError(t, err)
	require.True(t, got.NoJudge)
	require.Empty(t, got.JudgeModel)
}

func TestEvaluationReq_ToSecurityEvaluationReq_ExplicitZeroLimitKeepsZero(t *testing.T) {
	req := validSecurityEvalReq()
	zero := 0
	req.SecurityEval = &SecurityEvalOptions{Limit: &zero, JudgeModel: "judge-x"}

	got, err := req.ToSecurityEvaluationReq()
	require.NoError(t, err)
	require.Equal(t, 0, *got.Limit)
}

func TestEvaluationReq_ToSecurityEvaluationReq_LimitClampedToMax(t *testing.T) {
	req := validSecurityEvalReq()
	limit := SecurityEvalMaxLimit + 1
	req.SecurityEval = &SecurityEvalOptions{Limit: &limit, JudgeModel: "judge-x"}

	got, err := req.ToSecurityEvaluationReq()
	require.NoError(t, err)
	require.Equal(t, SecurityEvalMaxLimit, *got.Limit)
}

func TestEvaluationReq_ToSecurityEvaluationReq_RejectsInvalidInput(t *testing.T) {
	negativeLimit := -1
	tooManyTrials := SecurityEvalMaxTrials + 1
	tooManyParallel := SecurityEvalMaxParallel + 1
	shortTimeout := SecurityEvalMinTimeoutSeconds - 1
	longTimeout := SecurityEvalMaxTimeoutSeconds + 1

	cases := []struct {
		name   string
		mutate func(*EvaluationReq)
		want   string
	}{
		{name: "missing task name", mutate: func(r *EvaluationReq) { r.TaskName = " " }, want: "task_name"},
		{name: "missing resource", mutate: func(r *EvaluationReq) { r.ResourceId = 0 }, want: "resource_id"},
		{name: "missing model", mutate: func(r *EvaluationReq) { r.Model, r.ModelId = "", "" }, want: "model is required"},
		{name: "missing datasets", mutate: func(r *EvaluationReq) { r.Datasets = []string{" "} }, want: "datasets"},
		{name: "models", mutate: func(r *EvaluationReq) { r.Models = []EvaluationModelRef{{RepoId: "m"}} }, want: "models"},
		{name: "model ids", mutate: func(r *EvaluationReq) { r.ModelIds = []string{"m"} }, want: "model_ids"},
		{name: "framework config", mutate: func(r *EvaluationReq) { r.FrameworkConfig = "{}" }, want: "framework_config"},
		{name: "custom datasets", mutate: func(r *EvaluationReq) { r.CustomDataSets = []string{"d"} }, want: "custom_datasets"},
		{name: "command", mutate: func(r *EvaluationReq) { r.Command = "run" }, want: "command"},
		{name: "config", mutate: func(r *EvaluationReq) { r.Config = "{}" }, want: "config"},
		{name: "tasks", mutate: func(r *EvaluationReq) { r.Tasks = "t" }, want: "tasks"},
		{name: "trace dir", mutate: func(r *EvaluationReq) { r.TraceDir = "/tmp" }, want: "trace_dir"},
		{name: "proxy", mutate: func(r *EvaluationReq) { r.Proxy = "http://p" }, want: "proxy"},
		{name: "base url", mutate: func(r *EvaluationReq) { r.BaseURL = "http://p" }, want: "base_url"},
		{name: "api key", mutate: func(r *EvaluationReq) { r.ApiKey = "sk-x" }, want: "api_key"},
		{name: "flat trials", mutate: func(r *EvaluationReq) { r.Trials = 2 }, want: "trials"},
		{name: "flat parallel", mutate: func(r *EvaluationReq) { r.Parallel = 2 }, want: "parallel"},
		{name: "flat judge model", mutate: func(r *EvaluationReq) { r.JudgeModel = "j" }, want: "judge_model"},
		{name: "flat no judge", mutate: func(r *EvaluationReq) { r.NoJudge = true }, want: "no_judge"},
		{name: "missing judge model", mutate: func(r *EvaluationReq) { r.SecurityEval = nil }, want: "judge_model is required"},
		{
			name:   "blank judge model",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{JudgeModel: "  "} },
			want:   "judge_model is required",
		},
		{name: "share mode", mutate: func(r *EvaluationReq) { r.ShareMode = true }, want: "share_mode"},
		{
			name:   "negative limit",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{Limit: &negativeLimit} },
			want:   "limit",
		},
		{
			name:   "too many trials",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{Trials: tooManyTrials} },
			want:   "trials",
		},
		{
			name:   "too many parallel",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{Parallel: tooManyParallel} },
			want:   "parallel",
		},
		{
			name:   "timeout too short",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{TimeoutSeconds: shortTimeout} },
			want:   "timeout_seconds",
		},
		{
			name:   "timeout too long",
			mutate: func(r *EvaluationReq) { r.SecurityEval = &SecurityEvalOptions{TimeoutSeconds: longTimeout} },
			want:   "timeout_seconds",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validSecurityEvalReq()
			tc.mutate(&req)
			_, err := req.ToSecurityEvaluationReq()
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}
