package component

import (
	"context"
	"fmt"

	gwtype "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	ss_type "opencsg.com/csghub-server/common/types/sensitive"
	"opencsg.com/csghub-server/moderation/checker"
)

type SensitiveComponent interface {
	PassTextCheck(ctx context.Context, scenario types.SensitiveScenario, text string) (*ss_type.CheckResult, error)
	PassImageCheck(ctx context.Context, scenario types.SensitiveScenario, ossBucketName, ossObjectName string) (*ss_type.CheckResult, error)
	PassImageURLCheck(ctx context.Context, scenario types.SensitiveScenario, imageURL string) (*ss_type.CheckResult, error)
	// PassStreamCheck check stream chunk text
	PassStreamCheck(ctx context.Context, req *types.LLMCheckRequest) (*ss_type.CheckResult, error)
	// PassLLMQueryCheck check LLM prompt text
	PassLLMQueryCheck(ctx context.Context, req *types.LLMCheckRequest) (*ss_type.CheckResult, error)
	// SubmitMediaModeration submits one audio/video URL for asynchronous
	// moderation and returns the provider task handle.
	SubmitMediaModeration(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationSubmission, error)
	// QueryMediaModerationResult polls a submitted media moderation task.
	QueryMediaModerationResult(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationResult, error)
}

type SensitiveComponentImpl struct {
	checker ss_type.SensitiveChecker
	cfg     *config.Config
}

func NewSensitiveComponentFromConfig(config *config.Config) SensitiveComponent {
	return SensitiveComponentImpl{
		checker: checker.Initial(config),
		cfg:     config,
	}
}

func (c SensitiveComponentImpl) PassTextCheck(ctx context.Context, scenario types.SensitiveScenario, text string) (*ss_type.CheckResult, error) {
	return checker.Current(c.checker).PassTextCheck(ctx, scenario, text)
}

func (c SensitiveComponentImpl) PassImageCheck(ctx context.Context, scenario types.SensitiveScenario, ossBucketName, ossObjectName string) (*ss_type.CheckResult, error) {
	return checker.Current(c.checker).PassImageCheck(ctx, scenario, ossBucketName, ossObjectName)
}

func (c SensitiveComponentImpl) PassStreamCheck(ctx context.Context, req *types.LLMCheckRequest) (*ss_type.CheckResult, error) {
	req.Stream = true
	req.IsAppendSystemPromot = false
	req.Role = string(gwtype.RoleAssistant)
	return checker.Current(c.checker).PassLLMCheck(ctx, req)
}

func (c SensitiveComponentImpl) PassLLMQueryCheck(ctx context.Context, req *types.LLMCheckRequest) (*ss_type.CheckResult, error) {
	req.IsAppendSystemPromot = false
	if req.Stream {
		req.IsAppendSystemPromot = true
	}
	req.Role = string(gwtype.RoleUser)
	chain, revision := checker.CurrentWithRevision(c.checker)
	result, err := chain.PassLLMCheck(ctx, req)
	if err != nil || result == nil {
		return result, err
	}
	verdict := *result
	verdict.PolicyRevision = revision
	return &verdict, nil
}

func (c SensitiveComponentImpl) PassImageURLCheck(ctx context.Context, scenario types.SensitiveScenario, imageURL string) (*ss_type.CheckResult, error) {
	return checker.Current(c.checker).PassImageURLCheck(ctx, scenario, imageURL)
}

func (c SensitiveComponentImpl) SubmitMediaModeration(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationSubmission, error) {
	mc, ok := checker.Current(c.checker).(ss_type.MediaSensitiveChecker)
	if !ok {
		return nil, fmt.Errorf("configured sensitive checker does not support media moderation")
	}
	return mc.SubmitMediaModeration(ctx, req)
}

func (c SensitiveComponentImpl) QueryMediaModerationResult(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationResult, error) {
	mc, ok := checker.Current(c.checker).(ss_type.MediaSensitiveChecker)
	if !ok {
		return nil, fmt.Errorf("configured sensitive checker does not support media moderation")
	}
	return mc.QueryMediaModerationResult(ctx, req)
}
