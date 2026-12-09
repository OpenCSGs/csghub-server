package component

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	commontypes "opencsg.com/csghub-server/common/types"
)

type SensitivePolicy interface {
	CheckResponsesSensitive(ctx context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error)
	// ShouldCheckSensitive reports whether requests for this model must go
	// through sensitive content checks: the model is enrolled
	// (NeedSensitiveCheck) and no namespace/provider whitelist rule exempts
	// it. Callers that run a check themselves (response-side moderation and
	// the image/video/speech prompt checks) use it so every path shares the
	// same gate, including the model-level switch.
	ShouldCheckSensitive(ctx context.Context, model *types.Model, provider string) (bool, error)
}

type sensitivePolicyImpl struct {
	moderation    Moderation
	whitelistRule database.RepositoryFileCheckRuleStore
}

func NewSensitivePolicy(moderation Moderation, whitelistRule database.RepositoryFileCheckRuleStore) SensitivePolicy {
	return &sensitivePolicyImpl{
		moderation:    moderation,
		whitelistRule: whitelistRule,
	}
}

// CheckResponsesSensitive checks a pre-assembled prompt string for sensitive
// content. Every token-generating protocol flattens its prompt into a string
// before the check, so the same policy applies regardless of the wire shape
// (chat messages, Responses instructions + input, SystemOne state/questions).
// The moderation session id travels on the request context: the planner
// generates it when the prompt check runs, and the moderation component reads
// it from there to correlate an asynchronous verdict with the response of the
// same request.
func (s *sensitivePolicyImpl) CheckResponsesSensitive(ctx context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
	enabled, key, err := s.prepareSensitiveCheck(ctx, req.Model, req.UserUUID, req.Provider)
	if err != nil || !enabled {
		return false, nil, err
	}

	mode := types.TextModerationModeNonStream
	if req.Stream {
		mode = types.TextModerationModeStream
	}
	var modelID string
	if req.Model != nil {
		modelID = req.Model.ID
	}
	result, err := s.moderation.CheckText(ctx, types.TextModerationRequest{
		Content:       req.PromptText,
		Key:           key,
		Phase:         types.TextModerationPhasePrompt,
		Mode:          mode,
		RequestID:     req.RequestID,
		NamespaceUUID: req.UserUUID,
		Username:      req.Username,
		Model:         modelID,
		SecurityEval:  req.SecurityEval,
		Reliable:      req.Reliable,
	})
	if err != nil {
		return false, nil, fmt.Errorf("failed to call moderation error:%w", err)
	}
	return true, result, nil
}

func (s *sensitivePolicyImpl) prepareSensitiveCheck(ctx context.Context, model *types.Model, userUUID string, provider string) (bool, string, error) {
	enabled, err := s.ShouldCheckSensitive(ctx, model, provider)
	if err != nil || !enabled {
		return false, "", err
	}
	return true, fmt.Sprintf("%s:%s", userUUID, model.ID), nil
}

// ShouldCheckSensitive applies the enrollment gate shared by every protocol:
// the model must require the check and no namespace/provider whitelist rule
// may exempt it.
func (s *sensitivePolicyImpl) ShouldCheckSensitive(ctx context.Context, model *types.Model, provider string) (bool, error) {
	if model == nil || !model.NeedSensitiveCheck || s.moderation == nil {
		return false, nil
	}
	if s.whitelistRule != nil {
		namespaceTargets := BuildNamespaceTargets(model.ID, provider)
		rules, err := s.whitelistRule.ListBySensitiveCheckTargets(ctx, namespaceTargets, model.ID)
		if err != nil {
			return false, fmt.Errorf("failed to query white list rules: %w", err)
		}
		if len(rules) != 0 {
			slog.DebugContext(ctx, "Skip Sensitive check with white list", slog.Any("rule", rules[0]))
			return false, nil
		}
	}
	return true, nil
}

func BuildNamespaceTargets(modelID string, provider string) []string {
	targetSet := make(map[string]struct{}, 3)
	targets := make([]string, 0, 3)
	if namespace := ExtractNamespaceTarget(modelID); namespace != "" {
		if _, exists := targetSet[namespace]; !exists {
			targetSet[namespace] = struct{}{}
			targets = append(targets, namespace)
		}
	}
	if provider != "" {
		providerLower := strings.ToLower(strings.TrimSpace(provider))
		if _, exists := targetSet[providerLower]; !exists {
			targetSet[providerLower] = struct{}{}
			targets = append(targets, providerLower)
		}
	}
	return targets
}

func EndpointByTarget(endpoints []commontypes.UpstreamConfig, target string) commontypes.UpstreamConfig {
	for _, endpoint := range endpoints {
		if endpoint.URL == target {
			return endpoint
		}
	}
	return commontypes.UpstreamConfig{}
}

func ExtractNamespaceTarget(path string) string {
	normalizedPath := strings.Trim(strings.TrimSpace(path), "/")
	if normalizedPath == "" {
		return ""
	}
	parts := strings.Split(normalizedPath, "/")
	if len(parts) == 0 {
		return ""
	}
	namespace := strings.ToLower(strings.TrimSpace(parts[0]))
	if namespace == "" {
		return ""
	}
	return namespace
}
